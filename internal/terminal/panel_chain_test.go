package terminal

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/alert"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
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

	// What is held far away takes its room before it comes on screen, so that no column
	// moves then or goes.
	for _, width := range []int{70, 116} {
		h, p := chainHand(t, width, 27)
		h.f.Desk.Positions.Rows = book
		h.f.Height = 12
		marks := func() (widths []int) {
			h.view()
			for _, place := range p.drawn {
				if place.title == chainLots {
					widths = append(widths, place.to-place.from)
				}
			}
			return append(widths, len(p.drawn))
		}
		before := marks()
		h.keys("home")
		if after := marks(); !slices.Equal(before, after) {
			t.Errorf("width %d: the room for the lots and the number of columns change from %v to %v", width, before, after)
		}
	}
}

// One quantity that nobody could read makes the sum unknown, and never the sum of the rest.
func TestChainNets(t *testing.T) {
	f := sampleFrame(76, 17, false)
	position := func(product market.Product, quantity decimal.NullDecimal) desk.Position {
		return desk.Position{Position: trade.Position{Ref: sampleCall, Product: product, Quantity: quantity}}
	}
	known, unknown := position(market.ProductNRML, null("65")), position(market.ProductMIS, decimal.NullDecimal{})
	for _, test := range []struct {
		rows  []desk.Position
		valid bool
		net   string
	}{
		{[]desk.Position{known, known}, true, "130"},
		{[]desk.Position{known, unknown}, false, ""},
		{[]desk.Position{unknown, known}, false, ""},
		{[]desk.Position{unknown}, false, ""},
	} {
		f.Desk.Positions.Rows = test.rows
		if got, held := chainNets(f)[sampleCall]; !held || got.Valid != test.valid || got.Valid && !got.Decimal.Equal(dec(test.net)) {
			t.Errorf("%d rows add up to %+v, held %t", len(test.rows), got, held)
		}
	}
	f.Desk.Positions.Rows = []desk.Position{position(market.ProductNRML, null("0"))}
	if _, held := chainNets(f)[sampleCall]; held {
		t.Error("a closed position is held")
	}
}

// The price of a contract without one is not zero.
func TestChainWithoutPrices(t *testing.T) {
	h, _ := chainHand(t, 76, 17)
	h.f.Desk.Prices = map[market.Ref]desk.Price{}
	wants(t, h.view(), Unknown, "at the money: not known")
	lacks(t, h.view(), "0.00")
}

func TestChainNeedsWhatIsOnScreen(t *testing.T) {
	h, p := chainHand(t, 76, 12) // eight strikes fit
	longChain(&h.f, 0, 214)
	h.f.Prefs.Chain.All, h.f.Prefs.Chain.Strikes = true, 50
	for _, key := range []string{"m", "pgdown", "home", "end", "pgup"} {
		h.keys(key)
		h.view()
		needs := p.Needs(h.drawing())
		if n := len(needs.Prices); n > 2*(8+6)+1 || !slices.Contains(needs.Prices, p.Selected(h.drawing())) || len(needs.Details) != 0 || !needs.Chain.All {
			t.Errorf("after %s %d prices are needed, chain %+v: %v", key, n, needs.Chain, needs.Prices)
		}
	}
	// The chart beside it is of the same chain, or the two would take turns.
	chart := newHand(t, panelOf(t, PanelUnderlying), h.f).panel.Needs(h.f)
	if chart.Chain == nil || *chart.Chain != *p.Needs(h.drawing()).Chain {
		t.Errorf("the chart of the underlying needs %+v", chart.Chain)
	}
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
}

