package desk

import (
	"context"
	"errors"
	"maps"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// bench is a desk with a server in memory, on a fake clock.
type bench struct {
	*testing.T
	Desk
	server *fakeoa.Server
	client *trade.Client
	wire   *wire
	told   map[market.Ref][]string // the prices that OnPrice got
}

// wire is the network between them.
type wire struct {
	server *fakeoa.Server
	mu     sync.Mutex
	cut    bool
	open   []net.Conn
}

func (w *wire) Dial(ctx context.Context, network, address string) (net.Conn, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cut {
		return nil, errors.New("connection refused")
	}
	conn, err := w.server.Dial(ctx, network, address)
	if err == nil {
		w.open = append(w.open, conn)
	}
	return conn, err
}

// setCut ends every connection and refuses new ones, or lets them through again.
func (w *wire) setCut(cut bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.cut = cut
	for _, conn := range w.open {
		_ = conn.Close()
	}
	w.open = nil
}

// onDesk runs a test. change, when not nil, prepares the server and the config.
func onDesk(t *testing.T, change func(s *fakeoa.Server, cfg *Config), test func(b *bench)) {
	t.Helper()
	onDeskOf(t, nil, change, test)
}

// onDeskOf is onDesk with a server that knows these instruments.
func onDeskOf(t *testing.T, contracts []fakeoa.Contract, change func(s *fakeoa.Server, cfg *Config), test func(b *bench)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		server := fakeoa.New(fakeoa.Config{Contracts: contracts})
		defer server.Close()
		network := &wire{server: server}
		client := trade.New(trade.Config{BaseURL: server.BaseURL(), APIKey: fakeoa.Key, Strategy: "test", Dial: network.Dial})
		b := &bench{T: t, server: server, client: client, wire: network, told: map[market.Ref][]string{}}
		cfg := Config{Gateway: client, Records: client, Pace: NewPacer(), OnPrice: func(ref market.Ref, last decimal.Decimal, _ time.Time) {
			b.told[ref] = append(b.told[ref], last.String())
		}}
		if change != nil {
			change(server, &cfg)
		}
		cfg.Feed = stream.Open(stream.SessionConfig{URL: server.StreamURL(), APIKey: fakeoa.Key, Dial: network.Dial})
		b.Desk = New(cfg)
		ctx, stop := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- b.Desk.Run(ctx) }()
		test(b)
		stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
		_ = cfg.Feed.Close()
	})
}

// after lets time pass and returns what is known then.
func (b *bench) after(d time.Duration) *Snapshot {
	time.Sleep(d)
	synctest.Wait()
	return b.Snapshot()
}

// asked returns how many requests a path got so far.
func (b *bench) asked(path string) int { return len(b.server.Requests(path)) }

// during returns how many requests a path gets while time passes.
func (b *bench) during(d time.Duration, path string) int {
	before := b.asked(path)
	b.after(d)
	return b.asked(path) - before
}

func (b *bench) hold(ref market.Ref, quantity string) {
	side, product := trade.Buy, market.ProductNRML
	if strings.HasPrefix(quantity, "-") {
		side = trade.Sell
	}
	b.server.TradeElsewhere(trade.ModeLive, ref, product, side, strings.TrimPrefix(quantity, "-"))
}

func dec(text string) decimal.Decimal { return decimal.RequireFromString(text) }

func prices(refs ...market.Ref) Needs { return Needs{Prices: refs} }

// candles returns this many of one minute, up to now.
func candles(n int) []market.Candle {
	var all []market.Candle
	for i := range n {
		start := time.Now().Truncate(time.Minute).Add(time.Duration(i-n+1) * time.Minute)
		all = append(all, market.Candle{Start: start, Open: dec("100"), High: dec("101"), Low: dec("99"), Close: dec("100"), Volume: decimal.NewNullDecimal(dec("5"))})
	}
	return all
}

func TestStart(t *testing.T) {
	onDesk(t, nil, func(b *bench) {
		if s := b.Snapshot(); s == nil || s.Server.Reach != Starting || s.Server.Mode != trade.ModeUnknown {
			t.Fatalf("got %+v before the first answer", s)
		}
		s := b.after(time.Second)
		if s.Server.Reach != Up || s.Server.Mode != trade.ModeLive || s.Server.Broker == "" || s.Server.ModeAt.IsZero() {
			t.Errorf("got %+v", s.Server)
		}
		if s.Feed.Status != stream.Connected || s.Feed.Silent || s.Positions.At.IsZero() || s.Positions.SentAt.IsZero() || len(s.Intervals.List) == 0 {
			t.Errorf("got feed %+v, positions %+v and intervals %+v", s.Feed, s.Positions, s.Intervals)
		}
		// Nothing else is on screen.
		b.after(time.Minute)
		for _, path := range []string{"/funds", "/holdings", "/orderbook", "/tradebook", "/gttorderbook", "/strategy/list", "/multiquotes", "/optionchain", "/history", "/search"} {
			if n := b.asked(path); n != 0 {
				t.Errorf("%s was read %d times", path, n)
			}
		}
		if n := b.asked("/positionbook"); n < 18 || n > 22 {
			t.Errorf("the positions were read %d times in a minute", n)
		}
	})
}

