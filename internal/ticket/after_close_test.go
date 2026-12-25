package ticket

import (
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// Out of a position and back in with the same size, faster than anybody has read the
// position book: the next close has to work.
func TestCloseAfterGoingBackIn(t *testing.T) {
	for name, back := range map[string]func(b *bench){
		"from another program": func(b *bench) {
			b.server.TradeElsewhere(trade.ModeLive, contract, market.ProductNRML, trade.Buy, "130")
		},
		"from here": func(b *bench) { b.send(market130()) },
	} {
		for books, noOrders := range map[string]bool{"the desk reads the order book": false, "the desk does not": true} {
			t.Run(name+", "+books, func(t *testing.T) {
				onBench(t, options{noOrders: noOrders}, func(b *bench) {
					held := b.own(contract, market.ProductNRML, trade.Buy, "130")
					b.expect(b.send(Close{held}), Accepted, 0)
					b.wait(300 * time.Millisecond)
					back(b)
					held = b.position(contract, market.ProductNRML)
					if held.Quantity.Decimal.String() != "130" {
						t.Fatalf("%s are held", held.Quantity.Decimal)
					}
					b.tickets.Review(Close{held})
					b.wait(5 * time.Second)
					if r := b.review(); r.State != Ready {
						t.Fatalf("got %+v", r)
					}
					if err := b.tickets.Confirm(b.review().ID); err != nil {
						t.Fatal(err)
					}
					b.wait(time.Second)
					if got := b.heldNow(); got != "0" {
						t.Errorf("%s are held", got)
					}
					b.requests("/placesmartorder", 2)
				})
			})
		}
	}
}

// Nothing explains the old size but a book that runs behind, so the reason says that.
func TestABookThatRunsBehindIsNamed(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		held := b.own(contract, market.ProductNRML, trade.Buy, "130")
		b.wait(2 * time.Minute)
		b.server.Behave(func(o *fakeoa.Behavior) { o.BookDelay = 90 * time.Second })
		number := b.expect(b.send(Close{held}), Accepted, 0).Result.OrderID
		b.tickets.Review(Close{held})
		b.wait(DetailsTime + time.Second)
		r := b.review()
		if r.State != Blocked || len(r.Problems) != 1 {
			t.Fatalf("got %+v", r)
		}
		want := "the position book still shows the size from before order " + number + ", so a close could open a new position. If you do hold it, send a SELL from the ticket"
		if p := r.Problems[0]; p.Text != want || !p.Private || p.Hidden == "" || strings.Contains(p.Hidden, number) {
			t.Errorf("got %+v", p)
		}
		b.requests("/placesmartorder", 1)
	})
}