// The keys go from 5 on each side to 50 and then to all. What they save is good for a
// version of this program that does not know "all": it shows 50.
func TestChainStrikeKeys(t *testing.T) {
	h, p := chainHand(t, 76, 17)
	press := func(key string, strikes int, all bool, why string) {
		t.Helper()
		got := h.press(key)
		h.settle()
		if chain := h.f.Prefs.Chain; got != why || chain.Strikes != strikes || chain.All != all {
			t.Errorf("%s says %q and leaves %d on each side, all %t; want %q, %d, %t", key, got, chain.Strikes, chain.All, why, strikes, all)
		}
		if need := p.Needs(h.drawing()).Chain; need.Strikes != strikes || need.All != all {
			t.Errorf("after %s it needs %+v", key, need)
		}
	}
	press("[", 5, false, "")
	press("[", 5, false, "5 strikes on each side is the least")
	for strikes := 10; strikes <= 50; strikes += 5 {
		press("]", strikes, false, "")
	}
	press("]", 50, true, "")
	press("]", 50, true, "all strikes are shown")
	press("[", 50, false, "")
	press("[", 45, false, "")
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
	price.Ask, price.Stale = dec("101"), true
	h.f.Desk.Prices[option(24550, market.Put)] = price
	click("24,550", chainAsk, market.Put)
	if len(host.tickets) != 3 || !host.tickets[2].(ticket.Place).Order.Price.IsZero() {
		t.Errorf("a click on an old price begins with it: %+v", host.tickets[2:])
	}
	if len(host.reviewed) != 0 {
		t.Error("a click opens a review")
	}
}

// While another expiry is read, b must not sell or buy the contract of the one before.
func TestNoTicketWhileTheChainIsRead(t *testing.T) {
	h, p := chainHand(t, 76, 17)
	if !p.HasRows(h.drawing()) {
		t.Error("a chain on screen has no rows")
	}
	h.f.Desk.Chain = nil
	if f := h.drawing(); !p.HasRows(f) || p.Selected(f) != (market.Ref{}) {
		t.Errorf("while it is read: rows %t, selected %v", p.HasRows(f), p.Selected(f))
	}
	h.f.Prefs.Chain.Underlying = market.Ref{}
	if p.HasRows(h.drawing()) {
		t.Error("a pane without an underlying has rows")
	}
}

// The title is cut in a small window, so the reason of old figures has a line of its own.
func TestChainSaysWhyItIsOld(t *testing.T) {
	h, _ := chainHand(t, 76, 17)
	h.f.Desk.Chain.Problem = "the server sent no prices"
	h.f.Desk.Chain.At = sampleTime.Add(-4 * time.Minute)
	for _, all := range []bool{false, true} {
		h.f.Prefs.Chain.All, h.f.Desk.Chain.Listed = all, len(h.f.Desk.Chain.Rows)
		if got := h.view(); !strings.Contains(got, "4m old, because the server sent no prices") {
			t.Errorf("all %t:\n%s", all, got)
		}
	}
}

