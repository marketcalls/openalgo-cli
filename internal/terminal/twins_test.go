package terminal

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/alert"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// Two exchanges can list contracts with the same symbols. The symbol alone then says
// neither what an order is about nor what a row is.

// A leg of one exchange must not take the place of the leg of another: what is left
// would be half of a spread.
func TestBasketWithTwins(t *testing.T) {
	metals, others := basketLeg(fakeoa.MetalsCall, trade.Buy, "30"), basketLeg(fakeoa.OthersCall, trade.Sell, "5")
	h, p := basketHand(t, metals, others)
	if len(p.legs) != 1 || p.legs[0].Ref != fakeoa.MetalsCall || p.legs[0].Side != trade.Buy {
		t.Errorf("the basket has %+v", p.legs)
	}
	wants(t, strings.Join(strings.Fields(h.view()), " "), fakeoa.OthersCall.Name()+" was not added", fakeoa.MetalsCall.Name(), "two baskets")
	if p.Selected(h.f) != fakeoa.MetalsCall {
		t.Errorf("%v is selected", p.Selected(h.f))
	}

	// The same contract once more still replaces its leg.
	metals.Quantity = dec("60")
	p.Take(h.host, h.f, ticket.Place{Order: metals})
	if len(p.legs) != 1 || !p.legs[0].Quantity.Equal(dec("60")) {
		t.Errorf("the basket has %+v", p.legs)
	}
	h.host.calls = nil
	p.Take(h.host, h.f, ticket.Place{Order: basketLeg(fakeoa.TwinOthers, trade.Buy, "5")})
	if said := strings.Join(h.host.calls, " "); !strings.Contains(said, fakeoa.TwinOthers.Name()+" is in the basket") {
		t.Errorf("it says %q", said)
	}
}

// Every table from which an order can be sent, changed, cancelled or closed names the
// exchange, and still does so in a narrow pane when two rows differ in nothing else.
func TestTablesTellTwinsApart(t *testing.T) {
	both := []market.Ref{fakeoa.MetalsCall, fakeoa.OthersCall}
	fill := func(f *Frame, refs ...market.Ref) {
		f.Desk.Positions.Rows, f.Desk.Orders.Rows, f.Desk.GTTs.Rows, f.Desk.Trades.Rows, f.Desk.Holdings.Book.Rows, f.Alerts.Alerts = nil, nil, nil, nil, nil, nil
		for i, ref := range refs {
			id := fmt.Sprint(i)
			f.Desk.Positions.Rows = append(f.Desk.Positions.Rows, desk.Position{Key: uint64(i), Instrument: sheetInstrument(*f, ref), Position: trade.Position{Ref: ref, Product: market.ProductNRML, Quantity: null("30")}})
			f.Desk.Orders.Rows = append(f.Desk.Orders.Rows, orderRow(id, "11:30:00", ref, trade.Buy, trade.OrderOpen))
			f.Desk.GTTs.Rows = append(f.Desk.GTTs.Rows, trade.GTT{ID: id, Ref: ref, Status: "active", Active: true})
			f.Desk.Trades.Rows = append(f.Desk.Trades.Rows, trade.TradeRow{Trade: trade.Trade{Ref: ref, Product: market.ProductNRML, Side: trade.Buy, Quantity: dec("30"), Price: dec("2500")}})
			f.Desk.Holdings.Book.Rows = append(f.Desk.Holdings.Book.Rows, trade.Holding{Ref: ref, Quantity: null("30")})
			f.Alerts.Alerts = append(f.Alerts.Alerts, alert.Alert{ID: id, Ref: ref, Direction: alert.Rises, Level: dec("2600"), State: alert.Waiting})
		}
		f.Prefs.Watchlists[0].Symbols, f.Prefs.Watchlists[0].Sort = refs, prefs.SortOwn
	}
	for _, id := range []PanelID{PanelPositions, PanelOrders, PanelGTTs, PanelTrades, PanelHoldings, PanelAlerts, PanelWatchlist} {
		t.Run(string(id), func(t *testing.T) {
			wide := sampleFrame(180, 20, false)
			fill(&wide, fakeoa.OthersCall)
			wants(t, newHand(t, panelOf(t, id), wide).view(), fakeoa.OthersCall.Symbol, fakeoa.OthersCall.Exchange)

			narrow := sampleFrame(56, 20, false)
			fill(&narrow, both...)
			view := newHand(t, panelOf(t, id), narrow).view()
			for _, ref := range both {
				if !strings.Contains(view, " "+ref.Exchange+" ") {
					t.Errorf("nothing tells which row is of %s:\n%s", ref.Exchange, view)
				}
			}
		})
	}
	h, _ := basketHand(t, basketLeg(fakeoa.OthersCall, trade.Buy, "5"))
	h.f.Width = 110
	wants(t, h.view(), fakeoa.OthersCall.Symbol, " "+fakeoa.OthersCall.Exchange+" ")
}

