package trade_test

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// withTickets runs a test with a server and its order calls on a fake clock.
func withTickets(t *testing.T, test func(t *testing.T, s *fakeoa.Server, c trade.Tickets)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		server := fakeoa.New(fakeoa.Config{})
		defer server.Close()
		test(t, server, trade.New(trade.Config{BaseURL: server.BaseURL(), APIKey: fakeoa.Key, Strategy: "test", Dial: server.Dial}))
	})
}

func order(ref market.Ref, side trade.Side, quantity string) trade.NewOrder {
	return trade.NewOrder{Ref: ref, Product: market.ProductNRML, Side: side, PriceType: trade.PriceMarket, Quantity: dec(quantity), Mode: trade.ModeLive}
}

func limit(o trade.NewOrder, price string) trade.NewOrder {
	o.PriceType, o.Price = trade.PriceLimit, dec(price)
	return o
}

func standing(limit string) trade.NewGTT {
	return trade.NewGTT{
		Ref: fakeoa.Call, Kind: trade.GTTSingle, Product: market.ProductNRML, Side: trade.Sell, Quantity: dec("65"), PriceType: trade.PriceLimit,
		Below: trade.GTTTrigger{Trigger: dec("80"), Limit: dec(limit)}, Mode: trade.ModeLive,
	}
}

// A request stays open as long as the server may still act on it, and what it says
// after that must be true.
func TestTicketsThatTakeTooLong(t *testing.T) {
	single, group := 35*time.Second, 60*time.Second
	calls := []struct {
		path string
		want time.Duration
		send func(ctx context.Context, c trade.Tickets) trade.OrderResult
	}{
		{"/placeorder", single, func(ctx context.Context, c trade.Tickets) trade.OrderResult {
			return c.Place(ctx, order(fakeoa.Call, trade.Buy, "65")).OrderResult
		}},
		{"/modifyorder", single, func(ctx context.Context, c trade.Tickets) trade.OrderResult {
			return c.Modify(ctx, trade.ModifyOrder{ID: "1", NewOrder: order(fakeoa.Call, trade.Buy, "65")}).OrderResult
		}},
		{"/placesmartorder", single, func(ctx context.Context, c trade.Tickets) trade.OrderResult {
			return c.ClosePosition(ctx, closeCall).OrderResult
		}},
		{"/placegttorder", single, func(ctx context.Context, c trade.Tickets) trade.OrderResult {
			return c.PlaceGTT(ctx, standing("79")).OrderResult
		}},
		{"/modifygttorder", single, func(ctx context.Context, c trade.Tickets) trade.OrderResult {
			return c.ModifyGTT(ctx, "1", standing("79")).OrderResult
		}},
		{"/cancelgttorder", single, func(ctx context.Context, c trade.Tickets) trade.OrderResult {
			return c.CancelGTT(ctx, trade.CancelOrder{OrderID: "1", Mode: trade.ModeLive}).OrderResult
		}},
		{"/basketorder", group, func(ctx context.Context, c trade.Tickets) trade.OrderResult {
			return c.PlaceBasket(ctx, trade.Basket{Legs: []trade.NewOrder{order(fakeoa.Call, trade.Buy, "65")}, Mode: trade.ModeLive}).OrderResult
		}},
		{"/splitorder", group, func(ctx context.Context, c trade.Tickets) trade.OrderResult {
			return c.PlaceSplit(ctx, trade.Split{NewOrder: order(fakeoa.Call, trade.Buy, "130"), Piece: dec("65")}).OrderResult
		}},
		{"/strategy/start", group, func(ctx context.Context, c trade.Tickets) trade.OrderResult {
			return c.StartStrategy(ctx, 7, trade.RunSandbox).OrderResult
		}},
		{"/strategy/stop", group, func(ctx context.Context, c trade.Tickets) trade.OrderResult {
			return c.StopStrategy(ctx, 7).OrderResult
		}},
	}
	for _, call := range calls {
		t.Run(call.path, func(t *testing.T) {
			withTickets(t, func(t *testing.T, s *fakeoa.Server, c trade.Tickets) {
				s.Inject(call.path, fakeoa.Slow(5*time.Minute))
				started := time.Now()
				got := call.send(t.Context(), c)
				if got.Outcome != trade.OutcomeUnknown || got.Message == "" || time.Since(started) != call.want {
					t.Errorf("after %v: %+v", time.Since(started), got)
				}
				if n := len(s.Requests(call.path)); n != 1 {
					t.Errorf("sent %d requests", n)
				}
			})
		})
	}
}

