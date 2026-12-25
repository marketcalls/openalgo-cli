package chart

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/shopspring/decimal"
)

// clockTolerance is how far a candle may be in the future before the server's
// time zone is taken to be wrong. The clocks of two computers always differ a
// little.
const clockTolerance = 2 * time.Minute

type builder struct {
	cfg Config
	// align is a time of day in cfg.Location at which some candle starts.
	align time.Duration
	// candles is in order of time. Only the last one takes live prices.
	candles []market.Candle
	// now is the time of the last reply or price.
	now    time.Time
	notice string

	// streaming is true while no live price has been missed.
	streaming bool
	// total is the newest running total of the day.
	total decimal.NullDecimal

	// These three are about the last candle.

	// ticked is true when it holds live prices.
	ticked bool
	// late is true when live prices did not cover its beginning.
	late bool
	// base is the day's total at its start, or not Valid when that is unknown.
	base decimal.NullDecimal
}

// NewBuilder returns a Builder with no candles.
func NewBuilder(cfg Config) Builder {
	if cfg.Location == nil {
		cfg.Location = time.UTC
	}
	cfg.Keep = max(cfg.Keep, 1)
	b := &builder{cfg: cfg}
	if !cfg.SessionOpen.IsZero() {
		b.align = b.timeOfDay(cfg.SessionOpen)
	}
	return b
}

func (b *builder) Merge(history []market.Candle, now time.Time) {
	b.now = now
	rows := clean(history)
	if len(rows) == 0 {
		return
	}
	newest := &rows[len(rows)-1]
	if ahead := newest.Start.Sub(now); ahead > clockTolerance {
		b.reset()
		b.notice = fmt.Sprintf("Live prices not added: history is %s ahead of this clock. Check the server's time zone.", minutes(ahead))
		b.candles = b.newestOf(rows)
		return
	}
	if b.notice != "" {
		b.reset() // the candles so far have wrong times
	}
	b.align = b.timeOfDay(newest.Start)

	// The server decides for the whole period it reports: a candle of ours that it
	// does not have there had no trades, or started at a different time.
	var before, after []market.Candle
	for _, c := range b.candles {
		switch {
		case c.Start.Before(rows[0].Start):
			before = append(before, c)
		case !c.Start.Before(b.end(*newest)) && c.Start.Sub(now) <= clockTolerance:
			after = append(after, c)
		}
	}
	keepsLast := len(after) > 0 && after[len(after)-1].Start.Equal(b.last().Start)
	if b.ticked && now.Before(b.end(*b.last())) && overlap(*b.last(), *newest, b.cfg.Interval.Length) {
		b.join(newest)
		keepsLast = true
	}
	if !keepsLast {
		b.ticked, b.late, b.base = false, true, decimal.NullDecimal{}
	}
	b.candles = b.newestOf(slices.Concat(before, rows, after))
}

// join adds what live prices showed of the current candle to the server's
// version of it. Both saw real prices, so the range is that of both together.
// The close stays the live one, since the reply is older.
func (b *builder) join(row *market.Candle) {
	live := b.last()
	b.late = b.late || !live.Start.Equal(row.Start)
	if !b.late {
		row.Open = live.Open
	}
	row.High = decimal.Max(row.High, live.High)
	row.Low = decimal.Min(row.Low, live.Low)
	row.Close = live.Close
	if !row.Volume.Valid || live.Volume.Valid && live.Volume.Decimal.GreaterThan(row.Volume.Decimal) {
		row.Volume = live.Volume
	}
	if b.late || !b.base.Valid {
		b.base = difference(b.total, row.Volume)
	}
}

func (b *builder) Tick(tick Tick) {
	if b.notice != "" || !b.cfg.Interval.Intraday() || !tick.Price.IsPositive() || tick.At.IsZero() {
		return
	}
	start := b.startOf(tick.At)
	switch {
	case len(b.candles) == 0 || start.After(b.last().Start):
		b.open(start, tick)
	case start.Before(b.last().Start):
		return
	default:
		c := b.last()
		c.High = decimal.Max(c.High, tick.Price)
		c.Low = decimal.Min(c.Low, tick.Price)
		c.Close = tick.Price
	}
	b.addVolume(tick.DayVolume)
	b.ticked, b.streaming, b.now = true, true, tick.At
}

