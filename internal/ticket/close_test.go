package ticket

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

func (b *bench) heldNow() string {
	return b.server.Position(trade.ModeLive, contract, market.ProductNRML).Quantity.String()
}

// ownTooMuch opens a position of 3575, which is more than one order may be.
func (b *bench) ownTooMuch() trade.Position {
	for _, quantity := range []string{"1755", "1755"} {
		b.server.TradeElsewhere(trade.ModeLive, contract, market.ProductNRML, trade.Buy, quantity)
	}
	return b.own(contract, market.ProductNRML, trade.Buy, "65")
}

func TestCloseFollowsTheOrder(t *testing.T) {
	for name, tt := range map[string]struct {
		plan  fakeoa.Plan
		first ReportState // right after the answer
		last  ReportState
		text  string
		held  string
	}{
		"filled at once":    {plan: fakeoa.Plan{}, first: Accepted, last: Accepted, text: "closed", held: "0"},
		"filled later":      {plan: fakeoa.Plan{Delay: 5 * time.Second}, first: Accepted, last: Accepted, text: "closed", held: "0"},
		"rejected later":    {plan: fakeoa.Plan{Delay: 5 * time.Second, Reject: "no buyers"}, first: Accepted, last: Refused, text: "still open", held: "130"},
		"cancelled halfway": {plan: fakeoa.Plan{Delay: 2 * time.Second, Parts: slices.Concat(fakeoa.PartlyFilled("65").Parts), Cancel: true}, first: Accepted, last: Refused, text: "still open", held: "65"},
	} {
		t.Run(name, func(t *testing.T) {
			onBench(t, options{noOrders: true}, func(b *bench) {
				held := b.own(contract, market.ProductNRML, trade.Buy, "130")
				b.server.Plan(tt.plan)
				id := b.send(Close{held})
				b.expect(id, tt.first, 0)
				b.wait(20 * time.Second)
				r := b.report(id)
				if r.State != tt.last || !strings.Contains(r.Text, tt.text) || len(r.Orders) != 1 || !r.Orders[0].Row.Status.Ended() {
					t.Errorf("got %+v", r)
				}
				if got := b.heldNow(); got != tt.held {
					t.Errorf("%s are held", got)
				}
				b.requests("/placesmartorder", 1)
			})
		})
	}
}

func TestCloseOfNothing(t *testing.T) {
	for _, isError := range []bool{false, true} {
		onBench(t, options{}, func(b *bench) {
			b.server.Behave(func(o *fakeoa.Behavior) { o.FlatIsError = isError })
			held := b.own(contract, market.ProductNRML, trade.Buy, "130")
			id := b.ready(Close{held})
			b.server.TradeElsewhere(trade.ModeLive, contract, market.ProductNRML, trade.Sell, "130")
			b.wait(1100 * time.Millisecond) // the server forgets what it read
			if err := b.tickets.Confirm(id); err != nil {
				if b.review() != nil && b.review().State == Blocked {
					return // the desk saw it first
				}
				t.Fatal(err)
			}
			b.expect(id, NothingToClose, time.Second)
			if got := b.heldNow(); got != "0" {
				t.Errorf("%s are held", got)
			}
		})
	}
}

// Two closes in a row, against a server whose position book runs behind: the second
// would open a position the other way.
func TestTwoClosesSendOneOrder(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		held := b.own(contract, market.ProductNRML, trade.Buy, "130")
		b.server.Behave(func(o *fakeoa.Behavior) { o.BookDelay = 6 * time.Second })
		b.wait(6 * time.Second)
		b.expect(b.send(Close{held}), Accepted, 0)
		for range 80 { // the trader presses and presses
			id := b.tickets.Review(Close{held})
			b.wait(GuardTime)
			_ = b.tickets.Confirm(id)
			b.wait(100 * time.Millisecond)
		}
		b.requests("/placesmartorder", 1)
		if got := b.heldNow(); got != "0" {
			t.Errorf("%s are held", got)
		}
	})
}

