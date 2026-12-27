package desk

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// computer is one whose clock somebody can set back. Everything that is read on it
// carries its time.
type computer struct {
	*trade.Client
	started time.Time
	back    atomic.Int64
}

func (c *computer) set(back time.Duration) { c.back.Store(int64(back)) }

func (c *computer) shown(t time.Time) time.Time {
	return t.Round(0).Add(-time.Duration(c.back.Load()))
}

// stamp gives an answer the times that the clock showed when it was asked for and when
// it came. Somebody can have set the clock in between.
func (c *computer) stamp(asked time.Time, sentAt, at *time.Time) { *sentAt, *at = asked, c.shown(*at) }

func (c *computer) clock() (time.Time, time.Duration) {
	now := time.Now()
	return c.shown(now), now.Sub(c.started)
}

func (c *computer) Positions(ctx context.Context) trade.PositionBook {
	asked := c.shown(time.Now())
	b := c.Client.Positions(ctx)
	c.stamp(asked, &b.SentAt, &b.At)
	return b
}

func (c *computer) OrderRows(ctx context.Context) trade.OrderRows {
	asked := c.shown(time.Now())
	b := c.Client.OrderRows(ctx)
	c.stamp(asked, &b.SentAt, &b.At)
	return b
}

// An hour that comes twice must not stop the program from reading: the mode that it
// shows would be the one from before.
func TestTheClockIsSetBack(t *testing.T) {
	var c *computer
	onDesk(t, func(s *fakeoa.Server, cfg *Config) {
		s.SetHistory(fakeoa.Call, "1m", candles(30))
		s.TradeElsewhere(trade.ModeLive, fakeoa.Call, market.ProductNRML, trade.Buy, "65")
		c = &computer{Client: cfg.Gateway.(*trade.Client), started: time.Now()}
		cfg.Gateway, cfg.Records, cfg.clock = c, c, c.clock
	}, func(b *bench) {
		key := ChartKey{fakeoa.Call, "1m"}
		b.Watch(Needs{Closely: true, Topics: TopicOrders, Prices: []market.Ref{fakeoa.Call}, Charts: []ChartKey{key}, Chain: every})
		before := b.after(20 * time.Second)
		if before.Server.Mode != trade.ModeLive || len(before.Orders.Rows) != 1 || len(before.Charts[key].Series.Candles) == 0 {
			t.Fatalf("got %+v", before)
		}

		c.set(200 * time.Millisecond) // the clock is only corrected a little
		if s := b.after(2 * time.Second); s.Server.ModeChanges != before.Server.ModeChanges || len(s.Orders.Rows) != 1 {
			t.Errorf("everything was forgotten for a fifth of a second: %+v", s.Server)
		}

		books, history, lists := b.asked("/orderbook"), b.asked("/history"), b.asked("/search")
		b.server.SetMode(trade.ModeSandbox)
		c.set(time.Hour)
		s := b.after(2 * time.Second)
		if s.Server.Mode != trade.ModeSandbox || s.Server.Reach != Up || s.Server.ModeChanges == before.Server.ModeChanges {
			t.Fatalf("got %+v at %v", s.Server, s.At)
		}
		s = b.after(15 * time.Second)
		if b.asked("/orderbook")-books < 4 || b.asked("/history") == history || b.asked("/search") != lists+1 {
			t.Error("the reads stand still")
		}
		for name, at := range map[string]time.Time{
			"the mode": s.Server.ModeAt, "the positions": s.Positions.At, "the orders": s.Orders.At, "the state of the server": s.Server.Since,
			"the price": s.Prices[fakeoa.Call].At, "the chart": s.Charts[key].At, "the strikes": s.Chain.Names.At, "the feed": s.Feed.Since,
		} {
			if age := s.At.Sub(at); age < 0 || age > time.Minute {
				t.Errorf("%s is %v old", name, age)
			}
		}
	})
}

