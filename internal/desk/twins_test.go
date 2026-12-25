package desk

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// Two exchanges can list contracts with the same symbols, and a share can have the
// name of their underlying. The option chain names the exchange of the underlying only,
// so nothing here may be found by its name alone.

func chainOf(underlying market.Ref) Needs {
	return Needs{Chain: &ChainNeed{Underlying: underlying, Strikes: 5}}
}

// legs returns the contracts of a chain.
func (c *Chain) legs() (all []market.Instrument) {
	for _, row := range c.Rows {
		for _, leg := range []*ChainLeg{row.Call, row.Put} {
			if leg != nil {
				all = append(all, leg.Instrument)
			}
		}
	}
	return all
}

// isOf checks that everything about a chain is of one exchange.
func isOf(t *testing.T, s *Snapshot, underlying market.Ref, lot, reference, money string) {
	t.Helper()
	chain := s.Chain
	if chain == nil || chain.Need.Underlying != underlying || chain.Problem != "" || len(chain.Rows) == 0 {
		t.Fatalf("got %+v", chain)
	}
	if want := (market.Ref{Exchange: underlying.Exchange, Symbol: "SILVER05MAR27FUT"}); chain.Reference != want || !s.Prices[want].Last.Equal(dec(reference)) {
		t.Errorf("the reference is %v at %s, want %v at %s", chain.Reference, s.Prices[chain.Reference].Last, want, reference)
	}
	if !chain.AtTheMoney.Equal(dec(money)) {
		t.Errorf("%s is at the money, want %s", chain.AtTheMoney, money)
	}
	for _, in := range chain.legs() {
		if in.Exchange != underlying.Exchange || !in.LotSize.Equal(dec(lot)) {
			t.Errorf("a leg is %s with a lot of %s, want one of %s with %s", in.Name(), in.LotSize, underlying.Exchange, lot)
		}
	}
}

func TestChainsOfTwins(t *testing.T) {
	onDeskOf(t, fakeoa.Twins(), nil, func(b *bench) {
		b.Watch(chainOf(fakeoa.TwinMetals))
		s := b.after(2 * time.Second)
		isOf(t, s, fakeoa.TwinMetals, "30", "125650", "125500")
		metals := s.Chain.Expiries
		if got := s.Prices[fakeoa.MetalsCall].Last; !got.Equal(b.server.Price(fakeoa.MetalsCall).Last) {
			t.Errorf("the call costs %s", got)
		}

		b.Watch(chainOf(fakeoa.TwinOthers))
		s = b.after(2 * time.Second)
		isOf(t, s, fakeoa.TwinOthers, "5", "161600", "161500")
		if slices.Equal(s.Chain.Expiries, metals) || len(s.Chain.Expiries) != 2 {
			t.Errorf("the expiries are %v, and were %v", s.Chain.Expiries, metals)
		}
		if got := s.Prices[fakeoa.OthersCall].Last; !got.Equal(b.server.Price(fakeoa.OthersCall).Last) || got.Equal(b.server.Price(fakeoa.MetalsCall).Last) {
			t.Errorf("the call of the other exchange costs %s", got)
		}

		b.Watch(chainOf(fakeoa.TwinMetals))
		isOf(t, b.after(2*time.Second), fakeoa.TwinMetals, "30", "125650", "125500")
		// Nobody asked for the share that has the name of the underlying.
		if s = b.Snapshot(); !s.Prices[fakeoa.TwinShare].Last.IsZero() {
			t.Errorf("the share was read: %+v", s.Prices[fakeoa.TwinShare])
		}
	})
}

// The first exchange answers after the trader has gone on to the second.
func TestLateChainOfATwin(t *testing.T) {
	for _, path := range []string{"/expiry", "/optionchain"} {
		t.Run(path, func(t *testing.T) {
			onDeskOf(t, fakeoa.Twins(), func(s *fakeoa.Server, _ *Config) {
				s.Inject(path, fakeoa.Slow(5*time.Second))
			}, func(b *bench) {
				b.Watch(chainOf(fakeoa.TwinMetals))
				b.after(2 * time.Second)
				if b.asked(path) != 1 {
					t.Fatalf("%s was asked %d times", path, b.asked(path))
				}
				b.Watch(chainOf(fakeoa.TwinOthers))
				for range 100 {
					s := b.after(100 * time.Millisecond)
					if s.Chain == nil || s.Chain.Need.Underlying != fakeoa.TwinOthers {
						t.Fatalf("got %+v", s.Chain)
					}
					for _, in := range s.Chain.legs() {
						if in.Exchange != fakeoa.TwinOthers.Exchange {
							t.Fatalf("%s is in the chain of the other exchange", in.Name())
						}
					}
				}
				isOf(t, b.Snapshot(), fakeoa.TwinOthers, "5", "161600", "161500")
			})
		})
	}
}

