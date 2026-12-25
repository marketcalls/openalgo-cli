package engine

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// ---------------------------------------------------------------------------
// The server
// ---------------------------------------------------------------------------

// simSwitches is what the simulated server knows about changes of its mode.
type simSwitches struct {
	next    []fate      // for the next requests to switch
	fates   func() fate // when next is empty
	got     []trade.Mode
	pending int       // changes the server makes after its reply was given up
	at      time.Time // when the mode last changed
	clean   bool      // it was changed by a request whose end the program could see
	ends    map[string]int
}

var _ trade.ModeSetter = (*simServer)(nil)

func (s *simServer) switchFate(j job) fate {
	w := &s.switches
	if s.b.core.switches.running != nil && j.order && j.name != switchJob {
		s.b.breaks("a %s request was sent during a switch", j.name)
	}
	switch {
	case j.name != switchJob:
	case len(w.next) > 0:
		f := w.next[0]
		w.next = w.next[1:]
		return f
	case w.fates != nil:
		return w.fates()
	}
	return fate{}
}

// SetMode uses these parts of a fate: queued refuses it as a server does that asks
// for approval, reject says that another change was running, and unknown loses the
// reply, with notPlaced when nothing changes and placeAfter when that happens later.
func (s *simServer) SetMode(_ context.Context, mode trade.Mode) trade.SwitchResult {
	f, w := s.fate, &s.switches
	r := trade.SwitchResult{SentAt: s.sentAt, EndedAt: s.b.now.Add(f.reply)}
	s.b.note("request to switch to %s, fate %+v", mode, f)
	if s.down || f.notSent {
		r.Outcome, r.Message = trade.SwitchNotSent, "the server does not answer"
		return r
	}
	w.got = append(w.got, mode)
	change := func(clean bool) {
		if s.mode != mode {
			s.mode, w.at, w.clean = mode, s.b.now, clean
			s.b.note("the server is in %s mode now", mode)
		}
	}
	switch {
	case f.queued:
		r.Outcome, r.Message = trade.SwitchRefused, "Switch it yourself from the top bar in OpenAlgo."
	case f.reject:
		r.Outcome, r.Message = trade.SwitchBusy, "Another mode change is still in progress."
	case f.unknown:
		r.Message = "no answer"
		switch {
		case f.notPlaced:
		case f.placeAfter > 0:
			w.pending++
			s.b.after(f.reply+f.placeAfter, func() { w.pending--; change(false) })
		default:
			change(true)
		}
	default:
		change(true)
		r.Outcome = trade.SwitchDone
	}
	return r
}

// switchElsewhere changes the mode as another program does.
func (s *simServer) switchElsewhere() {
	s.mode, s.switches.at, s.switches.clean = s.other(), s.b.now, false
}

// checkMode checks that no order meant for one mode reaches the other because the
// trader switched here: nothing may have been on its way.
func (s *simServer) checkMode(o *simOrder) {
	if o.mode != o.meant && s.switches.clean && !o.fate.wrongMode && !o.lost {
		s.b.breaks("an order meant for %s reached %s after a switch", o.meant, o.mode)
	}
}

// ---------------------------------------------------------------------------
// What the trader does and sees
// ---------------------------------------------------------------------------

func (b *bench) switchTo(mode trade.Mode) {
	b.t.Helper()
	if why := b.snapshot().Switch.Blocked; why != "" {
		b.fail("the switch is blocked: %s", why)
	}
	b.send(SwitchMode{To: mode})
}

// switched switches and waits until it is over.
func (b *bench) switched(mode trade.Mode) {
	b.t.Helper()
	b.switchTo(mode)
	b.until("the switch to end", func() bool { return b.core.switches.running == nil })
	if b.core.mode != mode || b.server.mode != mode {
		b.fail("the program is in %s and the server in %s, want %s", b.core.mode, b.server.mode, mode)
	}
}

// off turns scalping off, as Esc does.
func (b *bench) off() { b.send(TurnOff{Reason: OffByTrader}) }

func (b *bench) wantBlocked(part string) {
	b.t.Helper()
	s := b.snapshot().Switch
	if !strings.Contains(s.Blocked, part) || s.Blocked == "" {
		b.fail("blocked is %q, want %q", s.Blocked, part)
	}
	sent := len(b.server.switches.got)
	b.send(SwitchMode{To: otherMode(b.core.mode)})
	b.wait(0.2)
	if len(b.server.switches.got) != sent {
		b.fail("the request was sent all the same")
	}
	b.wantMessage("The server was not asked to switch: ")
}

func (b *bench) wantSwitching() {
	b.t.Helper()
	s := b.snapshot()
	if !s.Switch.Running || s.Mode != trade.ModeUnknown || s.Switch.Blocked == "" || s.Switch.Text == "" || s.Day != nil {
		b.fail("mode %q, switch %+v, want it running", s.Mode, s.Switch)
	}
}

func (b *bench) wantMode(mode trade.Mode) {
	b.t.Helper()
	if s := b.snapshot(); s.Mode != mode || s.Switch.Running || s.Switch.To != otherMode(mode) {
		b.fail("mode %q, switch %+v, want %s", s.Mode, s.Switch, mode)
	}
}

func (b *bench) wantResult(parts ...string) {
	b.t.Helper()
	result := b.snapshot().Switch.Result
	for _, part := range parts {
		if !strings.Contains(result, part) {
			b.fail("the result is %q, want %q", result, part)
		}
	}
	if len(parts) == 0 && result != "" {
		b.fail("the result is %q, want none", result)
	}
}

