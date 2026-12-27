package engine

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// This file changes the mode of the server when the trader asks for it. The rules
// are in docs/specs/2026-12-24-mode-switch-design.md.
//
// It has no way of its own to stop sending or to change over: from the request
// until the end the mode is suspect, as after a reply from the wrong mode, and what
// ends it is the answer of the server's status call in gotMode.

const (
	// modeAging is the age at which the mode is asked for although nothing seems
	// wrong, and modeOld the one from which it is too old to decide about a switch.
	modeAging = 4 * time.Second
	modeOld   = 6 * time.Second
	// readsApart is how far apart two equal reads of the mode must be when nobody
	// knows what became of the request. A server that switches late does it between
	// them, or they are both older.
	readsApart = 5 * time.Second

	switchJob = "mode switch"
)

// switches is everything about changing the mode.
type switches struct {
	running *switching // nil when none is
	asked   uint64
	result  string
	// left is the mode the trader has left here, and was told that its stops wait.
	left trade.Mode
	// wokeAt is when the computer last woke up. What was asked before it says
	// nothing about the mode now.
	wokeAt time.Time
}

// switching is a change of the mode from the request until the server has
// confirmed its mode.
type switching struct {
	from, to trade.Mode
	sentAt   time.Time
	slept    bool // the computer slept meanwhile

	answered bool
	outcome  trade.SwitchOutcome
	message  string
	seen     trade.Mode // what the server said first, when one answer is not enough
	seenAt   time.Time
	unread   error // why the status call failed when it was made last, or nil
	told     bool  // the trader was told that it fails
}

// certain reports whether one answer of the status call is enough: the request is
// over, and it cannot change the mode any more. When another change was running,
// that one can still end after the first answer.
func (s *switching) certain() bool {
	switch s.outcome {
	case trade.SwitchDone, trade.SwitchRefused, trade.SwitchNotSent:
		return true
	}
	return false
}

func (s *switching) text() string {
	text := "asking the server which mode it is in"
	switch {
	case !s.answered:
		return "the server was asked, waiting for its answer"
	case !s.certain():
		text = "not certain yet, so the mode is read twice"
	}
	if s.unread == nil {
		return text
	}
	switch s.outcome {
	case trade.SwitchRefused:
		text = "the server refused: " + clause(s.message)
	case trade.SwitchNotSent:
		text = "the request never left this computer: " + clause(s.message)
	}
	return text + ". The mode cannot be read: " + clause(s.unread.Error())
}

// clause takes the full stop from a text that is followed by one.
func clause(text string) string { return strings.TrimRight(text, ". ") }

// modeUnread takes note of how a status call after the reply went. While it fails
// the switch cannot end, and that can last: a key that is refused for the switch is
// refused for the status call as well.
func (c *core) modeUnread(err error) {
	s := c.switches.running
	if s == nil || !s.answered {
		return
	}
	s.unread = err
	if err != nil && !s.told {
		s.told = true
		c.warn("the switch is not over: %s. Nothing is sent meanwhile", s.text())
	}
}

// switchTo takes in the confirmation of the trader.
func (c *core) switchTo(cmd SwitchMode) {
	c.switches.asked++
	c.switches.result = ""
	why := c.switchBlocked()
	if why == "" && cmd.To != otherMode(c.mode) {
		why = "the server is in " + upper(c.mode) + " mode already"
	}
	if why != "" {
		c.switches.result = "The server was not asked to switch: " + why
		c.warn("%s", c.switches.result)
		return
	}
	setter, _ := c.gw.(trade.ModeSetter) // switchBlocked has checked that it is one
	s, to := &switching{from: c.mode, to: cmd.To, sentAt: c.now}, cmd.To
	c.switches.running = s
	c.suspect, c.suspectAt = true, c.now
	c.modeAskAt = c.now.Add(orderLimit) // its answer means nothing before the reply
	c.say("switching the server to %s mode: nothing is sent until it has confirmed its mode", upper(to))
	c.do(job{
		name: switchJob, order: true, // it is not undone when the program ends
		run: func(ctx context.Context) func() {
			result := setter.SetMode(ctx, to)
			return func() { c.switchAnswered(s, result) }
		},
		failed: func() {
			c.switchAnswered(s, trade.SwitchResult{Message: "part of the program failed while the request was sent"})
		},
	})
}

// orderLimit is longer than any request that changes something stays open.
const orderLimit = time.Minute

