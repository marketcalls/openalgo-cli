package ticket

import (
	"context"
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

// leave places orders that rest, as another program of the trader would, and returns
// their numbers. The desk shows them a moment later.
func (b *bench) leave(orders ...trade.NewOrder) []string {
	b.Helper()
	client := b.elsewhere()
	var ids []string
	for _, o := range orders {
		b.server.Plan(fakeoa.NeverFilled())
		o.Mode = b.server.Mode()
		sent := client.Place(b.Context(), o)
		if sent.Outcome != trade.OutcomeAccepted {
			b.Fatalf("not placed: %+v", sent)
		}
		ids = append(ids, sent.OrderID)
	}
	b.wait(2 * time.Second)
	return ids
}

// rest places so many orders for one share each.
func (b *bench) rest(n int) []string {
	b.Helper()
	orders := make([]trade.NewOrder, n)
	for i := range orders {
		orders[i] = buying(on(stock, market.ProductMIS, "1"), priced(trade.PriceLimit, "1490", "0"))
	}
	return b.leave(orders...)
}

// fills fills the rest of an order, wherever the market is.
func (b *bench) fills(id string) {
	b.Helper()
	for _, o := range b.server.Orders(b.server.Mode()) {
		if o.ID == id && !o.Status.Ended() {
			b.server.FillPart(b.server.Mode(), id, o.Quantity.Sub(o.Filled.Decimal).String())
		}
	}
}

func stopFor(quantity string) trade.NewOrder {
	return buying(selling, on(contract, market.ProductNRML, quantity), priced(trade.PriceStopMarket, "0", "80"))
}

// listed are the numbers of the orders in the review of a CancelAll.
func (b *bench) listed() []string {
	b.Helper()
	r := b.review()
	if r == nil {
		b.Fatal("there is no review")
	}
	return orderIDs(r.Request.(CancelAll).Orders)
}

func (b *bench) warning(kind WarningKind) Warning {
	b.Helper()
	if r := b.review(); r != nil {
		for _, w := range r.Warnings {
			if w.Kind == kind {
				return w
			}
		}
	}
	return Warning{}
}

// readyAll opens the review of a CancelAll, waits until it can be confirmed, and accepts
// what must be.
func (b *bench) readyAll() uint64 {
	b.Helper()
	id := b.ready(CancelAll{})
	b.wait(SweepGuardTime)
	for _, w := range b.review().Warnings {
		if w.Level == LevelMustAccept {
			b.tickets.Accept(id, w.Kind)
		}
	}
	return id
}

func (b *bench) sendAll() uint64 {
	b.Helper()
	id := b.readyAll()
	if err := b.tickets.Confirm(id); err != nil {
		b.Fatalf("Confirm: %v", err)
	}
	synctest.Wait()
	return id
}

// over waits until a run has ended.
func (b *bench) over(id uint64, within time.Duration) Report {
	b.Helper()
	for until := time.Now().Add(within); ; b.wait(100 * time.Millisecond) {
		r := b.report(id)
		if r.State.Ended() {
			return r
		}
		if !time.Now().Before(until) {
			b.Fatalf("it is not over: %+v", r)
		}
	}
}

// cancels are the numbers in the requests to cancel, in the order in which they came.
func (b *bench) cancels() []string {
	var ids []string
	for _, r := range b.server.Requests("/cancelorder") {
		ids = append(ids, fmt.Sprint(r.Body["orderid"]))
	}
	return ids
}

// ends has what became of each line, by the number of its order.
func ends(r Report) map[string]SweepEnd {
	m := map[string]SweepEnd{}
	for _, l := range r.Lines {
		m[l.Order.ID] = l.End
	}
	return m
}

// lineOf returns the line of one order.
func lineOf(t *testing.T, r Report, id string) SweepLine {
	t.Helper()
	i := slices.IndexFunc(r.Lines, func(l SweepLine) bool { return l.Order.ID == id })
	if i < 0 {
		t.Fatalf("order %s has no line: %+v", id, r.Lines)
	}
	return r.Lines[i]
}

func sorted(ids []string) []string { return slices.Sorted(slices.Values(ids)) }

func (b *bench) working(id string) bool {
	return slices.ContainsFunc(b.server.Orders(b.server.Mode()), func(o fakeoa.Order) bool { return o.ID == id && !o.Status.Ended() })
}

// ---------------------------------------------------------------------------
// The review
// ---------------------------------------------------------------------------

func TestCancelAllListsWhatIsOpenNow(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		ids := b.rest(2)
		b.desk.mu.Lock()
		b.desk.blind = true
		b.desk.mu.Unlock()
		b.wait(2 * time.Second)
		// The desk does not know of any of this.
		b.fills(ids[0])
		ids = append(ids, b.rest(1)...)

		stranger := resting()
		id := b.tickets.Review(CancelAll{Orders: []trade.OrderRow{stranger}, More: 9})
		if r := b.review(); r.State != Checking || len(b.listed()) != 0 || r.Request.(CancelAll).More != 0 {
			t.Errorf("at first the review is %+v", r)
		}
		if err := b.tickets.Confirm(id); !errors.Is(err, ErrNotReady) {
			t.Errorf("Confirm: %v", err)
		}
		b.wait(2 * time.Second)
		if got := b.listed(); !slices.Equal(sorted(got), sorted(ids[1:])) {
			t.Errorf("listed are %v, want %v", got, ids[1:])
		}
		if r := b.review(); r.State != Ready || len(r.Warnings) != 0 || r.Cost.Busy || len(r.Cost.Value) != 0 {
			t.Errorf("the review is %+v", r)
		}
		b.requests("/margin", 0)
		b.requests("/cancelorder", 0)
	})
}