// An order of the same name on the other exchange is not what a close has left open.
func TestNoticeOfOrdersLeftWithTwins(t *testing.T) {
	for _, private := range []bool{false, true} {
		inRig(t, 200, 40, func(f *Frame) {
			f.Prefs.Private, f.Alerts.Alerts = private, nil
			f.Desk.Orders.Rows = []trade.OrderRow{{Order: trade.Order{ID: "1", Ref: fakeoa.OthersCall, Status: trade.OrderOpen}}}
			f.Desk.GTTs.Rows = []trade.GTT{{ID: "2", Ref: fakeoa.MetalsCall, Active: true}}
			f.Tickets.Reports = []ticket.Report{{
				ID: 3, Request: ticket.Close{Position: trade.Position{Ref: fakeoa.MetalsCall}}, Line: "close", State: ticket.Accepted, Left: 1,
			}}
		}, func(r *rig) {
			r.wait(time.Minute)
			r.m.said, r.m.dirty = said{}, true
			want := "1 order is still open on " + fakeoa.MetalsCall.Name() + " after the close. Press 6 to see it."
			if got := r.said(); !strings.Contains(got, want) {
				t.Errorf("private %t: it says %q, want %q", private, got, want)
			}
		})
	}
}

// From the search to the chain of one exchange, on to that of the other, and from
// there to a leg and an order: all of it is about the exchange that was chosen last.
func TestFromTheChainOfATwin(t *testing.T) {
	onServerOf(t, append(fakeoa.Contracts(), fakeoa.Twins()...), 200, 60, func(l *live) {
		choose := func(ref market.Ref) {
			t.Helper()
			l.tap("2", "u")
			l.enter(ref.Symbol)
			l.wait(2 * time.Second)
			for range 20 {
				if strings.Contains(selectedFound(l.screen()), " "+ref.Exchange+" ") {
					break
				}
				l.tap("down")
			}
			l.tap("enter")
			l.wait(3 * time.Second)
			if got := l.m.cfg.Prefs.Get().Chain.Underlying; got != ref {
				t.Fatalf("the chain is of %v, want %v\n%s", got, ref, l.screen())
			}
		}
		choose(fakeoa.TwinMetals)
		l.has(fakeoa.TwinMetals.Name()+"  29JAN27", "1,25,650.0", "1,25,500*|")
		l.tap("L")
		l.tap("down", "e") // another strike and expiry than the first
		l.wait(2 * time.Second)
		l.has("25FEB27")

		choose(fakeoa.TwinOthers)
		l.has(fakeoa.TwinOthers.Name()+"  29JAN27", "1,61,600", "1,61,500*|", "SILVER29JAN27161500CE")
		l.has("NCO:SILVER05MAR27FUT") // the chart beside it
		l.hasNot("25FEB27", "1,25,650", "1,25,000", "MCX:SILVER05MAR27FUT")

		// The call that both have: the leg is refused, and the order goes to this exchange.
		l.tap("up", "up", "l")
		if said := l.said(); !strings.Contains(said, fakeoa.OthersCall.Name()+" was not added") {
			t.Errorf("it says %q\n%s", said, l.screen())
		}
		l.tap("b")
		l.wait(2 * time.Second)
		l.has("New BUY order", fakeoa.OthersCall.Symbol+"   "+fakeoa.OthersCall.Exchange)
		l.tap("enter")
		l.confirm("Send this order?", "BUY   5  "+fakeoa.OthersCall.Symbol, fakeoa.OthersCall.Exchange)
		if sent := l.server.Requests("/placeorder"); len(sent) != 1 || sent[0].Body["exchange"] != fakeoa.OthersCall.Exchange {
			t.Errorf("sent was %+v", sent)
		}
	})
}

// Of two positions with the same symbol and product, the selected one is closed, also on
// a small screen.
func TestCloseOneOfTwoTwins(t *testing.T) {
	for _, ref := range []market.Ref{fakeoa.MetalsCall, fakeoa.OthersCall} {
		onServerOf(t, append(fakeoa.Contracts(), fakeoa.Twins()...), 80, 24, func(l *live) {
			l.server.Behave(func(b *fakeoa.Behavior) { b.Plan = fakeoa.Plan{Price: dec("2000")} })
			l.server.TradeElsewhere(trade.ModeLive, fakeoa.MetalsCall, market.ProductNRML, trade.Buy, "30")
			l.server.TradeElsewhere(trade.ModeLive, fakeoa.OthersCall, market.ProductNRML, trade.Buy, "5")
			l.tap("3")
			l.wait(4 * time.Second)
			for range 5 {
				if strings.Contains(selectedLine(l.screen()), " "+ref.Exchange) {
					break
				}
				l.tap("down")
			}
			if row := selectedLine(l.screen()); !strings.Contains(row, ref.Symbol) || !strings.Contains(row, ref.Exchange) {
				t.Fatalf("the row of %s cannot be found:\n%s", ref.Name(), l.screen())
			}
			l.tap("c")
			l.confirm("Close this whole position?", ref.Exchange)
			want := map[market.Ref]string{fakeoa.MetalsCall: "30", fakeoa.OthersCall: "5"}
			want[ref] = "0"
			for held, quantity := range want {
				l.held(held, market.ProductNRML, quantity)
			}
		})
	}
}

// selectedLine is the row of a table with the mark.
func selectedLine(screen string) string {
	for _, line := range strings.Split(screen, "\n") {
		if _, row, ok := strings.Cut(line, "> "); ok {
			return row
		}
	}
	return ""
}

// selectedFound is the selected row of the search.
func selectedFound(screen string) string {
	for _, line := range strings.Split(screen, "\n") {
		if _, row, ok := strings.Cut(line, "> "); ok && strings.Contains(row, "option") {
			return row
		}
	}
	return ""
}