func TestChainCaption(t *testing.T) {
	h, p := chainHand(t, 76, 17)
	if got := p.Caption(h.drawing()); got != "NFO:NIFTY  29DEC26  5 days  10 each side" {
		t.Errorf("%q", got)
	}
	for _, test := range []struct {
		strikes, width int
		want           string
	}{
		{50, 10, "10 of 50 each side"}, // the rest is on its way, or cannot be read
		{50, 50, "50 each side"},
		{15, 50, "15 each side"}, // for the moment until they are read again
		{5, 5, "5 each side"},
		{50, 0, "50 each side"}, // nothing has been read yet
	} {
		chain := *h.f.Desk.Chain
		chain.Width = test.width
		h.f.Desk.Chain, h.f.Prefs.Chain.Strikes = &chain, test.strikes
		if got := p.Caption(h.drawing()); !strings.HasSuffix(got, "5 days  "+test.want) {
			t.Errorf("%d wanted and %d read: %q", test.strikes, test.width, got)
		}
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

// The title says what is there, and never more than is known.
func TestChainCaptions(t *testing.T) {
	h, p := chainHand(t, 76, 17)
	longChain(&h.f, 0, 214)
	read, reason := desk.Read{At: sampleTime}, "The list is not there"
	for _, test := range []struct {
		names         desk.Read
		listed, width int
		incomplete    bool
		plain, greeks string // what it says with bid and ask, and with Greeks
	}{
		{desk.Read{}, 0, 10, false, "all strikes, reading", "all strikes, reading"},
		{desk.Read{Busy: true}, 0, 50, false, "all strikes, reading", "all strikes, reading"},
		{read, 214, 50, false, "all 214 strikes", "all 214 strikes, Greeks for 50 each side"},
		{read, 214, 10, false, "all 214 strikes", "all 214 strikes, Greeks for 10 each side"},
		{read, 214, 0, false, "all 214 strikes", "all 214 strikes, no Greeks"},
		{read, 200, 50, true, "214 strikes, maybe not all", "214 strikes, maybe not all, Greeks for 50 each side"},
		{desk.Read{Problem: reason}, 0, 50, false, "no list of strikes: " + reason, "no list of strikes: " + reason},
		{desk.Read{At: sampleTime.Add(-time.Hour), Problem: reason}, 214, 50, false, "all 214 strikes", "all 214 strikes, Greeks for 50 each side"},
		{read, 0, 50, false, "the server lists no strikes", "the server lists no strikes"},
	} {
		for _, private := range []bool{false, true} {
			f := h.drawing()
			chain := *f.Desk.Chain
			chain.Names, chain.Listed, chain.Width, chain.Incomplete = test.names, test.listed, test.width, test.incomplete
			account := *f.Desk
			account.Chain = &chain
			f.Desk, f.Prefs.Chain.All, f.Prefs.Chain.Strikes = &account, true, 50
			if f.Private, f.Prefs.Private = private, private; private {
				f = redacted(f)
			}
			for greeks, want := range map[bool]string{false: test.plain, true: test.greeks} {
				f.Prefs.Chain.Greeks = greeks
				if private {
					want = strings.ReplaceAll(want, reason, desk.Hidden)
				}
				if got := p.Caption(f); got != "NFO:NIFTY  29DEC26  5 days  "+want {
					t.Errorf("private %t: %q, want %q", private, got, want)
				}
			}
		}
	}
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

	// While a ticket is open nothing is read beyond the money. An order must not be decided
	// on figures that look new.
	for _, test := range []struct {
		age  time.Duration
		text string
		warn bool
	}{{119 * time.Second, "OI from 1m ago", false}, {2 * time.Minute, "OI from 2m ago", true}, {time.Hour, "OI from 1h ago", true}} {
		chain.Read = desk.Read{At: sampleTime.Add(-test.age)}
		if got := strings.Contains(h.panel.View(h.drawing()), h.f.Theme.Warn.Render(test.text)); got != test.warn {
			t.Errorf("%q is a warning: %t", test.text, got)
		}
		wants(t, h.view(), test.text)
	}
}

// longChain gives a frame the strikes from one to before another, 50 apart. Strike 110
// is 24,500, at the money.
func longChain(f *Frame, from, to int) {
	chain := *f.Desk.Chain
	chain.Rows = nil
	leg := func(strike int, right market.Right) *desk.ChainLeg {
		return &desk.ChainLeg{Instrument: market.NewInstrument(market.Row{Symbol: option(strike, right).Symbol, Exchange: "NFO", Type: string(right), LotSize: dec("65"), TickSize: dec("0.05")})}
	}
	for i := from; i < to; i++ {
		strike := 19000 + 50*i
		chain.Rows = append(chain.Rows, desk.ChainRow{Strike: decimal.NewFromInt(int64(strike)), Call: leg(strike, market.Call), Put: leg(strike, market.Put)})
	}
	f.Desk.Chain = &chain
}

// lineOf returns on which line of the pane a strike is, or -1.
func lineOf(view, strike string) int {
	return slices.IndexFunc(strings.Split(view, "\n"), func(line string) bool {
		return strings.Contains(line, " "+strike+" ") || strings.Contains(line, " "+strike+"*")
	})
}

// The strikes on both sides of the money are what the trader wants to see first.
func TestChainMoneyInTheMiddle(t *testing.T) {
	for _, height := range []int{10, 12, 24, 60} {
		f := sampleFrame(76, height, false)
		longChain(&f, 0, 214)
		h := newHand(t, &chainPanel{right: market.Call}, f)
		middle := chainHead + (height-chainHead-chainFoot)/2
		at := func(after, strike string, want int) {
			t.Helper()
			if got := lineOf(h.view(), strike); got != want {
				t.Errorf("height %d, %s: %s is on line %d, want %d\n%s", height, after, strike, got, want, h.view())
			}
		}
		at("at the opening", "24,500", middle)
		h.f.Height -= 2 // a smaller window, before the trader has done anything
		at("in a smaller pane", "24,500", middle-1)
		h.f.Height += 2
		at("in the pane of before", "24,500", middle)
		h.keys("down")
		at("after down", "24,500", middle)
		at("after down", "24,550", middle+1)
		h.keys("end", "m")
		at("after m", "24,500", middle)
		h.panel.(Pointer).Wheel(h.host, h.f, 1)
		at("after the wheel", "24,500", middle)

		// The money moves on, and what is on screen stays.
		chain := *h.f.Desk.Chain
		chain.AtTheMoney = dec("24600")
		h.f.Desk.Chain = &chain
		at("after the market moved", "24,500", middle)
		h.keys("m")
		at("after m again", "24,600", middle)
	}
	// With fewer strikes than lines there is nothing to scroll.
	f := sampleFrame(76, 60, false)
	longChain(&f, 100, 121)
	if h := newHand(t, &chainPanel{right: market.Call}, f); lineOf(h.view(), "24,000") != chainHead {
		t.Errorf("the first strike is not on the first line:\n%s", h.view())
	}
}

// Strikes that come and go at the ends move nothing under the eyes of the trader.
func TestChainDoesNotJump(t *testing.T) {
	for _, height := range []int{12, 24, 60} {
		for _, keys := range [][]string{{"down"}, {"up", "up"}, {"home"}, {"end"}, {"pgup"}} {
			f := sampleFrame(76, height, false)
			longChain(&f, 100, 121) // 10 on each side
			h := newHand(t, &chainPanel{right: market.Call}, f)
			h.keys(keys...)
			strike := h.panel.(*chainPanel).strike
			text := chainStrike("NFO", strike)
			line := lineOf(h.view(), text)
			for _, rows := range [][2]int{{60, 161}, {0, 214}, {60, 214}, {60, 161}, {59, 162}} {
				longChain(&h.f, rows[0], rows[1])
				if got := lineOf(h.view(), text); got != line || line < chainHead {
					t.Errorf("height %d after %v: %s moves from line %d to %d with the strikes %v", height, keys, text, line, got, rows)
				}
			}
			if got := h.panel.(*chainPanel).strike; !got.Equal(strike) {
				t.Errorf("height %d after %v: %v is selected and not %v", height, keys, got, strike)
			}
		}
	}
}

// Between a drawing and a click the chain can change. The click is about what the trader
// saw.
func TestChainClickIsOnWhatWasDrawn(t *testing.T) {
	f := sampleFrame(76, 14, false)
	longChain(&f, 100, 121)
	p := &chainPanel{right: market.Call}
	h := newHand(t, p, f)
	host := &reviewHost{scriptHost: h.host}
	ask := func(strike string) (x, y int) {
		for _, place := range p.drawn {
			if place.title == chainAsk && place.right == market.Call {
				x = place.from
			}
		}
		return x, lineOf(h.view(), strike)
	}
	for _, strike := range []int{24400, 24500, 24600} {
		h.f.Desk.Prices[option(strike, market.Call)] = desk.Price{Last: dec("100"), Bid: dec("99"), Ask: dec("101"), At: sampleTime}
	}

	// The strike two lines above the selected one is clicked, and meanwhile the strikes have
	// moved down by two: the newest chain has the selected one there.
	x, y := ask("24,400")
	longChain(&h.f, 102, 121)
	p.Click(host, h.f, x, y)
	if len(host.tickets) != 0 || p.Selected(h.drawing()) != option(24400, market.Call) {
		t.Fatalf("a click on 24,400 selects %v and opens %v", p.Selected(h.drawing()), host.tickets)
	}
	if got := lineOf(h.view(), "24,400"); got != y {
		t.Errorf("the strike moves from line %d to %d after the click", y, got)
	}

	// A second click opens the ticket of the one that was clicked, and of no other.
	x, y = ask("24,400")
	longChain(&h.f, 60, 161)
	p.Click(host, h.f, x, y)
	if len(host.tickets) != 1 || host.tickets[0].(ticket.Place).Order.Ref != option(24400, market.Call) {
		t.Fatalf("the ticket is about %+v", host.tickets)
	}

	// Another expiry was chosen and is not drawn yet.
	x, y = ask("24,400")
	h.host.frame.Prefs = h.f.Prefs
	h.keys("e")
	h.f.Prefs = h.host.frame.Prefs
	p.Click(host, h.f, x, y)
	if len(host.tickets) != 1 || !p.strike.IsZero() {
		t.Errorf("a click on the expiry of before selects %v and opens %+v", p.strike, host.tickets[1:])
	}
}

// farChain is a long chain of which only the 10 strikes on each side of the money were
// read. The others are from the list.
func farChain(f *Frame) {
	longChain(f, 0, 214)
	chain := f.Desk.Chain
	chain.Width, chain.Listed, chain.Names = 10, 214, desk.Read{At: sampleTime}
	for i := range chain.Rows {
		for _, leg := range []*desk.ChainLeg{chain.Rows[i].Call, chain.Rows[i].Put} {
			if leg.Far = i < 100 || i > 120; !leg.Far {
				leg.Greeks = trade.Greeks{Delta: null("0.52"), OpenInterest: null("150000")}
			}
		}
	}
	f.Prefs.Chain.All, f.Prefs.Chain.Strikes = true, 50
}

// A strike far from the money has no Greeks, and says so. Its open interest came with its
// own quote, and has the age of that.
func TestChainFar(t *testing.T) {
	f := sampleFrame(110, 17, false)
	farChain(&f)
	last := option(19000+50*213, market.Call)
	price := desk.Price{Last: dec("1.15"), Bid: dec("1.10"), Ask: dec("1.20"), OpenInterest: null("4200"), InterestAt: sampleTime.Add(-40 * time.Second), Source: desk.SourceQuote, At: sampleTime}
	f.Desk.Prices[last] = price
	h := newHand(t, &chainPanel{right: market.Call}, f)
	wants(t, h.view(), "OI from 0s ago")
	lacks(t, h.view(), "no Greeks")

	h.keys("end")
	line := func() string { return strings.Split(h.view(), "\n")[lineOf(h.view(), "29,650")] }
	wants(t, line(), "1.15", "1.10", "1.20", "4,200")
	wants(t, h.view(), "OI from 40s ago")
	lacks(t, h.view(), "no Greeks")
	h.keys("up")
	wants(t, h.view(), "OI not known") // nobody asked for this one yet
	h.keys("down")

	h.f.Prefs.Chain.Greeks = true
	wants(t, h.view(), "no Greeks: read up to 10 strikes from the money", "OI from 40s ago")
	lacks(t, h.view(), "Greeks and OI from")
	wants(t, line(), "1.15", "4,200", Unknown)
	h.f.Desk.Chain.Width = 0 // the chain itself could not be read
	wants(t, h.view(), "ask 1.20  no Greeks ")
	h.f.Desk.Chain.Width = 10
	h.f.Prefs.Chain.Greeks = false

	price.InterestAt = sampleTime.Add(-3 * time.Minute)
	price.Stale, price.At = true, sampleTime.Add(-3*time.Minute)
	h.f.Desk.Prices[last] = price
	drawn := h.panel.View(h.drawing())
	if !strings.Contains(drawn, h.f.Theme.Warn.Render("OI from 3m ago")) || !strings.Contains(ansi.Strip(drawn), "from 3m ago  ") {
		t.Errorf("an old price and old open interest look new:\n%s", drawn)
	}

	// It can be traded like any other.
	host := &reviewHost{scriptHost: h.host}
	for _, action := range h.panel.Actions() {
		if action.ID == "chain.leg-buy" {
			if ok, why := action.Ready(h.f); !ok {
				t.Errorf("a leg cannot be added: %s", why)
			}
			action.Run(host, h.f)
		}
	}
	if leg := host.legs[0].(ticket.Place).Order; leg.Ref != last || !leg.Quantity.Equal(dec("65")) {
		t.Errorf("the leg is %+v", leg)
	}
	if got := h.panel.(*chainPanel).Selected(h.f); got != last {
		t.Errorf("b would be about %v", got)
	}
}

// An old bid and ask are dim and have their age, also of a contract that has no last price.
// Where only the last price is shown there is nothing to be old. A watchlist also has the
// bid and the ask.
func TestChainOldBidAndAsk(t *testing.T) {
	f := sampleFrame(110, 17, false)
	farChain(&f)
	last := option(19000+50*213, market.Call)
	f.Desk.Prices[last] = desk.Price{Bid: dec("1.10"), Ask: dec("1.20"), Stale: true, At: sampleTime.Add(-3 * time.Minute)}
	h := newHand(t, &chainPanel{right: market.Put}, f)
	h.keys("end")
	drawn := strings.Split(h.panel.View(h.drawing()), "\n")[lineOf(h.view(), "29,650")]
	if before, _, _ := strings.Cut(drawn, "|"); !strings.Contains(ansi.Strip(before), "1.10") || before != h.f.Theme.Dim.Render(ansi.Strip(before)) {
		t.Errorf("the old bid is not dim: %q", drawn)
	}
	h.keys("left")
	wants(t, h.view(), "bid 1.10  ask 1.20  from 3m ago")

	h.f.Prefs.Watchlists = []prefs.Watchlist{{Name: "Far", Symbols: []market.Ref{last}}}
	h.f.Alerts.Alerts = []alert.Alert{{ID: "a1", Ref: last, Direction: alert.Crosses, Level: dec("2"), State: alert.Waiting}}
	h.f.Desk.Positions.Rows = []desk.Position{{Position: trade.Position{Ref: last, Product: market.ProductNRML, Quantity: null("65")}}}
	h.f.Symbol = last
	for _, id := range []PanelID{PanelAlerts, PanelPositions, PanelAlert} {
		view := newHand(t, panelOf(t, id), h.f).view()
		wants(t, view, last.Symbol, Unknown)
		lacks(t, view, "3m")
	}
	wants(t, newHand(t, panelOf(t, PanelWatchlist), h.f).view(), "-- 3m", "1.10  1.20")

	// Nor do they look new when this program stands still.
	f.Desk.Prices[last] = desk.Price{Bid: dec("1.10"), Ask: dec("1.20"), At: sampleTime}
	f.Now = sampleTime.Add(time.Minute)
	if got := aged(f).Desk.Prices[last]; !got.Stale {
		t.Errorf("a minute after the last snapshot the price is %+v", got)
	}
}

// A strike can have only one of the two contracts.
func TestChainEmptySide(t *testing.T) {
	f := sampleFrame(76, 17, false)
	farChain(&f)
	f.Desk.Chain.Rows[111].Call = nil // 24,550
	f.Desk.Prices[option(24550, market.Put)] = desk.Price{Last: dec("80"), Bid: dec("79.95"), Ask: dec("80.05"), Source: desk.SourceLive, At: sampleTime}
	p := &chainPanel{right: market.Call}
	h := newHand(t, p, f)
	h.view()
	h.keys("down")
	if got := p.Selected(h.drawing()); got != (market.Ref{}) {
		t.Errorf("the call that is not there is %v", got)
	}
	if why := h.press("l"); why != "choose a contract first" {
		t.Errorf("a leg without a contract: %q", why)
	}
	wants(t, h.view(), "Nothing is selected")
	h.keys("down")
	if got := p.Selected(h.drawing()); got != option(24600, market.Call) {
		t.Errorf("below it is %v", got)
	}
	h.keys("up", "right")
	if got := p.Selected(h.drawing()); got != option(24550, market.Put) {
		t.Errorf("the put is %v", got)
	}
	// Two clicks on the empty side open nothing.
	host := &reviewHost{scriptHost: h.host}
	y := lineOf(h.view(), "24,550")
	for range 2 {
		h.view()
		for _, place := range p.drawn {
			if place.title == chainAsk && place.right == market.Call {
				p.Click(host, h.f, place.to-2, y)
				break
			}
		}
	}
	if len(host.tickets) != 0 || p.Selected(h.drawing()) != (market.Ref{}) {
		t.Errorf("clicks where nothing is open %v and select %v", host.tickets, p.Selected(h.drawing()))
	}
}

// allStrikes gives a frame all strikes of the expiry, read up to 50 on each side of the
// money. With maybe the server may have more of them than it sent.
func allStrikes(f *Frame, maybe, greeks bool) {
	farChain(f)
	f.Desk.Chain.Width, f.Desk.Chain.Incomplete, f.Prefs.Chain.Greeks = 50, maybe, greeks
	for i := range f.Desk.Chain.Rows {
		row := &f.Desk.Chain.Rows[i]
		for _, leg := range []*desk.ChainLeg{row.Call, row.Put} {
			if leg.Far = i < 60 || i > 160; !leg.Far {
				leg.Greeks = trade.Greeks{Delta: null("0.52"), IV: null("12.4"), OpenInterest: null("150000")}
			}
		}
	}
}

// The end of a title is cut in a small window. That strikes may be missing, and how far the
// Greeks go, must be readable in every window all the same.
func TestChainSaysInEveryWindowWhatIsMissing(t *testing.T) {
	const options, basket = 1, 4 // the workspaces that have a chain
	for _, size := range [][2]int{{80, 24}, {110, 30}, {110, 40}, {120, 40}, {200, 60}} {
		for workspace, underlying := range map[int]string{options: "NIFTY", basket: "BANKNIFTY"} {
			for _, test := range []struct {
				maybe, greeks bool
				says, lacks   []string
			}{
				{false, false, nil, []string{"maybe", "Greeks for"}},
				{false, true, []string{"Greeks for 50 each side"}, []string{"maybe"}},
				{true, false, []string{"maybe not all"}, []string{"Greeks for"}},
				{true, true, []string{"maybe not all", "Greeks for 50 each side"}, nil},
			} {
				inRig(t, size[0], size[1], func(f *Frame) {
					allStrikes(f, test.maybe, test.greeks)
					f.Prefs.Chain.Underlying.Symbol, f.Desk.Chain.Need.Underlying.Symbol = underlying, underlying
				}, func(r *rig) {
					r.do(func() { r.m.goTo(workspace); r.m.Show(PanelChain) })
					wants(t, r.screen(), append(test.says, " 24,500*", " OI ")...)
					lacks(t, r.screen(), test.lacks...)
				})
			}
		}
	}
	for _, size := range [][2]int{{80, 24}, {110, 40}} {
		for what, maybe := range map[string]bool{"chain-all": false, "chain-maybe": true} {
			inRig(t, size[0], size[1], func(f *Frame) { busy(f); allStrikes(f, maybe, true) }, func(r *rig) {
				for workspace, name := range map[int]string{options: "", basket: "-basket"} {
					r.m.now = sampleTime
					r.do(func() { r.m.goTo(workspace); r.m.Show(PanelChain) })
					golden(t, fmt.Sprintf("trade-%s%s-%dx%d", what, name, size[0], size[1]), r.screen())
				}
			})
		}
	}
}

// The line under the strikes is a warning when some may be missing, and takes the room of
// one strike only when it has something to say.
func TestChainNote(t *testing.T) {
	read, reason := desk.Read{At: sampleTime}, "The list is not there"
	for _, test := range []struct {
		names         desk.Read
		listed, width int
		maybe         bool
		plain, greeks string // the line with bid and ask, and with Greeks
		warns         bool
	}{
		{desk.Read{}, 0, 10, false, "", "all strikes, reading", false},
		{read, 214, 50, false, "", "all 214 strikes, Greeks for 50 each side", false},
		{read, 214, 10, false, "", "all 214 strikes, Greeks for 10 each side", false},
		{read, 214, 0, false, "", "all 214 strikes, no Greeks", false},
		{read, 200, 50, true, "214 strikes, maybe not all", "maybe not all, Greeks for 50 each side", true},
		{desk.Read{Problem: reason}, 0, 50, false, "no list of strikes: " + reason, "no list of strikes: " + reason, true},
		{desk.Read{At: sampleTime.Add(-time.Hour), Problem: reason}, 214, 50, false, "", "all 214 strikes, Greeks for 50 each side", false},
		{read, 0, 50, false, "the server lists no strikes", "the server lists no strikes", true},
	} {
		for greeks, want := range map[bool]string{false: test.plain, true: test.greeks} {
			h, p := chainHand(t, 51, 26) // beside the basket on a screen of 110 columns
			allStrikes(&h.f, test.maybe, greeks)
			h.f.Desk.Chain.Names, h.f.Desk.Chain.Listed, h.f.Desk.Chain.Width = test.names, test.listed, test.width
			drawn, strikes := h.panel.View(h.drawing()), 22
			if line := strings.Split(h.view(), "\n")[23]; want != "" {
				strikes--
				if strings.TrimSpace(line) != want {
					t.Errorf("greeks %t: the line is %q, want %q", greeks, line, want)
				}
				if warns := strings.Contains(drawn, h.f.Theme.Warn.Render(Left("  "+want, 51))); warns != test.warns {
					t.Errorf("%q is a warning: %t", want, warns)
				}
			}
			if len(p.shown) != strikes || !strings.Contains(h.view(), "NIFTY29DEC2624500CE  bid") {
				t.Errorf("greeks %t, %q: %d strikes are on screen, want %d\n%s", greeks, want, len(p.shown), strikes, h.view())
			}
			h.f.Prefs.Chain.All = false
			lacks(t, h.view(), "maybe", "Greeks for", "no list", "no strikes")
		}
	}

	// With Greeks the line is there from the start, so that the list moves nothing.
	h, _ := chainHand(t, 76, 17)
	allStrikes(&h.f, false, true)
	h.f.Desk.Chain.Names, h.f.Desk.Chain.Listed = desk.Read{Busy: true}, 0
	line := lineOf(h.view(), "24,500")
	h.f.Desk.Chain.Names, h.f.Desk.Chain.Listed = read, 214
	if got := lineOf(h.view(), "24,500"); got != line {
		t.Errorf("the money moves from line %d to %d when the list comes", line, got)
	}
	// The reason is a text of the server.
	h.f.Desk.Chain.Names, h.f.Desk.Chain.Listed, h.f.Private = desk.Read{Problem: reason}, 0, true
	h.f.Desk = h.f.Desk.Redacted()
	lacks(t, h.view(), reason)
	wants(t, h.view(), "no list of strikes: "+desk.Hidden)
}

// The whole program with more strikes than the server sends for one search, in small
// windows: from the first 10 to all of them, on to one far from the money, and an order for
// exactly that one.
func TestAllStrikesInTheProgram(t *testing.T) {
	expiry := market.Date{Year: 2026, Month: time.December, Day: 29}
	contracts := append(fakeoa.ContractsFrom(), fakeoa.Ladder("NIFTY", "NFO", expiry, "19000", "50", 300)...)
	for _, size := range [][2]int{{80, 24}, {110, 40}} {
		onServerOf(t, contracts, size[0], size[1], func(l *live) {
			l.chain()
			l.has("10 each side")
			l.server.Behave(func(b *fakeoa.Behavior) { b.Queue = 20 * time.Millisecond })
			for range 9 {
				l.tap("]")
			}
			l.wait(500 * time.Millisecond)
			l.has("maybe not all") // the names are there before the figures
			l.wait(10 * time.Second)
			l.has("maybe not all")
			l.hasNot("Greeks for")
			l.tap("g")
			l.has("maybe not all", "Greeks for 50 each side", "24,500*|")

			l.tap("end")
			l.wait(3 * time.Second)
			far := option(31450, market.Call) // the last of 250 strikes
			l.has("31,450 |", far.Symbol+"  bid ", "no Greeks", "maybe not all")
			l.tap("b")
			l.wait(time.Second)
			l.has("New BUY order", far.Symbol)
			l.tap("enter")
			l.confirm(far.Symbol)
			l.sent("/placeorder")
			if orders := l.server.Orders(trade.ModeLive); orders[len(orders)-1].Ref != far {
				t.Errorf("the order is for %v", orders[len(orders)-1].Ref)
			}

			l.tap("m", "[")
			l.wait(5 * time.Second)
			l.has("50 each side", "24,500*|")
			l.hasNot("maybe not all")
			for _, r := range l.server.Requests("/optionchain") {
				if _, there := r.Body["strike_count"]; !there {
					t.Error("the whole chain was asked for")
				}
			}
		})
	}
}
