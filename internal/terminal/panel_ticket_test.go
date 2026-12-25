package terminal

import (
	"reflect"
	"strings"
	"testing"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// reviewHost keeps the requests themselves, to compare them.
type reviewHost struct {
	*scriptHost
	reviewed []ticket.Request
	legs     []ticket.Request
	tickets  []ticket.Request
}

func (h *reviewHost) Review(r ticket.Request) { h.reviewed = append(h.reviewed, r) }
func (h *reviewHost) AddLeg(r ticket.Request) { h.legs = append(h.legs, r) }
func (h *reviewHost) Ticket(r ticket.Request) { h.tickets = append(h.tickets, r) }

// filling opens the form for a request.
func filling(t *testing.T, f Frame, request ticket.Request) (*hand, *ticketPanel) {
	t.Helper()
	panel := &ticketPanel{}
	h := newHand(t, panel, f)
	panel.Take(h.host, f, request)
	h.view()
	return h, panel
}

// reviewed presses Enter and returns the request that goes to the review.
func (h *hand) reviewed() []ticket.Request {
	host := &reviewHost{scriptHost: h.host}
	for _, action := range h.panel.Actions() {
		if action.Keys[0] == "enter" {
			action.Run(host, h.f)
		}
	}
	return append(host.reviewed, host.legs...)
}

func (h *hand) typed(texts ...string) {
	for _, text := range texts {
		h.panel.(Typist).Text(h.host, h.f, text)
	}
	h.view()
}

func same(a, b ticket.Request) bool { return reflect.DeepEqual(plainRequest(a), plainRequest(b)) }

// plainRequest writes decimals as text, since equal ones can differ inside.
func plainRequest(r ticket.Request) string {
	return strings.ReplaceAll(requestText(reflect.ValueOf(r)), " ", "")
}

func requestText(v reflect.Value) string {
	if d, ok := v.Interface().(decimal.Decimal); ok {
		return d.String()
	}
	switch v.Kind() {
	case reflect.Struct:
		text := v.Type().Name() + "{"
		for i := range v.NumField() {
			text += v.Type().Field(i).Name + ":" + requestText(v.Field(i)) + ","
		}
		return text + "}"
	case reflect.Slice:
		text := "["
		for i := range v.Len() {
			text += requestText(v.Index(i)) + ","
		}
		return text + "]"
	case reflect.String:
		return v.String()
	}
	return "-"
}

func TestTicketFillsAnOrder(t *testing.T) {
	order := func(edit func(*trade.NewOrder)) trade.NewOrder {
		o := trade.NewOrder{Ref: sampleCall, Product: market.ProductNRML, Side: trade.Buy, PriceType: trade.PriceLimit, Quantity: dec("65"), Price: dec("101.5")}
		if edit != nil {
			edit(&o)
		}
		return o
	}
	buy := ticket.Place{Order: trade.NewOrder{Ref: sampleCall, Side: trade.Buy}}
	for _, test := range []struct {
		name string
		open ticket.Request
		do   func(*hand)
		want ticket.Request
	}{
		{"as it opens: one lot at the last price", buy, func(*hand) {}, ticket.Place{Order: order(nil)}},
		{"the first digit replaces the value", buy, func(h *hand) { h.typed("2") }, ticket.Place{Order: order(func(o *trade.NewOrder) { o.Quantity = dec("130") })}},
		{"editing keeps it", buy, func(h *hand) { h.keys("end"); h.typed("2") }, ticket.Place{Order: order(func(o *trade.NewOrder) { o.Quantity = dec("780") })}},
		{"a price with other groups", buy, func(h *hand) { h.keys("tab"); h.typed(" 1,20,099.55 ") }, ticket.Place{Order: order(func(o *trade.NewOrder) { o.Price = dec("120099.55") })}},
		{"a price that was pasted", buy, func(h *hand) { h.keys("tab"); h.typed("1,099.55\n") }, ticket.Place{Order: order(func(o *trade.NewOrder) { o.Price = dec("1099.55") })}},
		{"sell at the market", buy, func(h *hand) { h.keys("up", "up", "right", "down", "left") }, ticket.Place{Order: order(func(o *trade.NewOrder) {
			o.Side, o.PriceType, o.Price = trade.Sell, trade.PriceMarket, decimal.Zero
		})}},
		{"a stop order has no price but a trigger", buy, func(h *hand) { h.keys("up", "right", "right", "down", "down"); h.typed("95") }, ticket.Place{Order: order(func(o *trade.NewOrder) {
			o.PriceType, o.Price, o.Trigger = trade.PriceStopMarket, decimal.Zero, dec("95")
		})}},
		{"a price that was given", ticket.Place{Order: order(func(o *trade.NewOrder) { o.Price = dec("99.95") })}, func(*hand) {}, ticket.Place{Order: order(func(o *trade.NewOrder) { o.Price = dec("99.95") })}},
		{"in pieces of the freeze limit", buy, func(h *hand) { h.typed("40"); h.keys("down", "down", "down", "down", "right") }, ticket.PlaceSplit{
			Order: order(func(o *trade.NewOrder) { o.Quantity = dec("2600") }), Piece: dec("1755"),
		}},
		{"a standing order with one trigger", buy, func(h *hand) {
			h.keys("down", "down", "down", "down", "right", "right")
			h.keys("down", "down", "down", "down")
			h.typed("90")
			h.keys("tab")
			h.typed("91")
		}, ticket.PlaceGTT{Order: trade.NewGTT{
			Ref: sampleCall, Kind: trade.GTTSingle, Product: market.ProductNRML, Side: trade.Buy, Quantity: dec("65"), PriceType: trade.PriceLimit,
			Below: trade.GTTTrigger{Trigger: dec("90"), Limit: dec("91")},
		}}},
		{"a leg of the basket goes back as one", ticket.PlaceBasket{Legs: []trade.NewOrder{order(nil)}}, func(h *hand) { h.typed("3") }, ticket.PlaceBasket{
			Legs: []trade.NewOrder{order(func(o *trade.NewOrder) { o.Quantity = dec("195") })},
		}},
		{"a new leg", buy, func(h *hand) { h.keys("up", "up", "up", "left") }, ticket.Place{Order: order(nil)}},
	} {
		t.Run(test.name, func(t *testing.T) {
			h, _ := filling(t, sampleFrame(74, 19, false), test.open)
			test.do(h)
			got := h.reviewed()
			if len(got) != 1 || !same(got[0], test.want) {
				t.Errorf("got  %+v\nwant %+v\n%s", got, test.want, h.view())
			}
		})
	}
}

// A standing order lives longer than a day, so it cannot begin with the product for a
// day.
func TestTicketProductOfAStandingOrder(t *testing.T) {
	_, panel := filling(t, sampleFrame(74, 19, false), ticket.PlaceGTT{Order: trade.NewGTT{Ref: sampleStock, Side: trade.Buy}})
	if panel.order.Product != market.ProductCNC {
		t.Errorf("it begins with %q", panel.order.Product)
	}
}

func TestTicketChangesAnOrder(t *testing.T) {
	was := trade.OrderRow{Order: trade.Order{ID: "11", Ref: sampleCall, Product: market.ProductNRML, Side: trade.Sell, PriceType: trade.PriceLimit, Quantity: dec("130")}, Price: dec("99.5")}
	order := trade.NewOrder{Ref: sampleCall, Product: market.ProductNRML, Side: trade.Sell, PriceType: trade.PriceLimit, Quantity: dec("130"), Price: dec("99.5")}
	h, _ := filling(t, sampleFrame(74, 19, false), ticket.Modify{Was: was, Order: order})
	h.typed("98")
	got, ok := h.reviewed()[0].(ticket.Modify)
	if !ok || got.Was.ID != "11" || !got.Order.Price.Equal(dec("98")) || !got.Order.Quantity.Equal(dec("130")) {
		t.Errorf("%+v", got)
	}
	lacks(t, h.view(), "Send as", "BUY")

	was.Filled = null("65")
	h, _ = filling(t, sampleFrame(74, 19, false), ticket.Modify{Was: was, Order: order})
	lacks(t, h.view(), "Lots")
	if got := h.reviewed()[0].(ticket.Modify); !got.Order.Quantity.Equal(dec("130")) {
		t.Errorf("the quantity of a partly filled order became %s", got.Order.Quantity)
	}
}

// OpenAlgo reports the price of an order with two decimals. Where the exchange has
// more, sending that price back would change it.
func TestTicketChangesAnOrderWithARoundedPrice(t *testing.T) {
	was := trade.OrderRow{Order: trade.Order{ID: "11", Ref: sampleCall, Product: market.ProductNRML, Side: trade.Sell, PriceType: trade.PriceStopLimit, Quantity: dec("130"), Trigger: dec("84.14")}, Price: dec("84.12")}
	change := ticket.Modify{Was: was, Order: trade.NewOrder{
		Ref: sampleCall, Product: market.ProductNRML, Side: trade.Sell, PriceType: trade.PriceStopLimit, Quantity: dec("130"), Price: dec("84.12"), Trigger: dec("84.14"),
	}}
	tick := func(f Frame, size string) {
		in := f.Desk.Instruments[sampleCall]
		in.TickSize = dec(size)
		f.Desk.Instruments[sampleCall] = in
	}
	sent := func(h *hand) trade.NewOrder {
		t.Helper()
		got := h.reviewed()
		if len(got) != 1 {
			t.Fatalf("the review gets %+v", got)
		}
		return got[0].(ticket.Modify).Order
	}
	for _, size := range []string{"0.0025", "0.001", "0.025", "0"} {
		f := sampleFrame(74, 19, false)
		tick(f, size)
		h, _ := filling(t, f, change)
		wants(t, h.view(), "about 84.12", "about 84.14")
		h.keys("up") // to the quantity
		h.typed("1")
		if got := sent(h); !got.Price.IsZero() || !got.Trigger.IsZero() {
			t.Errorf("with ticks of %s the rounded prices go back: %s and %s", size, got.Price, got.Trigger)
		}
		h.keys("up", "right", "left") // another type and back does not make up a price either
		if got := sent(h); !got.Price.IsZero() || !got.Trigger.IsZero() {
			t.Errorf("with ticks of %s there is a price that nobody typed: %s and %s", size, got.Price, got.Trigger)
		}
		h.keys("down", "down")
		h.typed("84.1225")
		h.keys("down")
		h.typed("84.1375")
		if got := sent(h); !got.Price.Equal(dec("84.1225")) || !got.Trigger.Equal(dec("84.1375")) {
			t.Errorf("typed prices go out as %s and %s", got.Price, got.Trigger)
		}
		lacks(t, h.view(), "about")
	}

	// The details can arrive while the form is open.
	for _, size := range []string{"0.01", "0.05", "1"} {
		f := sampleFrame(74, 19, false)
		details := f.Desk.Instruments[sampleCall]
		delete(f.Desk.Instruments, sampleCall)
		h, _ := filling(t, f, change)
		wants(t, h.view(), "about 84.12")
		h.keys("down")
		h.typed("85")
		f.Desk.Instruments[sampleCall] = details
		tick(f, size)
		h.view()
		if got := sent(h); !got.Price.Equal(dec("84.12")) || !got.Trigger.Equal(dec("85")) {
			t.Errorf("with ticks of %s it goes out with %s and %s", size, got.Price, got.Trigger)
		}
	}
}

// Which side of the price a trigger is on is not guessed.
func TestTicketChangesAStandingOrderWithoutAPrice(t *testing.T) {
	was := trade.GTT{ID: "7", Active: true, Ref: sampleStock, Kind: trade.GTTSingle, Triggers: []decimal.Decimal{dec("1400")}, Legs: []trade.GTTLeg{
		{Side: trade.Sell, Quantity: dec("4"), Price: dec("1399"), PriceType: trade.PriceLimit, Product: market.ProductCNC},
	}}
	open := func() (*hand, desk.Price) {
		f := sampleFrame(74, 19, false)
		price := f.Desk.Prices[sampleStock]
		delete(f.Desk.Prices, sampleStock)
		h, _ := filling(t, f, ticket.ModifyGTT{Was: was, Order: gttsOrder(f, was)})
		wants(t, h.view(), "it is 1,400.00; no price yet says on which side")
		return h, price
	}
	sent := func(h *hand) trade.NewGTT { return h.reviewed()[0].(ticket.ModifyGTT).Order }

	h, price := open()
	if got := sent(h); got.Below.IsSet() || got.Above.IsSet() {
		t.Errorf("without a price the trigger goes to a side: %+v", got)
	}
	h.f.Desk.Prices[sampleStock] = price // 1500
	h.view()
	if got := sent(h); !got.Below.Trigger.Equal(dec("1400")) || !got.Below.Limit.Equal(dec("1399")) || got.Above.IsSet() {
		t.Errorf("at 1500 a trigger of 1400 is %+v", got)
	}
	h.typed("1390")
	h.view()
	if got := sent(h); !got.Below.Trigger.Equal(dec("1390")) {
		t.Errorf("what was typed became %+v", got)
	}

	h, price = open()
	h.typed("1395")
	h.f.Desk.Prices[sampleStock] = price
	h.view()
	if got := sent(h); !got.Below.Trigger.Equal(dec("1395")) || got.Above.IsSet() {
		t.Errorf("what was typed before the price became %+v", got)
	}
}

// The mode of a run has no default.
func TestTicketStartsAStrategy(t *testing.T) {
	strategy := trade.Strategy{ID: 7, Name: "Morning straddle"}
	for _, test := range []struct {
		keys []string
		want trade.RunMode
	}{{nil, ""}, {[]string{"right"}, trade.RunSandbox}, {[]string{"right", "right"}, trade.RunLive}, {[]string{"left"}, trade.RunLive}} {
		h, _ := filling(t, sampleFrame(74, 19, false), ticket.StartStrategy{Strategy: strategy})
		h.keys(test.keys...)
		if got := h.reviewed()[0].(ticket.StartStrategy); got.Mode != test.want || got.Strategy.ID != 7 {
			t.Errorf("after %v: %+v", test.keys, got)
		}
	}
}

func TestTicketShowsWhatIsWrong(t *testing.T) {
	buy := ticket.Place{Order: trade.NewOrder{Ref: sampleCall, Side: trade.Buy}}
	h, panel := filling(t, sampleFrame(74, 19, false), buy)
	h.host.problems = []ticket.Problem{{Field: ticket.FieldPrice, Text: "the price must be a multiple of 0.05"}, {Text: "another window trades"}}
	if got := h.reviewed(); len(got) != 0 {
		t.Fatalf("a request with a problem is reviewed: %+v", got)
	}
	wants(t, h.view(), "! the price must be a multiple of 0.05", "! another window trades")
	if panel.at != ticketPrice {
		t.Errorf("the cursor is in field %d", panel.at)
	}
	h.host.problems = nil
	h.typed("100")
	lacks(t, h.view(), "multiple")

	for _, test := range []struct {
		name  string
		do    func(*hand)
		frame func(*Frame)
		want  string
	}{
		{"not a number", func(h *hand) { h.keys("down"); h.typed("1", ".", "2", ".", "3") }, nil, "this is not a number"},
		{"no quantity", func(h *hand) { h.typed("0") }, nil, "a number above zero"},
		{"half a lot", func(h *hand) { h.typed("1.5") }, nil, "only whole lots"},
		{"the lot size is on its way", func(*hand) {}, func(f *Frame) { delete(f.Desk.Instruments, sampleCall) }, "still being read"},
		{"nobody knows the contract", func(*hand) {}, func(f *Frame) {
			delete(f.Desk.Instruments, sampleCall)
			f.Desk.Unknown = map[market.Ref]string{sampleCall: "404"}
		}, "does not know this contract"},
		{"a limit without its trigger", func(h *hand) {
			h.keys("up", "up", "up", "right", "right", "down", "down", "down", "down", "down")
			h.typed("90")
		}, nil, "a limit needs its trigger"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := sampleFrame(74, 19, false)
			if test.frame != nil {
				test.frame(&f)
			}
			h, _ := filling(t, f, buy)
			test.do(h)
			if got := h.reviewed(); len(got) != 0 {
				t.Errorf("it is reviewed: %+v", got)
			}
			wants(t, h.view(), test.want)
		})
	}
}

