package desk

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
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

// Far from the money a contract can have a bid and an ask and no last price. A click on the
// ask fills it into a ticket, so it must not look like one of now either.
func TestOldBidAndAskAreNotLive(t *testing.T) {
	need := &ChainNeed{Underlying: nifty, Strikes: 5}
	far := step(expiry29, 112, market.Call)
	onDeskOf(t, ladder(214, expiry29), func(s *fakeoa.Server, _ *Config) {
		quietStart(s, nil)
		s.SetPrice(far, fakeoa.Price{Bid: dec("200"), Ask: dec("240")})
	}, func(b *bench) {
		shows := func(when, ask string, stale bool, age time.Duration) {
			b.Helper()
			s := b.Snapshot()
			got := s.Prices[far]
			if got.Last.IsPositive() || !got.Ask.Equal(dec(ask)) || got.Stale != stale || s.At.Sub(got.At).Truncate(time.Minute) != age {
				b.Errorf("%s it is %+v at %v", when, got, s.At)
			}
		}
		b.Watch(Needs{Chain: need, Prices: []market.Ref{far}})
		b.pass(4)
		shows("on screen", "240", false, 0)
		b.pass(20)
		shows("while it is quiet", "240", false, 0)

		b.server.SetChainPrices(false) // so that only the row on screen has a price of now
		b.Watch(Needs{Chain: need})
		b.pass(180)
		b.server.Refuse("/multiquotes", http.StatusInternalServerError, "no")
		b.Watch(Needs{Chain: need, Prices: []market.Ref{far}})
		b.after(50 * time.Millisecond)
		shows("back on screen", "240", true, 3*time.Minute)
		b.pass(3)
		shows("three seconds later", "240", true, 3*time.Minute)

		b.server.SetPrice(far, fakeoa.Price{Bid: dec("210"), Ask: dec("250")}) // a tick
		b.after(200 * time.Millisecond)
		shows("after a tick", "250", false, 0)
		b.pass(30)
		shows("after a while without another", "250", false, 0)

		b.Watch(Needs{Chain: need})
		b.pass(180)
		b.server.Refuse("/multiquotes", 0, "")
		b.Watch(Needs{Chain: need, Prices: []market.Ref{far}})
		b.after(50 * time.Millisecond)
		shows("back once more", "250", true, 3*time.Minute)
		b.pass(4)
		shows("after a quote", "250", false, 0)

		// The price connection carries nothing any more: quotes take its place, until they
		// fail too.
		b.server.Behave(func(b *fakeoa.Behavior) { b.Feed.Silent = true })
		b.after(30 * time.Second)
		shows("with quotes only", "250", false, 0)
		b.server.Refuse("/multiquotes", http.StatusInternalServerError, "no")
		b.after(90 * time.Second)
		shows("without a price connection", "250", true, time.Minute)
	})
}

