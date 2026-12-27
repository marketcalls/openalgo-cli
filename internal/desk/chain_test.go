package desk

import (
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/shopspring/decimal"
)

// Everything here is about chains with more strikes than fit on a screen.

var (
	expiry29 = market.Date{Year: 2026, Month: time.December, Day: 29}
	expiry05 = expiry29.AddDays(7)
)

// ladder is an index at 24,512 with this many strikes for each expiry, 50 apart. The
// money is the 111th.
func ladder(count int, expiries ...market.Date) []fakeoa.Contract {
	contracts := fakeoa.ContractsFrom()
	for _, expiry := range expiries {
		contracts = append(contracts, fakeoa.Ladder("NIFTY", "NFO", expiry, "19000", "50", count)...)
	}
	return contracts
}

// step is one contract of that ladder. 110 is at the money.
func step(expiry market.Date, i int, right market.Right) market.Ref {
	return market.Ref{Exchange: "NFO", Symbol: "NIFTY" + expiry.Compact() + decimal.NewFromInt(int64(19000+50*i)).String() + string(right)}
}

// page is the calls and puts of the strikes from one to before another.
func page(expiry market.Date, from, to int) (refs []market.Ref) {
	for i := from; i < to; i++ {
		refs = append(refs, step(expiry, i, market.Call), step(expiry, i, market.Put))
	}
	return refs
}

// quoted returns the contracts of a request for quotes.
func quoted(r fakeoa.Request) (refs []market.Ref) {
	asked, _ := r.Body["symbols"].([]any)
	for _, item := range asked {
		fields, _ := item.(map[string]any)
		refs = append(refs, market.Ref{Exchange: fields["exchange"].(string), Symbol: fields["symbol"].(string)})
	}
	return refs
}

// quietStart sends no price for a subscription before it changes, so that only quotes tell
// what is new.
func quietStart(s *fakeoa.Server, _ *Config) {
	s.Behave(func(b *fakeoa.Behavior) { b.Feed.NoFirst = true })
}

// pass lets seconds go by while the price connection is alive.
func (b *bench) pass(seconds int) *Snapshot {
	b.Helper()
	for i := range seconds {
		b.server.Move(fakeoa.Index, decimal.NewFromInt(int64(24500+i%20)).String())
		b.after(time.Second)
	}
	return b.Snapshot()
}

