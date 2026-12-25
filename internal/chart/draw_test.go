package chart

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/shopspring/decimal"
)

var updateGolden = flag.Bool("update", false, "update golden files")

// picture is one chart to draw.
type picture struct {
	name          string
	width, height int
	series        Series
	options       Options
}

// series makes candles from "open high low close" texts, one interval apart.
func (d day) series(code, first string, prices ...string) Series {
	s := Series{Interval: interval(d.t, code), Live: true}
	start := d.at(first)
	for i, text := range prices {
		c := d.row("10:00 " + text)
		c.Start = start.Add(time.Duration(i) * s.Interval.Length)
		s.Candles = append(s.Candles, c)
	}
	return s
}

// waves is a longer series with trends, reversals and unchanged candles. Prices
// are in units of 10^exp.
func (d day) waves(code, first string, n int, base int64, exp int32) Series {
	s := Series{Interval: interval(d.t, code), Live: true}
	price, start := base, d.at(first)
	for i := range n {
		move := []int64{9, 14, -6, 11, 0, -17, 8, 21, -12, -9, 5, 16, -25, 7}[i%14]
		o, c := price, price+move
		s.Candles = append(s.Candles, market.Candle{
			Start: start.Add(time.Duration(i) * s.Interval.Length),
			Open:  decimal.New(o, exp), Close: decimal.New(c, exp),
			High:   decimal.New(max(o, c)+int64(i*7%11), exp),
			Low:    decimal.New(min(o, c)-int64(i*5%9), exp),
			Volume: decimal.NewNullDecimal(decimal.NewFromInt(int64(1000 + i*37%400))),
		})
		price = c
	}
	return s
}

func lines(entry, stop, target string) []Line {
	return []Line{{LineEntry, dec(entry)}, {LineStop, dec(stop)}, {LineTarget, dec(target)}}
}

func colors() Styles {
	fg := func(c string) lipgloss.Style { return lipgloss.NewStyle().Foreground(lipgloss.Color(c)) }
	return Styles{
		Rising: fg("2"), Falling: fg("1"), Axis: fg("8"), Last: fg("15").Bold(true),
		Entry: fg("4"), Stop: fg("9"), Target: fg("10"), Notice: fg("11"),
	}
}

