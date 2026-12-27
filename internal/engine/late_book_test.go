package engine

import (
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// Our orders say that all is closed, and the book goes on listing the position,
// here because another program has bought as much at the same moment. It also
// happens when a server works out the size of a close from a book that is late.
// Then one empty book must not count as closed: the program would end with a
// position that nobody protects.
func TestOneEmptyBookDoesNotCloseAPosition(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{bookLag: time.Millisecond})
	b.close(call)
	b.until("the close to fill", func() bool { return b.server.account().held(call).IsZero() })
	b.server.elsewhere(call, 65)
	b.until("the book to be late", func() bool { return b.hasAlarm(AlarmPositionLate) })
	b.wait(2)
	b.server.emptyBook = true
	b.wait(3)
	if a := b.contract(call); a == nil || a.settled() {
		b.fail("one empty book was believed")
	}
	b.wantAlarm(AlarmPositionLate)
	b.server.emptyBook = false
	b.wait(30)
	b.wantAlarm(AlarmPositionLate) // until the trader has looked at the broker
}

// At a server that leaves out a closed position, the missing row still counts when
// the book was not late, and in the end when it was.
func TestAMissingRowStillCountsAsClosed(t *testing.T) {
	for name, lag := range map[string]time.Duration{"soon": 100 * time.Millisecond, "late": 8 * time.Second} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t, with(func(b *bench) { b.server.noFlatRows = true }))
			b.open()
			b.next(fate{bookLag: lag})
			b.close(call)
			b.wait(3)
			if lag > time.Second {
				b.wait(20)
			}
			if p, ok := b.snapshot().Position(b.key(call)); ok && !p.Quantity.IsZero() {
				b.fail("still shown: %+v", p)
			}
			b.wantHeld(call, 0)
			b.wantNoAlarm()
			b.press(call, trade.Buy)
			b.wait(3)
			b.wantStop(call, StopWorking, "90")
		})
	}
}

// The second trade of the day in a contract: the book has a row with quantity 0 from the
// first one. The broker cancels what is left of the entry and does not say what has filled,
// the trades say it a second later, and the book is later still. Its flat row is an old one
// then. It says nothing about the entry, and the stop must stay.
func TestAFlatRowFromBeforeAnEntryDoesNotTakeItsStop(t *testing.T) {
	for _, kind := range []struct{ name, stop string }{{"market", "90"}, {"limit", "90.05"}} {
		for _, lag := range []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 20 * time.Second} {
			t.Run(kind.name+", "+lag.String(), func(t *testing.T) {
				b := newBench(t)
				if kind.name == "limit" {
					b.limits("2%")
				}
				b.send(ChangeLots{By: 1})
				b.turnOn()
				b.buy()
				b.wait(4)
				b.close(call)
				b.wait(25)
				b.wantHeld(call, 0)

				b.next(fate{parts: []float64{0.5}, noPush: true, noFilled: true, bookLag: lag})
				b.buy()
				b.wait(0.3)
				orders := b.server.account().orders
				orders[len(orders)-1].Status, b.server.badTrades = trade.OrderCancelled, true
				b.wait(1)
				b.server.badTrades = false
				b.watch(40)
				b.wantHeld(call, 65)
				b.wantStop(call, StopWorking, kind.stop)
				b.wantNoMessage("outside this terminal")
			})
		}
	}
}
