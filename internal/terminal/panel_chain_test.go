package terminal

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// withChain gives a frame a chain from 24,000 to 25,000 with prices of all contracts.
func withChain(f *Frame) {
	chain := *f.Desk.Chain
	chain.Rows = nil
	greek := func(value float64) decimal.NullDecimal { return decimal.NewNullDecimal(decimal.NewFromFloat(value)) }
	for i := range 21 {
		strike := decimal.NewFromInt(int64(24000 + 50*i))
		row := desk.ChainRow{Strike: strike}
		for _, right := range []market.Right{market.Call, market.Put} {
			ref := market.Ref{Exchange: "NFO", Symbol: "NIFTY29DEC26" + strike.String() + string(right)}
			away := float64(i - 10)
			delta, last := 0.52-0.04*away, 101.5-24*away*0.8
			if right == market.Put {
				delta, last = delta-1, 88+20*away*0.8
			}
			last = max(last, 1.05)
			leg := &desk.ChainLeg{
				Instrument: market.NewInstrument(market.Row{Symbol: ref.Symbol, Exchange: ref.Exchange, Type: string(right), LotSize: dec("65"), TickSize: dec("0.05")}),
				Greeks: trade.Greeks{
					OpenInterest: decimal.NewNullDecimal(decimal.NewFromInt(int64(150000 - 4100*i))), IV: greek(12.4 + 0.1*away),
					Delta: greek(delta), Gamma: greek(0.0011), Theta: greek(-8.2), Vega: greek(14.1),
				},
			}
			if ref != sampleCall && ref != samplePut {
				price := leg.Instrument.RoundPrice(decimal.NewFromFloat(last), market.RoundNearest)
				f.Desk.Prices[ref] = desk.Price{Last: price, Bid: price.Sub(dec("0.05")), Ask: price.Add(dec("0.05")), Volume: null("12000"), Source: desk.SourceLive, At: sampleTime}
			}
			if right == market.Call {
				row.Call = leg
			} else {
				row.Put = leg
			}
		}
		chain.Rows = append(chain.Rows, row)
	}
	f.Desk.Chain = &chain
}

func chainHand(t *testing.T, width, height int) (*hand, *chainPanel) {
	t.Helper()
	f := sampleFrame(width, height, false)
	withChain(&f)
	p := &chainPanel{right: market.Call}
	return newHand(t, p, f), p
}

func option(strike int, right market.Right) market.Ref {
	return market.Ref{Exchange: "NFO", Symbol: fmt.Sprintf("NIFTY29DEC26%d%s", strike, right)}
}

// change makes the preferences of the host those of the next frame, as the shell does.
func (h *hand) settle() {
	h.f.Prefs = h.host.frame.Prefs
	h.view()
}

func TestChainSelection(t *testing.T) {
	h, p := chainHand(t, 76, 17)
	at := func(want market.Ref) {
		t.Helper()
		if got := p.Selected(h.drawing()); got != want {
			t.Errorf("%v is selected, want %v\n%s", got, want, h.view())
		}
	}
	at(sampleCall) // at the money
	wants(t, h.view(), "24,500*|", "CALLS", "PUTS", "* at the money, NIFTY 24,512.35", "NIFTY29DEC2624500CE  bid 101.45  ask 101.55")
	h.keys("right")
	at(samplePut)
	h.keys("down")
	at(option(24550, market.Put))
	h.keys("end")
	at(option(25000, market.Put))
	wants(t, h.view(), "25,000")
	h.keys("left", "m")
	at(sampleCall)

	// The market moves: the selection stays, and the mark goes.
	chain := *h.f.Desk.Chain
	chain.AtTheMoney = dec("24600")
	h.f.Desk.Chain = &chain
	at(sampleCall)
	wants(t, h.view(), "24,600*|")

	// The strike has left the chain: nothing is selected, and no key works on another.
	short := chain
	short.Rows = chain.Rows[15:]
	h.f.Desk.Chain = &short
	h.view()
	at(market.Ref{})
	for _, key := range []string{"l", "L", "enter"} {
		if why := h.press(key); why != "choose a contract first" {
			t.Errorf("%s: %q", key, why)
		}
	}
	h.keys("m")
	wants(t, h.view(), "Nothing is selected")
}

