package chart

import (
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/indicator"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/shopspring/decimal"
)

// hills is a long series that rises and falls, with a volume for each candle.
// Prices are in units of 10^exp.
func (d day) hills(code, first string, n int, base int64, exp int32) Series {
	s := Series{Interval: interval(d.t, code), Live: true}
	price, start, seed := base, d.at(first), int64(7)
	random := func(below int64) int64 {
		seed = seed * 48271 % 2147483647
		return seed % below
	}
	for i := range n {
		trend := []int64{6, -4, -9, 3, 8}[i/23%5]
		o, c := price, price+random(41)-20+trend
		s.Candles = append(s.Candles, market.Candle{
			Start: start.Add(time.Duration(i) * s.Interval.Length),
			Open:  decimal.New(o, exp), Close: decimal.New(c, exp),
			High: decimal.New(max(o, c)+random(9), exp), Low: decimal.New(min(o, c)-random(9), exp),
			Volume: decimal.NewNullDecimal(decimal.NewFromInt(500 + random(9000))),
		})
		price = c + random(5) - 2
	}
	return s
}

// calendar gives the candles dates instead of times: midnight UTC, as most servers
// stamp them.
func (s Series) calendar(t *testing.T, code string, next func(time.Time) time.Time) Series {
	s.Interval, s.Live = interval(t, code), false
	s.Candles = slices.Clone(s.Candles)
	at := time.Date(2023, 1, 2, 0, 0, 0, 0, time.UTC)
	for i := range s.Candles {
		s.Candles[i].Start = at
		at = next(at)
	}
	return s
}

func study(s Series, specs ...indicator.Spec) []indicator.Result {
	return new(Studies).Update(s, specs)
}

func viewColors() []lipgloss.Style {
	fg := func(c string) lipgloss.Style { return lipgloss.NewStyle().Foreground(lipgloss.Color(c)) }
	return []lipgloss.Style{fg("12"), fg("3"), fg("5"), fg("6")}
}

type scene struct {
	name          string
	width, height int
	view          View
}

