package terminal

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

func init() {
	Register(Spec{ID: PanelBasket, Title: "Basket", New: func() Panel { return &basketPanel{} }})
}

// basketPanel collects orders that go out together. It names each contract once,
// since the reply of the server could not be told apart otherwise.
type basketPanel struct {
	legs   []trade.NewOrder
	cursor sheetCursor
	// before is the newest report at the last change. A basket that was sent after
	// it is this one.
	before uint64
	// sent is the report of this very basket, if it went out and may have been placed.
	// It is kept here, because the trader can dismiss the report.
	sent uint64
	// traded is true once these legs went out, also after some of them were changed.
	// They then tell what the account holds.
	traded   bool
	problems []ticket.Problem
	note     string // what became of the last leg that was added
}

var basketColumns = []sheetColumn{
	{title: "#", right: true, rank: 5},
	{title: "SIDE"},
	{title: "LOTS", right: true, rank: 1},
	{title: "QTY", right: true},
	{title: "CONTRACT", tail: true},
	{title: "TYPE", rank: 2},
	{title: "PRICE", right: true, rank: 2},
	{title: "TRIGGER", right: true, rank: 6},
	{title: "PRODUCT", rank: 3},
	{title: sheetExchange, rank: 7},
	{title: "LAST", right: true, rank: 4},
}

func (p *basketPanel) Caption(Frame) string {
	switch len(p.legs) {
	case 0:
		return "empty"
	case 1:
		return "1 leg"
	}
	return fmt.Sprintf("%d legs", len(p.legs))
}

// Take adds the leg of a Place, or puts the one of a PlaceBasket in the place it was
// opened from. A leg that is added after the basket was sent begins a new one: the old
// legs would otherwise go out again with it. A contract with the symbol of a leg, but of
// another exchange, is refused: it is no new version of that leg.
func (p *basketPanel) Take(h Host, f Frame, request ticket.Request) {
	p.Follow(f)
	_, edited := request.(ticket.PlaceBasket)
	var legs []trade.NewOrder
	switch r := request.(type) {
	case ticket.Place:
		legs = []trade.NewOrder{r.Order}
	case ticket.PlaceBasket:
		legs = r.Legs
	}
	sent := p.sent != 0
	p.changed(f)
	if sent && !edited {
		p.legs, p.traded, p.note = nil, false, "This is a new basket. The one before was sent."
	}
	defer func() {
		if p.note != "" {
			h.Say(ticket.LevelWarning, p.note)
		} else if len(legs) > 0 {
			h.Say(ticket.LevelNote, Flat(legs[len(legs)-1].Name())+" is in the basket.")
		}
	}()
	for _, leg := range legs {
		at := slices.IndexFunc(p.legs, func(other trade.NewOrder) bool { return other.Symbol == leg.Symbol })
		switch {
		case at >= 0 && p.legs[at].Ref != leg.Ref:
			p.note = fmt.Sprintf("%s was not added: %s has the same symbol, so send them in two baskets.", Flat(leg.Name()), Flat(p.legs[at].Name()))
			return
		case at >= 0:
			p.legs[at] = leg
			if !edited {
				p.note = Flat(leg.Symbol) + " was here already, so its leg was replaced."
			}
		case len(p.legs) >= trade.MaxBasketLegs:
			p.note = fmt.Sprintf("%s was not added: a basket has at most %d legs.", Flat(leg.Symbol), trade.MaxBasketLegs)
			return
		default:
			p.legs = append(p.legs, leg)
		}
		p.cursor.key = leg.Symbol
	}
}

// changed forgets what was said about the basket as it was.
func (p *basketPanel) changed(f Frame) {
	p.problems, p.note, p.sent = nil, "", 0
	for _, r := range f.Tickets.Reports {
		p.before = max(p.before, r.ID)
	}
}

