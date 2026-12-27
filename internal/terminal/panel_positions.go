package terminal

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/shopspring/decimal"
)

func init() {
	Register(Spec{ID: PanelPositions, Title: "Positions", New: func() Panel { return &positionsPanel{} }})
}

// positionsPanel shows the position book with live prices.
type positionsPanel struct{ cursor sheetCursor }

var positionsColumns = []sheetColumn{
	{title: "CONTRACT", tail: true},
	{title: "PRODUCT", rank: 2},
	{title: "QTY", right: true},
	{title: "AVG", right: true, rank: 1},
	{title: "LAST", right: true},
	{title: "P&L", right: true},
	{title: "", rank: 3},
	{title: sheetExchange, rank: 4},
}

// positionsKeys names the rows, in the same way in both frames.
func positionsKeys(f Frame) []string {
	keys := make([]string, len(f.Desk.Positions.Rows))
	for i, row := range f.Desk.Positions.Rows {
		keys[i] = fmt.Sprint(row.Name(), " ", row.Product, " ", row.Key)
	}
	return keys
}

func (p *positionsPanel) View(f Frame) string {
	positions := f.Desk.Positions
	if len(positions.Rows) == 0 {
		return sheetNote(f, sentence(f.Nothing(positions.Read, "you have no positions today")))
	}
	foot := positionsFoot(f)
	if len(foot) > f.Height-3 {
		foot = nil // the first line of the screen has the total as well
	}
	lines := sheetDraw(f, positionsColumns, sheetRows{keys: positionsKeys(f), cells: func(i int) []sheetCell {
		return positionsCells(f, positions.Rows[i])
	}}, &p.cursor, f.Height-len(foot))
	return Block(append(lines, foot...), f.Width, f.Height)
}

func positionsCells(f Frame, row desk.Position) []sheetCell {
	in := row.Instrument
	quantity := f.Held(row.Quantity, func(q decimal.Decimal) string {
		if q.IsPositive() {
			return "+" + sheetQuantity(row.Ref, q)
		}
		return sheetQuantity(row.Ref, q)
	})

	average := f.Held(decimal.NullDecimal{Decimal: row.AveragePrice, Valid: row.AveragePrice.IsPositive()}, func(price decimal.Decimal) string {
		return positionsRounded(in, price)
	})
	live := f.Desk.Prices[row.Ref]
	last := sheetCell{text: Price(in, live.Last)}
	switch {
	case live.Last.IsZero() && row.LastPrice.IsPositive():
		last = sheetCell{positionsRounded(in, row.LastPrice), &f.Theme.Dim} // as old as the book
	case live.Stale && live.Last.IsPositive():
		last = sheetCell{last.text + " " + Age(f.Now.Sub(live.At)), &f.Theme.Dim}
	}

	profit := sheetCell{text: f.Held(row.Profit, func(decimal.Decimal) string {
		text := Amount(row.Exchange, row.Profit)
		if positionsStill(row) {
			text += "*"
		}
		return text
	})}
	if row.Profit.Valid {
		style := f.Theme.Signed(row.Profit.Decimal.Sign())
		profit.style = &style
	}
	return []sheetCell{
		{text: Flat(row.Symbol)},
		{text: Flat(string(row.Product))},
		{text: quantity},
		{text: average},
		last, profit,
		{text: Flat(in.Currency), style: &f.Theme.Dim},
		{text: Flat(row.Exchange), style: &f.Theme.Dim},
	}
}

func positionsOpen(row desk.Position) bool {
	return !row.Quantity.Valid || !row.Quantity.Decimal.IsZero()
}

// positionsRounded writes a price of the position book, rounded to a tick where the
// server does not round more than that.
func positionsRounded(in market.Instrument, price decimal.Decimal) string {
	if in.TickSize.IsPositive() && sheetRounded(in) {
		return sheetBooked(in, price)
	}
	return in.FormatPrice(price)
}