func TestCancelAllWithNothingToCancel(t *testing.T) {
	for name, tt := range map[string]struct {
		mode  trade.Mode
		setUp func(b *bench)
		after time.Duration
		want  string
	}{
		"no order at all": {trade.ModeLive, func(*bench) {}, time.Second, "OpenAlgo lists no open order"},
		"all have ended": {trade.ModeLive, func(b *bench) {
			b.fills(b.rest(1)[0])
		}, time.Second, "OpenAlgo lists no open order"},
		"the sandbox reads its own table": {trade.ModeSandbox, func(b *bench) {
			b.rest(2)
			empty := emptyOrders(trade.ModeSandbox)
			b.server.Inject("/orderbook", empty, empty, empty)
		}, time.Second, "OpenAlgo lists no open order"},
		"a broker that answers nothing for a failed read": {trade.ModeLive, func(b *bench) {
			b.rest(2)
			b.server.Behave(func(h *fakeoa.Behavior) { h.Shapes.BlankOrders = true })
		}, DetailsTime + 100*time.Millisecond, "OpenAlgo lists no order at all, although some were open a moment ago"},
		"the order book cannot be read": {trade.ModeLive, func(b *bench) {
			b.rest(2)
			b.server.Refuse("/orderbook", 500, "no")
		}, DetailsTime + 100*time.Millisecond, "OpenAlgo did not answer in time with the order book"},
	} {
		t.Run(name, func(t *testing.T) {
			onBench(t, options{mode: tt.mode}, func(b *bench) {
				tt.setUp(b)
				id := b.tickets.Review(CancelAll{})
				if tt.after > DetailsTime {
					b.wait(DetailsTime - 200*time.Millisecond)
					if r := b.review(); r.State != Checking || len(b.listed()) != 0 {
						t.Errorf("before the time is over: %+v", r)
					}
					b.wait(400 * time.Millisecond)
				} else {
					b.wait(tt.after)
				}
				r := b.review()
				if r.State != Blocked || len(r.Problems) != 1 || !strings.Contains(r.Problems[0].Text, tt.want) {
					t.Fatalf("got %+v", r)
				}
				if late := tt.after > DetailsTime; late != strings.Contains(r.Problems[0].Text, "one by one") {
					t.Errorf("got %q", r.Problems[0].Text)
				}
				if err := b.tickets.Confirm(id); !errors.Is(err, ErrBlocked) {
					t.Errorf("Confirm: %v", err)
				}
				b.requests("/cancelorder", 0)
			})
		})
	}
}