// The first close is still working when the second is asked for.
func TestCloseWaitsForAnEarlierOrder(t *testing.T) {
	sell := buying(atMarket, selling, on(contract, market.ProductNRML, "65"))
	for name, tt := range map[string]struct {
		first func(b *bench, held trade.Position) uint64
		want  string // a part of the reason
	}{
		"a close that works": {func(b *bench, held trade.Position) uint64 {
			b.server.Plan(fakeoa.NeverFilled())
			return b.send(Close{held})
		}, "has not ended"},
		"a plain order that works": {func(b *bench, _ trade.Position) uint64 {
			b.server.Plan(fakeoa.NeverFilled())
			return b.send(Place{sell})
		}, "has not ended"},
		"a close without an answer": {func(b *bench, held trade.Position) uint64 {
			b.server.Inject("/placesmartorder", fakeoa.Slow(30*time.Second))
			return b.send(Close{held})
		}, "no answer yet"},
		"a close that is looked for": {func(b *bench, held trade.Position) uint64 {
			b.server.Inject("/placesmartorder", fakeoa.LostRequest())
			return b.send(Close{held})
		}, "not known"},
		"a close that looks found": {func(b *bench, held trade.Position) uint64 {
			b.server.Plan(fakeoa.NeverFilled())
			b.server.Inject("/placesmartorder", fakeoa.LostReply())
			id := b.send(Close{held})
			b.expect(id, Found, 5*time.Second)
			return id
		}, "not known"},
		"a leg of a basket that works": {func(b *bench, _ trade.Position) uint64 {
			b.server.Plan(fakeoa.Plan{}, fakeoa.NeverFilled())
			return b.send(PlaceBasket{[]trade.NewOrder{sell, buying(on(stock, market.ProductMIS, "1"), atMarket)}})
		}, "has not ended"},
	} {
		t.Run(name, func(t *testing.T) {
			onBench(t, options{}, func(b *bench) {
				held := b.own(contract, market.ProductNRML, trade.Buy, "130")
				first := tt.first(b, held)
				before := len(b.server.Requests("/placesmartorder"))
				id := b.tickets.Review(Close{held})
				b.wait(3 * time.Second)
				r := b.review()
				if r.State != Blocked || len(r.Problems) != 1 || !strings.Contains(r.Problems[0].Text, tt.want) {
					t.Fatalf("got %+v", r)
				}
				if p := r.Problems[0]; !p.Private || p.Hidden == "" || strings.ContainsAny(p.Hidden, "0123456789") {
					t.Errorf("the earlier order is not private: %+v", p)
				}
				if number := b.report(first).Result.OrderID; number != "" && !strings.Contains(r.Problems[0].Text, number) {
					t.Errorf("order %s is not named in %q", number, r.Problems[0].Text)
				}
				if err := b.tickets.Confirm(id); err == nil {
					t.Error("it was sent all the same")
				}
				b.requests("/placesmartorder", before)
			})
		})
	}
}

// A review that cannot be sent stops its own reads. That is no fault of the server, and
// the review does not say that the connection broke.
func TestABlockedReviewDoesNotBlameTheServer(t *testing.T) {
	for _, path := range []string{"/charges", "/margin"} {
		t.Run(strings.TrimPrefix(path, "/"), func(t *testing.T) {
			onBench(t, options{}, func(b *bench) {
				b.server.Inject(path, fakeoa.Slow(20*time.Second))
				id := b.tickets.Review(market130())
				b.wait(100 * time.Millisecond)
				b.requests(path, 1)
				b.server.SetMode(trade.ModeSandbox)
				b.wait(3 * time.Second)
				r := b.review()
				if r.ID != id || r.State != Blocked {
					t.Fatalf("got %+v", r)
				}
				if c := r.Cost; c.ChargesProblem != "" || c.MarginProblem != "" || c.Busy {
					t.Errorf("got %+v", c)
				}
			})
		})
	}
}