// keep prepares the basket for the next start of the terminal, whose reports are numbered
// anew. One that was sent stays so until it is changed.
func (p *basketPanel) keep() {
	p.before = 0
	if p.sent != 0 {
		p.sent = math.MaxUint64
	}
}

// Follow takes note of what became of the basket. Sending it again would double the
// position, unless it was certainly not placed.
func (p *basketPanel) Follow(f Frame) {
	for _, r := range f.Tickets.Reports {
		if _, basket := r.Request.(ticket.PlaceBasket); !basket || r.ID <= p.before {
			continue
		}
		switch {
		case r.State != ticket.NotSent:
			p.sent, p.traded = max(p.sent, r.ID), true
		case p.sent == r.ID:
			p.sent, p.traded = 0, false
		}
	}
}

func (p *basketPanel) keys() []string {
	keys := make([]string, len(p.legs))
	for i, leg := range p.legs {
		keys[i] = leg.Symbol
	}
	return keys
}

// picked returns the selected leg, or nil.
func (p *basketPanel) picked() *trade.NewOrder {
	if at := slices.Index(p.keys(), p.cursor.key); at >= 0 {
		return &p.legs[at]
	}
	return nil
}

func (p *basketPanel) Selected(Frame) market.Ref {
	if leg := p.picked(); leg != nil {
		return leg.Ref
	}
	return market.Ref{}
}

func (p *basketPanel) SelectedProduct(Frame) market.Product {
	if leg := p.picked(); leg != nil {
		return leg.Product
	}
	return ""
}

func (p *basketPanel) HasRows(Frame) bool { return len(p.legs) > 0 }

// Needs names the exact details as well: the freeze quantity is not in the chain.
func (p *basketPanel) Needs(Frame) desk.Needs {
	refs := ticket.Contracts(ticket.PlaceBasket{Legs: p.legs})
	return desk.Needs{Prices: refs, Details: refs}
}

func (p *basketPanel) Actions() []Action {
	leg := func(Frame) (bool, string) { return p.picked() != nil, "choose a leg first" }
	any := func(Frame) (bool, string) { return len(p.legs) > 0, "the basket is empty" }
	// edit makes the Run of a key that changes the selected leg.
	edit := func(change func(leg *trade.NewOrder)) func(Host, Frame) {
		return func(_ Host, f Frame) {
			change(p.picked())
			p.changed(f)
		}
	}
	actions := []Action{
		{ID: "basket.review", Name: "Review all legs, to send them together", Short: "review all", Keys: []string{enterKey}, Ready: func(f Frame) (bool, string) {
			if p.Follow(f); p.sent != 0 {
				return false, "this basket was sent already; change a leg, or empty it with X"
			}
			return any(f)
		}, Run: p.review},
		{ID: "basket.more", Name: "Add a lot to the leg", Short: "add a lot", Keys: []string{"+", "="}, Ready: p.canLot(1), Run: p.lot(1)},
		{ID: "basket.less", Name: "Take a lot off the leg", Short: "less", Keys: []string{"-"}, Ready: p.canLot(-1), Run: p.lot(-1)},
		{ID: "basket.side", Name: "Buy instead of sell, or the other way", Short: "buy or sell", Keys: []string{"t"}, Ready: leg, Run: edit(func(leg *trade.NewOrder) {
			if leg.Side == trade.Buy {
				leg.Side = trade.Sell
			} else {
				leg.Side = trade.Buy
			}
		})},
		{ID: "basket.edit", Name: "Change the leg in a form", Short: "change", Keys: []string{"e"}, Ready: leg, Run: func(h Host, _ Frame) {
			h.Ticket(ticket.PlaceBasket{Legs: []trade.NewOrder{*p.picked()}})
		}},
		{ID: "basket.product", Name: "Go to the next product", Short: "product", Keys: []string{"n"}, Ready: leg, Run: edit(func(leg *trade.NewOrder) {
			leg.Product = market.Lookup(leg.Exchange).NextProduct(leg.Product)
		})},
		{ID: "basket.remove", Name: "Remove the leg", Short: "remove", Keys: []string{"x"}, Ready: leg, Run: func(_ Host, f Frame) {
			at := slices.Index(p.keys(), p.cursor.key)
			p.legs = slices.Delete(p.legs, at, at+1)
			p.traded = p.traded && len(p.legs) > 0
			p.cursor.move(p.keys(), 0)
			p.changed(f)
		}},
		{ID: "basket.clear", Name: "Remove all legs", Keys: []string{"X"}, Ready: any, Run: func(h Host, f Frame) {
			h.Ask("Remove all legs from the basket?", func(Host) {
				p.legs, p.traded = nil, false
				p.changed(f)
			})
		}},
	}
	return append(actions, sheetActions(PanelBasket, func(_ Frame, by int) { p.cursor.move(p.keys(), by) })...)
}

