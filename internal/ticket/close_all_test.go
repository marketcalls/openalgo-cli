package ticket

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

func share(ref market.Ref, price string) fakeoa.Contract {
	return fakeoa.Contract{Row: market.Row{Symbol: ref.Symbol, Exchange: ref.Exchange, Type: "EQ", LotSize: d("1"), TickSize: d("0.05")}, Start: d(price)}
}

// onTwoExchanges is onBench with a share that has the same symbol on another exchange.
func onTwoExchanges(t *testing.T, o options, test func(b *bench)) {
	t.Helper()
	o.contracts = append(fakeoa.Contracts(), share(twin, "1500"))
	onBench(t, o, test)
}

// positions are the rows in the review of a CloseAll.
func (b *bench) positions() []SweepPosition {
	b.Helper()
	r := b.review()
	if r == nil {
		b.Fatal("there is no review")
	}
	return r.Request.(CloseAll).Positions
}

// row is one position in the review of a CloseAll.
func (b *bench) row(ref market.Ref) SweepPosition {
	b.Helper()
	for _, p := range b.positions() {
		if p.Ref == ref {
			return p
		}
	}
	b.Fatalf("%s is not listed: %+v", ref.Symbol, b.positions())
	return SweepPosition{}
}

func symbols(rows []SweepPosition) []string {
	names := make([]string, len(rows))
	for i, p := range rows {
		names[i] = p.Exchange + " " + p.Symbol
	}
	return names
}

func namesFor(refs ...market.Ref) []string {
	names := make([]string, len(refs))
	for i, ref := range refs {
		names[i] = ref.Exchange + " " + ref.Symbol
	}
	return names
}

// hold opens positions for the trader, all at once.
func (b *bench) hold(orders ...trade.NewOrder) {
	b.Helper()
	for _, o := range orders {
		b.server.TradeElsewhere(b.server.Mode(), o.Ref, o.Product, o.Side, o.Quantity.String())
	}
	b.wait(2 * time.Second)
}

// Some usual positions, and orders on them.
var (
	longCall  = buying(on(contract, market.ProductNRML, "130"))
	shortPut  = buying(selling, on(put, market.ProductNRML, "65"))
	longShare = buying(on(stock, market.ProductMIS, "40"))
	longTwin  = buying(on(twin, market.ProductMIS, "10"))
	callStop  = stopFor("130")
	putStop   = buying(on(put, market.ProductNRML, "65"), priced(trade.PriceStopMarket, "0", "120"))
	shareStop = buying(selling, on(stock, market.ProductMIS, "40"), priced(trade.PriceStopMarket, "0", "1400"))
	callGoal  = buying(selling, on(contract, market.ProductNRML, "130"), priced(trade.PriceLimit, "200", "0"))
)

// readyToClose opens the review of a CloseAll, waits until it can be confirmed, and accepts
// what must be.
func (b *bench) readyToClose() uint64 {
	b.Helper()
	id := b.ready(CloseAll{})
	b.wait(SweepGuardTime)
	for _, w := range b.review().Warnings {
		if w.Level == LevelMustAccept {
			b.tickets.Accept(id, w.Kind)
		}
	}
	return id
}

func (b *bench) closeAll() uint64 {
	b.Helper()
	id := b.readyToClose()
	if err := b.tickets.Confirm(id); err != nil {
		b.Fatalf("Confirm: %v", err)
	}
	synctest.Wait()
	return id
}

// ---------------------------------------------------------------------------
// The review
// ---------------------------------------------------------------------------

