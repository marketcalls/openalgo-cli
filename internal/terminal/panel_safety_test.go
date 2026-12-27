package terminal

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/alert"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// The tests of this file use the panels in the whole program, with the keys, pastes
// and mouse messages of a real terminal.

// busy fills a frame with a day of trading.
func busy(f *Frame) {
	withChain(f)
	row := func(id, clock string, ref market.Ref, side trade.Side, kind trade.PriceType, status trade.OrderStatus, text string) trade.OrderRow {
		return trade.OrderRow{Order: trade.Order{
			ID: id, Ref: ref, Product: market.ProductNRML, Side: side, PriceType: kind, Status: status, StatusText: text, Quantity: dec("130"),
		}, Time: clock}
	}
	open := row("26122400017", "11:29:10", sampleCall, trade.Buy, trade.PriceLimit, trade.OrderOpen, "open")
	open.Price, open.Filled = dec("99.5"), null("65")
	stop := row("26122400015", "11:20:41", samplePut, trade.Sell, trade.PriceStopMarket, trade.OrderOpen, "trigger pending")
	stop.Trigger = dec("75")
	done := row("26122400012", "10:58:03", samplePut, trade.Buy, trade.PriceMarket, trade.OrderComplete, "complete")
	done.Filled, done.AveragePrice = null("130"), dec("81.35")
	rejected := row("26122400009", "10:12:55", sampleStock, trade.Buy, trade.PriceLimit, trade.OrderRejected, "rejected")
	rejected.Price, rejected.Reason = dec("1490"), "the margin is too small"
	f.Desk.Orders = desk.Orders{Read: desk.Read{At: sampleTime}, Mode: trade.ModeLive, Rows: []trade.OrderRow{open, stop, done, rejected}}
	f.Desk.Trades.Rows = []trade.TradeRow{
		{Trade: trade.Trade{OrderID: "26122400012", Ref: samplePut, Product: market.ProductNRML, Side: trade.Buy, Quantity: dec("130"), Price: dec("81.35")}, Time: "10:58:03"},
	}
	f.Desk.Positions.Rows[0].Quantity = null("65")
	sent := trade.OrderResult{SentAt: sampleTime.Add(-time.Minute)}
	call := ticket.Place{Order: trade.NewOrder{Ref: sampleCall}}
	f.Tickets.Reports = []ticket.Report{
		{ID: 5, Request: call, Line: "BUY 130 NIFTY29DEC2624500CE at 99.50", Mode: trade.ModeLive, State: ticket.Accepted, Result: trade.OrderResult{OrderID: "26122400017", SentAt: sampleTime.Add(-time.Minute)}},
		{ID: 4, Request: call, Line: "SELL 65 NIFTY29DEC2624500CE at the market", Mode: trade.ModeLive, State: ticket.Unknown, Result: sent},
		{ID: 3, Request: call, Line: "BUY 40 ABC at 1,490.00", Mode: trade.ModeLive, State: ticket.Queued, Result: sent, Text: "Not placed. It waits for approval in OpenAlgo and will run in the mode OpenAlgo is in when it is approved, LIVE included."},
	}
	pair := trade.GTT{ID: "31", Status: "active", Active: true, Ref: sampleStock, Kind: trade.GTTPair, Triggers: []decimal.Decimal{dec("1400"), dec("1600")}, LastPrice: dec("1500"), Expires: "2027-12-24"}
	for _, price := range []string{"1399", "1599"} {
		pair.Legs = append(pair.Legs, trade.GTTLeg{Side: trade.Sell, Quantity: dec("40"), Price: dec(price), PriceType: trade.PriceLimit, Product: market.ProductCNC})
	}
	f.Desk.GTTs.Rows[0].Legs[0].Quantity = dec("40")
	f.Desk.GTTs.Rows = append(f.Desk.GTTs.Rows, pair)
	numbered(f.Desk)
	f.Desk.Strategies = strategyFrame(1, 1).Desk.Strategies
	f.Desk.Strategies.Events = []trade.StrategyEvent{{ID: 1, At: sampleTime, Severity: "warn", Message: "stop loss hit: last price 172.8 is at or above the stop 172.35"}}
	f.Alerts.Alerts = append(f.Alerts.Alerts, alert.Alert{ID: "a3", Ref: sampleCall, Direction: alert.Crosses, Level: dec("120"), State: alert.Waiting, Silent: true})
}

// legs puts two legs into the basket of the program.
func (r *rig) legs() {
	for _, ref := range []market.Ref{sampleCall, samplePut} {
		r.m.AddLeg(ticket.Place{Order: basketLeg(ref, trade.Sell, "130")})
	}
}

