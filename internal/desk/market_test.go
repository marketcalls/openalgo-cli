package desk

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// hoursOf gives every exchange these hours on every day, in UTC. The server never lists
// one of indices.
func hoursOf(from, to time.Duration) func(market.Date) []market.Session {
	return func(date market.Date) []market.Session {
		midnight := time.Date(date.Year, date.Month, date.Day, 0, 0, 0, 0, time.UTC)
		var all []market.Session
		for _, exchange := range []string{"NSE", "NFO", "MCX"} {
			all = append(all, market.Session{Exchange: exchange, Open: midnight.Add(from), Close: midnight.Add(to)})
		}
		return all
	}
}

// ---------------------------------------------------------------------------
// Prices
// ---------------------------------------------------------------------------

func TestLivePrices(t *testing.T) {
	onDesk(t, func(s *fakeoa.Server, _ *Config) {
		s.SetDay(fakeoa.Call, fakeoa.Day{Open: dec("90"), High: dec("130"), Low: dec("85"), Close: dec("100"), OpenInterest: dec("12000")})
	}, func(b *bench) {
		b.Watch(prices(fakeoa.Call))
		s := b.after(time.Second)
		got := s.Prices[fakeoa.Call]
		if !got.Last.IsPositive() || !got.Close.Equal(dec("100")) || !got.OpenInterest.Decimal.Equal(dec("12000")) {
			t.Fatalf("got %+v", got)
		}
		b.server.Move(fakeoa.Call, "121.50")
		got = b.after(200 * time.Millisecond).Prices[fakeoa.Call]
		if !got.Last.Equal(dec("121.5")) || !got.Bid.Equal(dec("121.45")) || got.Source != SourceLive || got.Stale || got.Problem != "" {
			t.Errorf("got %+v", got)
		}
		if points, percent, ok := got.Change(); !ok || !points.Equal(dec("21.5")) || !percent.Equal(dec("21.5")) {
			t.Errorf("got %v points and %v percent", points, percent)
		}
		// A frame without a last price moves the best prices only.
		b.server.SendPrice(fakeoa.Call, fakeoa.Price{Bid: dec("121.40"), Ask: dec("121.60")})
		got = b.after(200 * time.Millisecond).Prices[fakeoa.Call]
		if !got.Last.Equal(dec("121.5")) || !got.Bid.Equal(dec("121.4")) || !got.Ask.Equal(dec("121.6")) {
			t.Errorf("got %+v", got)
		}
		told := b.told[fakeoa.Call]
		if len(told) < 2 || told[len(told)-1] != "121.5" || slices.Contains(told, "0") {
			t.Errorf("OnPrice got %v", told)
		}
	})
}

// Who waits for a new high of the day must not look at an old one until the next quote.
func TestHighAndLowFollowThePrice(t *testing.T) {
	day := func(high, low string) fakeoa.Day {
		return fakeoa.Day{Open: dec("100"), High: dec(high), Low: dec(low), Close: dec("100")}
	}
	unknown := fakeoa.Put
	onDesk(t, func(s *fakeoa.Server, _ *Config) {
		s.Behave(func(b *fakeoa.Behavior) { b.Sessions = hoursOf(9*time.Hour, 15*time.Hour) })
		s.SetDay(fakeoa.Call, day("130", "85"))
		s.SetDay(unknown, fakeoa.Day{}) // some brokers do not send them
		time.Sleep(9*time.Hour - 30*time.Second)
	}, func(b *bench) {
		b.Watch(prices(fakeoa.Call, unknown, fakeoa.Stock))
		b.after(20 * time.Second)
		want := func(last, high, low string) {
			t.Helper()
			b.server.Move(fakeoa.Call, last)
			got := b.after(200 * time.Millisecond).Prices[fakeoa.Call]
			if !got.Last.Equal(dec(last)) || !got.High.Equal(dec(high)) || !got.Low.Equal(dec(low)) {
				t.Errorf("%s: last %v, high %v, low %v at %v, want high %s and low %s", last, got.Last, got.High, got.Low, got.At.UTC(), high, low)
			}
		}
		want("140", "130", "85") // before the open that is still the day before
		b.server.SetDay(fakeoa.Call, day("101", "99"))
		for i := range 15 { // the connection works
			b.server.Move(fakeoa.Stock, decimal.NewFromInt(int64(1500+i)).String())
			b.after(time.Second)
		}
		want("100", "101", "99") // the first quote of the day does not wait for its turn
		want("142", "142", "99")
		want("120", "142", "99")
		want("80", "142", "80")
		b.server.SetDay(fakeoa.Call, day("143", "79"))
		b.after(FullQuotesEvery)
		want("120", "143", "79") // the server knows better
		b.server.Move(unknown, "7")
		if got := b.after(200 * time.Millisecond).Prices[unknown]; !got.High.IsZero() || !got.Low.IsZero() {
			t.Errorf("a high that nobody told is %v, the low %v", got.High, got.Low)
		}
	})
}

// A quiet instrument is not stale while others move, and is asked for only now
// and then.
func TestQuietInstrument(t *testing.T) {
	onDesk(t, nil, func(b *bench) {
		b.Watch(prices(fakeoa.Call, fakeoa.Put))
		b.after(2 * time.Second)
		before := b.asked("/multiquotes")
		for i := range 120 {
			b.server.Move(fakeoa.Put, decimal.NewFromInt(int64(100+i)).String())
			if s := b.after(time.Second); s.Prices[fakeoa.Call].Stale || s.Prices[fakeoa.Put].Stale || s.Prices[fakeoa.Call].Problem != "" {
				t.Fatalf("got %+v", s.Prices)
			}
		}
		if n := b.asked("/multiquotes") - before; n < 1 || n > 4 {
			t.Errorf("quotes were read %d times in two minutes", n)
		}
		if s := b.Snapshot(); s.At.Sub(s.Prices[fakeoa.Call].At) > QuietEvery+5*time.Second {
			t.Errorf("the quiet price is %v old", s.At.Sub(s.Prices[fakeoa.Call].At))
		}
	})
}