// emptyOrders is what many brokers answer when the order book could not be read.
func emptyOrders(mode trade.Mode) fakeoa.Fault {
	name := map[trade.Mode]string{trade.ModeLive: "live", trade.ModeSandbox: "analyze"}[mode]
	return fakeoa.Fault{Status: 200, Body: `{"status":"success","mode":"` + name + `","data":{"orders":[],"statistics":{}}}`}
}

// One empty answer is not the end of it.
func TestCancelAllReadsAgainAfterAnEmptyBook(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		ids := b.rest(2)
		b.desk.mu.Lock()
		b.desk.blind = true
		b.desk.mu.Unlock()
		b.wait(2 * time.Second)
		b.server.Inject("/orderbook", emptyOrders(trade.ModeLive))
		b.tickets.Review(CancelAll{})
		b.wait(time.Second)
		if r := b.review(); r.State != Checking {
			t.Errorf("after an empty book: %+v", r)
		}
		b.wait(LookEvery)
		if r := b.review(); r.State != Ready || !slices.Equal(sorted(b.listed()), sorted(ids)) {
			t.Errorf("after a good one: %+v", r)
		}
	})
}

func TestCancelAllHasAMost(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.rest(MaxCancels + 13)
		id := b.readyAll()
		all := b.review().Request.(CancelAll)
		if len(all.Orders) != MaxCancels || all.More != 13 {
			t.Fatalf("%d orders and %d more", len(all.Orders), all.More)
		}
		if w := b.warning(WarnMore); w.Level != LevelWarning || !strings.Contains(w.Text, "13 more") {
			t.Errorf("got %+v", w)
		}
		if w := b.warning(WarnAppeared); w.Text != "" {
			t.Errorf("those that do not fit have appeared: %q", w.Text)
		}
		if err := b.tickets.Confirm(id); err != nil {
			t.Fatal(err)
		}
		if r := b.over(id, time.Minute); r.State != Accepted || r.Line != "cancel all 50 open orders" {
			t.Errorf("got %+v", r)
		}
		b.requests("/cancelorder", MaxCancels)
	})
}

// If a run ends in the middle, the stops are what is left.
func TestCancelAllBeginsWithWhatOpens(t *testing.T) {
	for _, known := range []bool{true, false} {
		t.Run(fmt.Sprintf("the positions are known: %t", known), func(t *testing.T) {
			onBench(t, options{}, func(b *bench) {
				b.own(contract, market.ProductNRML, trade.Buy, "130")
				ids := b.leave(
					stopFor("130"), // closes
					buying(on(stock, market.ProductMIS, "1"), priced(trade.PriceLimit, "1490", "0")),
					buying(selling, on(put, market.ProductNRML, "65"), priced(trade.PriceStopLimit, "70", "71")), // opens, but looks like a stop
					buying(on(contract, market.ProductNRML, "65"), priced(trade.PriceLimit, "90", "0")),
				)
				first := []string{ids[1], ids[2], ids[3]}
				if !known {
					b.desk.show(func(s *desk.Snapshot) { s.Positions = desk.Positions{} })
					first = []string{ids[1], ids[3]}
				}
				b.tickets.Review(CancelAll{})
				b.wait(CostTime + time.Second)
				if got := b.listed(); len(got) != len(ids) || !slices.Equal(sorted(got[:len(first)]), sorted(first)) {
					t.Errorf("the order is %v, first should be %v", got, first)
				}
			})
		})
	}
}

