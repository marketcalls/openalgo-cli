package e2e

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// Every reply of the design, from the made-up server through the real client.

const switched = `{"status":"success","data":{"mode":"live","analyze_mode":false,"total_logs":0,"message":"Analyzer mode switched to live"}}`

func (r *rig) switchTo(mode trade.Mode) {
	r.t.Helper()
	if s := r.engine.Snapshot().Switch; s.Blocked != "" || s.To != mode {
		r.fail("the switch to %s is not offered: %+v", mode, s)
	}
	r.send(engine.SwitchMode{To: mode})
	r.wait(0.01)
}

func (r *rig) off() { r.send(engine.TurnOff{Reason: engine.OffByTrader}); r.wait(0.1) }

// orders counts every request that could change something, except the switch.
func (r *rig) orders() (n int) {
	for _, path := range []string{"/placeorder", "/placesmartorder", "/cancelorder", "/cancelallorder", "/closeposition", "/modifyorder"} {
		n += r.sent(path)
	}
	return n
}

// wantSwitching checks that the program is in neither mode.
func (r *rig) wantSwitching() {
	r.t.Helper()
	if s := r.engine.Snapshot(); !s.Switch.Running || s.Mode != trade.ModeUnknown {
		r.fail("want it switching: mode %q, %+v", s.Mode, s.Switch)
	}
}

// wantMode checks that the program and the server agree, and what was said.
func (r *rig) wantMode(mode trade.Mode, says ...string) {
	r.t.Helper()
	s := r.engine.Snapshot()
	if s.Mode != mode || r.server.Mode() != mode || s.Switch.Running || s.Activation.On {
		r.fail("want %s with scalping off: the server is in %s, mode %q, %+v", mode, r.server.Mode(), s.Mode, s.Switch)
	}
	for _, part := range says {
		if !strings.Contains(s.Switch.Result, part) {
			r.fail("the result is %q, want %q", s.Switch.Result, part)
		}
	}
	if len(says) == 0 && s.Switch.Result != "" {
		r.fail("the result is %q, want none", s.Switch.Result)
	}
}

func TestSwitchReplies(t *testing.T) {
	const (
		refused   = "It did not make this switch: "
		uncertain = "It is not certain what became of the switch"
	)
	inject := func(f fakeoa.Fault) func(*rig) {
		return func(r *rig) { r.server.Inject(fakeoa.TogglePath, f) }
	}
	for _, test := range []struct {
		name  string
		setup func(*rig)
		ends  bool    // in the mode asked for
		until float64 // it is not over before
		by    float64
		says  []string
	}{
		{"success", func(*rig) {}, true, 0, 1, nil},
		{"success after ten seconds", inject(fakeoa.Slow(10 * time.Second)), true, 9.5, 11, nil},
		{"approval", func(r *rig) { r.server.SetSemiAuto(true) }, false, 0, 1, []string{refused, "from the top bar in OpenAlgo"}},
		{"wrong key", inject(fakeoa.WrongKey()), false, 0, 1, []string{refused, "key"}},
		{"another change is running", inject(fakeoa.SwitchBusy(30 * time.Second)), false, 34, 37, []string{"another change of the mode was running"}},
		{"unreadable", inject(fakeoa.SwitchUnreadable()), false, 0, 1, []string{refused, "could not read whether this account needs your approval"}},
		{"too many requests", inject(fakeoa.RateLimited()), false, 0, 1, []string{refused}},
		{"not understood", inject(fakeoa.Fault{Ignore: true, Status: http.StatusBadRequest, Body: `{"status":"error","message":"no mode was given"}`}), false, 0, 1, []string{refused, "no mode was given"}},
		{"switched, and HTTP 500", inject(fakeoa.SwitchFailed()), true, 4.5, 7, []string{uncertain}},
		{"switched, and the reply is lost", inject(fakeoa.LostReply()), true, 4.5, 7, []string{uncertain}},
		{"not switched, and no reply", inject(fakeoa.LostRequest()), false, 4.5, 47, []string{uncertain}},
		{"switched after the program gave up", inject(fakeoa.Late(43 * time.Second)), true, 44.5, 55, []string{uncertain}},
	} {
		t.Run(test.name, func(t *testing.T) {
			play(t, []kase{option, sandbox}, func(r *rig) {
				to := other(r.kase.mode)
				test.setup(r)
				r.switchTo(to)
				if test.until > 0 {
					r.wait(test.until)
					r.wantSwitching()
				}
				r.wait(test.by - test.until)
				want := r.kase.mode
				if test.ends {
					want = to
				}
				r.wantMode(want, test.says...)
				if n := r.sent(fakeoa.TogglePath); n != 1 {
					r.fail("%d requests to switch were sent", n)
				}
				if n := r.orders(); n != 0 {
					r.fail("%d other requests were sent", n)
				}
				r.wantNoAlarm()
				r.server.SetSemiAuto(false)
				r.until("the positions to be read", func() bool { return r.engine.Snapshot().Activation.Blocked == "" })
				r.on() // and it works again, in the mode the server is in
				r.buy()
				r.wait(4)
				if held := r.held(want); !held.Equal(dec(r.kase.size)) {
					r.fail("the %s account holds %s", want, held)
				}
			})
		})
	}
}