// The server can stop sending one instrument while the others go on. Nothing shows that,
// so a quote is asked for soon when an order may be about it.
func TestInstrumentThatStops(t *testing.T) {
	onDesk(t, nil, func(b *bench) {
		b.Watch(Needs{Prices: []market.Ref{fakeoa.Call, fakeoa.Put}, Details: []market.Ref{fakeoa.Call}})
		b.after(2 * time.Second)
		b.server.SetPrice(fakeoa.Call, fakeoa.Price{Last: dec("77"), Bid: dec("76"), Ask: dec("78")})
		b.server.SendPrice(fakeoa.Call, fakeoa.Price{Last: dec("50")}) // the last that it sends, and not the price of now
		before := b.asked("/multiquotes")
		for i := range 60 {
			b.server.Move(fakeoa.Put, decimal.NewFromInt(int64(100+i)).String())
			s := b.after(time.Second)
			if got := s.Prices[fakeoa.Call]; got.Stale || got.Problem != "" || i >= 13 && !got.Last.Equal(dec("77")) {
				t.Fatalf("after %d seconds: %+v", i+1, got)
			}
		}
		if n := b.asked("/multiquotes") - before; n > 7 {
			t.Errorf("quotes were read %d times in a minute", n)
		}
	})
}

// A connection that carries nothing is not believed, and quotes take over.
func TestSilentFeed(t *testing.T) {
	onDesk(t, func(s *fakeoa.Server, _ *Config) {
		s.Behave(func(b *fakeoa.Behavior) { b.Feed.Silent = true })
	}, func(b *bench) {
		b.Watch(prices(fakeoa.Call))
		b.after(20 * time.Second)
		b.server.SetPrice(fakeoa.Call, fakeoa.Price{Last: dec("77"), Bid: dec("76"), Ask: dec("78")})
		s := b.after(3 * time.Second)
		if got := s.Prices[fakeoa.Call]; !got.Last.Equal(dec("77")) || got.Source != SourceQuote || got.Problem == "" || s.Feed.Status != stream.Connected || !s.Feed.Silent {
			t.Errorf("got %+v from the feed %+v", got, s.Feed)
		}
		if n := b.during(30*time.Second, "/multiquotes"); n < 12 || n > 16 {
			t.Errorf("quotes were read %d times in 30 seconds", n)
		}
		if told := b.told[fakeoa.Call]; len(told) == 0 || told[len(told)-1] != "77" {
			t.Errorf("OnPrice did not get the quote: %v", told)
		}
		// Without quotes either, the price is stale.
		b.server.Refuse("/multiquotes", http.StatusInternalServerError, "The broker did not answer")
		if got := b.after(10 * time.Second).Prices[fakeoa.Call]; !got.Stale || !got.Last.Equal(dec("77")) {
			t.Errorf("got %+v", got)
		}
	})
}

func TestSlowQuotes(t *testing.T) {
	onDesk(t, func(s *fakeoa.Server, _ *Config) {
		s.Behave(func(b *fakeoa.Behavior) { b.Feed.Silent = true })
		s.Inject("/multiquotes", slices.Repeat([]fakeoa.Fault{fakeoa.Slow(3 * time.Second)}, 100)...)
	}, func(b *bench) {
		b.Watch(prices(fakeoa.Call))
		if n := b.during(time.Minute, "/multiquotes"); n < 3 || n > 5 {
			t.Errorf("a server that needs 3 seconds was asked %d times in a minute", n)
		}
	})
}

func TestRejectedInstrument(t *testing.T) {
	onDesk(t, func(s *fakeoa.Server, _ *Config) {
		s.Behave(func(b *fakeoa.Behavior) {
			b.Feed.Reject = map[market.Ref]string{fakeoa.Index: "The broker has no live prices for it"}
		})
	}, func(b *bench) {
		b.Watch(prices(fakeoa.Index, fakeoa.Call))
		for i := range 20 {
			b.server.Move(fakeoa.Call, decimal.NewFromInt(int64(100+i)).String())
			b.after(time.Second)
		}
		b.server.SetPrice(fakeoa.Index, fakeoa.Price{Last: dec("24000")})
		b.server.Move(fakeoa.Call, "99")
		s := b.after(3 * time.Second)
		if got := s.Prices[fakeoa.Index]; !got.Last.Equal(dec("24000")) || got.Problem == "" || got.Stale {
			t.Errorf("got %+v", got)
		}
		if got := s.Prices[fakeoa.Call]; got.Problem != "" || got.Source != SourceLive {
			t.Errorf("got %+v", got)
		}
	})
}

func TestClosedMarket(t *testing.T) {
	onDesk(t, func(s *fakeoa.Server, _ *Config) {
		s.Behave(func(b *fakeoa.Behavior) { b.Sessions = hoursOf(9*time.Hour, 15*time.Hour) })
		time.Sleep(9*time.Hour - 2*time.Minute)
	}, func(b *bench) {
		key := ChartKey{fakeoa.Call, "5m"}
		b.Watch(Needs{Prices: []market.Ref{fakeoa.Call, fakeoa.Perpetual}, Charts: []ChartKey{key}})
		b.after(time.Minute)
		s := b.Snapshot()
		if s.Markets["NFO"] != market.MarketClosed || s.Markets["CRYPTO"] != market.MarketOpen {
			t.Errorf("got %v", s.Markets)
		}
		if got := s.Prices[fakeoa.Call]; got.Stale || !got.Last.IsPositive() {
			t.Errorf("the last price of the day is not stale: %+v", got)
		}
		// A price after the close starts no candle.
		candles := s.Charts[key].Series.Candles
		b.server.Move(fakeoa.Call, "1")
		s = b.after(time.Second)
		if got := s.Charts[key].Series.Candles; len(got) == 0 || len(got) != len(candles) || got[len(got)-1].Close.Equal(dec("1")) {
			t.Errorf("got %d candles, had %d, and the last is %+v", len(got), len(candles), got[len(got)-1])
		}
		if s = b.after(2 * time.Minute); s.Markets["NFO"] != market.MarketOpen {
			t.Errorf("got %v at %v", s.Markets, s.At)
		}
	})
}

