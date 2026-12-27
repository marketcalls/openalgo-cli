package terminal

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

func orderRow(id, clock string, ref market.Ref, side trade.Side, status trade.OrderStatus) trade.OrderRow {
	return trade.OrderRow{
		Order: trade.Order{ID: id, Ref: ref, Product: market.ProductNRML, Side: side, PriceType: trade.PriceLimit, Status: status, Quantity: dec("130")},
		Price: dec("99.5"), Time: clock,
	}
}

// requests runs a key on a host that keeps the requests themselves.
func (h *hand) requests(key string) (reviewed, tickets []ticket.Request, why string) {
	h.t.Helper()
	numbered(h.f.Desk)
	host := &reviewHost{scriptHost: h.host}
	for _, action := range h.panel.Actions() {
		for _, k := range action.Keys {
			if k != key {
				continue
			}
			if action.Ready != nil {
				if ok, why := action.Ready(h.f); !ok {
					return nil, nil, why
				}
			}
			action.Run(host, h.f)
		}
	}
	return host.reviewed, host.tickets, ""
}

func TestOrdersTable(t *testing.T) {
	f := sampleFrame(118, 12, false)
	rejected := orderRow("3", "11:31:00", sampleStock, trade.Sell, trade.OrderRejected)
	rejected.Reason = "margin is short"
	partly := orderRow("2", "11:30:00", samplePut, trade.Buy, trade.OrderOpen)
	partly.Filled, partly.StatusText, partly.Trigger = null("65"), "open", dec("99.512")
	f.Desk.Orders.Rows = []trade.OrderRow{rejected, partly}
	h := newHand(t, &ordersPanel{}, f)
	wants(t, h.view(), "> 11:31:00", "SELL", "rejected", "margin is short", "NIFTY29DEC2624500PE", "130", "65", "99.50", "99.512", "NRML")

	h.keys("f")
	lacks(t, h.view(), "rejected")
	wants(t, h.view(), "NIFTY29DEC2624500PE")
	leaving := partly // its cancellation is not confirmed, so it can still fill
	leaving.Status, leaving.StatusText = trade.ParseOrderStatus("cancel pending"), "cancel pending"
	f.Desk.Orders.Rows = []trade.OrderRow{rejected, leaving}
	wants(t, h.view(), "NIFTY29DEC2624500PE", "cancel pending")
	f.Desk.Orders.Rows = []trade.OrderRow{rejected}
	wants(t, h.view(), "No open orders. 1 have ended")
	f.Desk.Orders.Rows = nil
	wants(t, h.view(), "No orders today")
	f.Desk.Orders = desk.Orders{} // not read yet: that is not the same as none
	lacks(t, h.view(), "No orders today")
}

func TestOrdersAreChangedAndCancelledByTheirNumber(t *testing.T) {
	for _, private := range []bool{false, true} {
		f := sampleFrame(118, 20, false)
		f.Private = private
		first := orderRow("first", "11:29:10", sampleCall, trade.Buy, trade.OrderOpen)
		twin := orderRow("twin", "11:29:10", sampleCall, trade.Buy, trade.OrderOpen)
		ended := orderRow("ended", "11:20:00", sampleCall, trade.Buy, trade.OrderComplete)
		f.Desk.Orders.Rows = []trade.OrderRow{twin, first, ended}
		h := newHand(t, &ordersPanel{}, f)
		h.keys("down") // on "first"

		// Another one of the same kind arrives between the selection and the key.
		again := orderRow("again", "11:29:10", sampleCall, trade.Buy, trade.OrderOpen)
		f.Desk.Orders.Rows = []trade.OrderRow{again, twin, first, ended}
		reviewed, _, why := h.requests("x")
		if len(reviewed) != 1 || reviewed[0].(ticket.Cancel).Order.ID != "first" {
			t.Errorf("private %t: x cancels %+v %s", private, reviewed, why)
		}
		_, changed, _ := h.requests("m")
		if m, ok := changed[0].(ticket.Modify); !ok || m.Was.ID != "first" || !m.Order.Quantity.Equal(dec("130")) || !m.Order.Price.Equal(dec("99.5")) {
			t.Errorf("private %t: m changes %+v", private, changed)
		}

		h.keys("end")
		if reviewed, _, why := h.requests("x"); len(reviewed) != 0 || why != "this order has ended" {
			t.Errorf("an order that has ended is cancelled: %q", why)
		}
		h.keys("home", "down")
		f.Desk.Orders.Rows = []trade.OrderRow{ended}
		if reviewed, _, why := h.requests("x"); len(reviewed) != 0 || why != "choose an order first" {
			t.Errorf("private %t: the selected order has gone, and x cancels %+v (%s)", private, reviewed, why)
		}
	}
}

