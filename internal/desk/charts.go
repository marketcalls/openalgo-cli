package desk

import (
	"context"
	"maps"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/chart"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

const (
	// afterClose is when a finished candle is read again: the server has it then.
	afterClose = 1500 * time.Millisecond
	// calendarEvery is for candles of a day and longer, which are read whole.
	calendarEvery = 5 * time.Minute
	// maxDays is the longest history of an intraday chart.
	maxDays = 100
	// correctDays is how far back an intraday chart is read again: over a weekend and
	// a holiday.
	correctDays = 5
)

// graph is one chart.
type graph struct {
	Chart
	key      ChartKey
	interval market.Interval
	// builder is nil for candles of a day and longer: a live price cannot be placed in
	// one safely.
	builder  chart.Builder
	moved    bool // Series does not hold the newest prices yet
	next     time.Time
	failures int // in a row
	wantedAt time.Time
}

// keepCharts starts the charts that came on screen and drops those that left it.
func (c *core) keepCharts() {
	for _, key := range c.needs.Charts {
		g := c.graphs[key]
		if g == nil {
			g = c.newGraph(key)
			c.graphs[key] = g
		}
		g.wantedAt = c.now
	}
	maps.DeleteFunc(c.graphs, func(_ ChartKey, g *graph) bool {
		gone := c.now.Sub(g.wantedAt) >= linger
		if gone && g == c.loading {
			c.drop(c.jobs.history) // the others do not wait for it
		}
		return gone
	})
}

func (c *core) newGraph(key ChartKey) *graph {
	interval, known := market.ParseInterval(key.Interval)
	g := &graph{key: key, interval: interval, next: c.now}
	g.Series.Interval = interval
	switch {
	case !known:
		g.Problem = "this program does not know the interval " + key.Interval
	case interval.Intraday():
		cfg := chart.Config{Interval: interval, Location: market.Lookup(key.Exchange).Location, Keep: KeepCandles}
		for _, session := range c.library.sessions {
			if session.Exchange == key.Exchange && !session.Open.After(c.now) {
				cfg.SessionOpen = latest(cfg.SessionOpen, session.Open)
			}
		}
		g.builder = chart.NewBuilder(cfg)
	}
	return g
}

// readHistory reads one chart at a time: one on screen before one that has left it, and
// one without candles before the correction of another.
func (c *core) readHistory() {
	j := c.jobs.history
	if !c.due(j) {
		return
	}
	var chosen *graph
	for _, g := range c.graphs {
		if g.interval.Code == "" || c.now.Before(g.next) {
			continue
		}
		if chosen == nil || earlier(g, chosen) {
			chosen = g
		}
	}
	if chosen == nil {
		return
	}
	g := chosen
	c.loading = g
	today := market.DateOf(c.now, market.Lookup(g.key.Exchange).Location)
	request := trade.HistoryRequest{Ref: g.key.Ref, Interval: g.interval, From: today.AddDays(-g.days()), To: lastDay(g.key.Exchange, c.now)}
	g.next = c.now.Add(HistoryEvery)
	j.read = &g.Read
	j.lane = LaneSlow
	if g.At.IsZero() && g.failures == 0 && g.wantedAt.Equal(c.now) {
		j.lane = LaneChart // the trader looks at an empty chart
	}
	var candles []market.Candle
	c.ask(j, func(ctx context.Context) (err error) {
		candles, err = c.cfg.Gateway.History(ctx, request)
		return err
	}, func(_ time.Time, err error) bool {
		if err != nil {
			g.next = c.now.Add(min(retryAfter<<min(g.failures, 8), calendarEvery))
			g.failures++
			return false
		}
		g.failures = 0
		c.gotHistory(g, candles)
		return true
	})
}

// lastDay returns the day up to which candles are asked for. Some brokers have those of
// today only for a range that ends today, so it is the day where the exchange is. A
// market that never closes, or whose zone is not known, may already be in the next day
// for the server, whose zone is not known either.
func lastDay(exchange string, now time.Time) market.Date {
	facts := market.Lookup(exchange)
	today := market.DateOf(now, facts.Location)
	if facts.ZoneKnown && !facts.AlwaysOpen {
		return today
	}
	return today.AddDays(1)
}

// earlier reports whether a chart is read before another one that is also due. One on
// screen goes before those the trader has left.
func earlier(g, other *graph) bool {
	if !g.wantedAt.Equal(other.wantedAt) {
		return g.wantedAt.After(other.wantedAt)
	}
	if g.At.IsZero() != other.At.IsZero() {
		return g.At.IsZero()
	}
	if !g.next.Equal(other.next) {
		return g.next.Before(other.next)
	}
	return compareCharts(g.key, other.key) < 0
}

// days returns how many calendar days to read. The first time that is enough for
// all candles, with weekends and a few holidays.
func (g *graph) days() int {
	switch {
	case g.interval.Code == "D":
		return KeepCandles * 3 / 2
	case !g.interval.Intraday():
		return 10 * 365
	}
	const tradingDay = 6 * time.Hour
	days := int(KeepCandles*g.interval.Length/tradingDay) + 1
	days = min(days*7/5+4, maxDays)
	if !g.At.IsZero() {
		return min(days, correctDays)
	}
	return days
}

func (c *core) gotHistory(g *graph, candles []market.Candle) {
	g.next = c.now.Add(HistoryEvery)
	if !g.interval.Intraday() {
		g.next = c.now.Add(calendarEvery)
		if len(candles) > 0 {
			// The builder only sorts and cleans here: it is never given a live price.
			b := chart.NewBuilder(chart.Config{Interval: g.interval, Location: market.Lookup(g.key.Exchange).Location, Keep: KeepCandles})
			b.Merge(candles, c.now)
			g.Series = b.Series()
		}
		return
	}
	g.builder.Merge(candles, c.now)
	g.Series, g.moved = g.builder.Series(), false
	if n := len(g.Series.Candles); n > 0 {
		closing := g.Series.Candles[n-1].Start.Add(g.interval.Length + afterClose)
		if closing.After(c.now) && closing.Before(g.next) {
			g.next = closing
		}
	}
}

func (c *core) chartsNow() map[ChartKey]Chart {
	out := make(map[ChartKey]Chart, len(c.graphs))
	for key, g := range c.graphs {
		if g.moved {
			g.Series, g.moved = g.builder.Series(), false
		}
		out[key] = g.Chart
	}
	return out
}