// A price from before the row went off the screen must not look live when it comes back:
// nothing says yet that it is still the price. The next key can send an order for it.
func TestOldPriceIsNotLive(t *testing.T) {
	need := &ChainNeed{Underlying: nifty, Strikes: 5}
	far := step(expiry29, 112, market.Call)
	open := func(t *testing.T, change func(*fakeoa.Server), test func(b *bench)) {
		t.Helper()
		onDeskOf(t, ladder(214, expiry29), func(s *fakeoa.Server, _ *Config) {
			quietStart(s, nil)
			if change != nil {
				change(s)
			}
		}, func(b *bench) {
			b.Watch(Needs{Chain: need, Prices: []market.Ref{far}})
			if got := b.pass(4).Prices[far]; got.Stale || !got.Last.Equal(dec("212")) {
				t.Fatalf("got %+v", got)
			}
			b.server.SetChainPrices(false) // so that only the row on screen has a price of now
			b.Watch(Needs{Chain: need})
			b.pass(180)
			test(b)
		})
	}

	t.Run("a tick ends it", func(t *testing.T) {
		open(t, nil, func(b *bench) {
			b.server.Refuse("/multiquotes", http.StatusInternalServerError, "no")
			b.Watch(Needs{Chain: need, Prices: []market.Ref{far}})
			for _, wait := range []time.Duration{50 * time.Millisecond, time.Second, 2 * time.Second} {
				b.server.Move(fakeoa.Index, "24501")
				if s := b.after(wait); !s.Prices[far].Stale || !s.Prices[far].Last.Equal(dec("212")) || s.At.Sub(s.Prices[far].At) < 2*time.Minute {
					t.Errorf("%v later the price of 3 minutes ago is %+v", wait, s.Prices[far])
				}
			}
			b.server.Move(far, "230")
			if got := b.after(200 * time.Millisecond).Prices[far]; got.Stale || !got.Last.Equal(dec("230")) {
				t.Errorf("after a tick it is %+v", got)
			}
		})
	})
	t.Run("a quote ends it", func(t *testing.T) {
		open(t, nil, func(b *bench) {
			b.server.SetPrice(far, fakeoa.Price{Last: dec("222")})
			before := b.asked("/multiquotes")
			b.Watch(Needs{Chain: need, Prices: []market.Ref{far}})
			if got := b.after(50 * time.Millisecond).Prices[far]; !got.Stale {
				t.Errorf("at once it is %+v", got)
			}
			if got := b.after(time.Second).Prices[far]; got.Stale || !got.Last.Equal(dec("222")) || b.asked("/multiquotes") != before+1 {
				t.Errorf("a second later it is %+v after %d requests", got, b.asked("/multiquotes")-before)
			}
			if got := b.pass(20).Prices[far]; got.Stale { // a quiet instrument is not stale
				t.Errorf("then it is %+v", got)
			}
		})
	})
	// The server has nothing newer: the price stays old, and nobody asks every 2 seconds.
	t.Run("a quote without a last price", func(t *testing.T) {
		open(t, nil, func(b *bench) {
			b.server.SetPrice(far, fakeoa.Price{Bid: dec("200"), Ask: dec("240")})
			b.Watch(Needs{Chain: need, Prices: []market.Ref{far}})
			if got := b.pass(5).Prices[far]; !got.Stale || !got.Last.Equal(dec("212")) || !got.Ask.Equal(dec("240")) {
				t.Errorf("got %+v", got)
			}
			before := b.asked("/multiquotes")
			b.pass(120)
			if n := b.asked("/multiquotes") - before; n > 4 {
				t.Errorf("quotes were read %d times in two minutes", n)
			}
		})
	})
	t.Run("the market is closed", func(t *testing.T) {
		open(t, func(s *fakeoa.Server) {
			s.Behave(func(b *fakeoa.Behavior) { b.Sessions = hoursOf(9*time.Hour, 15*time.Hour) })
		}, func(b *bench) {
			b.server.Refuse("/multiquotes", http.StatusInternalServerError, "no")
			b.Watch(Needs{Chain: need, Prices: []market.Ref{far}})
			for range 10 {
				if got := b.after(300 * time.Millisecond).Prices[far]; got.Stale || !got.Last.IsPositive() {
					t.Errorf("the last price of the day is %+v", got)
				}
			}
		})
	})
	// Nor is the profit of a position worked out from it as if it were live.
	t.Run("a new position", func(t *testing.T) {
		open(t, nil, func(b *bench) {
			b.server.Refuse("/multiquotes", http.StatusInternalServerError, "no")
			b.server.SetPrice(far, fakeoa.Price{Last: dec("300"), Bid: dec("299"), Ask: dec("301")})
			b.hold(far, "65")
			s := b.pass(5)
			if row := s.Positions.Rows[0]; row.Live || !row.Profit.Decimal.Equal(row.PnL.Decimal) {
				t.Errorf("got %+v", row)
			}
		})
	})
}

