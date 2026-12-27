package engine

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

const (
	// serverLostAfter is how long good reads of the position may be missing, and
	// serverLostReads how many reads may fail in a row.
	serverLostAfter = 10 * time.Second
	serverLostReads = 3
	// gapAfter is a jump of the clock that means the computer slept.
	gapAfter = 5 * time.Second
	modeWait = 10 * time.Second
)

// turning is a request to turn scalping on that waits for the server to confirm
// its mode.
type turning struct {
	setup uint64
}

// turnOn takes in the confirmation of the trader. The mode is read once more
// first, because everything pressed from now on goes there.
func (c *core) turnOn(cmd TurnOn) {
	switch blocked := c.blocked(); {
	case c.on:
		return
	case blocked != "":
		c.warn("scalping stays off: %s", blocked)
	case cmd.Setup != c.setup.number:
		c.warn("scalping stays off: the screen had just changed, look and try again")
	default:
		c.turning = &turning{setup: cmd.Setup}
		c.askMode()
	}
}

// turnedOn finishes turning on after the mode was read again.
func (c *core) turnedOn(err error) {
	asked := c.turning
	c.turning = nil
	switch blocked := c.blocked(); {
	case err != nil:
		c.warn("scalping stays off: the mode could not be checked: %s", whyNot(err))
	case blocked != "":
		c.warn("scalping stays off: %s", blocked)
	case asked.setup != c.setup.number:
		c.warn("scalping stays off: the screen had just changed, look and try again")
	default:
		c.on, c.off, c.offText, c.changedAt = true, "", "", c.now
		c.dropRaise()
		c.say("scalping is on")
	}
}

// turnOff turns scalping off and drops every press still waiting. Stops and
// exits go on. When the loss limit does it by itself, a press that waits still counts, since
// the trader may be getting out: an entry is refused by the limit then.
func (c *core) turnOff(reason OffReason, text string) {
	if c.turning != nil {
		c.turning = nil
		c.warn("scalping stays off: %s", text)
	}
	for _, a := range c.contracts {
		c.callOff(a)
		if reason == OffLossLimit {
			a.keepPresses()
		} else {
			c.discard(a, "scalping was turned off")
		}
		c.dropReverse(a, "scalping was turned off")
	}
	if !c.on {
		return
	}
	c.on, c.off, c.offText, c.changedAt = false, reason, text, c.now
	c.warn("scalping is off: %s", text)
}

// blocked returns why scalping cannot be turned on now, or "".
func (c *core) blocked() string {
	switch {
	case c.watching():
		return c.watchingText()
	case c.quitting:
		return "the program is about to end"
	case c.mode == trade.ModeUnknown:
		return short(c.modeFailure, "the mode of the server is not known yet")
	case c.suspect:
		return "the mode of the server may be changing"
	case c.broker == "":
		return "the broker is not known yet"
	case c.goodReadAt.IsZero():
		return "the positions have not been read yet"
	case c.orderBookAt.IsZero():
		return "the order book has not been read yet"
	case c.serverLost():
		return short(c.readFailure, noAnswer)
	case c.feed.Status != stream.Connected:
		return "there is no live price feed"
	case c.damaged[c.mode] != nil:
		return "the saved state cannot be read or written: " + c.damaged[c.mode].Error()
	}
	if why := c.limitBlocks(); why != "" {
		return why
	}
	return c.setupBlocked()
}

// watching reports whether another terminal trades this account.
func (c *core) watching() bool { return c.heldBy != nil }

func (c *core) watchingText() string {
	if c.holderEnded {
		return "the terminal that traded this account has ended, and this one only watches: quit and start openalgo scalp again"
	}
	return fmt.Sprintf("another terminal trades this account (process %d), this one only watches", c.heldBy.PID)
}

// serverLost reports whether the position can no longer be read.
func (c *core) serverLost() bool {
	return c.readFailures >= serverLostReads ||
		!c.goodReadAt.IsZero() && c.now.Sub(c.goodReadAt) > serverLostAfter
}