// The switch may be turned while an order is selected. The next key is then never
// about another one.
func TestOrdersWhenThePrivacySwitchIsTurned(t *testing.T) {
	f := sampleFrame(118, 20, false)
	f.Desk.Orders.Rows = []trade.OrderRow{orderRow("2", "11:30:00", samplePut, trade.Buy, trade.OrderOpen), orderRow("1", "11:29:10", sampleCall, trade.Buy, trade.OrderOpen)}
	h := newHand(t, &ordersPanel{}, f)
	h.keys("down")
	h.f.Private = true
	wants(t, h.view(), "> 11:29:10")
	if reviewed, _, _ := h.requests("x"); len(reviewed) != 1 || reviewed[0].(ticket.Cancel).Order.ID != "1" {
		t.Errorf("x cancels %+v", reviewed)
	}
}

func TestOrdersClickSelects(t *testing.T) {
	f := sampleFrame(118, 20, false)
	f.Desk.Orders.Rows = []trade.OrderRow{orderRow("2", "11:30:00", samplePut, trade.Buy, trade.OrderOpen), orderRow("1", "11:29:10", sampleCall, trade.Buy, trade.OrderOpen)}
	p := &ordersPanel{}
	h := newHand(t, p, f)
	p.Click(h.host, h.f, 10, 2)
	if p.Selected(h.drawing()) != sampleCall {
		t.Errorf("a click on the second row selects %v", p.Selected(h.drawing()))
	}
	if calls := h.called(); len(calls) != 0 {
		t.Errorf("a click calls %q", calls)
	}
	h.keys("enter")
	if calls := h.called(); len(calls) != 1 || !strings.HasPrefix(calls[0], "select") {
		t.Errorf("enter calls %q", calls)
	}
}

func TestTradesTable(t *testing.T) {
	h := newHand(t, &tradesPanel{}, sampleFrame(78, 10, false))
	wants(t, h.view(), "11:29:11", "NIFTY29DEC2624500CE", "BUY", "7,531.75", "NRML")
	h.keys("enter")
	if calls := h.called(); len(calls) != 1 || !strings.Contains(calls[0], sampleCall.Symbol) {
		t.Errorf("enter calls %q", calls)
	}
	h.f.Private = true
	wants(t, h.view(), "NIFTY29DEC2624500CE", Masked)
}