func TestTicketHidesWhatAProblemSays(t *testing.T) {
	f := sampleFrame(74, 19, false)
	h, _ := filling(t, f, ticket.Place{Order: trade.NewOrder{Ref: sampleCall, Side: trade.Buy}})
	h.host.problems = []ticket.Problem{
		{Field: ticket.FieldQuantity, Text: "you hold only 7,531", Private: true, Hidden: "you hold less"},
		{Field: ticket.FieldPrice, Text: "the price is more than one text can say in the room that is left beside it, so it goes on below"},
	}
	h.reviewed()
	wants(t, h.view(), "! you hold only 7,531", "so it goes")
	h.f.Private = true
	wants(t, h.view(), "! you hold less")
	lacks(t, h.view(), "7,531")
}

// The unit of a quantity is the one that was on screen when it was typed.
func TestTicketQuantityTypedBeforeTheDetails(t *testing.T) {
	f := sampleFrame(74, 19, false)
	details := f.Desk.Instruments[sampleCall]
	delete(f.Desk.Instruments, sampleCall)
	h, _ := filling(t, f, ticket.Place{Order: trade.NewOrder{Ref: sampleCall, Side: trade.Buy}})
	h.typed("1", "3", "0")
	wants(t, h.view(), "Quantity     130")
	f.Desk.Instruments[sampleCall] = details
	wants(t, h.view(), "Quantity     130", "2 lots")
	h.keys("down")
	h.typed("100")
	if got := h.reviewed(); len(got) != 1 || !got[0].(ticket.Place).Order.Quantity.Equal(dec("130")) {
		t.Fatalf("130 typed as a quantity goes out as %+v", got)
	}
	h.keys("up", "end") // editing it keeps the unit
	h.keys("backspace")
	h.typed("5")
	wants(t, h.view(), "Quantity     135")
	if got := h.reviewed(); len(got) != 1 || !got[0].(ticket.Place).Order.Quantity.Equal(dec("135")) {
		t.Fatalf("135 goes out as %+v", got)
	}

	// Another number means the same as the one before. 65 lots would be 65 times as
	// much.
	h.keys("ctrl+u")
	wants(t, h.view(), "Quantity")
	h.typed("65")
	if got := h.reviewed(); len(got) != 1 || !got[0].(ticket.Place).Order.Quantity.Equal(dec("65")) {
		t.Fatalf("65 goes out as %+v", got)
	}
}

