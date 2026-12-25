package chart

import (
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/shopspring/decimal"
)

// The smallest block a chart is drawn in.
const (
	minWidth  = 20
	minHeight = 6
	// minPlot is the fewest columns of candles worth drawing.
	minPlot = 3
	// widePlot is how wide the plot must be to leave a column between candles.
	widePlot = 20
	// nameWidth is the length of the names of the marks on the price axis.
	nameWidth = 3
)

// Draw is the drawing entry point. It returns exactly Height lines of exactly
// Width cells, joined by newlines, and "" when either is below one. It always
// gives the same text for the same input.
//
// The first line describes the last candle, or shows the notice. The last line
// is the time axis. A price is written in full or left out, never cut. When there
// is no room for a chart, the block says so.
func Draw(series Series, o Options) string {
	if o.Width < 1 || o.Height < 1 {
		return ""
	}
	if o.Location == nil {
		o.Location = time.UTC
	}
	if o.FormatPrice == nil {
		o.FormatPrice = decimal.Decimal.String
	}
	problem := "no candles yet"
	if len(series.Candles) > 0 {
		problem = "no room for a chart"
		if o.Width >= minWidth && o.Height >= minHeight {
			if out, ok := drawChart(series, o); ok {
				return out
			}
		}
	}
	if series.Notice != "" {
		problem = series.Notice
	}
	return drawNotice(problem, o)
}

// drawNotice fills the block with a text in its middle, cut to fit.
func drawNotice(text string, o Options) string {
	size := lipgloss.NewStyle().Width(o.Width).Height(o.Height).MaxWidth(o.Width).MaxHeight(o.Height)
	return size.Align(lipgloss.Center, lipgloss.Center).Render(o.Styles.Notice.Render(text))
}

// mark is a price that is named on the axis.
type mark struct {
	name  string
	price decimal.Decimal
	style *lipgloss.Style
	line  rune // what the line across the plot is drawn with, or 0 for none
	row   int
}

// marks lists the last price and the lines, the most important first.
func (o *Options) marks() []mark {
	list := []mark{{name: "LTP", price: o.Last, style: &o.Styles.Last}}
	for _, line := range o.Lines {
		m := mark{name: "ENT", price: line.Price, style: &o.Styles.Entry, line: '-'}
		switch line.Kind {
		case LineStop:
			m.name, m.style, m.line = "SL", &o.Styles.Stop, '='
		case LineTarget:
			m.name, m.style, m.line = "TGT", &o.Styles.Target, '.'
		}
		list = append(list, m)
	}
	return slices.DeleteFunc(list, func(m mark) bool { return !m.price.IsPositive() })
}

// drawChart draws candles between a header and a time axis, with the price axis
// on the right. ok is false when the prices are too long for the width.
func drawChart(series Series, o Options) (out string, ok bool) {
	marks := o.marks()
	candles := series.Candles[max(0, len(series.Candles)-o.Width):]
	low, high := priceRange(candles)
	priceWidth := max(lipgloss.Width(o.FormatPrice(low)), lipgloss.Width(o.FormatPrice(high)))
	for _, m := range marks {
		priceWidth = max(priceWidth, lipgloss.Width(o.FormatPrice(m.price)))
	}
	plot := o.Width - (1 + nameWidth + 1 + priceWidth)
	if plot < minPlot {
		return "", false
	}
	step := 1
	if plot >= widePlot {
		step = 2
	}
	candles = candles[max(0, len(candles)-fitting(plot, step)):]

	g := newGrid(o.Width, o.Height-1)
	c := canvas{grid: g, o: &o, rows: o.Height - 2, plot: plot, step: step, candles: candles}
	c.scale = newScale(candles, marks, c.rows)
	c.drawMarks(marks)
	for i := range candles {
		c.drawCandle(i)
	}
	c.drawPrices()
	c.drawTimes(series.Interval)

	header := header(series, o)
	if series.Notice != "" {
		header = o.Styles.Notice.Render(cut(series.Notice, o.Width))
	}
	return header + strings.Repeat(" ", o.Width-lipgloss.Width(header)) + "\n" + g.String(), true
}