// canLot says whether the quantity of the leg can be changed by so many lots.
func (p *basketPanel) canLot(by int) func(Frame) (bool, string) {
	return func(f Frame) (bool, string) {
		leg := p.picked()
		if leg == nil {
			return false, "choose a leg first"
		}
		lot := sheetInstrument(f, leg.Ref).LotSize
		switch {
		case !lot.IsPositive():
			return false, sheetNoLot
		case !leg.Quantity.Add(lot.Mul(decimal.NewFromInt(int64(by)))).IsPositive():
			return false, "a leg has at least one lot; x removes it"
		}
		return true, ""
	}
}

func (p *basketPanel) lot(by int) func(Host, Frame) {
	return func(_ Host, f Frame) {
		leg := p.picked()
		leg.Quantity = leg.Quantity.Add(sheetInstrument(f, leg.Ref).LotSize.Mul(decimal.NewFromInt(int64(by))))
		p.changed(f)
	}
}

func (p *basketPanel) review(h Host, _ Frame) {
	request := ticket.PlaceBasket{Legs: slices.Clone(p.legs)}
	if p.problems = h.Tickets().Check(request); len(p.problems) > 0 {
		if at := p.problems[0].Leg; at < len(p.legs) {
			p.cursor.key = p.legs[at].Symbol
		}
		return
	}
	h.Review(request)
}

func (p *basketPanel) Click(_ Host, _ Frame, _, y int) { p.cursor.click(p.keys(), y) }

func (p *basketPanel) Wheel(_ Host, _ Frame, lines int) { p.cursor.move(p.keys(), lines) }

func (p *basketPanel) View(f Frame) string {
	if len(p.legs) == 0 {
		return sheetNote(f, "The basket is empty.", "", "In the option chain, l adds a leg that buys and L one that sells. A ticket can add its order as a basket leg too.")
	}
	foot := p.foot(f)
	height := min(len(p.legs)+1, max(f.Height-len(foot), min(f.Height, 3)))
	lines := sheetDraw(f, basketColumns, sheetRows{p.keys(), func(i int) []sheetCell { return p.cells(f, i) }}, &p.cursor, height)
	return Block(append(lines, foot...), f.Width, f.Height)
}

// hidden reports whether quantities and prices of the legs are figures of the account
// that may not be shown now.
func (p *basketPanel) hidden(f Frame) bool { return f.Private && p.traded }