func TestReports(t *testing.T) {
	order := ticket.Place{Order: trade.NewOrder{Ref: sampleCall, Side: trade.Buy}}
	report := func(id uint64, state ticket.ReportState, text string) ticket.Report {
		return ticket.Report{ID: id, Request: order, Line: "BUY 65 NIFTY29DEC2624500CE at 101.50", Mode: trade.ModeLive, State: state, Text: text}
	}
	basket := report(4, ticket.Partly, "")
	basket.Legs = []trade.LegResult{
		{Ref: sampleCall, Quantity: dec("65"), Outcome: trade.OutcomeAccepted, OrderID: "77"},
		{Ref: samplePut, Quantity: dec("65"), Outcome: trade.OutcomeNotSent, Message: "no margin"},
	}
	followed := report(5, ticket.Accepted, "")
	followed.Orders = []ticket.Followed{{State: ticket.Accepted, Row: orderRow("88", "11:29:10", sampleCall, trade.Buy, trade.OrderComplete)}}
	followed.Orders[0].Row.Filled = null("65")
	rejected := report(6, ticket.Partly, "")
	rejected.Legs = []trade.LegResult{
		{Ref: sampleCall, Quantity: dec("65"), Outcome: trade.OutcomeAccepted, OrderID: "77"},
		{Ref: samplePut, Quantity: dec("65"), Outcome: trade.OutcomeAccepted, OrderID: "78"},
	}
	rejected.Orders = []ticket.Followed{
		{State: ticket.Refused, Row: orderRow("77", "11:29:10", sampleCall, trade.Buy, trade.OrderRejected)},
		{State: ticket.Accepted, Row: orderRow("78", "11:29:10", samplePut, trade.Buy, trade.OrderCancelled)},
	}
	for _, test := range []struct {
		name   string
		report ticket.Report
		wants  []string
		lacks  []string
	}{
		{"legs that ended without a trade", rejected, []string{"65  REJECTED  77", "65  CANCELLED  78"}, []string{"accepted"}},
		{"on its way", report(1, ticket.Sending, ""), []string{"LIVE", "BUY 65", "SENDING"}, nil},
		{"unknown is not failed", report(1, ticket.Unknown, ""), []string{"UNKNOWN", "Look at the order book"}, []string{"failed", "NOT PLACED"}},
		{"queued", report(1, ticket.Queued, "Not placed. It waits for approval in OpenAlgo and will run in the mode OpenAlgo is in when it is approved, LIVE included."), []string{"NOT PLACED", "LIVE included"}, []string{"ACCEPTED"}},
		{"the other mode", report(1, ticket.WrongMode, ""), []string{"WRONG MODE", "other mode"}, nil},
		{"the broker said no", report(1, ticket.Refused, ""), []string{"REFUSED", "refused by the broker"}, []string{"ACCEPTED"}},
		{"what the order book says", followed, []string{"In the order book: complete, 65 filled."}, nil},
		{"accepted is not filled", report(1, ticket.Accepted, ""), []string{"ACCEPTED"}, []string{"filled", "complete"}},
		{"a basket with a leg that failed", basket, []string{"PARTLY PLACED", "1  NIFTY29DEC2624500CE  65  accepted  77", "2  NIFTY29DEC2624500PE  65  NOT PLACED  no margin"}, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := sampleFrame(100, 12, false)
			f.Tickets.Reports = []ticket.Report{test.report}
			h := newHand(t, &reportsPanel{}, f)
			wants(t, h.view(), test.wants...)
			lacks(t, h.view(), test.lacks...)
		})
	}
	for _, private := range []bool{false, true} {
		f := sampleFrame(100, 12, false)
		theme := themed(ThemeStandard, true, true)
		f.Theme, f.Private, f.Tickets.Reports = &theme, private, []ticket.Report{rejected}
		h := newHand(t, &reportsPanel{}, f)
		for _, line := range strings.Split(h.panel.View(h.drawing()), "\n") {
			if strings.Contains(line, "REJECTED") && !strings.Contains(line, strings.Split(f.Theme.Warn.Render("x"), "x")[0]) {
				t.Errorf("private %t: a rejected leg looks like any other: %q", private, line)
			}
		}
		wants(t, h.view(), "REJECTED")
	}

	f := sampleFrame(100, 6, false)
	f.Tickets.Reports = []ticket.Report{report(3, ticket.Sending, ""), report(2, ticket.Unknown, ""), report(1, ticket.Accepted, "")}
	h := newHand(t, &reportsPanel{}, f)
	if why := h.press("d"); why == "" {
		t.Error("a report without an outcome is dismissed")
	}
	h.keys("down", "d")
	if calls := h.called(); len(calls) != 1 || calls[0] != "tickets.dismiss 2" {
		t.Errorf("d calls %q", calls)
	}
	h.keys("end")
	wants(t, h.view(), "ACCEPTED") // it scrolls
	f.Tickets.JournalProblem = "the disk is full"
	wants(t, strings.Join(strings.Fields(h.panel.(*reportsPanel).lines(f)[0].text), " "), "would be forgotten")
}