// An index moves only while its exchange is open. In the evening its silence means
// nothing, and nothing is asked for again and again.
func TestIndexAfterHours(t *testing.T) {
	onDesk(t, func(s *fakeoa.Server, _ *Config) {
		s.Behave(func(b *fakeoa.Behavior) { b.Sessions = hoursOf(9*time.Hour, 15*time.Hour) })
		time.Sleep(20 * time.Hour)
	}, func(b *bench) {
		b.Watch(prices(fakeoa.Index, fakeoa.Call))
		b.after(time.Minute)
		if n := b.during(10*time.Minute, "/multiquotes"); n > 4 {
			t.Errorf("quotes were read %d times in ten minutes of the evening", n)
		}
		s := b.Snapshot()
		if got := s.Prices[fakeoa.Index]; s.Feed.Silent || got.Problem != "" || got.Stale || s.Markets["NSE_INDEX"] != market.MarketClosed {
			t.Errorf("got %+v, markets %v, silent %t", got, s.Markets, s.Feed.Silent)
		}
	})
	// A price before the open starts no candle, as with every other instrument.
	onDesk(t, func(s *fakeoa.Server, _ *Config) {
		s.Behave(func(b *fakeoa.Behavior) { b.Sessions = hoursOf(9*time.Hour+15*time.Minute, 15*time.Hour) })
		time.Sleep(9*time.Hour + 7*time.Minute)
		last := candles(1)
		last[0].Start = last[0].Start.Add(-18*time.Hour - 12*time.Minute)
		s.SetHistory(fakeoa.Index, "5m", last)
	}, func(b *bench) {
		key := ChartKey{fakeoa.Index, "5m"}
		b.after(time.Second) // the hours are read
		b.Watch(Needs{Charts: []ChartKey{key}})
		before := len(b.after(5 * time.Second).Charts[key].Series.Candles)
		b.server.Move(fakeoa.Index, "24600")
		if after := len(b.after(time.Second).Charts[key].Series.Candles); before != 1 || after != 1 {
			t.Errorf("%d candles before a price at 09:07, %d after it", before, after)
		}
	})
}

// On a long weekend none of the days around now has a session. The market is closed all
// the same. An exchange that the server never lists stays unknown, and is not looked for
// again and again.
func TestLongWeekend(t *testing.T) {
	last := market.Date{Year: 2000, Month: time.January, Day: 6} // the Friday after it is a holiday
	world := market.Ref{Exchange: "GLOBAL_INDEX", Symbol: "SOMEWHERE"}
	onDesk(t, func(s *fakeoa.Server, _ *Config) {
		usual := hoursOf(9*time.Hour, 15*time.Hour)
		s.Behave(func(b *fakeoa.Behavior) {
			b.Sessions = func(date market.Date) []market.Session {
				if last.Before(date) {
					return nil
				}
				return usual(date)
			}
		})
		time.Sleep(time.Until(time.Date(2000, time.January, 9, 10, 0, 0, 0, time.UTC))) // Sunday, and Monday is one too
	}, func(b *bench) {
		b.Watch(prices(fakeoa.Call))
		b.after(20 * time.Second)
		if n := b.during(10*time.Minute, "/multiquotes"); n > 4 {
			t.Errorf("quotes were read %d times in ten minutes of a long weekend", n)
		}
		s := b.Snapshot()
		if got := s.Prices[fakeoa.Call]; s.Feed.Silent || got.Problem != "" || s.Markets["NFO"] != market.MarketClosed {
			t.Errorf("got %+v, markets %v, silent %t", got, s.Markets, s.Feed.Silent)
		}
		if n := b.asked("/market/timings"); n > 5 {
			t.Errorf("the hours of %d days were read, and the third day before lists them", n)
		}

		b.Watch(prices(fakeoa.Call, world))
		if s := b.after(time.Minute); s.Markets["GLOBAL_INDEX"] != market.MarketUnknown {
			t.Errorf("got %v", s.Markets)
		}
		if n := b.during(30*time.Minute, "/market/timings"); n > 3 {
			t.Errorf("the hours were read %d times in half an hour", n)
		}
	})
}

// What an open ticket is about, what is held, and what an alert waits for comes
// before the rest.
func TestQuotesInOrder(t *testing.T) {
	c := newCore(Config{}, nil)
	var refs []market.Ref
	for i := range 80 {
		ref := market.Ref{Exchange: "NSE", Symbol: fmt.Sprintf("S%02d", i)}
		refs = append(refs, ref)
		c.refs[ref] = true
		c.prices[ref] = &price{askedAt: c.now.Add(-time.Hour - time.Duration(i)*time.Second)}
		c.subs[stream.Subscription{Ref: ref, Level: stream.ModeQuote}] = c.now
	}
	// One that has left the screen a second ago comes back or is let go of. Either way a
	// quote of it is for nobody now.
	c.subs[stream.Subscription{Ref: refs[79], Level: stream.ModeQuote}] = c.now.Add(-time.Second)
	c.needs.Details = refs[:1]
	c.held = []held{{Position: trade.Position{Ref: refs[1], Quantity: decimal.NewNullDecimal(dec("1"))}}}
	c.needs.Alerts = refs[2:3]
	got := c.quotable()
	if len(got) != trade.MaxQuotes || got[0] != refs[0] || got[1] != refs[1] || got[2] != refs[2] || got[3] != refs[78] || got[4] != refs[77] || slices.Contains(got, refs[79]) {
		t.Errorf("got %v", got)
	}
}