// TestScreens keeps pictures of the workspaces and forms for trading, as they are in
// a small, a usual and a large window.
func TestScreens(t *testing.T) {
	order := ticket.Place{Order: trade.NewOrder{Ref: sampleCall, Side: trade.Buy}}
	for _, size := range windows {
		inRig(t, size[0], size[1], busy, func(r *rig) {
			r.legs()
			picture := func(what string) {
				r.m.now = sampleTime
				r.m.dirty = true
				r.m.View()
				golden(t, fmt.Sprintf("trade-%s-%dx%d", what, size[0], size[1]), ansi.Strip(r.m.page))
			}
			show := func(id PanelID, what string) {
				r.m.Show(id)
				picture(what)
			}
			show(PanelChain, "chain")
			r.do(func() { r.host.frame.Prefs.Chain.Greeks = true })
			picture("chain-greeks")
			show(PanelBasket, "basket")
			show(PanelOrders, "orders")
			show(PanelReports, "reports")
			show(PanelGTTs, "standing")
			show(PanelAlerts, "alerts")
			show(PanelStrategies, "strategies")
			show(PanelOrders, "orders")
			r.m.Ticket(order)
			picture("ticket")
			r.m.Close()
			r.m.Review(order)
			picture("review")
			r.m.Close()
			r.m.overlay(PanelAlert).symbol = sampleStock
			picture("alert")
		})
	}
}

// What only the review may do cannot be reached by any other key, click, paste or
// turn of the wheel, whatever came before. Each round is a trader who hits everything.
func TestNothingButTheReviewSends(t *testing.T) {
	var keys []string
	for _, spec := range Specs() {
		for _, action := range spec.New().Actions() {
			keys = append(keys, action.Keys...)
		}
	}
	for _, global := range Globals() {
		if global.ID != GlobalQuit && global.ID != GlobalLeave {
			keys = append(keys, global.Keys...)
		}
	}
	for i := range Workspaces() {
		keys = append(keys, Workspaces()[i].Key)
	}
	keys = append(keys, "0", "5", ".", "backspace", "delete")
	slices.Sort(keys)
	keys = slices.Compact(keys)
	keys = slices.DeleteFunc(keys, func(key string) bool { return key == "space" }) // the test cannot spell it
	for range 8 {                                                                   // the two that matter most
		keys = append(keys, "enter", "esc")
	}

	reached := map[string]bool{}
	for seed := range uint64(8) {
		change := func(f *Frame) {
			busy(f)
			f.Desk.Server.Mode = []trade.Mode{trade.ModeLive, trade.ModeSandbox}[seed%2]
			if seed > 3 { // a cancel all is under way, and the next one is in the review
				f.Tickets.Reports = append(f.Tickets.Reports, halfway())
				f.Tickets.Review.Request, f.Tickets.Review.Mode = ticket.CancelAll{Orders: restingOrders()}, f.Desk.Server.Mode
			}
			if seed > 5 { // the same with a close all
				f.Tickets.Reports[len(f.Tickets.Reports)-1] = closingNow()
				f.Tickets.Review.Request = ticket.CloseAll{Positions: openPositions()}
			}
		}
		inRig(t, 120, 40, change, func(r *rig) {
			r.legs()
			random := rand.New(rand.NewPCG(seed, 1)) //nolint:gosec // it only picks keys
			for step := range 500 {
				if seed > 3 && step%50 == 0 {
					pane, key := PanelOrders, "X"
					if seed > 5 {
						pane, key = PanelPositions, "C"
					}
					r.do(func() { r.m.Show(pane) })
					r.wait(time.Second)
					r.tap(key)
				}
				before, inReview := r.called(confirmCall)+r.called(switchCall), r.open() == PanelReview || r.open() == PanelSwitch
				reached["the switch"] = reached["the switch"] || r.open() == PanelSwitch
				key, what := "", ""
				switch n := random.IntN(10); {
				case n < 7:
					key = keys[random.IntN(len(keys))]
					if inReview && key == "enter" {
						continue // that is the one press that may send
					}
					what = "the key " + key
					r.send(keyMsg(key))
				case n < 8:
					what = "a paste"
					r.send(tea.PasteStartMsg{})
					r.send(tea.PasteMsg{Content: "y\r\n15\ny\r"})
					r.send(tea.PasteEndMsg{})
				case n < 9:
					what = "a click"
					r.send(tea.MouseClickMsg{X: random.IntN(120), Y: random.IntN(40), Button: tea.MouseLeft})
				default:
					what = "the wheel"
					r.send(tea.MouseWheelMsg{X: random.IntN(120), Y: random.IntN(40), Button: tea.MouseWheelDown})
				}
				r.wait(time.Duration(random.IntN(400)) * time.Millisecond)
				if left := r.m.left.Load(); left != nil { // for the scalper, and back again
					reached["the scalper"] = true
					r.launch(120, 40, Config{Kept: left.Kept, LastKey: left.Key}, Specs())
				}
				if r.called(confirmCall)+r.called(switchCall) != before {
					t.Fatalf("seed %d, step %d: %s sent an order or switched the mode", seed, step, what)
				}
			}
			for _, call := range r.host.calls {
				if request, ok := strings.CutPrefix(call, "tickets.review "); ok {
					reached[request[:min(len(request), 14)]] = true // enough to tell the kinds apart
				}
			}
		})
	}
	if len(reached) < 5 || !reached["the switch"] || !reached["the scalper"] || !reached["{Orders:[] Mor"] {
		t.Errorf("it came only to %v, so it proves little", reached)
	}
}