// open starts a candle with its first live price.
func (b *builder) open(start time.Time, tick Tick) {
	p := tick.Price
	b.late = !b.streaming
	if b.late {
		// Trades since the last total may belong to an earlier candle.
		b.total = decimal.NullDecimal{}
	}
	b.base = b.total
	b.candles = b.newestOf(append(b.candles, market.Candle{Start: start, Open: p, High: p, Low: p, Close: p}))
}

// addVolume brings the volume of the last candle up to a running total of the
// day. It stays unknown when the total at the start of the candle is unknown and
// history did not give a volume either.
func (b *builder) addVolume(total decimal.NullDecimal) {
	if !total.Valid {
		return
	}
	if b.total.Valid && total.Decimal.LessThan(b.total.Decimal) {
		if total.Decimal.Mul(decimal.NewFromInt(2)).GreaterThanOrEqual(b.total.Decimal) {
			return // an older frame
		}
		b.base = decimal.NullDecimal{} // a new day
	}
	b.total = total
	c := b.last()
	if !b.base.Valid {
		b.base = difference(total, c.Volume)
	}
	if v := difference(total, b.base); v.Valid && (!c.Volume.Valid || v.Decimal.GreaterThan(c.Volume.Decimal)) {
		c.Volume = v
	}
}

func (b *builder) Gap() { b.streaming = false }

func (b *builder) Series() Series {
	return Series{
		Interval: b.cfg.Interval,
		Candles:  slices.Clone(b.candles),
		Live:     len(b.candles) > 0 && b.notice == "" && b.now.Before(b.end(*b.last())),
		Notice:   b.notice,
	}
}

// reset forgets everything that came from the server or the feed.
func (b *builder) reset() { *b = builder{cfg: b.cfg, align: b.align, now: b.now} }

func (b *builder) last() *market.Candle { return &b.candles[len(b.candles)-1] }

func (b *builder) end(c market.Candle) time.Time { return c.Start.Add(b.cfg.Interval.Length) }

func (b *builder) newestOf(candles []market.Candle) []market.Candle {
	return candles[max(0, len(candles)-b.cfg.Keep):]
}

func (b *builder) timeOfDay(t time.Time) time.Duration {
	hour, minute, second := t.In(b.cfg.Location).Clock()
	return time.Duration(hour)*time.Hour + time.Duration(minute)*time.Minute + time.Duration(second)*time.Second
}

// startOf returns the start of the candle a moment belongs to. It counts from
// the same time of day on the same date, so candles stay in step with the session
// when the clocks change.
func (b *builder) startOf(at time.Time) time.Time {
	year, month, day := at.In(b.cfg.Location).Date()
	from := time.Date(year, month, day, 0, 0, int(b.align/time.Second), 0, b.cfg.Location)
	length := b.cfg.Interval.Length
	since := at.Sub(from)
	into := since % length
	if into < 0 {
		into += length
	}
	return from.Add(since - into)
}

// clean sorts a history reply and leaves out the rows that cannot be candles. Of
// two rows with the same time the later one counts.
func clean(history []market.Candle) []market.Candle {
	var rows []market.Candle
	for _, c := range history {
		if !whole(c) {
			continue
		}
		if c.Volume.Valid && c.Volume.Decimal.IsNegative() {
			c.Volume = decimal.NullDecimal{}
		}
		rows = append(rows, c)
	}
	slices.Reverse(rows)
	slices.SortStableFunc(rows, func(a, b market.Candle) int { return a.Start.Compare(b.Start) })
	return slices.CompactFunc(rows, func(a, b market.Candle) bool { return a.Start.Equal(b.Start) })
}

// whole reports whether a candle has a time and four prices that fit together.
func whole(c market.Candle) bool {
	return c.Start.Unix() > 0 && c.Low.IsPositive() &&
		c.Low.LessThanOrEqual(decimal.Min(c.Open, c.Close)) &&
		c.High.GreaterThanOrEqual(decimal.Max(c.Open, c.Close))
}

func overlap(a, b market.Candle, length time.Duration) bool {
	return a.Start.Before(b.Start.Add(length)) && b.Start.Before(a.Start.Add(length))
}

// difference is a - b, or not Valid when either is unknown.
func difference(a, b decimal.NullDecimal) decimal.NullDecimal {
	if !a.Valid || !b.Valid {
		return decimal.NullDecimal{}
	}
	return decimal.NewNullDecimal(a.Decimal.Sub(b.Decimal))
}

// minutes writes a duration as 5h30m.
func minutes(d time.Duration) string {
	return strings.TrimSuffix(d.Round(time.Minute).String(), "0s")
}