// A part of what was pasted would be another number.
func TestTicketPaste(t *testing.T) {
	for _, text := range []string{"-5", "1e5", "1.500,50", "1,50", "12,3456", "5 000", "1.2.3", "abc", ",", "0x10", "12345678901234567890"} {
		h, panel := filling(t, sampleFrame(74, 19, false), ticket.Place{Order: trade.NewOrder{Ref: sampleCall, Side: trade.Buy}})
		h.keys("tab")
		h.typed(text)
		if got := panel.inputs[ticketPrice].String(); got != "101.50" {
			t.Errorf("%q makes %q of the price", text, got)
		}
		if said := strings.Join(h.called(), " "); !strings.Contains(said, "say") {
			t.Errorf("nothing is said about %q", text)
		}
		h.typed("9") // and the next digit still replaces the value
		if got := panel.inputs[ticketPrice].String(); got != "9" {
			t.Errorf("9 after %q makes %q", text, got)
		}
	}
}

// A coin that is traded in fractions is typed as a quantity.
func TestTicketQuantityOfACoin(t *testing.T) {
	f := sampleFrame(74, 19, false)
	coin := f.Desk.Instruments[sampleCoin]
	coin.LotSize = dec("0.001")
	f.Desk.Instruments[sampleCoin] = coin
	h, _ := filling(t, f, ticket.Place{Order: trade.NewOrder{Ref: sampleCoin, Side: trade.Buy}})
	wants(t, h.view(), "Quantity")
	h.typed("0.25")
	h.keys("down")
	h.typed("95000")
	if got := h.reviewed()[0].(ticket.Place); !got.Order.Quantity.Equal(dec("0.25")) {
		t.Errorf("%+v", got)
	}
}

