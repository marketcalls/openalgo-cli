package terminal

import (
	"fmt"
	"slices"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

func init() {
	Register(Spec{ID: PanelOrders, Title: "Orders", New: func() Panel { return &ordersPanel{} }})
}

// ordersPanel is the order book of today, with the orders of every program. A
// change and a cancel are about the selected order, and one key cancels all that are open.
// Each goes through a review.
type ordersPanel struct {
	cursor sheetCursor
	open   bool // show only orders that can still trade
}

var ordersColumns = []sheetColumn{
	{title: "TIME", rank: 6},
	{title: "CONTRACT", tail: true},
	{title: "SIDE"},
	{title: "QTY", right: true, rank: 1},
	{title: "FILLED", right: true, rank: 5},
	{title: "TYPE", rank: 3},
	{title: "PRICE", right: true},
	{title: "TRIGGER", right: true, rank: 4},
	{title: "AVG", right: true, rank: 8},
	{title: "PRODUCT", rank: 7},
	{title: sheetExchange, rank: 9},
	{title: "STATUS", rank: 2},
}

func (p *ordersPanel) Caption(f Frame) string {
	which := "all"
	if p.open {
		which = "open only"
	}
	return which + "  " + f.Fresh(f.Desk.Orders.Read)
}

func (*ordersPanel) Needs(Frame) desk.Needs { return desk.Needs{Topics: desk.TopicOrders} }

// rows returns the orders on screen and their keys, in the same order.
func (p *ordersPanel) rows(f Frame) (rows []trade.OrderRow, keys []string) {
	for i, key := range sheetKeys(f.Desk.Orders.Keys) {
		if row := f.Desk.Orders.Rows[i]; !p.open || !row.Status.Ended() {
			rows, keys = append(rows, row), append(keys, key)
		}
	}
	return rows, keys
}

// picked returns the selected order.
func (p *ordersPanel) picked(f Frame) (trade.OrderRow, bool) {
	rows, keys := p.rows(f)
	if at := slices.Index(keys, p.cursor.key); at >= 0 {
		return rows[at], true
	}
	return trade.OrderRow{}, false
}

func (p *ordersPanel) Selected(f Frame) market.Ref {
	order, _ := p.picked(f)
	return order.Ref
}

func (p *ordersPanel) SelectedProduct(f Frame) market.Product {
	order, _ := p.picked(f)
	return order.Product
}

func (p *ordersPanel) HasRows(f Frame) bool {
	rows, _ := p.rows(f)
	return len(rows) > 0
}

func (p *ordersPanel) Actions() []Action {
	// alive says whether the selected order can still be changed.
	alive := func(f Frame) (bool, string) {
		order, ok := p.picked(f)
		switch {
		case !ok:
			return false, "choose an order first"
		case order.Status.Ended():
			return false, "this order has ended"
		}
		return true, ""
	}
	actions := []Action{
		{ID: "orders.modify", Name: "Change the order", Short: "change", Keys: []string{"m"}, Ready: alive, Run: func(h Host, f Frame) {
			if order, ok := p.picked(f); ok {
				h.Ticket(ticket.Modify{Was: order, Order: trade.NewOrder{
					Ref: order.Ref, Product: order.Product, Side: order.Side, PriceType: order.PriceType,
					Quantity: order.Quantity, Price: order.Price, Trigger: order.Trigger,
				}})
			}
		}},
		{ID: "orders.cancel", Name: "Cancel the order", Short: "cancel", Keys: []string{"x"}, Ready: alive, Run: func(h Host, f Frame) {
			if order, ok := p.picked(f); ok {
				h.Review(ticket.Cancel{Order: order})
			}
		}},
		{ID: "orders.cancel-all", Name: "Cancel all open orders", Keys: []string{"X"}, Ready: func(f Frame) (bool, string) {
			switch {
			case anyOpen(f.Desk.Orders.Rows):
				return true, ""
			case f.Desk.Orders.Read.At.IsZero():
				return false, "the order book was not read yet"
			}
			return false, "there are no open orders"
		}, Run: func(h Host, _ Frame) { h.Review(ticket.CancelAll{}) }},
		{ID: "orders.filter", Name: "Show open orders only, or all of them", Short: "open or all", Keys: []string{"f"}, Run: func(Host, Frame) { p.open = !p.open }},
		sheetSelect(PanelOrders, p),
	}
	return append(actions, sheetActions(PanelOrders, p.move)...)
}

func (p *ordersPanel) move(f Frame, by int) {
	_, keys := p.rows(f)
	p.cursor.move(keys, by)
}

func (p *ordersPanel) Click(_ Host, f Frame, _, y int) {
	_, keys := p.rows(f)
	p.cursor.click(keys, y)
}

func (p *ordersPanel) Wheel(_ Host, f Frame, lines int) { p.move(f, lines) }

func (p *ordersPanel) View(f Frame) string {
	rows, keys := p.rows(f)
	if len(rows) == 0 {
		empty := "No orders today."
		if len(f.Desk.Orders.Rows) > 0 {
			empty = fmt.Sprintf("No open orders. %d have ended, press f to see them.", len(f.Desk.Orders.Rows))
		}
		return sheetNote(f, f.Nothing(f.Desk.Orders.Read, empty))
	}
	height := f.Height
	var foot []string
	if order, ok := p.picked(f); ok && order.Reason != "" && f.Height > 4 {
		foot = []string{f.Theme.Warn.Render("  " + Flat(order.Reason))}
		height--
	}
	lines := sheetDraw(f, ordersColumns, sheetRows{keys, func(i int) []sheetCell { return ordersCells(f, rows[i]) }}, &p.cursor, height)
	for len(lines) < height {
		lines = append(lines, "")
	}
	return Block(append(lines, foot...), f.Width, f.Height)
}

func ordersCells(f Frame, o trade.OrderRow) []sheetCell {
	in := sheetInstrument(f, o.Ref)
	quantity := func(d decimal.Decimal) string { return sheetQuantity(o.Ref, d) }
	style := &f.Theme.Plain
	switch o.Status {
	case trade.OrderRejected:
		style = &f.Theme.Loss
	case trade.OrderComplete, trade.OrderCancelled:
		style = &f.Theme.Dim
	}
	return []sheetCell{
		{text: clock(f, o.Ref, o.Time)},
		{text: Flat(o.Symbol)},
		sheetSide(f, o.Side),
		{text: sheetHeld(f, o.Quantity, quantity)},
		{text: f.Held(o.Filled, quantity)},
		{text: Flat(string(o.PriceType))},
		{text: ordersPrice(f, in, o)},
		{text: sheetBooked(in, o.Trigger)},
		{text: sheetHeld(f, o.AveragePrice, func(d decimal.Decimal) string { return sheetBooked(in, d) })},
		{text: Flat(string(o.Product))},
		{text: Flat(o.Exchange), style: &f.Theme.Dim},
		{ordersStatus(o), style},
	}
}

// ordersPrice is the price of a limit order. While the privacy switch is on, the desk
// leaves it out where it tells what was paid.
func ordersPrice(f Frame, in market.Instrument, o trade.OrderRow) string {
	limit := o.PriceType == trade.PriceLimit || o.PriceType == trade.PriceStopLimit
	if f.Private && limit && o.Price.IsZero() {
		return Masked
	}
	return sheetBooked(in, o.Price)
}

// ordersStatus is the word of the server, or this program's when there is none.
func ordersStatus(o trade.OrderRow) string {
	if text := Flat(o.StatusText); text != "" && text != desk.Hidden {
		return text
	}
	switch o.Status {
	case trade.OrderOpen:
		return "open"
	case trade.OrderComplete:
		return "complete"
	case trade.OrderRejected:
		return "rejected"
	case trade.OrderCancelled:
		return "cancelled"
	}
	return "working"
}