const (
	nowLive    = "The server is now LIVE. Orders are real."
	nowSandbox = "The server is now in SANDBOX. Orders are simulated."
)

func notice(mode trade.Mode) string {
	if mode == trade.ModeLive {
		return nowLive
	}
	return nowSandbox
}

// ---------------------------------------------------------------------------
// The request and its answers
// ---------------------------------------------------------------------------

func bothWays(t *testing.T, test func(t *testing.T, from, to trade.Mode)) {
	t.Helper()
	for _, from := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		t.Run("from "+string(from), func(t *testing.T) { test(t, from, otherMode(from)) })
	}
}

func TestSwitch(t *testing.T) {
	bothWays(t, func(t *testing.T, from, to trade.Mode) {
		b := newBench(t, withMode(from))
		b.turnOn()
		b.off()
		b.switchTo(to)
		b.wantSwitching()
		b.wait(1)
		b.wantMode(to)
		b.wantResult()
		b.wantMessage(notice(to))
		b.wantNoMessage("the server is now in") // said once
		if a := b.snapshot().Activation; a.On || a.Blocked != "" {
			b.fail("activation is %+v, want off and ready", a)
		}
		if !slices.Equal(b.server.switches.got, []trade.Mode{to}) {
			b.fail("sent %q", b.server.switches.got)
		}
		b.wantSent()
		b.wantNoAlarm()

		b.turnOn() // by the trader, and never by itself
		b.buy()
		b.wait(3)
		b.wantHeldIn(to, call, 65)
		b.wantHeldIn(from, call, 0)
	})
}

// TestSwitchAnswers has a row for each reply in the design. After every one the
// mode is asked for, and until then the program is in neither mode.
func TestSwitchAnswers(t *testing.T) {
	const lost = "It is not certain what became of the switch"
	tests := []struct {
		name string
		fate fate
		ends bool    // in the mode asked for
		from float64 // still not over after this many seconds
		by   float64 // over by then
		says string
	}{
		{"success", fate{}, true, 0, 0.5, ""},
		{"success after half a minute", fate{uplink: 30 * time.Second}, true, 29.9, 30.5, ""},
		{"approval is on", fate{queued: true}, false, 0, 0.5, "Switch it yourself from the top bar"},
		{"another change was running", fate{reject: true, uplink: 30 * time.Second}, false, 34.9, 36, "another change of the mode was running"},
		{"not sent", fate{notSent: true}, false, 0, 0.5, "never left this computer"},
		{"no answer, switched", fate{unknown: true}, true, 4.9, 6, lost},
		{"no answer, not switched", fate{unknown: true, notPlaced: true}, false, 4.9, 6, lost},
		{"no answer in 40 seconds, switched", fate{unknown: true, reply: 40 * time.Second}, true, 44.9, 46, lost},
		{"switched after the program gave up", fate{unknown: true, reply: 40 * time.Second, placeAfter: 3 * time.Second}, true, 47.5, 53, lost},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			bothWays(t, func(t *testing.T, from, to trade.Mode) {
				b := newBench(t, withMode(from))
				b.server.switches.next = []fate{test.fate}
				b.switchTo(to)
				b.wait(test.from)
				b.wantSwitching()
				b.wait(test.by - test.from)
				want := from
				if test.ends {
					want = to
				}
				b.wantMode(want)
				if test.says == "" {
					b.wantResult()
				} else {
					b.wantResult(test.says, notice(want))
				}
				b.wantMessage(notice(want))
				if len(b.server.switches.got) > 1 {
					b.fail("the request was repeated: %q", b.server.switches.got)
				}
				b.wantNoAlarm()
				b.turnOn()
			})
		})
	}
}

// The reply is a success, but another program has switched back before the mode is
// read.
func TestSwitchedBackElsewhere(t *testing.T) {
	b := newBench(t)
	b.server.switches.next = []fate{{reply: 200 * time.Millisecond}}
	b.switchTo(trade.ModeSandbox)
	b.wait(0.1)
	b.server.switchElsewhere()
	b.wait(1)
	b.wantMode(trade.ModeLive)
	b.wantResult(nowLive, "another program may have changed it back")
}

// The server cannot be asked after the reply: nothing is sent, however long it takes.
func TestSwitchWaitsForTheMode(t *testing.T) {
	b := newBench(t, withMode(trade.ModeSandbox))
	b.open()
	b.off()
	b.server.switches.next = []fate{{reply: 100 * time.Millisecond}}
	b.switchTo(trade.ModeLive)
	b.wait(0.05)
	b.server.down = true
	b.wait(60)
	b.wantSwitching()
	b.price(call, "85") // past the stop of the sandbox
	b.wait(5)
	b.wantSent("entry BUY 65")
	b.server.down = false
	b.wait(2)
	b.wantMode(trade.ModeLive)
	b.wantResult()
	b.wantHeldIn(trade.ModeSandbox, call, 65)
}

