package chart

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/marketcalls/openalgo-cli/internal/indicator"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/shopspring/decimal"
)

// View is a chart that can be stepped back through, with volume and indicators.
// The terminal draws it with DrawView. The scalper keeps using Draw.
type View struct {
	Options
	// Old says that Last is not the price of now any more. It is then marked OLD, in
	// the color of the axis.
	Old    bool
	Series Series
	// Cursor is the start of the candle the trader stepped to, or zero to follow the
	// newest one. A time and not an index, because candles are added and dropped
	// while the chart is open. When there is no such candle, the one before it is
	// meant. Series.Step moves it.
	Cursor time.Time
	// Zoom is how many columns further apart the candles are than Draw puts them,
	// from MinZoom to MaxZoom. One below 0 shows more candles. It never joins
	// several candles in one: a longer interval does that.
	Zoom int
	// Volume draws columns under the candles. Candles whose volume is not known have
	// none. When none is known, or all are 0 as for an index, there is no pane.
	Volume bool
	// FormatVolume writes a volume in the way of the exchange. Nil writes it plainly.
	FormatVolume func(decimal.Decimal) string
	// ShowZone adds the name of the time zone to the time of the candle. Set it when
	// Location is not the zone of this computer.
	ShowZone bool
	// Indicators are worked out over all of Series.Candles, one value for each, as
	// Studies.Update does it.
	Indicators []indicator.Result
	// IndicatorStyles has one style for each of Indicators. Every line is also named
	// in the first rows of its pane next to a sample of its pattern, so that it can
	// be told apart without color.
	IndicatorStyles []lipgloss.Style
	CursorStyle     lipgloss.Style
}

// The limits of View.Zoom.
const (
	MinZoom = -1
	MaxZoom = 2
)

const (
	// roomyRows is the least height of the candles while anything else is shown
	// that could be left out.
	roomyRows  = 8
	fewestRows = minHeight - 2
	volumeRows = 3
	// scaleRows is the height of an indicator with a scale of its own, below its name.
	scaleRows = 4
	// unknown stands for a value that is not known.
	unknown = "--"
)

// Step moves a cursor by a number of candles, back in time when by is negative. It
// stops at the oldest candle. Where it reaches the newest one it returns zero, so
// that the chart follows live prices again.
func (s Series) Step(cursor time.Time, by int) time.Time {
	at := max(s.indexAt(cursor)+by, 0)
	if at >= len(s.Candles)-1 {
		return time.Time{}
	}
	return s.Candles[at].Start
}

// indexAt returns the candle a cursor means, or -1 when there are none.
func (s Series) indexAt(cursor time.Time) int {
	if cursor.IsZero() {
		return len(s.Candles) - 1
	}
	after, found := slices.BinarySearchFunc(s.Candles, cursor, func(c market.Candle, at time.Time) int { return c.Start.Compare(at) })
	if found {
		return after
	}
	return min(max(after-1, 0), len(s.Candles)-1)
}

// DrawView returns exactly Height lines of exactly Width cells, joined by
// newlines, like Draw. From top to bottom:
//
//   - Series.Notice, if there is one;
//   - the candle at the cursor, or the last one: its date and time, open, high, low,
//     close, volume and the change from the candle before. This takes two lines when
//     it does not fit in one, and as much as fits when there is no height for two;
//   - one line with the name and the value there of each indicator over the candles;
//   - the candles with the price axis, the lines of Options and the cursor;
//   - volume, three rows high;
//   - a pane for each RSI or MACD, five rows high, named in its first row;
//   - the time axis.
//
// The candles keep at least eight rows. When there is not enough height, the
// lowest panes are left out first and the last line says how many are missing.
//
// The newest candle is at the right edge while the cursor is among the candles
// that fit. When it is older, it is drawn in the middle, or as near to it as the
// oldest candle allows. The same View always gives the same text.
func DrawView(v View) string {
	if v.Width < 1 || v.Height < 1 {
		return ""
	}
	if v.Location == nil {
		v.Location = time.UTC
	}
	if v.FormatPrice == nil {
		v.FormatPrice = decimal.Decimal.String
	}
	if v.FormatVolume == nil {
		v.FormatVolume = decimal.Decimal.String
	}
	if len(v.Series.Candles) == 0 {
		return drawNotice(cmp.Or(v.Series.Notice, "no candles yet"), v.Options)
	}
	d := newDrawing(v)
	if v.Width < minWidth || v.Height < minHeight || d.plot < minPlot {
		return drawNotice(cmp.Or(v.Series.Notice, "no room for a chart"), v.Options)
	}
	return strings.Join(d.lines(), "\n")
}