// A mode that no reply has told for a while is not known, whatever else is answered.
func TestAModeThatNobodyTellsAnyMore(t *testing.T) {
	html := func(status int) fakeoa.Fault {
		return fakeoa.Fault{Status: status, Body: "<html>no</html>", Ignore: true}
	}
	every := func(s *fakeoa.Server, fault fakeoa.Fault) {
		for _, path := range []string{"/positionbook", "/orderbook", "/analyzer", "/ping", "/multiquotes", "/instrument", "/market/timings", "/intervals", "/funds"} {
			s.Inject(path, slices.Repeat([]fakeoa.Fault{fault}, 200)...)
		}
	}
	t.Run("OpenAlgo answers with errors only", func(t *testing.T) {
		onDesk(t, nil, func(b *bench) {
			b.Watch(Needs{Topics: TopicOrders})
			before := b.after(5 * time.Second)
			every(b.server, fakeoa.Fault{Status: http.StatusInternalServerError, Body: `{"status":"error","message":"no"}`, Ignore: true})
			s := b.after(UnreachableAfter + 4*time.Second)
			if s.Server.Mode != trade.ModeUnknown || s.Server.Reach != Up || s.Server.ModeChanges != before.Server.ModeChanges+1 {
				t.Errorf("got %+v at %v", s.Server, s.At)
			}
		})
	})
	for _, status := range []int{http.StatusOK, http.StatusForbidden, http.StatusNotFound, http.StatusBadGateway} {
		t.Run("something else answers "+http.StatusText(status), func(t *testing.T) {
			onDesk(t, nil, func(b *bench) {
				b.Watch(Needs{Topics: TopicOrders})
				b.after(5 * time.Second)
				every(b.server, html(status))
				s := b.after(UnreachableAfter + 6*time.Second)
				if s.Server.Mode != trade.ModeUnknown || s.Server.Reach != Down || !strings.Contains(s.Server.Message, http.StatusText(status)) {
					t.Errorf("got %+v at %v", s.Server, s.At)
				}
			})
		})
	}
	t.Run("one call has a page of its own", func(t *testing.T) {
		onDesk(t, nil, func(b *bench) {
			b.server.Inject("/positionbook", slices.Repeat([]fakeoa.Fault{html(http.StatusInternalServerError)}, 200)...)
			for range 30 {
				s := b.after(time.Second)
				if s.At.Sub(s.Server.Since) > 8*time.Second && (s.Server.Mode != trade.ModeLive || s.Server.Reach != Up) {
					t.Fatalf("got %+v at %v", s.Server, s.At)
				}
			}
		})
	})
	t.Run("only the position book is slow", func(t *testing.T) {
		onDesk(t, nil, func(b *bench) {
			b.Watch(Needs{Topics: TopicOrders})
			b.server.Refuse("/orderbook", http.StatusInternalServerError, "no")
			b.after(5 * time.Second)
			b.server.Inject("/positionbook", slices.Repeat([]fakeoa.Fault{fakeoa.Slow(9 * time.Second)}, 20)...)
			for range 60 {
				if s := b.after(time.Second); s.Server.Mode != trade.ModeLive {
					t.Fatalf("got %+v at %v", s.Server, s.At)
				}
			}
		})
	})
}

// While no book of the account is on screen, only the position book tells the mode. It
// must not run out between two answers that take a while: that ends an open review, and
// a position cannot be closed at that moment.
func TestASlowPositionBookKeepsTheMode(t *testing.T) {
	for _, closely := range []bool{false, true} {
		for _, slow := range []time.Duration{700, 1600, 1900, 2500, 3000, 4000, 4900, 6500, 7900, 9000} {
			t.Run((slow * time.Millisecond).String(), func(t *testing.T) {
				onDesk(t, nil, func(b *bench) {
					b.server.Inject("/positionbook", slices.Repeat([]fakeoa.Fault{fakeoa.Slow(slow * time.Millisecond)}, 200)...)
					b.Watch(Needs{Closely: closely})
					before := b.after(20 * time.Second).Server
					after := b.after(time.Minute).Server
					if after.ModeChanges != before.ModeChanges || after.Mode != trade.ModeLive {
						t.Errorf("the mode changed %d times in a minute and is %q", after.ModeChanges-before.ModeChanges, after.Mode)
					}
				})
			})
		}
	}
}

// written is a log that a test can read.
type written struct {
	mu sync.Mutex
	bytes.Buffer
}

func (w *written) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.Buffer.Write(p)
}

