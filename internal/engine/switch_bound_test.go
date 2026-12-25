package engine

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// These tests are about what belongs to one mode and must not be lost to the other,
// or taken for something of it.

// in lets another program trade in a mode, whatever the server is in now.
func (b *bench) in(mode trade.Mode, trade func()) {
	now := b.server.mode
	b.server.mode = mode
	trade()
	b.server.mode = now
}

// restartWithAStop starts the program again after a stop was set here on a live
// position of another program. What is saved does not say how large that is, because
// nothing of it was opened here.
func restartWithAStop(t *testing.T, before func(*bench)) *bench {
	t.Helper()
	b := newBench(t)
	b.server.elsewhere(call, 65)
	b.wait(5)
	b.send(SetProtection{Key: b.key(call), Mode: trade.ModeLive, Protection: protection("10", "", "")})
	b.wait(1)
	b.wantStop(call, StopWorking, "90")
	b.kill()
	before(b)
	b.boot()
	return b
}

const notReadYet = "it is not known yet whether NIFTY29DEC2624500CE is still open, and its stop runs only here"

// The positions cannot be read after the start. There is a stop, so there may be a
// position, and leaving live mode would stop it without a word.
func TestStopOfAPositionThatWasNotReadKeepsTheServerLive(t *testing.T) {
	b := restartWithAStop(t, func(b *bench) { b.server.badBook = true })
	b.wait(2)
	b.wantBlocked(notReadYet)
	b.wait(12)
	b.wantBlocked(notReadYet)
	b.wantAlarm(AlarmNoPrice) // a stop that cannot work says so

	b.server.badBook = false
	b.wait(3)
	b.wantNoAlarm()
	b.wantBlocked("is open, and its stop runs only here")
	b.wantStop(call, StopWorking, "90")
	b.send(SetProtection{Key: b.key(call), Mode: trade.ModeLive})
	b.switched(trade.ModeSandbox)
	b.wantSent()
}

// The same when the first answer only takes long.
func TestSlowFirstReadKeepsTheServerLive(t *testing.T) {
	b := restartWithAStop(t, func(b *bench) { b.server.badBook = true })
	b.after(3*time.Second, func() { b.server.badBook = false })
	for range 20 {
		b.wait(0.1)
		if s := b.snapshot(); s.Mode == trade.ModeLive && s.Switch.Blocked == "" {
			b.fail("the switch is offered before the positions were read")
		}
	}
	b.wait(5)
	b.wantBlocked("is open, and its stop runs only here")
}

// A start where everything is read as usual raises no alarm for the stop, not even
// for a moment.
func TestUsualRestartRaisesNoAlarmForAStop(t *testing.T) {
	b := restartWithAStop(t, func(*bench) {})
	for range 200 {
		b.wantNoAlarm()
		b.wait(0.05)
	}
	b.wantStop(call, StopWorking, "90")
}

// When not even the mode can be read after the start, the stop does not work either.
func TestStopIsNotForgottenWhenTheServerIsDownAtTheStart(t *testing.T) {
	b := restartWithAStop(t, func(b *bench) { b.server.down = true })
	b.wait(12)
	b.wantAlarm(AlarmModeChanged)
	b.server.down = false
	b.wait(10)
	b.wantNoAlarm()
	// The setup was not loaded, so the bench does not know the product.
	positions := b.snapshot().Positions
	if len(positions) != 1 || positions[0].Key.Ref() != call || positions[0].Stop.State != StopWorking || !positions[0].Stop.StopPrice.Equal(optional("90")) {
		b.fail("positions %+v, want one with a stop at 90", positions)
	}
}

// A position that was opened here is known to need its stop, so that is said at once.
func TestStopOfOurOwnPositionIsMissedAtOnce(t *testing.T) {
	b := newBench(t)
	b.open()
	b.wait(5)
	b.kill()
	b.server.down = true
	b.boot()
	b.wait(0.1)
	b.wantAlarm(AlarmModeChanged)
}

// The position is gone by the time the program starts again. Its stop must not keep
// the server in live mode for ever.
func TestStopOfAPositionThatIsGoneLetsTheServerGo(t *testing.T) {
	gone := func(b *bench) { b.server.elsewhere(call, -65) }
	t.Run("the server says so", func(t *testing.T) {
		b := restartWithAStop(t, gone)
		b.wait(5)
		b.switched(trade.ModeSandbox)
		b.wantNoAlarm()
	})
	t.Run("the server does not list it", func(t *testing.T) {
		b := restartWithAStop(t, func(b *bench) { gone(b); b.server.noFlatRows = true })
		b.wait(5)
		b.wantBlocked(notReadYet)
		b.wait(10)
		b.answer(AskNotReported, AnswerYes)
		b.switched(trade.ModeSandbox)
		b.wantNoAlarm()
	})
}