func TestCloseAllListsWhatIsOpenNow(t *testing.T) {
	onTwoExchanges(t, options{}, func(b *bench) {
		b.hold(longCall, longShare)
		b.hold(buying(selling, on(stock, market.ProductMIS, "40"))) // closed again
		b.hold(shortPut, longTwin)
		ids := b.leave(callStop, callGoal)

		stranger := SweepPosition{Position: held(stock, market.ProductMIS, "9")}
		id := b.tickets.Review(CloseAll{Positions: []SweepPosition{stranger}, More: 9})
		if r := b.review(); r.State != Checking || len(b.positions()) != 0 || r.Request.(CloseAll).More != 0 {
			t.Errorf("at first the review is %+v", r)
		}
		if err := b.tickets.Confirm(id); !errors.Is(err, ErrNotReady) {
			t.Errorf("Confirm: %v", err)
		}
		b.wait(time.Second)
		// The short one goes first, and the one with orders comes last.
		if got, want := symbols(b.positions()), namesFor(put, twin, contract); !slices.Equal(got, want) {
			t.Errorf("listed are %v, want %v", got, want)
		}
		call := b.row(contract)
		if !call.Quantity.Decimal.Equal(d("130")) || !slices.Equal(sorted(orderIDs(call.Orders)), sorted(ids)) || call.Stays != "" || call.Closed {
			t.Errorf("the call is %+v", call)
		}
		// What takes the least away goes first, so that the stop is what is left.
		if call.Orders[0].ID != ids[1] {
			t.Errorf("the stop is cancelled first: %v", orderIDs(call.Orders))
		}
		if r := b.review(); r.State != Ready || r.Cost.Busy || len(r.Cost.Value) != 0 {
			t.Errorf("the review is %+v", r)
		}
		b.requests("/margin", 0)
		b.requests("/cancelorder", 0)
		b.requests("/placesmartorder", 0)
	})
}

func TestCloseAllWithNothingToClose(t *testing.T) {
	for name, tt := range map[string]struct {
		mode  trade.Mode
		setUp func(b *bench)
		late  bool
		want  string
	}{
		"no position at all": {trade.ModeLive, func(*bench) {}, false, "OpenAlgo lists no open position"},
		"all are closed": {trade.ModeLive, func(b *bench) {
			b.hold(longShare)
			b.hold(buying(selling, on(stock, market.ProductMIS, "40")))
		}, false, "OpenAlgo lists no open position"},
		"a broker that answers nothing for a failed read": {trade.ModeLive, func(b *bench) {
			b.hold(longShare)
			b.server.Behave(func(h *fakeoa.Behavior) { h.EmptyBook = true })
		}, true, "OpenAlgo lists no position at all, although some were open a moment ago"},
		"the sandbox reads its own table": {trade.ModeSandbox, func(b *bench) {
			b.hold(longShare)
			b.server.Behave(func(h *fakeoa.Behavior) { h.EmptyBook = true })
		}, false, "OpenAlgo lists no open position"},
		"the positions cannot be read": {trade.ModeLive, func(b *bench) {
			b.hold(longShare)
			// The mode is still heard of, from the desk.
			b.desk.show(func(s *desk.Snapshot) { s.Server.ModeAt = time.Now() })
			b.server.Refuse("/positionbook", 500, "no")
		}, true, "OpenAlgo did not answer in time with the position book"},
		"the order book cannot be read": {trade.ModeLive, func(b *bench) {
			b.hold(longShare)
			b.server.Refuse("/orderbook", 500, "no")
		}, true, "OpenAlgo did not answer in time with the order book"},
		"the order book is empty although orders were open": {trade.ModeLive, func(b *bench) {
			b.hold(longShare)
			b.leave(shareStop)
			b.server.Behave(func(h *fakeoa.Behavior) { h.Shapes.BlankOrders = true })
		}, true, "OpenAlgo lists no order at all, although some were open a moment ago"},
		"every one stays": {trade.ModeLive, func(b *bench) {
			b.hold(longShare)
			b.desk.show(func(s *desk.Snapshot) { s.Markets = map[string]market.MarketState{"NSE": market.MarketClosed} })
		}, false, "none of these positions can be closed now"},
	} {
		t.Run(name, func(t *testing.T) {
			onBench(t, options{mode: tt.mode}, func(b *bench) {
				tt.setUp(b)
				id := b.tickets.Review(CloseAll{})
				if tt.late {
					b.wait(DetailsTime - 200*time.Millisecond)
					if r := b.review(); r.State != Checking || len(b.positions()) != 0 {
						t.Errorf("before the time is over: %+v", r)
					}
					b.wait(400 * time.Millisecond)
				} else {
					b.wait(time.Second)
				}
				r := b.review()
				if r.State != Blocked || len(r.Problems) != 1 || !strings.Contains(r.Problems[0].Text, tt.want) {
					t.Fatalf("got %+v", r)
				}
				if tt.late != strings.Contains(r.Problems[0].Text, "closed one by one with c") {
					t.Errorf("got %q", r.Problems[0].Text)
				}
				if err := b.tickets.Confirm(id); !errors.Is(err, ErrBlocked) {
					t.Errorf("Confirm: %v", err)
				}
				b.requests("/placesmartorder", 0)
			})
		})
	}
}