// The text of a server can hold figures of the account, which must not end up in a
// file.
func TestTheLogHasNoTextOfTheServer(t *testing.T) {
	log := &written{}
	onDesk(t, func(s *fakeoa.Server, cfg *Config) {
		cfg.Log = slog.New(slog.NewTextHandler(log, nil))
		s.Refuse("/funds", http.StatusInternalServerError, "Available 48123.55, required 91000")
		s.Refuse("/orderbook", http.StatusTooManyRequests, "Limit of client AB1234")
	}, func(b *bench) {
		b.Watch(Needs{Topics: TopicFunds | TopicOrders})
		if s := b.after(5 * time.Second); !strings.Contains(s.Funds.Problem, "48123.55") {
			t.Errorf("the trader does not read the reason: %+v", s.Funds)
		}
		b.wire.setCut(true)
		b.after(10 * time.Second)
	})
	text := log.String()
	for _, secret := range []string{"48123.55", "91000", "AB1234"} {
		if strings.Contains(text, secret) {
			t.Errorf("the log has %s:\n%s", secret, text)
		}
	}
	for _, want := range []string{"HTTP 500", "HTTP 429", "no answer", "what=funds"} {
		if !strings.Contains(text, want) {
			t.Errorf("the log does not say %s:\n%s", want, text)
		}
	}
}

// Some brokers send the profit of a position without the price it is from.
func TestProfitWithoutAPrice(t *testing.T) {
	onDesk(t, func(s *fakeoa.Server, _ *Config) {
		s.Behave(func(b *fakeoa.Behavior) { b.Shapes.NoPositionPrice = true })
		s.TradeElsewhere(trade.ModeLive, fakeoa.Call, market.ProductNRML, trade.Buy, "65")
		s.Move(fakeoa.Call, "130")
	}, func(b *bench) {
		b.Watch(prices(fakeoa.Call))
		row := b.after(2 * time.Second).Positions.Rows[0]
		if !row.PnL.Decimal.IsPositive() || row.LastPrice.IsPositive() {
			t.Fatalf("got %+v", row.Position)
		}
		if row.Live || !row.Profit.Valid || !row.Profit.Decimal.Equal(row.PnL.Decimal) {
			t.Errorf("got %v, live %v, want what the server reported: %v", row.Profit, row.Live, row.PnL.Decimal)
		}
	})
}

// Some brokers have the candles of today only for a range that ends today.
func TestChartsHaveTheCandlesOfToday(t *testing.T) {
	onDesk(t, func(s *fakeoa.Server, _ *Config) {
		s.Behave(func(b *fakeoa.Behavior) { b.Shapes.TodayApart = true })
		s.SetHistory(fakeoa.Call, "1m", candles(30))
	}, func(b *bench) {
		key := ChartKey{fakeoa.Call, "1m"}
		b.Watch(Needs{Charts: []ChartKey{key}})
		if got := b.after(3 * time.Second).Charts[key].Series.Candles; len(got) < 30 {
			t.Errorf("got %d candles", len(got))
		}
	})
}

// The last day of a range is one that every broker can answer.
func TestLastDayOfHistory(t *testing.T) {
	now := time.Date(2026, 12, 24, 20, 0, 0, 0, time.UTC)
	for exchange, want := range map[string]string{
		"NSE":     "2026-12-25", // already the next day there
		"CRYPTO":  "2026-12-25", // the server may read the date in a zone that is ahead
		"NOWHERE": "2026-12-25", // nobody knows which day it is there
	} {
		if got := lastDay(exchange, now); got.String() != want {
			t.Errorf("%s: got %s, want %s", exchange, got, want)
		}
	}
	if got := lastDay("NSE", now.Add(-10*time.Hour)); got.String() != "2026-12-24" {
		t.Errorf("NSE: got %s, want today", got)
	}
}

// One broker's failed order book arrives as one empty row. That is no reason to
// believe that the orders are gone.
func TestABlankOrderBook(t *testing.T) {
	onDesk(t, func(s *fakeoa.Server, _ *Config) {
		s.TradeElsewhere(trade.ModeLive, fakeoa.Call, market.ProductNRML, trade.Buy, "65")
	}, func(b *bench) {
		b.Watch(Needs{Topics: TopicOrders})
		b.after(2 * time.Second)
		b.server.Behave(func(b *fakeoa.Behavior) { b.Shapes.BlankOrders = true })
		if s := b.after(5 * time.Second); len(s.Orders.Rows) != 1 || s.Orders.Rows[0].ID == "" || s.Orders.Problem != listedNothing {
			t.Errorf("got %+v", s.Orders)
		}
	})
}