// Prices, order books, candles and details are kept apart, live and from quotes.
func TestMarketDataOfTwins(t *testing.T) {
	both := []market.Ref{fakeoa.MetalsCall, fakeoa.OthersCall}
	onDeskOf(t, fakeoa.Twins(), nil, func(b *bench) {
		needs := Needs{Prices: both, Depth: both, Details: both}
		for _, ref := range both {
			needs.Charts = append(needs.Charts, ChartKey{ref, "5m"})
		}
		b.Watch(needs)
		b.after(3 * time.Second)
		check := func(metals, others string) {
			t.Helper()
			s := b.after(300 * time.Millisecond)
			for ref, want := range map[market.Ref]string{fakeoa.MetalsCall: metals, fakeoa.OthersCall: others} {
				if got := s.Prices[ref].Last; !got.Equal(dec(want)) {
					t.Errorf("%s costs %s, want %s", ref.Name(), got, want)
				}
				tick := s.Instruments[ref].TickSize
				if bids := s.Depth[ref].Bids; len(bids) == 0 || !bids[0].Price.Equal(dec(want).Sub(tick)) {
					t.Errorf("the best bid for %s is %+v", ref.Name(), bids)
				}
				if series := s.Charts[ChartKey{ref, "5m"}].Series.Candles; len(series) == 0 || !series[len(series)-1].Close.Equal(dec(want)) {
					t.Errorf("the chart of %s does not end at %s", ref.Name(), want)
				}
			}
			if a, b := s.Instruments[fakeoa.MetalsCall], s.Instruments[fakeoa.OthersCall]; !a.LotSize.Equal(dec("30")) || !b.LotSize.Equal(dec("5")) || !a.TickSize.Equal(dec("0.5")) || !b.TickSize.Equal(dec("1")) {
				t.Errorf("the details are %+v and %+v", a, b)
			}
		}
		b.server.Move(fakeoa.MetalsCall, "2600")
		b.server.Move(fakeoa.OthersCall, "37000")
		check("2600", "37000")
		b.server.Move(fakeoa.OthersCall, "37100")
		check("2600", "37100")

		// Only one of them stays subscribed when the other leaves the screen.
		b.Watch(prices(fakeoa.OthersCall))
		b.after(linger + 2*time.Second)
		if got := b.server.Subscribed(); len(got) != 1 || got[fakeoa.OthersCall] == "" {
			t.Errorf("subscribed are %v", got)
		}
	})
	onDeskOf(t, fakeoa.Twins(), func(s *fakeoa.Server, _ *Config) {
		s.Behave(func(b *fakeoa.Behavior) { b.Feed.Silent = true })
	}, func(b *bench) {
		b.Watch(prices(both...))
		s := b.after(20 * time.Second)
		for _, ref := range both {
			if got := s.Prices[ref]; got.Source != SourceQuote || !got.Last.Equal(b.server.Price(ref).Last) {
				t.Errorf("the quote of %s is %+v", ref.Name(), got)
			}
		}
	})
}

// The search lists both, each with its exchange, and the options of both.
func TestSearchForTwins(t *testing.T) {
	onDeskOf(t, fakeoa.Twins(), nil, func(b *bench) {
		b.Search("SILVER")
		s := b.after(2 * time.Second)
		var chains []string
		for _, result := range s.Search.Results {
			if result.Options {
				chains = append(chains, result.Name())
			}
		}
		slices.Sort(chains)
		if want := []string{fakeoa.TwinMetals.Name(), fakeoa.TwinOthers.Name()}; !slices.Equal(chains, want) {
			t.Errorf("the option chains are %v, want %v", chains, want)
		}
		b.Search("SILVER29JAN27125500CE")
		s = b.after(2 * time.Second)
		for _, ref := range []market.Ref{fakeoa.MetalsCall, fakeoa.OthersCall} {
			if !slices.ContainsFunc(s.Search.Results, func(r SearchResult) bool { return r.Ref == ref && !r.Options }) {
				t.Errorf("%s is not among %+v", ref.Name(), s.Search.Results)
			}
		}
	})
}