// connection takes in a change of the live connection.
func (c *core) connection(s stream.State) {
	was := c.feed.Status
	if s.Status != was || c.feed.Since.IsZero() {
		c.feed.Since = c.now
	}
	c.feed.Status, c.feed.Text = s.Status, s.Message
	c.rejected = s.Rejected
	switch {
	case s.Status == stream.Connected && was != stream.Connected:
		c.chart.reconnected()
	case s.Status != stream.Connected && was == stream.Connected:
		c.turnOff(OffFeedLost, "the live price feed was lost")
	}
}

// ---------------------------------------------------------------------------
// Live and sandbox
// ---------------------------------------------------------------------------

// askMode reads the mode with the server's own status call.
func (c *core) askMode() {
	if c.askingMode {
		return
	}
	c.askingMode, c.modeSentAt = true, c.now
	c.read("mode", modeWait, func(ctx context.Context) func() {
		mode, err := c.gw.Mode(ctx)
		return func() { c.gotMode(mode, err) }
	}, func() { c.gotMode(trade.ModeUnknown, fmt.Errorf("part of the program failed")) })
}

func (c *core) gotMode(mode trade.Mode, err error) {
	c.askingMode, c.modeAskAt = false, c.now.Add(time.Second)
	if c.suspect && c.modeSentAt.Before(c.suspectAt) || c.modeSentAt.Before(c.switches.wokeAt) {
		c.askMode() // this answer is older than the suspicion, or than a sleep
		return
	}
	if err == nil && mode == trade.ModeUnknown {
		err = fmt.Errorf("the server did not say")
	}
	c.modeFailure = trade.FailureOf(err)
	c.modeUnread(err)
	if err == nil && c.switches.running != nil {
		if !c.confirms(mode) {
			return
		}
		defer c.switched(mode)
	}
	if err == nil {
		c.modeAt = c.now
		if mode != c.mode {
			c.switchMode(mode)
		} else if c.suspect {
			c.suspect = false
			c.resume()
		}
	}
	if c.turning != nil {
		c.turnedOn(err)
	}
}

// suspectMode is called when a reply came from another mode than expected. Until
// the server confirms its mode nothing is sent, because it could reach the wrong
// account.
func (c *core) suspectMode(seen trade.Mode) {
	if seen == trade.ModeUnknown || c.mode == trade.ModeUnknown || seen == c.mode && !c.suspect {
		return
	}
	if !c.suspect {
		c.suspect, c.suspectAt = true, c.now
	}
	c.turnOff(OffModeChanged, "the server changed between live and sandbox mode")
	if c.quitting && !c.quitAgain {
		c.warn("%s", endsLater)
	}
	c.askMode()
}

// switchMode makes the server's mode ours. Everything of the other mode is frozen
// as it is.
func (c *core) switchMode(mode trade.Mode) {
	was, since := c.mode, c.modeSince
	c.mode, c.suspect, c.modeSince = mode, false, c.now
	for _, a := range c.contracts {
		// While the other mode was on, nobody could see whether the position is back.
		if a.mode == trade.ModeSandbox && mode == trade.ModeLive {
			for _, o := range a.flying() {
				switch {
				case o.limited() && o.orderID == "":
					c.warn("%s: the server has not answered yet about its limit order, which can be in either mode", c.name(a.ref()))
				case o.limited():
					c.warn("%s: its limit order in the sandbox is cancelled when the server is back in SANDBOX mode", c.name(a.ref()))
				}
			}
		}
		for _, d := range a.dropped {
			if a.mode == mode && since.Sub(d.at) <= restoreFor {
				d.at = c.now
			}
		}
		// A close of the other mode with an unknown outcome may have reached this one,
		// or still do so.
		for _, o := range c.history {
			if a.mode == mode && o.mode != mode && o.key == a.key && o.reduces() && o.orderID == "" {
				a.closeAfter = later(a.closeAfter, o.sentAt.Add(notFoundFor))
			}
		}
	}
	for _, o := range c.history {
		o.alikeOpen = false // that was about the orders of the other mode
	}
	c.goodReadAt, c.orderBookAt, c.ordersReadAt, c.readFailures = time.Time{}, time.Time{}, time.Time{}, 0
	c.ordersReplyAt = time.Time{}
	c.day, c.dayPartial = nil, false
	c.selected = keyOfNothing
	c.dropRaise()
	c.withdrawQuestions()
	c.quitDecided = map[market.Key]bool{} // and so was what was decided for the same contract there
	if was != trade.ModeUnknown {
		c.turnOff(OffModeChanged, "the server is now in "+string(mode)+" mode")
		c.changedElsewhereTo(mode)
	}
	c.resume()
}