// A hedge is not sold while the short one that it covers is still open, and those without
// orders show whether the market takes closes before a stop is given up.
func TestCloseAllBeginsWithTheShortOnes(t *testing.T) {
	onTwoExchanges(t, options{}, func(b *bench) {
		b.hold(longCall, longShare, longTwin, shortPut)
		b.hold(buying(selling, on(contract, market.ProductMIS, "65")))
		b.leave(callStop, putStop)
		b.readyToClose()
		if got, want := symbols(b.positions()), namesFor(contract, put, stock, twin, contract); !slices.Equal(got, want) {
			t.Errorf("the order is %v, want %v", got, want)
		}
		if first := b.positions()[0]; first.Product != market.ProductMIS {
			t.Errorf("the first is %+v", first)
		}
	})
}

func TestCloseAllHasAMost(t *testing.T) {
	contracts := fakeoa.Contracts()
	refs := make([]market.Ref, MaxCloses+3)
	for i := range refs {
		refs[i] = market.Ref{Exchange: "NSE", Symbol: fmt.Sprintf("SHARE%02d", i)}
		contracts = append(contracts, share(refs[i], "100"))
	}
	onBench(t, options{contracts: contracts}, func(b *bench) {
		var orders []trade.NewOrder
		for _, ref := range refs {
			orders = append(orders, buying(on(ref, market.ProductMIS, "1")))
		}
		b.hold(orders...)
		id := b.readyToClose()
		all := b.review().Request.(CloseAll)
		if len(all.Positions) != MaxCloses || all.More != 3 {
			t.Fatalf("%d positions and %d more", len(all.Positions), all.More)
		}
		if w := b.warning(WarnMore); w.Level != LevelWarning || !strings.Contains(w.Text, "3 more are not in this list") {
			t.Errorf("got %+v", w)
		}
		if w := b.warning(WarnAppeared); w.Text != "" {
			t.Errorf("those that do not fit have appeared: %q", w.Text)
		}
		if err := b.tickets.Confirm(id); err != nil {
			t.Fatal(err)
		}
		if r := b.over(id, time.Minute); r.State != Accepted || r.Line != "close 25 of 28 positions" {
			t.Errorf("got %+v", r)
		}
		b.requests("/placesmartorder", MaxCloses)
		if left := b.server.Positions(trade.ModeLive); len(left) != 3 {
			t.Errorf("%d positions are left", len(left))
		}
	})
}