// A live position that one of the last orders may have opened, after a restart.
func TestUnclaimedPositionThatWasNotReadKeepsTheServerLive(t *testing.T) {
	b := newBench(t)
	b.server.elsewhere(call, 65)
	b.wait(5)
	b.step(func() {
		b.contract(call).unclaimed = true
		b.core.save(trade.ModeLive)
	})
	b.wait(1)
	b.kill()
	b.server.badBook = true
	b.boot()
	b.wait(2)
	b.wantBlocked("it is not known yet whether " + call.Symbol + " is still open, and one of your last orders here may have opened it")
	b.server.badBook = false
	b.wait(3)
	b.wantBlocked("s sets a stop, x closes it")
}

// Another program leaves live mode before the positions were read, or has done so
// before the start. The stop does nothing from then on, and that has to be said.
func TestFrozenStopOfAPositionThatWasNotRead(t *testing.T) {
	for name, start := range map[string]func(*testing.T) *bench{
		"changed after the start": func(t *testing.T) *bench {
			b := restartWithAStop(t, func(b *bench) { b.server.badBook = true })
			b.wait(2)
			b.server.switchElsewhere()
			return b
		},
		"changed before the start": func(t *testing.T) *bench {
			return restartWithAStop(t, func(b *bench) { b.server.switchElsewhere() })
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := start(t)
			b.wait(8)
			b.wantMode(trade.ModeSandbox)
			alarms := b.snapshot().Alarms
			if len(alarms) != 1 || alarms[0].Kind != AlarmModeChanged || !alarms[0].FullScreen || !strings.Contains(alarms[0].Text, call.Symbol) {
				b.fail("alarms %+v, want one that names the stop", alarms)
			}
			if s := b.snapshot().Switch; s.Resumes != 1 {
				b.fail("switch %+v, want one stop that goes on", s)
			}
			b.server.badBook = false
			b.switched(trade.ModeLive)
			b.wait(3)
			b.wantNoAlarm()
			b.wantStop(call, StopWorking, "90")
		})
	}
}

// ---------------------------------------------------------------------------
// Commands about a position of the other mode
// ---------------------------------------------------------------------------

// The same contract is open in both modes, the live one from elsewhere. What the
// trader pressed for the one of the sandbox arrives when the server is live.
func TestCommandsForAPositionOfTheOtherMode(t *testing.T) {
	b := newBench(t, withMode(trade.ModeSandbox))
	b.in(trade.ModeLive, func() { b.server.elsewhere(call, 65) })
	b.open()
	b.off()
	b.switched(trade.ModeLive)
	b.wait(70)
	for _, command := range []Command{
		ClosePosition{Key: b.key(call), Mode: trade.ModeSandbox, PressedAt: b.now},
		HalvePosition{Key: b.key(call), Mode: trade.ModeSandbox, PressedAt: b.now},
		SetProtection{Key: b.key(call), Mode: trade.ModeSandbox, Protection: protection("10", "", "")},
	} {
		b.core.messages = nil
		b.send(command)
		b.wait(1)
		if m := b.core.messages; len(m) != 1 || m[0].Text != "not done: this was for "+call.Symbol+" in SANDBOX, and the server is in LIVE mode now" {
			b.fail("%T: the messages are %+v", command, m)
		}
		if q := b.snapshot().Questions; len(q) > 0 || b.contract(call).stop != nil {
			b.fail("%T was carried out for the live position: %+v", command, q)
		}
	}
	b.price(call, "85")
	b.wait(5)
	b.wantSent("entry BUY 65")
	b.wantHeldIn(trade.ModeLive, call, 65)

	b.price(call, "100")
	b.send(SetProtection{Key: b.key(call), Mode: trade.ModeLive, Protection: protection("10", "", "")})
	b.wait(1)
	b.wantStop(call, StopWorking, "90") // the one that is meant
}

// ---------------------------------------------------------------------------
// Orders of the other mode
// ---------------------------------------------------------------------------

// An order that the sandbox is known to have can not have opened a live position.
func TestSandboxOrderDoesNotClaimALivePosition(t *testing.T) {
	resting := fate{parts: []float64{}}
	for name, next := range map[string]fate{"filled": {}, "still open": resting, "rejected": {reject: true}} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t, withMode(trade.ModeSandbox))
			b.in(trade.ModeLive, func() { b.server.elsewhere(call, 65) })
			b.turnOn()
			b.server.next = []fate{next}
			b.buy()
			b.wait(3)
			b.off()
			b.switched(trade.ModeLive)
			b.wait(5)
			b.wantHeldIn(trade.ModeLive, call, 65)
			if b.hasAlarm(AlarmNoStop) || b.contract(call).unclaimed {
				b.fail("an old live position is taken for one of ours: %+v", b.snapshot().Alarms)
			}
			if why := b.snapshot().Switch.Blocked; why != "" {
				b.fail("blocked is %q", why)
			}
		})
	}
}