// What other orders traded counts only when the order book is really there and says it.
func TestWhatOthersTraded(t *testing.T) {
	now := time.Now()
	row := func(id string, side trade.Side, status trade.OrderStatus, filled string) trade.OrderRow {
		o := trade.OrderRow{Order: trade.Order{ID: id, Ref: contract, Product: market.ProductNRML, Side: side, Quantity: d("130"), Status: status}}
		if filled != "" {
			o.Filled = n(filled)
		}
		return o
	}
	own := row("1", trade.Sell, trade.OrderComplete, "130")
	before := []trade.OrderRow{own, row("0", trade.Buy, trade.OrderComplete, "130")}
	for name, tt := range map[string]struct {
		later []trade.OrderRow
		want  string
	}{
		"nothing":                         {before, "0"},
		"a buy":                           {append([]trade.OrderRow{row("2", trade.Buy, trade.OrderComplete, "130")}, before...), "130"},
		"a buy, only its state":           {append([]trade.OrderRow{row("2", trade.Buy, trade.OrderComplete, "")}, before...), "130"},
		"a part of a buy":                 {append([]trade.OrderRow{row("2", trade.Buy, trade.OrderOpen, "65")}, before...), "65"},
		"a sell":                          {append([]trade.OrderRow{row("2", trade.Sell, trade.OrderCancelled, "65")}, before...), "-65"},
		"an order that does not say":      {append([]trade.OrderRow{row("2", trade.Buy, trade.OrderOpen, "")}, before...), ""},
		"a book without the order itself": {[]trade.OrderRow{row("2", trade.Buy, trade.OrderComplete, "130")}, "0"},
		"an empty book":                   {nil, "0"},
		"a buy of something else":         {append([]trade.OrderRow{{Order: trade.Order{ID: "2", Ref: put, Product: market.ProductNRML, Side: trade.Buy, Quantity: d("65"), Status: trade.OrderComplete}}}, before...), "0"},
		"a buy in another product":        {append([]trade.OrderRow{{Order: trade.Order{ID: "2", Ref: contract, Product: market.ProductMIS, Side: trade.Buy, Quantity: d("65"), Status: trade.OrderComplete}}}, before...), "0"},
	} {
		t.Run(name, func(t *testing.T) {
			o := &sentOrder{Sought: Sought{Ref: contract, Side: trade.Sell, Product: market.ProductNRML}, state: Accepted, id: "1", full: true, search: search{since: now}}
			o.saw([]trade.OrderRow{row("2", trade.Buy, trade.OrderComplete, "9999"), own}, now.Add(-time.Second), now) // from before the answer
			o.saw(before, now.Add(time.Second), now.Add(time.Second))
			o.saw(tt.later, now.Add(3*time.Second), now.Add(3*time.Second))
			got := ""
			if o.others.Valid {
				got = o.others.Decimal.String()
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

// After a close, orders for the same contract that are still open can open a new
// position. The report counts them.
func TestAReportCountsWhatIsLeftOpen(t *testing.T) {
	rest := func(b *bench) {
		stop := buying(selling, priced(trade.PriceStopMarket, "0", "90"))
		stop.Mode = trade.ModeLive
		b.elsewhere().Place(b.Context(), stop)
		gtt := standing()
		gtt.Mode = trade.ModeLive
		b.elsewhere().PlaceGTT(b.Context(), gtt)
		other := buying(on(put, market.ProductNRML, "65"), selling, priced(trade.PriceStopMarket, "0", "50"))
		other.Mode = trade.ModeLive
		b.elsewhere().Place(b.Context(), other)
	}
	const words = "2 orders on this contract are still open and can open a new position."
	for _, noOrders := range []bool{false, true} {
		onBench(t, options{noOrders: noOrders}, func(b *bench) {
			held := b.own(contract, market.ProductNRML, trade.Buy, "130")
			rest(b)
			id := b.ready(Close{held})
			before := len(b.server.Requests("/cancelorder"))
			if err := b.tickets.Confirm(id); err != nil {
				t.Fatal(err)
			}
			b.wait(5 * time.Second)
			r := b.report(id)
			if r.State != Accepted || r.Left != 2 || !strings.Contains(r.Text, words) {
				t.Errorf("got %d left, %q", r.Left, r.Text)
			}
			if got := (&Snapshot{Reports: []Report{r}}).Redacted().Reports[0]; got.Left != 2 || strings.Contains(got.Text, "2") {
				t.Errorf("with the privacy switch on: %+v", got)
			}
			if after := len(b.server.Requests("/cancelorder")) + len(b.server.Requests("/cancelgttorder")); after != before {
				t.Error("something was cancelled by itself")
			}
		})
	}
	t.Run("closed in pieces", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			held := b.ownTooMuch()
			rest(b)
			split, ok := ClosePieces(held, b.desk.Snapshot().Instruments[contract])
			if !ok {
				t.Fatal("no pieces")
			}
			id := b.send(split)
			b.wait(5 * time.Second)
			if r := b.report(id); r.Left != 2 || !strings.Contains(r.Text, words) {
				t.Errorf("got %d left, %q", r.Left, r.Text)
			}
		})
	})
	t.Run("one, which then ends", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			held := b.own(contract, market.ProductNRML, trade.Buy, "130")
			stop := buying(selling, priced(trade.PriceStopMarket, "0", "90"))
			stop.Mode = trade.ModeLive
			number := b.elsewhere().Place(b.Context(), stop).OrderID
			id := b.send(Close{held})
			b.wait(5 * time.Second)
			if r := b.report(id); r.Left != 1 || !strings.Contains(r.Text, "1 order on this contract is still open and can open a new position.") {
				t.Errorf("got %d left, %q", r.Left, r.Text)
			}
			b.server.Expire(trade.ModeLive, number)
			b.wait(5 * time.Second)
			if r := b.report(id); r.Left != 0 || strings.Contains(r.Text, "still open") {
				t.Errorf("got %d left, %q", r.Left, r.Text)
			}
		})
	})
	t.Run("and then the mode changes", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			held := b.own(contract, market.ProductNRML, trade.Buy, "130")
			rest(b)
			id := b.send(Close{held})
			b.wait(5 * time.Second)
			b.server.SetMode(trade.ModeSandbox)
			b.desk.show(func(s *desk.Snapshot) {
				s.Server.Mode, s.Server.ModeAt = trade.ModeSandbox, time.Now()
				s.Server.ModeChanges += 2
			})
			b.wait(time.Second)
			if r := b.report(id); r.Left != 2 || strings.Contains(r.Text, words) ||
				!strings.Contains(r.Text, "2 orders on this contract were still open in LIVE when they were last read, and can open a new position there.") {
				t.Errorf("got %d left, %q", r.Left, r.Text)
			}
		})
	})
	t.Run("a new order after the close", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			held := b.own(contract, market.ProductNRML, trade.Buy, "130")
			id := b.send(Close{held})
			b.wait(5 * time.Second)
			b.server.Plan(fakeoa.NeverFilled())
			b.send(Place{buying()})
			b.send(PlaceGTT{standing()})
			b.wait(20 * time.Second)
			if r := b.report(id); r.Left != 0 || strings.Contains(r.Text, "still open") {
				t.Errorf("a new order counts as left over: %d, %q", r.Left, r.Text)
			}
		})
	})
	t.Run("a pair is one order", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			held := b.own(contract, market.ProductNRML, trade.Buy, "130")
			pair := standing(two)
			pair.Mode = trade.ModeLive
			b.elsewhere().PlaceGTT(b.Context(), pair)
			id := b.send(Close{held})
			b.wait(5 * time.Second)
			if r := b.report(id); r.Left != 1 {
				t.Errorf("got %d left, %q", r.Left, r.Text)
			}
		})
	})
	t.Run("an order book that comes back empty", func(t *testing.T) {
		onBench(t, options{noOrders: true}, func(b *bench) {
			held := b.own(contract, market.ProductNRML, trade.Buy, "130")
			rest(b)
			id := b.send(Close{held})
			b.wait(5 * time.Second)
			b.server.Behave(func(o *fakeoa.Behavior) { o.Shapes.BlankOrders = true })
			b.send(Place{buying(on(stock, market.ProductMIS, "1"), atMarket)}) // reads the order book
			b.wait(5 * time.Second)
			if r := b.report(id); r.Left != 2 {
				t.Errorf("got %d left, %q", r.Left, r.Text)
			}
		})
	})
	t.Run("the position is not closed", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			held := b.own(contract, market.ProductNRML, trade.Buy, "130")
			rest(b)
			b.server.Plan(fakeoa.Plan{Delay: time.Second, Reject: "no buyers"})
			id := b.send(Close{held})
			b.wait(5 * time.Second)
			if r := b.report(id); r.State != Refused || r.Left != 0 {
				t.Errorf("got %+v", r)
			}
		})
	})
}
