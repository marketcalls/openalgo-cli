package desk

import (
	"context"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

const everyBook = TopicOrders | TopicTrades | TopicFunds | TopicHoldings | TopicGTTs

// ---------------------------------------------------------------------------
// The mode and the server
// ---------------------------------------------------------------------------

func TestModeChange(t *testing.T) {
	onDesk(t, func(s *fakeoa.Server, _ *Config) {
		s.TradeElsewhere(trade.ModeLive, fakeoa.Call, market.ProductNRML, trade.Buy, "65")
		s.TradeElsewhere(trade.ModeSandbox, fakeoa.Put, market.ProductNRML, trade.Sell, "130")
	}, func(b *bench) {
		b.Watch(Needs{Topics: everyBook})
		before := b.after(2 * time.Second)
		if len(before.Positions.Rows) != 1 || before.Positions.Rows[0].Ref != fakeoa.Call {
			t.Fatalf("got %+v", before.Positions.Rows)
		}
		b.server.SetMode(trade.ModeSandbox)

		// No snapshot on the way may mix the two accounts.
		changed, stop := b.Listen()
		defer stop()
		end := time.After(5 * time.Second)
		for waiting := true; waiting; {
			select {
			case <-changed:
			case <-end:
				waiting = false
			}
			s := b.Snapshot()
			for name, mode := range map[string]trade.Mode{
				"positions": s.Positions.Mode, "orders": s.Orders.Mode, "trades": s.Trades.Mode,
				"standing orders": s.GTTs.Mode, "funds": s.Funds.Funds.Mode, "holdings": s.Holdings.Book.Mode,
			} {
				if mode != trade.ModeUnknown && mode != s.Server.Mode {
					t.Fatalf("the %s are of %s while the server is in %s", name, mode, s.Server.Mode)
				}
			}
			for _, row := range s.Positions.Rows {
				if (row.Ref == fakeoa.Call) != (s.Server.Mode == trade.ModeLive) {
					t.Fatalf("the position in %s is shown in %s mode", row.Symbol, s.Server.Mode)
				}
			}
		}
		s := b.Snapshot()
		if s.Server.Mode != trade.ModeSandbox || s.Server.ModeChanges != before.Server.ModeChanges+1 {
			t.Errorf("got %+v, before %+v", s.Server, before.Server)
		}
		if len(s.Positions.Rows) != 1 || s.Positions.Rows[0].Ref != fakeoa.Put || len(s.Orders.Rows) != 1 || len(s.Trades.Rows) != 1 {
			t.Errorf("got positions %+v, orders %+v and trades %+v", s.Positions.Rows, s.Orders.Rows, s.Trades.Rows)
		}
	})
}

// A reply that was on its way while the mode changed tells what was true before.
func TestLateReplyOfTheOtherMode(t *testing.T) {
	onDesk(t, func(s *fakeoa.Server, _ *Config) {
		s.TradeElsewhere(trade.ModeLive, fakeoa.Call, market.ProductNRML, trade.Buy, "65")
	}, func(b *bench) {
		b.Watch(Needs{Closely: true, Topics: TopicOrders})
		b.after(2500 * time.Millisecond)
		b.server.Inject("/positionbook", fakeoa.Slow(8*time.Second)) // handled in live mode
		b.after(time.Second)
		b.server.SetMode(trade.ModeSandbox)
		s := b.after(5 * time.Second) // the position book is still on its way
		if s.Server.Mode != trade.ModeSandbox || s.Server.Reach != Up || s.At.Sub(s.Server.ModeAt) > 4*time.Second {
			t.Fatalf("got %+v", s.Server)
		}
		changes := s.Server.ModeChanges
		for range 50 {
			s := b.after(100 * time.Millisecond)
			if s.Server.Mode != trade.ModeSandbox || s.Server.ModeChanges != changes || len(s.Positions.Rows) != 0 {
				t.Fatalf("got %+v with positions %+v", s.Server, s.Positions.Rows)
			}
		}
	})
}

func TestReach(t *testing.T) {
	t.Run("the server is gone and comes back", func(t *testing.T) {
		onDesk(t, func(s *fakeoa.Server, _ *Config) {
			s.TradeElsewhere(trade.ModeLive, fakeoa.Call, market.ProductNRML, trade.Buy, "65")
		}, func(b *bench) {
			b.after(4 * time.Second)
			b.server.Refuse("/positionbook", http.StatusInternalServerError, "The broker did not answer")
			s := b.after(30 * time.Second)
			if s.Server.Reach != Up || s.Positions.Problem == "" || len(s.Positions.Rows) != 1 {
				t.Errorf("an error is a reply: got %+v with positions %+v", s.Server, s.Positions)
			}
			b.server.Refuse("/positionbook", 0, "")
			before := b.after(5 * time.Second)

			b.wire.setCut(true)
			b.after(4 * time.Second)
			if s := b.Snapshot(); s.Server.Reach != Up {
				t.Errorf("it is given up too early: %+v", s.Server)
			}
			s = b.after(8 * time.Second)
			if s.Server.Reach != Down || s.Server.Mode != trade.ModeUnknown || s.Server.Message == "" || s.Server.ModeChanges != before.Server.ModeChanges+1 {
				t.Errorf("got %+v", s.Server)
			}
			if len(s.Positions.Rows) != 1 || s.Positions.Problem == "" || s.Positions.Mode != trade.ModeLive {
				t.Errorf("the last known positions are gone: %+v", s.Positions)
			}

			b.wire.setCut(false)
			s = b.after(5 * time.Second)
			if s.Server.Reach != Up || s.Server.Mode != trade.ModeLive || s.Server.Message != "" || s.Positions.Problem != "" {
				t.Errorf("got %+v with positions %+v", s.Server, s.Positions)
			}
		})
	})

	t.Run("a wrong key is not sent often", func(t *testing.T) {
		onDesk(t, func(s *fakeoa.Server, cfg *Config) {
			client := trade.New(trade.Config{BaseURL: s.BaseURL(), APIKey: "wrong", Strategy: "test", Dial: s.Dial})
			cfg.Gateway, cfg.Records = client, client
		}, func(b *bench) {
			b.Watch(Needs{Topics: everyBook, Prices: []market.Ref{fakeoa.Call}, Closely: true})
			s := b.after(time.Second)
			if s.Server.Reach != Refused || s.Server.Message == "" || s.Server.Mode != trade.ModeUnknown {
				t.Fatalf("got %+v", s.Server)
			}
			b.after(10 * time.Minute)
			if n := len(b.server.Requests("")); n > 12 {
				t.Errorf("a wrong key was sent %d times in ten minutes", n)
			}
			before := len(b.server.Requests(""))
			b.Refresh(TopicPositions)
			b.after(time.Second)
			if len(b.server.Requests("")) == before {
				t.Error("the refresh key does not try again")
			}
		})
	})

	t.Run("a refusal of something else is about that only", func(t *testing.T) {
		onDesk(t, nil, func(b *bench) {
			b.server.Refuse("/funds", http.StatusForbidden, "The broker does not allow this")
			b.Watch(Needs{Topics: TopicFunds})
			s := b.after(5 * time.Second)
			if s.Server.Reach != Up || s.Server.Mode != trade.ModeLive || s.Funds.Problem == "" || !s.Funds.At.IsZero() {
				t.Errorf("got %+v and funds %+v", s.Server, s.Funds)
			}
		})
	})
}

// ---------------------------------------------------------------------------
// Empty, failed and not reported
// ---------------------------------------------------------------------------

func TestEmptyAndFailedAreDifferent(t *testing.T) {
	onDesk(t, func(s *fakeoa.Server, _ *Config) {
		s.Refuse("/orderbook", http.StatusInternalServerError, "The broker did not answer")
		s.SetFunds(trade.ModeLive, nil)
	}, func(b *bench) {
		b.Watch(Needs{Topics: everyBook})
		s := b.after(2 * time.Second)
		if s.Trades.At.IsZero() || s.Trades.Problem != "" || len(s.Trades.Rows) != 0 {
			t.Errorf("no trades are a good answer: %+v", s.Trades)
		}
		if !s.Orders.At.IsZero() || s.Orders.Problem == "" || s.Orders.Busy {
			t.Errorf("a failed read is no answer: %+v", s.Orders)
		}
		if !s.Funds.At.IsZero() || s.Funds.Problem == "" {
			t.Errorf("a success without a figure is no answer: %+v", s.Funds)
		}

		b.server.Refuse("/orderbook", 0, "")
		b.hold(fakeoa.Call, "65")
		s = b.after(5 * time.Second)
		if len(s.Orders.Rows) != 1 || s.Orders.Problem != "" {
			t.Fatalf("got %+v", s.Orders)
		}
		at := s.Orders.At
		b.server.Refuse("/orderbook", http.StatusInternalServerError, "The broker did not answer")
		s = b.after(10 * time.Second)
		if len(s.Orders.Rows) != 1 || s.Orders.Problem == "" || s.Orders.At.Before(at) || s.At.Sub(s.Orders.At) < 5*time.Second {
			t.Errorf("a failed read changes the age or the rows: %+v at %v", s.Orders, s.At)
		}
	})
}

// Some brokers answer a read that failed with an empty book. The trader must not
// think that the position is gone.
func TestPositionThatIsNotListed(t *testing.T) {
	onDesk(t, func(s *fakeoa.Server, _ *Config) {
		s.TradeElsewhere(trade.ModeLive, fakeoa.Call, market.ProductNRML, trade.Buy, "65")
		s.TradeElsewhere(trade.ModeLive, fakeoa.Stock, market.ProductMIS, trade.Buy, "10")
	}, func(b *bench) {
		before := b.after(15 * time.Second)
		b.server.Behave(func(b *fakeoa.Behavior) { b.EmptyBook = true })
		for range 9 {
			s := b.after(time.Second)
			if len(s.Positions.Rows) != 2 {
				t.Fatalf("got %+v", s.Positions)
			}
			if row, there := s.Positions.Find(before.Positions.Rows[0].Key); !there || row.Ref != before.Positions.Rows[0].Ref {
				t.Fatalf("the key does not lead to the row any more: %+v", row)
			}
		}
		if s := b.Snapshot(); s.Positions.Problem == "" || s.Positions.Rows[0].Problem == "" || s.Positions.Rows[0].Live {
			t.Errorf("nothing says that they were not listed: %+v", s.Positions)
		}

		b.server.Behave(func(b *fakeoa.Behavior) { b.EmptyBook = false })
		if s := b.after(4 * time.Second); s.Positions.Problem != "" || s.Positions.Rows[0].Problem != "" {
			t.Errorf("they are listed again: %+v", s.Positions)
		}

		b.server.Behave(func(b *fakeoa.Behavior) { b.EmptyBook = true })
		if s := b.after(20 * time.Second); len(s.Positions.Rows) != 0 || s.Positions.Problem != "" {
			t.Errorf("the server says it for 20 seconds: %+v", s.Positions)
		}
	})
}

// A position that an order closed is gone at once, also where the broker does not
// list it any more.
func TestPositionThatWasClosed(t *testing.T) {
	onDesk(t, func(s *fakeoa.Server, _ *Config) {
		s.Behave(func(b *fakeoa.Behavior) { b.HideFlatRows = true })
		s.TradeElsewhere(trade.ModeLive, fakeoa.Call, market.ProductNRML, trade.Buy, "65")
	}, func(b *bench) {
		if s := b.after(4 * time.Second); len(s.Positions.Rows) != 1 {
			t.Fatalf("got %+v", s.Positions)
		}
		b.hold(fakeoa.Call, "-65")
		if s := b.after(time.Second); len(s.Positions.Rows) != 0 || s.Positions.Problem != "" {
			t.Errorf("got %+v", s.Positions)
		}
	})
}

func TestOrderBookThatComesBackEmpty(t *testing.T) {
	onDesk(t, func(s *fakeoa.Server, _ *Config) {
		s.TradeElsewhere(trade.ModeLive, fakeoa.Call, market.ProductNRML, trade.Buy, "65")
	}, func(b *bench) {
		b.Watch(Needs{Topics: TopicOrders})
		b.after(2 * time.Second)
		good := `{"status":"success","mode":"live","data":{"orders":[],"statistics":{}}}`
		b.server.Inject("/orderbook", slices.Repeat([]fakeoa.Fault{{Status: http.StatusOK, Body: good}}, 100)...)
		s := b.after(5 * time.Second)
		if len(s.Orders.Rows) != 1 || s.Orders.Problem == "" || s.At.Sub(s.Orders.At) < 4*time.Second {
			t.Errorf("got %+v at %v", s.Orders, s.At)
		}
		if s := b.after(15 * time.Second); len(s.Orders.Rows) != 0 || s.Orders.Problem != "" || s.At.Sub(s.Orders.At) > 4*time.Second {
			t.Errorf("got %+v at %v", s.Orders, s.At)
		}
	})
}

// Holdings are read once a minute, but an empty answer is checked soon.
func TestHoldingsThatAreSold(t *testing.T) {
	onDesk(t, func(s *fakeoa.Server, _ *Config) {
		s.SetHoldings(trade.ModeLive, trade.Holding{Ref: fakeoa.Stock, Product: market.ProductCNC, Quantity: decimal.NewNullDecimal(dec("5"))})
	}, func(b *bench) {
		b.Watch(Needs{Topics: TopicHoldings})
		if s := b.after(5 * time.Second); len(s.Holdings.Book.Rows) != 1 {
			t.Fatalf("got %+v", s.Holdings)
		}
		b.server.SetHoldings(trade.ModeLive)
		b.Refresh(TopicHoldings)
		if s := b.after(2 * time.Second); len(s.Holdings.Book.Rows) != 1 || s.Holdings.Problem == "" {
			t.Errorf("got %+v", s.Holdings)
		}
		if s := b.after(18 * time.Second); len(s.Holdings.Book.Rows) != 0 || s.Holdings.Problem != "" {
			t.Errorf("got %+v", s.Holdings)
		}
	})
}

func TestStandingOrdersThatTheBrokerDoesNotHave(t *testing.T) {
	onDesk(t, func(s *fakeoa.Server, _ *Config) { s.SetGTTSupport(false) }, func(b *bench) {
		b.Watch(Needs{Topics: TopicGTTs})
		s := b.after(time.Minute)
		if !s.GTTs.Unsupported || b.asked("/gttorderbook") != 1 {
			t.Errorf("got %+v after %d reads", s.GTTs, b.asked("/gttorderbook"))
		}
		// The sandbox has its own.
		b.server.SetMode(trade.ModeSandbox)
		if s := b.after(5 * time.Second); s.GTTs.Unsupported || s.GTTs.At.IsZero() {
			t.Errorf("got %+v in sandbox mode", s.GTTs)
		}
		b.server.SetMode(trade.ModeLive)
		if s := b.after(5 * time.Second); !s.GTTs.Unsupported || s.GTTs.Mode != trade.ModeUnknown {
			t.Errorf("got %+v back in live mode", s.GTTs)
		}
		// An answer about the live broker that comes late says nothing about the sandbox.
		b.server.SetMode(trade.ModeSandbox)
		b.Watch(Needs{Topics: TopicGTTs, Closely: true}) // sees the mode change soon
		b.after(5 * time.Second)
		b.server.Inject("/gttorderbook", fakeoa.Slow(5*time.Second))
		b.server.SetMode(trade.ModeLive)
		b.after(2500 * time.Millisecond) // the live book is on its way
		b.server.SetMode(trade.ModeSandbox)
		if s := b.after(8 * time.Second); s.GTTs.Unsupported || s.GTTs.At.IsZero() {
			t.Errorf("got %+v after a late answer", s.GTTs)
		}
		// Any other failure is not for good.
		b.server.SetGTTSupport(true)
		b.server.SetMode(trade.ModeSandbox)
		b.server.Refuse("/gttorderbook", http.StatusInternalServerError, "The broker did not answer")
		if s := b.after(GTTsEvery + 5*time.Second); s.GTTs.Unsupported || s.GTTs.Problem == "" {
			t.Errorf("got %+v after a failure", s.GTTs)
		}
	})
}

// named is a server whose broker can change.
type named struct {
	*trade.Client
	name atomic.Pointer[string]
}

func (n *named) Broker(context.Context) (string, error) { return *n.name.Load(), nil }

// What the last broker could not do says nothing about the next one.
func TestAnotherBroker(t *testing.T) {
	client := &named{}
	one, two := "one", "two"
	client.name.Store(&one)
	onDesk(t, func(s *fakeoa.Server, cfg *Config) {
		client.Client = cfg.Gateway.(*trade.Client)
		cfg.Gateway = client
		s.SetGTTSupport(false)
	}, func(b *bench) {
		b.Watch(Needs{Topics: TopicGTTs, Details: []market.Ref{fakeoa.Call}, Chain: every})
		b.Search("abc")
		s := b.after(5 * time.Second)
		if s.Server.Broker != "one" || !s.GTTs.Unsupported || s.Instruments[fakeoa.Call].Symbol == "" || len(s.Search.Results) != 1 {
			t.Fatalf("got %+v", s)
		}
		b.server.SetGTTSupport(true)
		details, searches := b.asked("/symbol"), b.asked("/search")
		client.name.Store(&two)
		s = b.after(65 * time.Second)
		if s.Server.Broker != "two" || s.GTTs.Unsupported || s.GTTs.At.IsZero() {
			t.Errorf("got %+v and standing orders %+v", s.Server, s.GTTs)
		}
		if b.asked("/symbol") != details+1 || b.asked("/search") != searches+2 || s.Chain.Listed != 21 || s.Instruments[fakeoa.Call].Symbol == "" || len(s.Search.Results) != 1 {
			t.Errorf("the rest is not read again: %v, %+v and %d strikes", s.Instruments, s.Search, s.Chain.Listed)
		}
	})
}

// ---------------------------------------------------------------------------
// Order updates
// ---------------------------------------------------------------------------

func TestNewer(t *testing.T) {
	order := func(status trade.OrderStatus, filled string) trade.Order {
		o := trade.Order{Status: status, Quantity: dec("100"), Filled: decimal.NewNullDecimal(dec("0"))}
		if filled == "" {
			o.Filled = decimal.NullDecimal{}
		} else {
			o.Filled.Decimal = dec(filled)
		}
		return o
	}
	tests := []struct {
		name          string
		known, report trade.Order
		want          trade.Order
	}{
		{"more is filled", order(trade.OrderOpen, "10"), order(trade.OrderOpen, "60"), order(trade.OrderOpen, "60")},
		{"an older report", order(trade.OrderOpen, "60"), order(trade.OrderOpen, "10"), order(trade.OrderOpen, "60")},
		{"no word about what is filled", order(trade.OrderOpen, "60"), order(trade.OrderCancelled, ""), order(trade.OrderCancelled, "60")},
		{"complete stays complete", order(trade.OrderComplete, "100"), order(trade.OrderOpen, "60"), order(trade.OrderComplete, "100")},
		{"cancelled stays cancelled", order(trade.OrderCancelled, "60"), order(trade.OrderWorking, "60"), order(trade.OrderCancelled, "60")},
		{"filled after all", order(trade.OrderCancelled, "60"), order(trade.OrderComplete, "100"), order(trade.OrderComplete, "100")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := newer(tt.known, tt.report)
			if got.Status != tt.want.Status || got.Filled.Valid != tt.want.Filled.Valid || !got.Filled.Decimal.Equal(tt.want.Filled.Decimal) {
				t.Errorf("got %v with %v, want %v with %v", got.Status, got.Filled, tt.want.Status, tt.want.Filled)
			}
		})
	}
}