// switchAnswered takes in what became of the request. Whatever it was, only the
// server's status call says which mode it is in, asked from now on.
func (c *core) switchAnswered(s *switching, result trade.SwitchResult) {
	if c.switches.running != s {
		return
	}
	s.answered, s.outcome, s.message = true, result.Outcome, result.Message
	if s.slept && s.outcome == trade.SwitchNotSent {
		s.outcome = trade.SwitchUnknown // it may have left before the computer slept
	}
	c.log.Info("switch answered", "outcome", s.outcome.String(), "message", s.message)
	c.suspectAt, c.urgent = c.now, true
	c.askMode()
}

// forgetMode is called when the computer was asleep. Anything can have happened to
// the mode meanwhile, so no answer from before counts.
func (c *core) forgetMode() {
	c.modeAt, c.switches.wokeAt = time.Time{}, c.now
	if s := c.switches.running; s != nil {
		s.slept, s.seen = true, trade.ModeUnknown
	}
}

// confirms reports whether an answer of the status call ends the switch.
func (c *core) confirms(mode trade.Mode) bool {
	s := c.switches.running
	switch {
	case !s.answered:
		c.modeAskAt = s.sentAt.Add(orderLimit)
		return false
	case s.certain(), mode == s.seen && c.modeSentAt.Sub(s.seenAt) >= readsApart:
		return true
	case mode != s.seen:
		s.seen, s.seenAt = mode, c.now
	}
	c.modeAskAt = s.seenAt.Add(readsApart)
	return false
}

// switched ends a switch. By now everything goes by the mode the server is in,
// whether that is the one asked for or not.
func (c *core) switched(mode trade.Mode) {
	s := c.switches.running
	c.switches.running = nil
	if mode == s.from {
		c.goodReadAt, c.readFailures = c.now, 0 // not lost: the reads were not used
	} else {
		c.switches.left = s.from
	}
	c.switches.result = ""
	now, about := "The server is now LIVE. Orders are real.", ""
	if mode == trade.ModeSandbox {
		now = "The server is now in SANDBOX. Orders are simulated."
	}
	switch s.outcome {
	case trade.SwitchDone:
		if mode == s.to {
			c.say("%s", now)
			return
		}
		about = "It had just reported the change to " + upper(s.to) + ", so another program may have changed it back."
	case trade.SwitchRefused:
		about = "It did not make this switch: " + s.message
	case trade.SwitchNotSent:
		about = "Nothing was switched, because the request never left this computer: " + s.message
	case trade.SwitchBusy:
		about = "This switch was not made, because another change of the mode was running: " + s.message
	default:
		about = "It is not certain what became of the switch, and the mode can still change by itself for a while. Look at it before you trade. The reason: " + s.message
	}
	c.switches.result = now + " " + about
	c.warn("%s", now)
	c.warn("%s", about)
}

// changedElsewhereTo says that the mode has changed, unless the trader did it here.
// The end of the switch says it then.
func (c *core) changedElsewhereTo(mode trade.Mode) {
	if c.switches.running == nil {
		c.switches.left = trade.ModeUnknown // the next alarm is news again
		c.warn("the server is now in %s mode", mode)
	}
}

// heldBySwitch reports that a command is not carried out because a switch is
// running. A close or a cancel that waited for the end of it could act minutes
// after the press, so it is dropped, with a word.
func (c *core) heldBySwitch(command Command) bool {
	if c.switches.running == nil {
		return c.forTheOtherMode(command)
	}
	switch cmd := command.(type) {
	case SetProtection:
		if cmd.Key.IsZero() {
			return false // it is for new entries
		}
	case PressEntry, ClosePosition, HalvePosition, ReversePosition, CloseAll, CancelAll, SetLimit, RaiseLimit, RemoveLimit:
	default:
		return false
	}
	c.warn("not done: the mode of the server is being switched. Press again when the screen says LIVE or SANDBOX")
	return true
}

