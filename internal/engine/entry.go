package engine

import (
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

const (
	// pressWait is how long a press may wait for its turn. After that the price
	// is not the one the trader acted on.
	pressWait = 750 * time.Millisecond
	// readWait is how long an order that needs a fresh position waits for it.
	readWait = 3 * time.Second
)

// pressKind is what a press asks for.
type pressKind uint8

const (
	pressOrder pressKind = iota // buy or sell a number of lots
	pressHalf
	pressReverse
)

// press is a key press that wants to become one order.
type press struct {
	kind       pressKind
	side       trade.Side      // of a pressOrder
	quantity   decimal.Decimal // of a pressOrder
	shown      decimal.Decimal
	protection market.Protection
	at         time.Time
	// readFrom is set once it is this press's turn and it needs the position: only
	// a read made after it counts.
	readFrom time.Time
	// freeing means the stop at the broker is being cancelled first.
	freeing bool
}

func (p *press) String() string {
	switch p.kind {
	case pressHalf:
		return "half"
	case pressReverse:
		return "reverse"
	}
	return string(p.side)
}

// needsScalping reports whether the press may only act while scalping is on.
func (p *press) needsScalping() bool { return p.kind != pressHalf }

// verdict is what became of a press when its turn was considered.
type verdict uint8

const (
	pressWaits verdict = iota
	pressDone
	pressRefused
)

// pressedAt returns the time of a key press, or now when that is missing or in
// the future.
func (c *core) pressedAt(at time.Time) time.Time {
	if at.IsZero() || at.After(c.now) {
		return c.now
	}
	return at
}

// pressEntry takes in an arrow key.
func (c *core) pressEntry(cmd PressEntry) {
	refuse := func(why string) { c.warn("%s %s not sent: %s", cmd.Side, c.name(cmd.Contract), why) }
	switch {
	case !c.on:
		refuse("scalping is off")
		return
	case cmd.Side != trade.Buy && cmd.Side != trade.Sell:
		refuse("it is neither a buy nor a sell")
		return
	case cmd.Setup != c.setup.number:
		refuse("the screen had just changed, look and press again")
		return
	}
	if !c.setup.onScreen(cmd.Contract) {
		refuse("it is not on screen")
		return
	}
	in := c.instrument(cmd.Contract)
	if why := c.panelBlocked(in); why != "" {
		refuse(why)
		return
	}
	quantity, err := in.Quantity(c.setup.lots)
	if err != nil {
		refuse(err.Error())
		return
	}
	a := c.contract(c.mode, in, c.setup.product)
	a.in = in.WithReportedMultiplier(a.in.Multiplier)
	if a.readAt.IsZero() && !a.baseKnown && a.stop == nil && len(a.orders) == 0 {
		// The newest position book does not mention it, so there was nothing before.
		a.baseKnown = true
	}
	c.selected = a.key
	c.queue(a, &press{
		kind: pressOrder, side: cmd.Side, quantity: quantity, shown: cmd.ShownPrice,
		protection: c.standard, at: c.pressedAt(cmd.PressedAt),
	})
}

// queue puts a press in line for its contract.
func (c *core) queue(a *contract, p *press) {
	a.waiting = append(a.waiting, p)
	c.turns(a)
}

// turns lets the presses waiting on a contract act, in order.
func (c *core) turns(a *contract) {
	for len(a.waiting) > 0 {
		p := a.waiting[0]
		a.waiting = a.waiting[1:]
		result, why := c.consider(a, p)
		if result == pressWaits {
			since, limit := p.at, pressWait
			why = "it waited too long for the order before it, press again"
			if !p.readFrom.IsZero() {
				since, limit = p.readFrom, readWait
				why = "the position could not be read"
			}
			if p.freeing {
				since, limit = p.at, cancelWithin
				why = "the stop at the broker took too long to cancel"
			}
			if c.now.Sub(since) <= limit {
				a.waiting = slices.Insert(a.waiting, 0, p)
				return
			}
		}
		if result != pressDone {
			c.warn("%s %s not sent: %s", p, c.name(a.ref()), why)
		}
	}
}

// discard drops every press waiting on a contract.
func (c *core) discard(a *contract, why string) {
	if n := len(a.waiting); n > 0 {
		c.warn("%s: %d waiting %s dropped, %s", c.name(a.ref()), n, plural(n, "press", "presses"), why)
		a.waiting = nil
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// consider decides whether a press can act now.
func (c *core) consider(a *contract, p *press) (result verdict, why string) {
	flying := a.flying()
	switch {
	case c.now.Sub(p.at) > pressWait && p.readFrom.IsZero() && !p.freeing:
		if c.awaitsOrders() {
			return pressRefused, "the order book could not be read in time, press again"
		}
		return pressRefused, "it waited too long, press again"
	case p.needsScalping() && !c.on:
		return pressRefused, "scalping is off"
	case c.frozen(a) || !a.hold.IsZero() && !p.freeing:
		return pressRefused, "the server is being checked"
	case a.exit != nil:
		return pressRefused, "the position is being closed"
	case a.atBroker != nil && p.kind == pressOrder:
		return pressRefused, "the broker holds its stop, press s to take it over"
	case a.atBroker != nil && a.settled() && a.cannot(p.kind) != "":
		return pressRefused, a.cannot(p.kind) // and the broker's stop stays
	case a.atBroker != nil:
		// It could fire beside this order. Ours takes over when it is gone.
		p.freeing = true
		c.releaseBroker(a)
		return pressWaits, ""
	case !a.hold.IsZero():
		return pressWaits, ""
	case a.unexplained() != nil:
		return pressRefused, "it is not known what became of an earlier order"
	case !a.baseKnown && !a.spot():
		return pressRefused, "the position is not known yet"
	}

	if p.kind == pressOrder {
		// Orders in the same direction may follow each other. An order that is not
		// certain to add waits until nothing else is in flight.
		low, high := a.span()
		if p.side == trade.Sell {
			low = high.Neg()
		}
		if !low.IsNegative() && !a.reduced {
			if !p.readFrom.IsZero() {
				return pressRefused, "the position changed, look and press again" // it was to close, not to open
			}
			if slices.ContainsFunc(flying, func(o *order) bool { return o.phase == phaseSending }) {
				return pressWaits, ""
			}
			if c.awaitsOrders() {
				return pressWaits, ""
			}
			return c.enter(a, p, store.PurposeEntry)
		}
	}
	if len(flying) > 0 || !a.settled() {
		return pressWaits, ""
	}
	if a.held().IsZero() {
		return pressRefused, "there is no position"
	}
	if p.kind == pressReverse {
		return c.reverse(a, p)
	}
	return c.reduce(a, p)
}

// enter sends one entry.
func (c *core) enter(a *contract, p *press, purpose store.Purpose) (result verdict, why string) {
	low, high := a.span()
	if a.seen.Valid && !a.spot() && !a.outdated(a.seen.Decimal, c.now) {
		// The server may already show what somebody else has added.
		low, high = decimal.Min(low, a.seen.Decimal), decimal.Max(high, a.seen.Decimal)
	}
	sells, buys := c.guesses(a)
	position := high.Add(buys)
	if p.side == trade.Sell {
		position = low.Add(sells)
	}
	if a.spot() && p.side == trade.Sell {
		return pressRefused, "nothing was bought here that could be sold"
	}
	if err := a.in.CheckEntry(market.Entry{
		Quantity: p.side.Signed(p.quantity), Position: position,
		MaxLots: c.maxLots, Sandbox: a.mode == trade.ModeSandbox,
	}); err != nil {
		return pressRefused, err.Error()
	}
	if why := c.unsafe(a); why != "" {
		return pressRefused, why
	}
	c.selected = a.key
	c.placeMarket(a, &order{
		purpose: purpose, side: p.side, quantity: p.quantity,
		pressedAt: p.at, shown: p.shown, protection: p.protection,
	})
	return pressDone, ""
}

// unsafe returns why no entry may be made in a contract, whatever the size.
func (c *core) unsafe(a *contract) string {
	switch {
	case c.damaged[a.mode] != nil:
		return "the saved state cannot be read or written, so the order could not be saved"
	case c.stale(a.key.Ref()):
		return "there is no live price for it"
	case c.now.Sub(c.ordersReplyAt) > ordersStale:
		return "the order book could not be read for a while, and without it a lost order cannot be found"
	}
	return ""
}

// awaitsOrders reports whether the order book is too old for an entry and is being read,
// as it is when scalping is turned on after a quiet time.
func (c *core) awaitsOrders() bool {
	return c.readingOrders && c.now.Sub(c.ordersReplyAt) > ordersStale
}

// cannot returns why a position cannot be halved or reversed, or nothing.
func (a *contract) cannot(kind pressKind) string {
	switch {
	case kind == pressOrder:
	case kind == pressReverse && a.spot():
		return "a coin bought outright cannot be reversed"
	case a.here.IsZero() && (kind == pressReverse || !a.unclaimed):
		return "the position was opened elsewhere, press x to close it"
	case kind == pressHalf && !a.in.LotSize.IsPositive():
		return "the lot size is not known"
	case kind == pressHalf && a.in.Half(a.held()).IsZero():
		return "one lot cannot be halved"
	}
	return ""
}

// reduce sells part of a position, or buys part of a short one back: half of it,
// or for a press against the position at most what is held.
func (c *core) reduce(a *contract, p *press) (result verdict, why string) {
	if !a.spot() {
		if p.readFrom.IsZero() {
			p.readFrom = c.now
			c.wantRead()
			return pressWaits, ""
		}
		if a.same.first.IsZero() || a.same.last.Before(p.readFrom) {
			return pressWaits, ""
		}
		if !a.same.reported {
			return pressRefused, "the server does not report the position"
		}
		if !a.same.size.Equal(a.held()) {
			return pressWaits, "" // it has just changed
		}
		if c.now.Sub(a.same.last) > readOpen && c.mayStillClose(a, a.held()) {
			c.wantRead() // the answer was slow, and by now nothing may be left to reduce
			return pressWaits, ""
		}
	}
	held := a.held()
	side := trade.ClosingSide(held)
	quantity := a.in.Half(held)
	switch {
	case a.cannot(p.kind) != "":
		return pressRefused, a.cannot(p.kind)
	case p.kind == pressOrder && side != p.side:
		return pressRefused, "the position changed, look and press again"
	case p.kind == pressOrder && p.quantity.GreaterThanOrEqual(held.Abs()):
		// The whole position: use the one call that cannot open a new one.
		c.say("%s %s closes the position of %s. Only r changes direction", p.side, c.name(a.ref()), held.Abs())
		c.startExit(a, store.PurposeClose, p.at, p.shown)
		return pressDone, ""
	case p.kind == pressOrder:
		quantity = p.quantity
		c.say("%s %s of the %s held in %s", p.side, quantity, held.Abs(), c.name(a.ref()))
	}
	if a.spot() {
		var ok bool
		if quantity, ok = c.sellable(a, quantity); !ok {
			return pressRefused, "the wallet does not show the coins"
		}
	}
	c.selected = a.key
	c.placeMarket(a, &order{purpose: store.PurposeHalf, side: side, quantity: quantity, pressedAt: p.at, shown: p.shown})
	return pressDone, ""
}

// reverse starts with the full close. The entry follows when that has completed
// and the position reads flat.
func (c *core) reverse(a *contract, p *press) (result verdict, why string) {
	held := a.held()
	side := trade.ClosingSide(held)
	if why := a.cannot(p.kind); why != "" {
		return pressRefused, why
	}
	if err := a.in.CheckEntry(market.Entry{
		Quantity: side.Signed(held.Abs()), MaxLots: c.maxLots, Sandbox: a.mode == trade.ModeSandbox,
	}); err != nil {
		return pressRefused, err.Error()
	}
	if why := c.unsafe(a); why != "" {
		return pressRefused, why
	}
	c.startExit(a, store.PurposeReverse, p.at, p.shown)
	if a.exit != nil {
		a.exit.reverse = &press{
			kind: pressOrder, side: side, quantity: held.Abs(), shown: p.shown, protection: c.standard, at: p.at,
		}
	}
	return pressDone, ""
}

// unexplained returns an order nobody knows the outcome of, or nil.
func (a *contract) unexplained() *order {
	for _, o := range a.flying() {
		if o.phase == phaseUnknown || o.phase == phaseQueued || o.restored {
			return o
		}
	}
	return nil
}

// halvePosition takes in the h key.
func (c *core) halvePosition(cmd HalvePosition) {
	if a := c.selectedContract(cmd.Key, "halve"); a != nil {
		c.queue(a, &press{kind: pressHalf, at: c.pressedAt(cmd.PressedAt)})
	}
}

// reversePosition takes in the r key.
func (c *core) reversePosition(cmd ReversePosition) {
	if a := c.selectedContract(cmd.Key, "reverse"); a != nil {
		c.queue(a, &press{kind: pressReverse, shown: cmd.ShownPrice, at: c.pressedAt(cmd.PressedAt)})
	}
}

// selectedContract finds the position a command is about, and says why nothing
// can be done with it when it returns nil.
func (c *core) selectedContract(key market.Key, verb string) *contract {
	a := c.find(c.mode, key)
	switch {
	case c.watching():
		c.warn("nothing sent: %s", c.watchingText())
	case key.IsZero():
		c.warn("there is no position to %s", verb)
	case c.mode == trade.ModeUnknown:
		c.warn("%s: nothing sent, the server has not said yet whether it is live or in sandbox mode", c.name(key.Ref()))
	case a == nil && c.frozenPosition(key):
		c.warn("%s belongs to the other mode, so nothing can be sent for it now", c.name(key.Ref()))
	case a == nil || !a.exposed() && a.exit == nil:
		c.warn("%s: there is no position to %s", c.name(key.Ref()), verb)
	default:
		return a
	}
	return nil
}

func (c *core) frozenPosition(key market.Key) bool {
	return slices.ContainsFunc(c.contracts, func(a *contract) bool { return a.key == key && a.mode != c.mode })
}