func TestOrderUpdates(t *testing.T) {
	place := func(b *bench, mode trade.Mode, quantity string) string {
		b.Helper()
		result := b.client.PlaceMarket(b.Context(), trade.MarketOrder{Ref: fakeoa.Call, Product: market.ProductNRML, Side: trade.Buy, Quantity: dec(quantity), Mode: mode})
		if result.OrderID == "" {
			b.Fatalf("got %+v", result)
		}
		return result.OrderID
	}
	onDesk(t, nil, func(b *bench) {
		b.Watch(Needs{Topics: TopicOrders | TopicTrades})
		b.after(2 * time.Second)
		b.server.Plan(fakeoa.PartlyFilled("65"))
		id := place(b, trade.ModeLive, "130")
		s := b.after(700 * time.Millisecond) // an order that is not in the list is read
		if len(s.Orders.Rows) != 1 || s.Orders.Rows[0].ID != id || s.Orders.Rows[0].Status.Ended() || !s.Orders.Rows[0].Filled.Decimal.Equal(dec("65")) {
			t.Fatalf("got %+v", s.Orders.Rows)
		}
		if len(s.Positions.Rows) != 1 || !s.Positions.Rows[0].Quantity.Decimal.Equal(dec("65")) {
			t.Fatalf("got %+v", s.Positions.Rows)
		}

		// From here on the order book fails: only the update can tell.
		b.server.Refuse("/orderbook", http.StatusInternalServerError, "The broker did not answer")
		b.after(4 * time.Second)
		key := b.Snapshot().Orders.Keys[0]
		b.server.Finish(trade.ModeLive, id)
		s = b.after(700 * time.Millisecond)
		if row, _ := s.Orders.Find(key); row.Status != trade.OrderComplete || !row.Filled.Decimal.Equal(dec("130")) || row.Product != market.ProductNRML || row.Time == "" {
			t.Errorf("got %+v", row)
		}
		if !s.Positions.Rows[0].Quantity.Decimal.Equal(dec("130")) || len(s.Trades.Rows) != 2 {
			t.Errorf("the update did not refresh the rest: positions %+v, trades %+v", s.Positions.Rows, s.Trades.Rows)
		}
	})

	// Only the update says why, and it comes before the order is in the list.
	t.Run("why it was rejected", func(t *testing.T) {
		onDesk(t, nil, func(b *bench) {
			b.Watch(Needs{Topics: TopicOrders})
			b.after(1500 * time.Millisecond)
			b.server.Plan(fakeoa.Plan{Reject: "not enough margin"})
			id := place(b, trade.ModeLive, "130")
			s := b.after(4 * time.Second)
			if len(s.Orders.Rows) != 1 || s.Orders.Rows[0].Reason != "not enough margin" || s.Orders.Reasons[id] != "not enough margin" {
				t.Errorf("got %+v", s.Orders)
			}
		})
	})

	t.Run("of the other mode", func(t *testing.T) {
		onDesk(t, nil, func(b *bench) {
			b.Watch(Needs{Topics: TopicOrders})
			b.after(1500 * time.Millisecond) // halfway between two reads
			reads := b.asked("/orderbook")
			b.server.TradeElsewhere(trade.ModeSandbox, fakeoa.Call, market.ProductNRML, trade.Buy, "65")
			s := b.after(time.Second)
			if s.Server.Mode != trade.ModeLive || len(s.Orders.Rows) != 0 || b.asked("/orderbook") != reads {
				t.Errorf("got %+v and orders %+v", s.Server, s.Orders)
			}
		})
	})
}

