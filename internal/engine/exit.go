package engine

import (
	"context"
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

const (
	// exitPatience is how long a close may stay unanswered or unfilled.
	exitPatience  = 3 * time.Second
	againNotSent  = 500 * time.Millisecond
	againRejected = 3 * time.Second
	againSlowly   = 10 * time.Second // after three failures
	notFoundFor   = 5 * time.Second  // no sign of a close for this long means it can be sent again
	exitTries     = 3
	forceWait     = time.Second     // how long a repeated press waits for a last look
	ordersFirst   = 2 * time.Second // how long a close waits for the first look at the order book of a mode
	exitTooLong   = 6 * time.Second // a close that takes this long raises the alarm
)

// exit is a position being closed. It lasts until the position is believed flat.
type exit struct {
	purpose   store.Purpose
	pressedAt time.Time
	shown     decimal.Decimal
	started   time.Time
	next      time.Time // nothing is sent before this
	failures  int       // closes in a row that did not work
	nothing   int       // replies in a row that there was nothing to close
	resent    int       // closes sent again after one with an unknown outcome
	pieces    bool      // too large for one order
	force     time.Time // the trader pressed again although the outcome is not known
	sold      bool      // the sale of a coin has filled, and nothing was bought since it was sent
	bought    time.Time // when more of the coin was last known to be bought, or zero
	empty     bool      // nothing was held when it began, only a limit entry was open, and nothing has shown since
	why       string    // what went wrong last
	reverse   *press    // the entry to send once the position is flat
}

// startExit begins to close a position. A second request changes nothing, except
// that it lets a close with an unknown outcome be sent again.
func (c *core) startExit(a *contract, purpose store.Purpose, pressedAt time.Time, shown decimal.Decimal) {
	c.discard(a, "the position is being closed")
	c.callOff(a) // before any close leaves, see inTheWay
	if x := a.exit; x != nil {
		c.pressedAgain(a, x)
		return
	}
	if purpose == store.PurposeClose {
		c.trust(a)
	}
	a.exit = &exit{purpose: purpose, pressedAt: pressedAt, shown: shown, started: c.now, empty: a.limitOpen() != nil && a.held().IsZero()}
	c.save(a.mode)
	c.pursue(a)
}

// trust ends the wait for a late position book when the trader presses x during
// the alarm: the next size the server shows is taken as the truth. It reports
// whether there was such an alarm.
func (c *core) trust(a *contract) bool {
	if _, told := c.alarmSince[alarmID{AlarmPositionLate, a.key, a.mode}]; !told || !a.late(c.now) {
		return false
	}
	a.trusted = c.now
	c.wantRead()
	return true
}

func (c *core) pressedAgain(a *contract, x *exit) {
	c.dropReverse(a, "the close was asked for again")
	switch o := a.closing(); {
	case a.exitQueued():
		c.warn("%s: a close already waits for approval in OpenAlgo, so no other is sent", c.name(a.ref()))
	case o != nil && !o.cancelled.IsZero() && c.now.Sub(o.cancelled) >= cancelWithin:
		c.warn("%s: the last close may still be working, so no other is sent. Cancel it at your broker", c.name(a.ref()))
	case o != nil && c.unanswered(o) && !a.spot():
		if x.force.IsZero() {
			x.force = c.now
			c.wantRead()
			c.ordersReadAt = time.Time{}
			c.say("%s: closing again", c.name(a.ref()))
		}
	case c.trust(a):
		c.say("%s: closing what the server shows now", c.name(a.ref()))
	default:
		x.next = c.now // the trader does not want to wait
		c.say("%s is already being closed", c.name(a.ref()))
	}
	c.pursue(a)
}

// closing returns the order in flight that reduces the position, or nil.
func (a *contract) closing() *order {
	for _, o := range a.flying() {
		if o.reduces() {
			return o
		}
	}
	return nil
}

// exitQueued reports whether an order that reduces the position waits for
// approval. No other is sent beside it.
func (a *contract) exitQueued() bool {
	o := a.closing()
	return o != nil && o.phase == phaseQueued
}

// unanswered reports whether a close has had no useful answer for so long that
// the trader has to be told.
func (c *core) unanswered(o *order) bool {
	return o.reduces() && (o.phase == phaseSending || o.phase == phaseUnknown) && c.now.Sub(o.sentAt) >= exitPatience
}

// closePosition takes in the x key.
func (c *core) closePosition(cmd ClosePosition) {
	a := c.selectedContract(cmd.Key, "close")
	switch {
	case a == nil:
	case a.here.IsZero() && !a.unclaimed && a.exit == nil && len(a.orders) == 0:
		c.askCloseElsewhere(a, c.pressedAt(cmd.PressedAt))
	default:
		c.startExit(a, store.PurposeClose, c.pressedAt(cmd.PressedAt), decimal.Zero)
	}
}

// closeAll takes in F6: it repeats the single close for everything opened here.
func (c *core) closeAll(cmd CloseAll) {
	if c.watching() {
		c.warn("nothing sent: %s", c.watchingText())
		return
	}
	count := 0
	for _, a := range slices.Clone(c.contracts) {
		ours := !a.here.IsZero() || len(a.orders) > 0
		if a.mode == c.mode && ours {
			c.startExit(a, store.PurposeClose, c.pressedAt(cmd.PressedAt), decimal.Zero)
			count++
		}
	}
	if count == 0 {
		c.warn("there is no position opened here")
	}
}

// pursue takes the next step in closing a position. It is called after every
// event, and sends at most one order.
func (c *core) pursue(a *contract) {
	x := a.exit
	if x == nil || c.frozen(a) || !a.hold.IsZero() || pending(a.in) {
		return
	}
	if r := x.reverse; r != nil {
		since := x.pressedAt
		if r.clearing {
			since = x.started // the press waited for the end of a limit order, and its new limit is from then
		}
		if c.now.Sub(since) > exitPatience {
			c.dropReverse(a, "the close took longer than 3 seconds")
		}
	}
	if a.atBroker != nil {
		c.releaseBroker(a) // the broker's stop could fire beside our close
		return
	}
	if o := a.closing(); o != nil {
		c.watchClose(a, x, o)
		return
	}
	flying := a.flying() // only entries now
	if slices.ContainsFunc(flying, (*order).inherited) {
		return // an order of the last session has to be looked for first
	}
	c.callOff(a)
	held := a.held()
	x.empty = x.empty && held.IsZero()
	switch {
	case a.reduced, held.IsZero(), slices.ContainsFunc(flying, a.against):
		// Either the position does not show an earlier close yet, or it is flat.
		// Closing now could sell twice. First make sure nothing more can fill.
		c.cancelAll(flying)
		if held.IsZero() && len(flying) == 0 && a.settled() {
			c.flat(a)
		}
		return
	case !c.ordersKnown[a.mode] && c.now.Sub(c.modeSince) < ordersFirst:
		return // else its order could not be told from an older one
	case a.readsFlat() && !a.behind(), c.now.Before(x.next), !a.spot() && (c.now.Before(a.closeAfter) || c.overstated(a, held)):
		return
	}
	if slices.ContainsFunc(flying, c.inTheWay) {
		return
	}
	c.sendClose(a, x, held, flying)
}

// inTheWay reports whether a close has to wait a moment for a limit entry. What is left
// of that entry rests at a price better than any other, so the close would trade with it
// and the position would stay. Its cancel leaves first. Any answer to that will do, and
// no answer is not waited for either.
func (c *core) inTheWay(o *order) bool {
	return o.limited() && o.phase == phaseAccepted && !o.answered && c.now.Sub(o.cancelled) < cancelFirst
}

// overstated reports whether the position book shows the other side, or an old
// size, or may go back to one. The server works out a full close from that book,
// so it would trade too much. An order that was given up can put the book on the
// other side at any moment, as long as it does not show our own entry.
func (c *core) overstated(a *contract, held decimal.Decimal) bool {
	if a.behind() && c.mayStillClose(a, held) {
		return true
	}
	unsure := c.now.Before(a.pastUntil) && len(a.past) > 0
	if !a.seen.Valid || unsure && c.now.Sub(a.readBy) > time.Second {
		return unsure
	}
	return a.seen.Decimal.Sign() == -held.Sign() || a.repeats(a.seen.Decimal, c.now)
}

// mayStillClose reports whether an order that was given up can close the position at any
// moment, or a part of it.
func (c *core) mayStillClose(a *contract, held decimal.Decimal) bool {
	return slices.ContainsFunc(append(c.astray(), c.ghosts...), func(o *order) bool {
		return o.key == a.key && !o.full() && o.side == trade.ClosingSide(held)
	})
}

// sendClose sends the order that fits: a full close, or one piece of a position
// that is too large for one order, or the sale of a coin.
func (c *core) sendClose(a *contract, x *exit, held decimal.Decimal, flying []*order) {
	o := &order{purpose: x.purpose, side: trade.ClosingSide(held), pressedAt: x.pressedAt, shown: x.shown}
	limit := a.in.PieceLimit(c.maxLots)
	switch {
	case a.spot():
		if len(flying) > 0 {
			c.cancelAll(flying)
		}
		if slices.ContainsFunc(flying, func(o *order) bool { return o.restored }) {
			return // nobody knows what the wallet was before it, so it has to end first
		}
		if a.readBy.Before(a.touched) {
			c.wantRead()
			return // the wallet has to be read after the last order
		}
		quantity, ok := c.sellable(a, held)
		switch {
		case ok:
		case (x.sold || !x.bought.IsZero()) && c.now.Sub(a.touched) < bookLate:
			return // the wallet may be behind
		case len(flying) > 0:
			return // what is open can still buy, so the position is not closed before it has ended
		case x.sold && a.missing.IsZero():
			c.say("%s: what is left is too little to sell", c.name(a.ref()))
			c.settle(a, decimal.Zero, c.now)
			return
		default:
			x.failures = max(x.failures, exitTries)
			x.why = "the wallet does not show the coins"
			x.next = c.now.Add(againSlowly)
			return
		}
		o.quantity = quantity
		for _, entry := range flying {
			entry.sold = entry.filled.Decimal // its end may be known only after the sale
		}
		c.placeMarket(a, o)
	case x.pieces && limit.IsPositive() && held.Abs().GreaterThan(limit):
		if len(flying) > 0 || !a.settled() {
			c.cancelAll(flying)
			return
		}
		o.purpose, o.quantity = store.PurposePiece, limit
		c.placeMarket(a, o)
	default:
		full := trade.FullClose{Ref: a.ref(), Product: a.product, Side: o.side, Mode: a.mode}
		c.place(a, o, func(ctx context.Context) trade.OrderResult { return c.gw.CloseFull(ctx, full) })
	}
}

// sellable returns how much of a coin can be sold: at most what was bought here,
// never more than the wallet shows, in whole steps.
func (c *core) sellable(a *contract, quantity decimal.Decimal) (decimal.Decimal, bool) {
	quantity = decimal.Min(quantity, a.point())
	if a.seen.Valid {
		quantity = decimal.Min(quantity, a.seen.Decimal)
	}
	quantity = a.in.WholeLots(quantity)
	return quantity, quantity.IsPositive()
}

// watchClose follows a close with an unknown outcome. Only a full close is ever
// sent again: it can do no harm when the first one worked and the position shows
// it. Everything else is looked for until it is explained.
func (c *core) watchClose(a *contract, x *exit, o *order) {
	asked := !x.force.IsZero() // the trader pressed again
	if a.spot() || o.phase != phaseUnknown && (o.phase != phaseSending || !asked) {
		return
	}
	if asked {
		looked := o.lookedAt.After(x.force) && a.same.last.After(x.force)
		if looked || c.now.Sub(x.force) >= forceWait {
			x.force = time.Time{}
			if sold := o.side.Signed(a.same.size.Sub(a.point())); x.pieces && !o.full() && a.same.reported && a.same.last.After(o.repliedAt) && sold.IsPositive() {
				// Only the position shows that it has worked. Another piece could sell more than
				// is left, which a full close cannot, since the server works out its size.
				c.finish(a, o, OrderUnknown, decimal.NewNullDecimal(sold))
				return
			}
			c.giveUp(a, o)
			x.next = c.now
			c.pursue(a)
		}
		return
	}
	quiet, held := o.repliedAt.Add(notFoundFor), o.held
	if o.restored {
		// The server may still work on a request of the last session, and what was
		// held before it follows from the orders of that session.
		quiet, held = later(quiet, o.sentAt.Add(earlyFor)), a.point()
	}
	switch {
	case !o.full() || o.open || o.unsure || x.resent >= exitTries:
	case o.lookedAt.Before(quiet) || a.same.last.Before(quiet):
	case a.same.reported && a.same.size.Equal(held) && !a.same.size.IsZero():
		x.resent++
		c.giveUp(a, o)
		x.next = c.now
		c.pursue(a)
	}
}

// exitEnded takes in the end of an order that reduced a position.
func (c *core) exitEnded(a *contract, o *order) {
	x := a.exit
	if o.purpose == store.PurposeBrokerStop && !o.restored {
		return
	}
	if x == nil {
		if o.final != OrderFilled {
			c.warn("%s %s %s %s%s", o.side, o.quantity, c.name(a.ref()), o.final, because(o.reason))
		}
		return
	}
	switch o.final {
	case OrderFilled, OrderUnknown:
	case OrderNotPlaced:
		c.dropReverse(a, "the close was not placed")
	default:
		c.dropReverse(a, "the close was "+string(o.final))
		c.warn("closing %s: %s%s", c.name(a.ref()), o.final, because(o.reason))
	}
	x.force = time.Time{}
	if o.reason != "" {
		x.why = o.reason
	}
	wait := time.Duration(0)
	switch o.final {
	case OrderFilled, OrderUnknown:
		x.failures, x.nothing, x.resent, x.why = 0, 0, 0, ""
		x.sold = a.spot() && !x.bought.After(o.sentAt)
		return
	case OrderNothing:
		x.nothing++
		wait = twoReads
		if x.nothing >= exitTries {
			wait = againSlowly
		}
		x.next = o.repliedAt.Add(wait)
		return
	case OrderNotSent:
		wait = againNotSent
	case OrderRejected:
		wait = againRejected
		if limit := a.in.PieceLimit(c.maxLots); !x.pieces && limit.IsPositive() && o.held.Abs().GreaterThan(limit) {
			x.pieces, wait = true, 0
			c.warn("%s: %s is too large for one order, closing it in pieces of %s", c.name(a.ref()), o.held.Abs(), limit)
		}
	case OrderNotPlaced:
		return
	}
	x.failures++
	if x.failures >= exitTries {
		wait = againSlowly
	}
	x.next = c.now.Add(wait)
}

// exited is called when a position that was being closed is flat.
func (c *core) exited(a *contract, x *exit, completed bool) {
	switch {
	case x.reverse != nil && completed && c.on:
		p := x.reverse
		if result, why := c.enter(a, p, store.PurposeReentry); result != pressDone {
			c.warn("%s is closed, but not reversed: %s", c.name(a.ref()), why)
		}
	case x.reverse != nil:
		c.warn("%s is closed, but not reversed: scalping is off", c.name(a.ref()))
	case x.empty:
		c.say("%s: nothing had filled, so there was nothing to close", c.name(a.ref()))
	case x.nothing > 0:
		c.say("%s was already closed", c.name(a.ref()))
	default:
		c.say("%s is closed", c.name(a.ref()))
	}
}

// dropReverse gives up the second half of a reverse. The close goes on.
func (c *core) dropReverse(a *contract, why string) {
	if a.exit != nil && a.exit.reverse != nil {
		a.exit.reverse = nil
		c.warn("%s will be closed but not reversed: %s", c.name(a.ref()), why)
	}
}

// cancelWorking takes in F7: it cancels the orders placed here, one by one.
func (c *core) cancelWorking() {
	if c.watching() {
		c.warn("nothing sent: %s", c.watchingText())
		return
	}
	count := 0
	for _, a := range c.contracts {
		if a.mode != c.mode {
			continue
		}
		c.discard(a, "all orders are being cancelled")
		for _, o := range a.flying() {
			switch {
			case o.limited() && (o.phase == phaseSending || o.phase == phaseUnknown):
				o.calledOff = true
				c.say("%s: the %s order has no id yet, it is cancelled as soon as it has one", c.name(a.ref()), o.side)
			case o.phase != phaseAccepted:
				c.warn("%s: the %s order has no id yet, so it cannot be cancelled", c.name(a.ref()), o.side)
			case o.reduces() && a.exit != nil:
				c.say("%s: its close is not cancelled", c.name(a.ref()))
			default:
				c.cancel(o)
			}
			count++
		}
		if a.atBroker != nil {
			c.askCancelBrokerStop(a)
			count++
		}
	}
	if count == 0 {
		c.say("no working orders placed here")
	}
}

// ---------------------------------------------------------------------------
// Protection
// ---------------------------------------------------------------------------

// reference returns the current price that decides about a stop on this side, or
// any other price when there is none.
func (c *core) reference(a *contract, long bool) decimal.Decimal {
	p := c.priceOf(a.ref())
	price, _ := p.forStop(market.Lookup(a.key.Exchange).StopPrice, long)
	if price.IsZero() {
		price = p.last.value
	}
	return price
}

// protect gives a position the stop it is still owed. Until the fill price is
// known it is worked out from the current price.
func (c *core) protect(a *contract) {
	if a.want == nil || !a.want.IsSet() {
		a.want = nil
		return
	}
	if a.stop != nil && a.stop.Long != a.want.long && !a.stopFits() {
		a.stop = nil // it was for an entry on the other side that came to nothing
	}
	if a.stop != nil {
		a.want = nil // the stop that is there covers the whole position
		return
	}
	long := a.want.long
	entry, provisional := a.entry, false
	if entry.IsZero() {
		entry, provisional = c.reference(a, long), true
	}
	if entry.IsZero() {
		return // the next price will do
	}
	stop := levels(long, a.want.Protection, entry)
	stop.Provisional = provisional
	a.stop, a.anchor, a.want = &stop, entry, nil
	c.save(a.mode)
}

// stopFits reports whether there is a position on the side the stop is for.
func (a *contract) stopFits() bool {
	size := a.point()
	return !size.IsZero() && size.IsPositive() == a.stop.Long
}

// judge checks the stop of a position against the current price. It runs on
// every price.
func (c *core) judge(a *contract) {
	if a.want != nil && a.exposed() {
		c.protect(a)
	}
	if a.stop == nil || a.exit != nil || c.frozen(a) || !a.hold.IsZero() || !a.exposed() {
		return
	}
	price, ok := c.stopPrice(a)
	if !ok {
		return
	}
	before := *a.stop
	next, reached := judge(before, a.anchor, price)
	a.passed = hitNothing
	if a.stop.Broker != nil {
		a.verify = a.verify && reached != hitNothing // the broker's stop is the one that acts
		return
	}
	if a.verify {
		if reached != hitNothing {
			// Nobody watched while the price got here, so the trader decides.
			a.passed = reached
			if !c.replaced(a) { // else it is not known yet whose level this is
				c.askPastStop(a)
			}
			return
		}
		a.verify = false
		c.say("%s: its stop works again", c.name(a.ref()))
	}
	a.stop = &next
	if !next.StopPrice.Equal(before.StopPrice) || !next.Best.Equal(before.Best) {
		c.saveSoon(a.mode)
	}
	if reached != hitNothing {
		c.fire(a, reached)
	}
}

// stopPrice returns the price that decides about the stop, when it is current.
func (c *core) stopPrice(a *contract) (price decimal.Decimal, ok bool) {
	p, rule := c.priceOf(a.ref()), market.Lookup(a.key.Exchange).StopPrice
	price, _ = p.forStop(rule, a.stop.Long)
	return price, price.IsPositive() && c.now.Sub(p.freshAt(rule, a.stop.Long)) <= staleAfter
}

// fire closes a position because its stop or target was reached.
func (c *core) fire(a *contract, reached hit) {
	purpose, name, level := store.PurposeStop, "stop", a.stop.StopPrice
	if reached == hitTarget {
		purpose, name, level = store.PurposeTarget, "target", a.stop.TargetPrice
	}
	price := c.reference(a, a.stop.Long)
	if a.held().IsZero() && slices.ContainsFunc(a.flying(), (*order).limited) {
		c.warn("%s: the price reached the %s while the limit order was open: cancelling it and closing what it filled", c.name(a.ref()), name)
	} else {
		c.warn("%s: %s %s reached at %s, closing", c.name(a.ref()), name, a.in.FormatPrice(level), a.in.FormatPrice(price))
	}
	c.startExit(a, purpose, c.now, price)
}

// setProtection takes in new distances for one position, or for new entries.
func (c *core) setProtection(cmd SetProtection) {
	if err := cmd.Protection.Validate(); err != nil {
		c.warn("not changed: %s", err)
		return
	}
	if cmd.Key.IsZero() {
		c.standard = cmd.Protection
		c.remember(func(s *store.Settings) { s.Protection = cmd.Protection })
		return
	}
	a := c.selectedContract(cmd.Key, "protect")
	if a == nil {
		return
	}
	if a.exit != nil {
		c.warn("%s is being closed, so its stop cannot be changed", c.name(a.ref()))
		return
	}
	if a.atBroker != nil {
		a.atBroker.replace = &cmd.Protection // ours starts once the broker's is gone
		c.releaseBroker(a)
		return
	}
	c.newStop(a, cmd.Protection)
}

// newStop gives an open position new levels, worked out from its entry price. A
// trail starts again from the current price, so that it cannot be reached at
// once by a price from long ago.
func (c *core) newStop(a *contract, p market.Protection) {
	if !p.IsSet() {
		a.stop, a.want, a.verify, a.unclaimed = nil, nil, false, false
		c.say("%s has no stop now", c.name(a.ref()))
		c.save(a.mode)
		return
	}
	long, price := a.long(), c.reference(a, a.long())
	entry, provisional := a.entry, false
	if entry.IsZero() {
		filling := len(a.legs) > 0 && a.legs[len(a.legs)-1].order != nil
		entry, provisional = price, filling || len(a.flying()) > 0 || a.limitOpen() != nil
	}
	if entry.IsZero() {
		c.warn("%s: there is no price yet to work out a stop from", c.name(a.ref()))
		return
	}
	next := levels(long, p, entry)
	if p.Stop.IsSet() && next.StopPrice.IsZero() && a.stop != nil && a.stop.StopPrice.IsPositive() {
		// It would take the place of one that works, and never close anything.
		c.warn("%s: not changed, a stop %s points away is more than the price, so it could never be reached", c.name(a.ref()), p.Stop)
		return
	}
	next.Provisional = provisional
	next.Best = better(long, entry, price)
	if price.IsPositive() {
		moved, reached := judge(next, entry, price)
		if reached != hitNothing {
			c.warn("%s: not changed, the price %s is already past that level", c.name(a.ref()), a.in.FormatPrice(price))
			return
		}
		next = moved
	}
	a.stop, a.anchor, a.want, a.verify = &next, entry, nil, false
	c.sayShared(a, a.held())
	c.save(a.mode)
	c.judge(a)
}

// sayShared tells the trader when a stop also covers what was opened elsewhere.
func (c *core) sayShared(a *contract, size decimal.Decimal) {
	if elsewhere := size.Sub(a.here); !elsewhere.IsZero() {
		a.shared = true
		c.warn("%s also holds %s from elsewhere: the stop covers and closes all of it", c.name(a.ref()), elsewhere)
	}
}
