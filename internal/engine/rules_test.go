package engine

import (
	"testing"

	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// openTwo opens two lots, 130, and waits until the server shows them.
func (b *bench) openTwo() {
	b.t.Helper()
	b.send(ChangeLots{By: 1})
	b.turnOn()
	b.buy()
	b.wait(3)
	b.wantHeld(call, 130)
}

// These tests each hold one safety rule that could be removed without any other test
// noticing it.

// A second terminal must never act on the stops the first one has saved. It does not
// load them, and even with one it sends nothing.
func TestSecondWindowRunsNoStops(t *testing.T) {
	for name, loaded := range map[string]bool{"saved by the first": false, "in memory": true} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.open()
			b.wait(3)
			sent := len(b.server.requests)
			stop := *b.contract(call).stop
			b.kill()
			b.disk.holder = &store.Holder{PID: 77}
			b.boot()
			b.wait(5)
			if p, ok := b.snapshot().Position(b.key(call)); !ok || p.Stop.State != StopWatching {
				b.fail("the position is %+v, and this terminal cannot know its stop", p)
			}
			if loaded {
				b.contract(call).stop = &stop
			}
			b.price(call, "95")
			b.wait(1)
			b.price(call, "85")
			b.wait(2)
			b.price(call, "130") // and past the target
			b.wait(5)
			if got := b.server.requests[sent:]; len(got) > 0 {
				b.fail("a terminal that only watches sent %q", got)
			}
			b.wantHeld(call, 65)
		})
	}
}

// Everything that sends an order waits for a position that was read after the computer
// woke. Here the position was closed elsewhere during the sleep, and the first read
// takes a while. A close sent before it could reach a position nobody has seen.
func TestNothingIsSentBeforeTheFirstReadAfterASleep(t *testing.T) {
	for name, act := range map[string]func(*bench){
		"a stop": func(b *bench) {
			b.contract(call).verify = false // as after a price on the good side
			b.price(call, "85")
		},
		"x":  func(b *bench) { b.close(call) },
		"h":  func(b *bench) { b.half(call) },
		"F6": func(b *bench) { b.send(CloseAll{PressedAt: b.now}) },
	} {
		for how, away := range map[string]func(*bench){
			"asleep": func(b *bench) { b.sleep(30) },
			"in the other mode": func(b *bench) {
				b.server.switchElsewhere()
				b.until("the other mode", func() bool { return b.core.mode == trade.ModeSandbox })
				b.server.switchElsewhere()
				b.until("the mode it had", func() bool { return b.core.mode == trade.ModeLive })
			},
		} {
			t.Run(name+", "+how, func(t *testing.T) {
				b := newBench(t)
				b.openTwo()
				b.server.elsewhere(call, -130)
				b.server.badBook = true
				away(b)
				b.wait(0.5)
				b.wantMode(trade.ModeLive)
				act(b)
				b.wait(2)
				b.wantSent("entry BUY 130")
				b.server.badBook = false
				b.wait(8)
				b.wantSent("entry BUY 130")
				b.wantHeld(call, 0)
			})
		}
	}
}

// A close that finds nothing to close does not turn into an entry.
func TestNoReversalAfterACloseThatDidNothing(t *testing.T) {
	b := newBench(t)
	b.open()
	b.wait(3)
	b.server.emptyBook = true // the server works a close out from its own book
	b.reverse(call)
	b.wait(0.4)
	b.server.emptyBook = false
	b.wait(2)
	for _, r := range b.server.requests[1:] {
		if r != "reverse CLOSE" {
			b.fail("sent %q", b.server.requests)
		}
	}
	if held := b.server.account().held(call); held.IsNegative() {
		b.fail("the account holds %s", held)
	}
}

// Half of a position waits at the broker while somebody else closes all of it. Left
// there it would open a position the other way, so it is cancelled within seconds.
func TestHalfIsCancelledWhenThePositionIsGone(t *testing.T) {
	b := newBench(t)
	b.openTwo()
	b.next(fate{parts: []float64{}}) // it waits
	b.half(call)
	b.wait(0.7)
	b.server.elsewhere(call, -130)
	b.wait(1.6)
	if b.server.cancels == 0 {
		b.fail("the order to sell half was not cancelled")
	}
	b.wait(3)
	b.wantHeld(call, 0)
	b.wantNothingBroken()
}

// After a sleep scalping can be turned on before the positions were read. An entry waits
// for them, because it could be on top of a position nobody has seen.
func TestNoEntryBeforeTheFirstReadAfterASleep(t *testing.T) {
	b := newBench(t)
	b.openTwo()
	b.server.elsewhere(call, 130)
	b.server.badBook = true
	b.sleep(30)
	b.turnOn()
	b.buy()
	b.wait(0.2)
	b.wantSent("entry BUY 130")
	b.wantMessage("the server is being checked")
}