func (p *basketPanel) cells(f Frame, i int) []sheetCell {
	leg := p.legs[i]
	in := sheetInstrument(f, leg.Ref)
	lots := Unknown
	if n, whole := in.Lots(leg.Quantity); whole {
		lots = strconv.Itoa(n)
	}
	quantity := Unknown
	if leg.Quantity.IsPositive() {
		quantity = sheetQuantity(leg.Ref, leg.Quantity)
	}
	last := sheetCell{text: Price(in, f.Desk.Prices[leg.Ref].Last)}
	if f.Desk.Prices[leg.Ref].Stale {
		last.style = &f.Theme.Dim
	}
	price, trigger := sheetPrice(in, leg.Price), sheetPrice(in, leg.Trigger)
	if p.hidden(f) {
		lots, quantity, price, trigger = Masked, Masked, Masked, Masked
	}
	return []sheetCell{
		{text: strconv.Itoa(i + 1)},
		sheetSide(f, leg.Side),
		{text: lots},
		{text: quantity},
		{text: Flat(leg.Symbol)},
		{text: string(leg.PriceType)},
		{text: price},
		{text: trigger},
		{text: string(leg.Product)},
		{text: Flat(leg.Exchange), style: &f.Theme.Dim},
		last,
	}
}

// foot has what is wrong, and what the legs are worth now.
func (p *basketPanel) foot(f Frame) []string {
	lines := []string{""}
	say := func(text string, warn bool) {
		for _, line := range sheetWrap(text, f.Width-2) {
			if warn {
				line = f.Theme.Warn.Render(line)
			}
			lines = append(lines, "  "+line)
		}
	}
	switch {
	case p.sent != 0:
		say("This basket was sent. See what became of it in the order book. Change a leg, or empty it with X.", true)
	case p.traded:
		say("Legs of this basket were sent before, and enter sends every leg that is listed again. Remove those you do not want twice with x.", true)
	}
	for _, problem := range p.problems {
		say(fmt.Sprintf("! leg %d: %s", problem.Leg+1, sheetProblem(f, problem)), true)
	}
	if p.note != "" {
		say(p.note, true)
	}
	if !p.hidden(f) {
		for _, line := range p.worth(f) {
			say(line, false)
		}
	}
	return lines
}

// worth adds up what the legs cost and bring at the prices of now. Currencies are
// never added to each other, and one that is not known is not added at all.
func (p *basketPanel) worth(f Frame) []string {
	type sum struct{ buys, sells decimal.Decimal }
	sums := map[string]*sum{}
	var currencies []string
	for _, leg := range p.legs {
		in, live := sheetInstrument(f, leg.Ref), f.Desk.Prices[leg.Ref]
		price := leg.Price
		if price.IsZero() { // it trades at the other side of the market
			if price = live.Ask; leg.Side == trade.Sell {
				price = live.Bid
			}
		}
		money, ok := in.Money(price, leg.Quantity)
		why := ""
		switch {
		case !price.IsPositive():
			why = "there is no price for " + Flat(leg.Symbol)
		case in.Currency == "":
			why = "OpenAlgo does not name the currency of " + Flat(leg.Symbol)
		case !ok:
			why = "OpenAlgo does not say what one point of " + Flat(leg.Symbol) + " is worth"
		}
		if why != "" {
			return []string{"Worth now: not known, " + why + "."}
		}
		if sums[in.Currency] == nil {
			sums[in.Currency] = &sum{}
			currencies = append(currencies, in.Currency)
		}
		if leg.Side == trade.Buy {
			sums[in.Currency].buys = sums[in.Currency].buys.Add(money)
		} else {
			sums[in.Currency].sells = sums[in.Currency].sells.Add(money)
		}
	}
	var lines []string
	for _, currency := range currencies {
		s := sums[currency]
		amount := func(d decimal.Decimal) string {
			return market.Lookup(p.legs[0].Exchange).FormatNumber(d, 2) + " " + currency
		}
		var parts []string
		if s.buys.IsPositive() {
			parts = append(parts, "buys "+amount(s.buys))
		}
		if s.sells.IsPositive() {
			parts = append(parts, "sells "+amount(s.sells))
		}
		text := "Worth now: " + strings.Join(parts, ", ")
		if net := s.sells.Sub(s.buys); len(parts) == 2 {
			word := "you receive"
			if net.IsNegative() {
				word = "you pay"
			}
			text += ". In all " + word + " " + amount(net.Abs())
		}
		lines = append(lines, text)
	}
	return lines
}
