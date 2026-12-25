package engine

import (
	"testing"
	"time"
	"unsafe"

	"github.com/marketcalls/openalgo-cli/internal/stream"
)

// setClock returns a time with both clocks, as time.Now gives them, after the clock
// of the computer was set forward or back: only the wall clock moves then. Nothing in
// the package time makes such a value, so its first word is changed, which holds the
// seconds of the wall clock from the 31st bit on.
func setClock(t *testing.T, at time.Time, by time.Duration) time.Time {
	t.Helper()
	moved := at
	*(*uint64)(unsafe.Pointer(&moved)) += uint64(int64(by/time.Second)) << 30
	if moved.Sub(at) != 0 || moved.Round(0).Sub(at.Round(0)) != by {
		t.Fatalf("this version of Go keeps its times in another way: %v and %v", at, moved)
	}
	return moved
}

// The clock of the computer is set while a position is open, by the trader or by a
// time server. Live prices go on, and so does the stop.
func TestClockThatIsSet(t *testing.T) {
	for _, by := range []time.Duration{-5 * time.Minute, -2 * time.Second, -26 * time.Hour, 2 * time.Second} {
		t.Run(by.String(), func(t *testing.T) {
			b := newBench(t)
			b.open()
			b.ticking = false
			start := time.Now() // from here on the core gets both clocks
			tick := func(after, set time.Duration, last string) bool {
				now := setClock(t, start.Add(after), set)
				b.core.price(now, stream.Tick{Ref: call, Level: stream.ModeQuote, Last: dec(last), ReceivedAt: now})
				return b.contract(call).exit != nil
			}
			b.core.wall = start.Round(0)
			for _, p := range b.core.prices {
				p.restart(start)
			}
			if tick(time.Second, 0, "100") || tick(2*time.Second, by, "95") {
				b.fail("closed too early")
			}
			if !tick(3*time.Second, by, "89") {
				b.fail("the stop at 90 did not fire at 89: the price is %s", b.core.prices[call].last.value)
			}
		})
	}
}

// A frame that waited in this program since before a sleep is still not a price of
// now, whatever the clocks say.
func TestPriceFromBeforeASleep(t *testing.T) {
	b := newBench(t)
	b.open()
	b.ticking = false
	start := time.Now()
	b.core.wall = start.Round(0)
	for _, p := range b.core.prices {
		p.restart(start)
	}
	received := start.Add(time.Second)
	// The clock that measures stands still during the sleep, and the other goes on.
	now := setClock(t, start.Add(1100*time.Millisecond), time.Hour)
	b.core.price(now, stream.Tick{Ref: call, Level: stream.ModeQuote, Last: dec("80"), ReceivedAt: received})
	if p := b.core.prices[call]; !p.last.at.IsZero() || b.contract(call).exit != nil {
		b.fail("an old price was taken: %+v", p.last)
	}
	// A short sleep is within the time a price is good for.
	b.core.price(setClock(t, start.Add(1200*time.Millisecond), time.Hour), stream.Tick{Ref: call, Level: stream.ModeQuote, Last: dec("80"), ReceivedAt: setClock(t, start.Add(1050*time.Millisecond), time.Hour)})
	if p := b.core.prices[call]; !p.last.at.IsZero() {
		b.fail("a price from before the end of the sleep was taken: %+v", p.last)
	}
}