// Every call against the server as it answers when all is well.
func TestTicketsRoundTrip(t *testing.T) {
	for _, mode := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		t.Run(string(mode), func(t *testing.T) {
			withTickets(t, func(t *testing.T, s *fakeoa.Server, c trade.Tickets) {
				s.SetMode(mode)
				ctx := t.Context()
				in := func(o trade.NewOrder) trade.NewOrder { o.Mode = mode; return o }
				accepted := func(what string, got trade.OrderResult) {
					t.Helper()
					if got.Outcome != trade.OutcomeAccepted || got.Mode != mode {
						t.Errorf("%s: %+v", what, got)
					}
				}

				rests := in(limit(order(fakeoa.Call, trade.Buy, "65"), "90"))
				placed := c.Place(ctx, rests)
				accepted("place", placed.OrderResult)
				rests.Price = dec("91")
				accepted("modify", c.Modify(ctx, trade.ModifyOrder{ID: placed.OrderID, NewOrder: rests}).OrderResult)
				accepted("cancel", c.Cancel(ctx, trade.CancelOrder{OrderID: placed.OrderID, Mode: mode}))

				basket := c.PlaceBasket(ctx, trade.Basket{Mode: mode, Legs: []trade.NewOrder{in(order(fakeoa.Call, trade.Sell, "65")), in(order(fakeoa.Put, trade.Buy, "130"))}})
				accepted("basket", basket.OrderResult)
				split := c.PlaceSplit(ctx, trade.Split{NewOrder: in(order(fakeoa.Put, trade.Buy, "195")), Piece: dec("130")})
				accepted("split", split.OrderResult)
				known := map[string]trade.Order{}
				for _, o := range s.Orders(mode) {
					known[o.ID] = o.Order
				}
				for _, leg := range append(basket.Legs, split.Legs...) {
					if o := known[leg.OrderID]; leg.Outcome != trade.OutcomeAccepted || o.Ref != leg.Ref || !o.Quantity.Equal(leg.Quantity) {
						t.Errorf("the answer %+v belongs to the order %+v", leg, o)
					}
				}

				full := closeCall
				full.Ref, full.Mode = fakeoa.Put, mode
				accepted("close", c.ClosePosition(ctx, full).OrderResult)
				if held := s.Position(mode, fakeoa.Put, market.ProductNRML); !held.Quantity.IsZero() {
					t.Errorf("still holds %+v", held)
				}
				time.Sleep(2 * time.Second)
				if again := c.ClosePosition(ctx, full); again.Outcome != trade.OutcomeNothingToClose {
					t.Errorf("close when flat: %+v", again)
				}

				gtt := standing("79")
				gtt.Mode = mode
				left := c.PlaceGTT(ctx, gtt)
				accepted("place a standing order", left.OrderResult)
				gtt.Below.Limit = dec("78")
				accepted("modify a standing order", c.ModifyGTT(ctx, left.OrderID, gtt).OrderResult)
				accepted("cancel a standing order", c.CancelGTT(ctx, trade.CancelOrder{OrderID: left.OrderID, Mode: mode}).OrderResult)

				if margin, err := c.Margin(ctx, []trade.NewOrder{rests, in(order(fakeoa.Put, trade.Buy, "65"))}); err != nil || !margin.Required.Valid {
					t.Errorf("margin: %+v, %v", margin, err)
				}
				if charges, err := c.Charges(ctx, rests, rests.Price); err != nil || !charges.Total.Decimal.IsPositive() {
					t.Errorf("charges: %+v, %v", charges, err)
				}
			})
		})
	}
}

// A run has its own mode, whatever that of the server is.
func TestStrategyRoundTrip(t *testing.T) {
	withTickets(t, func(t *testing.T, s *fakeoa.Server, c trade.Tickets) {
		s.AddStrategy(trade.Strategy{ID: 7, Name: "one"})
		if got := c.StartStrategy(t.Context(), 7, trade.RunLive); got.Outcome != trade.OutcomeNotSent {
			t.Errorf("a live run without permission: %+v", got)
		}
		started := c.StartStrategy(t.Context(), 7, trade.RunSandbox)
		if started.Outcome != trade.OutcomeAccepted || started.RunID == 0 || started.RunMode != trade.RunSandbox {
			t.Errorf("start: %+v", started)
		}
		if got := c.StopStrategy(t.Context(), 7); got.Outcome != trade.OutcomeAccepted || got.RunID != started.RunID {
			t.Errorf("stop: %+v", got)
		}
		if got := c.StopStrategy(t.Context(), 7); got.Outcome != trade.OutcomeNotSent {
			t.Errorf("a second stop: %+v", got)
		}
	})
}