func scenes(t *testing.T) []scene {
	d := newDay(t)
	stock := market.Instrument{Ref: market.Ref{Exchange: "NSE"}, TickSize: dec("0.05")}.FormatPrice
	index := market.Instrument{Ref: market.Ref{Exchange: "NSE_INDEX"}}.FormatPrice
	coin := market.Instrument{Ref: market.Ref{Exchange: "CRYPTO"}, TickSize: dec("0.00000001")}.FormatPrice
	volume := func(v decimal.Decimal) string { return market.Lookup("NSE").FormatNumber(v, 0) }
	sma, ema, bands := indicator.Default(indicator.SMA), indicator.Default(indicator.EMA), indicator.Default(indicator.Bollinger)
	rsi, macd := indicator.Default(indicator.RSI), indicator.Default(indicator.MACD)

	s := d.hills("5m", "09:15", 300, 150000, -2)
	last := s.Candles[299].Close
	full := View{
		Options: Options{Location: d.loc, FormatPrice: stock, Last: last},
		Series:  s, Volume: true, FormatVolume: volume, Indicators: study(s, sma, ema, rsi, macd),
	}
	with := func(change func(*View)) View {
		v := full
		change(&v)
		return v
	}
	color := func(v *View) {
		v.Styles, v.IndicatorStyles = colors(), viewColors()
		v.CursorStyle = lipgloss.NewStyle().Background(lipgloss.Color("0"))
	}
	flat := d.series("5m", "10:00", slices.Repeat([]string{"100 100 100 100 0"}, 40)...)
	tiny := d.hills("15s", "09:15", 120, 12340, -8)
	short := d.hills("5m", "10:00", 12, 150000, -2)
	short.Candles[11].Volume = decimal.NullDecimal{}
	daily := s.calendar(t, "D", func(at time.Time) time.Time { return at.AddDate(0, 0, 1) })
	monthly := s.calendar(t, "M", func(at time.Time) time.Time { return at.AddDate(0, 1, 0) })
	warned := s
	warned.Notice = "Live prices not added: history is 5h30m ahead of this clock. Check the server's time zone."
	silent := s
	silent.Candles = slices.Clone(s.Candles)
	for i := range silent.Candles {
		silent.Candles[i].Volume = decimal.NewNullDecimal(decimal.Zero)
	}

	return []scene{
		{"full", 100, 40, full},
		{"full_colors", 100, 40, with(color)},
		{"full_ascii", 100, 40, with(func(v *View) { v.ASCII = true })},
		{"cursor", 80, 34, with(func(v *View) { v.Cursor = s.Candles[290].Start })},
		{"cursor_colors", 80, 34, with(func(v *View) { color(v); v.Cursor = s.Candles[290].Start })},
		{"cursor_ascii", 80, 34, with(func(v *View) { v.ASCII, v.Cursor = true, s.Candles[290].Start })},
		{"cursor_far_back", 80, 24, with(func(v *View) { v.Cursor = s.Candles[150].Start })},
		{"cursor_oldest", 80, 24, with(func(v *View) { v.Cursor = s.Candles[0].Start })},
		{"bands", 80, 24, with(func(v *View) { v.Indicators, v.Volume = study(s, bands, ema), false })},
		{"zoom_in", 80, 20, with(func(v *View) { v.Zoom, v.Indicators = MaxZoom, study(s, sma) })},
		{"zoom_out", 80, 20, with(func(v *View) { v.Zoom, v.Indicators = MinZoom, study(s, sma, ema) })},
		{"narrow", 40, 18, with(func(v *View) { v.Indicators = study(s, sma, ema) })},
		{"narrow_colors", 40, 18, with(func(v *View) { color(v); v.Indicators = study(s, sma, ema) })},
		{"panes_missing", 60, 20, full},
		{"low", 60, 10, full},
		{"smallest", 20, 6, full},
		{"too_small", 19, 6, full},
		{"lines", 80, 20, with(func(v *View) { v.Indicators, v.Lines = nil, lines("1498", "1495", "1512") })},
		{"notice", 80, 20, with(func(v *View) { v.Series = warned })},
		{"no_candles", 40, 8, View{Options: full.Options, Volume: true}},
		{"few_candles", 60, 26, View{Options: full.Options, Series: short, Volume: true, FormatVolume: volume, Indicators: study(short, sma, ema, rsi)}},
		{"flat", 60, 26, View{Options: Options{Location: d.loc, FormatPrice: stock}, Series: flat, Volume: true, Indicators: study(flat, bands, rsi, macd)}},
		{"seconds_and_zone", 100, 20, View{Options: Options{Location: d.loc, FormatPrice: coin}, Series: tiny, ShowZone: true, Volume: true, Indicators: study(tiny, sma, macd)}},
		{"index", 80, 16, with(func(v *View) { v.Series, v.FormatPrice, v.Indicators = silent, index, study(silent, sma) })},
		{"days", 80, 16, with(func(v *View) { v.Series, v.Indicators, v.Cursor = daily, nil, daily.Candles[290].Start })},
		{"months", 80, 16, with(func(v *View) { v.Series, v.Indicators = monthly, nil })},
	}
}

func (s scene) draw() string {
	s.view.Width, s.view.Height = s.width, s.height
	return DrawView(s.view)
}

func TestDrawViewGolden(t *testing.T) {
	for _, s := range scenes(t) {
		t.Run(s.name, func(t *testing.T) {
			got := "|" + strings.ReplaceAll(s.draw(), "\n", "|\n|") + "|\n"
			path := filepath.Join("testdata", "view_"+s.name+".golden")
			if *updateGolden {
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v; run: go test ./internal/chart -run TestDrawViewGolden -update", err)
			}
			if got != string(want) {
				t.Errorf("got\n%s\nwant\n%s", got, want)
			}
		})
	}
}