func TestDepthOnScreen(t *testing.T) {
	onDesk(t, nil, func(b *bench) {
		b.Watch(Needs{Depth: []market.Ref{fakeoa.Call}})
		got := b.after(time.Second).Depth[fakeoa.Call]
		if len(got.Bids) == 0 || len(got.Asks) == 0 || !got.TotalBids.Valid || got.At.IsZero() {
			t.Fatalf("got %+v", got)
		}
		b.server.Move(fakeoa.Call, "88")
		b.after(100 * time.Millisecond)
		b.server.Move(fakeoa.Call, "89")
		got = b.after(200 * time.Millisecond).Depth[fakeoa.Call]
		if !got.Bids[0].Price.Equal(dec("88.95")) || got.Source != SourceLive || !got.TotalBids.Valid || got.Stale {
			t.Errorf("got %+v", got)
		}
		// While live levels arrive, only the totals are read.
		before := b.asked("/depth")
		for i := range 30 {
			b.server.Move(fakeoa.Call, decimal.NewFromInt(int64(100+i)).String())
			b.after(time.Second)
		}
		if n := b.asked("/depth") - before; n < 2 || n > 4 {
			t.Errorf("the order book was read %d times in 30 seconds", n)
		}
		b.wire.setCut(true)
		if got := b.after(20 * time.Second).Depth[fakeoa.Call]; !got.Stale || len(got.Bids) == 0 {
			t.Errorf("got %+v", got)
		}
	})
}

// ---------------------------------------------------------------------------
// Charts
// ---------------------------------------------------------------------------

func TestCharts(t *testing.T) {
	live, days := ChartKey{fakeoa.Call, "1m"}, ChartKey{fakeoa.Call, "D"}
	onDesk(t, func(s *fakeoa.Server, _ *Config) {
		s.SetHistory(fakeoa.Call, "1m", candles(30))
		s.SetHistory(fakeoa.Call, "D", candles(1))
	}, func(b *bench) {
		b.Watch(Needs{Charts: []ChartKey{live, days, {fakeoa.Call, "7x"}}})
		s := b.after(3 * time.Second)
		for _, key := range []ChartKey{live, days} {
			if chart := s.Charts[key]; len(chart.Series.Candles) == 0 || chart.Problem != "" || chart.At.IsZero() || chart.Series.Interval.Code != key.Interval {
				t.Fatalf("%v: got %d candles, problem %q, read at %v", key, len(chart.Series.Candles), chart.Problem, chart.At)
			}
		}
		if s.Charts[ChartKey{fakeoa.Call, "7x"}].Problem == "" {
			t.Error("nothing says that the interval is not known")
		}
		close := s.Charts[days].Series.Candles[len(s.Charts[days].Series.Candles)-1].Close
		b.server.Move(fakeoa.Call, "3")
		s = b.after(200 * time.Millisecond)
		if got := s.Charts[live].Series; !got.Candles[len(got.Candles)-1].Close.Equal(dec("3")) || !got.Live {
			t.Errorf("the chart does not follow the price: %+v", got.Candles[len(got.Candles)-1])
		}
		if got := s.Charts[days].Series; !got.Candles[len(got.Candles)-1].Close.Equal(close) || got.Live {
			t.Error("a live price was put into a candle of a day")
		}

		b.after(time.Minute)
		if n := b.during(10*time.Minute, "/history"); n < 20 || n > 34 {
			t.Errorf("history was read %d times in ten minutes", n)
		}
		b.Watch(Needs{})
		b.after(3 * time.Second)
		if n := b.during(time.Minute, "/history"); n != 0 || len(b.Snapshot().Charts) != 0 {
			t.Errorf("a chart that is not on screen was read %d times", n)
		}
	})
}

// A chart the trader just asked for goes before the corrections of others, and
// does not wait for one that is not wanted any more.
func TestChartsInOrder(t *testing.T) {
	onDesk(t, func(s *fakeoa.Server, _ *Config) {
		s.Inject("/history", fakeoa.Slow(25*time.Second))
	}, func(b *bench) {
		b.Watch(Needs{Charts: []ChartKey{{fakeoa.Call, "1m"}}})
		b.after(time.Second)
		b.Watch(Needs{Charts: []ChartKey{{fakeoa.Put, "1m"}}})
		if s := b.after(4 * time.Second); s.Charts[ChartKey{fakeoa.Put, "1m"}].At.IsZero() {
			t.Error("the new chart waits for the old one")
		}
	})
	// Nor does it wait for those the trader only passed on the way to it.
	onDesk(t, func(s *fakeoa.Server, _ *Config) {
		s.Inject("/history", slices.Repeat([]fakeoa.Fault{fakeoa.Slow(300 * time.Millisecond)}, 30)...)
	}, func(b *bench) {
		b.after(time.Second)
		var key ChartKey
		for step := range 8 {
			key = ChartKey{market.Ref{Exchange: "NFO", Symbol: fmt.Sprintf("NIFTY29DEC26%dCE", 24000+50*step)}, "1m"}
			b.Watch(Needs{Charts: []ChartKey{key}})
			b.after(50 * time.Millisecond)
		}
		if s := b.after(1200 * time.Millisecond); s.Charts[key].At.IsZero() {
			t.Errorf("the chart on screen waits for charts that are not, after %d requests", b.asked("/history"))
		}
	})
	loaded := &graph{key: ChartKey{fakeoa.Call, "1m"}, next: time.Unix(1, 0)}
	loaded.At = time.Unix(1, 0)
	if fresh := (&graph{key: ChartKey{fakeoa.Put, "1m"}, next: time.Unix(5, 0)}); !earlier(fresh, loaded) || earlier(loaded, fresh) {
		t.Error("a chart without candles must go first")
	}
}

// After a short loss of the price connection the candles that were missed are read at
// once, and not with the next correction.
func TestChartAfterReconnect(t *testing.T) {
	onDesk(t, nil, func(b *bench) {
		b.Watch(Needs{Charts: []ChartKey{{fakeoa.Call, "1h"}, {fakeoa.Call, "D"}}})
		b.after(3 * time.Second)
		if n := b.during(10*time.Second, "/history"); n != 0 {
			t.Fatalf("history was read %d times while nothing was missed", n)
		}
		b.server.DropFeed(1006)
		for range 50 {
			if b.after(100*time.Millisecond).Feed.Status == stream.Connected {
				break
			}
		}
		if n := b.during(time.Second, "/history"); n != 1 {
			t.Errorf("history was read %d times after the connection came back, want once, for the chart that takes live prices", n)
		}
	})
}