// forTheOtherMode reports that a command is not carried out because it is about a
// position of the mode the server has left, or about all of them. The same contract
// can be open in both, and the trader did not mean what is here.
func (c *core) forTheOtherMode(command Command) bool {
	var key market.Key
	mode, all := c.mode, false
	switch cmd := command.(type) {
	case CloseAll:
		mode, all = cmd.Mode, true
	case CancelAll:
		mode, all = cmd.Mode, true
	case SetLimit:
		mode, all = cmd.Mode, true
	case RaiseLimit:
		mode, all = cmd.Mode, true
	case RemoveLimit:
		mode, all = cmd.Mode, true
	case ClosePosition:
		key, mode = cmd.Key, cmd.Mode
	case HalvePosition:
		key, mode = cmd.Key, cmd.Mode
	case SetProtection:
		key, mode = cmd.Key, cmd.Mode
	}
	if key.IsZero() && !all || mode == c.mode || mode == trade.ModeUnknown || c.mode == trade.ModeUnknown {
		return false
	}
	about := upper(mode)
	if !all {
		about = c.name(key.Ref()) + " in " + about
	}
	c.warn("not done: this was for %s, and the server is in %s mode now", about, upper(c.mode))
	return true
}

// ---------------------------------------------------------------------------
// When it is refused
// ---------------------------------------------------------------------------

// switchBlocked returns why the mode cannot be changed now, or "".
func (c *core) switchBlocked() string {
	_, able := c.gw.(trade.ModeSetter)
	switch {
	case !able:
		return "this program was started without the means to do it"
	case c.switches.running != nil:
		return "a switch is already running"
	case c.watching():
		return c.watchingText()
	case c.quitting:
		return "the program is about to end"
	case c.mode == trade.ModeUnknown:
		return "the server has not said yet whether it is live or in sandbox mode"
	case c.suspect:
		return "the server may be changing between live and sandbox mode"
	case c.now.Sub(c.modeAt) > modeOld:
		return "the server has not said for some seconds which mode it is in"
	case c.on:
		return "keyboard scalping is on, press Esc first"
	case c.turning != nil:
		return "keyboard scalping is being turned on, press Esc first"
	}
	if why := c.onTheWay(); why != "" {
		return why
	}
	if c.mode == trade.ModeLive {
		for _, a := range c.contracts {
			if a.mode != c.mode {
				continue
			}
			if why := c.boundToLive(a); why != "" {
				return why
			}
		}
	}
	return ""
}

// onTheWay returns what is on its way to the server or may still be, or "". It
// could arrive after the switch, and then an order meant for the sandbox is real.
func (c *core) onTheWay() string {
	for _, o := range slices.Concat(c.history, c.ghosts) { // those of the last session are only among the ghosts
		name := c.name(o.key.Ref())
		switch {
		case o.open:
			return fmt.Sprintf("the %s order of %s is on its way, wait for the answer", o.side, name)
		case o.canceling, o.phase == phaseAccepted && !o.cancelled.IsZero() && c.now.Sub(o.cancelled) < cancelWithin:
			return fmt.Sprintf("the %s order of %s is being cancelled, wait until it is", o.side, name)
		case o.phase == phaseQueued && o.mode == c.mode:
			return fmt.Sprintf("the %s order of %s waits for approval in OpenAlgo, and would be placed in the other mode after the switch", o.side, name)
		case o.uncertain() && c.now.Sub(o.sentAt) < earlyFor:
			return fmt.Sprintf("the server may still place the %s order of %s, wait until its outcome is known", o.side, name)
		}
	}
	for _, a := range c.contracts {
		b := a.atBroker
		switch {
		case len(a.waiting) > 0:
			return "a press for " + c.name(a.ref()) + " waits for its turn"
		case b != nil && (b.sent && b.stop.OrderID == "" && !b.lost || a.mode == c.mode && !b.resting):
			return "a stop order of " + c.name(a.ref()) + " is on its way to the broker"
		case b != nil && b.releasing && a.mode == c.mode:
			return "the stop order of " + c.name(a.ref()) + " is being cancelled, wait until it is"
		}
	}
	return ""
}

// uncertain reports whether nobody can say for sure what became of the order, also
// when it is not looked for any more.
func (o *order) uncertain() bool {
	return o.phase == phaseUnknown || o.phase == phaseEnded && (o.final == OrderUnknown || o.final == OrderNotPlaced)
}