// An answer that was asked for before the reply says nothing.
func TestSwitchIgnoresAnOlderAnswer(t *testing.T) {
	b := newBench(t)
	b.server.switches.next = []fate{{uplink: 100 * time.Millisecond, reply: 2 * time.Second}}
	b.switchTo(trade.ModeSandbox)
	b.wait(0.05)
	b.step(b.core.askMode)
	b.wait(0.05)
	b.step(func() { b.core.gotMode(trade.ModeSandbox, nil) })
	b.wantSwitching()
	b.step(func() { b.core.gotMode(trade.ModeLive, nil) })
	b.wantSwitching()
	b.wait(3)
	b.wantMode(trade.ModeSandbox)
}

// Two answers that differ, and two that are too close together, are not enough.
func TestSwitchNeedsTwoEqualAnswers(t *testing.T) {
	b := newBench(t)
	b.server.switches.next = []fate{{unknown: true, notPlaced: true}}
	b.switchTo(trade.ModeSandbox)
	b.wait(1)
	b.step(b.core.askMode) // too early
	b.wait(1)
	b.wantSwitching()
	b.server.switchElsewhere()
	b.wait(4)
	b.wantSwitching() // the second answer was another one
	b.wait(6)
	b.wantMode(trade.ModeSandbox)
	b.wantResult(nowSandbox, "It is not certain")
}

func TestSwitchWithoutAGateway(t *testing.T) {
	b := newBench(t, with(func(b *bench) { b.cfg.Gateway = struct{ trade.Gateway }{b.server} }))
	b.wantBlocked("without the means to do it")
}

// A part of the program fails while the request is made.
func TestSwitchThatFails(t *testing.T) {
	b := newBench(t)
	b.step(func() {
		b.core.switchTo(SwitchMode{To: trade.ModeSandbox})
		jobs := b.core.out.jobs
		b.core.out.jobs = nil
		for _, j := range jobs {
			if j.name == switchJob {
				j.failed()
			}
		}
	})
	b.wantSwitching()
	b.wait(8)
	b.wantMode(trade.ModeLive)
	b.wantResult("It is not certain")
}

// ---------------------------------------------------------------------------
// Refused
// ---------------------------------------------------------------------------