func pictures(t *testing.T) []picture {
	d := newDay(t)
	option := market.Instrument{Ref: market.Ref{Exchange: "NFO"}, TickSize: dec("0.05")}.FormatPrice
	coin := market.Instrument{Ref: market.Ref{Exchange: "CRYPTO"}, TickSize: dec("0.00000001")}.FormatPrice
	bigCoin := market.Instrument{Ref: market.Ref{Exchange: "CRYPTO"}, TickSize: dec("0.01")}.FormatPrice

	// Two sessions: nothing between 15:30 and 09:15 leaves a gap.
	twoDays := d.waves("5m", "2026-12-23 14:00", 18, 11000, -2)
	today := d.waves("5m", "09:15", 16, 11090, -2)
	twoDays.Candles = append(twoDays.Candles, today.Candles...)
	noVolume := d.waves("5m", "09:15", 5, 11000, -2)
	noVolume.Candles[4].Volume = decimal.NullDecimal{}
	warned := d.waves("5m", "14:45", 30, 11000, -2)
	warned.Notice, warned.Live = "Live prices not added: history is 5h30m ahead of this clock. Check the server's time zone.", false

	normal := Options{Location: d.loc, FormatPrice: option, Last: dec("111.35"), Lines: lines("110.75", "109.60", "112.20")}
	with := func(o Options, change func(*Options)) Options {
		change(&o)
		return o
	}
	return []picture{
		{"two_days", 80, 18, twoDays, normal},
		{"colors", 60, 14, twoDays, with(normal, func(o *Options) { o.Styles = colors() })},
		{"ascii", 60, 16, twoDays, with(normal, func(o *Options) { o.ASCII = true })},
		{"smallest", 20, 6, twoDays, normal},
		{"no_lines", 40, 10, twoDays, Options{Location: d.loc, FormatPrice: option}},
		{"notice_over_candles", 60, 12, warned, normal},
		{"unknown_volume", 60, 10, noVolume, normal},
		{"seconds", 60, 10, d.waves("15s", "09:59:10", 60, 11000, -2), normal},
		{"hours", 60, 10, d.waves("1h", "09:15", 60, 11000, -2), normal},
		{"one_candle", 40, 10, d.series("5m", "10:00", "100 104 98 102 10"), Options{Location: d.loc, FormatPrice: option, Last: dec("102")}},
		{"flat_prices", 40, 10, d.series("5m", "10:00", "100 100 100 100 0", "100 100 100 100 0", "100 100 100 100 0"), Options{Location: d.loc, FormatPrice: option, Last: dec("100"), Lines: lines("100", "90", "120")}},
		{"candle_shapes", 40, 14, d.series("5m", "10:00",
			"100 110 90 105 1", "105 110 90 100 1", "100 110 90 100 1", "100 110 100 100 1", "100 100 90 100 1",
			"100 110 100 110 1", "110 110 100 100 1", "100 101 99 100.5 1", "100.5 101 99 100 1"), Options{Location: d.loc, FormatPrice: option}},
		{"lines_far_outside", 60, 12, d.waves("5m", "09:15", 20, 11000, -2), with(normal, func(o *Options) { o.Lines = lines("111", "10", "5000") })},
		{"all_lines_far_below", 40, 6, d.waves("5m", "09:15", 20, 11000, -2), with(normal, func(o *Options) { o.Last, o.Lines = dec("60"), lines("50", "40", "45") })},
		{"all_at_one_price", 40, 8, d.waves("5m", "09:15", 20, 11000, -2), with(normal, func(o *Options) { o.Lines = lines("111.35", "111.35", "111.35") })},
		{"tiny_prices", 60, 12, d.waves("1m", "09:15", 40, 1234, -8), Options{Location: time.UTC, FormatPrice: coin, Last: dec("0.00001250"), Lines: lines("0.00001240", "0.00001200", "0.00001300")}},
		{"large_prices", 60, 12, d.waves("1m", "09:15", 40, 98765, 2), Options{Location: time.UTC, FormatPrice: bigCoin, Last: dec("9889600"), Lines: lines("9880000.50", "9870000", "9999999.99")}},
		{"large_prices_smallest", 20, 6, d.waves("1m", "09:15", 40, 98765, 2), Options{Location: time.UTC, FormatPrice: bigCoin, Last: dec("9889600")}},
		{"prices_too_long", 20, 6, d.waves("1m", "09:15", 40, 987654321000, -2), Options{Location: time.UTC, FormatPrice: bigCoin}},
		{"no_history", 40, 8, Series{Interval: interval(t, "5m")}, normal},
		{"no_room", 19, 6, twoDays, normal},
	}
}

func (p picture) draw() string {
	p.options.Width, p.options.Height = p.width, p.height
	return Draw(p.series, p.options)
}

func TestDrawGolden(t *testing.T) {
	for _, p := range pictures(t) {
		t.Run(p.name, func(t *testing.T) {
			// The bars show where each line ends, so no editor can trim it.
			got := "|" + strings.ReplaceAll(p.draw(), "\n", "|\n|") + "|\n"
			path := filepath.Join("testdata", p.name+".golden")
			if *updateGolden {
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v; run: go test ./internal/chart -run TestDrawGolden -update", err)
			}
			if got != string(want) {
				t.Errorf("got\n%s\nwant\n%s", got, want)
			}
		})
	}
}

// At every size the block is exactly as large as asked, and every price that is
// marked can be read in full or is not there at all.
func TestDrawAtEverySize(t *testing.T) {
	for _, p := range pictures(t) {
		t.Run(p.name, func(t *testing.T) {
			for _, p.width = range []int{1, 2, 7, 19, 20, 21, 22, 23, 25, 28, 33, 39, 40, 41, 57, 80, 131, 200} {
				for p.height = 1; p.height <= 40; p.height += 1 + p.height/8 {
					out := p.draw()
					rows := strings.Split(out, "\n")
					if len(rows) != p.height {
						t.Fatalf("%dx%d: %d lines", p.width, p.height, len(rows))
					}
					for i, row := range rows {
						if got := lipgloss.Width(row); got != p.width {
							t.Fatalf("%dx%d: line %d is %d cells wide:\n%s", p.width, p.height, i, got, out)
						}
					}
					if !strings.Contains(out, "LTP") {
						continue // a notice, or no last price
					}
					for _, line := range p.options.Lines {
						if text := p.options.FormatPrice(line.Price); !strings.Contains(out, text) {
							t.Fatalf("%dx%d: the line at %s is missing:\n%s", p.width, p.height, text, out)
						}
					}
				}
			}
		})
	}
}