// counted counts the reads of each lane.
type counted struct {
	Pacer
	lanes [LaneIdle + 1]atomic.Int32
}

func (c *counted) Wait(ctx context.Context, lane Lane) error {
	c.lanes[lane].Add(1)
	return c.Pacer.Wait(ctx, lane)
}

// The first candles of a chart go before the details of all that is held, which the
// trader does not look at.
func TestFirstChartGoesBeforeTheRest(t *testing.T) {
	key, pace := ChartKey{fakeoa.Stock, "5m"}, &counted{Pacer: NewPacer()}
	onDesk(t, func(s *fakeoa.Server, cfg *Config) {
		cfg.Pace = pace
		for i := range 20 {
			ref := market.Ref{Exchange: "NFO", Symbol: fmt.Sprintf("NIFTY29DEC26%dPE", 24000+50*i)}
			s.TradeElsewhere(trade.ModeLive, ref, market.ProductNRML, trade.Buy, "65")
		}
	}, func(b *bench) {
		b.after(100 * time.Millisecond) // the reads of a start have used up what may go at once
		b.Watch(Needs{Charts: []ChartKey{key}, Prices: []market.Ref{fakeoa.Stock}, Depth: []market.Ref{fakeoa.Stock}, Topics: TopicOrders | TopicTrades | TopicFunds})
		s := b.after(700 * time.Millisecond)
		if s.Charts[key].At.IsZero() {
			t.Errorf("the chart still waits, behind %d other requests", len(b.server.Requests("")))
		}
		// One that was read before is only corrected, which can wait for the rest.
		b.after(time.Minute)
		if first, others := pace.lanes[LaneChart].Load(), pace.lanes[LaneSlow].Load(); first != 1 || others < 1 {
			t.Errorf("%d reads of the chart went first, and %d after the rest", first, others)
		}
	})
}

func TestDaysOfHistory(t *testing.T) {
	tests := []struct {
		interval string
		loaded   bool
		want     int
	}{
		{"1m", false, 8},
		{"5m", false, 23},
		{"1h", false, maxDays},
		{"1m", true, correctDays},
		{"1h", true, correctDays},
		{"D", false, 1500},
		{"D", true, 1500},
		{"W", false, 3650},
	}
	for _, tt := range tests {
		interval, _ := market.ParseInterval(tt.interval)
		g := &graph{interval: interval}
		if tt.loaded {
			g.At = time.Unix(1, 0)
		}
		if got := g.days(); got != tt.want {
			t.Errorf("%s, loaded %v: %d days, want %d", tt.interval, tt.loaded, got, tt.want)
		}
	}
}

// ---------------------------------------------------------------------------
// Option chain
// ---------------------------------------------------------------------------

var nifty = market.Ref{Exchange: "NFO", Symbol: "NIFTY"}

func TestChain(t *testing.T) {
	onDesk(t, nil, func(b *bench) {
		b.Watch(Needs{Chain: &ChainNeed{Underlying: nifty, Strikes: 5}})
		s := b.after(1500 * time.Millisecond)
		chain := s.Chain
		if chain == nil || len(chain.Rows) != 11 || len(chain.Expiries) != 2 || chain.Expiry != chain.Expiries[0] || chain.Reference != fakeoa.Index || chain.Problem != "" {
			t.Fatalf("got %+v", chain)
		}
		row := chain.Rows[5]
		if !chain.AtTheMoney.Equal(row.Strike) || row.Call == nil || !row.Call.Greeks.IV.Valid || !row.Call.Instrument.LotSize.IsPositive() {
			t.Fatalf("at the money is %v, the middle is %+v", chain.AtTheMoney, row)
		}
		if got := s.Prices[row.Call.Instrument.Ref]; !got.Last.IsPositive() || got.Source != SourceQuote {
			t.Errorf("got %+v", got)
		}
		b.Watch(Needs{Chain: &ChainNeed{Underlying: nifty, Strikes: 5}, Prices: []market.Ref{row.Call.Instrument.Ref, chain.Rows[4].Put.Instrument.Ref}})
		b.after(3 * time.Second)
		if n := b.asked("/symbol"); n != 0 {
			t.Errorf("the details of %d contracts were read", n)
		}
		// The money follows the live price.
		b.server.Move(fakeoa.Index, "24610")
		if got := b.after(200 * time.Millisecond).Chain.AtTheMoney; !got.Equal(dec("24600")) {
			t.Errorf("at the money is %v", got)
		}

		// Another expiry, and one that is not there.
		b.Watch(Needs{Chain: &ChainNeed{Underlying: nifty, Expiry: chain.Expiries[1], Strikes: 5}})
		if got := b.after(50 * time.Millisecond).Chain; got.Expiry != chain.Expiries[1] || len(got.Rows) != 0 && got.Rows[0].Call.Instrument.Expiry != chain.Expiries[1] {
			t.Errorf("the contracts of another expiry are shown: %+v", got)
		}
		if got := b.after(2 * time.Second).Chain; len(got.Rows) != 11 || got.Rows[0].Call.Instrument.Expiry != chain.Expiries[1] {
			t.Errorf("got %+v", got)
		}
		b.Watch(Needs{Chain: &ChainNeed{Underlying: nifty, Expiry: market.Date{Year: 1999, Month: 1, Day: 1}, Strikes: 5}})
		if got := b.after(2 * time.Second).Chain; got.Expiry != chain.Expiries[0] {
			t.Errorf("got %v instead of the nearest", got.Expiry)
		}
		b.Watch(Needs{})
		if s := b.after(5 * time.Second); s.Chain != nil || b.during(time.Minute, "/optionchain") != 0 {
			t.Error("a chain that is not on screen is still read")
		}
	})
}

