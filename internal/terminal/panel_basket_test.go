package terminal

import (
	"strings"
	"testing"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

func basketLeg(ref market.Ref, side trade.Side, quantity string) trade.NewOrder {
	return trade.NewOrder{Ref: ref, Side: side, PriceType: trade.PriceMarket, Product: market.ProductNRML, Quantity: dec(quantity)}
}

func basketHand(t *testing.T, legs ...trade.NewOrder) (*hand, *basketPanel) {
	t.Helper()
	p := &basketPanel{}
	h := newHand(t, p, sampleFrame(90, 14, false))
	for _, leg := range legs {
		p.Take(h.host, h.f, ticket.Place{Order: leg})
	}
	h.view()
	return h, p
}

func TestBasketLegs(t *testing.T) {
	h, p := basketHand(t, basketLeg(sampleCall, trade.Sell, "65"), basketLeg(samplePut, trade.Sell, "65"))
	wants(t, h.view(), "SELL", "NIFTY29DEC2624500CE", "> 2", "NRML", "MARKET", "Worth now: sells 12,311.00 INR")
	h.keys("up", "+", "+", "-", "t", "n")
	leg := p.legs[0]
	if !leg.Quantity.Equal(dec("130")) || leg.Side != trade.Buy || leg.Product != market.ProductMIS {
		t.Errorf("the first leg is %+v", leg)
	}
	// 130 at the ask of 101.55, 65 at the bid of 87.95.
	wants(t, h.view(), "buys 13,201.50 INR, sells 5,716.75 INR", "you pay 7,484.75 INR")
	h.keys("-")
	if why := h.press("-"); why == "" {
		t.Error("a leg can be made smaller than a lot")
	}

	reviewed, _, _ := h.requests("enter")
	if len(reviewed) != 1 || !same(reviewed[0], ticket.PlaceBasket{Legs: p.legs}) {
		t.Errorf("enter reviews %+v", reviewed)
	}
	// The review keeps its own copy.
	h.keys("+")
	if reviewed[0].(ticket.PlaceBasket).Legs[0].Quantity.Equal(p.legs[0].Quantity) {
		t.Error("a change of the basket reaches a review that is open")
	}

	_, opened, _ := h.requests("e")
	if len(opened) != 1 || !same(opened[0], ticket.PlaceBasket{Legs: p.legs[:1]}) {
		t.Errorf("e opens %+v", opened)
	}
	changed := p.legs[0]
	changed.Quantity = dec("650")
	p.Take(h.host, h.f, ticket.Place{Order: changed})
	if len(p.legs) != 2 || !p.legs[0].Quantity.Equal(dec("650")) {
		t.Errorf("the changed leg is not in its place: %+v", p.legs)
	}

	h.keys("x")
	if len(p.legs) != 1 || p.legs[0].Ref != samplePut {
		t.Errorf("x leaves %+v", p.legs)
	}
	h.keys("X")
	if len(p.legs) != 1 {
		t.Error("X removes all legs without a question")
	}
	h.host.answered(h.host)
	wants(t, h.view(), "The basket is empty")
	if why := h.press("enter"); why != "the basket is empty" {
		t.Errorf("enter: %q", why)
	}
}

// A second Enter must not place all legs once more.
func TestBasketIsNotSentTwice(t *testing.T) {
	h, p := basketHand(t, basketLeg(sampleCall, trade.Sell, "65"), basketLeg(samplePut, trade.Sell, "65"))
	report := ticket.Report{ID: 9, Request: ticket.PlaceBasket{Legs: p.legs}, State: ticket.Unknown}
	h.f.Tickets.Reports = append([]ticket.Report{report}, h.f.Tickets.Reports...)
	if reviewed, _, why := h.requests("enter"); len(reviewed) != 0 || why == "" {
		t.Error("the basket that was sent can be sent again")
	}
	wants(t, h.view(), "This basket was sent")
	h.keys("+")
	if reviewed, _, why := h.requests("enter"); len(reviewed) != 1 {
		t.Errorf("a changed basket cannot be sent: %s", why)
	}

	// A leg from the chain begins a new basket, and does not take the old one along.
	h, p = basketHand(t, basketLeg(sampleCall, trade.Sell, "65"), basketLeg(samplePut, trade.Sell, "65"))
	h.f.Tickets.Reports = append([]ticket.Report{report}, h.f.Tickets.Reports...)
	p.Take(h.host, h.f, ticket.Place{Order: basketLeg(sampleCall, trade.Buy, "65")})
	if len(p.legs) != 1 || p.legs[0].Side != trade.Buy {
		t.Errorf("after sending, a new leg goes out with %+v", p.legs)
	}
	wants(t, h.view(), "This is a new basket")
	p.Take(h.host, h.f, ticket.Place{Order: basketLeg(samplePut, trade.Buy, "65")})
	if len(p.legs) != 2 {
		t.Errorf("the new basket has %+v", p.legs)
	}

	// A leg of it that was changed in the form stays with the others.
	h, p = basketHand(t, basketLeg(sampleCall, trade.Sell, "65"), basketLeg(samplePut, trade.Sell, "65"))
	h.f.Tickets.Reports = append([]ticket.Report{report}, h.f.Tickets.Reports...)
	h.keys("e")
	p.Take(h.host, h.f, editedLeg(t, h, "2"))
	if len(p.legs) != 2 || !p.legs[1].Quantity.Equal(dec("130")) {
		t.Errorf("the changed basket has %+v", p.legs)
	}

	h, _ = basketHand(t, basketLeg(sampleCall, trade.Sell, "65"))
	report.State = ticket.NotSent
	h.f.Tickets.Reports = []ticket.Report{report}
	if reviewed, _, why := h.requests("enter"); len(reviewed) != 1 {
		t.Errorf("a basket that was certainly not placed cannot be sent: %s", why)
	}
}

// editedLeg is what the form hands back for the selected leg, with so many lots.
func editedLeg(t *testing.T, h *hand, lots string) ticket.Request {
	t.Helper()
	_, opened, _ := h.requests("e")
	form, _ := filling(t, h.f, opened[0])
	form.typed(lots)
	back := form.reviewed()
	if len(back) != 1 {
		t.Fatalf("the form hands back %+v", back)
	}
	return back[0]
}

// That a basket was sent is not forgotten with its report, which the trader can
// dismiss and the list drops when it is full.
func TestBasketRemembersThatItWasSent(t *testing.T) {
	h, p := basketHand(t, basketLeg(sampleCall, trade.Sell, "65"), basketLeg(samplePut, trade.Sell, "65"))
	report := ticket.Report{ID: 9, Request: ticket.PlaceBasket{Legs: p.legs}, State: ticket.Accepted}
	h.f.Tickets.Reports = []ticket.Report{report}
	h.view()
	h.f.Tickets.Reports = nil
	if reviewed, _, why := h.requests("enter"); len(reviewed) != 0 || why == "" {
		t.Errorf("without its report the basket can be sent again: %+v", reviewed)
	}
	wants(t, h.view(), "This basket was sent")
	h.keys("+")
	if reviewed, _, why := h.requests("enter"); len(reviewed) != 1 {
		t.Errorf("a changed basket cannot be sent: %s", why)
	}

	// Until the answer is here it may be placed, and then it is certain that it was not.
	h, p = basketHand(t, basketLeg(sampleCall, trade.Sell, "65"))
	report = ticket.Report{ID: 9, Request: ticket.PlaceBasket{Legs: p.legs}, State: ticket.Sending}
	h.f.Tickets.Reports = []ticket.Report{report}
	h.view()
	report.State = ticket.NotSent
	h.f.Tickets.Reports = []ticket.Report{report}
	if reviewed, _, why := h.requests("enter"); len(reviewed) != 1 {
		t.Errorf("a basket that was certainly not placed cannot be sent: %s", why)
	}
}

// Enter sends every leg that is listed, so a basket that was sent and then changed
// says that the legs of before are still among them.
func TestAChangedBasketSaysThatItWasSent(t *testing.T) {
	const again = "sends every leg that is listed again"
	h, p := basketHand(t, basketLeg(sampleCall, trade.Sell, "65"), basketLeg(samplePut, trade.Sell, "65"))
	flat := func() string { return strings.Join(strings.Fields(h.view()), " ") }
	lacks(t, flat(), again)
	h.keys("+") // it was not sent yet
	lacks(t, flat(), again)
	h.f.Tickets.Reports = []ticket.Report{{ID: 9, Request: ticket.PlaceBasket{Legs: p.legs}, State: ticket.Accepted}}
	wants(t, flat(), "This basket was sent")
	lacks(t, flat(), again)
	h.keys("+")
	wants(t, flat(), again)
	h.keys("x") // the other leg went out too
	wants(t, flat(), again)

	// Once every leg is gone, what comes next is a new basket.
	h.keys("x")
	p.Take(h.host, h.f, ticket.Place{Order: basketLeg(samplePut, trade.Buy, "65")})
	lacks(t, flat(), again)
}

// A form that was closed with esc changes nothing about what the next leg means.
func TestBasketAfterAFormThatWasClosed(t *testing.T) {
	h, p := basketHand(t, basketLeg(sampleCall, trade.Sell, "65"), basketLeg(samplePut, trade.Sell, "65"))
	h.keys("e") // and then esc, which the basket does not see
	h.f.Tickets.Reports = []ticket.Report{{ID: 9, Request: ticket.PlaceBasket{Legs: p.legs}, State: ticket.Accepted}}
	h.view()
	p.Take(h.host, h.f, ticket.Place{Order: basketLeg(samplePut, trade.Buy, "65")})
	if len(p.legs) != 1 || p.legs[0].Side != trade.Buy {
		t.Errorf("the legs that were sent go out again with the new one: %+v", p.legs)
	}
	wants(t, h.view(), "This is a new basket")
}

// Once it was sent, the basket says what the account has traded.
func TestBasketInPrivate(t *testing.T) {
	h, p := basketHand(t, basketLeg(sampleCall, trade.Buy, "195"), basketLeg(samplePut, trade.Sell, "130"))
	h.f.Width = 110
	h.f.Private = true
	wants(t, h.view(), "195", "Worth now") // a plan, as in the form of an order
	limit := p.legs[0]
	limit.PriceType, limit.Price = trade.PriceLimit, dec("77.35")
	p.Take(h.host, h.f, ticket.Place{Order: limit})
	h.f.Tickets.Reports = []ticket.Report{{ID: 9, Request: ticket.PlaceBasket{Legs: p.legs}, State: ticket.Accepted}}
	h.settle()
	wants(t, h.view(), "This basket was sent", Masked, "NIFTY29DEC2624500CE", "SELL")
	lacks(t, h.view(), "195", "130", "77.35", " 3 ", "Worth now", "INR")
	h.keys("+") // an edited one still tells most of it
	lacks(t, h.view(), "260", "130", "77.35", "Worth now")
	h.f.Private = false
	wants(t, h.view(), "130", "77.35", "Worth now")
}

func TestBasketProblems(t *testing.T) {
	h, p := basketHand(t, basketLeg(sampleCall, trade.Sell, "65"), basketLeg(samplePut, trade.Sell, "65"))
	h.host.problems = []ticket.Problem{{Leg: 0, Field: ticket.FieldQuantity, Text: "above the freeze limit"}}
	if reviewed, _, _ := h.requests("enter"); len(reviewed) != 0 {
		t.Error("a basket with a problem is reviewed")
	}
	wants(t, h.view(), "! leg 1: above the freeze limit")
	if p.Selected(h.f) != sampleCall {
		t.Errorf("the leg with the problem is not selected but %v", p.Selected(h.f))
	}
	h.keys("+")
	lacks(t, h.view(), "freeze limit")

	delete(h.f.Desk.Prices, samplePut)
	wants(t, h.view(), "Worth now: not known, there is no price for")

	h, p = basketHand(t)
	for i := range trade.MaxBasketLegs + 1 {
		p.Take(h.host, h.f, ticket.Place{Order: basketLeg(option(20000+i, market.Call), trade.Buy, "65")})
	}
	if len(p.legs) != trade.MaxBasketLegs {
		t.Errorf("the basket has %d legs", len(p.legs))
	}
	h.f.Height = 30
	wants(t, h.view(), "NIFTY29DEC2620020CE was not added")
	if why := h.press("+"); why != "the lot size is still being read" {
		t.Errorf("+: %q", why)
	}
}

func TestBasketNeeds(t *testing.T) {
	h, p := basketHand(t, basketLeg(sampleCall, trade.Sell, "65"), basketLeg(samplePut, trade.Sell, "65"))
	needs := desk.Merge(p.Needs(h.f))
	if len(needs.Prices) != 2 || len(needs.Details) != 2 {
		t.Errorf("%+v", needs)
	}
}