// boundToLive returns why the server must not leave live mode because of this
// position, or "". Its stop would stand still, and nobody would follow its orders.
func (c *core) boundToLive(a *contract) string {
	name, closes := c.name(a.ref()), "F6 closes it"
	flying := a.flying()
	if a.here.IsZero() && len(flying) == 0 {
		closes = "Choose it with Tab: x closes it, s changes or removes its stop" // F6 leaves it alone
	}
	unknown := slices.IndexFunc(flying, func(o *order) bool { return o.phase == phaseUnknown })
	switch {
	case unknown >= 0 && flying[unknown].reduces():
		return fmt.Sprintf("it is not known whether the order to close %s was placed. Look at your broker first. F6 closes it again", name)
	case unknown >= 0:
		return fmt.Sprintf("it is not known what became of the %s order of %s. F6 closes what is open of it", flying[unknown].side, name)
	case a.doubted != nil:
		return fmt.Sprintf("a stop order of %s may be at your broker. Look for it there and cancel it. %s", name, closes)
	case a.exit != nil:
		return fmt.Sprintf("%s is being closed, wait until it is. %s", name, closes)
	case a.atBroker != nil:
		return fmt.Sprintf("the stop order %s of %s is open at your broker, and nobody here would watch it. %s", a.atBroker.stop.OrderID, name, closes)
	case len(flying) > 0:
		return fmt.Sprintf("the %s order of %s is still open. F7 cancels it, F6 cancels it and closes what it bought or sold", flying[0].side, name)
	case a.exposed() && (a.stop != nil || a.want != nil):
		return fmt.Sprintf("%s is open, and its stop runs only here. In sandbox mode it would have none. %s", name, closes)
	case a.exposed() && a.unclaimed:
		return fmt.Sprintf("%s is open without a stop, and one of your last orders here may have opened it. Choose it with Tab: s sets a stop, x closes it", name)
	case len(a.orders) > 0 || !a.settling.IsZero():
		return fmt.Sprintf("the server does not show the last order of %s yet", name)
	case !a.baseKnown && a.stop != nil:
		return fmt.Sprintf("it is not known yet whether %s is still open, and its stop runs only here. In sandbox mode it would have none", name)
	case !a.baseKnown && a.unclaimed:
		return fmt.Sprintf("it is not known yet whether %s is still open, and one of your last orders here may have opened it", name)
	}
	return ""
}

// guarded reports whether there is a stop with something to protect. After a start
// the size of a position from elsewhere is not known until it was read, so its stop
// counts by itself until then. That is not so for a provisional one, which is that of
// an entry, nor after an order of ours: these say how much there can be.
func (a *contract) guarded() bool {
	unread := !a.baseKnown && a.settling.IsZero()
	return a.stop != nil && (a.exposed() || unread && !a.stop.Provisional)
}

// ---------------------------------------------------------------------------
// What the screen shows
// ---------------------------------------------------------------------------

// showSwitch adds the switch to a snapshot. While one runs, nothing in it may look
// like the account of one mode or the other.
func (c *core) showSwitch(s *Snapshot) {
	s.Switch = Switch{Asked: c.switches.asked, Result: c.switches.result}
	if r := c.switches.running; r != nil {
		s.Mode, s.Day, s.DayPartial = trade.ModeUnknown, nil, false
		s.Switch.To, s.Switch.Running, s.Switch.Since, s.Switch.Text = r.to, true, r.sentAt, r.text()
	}
	s.Switch.Blocked = c.switchBlocked()
	if c.mode == trade.ModeUnknown || c.suspect {
		return
	}
	s.Switch.To = otherMode(c.mode)
	leaves := &s.Switch.Leaves
	leaves.Known = !c.goodReadAt.IsZero() && c.now.Sub(c.goodReadAt) <= modeOld && c.readFailures == 0
	for _, a := range c.contracts {
		guarded := a.guarded() && a.stop.Broker == nil || a.exit != nil
		if a.mode != c.mode {
			if guarded {
				s.Switch.Resumes++
			}
			continue
		}
		if !a.held().IsZero() {
			leaves.Positions++
		}
		if guarded {
			leaves.Stops++
		}
		if a.atBroker != nil {
			leaves.Orders++
		}
		for _, o := range a.flying() {
			if o.phase == phaseUnknown {
				leaves.Unsure++
			} else {
				leaves.Orders++
			}
		}
	}
}

// ordersToShow leaves out what has ended in the other mode: its prices would stand
// under the name of this one.
func (c *core) ordersToShow() []*order {
	return slices.DeleteFunc(slices.Clone(c.history), func(o *order) bool {
		return c.mode != trade.ModeUnknown && o.mode == otherMode(c.mode) && o.phase == phaseEnded && !o.strayed
	})
}

// leftKnowingly reports that an alarm only says what the trader has confirmed a
// moment ago: that the stops of the mode that was left wait. It stays in view, but
// does not cover the screen.
func (c *core) leftKnowingly(kind AlarmKind, mode trade.Mode) bool {
	return kind == AlarmModeChanged && (mode == c.switches.left || c.switches.running != nil)
}