// Both exchanges have a position with the same symbol and product. Each has its own
// row, price and profit, and closing one leaves the other as it is.
func TestPositionsOfTwins(t *testing.T) {
	onDeskOf(t, fakeoa.Twins(), nil, func(b *bench) {
		b.hold(fakeoa.MetalsCall, "60")
		b.hold(fakeoa.OthersCall, "-5")
		b.Watch(Needs{Topics: TopicOrders})
		row := func(s *Snapshot, ref market.Ref) Position {
			b.Helper()
			at := slices.IndexFunc(s.Positions.Rows, func(p Position) bool { return p.Ref == ref })
			if at < 0 {
				b.Fatalf("no row of %s: %+v", ref.Name(), s.Positions.Rows)
			}
			return s.Positions.Rows[at]
		}
		s := b.after(4 * time.Second)
		metals, others := row(s, fakeoa.MetalsCall), row(s, fakeoa.OthersCall)
		if len(s.Positions.Rows) != 2 || metals.Key == others.Key {
			t.Fatalf("got %+v", s.Positions.Rows)
		}
		if !metals.Quantity.Decimal.Equal(dec("60")) || !others.Quantity.Decimal.Equal(dec("-5")) {
			t.Errorf("held are %v and %v", metals.Quantity, others.Quantity)
		}
		start := b.server.Price(fakeoa.MetalsCall).Last
		b.server.Move(fakeoa.MetalsCall, start.Add(dec("10")).String())
		s = b.after(4 * time.Second)
		if got := row(s, fakeoa.MetalsCall).Profit; !got.Decimal.Equal(metals.Profit.Decimal.Add(dec("600"))) {
			t.Errorf("the profit went from %v to %v", metals.Profit, got)
		}
		if got := row(s, fakeoa.OthersCall).Profit; !got.Decimal.Equal(others.Profit.Decimal) {
			t.Errorf("the profit of the other one went from %v to %v", others.Profit, got)
		}

		b.hold(fakeoa.MetalsCall, "-60")
		s = b.after(4 * time.Second)
		if got := row(s, fakeoa.OthersCall); !got.Quantity.Decimal.Equal(dec("-5")) || got.Key != others.Key {
			t.Errorf("the other position became %+v", got)
		}
		if at := slices.IndexFunc(s.Positions.Rows, func(p Position) bool { return p.Ref == fakeoa.MetalsCall }); at >= 0 && !s.Positions.Rows[at].Quantity.Decimal.IsZero() {
			t.Errorf("the closed one is %+v", s.Positions.Rows[at])
		}
	})
}

// An update without an exchange changes the order it numbers and no other, and the order
// keeps the exchange of the order book.
func TestOrderUpdatesOfTwins(t *testing.T) {
	for _, exchange := range []string{`"exchange": "NCO", `, ``} {
		onDeskOf(t, fakeoa.Twins(), nil, func(b *bench) {
			b.Watch(Needs{Topics: TopicOrders})
			b.after(1500 * time.Millisecond)
			b.server.Behave(func(o *fakeoa.Behavior) { o.Updates.Off, o.Plan = true, fakeoa.NeverFilled() })
			ids := map[market.Ref]string{}
			for ref, quantity := range map[market.Ref]string{fakeoa.MetalsCall: "30", fakeoa.OthersCall: "5"} {
				result := b.client.PlaceMarket(b.Context(), trade.MarketOrder{Ref: ref, Product: market.ProductNRML, Side: trade.Buy, Quantity: dec(quantity), Mode: trade.ModeLive})
				if result.OrderID == "" {
					b.Fatalf("got %+v", result)
				}
				ids[ref] = result.OrderID
			}
			b.after(4 * time.Second)
			b.server.Refuse("/orderbook", http.StatusInternalServerError, "The broker did not answer")
			b.server.Broadcast(fmt.Sprintf(`{"type": "order_update", "mode": "live", "orderid": %q, "symbol": %q, %s"action": "BUY", "quantity": 5,
				"product": "NRML", "order_status": "complete", "filled_quantity": 5, "pending_quantity": 0, "average_price": 36200}`, ids[fakeoa.OthersCall], fakeoa.OthersCall.Symbol, exchange))
			s := b.after(500 * time.Millisecond)
			if len(s.Orders.Rows) != 2 {
				b.Fatalf("got %+v", s.Orders.Rows)
			}
			for _, row := range s.Orders.Rows {
				want := trade.OrderOpen
				if row.ID == ids[fakeoa.OthersCall] {
					want = trade.OrderComplete
				}
				if row.Status != want || ids[row.Ref] != row.ID {
					t.Errorf("with %q the order of %s is %+v", strings.TrimSpace(exchange), row.Name(), row)
				}
			}
		})
	}
}