func TestTicketInPrivate(t *testing.T) {
	row := trade.OrderRow{Order: trade.Order{ID: "secret-order", Ref: sampleCall, Side: trade.Sell, PriceType: trade.PriceLimit, Quantity: secretAmount}, Price: dec("99.50")}
	order := trade.NewOrder{Ref: sampleCall, Product: market.ProductNRML, Side: trade.Sell, PriceType: trade.PriceLimit, Quantity: secretAmount, Price: dec("99.50")}
	f := sampleFrame(74, 19, false)
	f.Private = true
	h, _ := filling(t, f, ticket.Modify{Was: row, Order: order})
	for _, keys := range [][]string{nil, {"up"}, {"left"}, {"end"}} {
		h.keys(keys...)
		lacks(t, h.view(), secrets...)
	}

	h, _ = filling(t, f, ticket.Modify{Was: row, Order: order})
	h.typed("98")
	if got := h.reviewed()[0].(ticket.Modify); !got.Order.Quantity.Equal(secretAmount) || got.Was.ID != "secret-order" {
		t.Errorf("the change lost its order: %+v", got)
	}
}

// What is held in another product is not closed by this order.
func TestTicketNamesOtherProducts(t *testing.T) {
	f := sampleFrame(74, 19, false)
	f.Desk.Positions.Rows = []desk.Position{
		{Position: trade.Position{Ref: sampleCall, Product: market.ProductMIS, Quantity: null("130")}},
		{Position: trade.Position{Ref: samplePut, Product: market.ProductMIS, Quantity: null("65")}},
	}
	h, _ := filling(t, f, ticket.Place{Order: trade.NewOrder{Ref: sampleCall, Side: trade.Sell}})
	wants(t, h.view(), "[NRML]", "+130 in MIS")
	lacks(t, h.view(), "65 in MIS")
	h.f.Private = true
	wants(t, h.view(), Masked+" in MIS")
	lacks(t, h.view(), "130")
}

