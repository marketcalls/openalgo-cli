package terminal

import (
	"slices"
	"strings"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

func init() {
	Register(Spec{ID: PanelTrades, Title: "Trades", New: func() Panel { return &tradesPanel{} }})
}

// tradesPanel is the trade book of today.
type tradesPanel struct{ cursor sheetCursor }

var tradesColumns = []sheetColumn{
	{title: "TIME", rank: 2},
	{title: "CONTRACT", tail: true},
	{title: "SIDE"},
	{title: "QTY", right: true},
	{title: "PRICE", right: true},
	{title: "PRODUCT", rank: 3},
	{title: sheetExchange, rank: 4},
}

func (*tradesPanel) Caption(f Frame) string { return f.Fresh(f.Desk.Trades.Read) }

func (*tradesPanel) Needs(Frame) desk.Needs { return desk.Needs{Topics: desk.TopicTrades} }

func tradesKeys(f Frame) []string {
	rows := f.Desk.Trades.Rows
	return sheetNames(len(rows), func(i int) string {
		return strings.Join([]string{rows[i].Time, rows[i].Exchange, rows[i].Symbol, string(rows[i].Side), string(rows[i].Product)}, "|")
	})
}

func (p *tradesPanel) Selected(f Frame) market.Ref {
	if at := slices.Index(tradesKeys(f), p.cursor.key); at >= 0 {
		return f.Desk.Trades.Rows[at].Ref
	}
	return market.Ref{}
}

func (p *tradesPanel) SelectedProduct(f Frame) market.Product {
	if at := slices.Index(tradesKeys(f), p.cursor.key); at >= 0 {
		return f.Desk.Trades.Rows[at].Product
	}
	return ""
}

func (*tradesPanel) HasRows(f Frame) bool { return len(f.Desk.Trades.Rows) > 0 }

func (p *tradesPanel) Actions() []Action {
	return append([]Action{sheetSelect(PanelTrades, p)}, sheetActions(PanelTrades, p.move)...)
}

func (p *tradesPanel) move(f Frame, by int) { p.cursor.move(tradesKeys(f), by) }

func (p *tradesPanel) Click(_ Host, f Frame, _, y int)  { p.cursor.click(tradesKeys(f), y) }
func (p *tradesPanel) Wheel(_ Host, f Frame, lines int) { p.move(f, lines) }

func (p *tradesPanel) View(f Frame) string {
	rows := f.Desk.Trades.Rows
	if len(rows) == 0 {
		return sheetNote(f, f.Nothing(f.Desk.Trades.Read, "No trades today."))
	}
	cells := func(i int) []sheetCell { return tradesCells(f, rows[i]) }
	return Block(sheetDraw(f, tradesColumns, sheetRows{tradesKeys(f), cells}, &p.cursor, f.Height), f.Width, f.Height)
}

func tradesCells(f Frame, row trade.TradeRow) []sheetCell {
	in := sheetInstrument(f, row.Ref)
	return []sheetCell{
		{text: clock(f, row.Ref, row.Time)},
		{text: Flat(row.Symbol)},
		sheetSide(f, row.Side),
		{text: sheetHeld(f, row.Quantity, func(d decimal.Decimal) string { return sheetQuantity(row.Ref, d) })},
		{text: sheetHeld(f, row.Price, func(d decimal.Decimal) string { return sheetPrice(in, d) })},
		{text: Flat(string(row.Product))},
		{text: Flat(row.Exchange), style: &f.Theme.Dim},
	}
}