// resume makes everything of the current mode wait for a fresh look at the
// positions before it acts again.
func (c *core) resume() {
	for _, a := range c.contracts {
		if a.mode == c.mode {
			c.unwatched(a)
			a.hold = c.now
			a.same = sighting{}
		}
	}
	c.wantRead()
}

func otherMode(mode trade.Mode) trade.Mode {
	if mode == trade.ModeLive {
		return trade.ModeSandbox
	}
	return trade.ModeLive
}

// strayed takes in an order that was accepted in the other mode. It is a real
// order there, so it is followed there, and an entry gets its stop there.
func (c *core) strayed(a *contract, o *order, result trade.OrderResult) {
	mode := result.Mode
	if mode == trade.ModeUnknown {
		mode = otherMode(a.mode)
	}
	other := c.contract(mode, a.in, a.product)
	c.save(a.mode)
	a.orders = without(a.orders, o)
	a.touched, a.same = c.now, sighting{}
	o.mode, o.strayed = mode, true
	c.opens(other, o)
	if !o.reduces() && other.settled() && other.base.Sub(other.ours).Equal(o.side.Signed(o.quantity)) {
		other.base = other.ours // the position book was faster, and it is counted below
	}
	other.orders = append(other.orders, o)
	other.touched = c.now
	if !slices.Contains(c.strays, o) {
		c.strays = append(c.strays, o)
	}
	if !c.on { // as after a switch, and then turning off says nothing
		c.warn("%s: an order meant for %s mode was placed in %s mode", c.name(o.key.Ref()), a.mode, mode)
	}
	c.turnOff(OffWrongMode, fmt.Sprintf("an order meant for %s mode was placed in %s mode", a.mode, mode))
	c.accepted(other, o, result.OrderID)
	if a.exit != nil {
		c.dropReverse(a, "the close reached the wrong mode")
		a.exit.next = c.now.Add(againNotSent)
		a.exit.why = "the close was accepted in " + string(mode) + " mode"
	}
	c.save(a.mode)
	c.suspectMode(mode)
}

// ---------------------------------------------------------------------------
// Sleep
// ---------------------------------------------------------------------------

// watchClock compares the wall clock with the last event. The clock that Go
// measures with stands still while the computer sleeps, so it would hide a gap.
func (c *core) watchClock() {
	wall := c.now.Round(0)
	gap := wall.Sub(c.wall)
	first := c.wall.IsZero()
	c.wall = wall
	if !first && gap > gapAfter {
		c.woke(gap)
	}
}

// woke is called after a time in which this program did not run. No price or
// position from before it can be trusted, and nobody knows what became of the
// requests that were open.
func (c *core) woke(gap time.Duration) {
	c.warn("this computer was asleep for %s: prices and positions are being read again", gap.Round(time.Second))
	c.turnOff(OffFeedLost, "the computer was asleep")
	c.dropRaise()
	for _, p := range c.prices {
		p.restart(c.now)
	}
	for _, a := range c.contracts {
		c.unwatched(a)
		a.hold, a.same = c.now, sighting{}
		if a.stop != nil {
			a.verify = true
		}
		for _, d := range a.dropped {
			if d.entry != nil && c.now.Add(-gap).Sub(d.at) <= restoreFor {
				d.at = c.now // the books were not read meanwhile, so what it filled can show up now
			}
		}
		for _, o := range a.flying() {
			if o.open {
				o.gap = true
				o.phase = phaseUnknown
			}
		}
	}
	c.ordersKnown, c.ordersReadAt, c.ordersReplyAt = map[trade.Mode]bool{}, time.Time{}, time.Time{} // others may have traded meanwhile
	c.forgetMode()
	c.goodReadAt = c.now // not lost: it has not been asked
	c.readFailures = 0
	c.wantRead()
}