// header describes the last candle, with as much as fits.
func header(series Series, o Options) string {
	last := series.Candles[len(series.Candles)-1]
	volume := "Vol unknown"
	if last.Volume.Valid {
		volume = "Vol " + last.Volume.Decimal.String()
	}
	closing := "C " + o.FormatPrice(last.Close)
	prices := strings.Join([]string{"O " + o.FormatPrice(last.Open), "H " + o.FormatPrice(last.High), "L " + o.FormatPrice(last.Low), closing}, "  ")
	for _, parts := range [][]string{{prices, volume}, {prices}, {closing, volume}, {closing}} {
		text := strings.Join(append([]string{series.Interval.Code}, parts...), "  ")
		if lipgloss.Width(text) <= o.Width {
			return o.Styles.Axis.Render(text)
		}
	}
	return ""
}

// cut makes a text one line of at most this many cells.
func cut(text string, width int) string {
	return lipgloss.NewStyle().Inline(true).MaxWidth(width).Render(text)
}

func priceRange(candles []market.Candle) (low, high decimal.Decimal) {
	low, high = candles[0].Low, candles[0].High
	for _, c := range candles[1:] {
		low, high = decimal.Min(low, c.Low), decimal.Max(high, c.High)
	}
	return low, high
}

// scale places prices on the rows. Each row has two halves, counted from the
// bottom of the plot.
type scale struct {
	low, high decimal.Decimal
	halves    int
}

// newScale covers all candles, and each mark near enough to leave the candles at
// least a third of the height. The others are shown at the edge.
func newScale(candles []market.Candle, marks []mark, rows int) scale {
	low, high := priceRange(candles)
	// Without a least range, a price that hardly moves would look wild.
	if least := high.Shift(-3); high.Sub(low).LessThan(least) {
		margin := least.Sub(high.Sub(low)).Mul(decimal.New(5, -1))
		low, high = low.Sub(margin), high.Add(margin)
	}
	if !high.GreaterThan(low) {
		high = low.Add(decimal.NewFromInt(1))
	}
	limit := high.Sub(low).Mul(decimal.NewFromInt(3))
	for _, m := range marks {
		l, h := decimal.Min(low, m.price), decimal.Max(high, m.price)
		if h.Sub(l).LessThanOrEqual(limit) {
			low, high = l, h
		}
	}
	return scale{low: low, high: high, halves: 2 * rows}
}

// half returns the half row of a price. One outside the range is put at the edge.
func (s scale) half(price decimal.Decimal) int {
	steps := price.Sub(s.low).Mul(decimal.NewFromInt(int64(s.halves-1))).DivRound(s.high.Sub(s.low), 0)
	switch {
	case price.LessThanOrEqual(s.low):
		return 0
	case price.GreaterThanOrEqual(s.high):
		return s.halves - 1
	}
	return int(steps.IntPart())
}

// row returns the row of a price, counted from the top.
func (s scale) row(price decimal.Decimal) int { return (s.halves - 1 - s.half(price)) / 2 }

// labels returns round prices inside the range, about one for every three rows.
func (s scale) labels() []decimal.Decimal {
	count := decimal.NewFromInt(int64(max(s.halves/6, 1)))
	span := s.high.Sub(s.low)
	var step decimal.Decimal
	for exponent := span.Exponent() - 2; step.Mul(count).LessThan(span); exponent++ {
		for _, digit := range []int64{1, 2, 5} {
			if step = decimal.New(digit, exponent); step.Mul(count).GreaterThanOrEqual(span) {
				break
			}
		}
	}
	steps, _ := s.low.QuoRem(step, 0)
	var labels []decimal.Decimal
	for price := steps.Mul(step); price.LessThanOrEqual(s.high); price = price.Add(step) {
		if price.GreaterThanOrEqual(s.low) {
			labels = append(labels, price)
		}
	}
	return labels
}

// canvas draws the parts of a chart into a grid. Its first rows are the plot with
// the price axis, and its last row is the time axis.
type canvas struct {
	grid    *grid
	o       *Options
	rows    int // the rows of the plot
	plot    int // the columns of the plot
	step    int // the columns from one candle to the next
	candles []market.Candle
	scale   scale
}

// fitting returns how many candles fit, so many columns apart: one column stays free.
func fitting(plot, step int) int { return (plot + step - 2) / step }