// At every size and zoom the block is exactly as large as asked.
func TestDrawViewAtEverySize(t *testing.T) {
	for _, s := range scenes(t) {
		t.Run(s.name, func(t *testing.T) {
			for _, s.width = range []int{1, 7, 19, 20, 22, 25, 33, 41, 57, 131} {
				for s.height = 1; s.height <= 45; s.height += 1 + s.height/4 {
					s.view.Zoom = s.height%6 - 2 // one more on each side than there are
					out := s.draw()
					rows := strings.Split(out, "\n")
					if len(rows) != s.height {
						t.Fatalf("%dx%d: %d lines", s.width, s.height, len(rows))
					}
					for i, row := range rows {
						if got := lipgloss.Width(row); got != s.width {
							t.Fatalf("%dx%d: line %d is %d cells wide:\n%s", s.width, s.height, i, got, out)
						}
					}
				}
			}
		})
	}
}

func TestDrawViewInASCII(t *testing.T) {
	for _, s := range scenes(t) {
		s.view.ASCII = true
		s.view.Styles, s.view.IndicatorStyles, s.view.CursorStyle = Styles{}, nil, lipgloss.Style{}
		if out := s.draw(); strings.ContainsFunc(out, func(r rune) bool { return r > '~' || r < ' ' && r != '\n' }) {
			t.Errorf("%s: not plain ASCII:\n%s", s.name, out)
		}
	}
}

// Color only adds to what is there without it.
func TestDrawViewSaysTheSameWithoutColor(t *testing.T) {
	for _, s := range scenes(t) {
		s.view.Styles, s.view.IndicatorStyles, s.view.CursorStyle = colors(), viewColors(), lipgloss.NewStyle().Reverse(true)
		colored := s.draw()
		s.view.Styles, s.view.IndicatorStyles, s.view.CursorStyle = Styles{}, nil, lipgloss.Style{}
		if plain := s.draw(); ansi.Strip(colored) != plain {
			t.Errorf("%s: with color\n%s\nwithout\n%s", s.name, ansi.Strip(colored), plain)
		}
	}
}

// The trader reads prices from these lines, so they have to be those of the candle
// under the cursor, and nothing may move while the cursor does.
func TestReadoutFollowsTheCursor(t *testing.T) {
	d := newDay(t)
	s := d.hills("5m", "09:15", 200, 99950, -2)
	if low, high := priceRange(s.Candles); !low.LessThan(dec("1000")) || !high.GreaterThan(dec("1000")) {
		t.Fatal("the prices should not all have the same length")
	}
	price := market.Instrument{Ref: market.Ref{Exchange: "NSE"}, TickSize: dec("0.05")}.FormatPrice
	v := View{
		Options: Options{Width: 100, Height: 30, Location: d.loc, FormatPrice: price}, Series: s, Volume: true,
		Indicators: study(s, indicator.Default(indicator.SMA), indicator.Default(indicator.RSI)),
	}
	// layout is where the last row of the volume and the price axis are.
	layout := func(out string) [2]int {
		lines := strings.Split(out, "\n")
		volume := slices.IndexFunc(lines, func(line string) bool { return strings.Contains(line, "VOL") })
		return [2]int{volume, slices.Index([]rune(lines[volume]), '│')}
	}
	want := layout(DrawView(v))
	cursor := time.Time{}
	for i := len(s.Candles) - 1; i >= 0; i-- {
		v.Cursor = cursor
		out := DrawView(v)
		lines := strings.Split(out, "\n")
		c := s.Candles[i]
		for _, text := range []string{
			c.Start.In(d.loc).Format("02 Jan 15:04"), "O " + price(c.Open), "H " + price(c.High), "L " + price(c.Low), "C " + price(c.Close),
			"V " + c.Volume.Decimal.String(),
		} {
			if !strings.Contains(lines[0]+" ", text+" ") {
				t.Fatalf("candle %d: no %q in %q", i, text, lines[0])
			}
		}
		if i > 0 {
			before := s.Candles[i-1].Close
			change := c.Close.Sub(before).Mul(dec("100")).Div(before).StringFixed(2) + "%"
			if c.Close.GreaterThan(before) && change != "0.00%" {
				change = "+" + change
			}
			if !strings.Contains(lines[0], " "+change+" ") {
				t.Fatalf("candle %d: no %q in %q", i, change, lines[0])
			}
		}
		if i >= 20 { // the last twenty closes
			sum := decimal.Zero
			for _, c := range s.Candles[i-19 : i+1] {
				sum = sum.Add(c.Close)
			}
			// Half of the last digit may be rounded up or down.
			mean := sum.Div(dec("20"))
			up, down := "SMA 20 "+price(mean)+" ", "SMA 20 "+price(mean.Sub(dec("0.000001")))+" "
			if !strings.Contains(lines[1], up) && !strings.Contains(lines[1], down) {
				t.Fatalf("candle %d: no %q in %q", i, up, lines[1])
			}
		}
		if got := layout(out); got != want {
			t.Fatalf("candle %d: the chart moved from %v to %v", i, want, got)
		}
		if marked := strings.Count(out, "┊") > 5; marked != !cursor.IsZero() {
			t.Fatalf("candle %d: the cursor is shown: %t\n%s", i, marked, out)
		}
		cursor = s.Step(cursor, -1)
	}
	if !cursor.Equal(s.Candles[0].Start) {
		t.Errorf("the cursor went beyond the oldest candle, to %s", cursor)
	}
}