func TestDrawInASCII(t *testing.T) {
	for _, p := range pictures(t) {
		p.options.ASCII = true
		p.options.Styles = Styles{}
		if out := p.draw(); strings.ContainsFunc(out, func(r rune) bool { return r > '~' || r < ' ' && r != '\n' }) {
			t.Errorf("%s: not plain ASCII:\n%s", p.name, out)
		}
	}
}

// Color must never be the only difference between a rising and a falling candle.
func TestDirectionShowsWithoutColor(t *testing.T) {
	d := newDay(t)
	for _, ascii := range []bool{false, true} {
		o := Options{Width: 30, Height: 12, Location: d.loc, ASCII: ascii}
		rising := Draw(d.series("5m", "10:00", "100 112 96 108"), o)
		falling := Draw(d.series("5m", "10:00", "108 112 96 100"), o)
		_, rising, _ = strings.Cut(rising, "\n") // leave out the line with the prices
		_, falling, _ = strings.Cut(falling, "\n")
		if rising == falling {
			t.Errorf("ASCII %v: both look like\n%s", ascii, rising)
		}
	}
}

func TestDrawUsesTheExchangesTimeZone(t *testing.T) {
	d := newDay(t)
	s := d.waves("5m", "09:15", 30, 11000, -2)
	for name, want := range map[string]string{"Asia/Kolkata": "10:30", "UTC": "05:00", "America/New_York": "23:30"} {
		out := Draw(s, Options{Width: 80, Height: 10, Location: zone(t, name)})
		if !strings.Contains(out, want) {
			t.Errorf("%s: no %s on the axis:\n%s", name, want, out)
		}
	}
}

// Options may be left empty, and a panic here would take the screen down.
func TestDrawStrangeInput(t *testing.T) {
	zero := Series{Candles: make([]market.Candle, 3)}
	upsideDown := Series{Candles: []market.Candle{{Open: dec("5"), High: dec("1"), Low: dec("9"), Close: dec("5")}}}
	for _, s := range []Series{zero, upsideDown} {
		for _, o := range []Options{
			{Width: 40, Height: 10},
			{Width: 40, Height: 10, Last: dec("-5"), Lines: []Line{{LineStop, decimal.Zero}, {LineKind(99), dec("3")}}},
			{Width: 40, Height: 6, Last: dec("3"), Lines: slices.Repeat(lines("1", "2", "3"), 5)},
		} {
			if out := Draw(s, o); lipgloss.Height(out) != o.Height || lipgloss.Width(out) != o.Width {
				t.Errorf("not %dx%d:\n%s", o.Width, o.Height, out)
			}
		}
	}
}

func BenchmarkDraw(b *testing.B) {
	d := day{&testing.T{}, time.UTC}
	s := d.waves("5m", "09:15", 300, 11000, -2)
	o := Options{Width: 200, Height: 50, Location: time.UTC, Last: dec("111"), Lines: lines("110", "109", "112"), Styles: colors()}
	for b.Loop() {
		if Draw(s, o) == "" {
			b.Fatal(fmt.Errorf("nothing drawn"))
		}
	}
}