func TestSwitchIsRefused(t *testing.T) {
	quiet := fate{noPush: true}
	resting := fate{parts: []float64{}}
	tests := []struct {
		name  string
		mode  trade.Mode // or both when it is empty
		setup func(b *bench)
		want  string
		over  func(b *bench) // after which it is allowed, or nil
	}{
		{"scalping is on", "", (*bench).turnOn, "press Esc first", (*bench).off},
		{"scalping is being turned on", "", func(b *bench) { b.send(TurnOn{Setup: b.core.setup.number}) }, "press Esc first", (*bench).off},
		{
			"another terminal trades here", "", func(b *bench) {
				b.kill()
				b.disk.holder = &store.Holder{PID: 77}
				b.boot()
				b.wait(2)
			}, "another terminal trades this account", nil,
		},
		{
			"the mode is not known", "", func(b *bench) {
				b.kill()
				b.server.down = true
				b.boot()
				b.wait(2)
			}, "has not said yet", nil,
		},
		{
			"the mode may be changing", "", func(b *bench) {
				b.server.oddMode = trade.ModeUnknown
				b.step(func() { b.core.suspectMode(otherMode(b.core.mode)) })
			}, "may be changing", func(b *bench) { b.wait(2) },
		},
		{"the mode is old", "", func(b *bench) { b.server.down = true; b.wait(8) }, "for some seconds", func(b *bench) { b.server.down = false; b.wait(3) }},
		{"the program ends", "", func(b *bench) { b.core.quitting = true }, "about to end", nil},

		// On its way.
		{
			"an entry without an answer", "", func(b *bench) {
				b.turnOn()
				b.server.next = []fate{{uplink: 20 * time.Second, reject: true}}
				b.buy()
				b.off()
				b.wait(2)
			}, "is on its way", func(b *bench) { b.wait(30) },
		},
		{
			"an entry that may still be placed", "", func(b *bench) {
				b.turnOn()
				b.server.next = []fate{{unknown: true, notPlaced: true}}
				b.buy()
				b.off()
				b.wait(10)
				b.answer(AskEndWait, AnswerYes) // given up, and still possible
			}, "may still place", func(b *bench) { b.wait(32) },
		},
		{
			"an entry that waits for approval", "", func(b *bench) {
				b.turnOn()
				b.server.next = []fate{{queued: true}}
				b.buy()
				b.wait(60)
			}, "waits for approval", func(b *bench) { b.answer(AskEndWait, AnswerYes) },
		},
		{
			"a cancel without an answer", "", func(b *bench) {
				b.turnOn()
				b.server.next = []fate{resting}
				b.buy()
				b.off()
				b.wait(1)
				b.send(CancelAll{PressedAt: b.now})
			}, "is being cancelled", func(b *bench) { b.wait(3) },
		},
		{
			"a press that waits", "", func(b *bench) {
				b.cfg.Start.Lots = 2
				b.turnOn()
				b.send(ChangeLots{By: 1})
				b.buy()
				b.wait(3)
				b.off()
				b.half(call)
			}, "waits for its turn", nil,
		},

		// Leaving live.
		{
			"a position with a stop", trade.ModeLive, func(b *bench) { b.open(); b.off() }, call.Symbol + " is open, and its stop runs only here. In sandbox mode it would have none. F6 closes it",
			func(b *bench) { b.send(CloseAll{PressedAt: b.now}); b.wait(5) },
		},
		{
			"a stop on a position from elsewhere", trade.ModeLive, func(b *bench) {
				b.server.elsewhere(call, 65)
				b.wait(5)
				b.send(SetProtection{Key: b.key(call), Protection: protection("10", "", "")})
			}, "x closes it, s changes or removes its stop", func(b *bench) { b.send(SetProtection{Key: b.key(call)}) },
		},
		{
			"an order that is still open", trade.ModeLive, func(b *bench) {
				b.turnOn()
				b.server.next = []fate{resting}
				b.buy()
				b.off()
				b.wait(3)
			}, "is still open. F7 cancels it", func(b *bench) { b.send(CancelAll{PressedAt: b.now}); b.wait(6) },
		},
		{
			"an entry without a certain outcome", trade.ModeLive, func(b *bench) {
				b.turnOn()
				b.server.next = []fate{{unknown: true, notPlaced: true}}
				b.buy()
				b.off()
				b.wait(41)
			}, "not known what became of the BUY order of " + call.Symbol, func(b *bench) { b.answer(AskEndWait, AnswerYes) },
		},
		{
			"an exit without a certain outcome", trade.ModeLive, func(b *bench) {
				b.open()
				b.off()
				lost := fate{unknown: true, notPlaced: true}
				b.server.next = []fate{lost, lost, lost, lost}
				b.close(call)
				b.wait(90)
			}, "not known whether the order to close " + call.Symbol, func(b *bench) { b.send(CloseAll{PressedAt: b.now}); b.wait(6) },
		},
		{
			"an exit that is tried again", trade.ModeLive, func(b *bench) {
				b.open()
				b.off()
				b.server.next = []fate{{reject: true, reason: "no"}, {reject: true, reason: "no"}, {reject: true, reason: "no"}, quiet}
				b.close(call)
				b.wait(8.5)
			}, call.Symbol + " is being closed, wait until it is. F6 closes it", func(b *bench) { b.wait(15) },
		},
		{
			"a stop at the broker", trade.ModeLive, func(b *bench) {
				b.open()
				b.send(Quit{})
				b.answer(AskQuit, AnswerBrokerStop)
				b.wait(6)
				b.kill()
				b.boot()
				b.wait(5)
			}, "is open at your broker, and nobody here would watch it. F6 closes it", func(b *bench) { b.send(CloseAll{PressedAt: b.now}); b.wait(12) },
		},
		{
			"a stop order on its way to the broker", trade.ModeLive, func(b *bench) {
				b.open()
				b.press(put, trade.Buy)
				b.wait(3)
				b.server.next = []fate{{uplink: 5 * time.Second, noPush: true}}
				b.send(Quit{})
				var stay Reply
				for _, q := range b.snapshot().Questions {
					if q.Key == b.key(call) {
						b.send(Reply{Question: q.ID, Answer: AnswerBrokerStop})
					} else {
						stay = Reply{Question: q.ID, Answer: AnswerStay}
					}
				}
				b.send(stay) // so the program goes on
				b.wait(1)
			}, "is on its way to the broker", nil,
		},
		{
			"a stop order at the broker that is being cancelled", trade.ModeLive, func(b *bench) {
				leaveAtBroker(b)
				b.wait(5)
				for _, o := range b.server.account().orders {
					o.fate.stuck = true
				}
				b.close(call)
				b.wait(1)
			}, "the stop order of " + call.Symbol + " is being cancelled", nil,
		},
		{
			"a stop order that may be at the broker", trade.ModeLive, func(b *bench) {
				b.open()
				b.off()
				b.send(SetProtection{Key: b.key(call)}) // so that only the doubt is left
				b.contract(call).doubted = &brokerStop{side: trade.Sell, since: b.now, readAt: b.now.Add(time.Hour), stop: store.BrokerStop{Quantity: dec("65")}}
				b.wait(1)
			}, "may be at your broker", nil,
		},
		{
			"a cancel that is not confirmed", "", func(b *bench) {
				b.turnOn()
				b.server.next = []fate{{parts: []float64{}, stuck: true}}
				b.buy()
				b.off()
				b.wait(1)
				b.send(CancelAll{PressedAt: b.now})
				b.wait(2.5) // the request has its answer, and the order still waits
			}, "is being cancelled", nil,
		},
		{
			"a position that may be ours", trade.ModeLive, func(b *bench) {
				b.server.elsewhere(call, 65)
				b.wait(5)
				b.contract(call).unclaimed = true
			}, "s sets a stop, x closes it", func(b *bench) { b.close(call); b.wait(5) },
		},
		{
			"a last order the server does not show", trade.ModeLive, func(b *bench) {
				b.send(SetProtection{})
				b.turnOn()
				b.server.next = []fate{{bookLag: 9 * time.Second}}
				b.buy()
				b.off()
				b.wait(3)
			}, "does not show the last order", func(b *bench) { b.wait(10) },
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			for _, mode := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
				if test.mode != "" && test.mode != mode {
					continue
				}
				t.Run(string(mode), func(t *testing.T) {
					b := newBench(t, withMode(mode))
					test.setup(b)
					b.wantBlocked(test.want)
					if b.snapshot().Switch.Running || b.server.mode != mode {
						b.fail("switched all the same")
					}
					if test.over != nil {
						test.over(b)
						b.switched(otherMode(mode))
					}
				})
			}
		})
	}
}

