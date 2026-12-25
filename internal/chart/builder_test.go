package chart

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/shopspring/decimal"
)

func dec(text string) decimal.Decimal { return decimal.RequireFromString(text) }

func zone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func interval(t *testing.T, code string) market.Interval {
	t.Helper()
	i, ok := market.ParseInterval(code)
	if !ok {
		t.Fatalf("unknown interval %q", code)
	}
	return i
}

// day is the trading day of these tests. Its session opens at 09:15.
type day struct {
	t   *testing.T
	loc *time.Location
}

func newDay(t *testing.T) day { return day{t, zone(t, "Asia/Kolkata")} }

func (d day) at(clock string) time.Time {
	d.t.Helper()
	layout := "2006-01-02 15:04:05"
	if len(clock) <= len("15:04:05") {
		clock = "2026-12-24 " + clock
	}
	if strings.Count(clock, ":") == 1 {
		clock += ":00"
	}
	at, err := time.ParseInLocation(layout, clock, d.loc)
	if err != nil {
		d.t.Fatal(err)
	}
	return at
}

func (d day) builder(code string) *builder {
	return NewBuilder(Config{Interval: interval(d.t, code), SessionOpen: d.at("09:15"), Location: d.loc, Keep: 100}).(*builder)
}

// fields splits a row or a tick, whose first part is a time or a date and a time.
func fields(text string) []string {
	f := strings.Fields(text)
	if strings.Contains(f[0], "-") {
		f = append([]string{f[0] + " " + f[1]}, f[2:]...)
	}
	return f
}

// row reads "10:05 100 105 99 103 500": start, open, high, low, close, volume.
// The volume may be left out, or be "?" for unknown.
func (d day) row(text string) market.Candle {
	d.t.Helper()
	f := fields(text)
	c := market.Candle{Start: d.at(f[0]), Open: dec(f[1]), High: dec(f[2]), Low: dec(f[3]), Close: dec(f[4])}
	if len(f) > 5 && f[5] != "?" {
		c.Volume = decimal.NewNullDecimal(dec(f[5]))
	}
	return c
}

func (d day) rows(texts ...string) []market.Candle {
	var out []market.Candle
	for _, text := range texts {
		out = append(out, d.row(text))
	}
	return out
}

// tick sends "10:05:30 101.5 1200": time, price, and the day's total volume when
// the feed sends one.
func (d day) tick(b Builder, text string) {
	d.t.Helper()
	f := fields(text)
	tick := Tick{At: d.at(f[0]), Price: dec(f[1])}
	if len(f) > 2 {
		tick.DayVolume = decimal.NewNullDecimal(dec(f[2]))
	}
	b.Tick(tick)
}