// Other orders do not keep a close back.
func TestCloseDoesNotWaitForOthers(t *testing.T) {
	for name, first := range map[string]Place{
		"the other side":   {buying(on(contract, market.ProductNRML, "65"))},
		"another product":  {buying(atMarket, selling, on(contract, market.ProductMIS, "65"))},
		"another contract": {buying(atMarket, selling, on(put, market.ProductNRML, "65"))},
	} {
		t.Run(name, func(t *testing.T) {
			onBench(t, options{}, func(b *bench) {
				held := b.own(contract, market.ProductNRML, trade.Buy, "130")
				b.server.Plan(fakeoa.NeverFilled())
				b.send(first)
				b.tickets.Review(Close{held})
				if r := b.review(); r.State != Ready {
					t.Errorf("got %+v", r)
				}
			})
		})
	}
}

// After an order that reduces, a full close waits until the position book shows it,
// and at least as long as the server keeps an old book.
func TestCloseAfterAReduction(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		held := b.own(contract, market.ProductNRML, trade.Buy, "130")
		first := b.send(Place{buying(atMarket, selling, on(contract, market.ProductNRML, "65"))})
		b.expect(first, Accepted, 0)
		id := b.tickets.Review(Close{held})
		if r := b.review(); r.State != Checking {
			t.Fatalf("got %+v", r)
		}
		b.wait(time.Second)
		if r := b.review(); r.State != Checking {
			t.Errorf("ready while the server can still use an old book: %+v", r)
		}
		b.wait(2 * time.Second)
		if r := b.review(); r.State != Ready {
			t.Fatalf("got %+v", r)
		}
		if err := b.tickets.Confirm(id); err != nil {
			t.Fatal(err)
		}
		b.wait(time.Second)
		if got := b.heldNow(); got != "0" {
			t.Errorf("%s are held", got)
		}
	})
}

// A report that is put away does not free the contract.
func TestDismissingDoesNotReleaseAnOrderThatWorks(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		held := b.own(contract, market.ProductNRML, trade.Buy, "130")
		b.server.Plan(fakeoa.NeverFilled())
		first := b.send(Close{held})
		b.wait(3 * time.Second)
		number := b.report(first).Result.OrderID
		b.tickets.Dismiss(first)
		if got := b.tickets.Snapshot().Reports; len(got) != 0 {
			t.Fatalf("reports: %+v", got)
		}
		b.tickets.Review(Close{held})
		b.wait(3 * time.Second)
		if r := b.review(); r.State != Blocked {
			t.Fatalf("got %+v", r)
		}
		b.server.Finish(trade.ModeLive, number)
		b.wait(5 * time.Second)
		b.server.TradeElsewhere(trade.ModeLive, contract, market.ProductNRML, trade.Buy, "65")
		b.wait(5 * time.Second)
		b.tickets.Review(Close{held})
		b.wait(time.Second)
		if r := b.review(); r.State != Ready {
			t.Errorf("got %+v", r)
		}
	})
}

// Dismissing an unknown one is the word of the trader that it was looked up.
func TestDismissingAnUnknownCloseReleasesTheContract(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		held := b.own(contract, market.ProductNRML, trade.Buy, "130")
		b.server.Inject("/placesmartorder", fakeoa.LostRequest())
		first := b.send(Close{held})
		b.tickets.Dismiss(first)
		if len(b.tickets.Snapshot().Reports) != 1 {
			t.Fatal("a report was removed while its outcome is looked for")
		}
		b.expect(first, Unknown, LookFor+time.Second)
		b.tickets.Dismiss(first)
		b.tickets.Review(Close{held})
		if r := b.review(); r.State != Ready {
			t.Errorf("got %+v", r)
		}
	})
}

// A book that lags for minutes must not keep a trader in a position for good.
func TestCloseAfterABookThatNeverCatchesUp(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		held := b.own(contract, market.ProductNRML, trade.Buy, "130")
		b.wait(5 * time.Minute)
		b.server.Behave(func(o *fakeoa.Behavior) { o.BookDelay = 4 * time.Minute })
		b.expect(b.send(Close{held}), Accepted, 0)
		b.tickets.Review(Close{held})
		b.wait(DetailsTime + time.Second)
		if r := b.review(); r.State != Blocked || !strings.Contains(r.Problems[0].Text, "position book") {
			t.Fatalf("got %+v", r)
		}
		b.wait(LookFor)
		b.tickets.Review(Close{held})
		b.wait(3 * time.Second)
		if r := b.review(); r.State != Ready || !slices.Contains(b.kinds(), WarnUnknownBefore) {
			t.Errorf("got %+v", r)
		}
	})
}