// A click chooses and never opens a review.
func TestTicketClick(t *testing.T) {
	h, panel := filling(t, sampleFrame(74, 19, false), ticket.Place{Order: trade.NewOrder{Ref: sampleCall, Side: trade.Buy}})
	lines := strings.Split(h.view(), "\n")
	for y, line := range lines {
		if x := strings.Index(line, "SELL"); x >= 0 {
			panel.Click(h.host, h.f, x, y)
		}
	}
	if panel.order.Side != trade.Sell || panel.at != ticketSide {
		t.Errorf("a click on SELL chose %s in field %d", panel.order.Side, panel.at)
	}
	for y := range lines {
		for x := range 74 {
			panel.Click(h.host, h.f, x, y)
		}
	}
	if calls := h.called(); len(calls) != 0 {
		t.Errorf("clicks call %q", calls)
	}
}

func TestTicketGolden(t *testing.T) {
	open := func(request ticket.Request) func(Panel, Frame) Frame {
		return func(p Panel, f Frame) Frame {
			f.Desk.Positions.Rows = nil
			p.(*ticketPanel).Take(newFakeHost(f), f, request)
			return f
		}
	}
	goldens(t, "ticket", PanelTicket, open(ticket.Place{Order: trade.NewOrder{Ref: sampleCall, Side: trade.Buy}}))
	goldens(t, "ticket-standing", PanelTicket, open(ticket.PlaceGTT{Order: trade.NewGTT{Ref: sampleStock, Side: trade.Sell, Product: market.ProductCNC, Quantity: dec("40")}}))
	goldens(t, "ticket-strategy", PanelTicket, open(ticket.StartStrategy{Strategy: trade.Strategy{Name: "Morning straddle"}, Mode: trade.RunLive}))
}