// check compares the candles with the way row writes them.
func (d day) check(b Builder, want ...string) {
	d.t.Helper()
	var got []string
	for _, c := range b.Series().Candles {
		got = append(got, d.text(c))
	}
	for i := range want {
		want[i] = d.text(d.row(want[i]))
	}
	if !slices.Equal(got, want) {
		d.t.Errorf("candles:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func (d day) text(c market.Candle) string {
	volume := "?"
	if c.Volume.Valid {
		volume = c.Volume.Decimal.String()
	}
	return fmt.Sprintf("%s %s %s %s %s %s", c.Start.In(d.loc).Format("2006-01-02 15:04:05"), c.Open, c.High, c.Low, c.Close, volume)
}

func TestHistoryIsSortedAndCleaned(t *testing.T) {
	d := newDay(t)
	b := d.builder("5m")
	zero := d.row("10:20 1 1 1 1")
	zero.Start = time.Unix(0, 0)
	b.Merge(append(d.rows(
		"10:10 103 104 102 103 30",
		"10:00 100 105 99 104 10",
		"10:05 1 1 1 1 1",
		"10:05 104 106 103 103 20", // the same time again: the later row counts
		"10:15 0 104 102 103 30",   // no open
		"10:20 100 104 -1 103 30",  // a negative low
		"10:25 100 99 101 100 30",  // the high is below the low
		"10:30 100 102 99 103 30",  // the close is above the high
		"10:35 100 102 101 101 30", // the open is below the low
		"10:12 103 104 102 103 -5", // a volume that cannot be
	), zero, market.Candle{}), d.at("15:00"))
	d.check(b,
		"10:00 100 105 99 104 10",
		"10:05 104 106 103 103 20",
		"10:10 103 104 102 103 30",
		"10:12 103 104 102 103 ?")
}

func TestLivePricesBuildCandles(t *testing.T) {
	d := newDay(t)
	b := d.builder("5m")
	if s := b.Series(); len(s.Candles) != 0 || s.Live || s.Notice != "" || s.Interval.Code != "5m" {
		t.Errorf("a new builder gives %+v", s)
	}
	b.Tick(Tick{Price: dec("999")}) // no time at all
	for _, tick := range []string{
		"10:04:59 100", "10:05:00 101", "10:06:00 99", "10:07:00 103", "10:09:59 102",
		"10:03:00 500",              // belongs to an earlier candle
		"10:09:59 0", "10:09:59 -5", // not prices
		"10:20:01 104", // two candles without a trade leave no gap
	} {
		d.tick(b, tick)
	}
	d.check(b, "10:00 100 100 100 100", "10:05 101 103 99 102", "10:20 104 104 104 104")
	if !b.Series().Live {
		t.Error("the last candle is still changing")
	}
}

// A candle must start where the server's candles start, or a refresh would put
// the same trades on the chart twice.
func TestAlignment(t *testing.T) {
	d := newDay(t)
	tests := []struct {
		name, code string
		open       string // when the session opened, or ""
		history    []string
		tick, want string
	}{
		{"session open", "1h", "09:15", nil, "11:14:59", "10:15"},
		{"session open, first moment", "1h", "09:15", nil, "09:15:00", "09:15"},
		{"session open, before it", "1h", "09:15", nil, "09:14:59", "08:15"},
		{"no session open: midnight", "1h", "", nil, "11:14:59", "11:00"},
		{"seconds", "15s", "09:15", nil, "11:14:59", "11:14:45"},
		{"last history bar", "1h", "09:15", []string{"2026-12-23 13:00 1 1 1 1", "2026-12-23 14:00 1 1 1 1"}, "11:14:59", "11:00"},
		{"last history bar, sub-hour offset", "30m", "", []string{"2026-12-23 15:15 1 1 1 1"}, "09:50:00", "09:45"},
		{"across midnight", "4h", "", []string{"2026-12-23 22:00 1 1 1 1"}, "01:00:00", "2026-12-23 22:00"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Config{Interval: interval(t, tt.code), Location: d.loc, Keep: 100}
			if tt.open != "" {
				cfg.SessionOpen = d.at(tt.open)
			}
			b := NewBuilder(cfg)
			b.Merge(d.rows(tt.history...), d.at("00:30"))
			d.tick(b, tt.tick+" 2")
			candles := b.Series().Candles
			if got := candles[len(candles)-1].Start; !got.Equal(d.at(tt.want)) {
				t.Errorf("the candle starts at %s, want %s", got, tt.want)
			}
		})
	}
}

// When the clocks change, a session still opens at the same time of day. Counting
// hours from the last bar before the change would move every later candle.
func TestAlignmentAcrossDaylightSaving(t *testing.T) {
	loc := zone(t, "America/New_York")
	friday := time.Date(2026, 3, 6, 13, 30, 0, 0, loc) // the clocks change on the 8th
	b := NewBuilder(Config{Interval: interval(t, "4h"), Location: loc, Keep: 10})
	one := dec("1")
	b.Merge([]market.Candle{{Start: friday, Open: one, High: one, Low: one, Close: one}}, friday.Add(24*time.Hour))
	b.Tick(Tick{At: time.Date(2026, 3, 9, 10, 0, 0, 0, loc), Price: one})
	candles := b.Series().Candles
	if want := time.Date(2026, 3, 9, 9, 30, 0, 0, loc); len(candles) != 2 || !candles[1].Start.Equal(want) {
		t.Errorf("candles %v, want the second to start at %s", candles, want)
	}
}

func TestRefreshOfTheCurrentCandle(t *testing.T) {
	d := newDay(t)
	tests := []struct {
		name  string
		first []string // the first history reply
		ticks []string
		again []string // the refresh, at 10:06:30
		after string   // one more tick, if any
		want  []string
	}{
		{
			name:  "history saw a wider range",
			first: []string{"10:00 100 101 99 100 50"},
			ticks: []string{"10:04:00 100 1000", "10:05:01 101 1010", "10:06:00 102 1020"},
			again: []string{"10:00 100 104 98 101 60", "10:05 100.5 105 97 99 15"},
			want:  []string{"10:00 100 104 98 101 60", "10:05 101 105 97 102 20"},
		},
		{
			name:  "ticks saw a wider range",
			first: []string{"10:00 100 101 99 100 50"},
			ticks: []string{"10:04:00 100 1000", "10:05:01 101 1010", "10:05:30 109 1015", "10:05:40 91 1017", "10:06:00 102 1020"},
			again: []string{"10:05 101 105 97 99 25"},
			after: "10:06:31 103 1022", // the volume must not shrink, nor count twice
			want:  []string{"10:00 100 101 99 100 50", "10:05 101 109 91 103 25"},
		},
		{
			name:  "opened late, so the open is the server's",
			ticks: []string{"10:05:50 101 1010", "10:06:00 102 1020"},
			again: []string{"10:05 98 105 97 99 200"},
			after: "10:06:31 103 1022",
			want:  []string{"10:05 98 105 97 103 202"},
		},
		{
			name:  "history without volume",
			first: []string{"10:00 100 101 99 100"},
			ticks: []string{"10:04:00 100 1000", "10:05:01 101 1010"},
			again: []string{"10:05 101 105 97 99 ?"},
			want:  []string{"10:00 100 101 99 100 ?", "10:05 101 105 97 101 10"},
		},
		{
			name:  "a feed without volume",
			first: []string{"10:00 100 101 99 100 50"},
			ticks: []string{"10:04:00 100", "10:05:01 101"},
			again: []string{"10:05 101 105 97 99 15"},
			after: "10:06:31 103",
			want:  []string{"10:00 100 101 99 100 50", "10:05 101 105 97 103 15"},
		},
		{
			name:  "history does not have it yet",
			first: []string{"10:00 100 101 99 100 50"},
			ticks: []string{"10:04:00 100 1000", "10:05:01 101 1010"},
			again: []string{"10:00 100 104 98 101 60"},
			after: "10:06:31 103 1012",
			want:  []string{"10:00 100 104 98 101 60", "10:05 101 103 101 103 12"},
		},
		{
			name:  "no price came since the first load",
			first: []string{"10:05 100 101 99 100 50"},
			again: []string{"10:05 100 103 99 102 70"},
			want:  []string{"10:05 100 103 99 102 70"},
		},
		{
			name:  "the server aligns its candles differently",
			ticks: []string{"10:04:00 100 1000", "10:05:50 101 1010", "10:06:00 102 1020"},
			again: []string{"10:02 98 99 97 99 200"},
			after: "10:06:31 103 1022",
			want:  []string{"10:00 100 100 100 100 ?", "10:02 98 103 97 103 202"},
		},
		{
			name:  "trades between the first load and the first price",
			first: []string{"10:05 100 101 99 100 50"},
			ticks: []string{"10:05:50 101 1010", "10:06:00 102 1020"},
			again: []string{"10:05 100 105 97 99 90"},
			after: "10:06:31 103 1022",
			want:  []string{"10:05 100 105 97 103 92"},
		},
		{
			name:  "an empty reply changes nothing",
			ticks: []string{"10:05:50 101 1010"},
			want:  []string{"10:05 101 101 101 101 ?"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := day{t, d.loc}
			b := d.builder("5m")
			b.Merge(d.rows(tt.first...), d.at("10:05:00"))
			for _, tick := range tt.ticks {
				d.tick(b, tick)
			}
			b.Merge(d.rows(tt.again...), d.at("10:06:30"))
			if tt.after != "" {
				d.tick(b, tt.after)
			}
			d.check(b, tt.want...)
			if !b.Series().Live {
				t.Error("the last candle is still changing")
			}
		})
	}
}

func TestRefreshOfCompletedCandles(t *testing.T) {
	d := newDay(t)
	b := d.builder("5m")
	b.Merge(d.rows("09:55 90 91 89 90 5"), d.at("10:00:00"))
	for _, tick := range []string{"10:00:01 100 1000", "10:05:01 110 1010", "10:10:01 120 1020", "10:15:01 130 1030"} {
		d.tick(b, tick)
	}
	// The server knows nothing of a trade at 10:05, and is one candle behind.
	b.Merge(d.rows("10:00 99 101 98 100 7", "10:10 119 121 118 120 8"), d.at("10:20:01"))
	d.check(b, "09:55 90 91 89 90 5", "10:00 99 101 98 100 7", "10:10 119 121 118 120 8", "10:15 130 130 130 130 10")
	if b.Series().Live {
		t.Error("every candle has ended")
	}
	// The one that was missing is replaced when it comes, although live prices
	// had a higher high.
	b.Merge(d.rows("10:15 129 129.5 128 129 9"), d.at("10:21:00"))
	d.check(b, "09:55 90 91 89 90 5", "10:00 99 101 98 100 7", "10:10 119 121 118 120 8", "10:15 129 129.5 128 129 9")
	// The next candle counts its volume from the last total, not from history.
	d.tick(b, "10:21:30 131 1042")
	d.check(b, "09:55 90 91 89 90 5", "10:00 99 101 98 100 7", "10:10 119 121 118 120 8", "10:15 129 129.5 128 129 9", "10:20 131 131 131 131 12")
}

func TestVolume(t *testing.T) {
	d := newDay(t)
	tests := []struct {
		name    string
		history []string
		ticks   []string // "gap" is an interruption
		want    []string
	}{
		{
			"nothing is known about what traded before the first price",
			nil,
			[]string{"10:01:00 1 1000", "10:02:00 1 1040"},
			[]string{"10:00 1 1 1 1 ?"},
		},
		{
			"the difference, not a sum",
			nil,
			[]string{"10:04:00 1 1000", "10:05:00 1 1005", "10:06:00 1 1005", "10:07:00 1 1030", "10:10:00 1 1031"},
			[]string{"10:00 1 1 1 1 ?", "10:05 1 1 1 1 30", "10:10 1 1 1 1 1"},
		},
		{
			"continues the volume of a history candle",
			[]string{"10:00 1 1 1 1 500"},
			[]string{"10:01:00 1 9000", "10:02:00 1 9010"},
			[]string{"10:00 1 1 1 1 510"},
		},
		{
			"some frames carry no total",
			nil,
			[]string{"10:04:00 1 1000", "10:05:00 1", "10:06:00 1 1010", "10:07:00 1", "10:10:00 1"},
			[]string{"10:00 1 1 1 1 ?", "10:05 1 1 1 1 10", "10:10 1 1 1 1 ?"},
		},
		{
			"an older frame does not count its trades again",
			nil,
			[]string{"10:04:00 1 1000", "10:05:00 1 1050", "10:05:01 1 1040", "10:05:02 1 1050", "10:05:03 1 1040", "10:05:04 1 1060"},
			[]string{"10:00 1 1 1 1 ?", "10:05 1 1 1 1 60"},
		},
		{
			"a new day",
			nil,
			[]string{"10:04:00 1 1000", "10:05:00 1 1050", "10:10:00 1 20", "10:11:00 1 25", "10:15:00 1 30"},
			[]string{"10:00 1 1 1 1 ?", "10:05 1 1 1 1 50", "10:10 1 1 1 1 ?", "10:15 1 1 1 1 5"},
		},
		{
			"a new day within a candle",
			nil,
			[]string{"10:04:00 1 1000", "10:05:00 1 1050", "10:06:00 1 3", "10:07:00 1 10"},
			[]string{"10:00 1 1 1 1 ?", "10:05 1 1 1 1 57"},
		},
		{
			"trades during a gap may belong to an earlier candle",
			nil,
			[]string{"10:04:00 1 1000", "gap", "10:15:00 1 9000", "10:16:00 1 9010", "10:20:00 1 9015"},
			[]string{"10:00 1 1 1 1 ?", "10:15 1 1 1 1 ?", "10:20 1 1 1 1 5"},
		},
		{
			"a gap within one candle",
			nil,
			[]string{"10:04:00 1 1000", "10:05:00 1 1005", "gap", "10:08:00 1 1050", "10:10:00 1 1051"},
			[]string{"10:00 1 1 1 1 ?", "10:05 1 1 1 1 50", "10:10 1 1 1 1 1"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := day{t, d.loc}
			b := d.builder("5m")
			b.Merge(d.rows(tt.history...), d.at("10:00:30"))
			for _, tick := range tt.ticks {
				if tick == "gap" {
					b.Gap()
				} else {
					d.tick(b, tick)
				}
			}
			d.check(b, tt.want...)
		})
	}
}

// After an interruption the first price of a candle is not its open.
func TestGapTakesTheOpenFromHistory(t *testing.T) {
	d := newDay(t)
	for _, gap := range []bool{false, true} {
		b := d.builder("5m")
		d.tick(b, "10:04:00 100")
		if gap {
			b.Gap()
		}
		d.tick(b, "10:06:00 103")
		b.Merge(d.rows("10:00 99 101 98 100 7", "10:05 101 104 101 102 8"), d.at("10:06:01"))
		want := "10:05 103 104 101 103 8"
		if gap {
			want = "10:05 101 104 101 103 8"
		}
		d.check(b, "10:00 99 101 98 100 7", want)
	}
}

func TestHistoryInTheWrongTimeZone(t *testing.T) {
	d := newDay(t)
	// It is 10:07. The server adds five and a half hours to every candle.
	shifted := d.rows("15:25 1 1 1 1 5", "15:30 1 2 1 2 5", "15:35 2 3 2 3 5")
	b := d.builder("5m")
	d.tick(b, "10:06:59 50 1000")
	b.Merge(shifted, d.at("10:07"))
	d.tick(b, "10:07:01 51 1001")
	s := b.Series()
	if !strings.Contains(s.Notice, "5h28m") || !strings.Contains(s.Notice, "time zone") || s.Live {
		t.Errorf("notice %q, live %v", s.Notice, s.Live)
	}
	d.check(b, "15:25 1 1 1 1 5", "15:30 1 2 1 2 5", "15:35 2 3 2 3 5") // no live price

	b.Merge(nil, d.at("10:07:05")) // an empty reply does not prove that it is right now
	if b.Series().Notice == "" {
		t.Error("the notice must stay until a reply is right")
	}

	b.Merge(d.rows("10:00 1 2 1 2 5", "10:05 2 3 2 3 5"), d.at("10:07:10"))
	d.tick(b, "10:07:11 4 1010")
	d.tick(b, "10:07:12 3 1012")
	if notice := b.Series().Notice; notice != "" {
		t.Errorf("the notice is still there: %q", notice)
	}
	d.check(b, "10:00 1 2 1 2 5", "10:05 2 4 2 3 7") // nothing of the shifted candles is left
}

// The clocks of two computers are never quite equal.
func TestSmallClockDifferenceIsNotAWrongTimeZone(t *testing.T) {
	d := newDay(t)
	b := d.builder("1m")
	b.Merge(d.rows("10:07 1 1 1 1 5"), d.at("10:05:30"))
	d.tick(b, "10:07:20 2")
	d.check(b, "10:07 1 2 1 2 5")
	if notice := b.Series().Notice; notice != "" {
		t.Errorf("notice %q", notice)
	}
}

// One price with a wrong time must not stop the chart for good.
func TestCandleInTheFutureIsRemoved(t *testing.T) {
	d := newDay(t)
	b := d.builder("5m")
	d.tick(b, "10:06:00 100")
	d.tick(b, "2031-01-01 10:00 777")
	b.Merge(d.rows("10:05 100 101 99 100 5"), d.at("10:07:00"))
	d.tick(b, "10:07:30 102")
	d.check(b, "10:05 100 102 99 102 5")
}

func TestKeep(t *testing.T) {
	d := newDay(t)
	b := NewBuilder(Config{Interval: interval(t, "5m"), Location: d.loc, Keep: 2})
	b.Merge(d.rows("10:00 1 1 1 1", "10:05 2 2 2 2", "10:10 3 3 3 3"), d.at("10:12"))
	d.check(b, "10:05 2 2 2 2", "10:10 3 3 3 3")
	d.tick(b, "10:15:00 4")
	d.check(b, "10:10 3 3 3 3", "10:15 4 4 4 4")
}

// The screen draws a Series while the engine goes on changing the candles.
func TestSeriesNeverChanges(t *testing.T) {
	d := newDay(t)
	b := d.builder("5m")
	history := d.rows("10:00 1 1 1 1 5", "10:05 2 2 2 2 5")
	b.Merge(history, d.at("10:06"))
	before := b.Series()
	d.tick(b, "10:06:00 9 100")
	b.Merge(d.rows("10:00 7 7 7 7 7"), d.at("10:06:30"))
	if got := d.text(before.Candles[1]); got != d.text(d.row("10:05 2 2 2 2 5")) {
		t.Errorf("the candle became %s", got)
	}
	if got := d.text(history[1]); got != d.text(d.row("10:05 2 2 2 2 5")) {
		t.Errorf("the caller's history became %s", got)
	}
}

// Daily candles can be shown, but a live price cannot be placed in one.
func TestDailyCandlesTakeNoLivePrice(t *testing.T) {
	d := newDay(t)
	b := NewBuilder(Config{Interval: interval(t, "D"), Location: d.loc, Keep: 10})
	b.Merge(d.rows("2026-12-23 05:30 1 1 1 1"), d.at("10:00"))
	d.tick(b, "10:00:00 2")
	d.check(b, "2026-12-23 05:30 1 1 1 1")
	if b.Series().Live {
		t.Error("a daily chart is not live")
	}
}

// Whatever arrives in whatever order, the candles stay in order, whole, and
// aligned.
func TestRandomPricesAndReplies(t *testing.T) {
	d := newDay(t)
	for seed := range uint64(200) {
		r := rand.New(rand.NewPCG(seed, 1))
		b := NewBuilder(Config{Interval: interval(t, "1m"), SessionOpen: d.at("09:15"), Location: d.loc, Keep: 20})
		now := d.at("10:00:00")
		price := func() decimal.Decimal { return decimal.New(int64(9000+r.IntN(2000)), -2) }
		for range 300 {
			now = now.Add(time.Duration(r.IntN(20000)) * time.Millisecond)
			switch r.IntN(12) {
			case 0:
				b.Gap()
			case 1, 2:
				var rows []market.Candle
				for back := range r.IntN(25) {
					o, c := price(), price()
					rows = append(rows, market.Candle{
						Start: now.Truncate(time.Minute).Add(-time.Duration(back) * time.Minute),
						Open:  o, Close: c, High: decimal.Max(o, c, price()), Low: decimal.Min(o, c, price()),
						Volume: decimal.NullDecimal{Decimal: decimal.NewFromInt(int64(r.IntN(100))), Valid: r.IntN(5) > 0},
					})
				}
				r.Shuffle(len(rows), func(i, j int) { rows[i], rows[j] = rows[j], rows[i] })
				b.Merge(rows, now.Add(time.Duration(r.IntN(3000)-1500)*time.Millisecond))
			default:
				total := decimal.NullDecimal{Decimal: decimal.NewFromInt(int64(r.IntN(100000))), Valid: r.IntN(3) > 0}
				b.Tick(Tick{At: now.Add(-time.Duration(r.IntN(70)) * time.Second), Price: price(), DayVolume: total})
			}
			s := b.Series()
			if len(s.Candles) > 20 || s.Notice != "" {
				t.Fatalf("seed %d: %d candles, notice %q", seed, len(s.Candles), s.Notice)
			}
			for i, c := range s.Candles {
				if !whole(c) || c.Volume.Valid && c.Volume.Decimal.IsNegative() || c.Start.Second() != 0 ||
					i > 0 && !s.Candles[i-1].Start.Before(c.Start) {
					t.Fatalf("seed %d: candle %d is wrong: %s", seed, i, d.text(c))
				}
			}
		}
	}
}