func TestChainLegs(t *testing.T) {
	h, _ := chainHand(t, 76, 17)
	host := &reviewHost{scriptHost: h.host}
	for _, action := range h.panel.Actions() {
		if action.ID == "chain.leg-buy" || action.ID == "chain.leg-sell" {
			action.Run(host, h.f)
		}
	}
	for i, side := range []trade.Side{trade.Buy, trade.Sell} {
		want := ticket.Place{Order: trade.NewOrder{Ref: sampleCall, Side: side, PriceType: trade.PriceMarket, Product: market.ProductNRML, Quantity: dec("65")}}
		if !same(host.legs[i], want) {
			t.Errorf("the leg is %+v, want %+v", host.legs[i], want)
		}
	}
}

func TestChainColumns(t *testing.T) {
	for _, test := range []struct {
		width  int
		greeks bool
		wants  []string
		lacks  []string
	}{
		{76, false, []string{"LAST", "BID", "ASK"}, []string{"DELTA", "VOLUME"}},
		{70, false, []string{"LAST", "BID", "ASK", "OI"}, []string{"VOLUME"}}, // beside the charts of a screen of 120 columns
		{76, true, []string{"LAST", "DELTA", "IV", "OI"}, []string{"BID", "VEGA"}},
		{116, true, []string{"LAST", "DELTA", "IV", "OI", "THETA", "GAMMA", "VEGA"}, nil},
		{40, true, []string{"LAST", "STRIKE", "DELTA"}, []string{"VEGA"}},
	} {
		h, _ := chainHand(t, test.width, 17)
		h.f.Prefs.Chain.Greeks = test.greeks
		titles := strings.Split(h.view(), "\n")[1]
		wants(t, titles, test.wants...)
		lacks(t, titles, test.lacks...)
	}
	h, _ := chainHand(t, 76, 17)
	h.keys("g")
	h.settle()
	wants(t, h.view(), "DELTA", "0.52", "-0.48", "Greeks and OI from 0s ago")
}