// ---------------------------------------------------------------------------
// Profit
// ---------------------------------------------------------------------------

func TestProfit(t *testing.T) {
	number := func(text string) decimal.NullDecimal {
		if text == "" {
			return decimal.NullDecimal{}
		}
		return decimal.NewNullDecimal(dec(text))
	}
	tests := []struct {
		name                             string
		quantity, average, reported, pnl string // of the position book
		tick, multiplier                 string
		live                             string // price
		age                              time.Duration
		problem                          string
		want                             string
		wantLive                         bool
	}{
		{"long", "65", "100", "110", "650", "0.05", "1", "112", 0, "", "780", true},
		{"short", "-65", "100", "110", "-650", "0.05", "1", "112", 0, "", "-780", true},
		{"with a realized part", "65", "100", "110", "1000", "0.05", "1", "109", 0, "", "935", true},
		{"with a multiplier", "10", "95000", "95000", "0", "0.5", "0.001", "95100", 0, "", "1", true},
		{"no live price", "65", "100", "110", "650", "0.05", "1", "", 0, "", "650", false},
		{"an old price", "65", "100", "110", "650", "0.05", "1", "112", time.Minute, "", "650", false},
		{"no multiplier", "65", "100", "110", "650", "0.05", "", "112", 0, "", "650", false},
		{"no tick size", "65", "100", "110", "650", "0", "1", "112", 0, "", "650", false},
		{"a tick that the server rounds away", "1000", "0.0832", "0.08", "-3", "0.0001", "1", "0.0835", 0, "", "-3", false},
		{"no average", "65", "0", "110", "650", "0.05", "1", "112", 0, "", "", false},
		{"no last price", "65", "100", "0", "-6500", "0.05", "1", "112", 0, "", "", false},
		{"no last price, worked out from that with a rounded average", "65", "100.004", "0", "-6500.13", "0.05", "1", "112", 0, "", "", false},
		{"no last price, short and worked out from that", "-65", "100", "0", "6500", "0.05", "1", "112", 0, "", "", false},
		{"no last price, worked out without the multiplier", "10", "95000", "0", "-950000", "0.5", "0.001", "95100", 0, "", "", false},
		{"no last price, but a profit from elsewhere", "65", "100", "0", "650", "0.05", "1", "112", 0, "", "650", false},
		{"no last price, but a loss from elsewhere", "65", "100", "0", "-650", "0.05", "1", "112", 0, "", "-650", false},
		{"no last price and no profit", "65", "100", "0", "0", "0.05", "1", "112", 0, "", "", false},
		{"no profit", "65", "100", "110", "", "0.05", "1", "112", 0, "", "", false},
		{"no quantity", "", "100", "110", "650", "0.05", "1", "112", 0, "", "650", false},
		{"closed", "0", "0", "0", "420", "0.05", "1", "112", 0, "", "420", true},
		{"closed, without a profit", "0", "0", "0", "", "0.05", "1", "112", 0, "", "", false},
		{"not listed any more", "65", "100", "110", "650", "0.05", "1", "112", 0, "not listed", "650", false},
	}
	ref := market.Ref{Exchange: "NSE", Symbol: "ABC"}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newCore(Config{}, nil)
			in := market.Instrument{Ref: ref, TickSize: dec(tt.tick), Multiplier: number(tt.multiplier).Decimal}
			if tt.live != "" {
				c.prices[ref] = &price{Price: Price{Last: dec(tt.live), At: c.now.Add(-tt.age)}}
			}
			row := held{Position: trade.Position{Ref: ref, Quantity: number(tt.quantity), AveragePrice: dec(tt.average), LastPrice: dec(tt.reported), PnL: number(tt.pnl)}, problem: tt.problem}
			got, live := c.profit(row, in)
			if want := number(tt.want); got.Valid != want.Valid || !got.Decimal.Equal(want.Decimal) || live != tt.wantLive {
				t.Errorf("got %v, live %v", got, live)
			}
		})
	}
}

