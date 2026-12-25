package desk

import (
	"context"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// Switcher is what the one who asks the server for another mode has to tell the desk.
// The Desk that New returns has it. It is not part of Desk, because no panel may use
// it: package ticket asks for the mode, and nobody else.
type Switcher interface {
	// BeginSwitch says that the server is about to be asked for a mode. From the
	// snapshot that has Server.Switching on, the mode is not known, whatever a reply
	// says. Send the request only after that snapshot is there.
	BeginSwitch(to trade.Mode)
	// EndSwitch says how that request ended. The desk then asks the server for its
	// mode, and believes no answer to an earlier question. One answer is enough when it
	// is certain what became of the request. Otherwise the server has to name the same
	// mode twice, SwitchApart after each other. Until then Server.Switching stays.
	EndSwitch(outcome trade.SwitchOutcome)
}

const (
	// SwitchApart is the least time between the two answers that are needed when it is
	// not certain whether the server has switched, or still will.
	SwitchApart = 5 * time.Second
	// switchLimit is how long the server may take to name its mode. An older answer
	// would be of no use for an order anyway.
	switchLimit = 5 * time.Second
)

// change is a change of the mode that this program has asked for.
type change struct {
	to      trade.Mode // or ModeUnknown while there is none
	ended   bool       // the request has
	outcome trade.SwitchOutcome
	ask     *job       // the question for the mode
	named   trade.Mode // the answer that needs a second one
	// namedAt is core.ran when it came. Setting the clock of the computer forward must
	// not make the pause until the second one shorter.
	namedAt time.Duration
}

var _ Switcher = (*desk)(nil)

func (d *desk) BeginSwitch(to trade.Mode) {
	d.call(func(c *calls) { c.change = append(c.change, func(c *core) { c.beginSwitch(to) }) })
}

func (d *desk) EndSwitch(outcome trade.SwitchOutcome) {
	d.call(func(c *calls) { c.change = append(c.change, func(c *core) { c.endSwitch(outcome) }) })
}

func (c *core) switching() bool { return c.change.to != trade.ModeUnknown }

func (c *core) beginSwitch(to trade.Mode) {
	if c.switching() {
		c.drop(c.change.ask)
	}
	c.change = change{to: to, ask: askAfterChange()}
	c.server.Switching = to
	c.setMode(trade.ModeUnknown)
	c.urgent = true
}

func askAfterChange() *job {
	return &job{name: "the mode after a change", lane: LaneAccount, tellsKey: true}
}

func (c *core) endSwitch(outcome trade.SwitchOutcome) {
	if c.switching() {
		c.change.ended, c.change.outcome = true, outcome
	}
}

// confirmMode asks for the mode once the request to change it has ended. While the key
// is refused only the position book tries it, since the server counts refused keys.
func (c *core) confirmMode() {
	j := c.change.ask
	if !c.change.ended || c.server.Reach == Refused || !c.due(j) {
		return
	}
	if c.change.named != trade.ModeUnknown && c.ran-c.change.namedAt < SwitchApart {
		return
	}
	var mode trade.Mode
	c.ask(j, func(ctx context.Context) (err error) {
		ctx, stop := context.WithTimeout(ctx, switchLimit)
		defer stop()
		mode, err = c.cfg.Gateway.Mode(ctx)
		return err
	}, func(sent time.Time, err error) bool {
		switch {
		case err != nil:
			c.probeFailedAt = c.now
			return false
		case mode == trade.ModeUnknown:
			j.until = c.now.Add(PositionsClose)
			return false
		case !c.change.certain(mode) && mode != c.change.named:
			c.change.named, c.change.namedAt = mode, c.ran
			return true
		}
		c.change = change{}
		c.server.Switching = trade.ModeUnknown
		c.believeMode(mode, sent) // it was asked after the change
		c.readAgain()
		return true
	})
}

// certain reports whether one answer is enough to believe that the server is in a
// mode. When it said that it has switched and then names the other mode, something
// else is going on.
func (ch change) certain(mode trade.Mode) bool {
	switch ch.outcome {
	case trade.SwitchDone:
		return mode == ch.to
	case trade.SwitchRefused, trade.SwitchNotSent:
		return true
	}
	return false
}

// readAgain reads what is on screen, since order updates were not believed meanwhile.
// What is still on its way left before the mode was named and may be about the other
// account, so nobody waits for it.
func (c *core) readAgain() {
	for _, j := range append(c.jobs.books(), c.jobs.positions, c.jobs.probe) {
		c.drop(j)
	}
}
