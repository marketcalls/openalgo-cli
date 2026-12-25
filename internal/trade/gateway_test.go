package trade_test

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

func dec(text string) decimal.Decimal { return decimal.RequireFromString(text) }

// withServer runs a test with a server and a gateway on a fake clock.
func withServer(t *testing.T, test func(t *testing.T, s *fakeoa.Server, g trade.Gateway)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		server := fakeoa.New(fakeoa.Config{})
		defer server.Close()
		test(t, server, trade.New(trade.Config{BaseURL: server.BaseURL(), APIKey: fakeoa.Key, Strategy: "test", Dial: server.Dial}))
	})
}

func buy(quantity string) trade.MarketOrder {
	return trade.MarketOrder{Ref: fakeoa.Call, Product: market.ProductNRML, Side: trade.Buy, Quantity: dec(quantity), Mode: trade.ModeLive}
}

var closeCall = trade.FullClose{Ref: fakeoa.Call, Product: market.ProductNRML, Side: trade.Sell, Mode: trade.ModeLive}

func TestTimeLimits(t *testing.T) {
	ctx := context.Background()
	date := market.Date{Year: 2026, Month: time.December, Day: 29}
	quick, heavy, chain := 10*time.Second, 30*time.Second, 90*time.Second
	tests := []struct {
		path string
		want time.Duration
		call func(g trade.Gateway) error
	}{
		{"/analyzer", quick, func(g trade.Gateway) error { _, err := g.Mode(ctx); return err }},
		{"/ping", quick, func(g trade.Gateway) error { _, err := g.Broker(ctx); return err }},
		{"/quotes", quick, func(g trade.Gateway) error { _, err := g.Quote(ctx, fakeoa.Call); return err }},
		{"/multiquotes", quick, func(g trade.Gateway) error { _, err := g.Quotes(ctx, []market.Ref{fakeoa.Call}); return err }},
		{"/depth", quick, func(g trade.Gateway) error { _, err := g.Depth(ctx, fakeoa.Call); return err }},
		{"/positionbook", quick, func(g trade.Gateway) error { return g.Positions(ctx).Err }},
		{"/orderstatus", quick, func(g trade.Gateway) error { return g.OrderStatus(ctx, "1").Err }},
		{"/orderbook", heavy, func(g trade.Gateway) error { return g.OrderBook(ctx).Err }},
		{"/tradebook", heavy, func(g trade.Gateway) error { return g.TradeBook(ctx).Err }},
		{"/search", heavy, func(g trade.Gateway) error { _, err := g.Search(ctx, "NIFTY", ""); return err }},
		{"/symbol", quick, func(g trade.Gateway) error { _, err := g.Instrument(ctx, fakeoa.Call); return err }},
		{"/market/timings", quick, func(g trade.Gateway) error { _, err := g.Timings(ctx, date); return err }},
		{"/intervals", quick, func(g trade.Gateway) error { _, err := g.Intervals(ctx); return err }},
		{"/history", heavy, func(g trade.Gateway) error {
			_, err := g.History(ctx, trade.HistoryRequest{Ref: fakeoa.Call, Interval: market.Interval{Code: "1m", Length: time.Minute}, From: date, To: date})
			return err
		}},
		{"/expiry", quick, func(g trade.Gateway) error {
			_, err := g.Expiries(ctx, market.Ref{Exchange: "NFO", Symbol: "NIFTY"}, market.KindOption)
			return err
		}},
		{"/optionchain", chain, func(g trade.Gateway) error {
			_, err := g.OptionChain(ctx, trade.ChainRequest{Underlying: "NIFTY", Exchange: "NFO", Expiry: date})
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			withServer(t, func(t *testing.T, s *fakeoa.Server, g trade.Gateway) {
				s.Inject(tt.path, fakeoa.Slow(5*time.Minute))
				started := time.Now()
				err := tt.call(g)
				if took := time.Since(started); took != tt.want {
					t.Errorf("gave up after %v, want %v", took, tt.want)
				}
				if failure := trade.FailureOf(err); failure != trade.FailureUnreachable {
					t.Errorf("got %v, which is failure %v", err, failure)
				}
				if n := len(s.Requests(tt.path)); n != 1 {
					t.Errorf("sent %d requests", n)
				}
			})
		})
	}
}