func TestStep(t *testing.T) {
	d := newDay(t)
	s := d.hills("5m", "09:15", 5, 1000, 0)
	at := func(i int) time.Time { return s.Candles[i].Start }
	for _, test := range []struct {
		name   string
		cursor time.Time
		by     int
		want   time.Time
	}{
		{"back from the newest", time.Time{}, -1, at(3)},
		{"back again", at(3), -1, at(2)},
		{"many back", time.Time{}, -20, at(0)},
		{"on", at(1), 1, at(2)},
		{"on to the newest follows it", at(3), 1, time.Time{}},
		{"far on follows the newest", at(0), 20, time.Time{}},
		{"on from the newest", time.Time{}, 1, time.Time{}},
		{"a candle that is gone stands for the one before", at(2).Add(time.Minute), -1, at(1)},
		{"a candle older than all", at(0).Add(-time.Hour), 1, at(1)},
	} {
		if got := s.Step(test.cursor, test.by); !got.Equal(test.want) {
			t.Errorf("%s: %s, want %s", test.name, got, test.want)
		}
	}
	for _, by := range []int{-1, 0, 1} {
		if got := (Series{}).Step(at(0), by); !got.IsZero() {
			t.Errorf("a step of %d without candles gives %s", by, got)
		}
	}
	if got := (Series{Candles: s.Candles[:1]}).Step(time.Time{}, -1); !got.IsZero() {
		t.Errorf("a step back from the only candle gives %s", got)
	}
}

// constant is an indicator with the same values for every candle.
func constant(s Series, spec indicator.Spec, values ...float64) indicator.Result {
	result := indicator.Compute(spec, make([]float64, len(s.Candles)))
	for i, line := range result.Lines {
		for j := range line.Values {
			line.Values[j] = values[i]
		}
	}
	return result
}

// rowsWith returns the lines of a drawing that hold one of these characters.
func rowsWith(out string, match func(rune) bool) (rows []int) {
	for i, line := range strings.Split(out, "\n") {
		if strings.ContainsFunc(line, match) {
			rows = append(rows, i)
		}
	}
	return rows
}

func isDots(r rune) bool { return r > noDots && r <= noDots+0xFF }

// A line at the wrong height would show a price that was never the average.
func TestLinesAreAtTheirPrice(t *testing.T) {
	d := newDay(t)
	s := d.series("5m", "10:00", slices.Repeat([]string{"100 110 90 105 10"}, 30)...)
	for _, value := range []string{"90", "95.5", "100", "103", "110"} {
		// The last price is marked at its row of the axis.
		out := DrawView(View{
			Options: Options{Width: 60, Height: 23, Last: dec(value)}, Series: s,
			Indicators: []indicator.Result{constant(s, indicator.Default(indicator.SMA), dec(value).InexactFloat64())},
		})
		rows, marked := rowsWith(out, isDots), rowsWith(out, func(r rune) bool { return r == 'T' }) // LTP
		if want := append([]int{1}, marked...); len(marked) != 1 || !slices.Equal(rows, want) {
			t.Errorf("%s: the average is in the lines %v, want %v:\n%s", value, rows, want, out)
		}
	}
}