// A window that is out of date asks for the mode the server is in already. It must
// never become the opposite.
func TestSwitchToTheSameMode(t *testing.T) {
	bothWays(t, func(t *testing.T, from, _ trade.Mode) {
		b := newBench(t, withMode(from))
		b.send(SwitchMode{To: from})
		b.wait(1)
		b.wantMode(from)
		b.wantResult(upper(from) + " mode already")
		if len(b.server.switches.got) > 0 {
			b.fail("sent %q", b.server.switches.got)
		}
		b.send(SwitchMode{})
		b.wait(1)
		b.wantMode(from)
	})
}

// The broker cannot say what the positions are, but the server still knows its mode.
func TestSwitchWithoutPositions(t *testing.T) {
	b := newBench(t)
	b.server.badBook = true
	b.wait(15)
	s := b.snapshot().Switch
	if s.Blocked != "" || s.Leaves.Known {
		b.fail("switch is %+v, want it possible with unknown positions", s)
	}
	b.switched(trade.ModeSandbox)
}

// ---------------------------------------------------------------------------
// What is left, and the way back
// ---------------------------------------------------------------------------

// Positions without a stop of this program do not keep the server in live mode.
func TestLeavingLiveWithPositionsFromElsewhere(t *testing.T) {
	b := newBench(t)
	b.server.elsewhere(call, 65)
	b.server.elsewhere(put, -130)
	b.wait(5)
	if got, want := b.snapshot().Switch.Leaves, (Leaves{Known: true, Positions: 2}); got != want {
		b.fail("leaves %+v, want %+v", got, want)
	}
	b.switched(trade.ModeSandbox)
	b.wait(5)
	if p := b.snapshot().Positions; len(p) > 0 {
		b.fail("positions of the live account are shown in the sandbox: %+v", p)
	}
	b.wantNoAlarm()
	b.switched(trade.ModeLive)
	b.wait(5)
	if p := b.snapshot().Positions; len(p) != 2 {
		b.fail("%d positions are shown, want 2", len(p))
	}
	b.wantSent()
}

// A position of the sandbox stays there with its stop, and both go on when the
// server is back.
func TestSandboxPositionWaits(t *testing.T) {
	b := newBench(t, withMode(trade.ModeSandbox))
	b.open()
	b.off()
	if got, want := b.snapshot().Switch.Leaves, (Leaves{Known: true, Positions: 1, Stops: 1}); got != want {
		b.fail("leaves %+v, want %+v", got, want)
	}
	b.switchTo(trade.ModeLive)
	if alarms := b.snapshot().Alarms; len(alarms) != 1 || alarms[0].Kind != AlarmModeChanged || alarms[0].FullScreen {
		b.fail("alarms %+v, want one that does not cover the screen", alarms)
	}
	b.wait(3)
	b.wantMode(trade.ModeLive)
	s := b.snapshot()
	if len(s.Positions) != 1 || s.Positions[0].Mode != trade.ModeSandbox || s.Positions[0].Stop.State != StopFrozen {
		b.fail("positions %+v, want the frozen one of the sandbox", s.Positions)
	}
	if len(s.Orders) > 0 {
		b.fail("orders of the sandbox are shown in live: %+v", s.Orders)
	}
	b.price(call, "85")
	b.wait(20)
	b.send(CloseAll{PressedAt: b.now})
	b.close(call)
	b.wait(5)
	b.wantSent("entry BUY 65")
	b.wantHeldIn(trade.ModeSandbox, call, 65)

	b.price(call, "100")
	if s := b.snapshot().Switch; s.Resumes != 1 {
		b.fail("switch %+v, want one stop that goes on", s)
	}
	b.switched(trade.ModeSandbox)
	b.wait(3)
	b.wantStop(call, StopWorking, "90")
	if len(b.snapshot().Orders) != 1 {
		b.fail("the order of the sandbox is gone")
	}
	b.wantNoAlarm()
	b.price(call, "89")
	b.wait(5)
	b.wantHeld(call, 0)
}

// Whether to go on looking for an order is asked again when the server is back.
func TestQuestionAfterASwitchAndBack(t *testing.T) {
	b := newBench(t, withMode(trade.ModeSandbox))
	b.turnOn()
	b.server.next = []fate{{unknown: true, notPlaced: true}}
	b.buy()
	b.off()
	b.wait(41)
	b.switched(trade.ModeLive)
	b.wait(5)
	if q := b.snapshot().Questions; len(q) > 0 {
		b.fail("a question about the sandbox is asked in live: %+v", q)
	}
	b.switched(trade.ModeSandbox)
	b.wait(2)
	b.answer(AskEndWait, AnswerYes)
}

// The program was started again just after an order was given up. The server may
// still place it.
func TestGivenUpOrderOfTheLastSessionHoldsTheSwitch(t *testing.T) {
	b := newBench(t, withMode(trade.ModeSandbox))
	b.turnOn()
	b.server.next = []fate{{unknown: true, notPlaced: true}}
	b.buy()
	b.wait(10)
	b.answer(AskEndWait, AnswerYes)
	b.wait(1)
	b.kill()
	b.boot()
	b.wait(3)
	b.wantBlocked("may still place the BUY order of " + call.Symbol)
	b.wait(40)
	b.switched(trade.ModeLive)
}