// What cannot be closed without a danger stays, with its orders, and the trader is told why.
func TestCloseAllLeavesWhatItShouldNotTouch(t *testing.T) {
	closed := func(exchange string) func(*desk.Snapshot) {
		return func(s *desk.Snapshot) {
			s.Markets = map[string]market.MarketState{"NFO": market.MarketOpen, "NSE": market.MarketOpen, "BSE": market.MarketOpen, exchange: market.MarketClosed}
		}
	}
	for name, tt := range map[string]struct {
		hold  []trade.NewOrder
		leave []trade.NewOrder
		show  func(*desk.Snapshot)
		setUp func(b *bench)
		ref   market.Ref
		want  string
	}{
		"the market is closed": {[]trade.NewOrder{longCall}, []trade.NewOrder{callStop}, closed("NFO"), nil, contract, "the market is closed"},
		"a coin":               {[]trade.NewOrder{buying(on(coin, market.ProductCNC, "0.5"))}, nil, nil, nil, coin, "it is a coin, and closing it sells your whole balance of it"},
		"what may be a coin": {[]trade.NewOrder{buying(on(coin, market.ProductCNC, "0.5"))}, nil, func(s *desk.Snapshot) {
			s.Instruments = map[market.Ref]market.Instrument{stock: s.Instruments[stock]}
		}, nil, coin, "it may be a coin, and closing it would sell your whole balance of it"},
		"shares sold from the holdings": {[]trade.NewOrder{buying(selling, on(stock, market.ProductCNC, "5"))}, nil, nil, nil, stock, "it was sold from your holdings, and closing it would buy it back"},
		"no usable quantity": {[]trade.NewOrder{longCall}, nil, nil, func(b *bench) {
			row := `{"symbol":"` + contract.Symbol + `","exchange":"NFO","product":"NRML","quantity":"?"},{"symbol":"ABC","exchange":"BSE","product":"MIS","quantity":10}`
			fault := fakeoa.Fault{Status: 200, Body: `{"status":"success","mode":"live","data":[` + row + `]}`}
			b.server.Inject("/positionbook", slices.Repeat([]fakeoa.Fault{fault}, 12)...) // for the review and a little longer
			b.wait(time.Second)
		}, contract, "OpenAlgo sent no usable quantity"},
		"a product that cannot be sent": {[]trade.NewOrder{buying(on(contract, "BO", "65"))}, nil, nil, nil, contract, "its product cannot be sent"},
		"more than one order may be":    {slices.Repeat([]trade.NewOrder{buying(on(contract, market.ProductNRML, "975"))}, 2), []trade.NewOrder{stopFor("65")}, nil, nil, contract, "it is larger than one order may be"},
		"a standing order": {[]trade.NewOrder{longCall}, nil, nil, func(b *bench) {
			b.server.SetGTTs(trade.ModeLive, single())
			b.wait(100 * time.Millisecond)
		}, contract, "it has a standing order"},
		"an earlier request that is not over": {[]trade.NewOrder{longCall}, nil, nil, func(b *bench) {
			b.server.Inject("/placesmartorder", fakeoa.LostRequest())
			b.send(Close{held(contract, market.ProductNRML, "130")})
			b.wait(2 * time.Second)
		}, contract, "an earlier order from here is not over"},
		"an earlier one that waits for approval": {[]trade.NewOrder{longCall}, nil, nil, func(b *bench) {
			b.server.SetSemiAuto(true)
			b.send(Close{held(contract, market.ProductNRML, "130")})
			b.wait(time.Second)
			b.server.SetSemiAuto(false)
		}, contract, "an earlier order from here is not over"},
		"orders, and no details": {[]trade.NewOrder{longCall}, []trade.NewOrder{callStop}, func(s *desk.Snapshot) {
			s.Instruments = map[market.Ref]market.Instrument{twin: s.Instruments[twin]}
		}, nil, contract, "it has open orders, and its details are not known"},
	} {
		t.Run(name, func(t *testing.T) {
			onTwoExchanges(t, options{}, func(b *bench) {
				b.hold(append([]trade.NewOrder{longTwin}, tt.hold...)...)
				ids := b.leave(tt.leave...)
				if tt.show != nil {
					b.desk.show(tt.show)
				}
				if tt.setUp != nil {
					tt.setUp(b)
				}
				before := len(b.server.Requests("/placesmartorder"))
				id := b.readyToClose()
				if got := b.row(tt.ref); got.Stays != tt.want || got.Sent() {
					t.Errorf("it stays because %q, want %q", got.Stays, tt.want)
				}
				if !b.row(twin).Sent() {
					t.Errorf("the other one is %+v", b.row(twin))
				}
				if err := b.tickets.Confirm(id); err != nil {
					t.Fatal(err)
				}
				r := b.over(id, 30*time.Second)
				if r.Line != "close 1 of 2 positions" || len(r.Lines) != 1 || r.Lines[0].Position.Ref != twin || r.Lines[0].End != SweepClosed {
					t.Errorf("got %+v", r)
				}
				b.requests("/cancelorder", 0)
				b.requests("/placesmartorder", before+1)
				for _, order := range ids {
					if !b.working(order) {
						t.Errorf("order %s does not work any more", order)
					}
				}
			})
		})
	}
}

// A position without orders of its own loses nothing when its close is refused, so nothing
// about it has to be known.
func TestCloseAllDoesNotWaitForDetails(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.hold(longCall)
		b.desk.show(func(s *desk.Snapshot) { s.Instruments, s.Markets = nil, nil })
		id := b.closeAll()
		if r := b.over(id, 20*time.Second); r.State != Accepted {
			t.Errorf("got %+v", r)
		}
	})
}

