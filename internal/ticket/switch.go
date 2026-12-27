package ticket

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// Switcher is the part of Tickets that changes the mode of the server. It is here and
// not in a package of its own, because only this one knows what is on its way, and
// because nothing may be sent while the mode is changing.
type Switcher interface {
	// Switch asks the server for the other mode, once, and returns the number of the
	// ModeSwitch that then is in the snapshot. changes is desk.Server.ModeChanges of the
	// screen on which the trader confirmed it: after any change since then it does
	// nothing. Any error means that nothing was asked for. It ends an open review.
	//
	// Until the server has named its mode after its reply, Confirm sends nothing.
	Switch(to trade.Mode, changes uint64) (id uint64, err error)
}

// ModeSwitch is the last change of the mode that was asked for from this window.
type ModeSwitch struct {
	ID       uint64
	From, To trade.Mode
	State    SwitchState
	SentAt   time.Time
	// Outcome is what became of the request, once State is not SwitchAsking.
	Outcome trade.SwitchOutcome
	// Mode is what the server named after it, once State is SwitchEnded.
	Mode trade.Mode
	// Text is what there is to know, in a sentence for the trader. It is "" when it
	// says nothing about the server of now any more.
	Text string
	// Message is the reason in the words of the server, or "".
	Message string
}

// SwitchState is how far a change of the mode is.
type SwitchState uint8

const (
	// SwitchAsking: there is no answer yet.
	SwitchAsking SwitchState = iota
	// SwitchChecking: the request is over, and the server has not named its mode yet.
	SwitchChecking
	// SwitchEnded: Mode is what the server is in.
	SwitchEnded
)

// Running reports whether the mode is changing. Nothing is sent meanwhile.
func (s *ModeSwitch) Running() bool { return s != nil && s.State != SwitchEnded }

// Why Switch refuses. Their texts are for the trader. ErrHeld is one of them too.
var (
	ErrSwitching     = errors.New("the server is changing its mode, so nothing can be sent")
	ErrSwitchUnknown = errors.New("it is not known which mode the server is in")
	ErrSwitchOld     = errors.New("the server has not named its mode for some seconds")
	ErrSwitchSending = errors.New("an order, a change or a cancel is on its way, wait for its answer")
	ErrSwitchChanged = errors.New("the mode has changed meanwhile, so nothing was switched")
	ErrNoSwitch      = errors.New("the mode cannot be changed from here")
)

// switchReady is how long the desk may take to show that the mode is changing. The
// request does not leave before.
const switchReady = 3 * time.Second

// switchLastWord is how long the end of the program waits for the server to name its
// mode after an unfinished switch. It has to name it twice, 5 seconds apart, when the
// answer was not certain.
const switchLastWord = 12 * time.Second

// SwitchRefused returns why the mode must not be changed now, or nil. It is what
// Switch goes by, for the window that asks the trader.
func (s *Snapshot) SwitchRefused(server desk.Server, now time.Time) error {
	switch {
	case s.Switch.Running() || server.Switching != trade.ModeUnknown:
		return ErrSwitching
	case s.HeldBy != nil:
		return ErrHeld
	case server.Mode == trade.ModeUnknown:
		return ErrSwitchUnknown
	case !recent(server.ModeAt, now):
		return ErrSwitchOld
	case slices.ContainsFunc(s.Reports, func(r Report) bool { return r.State == Sending || r.Running() }):
		return ErrSwitchSending
	}
	return nil
}

// OtherMode is the mode that a switch goes to.
func OtherMode(mode trade.Mode) trade.Mode {
	switch mode {
	case trade.ModeLive:
		return trade.ModeSandbox
	case trade.ModeSandbox:
		return trade.ModeLive
	}
	return trade.ModeUnknown
}

// modeSwitch is a ModeSwitch with what the engine needs to follow it.
type modeSwitch struct {
	ModeSwitch
	changes uint64 // desk.Server.ModeChanges when it was confirmed
}

func (e *engine) Switch(to trade.Mode, changes uint64) (uint64, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.publish()
	server, now := e.cfg.Desk.Snapshot().Server, time.Now()
	if err := e.newest.Load().SwitchRefused(server, now); err != nil {
		return 0, err
	}
	switcher, able := e.cfg.Desk.(desk.Switcher)
	switch {
	case server.ModeChanges != changes || to != OtherMode(server.Mode):
		return 0, ErrSwitchChanged
	case !able || e.cfg.Modes == nil || e.run == nil:
		return 0, ErrNoSwitch
	}
	e.closeReview()
	e.lastID++
	s := &modeSwitch{ModeSwitch: ModeSwitch{ID: e.lastID, From: server.Mode, To: to, SentAt: now}, changes: changes}
	s.tell(server)
	e.change = s
	e.publish()
	e.work.Go(func() { e.deliverSwitch(s, switcher) })
	return s.ID, nil
}

// deliverSwitch sends the request once the desk does not name a mode any more, and has
// the desk ask for the mode after it.
func (e *engine) deliverSwitch(s *modeSwitch, switcher desk.Switcher) {
	switcher.BeginSwitch(s.To)
	result := trade.SwitchResult{Outcome: trade.SwitchNotSent, Message: "this program was not ready for it"}
	if e.deskSwitches(s.To) {
		result = e.setMode(s.To)
	}
	e.mu.Lock()
	s.Outcome, s.Message, s.State = result.Outcome, result.Message, SwitchChecking
	s.tell(e.cfg.Desk.Snapshot().Server)
	e.publish()
	e.mu.Unlock()
	// Without the message: the text of the server is not for the log.
	e.log.Info("the mode was asked for", "to", string(s.To), "outcome", result.Outcome.String())
	switcher.EndSwitch(result.Outcome)
	e.poke()
}

