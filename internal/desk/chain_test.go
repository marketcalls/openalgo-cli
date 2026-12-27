package desk

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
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
	for _, need := range []ChainNeed{{Strikes: 50}, {Strikes: 0}, {Strikes: -3}, {Strikes: 500}} {
		onDeskOf(t, ladder(214, expiry29), nil, func(b *bench) {
			need.Underlying = nifty
			b.Watch(Needs{Chain: &need})
			b.after(10 * time.Minute)
			reads := numbers(b.chainReads())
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
	onDeskOf(t, ladder(214, expiry29, expiry05), func(s *fakeoa.Server, _ *Config) {
		s.Inject("/optionchain", fakeoa.Slow(time.Second), fakeoa.Slow(20*time.Second), fakeoa.Slow(2*time.Second), fakeoa.Slow(20*time.Second))
	}, func(b *bench) {
		b.Watch(Needs{Chain: &ChainNeed{Underlying: nifty, Expiry: expiry29, Strikes: 50}})
		if s := b.after(5 * time.Second); len(s.Chain.Rows) != 21 {
			t.Errorf("%d rows while the wide read is on its way", len(s.Chain.Rows))
		}
		b.Watch(Needs{Chain: &ChainNeed{Underlying: nifty, Expiry: expiry05, Strikes: 50}})
		for i := range 400 {
			s := b.after(100 * time.Millisecond)
			if wrong := foreign(s.Chain, expiry05); len(wrong) > 0 {
				t.Errorf("after %d ms %v is shown", 100*i, wrong[0])
				return
			}
		}
		if s := b.Snapshot(); len(s.Chain.Rows) != 101 || s.Chain.Width != 50 {
			t.Errorf("in the end there are %d rows", len(s.Chain.Rows))
		}
		if got := numbers(b.chainReads()); len(got) < 4 || !slices.Equal(got[:4], []string{"10", "50", "10", "50"}) {
			t.Errorf("asked for %v", got)
		}
	})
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
