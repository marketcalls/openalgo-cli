package chart

import (
	"fmt"
	"math"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/marketcalls/openalgo-cli/internal/indicator"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/shopspring/decimal"
)

// apart is what stands between two parts of a line of text.
const apart = "  "

// part is a piece of text that is written in full or not at all.
type part struct {
	text  string // with its styles
	width int
}

func newPart(style *lipgloss.Style, text string) part {
	p := part{text: text, width: lipgloss.Width(text)}
	if style != nil {
		p.text = style.Render(text)
	}
	return p
}

// readout describes the candle at the cursor in at most this many lines. Every part
// has the same width for all candles of the series, so that the figures stay in
// their places while the trader steps through them.
func (d *drawing) readout(lines int) []string {
	candles := d.Series.Candles
	candle := candles[d.at]
	figure := func(name, value string, width int) part {
		name = d.Styles.Axis.Render(name)
		value += strings.Repeat(" ", max(width-lipgloss.Width(value), 0))
		return part{text: name + " " + value, width: lipgloss.Width(name) + 1 + lipgloss.Width(value)}
	}
	price := func(name string, p decimal.Decimal) part { return figure(name, d.FormatPrice(p), d.priceWidth) }

	when := newPart(&d.Styles.Axis, d.when(candle.Start))
	opening, high, low, closing := price("O", candle.Open), price("H", candle.High), price("L", candle.Low), price("C", candle.Close)
	change := newPart(nil, fmt.Sprintf("%-7s", unknown))
	if d.at > 0 && candles[d.at-1].Close.IsPositive() {
		before := candles[d.at-1].Close
		percent := candle.Close.Sub(before).Shift(2).DivRound(before, 2)
		text, style := percent.StringFixed(2)+"%", (*lipgloss.Style)(nil)
		switch percent.Sign() {
		case 1:
			text, style = "+"+text, &d.Styles.Rising
		case -1:
			style = &d.Styles.Falling
		}
		change = newPart(style, fmt.Sprintf("%-7s", text))
	}
	all := []part{when, opening, high, low, closing}
	if d.hasVolume() {
		volume := unknown
		if candle.Volume.Valid {
			volume = d.FormatVolume(candle.Volume.Decimal)
		}
		all = append(all, figure("V", volume, lipgloss.Width(d.FormatVolume(d.mostVolume))))
	}
	for _, parts := range [][]part{
		append(all, change),
		{when, opening, high, low, closing, change},
		{when, opening, high, low, closing},
		{when, closing, change},
		{when, closing},
		{closing},
	} {
		if wrapped := wrap(parts, d.Width, lines); wrapped != nil {
			for i := range wrapped {
				wrapped[i] = d.fill(wrapped[i])
			}
			return wrapped
		}
	}
	return []string{d.fill("")}
}

// wrap writes the parts in at most this many lines, or returns nil when they do not
// fit. Later lines begin under the second part.
func wrap(parts []part, width, lines int) []string {
	out, used := []string{parts[0].text}, parts[0].width
	for _, p := range parts[1:] {
		if used+len(apart)+p.width > width {
			if len(out) == lines {
				return nil
			}
			out, used = append(out, strings.Repeat(" ", parts[0].width)), parts[0].width
		}
		out[len(out)-1] += apart + p.text
		used += len(apart) + p.width
		if used > width {
			return nil
		}
	}
	if used > width {
		return nil
	}
	return out
}

// layouts are how dates are written.
type layouts struct{ readout, axis string }

// dateLayouts returns how the candles of a day or longer are named.
func dateLayouts(interval market.Interval) layouts {
	switch interval.Code {
	case "M", "Q":
		return layouts{"Jan 2006", "Jan 2006"}
	case "Y":
		return layouts{"2006", "2006"}
	}
	return layouts{"02 Jan 2006", "02 Jan"}
}

// when writes the date and time of a candle.
func (d *drawing) when(start time.Time) string {
	interval := d.Series.Interval
	if !interval.Intraday() {
		return calendarDay(start, d.Location).Format(dateLayouts(interval).readout)
	}
	layout := "02 Jan 15:04"
	if interval.Length < time.Minute {
		layout += ":05"
	}
	if d.ShowZone {
		layout += " MST"
	}
	return start.In(d.Location).Format(layout)
}

// calendarDay returns a time on the date of a daily or longer candle. Servers stamp
// such a candle with midnight UTC of its date, wherever the exchange is, or with a
// moment of that day at the exchange.
func calendarDay(start time.Time, exchange *time.Location) time.Time {
	if utc := start.UTC(); utc.Equal(utc.Truncate(24 * time.Hour)) {
		return utc
	}
	return start.In(exchange)
}

// named is an entry of a line that names indicators.
type named struct {
	full  part // the name with its values
	short part // the name alone, for when there is no room
}

// names writes as many entries as fit, and how many are missing.
func (d *drawing) names(list []named) string {
	out, used := "", 0
	for i, entry := range list {
		if i > 0 {
			out += apart
			used += len(apart)
		}
		rest := ""
		if i < len(list)-1 {
			rest = fmt.Sprintf(" +%d", len(list)-1-i)
		}
		room := d.Width - used - len(rest)
		switch {
		case entry.full.width <= room:
			out, used = out+entry.full.text, used+entry.full.width
		case entry.short.width <= room:
			out, used = out+entry.short.text, used+entry.short.width
		default:
			missing := fmt.Sprintf("+%d", len(list)-i)
			if used+len(missing) <= d.Width {
				out += d.Styles.Notice.Render(missing)
			}
			return d.fill(out)
		}
	}
	return d.fill(out)
}

// nameOverlays writes the line with the indicators over the candles.
func (d *drawing) nameOverlays(over []int) string {
	var list []named
	for n, i := range over {
		result, values := d.Indicators[i], ""
		for _, role := range []indicator.Role{indicator.RoleUpper, indicator.RoleMain, indicator.RoleLower} {
			for _, line := range result.Lines {
				if line.Role == role {
					values += " " + d.price(d.valueAt(line))
				}
			}
		}
		pen := d.pen(i, n)
		name := d.sample(pen) + " " + result.Spec.String()
		list = append(list, named{newPart(pen.style, name+values), newPart(pen.style, name)})
	}
	return d.names(list)
}

// valueAt returns the value of an indicator at the candle of the readout.
func (d *drawing) valueAt(line indicator.Line) float64 {
	if len(line.Values) != len(d.Series.Candles) {
		return math.NaN()
	}
	return line.Values[d.at]
}

// price writes a value of an indicator that is a price or a difference of prices.
func (d *drawing) price(value float64) string {
	if !indicator.Known(value) {
		return unknown
	}
	// Without rounding, an instrument whose tick size is not known would get every
	// digit of the calculation.
	return d.FormatPrice(decimal.NewFromFloat(value).Round(d.places))
}