// The strikes that are held are marked beside the strike, long or short, without a color.
func TestChainHeld(t *testing.T) {
	position := func(ref market.Ref, product market.Product, quantity string) desk.Position {
		return desk.Position{Position: trade.Position{Ref: ref, Product: product, Quantity: null(quantity)}}
	}
	book := []desk.Position{
		position(sampleCall, market.ProductNRML, "-130"),
		position(sampleCall, market.ProductMIS, "65"),
		position(option(24550, market.Put), market.ProductNRML, "-650"),
		position(option(24600, market.Call), market.ProductNRML, "0"), // closed
		position(option(24650, market.Call), market.ProductNRML, "100"),
		position(option(24700, market.Call), market.ProductNRML, "65"),
		position(option(24700, market.Call), market.ProductMIS, "-65"),
		{Position: trade.Position{Ref: option(24750, market.Put), Product: market.ProductNRML}}, // a quantity nobody could read
		position(market.Ref{Exchange: "BFO", Symbol: sampleCall.Symbol}, market.ProductNRML, "6500"),
	}
	for _, test := range []struct {
		width   int
		private bool
		rows    map[string]string // the middle of the row of a strike
	}{
		{116, false, map[string]string{
			"24,450": "    | 24,450 |    ", "24,500": "  -1| 24,500*|    ", "24,550": "    | 24,550 |-10 ", "24,600": "    | 24,600 |    ",
			"24,650": "+1.54| 24,650 |  ", "24,700": "   0| 24,700 |    ", "24,750": "    | 24,750 |--  ",
		}},
		{70, false, map[string]string{
			"24,450": " | 24,450 | ", "24,500": " S 24,500*| ", "24,550": " | 24,550 S ", "24,600": " | 24,600 | ",
			"24,650": " L 24,650 | ", "24,700": " 0 24,700 | ", "24,750": " | 24,750 ? ",
		}},
		{116, true, map[string]string{"24,450": "   | 24,450 |   ", "24,500": "***| 24,500*|   ", "24,550": "   | 24,550 |***", "24,650": "***| 24,650 |   "}},
		{70, true, map[string]string{"24,450": " | 24,450 | ", "24,500": " ? 24,500*| ", "24,550": " | 24,550 ? ", "24,650": " ? 24,650 | "}},
	} {
		h, _ := chainHand(t, test.width, 27)
		h.f.Desk.Positions.Rows = book
		if h.f.Private = test.private; test.private {
			h.f.Desk = h.f.Desk.Redacted()
		}
		view := h.view()
		for strike, want := range test.rows {
			wants(t, view, want)
			if strings.Count(view, strike) != 1 {
				t.Errorf("the strike %s is not there once", strike)
			}
		}
		titles := strings.Split(view, "\n")[1]
		wants(t, titles, "LAST", chainBid, chainAsk, "OI")
		if test.private {
			lacks(t, view, "-1|", "|-10", "+1", " 0|", "held -", " S ", " L ")
			wants(t, view, "held *** lots")
		} else {
			wants(t, view, "ask 101.55  held -1 lots")
		}
	}

	narrow, _ := chainHand(t, 28, 27) // the last price is always there, and the lots only beside it
	narrow.f.Desk.Positions.Rows = book
	wants(t, narrow.view(), "101.50 S 24,500*|  88.00")

	h, p := chainHand(t, 70, 27) // what is held far away moves no column when it comes on screen
	h.f.Desk.Positions.Rows = book
	h.f.Height = 12
	h.view()
	before := slices.Clone(p.drawn)
	h.keys("home")
	h.view()
	if !slices.Equal(before, p.drawn) {
		t.Errorf("the columns move from %v to %v", before, p.drawn)
	}
}

// The price of a contract without one is not zero.
func TestChainWithoutPrices(t *testing.T) {
	h, _ := chainHand(t, 76, 17)
	h.f.Desk.Prices = map[market.Ref]desk.Price{}
	wants(t, h.view(), Unknown, "at the money: not known")
	lacks(t, h.view(), "0.00")
}

func TestChainNeeds(t *testing.T) {
	h, p := chainHand(t, 76, 12) // eight strikes fit
	needs := p.Needs(h.drawing())
	if needs.Chain == nil || needs.Chain.Underlying.Symbol != "NIFTY" || needs.Chain.Strikes != 10 {
		t.Errorf("the chain needed is %+v", needs.Chain)
	}
	if len(needs.Details) != 0 {
		t.Error("the details of the whole chain would be read one by one")
	}
	if n := len(needs.Prices); n > 2*(8+6)+1 || !slices.Contains(needs.Prices, sampleCall) || !slices.Contains(needs.Prices, sampleIndex) {
		t.Errorf("%d prices are needed: %v", n, needs.Prices)
	}
	h.f.Prefs.Chain.Underlying = market.Ref{}
	if needs := p.Needs(h.drawing()); needs.Chain != nil || len(needs.Prices) != 0 {
		t.Errorf("without an underlying it needs %+v", needs)
	}
	wants(t, h.view(), "Press u")
}

