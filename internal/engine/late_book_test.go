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
