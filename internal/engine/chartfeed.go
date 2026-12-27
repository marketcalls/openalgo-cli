package engine

import (
	"context"
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/chart"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

const (
	chartCandles   = 500
	defaultMinutes = 5 // the interval to start with, when the server offers it
	// A finished candle is read again shortly after it closes, when the server has
	// it, and everything once in a while.
	afterClose     = 1500 * time.Millisecond
	historyEvery   = 25 * time.Second
	historyRetry   = 10 * time.Second
	historyBackOff = 5 * time.Minute // the longest wait after too many requests
	historyLimit   = 30 * time.Second
	// historyLinger is how long the history of a chart that has left the screen may
	// hold up the next one. It keeps a trader who moves on fast from asking for all.
	historyLinger  = time.Second
	maxHistoryDays = 100
)

// charting keeps the candles of the instrument on screen. Nothing here ever
// reaches an order or a stop.
type charting struct {
	core    *core
	on      bool
	ref     market.Ref
	builder chart.Builder
	series  chart.Series
	stale   bool // the series does not hold the newest prices yet

	interval       market.Interval
	intervals      []market.Interval
	intervalsKnown bool
	askingFor      bool // the intervals are being read

	load    uint64 // counts the charts
	loading bool   // history is on its way
	loads   uint64 // the chart it is for
	asked   time.Time
	giveUp  context.CancelFunc
	next    time.Time
	backOff time.Duration
}

func (ch *charting) show(on bool) {
	ch.on = on
}

// wants returns the instrument the chart is about.
func (ch *charting) wants() market.Ref {
	s := &ch.core.setup
	switch {
	case s.kind == SetupSingle:
		return s.single
	case s.kind == SetupOptions && s.right == market.Put:
		return legRef(s.chain.row(s.strike).Put)
	case s.kind == SetupOptions:
		return legRef(s.chain.row(s.strike).Call)
	}
	return market.Ref{}
}

// work starts a new chart when the instrument or the interval has changed, and
// reads history when it is due.
func (ch *charting) work() {
	c := ch.core
	if !ch.on {
		ch.builder, ch.ref = nil, market.Ref{}
		return
	}
	if !ch.intervalsKnown {
		ch.readIntervals()
		return
	}
	ref := ch.wants()
	if ref.Symbol == "" {
		ch.builder, ch.ref = nil, market.Ref{}
		return
	}
	if ch.builder == nil || ch.ref != ref {
		ch.begin(ref)
	}
	if ch.loading && ch.loads != ch.load && c.now.Sub(ch.asked) >= historyLinger {
		ch.giveUp()
		ch.loading = false
	}
	if ch.loading || c.now.Before(ch.next) {
		return
	}
	load, builder := ch.load, ch.builder
	wanted, giveUp := context.WithCancel(context.Background())
	ch.loading, ch.loads, ch.asked, ch.giveUp = true, load, c.now, giveUp
	request := trade.HistoryRequest{Ref: ref, Interval: ch.interval}
	today := market.DateOf(c.now, market.Lookup(ref.Exchange).Location)
	request.From, request.To = today.AddDays(-historyDays(ch.interval)), lastDay(ref.Exchange, c.now)
	c.read("history", historyLimit, func(ctx context.Context) func() {
		ctx, stop := context.WithCancel(ctx)
		defer stop()
		defer context.AfterFunc(wanted, stop)()
		candles, err := c.gw.History(ctx, request)
		return func() { ch.got(load, builder, candles, err) }
	}, func() { ch.got(load, builder, nil, context.Canceled) })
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

// historyDays returns how many calendar days hold enough candles, with weekends
// and a few holidays.
func historyDays(interval market.Interval) int {
	const tradingDay = 6 * time.Hour
	days := int(chartCandles*interval.Length/tradingDay) + 1
	return min(days*7/5+4, maxHistoryDays)
}

func (ch *charting) begin(ref market.Ref) {
	c := ch.core
	ex := market.Lookup(ref.Exchange)
	cfg := chart.Config{Interval: ch.interval, Location: ex.Location, Keep: chartCandles}
	for _, session := range c.sessions {
		if session.Exchange == ref.Exchange && !session.Open.After(c.now) {
			cfg.SessionOpen = later(cfg.SessionOpen, session.Open)
		}
	}
	ch.ref, ch.builder = ref, chart.NewBuilder(cfg)
	ch.series = ch.builder.Series()
	ch.load++
	ch.next, ch.backOff = c.now, 0
}

func (ch *charting) got(load uint64, builder chart.Builder, candles []market.Candle, err error) {
	c := ch.core
	if load != ch.loads {
		return // it was given up, and another one is on its way
	}
	ch.loading = false
	ch.giveUp()
	if load != ch.load || ch.builder == nil {
		return
	}
	switch {
	case trade.FailureOf(err) == trade.FailureRateLimited:
		ch.backOff = min(max(2*ch.backOff, historyEvery), historyBackOff)
		ch.next = c.now.Add(ch.backOff)
	case err != nil:
		c.logError("history not read", err)
		ch.next = c.now.Add(historyRetry)
	default:
		ch.backOff = 0
		builder.Merge(candles, c.now)
		ch.series = builder.Series()
		c.dirty = true
		ch.next = c.now.Add(historyEvery)
		if n := len(ch.series.Candles); n > 0 {
			closing := ch.series.Candles[n-1].Start.Add(ch.interval.Length + afterClose)
			if closing.After(c.now) && closing.Before(ch.next) {
				ch.next = closing
			}
		}
	}
}

// tick adds a live price that arrived at a time to the chart.
func (ch *charting) tick(t stream.Tick, p *prices, at time.Time) {
	if ch.builder == nil || t.Ref != ch.ref || t.Last.IsZero() || !p.last.value.Equal(t.Last) {
		return // a price that is held back is not drawn either
	}
	if ch.core.marketOf(t.Ref.Exchange) == market.MarketClosed {
		return // it would start a candle that never existed
	}
	// The server's clock decides the candle, unless it is wrong.
	const clocksDiffer = 2 * time.Minute
	if off := t.ServerTime.Sub(at); !t.ServerTime.IsZero() && off.Abs() <= clocksDiffer {
		at = t.ServerTime
	}
	ch.builder.Tick(chart.Tick{At: at, Price: t.Last, DayVolume: t.Volume})
	ch.stale = true
}

// reconnected is called when live prices are back after an interruption.
func (ch *charting) reconnected() {
	if ch.builder != nil {
		ch.builder.Gap()
		ch.next = ch.core.now
	}
}

// ---------------------------------------------------------------------------
// Intervals
// ---------------------------------------------------------------------------

func (ch *charting) readIntervals() {
	c := ch.core
	if ch.askingFor || c.now.Before(ch.next) {
		return
	}
	ch.askingFor = true
	c.read("intervals", 10*time.Second, func(ctx context.Context) func() {
		intervals, err := c.gw.Intervals(ctx)
		return func() { ch.gotIntervals(intervals, err) }
	}, func() { ch.gotIntervals(nil, context.Canceled) })
}

func (ch *charting) gotIntervals(intervals []market.Interval, err error) {
	c := ch.core
	ch.askingFor = false
	if err != nil {
		c.logError("chart intervals not read", err)
		ch.next = c.now.Add(historyRetry)
		return
	}
	// A live price cannot be placed in a daily candle safely, so only shorter ones
	// are offered. Without any from the server the chart is built from live prices.
	ch.intervals = slices.DeleteFunc(slices.Clone(intervals), func(i market.Interval) bool { return !i.Intraday() })
	if len(ch.intervals) == 0 {
		minute, _ := market.ParseInterval("1m")
		ch.intervals = []market.Interval{minute}
	}
	ch.intervalsKnown, ch.next = true, c.now
	index := slices.IndexFunc(ch.intervals, func(i market.Interval) bool { return i.Code == ch.interval.Code })
	if index < 0 {
		index = slices.IndexFunc(ch.intervals, func(i market.Interval) bool { return i.Length == defaultMinutes*time.Minute })
	}
	ch.interval = ch.intervals[max(index, 0)]
}

// nextInterval takes in the t key.
func (ch *charting) nextInterval() {
	if len(ch.intervals) < 2 {
		ch.core.warn("there is no other chart interval")
		return
	}
	index := slices.Index(ch.intervals, ch.interval)
	ch.interval = ch.intervals[(index+1)%len(ch.intervals)]
	ch.builder = nil
	code := ch.interval.Code
	ch.core.remember(func(s *store.Settings) { s.Interval = code })
}

// snapshot returns the chart for the screen, or nil when there is none.
func (ch *charting) snapshot() *Chart {
	if ch.builder == nil {
		return nil
	}
	if ch.stale {
		ch.series, ch.stale = ch.builder.Series(), false
	}
	return &Chart{
		Instrument: ch.core.instrument(ch.ref), Interval: ch.interval,
		Intervals: slices.Clone(ch.intervals), Series: ch.series,
	}
}
