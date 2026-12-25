package chart

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/marketcalls/openalgo-cli/internal/indicator"
	"github.com/shopspring/decimal"
)

// span is a range of values that is spread over some rows.
type span struct{ low, high float64 }

var noSpan = span{math.Inf(1), math.Inf(-1)}

// with returns the span with every known value inside.
func (s span) with(values []float64) span {
	for _, v := range values {
		if indicator.Known(v) {
			s.low, s.high = min(s.low, v), max(s.high, v)
		}
	}
	return s
}

// steps returns where a value is when the span is divided into so many steps, from
// 0 at the bottom.
func (s span) steps(value float64, count int) float64 {
	return (value - s.low) / (s.high - s.low) * float64(count-1)
}

// row returns the row of a value, counted from the top.
func (s span) row(value float64, rows int) int {
	return rows - 1 - int(math.Round(s.steps(value, 4*rows)))/4
}

// pen is how the line of an indicator is drawn: with fine dots, or in ASCII with a
// character. The patterns differ, so that lines can be told apart without color.
type pen struct {
	style *lipgloss.Style
	every int // the distance between the dots; 1 is a solid line
	ascii string
}

// pens are the patterns in the order they are given out. A distance of 4 is not
// among them: all its dots could be behind the candles.
var pens = []pen{{every: 1, ascii: "*"}, {every: 2, ascii: "~"}, {every: 3, ascii: "x"}, {every: 5, ascii: "@"}}

// pen returns the pattern n with the style of an indicator.
func (d *drawing) pen(i, n int) pen {
	p := pens[n%len(pens)]
	if i < len(d.IndicatorStyles) {
		p.style = &d.IndicatorStyles[i]
	}
	return p
}

// A cell holds two columns and four rows of dots. These are the bits of a dot in its
// character, by column and by row from the top.
var dots = [2][4]rune{{0x01, 0x02, 0x04, 0x40}, {0x08, 0x10, 0x20, 0x80}}

const noDots = '\u2800'

// sample shows the pattern of a pen beside its name.
func (d *drawing) sample(p pen) string {
	if d.ASCII {
		return p.ascii + p.ascii
	}
	cells := []rune{noDots, noDots}
	for x := 0; x < 2*len(cells); x += p.every {
		cells[x/2] |= dots[x%2][1]
	}
	return string(cells)
}

// stroke draws a line through one value for each candle on screen. It has a gap
// where a value is not known, and ends at the edge where one is outside the span.
func (c *canvas) stroke(values []float64, s span, p pen) {
	height := 4 * c.rows
	level := func(y float64) int { return int(math.Round(min(max(y, -1), float64(height)))) }
	dot := func(x, y int) {
		if x < 0 || y < 0 || y >= height || x%p.every != 0 {
			return
		}
		row, column := c.rows-1-y/4, x/2
		text := p.ascii
		if !c.o.ASCII {
			char := []rune(c.grid.text(row, column))[0]
			if char < noDots || char > noDots+0xFF {
				char = noDots
			}
			text = string(char | dots[x%2][3-y%4])
		}
		c.grid.put(row, column, text, p.style)
	}
	joined, lastX, lastY := false, 0, 0.0
	for i, value := range values {
		if !indicator.Known(value) {
			joined = false
			continue
		}
		x, y := 2*c.column(i), s.steps(value, height)
		if !joined {
			dot(x, level(y))
		}
		for at := lastX + 1; joined && at <= x; at++ {
			// Each column is filled from the height of the one before, so that a
			// steep line has no holes.
			slope := (y - lastY) / float64(x-lastX)
			from, to := level(lastY+float64(slope*float64(at-1-lastX))), level(lastY+float64(slope*float64(at-lastX)))
			for from != to {
				if from < to {
					from++
				} else {
					from--
				}
				dot(at, from)
			}
			dot(at, to)
		}
		joined, lastX, lastY = true, x, y
	}
}

// lines joins the cells of each row. It gives the same as String in a fraction of
// the time: a chart has thousands of short runs and few styles, so what a style
// writes around a text is worked out only once.
func (g *grid) lines() []string {
	type frame struct{ before, after string }
	frames := map[*lipgloss.Style]frame{nil: {}}
	lines := make([]string, 0, len(g.cells)/g.width)
	for row := range slices.Chunk(g.cells, g.width) {
		var out strings.Builder
		style := (*lipgloss.Style)(nil)
		for _, c := range row {
			if c.style != style {
				if _, known := frames[c.style]; !known {
					before, after, _ := strings.Cut(c.style.Render("x"), "x")
					frames[c.style] = frame{before, after}
				}
				out.WriteString(frames[style].after + frames[c.style].before)
				style = c.style
			}
			out.WriteString(c.text)
		}
		out.WriteString(frames[style].after)
		lines = append(lines, out.String())
	}
	return lines
}

// text returns what is in a cell.
func (g *grid) text(row, column int) string { return g.cells[row*g.width+column].text }

// drawCursor marks the column of a candle in every row.
func (c *canvas) drawCursor(i int, style lipgloss.Style) {
	line := "┊"
	if c.o.ASCII {
		line = ":"
	}
	joined := map[*lipgloss.Style]*lipgloss.Style{nil: &style}
	for row := range c.rows {
		here := &c.grid.cells[row*c.grid.width+c.column(i)]
		if here.text == " " {
			here.text = line
		}
		if joined[here.style] == nil {
			both := here.style.Inherit(style)
			joined[here.style] = &both
		}
		here.style = joined[here.style]
	}
}