func TestChainExpiryAndUnderlying(t *testing.T) {
	h, p := chainHand(t, 76, 17)
	first, next := h.f.Desk.Chain.Expiries[0], h.f.Desk.Chain.Expiries[1]
	h.keys("down", "e")
	h.settle()
	if need := p.Needs(h.drawing()).Chain; need.Expiry != next {
		t.Fatalf("e needs the expiry %v", need.Expiry)
	}
	// Until the desk has it, the old chain is not shown as if it were this one, and
	// nothing in it can be bought.
	lacks(t, h.view(), "24,500")
	if why := h.press("l"); why == "" {
		t.Error("a leg of the old expiry is added")
	}
	chain := *h.f.Desk.Chain
	chain.Need.Expiry, chain.Expiry = next, next
	h.f.Desk.Chain = &chain
	wants(t, h.view(), "24,500*")
	if p.Selected(h.drawing()) != sampleCall {
		t.Errorf("a new expiry begins at %v and not at the money", p.Selected(h.drawing()))
	}
	if h.f.Prefs.Chain.Expiry != next { // so that the next start has it
		t.Errorf("the chosen expiry is not saved: %+v", h.f.Prefs.Chain)
	}
	h.keys("e") // it is the last one
	h.settle()
	if need := p.Needs(h.drawing()).Chain; need.Expiry != next {
		t.Errorf("after the last expiry comes %v", need.Expiry)
	}
	h.keys("E")
	h.settle()
	if need := p.Needs(h.drawing()).Chain; need.Expiry != first {
		t.Errorf("E goes to %v", need.Expiry)
	}

	h.keys("u")
	other := market.Ref{Exchange: "BFO", Symbol: "SENSEX"}
	h.host.found(h.host, desk.SearchResult{Ref: other, Options: true})
	h.settle()
	if need := p.Needs(h.drawing()).Chain; need.Underlying != other || !need.Expiry.IsZero() {
		t.Errorf("another underlying needs %+v", need)
	}
	lacks(t, h.view(), "24,500")

	h.keys("]")
	if n := h.host.frame.Prefs.Chain.Strikes; n != 15 {
		t.Errorf("] reads %d strikes", n)
	}
	for _, end := range []struct {
		key     string
		strikes int
		why     string
	}{
		{"]", 50, "50 strikes on each side is the most"},
		{"[", 5, "5 strikes on each side is the least"},
	} {
		why := ""
		for range 20 {
			h.settle()
			why = h.press(end.key)
		}
		if n := h.host.frame.Prefs.Chain.Strikes; n != end.strikes || why != end.why {
			t.Errorf("%s ends at %d strikes and says %q", end.key, n, why)
		}
	}
}

// The strike at the money is a block of its own color, whichever contract is selected and
// whether or not the pane has the focus. Without colors it is bold, and the star says it.
func TestChainMoneyHasAColor(t *testing.T) {
	h, _ := chainHand(t, 76, 17)
	palette, _ := prefs.PaletteOf(ThemeStandard)
	for _, on := range []Canvas{{Colors: true}, {Colors: true, Dark: true}, {Colors: true, Only256: true}, {Colors: true, Only16: true}, {}} {
		theme := NewTheme(palette, on)
		h.f.Theme = &theme
		for _, focused := range []bool{true, false} {
			h.f.Focused = focused
			if view, block := h.panel.View(h.drawing()), h.f.Theme.Money.Render("24,500*"); strings.Count(view, block) != 1 {
				t.Errorf("on %+v, focused %t, the strike at the money is not %q", on, focused, block)
			}
		}
		if s := h.f.Theme; on.Colors && (s.Money.Render("x") == s.Bold.Render("x") || s.Money.Render("x") == s.Pick.Render("x")) {
			t.Errorf("on %+v, at the money looks like something else", on)
		}
	}
}