// The position can be newer than what the desk shows.
func TestCancelAllWaitsForThePositions(t *testing.T) {
	onBench(t, options{wrap: func(t trade.Tickets) trade.Tickets { return latePositions{t} }}, func(b *bench) {
		b.own(contract, market.ProductNRML, trade.Buy, "130")
		b.desk.show(func(s *desk.Snapshot) { s.Positions.Rows, s.Positions.SentAt = nil, time.Now().Add(-time.Minute) })
		ids := b.leave(buying(selling, priced(trade.PriceLimit, "120", "0")), buying(on(stock, market.ProductMIS, "1"), priced(trade.PriceLimit, "1490", "0")))
		b.tickets.Review(CancelAll{})
		b.wait(500 * time.Millisecond)
		if got := b.listed(); len(got) != 0 {
			t.Errorf("already listed are %v", got)
		}
		b.wait(time.Second)
		if got := b.listed(); !slices.Equal(got, []string{ids[1], ids[0]}) {
			t.Errorf("the order is %v", got)
		}
	})
}

type latePositions struct{ trade.Tickets }

func (l latePositions) Positions(ctx context.Context) trade.PositionBook {
	time.Sleep(time.Second)
	return l.Tickets.Positions(ctx)
}

func TestCancelAllIsNotConfirmedAtOnce(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.rest(1)
		id := b.tickets.Review(CancelAll{})
		b.wait(time.Second)
		r := b.review()
		if r.State != Ready || Guard(r.Request) != SweepGuardTime || Guard(market130()) != GuardTime {
			t.Fatalf("got %+v", r)
		}
		b.wait(time.Until(r.ChangedAt.Add(SweepGuardTime - time.Millisecond)))
		if err := b.tickets.Confirm(id); !errors.Is(err, ErrTooEarly) {
			t.Fatalf("Confirm: %v", err)
		}
		b.requests("/cancelorder", 0)
		b.wait(time.Millisecond)
		if err := b.tickets.Confirm(id); err != nil {
			t.Fatal(err)
		}
		b.wait(time.Second)
		b.requests("/cancelorder", 1)
	})
}