func TestPanesHaveTheirOwnScale(t *testing.T) {
	d := newDay(t)
	s := d.series("5m", "10:00", slices.Repeat([]string{"100 110 90 105 10"}, 30)...)
	v := View{Options: Options{Width: 60, Height: 25}, Series: s}
	const pane = 25 - 1 - scaleRows // the first line below the name
	for value, want := range map[float64]int{100: pane, 70: pane + 1, 30: pane + 2, 0: pane + 3} {
		v.Indicators = []indicator.Result{constant(s, indicator.Default(indicator.RSI), value)}
		if out := DrawView(v); !slices.Equal(rowsWith(out, isDots), []int{want}) {
			t.Errorf("an RSI of %v is in the lines %v, want %d:\n%s", value, rowsWith(out, isDots), want, out)
		}
	}
	above, below := func(r rune) bool { return r == '█' }, func(r rune) bool { return r == '0' }
	for _, sign := range []float64{1, -1} {
		v.Indicators = []indicator.Result{constant(s, indicator.Default(indicator.MACD), 4*sign, sign, 3*sign)}
		out := DrawView(v)
		_, lower, _ := strings.Cut(out, "MACD")
		_, lower, _ = strings.Cut(lower, "\n")
		columns, zero := rowsWith(lower, above), rowsWith(lower, below)
		if len(columns) == 0 || sign > 0 && columns[0] >= zero[0] || sign < 0 && columns[0] < zero[0] {
			t.Errorf("sign %v: columns in the lines %v and zero in %v:\n%s", sign, columns, zero, out)
		}
	}
}

// A line must not cross a part where its value is not known, nor lie at the edge when
// it is far outside.
func TestLinesHaveGaps(t *testing.T) {
	d := newDay(t)
	s := d.series("5m", "10:00", slices.Repeat([]string{"100 110 90 105 10"}, 20)...)
	v := View{Options: Options{Width: 60, Height: 23}, Series: s}
	columns := func() (columns []int) { // where dots are in the row of the line
		out := strings.Split(DrawView(v), "\n")
		for _, row := range rowsWith(strings.Join(out[2:], "\n"), isDots) {
			for i, r := range []rune(out[2+row]) {
				if isDots(r) {
					columns = append(columns, i)
				}
			}
		}
		return columns
	}
	line := constant(s, indicator.Default(indicator.SMA), 95)
	v.Indicators = []indicator.Result{line}
	whole := columns()
	for i := 8; i <= 11; i++ {
		line.Lines[0].Values[i] = math.NaN()
	}
	// Candles are two columns apart, so from candle 7 to 12 there are ten columns, and
	// half of them are beside the candles.
	if broken := columns(); len(whole)-len(broken) != 5 {
		t.Errorf("the line is in the columns %v, and with four values missing in %v", whole, broken)
	}
	v.Indicators = []indicator.Result{constant(s, indicator.Default(indicator.SMA), 1000)}
	if got := columns(); len(got) != 0 {
		t.Errorf("a line far above is in the columns %v", got)
	}
}

// Indicators and candles come from two places. When they do not belong together, no
// line is better than a wrong one.
func TestIndicatorsOfOtherCandlesAreNotDrawn(t *testing.T) {
	d := newDay(t)
	s := d.hills("5m", "09:15", 101, 150000, -2)
	part := func(to int) Series { return Series{Interval: s.Interval, Candles: s.Candles[:to]} }
	for _, count := range []int{99, 101} {
		v := View{Options: Options{Width: 80, Height: 40}, Series: part(100)}
		for _, kind := range indicator.Kinds() {
			v.Indicators = append(v.Indicators, study(part(count), indicator.Default(kind))...)
		}
		out := DrawView(v)
		for _, text := range []string{"SMA 20 --", "EMA 9 --", "BB 20,2 -- -- --", "RSI 14 --", "MACD 12,26,9 --", "signal --", "hist --"} {
			if !strings.Contains(out, text) {
				t.Errorf("%d values: no %q in\n%s", count, text, out)
			}
		}
		for i, line := range strings.Split(out, "\n") {
			if strings.ContainsFunc(line, isDots) && !strings.Contains(line, "--") {
				t.Errorf("%d values: line %d has a line in it: %s", count, i, line)
			}
		}
	}
}

