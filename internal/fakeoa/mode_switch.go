package fakeoa

import (
	"net/http"
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// TogglePath is the call that sets the mode, for Inject and Requests. What a test
// can make of it:
//
//	s.Inject(fakeoa.TogglePath, fakeoa.Slow(5*time.Second))        // switches at once, replies later
//	s.Inject(fakeoa.TogglePath, fakeoa.Late(45*time.Second))       // switches after the client gave up
//	s.Inject(fakeoa.TogglePath, fakeoa.LostReply())                // switches, and the reply is lost
//	s.Inject(fakeoa.TogglePath, fakeoa.LostRequest())              // the same to the client, but nothing changed
//	s.Inject(fakeoa.TogglePath, fakeoa.SwitchFailed())             // switches, then answers HTTP 500
//	s.Inject(fakeoa.TogglePath, fakeoa.SwitchBusy(30*time.Second)) // another change was running: HTTP 409
//	s.Inject(fakeoa.TogglePath, fakeoa.SwitchUnreadable())         // HTTP 503, nothing changed
//	s.Inject(fakeoa.TogglePath, fakeoa.WrongKey())                 // HTTP 403, nothing changed
//	s.SetSemiAuto(true)                                            // HTTP 403 until it is off again
//
// Server.SetMode switches as another program or the dashboard does.
const TogglePath = "/analyzer/toggle"

// Texts of the real server about a switch.
const (
	switchNeedsApproval = "Analyzer mode cannot be switched through the API while Semi-Auto mode is on. Switch it yourself from the top bar in OpenAlgo."
	switchBusy          = `{"message":"Another mode change is still in progress. Try again in a moment.","status":"error"}`
	switchFailed        = `{"message":"An unexpected error occurred","status":"error"}`
	switchUnreadable    = `{"message":"OpenAlgo could not read whether this account needs your approval for orders, so analyzer mode was not changed. Try again in a moment.","status":"error"}`
	keyRefused          = `{"message":"Invalid openalgo apikey","status":"error"}`
)

// SwitchBusy refuses a switch because another one is still running, after waiting
// this long for it. The real server waits 30 seconds.
func SwitchBusy(wait time.Duration) Fault {
	return Fault{Hold: wait, Status: http.StatusConflict, Body: switchBusy, Ignore: true}
}

// SwitchFailed changes the mode and then answers HTTP 500.
func SwitchFailed() Fault {
	return Fault{Status: http.StatusInternalServerError, Body: switchFailed}
}

// SwitchUnreadable refuses a switch because the server could not read whether the
// account needs approval for orders.
func SwitchUnreadable() Fault {
	return Fault{Status: http.StatusServiceUnavailable, Body: switchUnreadable, Ignore: true}
}

// WrongKey refuses the key of one request to any path. The real server does so
// also when the key is right and the broker login has ended.
func WrongKey() Fault {
	return Fault{Status: http.StatusForbidden, Body: keyRefused, Ignore: true}
}

// Mode returns the mode the server is in now, whoever set it.
func (s *Server) Mode() trade.Mode {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mode
}

// ModeSince is a mode and since when the server is in it.
type ModeSince struct {
	Mode trade.Mode
	At   time.Time
}

// Modes returns every mode the server was in, the first one first, whoever set it.
func (s *Server) Modes() []ModeSince {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.modes)
}

// toggleReply sets the mode, as asked for and not the opposite of what it was. The
// lock is held.
func (s *Server) toggleReply(body object) reply {
	sandbox, valid := body["mode"].(bool)
	switch {
	case !valid:
		return failure(http.StatusBadRequest, "{'mode': ['Not a valid boolean.']}")
	case s.semiAuto:
		return failure(http.StatusForbidden, switchNeedsApproval)
	}
	mode := trade.ModeLive
	if sandbox {
		mode = trade.ModeSandbox
	}
	s.switchTo(mode)
	name := modeName(mode)
	return success(object{"data": object{
		"mode": name, "analyze_mode": sandbox, "total_logs": 0, "message": "Analyzer mode switched to " + name,
	}})
}

// switchTo changes the mode. Both accounts stay as they are. The orders of the
// sandbox go on where they stood still, at the prices of now: what the market did
// in between has no effect on them. The lock is held.
func (s *Server) switchTo(mode trade.Mode) {
	before := s.mode
	s.mode = mode
	if before != mode {
		s.modes = append(s.modes, ModeSince{mode, time.Now()})
	}
	if mode != trade.ModeSandbox || before == mode {
		return
	}
	a := s.accounts[mode]
	for _, o := range slices.Clone(a.orders) {
		switch {
		case o.ended():
		case o.paused:
			o.paused = false
			s.work(a, o)
		case o.status == statusTrigger || o.plan.Delay == 0: // the others have a step of their plan to come
			s.matchOrder(a, o)
		}
	}
}

// frozen reports whether the orders of an account stand still. The real server
// stops the engine that fills the orders of the sandbox while it is live. The
// orders at the broker fill whatever the mode is.
func (s *Server) frozen(a *account) bool {
	return a.mode == trade.ModeSandbox && s.mode != trade.ModeSandbox
}
