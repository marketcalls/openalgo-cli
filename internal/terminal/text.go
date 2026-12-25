package terminal

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/shopspring/decimal"
)

// What is written in place of a value.
const (
	Unknown = "--"  // it is not known; never write 0 for that
	Masked  = "***" // it is hidden by the privacy switch
)

// Flat makes one plain line of a text that comes from the server or from a paste. A
// newline in it would break the screen, and a control sequence would reach the
// terminal. Every such text goes through it before it is drawn.
func Flat(text string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r):
			return ' '
		case unicode.Is(unicode.Cf, r): // invisible, or turns the direction round
			return -1
		}
		return r
	}, ansi.Strip(text))
}

// Left writes text in exactly width cells, cut with an ellipsis when it is too
// long. The text may contain styles.
func Left(text string, width int) string {
	width = max(width, 0)
	if lipgloss.Width(text) > width {
		text = ansi.Truncate(text, width, "…")
	}
	return text + strings.Repeat(" ", max(width-lipgloss.Width(text), 0))
}

// Right writes a number at the right end of width cells. One that does not fit
// becomes a row of #, since a number cut short looks like another number.
func Right(number string, width int) string {
	width = max(width, 0)
	n := lipgloss.Width(number)
	if n > width {
		return strings.Repeat("#", width)
	}
	return strings.Repeat(" ", width-n) + number
}

// Between writes one text at the left and one at the right end of width cells. When
// there is no room for both, the left one is cut.
func Between(l, r string, width int) string {
	room := width - lipgloss.Width(r)
	if room <= 0 {
		return Left(r, width)
	}
	return Left(l, room) + r
}

// Block makes exactly height lines of exactly width cells: lines that are missing
// are blank, and those too many are left out.
func Block(lines []string, width, height int) string {
	out := make([]string, max(height, 0))
	for i := range out {
		line := ""
		if i < len(lines) {
			line = lines[i]
		}
		out[i] = Left(line, width)
	}
	return strings.Join(out, "\n")
}

// sentence begins a text with a capital letter and ends it with a period.
func sentence(text string) string {
	first, size := utf8.DecodeRuneInString(text)
	if size == 0 {
		return ""
	}
	text = string(unicode.ToUpper(first)) + text[size:]
	if !strings.ContainsAny(text[len(text)-1:], ".!?") {
		text += "."
	}
	return text
}

// Price writes a price in the way of its instrument, or Unknown when it is zero.
func Price(in market.Instrument, price decimal.Decimal) string {
	if price.IsZero() {
		return Unknown
	}
	return formatPrice(in, price)
}

// formatPrice writes a price in the way of its instrument, also zero. An index is an
// average with more decimals than anybody reads, and has no tick size to round to.
func formatPrice(in market.Instrument, price decimal.Decimal) string {
	if in.Kind == market.KindIndex && !in.TickSize.IsPositive() {
		return market.Lookup(in.Exchange).FormatNumber(price, 2)
	}
	return in.FormatPrice(price)
}

// clock writes the time of an order or a trade, which is a text of the server,
// without the date when that is today.
func clock(f Frame, ref market.Ref, text string) string {
	date, clock, two := strings.Cut(Flat(text), " ")
	today := f.Now.In(market.Lookup(ref.Exchange).Location)
	if two && slices.ContainsFunc([]string{time.DateOnly, "02-Jan-2006", "02-01-2006", "02/01/2006"}, func(layout string) bool {
		return date == today.Format(layout)
	}) {
		return clock
	}
	return Flat(text)
}

// Amount writes an amount of money with its sign, in the way of the exchange's
// country, or Unknown. Never write a currency that is not known.
func Amount(exchange string, amount decimal.NullDecimal) string {
	if !amount.Valid {
		return Unknown
	}
	sign := ""
	if amount.Decimal.IsPositive() {
		sign = "+"
	}
	return sign + market.Lookup(exchange).FormatNumber(amount.Decimal, 2)
}

// Money writes an amount of the account for which the server names no currency. The
// digits are grouped as on the exchanges of the trader's positions, holdings and
// watchlists when these all do it the same way, and in the neutral way otherwise.
func (f Frame) Money(amount decimal.Decimal) string {
	like, found := market.Exchange{}, false
	agrees := func(exchange string) bool {
		ex := market.Lookup(exchange)
		if !found {
			like, found = ex, true
		}
		return ex.FormatNumber(amount, 2) == like.FormatNumber(amount, 2)
	}
	neutral := market.Lookup("").FormatNumber(amount, 2)
	for _, row := range f.Desk.Positions.Rows {
		if !agrees(row.Exchange) {
			return neutral
		}
	}
	for _, row := range f.Desk.Holdings.Book.Rows {
		if !agrees(row.Exchange) {
			return neutral
		}
	}
	for _, list := range f.Prefs.Watchlists {
		for _, ref := range list.Symbols {
			if !agrees(ref.Exchange) {
				return neutral
			}
		}
	}
	if !found {
		return neutral
	}
	return like.FormatNumber(amount, 2)
}

// Held writes a figure of the account: write is called only when there is one and it
// may be shown. Use it for every quantity held, profit and amount of money.
func (f Frame) Held(value decimal.NullDecimal, write func(decimal.Decimal) string) string {
	switch {
	case f.Private:
		return Masked
	case !value.Valid:
		return Unknown
	}
	return write(value.Decimal)
}

// Age writes how old something is, in at most four cells below 1000 hours.
func Age(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(max(d, 0).Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh", int(d.Hours()))
}
