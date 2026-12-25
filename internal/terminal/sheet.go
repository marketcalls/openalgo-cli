package terminal

import (
	"slices"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// sheetColumn is one column of a table.
type sheetColumn struct {
	title string
	// right is for numbers. One that does not fit becomes a row of #.
	right bool
	// tail cuts a text that is too long at its beginning. The end of a contract
	// name says whether it is a call or a put, and at what strike.
	tail bool
	// rank says how much the column matters: 0 is never left out, and when there is
	// no room, the highest goes first.
	rank int
}

// sheetCell is one value. A nil style is plain text.
type sheetCell struct {
	text  string
	style *lipgloss.Style
}

// sheetRows are the rows of a table. Only those on screen are written.
type sheetRows struct {
	// keys name what each row is about, in the drawn and in the full snapshot alike.
	keys  []string
	cells func(i int) []sheetCell
}

// sheetCursor is the selected row of a table and how far it is scrolled. The row is
// remembered by its key: a new row above it does not move the selection to another
// one, and a row that has gone leaves nothing selected.
type sheetCursor struct {
	key string
	at  int // where that row was drawn last
	top int
}

// pin selects the first row when none was ever selected, and takes note of where
// the selected one is. It returns -1 when that row is not there any more.
func (c *sheetCursor) pin(keys []string) int {
	if c.key == "" && len(keys) > 0 {
		c.key = keys[0]
	}
	at := slices.Index(keys, c.key)
	if at >= 0 {
		c.at = at
	}
	return at
}

// move selects another row. When the selected one has gone, it goes on from where
// that was.
func (c *sheetCursor) move(keys []string, by int) {
	if len(keys) == 0 {
		return
	}
	at := slices.Index(keys, c.key)
	if at < 0 {
		at = c.at
		if by > 0 {
			at-- // the row that followed is now in its place
		}
	}
	c.at = min(max(at+by, 0), len(keys)-1)
	c.key = keys[c.at]
}

// scroll returns the first row to draw in a window of this height, with the
// selected row in it.
func (c *sheetCursor) scroll(rows, height int) int {
	at := min(c.at, max(rows-1, 0))
	c.top = min(c.top, at, max(rows-height, 0))
	c.top = max(c.top, at-height+1, 0)
	return c.top
}

// hit returns the key of the row that was drawn on this line of the table, whose
// first line has the titles.
func (c *sheetCursor) hit(keys []string, y int) (key string, ok bool) {
	at := c.top + y - 1
	if y < 1 || at >= len(keys) {
		return "", false
	}
	return keys[at], true
}

// click selects the row on this line of the table.
func (c *sheetCursor) click(keys []string, y int) {
	if key, ok := c.hit(keys, y); ok {
		c.key = key
	}
}

// sheetAll is a step longer than any table.
const sheetAll = 1 << 20

// Why a key cannot do its work.
const (
	sheetNoRow = "choose a row first"
	sheetNoLot = "the lot size is still being read"
)

// sheetActions are the keys that move the selection of every table.
func sheetActions(id PanelID, move func(f Frame, by int)) []Action {
	step := func(name, what string, by func(f Frame) int, key string) Action {
		return Action{
			ID: string(id) + "." + name, Name: what, Keys: []string{key},
			Run: func(_ Host, f Frame) { move(f, by(f)) },
		}
	}
	page := func(f Frame) int { return max(f.Height-2, 1) }
	return []Action{
		step("up", "Go up one row", func(Frame) int { return -1 }, "up"),
		step("down", "Go down one row", func(Frame) int { return 1 }, "down"),
		step("page-up", "Go up one page", func(f Frame) int { return -page(f) }, "pgup"),
		step("page-down", "Go down one page", page, "pgdown"),
		step("first", "Go to the first row", func(Frame) int { return -sheetAll }, "home"),
		step("last", "Go to the last row", func(Frame) int { return sheetAll }, "end"),
	}
}

// sheetSelect is the key that makes the selected instrument the one of every panel.
func sheetSelect(id PanelID, s Selector) Action {
	return Action{
		ID: string(id) + ".select", Name: "Show this symbol in charts and depth", Short: "chart", Keys: []string{enterKey},
		Ready: func(f Frame) (bool, string) {
			if s.Selected(f) == (market.Ref{}) {
				return false, sheetNoRow
			}
			return true, ""
		},
		Run: func(h Host, f Frame) { h.Select(s.Selected(f)) },
	}
}

// sheetNames makes keys of names that several rows may share. Equal ones are
// counted from the last row, which is the oldest, so that a new row on top changes
// no key.
func sheetNames(rows int, name func(i int) string) []string {
	keys, seen := make([]string, rows), make(map[string]int, rows)
	for i := rows - 1; i >= 0; i-- {
		keys[i] = name(i)
		seen[keys[i]]++
		keys[i] += "#" + strconv.Itoa(seen[keys[i]])
	}
	return keys
}

// sheetKeys writes the keys the desk gives to rows that have a number of the account.
// Unlike that number, they are also in the frame to draw from while the privacy switch
// is on.
func sheetKeys(numbers []uint64) []string {
	keys := make([]string, len(numbers))
	for i, number := range numbers {
		keys[i] = strconv.FormatUint(number, 10)
	}
	return keys
}

const (
	sheetMargin = 2 // for the mark before the selected row
	sheetGap    = 2 // between two columns
)

// sheetExchange is the title of the column with the exchange.
const sheetExchange = "EXCHANGE"

// sheetDraw draws a table: a line of titles and the rows that fit under it. A nil
// cursor is a table without a selected row.
func sheetDraw(f Frame, columns []sheetColumn, rows sheetRows, c *sheetCursor, height int) []string {
	if height < 1 {
		return nil
	}
	first, picked := 0, -1
	if c != nil {
		picked = c.pin(rows.keys)
		first = c.scroll(len(rows.keys), height-1)
	}
	var shown [][]sheetCell
	for i := first; i < min(first+height-1, len(rows.keys)); i++ {
		shown = append(shown, rows.cells(i))
	}
	widths := sheetWidths(columns, shown, f.Width-sheetMargin)

	var titles []sheetCell
	for _, column := range columns {
		titles = append(titles, sheetCell{column.title, &f.Theme.Dim})
	}
	lines := []string{sheetLine(columns, widths, titles, "  ", nil, f.Width)}
	for i, cells := range shown {
		mark, ground := "  ", (*lipgloss.Style)(nil)
		if first+i == picked {
			mark, ground = "> ", sheetGround(f)
		}
		lines = append(lines, sheetLine(columns, widths, cells, mark, ground, f.Width))
	}
	return lines
}

// sheetGround is the style of the selected row.
func sheetGround(f Frame) *lipgloss.Style {
	if f.Focused {
		return &f.Theme.Pick
	}
	return &f.Theme.Mark
}

// sheetWidths gives every column the width of its widest text. When they do not
// fit together, columns are left out by rank, and in the end the texts are cut.
// A column that is left out has the width -1.
func sheetWidths(columns []sheetColumn, rows [][]sheetCell, width int) []int {
	if twin := sheetTwins(columns, rows); twin >= 0 {
		columns = slices.Clone(columns)
		columns[twin].rank = 0
	}
	widths := make([]int, len(columns))
	total := -sheetGap
	for i, column := range columns {
		widths[i] = lipgloss.Width(column.title)
		for _, cells := range rows {
			widths[i] = max(widths[i], lipgloss.Width(cells[i].text))
		}
		total += widths[i] + sheetGap
	}
	for total > width {
		out := -1
		for i, column := range columns {
			if widths[i] >= 0 && column.rank > 0 && (out < 0 || column.rank >= columns[out].rank) {
				out = i
			}
		}
		if out < 0 {
			break
		}
		total -= widths[out] + sheetGap
		widths[out] = -1
	}
	for i, column := range columns {
		if total > width && !column.right && widths[i] > 0 {
			less := min(total-width, max(widths[i]-4, 0))
			widths[i] -= less
			total -= less
		}
	}
	return widths
}

// sheetTwins returns the column with the exchange when two rows have the same contract on
// two of them, and else -1. Nothing else may tell such rows apart, so it has to stay.
func sheetTwins(columns []sheetColumn, rows [][]sheetCell) int {
	exchange := slices.IndexFunc(columns, func(c sheetColumn) bool { return c.title == sheetExchange })
	contract := slices.IndexFunc(columns, func(c sheetColumn) bool { return c.tail })
	if exchange < 0 || contract < 0 {
		return -1
	}
	seen := map[string]string{}
	for _, cells := range rows {
		name, on := cells[contract].text, cells[exchange].text
		if other, there := seen[name]; there && other != on {
			return exchange
		}
		seen[name] = on
	}
	return -1
}

// sheetLine draws one row in exactly width cells.
func sheetLine(columns []sheetColumn, widths []int, cells []sheetCell, mark string, ground *lipgloss.Style, width int) string {
	var line strings.Builder
	paint := func(text string, style *lipgloss.Style) {
		switch {
		case ground != nil && style != nil:
			line.WriteString(style.Inherit(*ground).Render(text))
		case ground != nil:
			line.WriteString(ground.Render(text))
		case style != nil:
			line.WriteString(style.Render(text))
		default:
			line.WriteString(text)
		}
	}
	plain, used := mark, lipgloss.Width(mark) // plain text is painted in one piece
	for i, column := range columns {
		if widths[i] < 0 {
			continue
		}
		cell := cells[i]
		text := sheetFit(column, cell.text, widths[i])
		if used += widths[i] + sheetGap; cell.style == nil {
			plain += text
		} else {
			paint(plain, nil)
			paint(text, cell.style)
			plain = ""
		}
		plain += strings.Repeat(" ", sheetGap)
	}
	if used < width {
		plain += strings.Repeat(" ", width-used)
	}
	paint(plain, nil)
	if used > width {
		return ansi.Truncate(line.String(), width, "")
	}
	return line.String()
}

func sheetFit(column sheetColumn, text string, width int) string {
	switch {
	case column.right:
		return Right(text, width)
	case column.tail:
		return sheetTail(text, width)
	}
	return Left(text, width)
}

// sheetTail writes a text in exactly width cells and cuts its beginning when it is
// too long.
func sheetTail(text string, width int) string {
	if over := lipgloss.Width(text) - width; over > 0 && width > 0 {
		text = "…" + ansi.TruncateLeft(text, over+1, "")
	}
	return Left(text, width)
}

// sheetWrap breaks a text, which may have styles, into lines of at most width
// cells. It never breaks after a hyphen: that would part a minus from its number.
func sheetWrap(text string, width int) []string {
	const whole = "\u2011" // a hyphen that does not break
	text = lipgloss.Wrap(strings.ReplaceAll(text, "-", whole), max(width, 1), "")
	return strings.Split(strings.ReplaceAll(text, whole, "-"), "\n")
}

// sheetNote fills a pane with a few lines of text at its top.
func sheetNote(f Frame, texts ...string) string {
	var lines []string
	for _, text := range texts {
		for _, line := range sheetWrap(Flat(text), f.Width) {
			lines = append(lines, f.Theme.Dim.Render(line))
		}
	}
	return Block(lines, f.Width, f.Height)
}

// sheetProblem says what is wrong with a request. While the privacy switch is on, it
// leaves out a figure of the account.
func sheetProblem(f Frame, problem ticket.Problem) string {
	return sheetPublic(f, problem.Text, problem.Private, problem.Hidden)
}

// sheetPublic returns a text, or what stands for it while the privacy switch is on.
func sheetPublic(f Frame, text string, private bool, instead string) string {
	if f.Private && private {
		if text = instead; text == "" {
			text = desk.Hidden
		}
	}
	return Flat(text)
}

// sheetSide writes BUY or SELL in its color.
func sheetSide(f Frame, side trade.Side) sheetCell {
	if side == "" {
		return sheetCell{text: Unknown}
	}
	style := f.Theme.Side(side)
	return sheetCell{string(side), &style}
}

// sheetHeld writes a figure of the account that is zero when it is not known.
func sheetHeld(f Frame, value decimal.Decimal, write func(decimal.Decimal) string) string {
	return f.Held(decimal.NullDecimal{Decimal: value, Valid: !value.IsZero()}, write)
}

// sheetInstrument returns what is known about an instrument, at least what its name and
// exchange say.
func sheetInstrument(f Frame, ref market.Ref) market.Instrument {
	if in, ok := f.Desk.Instruments[ref]; ok {
		return in
	}
	return market.NewInstrument(market.Row{Exchange: ref.Exchange, Symbol: ref.Symbol})
}

// sheetQuantity writes a quantity with all its decimals, grouped as the exchange's
// country does.
func sheetQuantity(ref market.Ref, quantity decimal.Decimal) string {
	return market.Lookup(ref.Exchange).FormatNumber(quantity, sheetPlaces(quantity))
}

// sheetPlaces counts the decimals of a number, without zeros at its end.
func sheetPlaces(d decimal.Decimal) int32 {
	_, fraction, _ := strings.Cut(d.String(), ".")
	return int32(len(fraction))
}

// sheetRounded reports whether a price in one of the books can differ from the real one.
// OpenAlgo rounds these to two decimals, and some exchanges have more. It is also true
// while the size of a tick is not known.
func sheetRounded(in market.Instrument) bool {
	return !in.TickSize.IsPositive() || !in.TickSize.Mod(decimal.New(1, -2)).IsZero()
}

// sheetBooked writes a price of one of the books. A "~" says that it is only about
// right.
func sheetBooked(in market.Instrument, price decimal.Decimal) string {
	if price.IsPositive() && in.TickSize.IsPositive() && sheetRounded(in) {
		return "~" + market.Lookup(in.Exchange).FormatNumber(price, 2)
	}
	return sheetPrice(in, price)
}

// sheetPrice writes a price exactly as it is sent. Price is for the screen and
// rounds to the tick size, which would hide a price that is off it.
func sheetPrice(in market.Instrument, price decimal.Decimal) string {
	if !price.IsZero() && !in.RoundPrice(price, market.RoundNearest).Equal(price) {
		return price.String()
	}
	return Price(in, price)
}