// The server names the instrument that decides what is at the money. It need not have
// the name or the exchange of the options.
func TestChainOfAnotherReference(t *testing.T) {
	body := fmt.Sprintf(`{"status":"success","underlying":"NIFTY","underlying_symbol":%q,"underlying_exchange":%q,"underlying_ltp":24512,"chain":[
		{"strike":24500,"ce":{"symbol":"NIFTY29DEC2624500CE","ltp":100,"lotsize":65,"tick_size":0.05},"pe":null},
		{"strike":24600,"ce":{"symbol":"NIFTY29DEC2624600CE","ltp":50,"lotsize":65,"tick_size":0.05},"pe":null}]}`, fakeoa.Stock.Symbol, fakeoa.Stock.Exchange)
	onDesk(t, func(s *fakeoa.Server, _ *Config) {
		s.Move(fakeoa.Stock, "24512")
		s.Inject("/optionchain", slices.Repeat([]fakeoa.Fault{{Status: 200, Body: body}}, 50)...)
	}, func(b *bench) {
		chart := ChartKey{fakeoa.Stock, "1m"}
		b.Watch(Needs{Chain: &ChainNeed{Underlying: nifty, Strikes: 5}, Charts: []ChartKey{chart}, Prices: []market.Ref{fakeoa.Stock}})
		s := b.after(2 * time.Second)
		if s.Chain.Reference != fakeoa.Stock || !s.Chain.AtTheMoney.Equal(dec("24500")) || !s.Prices[fakeoa.Stock].Last.Equal(dec("24512")) || s.Charts[chart].At.IsZero() {
			t.Fatalf("got %+v, the price %+v", s.Chain, s.Prices[fakeoa.Stock])
		}
		b.server.Move(fakeoa.Stock, "24590")
		if got := b.after(200 * time.Millisecond).Chain.AtTheMoney; !got.Equal(dec("24600")) {
			t.Errorf("at the money is %v", got)
		}
	})
}

func TestSlowChain(t *testing.T) {
	onDesk(t, func(s *fakeoa.Server, _ *Config) {
		s.Inject("/optionchain", slices.Repeat([]fakeoa.Fault{fakeoa.Slow(20 * time.Second)}, 50)...)
	}, func(b *bench) {
		b.Watch(Needs{Chain: &ChainNeed{Underlying: nifty, Strikes: 5}})
		if n := b.during(6*time.Minute, "/optionchain"); n < 3 || n > 4 {
			t.Errorf("a chain that takes 20 seconds was read %d times in 6 minutes", n)
		}
		// Its prices are from up to 20 seconds before the answer.
		s := b.Snapshot()
		if got := s.Prices[s.Chain.Rows[0].Call.Instrument.Ref]; s.Chain.At.Sub(got.At) != 20*time.Second && s.Chain.At.Sub(got.At) > 21*time.Second {
			t.Errorf("a price of %v in a chain of %v", got.At, s.Chain.At)
		}
	})
}

func TestChainWithoutPrices(t *testing.T) {
	onDesk(t, nil, func(b *bench) {
		b.Watch(Needs{Chain: &ChainNeed{Underlying: nifty, Strikes: 5}})
		before := b.after(2 * time.Second)
		leg := before.Chain.Rows[5].Call
		b.server.SetChainPrices(false)
		s := b.after(20 * time.Second)
		if s.Chain.Problem == "" || !s.Chain.At.Equal(before.Chain.At) || len(s.Chain.Rows) != 11 {
			t.Errorf("got problem %q, read at %v, before %v", s.Chain.Problem, s.Chain.At, before.Chain.At)
		}
		if got := s.Chain.Rows[5].Call; !got.Greeks.IV.Decimal.Equal(leg.Greeks.IV.Decimal) || !got.Greeks.IV.Valid {
			t.Errorf("the last Greeks are gone: %+v", got.Greeks)
		}
		ref := leg.Instrument.Ref
		if got := s.Prices[ref]; !got.Last.Equal(before.Prices[ref].Last) || !got.At.Equal(before.Prices[ref].At) || !got.Stale {
			t.Errorf("got %+v, before %+v", got, before.Prices[ref])
		}
		b.server.SetChainPrices(true)
		if s := b.after(12 * time.Second); s.Chain.Problem != "" || !s.Chain.At.After(before.Chain.At) {
			t.Errorf("got problem %q, read at %v", s.Chain.Problem, s.Chain.At)
		}
	})
}

func TestNoOptions(t *testing.T) {
	onDesk(t, nil, func(b *bench) {
		b.Watch(Needs{Chain: &ChainNeed{Underlying: market.Ref{Exchange: "MCX", Symbol: "GOLD"}, Strikes: 5}})
		s := b.after(2 * time.Second)
		if s.Chain.Problem != noOptions || s.Chain.Busy || b.asked("/optionchain") != 0 {
			t.Errorf("got %+v", s.Chain)
		}
		b.Search("GOLD")
		s = b.after(time.Second)
		for _, result := range s.Search.Results {
			if result.Options && result.Symbol == "GOLD" {
				t.Errorf("options that are not there are offered: %+v", s.Search.Results)
			}
		}
	})
}

// ---------------------------------------------------------------------------
// Instruments and search
// ---------------------------------------------------------------------------