// While the trader scrolls, most rows are gone again before their price could be here.
func TestScrollAsksForWhatIsLeft(t *testing.T) {
	need := &ChainNeed{Underlying: nifty, Strikes: 50}
	onDeskOf(t, ladder(214, expiry29), quietStart, func(b *bench) {
		b.Watch(Needs{Chain: need})
		b.pass(3)
		before := len(b.server.Requests("/multiquotes"))
		known := b.server.Subscribed()
		moments := 0
		var landed []market.Ref // what came to be subscribed
		look := func() {
			fresh := false
			for ref := range b.server.Subscribed() {
				if _, there := known[ref]; !there {
					known[ref], fresh = "", true
					landed = append(landed, ref)
				}
			}
			if fresh {
				moments++
			}
		}
		var last []market.Ref
		for i := range 30 {
			last = page(expiry29, 61+3*i, 64+3*i)
			b.Watch(Needs{Chain: need, Prices: last})
			b.after(100 * time.Millisecond)
			look()
		}
		for range 20 {
			b.server.Move(fakeoa.Index, "24501")
			b.after(100 * time.Millisecond)
			look()
		}
		if moments < 2 || moments > 4 || len(landed) > 4*len(last) {
			t.Errorf("%d contracts were subscribed at %d moments", len(landed), moments)
		}
		for _, ref := range last {
			if !slices.Contains(landed, ref) || !b.Snapshot().Prices[ref].At.After(b.Snapshot().At.Add(-3*time.Second)) {
				t.Errorf("%s, where the scrolling ended, has the price %+v", ref.Symbol, b.Snapshot().Prices[ref])
			}
		}
		for _, r := range b.server.Requests("/multiquotes")[before:] {
			for _, ref := range quoted(r) {
				if ref != fakeoa.Index && !slices.Contains(landed, ref) {
					t.Errorf("%s was asked for, and had gone", ref.Symbol)
				}
			}
		}

		// What the next key can trade, has a chart or an order book does not wait.
		for name, needs := range map[string]Needs{
			"details":    {Prices: page(expiry29, 70, 71), Details: page(expiry29, 70, 71)},
			"an alert":   {Prices: page(expiry29, 72, 73), Alerts: page(expiry29, 72, 73)},
			"a chart":    {Prices: page(expiry29, 74, 75), Charts: []ChartKey{{step(expiry29, 74, market.Call), "5m"}, {step(expiry29, 74, market.Put), "5m"}}},
			"depth":      {Prices: page(expiry29, 76, 77), Depth: page(expiry29, 76, 77)},
			"no hurry 1": {Prices: page(expiry29, 78, 79)},
		} {
			needs.Chain = need
			b.Watch(needs)
			b.after(20 * time.Millisecond)
			_, there := b.server.Subscribed()[needs.Prices[0]]
			if want := name != "no hurry 1"; there != want {
				t.Errorf("%s: subscribed at once is %t", name, there)
			}
		}
	})
}

// At a broker that is slow for everything, the rows on screen do not wait for those that
// have gone, and the positions are read as often as ever.
func TestSlowBroker(t *testing.T) {
	need := &ChainNeed{Underlying: nifty, Strikes: 50}
	onDeskOf(t, ladder(214, expiry29), func(s *fakeoa.Server, cfg *Config) {
		quietStart(s, cfg)
		s.Inject("/optionchain", slices.Repeat([]fakeoa.Fault{fakeoa.Slow(20 * time.Second)}, 100)...)
		s.Inject("/multiquotes", slices.Repeat([]fakeoa.Fault{fakeoa.Slow(5 * time.Second)}, 1000)...)
	}, func(b *bench) {
		b.Watch(Needs{Chain: need})
		b.pass(30)
		last := page(expiry29, 90, 130) // 80 contracts are two requests
		b.Watch(Needs{Chain: need, Prices: last})
		b.pass(20)
		for _, at := range []int{62, 75, 130, 140, 80} { // the trader looks elsewhere and comes back
			b.Watch(Needs{Chain: need, Prices: page(expiry29, at, at+20)})
			b.pass(1)
		}
		requests, positions := b.asked("/multiquotes"), b.asked("/positionbook")
		b.Watch(Needs{Chain: need, Prices: last})
		confirmed := func(s *Snapshot) bool {
			return !slices.ContainsFunc(last, func(ref market.Ref) bool { return s.Prices[ref].Stale || s.At.Sub(s.Prices[ref].At) > 16*time.Second })
		}
		seconds := 0
		for ; seconds < 60 && !confirmed(b.Snapshot()); seconds++ {
			b.pass(1)
		}
		if n := b.asked("/multiquotes") - requests; n > 3 || seconds > 18 {
			t.Errorf("the page has its prices after %d requests and %d seconds", n, seconds)
		}
		b.pass(30)
		if n := b.asked("/positionbook") - positions; n < (seconds+30)/4 {
			t.Errorf("the positions were read %d times in %d seconds", n, seconds+30)
		}
	})
}