// column returns the column of a candle. The last one leaves a column free, since
// a wick beside the axis would look like a second axis.
func (c *canvas) column(i int) int { return c.plot - 2 - (len(c.candles)-1-i)*c.step }

// drawMarks draws the lines, and writes every mark on the price axis. Marks that
// would share a row are moved apart, since each has to be readable. A line moves with
// its label, or it would run into the label of another price. One outside
// the range has an arrow head in the direction where it is.
func (c *canvas) drawMarks(marks []mark) {
	axis := "│"
	if c.o.ASCII {
		axis = "|"
	}
	for row := range c.rows {
		c.grid.put(row, c.plot, axis, &c.o.Styles.Axis)
	}
	marks = marks[:min(len(marks), c.rows)]
	slices.SortStableFunc(marks, func(a, b mark) int { return b.price.Cmp(a.price) })
	next := 0
	for i := range marks {
		marks[i].row = max(c.scale.row(marks[i].price), next)
		next = marks[i].row + 1
	}
	last := c.rows - 1
	for i := range slices.Backward(marks) {
		marks[i].row = min(marks[i].row, last)
		last = marks[i].row - 1
	}
	for _, m := range marks {
		switch {
		case m.price.GreaterThan(c.scale.high):
			c.grid.put(m.row, c.plot, "^", m.style)
		case m.price.LessThan(c.scale.low):
			c.grid.put(m.row, c.plot, "v", m.style)
		case m.line != 0:
			c.grid.put(m.row, 0, strings.Repeat(string(m.line), c.plot), m.style)
		}
		c.grid.put(m.row, c.plot+1, m.name, m.style)
		c.drawPrice(m.row, c.o.FormatPrice(m.price), m.style)
	}
}

func (c *canvas) drawPrice(row int, text string, style *lipgloss.Style) {
	c.grid.put(row, c.o.Width-lipgloss.Width(text), text, style)
}

// drawPrices writes round prices on the rows of the axis that no mark uses.
func (c *canvas) drawPrices() {
	previous := ""
	for _, price := range c.scale.labels() {
		row, text := c.scale.row(price), c.o.FormatPrice(price)
		room := c.o.Width - c.plot - 1 - nameWidth - 1
		if text != previous && lipgloss.Width(text) <= room && c.grid.blank(row, c.plot+1, c.o.Width) {
			c.drawPrice(row, text, &c.o.Styles.Axis)
		}
		previous = text
	}
}

// What a candle shows in one half of a row.
const (
	nothing = iota
	wick
	body
)

// The shapes of a candle in one row, by what is in its upper and its lower half.
// Falling bodies are solid blocks and rising ones are narrow, so that they differ
// without color. No character holds half a block and a wick, so there the block fills
// the row: a gap between the two would look like a broken candle.
var (
	risingShapes = [3][3]string{
		nothing: {nothing: "", wick: "╷", body: "╻"},
		wick:    {nothing: "╵", wick: "│", body: "╽"},
		body:    {nothing: "╹", wick: "╿", body: "┃"},
	}
	fallingShapes = [3][3]string{
		nothing: {nothing: "", wick: "╷", body: "▄"},
		wick:    {nothing: "╵", wick: "│", body: "█"},
		body:    {nothing: "▀", wick: "█", body: "█"},
	}
)

// drawCandle draws one candle. Its body is at least half a row high.
func (c *canvas) drawCandle(i int) {
	candle := c.candles[i]
	open, closing := c.scale.half(candle.Open), c.scale.half(candle.Close)
	high, low := c.scale.half(candle.High), c.scale.half(candle.Low)
	part := func(half int) int {
		switch {
		case half >= min(open, closing) && half <= max(open, closing):
			return body
		case half >= low && half <= high:
			return wick
		}
		return nothing
	}
	shapes, style, ascii := &risingShapes, &c.o.Styles.Rising, "O"
	if candle.Close.LessThan(candle.Open) {
		shapes, style, ascii = &fallingShapes, &c.o.Styles.Falling, "#"
	}
	unchanged := candle.Close.Equal(candle.Open)
	for row := range c.rows {
		lower := 2 * (c.rows - 1 - row)
		up, down := part(lower+1), part(lower)
		shape := shapes[up][down]
		switch {
		case shape == "":
			continue
		case up != body && down != body:
			if c.o.ASCII {
				shape = "|"
			}
		case unchanged:
			shape = unchangedShape(high > open, low < open, c.o.ASCII)
		case c.o.ASCII:
			shape = ascii
		}
		c.grid.put(row, c.column(i), shape, style)
	}
}

