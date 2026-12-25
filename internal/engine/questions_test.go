package engine

import (
	"testing"

	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// openInBoth has the same contract open in both modes, each with a stop of its own.
// The server is in sandbox mode.
func openInBoth(t *testing.T) *bench {
	t.Helper()
	b := newBench(t)
	b.open()
	b.off()
	b.server.switchElsewhere()
	b.wait(8)
	b.open()
	b.off()
	b.wait(3)
	return b
}

// The mode changes elsewhere while the position reads fail, so that nothing but the
// mode itself says so. A question about the position of one mode must not become one
// about that of the other: "close it" would close the wrong one.
func TestQuestionBelongsToOneMode(t *testing.T) {
	b := openInBoth(t)
	b.send(Quit{})
	b.wait(0.5)
	old, ok := b.question(AskQuit)
	if !ok || old.Mode != trade.ModeSandbox {
		b.fail("question %+v, want one about the sandbox", old)
	}
	b.server.badBook = true
	b.server.switchElsewhere()
	b.until("the mode to be noticed", func() bool { return b.core.mode == trade.ModeLive })
	b.send(Reply{Question: old.ID, Answer: AnswerClose})
	b.wait(1)
	b.server.badBook = false
	b.wait(5)
	b.wantHeldIn(trade.ModeLive, call, 65)
	b.wantHeldIn(trade.ModeSandbox, call, 65)

	// It is asked again about what is open now.
	q, ok := b.question(AskQuit)
	if !ok || q.ID == old.ID || q.Mode != trade.ModeLive {
		b.fail("question %+v, want a new one about the live position", q)
	}
	b.answer(AskQuit, AnswerClose)
	b.wait(5)
	b.wantHeldIn(trade.ModeLive, call, 0)
	b.wantHeldIn(trade.ModeSandbox, call, 65)
}

// What was decided for the position of one mode is not decided for the other.
func TestDecisionToLeaveBelongsToOneMode(t *testing.T) {
	b := openInBoth(t)
	b.server.elsewhere(put, 65)
	b.wait(3)
	b.send(SetProtection{Key: b.key(put), Mode: trade.ModeSandbox, Protection: protection("10", "", "")})
	b.send(Quit{})
	b.wait(0.5)
	for _, q := range b.core.questions {
		if q.Key.Ref() == call {
			b.send(Reply{Question: q.ID, Answer: AnswerLeave})
		}
	}
	b.server.badBook = true
	b.server.switchElsewhere()
	b.until("the mode to be noticed", func() bool { return b.core.mode == trade.ModeLive })
	b.server.badBook = false
	b.wait(3)
	if b.core.finished {
		b.fail("the program ends without a word about the live position")
	}
	if q, ok := b.question(AskQuit); !ok || q.Key.Ref() != call || q.Mode != trade.ModeLive {
		b.fail("question %+v, want one about the live position", q)
	}
}

// Between the first sign of another mode and the answer of the server nobody can say
// what is open. The program must not take that for "nothing" and end.
func TestQuitWaitsForTheMode(t *testing.T) {
	for name, change := range map[string]func(*bench){
		"a change that every reply shows": func(*bench) {},
		"no answer about the mode":        func(b *bench) { b.server.oddMode = trade.ModeUnknown },
	} {
		t.Run(name, func(t *testing.T) {
			b := openInBoth(t)
			b.send(Quit{})
			b.wait(0.5)
			change(b)
			b.server.switchElsewhere()
			for range 100 {
				b.wait(0.05)
				if b.core.finished {
					b.fail("the program ended with two open positions and without an answer")
				}
			}
			b.server.oddMode = ""
			b.wait(5)
			if q, ok := b.question(AskQuit); !ok || q.Mode != trade.ModeLive {
				b.fail("question %+v, want one about the live position", q)
			}
			b.send(Quit{}) // the way out when nothing is ever certain
			b.server.oddMode = trade.ModeUnknown
			b.answer(AskQuit, AnswerLeave)
			b.wait(1)
			if !b.core.finished {
				b.fail("the program does not end")
			}
		})
	}
}

// The keys that act at once are for positions opened here. In the terminal the h key only
// hides figures, so it is easily pressed by habit: a position from elsewhere is not halved.
func TestHalfLeavesPositionsFromElsewhere(t *testing.T) {
	b := newBench(t)
	b.server.elsewhere(put, 130)
	b.wait(3)
	b.half(put)
	b.wait(3)
	b.wantMessage("opened elsewhere, press x to close it")
	b.wantHeld(put, 130)
	if n := len(b.server.requests); n != 0 {
		b.fail("%d orders were sent: %v", n, b.server.requests)
	}
}

// A stop was set for a position from elsewhere. After a start only the position book can
// tell whether that is still open, and it could not be read yet. The program says so and
// waits, and q again leaves.
func TestQuitWaitsForTheFirstPositions(t *testing.T) {
	for name, impatient := range map[string]bool{"until they were read": false, "q again": true} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.server.elsewhere(put, 65)
			b.wait(3)
			b.send(SetProtection{Key: b.key(put), Mode: trade.ModeLive, Protection: protection("10", "", "")})
			b.wait(1)
			b.kill()
			b.server.badBook = true
			b.boot()
			b.until("the mode is known", func() bool { return b.core.mode == trade.ModeLive && !b.core.suspect })
			b.send(Quit{})
			b.wait(1)
			b.wantMessage("this ends as soon as the positions were read")
			if b.core.finished {
				b.fail("the program ended without a word about the position")
			}
			if impatient {
				b.send(Quit{})
				b.wait(0.5)
				if !b.core.finished {
					b.fail("the program does not end")
				}
				return
			}
			b.server.badBook = false
			b.wait(5)
			if q, ok := b.question(AskQuit); !ok || q.Key.Ref() != put || b.core.finished {
				b.fail("question %+v, want one about the position", q)
			}
		})
	}
}

// A stop was restored in a mode that was not read since the start. Whether its
// position is open is not known when the mode changes, so the end waits for it.
func TestQuitWaitsForThePositionsOfTheOtherMode(t *testing.T) {
	b := openInBoth(t)
	b.kill()
	b.boot()
	b.wait(3)
	b.send(Quit{})
	b.wait(0.5)
	b.server.switchElsewhere()
	b.wait(5)
	if b.core.finished {
		b.fail("the program ended without a word about the live position")
	}
	if q, ok := b.question(AskQuit); !ok || q.Mode != trade.ModeLive {
		b.fail("question %+v, want one about the live position", q)
	}
}
