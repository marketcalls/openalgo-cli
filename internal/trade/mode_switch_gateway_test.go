package trade_test

import (
	"context"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// setter gives the part of the gateway that changes the mode, as the programs get
// it.
func setter(t *testing.T, g trade.Gateway) trade.ModeSetter {
	t.Helper()
	s, ok := g.(trade.ModeSetter)
	if !ok {
		t.Fatal("the gateway cannot change the mode")
	}
	return s
}

// What each reply of the server leads to, and which mode the server is really in
// afterwards. The outcome must never claim more than that.
func TestSwitchAgainstTheServer(t *testing.T) {
	const waits = 40 * time.Second
	inject := func(fault fakeoa.Fault) func(*fakeoa.Server) {
		return func(s *fakeoa.Server) { s.Inject(fakeoa.TogglePath, fault) }
	}
	tests := []struct {
		name     string
		prepare  func(s *fakeoa.Server)
		want     trade.SwitchOutcome
		switched bool
		took     time.Duration
	}{
		{"good", nil, trade.SwitchDone, true, 0},
		{"slow", inject(fakeoa.Slow(39 * time.Second)), trade.SwitchDone, true, 39 * time.Second},
		{"waited for another change", inject(fakeoa.Late(35 * time.Second)), trade.SwitchDone, true, 35 * time.Second},
		{"too slow", inject(fakeoa.Slow(5 * time.Minute)), trade.SwitchUnknown, true, waits},
		{"changes only after the client gave up", inject(fakeoa.Late(45 * time.Second)), trade.SwitchUnknown, false, waits},
		{"busy", inject(fakeoa.SwitchBusy(30 * time.Second)), trade.SwitchBusy, false, 30 * time.Second},
		{"approval needed", func(s *fakeoa.Server) { s.SetSemiAuto(true) }, trade.SwitchRefused, false, 0},
		{"wrong key", inject(fakeoa.WrongKey()), trade.SwitchRefused, false, 0},
		{"account not readable", inject(fakeoa.SwitchUnreadable()), trade.SwitchRefused, false, 0},
		{"rate limited", inject(fakeoa.RateLimited()), trade.SwitchRefused, false, 0},
		{"error after the change", inject(fakeoa.SwitchFailed()), trade.SwitchUnknown, true, 0},
		{"reply lost after the change", inject(fakeoa.LostReply()), trade.SwitchUnknown, true, 0},
		{"request lost", inject(fakeoa.LostRequest()), trade.SwitchUnknown, false, 0},
		{"unreachable", func(s *fakeoa.Server) { s.Behave(func(b *fakeoa.Behavior) { b.Unreachable = true }) }, trade.SwitchNotSent, false, 0},
	}
	for _, from := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		to := map[trade.Mode]trade.Mode{trade.ModeLive: trade.ModeSandbox, trade.ModeSandbox: trade.ModeLive}[from]
		for _, tt := range tests {
			t.Run("to "+string(to)+"/"+tt.name, func(t *testing.T) {
				withServer(t, func(t *testing.T, s *fakeoa.Server, g trade.Gateway) {
					s.SetMode(from)
					if tt.prepare != nil {
						tt.prepare(s)
					}
					got := setter(t, g).SetMode(t.Context(), to)
					if got.Outcome != tt.want || (got.Message == "") != (tt.want == trade.SwitchDone) {
						t.Errorf("got %q, %q, want %q", got.Outcome, got.Message, tt.want)
					}
					if took := got.EndedAt.Sub(got.SentAt); took != tt.took {
						t.Errorf("took %v, want %v", took, tt.took)
					}
					want := from
					if tt.switched {
						want = to
					}
					if s.Mode() != want {
						t.Errorf("the server is in %s mode, want %s", s.Mode(), want)
					}
					if sent := len(s.Requests(fakeoa.TogglePath)); tt.want != trade.SwitchNotSent && sent != 1 {
						t.Errorf("sent %d requests", sent)
					}
				})
			})
		}
	}
}

// The mode can change after the program gave up waiting. One look at the mode right
// after the reply is then not enough.
func TestALateSwitch(t *testing.T) {
	withServer(t, func(t *testing.T, s *fakeoa.Server, g trade.Gateway) {
		s.Inject(fakeoa.TogglePath, fakeoa.Late(42*time.Second))
		if got := setter(t, g).SetMode(t.Context(), trade.ModeSandbox); got.Outcome != trade.SwitchUnknown {
			t.Errorf("got %+v", got)
		}
		if mode, err := g.Mode(t.Context()); mode != trade.ModeLive || err != nil {
			t.Errorf("right after: %q, %v", mode, err)
		}
		time.Sleep(5 * time.Second)
		if mode, err := g.Mode(t.Context()); mode != trade.ModeSandbox || err != nil {
			t.Errorf("5 seconds later: %q, %v", mode, err)
		}
	})
}

// It sets the mode and does not flip it.
func TestSwitchToTheModeItIsIn(t *testing.T) {
	withServer(t, func(t *testing.T, s *fakeoa.Server, g trade.Gateway) {
		for range 2 {
			if got := setter(t, g).SetMode(t.Context(), trade.ModeSandbox); got.Outcome != trade.SwitchDone || s.Mode() != trade.ModeSandbox {
				t.Errorf("got %+v, the server is in %s mode", got, s.Mode())
			}
		}
	})
}

// A shorter limit of the caller holds, and does not make the request undone.
func TestSwitchStoppedByItsOwner(t *testing.T) {
	withServer(t, func(t *testing.T, s *fakeoa.Server, g trade.Gateway) {
		s.Inject(fakeoa.TogglePath, fakeoa.Slow(5*time.Minute))
		ctx, stop := context.WithTimeout(t.Context(), time.Second)
		defer stop()
		got := setter(t, g).SetMode(ctx, trade.ModeSandbox)
		if got.Outcome != trade.SwitchUnknown || got.Message == "" || got.EndedAt.Sub(got.SentAt) != time.Second {
			t.Errorf("got %+v", got)
		}
		if s.Mode() != trade.ModeSandbox {
			t.Error("the server had switched already")
		}
	})
}