// Every way to a request ends in a review, and one press of Enter there sends it once.
func TestEveryRequestIsReviewedAndSentOnce(t *testing.T) {
	for _, test := range []struct {
		name string
		at   PanelID
		keys []string
		want string
	}{
		{"cancel an order", PanelOrders, []string{"x"}, "tickets.review {Order:{Order:{ID:26122400017"},
		{"cancel all orders", PanelOrders, []string{"X"}, "tickets.review {Orders:[] More:0}"},
		{"change an order", PanelOrders, []string{"m", "9", "8", "enter"}, "tickets.review {Was:{Order:{ID:26122400017"},
		{"cancel a standing order", PanelGTTs, []string{"x"}, "tickets.review {Was:{ID:secret-trigger"},
		{"a basket", PanelBasket, []string{"enter"}, "tickets.review {Legs:"},
		{"stop a run", PanelStrategies, []string{"X"}, "tickets.review {Strategy:{ID:7"},
		{"start a run", PanelStrategies, []string{"end", "S", "right", "enter"}, "tickets.review {Strategy:{ID:9"},
		{"buy from the chain", PanelChain, []string{"b", "enter"}, "tickets.review {Order:{Ref:{Exchange:NFO Symbol:NIFTY29DEC2624500CE}"},
	} {
		for _, private := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, private %t", test.name, private), func(t *testing.T) {
				change := func(f *Frame) {
					busy(f)
					f.Prefs.Private = private
				}
				inRig(t, 120, 40, change, func(r *rig) {
					r.legs()
					r.do(func() { r.m.Show(test.at) })
					r.wait(time.Second)
					r.tap(test.keys...)
					if r.open() != PanelReview || r.called(test.want) != 1 {
						t.Fatalf("open %q, calls %q\n%s", r.open(), r.host.calls, r.screen())
					}
					if r.called(confirmCall) != 0 {
						t.Fatal("it was sent without the review")
					}
					if test.keys[len(test.keys)-1] == "enter" { // which could still be held down
						if r.tap("enter"); r.called(confirmCall) != 0 {
							t.Errorf("an Enter 400 ms after the one that opened the review sends")
						}
					}
					r.wait(longSilence)
					if r.tap("enter"); r.called(confirmCall) != 1 {
						t.Errorf("Enter in the review sends %d\n%s", r.called(confirmCall), r.screen())
					}
					tickets := *r.host.frame.Tickets // as the real one does at once
					tickets.Reports = append([]ticket.Report{{ID: 9, Request: ticket.PlaceBasket{}, State: ticket.Sending}}, tickets.Reports...)
					r.host.frame.Tickets = &tickets
					if r.tap("enter", "enter"); r.called(confirmCall) != 1 {
						t.Errorf("more presses send again")
					}
				})
			})
		}
	}
}

// A leg goes from the chain to the basket, through the form and back.
func TestLegsThroughTheForm(t *testing.T) {
	inRig(t, 120, 40, busy, func(r *rig) {
		legs := func() []trade.NewOrder { return r.m.panels[PanelBasket].(*basketPanel).legs }
		r.do(func() { r.m.Show(PanelChain) })
		r.tap("l", "right", "L")
		if len(legs()) != 2 || legs()[0].Side != trade.Buy || legs()[1].Side != trade.Sell || legs()[1].Ref != samplePut {
			t.Fatalf("the basket has %+v", legs())
		}
		r.tap("5", "tab", "e")
		if r.open() != PanelTicket {
			t.Fatalf("e opens %q\n%s", r.open(), r.screen())
		}
		r.tap("4", "enter")
		if r.open() != "" || len(legs()) != 2 || !legs()[1].Quantity.Equal(dec("260")) || r.called("tickets.review") != 0 {
			t.Errorf("open %q, the basket has %+v", r.open(), legs())
		}
	})
}

// The question for a name in between must not leave a form that sets the alert twice.
func TestAlertWithTelegram(t *testing.T) {
	inRig(t, 120, 40, func(f *Frame) { f.Prefs.TelegramUser = "" }, func(r *rig) {
		r.tap("a")
		r.enter("1550")
		r.tap("down", "down", "down", "down", "right", "enter")
		if r.open() != dialogPrompt {
			t.Fatalf("open %q\n%s", r.open(), r.screen())
		}
		r.enter("someone")
		r.tap("enter")
		if r.open() != PanelAlert || r.called("alerts.add") != 0 {
			t.Fatalf("open %q, %q", r.open(), r.host.calls)
		}
		if r.tap("enter"); r.open() != "" || r.called("alerts.add") != 1 || r.host.frame.Prefs.TelegramUser != "someone" {
			t.Errorf("open %q, %q", r.open(), r.host.calls)
		}
	})
}