// The server says that it has done what nobody asked for. Only the status call
// counts.
func TestSwitchReplyThatNamesTheOtherMode(t *testing.T) {
	play(t, []kase{option}, func(r *rig) {
		r.server.Inject(fakeoa.TogglePath, fakeoa.Fault{Ignore: true, Status: http.StatusOK, Body: switched})
		r.switchTo(trade.ModeSandbox)
		r.wait(8)
		r.wantMode(trade.ModeLive, "The server is now LIVE.")
	})
}

// The computer is offline: nothing left it, and the mode cannot be asked for.
func TestSwitchWithoutAConnection(t *testing.T) {
	play(t, []kase{option, sandbox}, func(r *rig) {
		down := func(on bool) func(*fakeoa.Behavior) { return func(b *fakeoa.Behavior) { b.Unreachable = on } }
		r.server.Behave(down(true))
		r.switchTo(other(r.kase.mode))
		r.wait(20)
		r.wantSwitching()
		r.server.Behave(down(false))
		r.wait(20)
		r.wantMode(r.kase.mode, "The server is now ")
		if n := r.sent(fakeoa.TogglePath); n > 1 {
			r.fail("the request was repeated: %d", n)
		}
	})
}

// A position of the sandbox waits there with its stop, while the server is live and
// through a restart, and goes on afterwards.
func TestSandboxPositionThroughLiveAndBack(t *testing.T) {
	play(t, []kase{sandbox}, func(r *rig) {
		r.open()
		r.off()
		r.switchTo(trade.ModeLive)
		r.wait(2)
		r.wantMode(trade.ModeLive)
		sent := r.orders()
		r.move("0.85") // past the stop
		r.send(engine.CloseAll{PressedAt: time.Now()})
		r.wait(5)
		r.crash()
		r.boot()
		r.wait(5)
		if n := r.orders(); n != sent {
			r.fail("%d orders were sent while the server was live", n-sent)
		}
		if held := r.held(trade.ModeSandbox); !held.Equal(dec("65")) {
			r.fail("the sandbox holds %s", held)
		}
		r.server.Move(r.kase.ref, "100")
		r.wait(2)
		r.switchTo(trade.ModeSandbox)
		r.wait(5)
		r.wantMode(trade.ModeSandbox)
		r.wantStop(engine.StopWorking)
		r.move("0.85")
		r.wait(6)
		r.wantHeld("0")
		r.wantNoAlarm()
	})
}

// A live position with a stop of this program keeps the server in live mode, until
// it is closed.
func TestLivePositionKeepsTheMode(t *testing.T) {
	play(t, []kase{option, stock, perpetual, coin}, func(r *rig) {
		r.open()
		r.off()
		if why := r.engine.Snapshot().Switch.Blocked; !strings.Contains(why, r.kase.ref.Symbol) || !strings.Contains(why, "F6 closes it") {
			r.fail("blocked is %q", why)
		}
		r.send(engine.SwitchMode{To: trade.ModeSandbox})
		r.wait(2)
		if n := r.sent(fakeoa.TogglePath); n != 0 {
			r.fail("the server was asked to switch")
		}
		r.send(engine.CloseAll{PressedAt: time.Now()})
		r.wait(8)
		r.switchTo(trade.ModeSandbox)
		r.wait(2)
		r.wantMode(trade.ModeSandbox)
	})
}

// The program is killed while its request is open. The server switches all the
// same, and the next start goes by what the server says.
func TestCrashDuringASwitch(t *testing.T) {
	play(t, []kase{sandbox}, func(r *rig) {
		r.open()
		r.off()
		r.server.Inject(fakeoa.TogglePath, fakeoa.Slow(20*time.Second))
		r.switchTo(trade.ModeLive)
		r.wait(2)
		r.crash()
		sent := r.orders()
		r.move("0.85")
		r.boot()
		r.wait(10)
		r.wantMode(trade.ModeLive)
		if n := r.orders(); n != sent {
			r.fail("%d orders were sent to the live account", n-sent)
		}
		if held := r.held(trade.ModeLive); !held.IsZero() {
			r.fail("the live account holds %s", held)
		}
	})
}