func TestCloseNamesTheOrdersThatStay(t *testing.T) {
	onBench(t, options{noOrders: true}, func(b *bench) {
		held := b.own(contract, market.ProductNRML, trade.Buy, "130")
		other := trade.New(trade.Config{BaseURL: b.server.BaseURL(), APIKey: fakeoa.Key, Strategy: "other", Dial: b.server.Dial})
		stop := buying(selling, priced(trade.PriceStopMarket, "0", "90"))
		stop.Mode = trade.ModeLive
		other.Place(b.Context(), stop)
		gtt := standing()
		gtt.Mode = trade.ModeLive
		other.PlaceGTT(b.Context(), gtt)

		b.tickets.Review(Close{held})
		if r := b.review(); r.State != Ready {
			t.Errorf("the close is held back by the order book: %+v", r)
		}
		b.wait(time.Second)
		r := b.review()
		if len(r.Warnings) != 1 || r.Warnings[0].Kind != WarnOrdersLeft || r.Warnings[0].Level != LevelWarning ||
			!strings.Contains(r.Warnings[0].Text, "SELL SL-M with trigger 90.00, a standing SELL with trigger 90.00") {
			t.Errorf("got %+v", r.Warnings)
		}
	})
}

// A position above the freeze quantity cannot be closed by one order.
func TestClosePiecesIsReviewed(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		held := b.ownTooMuch()
		b.tickets.Review(Close{held})
		if r := b.review(); r.State != Blocked || !strings.Contains(r.Problems[0].Text, "larger than one order may be") {
			t.Fatalf("got %+v", r)
		}
		split, ok := ClosePieces(held, b.desk.Snapshot().Instruments[contract])
		if !ok {
			t.Fatal("no pieces")
		}
		id := b.ready(split)
		if got := b.kinds(); got[0] != WarnOvershoot {
			t.Errorf("warnings: %v", got)
		}
		if err := b.tickets.Confirm(id); err != nil {
			t.Fatal(err)
		}
		b.wait(time.Second)
		if got := b.heldNow(); got != "0" {
			t.Errorf("%s are held", got)
		}
		if r := b.report(id); len(r.Legs) != 3 || !r.Legs[2].Quantity.Equal(d("65")) {
			t.Errorf("got %+v", r)
		}
	})
}

// The pieces have a fixed quantity, so they must fit the position as it is now.
func TestClosePiecesNeedsTheNewestPosition(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		held := b.ownTooMuch()
		split, _ := ClosePieces(held, b.desk.Snapshot().Instruments[contract])
		old := b.desk.Snapshot().Positions
		b.desk.show(func(s *desk.Snapshot) { s.Positions = old })
		b.server.TradeElsewhere(trade.ModeLive, contract, market.ProductNRML, trade.Sell, "65")
		b.tickets.Review(split)
		if r := b.review(); r.State != Checking {
			t.Errorf("got %+v", r)
		}
		b.wait(2 * LookEvery)
		if r := b.review(); r.State != Blocked || !strings.Contains(r.Problems[0].Text, "changed") {
			t.Errorf("got %+v", r)
		}
	})
}

// Between the last look and the confirmation the position can still change, so it is
// read once more directly before the pieces go out.
func TestClosePiecesLooksOnceMore(t *testing.T) {
	for name, change := range map[string]func(b *bench){
		"it is smaller": func(b *bench) {
			b.server.TradeElsewhere(trade.ModeLive, contract, market.ProductNRML, trade.Sell, "65")
		},
		"it cannot be read": func(b *bench) { b.server.Refuse("/positionbook", 500, "no") },
	} {
		t.Run(name, func(t *testing.T) {
			onBench(t, options{}, func(b *bench) {
				held := b.ownTooMuch()
				split, _ := ClosePieces(held, b.desk.Snapshot().Instruments[contract])
				id := b.ready(split)
				change(b)
				if err := b.tickets.Confirm(id); err != nil {
					t.Fatal(err)
				}
				r := b.expect(id, NotSent, time.Second)
				if !strings.Contains(r.Text, "Not placed: ") {
					t.Errorf("got %q", r.Text)
				}
				b.requests("/splitorder", 0)
			})
		})
	}
}