// unchangedShape is the body of a candle that closed where it opened.
func unchangedShape(above, below, ascii bool) string {
	switch {
	case ascii:
		return "+"
	case above && below:
		return "┼"
	case above:
		return "┴"
	case below:
		return "┬"
	}
	return "─"
}

// timeSteps are the distances between the times on the axis.
var timeSteps = []time.Duration{
	time.Second, 5 * time.Second, 10 * time.Second, 15 * time.Second, 30 * time.Second,
	time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute, 15 * time.Minute, 30 * time.Minute,
	time.Hour, 2 * time.Hour, 3 * time.Hour, 4 * time.Hour, 6 * time.Hour, 12 * time.Hour,
}

// drawTimes writes the time axis: the date under the first candle of each day,
// and round times between. Each text starts under the candle it belongs to. The name
// of the time zone comes first, because times without it would be misread.
func (c *canvas) drawTimes(interval market.Interval) {
	layout := "15:04"
	if interval.Length < time.Minute {
		layout = time.TimeOnly
	}
	const between = 2 // blank cells between two texts
	place := func(i int, layout string) {
		text, column := c.candles[i].Start.In(c.o.Location).Format(layout), c.column(i)
		if end := column + len(text); end <= c.o.Width && c.grid.blank(c.rows, max(column-between, 0), min(end+between, c.o.Width)) {
			c.grid.put(c.rows, column, text, &c.o.Styles.Axis)
		}
	}
	if c.o.ShowZone {
		last := c.candles[len(c.candles)-1].Start.In(c.o.Location)
		if zone := last.Format("MST"); len(zone) < c.o.Width {
			c.grid.put(c.rows, c.o.Width-len(zone), zone, &c.o.Styles.Axis)
		}
	}
	date := func(i int) market.Date { return market.DateOf(c.candles[i].Start, c.o.Location) }

	const dateLayout = "02 Jan"
	for i := 1; i < len(c.candles); i++ {
		if date(i) != date(i-1) {
			place(i, dateLayout)
		}
	}
	place(0, dateLayout)

	candles := (len(layout) + between + c.step - 1) / c.step
	found := slices.IndexFunc(timeSteps, func(d time.Duration) bool { return d >= time.Duration(candles)*interval.Length })
	if found < 0 || !interval.Intraday() {
		return
	}
	// nth counts the steps since midnight. A time is written where it changes, so
	// the times stay under their candles while the chart moves on.
	nth := func(i int) int {
		hour, minute, second := c.candles[i].Start.In(c.o.Location).Clock()
		return (hour*3600 + minute*60 + second) / int(timeSteps[found].Seconds())
	}
	for i := 1; i < len(c.candles); i++ {
		if nth(i) != nth(i-1) {
			place(i, layout)
		}
	}
}

// grid is a block of single cells, each with its own style.
type grid struct {
	width int
	cells []cell
}

type cell struct {
	text  string
	style *lipgloss.Style // nil for none
}

func newGrid(width, height int) *grid {
	return &grid{width: width, cells: slices.Repeat([]cell{{text: " "}}, width*height)}
}

// put writes a text whose characters are each one cell wide.
func (g *grid) put(row, column int, text string, style *lipgloss.Style) {
	for _, r := range text {
		g.cells[row*g.width+column] = cell{string(r), style}
		column++
	}
}

func (g *grid) blank(row, from, to int) bool {
	return !slices.ContainsFunc(g.cells[row*g.width+from:row*g.width+to], func(c cell) bool { return c.text != " " })
}

// String joins the cells, with one style sequence for each run of equal style.
func (g *grid) String() string {
	var out, run strings.Builder
	for i, c := range g.cells {
		run.WriteString(c.text)
		endOfRow := (i+1)%g.width == 0
		if endOfRow || g.cells[i+1].style != c.style {
			text := run.String()
			run.Reset()
			if c.style != nil {
				text = c.style.Render(text)
			}
			out.WriteString(text)
		}
		if endOfRow && i+1 < len(g.cells) {
			out.WriteByte('\n')
		}
	}
	return out.String()
}