func TestDetails(t *testing.T) {
	missing := market.Ref{Exchange: "NSE", Symbol: "NOTHERE"}
	onDesk(t, func(s *fakeoa.Server, _ *Config) {
		s.TradeElsewhere(trade.ModeLive, fakeoa.Put, market.ProductNRML, trade.Buy, "65")
		zone := market.Lookup(fakeoa.Stock.Exchange).Location
		tomorrow := market.DateOf(time.Now(), zone).AddDays(1)
		time.Sleep(time.Until(time.Date(tomorrow.Year, tomorrow.Month, tomorrow.Day, 0, 0, 0, 0, zone)) - 3*time.Minute - listLoads)
	}, func(b *bench) {
		b.Watch(Needs{Details: []market.Ref{fakeoa.Call, missing}, Prices: []market.Ref{fakeoa.Stock, fakeoa.Perpetual}})
		s := b.after(2 * time.Second)
		if !s.Instruments[fakeoa.Call].FreezeQty.IsPositive() || !s.Instruments[fakeoa.Put].LotSize.IsPositive() || s.Unknown[missing] == "" {
			t.Fatalf("got %v and %v", s.Instruments, s.Unknown)
		}
		if s = b.after(3 * time.Second); s.Instruments[fakeoa.Stock].Symbol == "" || s.Instruments[fakeoa.Perpetual].Symbol == "" {
			t.Errorf("the rest is not read: %v", s.Instruments)
		}
		b.after(listLoads) // the server may still load its list when the terminal starts
		before := b.asked("/symbol")
		b.Watch(Needs{Details: []market.Ref{fakeoa.Call}, Prices: []market.Ref{fakeoa.Stock}})
		b.after(2 * time.Minute)
		if n := b.asked("/symbol") - before; n != 0 {
			t.Errorf("details were read %d times more on the same day", n)
		}
		b.after(2 * time.Minute)
		if n := b.asked("/symbol") - before; n != 3 {
			t.Errorf("details were read %d times on the next day, want 3", n)
		}
	})
}

func TestSearch(t *testing.T) {
	onDesk(t, nil, func(b *bench) {
		b.after(time.Second)
		for _, text := range []string{"n", "ni", "nif", "nift", "nifty"} {
			b.Search(text)
			b.after(100 * time.Millisecond)
		}
		if s := b.Snapshot().Search; s.Text != "nifty" || !s.Busy || len(s.Results) != 0 || b.asked("/search") != 0 {
			t.Errorf("got %+v after %d requests", s, b.asked("/search"))
		}
		s := b.after(400 * time.Millisecond).Search
		if s.Busy || b.asked("/search") != 1 || len(s.Results) != maxResults+1 { // and the options of NIFTY
			t.Fatalf("got %d results, busy %v, after %d requests", len(s.Results), s.Busy, b.asked("/search"))
		}
		first, second, third := s.Results[0], s.Results[1], s.Results[2]
		if first.Ref != fakeoa.Index || first.Match != market.MatchExact || first.Options {
			t.Errorf("the first is %+v", first)
		}
		if second.Ref != nifty || !second.Options || third.Options || third.Match != market.MatchContract {
			t.Errorf("then come %+v and %+v", second, third)
		}
		// Who types a part of a contract wants the contract, not the chain.
		b.Search("24500CE")
		if first := b.after(time.Second).Search.Results[0]; first.Options || !strings.HasSuffix(first.Symbol, "24500CE") {
			t.Errorf("the first for a part of a contract is %+v", first)
		}
		b.Search("NIF")
		if first := b.after(time.Second).Search.Results[0]; first.Ref != nifty || !first.Options {
			t.Errorf("the first for a part of a name is %+v", first)
		}
		// The old answer is not shown for a new text, however late it comes.
		b.server.Inject("/search", fakeoa.Slow(2*time.Second))
		b.Search("gold")
		b.after(700 * time.Millisecond)
		b.Search("abc")
		for range 30 {
			for _, result := range b.after(100 * time.Millisecond).Search.Results {
				if result.Symbol != "ABC" {
					t.Fatalf("%q is shown for abc", result.Symbol)
				}
			}
		}
		if got := b.Snapshot().Search; len(got.Results) != 1 {
			t.Errorf("got %+v", got)
		}
		b.Search("a")
		if got := b.after(time.Second).Search; got.Busy || len(got.Results) != 0 {
			t.Errorf("got %+v", got)
		}
		b.server.Refuse("/search", http.StatusInternalServerError, "The search is broken")
		b.Search("abc")
		if got := b.after(time.Second).Search; got.Busy || got.Problem == "" {
			t.Errorf("got %+v", got)
		}
	})
}

// A window shows only the options, or only the rest. Neither may push the other off
// the list.
func TestManyResultsOfOneKind(t *testing.T) {
	option := func(underlying string, strike int) market.Instrument {
		return market.NewInstrument(market.Row{
			Symbol: fmt.Sprintf("%s29DEC26%dCE", underlying, strike), Exchange: "NFO", Type: "CE", Expiry: "29-DEC-26",
			Strike: decimal.NewFromInt(int64(strike)), LotSize: dec("65"), TickSize: dec("0.05"),
		})
	}
	count := func(results []SearchResult) (chains, others int) {
		for _, result := range results {
			if result.Options {
				chains++
			} else {
				others++
			}
		}
		return chains, others
	}
	l := newLibrary()
	found := []market.Instrument{option("NIFTYMORE", 100)}
	for i := range 2 * maxResults {
		found = append(found, option("NIFTY", 24000+50*i))
	}
	if chains, others := count(l.rank("NIFTY", found)); chains != 2 || others != maxResults {
		t.Errorf("many contracts: %d with options and %d others", chains, others)
	}
	found = nil
	for i := range 2 * maxResults {
		found = append(found, option(fmt.Sprintf("NAME%c%c", 'A'+i/26, 'A'+i%26), 100))
	}
	if chains, others := count(l.rank("NAME", found)); chains != maxResults || others != maxResults {
		t.Errorf("many names: %d with options and %d others", chains, others)
	}
}

// ---------------------------------------------------------------------------
// Snapshots
// ---------------------------------------------------------------------------