func TestCloseOfACoinSellsAll(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		held := b.own(coin, market.ProductCNC, trade.Buy, "0.5")
		b.server.TradeElsewhere(trade.ModeLive, stock, market.ProductMIS, trade.Buy, "1")
		id := b.tickets.Review(Close{held})
		b.wait(time.Second)
		if r := b.review(); r.State != Ready || !slices.Contains(b.kinds(), WarnSellAll) {
			t.Fatalf("got %+v", r)
		}
		if err := b.tickets.Confirm(id); err == nil {
			t.Error("it was sent without a word about the whole balance")
		}
	})
}

// An order that was placed in the other mode is there when the trader looks at that
// mode, so it counts for a close there.
func TestCloseThinksOfAnOrderPlacedInTheWrongMode(t *testing.T) {
	onBench(t, options{mode: trade.ModeSandbox}, func(b *bench) {
		id := b.ready(Place{buying(atMarket, selling, on(contract, market.ProductNRML, "65"))})
		b.server.Plan(fakeoa.NeverFilled())
		b.server.SetMode(trade.ModeLive)
		if err := b.tickets.Confirm(id); err != nil {
			t.Fatal(err)
		}
		r := b.expect(id, WrongMode, time.Second)
		b.wait(2 * time.Second) // the desk sees the other mode
		held := b.own(contract, market.ProductNRML, trade.Buy, "130")
		for range 2 { // with its report, and without
			b.tickets.Review(Close{held})
			b.wait(3 * time.Second)
			if got := b.review(); got.State != Blocked || !strings.Contains(got.Problems[0].Text, r.Result.OrderID) {
				t.Errorf("got %+v", got)
			}
			b.tickets.Dismiss(id)
		}
	})
}

// The review shows the position as it is, also when it turns around.
func TestCloseShowsTheNewestPosition(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		held := b.own(contract, market.ProductNRML, trade.Buy, "65")
		id := b.ready(Close{held})
		b.server.TradeElsewhere(trade.ModeLive, contract, market.ProductNRML, trade.Sell, "195")
		b.wait(1500 * time.Millisecond)
		r := b.review()
		if got := r.Request.(Close).Position.Quantity.Decimal; !got.Equal(d("-130")) {
			t.Fatalf("the review shows %s", got)
		}
		if time.Since(r.ChangedAt) > 1500*time.Millisecond {
			t.Error("the guard time did not start again")
		}
		b.wait(GuardTime)
		if err := b.tickets.Confirm(id); err != nil {
			t.Fatal(err)
		}
		b.wait(time.Second)
		if got := b.server.Requests("/placesmartorder"); len(got) != 1 || got[0].Body["action"] != "BUY" {
			t.Errorf("sent %+v", got)
		}
		if got := b.heldNow(); got != "0" {
			t.Errorf("%s are held", got)
		}
	})
}

// An order that has just ended must not block a close because the last read of the
// order book still shows it open.
func TestCloseReadsTheOrderBookBeforeItIsBlocked(t *testing.T) {
	onBench(t, options{noOrders: true}, func(b *bench) {
		held := b.own(contract, market.ProductNRML, trade.Buy, "130")
		b.server.Plan(fakeoa.NeverFilled())
		id := b.send(Place{buying(atMarket, selling, on(contract, market.ProductNRML, "65"))})
		b.wait(5 * time.Second)
		if got := b.report(id).Orders[0].Row.Status; got != trade.OrderOpen {
			t.Fatalf("the order has the status %d", got)
		}
		b.server.Finish(trade.ModeLive, b.report(id).Result.OrderID)
		b.tickets.Review(Close{held})
		if r := b.review(); r.State != Checking {
			t.Errorf("got %+v", r)
		}
		b.wait(6 * time.Second)
		if r := b.review(); r.State != Ready {
			t.Errorf("got %+v", r)
		}
	})
}