// A switch that fails changes nothing, so it is no reason to cover the screen again.
func TestFailedSwitchDoesNotRepeatTheAlarm(t *testing.T) {
	b := newBench(t, withMode(trade.ModeSandbox))
	b.open()
	b.off()
	b.switched(trade.ModeLive)
	b.server.switches.next = []fate{{queued: true, uplink: 2 * time.Second}}
	b.switchTo(trade.ModeSandbox)
	for range 60 {
		b.wait(0.1)
		if alarms := b.snapshot().Alarms; len(alarms) != 1 || alarms[0].FullScreen {
			b.fail("alarms %+v, want the known one, not over the screen", alarms)
		}
	}
	b.wantMode(trade.ModeLive)
}

// The mode is changed elsewhere after the trader has been told: then the alarm is
// news again and covers the screen.
func TestFrozenStopsAreNewsWhenTheModeChangesElsewhere(t *testing.T) {
	b := newBench(t, withMode(trade.ModeSandbox))
	b.open()
	b.off()
	b.switched(trade.ModeLive)
	b.server.switchElsewhere()
	b.wait(8)
	b.server.switchElsewhere()
	b.wait(8)
	if alarms := b.snapshot().Alarms; len(alarms) != 1 || !alarms[0].FullScreen {
		b.fail("alarms %+v, want one that covers the screen", alarms)
	}
}

// The same contract is open in both modes. Each keeps its own size and stop.
func TestSameContractInBothModes(t *testing.T) {
	b := newBench(t, withMode(trade.ModeSandbox))
	b.open()
	b.off()
	b.switched(trade.ModeLive)
	b.wait(2)
	b.price(call, "200")
	b.turnOn()
	b.send(ChangeLots{By: 1})
	b.buy()
	b.wait(3)
	b.wantStop(call, StopWorking, "190")
	b.price(call, "189")
	b.wait(5)
	b.off()
	b.wantHeldIn(trade.ModeLive, call, 0)
	b.wantHeldIn(trade.ModeSandbox, call, 65)
	b.price(call, "100")
	b.wait(1)
	b.switched(trade.ModeSandbox)
	b.wait(3)
	b.wantStop(call, StopWorking, "90")
	b.wantNothingBroken()
}

// What was saved in one mode is there after a restart in the other one.
func TestRestartInTheOtherMode(t *testing.T) {
	b := newBench(t, withMode(trade.ModeSandbox))
	b.open()
	b.off()
	b.switched(trade.ModeLive)
	b.wait(2)
	b.kill()
	b.boot()
	b.wait(3)
	b.wantMode(trade.ModeLive)
	if s := b.snapshot(); len(s.Positions) != 1 || s.Positions[0].Stop.State != StopFrozen || s.Switch.Resumes != 1 {
		b.fail("positions %+v, switch %+v, want the frozen one of the sandbox", s.Positions, s.Switch)
	}
	b.switched(trade.ModeSandbox)
	b.wait(5)
	b.wantStop(call, StopWorking, "90")
	b.price(call, "89")
	b.wait(5)
	b.wantHeld(call, 0)
}

// The program ends while the request is open, and the server switches all the same.
// The next start finds the stop, and goes by what the server says.
func TestRestartDuringASwitch(t *testing.T) {
	b := newBench(t, withMode(trade.ModeSandbox))
	b.open()
	b.off()
	b.server.switches.next = []fate{{uplink: 500 * time.Millisecond}}
	b.switchTo(trade.ModeLive)
	b.wait(0.1)
	b.kill()
	b.wait(2)
	b.boot()
	b.wait(3)
	b.wantMode(trade.ModeLive)
	b.wantHeldIn(trade.ModeSandbox, call, 65)
	b.switched(trade.ModeSandbox)
	b.wait(5)
	b.wantStop(call, StopWorking, "90")
}

// An order of the sandbox gets a certain outcome only when the server is in live
// mode already: it is a real order there, and gets its stop.
func TestSandboxOrderThatIsFoundLate(t *testing.T) {
	b := newBench(t)
	b.wait(35) // both order books are read
	b.switched(trade.ModeSandbox)
	b.wait(35)
	b.turnOn()
	// The server takes the order long after the program has given up waiting, in the
	// mode it is in by then.
	b.server.next = []fate{{unknown: true, wrongMode: true, placeAfter: 60 * time.Second, noPush: true}}
	b.buy()
	b.off()
	b.wait(42)
	if l := b.snapshot().Switch.Leaves; l.Unsure != 1 {
		b.fail("leaves %+v, want one order without an outcome", l)
	}
	b.switched(trade.ModeLive)
	b.until("the order to be found", func() bool {
		return slices.ContainsFunc(b.snapshot().Alarms, func(a Alarm) bool { return a.Kind == AlarmWrongMode })
	})
	b.wantMessage("an order meant for sandbox mode was placed in live mode")
	b.wait(10)
	b.wantHeldIn(trade.ModeLive, call, 65)
	b.wantStop(call, StopWorking, "90")
	if orders := b.snapshot().Orders; len(orders) != 1 || !orders[0].WrongMode || orders[0].Mode != trade.ModeLive {
		b.fail("orders %+v, want one marked as in the wrong mode", orders)
	}
	b.wantBlocked("its stop runs only here")
}

// ---------------------------------------------------------------------------
// While it runs
// ---------------------------------------------------------------------------