// drawing is a View with everything that several of its parts need.
type drawing struct {
	View
	marks      []mark
	priceWidth int             // the most cells a price of the series takes
	mostVolume decimal.Decimal // of any candle of the series
	places     int32           // the decimals that the prices of the series have
	plot, step int             // see canvas
	at         int             // the candle of the readout
	first, end int             // the candles on screen are first to end-1
}

func newDrawing(v View) *drawing {
	marks := v.marks()
	if v.Old && v.Last.IsPositive() {
		marks[0].name, marks[0].style = "OLD", &v.Styles.Axis
	}
	d := &drawing{View: v, marks: marks, at: v.Series.indexAt(v.Cursor), places: 2}
	candles := v.Series.Candles
	low, high := candles[0].Low, candles[0].High
	for _, c := range candles {
		if c.Low.LessThan(low) {
			low = c.Low
		}
		if c.High.GreaterThan(high) {
			high = c.High
		}
		if c.Volume.Valid && c.Volume.Decimal.GreaterThan(d.mostVolume) {
			d.mostVolume = c.Volume.Decimal
		}
		d.places = max(d.places, -c.Open.Exponent(), -c.High.Exponent(), -c.Low.Exponent(), -c.Close.Exponent())
	}
	// All prices count, and not only those on screen, so that nothing moves
	// sideways while the trader steps through the candles.
	d.priceWidth = max(lipgloss.Width(v.FormatPrice(low)), lipgloss.Width(v.FormatPrice(high)))
	axisWidth := d.priceWidth
	for _, m := range d.marks {
		axisWidth = max(axisWidth, lipgloss.Width(v.FormatPrice(m.price)))
	}
	d.plot = v.Width - (1 + nameWidth + 1 + axisWidth)
	d.step = 1
	if d.plot >= widePlot {
		d.step = 2
	}
	d.step = max(d.step+min(max(v.Zoom, MinZoom), MaxZoom), 1)

	fit := fitting(d.plot, d.step)
	d.end = len(candles)
	if d.at < d.end-fit {
		d.end = max(d.at+fit/2+1, fit)
	}
	d.first = max(d.end-fit, 0)
	return d
}

// pane is a part under the candles.
type pane struct {
	height int
	draw   func() []string
}

// lines draws everything, from top to bottom.
func (d *drawing) lines() []string {
	var over []int // the indicators over the candles
	var panes []pane
	if d.hasVolume() && d.Volume {
		panes = append(panes, pane{volumeRows, d.drawVolume})
	}
	for i, result := range d.Indicators {
		switch result.Spec.Kind {
		case indicator.RSI:
			panes = append(panes, pane{1 + scaleRows, func() []string { return d.drawRSI(i) }})
		case indicator.MACD:
			panes = append(panes, pane{1 + scaleRows, func() []string { return d.drawMACD(i) }})
		default:
			over = append(over, i)
		}
	}

	var lines []string
	if d.Series.Notice != "" {
		lines = append(lines, d.fill(d.Styles.Notice.Render(cut(d.Series.Notice, d.Width))))
	}
	rows := d.Height - 1 - len(lines) // of the candles
	named := len(over) > 0
	if named {
		rows--
	}
	readout := d.readout(2)
	if rows-len(readout) < roomyRows {
		readout = d.readout(1)
	}
	rows -= len(readout)
	if rows < fewestRows && named {
		named = false
		rows++
	}
	if rows < fewestRows { // the notice matters more
		readout = nil
		rows++
	}
	lines = append(lines, readout...)
	if named {
		lines = append(lines, d.nameOverlays(over))
	}

	shown := 0
	for shown < len(panes) && rows-panes[shown].height >= roomyRows {
		rows -= panes[shown].height
		shown++
	}
	lines = append(lines, d.drawCandles(rows, over)...)
	for _, p := range panes[:shown] {
		lines = append(lines, p.draw()...)
	}
	return append(lines, d.drawTimeAxis(len(panes)-shown))
}