// deskSwitches waits until the desk says that the mode is changing: from then on
// neither the screen nor an order goes by the mode of before.
func (e *engine) deskSwitches(to trade.Mode) bool {
	for until := time.Now().Add(switchReady); time.Now().Before(until); time.Sleep(tick / 10) {
		if e.cfg.Desk.Snapshot().Server.Switching == to {
			return true
		}
	}
	return false
}

// setMode makes the one call. It ends by itself after 40 seconds, so it is not cut
// short when the program is asked to end.
func (e *engine) setMode(to trade.Mode) (result trade.SwitchResult) {
	defer func() {
		if fault := recover(); fault != nil {
			e.log.Error("changing the mode failed", "reason", fmt.Sprint(fault), "stack", string(debug.Stack()))
			result = trade.SwitchResult{Message: "this program failed while it sent the request"}
		}
	}()
	return e.cfg.Modes.SetMode(context.Background(), to)
}

// followSwitch finds out from the desk how a change of the mode went, and keeps what is
// said about it true. The lock is held.
func (e *engine) followSwitch(server desk.Server) {
	s := e.change
	if s == nil {
		return
	}
	known := server.Mode != trade.ModeUnknown && server.Switching == trade.ModeUnknown
	switch s.State {
	case SwitchChecking:
		// The mode went away and came back.
		if known && server.ModeChanges >= s.changes+2 {
			s.State, s.Mode = SwitchEnded, server.Mode
		}
	case SwitchEnded:
		if known && server.Mode != s.Mode && !s.late(server.Mode) {
			e.change = nil // something else has changed it since
			return
		}
	}
	s.tell(server)
}

// noteMode remembers since when the server is in its mode. A book of this mode from
// before the server was in the other one is not about now. The lock is held.
func (e *engine) noteMode(server desk.Server) {
	if server.Mode == trade.ModeUnknown || server.Mode == e.mode {
		return
	}
	if e.mode != trade.ModeUnknown {
		e.modeFrom = server.ModeAt
	}
	e.mode = server.Mode
}

// awaitSwitch gives the server a moment to name its mode when the program ends while
// it is changing, so that the last word on the terminal can say which one it is.
func (e *engine) awaitSwitch() {
	for until := time.Now().Add(switchLastWord); time.Now().Before(until); time.Sleep(tick) {
		e.mu.Lock()
		e.followSwitch(e.cfg.Desk.Snapshot().Server)
		e.publish()
		running := e.change != nil && e.change.Running()
		e.mu.Unlock()
		if !running {
			return
		}
	}
}

// late reports whether a mode is what a request without a certain answer asked for,
// although the server had named the other one after it.
func (s *modeSwitch) late(mode trade.Mode) bool {
	return s.Outcome == trade.SwitchUnknown && s.Mode == s.From && mode == s.To
}

// ModeSentence says what a mode means for new orders.
func ModeSentence(mode trade.Mode) string {
	switch mode {
	case trade.ModeLive:
		return "The server is now LIVE. Orders are real."
	case trade.ModeSandbox:
		return "The server is now in SANDBOX. Orders are simulated."
	}
	return "It is not known which mode the server is in."
}

// tell writes the text, which names no mode but the one the server is in.
func (s *modeSwitch) tell(server desk.Server) {
	to, now := strings.ToUpper(string(s.To)), ModeSentence(server.Mode)
	switch {
	case s.State == SwitchAsking:
		s.Text = "The server was asked for " + to + " and has not answered yet. Nothing can be sent until it has named its mode."
	case s.State == SwitchChecking && (s.Outcome == trade.SwitchUnknown || s.Outcome == trade.SwitchBusy):
		s.Text = "It is not certain what the server has done. Nothing can be sent until it has named the same mode twice."
	case s.State == SwitchChecking:
		s.Text = "The server has answered. Nothing can be sent until it has named its mode."
	case server.Mode == trade.ModeUnknown || server.Switching != trade.ModeUnknown:
		s.Text = ""
	case s.late(server.Mode):
		s.Text = "The server has switched late. " + now
	case s.Outcome == trade.SwitchRefused:
		s.Text = "The switch was refused and changed nothing. " + now
	case s.Outcome == trade.SwitchNotSent:
		s.Text = "The request did not leave this computer and changed nothing. " + now
	case s.Outcome == trade.SwitchBusy:
		s.Text = "Another change was running, so this one changed nothing. " + now
	case s.Outcome == trade.SwitchDone && s.Mode == s.To:
		s.Text = now
	case s.Outcome == trade.SwitchDone:
		s.Text = "The server said that it had switched to " + to + ", and then named the other mode. " + now
	case s.Mode == s.To:
		s.Text = "There was no certain answer, but the server names " + to + ". " + now
	default:
		s.Text = now + " There was no certain answer, so it may still switch to " + to + ": look at the mode before every order."
	}
}

// Uncertain lists the requests that a switch leaves behind without a certain outcome,
// and those that wait for approval in OpenAlgo.
func (s *Snapshot) Uncertain() (unknown, queued []Report) {
	for _, r := range s.Reports {
		switch {
		case unsure(r.State):
			unknown = append(unknown, r)
		case r.State == Queued:
			queued = append(queued, r)
		}
	}
	return unknown, queued
}