// label writes a value on the axis of a pane, if there is room.
func (c *canvas) label(row int, text string) {
	room := c.o.Width - c.plot - 1
	if width := lipgloss.Width(text); width <= room && c.grid.blank(row, c.plot+1, c.o.Width) {
		c.drawPrice(row, text, &c.o.Styles.Axis)
	}
}

// onScreen returns the values of a line for the candles on screen, or none when it
// was worked out from other candles.
func (d *drawing) onScreen(line indicator.Line) []float64 {
	if len(line.Values) != len(d.Series.Candles) {
		return nil
	}
	return line.Values[d.first:d.end]
}

// drawVolume draws a column for each candle. The highest leaves a little room, so
// that it does not touch the candles above it.
func (d *drawing) drawVolume() []string {
	c := d.canvas(volumeRows)
	shapes := []rune(" ▁▂▃▄▅▆▇█")
	if d.ASCII {
		shapes = []rune(" ....%%%%")
	}
	most := decimal.Zero
	for _, candle := range c.candles {
		if candle.Volume.Valid {
			most = decimal.Max(most, candle.Volume.Decimal)
		}
	}
	if most.IsPositive() {
		c.label(0, Compact(most))
	}
	c.grid.put(volumeRows-1, c.plot+1, "VOL", &d.Styles.Axis)
	for i, candle := range c.candles {
		if !candle.Volume.Valid || !candle.Volume.Decimal.IsPositive() {
			continue
		}
		style := &d.Styles.Rising
		if candle.Close.LessThan(candle.Open) {
			style = &d.Styles.Falling
		}
		eighths := candle.Volume.Decimal.Mul(decimal.NewFromInt(8*volumeRows-2)).DivRound(most, 0).IntPart()
		for row, left := volumeRows-1, int(max(eighths, 1)); left > 0; row, left = row-1, left-8 {
			c.grid.put(row, c.column(i), string(shapes[min(left, 8)]), style)
		}
	}
	return d.finish(c)
}

// Compact writes a volume or an open interest in a few cells: 950, 4.2k, 105k, 12.5M.
func Compact(volume decimal.Decimal) string {
	for _, unit := range []struct {
		exponent int32
		name     string
	}{{9, "B"}, {6, "M"}, {3, "k"}} {
		if short := volume.Shift(-unit.exponent); short.GreaterThanOrEqual(decimal.NewFromInt(1)) {
			places := int32(1)
			if short.GreaterThanOrEqual(decimal.NewFromInt(100)) {
				places = 0
			}
			return short.Round(places).String() + unit.name
		}
	}
	return volume.String()
}

// drawRSI draws the index from 0 to 100, with the two levels traders watch.
func (d *drawing) drawRSI(i int) []string {
	result := d.Indicators[i]
	line, scale, pen := result.Lines[0], span{0, 100}, d.pen(i, 0)
	value := unknown
	if v := d.valueAt(line); indicator.Known(v) {
		value = fmt.Sprintf("%.1f", v)
	}
	name := result.Spec.String()
	c := d.canvas(scaleRows)
	level := "·"
	if d.ASCII {
		level = "."
	}
	for _, at := range []float64{70, 30} {
		row := scale.row(at, scaleRows)
		c.grid.put(row, 0, strings.Repeat(level, c.plot), &d.Styles.Axis)
		c.label(row, fmt.Sprint(at))
	}
	c.stroke(d.onScreen(line), scale, pen)
	names := d.names([]named{{newPart(pen.style, name+" "+value), newPart(pen.style, name)}})
	return append([]string{names}, d.finish(c)...)
}

// drawMACD draws the two lines, and their difference as columns around zero.
func (d *drawing) drawMACD(i int) []string {
	result := d.Indicators[i]
	scale := span{0, 0}
	for _, line := range result.Lines {
		scale = scale.with(d.onScreen(line))
	}
	if scale.low == scale.high {
		scale = span{-1, 1}
	}
	c := d.canvas(scaleRows)
	c.label(scale.row(0, scaleRows), "0")
	for _, end := range []float64{scale.high, scale.low} {
		if end != 0 {
			c.label(scale.row(end, scaleRows), d.price(end))
		}
	}
	names := make([]named, len(result.Lines))
	for n, line := range slices.Backward(result.Lines) { // the columns first
		pen, name := d.pen(i, 0), "hist"
		switch line.Role {
		case indicator.RoleHistogram:
			c.columns(d.onScreen(line), scale)
		case indicator.RoleSignal:
			pen = d.pen(i, 1)
			name = d.sample(pen) + " signal"
			c.stroke(d.onScreen(line), scale, pen)
		default:
			name = d.sample(pen) + " " + result.Spec.String()
			c.stroke(d.onScreen(line), scale, pen)
		}
		names[n] = named{newPart(pen.style, name+" "+d.price(d.valueAt(line))), newPart(pen.style, name)}
	}
	return append([]string{d.names(names)}, d.finish(c)...)
}

// columns draws a column from zero to each value, to the nearest half of a row.
func (c *canvas) columns(values []float64, s span) {
	halves := func(value float64) int { return int(math.Round(s.steps(value, 2*c.rows+1))) }
	zero := halves(0)
	for i, value := range values {
		if !indicator.Known(value) {
			continue
		}
		style := &c.o.Styles.Rising
		if value < 0 {
			style = &c.o.Styles.Falling
		}
		from, to := min(zero, halves(value)), max(zero, halves(value))
		for half := from; half < to; half++ {
			shape := []string{"▄", "▀"}[half%2]
			switch {
			case c.o.ASCII:
				shape = "#"
			case half%2 == 1 && half > from:
				shape = "█"
			}
			c.grid.put(c.rows-1-half/2, c.column(i), shape, style)
		}
	}
}