func TestKeysDuringASwitch(t *testing.T) {
	b := newBench(t, withMode(trade.ModeSandbox))
	b.open()
	b.off()
	b.server.switches.next = []fate{{uplink: 10 * time.Second, queued: true}}
	b.switchTo(trade.ModeLive)
	b.wait(1)
	for _, command := range []Command{
		CloseAll{PressedAt: b.now},
		CancelAll{PressedAt: b.now},
		ClosePosition{Key: b.key(call), PressedAt: b.now},
		HalvePosition{Key: b.key(call), PressedAt: b.now},
		ReversePosition{Key: b.key(call), PressedAt: b.now},
		SetProtection{Key: b.key(call), Protection: protection("5", "", "")},
		PressEntry{Setup: b.core.setup.number, Contract: call, Side: trade.Buy, PressedAt: b.now},
	} {
		said := len(b.core.messages)
		b.send(command)
		if len(b.core.messages) != said+1 || !strings.Contains(b.core.messages[said].Text, "not done") {
			b.fail("%T was not refused with a word", command)
		}
	}
	b.send(TurnOn{Setup: b.core.setup.number})
	b.send(SwitchMode{To: trade.ModeSandbox})
	b.price(call, "85")
	b.wait(5)
	b.wantSwitching()
	b.wantSent("entry BUY 65")
	if b.core.on || b.core.turning != nil {
		b.fail("scalping was turned on during the switch")
	}
	b.wait(8)
	b.wantMode(trade.ModeSandbox)
	b.wait(5)
	b.wantSent("entry BUY 65", "stop CLOSE") // the stop, and none of the presses
}

func TestQuitDuringASwitch(t *testing.T) {
	start := func(t *testing.T) *bench {
		b := newBench(t)
		b.server.switches.next = []fate{{uplink: 10 * time.Second}}
		b.switchTo(trade.ModeSandbox)
		b.wait(1)
		b.send(Quit{})
		b.wantMessage("ends as soon as the server has confirmed its mode")
		b.wait(5)
		if b.core.finished {
			b.fail("ended without knowing the mode")
		}
		return b
	}
	t.Run("once", func(t *testing.T) {
		b := start(t)
		b.wait(5)
		b.wantMode(trade.ModeSandbox)
		if !b.core.finished {
			b.fail("still running")
		}
	})
	t.Run("twice", func(t *testing.T) {
		b := start(t)
		b.send(Quit{})
		if !b.core.finished || !b.snapshot().Switch.Running {
			b.fail("still running, or the switch is forgotten")
		}
	})
	t.Run("with a stop", func(t *testing.T) {
		b := newBench(t, withMode(trade.ModeSandbox))
		b.open()
		b.off()
		b.server.switches.next = []fate{{uplink: 5 * time.Second, queued: true}}
		b.switchTo(trade.ModeLive)
		b.send(Quit{})
		b.wait(8)
		b.answer(AskQuit, AnswerLeave) // still sandbox, so it is asked
		b.wait(1)
		if !b.core.finished {
			b.fail("still running")
		}
	})
}

// The computer sleeps while the request is open. That it never left is then not
// certain.
func TestSleepDuringASwitch(t *testing.T) {
	b := newBench(t)
	b.server.switches.next = []fate{{notSent: true, reply: 100 * time.Second}}
	b.switchTo(trade.ModeSandbox)
	b.wait(1)
	b.sleep(120)
	b.wait(2)
	b.wantSwitching()
	b.wait(6)
	b.wantMode(trade.ModeLive)
	b.wantResult("It is not certain")
}

// The answer that would confirm the mode was asked for before the computer slept,
// and arrives after it. Meanwhile the server has switched.
func TestAnswerFromBeforeASleep(t *testing.T) {
	for name, switching := range map[string]bool{"during a switch": true, "without one": false} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			if switching {
				b.server.switches.next = []fate{{unknown: true, notPlaced: true}}
				b.switchTo(trade.ModeSandbox)
				b.wait(5)
			}
			book := trade.PositionBook{Mode: trade.ModeLive, At: b.now}
			b.step(func() { b.core.askingMode = false; b.core.askMode() })
			b.server.down = true // so that no newer answer comes
			b.sleep(60)
			b.server.switchElsewhere()
			b.step(func() {
				b.core.modeSentAt, b.core.readSentAt = b.now.Add(-time.Minute), b.now.Add(-time.Minute)
				b.core.gotMode(trade.ModeLive, nil)
				b.core.modeSentAt = b.now.Add(-time.Minute)
				b.core.gotPositions(book)
			})
			if s := b.snapshot().Switch; s.Blocked == "" {
				b.fail("the old answer was believed: %+v", s)
			}
			b.server.down = false
			b.wait(12)
			b.wantMode(trade.ModeSandbox)
		})
	}
}

// Two terminals on two computers switch at the same time. Each ends with what the
// server says.
func TestTwoTerminalsSwitch(t *testing.T) {
	b := newBench(t)
	b.server.switches.next = []fate{{reject: true, uplink: 3 * time.Second}}
	b.switchTo(trade.ModeSandbox)
	b.wait(4)
	b.server.switchElsewhere() // the other one is done after our answer
	b.wantSwitching()
	b.wait(12)
	b.wantMode(trade.ModeSandbox)
	b.wantResult(nowSandbox, "another change of the mode was running")
}