// One that nobody ever found may have reached the live account after all.
func TestSandboxOrderThatWasNeverFoundMayBeLive(t *testing.T) {
	b := newBench(t, withMode(trade.ModeSandbox))
	b.in(trade.ModeLive, func() { b.server.elsewhere(call, 195) })
	b.turnOn()
	b.server.next = []fate{{unknown: true, notPlaced: true}}
	b.buy()
	b.off()
	b.wait(41)
	b.switched(trade.ModeLive)
	b.wait(5)
	b.wantAlarm(AlarmNoStop)
	b.wantBlocked("one of your last orders here may have opened it")
}

// ---------------------------------------------------------------------------
// Why a switch does not end
// ---------------------------------------------------------------------------

// The mode cannot be read after the reply. The trader has to learn why nothing goes
// on, and what became of the request.
func TestSwitchSaysWhyItDoesNotEnd(t *testing.T) {
	for name, test := range map[string]struct {
		fate fate
		says []string
	}{
		"refused":  {fate{queued: true, reply: 50 * time.Millisecond}, []string{"the server refused: Switch it yourself from the top bar in OpenAlgo. The mode cannot be read: the server does not answer"}},
		"not sent": {fate{notSent: true}, []string{"the request never left this computer: the server does not answer. The mode cannot be read: the server does not answer"}},
		"done":     {fate{reply: 50 * time.Millisecond}, []string{"asking the server which mode it is in. The mode cannot be read: the server does not answer"}},
		"unknown":  {fate{unknown: true, reply: 50 * time.Millisecond}, []string{"not certain yet, so the mode is read twice. The mode cannot be read: the server does not answer"}},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t, withMode(trade.ModeSandbox))
			b.server.switches.next = []fate{test.fate}
			b.switchTo(trade.ModeLive)
			b.wait(0.02)
			b.server.down = true
			b.wait(25)
			b.wantSwitching()
			text := b.snapshot().Switch.Text
			for _, part := range test.says {
				if text != part {
					b.fail("it says %q, want %q", text, part)
				}
				said := 0
				for _, m := range b.core.messages {
					if strings.Contains(m.Text, part) && m.Warning {
						said++
					}
				}
				if said != 1 {
					b.fail("said %d times in the messages, want once: %+v", said, b.core.messages)
				}
			}
			b.server.down = false
			b.wait(8)
			if b.core.switches.running != nil {
				b.fail("the switch does not end")
			}
		})
	}
}

// What is saved is what the tests above rely on: the stop, and no size of our own.
func TestStopOnAPositionFromElsewhereIsSavedWithoutASize(t *testing.T) {
	b := restartWithAStop(t, func(b *bench) {
		state, err := b.disk.Load(trade.ModeLive)
		if index := slices.IndexFunc(state.Positions, func(p store.Position) bool { return p.Ref == call }); err != nil || index < 0 ||
			!state.Positions[index].Here.IsZero() || state.Positions[index].Stop == nil {
			b.fail("saved %+v, %v", state, err)
		}
	})
	b.wait(3)
	b.wantStop(call, StopWorking, "90")
}

// Another program changes the mode while the trader reaches for F6 or F7. They were
// meant for what is on screen, and not for the positions of the other account.
func TestKeysForAllAreForOneMode(t *testing.T) {
	for name, press := range map[string]func(*bench) Command{
		"F6": func(b *bench) Command { return CloseAll{Mode: trade.ModeSandbox, PressedAt: b.now} },
		"F7": func(b *bench) Command { return CancelAll{Mode: trade.ModeSandbox, PressedAt: b.now} },
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.open()
			b.turnOn()
			b.next(fate{fillsAt: time.Hour})
			b.press(put, trade.Buy)
			b.wait(1)
			b.server.switchElsewhere()
			b.wait(8)
			b.server.switchElsewhere()
			b.wait(8)
			sent := len(b.server.requests)
			b.send(press(b))
			b.wait(5)
			b.wantHeld(call, 65)
			if len(b.server.requests) != sent || b.server.cancels != 0 {
				b.fail("sent %q and %d cancels", b.server.requests[sent:], b.server.cancels)
			}
			b.wantMessage("this was for SANDBOX")
		})
	}
}
