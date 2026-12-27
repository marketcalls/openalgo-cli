package terminal

import (
	"slices"
	"strings"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

func init() {
	Register(Spec{ID: PanelGTTs, Title: "Standing orders", New: func() Panel { return &gttsPanel{} }})
}

// gttsPanel lists the orders that wait at the broker for a price, for days if need
// be.
type gttsPanel struct{ cursor sheetCursor }

var gttsColumns = []sheetColumn{
	{title: "CONTRACT", tail: true},
	{title: "KIND", rank: 5},
	{title: "SIDE"},
	{title: "QTY", right: true, rank: 1},
	{title: "TRIGGER", right: true},
	{title: "LIMIT", right: true, rank: 2},
	{title: "PRODUCT", rank: 6},
	{title: sheetExchange, rank: 8},
	{title: "STATUS", rank: 3},
	{title: "EXPIRES", rank: 7},
}

func (*gttsPanel) Caption(f Frame) string { return f.Fresh(f.Desk.GTTs.Read) }

func (*gttsPanel) Needs(Frame) desk.Needs { return desk.Needs{Topics: desk.TopicGTTs} }

func gttsKeys(f Frame) []string { return sheetKeys(f.Desk.GTTs.Keys) }

func (p *gttsPanel) picked(f Frame) (trade.GTT, bool) {
	if at := slices.Index(gttsKeys(f), p.cursor.key); at >= 0 {
		return f.Desk.GTTs.Rows[at], true
	}
	return trade.GTT{}, false
}

func (p *gttsPanel) Selected(f Frame) market.Ref {
	g, _ := p.picked(f)
	return g.Ref
}

func (p *gttsPanel) SelectedProduct(f Frame) market.Product {
	if g, _ := p.picked(f); len(g.Legs) > 0 {
		return g.Legs[0].Product
	}
	return ""
}

func (*gttsPanel) HasRows(f Frame) bool { return len(f.Desk.GTTs.Rows) > 0 }

func (p *gttsPanel) Actions() []Action {
	alive := func(f Frame) (bool, string) {
		g, ok := p.picked(f)
		switch {
		case !ok:
			return false, "choose a standing order first"
		case !g.Active:
			return false, "this standing order does not wait any more"
		}
		return true, ""
	}
	even := func(f Frame) (bool, string) {
		if g, _ := p.picked(f); ticket.Uneven(g) {
			return false, ticket.ErrUneven.Error()
		}
		return alive(f)
	}
	actions := []Action{
		{ID: "gtts.modify", Name: "Change the standing order", Short: "change", Keys: []string{"m"}, Ready: even, Run: func(h Host, f Frame) {
			if g, ok := p.picked(f); ok {
				h.Ticket(ticket.ModifyGTT{Was: g, Order: gttsOrder(f, g)})
			}
		}},
		{ID: "gtts.cancel", Name: "Cancel the standing order", Short: "cancel", Keys: []string{"x"}, Ready: alive, Run: func(h Host, f Frame) {
			if g, ok := p.picked(f); ok {
				h.Review(ticket.CancelGTT{Was: g})
			}
		}},
		{ID: "gtts.new", Name: "Leave a new standing order", Short: "new", Keys: []string{"n"}, Ready: gttsPossible, Run: func(h Host, f Frame) {
			open := func(h Host, ref market.Ref) {
				h.Ticket(ticket.PlaceGTT{Order: trade.NewGTT{Ref: ref, Side: trade.Buy}})
			}
			switch row := p.Selected(f); {
			case row == (market.Ref{}):
				open(h, f.Symbol)
			case f.Symbol == (market.Ref{}) || f.Symbol == row:
				open(h, row)
			default: // the trader may mean what was found last, or the row
				refs := []market.Ref{f.Symbol, row}
				h.Choose("A new standing order for", []string{Flat(refs[0].Name()), Flat(refs[1].Name())}, 0, func(h Host, i int) { open(h, refs[i]) })
			}
		}},
		sheetSelect(PanelGTTs, p),
	}
	return append(actions, sheetActions(PanelGTTs, p.move)...)
}

// gttsPossible says whether this broker takes standing orders in the mode OpenAlgo
// is in now. A good answer of the other mode proves nothing.
func gttsPossible(f Frame) (bool, string) {
	book := f.Desk.GTTs
	switch {
	case book.Unsupported:
		return false, "this broker has no standing orders through OpenAlgo"
	case book.At.IsZero() || book.Mode != f.Desk.Server.Mode:
		return false, "the standing orders have not been read yet"
	case f.Symbol == (market.Ref{}) && len(book.Rows) == 0:
		return false, "find a symbol with / first"
	}
	return true, ""
}

// gttsOrder is a standing order as it is, ready to be changed. It has no trigger when
// there is only one and no price to say on which side of it that is.
func gttsOrder(f Frame, g trade.GTT) trade.NewGTT {
	order := trade.NewGTT{Ref: g.Ref, Kind: g.Kind}
	if len(g.Legs) > 0 {
		leg := g.Legs[0]
		order.Side, order.Product, order.Quantity, order.PriceType = leg.Side, leg.Product, leg.Quantity, leg.PriceType
	}
	last := g.LastPrice
	if live := f.Desk.Prices[g.Ref]; live.Last.IsPositive() {
		last = live.Last
	}
	if len(g.Triggers) == 1 && !last.IsPositive() {
		return order // many brokers send no price with it, and the form waits for one
	}
	for i, trigger := range g.Triggers {
		part := trade.GTTTrigger{Trigger: trigger}
		if i < len(g.Legs) {
			part.Limit = g.Legs[i].Price
		}
		// The lower one of two is below the price. A single one is where the price is
		// not.
		if len(g.Triggers) > 1 && i == 0 || len(g.Triggers) == 1 && trigger.LessThan(last) {
			order.Below = part
		} else {
			order.Above = part
		}
	}
	return order
}

func (p *gttsPanel) move(f Frame, by int) { p.cursor.move(gttsKeys(f), by) }

func (p *gttsPanel) Click(_ Host, f Frame, _, y int)  { p.cursor.click(gttsKeys(f), y) }
func (p *gttsPanel) Wheel(_ Host, f Frame, lines int) { p.move(f, lines) }

func (p *gttsPanel) View(f Frame) string {
	rows := f.Desk.GTTs.Rows
	switch {
	case f.Desk.GTTs.Unsupported:
		return sheetNote(f, "This broker has no standing orders through OpenAlgo.")
	case len(rows) == 0:
		return sheetNote(f, f.Nothing(f.Desk.GTTs.Read, "No standing orders."))
	}
	cells := func(i int) []sheetCell { return gttsCells(f, rows[i]) }
	return Block(sheetDraw(f, gttsColumns, sheetRows{gttsKeys(f), cells}, &p.cursor, f.Height), f.Width, f.Height)
}

// gttsCells writes both sides of a pair in one row, the lower one first.
func gttsCells(f Frame, g trade.GTT) []sheetCell {
	in := sheetInstrument(f, g.Ref)
	var triggers, sides, quantities, limits, products []string
	for _, trigger := range g.Triggers {
		triggers = append(triggers, sheetPrice(in, trigger))
	}
	for _, leg := range g.Legs {
		sides, products = append(sides, string(leg.Side)), append(products, string(leg.Product))
		quantities = append(quantities, sheetHeld(f, leg.Quantity, func(d decimal.Decimal) string { return sheetQuantity(g.Ref, d) }))
		limit := sheetPrice(in, leg.Price)
		if leg.PriceType == trade.PriceMarket {
			limit = string(leg.PriceType)
		}
		limits = append(limits, limit)
	}
	style, kind := &f.Theme.Plain, "single"
	if g.Kind == trade.GTTPair {
		kind = "pair"
	}
	if !g.Active {
		style = &f.Theme.Dim
	}
	join := func(texts []string) string {
		if len(texts) == 0 {
			return Unknown
		}
		return strings.Join(texts, " | ")
	}
	// What both sides of a pair have is written once.
	each := func(texts []string) string { return join(slices.Compact(texts)) }
	side := sheetCell{text: each(sides)}
	if len(g.Legs) > 0 && side.text == string(g.Legs[0].Side) {
		side = sheetSide(f, g.Legs[0].Side)
	}
	expires := Flat(g.Expires)
	if expires == "" {
		expires = Unknown
	}
	return []sheetCell{
		{text: Flat(g.Symbol)},
		{text: kind},
		side,
		{text: each(quantities)},
		{text: join(triggers)},
		{text: join(limits)},
		{text: each(products)},
		{text: Flat(g.Exchange), style: &f.Theme.Dim},
		{Flat(g.Status), style},
		{text: expires},
	}
}