// hasVolume reports whether any candle has a volume above zero. An index has 0 for
// all of them.
func (d *drawing) hasVolume() bool { return d.mostVolume.IsPositive() }

// fill makes a text exactly as wide as the chart.
func (d *drawing) fill(text string) string {
	return text + strings.Repeat(" ", max(d.Width-lipgloss.Width(text), 0))
}

// canvas returns an empty part of the chart with its axis.
func (d *drawing) canvas(rows int) *canvas {
	c := &canvas{
		grid: newGrid(d.Width, rows), o: &d.Options,
		rows: rows, plot: d.plot, step: d.step, candles: d.Series.Candles[d.first:d.end],
	}
	axis := "│"
	if d.ASCII {
		axis = "|"
	}
	for row := range rows {
		c.grid.put(row, c.plot, axis, &d.Styles.Axis)
	}
	return c
}

// finish draws the cursor over a part and returns its lines.
func (d *drawing) finish(c *canvas) []string {
	if !d.Cursor.IsZero() {
		c.drawCursor(d.at-d.first, d.CursorStyle)
	}
	return c.grid.lines()
}

// drawCandles draws the candles with everything that has a price.
func (d *drawing) drawCandles(rows int, over []int) []string {
	c := d.canvas(rows)
	reach := noSpan
	for _, i := range over {
		for _, line := range d.Indicators[i].Lines {
			reach = reach.with(d.onScreen(line))
		}
	}
	// The indicators count for the range as marks do: they are inside unless that
	// leaves too little height to the candles.
	marks := slices.Clone(d.marks)
	if reach != noSpan {
		marks = append(marks, mark{price: decimal.NewFromFloat(reach.low)}, mark{price: decimal.NewFromFloat(reach.high)})
	}
	c.scale = newScale(c.candles, marks, rows)
	c.drawMarks(d.marks)
	prices := span{c.scale.low.InexactFloat64(), c.scale.high.InexactFloat64()}
	for n, i := range over {
		for _, line := range d.Indicators[i].Lines {
			c.stroke(d.onScreen(line), prices, d.pen(i, n))
		}
	}
	for i := range c.candles {
		c.drawCandle(i)
	}
	c.drawPrices()
	return d.finish(c)
}

// drawTimeAxis draws the last line: the times, and how many panes there was no
// height for.
func (d *drawing) drawTimeAxis(missing int) string {
	c := &canvas{grid: newGrid(d.Width, 1), o: &d.Options, plot: d.plot, step: d.step, candles: d.Series.Candles[d.first:d.end]}
	if missing > 0 {
		text := fmt.Sprintf("+%d pane", missing)
		if missing > 1 {
			text += "s"
		}
		c.drawPrice(0, text, &d.Styles.Notice)
	}
	if d.Series.Interval.Intraday() {
		c.drawTimes(d.Series.Interval)
		return c.grid.lines()[0]
	}
	const between = 2 // blank cells between two dates
	layout := dateLayouts(d.Series.Interval).axis
	for i, candle := range c.candles {
		text, column := calendarDay(candle.Start, d.Location).Format(layout), c.column(i)
		if end := column + len(text); end <= d.Width && c.grid.blank(0, max(column-between, 0), min(end+between, d.Width)) {
			c.grid.put(0, column, text, &d.Styles.Axis)
		}
	}
	return c.grid.lines()[0]
}