func TestCancelAllWhileTheReviewIsOpen(t *testing.T) {
	t.Run("an order appears", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			ids := b.rest(2)
			id := b.readyAll()
			b.rest(1)
			b.wait(LookEvery)
			if got := b.listed(); !slices.Equal(sorted(got), sorted(ids)) {
				t.Errorf("listed are %v", got)
			}
			w := b.warning(WarnAppeared)
			if w.Level != LevelWarning || !strings.Contains(w.Text, "1 more order has appeared") {
				t.Errorf("got %+v", w)
			}
			b.wait(SweepGuardTime)
			b.rest(1)
			for until := time.Now().Add(5 * time.Second); !strings.Contains(b.warning(WarnAppeared).Text, "2 more"); b.wait(50 * time.Millisecond) {
				if time.Now().After(until) {
					t.Fatalf("got %+v", b.warning(WarnAppeared))
				}
			}
			if err := b.tickets.Confirm(id); !errors.Is(err, ErrTooEarly) {
				t.Errorf("Confirm: %v", err)
			}
			b.wait(SweepGuardTime)
			if err := b.tickets.Confirm(id); err != nil {
				t.Fatal(err)
			}
			b.over(id, 20*time.Second)
			if got := b.cancels(); !slices.Equal(sorted(got), sorted(ids)) {
				t.Errorf("cancelled were %v", got)
			}
		})
	})
	t.Run("one of them ends", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			ids := b.rest(2)
			id := b.readyAll()
			b.fills(ids[0])
			b.wait(3 * time.Second)
			rows := b.review().Request.(CancelAll).Orders
			for _, row := range rows {
				if row.Status.Ended() != (row.ID == ids[0]) {
					t.Errorf("got %+v", row)
				}
			}
			if err := b.tickets.Confirm(id); err != nil {
				t.Fatal(err)
			}
			r := b.over(id, 20*time.Second)
			if got := b.cancels(); !slices.Equal(got, ids[1:]) {
				t.Errorf("cancelled were %v", got)
			}
			if got := ends(r); got[ids[0]] != SweepFilled || got[ids[1]] != SweepCancelled {
				t.Errorf("got %+v", r)
			}
		})
	})
	t.Run("all of them end", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			ids := b.rest(2)
			b.readyAll()
			b.fills(ids[0])
			b.server.Expire(trade.ModeLive, ids[1])
			b.wait(3 * time.Second)
			if r := b.review(); r.State != Blocked || len(r.Problems) != 1 || r.Problems[0].Text != "there is nothing left to do" {
				t.Errorf("got %+v", r)
			}
		})
	})
	t.Run("the filled quantity", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			ids := b.leave(buying(priced(trade.PriceLimit, "90", "0")))
			id := b.readyAll()
			b.server.FillPart(trade.ModeLive, ids[0], "65")
			b.wait(3 * time.Second)
			if got := b.review().Request.(CancelAll).Orders[0].Filled; !got.Decimal.Equal(d("65")) {
				t.Errorf("filled so far: %v", got)
			}
			if err := b.tickets.Confirm(id); err != nil {
				t.Errorf("a new figure starts the time again: %v", err)
			}
		})
	})
	t.Run("the mode", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			b.rest(2)
			id := b.readyAll()
			b.server.SetMode(trade.ModeSandbox)
			b.wait(3 * time.Second)
			if err := b.tickets.Confirm(id); !errors.Is(err, ErrModeChanged) {
				t.Errorf("Confirm: %v", err)
			}
			if r := b.review(); r.State != Blocked {
				t.Errorf("got %+v", r)
			}
			b.requests("/cancelorder", 0)
		})
	})
}