func TestBooksOnScreen(t *testing.T) {
	onDesk(t, func(s *fakeoa.Server, _ *Config) {
		s.TradeElsewhere(trade.ModeLive, fakeoa.Call, market.ProductNRML, trade.Buy, "65")
	}, func(b *bench) {
		b.Watch(Needs{Topics: TopicOrders | TopicTrades | TopicFunds | TopicHoldings | TopicGTTs})
		s := b.after(2 * time.Second)
		if len(s.Orders.Rows) != 1 || len(s.Trades.Rows) != 1 || !s.Funds.Funds.Available.Valid || s.Holdings.At.IsZero() || s.GTTs.At.IsZero() {
			t.Fatalf("got orders %+v, trades %+v, funds %+v, holdings %+v and standing orders %+v", s.Orders, s.Trades, s.Funds, s.Holdings, s.GTTs)
		}
		if s.Orders.Mode != trade.ModeLive || s.Trades.Mode != trade.ModeLive || s.GTTs.Mode != trade.ModeLive {
			t.Error("a book does not say which mode it is of")
		}
		if row, ok := s.Orders.Find(s.Orders.Keys[0]); !ok || row.ID != s.Orders.Rows[0].ID {
			t.Errorf("the key leads to %+v", row)
		}
		if n := b.during(time.Minute, "/orderbook"); n < 17 || n > 21 {
			t.Errorf("the orders were read %d times in a minute", n)
		}
		// What left the screen for a moment only costs nothing, and later is not read.
		b.Watch(Needs{})
		b.after(time.Second)
		b.Watch(Needs{Topics: TopicOrders})
		if n := b.during(9*time.Second, "/orderbook"); n < 2 || n > 4 {
			t.Errorf("the orders were read %d times in 9 seconds", n)
		}
		b.Watch(Needs{})
		b.after(linger + time.Second)
		if n := b.during(time.Minute, "/orderbook") + b.during(time.Minute, "/funds"); n != 0 {
			t.Errorf("%d books were read that are not on screen", n)
		}
	})
}

func TestRefresh(t *testing.T) {
	onDesk(t, nil, func(b *bench) {
		b.after(4500 * time.Millisecond) // between two reads
		before := b.asked("/positionbook")
		b.Refresh(TopicPositions | TopicFunds)
		b.Refresh(TopicPositions)
		b.after(50 * time.Millisecond)
		if got := b.asked("/positionbook") - before; got != 1 {
			t.Errorf("the positions were read %d times", got)
		}
		if got := b.asked("/funds"); got != 1 {
			t.Errorf("the funds, which are not on screen, were read %d times", got)
		}
		// Twenty wishes in a moment are two reads at most: what changed while the first
		// was on its way is in the second.
		before = b.asked("/positionbook")
		b.server.Inject("/positionbook", fakeoa.Slow(300*time.Millisecond))
		for range 20 {
			b.Refresh(TopicPositions)
			b.after(10 * time.Millisecond)
		}
		b.after(700 * time.Millisecond)
		if got := b.asked("/positionbook") - before; got < 1 || got > 2 {
			t.Errorf("the positions were read %d times", got)
		}
	})
}

// A wish that comes before the request has left is answered by that one.
func TestSoon(t *testing.T) {
	c := newCore(Config{}, nil)
	j := &job{trip: &trip{}}
	c.soon(j)
	if j.again {
		t.Error("it is read twice for one wish")
	}
	j.trip.sent.Store(1)
	c.soon(j)
	if !j.again {
		t.Error("what changed since it left is not read")
	}
}

// A ticket that opens needs the mode of now and not of three seconds ago.
func TestClosely(t *testing.T) {
	onDesk(t, nil, func(b *bench) {
		b.after(4 * time.Second)
		b.Watch(Needs{Closely: true})
		if s := b.after(100 * time.Millisecond); s.At.Sub(s.Server.ModeAt) > 100*time.Millisecond {
			t.Errorf("the mode is of %v ago", s.At.Sub(s.Server.ModeAt))
		}
		if n := b.during(10*time.Second, "/positionbook"); n < 9 || n > 11 {
			t.Errorf("the positions were read %d times in 10 seconds", n)
		}
	})
}

