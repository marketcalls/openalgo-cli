package engine

import (
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// charted is a program with a chart, and a server with candles of the last hour.
func charted(t *testing.T, options ...benchOption) *bench {
	return newBench(t, append([]benchOption{func(b *bench) {
		b.cfg.HideChart = false
		b.server.history = func(request trade.HistoryRequest) ([]market.Candle, error) {
			var candles []market.Candle
			for at := b.now.Add(-time.Hour).Truncate(request.Interval.Length); !at.After(b.now); at = at.Add(request.Interval.Length) {
				p := b.server.prices[request.Ref].last
				candles = append(candles, market.Candle{Start: at, Open: p, High: p, Low: p, Close: p})
			}
			return candles, nil
		}
	}}, options...)...)
}

func TestChartOfTheSelectedContract(t *testing.T) {
	b := charted(t)
	ch := b.snapshot().Chart
	if ch == nil || ch.Instrument.Ref != call || ch.Interval.Code != "5m" || len(ch.Series.Candles) != 13 {
		b.fail("the chart is %+v", ch)
	}
	if len(ch.Intervals) != 2 {
		b.fail("a daily chart is offered: %v", ch.Intervals)
	}
	b.price(call, "104")
	if c := b.snapshot().Chart.Series.Candles; !c[len(c)-1].Close.Equal(dec("104")) || !c[len(c)-1].High.Equal(dec("104")) {
		b.fail("the live price is not in the last candle: %+v", c[len(c)-1])
	}
	b.send(ChooseRight{Right: market.Put})
	b.wait(1)
	if ch := b.snapshot().Chart; ch.Instrument.Ref != put {
		b.fail("the chart shows %v", ch.Instrument.Ref)
	}
	b.send(Choose{Symbol: "SBIN", Exchange: "NSE"})
	b.wait(1)
	if ch := b.snapshot().Chart; ch.Instrument.Ref != stock || len(ch.Series.Candles) != 13 {
		b.fail("the chart shows %+v", ch)
	}
}

// The history of a contract the trader only passed must not hold up the one on screen,
// and is not drawn in its place when it comes.
func TestChartDoesNotWaitForTheOneBefore(t *testing.T) {
	b := charted(t)
	b.price(put, "55")
	quick := b.server.delay
	b.server.delay = func() time.Duration { return 12 * time.Second }
	b.send(ChooseRight{Right: market.Put})
	b.server.delay = quick
	b.wait(0.1)
	b.send(ChooseRight{Right: market.Call})
	b.wait(2)
	if ch := b.snapshot().Chart; ch.Instrument.Ref != call || len(ch.Series.Candles) != 13 {
		b.fail("the chart shows %v with %d candles", ch.Instrument.Ref, len(ch.Series.Candles))
	}
	n := b.calls["history"]
	b.wait(23) // the old one arrives
	ch := b.snapshot().Chart
	if last := ch.Series.Candles[len(ch.Series.Candles)-1]; ch.Instrument.Ref != call || !last.Close.Equal(dec("100")) {
		b.fail("the chart shows %v at %v", ch.Instrument.Ref, last.Close)
	}
	if b.calls["history"] != n {
		b.fail("history was read %d times more", b.calls["history"]-n)
	}
}

// Moving over many contracts asks for no more history than one request at a time does.
func TestMovingOverManyContractsReadsFewHistories(t *testing.T) {
	b := charted(t)
	quick, n := b.server.delay, b.calls["history"]
	b.server.delay = func() time.Duration { return 10 * time.Second }
	for i := range 40 {
		b.send(ChooseRight{Right: []market.Right{market.Put, market.Call}[i%2]})
		b.wait(0.1)
	}
	b.server.delay = quick
	if got := b.calls["history"] - n; got > 5 {
		b.fail("history was asked for %d times in 4 seconds", got)
	}
}

func TestHiddenChartReadsNoHistory(t *testing.T) {
	b := newBench(t)
	b.wait(60)
	if b.snapshot().Chart != nil || b.calls["history"] != 0 || b.calls["intervals"] != 0 {
		b.fail("calls %v", b.calls)
	}
	b.send(ShowChart{On: true})
	b.wait(2)
	if b.snapshot().Chart == nil || b.calls["history"] != 1 {
		b.fail("calls %v", b.calls)
	}
	b.send(ShowChart{On: false})
	b.wait(60)
	if b.snapshot().Chart != nil || b.calls["history"] != 1 {
		b.fail("calls %v", b.calls)
	}
}

func TestChartInterval(t *testing.T) {
	b := charted(t)
	b.send(NextInterval{})
	b.wait(1)
	if ch := b.snapshot().Chart; ch.Interval.Code != "1m" || len(ch.Series.Candles) != 61 {
		b.fail("the chart is %v with %d candles", ch.Interval, len(ch.Series.Candles))
	}
	b.wait(1)
	b.kill()
	b.boot()
	b.wait(2)
	if ch := b.snapshot().Chart; ch == nil || ch.Interval.Code != "1m" {
		b.fail("the interval did not come back: %v", ch.Interval)
	}
}

func TestChartWithoutIntervalsFromTheServer(t *testing.T) {
	b := charted(t, with(func(b *bench) { b.server.intervals = "D W" }))
	if ch := b.snapshot().Chart; ch == nil || ch.Interval.Code != "1m" {
		b.fail("the chart is %+v", ch)
	}
	b.send(NextInterval{})
	b.wantMessage("no other chart interval")
}

func TestHistoryIsReadAgainAfterACandleHasClosed(t *testing.T) {
	b := charted(t, with(func(b *bench) { b.now = b.now.Add(4*time.Minute + 50*time.Second) }))
	b.wait(9.4) // 10:05:01.4
	if n := b.calls["history"]; n != 1 {
		b.fail("history was read %d times", n)
	}
	b.wait(0.2)
	if n := b.calls["history"]; n != 2 {
		b.fail("history was read %d times", n)
	}
	b.wait(102)
	if n := b.calls["history"]; n != 6 { // every 25 seconds
		b.fail("history was read %d times", n)
	}
}

func TestHistoryBacksOffAfterTooManyRequests(t *testing.T) {
	b := charted(t, with(func(b *bench) {
		b.server.history = func(trade.HistoryRequest) ([]market.Candle, error) {
			return nil, &trade.ReadError{Failure: trade.FailureRateLimited, Message: "too many requests"}
		}
	}))
	b.wait(1200) // after 25, 50, 100, 200, 300 and 300 seconds
	if n := b.calls["history"]; n != 7 {
		b.fail("history was read %d times", n)
	}
	b.price(call, "101")
	if ch := b.snapshot().Chart; len(ch.Series.Candles) == 0 {
		b.fail("live prices are not drawn without history")
	}
}

func TestHistoryIsReadAfterAReconnect(t *testing.T) {
	b := charted(t)
	n := b.calls["history"]
	b.step(func() { b.core.connection(stream.State{Status: stream.Connecting}) })
	b.wait(3)
	b.step(func() { b.core.connection(stream.State{Status: stream.Connected}) })
	b.wait(0.5)
	if b.calls["history"] != n+1 {
		b.fail("history was read %d times, want %d", b.calls["history"], n+1)
	}
}

// Some brokers have the candles of today only for a range that ends today. Where the
// exchange has a day of its own, that is the last one asked for.
func TestChartAsksUpToToday(t *testing.T) {
	var asked trade.HistoryRequest
	b := charted(t, with(func(b *bench) {
		inner := b.server.history
		b.server.history = func(request trade.HistoryRequest) ([]market.Candle, error) {
			asked = request
			return inner(request)
		}
	}))
	if today := market.DateOf(b.now, ist); asked.To != today || !asked.From.Before(today) {
		b.fail("asked for %s to %s, and today is %s", asked.From, asked.To, today)
	}

	now := time.Date(2026, 12, 24, 20, 0, 0, 0, time.UTC)
	for exchange, want := range map[string]string{
		"NFO":     "2026-12-25", // already the next day there
		"CRYPTO":  "2026-12-25", // never closes, and the zone of the server is not known
		"NOWHERE": "2026-12-25", // nobody knows which day it is there
	} {
		if got := lastDay(exchange, now); got.String() != want {
			t.Errorf("%s: got %s, want %s", exchange, got, want)
		}
	}
}

// A chart that was hidden at the end, as it is in every small window, must not stay
// empty in the next session: the screen shows it again and waits for candles.
func TestAHiddenChartComesBackAfterAStart(t *testing.T) {
	b := charted(t)
	b.send(ShowChart{On: false})
	b.wait(1)
	b.kill()
	b.boot()
	b.wait(2)
	if ch := b.snapshot().Chart; ch == nil || len(ch.Series.Candles) == 0 {
		b.fail("no candles came: %+v", ch)
	}
}

// live is an option for a chart that is made of live prices only, at a time of the day.
func live(hour, minute, second int) benchOption {
	return with(func(b *bench) {
		b.now = time.Date(2026, 12, 24, hour, minute, second, 0, ist)
		b.server.history = nil
	})
}

// A price that comes after the close would start a candle the exchange never had.
func TestPriceAfterTheCloseStartsNoCandle(t *testing.T) {
	b := charted(t, live(15, 29, 30))
	b.wait(20)
	b.wait(900) // to 15:45, with prices all the time
	candles := b.snapshot().Chart.Series.Candles
	if want := time.Date(2026, 12, 24, 15, 25, 0, 0, ist); len(candles) != 1 || !candles[0].Start.Equal(want) {
		b.fail("the candles are %+v, want only the one of 15:25", candles)
	}
}

// Without its hours an exchange may be open, and the chart goes on.
func TestChartOfAnExchangeWithoutHours(t *testing.T) {
	b := charted(t, live(15, 29, 30), with(func(b *bench) { b.server.hoursOf = nil }))
	b.wait(60)
	if n := len(b.snapshot().Chart.Series.Candles); n != 2 {
		b.fail("%d candles, want those of 15:25 and 15:30", n)
	}
}

func TestClockOfTheServerDecidesTheCandleUnlessItIsWrong(t *testing.T) {
	const candle = 5 * time.Minute
	for name, test := range map[string]struct{ off, want time.Duration }{
		"a little behind": {-30 * time.Second, -candle}, // the candle before
		"far behind":      {-20 * time.Minute, 0},
		"far ahead":       {20 * time.Minute, 0},
		"another zone":    {330 * time.Minute, 0},
	} {
		t.Run(name, func(t *testing.T) {
			b := charted(t, live(10, 5, 2))
			b.ticking = false
			b.wait(2)
			b.send(NextInterval{})
			b.send(NextInterval{}) // back to 5 minutes, with an empty chart
			b.core.price(b.now, stream.Tick{Ref: call, Level: stream.ModeLTP, Last: dec("100"), ServerTime: b.now.Add(test.off), ReceivedAt: b.now})
			b.act()
			b.wait(1)
			candles := b.snapshot().Chart.Series.Candles
			if want := time.Date(2026, 12, 24, 10, 5, 0, 0, ist).Add(test.want); len(candles) != 1 || !candles[0].Start.Equal(want) {
				b.fail("the candles are %+v, want one of %s", candles, want.Format("15:04"))
			}
		})
	}
}