// At a slow broker a quote can be asked for before a row leaves the screen, and be answered
// after it has come back. It then says what the price was, and not what it is.
func TestLateQuoteIsNotOfNow(t *testing.T) {
	for _, bookOnly := range []bool{false, true} {
		row := step(expiry29, 200, market.Call)
		before, now := fakeoa.Price{Last: dec("212"), Bid: dec("211"), Ask: dec("213")}, fakeoa.Price{Last: dec("222"), Bid: dec("221"), Ask: dec("223")}
		if bookOnly {
			before.Last, now.Last = decimal.Zero, decimal.Zero
		}
		onDeskOf(t, ladder(214, expiry29), func(s *fakeoa.Server, _ *Config) {
			quietStart(s, nil)
			s.SetPrice(row, before)
		}, func(b *bench) {
			b.Watch(Needs{Chain: every})
			b.pass(3)
			b.server.Inject("/multiquotes", fakeoa.Slow(20*time.Second), fakeoa.Slow(3*time.Second))
			b.Watch(Needs{Chain: every, Prices: []market.Ref{row}})
			b.pass(1) // it is asked for
			b.Watch(Needs{Chain: every})
			b.pass(9)
			b.server.SetPrice(row, now) // nobody sees that
			b.Watch(Needs{Chain: every, Prices: []market.Ref{row}})
			if got := b.pass(9).Prices[row]; got.Ask.IsPositive() {
				t.Fatalf("the answer is there already: %+v", got)
			}
			s := b.pass(2) // the answer to the first request
			if got := s.Prices[row]; !got.Ask.Equal(before.Ask) || !got.Stale || s.At.Sub(got.At) < 19*time.Second {
				t.Errorf("only bid and ask %t: a price of 20 seconds ago is %+v at %v", bookOnly, got, s.At)
			}
			s = b.pass(4) // and to the next one, which does not wait
			if got := s.Prices[row]; !got.Ask.Equal(now.Ask) || got.Stale || s.At.Sub(got.At) > 3*time.Second {
				t.Errorf("only bid and ask %t: then it is %+v at %v", bookOnly, got, s.At)
			}
			if got := b.pass(20).Prices[row]; got.Stale {
				t.Errorf("only bid and ask %t: later it is %+v", bookOnly, got)
			}
		})
	}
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

// chainRead is one request for a chain.
type chainRead struct {
	strikes string // on each side of the money, or "" for all
	expiry  string
	at      time.Time
}

func (b *bench) chainReads() (reads []chainRead) {
	for _, r := range b.server.Requests("/optionchain") {
		read := chainRead{expiry: r.Body["expiry_date"].(string), at: r.At}
		if n, there := r.Body["strike_count"]; there {
			read.strikes = n.(json.Number).String()
		}
		reads = append(reads, read)
	}
	return reads
}

// numbers are the numbers of strikes asked for, one after the other.
func numbers(reads []chainRead) (all []string) {
	for _, r := range reads {
		all = append(all, r.strikes)
	}
	return all
}

// slowChains makes every read of a chain take this long.
func slowChains(s *fakeoa.Server, takes time.Duration) {
	s.Inject("/optionchain", slices.Repeat([]fakeoa.Fault{fakeoa.Slow(takes)}, 200)...)
}

// The strikes near the money are there first, and the others do not wait for the next
// round.
func TestChainNearFirst(t *testing.T) {
	for _, test := range []struct {
		strikes int
		asks    []string
		rows    int
	}{{5, []string{"5"}, 11}, {10, []string{"10"}, 21}, {15, []string{"10", "15"}, 31}, {50, []string{"10", "50"}, 101}} {
		onDeskOf(t, ladder(214, expiry29), func(s *fakeoa.Server, _ *Config) { slowChains(s, time.Second) }, func(b *bench) {
			b.Watch(Needs{Chain: &ChainNeed{Underlying: nifty, Strikes: test.strikes}})
			first := min(test.strikes, 10)
			if s := b.after(1500 * time.Millisecond); len(s.Chain.Rows) != 2*first+1 || s.Chain.Width != first || !s.Chain.AtTheMoney.Equal(dec("24500")) {
				t.Errorf("%d: at first there are %d rows, asked for %d", test.strikes, len(s.Chain.Rows), s.Chain.Width)
			}
			if s := b.after(2 * time.Second); len(s.Chain.Rows) != test.rows || s.Chain.Width != test.strikes {
				t.Errorf("%d: then there are %d rows, asked for %d", test.strikes, len(s.Chain.Rows), s.Chain.Width)
			}
			if got := numbers(b.chainReads()); !slices.Equal(got, test.asks) {
				t.Errorf("%d: asked for %v, want %v", test.strikes, got, test.asks)
			}
			b.after(time.Minute)
			last := strconv.Itoa(test.strikes)
			if got := numbers(b.chainReads()); len(got) < 6 || slices.ContainsFunc(got[len(test.asks):], func(n string) bool { return n != last }) {
				t.Errorf("%d: in a minute it asked for %v", test.strikes, got)
			}
		})
	}
}

// The whole chain can take minutes at the broker, in a queue that a close waits in too.
func TestNoWholeChain(t *testing.T) {
	for _, need := range []ChainNeed{{Strikes: 50}, {Strikes: 0}, {Strikes: -3}, {Strikes: 500}, {Strikes: 50, All: true}, {All: true}} {
		onDeskOf(t, ladder(214, expiry29), nil, func(b *bench) {
			need.Underlying = nifty
			b.Watch(Needs{Chain: &need})
			b.after(10 * time.Minute)
			reads := numbers(b.chainReads())
			if need.All && (len(reads) < 2 || reads[1] != "50") {
				t.Errorf("%+v: asked for %v", need, reads)
			}
			if len(reads) < 30 {
				t.Errorf("%+v: only %d reads", need, len(reads))
			}
			for _, n := range reads {
				if strikes, err := strconv.Atoi(n); err != nil || strikes < 1 || strikes > 50 {
					t.Errorf("%+v: a read asked for %q strikes", need, n)
					break
				}
			}
		})
	}
}

// foreign returns the contracts of a chain that are not of this expiry.
func foreign(chain *Chain, expiry market.Date) (refs []market.Ref) {
	for _, row := range chain.Rows {
		for _, leg := range []*ChainLeg{row.Call, row.Put} {
			if leg != nil && (leg.Instrument.Expiry != expiry || leg.Instrument.Underlying != nifty.Symbol || leg.Instrument.Exchange != nifty.Exchange) {
				refs = append(refs, leg.Instrument.Ref)
			}
		}
	}
	return refs
}

// An answer that comes after the trader has gone on is not shown under the new expiry.
func TestExpiryChangesDuringTheRest(t *testing.T) {
	for _, all := range []bool{false, true} {
		rows := map[bool]int{false: 101, true: 214}[all]
		need := func(expiry market.Date) Needs {
			return Needs{Chain: &ChainNeed{Underlying: nifty, Expiry: expiry, Strikes: 50, All: all}}
		}
		onDeskOf(t, ladder(214, expiry29, expiry05), func(s *fakeoa.Server, _ *Config) {
			s.Inject("/optionchain", fakeoa.Slow(time.Second), fakeoa.Slow(20*time.Second), fakeoa.Slow(2*time.Second), fakeoa.Slow(20*time.Second))
			s.Inject("/search", fakeoa.Slow(20*time.Second))
		}, func(b *bench) {
			b.Watch(need(expiry29))
			if s := b.after(5 * time.Second); len(s.Chain.Rows) != 21 {
				t.Errorf("%d rows while the wide read is on its way", len(s.Chain.Rows))
			}
			b.Watch(need(expiry05))
			for i := range 400 {
				s := b.after(100 * time.Millisecond)
				if wrong := foreign(s.Chain, expiry05); len(wrong) > 0 {
					t.Errorf("after %d ms %v is shown", 100*i, wrong[0])
					return
				}
			}
			if s := b.Snapshot(); len(s.Chain.Rows) != rows || s.Chain.Width != 50 {
				t.Errorf("in the end there are %d rows", len(s.Chain.Rows))
			}
			if got := numbers(b.chainReads()); len(got) < 4 || !slices.Equal(got[:4], []string{"10", "50", "10", "50"}) {
				t.Errorf("asked for %v", got)
			}
			if !all {
				return
			}
			// The first list was not waited for. Now both are there, and are known for an hour.
			b.Watch(need(expiry29))
			b.after(5 * time.Second)
			before := b.asked("/search")
			for _, expiry := range []market.Date{expiry05, expiry29, expiry05} {
				b.Watch(need(expiry))
				if s := b.after(2 * time.Second); len(s.Chain.Rows) != 214 || len(foreign(s.Chain, expiry)) != 0 || s.Chain.Names.At.IsZero() {
					t.Errorf("back at %v there are %d rows", expiry, len(s.Chain.Rows))
				}
			}
			if before != 3 || b.asked("/search") != before {
				t.Errorf("%d searches, and then %d more", before, b.asked("/search")-before)
			}
		})
	}
}

// Who goes through the expiries costs the broker little.
func TestTurningExpiries(t *testing.T) {
	expiries := []market.Date{expiry29, expiry05}
	for i := range 5 {
		expiries = append(expiries, expiry05.AddDays(7*(i+1)))
	}
	onDeskOf(t, ladder(60, expiries...), nil, func(b *bench) {
		b.Watch(Needs{Chain: &ChainNeed{Underlying: nifty, Expiry: expiries[0], Strikes: 50}})
		b.after(5 * time.Second)
		before := len(b.chainReads())
		for _, expiry := range expiries[1:] {
			b.Watch(Needs{Chain: &ChainNeed{Underlying: nifty, Expiry: expiry, Strikes: 50}})
			b.after(1000 / 6 * time.Millisecond)
		}
		reads := numbers(b.chainReads()[before:])
		if len(reads) > 3 || slices.ContainsFunc(reads, func(n string) bool { return n != "10" }) {
			t.Errorf("six changes in a second asked for %v", reads)
		}
		if s := b.after(3 * time.Second); s.Chain.Expiry != expiries[6] || s.Chain.Width != 50 || len(foreign(s.Chain, expiries[6])) != 0 {
			t.Errorf("in the end it shows %v, %d on each side", s.Chain.Expiry, s.Chain.Width)
		}
	})
}

// Each press of the key shows more at once, and only the last one is read.
func TestManyPressesOneRead(t *testing.T) {
	onDeskOf(t, ladder(214, expiry29), nil, func(b *bench) {
		watch := func(strikes int) { b.Watch(Needs{Chain: &ChainNeed{Underlying: nifty, Strikes: strikes}}) }
		watch(10)
		b.after(3 * time.Second)
		before := len(b.chainReads())
		for strikes := 15; strikes <= 50; strikes += 5 {
			watch(strikes)
			if s := b.after(100 * time.Millisecond); len(s.Chain.Rows) != 21 || s.Chain.Width != 10 {
				t.Errorf("%d: %d rows, %d on each side", strikes, len(s.Chain.Rows), s.Chain.Width)
			}
		}
		pressed := time.Now()
		b.after(1500 * time.Millisecond)
		if reads := b.chainReads()[before:]; len(reads) != 1 || reads[0].strikes != "50" || pressed.Sub(reads[0].at) > -800*time.Millisecond {
			t.Errorf("asked for %v", reads)
		}
		if s := b.Snapshot(); len(s.Chain.Rows) != 101 {
			t.Errorf("%d rows", len(s.Chain.Rows))
		}
		// There and back again changes nothing, so nothing is read before its time.
		watch(45)
		b.after(100 * time.Millisecond)
		watch(50)
		if reads := b.chainReads()[before+1:]; len(reads) != 0 {
			t.Errorf("after 45 and 50 again it asked for %v", reads)
		}
		if n := b.during(4*time.Second, "/optionchain"); n != 0 {
			t.Errorf("then it asked %d times", n)
		}
	})
	// The first read is about the money and is not thrown away for a press.
	onDeskOf(t, ladder(214, expiry29), func(s *fakeoa.Server, _ *Config) { slowChains(s, 3*time.Second) }, func(b *bench) {
		for strikes := 10; strikes <= 50; strikes += 5 {
			b.Watch(Needs{Chain: &ChainNeed{Underlying: nifty, Strikes: strikes}})
			b.after(400 * time.Millisecond)
		}
		b.after(4 * time.Second)
		if got := numbers(b.chainReads()); !slices.Equal(got, []string{"10", "50"}) {
			t.Errorf("asked for %v", got)
		}
	})
}

// The broker does one contract after the other, and an order waits in that queue too. A
// request that is given up here is finished there all the same. So a trader who goes through
// numbers and expiries must not fill it with big reads.
func TestOneBigReadAtATime(t *testing.T) {
	expiries := []market.Date{expiry29, expiry05, expiry05.AddDays(7), expiry05.AddDays(14), expiry05.AddDays(21)}
	strikes := func(n int) ChainNeed { return ChainNeed{Underlying: nifty, Expiry: expiry29, Strikes: n} }
	fifty := func(i int) ChainNeed { return ChainNeed{Underlying: nifty, Expiry: expiries[i], Strikes: 50} }
	for name, test := range map[string]struct {
		first ChainNeed
		every time.Duration
		then  []ChainNeed
	}{
		"fewer strikes":      {strikes(50), 2 * time.Second, []ChainNeed{strikes(45), strikes(40), strikes(35), strikes(30), strikes(25)}},
		"more strikes":       {strikes(10), 2 * time.Second, []ChainNeed{strikes(15), strikes(20), strikes(25), strikes(30), strikes(35), strikes(40)}},
		"there and back":     {strikes(40), 2 * time.Second, []ChainNeed{strikes(45), strikes(40), strikes(45), strikes(40), strikes(45), strikes(40)}},
		"other expiries":     {fifty(0), 6 * time.Second, []ChainNeed{fifty(1), fifty(2), fifty(3), fifty(4), fifty(0)}},
		"off and on screen":  {fifty(0), 6 * time.Second, []ChainNeed{fifty(1), {}, fifty(1), {}, fifty(1)}},
		"and all and expiry": {strikes(45), 6 * time.Second, []ChainNeed{*every, fifty(1), strikes(45), fifty(2), *every}},
	} {
		t.Run(name, func(t *testing.T) {
			onDeskOf(t, ladder(120, expiries...), nil, func(b *bench) {
				watch := func(need ChainNeed) {
					if need == (ChainNeed{}) {
						b.Watch(Needs{})
						return
					}
					b.Watch(Needs{Chain: &need})
				}
				watch(test.first)
				b.after(3 * time.Second)
				before := len(b.server.Requests("/optionchain"))
				b.server.Behave(func(b *fakeoa.Behavior) { b.Queue = 100 * time.Millisecond })
				for _, need := range test.then {
					watch(need)
					b.after(test.every)
				}
				began := time.Now()
				b.client.CloseFull(b.Context(), trade.FullClose{Ref: fakeoa.Call, Product: market.ProductNRML, Side: trade.Sell, Mode: trade.ModeLive})
				waited := time.Since(began)
				b.after(2 * time.Minute)

				big := func(r fakeoa.Request) bool { return r.Body["strike_count"].(json.Number).String() != "10" }
				reads, most := b.server.Requests("/optionchain")[before:], 0
				for i, r := range reads {
					open := 0
					for _, other := range reads[:i+1] {
						if big(other) && (other.Answered.IsZero() || other.Answered.After(r.At)) {
							open++
						}
					}
					most = max(most, open)
				}
				asked := numbers(b.chainReads()[before:])
				b.Logf("%s: %v, %d big ones at once, a close took %v", name, asked, most, waited)
				if most > 1 || waited > 26*time.Second { // a big one of 20 s, and one near the money
					b.Errorf("%s: the broker has %d big reads at once, and a close took %v", name, most, waited)
				}
				last, s := test.then[len(test.then)-1], b.Snapshot()
				if s.Chain == nil || s.Chain.Width != last.Strikes || s.Chain.Expiry != last.Expiry && !last.All || s.At.Sub(s.Chain.At) > 2*time.Minute {
					b.Errorf("%s: in the end it shows %+v", name, s.Chain)
				}
			})
		})
	}
}

// A press while a big read is on its way changes nothing about that read. What it brings is
// shown when more is wanted than there is, and never when the trader has gone back.
func TestAnotherNumberDuringARead(t *testing.T) {
	run := func(name string, answer fakeoa.Fault, then int, rows []int, asks []string) {
		t.Run(name, func(t *testing.T) {
			onDeskOf(t, ladder(214, expiry29), func(s *fakeoa.Server, _ *Config) {
				s.Inject("/optionchain", fakeoa.Fault{}, answer, fakeoa.Slow(3*time.Second))
			}, func(b *bench) {
				watch := func(strikes int) { b.Watch(Needs{Chain: &ChainNeed{Underlying: nifty, Strikes: strikes}}) }
				watch(30)
				b.after(4 * time.Second)
				watch(then)
				var seen []int
				for range 200 {
					if n := len(b.after(100 * time.Millisecond).Chain.Rows); len(seen) == 0 || seen[len(seen)-1] != n {
						seen = append(seen, n)
					}
				}
				if got := numbers(b.chainReads()); !slices.Equal(seen, rows) || len(got) < len(asks) || !slices.Equal(got[:len(asks)], asks) {
					t.Errorf("it shows %v and asked for %v, want %v and %v", seen, got, rows, asks)
				}
				if s := b.Snapshot(); s.Chain.Width != then || s.Chain.Problem != "" {
					t.Errorf("in the end there are %d on each side, problem %q", s.Chain.Width, s.Chain.Problem)
				}
			})
		})
	}
	slow, fails := fakeoa.Slow(10*time.Second), fakeoa.Fault{Hold: 10 * time.Second, Status: http.StatusInternalServerError, Body: `{"status":"error","message":"no"}`, Ignore: true}
	run("more", slow, 50, []int{21, 61, 101}, []string{"10", "30", "50"})
	run("fewer", slow, 15, []int{21, 61, 31}, []string{"10", "30", "15"})
	run("back to what is there", slow, 10, []int{21}, []string{"10", "30", "10"})
	// The pause after a failure is about the number that failed.
	run("more, and it fails", fails, 50, []int{21, 101}, []string{"10", "30", "50"})
	run("back, and it fails", fails, 10, []int{21}, []string{"10", "30", "10"})
}

// What is far away must not make the figures at the money old.
func TestWideReadFails(t *testing.T) {
	for name, fault := range map[string]fakeoa.Fault{
		"an error":   {Hold: 4 * time.Second, Status: http.StatusInternalServerError, Body: `{"status":"error","message":"The broker did not answer"}`, Ignore: true},
		"a refusal":  {Status: http.StatusTooManyRequests, Body: `{"status":"error","message":"Rate limit exceeded"}`, Ignore: true},
		"no answer":  {Hold: 5 * time.Minute, Ignore: true},
		"a dead end": {Hold: 40 * time.Second, Drop: true, Ignore: true},
	} {
		t.Run(name, func(t *testing.T) {
			onDeskOf(t, ladder(214, expiry29), func(s *fakeoa.Server, _ *Config) {
				s.Inject("/optionchain", fakeoa.Fault{}, fault)
			}, func(b *bench) {
				need := ChainNeed{Underlying: nifty, Strikes: 50}
				b.Watch(Needs{Chain: &need})
				b.after(2 * time.Minute) // the longest that a read of a chain may take, and a little
				s := b.Snapshot()
				if len(s.Chain.Rows) != 21 || s.Chain.Width != 10 || s.Chain.Problem != "" || s.At.Sub(s.Chain.At) > 11*time.Second {
					t.Errorf("%d rows, %d on each side, read %v ago, problem %q", len(s.Chain.Rows), s.Chain.Width, s.At.Sub(s.Chain.At), s.Chain.Problem)
				}
				b.after(6 * time.Minute)
				reads := b.chainReads()
				if len(reads) < 20 || reads[1].strikes != "50" {
					t.Errorf("asked for %v", numbers(reads))
					return
				}
				next := slices.IndexFunc(reads[2:], func(r chainRead) bool { return r.strikes == "50" })
				if next < 0 || reads[2+next].at.Sub(reads[1].at) < chainWideAgain || reads[2+next].at.Sub(reads[1].at) > chainWideAgain+110*time.Second {
					t.Errorf("the next wide read is number %d", next)
				}
				if s := b.Snapshot(); s.Chain.Width != 50 || len(s.Chain.Rows) != 101 {
					t.Errorf("after a good one: %d rows, %d on each side", len(s.Chain.Rows), s.Chain.Width)
				}

				// Once the wide rows are there, they stay when a read fails.
				b.server.Refuse("/optionchain", http.StatusInternalServerError, "The broker did not answer")
				before := len(b.chainReads())
				if s := b.after(time.Minute); len(s.Chain.Rows) != 101 || s.Chain.Width != 50 || s.Chain.Problem == "" {
					t.Errorf("with 101 rows on screen a failure leaves %d", len(s.Chain.Rows))
				}
				if got := numbers(b.chainReads()[before:]); len(got) < 4 || slices.Contains(got, "10") {
					t.Errorf("asked for %v", got)
				}
			})
		})
	}
	// Another number is a wish of the trader, and is tried.
	onDeskOf(t, ladder(214, expiry29), func(s *fakeoa.Server, _ *Config) {
		s.Inject("/optionchain", fakeoa.Fault{}, fakeoa.Fault{Status: http.StatusInternalServerError, Body: `{"status":"error","message":"no"}`, Ignore: true})
	}, func(b *bench) {
		b.Watch(Needs{Chain: &ChainNeed{Underlying: nifty, Strikes: 50}})
		b.after(20 * time.Second)
		b.Watch(Needs{Chain: &ChainNeed{Underlying: nifty, Strikes: 15}})
		if s := b.after(2 * time.Second); s.Chain.Width != 15 {
			t.Errorf("%d on each side after the trader asked for 15", s.Chain.Width)
		}
	})
}

// The server answers with success and prices of 0 when the broker refuses the quotes of a
// big chain. The money must stay fresh, and nothing may promise Greeks that were not read.
func TestAWideReadWithoutPricesHasFailed(t *testing.T) {
	for name, need := range map[string]*ChainNeed{"50": {Underlying: nifty, Strikes: 50}, "all": every} {
		t.Run(name, func(t *testing.T) {
			onDeskOf(t, ladder(214, expiry29), nil, func(b *bench) {
				b.server.SetChainPricesUpTo(chainNear)
				b.Watch(Needs{Chain: need})
				b.after(4 * time.Minute)
				s := b.after(time.Second)
				if c := s.Chain; c.Width != chainNear || c.Problem != "" || s.At.Sub(c.At) > 11*time.Second {
					t.Errorf("%d on each side, read %v ago, problem %q", c.Width, s.At.Sub(c.At), c.Problem)
				}
				b.server.SetChainPricesUpTo(0)
				if c := b.after(3 * time.Minute).Chain; c.Width != 50 {
					t.Errorf("%d on each side once the broker answers again", c.Width)
				}
			})
		})
	}
	// Without a price near the money either, the strikes of the wide read are still of use.
	onDeskOf(t, ladder(214, expiry29), nil, func(b *bench) {
		b.server.SetChainPrices(false)
		b.Watch(Needs{Chain: &ChainNeed{Underlying: nifty, Strikes: 50}})
		if c := b.after(10 * time.Second).Chain; len(c.Rows) != 101 || c.Problem == "" {
			t.Errorf("without any price: %d rows, problem %q", len(c.Rows), c.Problem)
		}
	})
}

// The server finishes every read that has begun, so only the first and the last expiry are
// read when the trader turns through them quickly.
func TestTurningQuicklyReadsTwoExpiries(t *testing.T) {
	expiries := []market.Date{expiry29, expiry05}
	onDeskOf(t, ladder(214, expiries...), nil, func(b *bench) {
		need := ChainNeed{Underlying: nifty, Strikes: 10}
		b.Watch(Needs{Chain: &need})
		b.after(2 * time.Second)
		before := len(b.chainReads())
		for i := range 9 {
			next := need
			next.Expiry = expiries[(i+1)%2]
			b.Watch(Needs{Chain: &next})
			b.after(200 * time.Millisecond)
		}
		s := b.after(2 * time.Second)
		if got := len(b.chainReads()) - before; got != 2 || s.Chain.Expiry != expiry05 || len(s.Chain.Rows) != 21 {
			t.Errorf("%d reads, and %d rows of %v", got, len(s.Chain.Rows), s.Chain.Expiry)
		}
	})
}

// A big read holds up the queue at the broker that an order and the position book use.
func TestTicketBeforeTheRest(t *testing.T) {
	onDeskOf(t, ladder(214, expiry29), nil, func(b *bench) {
		need := &ChainNeed{Underlying: nifty, Strikes: 50}
		b.Watch(Needs{Chain: need, Closely: true})
		b.after(3 * time.Second)
		if s := b.Snapshot(); len(s.Chain.Rows) != 21 {
			t.Errorf("the strikes near the money are not there: %d rows", len(s.Chain.Rows))
		}
		positions := b.during(30*time.Second, "/positionbook")
		if got := numbers(b.chainReads()); positions < 28 || slices.Contains(got, "50") {
			t.Errorf("during a ticket the positions were read %d times and the chain with %v", positions, got)
		}
		b.Watch(Needs{Chain: need})
		if s := b.after(time.Second); s.Chain.Width != 50 {
			t.Errorf("after the ticket there are %d on each side", s.Chain.Width)
		}
		// A ticket that opens later keeps the rows as they are, with their age.
		b.Watch(Needs{Chain: need, Closely: true})
		if s := b.after(3 * time.Minute); len(s.Chain.Rows) != 101 || s.At.Sub(s.Chain.At) < 2*time.Minute {
			t.Errorf("%d rows, read %v ago", len(s.Chain.Rows), s.At.Sub(s.Chain.At))
		}
	})
}

// A big read can still wait for its turn when the ticket opens. It must not leave then
// either.
func TestTicketWhileTheRestWaits(t *testing.T) {
	for _, strikes := range []int{50, 10} {
		var pace Pacer
		onDeskOf(t, ladder(214, expiry29), func(s *fakeoa.Server, cfg *Config) { pace = cfg.Pace }, func(b *bench) {
			need := &ChainNeed{Underlying: nifty, Strikes: strikes}
			b.Watch(Needs{Chain: need})
			if s := b.after(300 * time.Millisecond); s.Chain.Width != 10 {
				t.Fatalf("%d: the first read has %d on each side", strikes, s.Chain.Width)
			}
			if strikes == 10 {
				b.after(9 * time.Second) // until just before the next one
			}
			// Charts hold the two places for slow reads.
			for range 2 {
				go func() { _ = pace.Wait(b.Context(), LaneSlow) }()
			}
			b.after(2 * time.Second)
			before := len(b.chainReads())
			if before != 1 {
				t.Fatalf("%d: %v has left already", strikes, numbers(b.chainReads()))
			}
			b.Watch(Needs{Chain: need, Closely: true})
			b.after(100 * time.Millisecond)
			pace.Done(LaneSlow, nil)
			pace.Done(LaneSlow, nil)
			b.after(5 * time.Second)
			want := map[int][]string{50: nil, 10: {"10"}}[strikes] // those at the money go on
			if got := numbers(b.chainReads()[before:]); !slices.Equal(got, want) {
				t.Errorf("%d: during the ticket it asked for %v, want %v", strikes, got, want)
			}
			b.Watch(Needs{Chain: need})
			if s := b.after(time.Second); s.Chain.Width != strikes || len(s.Chain.Rows) != 2*strikes+1 {
				t.Errorf("%d: after the ticket there are %d on each side", strikes, s.Chain.Width)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// All strikes
// ---------------------------------------------------------------------------

var every = &ChainNeed{Underlying: nifty, Strikes: 50, All: true}

// far counts the contracts that no chain read has.
func far(chain *Chain) (n int) {
	for _, row := range chain.Rows {
		for _, leg := range []*ChainLeg{row.Call, row.Put} {
			if leg != nil && leg.Far {
				n++
			}
		}
	}
	return n
}

// inOrder reports whether each strike is there once, the lowest first.
func inOrder(chain *Chain) bool {
	return slices.IsSortedFunc(chain.Rows, func(a, b ChainRow) int { return a.Strike.Cmp(b.Strike) }) &&
		len(slices.CompactFunc(slices.Clone(chain.Rows), func(a, b ChainRow) bool { return a.Strike.Equal(b.Strike) })) == len(chain.Rows)
}

func TestAllStrikes(t *testing.T) {
	onDeskOf(t, ladder(214, expiry29), func(s *fakeoa.Server, _ *Config) {
		s.Inject("/optionchain", fakeoa.Slow(2*time.Second), fakeoa.Slow(20*time.Second))
	}, func(b *bench) {
		b.Watch(Needs{Chain: every})
		if s := b.after(1500 * time.Millisecond); len(s.Chain.Rows) != 0 || b.asked("/search") != 0 {
			t.Errorf("before the first read is there: %d rows and %d searches", len(s.Chain.Rows), b.asked("/search"))
		}
		s := b.after(2 * time.Second)
		if c := s.Chain; len(c.Rows) != 214 || c.Listed != 214 || c.Incomplete || c.Width != 10 || far(c) != 2*(214-21) || !inOrder(c) || c.Names.At.IsZero() || c.Names.Problem != "" {
			t.Errorf("with the wide read on its way: %d rows, %d listed, %d on each side, %d far, list %+v", len(c.Rows), c.Listed, c.Width, far(c), c.Names)
		}
		s = b.after(22 * time.Second)
		if c := s.Chain; len(c.Rows) != 214 || c.Width != 50 || far(c) != 2*(214-101) || !inOrder(c) || !c.AtTheMoney.Equal(dec("24500")) {
			t.Errorf("then: %d rows, %d on each side, %d far, %s at the money", len(c.Rows), c.Width, far(c), c.AtTheMoney)
		}
		for i, row := range s.Chain.Rows {
			for right, leg := range map[market.Right]*ChainLeg{market.Call: row.Call, market.Put: row.Put} {
				if in := leg.Instrument; in.Ref != step(expiry29, i, right) || !in.LotSize.Equal(dec("65")) || !in.TickSize.Equal(dec("0.05")) || leg.Far != (i < 60 || i > 160) {
					t.Errorf("strike %d has %+v", i, leg)
				}
			}
		}
		search := b.server.Requests("/search")[0]
		if body := search.Body; body["query"] != "NIFTY29DEC26" || body["exchange"] != "NFO" {
			t.Errorf("asked for %v", body)
		}
		if wide := b.chainReads()[1]; !search.At.Before(wide.at) {
			t.Error("the wide read did not wait for the search, which costs the broker nothing")
		}
		// Prices come for the rows on screen only, and the open interest with them.
		b.Watch(Needs{Chain: every, Prices: page(expiry29, 200, 214)})
		s = b.after(2 * time.Second)
		p := s.Prices[step(expiry29, 213, market.Put)]
		if !p.Last.Equal(dec("313")) || !p.OpenInterest.Valid || s.At.Sub(p.InterestAt) > 2*time.Second {
			t.Errorf("a price far from the money: %+v", p)
		}
		if _, there := s.Prices[step(expiry29, 5, market.Call)]; there {
			t.Error("a price was read for a row that was never on screen")
		}
		// They stay when the row leaves the screen.
		b.Watch(Needs{Chain: every})
		if got := b.after(time.Minute).Prices[step(expiry29, 213, market.Put)]; !got.Last.Equal(dec("313")) {
			t.Errorf("a minute later the price is %+v", got)
		}
		if b.asked("/search") != 1 {
			t.Errorf("%d searches in the first two minutes", b.asked("/search"))
		}
		// The server can have a new list two minutes after the login, and then in an hour.
		b.after(20 * time.Minute)
		if b.asked("/search") != 2 || b.asked("/symbol") != 0 {
			t.Errorf("%d searches and %d reads of one contract", b.asked("/search"), b.asked("/symbol"))
		}
		b.after(45 * time.Minute)
		if b.asked("/search") != 3 {
			t.Errorf("%d searches after more than an hour", b.asked("/search"))
		}
	})
}

// The search finds more than was looked for. A name that only looks like it is not a
// contract of this chain, and an order for it would be one for something else.
func TestStrikesOfAnotherName(t *testing.T) {
	contracts := slices.Concat(ladder(60, expiry29, expiry05), fakeoa.ContractsFrom(expiry29)[6:7], // the future
		fakeoa.Ladder("BANKNIFTY", "NFO", expiry29, "19000", "100", 80), fakeoa.Ladder("NIFTY", "BFO", expiry29, "10000", "50", 40))
	onDeskOf(t, contracts, nil, func(b *bench) {
		b.Watch(Needs{Chain: &ChainNeed{Underlying: nifty, Expiry: expiry29, Strikes: 50, All: true}})
		s := b.after(5 * time.Second)
		if wrong := foreign(s.Chain, expiry29); len(s.Chain.Rows) != 60 || len(wrong) != 0 || s.Chain.Incomplete {
			t.Errorf("%d rows, not of this chain: %v", len(s.Chain.Rows), wrong)
		}
	})
}

// Nor does it matter what a server sends that does not keep to what it was asked for.
func TestListOfAnotherChain(t *testing.T) {
	row := func(symbol, exchange, typ, strike string) string {
		return fmt.Sprintf(`{"symbol":%q,"exchange":%q,"instrumenttype":%q,"strike":%s,"expiry":"29-DEC-26","lotsize":65,"tick_size":0.05}`, symbol, exchange, typ, strike)
	}
	rows := []string{
		row("NIFTY29DEC2618000CE", "NFO", "CE", "18000"), row("NIFTY29DEC2618050CE", "BFO", "CE", "18050"), row("NIFTY05JAN2718100CE", "NFO", "CE", "18100"),
		row("BANKNIFTY29DEC2618150CE", "NFO", "CE", "18150"), row("NIFTY29DEC26FUT", "NFO", "FUT", "18200"), row("NIFTY", "NSE_INDEX", "INDEX", "18250"),
	}
	onDeskOf(t, ladder(60, expiry29), func(s *fakeoa.Server, _ *Config) {
		s.Inject("/search", fakeoa.Fault{Status: http.StatusOK, Ignore: true, Body: `{"status":"success","data":[` + strings.Join(rows, ",") + `]}`})
	}, func(b *bench) {
		b.Watch(Needs{Chain: every})
		if c := b.after(5 * time.Second).Chain; c.Listed != 1 || !c.Incomplete || len(c.Rows) != 52 || !c.Rows[0].Strike.Equal(dec("18000")) || len(foreign(c, expiry29)) != 0 {
			t.Errorf("%d listed, not of this chain: %v", c.Listed, foreign(c, expiry29))
		}
	})
}

// The server sends at most 500. What is there is shown, and never as if it were all.
func TestLongListOfStrikes(t *testing.T) {
	onDeskOf(t, ladder(300, expiry29), nil, func(b *bench) {
		b.Watch(Needs{Chain: every})
		s := b.after(5 * time.Second)
		if c := s.Chain; !c.Incomplete || len(c.Rows) != 250 || !inOrder(c) || c.Width != 50 {
			t.Errorf("%d rows of 300, not all: %t", len(c.Rows), c.Incomplete)
		}
		if n := b.during(10*time.Minute, "/search"); n != 1 { // two minutes after the login
			t.Errorf("%d searches more", n)
		}
	})
	// A server with a lower limit does not say so. The contracts of the chain that are
	// missing in the list do.
	onDeskOf(t, ladder(214, expiry29), func(s *fakeoa.Server, _ *Config) {
		s.Behave(func(b *fakeoa.Behavior) { b.SearchMost = 40 })
	}, func(b *bench) {
		b.Watch(Needs{Chain: every})
		if c := b.after(5 * time.Second).Chain; !c.Incomplete || len(c.Rows) != 20+101 || c.Listed != 20 || !inOrder(c) {
			t.Errorf("%d rows, %d listed, not all: %t", len(c.Rows), c.Listed, c.Incomplete)
		}
	})
}

// Whether the list was cut can be told from its order.
func TestListWithForeignRowsIsWhole(t *testing.T) {
	named := func(prefix string, count int) (found []market.Instrument) {
		for range count {
			found = append(found, market.Instrument{Ref: market.Ref{Exchange: "NFO", Symbol: prefix + "29DEC2624500CE"}})
		}
		return found
	}
	for name, test := range map[string]struct {
		found []market.Instrument
		cut   bool
	}{
		"few":                            {named("NIFTY", 499), false},
		"none":                           {nil, false},
		"as many as the server sends":    {named("NIFTY", 500), true},
		"others after them":              {slices.Concat(named("NIFTY", 480), named("BANKNIFTY", 20)), false},
		"others before them":             {slices.Concat(named("BANKNIFTY", 20), named("NIFTY", 480)), true},
		"others between them":            {slices.Concat(named("NIFTY", 200), named("BANKNIFTY", 20), named("NIFTY", 280)), true},
		"no order, and others at an end": {slices.Concat(named("NIFTY", 200), named("BANKNIFTY", 20), named("NIFTY", 270), named("BANKNIFTY", 10)), true},
		"only others":                    {named("BANKNIFTY", 500), true},
	} {
		if got := maybeCut(test.found, "NIFTY29DEC26"); got != test.cut {
			t.Errorf("%s: cut is %t", name, got)
		}
	}
	contracts := slices.Concat(ladder(214, expiry29), fakeoa.Ladder("BANKNIFTY", "NFO", expiry29, "19000", "100", 80))
	onDeskOf(t, contracts, nil, func(b *bench) {
		b.Watch(Needs{Chain: every})
		if c := b.after(5 * time.Second).Chain; c.Incomplete || len(c.Rows) != 214 {
			t.Errorf("%d rows, not all: %t", len(c.Rows), c.Incomplete)
		}
	})
}

// The exchange has added strikes since the list was read.
func TestListWithoutAContract(t *testing.T) {
	onDeskOf(t, ladder(214, expiry29), func(s *fakeoa.Server, _ *Config) {
		s.Behave(func(b *fakeoa.Behavior) { b.SearchMost = 2 * 111 }) // up to the money
	}, func(b *bench) {
		b.Watch(Needs{Chain: every})
		c := b.after(5 * time.Second).Chain
		if !c.Incomplete || len(c.Rows) != 161 || !inOrder(c) || c.Rows[160].Call == nil || c.Rows[160].Call.Far {
			t.Errorf("%d rows, not all: %t", len(c.Rows), c.Incomplete)
		}
		if n := b.during(50*time.Second, "/search"); n != 0 {
			t.Errorf("asked again %d times in the first minute", n)
		}
		if n := b.during(5*time.Minute, "/search"); n != 5 {
			t.Errorf("asked again %d times in 5 minutes", n)
		}
		b.server.Behave(func(b *fakeoa.Behavior) { b.SearchMost = 0 })
		if c := b.after(70 * time.Second).Chain; c.Incomplete || len(c.Rows) != 214 {
			t.Errorf("in the end %d rows, not all: %t", len(c.Rows), c.Incomplete)
		}
		if n := b.during(10*time.Minute, "/search"); n != 0 {
			t.Errorf("then it asked %d times more", n)
		}
	})
}

func TestListFails(t *testing.T) {
	apart := func(b *bench) (waits []time.Duration) {
		requests := b.server.Requests("/search")
		for i := range requests[1:] {
			waits = append(waits, requests[i+1].At.Sub(requests[i].At).Round(time.Second))
		}
		return waits
	}
	onDeskOf(t, ladder(214, expiry29), func(s *fakeoa.Server, _ *Config) {
		s.Refuse("/search", http.StatusInternalServerError, "The list is not there")
	}, func(b *bench) {
		b.Watch(Needs{Chain: every})
		if c := b.after(35 * time.Second).Chain; len(c.Rows) != 101 || c.Listed != 0 || c.Problem != "" || c.Names.Problem != "The list is not there" || !c.Names.At.IsZero() {
			t.Errorf("%d rows, %d listed, %+v", len(c.Rows), c.Listed, c.Names)
		}
		if waits := apart(b); !slices.Equal(waits, []time.Duration{10 * time.Second, 10 * time.Second, 10 * time.Second}) {
			t.Errorf("tried again after %v", waits)
		}
		b.server.Refuse("/search", 0, "")
		if c := b.after(11 * time.Second).Chain; len(c.Rows) != 214 || c.Names.Problem != "" {
			t.Errorf("%d rows, %+v", len(c.Rows), c.Names)
		}
		// One that is there stays when reading it again fails.
		b.server.Refuse("/search", http.StatusInternalServerError, "The list is not there")
		if c := b.after(62 * time.Minute).Chain; len(c.Rows) != 214 || c.Listed != 214 || c.Names.Problem == "" {
			t.Errorf("after an hour: %d rows, %d listed, %+v", len(c.Rows), c.Listed, c.Names)
		}
	})
	onDeskOf(t, ladder(214, expiry29), func(s *fakeoa.Server, _ *Config) {
		s.Refuse("/search", http.StatusTooManyRequests, "Rate limit exceeded")
	}, func(b *bench) {
		b.Watch(Needs{Chain: every})
		b.after(150 * time.Second)
		if waits := apart(b); len(waits) < 5 || !slices.Equal(waits[:5], []time.Duration{10 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second, time.Minute}) {
			t.Errorf("after refusals it tried again after %v", waits)
		}
	})
	onDeskOf(t, ladder(214, expiry29), func(s *fakeoa.Server, _ *Config) {
		s.Inject("/search", slices.Repeat([]fakeoa.Fault{{Status: http.StatusOK, Ignore: true, Body: `{"status":"success","message":"No matching symbols found","data":[]}`}}, 3)...)
	}, func(b *bench) {
		b.Watch(Needs{Chain: every})
		if c := b.after(130 * time.Second).Chain; len(c.Rows) != 101 || c.Listed != 0 || c.Names.At.IsZero() || c.Names.Problem != "" {
			t.Errorf("without names: %d rows, %d listed, %+v", len(c.Rows), c.Listed, c.Names)
		}
		if waits := apart(b); !slices.Equal(waits, []time.Duration{time.Minute, time.Minute}) {
			t.Errorf("an empty list was read again after %v", waits)
		}
		if c := b.after(70 * time.Second).Chain; len(c.Rows) != 214 {
			t.Errorf("in the end %d rows", len(c.Rows))
		}
	})
}

// The strikes and their prices are of use without the chain.
func TestListWithoutAChain(t *testing.T) {
	onDeskOf(t, ladder(214, expiry29, expiry05), func(s *fakeoa.Server, _ *Config) {
		s.Refuse("/optionchain", http.StatusInternalServerError, "The broker did not answer")
	}, func(b *bench) {
		b.Watch(Needs{Chain: every})
		if c := b.after(4 * time.Second).Chain; len(c.Rows) != 214 || c.Width != 0 || far(c) != 428 || !c.AtTheMoney.IsZero() || c.Problem != "The broker did not answer" {
			t.Errorf("%d rows, %d on each side, %s at the money, problem %q", len(c.Rows), c.Width, c.AtTheMoney, c.Problem)
		}
		b.Watch(Needs{Chain: every, Prices: page(expiry29, 100, 120)})
		if s := b.after(2 * time.Second); !s.Prices[step(expiry29, 110, market.Call)].Last.Equal(dec("210")) {
			t.Errorf("no price: %+v", s.Prices)
		}
		b.server.Refuse("/optionchain", 0, "")
		if c := b.after(20 * time.Second).Chain; len(c.Rows) != 214 || c.Width != 50 || far(c) != 2*(214-101) || !c.AtTheMoney.Equal(dec("24500")) {
			t.Errorf("then %d rows, %d on each side, %d far", len(c.Rows), c.Width, far(c))
		}
		// The same with a list that is known already.
		b.server.Refuse("/optionchain", http.StatusInternalServerError, "The broker did not answer")
		b.Watch(Needs{Chain: &ChainNeed{Underlying: nifty, Expiry: expiry05, Strikes: 50, All: true}})
		b.after(2 * time.Second)
		b.Watch(Needs{Chain: every})
		if c := b.after(2 * time.Second).Chain; len(c.Rows) != 214 || c.Width != 0 {
			t.Errorf("back again there are %d rows, %d on each side", len(c.Rows), c.Width)
		}
	})
}

// A wide read that fails leaves the strikes and their prices, and the figures near the
// money go on.
func TestWideReadFailsWithAllStrikes(t *testing.T) {
	onDeskOf(t, ladder(214, expiry29), nil, func(b *bench) {
		b.Watch(Needs{Chain: every})
		b.after(5 * time.Second)
		b.server.Inject("/optionchain", fakeoa.Fault{Status: http.StatusInternalServerError, Body: `{"status":"error","message":"no"}`, Ignore: true})
		s := b.after(time.Minute)
		if c := s.Chain; len(c.Rows) != 214 || c.Width != 10 || far(c) != 2*(214-21) || c.Problem != "" || s.At.Sub(c.At) > 11*time.Second {
			t.Errorf("%d rows, %d on each side, %d far, read %v ago, problem %q", len(c.Rows), c.Width, far(c), s.At.Sub(c.At), c.Problem)
		}
		// 50 on each side again is a wish of the trader, and is tried.
		b.Watch(Needs{Chain: &ChainNeed{Underlying: nifty, Strikes: 50}})
		if c := b.after(2 * time.Second).Chain; len(c.Rows) != 101 || c.Width != 50 {
			t.Errorf("without all: %d rows, %d on each side", len(c.Rows), c.Width)
		}
	})
	// Without a list the 101 rows of the last read are all there is.
	onDeskOf(t, ladder(214, expiry29), func(s *fakeoa.Server, _ *Config) {
		s.Refuse("/search", http.StatusInternalServerError, "no list")
	}, func(b *bench) {
		b.Watch(Needs{Chain: every})
		b.after(5 * time.Second)
		b.server.Inject("/optionchain", fakeoa.Fault{Status: http.StatusInternalServerError, Body: `{"status":"error","message":"no"}`, Ignore: true})
		b.after(30 * time.Second)
		if c := b.Snapshot().Chain; len(c.Rows) != 101 || c.Width != 50 || slices.Contains(numbers(b.chainReads())[1:], "10") {
			t.Errorf("without a list: %d rows, asked for %v", len(c.Rows), numbers(b.chainReads()))
		}
	})
}

// Between 50 and all the server is asked for nothing it has not said already.
func TestAllAndBack(t *testing.T) {
	onDeskOf(t, ladder(214, expiry29), nil, func(b *bench) {
		fifty := &ChainNeed{Underlying: nifty, Strikes: 50}
		b.Watch(Needs{Chain: fifty})
		b.after(3 * time.Second)
		before := len(b.chainReads())
		b.Watch(Needs{Chain: every})
		if c := b.after(700 * time.Millisecond).Chain; len(c.Rows) != 214 {
			t.Errorf("all: %d rows", len(c.Rows))
		}
		b.Watch(Needs{Chain: fifty})
		s := b.after(200 * time.Millisecond)
		if c := s.Chain; len(c.Rows) != 101 || c.Listed != 0 || c.Incomplete || far(c) != 0 {
			t.Errorf("50 again: %d rows, %d listed", len(c.Rows), c.Listed)
		}
		b.Watch(Needs{Chain: every})
		if c := b.after(200 * time.Millisecond).Chain; len(c.Rows) != 214 || c.Names.At.IsZero() {
			t.Errorf("all again: %d rows", len(c.Rows))
		}
		if len(b.chainReads()) != before || b.asked("/search") != 1 {
			t.Errorf("%d chains and %d searches", len(b.chainReads())-before, b.asked("/search"))
		}
	})
	// A known list does not come before the money, or the rows would jump.
	onDeskOf(t, ladder(214, expiry29, expiry05), nil, func(b *bench) {
		need := func(expiry market.Date, all bool) Needs {
			return Needs{Chain: &ChainNeed{Underlying: nifty, Expiry: expiry, Strikes: 50, All: all}}
		}
		b.Watch(need(expiry29, true))
		b.after(3 * time.Second)
		b.Watch(need(expiry05, true))
		b.after(3 * time.Second)
		slowChains(b.server, 3*time.Second)
		b.Watch(need(expiry29, true))
		b.after(time.Second)
		b.Watch(need(expiry29, false))
		b.after(time.Second)
		b.Watch(need(expiry29, true))
		if c := b.after(500 * time.Millisecond).Chain; len(c.Rows) != 0 || !c.Busy {
			t.Errorf("%d rows before the first read is there", len(c.Rows))
		}
		if c := b.after(1500 * time.Millisecond).Chain; len(c.Rows) != 214 || b.asked("/search") != 2 {
			t.Errorf("then %d rows after %d searches", len(c.Rows), b.asked("/search"))
		}
	})
}

// A coin has fractional strikes, lots and prices, at an exchange that never closes.
func TestCryptoStrikes(t *testing.T) {
	coin := market.Ref{Exchange: "CRYPTO", Symbol: "XRP"}
	contracts := append(fakeoa.ContractsFrom(), fakeoa.Ladder("XRP", "CRYPTO", expiry29, "0.5", "0.025", 140)...)
	for i := range contracts {
		if contracts[i].Exchange == "CRYPTO" && contracts[i].Strike.IsPositive() {
			contracts[i].LotSize, contracts[i].TickSize, contracts[i].Start = dec("0.1"), dec("0.0001"), dec("0.0375")
		}
	}
	onDeskOf(t, contracts, nil, func(b *bench) {
		need := &ChainNeed{Underlying: coin, Strikes: 50, All: true}
		last := market.Ref{Exchange: "CRYPTO", Symbol: "XRP29DEC263.975PE"}
		b.Watch(Needs{Chain: need, Prices: []market.Ref{last}})
		s := b.after(5 * time.Second)
		c := s.Chain
		if len(c.Rows) != 140 || c.Incomplete || !inOrder(c) || !c.Rows[139].Strike.Equal(dec("3.975")) {
			t.Fatalf("%d rows, not all: %t", len(c.Rows), c.Incomplete)
		}
		if in := c.Rows[139].Put.Instrument; in.Ref != last || !in.LotSize.Equal(dec("0.1")) || !in.TickSize.Equal(dec("0.0001")) || !c.Rows[139].Put.Far {
			t.Errorf("the last strike has %+v", in)
		}
		if p := s.Prices[last]; !p.Last.Equal(dec("0.0375")) || p.Volume.Valid && p.Volume.Decimal.IsNegative() {
			t.Errorf("its price is %+v", p)
		}
	})
}