func TestGuard(t *testing.T) {
	c := New(Config{Pace: NewPacer()}).(*desk).core
	if c.guard(func() { panic("a bug") }) || !c.guard(func() {}) {
		t.Error("a bug is not noticed")
	}
}

func TestOnlyTheScreenIsSubscribed(t *testing.T) {
	onDesk(t, func(s *fakeoa.Server, _ *Config) {
		s.TradeElsewhere(trade.ModeLive, fakeoa.Put, market.ProductNRML, trade.Buy, "65")
	}, func(b *bench) {
		subscribed := func(want map[market.Ref]string) {
			b.Helper()
			if got := b.server.Subscribed(); !maps.Equal(got, want) {
				b.Errorf("subscribed %v, want %v", got, want)
			}
		}
		b.Watch(Needs{Prices: []market.Ref{fakeoa.Call, fakeoa.Stock}, Depth: []market.Ref{fakeoa.Call}, Charts: []ChartKey{{fakeoa.Future, "5m"}}})
		b.after(time.Second)
		all := map[market.Ref]string{fakeoa.Call: "Depth", fakeoa.Stock: "Quote", fakeoa.Future: "Quote", fakeoa.Put: "Quote"}
		subscribed(all)

		b.Watch(prices(fakeoa.Stock))
		b.after(time.Second)
		subscribed(all) // the trader may come back
		b.after(2 * time.Second)
		subscribed(map[market.Ref]string{fakeoa.Stock: "Quote", fakeoa.Put: "Quote"})

		// The profit of what is held is on screen everywhere, and until it is closed.
		b.Watch(Needs{})
		b.after(3 * time.Second)
		subscribed(map[market.Ref]string{fakeoa.Put: "Quote"})
		b.hold(fakeoa.Put, "-65")
		b.after(7 * time.Second)
		subscribed(map[market.Ref]string{})
	})
}

// ---------------------------------------------------------------------------
// Limits
// ---------------------------------------------------------------------------

// Too many requests for prices must never keep the trader from closing a position:
// that needs the position book and the mode.
func TestTooManyRequestsForPrices(t *testing.T) {
	onDesk(t, func(s *fakeoa.Server, _ *Config) {
		for _, path := range []string{"/multiquotes", "/optionchain", "/history", "/expiry"} {
			s.Refuse(path, http.StatusTooManyRequests, "Rate limit exceeded")
		}
		s.Behave(func(b *fakeoa.Behavior) { b.Feed.Silent = true }) // so that quotes are needed
		s.TradeElsewhere(trade.ModeLive, fakeoa.Call, market.ProductNRML, trade.Buy, "65")
	}, func(b *bench) {
		b.Watch(Needs{
			Closely: true, Prices: []market.Ref{fakeoa.Call, fakeoa.Put, fakeoa.Stock}, Charts: []ChartKey{{fakeoa.Future, "5m"}},
			Chain: &ChainNeed{Underlying: market.Ref{Exchange: "NFO", Symbol: "NIFTY"}, Strikes: 5}, Topics: TopicFunds,
		})
		b.after(2 * time.Second)
		for range 60 {
			s := b.after(time.Second)
			if s.Server.Reach != Up || s.Server.Mode != trade.ModeLive || s.At.Sub(s.Server.ModeAt) > 3*time.Second || s.At.Sub(s.Positions.At) > 3*time.Second {
				t.Fatalf("after %v: server %+v, positions of %v", s.At, s.Server, s.Positions.At)
			}
			if !s.Server.SlowedUntil.After(s.At.Add(-20 * time.Second)) {
				t.Fatalf("it does not say that reads wait: %v", s.Server.SlowedUntil)
			}
		}
		if n := b.asked("/multiquotes"); n > 8 {
			t.Errorf("quotes were asked for %d times in a minute of refusals", n)
		}
		if s := b.Snapshot(); s.Charts[ChartKey{fakeoa.Future, "5m"}].Problem == "" || s.Chain.Problem == "" {
			t.Error("the refusals are not shown")
		}

		// It goes on by itself.
		for _, path := range []string{"/multiquotes", "/optionchain", "/history", "/expiry"} {
			b.server.Refuse(path, 0, "")
		}
		s := b.after(90 * time.Second)
		if chart := s.Charts[ChartKey{fakeoa.Future, "5m"}]; chart.Problem != "" || len(chart.Series.Candles) == 0 || len(s.Chain.Rows) == 0 || !s.Server.SlowedUntil.IsZero() {
			t.Errorf("got chart problem %q, %d strikes, slowed until %v", chart.Problem, len(s.Chain.Rows), s.Server.SlowedUntil)
		}
	})
}