func without(orders []*order, o *order) []*order {
	var out []*order
	for _, other := range orders {
		if other != o {
			out = append(out, other)
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Position book
// ---------------------------------------------------------------------------

const (
	readBusy  = 400 * time.Millisecond // something waits for the position
	readOpen  = time.Second            // a position, an order in flight, or a book that may still go back
	readQuiet = 3 * time.Second
	readLimit = 5 * time.Second
)

// wantRead asks for a position read that starts after now.
func (c *core) wantRead() { c.readAfter = c.now }

// readPositions reads the position book when it is time to: at once when a
// decision waits for it, and otherwise every second or every three.
func (c *core) readPositions() {
	if c.readingPositions || c.mode == trade.ModeUnknown {
		return
	}
	gap := readQuiet
	for _, a := range c.contracts {
		if a.mode != c.mode {
			continue
		}
		waits := !a.settling.IsZero() || !a.hold.IsZero() || a.exit != nil || len(a.waiting) > 0 || a.verify
		switch {
		case waits:
			gap = readBusy
		case a.exposed() || len(a.orders) > 0 || c.now.Before(a.pastUntil) || a.mayAppear(c.now):
			gap = min(gap, readOpen)
		}
	}
	if c.readAfter.After(c.readSentAt) {
		gap = readBusy / 2
	}
	if c.now.Sub(c.readSentAt) < gap {
		return
	}
	c.readingPositions, c.readSentAt = true, c.now
	c.read("positions", readLimit, func(ctx context.Context) func() {
		book := c.gw.Positions(ctx)
		return func() { c.gotPositions(book) }
	}, func() { c.gotPositions(trade.PositionBook{}) })
}

func (c *core) gotPositions(book trade.PositionBook) {
	c.readingPositions = false
	if c.readSentAt.Before(c.modeSince) {
		return // asked before the mode changed
	}
	if book.Err != nil || book.At.IsZero() {
		c.readFailures++
		c.readFailure = trade.FailureOf(book.Err)
		for _, a := range c.contracts {
			if a.mode == c.mode {
				a.failed = true
			}
		}
		if c.serverLost() {
			c.turnOff(OffServerLost, short(c.readFailure, noAnswer))
		}
		return
	}
	if book.Mode != c.mode {
		c.suspectMode(book.Mode)
		return
	}
	if c.suspect {
		return // the mode is being confirmed
	}
	c.readFailures, c.goodReadAt = 0, c.now
	if !c.readSentAt.Before(c.switches.wokeAt) {
		c.modeAt = c.now
	}
	c.book = book
	for _, row := range book.Rows {
		if !row.Quantity.Valid || row.Quantity.Decimal.IsZero() || c.find(c.mode, keyOf(row)) != nil {
			continue
		}
		in := c.instrument(row.Ref)
		if in.Kind == market.KindSpot || pending(in) {
			c.lookUp(row.Ref) // it is, or can be, a wallet balance and no position
			continue
		}
		a := c.contract(c.mode, in, row.Product)
		a.baseKnown = true
		if c.adopt(a, row.Quantity.Decimal) {
			continue
		}
		a.base, a.average, a.unclaimed = row.Quantity.Decimal, row.AveragePrice, c.mayBeOurs(a.mode, a.key)
		a.setLeg(a.base, c.bookAverage(a))
		c.repriced(a)
		if a.unclaimed {
			c.save(a.mode)
		}
	}
	for _, a := range c.contracts {
		if a.mode == c.mode {
			c.observe(a, book.Find(c.mode, a.ref(), a.product))
		}
	}
	c.addDay(book.Rows)
}

// addDay adds up the server's profit and loss of the day by currency. Amounts in
// a currency that is not known are left out.
func (c *core) addDay(rows []trade.Position) {
	c.day, c.dayPartial = nil, false
	for _, row := range rows {
		currency := c.instrument(row.Ref).Currency
		if !row.PnL.Valid || currency == "" {
			c.dayPartial = c.dayPartial || !row.PnL.Valid || !row.PnL.Decimal.IsZero()
			continue
		}
		index := 0
		for index < len(c.day) && c.day[index].Currency != currency {
			index++
		}
		if index == len(c.day) {
			c.day = append(c.day, Money{Currency: currency, Amount: decimal.Zero})
		}
		c.day[index].Amount = c.day[index].Amount.Add(row.PnL.Decimal)
	}
}