// Most servers stamp a daily candle with midnight UTC of its date. In a zone behind
// UTC that moment is on the day before.
func TestDailyCandlesHaveTheirDate(t *testing.T) {
	d := newDay(t)
	s := d.series("5m", "10:00", "100 110 90 105 10")
	s.Interval = interval(t, "D")
	for _, test := range []struct{ zone, stamp string }{
		{"America/New_York", "2026-12-24T00:00:00Z"},
		{"America/New_York", "2026-12-24T05:00:00Z"}, // midnight there
		{"Asia/Kolkata", "2026-12-24T00:00:00Z"},
		{"Asia/Kolkata", "2026-12-23T18:30:00Z"}, // midnight there
		{"Asia/Kolkata", "2026-12-24T09:15:00Z"},
		{"Asia/Tokyo", "2026-12-23T15:00:00Z"}, // midnight there
	} {
		start, err := time.Parse(time.RFC3339, test.stamp)
		if err != nil {
			t.Fatal(err)
		}
		s.Candles[0].Start = start
		out := DrawView(View{Options: Options{Width: 60, Height: 12, Location: zone(t, test.zone)}, Series: s})
		if !strings.HasPrefix(out, "24 Dec 2026  ") || strings.Count(out, "24 Dec") != 2 {
			t.Errorf("%s in %s is not 24 Dec 2026:\n%s", test.stamp, test.zone, out)
		}
	}
}

func TestCompact(t *testing.T) {
	for volume, want := range map[string]string{
		"0": "0", "0.0034": "0.0034", "950": "950", "1000": "1k", "4200": "4.2k", "9960": "10k", "104600": "105k", "999960": "1000k", "12345678": "12.3M", "7000000000": "7B",
	} {
		if got := Compact(dec(volume)); got != want {
			t.Errorf("%s is written %s, want %s", volume, got, want)
		}
	}
}

func TestGridLines(t *testing.T) {
	styles := colors()
	g := newGrid(8, 3)
	g.put(0, 0, "ab", &styles.Rising)
	g.put(0, 2, "cd", &styles.Falling)
	g.put(0, 7, "e", &styles.Last)
	g.put(1, 0, "f", &styles.Last)
	g.put(1, 3, "g h", &styles.Last)
	if got, want := strings.Join(g.lines(), "\n"), g.String(); got != want {
		t.Errorf("lines gives\n%q\nand String\n%q", got, want)
	}
}

func TestDrawViewStrangeInput(t *testing.T) {
	zero := Series{Candles: make([]market.Candle, 3)}
	upsideDown := Series{Candles: []market.Candle{{Open: dec("5"), High: dec("1"), Low: dec("9"), Close: dec("5")}}}
	negative := Series{Candles: []market.Candle{{Open: dec("-5"), High: dec("-1"), Low: dec("-9"), Close: dec("-5"), Volume: decimal.NewNullDecimal(dec("-3"))}}}
	for _, s := range []Series{{}, zero, upsideDown, negative} {
		for _, size := range [][2]int{{60, 40}, {40, 10}, {20, 6}, {1, 1}} {
			v := View{Options: Options{Width: size[0], Height: size[1]}, Series: s, Volume: true, Zoom: 99, Cursor: time.Unix(1, 0)}
			for _, kind := range indicator.Kinds() {
				v.Indicators = append(v.Indicators, study(s, indicator.Default(kind), indicator.Spec{Kind: kind})...)
			}
			v.Indicators = append(v.Indicators, indicator.Result{Spec: indicator.Default(indicator.SMA)})
			for _, huge := range []float64{1e300, -1e300, 1e-300} {
				v.Indicators = append(v.Indicators, constant(s, indicator.Default(indicator.EMA), huge), constant(s, indicator.Default(indicator.MACD), huge, -huge, huge))
			}
			if out := DrawView(v); lipgloss.Height(out) != size[1] || lipgloss.Width(out) != size[0] {
				t.Errorf("not %v:\n%s", size, out)
			}
		}
	}
	for _, o := range []Options{{}, {Width: 10}, {Height: 10}, {Width: -1, Height: -1}} {
		if out := DrawView(View{Options: o, Series: zero}); out != "" {
			t.Errorf("DrawView with no room = %q, want nothing", out)
		}
	}
}