func TestGTTs(t *testing.T) {
	standing := func(id, trigger string) trade.GTT {
		return trade.GTT{ID: id, Status: "active", Active: true, Ref: sampleStock, Kind: trade.GTTSingle, Triggers: []decimal.Decimal{dec(trigger)}, LastPrice: dec("1500"), Legs: []trade.GTTLeg{
			{Side: trade.Buy, Quantity: dec("40"), Price: dec(trigger).Add(dec("1")), PriceType: trade.PriceLimit, Product: market.ProductCNC},
		}}
	}
	pair := standing("pair", "1400")
	pair.Kind, pair.Triggers = trade.GTTPair, []decimal.Decimal{dec("1400"), dec("1600")}
	pair.Legs = append(pair.Legs, trade.GTTLeg{Side: trade.Buy, Quantity: dec("40"), Price: dec("1599"), PriceType: trade.PriceLimit, Product: market.ProductCNC})

	for _, private := range []bool{false, true} {
		f := sampleFrame(118, 12, false)
		f.Private = private
		f.Desk.GTTs.Rows = []trade.GTT{standing("a", "1400"), pair}
		h := newHand(t, &gttsPanel{}, f)
		wants(t, h.view(), "single", "pair", "1,400.00 | 1,600.00", "1,401.00 | 1,599.00", "active")

		f.Desk.GTTs.Rows = []trade.GTT{standing("new", "1300"), standing("a", "1400"), pair}
		reviewed, _, _ := h.requests("x")
		if len(reviewed) != 1 || reviewed[0].(ticket.CancelGTT).Was.ID != "a" {
			t.Errorf("private %t: x cancels %+v", private, reviewed)
		}
		h.keys("end")
		_, changed, _ := h.requests("m")
		m, ok := changed[0].(ticket.ModifyGTT)
		if !ok || m.Was.ID != "pair" || !m.Order.Below.Trigger.Equal(dec("1400")) || !m.Order.Above.Trigger.Equal(dec("1600")) || !m.Order.Above.Limit.Equal(dec("1599")) {
			t.Errorf("private %t: m changes %+v", private, changed)
		}
	}

	f := sampleFrame(118, 12, false)
	h := newHand(t, &gttsPanel{}, f)
	if _, opened, why := h.requests("n"); len(opened) != 1 {
		t.Errorf("n opens %+v (%s)", opened, why)
	}
	f.Desk.Server.Mode = trade.ModeSandbox // the book is still the one of live mode
	if _, opened, why := h.requests("n"); len(opened) != 0 || !strings.Contains(why, "not been read") {
		t.Errorf("n opens %+v (%s) although nothing is known of sandbox mode", opened, why)
	}
	f.Desk.GTTs.Unsupported = true
	if _, _, why := h.requests("n"); !strings.Contains(why, "no standing orders") {
		t.Errorf("n says %q", why)
	}
	wants(t, h.view(), "no standing orders")
}

// A change has one quantity for both sides, so it would make a pair of two different ones
// alike. Both are shown, and the pair is not changed from here.
func TestGTTsOfAPairWithTwoSides(t *testing.T) {
	f := sampleFrame(118, 12, false)
	pair := trade.GTT{ID: "pair", Status: "active", Active: true, Ref: sampleStock, Kind: trade.GTTPair, Triggers: []decimal.Decimal{dec("1400"), dec("1600")}, Legs: []trade.GTTLeg{
		{Side: trade.Sell, Quantity: dec("65"), Price: dec("1399"), PriceType: trade.PriceLimit, Product: market.ProductCNC},
		{Side: trade.Sell, Quantity: dec("130"), Price: dec("1599"), PriceType: trade.PriceLimit, Product: market.ProductCNC},
	}}
	f.Desk.GTTs.Rows = []trade.GTT{pair}
	h := newHand(t, &gttsPanel{}, f)
	wants(t, h.view(), "65 | 130", "SELL")
	lacks(t, h.view(), "SELL | SELL", "CNC | CNC")
	if _, changed, why := h.requests("m"); len(changed) != 0 || !strings.Contains(why, "the two sides of this standing order differ") {
		t.Errorf("m opens %+v (%s)", changed, why)
	}
	if reviewed, _, _ := h.requests("x"); len(reviewed) != 1 {
		t.Errorf("x cancels %+v", reviewed)
	}
	pair.Legs[1].Side, pair.Legs[1].Product = trade.Buy, market.ProductNRML
	wants(t, h.view(), "SELL | BUY", "CNC | NRML")
	h.f.Private = true
	lacks(t, h.view(), "65 | 130")
}