func TestCancelAllWarns(t *testing.T) {
	for name, tt := range map[string]struct {
		setUp func(b *bench)
		kind  WarningKind
		level Level
		want  string
	}{
		"of a stop": {func(b *bench) {
			b.own(contract, market.ProductNRML, trade.Buy, "130")
			b.leave(stopFor("130"))
		}, WarnStopsGo, LevelMustAccept, "Order 1 is the stop of an open position: " + contract.Symbol + ". That position has no stop then."},
		"of a stop for a position of unknown size": {func(b *bench) {
			b.own(contract, market.ProductNRML, trade.Buy, "130")
			b.leave(stopFor("130"))
			b.desk.show(func(s *desk.Snapshot) {
				s.Positions.Rows = []desk.Position{{Position: trade.Position{Ref: contract, Product: market.ProductNRML}}}
			})
		}, WarnStopsGo, LevelMustAccept, "Order 1 is the stop"},
		"of two stops": {func(b *bench) {
			b.own(contract, market.ProductNRML, trade.Buy, "130")
			b.own(put, market.ProductNRML, trade.Sell, "65")
			b.leave(stopFor("130"), buying(on(put, market.ProductNRML, "65"), priced(trade.PriceStopLimit, "91", "90")))
		}, WarnStopsGo, LevelMustAccept, "Orders 1 and 2 are stops of open positions: "},
		"not of a stop that would open": {func(b *bench) {
			b.own(contract, market.ProductMIS, trade.Buy, "130")
			b.leave(stopFor("130"))
		}, WarnStopsGo, LevelNote, ""},
		"not of a limit that closes": {func(b *bench) {
			b.own(contract, market.ProductNRML, trade.Buy, "130")
			b.leave(buying(selling, priced(trade.PriceLimit, "120", "0")))
		}, WarnStopsGo, LevelNote, ""},
		"of a strategy": {func(b *bench) {
			b.rest(1)
			b.send(StartStrategy{trade.Strategy{ID: 1, Name: "one", LiveAllowed: true}, trade.RunSandbox})
			b.wait(2 * time.Second)
		}, WarnStrategies, LevelWarning, "1 strategy is running"},
		"of standing orders": {func(b *bench) {
			b.rest(1)
			off := single()
			off.ID, off.Active, off.Status = "29", false, "cancelled"
			b.server.SetGTTs(trade.ModeLive, single(), pair(), off)
		}, WarnStanding, LevelNote, "2 standing orders stay."},
		"of a closed market": {func(b *bench) {
			b.rest(1)
			b.desk.show(func(s *desk.Snapshot) { s.Markets = map[string]market.MarketState{"NSE": market.MarketClosed} })
		}, WarnClosed, LevelNote, "NSE is closed now"},
		"when positions cannot be read": {func(b *bench) {
			b.rest(1)
			b.desk.show(func(s *desk.Snapshot) { s.Server.ModeAt = time.Now() })
			b.server.Refuse("/positionbook", 500, "no")
		}, WarnNotRead, LevelWarning, "The positions could not be read"},
		"when standing orders cannot be read": {func(b *bench) {
			b.rest(1)
			b.server.Refuse("/gttorderbook", 500, "no")
		}, WarnNotRead, LevelWarning, "The standing orders could not be read"},
		"when strategies cannot be read": {func(b *bench) {
			b.rest(1)
			b.server.Refuse("/strategy/list", 500, "no")
		}, WarnNotRead, LevelWarning, "The strategies could not be read"},
		"not of standing orders that the broker does not have": {func(b *bench) {
			b.rest(1)
			b.server.SetGTTSupport(false)
		}, WarnNotRead, LevelNote, ""},
	} {
		t.Run(name, func(t *testing.T) {
			onBench(t, options{}, func(b *bench) {
				tt.setUp(b)
				id := b.tickets.Review(CancelAll{})
				b.wait(CostTime + 100*time.Millisecond)
				if r := b.review(); r.State != Ready {
					t.Fatalf("got %+v", r)
				}
				w := b.warning(tt.kind)
				if tt.want == "" {
					if w.Text != "" {
						t.Errorf("got %+v", w)
					}
					return
				}
				if w.Level != tt.level || !strings.Contains(w.Text, tt.want) {
					t.Errorf("got %+v", w)
				}
				b.wait(1500 * time.Millisecond)
				want := error(nil)
				if tt.level == LevelMustAccept {
					want = ErrNotAccepted
				}
				if err := b.tickets.Confirm(id); !errors.Is(err, want) {
					t.Errorf("Confirm: %v, want %v", err, want)
				}
			})
		})
	}
}

func TestCancelAllIsBlocked(t *testing.T) {
	t.Run("by another window", func(t *testing.T) {
		onBench(t, options{held: true}, func(b *bench) {
			b.rest(1)
			id := b.tickets.Review(CancelAll{})
			b.wait(3 * time.Second)
			if r := b.review(); r.State != Blocked || r.Problems[0].Text != ErrHeld.Error() {
				t.Errorf("got %+v", r)
			}
			if err := b.tickets.Confirm(id); !errors.Is(err, ErrHeld) {
				t.Errorf("Confirm: %v", err)
			}
		})
	})
	t.Run("by the last one", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			b.rest(4)
			first := b.sendAll()
			second := b.tickets.Review(CancelAll{})
			b.wait(200 * time.Millisecond)
			if r := b.review(); r.State != Blocked || r.Problems[0].Text != ErrSweeping.Error() {
				t.Errorf("got %+v", r)
			}
			if err := b.tickets.Confirm(second); !errors.Is(err, ErrBlocked) {
				t.Errorf("Confirm: %v", err)
			}
			b.over(first, 20*time.Second)
			b.requests("/cancelorder", 4)
			b.rest(1)
			b.sendAll()
		})
	})
}