func TestCloseAllWhileTheReviewIsOpen(t *testing.T) {
	onTwoExchanges(t, options{}, func(b *bench) {
		b.hold(longCall, longShare, shortPut)
		stop := b.leave(callStop)[0]
		id := b.readyToClose()
		again := func(what string) {
			t.Helper()
			if err := b.tickets.Confirm(id); !errors.Is(err, ErrTooEarly) {
				t.Errorf("after %s, Confirm: %v", what, err)
			}
			b.wait(SweepGuardTime)
		}

		// Only the size.
		b.server.TradeElsewhere(trade.ModeLive, stock, market.ProductMIS, trade.Buy, "5")
		b.wait(2100 * time.Millisecond)
		if got := b.row(stock); !got.Quantity.Decimal.Equal(d("45")) || got.Changes != 0 {
			t.Errorf("the share is %+v", got)
		}
		if err := b.review().ChangedAt; time.Since(err) < 2*time.Second {
			t.Error("another size starts the time again")
		}

		// A new position is not added.
		b.server.TradeElsewhere(trade.ModeLive, twin, market.ProductMIS, trade.Buy, "5")
		b.wait(2100 * time.Millisecond)
		if len(b.positions()) != 3 {
			t.Errorf("listed are %v", symbols(b.positions()))
		}
		if w := b.warning(WarnAppeared); w.Level != LevelWarning || !strings.HasPrefix(w.Text, "1 more position has appeared since. It stays open.") {
			t.Errorf("got %+v", w)
		}

		// One that turns around has to be looked at again.
		b.server.TradeElsewhere(trade.ModeLive, stock, market.ProductMIS, trade.Sell, "60")
		for range 30 {
			if b.wait(100 * time.Millisecond); b.row(stock).Changes > 0 {
				break
			}
		}
		if got := b.row(stock); !got.Quantity.Decimal.Equal(d("-15")) || got.Changes != 1 {
			t.Errorf("the share is %+v", got)
		}
		again("it turned around")

		// So has one that gets an order.
		b.leave(callGoal)
		b.wait(500 * time.Millisecond)
		if got := b.row(contract); got.Stays != "an order was added to it since" || got.Changes != 1 || !slices.Equal(orderIDs(got.Orders), []string{stop}) {
			t.Errorf("the call is %+v", got)
		}

		// One that is flat has nothing left to send.
		b.server.TradeElsewhere(trade.ModeLive, put, market.ProductNRML, trade.Buy, "65")
		b.wait(2100 * time.Millisecond)
		if got := b.row(put); !got.Closed || got.Sent() || got.Changes != 0 {
			t.Errorf("the put is %+v", got)
		}
		b.requests("/cancelorder", 0)
		b.requests("/placesmartorder", 0)

		b.server.TradeElsewhere(trade.ModeLive, stock, market.ProductMIS, trade.Buy, "15")
		b.wait(2100 * time.Millisecond)
		if r := b.review(); r.State != Blocked || r.Problems[0].Text != "none of these positions can be closed now" {
			t.Errorf("nothing is left, and the review is %+v", r)
		}
	})
}