// TestLastCandleLeavesTheAxisFree checks that no candle is drawn right beside the
// axis: a wick there would look like a second one.
func TestLastCandleLeavesTheAxisFree(t *testing.T) {
	d := newDay(t)
	p := picture{height: 10, series: d.waves("5m", "09:15", 60, 11000, -2), options: Options{Location: d.loc, FormatPrice: decimal.Decimal.String}}
	last := &p.series.Candles[59]
	last.High, last.Low = dec("200"), dec("50")
	for _, p.width = range []int{30, 40, 60, 61, 120} {
		rows := strings.Split(p.draw(), "\n")
		for _, row := range rows[1 : len(rows)-1] {
			if plot := row[:strings.LastIndex(row, "│")]; !strings.HasSuffix(plot, " ") {
				t.Errorf("width %d: a candle touches the axis in %q", p.width, row)
			}
		}
	}
}

// A line runs to its own label. The entry is the lowest price in view here, and the
// stop below it needs the bottom row for its label.
func TestALineEndsAtItsLabel(t *testing.T) {
	d := newDay(t)
	series := d.series("1m", "10:00", "110 112 110 111", "111 114 111 113", "113 116 112 115", "115 118 114 117")
	for _, test := range []struct{ entry, stop, target string }{
		{"110", "102", "128"}, {"110", "109.9", "118"}, {"118", "102", "140"}, {"110.1", "110", "118"},
	} {
		for height := 6; height < 24; height++ {
			out := Draw(series, Options{Width: 60, Height: height, Last: dec("117"), Location: d.loc, FormatPrice: func(p decimal.Decimal) string { return p.StringFixed(2) }, Lines: lines(test.entry, test.stop, test.target)})
			for _, row := range strings.Split(out, "\n") {
				for name, line := range map[string]string{"ENT": "---", "SL": "===", "TGT": "..."} {
					other := strings.Contains(row, line) && !strings.Contains(row, name)
					if other {
						t.Errorf("entry %s, stop %s, height %d: the line of %s ends elsewhere: %s", test.entry, test.stop, height, name, row)
					}
				}
				if strings.Contains(row, "ENT") && !strings.Contains(row, "---") {
					t.Errorf("entry %s, stop %s, height %d: no line of the entry: %s", test.entry, test.stop, height, row)
				}
			}
		}
	}
}

// The times are the exchange's. Where the computer is in another zone, the axis says
// which one it means.
func TestDrawNamesTheZone(t *testing.T) {
	d := newDay(t)
	series := d.waves("5m", "09:15", 60, 11000, -2)
	for width := minWidth; width < 90; width++ {
		options := Options{Width: width, Height: 12, Location: d.loc, Last: dec("112")}
		if row := bottom(Draw(series, options)); strings.Contains(row, "IST") {
			t.Errorf("width %d: a zone nobody asked for: %q", width, row)
		}
		options.ShowZone = true
		if row := bottom(Draw(series, options)); !strings.HasSuffix(row, " IST") || lipgloss.Width(row) != width {
			t.Errorf("width %d: %q does not end in the zone", width, row)
		}
	}
}

func bottom(out string) string {
	rows := strings.Split(out, "\n")
	return rows[len(rows)-1]
}

// Half a block and a wick cannot share a cell, so the body fills it: a gap between
// the two would look like a broken candle.
func TestWickTouchesTheBody(t *testing.T) {
	for _, shapes := range [][3][3]string{risingShapes, fallingShapes} {
		for _, shape := range []string{shapes[wick][body], shapes[body][wick]} {
			if strings.ContainsAny(shape, "▄▀╻╹") {
				t.Errorf("%q leaves half a row empty between the wick and the body", shape)
			}
		}
	}
}

// A line across the plot ends at its own label, also where the labels are close.
func TestLinesEndAtTheirLabels(t *testing.T) {
	d := newDay(t)
	series := d.series("1m", "10:00", "272 278 270 271 1", "271 272 260 261 1", "261 273 260 272 1")
	for _, last := range []string{"271.3", "272.5", "268.8", "269", "277.9"} {
		out := Draw(series, Options{Width: 60, Height: 14, Last: dec(last), Lines: lines("272", "269", "278"), Location: d.loc})
		for name, line := range map[string]string{"ENT ": "--", "SL ": "==", "TGT ": ".."} {
			for row := range strings.SplitSeq(out, "\n") {
				if strings.Contains(row, name) != strings.Contains(row, line) {
					t.Fatalf("last price %s: %q and %q are on different rows:\n%s", last, line, name, out)
				}
			}
		}
	}
}