func TestTotals(t *testing.T) {
	c := newCore(Config{}, nil)
	add := func(exchange, symbol, quantity, average, pnl string) {
		ref := market.Ref{Exchange: exchange, Symbol: symbol}
		c.held = append(c.held, held{key: symbol, Position: trade.Position{
			Ref: ref, Quantity: decimal.NewNullDecimal(dec(quantity)), AveragePrice: dec(average), LastPrice: dec(average), PnL: decimal.NewNullDecimal(dec(pnl)),
		}})
	}
	add("NSE", "ONE", "10", "100", "250")
	add("NFO", "TWO29DEC26FUT", "-65", "100", "-100")
	add("NASDAQ", "THREE", "5", "10", "7")
	add("CRYPTO", "FOUR", "1", "10", "1000")
	add("CRYPTO", "FIVE", "0", "0", "3")
	got := c.positionsNow()
	if len(got.Rows) != 5 || got.NotAdded == 0 {
		t.Fatalf("got %+v", got)
	}
	known := map[string]decimal.Decimal{}
	for _, total := range got.Totals {
		if total.Currency == "" || !total.Complete {
			t.Errorf("got %+v", total)
		}
		known[total.Currency] = total.Amount
	}
	currency := market.Lookup("NSE").Currency
	if !known[currency].Equal(dec("150")) {
		t.Errorf("got %v", known)
	}
	if got.NotAdded != 3 { // also the profit of FIVE, which is closed
		t.Errorf("%d rows are not added, want 3", got.NotAdded)
	}

	add("NSE", "SIX", "10", "0", "9999") // without an average
	for _, total := range c.positionsNow().Totals {
		if total.Currency == currency && (total.Complete || !total.Amount.Equal(dec("150"))) {
			t.Errorf("got %+v", total)
		}
	}
}