func TestChainClick(t *testing.T) {
	h, p := chainHand(t, 76, 17)
	host := &reviewHost{scriptHost: h.host}
	click := func(row, title string, right market.Right) {
		t.Helper()
		for y, line := range strings.Split(h.view(), "\n") {
			if strings.Contains(line, "| "+row) {
				for _, place := range p.drawn {
					if place.title == title && place.right == right {
						p.Click(host, h.f, place.to-2, y)
						return
					}
				}
			}
		}
		t.Fatalf("there is no %s %s", row, title)
	}
	click("24,550", chainAsk, market.Put)
	if p.Selected(h.drawing()) != option(24550, market.Put) || len(host.tickets) != 0 {
		t.Errorf("the first click selects %v and opens %v", p.Selected(h.drawing()), host.tickets)
	}
	click("24,550", chainAsk, market.Put)
	click("24,550", chainBid, market.Put)
	if len(host.tickets) != 2 {
		t.Fatalf("clicks on the selected contract open %v", host.tickets)
	}
	price := h.f.Desk.Prices[option(24550, market.Put)]
	buy, sell := host.tickets[0].(ticket.Place).Order, host.tickets[1].(ticket.Place).Order
	if buy.Side != trade.Buy || !buy.Price.Equal(price.Ask) || sell.Side != trade.Sell || !sell.Price.Equal(price.Bid) {
		t.Errorf("the ask opens %+v, the bid %+v", buy, sell)
	}
	click("24,550", "LAST", market.Put)
	price.Bid = decimal.Zero
	h.f.Desk.Prices[option(24550, market.Put)] = price
	click("24,550", chainBid, market.Put)
	if len(host.tickets) != 2 {
		t.Errorf("a price that is not there opens a ticket: %+v", host.tickets[2:])
	}
	if len(host.reviewed) != 0 {
		t.Error("a click opens a review")
	}
}

func TestChainCaption(t *testing.T) {
	h, p := chainHand(t, 76, 17)
	if got := p.Caption(h.drawing()); got != "NFO:NIFTY  29DEC26  5 days  10 each side" {
		t.Errorf("%q", got)
	}
	h.f.Now = time.Date(2026, time.December, 28, 20, 0, 0, 0, time.UTC) // the 29th at the exchange
	if got := p.Caption(h.drawing()); !strings.Contains(got, "expires today") {
		t.Errorf("%q", got)
	}
	chain := *h.f.Desk.Chain
	chain.Rows, chain.Expiries = nil, nil
	h.f.Desk.Chain = &chain
	wants(t, h.view(), "no options here")
}

func TestChainCharts(t *testing.T) {
	f := sampleFrame(76, 17, false)
	underlying, contract := newHand(t, panelOf(t, PanelUnderlying), f), newHand(t, panelOf(t, PanelContract), f)
	needs := underlying.panel.Needs(f)
	if len(needs.Charts) != 1 || needs.Charts[0].Ref != sampleIndex || needs.Chain == nil || *needs.Chain != f.Desk.Chain.Need {
		t.Errorf("the underlying needs %+v, chain %+v", needs.Charts, needs.Chain)
	}
	wants(t, contract.view(), "Press enter on a contract")
	if needs := contract.panel.Needs(f); len(needs.Charts) != 0 {
		t.Errorf("the chart of a stock is drawn as the contract: %+v", needs.Charts)
	}
	f.Symbol = samplePut
	if needs := contract.panel.Needs(f); len(needs.Charts) != 1 || needs.Charts[0].Ref != samplePut {
		t.Errorf("the contract needs %+v", needs.Charts)
	}
	// After a start only the chart may be on screen, and still finds out what to show.
	f.Desk.Chain, f.Prefs.Chain = nil, prefs.Chain{Underlying: market.Ref{Exchange: "NFO", Symbol: "NIFTY"}, Strikes: 10}
	if needs := underlying.panel.Needs(f); needs.Chain == nil || needs.Chain.Underlying.Symbol != "NIFTY" {
		t.Errorf("without a chain the underlying needs %+v", needs)
	}
}

func TestChainFoot(t *testing.T) {
	h, _ := chainHand(t, 76, 17)
	lacks(t, h.view(), "INDEX:NIFTY 24,512.35 from")
	old := h.f.Desk.Prices[sampleIndex]
	old.Stale, old.At = true, sampleTime.Add(-90*time.Second)
	h.f.Desk.Prices[sampleIndex] = old
	wants(t, h.view(), "NIFTY 24,512.35 from 1m ago")
	chain := *h.f.Desk.Chain
	chain.Read = desk.Read{Problem: "the server has no prices yet"} // there is no good read
	h.f.Desk.Chain = &chain
	wants(t, h.view(), "OI not known")
	lacks(t, h.view(), "OI from")
}