func TestStudies(t *testing.T) {
	d := newDay(t)
	s := d.hills("5m", "09:15", 300, 150000, -2)
	sma, rsi := indicator.Default(indicator.SMA), indicator.Default(indicator.RSI)
	var studies Studies
	check := func(what string, series Series, specs ...indicator.Spec) {
		t.Helper()
		closes := make([]float64, len(series.Candles))
		for i, c := range series.Candles {
			closes[i] = c.Close.InexactFloat64()
		}
		got := studies.Update(series, specs)
		if len(got) != len(specs) {
			t.Fatalf("%s: %d results for %d indicators", what, len(got), len(specs))
		}
		for i, spec := range specs {
			want := indicator.Compute(spec, closes)
			same := func(a, b float64) bool { return a == b || !indicator.Known(a) && !indicator.Known(b) }
			if got[i].Spec != spec || !slices.EqualFunc(got[i].Lines[0].Values, want.Lines[0].Values, same) {
				t.Errorf("%s: %s is not what its candles give", what, spec)
			}
		}
	}
	part := func(from, to int) Series {
		out := s
		out.Candles = slices.Clone(s.Candles[from:to])
		return out
	}
	check("nothing", Series{}, sma)
	check("the first load", part(0, 200), sma, rsi)
	check("no change", part(0, 200), sma, rsi)
	moved := part(0, 200)
	moved.Candles[199].Close = dec("1555")
	check("a new price", moved, sma, rsi)
	check("a new candle", part(0, 201), sma, rsi)
	check("the oldest candle is dropped", part(1, 202), sma, rsi)
	corrected := part(1, 202)
	corrected.Candles[50].Close = dec("1600.00")
	check("history corrects a candle", corrected, rsi, sma)
	check("one indicator more, and the same one twice", corrected, rsi, indicator.Default(indicator.EMA), sma, sma)
	check("one less", corrected, sma)
	check("another instrument", d.waves("5m", "09:15", 100, 11000, -2), sma)
	check("no candles", Series{}, sma)
	check("no indicators", s)
}

func BenchmarkDrawView(b *testing.B) {
	d := day{&testing.T{}, time.UTC}
	s := d.hills("5m", "09:15", 1000, 150000, -2)
	specs := []indicator.Spec{indicator.Default(indicator.SMA), indicator.Default(indicator.Bollinger), indicator.Default(indicator.RSI), indicator.Default(indicator.MACD)}
	v := View{Options: Options{Width: 200, Height: 60, Location: time.UTC, Styles: colors()}, Series: s, Volume: true, IndicatorStyles: viewColors(), Cursor: s.Candles[950].Start}
	var studies Studies
	for b.Loop() {
		// A new price in the last candle, as a snapshot brings it.
		v.Series.Candles = slices.Clone(s.Candles)
		v.Series.Candles[999].Close = v.Series.Candles[999].Close.Add(dec("0.05"))
		v.Indicators = studies.Update(v.Series, specs)
		if DrawView(v) == "" {
			b.Fatal("nothing drawn")
		}
	}
}

func BenchmarkStudies(b *testing.B) {
	d := day{&testing.T{}, time.UTC}
	s := d.hills("5m", "09:15", 1000, 150000, -2)
	specs := []indicator.Spec{indicator.Default(indicator.SMA), indicator.Default(indicator.Bollinger), indicator.Default(indicator.RSI), indicator.Default(indicator.MACD)}
	var studies Studies
	for b.Loop() {
		next := Series{Interval: s.Interval, Candles: slices.Clone(s.Candles)}
		next.Candles[999].Close = next.Candles[999].Close.Add(dec("0.05"))
		s = next
		studies.Update(s, specs)
	}
}