// An order gives up after 35 seconds, and what it then says must be true.
func TestOrdersThatTakeTooLong(t *testing.T) {
	calls := map[string]func(ctx context.Context, g trade.Gateway) trade.OrderResult{
		"/placeorder":      func(ctx context.Context, g trade.Gateway) trade.OrderResult { return g.PlaceMarket(ctx, buy("65")) },
		"/placesmartorder": func(ctx context.Context, g trade.Gateway) trade.OrderResult { return g.CloseFull(ctx, closeCall) },
		"/cancelorder": func(ctx context.Context, g trade.Gateway) trade.OrderResult {
			return g.Cancel(ctx, trade.CancelOrder{OrderID: "1", Mode: trade.ModeLive})
		},
	}
	for path, call := range calls {
		t.Run(path, func(t *testing.T) {
			withServer(t, func(t *testing.T, s *fakeoa.Server, g trade.Gateway) {
				s.Inject(path, fakeoa.Slow(5*time.Minute))
				started := time.Now()
				got := call(t.Context(), g)
				if got.Outcome != trade.OutcomeUnknown || got.Message == "" || time.Since(started) != 35*time.Second {
					t.Errorf("after %v: %+v", time.Since(started), got)
				}
			})
			withServer(t, func(t *testing.T, s *fakeoa.Server, g trade.Gateway) {
				s.Inject(path, fakeoa.Slow(5*time.Minute))
				ctx, stop := context.WithTimeout(t.Context(), time.Second)
				defer stop()
				if got := call(ctx, g); got.Outcome != trade.OutcomeUnknown || got.Message == "" {
					t.Errorf("stopped by its owner after it was sent: %+v", got)
				}
			})
		})
	}
}

// A whole trade, with the replies and reads the engine will see.
func TestRoundTrip(t *testing.T) {
	for _, mode := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		t.Run(string(mode), func(t *testing.T) {
			withServer(t, func(t *testing.T, s *fakeoa.Server, g trade.Gateway) {
				s.SetMode(mode)
				order, full := buy("65"), closeCall
				order.Mode, full.Mode = mode, mode

				entry := g.PlaceMarket(t.Context(), order)
				if entry.Outcome != trade.OutcomeAccepted || entry.Mode != mode || entry.OrderID == "" {
					t.Fatalf("entry: %+v", entry)
				}
				time.Sleep(2 * time.Second)
				read := g.OrderStatus(t.Context(), entry.OrderID).In(mode)
				if read.Reading != trade.Reported || read.Order.Status != trade.OrderComplete || !read.Order.AveragePrice.IsPositive() {
					t.Errorf("order: %+v", read)
				}
				held := g.Positions(t.Context()).Find(mode, fakeoa.Call, market.ProductNRML)
				if held.Reading != trade.Reported || !held.Position.Quantity.Decimal.Equal(dec("65")) {
					t.Errorf("position: %+v", held)
				}
				if exit := g.CloseFull(t.Context(), full); exit.Outcome != trade.OutcomeAccepted || exit.OrderID == "" {
					t.Errorf("close: %+v", exit)
				}
				time.Sleep(2 * time.Second)
				if again := g.CloseFull(t.Context(), full); again.Outcome != trade.OutcomeNothingToClose {
					t.Errorf("close when flat: %+v", again)
				}
				if left := s.Positions(mode); len(left) != 0 {
					t.Errorf("still holds %+v", left)
				}
			})
		})
	}
}

// The mode was changed in the dashboard. Nothing may look like a success.
func TestTheOtherMode(t *testing.T) {
	withServer(t, func(t *testing.T, s *fakeoa.Server, g trade.Gateway) {
		s.SetMode(trade.ModeSandbox)
		if got := g.PlaceMarket(t.Context(), buy("65")); got.Outcome != trade.OutcomeWrongMode || got.Mode != trade.ModeSandbox || got.OrderID == "" {
			t.Errorf("got %+v", got)
		}
		if held := g.Positions(t.Context()).Find(trade.ModeLive, fakeoa.Call, market.ProductNRML); held.Err == nil {
			t.Errorf("a sandbox book answered for live: %+v", held)
		}
	})
}