func TestListen(t *testing.T) {
	onDesk(t, nil, func(b *bench) {
		b.Watch(prices(fakeoa.Call))
		b.after(10 * time.Second)
		changed, stop := b.Listen()
		count := func(d time.Duration, move bool) (n int) {
			end := time.After(d)
			for i := 0; ; i++ {
				if move {
					b.server.Move(fakeoa.Call, decimal.NewFromInt(int64(100+i)).String())
				}
				select {
				case <-end:
					return n
				case <-changed:
					n++
				case <-time.After(5 * time.Millisecond):
				}
			}
		}
		if n := count(10*time.Second, true); n < 90 || n > 125 {
			t.Errorf("%d snapshots in 10 seconds while the price moves all the time", n)
		}
		if n := count(10*time.Second, false); n < 9 || n > 25 {
			t.Errorf("%d snapshots in 10 seconds while nothing moves", n)
		}
		seq := b.Snapshot().Seq
		stop()
		for len(changed) > 0 {
			<-changed
		}
		b.after(3 * time.Second)
		if len(changed) > 0 || b.Snapshot().Seq <= seq {
			t.Error("a listener that stopped is still told, or there are no snapshots any more")
		}
	})
}

// faulty panics in some reads.
type faulty struct{ *trade.Client }

func (faulty) Funds(context.Context) trade.Funds { panic("no funds") }

func (faulty) Search(context.Context, string, string) ([]market.Instrument, error) {
	panic("no search")
}

// A bug in one read costs that section and nothing else.
func TestPanic(t *testing.T) {
	onDesk(t, func(_ *fakeoa.Server, cfg *Config) {
		client := faulty{cfg.Gateway.(*trade.Client)}
		cfg.Gateway, cfg.Records = client, client
		cfg.OnPrice = func(market.Ref, decimal.Decimal, time.Time) { panic("no price") }
	}, func(b *bench) {
		b.Watch(Needs{Topics: TopicFunds | TopicOrders, Prices: []market.Ref{fakeoa.Call}})
		b.Search("abc")
		b.server.Move(fakeoa.Call, "100")
		s := b.after(5 * time.Second)
		if s.Funds.Problem == "" || !s.Funds.At.IsZero() || s.Search.Problem == "" || s.Search.Busy {
			t.Errorf("got funds %+v and search %+v", s.Funds, s.Search)
		}
		if s.Orders.At.IsZero() || s.Server.Mode != trade.ModeLive || s.At.Sub(s.Positions.At) > 4*time.Second {
			t.Errorf("the rest stands still: orders %+v, server %+v", s.Orders, s.Server)
		}
	})
}

// relisted is a server whose list of contracts changes.
type relisted struct {
	*trade.Client
	lot  atomic.Int32 // of every contract
	gone atomic.Bool  // the list is being loaded
}

func (r *relisted) Instrument(ctx context.Context, ref market.Ref) (market.Instrument, error) {
	in, err := r.Client.Instrument(ctx, ref)
	if r.gone.Load() {
		return market.Instrument{}, &trade.ReadError{Failure: trade.FailureNotFound, Message: "Symbol not found"}
	}
	in.LotSize = decimal.NewFromInt32(r.lot.Load())
	return in, err //nolint:wrapcheck // it stands for the client
}

// A lot size changes with the list of contracts that the server loads in the morning. A
// terminal that was open all night must not trade by the old one.
func TestDetailsOfANewList(t *testing.T) {
	list := &relisted{}
	list.lot.Store(65)
	onList := func(t *testing.T, at time.Duration, test func(b *bench)) {
		t.Helper()
		onDesk(t, func(s *fakeoa.Server, cfg *Config) {
			s.Behave(func(b *fakeoa.Behavior) { b.Sessions = hoursOf(9*time.Hour, 15*time.Hour) })
			list.Client = cfg.Gateway.(*trade.Client)
			cfg.Gateway = list
			time.Sleep(at)
		}, func(b *bench) {
			b.Watch(Needs{Details: []market.Ref{fakeoa.Call}})
			test(b)
		})
	}
	lot := func(b *bench, after time.Duration, want int64) {
		t.Helper()
		s := b.after(after)
		if got := s.Instruments[fakeoa.Call].LotSize; !got.Equal(decimal.NewFromInt(want)) || s.Unknown[fakeoa.Call] != "" {
			t.Errorf("at %s a lot is %v, want %d, unknown %q", s.At.UTC().Format(time.TimeOnly), got, want, s.Unknown[fakeoa.Call])
		}
	}

	onList(t, 8*time.Hour+35*time.Minute, func(b *bench) {
		lot(b, 5*time.Minute, 65)
		list.lot.Store(75)
		lot(b, 4*time.Minute, 65)
		lot(b, 2*time.Minute, 75) // some minutes before the market opens
		if n := b.during(30*time.Minute, "/symbol"); n != 0 {
			t.Errorf("they were read %d times more on the same day", n)
		}
	})

	// Who logs in to the broker and starts the terminal at once is before the server.
	onList(t, 10*time.Hour, func(b *bench) {
		lot(b, time.Second, 75)
		list.lot.Store(20)
		lot(b, listLoads+time.Second, 20)
	})

	// The broker ends every login in the night, and a new one makes the server load.
	onList(t, 10*time.Hour, func(b *bench) {
		lot(b, 5*time.Minute, 20)
		b.server.Refuse("/positionbook", http.StatusForbidden, invalidKey)
		b.server.Refuse("/analyzer", http.StatusForbidden, invalidKey)
		b.server.Refuse("/ping", http.StatusForbidden, invalidKey)
		if s := b.after(2 * time.Minute); s.Server.Reach != Refused {
			t.Fatalf("got %+v", s.Server)
		}
		for _, path := range []string{"/positionbook", "/analyzer", "/ping"} {
			b.server.Refuse(path, 0, "")
		}
		b.Refresh(TopicPositions)
		list.lot.Store(30)
		list.gone.Store(true)
		lot(b, listLoads+20*time.Second, 20) // the old one stays while the server knows none
		list.gone.Store(false)
		lot(b, loadingRetry, 30)

		// One that has gone for good does not stay for long.
		list.gone.Store(true)
		b.Desk.(*desk).call(func(c *calls) { c.change = append(c.change, func(c *core) { c.loginAt = c.now }) })
		if s := b.after(listLoads + (loadingTries+1)*loadingRetry); s.Unknown[fakeoa.Call] == "" || len(s.Instruments) != 0 {
			t.Errorf("a contract that is not listed any more is still %v", s.Instruments)
		}
	})
}