func TestTheWarningsOfCloseAll(t *testing.T) {
	for name, tt := range map[string]struct {
		mode  trade.Mode
		hold  []trade.NewOrder
		leave []trade.NewOrder
		setUp func(b *bench)
		kind  WarningKind
		level Level
		want  string // what its text begins with, or "" for none of the kind
	}{
		"a stop of its own": {
			trade.ModeLive,
			[]trade.NewOrder{longCall},
			[]trade.NewOrder{callStop},
			nil, WarnGap, LevelWarning,
			"1 position has open orders of its own. They are cancelled first, so for a few seconds it has no stop. If its close then fails, it stays open without one.",
		},
		"two with stops": {
			trade.ModeLive,
			[]trade.NewOrder{longCall, longShare},
			[]trade.NewOrder{callStop, shareStop, callGoal},
			nil, WarnGap, LevelWarning,
			"2 positions have open orders of their own. They are cancelled first, so for a few seconds they have no stop.",
		},
		"an order that is no stop": {
			trade.ModeLive,
			[]trade.NewOrder{longCall},
			[]trade.NewOrder{callGoal},
			nil, WarnGap, LevelWarning,
			"1 position has open orders of its own. They are cancelled first.",
		},
		"no orders": {trade.ModeLive, []trade.NewOrder{longCall}, nil, nil, WarnGap, 0, ""},
		"an order on another contract": {
			trade.ModeLive,
			[]trade.NewOrder{longCall},
			[]trade.NewOrder{shareStop, putStop},
			nil, WarnOthersOpen, LevelWarning,
			"2 open orders on other contracts or products stay, and can open a new position. Cancel them afterwards.",
		},
		"an order on the same contract with another product": {
			trade.ModeLive,
			[]trade.NewOrder{longCall},
			[]trade.NewOrder{buying(selling, on(contract, market.ProductMIS, "130"), priced(trade.PriceStopMarket, "0", "80"))},
			nil, WarnOthersOpen, LevelWarning,
			"1 open order on another contract or product stays, and can open a new position. Cancel it afterwards.",
		},
		"an empty order book": {trade.ModeLive, nil, nil, func(b *bench) {
			b.server.Behave(func(h *fakeoa.Behavior) { h.Shapes.BlankOrders = true })
			b.hold(longCall)
		}, WarnEmptyBook, LevelWarning, "The order book is empty."},
		"an empty order book in sandbox mode": {trade.ModeSandbox, nil, nil, func(b *bench) {
			b.server.Behave(func(h *fakeoa.Behavior) { h.Shapes.BlankOrders = true })
			b.hold(longCall)
		}, WarnEmptyBook, 0, ""},
		"a strategy": {trade.ModeLive, []trade.NewOrder{longCall}, nil, func(b *bench) {
			b.send(StartStrategy{trade.Strategy{ID: 1, Name: "one"}, trade.RunSandbox})
		}, WarnStrategies, LevelMustAccept, "1 strategy is running. If it holds one of these, its own exit can later open a new position."},
		"an earlier one waits for approval": {trade.ModeLive, []trade.NewOrder{longCall}, nil, func(b *bench) {
			b.server.SetSemiAuto(true)
			b.send(Place{buying(atMarket, on(stock, market.ProductMIS, "1"))})
		}, WarnApproval, LevelMustAccept, "An earlier request from here was not placed at once"},
		"the hours are not known": {trade.ModeLive, []trade.NewOrder{longCall}, nil, func(b *bench) {
			b.desk.show(func(s *desk.Snapshot) { s.Markets = nil })
		}, WarnClosed, LevelWarning, "It is not known whether NFO is open. If it is closed, a close can be refused, also after its orders were cancelled."},
		"the strategies cannot be read": {trade.ModeLive, []trade.NewOrder{longCall}, nil, func(b *bench) {
			b.server.Refuse("/strategy/list", 500, "no")
		}, WarnNotRead, LevelWarning, "The strategies could not be read."},
		"the standing orders cannot be read": {trade.ModeLive, []trade.NewOrder{longCall}, nil, func(b *bench) {
			b.server.Refuse("/gttorderbook", 500, "no")
		}, WarnNotRead, LevelWarning, "The standing orders could not be read."},
		"a broker without standing orders": {trade.ModeLive, []trade.NewOrder{longCall}, nil, func(b *bench) {
			b.server.SetGTTSupport(false)
		}, WarnNotRead, 0, ""},
	} {
		t.Run(name, func(t *testing.T) {
			onBench(t, options{mode: tt.mode}, func(b *bench) {
				b.hold(tt.hold...)
				b.leave(tt.leave...)
				if tt.setUp != nil {
					tt.setUp(b)
				}
				id := b.ready(CloseAll{})
				w := b.warning(tt.kind)
				if (tt.want == "") != (w.Text == "") || !strings.HasPrefix(w.Text, tt.want) || w.Level != tt.level {
					t.Fatalf("got %+v of %v", w, b.kinds())
				}
				if tt.level == LevelMustAccept {
					// ready has accepted it.
					if !w.Accepted {
						t.Errorf("it is not accepted: %+v", w)
					}
				}
				b.tickets.Drop(id)
			})
		})
	}
}

func TestCloseAllCanBeConfirmedLate(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.hold(longCall)
		id := b.tickets.Review(CloseAll{})
		for b.review().State != Ready {
			b.wait(10 * time.Millisecond)
		}
		r := b.review()
		b.wait(SweepGuardTime - time.Since(r.ChangedAt) - time.Millisecond)
		if err := b.tickets.Confirm(id); !errors.Is(err, ErrTooEarly) {
			t.Errorf("Confirm: %v", err)
		}
		b.wait(time.Millisecond)
		if err := b.tickets.Confirm(id); err != nil {
			t.Errorf("Confirm: %v", err)
		}
		// Only one of the two kinds at a time.
		for _, request := range []Request{CloseAll{}, CancelAll{}} {
			b.tickets.Review(request)
			if r := b.review(); r.State != Blocked || r.Problems[0].Text != ErrSweeping.Error() {
				t.Errorf("a second one is %+v", r)
			}
		}
	})
	onBench(t, options{held: true}, func(b *bench) {
		b.hold(longCall)
		b.tickets.Review(CloseAll{})
		if r := b.review(); r.State != Blocked || r.Problems[0].Text != ErrHeld.Error() {
			t.Errorf("another window trades, and the review is %+v", r)
		}
	})
}
