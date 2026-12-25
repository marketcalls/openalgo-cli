package terminal

import (
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

func init() {
	Register(Spec{ID: PanelHoldings, Title: "Holdings", New: func() Panel { return &holdingsPanel{} }})
}

// holdingsPanel shows what is owned outright. Its figures are the server's own and are
// not moved by live prices.
type holdingsPanel struct{ cursor sheetCursor }

var holdingsColumns = []sheetColumn{
	{title: "CONTRACT", tail: true},
	{title: "QTY", right: true},
	{title: "AVG", right: true, rank: 2},
	{title: "LAST", right: true, rank: 1},
	{title: "P&L", right: true},
	{title: "P&L%", right: true, rank: 3},
	{title: sheetExchange, rank: 4},
}

func holdingsKeys(f Frame) []string {
	keys := make([]string, len(f.Desk.Holdings.Book.Rows))
	for i, row := range f.Desk.Holdings.Book.Rows {
		keys[i] = row.Name() + " " + string(row.Product)
	}
	return keys
}

func (p *holdingsPanel) View(f Frame) string {
	holdings := f.Desk.Holdings
	if len(holdings.Book.Rows) == 0 {
		return sheetNote(f, sentence(f.Nothing(holdings.Read, "you have no holdings")))
	}
	foot := holdingsFoot(f)
	if len(foot) > f.Height-3 {
		foot = nil
	}
	lines := sheetDraw(f, holdingsColumns, sheetRows{keys: holdingsKeys(f), cells: func(i int) []sheetCell {
		return holdingsCells(f, holdings.Book.Rows[i])
	}}, &p.cursor, f.Height-len(foot))
	return Block(append(lines, foot...), f.Width, f.Height)
}

func holdingsCells(f Frame, row trade.Holding) []sheetCell {
	in := sheetInstrument(f, row.Ref)
	percent := f.Held(row.PnLPercent, func(d decimal.Decimal) string { return holdingsSigned(d.StringFixed(2), d) })
	profit := sheetCell{text: f.Held(row.PnL, func(decimal.Decimal) string { return Amount(row.Exchange, row.PnL) })}
	if row.PnL.Valid {
		style := f.Theme.Signed(row.PnL.Decimal.Sign())
		profit.style = &style
	}
	return []sheetCell{
		{text: Flat(row.Symbol)},
		{text: f.Held(row.Quantity, func(q decimal.Decimal) string { return sheetQuantity(row.Ref, q) })},
		{text: f.Held(decimal.NullDecimal{Decimal: row.AveragePrice, Valid: row.AveragePrice.IsPositive()}, in.FormatPrice)},
		{text: Price(in, row.LastPrice)},
		profit,
		{text: percent},
		{text: Flat(row.Exchange), style: &f.Theme.Dim},
	}
}

func holdingsSigned(text string, d decimal.Decimal) string {
	if d.IsPositive() {
		return "+" + text
	}
	return text
}

// holdingsFoot has the statistics of the server.
func holdingsFoot(f Frame) []string {
	book, money := f.Desk.Holdings.Book, market.Lookup("")
	write := func(d decimal.Decimal) string { return money.FormatNumber(d, 2) }
	profit := f.Held(book.PnL, func(d decimal.Decimal) string { return holdingsSigned(write(d), d) })
	return []string{
		"",
		"  value " + f.Held(book.Value, write) + "   invested " + f.Held(book.Invested, write) + "   P&L " + profit,
		f.Theme.Dim.Render("  The server names no currency."),
	}
}

func (p *holdingsPanel) Caption(f Frame) string { return f.Fresh(f.Desk.Holdings.Read) }

func (p *holdingsPanel) Needs(Frame) desk.Needs { return desk.Needs{Topics: desk.TopicHoldings} }

func (p *holdingsPanel) Selected(f Frame) market.Ref {
	if at := p.cursor.pin(holdingsKeys(f)); at >= 0 {
		return f.Desk.Holdings.Book.Rows[at].Ref
	}
	return market.Ref{}
}

func (p *holdingsPanel) SelectedProduct(f Frame) market.Product {
	if at := p.cursor.pin(holdingsKeys(f)); at >= 0 {
		return f.Desk.Holdings.Book.Rows[at].Product
	}
	return ""
}

func (*holdingsPanel) HasRows(f Frame) bool { return len(f.Desk.Holdings.Book.Rows) > 0 }

func (p *holdingsPanel) move(f Frame, by int) { p.cursor.move(holdingsKeys(f), by) }

func (p *holdingsPanel) Click(_ Host, f Frame, _, y int) {
	if key, ok := p.cursor.hit(holdingsKeys(f), y); ok {
		p.cursor.key = key
	}
}

func (p *holdingsPanel) Wheel(_ Host, f Frame, lines int) { p.move(f, lines) }

func (p *holdingsPanel) Actions() []Action {
	return append(sheetActions(PanelHoldings, p.move), Action{
		ID: "holdings.select", Name: "Show this symbol in every pane", Short: "chart", Keys: []string{enterKey},
		Ready: func(f Frame) (bool, string) { return p.Selected(f) != (market.Ref{}), "choose a row first" },
		Run:   func(h Host, f Frame) { h.Select(p.Selected(f)) },
	})
}