// A server that switches long after two equal answers is noticed like a change by
// another program, and nothing of the old mode is sent.
func TestSwitchLongAfterItWasGivenUp(t *testing.T) {
	b := newBench(t, withMode(trade.ModeSandbox))
	b.open()
	b.off()
	b.server.switches.next = []fate{{unknown: true, reply: 40 * time.Second, placeAfter: 20 * time.Second}}
	b.switchTo(trade.ModeLive)
	b.wait(50)
	b.wantMode(trade.ModeSandbox)
	b.wantStop(call, StopWorking, "90")
	b.turnOn()
	b.wait(15)
	b.wantMode(trade.ModeLive)
	b.wantOff(OffModeChanged)
	b.price(call, "85")
	b.wait(5)
	b.wantSent("entry BUY 65")
}

// ---------------------------------------------------------------------------
// Random sessions
// ---------------------------------------------------------------------------

// TestRandomSwitches plays the random sessions of random_test.go with a trader who
// also switches the server, in both directions, with replies that are lost, late,
// refused or never come. On top of what is checked there,
//
//   - nothing is sent during a switch,
//   - no order reaches the other mode because of a switch that was made here,
//   - the program and the server agree on the mode when a switch is over, and
//   - the server gets one request for each time the trader confirmed, at most.
//
// Run more, or one again, with ENGINE_SESSIONS and ENGINE_SEED.
func TestRandomSwitches(t *testing.T) { randomSessions(t, true) }

// modeWatch compares the mode of the program with that of the server.
type modeWatch struct {
	asked   int // how often the trader confirmed a switch
	running bool
	run     int       // of the program, which was started again
	wrong   time.Time // since when they differ without the program knowing
}

type switchCount struct {
	mu   sync.Mutex
	ends map[string]int
}

var switchCounts = switchCount{ends: map[string]int{}}

func (c *switchCount) add(ends map[string]int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for name, n := range ends {
		c.ends[name] += n
	}
}

func (c *switchCount) log(t *testing.T) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t.Logf("switches: %v", c.ends)
}

// switchMode is a trader who wants to change the mode, and sometimes tidies up
// first.
func (p *player) switchMode() {
	b := p.b
	b.send(TurnOff{Reason: OffByTrader})
	if p.chance(75) && p.mayExit(p.refs...) {
		b.send(CloseAll{PressedAt: b.now})
		b.wait(p.between(0.5, 8).Seconds())
		b.send(CancelAll{PressedAt: b.now})
		b.wait(p.between(0.1, 4).Seconds())
	}
	to := otherMode(b.core.mode)
	if p.chance(5) {
		to = b.core.mode // the window was out of date
	}
	p.count("asked")
	if why := b.core.switchBlocked(); why != "" {
		p.count("refused here")
	} else if to != b.core.mode {
		p.count("sent to " + string(to))
	}
	p.modes.asked++
	b.server.switches.fates = p.switchFate
	b.send(SwitchMode{To: to})
}

func (p *player) count(what string) {
	w := &p.b.server.switches
	if w.ends == nil {
		w.ends = map[string]int{}
	}
	w.ends[what]++
}

func (p *player) switchFate() fate {
	f := fate{uplink: p.between(0.003, 0.2), reply: p.between(0.003, 0.2)}
	if !p.faulty {
		return f
	}
	switch p.r.IntN(12) {
	case 0: // the server holds it
		f.uplink = p.between(0.5, 35)
	case 1: // it has switched, and the reply takes long
		f.reply = p.between(0.5, 35)
	case 2: // the connection breaks after it has switched, or HTTP 500
		f.unknown = true
	case 3:
		f.unknown, f.notPlaced = true, true
	case 4: // no answer in time, and it has switched
		f.unknown, f.reply = true, 40*time.Second
	case 5: // no answer in time, and it switches afterwards
		f.unknown, f.reply, f.placeAfter = true, 40*time.Second, p.between(0.1, 9)
	case 6: // the connection breaks, and it switches afterwards
		f.unknown, f.placeAfter = true, p.between(0.1, 12)
	case 7:
		f.queued = true
	case 8:
		f.reject, f.uplink = true, p.between(0.1, 30)
	case 9:
		f.notSent = true
	}
	return f
}

// checkModes compares the two modes ten times a second.
func (p *player) checkModes() {
	b, m := p.b, &p.modes
	w := &b.server.switches
	if !p.switching || b.dead {
		m.running, m.wrong = false, time.Time{}
		return
	}
	running := b.core.switches.running != nil
	if ended := m.running && !running && m.run == b.run; ended && !b.asleep {
		p.count("ended in " + string(b.core.mode))
		if b.core.mode != b.server.mode && b.now.Sub(w.at) > 10*time.Second {
			b.breaks("a switch ended in %s, and the server is in %s", b.core.mode, b.server.mode)
		}
	}
	m.running, m.run = running, b.run
	if len(w.got) > m.asked {
		b.breaks("%d requests to switch for %d confirmations", len(w.got), m.asked)
	}
	if b.asleep || running || b.core.suspect || b.server.down || b.core.mode == b.server.mode || b.core.finished {
		m.wrong = time.Time{}
		return
	}
	if m.wrong.IsZero() {
		m.wrong = b.now
	}
	if b.now.Sub(m.wrong) > 15*time.Second {
		b.breaks("the program says %s, and the server has long been in %s", b.core.mode, b.server.mode)
		m.wrong = time.Time{}
	}
}

// endSwitches waits until every switch is over.
func (p *player) endSwitches() {
	for range 200 {
		if p.b.server.switches.pending == 0 && (p.b.dead || p.b.core.switches.running == nil) {
			return
		}
		p.b.server.down = false
		p.b.wait(1)
	}
	p.b.breaks("a switch never ends")
}