// positionsFoot says what is wrong with a row, the sum for each currency, and what is
// not in it.
func positionsFoot(f Frame) []string {
	var lines []string
	still, missing := 0, 0
	for _, row := range f.Desk.Positions.Rows {
		if row.Problem != "" {
			lines = append(lines, f.Theme.Warn.Render("  "+Flat(row.Symbol)+": "+Flat(row.Problem)))
		}
		if !row.Profit.Valid {
			missing++
		} else if positionsStill(row) {
			still++
		}
	}
	if !f.Private { // there are no figures to explain
		for _, total := range positionTotals(f) {
			lines = append(lines, "  total P&L  "+total)
		}
		note := func(text string) { lines = append(lines, f.Theme.Dim.Render("  "+text)) }
		if missing > 0 {
			note("not in the total, because their P&L is not known: " + positionsCount(missing))
		}
		if n := f.Desk.Positions.NotAdded; n > 0 {
			note("not in the total, because the server does not say in what currency: " + positionsCount(n))
		}
		if still > 0 {
			note("* as the server last sent it, not moved by live prices")
		}
	}
	if len(lines) == 0 {
		return nil
	}
	return append([]string{""}, lines...)
}

func positionsCount(n int) string {
	if n == 1 {
		return "1 position"
	}
	return strconv.Itoa(n) + " positions"
}

// positionsStill reports whether the profit of an open row is an old one.
func positionsStill(row desk.Position) bool {
	return positionsOpen(row) && !row.Live && !row.Profit.Decimal.IsZero()
}

func (p *positionsPanel) Caption(f Frame) string { return f.Fresh(f.Desk.Positions.Read) }

// Needs names all open rows, since the total needs every price.
func (p *positionsPanel) Needs(f Frame) desk.Needs {
	var refs []market.Ref
	for _, row := range f.Desk.Positions.Rows {
		if positionsOpen(row) {
			refs = append(refs, row.Ref)
		}
	}
	return desk.Needs{Prices: refs, Details: refs}
}

// row returns the selected row.
func (p *positionsPanel) row(f Frame) (row desk.Position, ok bool) {
	if at := p.cursor.pin(positionsKeys(f)); at >= 0 {
		return f.Desk.Positions.Rows[at], true
	}
	return desk.Position{}, false
}

func (p *positionsPanel) Selected(f Frame) market.Ref {
	row, _ := p.row(f)
	return row.Ref
}

func (p *positionsPanel) SelectedProduct(f Frame) market.Product {
	row, _ := p.row(f)
	return row.Product
}

func (*positionsPanel) HasRows(f Frame) bool { return len(f.Desk.Positions.Rows) > 0 }

func (p *positionsPanel) move(f Frame, by int) { p.cursor.move(positionsKeys(f), by) }

func (p *positionsPanel) Click(_ Host, f Frame, _, y int) {
	if key, ok := p.cursor.hit(positionsKeys(f), y); ok {
		p.cursor.key = key
	}
}

func (p *positionsPanel) Wheel(_ Host, f Frame, lines int) { p.move(f, lines) }

func (p *positionsPanel) Actions() []Action {
	return append(sheetActions(PanelPositions, p.move),
		Action{
			ID: "positions.close", Name: "Close the whole position, or sell all of a coin", Short: "close", Keys: []string{"c"},
			Ready: func(f Frame) (bool, string) {
				row, ok := p.row(f)
				if !ok {
					return false, "choose a position first"
				}
				return positionsOpen(row), "this position is closed already"
			},
			Run: func(h Host, f Frame) {
				row, _ := p.row(f)
				if split, larger := ticket.ClosePieces(row.Position, sheetInstrument(f, row.Ref)); larger {
					h.Review(split) // the server closes a whole position only with one order
					return
				}
				h.Review(ticket.Close{Position: row.Position})
			},
		},
		Action{
			ID: "positions.close-all", Name: "Close all positions", Keys: []string{"C"},
			Ready: func(f Frame) (bool, string) {
				switch {
				case slices.ContainsFunc(f.Desk.Positions.Rows, positionsOpen):
					return true, ""
				case f.Desk.Positions.Read.At.IsZero():
					return false, "the position book was not read yet"
				}
				return false, "there is no open position"
			},
			Run: func(h Host, _ Frame) { h.Review(ticket.CloseAll{}) },
		},
		Action{
			ID: "positions.select", Name: "Show this contract in every pane", Short: "chart", Keys: []string{enterKey},
			Ready: func(f Frame) (bool, string) { return p.Selected(f) != (market.Ref{}), "choose a position first" },
			Run:   func(h Host, f Frame) { h.Select(p.Selected(f)) },
		},
	)
}
