package terminal

import (
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/shopspring/decimal"
)

func init() {
	Register(Spec{ID: PanelFunds, Title: "Funds", New: func() Panel { return fundsPanel{} }})
}

// fundsPanel shows the money of the account.
type fundsPanel struct{}

func (fundsPanel) View(f Frame) string {
	read, funds := f.Desk.Funds.Read, f.Desk.Funds.Funds
	if read.At.IsZero() {
		return sheetNote(f, sentence(f.Nothing(read, "")))
	}
	var lines []string
	add := func(name string, value decimal.NullDecimal) {
		lines = append(lines, f.Theme.Dim.Render(Left(name, 18))+Right(f.Held(value, f.Money), min(16, max(f.Width-18, 0))))
	}
	add("Available", funds.Available)
	add("Used", funds.Used)
	add("Collateral", funds.Collateral)
	add("Realized P&L", funds.Realized)
	add("Unrealized P&L", funds.Unrealized)
	if funds.ChargesToday.Valid || f.Private {
		add("Charges today", funds.ChargesToday)
	}
	lines = append(lines, "", f.Theme.Dim.Render("The server names no currency."))
	return Block(lines, f.Width, f.Height)
}

func (fundsPanel) Caption(f Frame) string { return f.Fresh(f.Desk.Funds.Read) }

func (fundsPanel) Needs(Frame) desk.Needs { return desk.Needs{Topics: desk.TopicFunds} }

func (fundsPanel) Actions() []Action { return nil }