// When the position book itself is refused, the server is asked for the mode.
func TestTooManyRequestsForPositions(t *testing.T) {
	onDesk(t, nil, func(b *bench) {
		b.Watch(Needs{Closely: true})
		b.after(2 * time.Second)
		b.server.Refuse("/positionbook", http.StatusTooManyRequests, "Rate limit exceeded")
		b.after(4 * time.Second)
		for range 30 {
			if s := b.after(time.Second); s.Server.Reach != Up || s.Server.Mode != trade.ModeLive || s.At.Sub(s.Server.ModeAt) > 5*time.Second {
				t.Fatalf("at %v the server is %+v", s.At, s.Server)
			}
		}
		if n := b.during(30*time.Second, "/positionbook"); n < 9 || n > 16 {
			t.Errorf("the positions were asked for %d times in 30 seconds", n)
		}
	})
}

// A full screen for ten minutes with prices moving and orders going out stays
// within the budget.
func TestBusySession(t *testing.T) {
	contracts := slices.Concat(fakeoa.Contracts(), fakeoa.Ladder("NIFTY", "NFO", expiry29, "10000", "50", 280), fakeoa.Ladder("NIFTY", "NFO", expiry29, "25050", "50", 100))
	onDeskOf(t, contracts, func(s *fakeoa.Server, _ *Config) {
		s.TradeElsewhere(trade.ModeLive, fakeoa.Call, market.ProductNRML, trade.Buy, "65")
		for _, interval := range []string{"1m", "5m", "D"} { // short ones, to save time
			for _, ref := range []market.Ref{fakeoa.Call, fakeoa.Put, fakeoa.Future, fakeoa.Index} {
				s.SetHistory(ref, interval, candles(3))
			}
		}
	}, func(b *bench) {
		watched := []market.Ref{fakeoa.Call, fakeoa.Put, fakeoa.Stock, fakeoa.Future, fakeoa.Perpetual}
		screens := []Needs{
			{Prices: watched, Depth: watched[:1], Topics: TopicOrders | TopicTrades | TopicFunds, Closely: true},
			{Prices: watched, Charts: []ChartKey{{fakeoa.Call, "1m"}, {fakeoa.Put, "1m"}, {fakeoa.Future, "5m"}, {fakeoa.Index, "D"}}, Topics: TopicGTTs | TopicHoldings},
			{Prices: watched, Chain: every, Topics: TopicStrategies},
		}
		start, scrolled := time.Now(), 0
		for second := range 600 {
			// The third screen has every strike, and is scrolled half of the time.
			screen := screens[second/20%len(screens)]
			if screen.Chain != nil && second%20 < 10 {
				rows := b.Snapshot().Chain
				if rows != nil && len(rows.Rows) > 300 {
					for _, row := range rows.Rows[9*(second%20) : 9*(second%20)+36] {
						screen.Prices = append(slices.Clip(screen.Prices), row.Call.Instrument.Ref, row.Put.Instrument.Ref)
					}
					scrolled++
				}
				b.Watch(screen)
			}
			if second%20 == 0 {
				b.Watch(screen)
			}
			if second%7 == 0 {
				b.Refresh(TopicOrders | TopicPositions | TopicFunds)
			}
			for i, ref := range watched {
				b.server.Move(ref, decimal.NewFromInt(int64(100+(second+i)%10)).String())
			}
			b.after(time.Second)
		}
		requests := b.server.Requests("")
		if most := int(time.Since(start).Seconds()) * ReadsPerSecond; len(requests) > most+ReadBurst {
			t.Errorf("%d requests in ten minutes, more than %d", len(requests), most)
		}
		for i := range requests {
			end := i
			for end < len(requests) && requests[end].At.Sub(requests[i].At) < time.Second {
				end++
			}
			if n := end - i; n > ReadBurst+ReadsPerSecond {
				t.Fatalf("%d requests in one second", n)
			}
		}
		if scrolled < 60 || b.asked("/optionchain") > 80 || b.asked("/search") > 2 {
			t.Errorf("scrolled for %d seconds, %d reads of the chain and %d of the list", scrolled, b.asked("/optionchain"), b.asked("/search"))
		}
		t.Logf("%d requests in ten minutes, %d for quotes, %d for chains, %d searches", len(requests), b.asked("/multiquotes"), b.asked("/optionchain"), b.asked("/search"))
	})
}