// A new standing order is never quietly for the row when another symbol was found
// since, nor the other way round.
func TestANewStandingOrderAsksForWhichSymbol(t *testing.T) {
	row := trade.GTT{ID: "a", Ref: sampleStock, Kind: trade.GTTSingle, Active: true, Triggers: []decimal.Decimal{dec("1400")}}
	place := func(ref market.Ref) string {
		return fmt.Sprintf("ticket %+v", ticket.PlaceGTT{Order: trade.NewGTT{Ref: ref, Side: trade.Buy}})
	}
	run := func(symbol market.Ref, rows ...trade.GTT) *fakeHost {
		f := sampleFrame(118, 12, false)
		f.Symbol, f.Desk.GTTs.Rows = symbol, rows
		numbered(f.Desk)
		p := &gttsPanel{}
		p.cursor.key = append(slices.Clone(gttsKeys(f)), "")[0]
		h := newFakeHost(f)
		for _, a := range p.Actions() {
			if a.ID == "gtts.new" {
				a.Run(h, f)
			}
		}
		return h
	}
	for name, test := range map[string]struct {
		h    *fakeHost
		want market.Ref
	}{
		"no row":          {run(sampleCall), sampleCall},
		"no symbol found": {run(market.Ref{}, row), sampleStock},
		"the same":        {run(sampleStock, row), sampleStock},
	} {
		if got := test.h.calls; len(got) != 1 || got[0] != place(test.want) {
			t.Errorf("%s: %q, want %q", name, got, place(test.want))
		}
	}
	for i, want := range []market.Ref{sampleCall, sampleStock} {
		h := run(sampleCall, row)
		if len(h.calls) != 1 || !strings.HasPrefix(h.calls[0], "choose ") || !strings.Contains(h.calls[0], sampleCall.Symbol) || !strings.Contains(h.calls[0], sampleStock.Symbol) {
			t.Fatalf("it does not ask: %q", h.calls)
		}
		if h.chosen(h, i); h.calls[len(h.calls)-1] != place(want) {
			t.Errorf("choice %d: %q, want %q", i, h.calls, place(want))
		}
	}
}

// A single trigger is on the side of the price where it is, also after the price has
// moved.
func TestGTTsOrder(t *testing.T) {
	f := sampleFrame(118, 12, false)
	g := trade.GTT{Ref: sampleStock, Kind: trade.GTTSingle, LastPrice: dec("1300"), Triggers: []decimal.Decimal{dec("1400")}, Legs: []trade.GTTLeg{{Side: trade.Sell, Price: dec("1399"), Quantity: dec("1")}}}
	if o := gttsOrder(f, g); !o.Below.Trigger.Equal(dec("1400")) || o.Above.IsSet() {
		t.Errorf("at 1500 a trigger of 1400 is %+v", o)
	}
	if o := gttsOrder(f, trade.GTT{Ref: samplePut, Kind: trade.GTTSingle, Triggers: g.Triggers, Legs: g.Legs}); !o.Above.IsSet() {
		t.Errorf("at 88 a trigger of 1400 is %+v", o)
	}
	delete(f.Desk.Prices, sampleStock)
	if o := gttsOrder(f, g); !o.Above.Trigger.Equal(dec("1400")) || o.Below.IsSet() {
		t.Errorf("at 1300 a trigger of 1400 is %+v", o)
	}
}

// The order book has rounded prices, and the table says so where that matters.
func TestOrdersWithRoundedPrices(t *testing.T) {
	f := sampleFrame(118, 12, false)
	f.Desk.Orders.Rows[0].Price, f.Desk.Orders.Rows[0].Trigger = dec("84.12"), dec("84.14")
	h := newHand(t, &ordersPanel{}, f)
	wants(t, h.view(), " 84.12", " 84.14")
	lacks(t, h.view(), "~")
	in := f.Desk.Instruments[sampleCall]
	in.TickSize = dec("0.0025")
	f.Desk.Instruments[sampleCall] = in
	wants(t, h.view(), "~84.12", "~84.14")
}
