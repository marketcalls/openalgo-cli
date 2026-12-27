package engine

import (
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/stream"
)

// The order book is asked for while entries are limit orders and the live connection has
// said nothing for a while about the sides that a limit is worked out from.

func (b *bench) depthReads(seconds float64) int {
	before := b.calls["depth"]
	b.wait(seconds)
	return b.calls["depth"] - before
}

func (b *bench) wantDepthReads(seconds float64, low, high int) {
	b.t.Helper()
	if n := b.depthReads(seconds); n < low || n > high {
		b.fail("the order book was asked for %d times in %v s, want %d to %d", n, seconds, low, high)
	}
}

func TestDepthIsReadForAQuietContract(t *testing.T) {
	b := newBench(t)
	b.limits("2%")
	b.wantDepthReads(10, 0, 0)                                // the live connection says it all
	b.server.silent[call], b.server.noBook[call] = true, true // the quotes have no bid and ask
	b.wantDepthReads(2.8, 0, 0)
	b.wantDepthReads(10, 2, 4) // each answer is good for three seconds
	if limit := b.snapshot().Setup.Panels[0].BuyLimit; !limit.Equal(dec("102.05")) {
		b.fail("the limit is %s", limit)
	}
	b.server.setPrice(call, dec("104"))
	b.wait(4)
	if limit := b.snapshot().Setup.Panels[0].BuyLimit; !limit.Equal(dec("106.10")) { // 104.05 and 2%
		b.fail("the limit is %s", limit)
	}
}

// The quotes of many servers have no bid and ask.
func TestAPressAfterAQuietTime(t *testing.T) {
	b := newBench(t)
	b.limits("2%")
	b.server.noBook[call], b.server.silent[call] = true, true
	b.turnOn()
	b.wait(20)
	b.buy()
	b.wait(3)
	b.wantHeld(call, 65)
}

func TestNobodyOffersIt(t *testing.T) {
	b := newBench(t)
	b.limits("2%")
	b.server.silent[call] = true
	b.server.setBook(call, simPrice{last: dec("100"), bid: dec("99.95")})
	b.wait(8)
	if p := b.snapshot().Setup.Panels[0]; !p.BuyLimit.IsZero() || !p.SellLimit.Equal(dec("98")) {
		b.fail("the limits are %s and %s", p.BuyLimit, p.SellLimit)
	}
	b.wantDepthReads(5, 4, 6) // once a second, in case somebody comes
}

func TestDepthOfTwoContractsIsReadInTurn(t *testing.T) {
	b := newBench(t)
	b.limits("2%")
	for _, ref := range []market.Ref{call, put} {
		b.server.silent[ref] = true
		b.server.setBook(ref, simPrice{last: dec("100")})
	}
	b.wait(4)
	b.wantDepthReads(10, 9, 11)
	b.server.setPrice(call, dec("100"))
	b.server.setPrice(put, dec("100"))
	b.wait(2.5)
	if p := b.snapshot().Setup.Panels; p[0].BuyLimit.IsZero() || p[1].BuyLimit.IsZero() {
		b.fail("the limits are %s and %s", p[0].BuyLimit, p[1].BuyLimit)
	}
}

func TestDepthIsNotRead(t *testing.T) {
	for name, prepare := range map[string]func(*bench){
		"for market orders":  func(b *bench) { b.send(SetEntryCap{}) },
		"in a closed market": func(b *bench) { b.server.closedNow = true; b.core.timingsAt = time.Time{} },
		"without the live connection": func(b *bench) {
			b.step(func() { b.core.connection(stream.State{Status: stream.Connecting, At: b.now}) })
		},
		"after the quotes were not read": func(b *bench) { b.server.noQuotes = true },
		"while another terminal trades": func(b *bench) {
			b.kill()
			b.disk.holder = &store.Holder{PID: 77}
			b.boot()
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.limits("2%")
			prepare(b)
			b.wait(2)
			b.server.silent[call], b.server.silent[put] = true, true
			b.wait(6) // the quotes are read when the price is 5 s old
			b.wantDepthReads(20, 0, 0)
		})
	}
}

func TestDepthThatCannotBeRead(t *testing.T) {
	b := newBench(t)
	b.limits("2%")
	b.server.silent[call], b.server.noBook[call], b.server.noDepth = true, true, true
	b.wait(4)
	b.wantDepthReads(20, 4, 5) // every five seconds
}

// A price of the live connection is newer than an answer that was asked for before it.
func TestAnOldDepthChangesNothing(t *testing.T) {
	b := newBench(t)
	b.limits("2%")
	b.server.silent[call], b.server.slowDepth = true, 2*time.Second
	b.until("the request", func() bool { return b.calls["depth"] == 1 })
	b.wait(0.1)
	b.server.silent[call] = false
	b.price(call, "110")
	b.server.silent[call] = true
	b.wait(2)
	if limit := b.snapshot().Setup.Panels[0].BuyLimit; !limit.Equal(dec("112.25")) { // 110.05 and 2%
		b.fail("the limit is %s", limit)
	}
}

// Nothing from before a sleep counts afterwards, and an answer that was asked for before it
// does not either.
func TestADepthFromBeforeASleep(t *testing.T) {
	b := newBench(t)
	b.limits("2%")
	b.server.silent[call], b.server.slowDepth = true, 2*time.Second
	b.until("the request", func() bool { return b.calls["depth"] == 1 })
	b.wait(0.1)
	b.server.noDepth, b.server.noQuotes = true, true
	b.sleep(6)
	b.wait(0.5)
	if p := b.core.priceOf(call); !p.bid.at.IsZero() || !p.ask.at.IsZero() {
		b.fail("the bid %s and the ask %s are from before the sleep", p.bid.value, p.ask.value)
	}
}

// An answer can be on its way for seconds. What it says is as old as the question then, and
// that decides whether a limit can still be worked out from it. Seed 1021518 of the random
// sessions found this.
func TestLimitFromASlowAnswer(t *testing.T) {
	b := newBench(t)
	b.limits("2%")
	b.turnOn()
	b.server.silent[call], b.server.slowDepth = true, 3*time.Second
	b.until("the request", func() bool { return b.calls["depth"] == 1 })
	b.wait(0.1)
	b.server.noDepth, b.server.noQuotes = true, true
	b.wait(3.4) // the answer is here since 0.4 seconds
	b.buy()
	b.wait(0.5)
	b.wantSent("entry BUY 65 limit 102.05")
	b.wait(2.5)
	b.buy() // since 3.4 seconds
	b.wait(1)
	b.wantSent("entry BUY 65 limit 102.05")
	b.wantMessage("there is no fresh ask, so no limit can be worked out")
}