func TestProfitFollowsThePrice(t *testing.T) {
	onDesk(t, func(s *fakeoa.Server, _ *Config) {
		s.TradeElsewhere(trade.ModeLive, fakeoa.Call, market.ProductNRML, trade.Buy, "65")
	}, func(b *bench) {
		row := b.after(2 * time.Second).Positions.Rows[0]
		if !row.Profit.Valid || row.Instrument.TickSize.IsZero() {
			t.Fatalf("got %+v", row)
		}
		reported := row.LastPrice
		b.server.Move(fakeoa.Call, reported.Add(dec("2")).String())
		got := b.after(200 * time.Millisecond).Positions.Rows[0]
		if want := row.PnL.Decimal.Add(dec("130")); !got.Live || !got.LastPrice.Equal(reported) || !got.Profit.Decimal.Equal(want) {
			t.Errorf("got %v, live %v, want %v", got.Profit.Decimal, got.Live, want)
		}
	})
}

// ---------------------------------------------------------------------------
// Strategies
// ---------------------------------------------------------------------------

func TestStrategies(t *testing.T) {
	onDesk(t, func(s *fakeoa.Server, _ *Config) {
		for id := range int64(3) {
			s.AddStrategy(trade.Strategy{ID: id + 1, Name: "one", Underlying: "NIFTY", Exchange: "NSE_INDEX", LiveAllowed: true})
		}
	}, func(b *bench) {
		start := func(id int64, mode trade.RunMode) {
			b.Helper()
			if result := b.client.StartStrategy(b.Context(), id, mode); result.Outcome != trade.OutcomeAccepted {
				b.Fatalf("got %+v", result)
			}
		}
		start(1, trade.RunSandbox)
		start(2, trade.RunLive)
		b.server.FinishRun(1, "5000")
		b.server.FinishRun(2, "-120")

		b.server.Refuse("/strategy/runs", http.StatusInternalServerError, "The runs could not be read")
		b.Watch(Needs{Topics: TopicStrategies, Strategy: 2})
		s := b.after(2 * time.Second).Strategies
		for _, row := range s.Rows {
			if row.LastPnL.Valid || s.LastModes[row.ID] != "" {
				t.Errorf("a result is shown without its mode: %+v", row)
			}
		}
		if len(s.Rows) != 3 || s.RunsRead.Problem == "" {
			t.Errorf("got %+v", s)
		}
		b.server.Refuse("/strategy/runs", 0, "")
		s = b.after(15 * time.Second).Strategies
		if len(s.Rows) != 3 || s.LastModes[1] != trade.RunSandbox || s.LastModes[2] != trade.RunLive || s.LastModes[3] != "" {
			t.Fatalf("got %+v", s)
		}
		want := map[int64]string{1: "5000", 2: "-120"}
		for _, row := range s.Rows {
			if row.LastPnL.Valid != (want[row.ID] != "") || row.LastPnL.Valid && row.LastPnL.Decimal.String() != want[row.ID] {
				t.Errorf("got %+v", row)
			}
		}
		if s.Selected != 2 || len(s.Runs) != 1 || s.Runs[0].Mode != trade.RunLive || len(s.Events) == 0 || s.RunsRead.At.IsZero() {
			t.Errorf("got %+v", s)
		}
		b.Watch(Needs{Topics: TopicStrategies, Strategy: 3})
		if s := b.after(50 * time.Millisecond).Strategies; s.Selected != 3 || len(s.Runs) != 0 || len(s.Events) != 0 {
			t.Errorf("the runs of another strategy are shown: %+v", s)
		}
	})
}
