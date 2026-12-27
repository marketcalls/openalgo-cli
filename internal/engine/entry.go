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
	limit      decimal.Decimal // of an entry that is a limit order, fixed at the press
	noLimit    string          // why there is none although it needs one
	at         time.Time
	// readFrom is set once it is this press's turn and it needs the position: only
	// a read made after it counts.
	readFrom time.Time
	// freeing means the stop at the broker is being cancelled first.
	freeing bool
	// clearing means the same of a limit entry, and what that has filled has to be known.
	clearing bool
	// kept means that the loss limit has turned scalping off since. It can still close.
	kept bool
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
	p := &press{
		kind: pressOrder, side: cmd.Side, quantity: quantity, shown: cmd.ShownPrice,
		protection: c.standard, at: c.pressedAt(cmd.PressedAt),
	}
	p.limit, p.noLimit = c.entryLimit(cmd.Contract, cmd.Side)
	c.queue(a, p)
}

// setEntryCap takes in the kind of the entries: limit orders with a cap, or market
// orders.
func (c *core) setEntryCap(limit market.Offset) {
	switch {
	case c.on || c.turning != nil:
		c.warn("scalping is on, press Esc first to change the entry orders")
		return
	case !limit.Value.IsZero():
		if err := limit.ValidateCap(); err != nil {
			c.warn("not changed: %s", err)
			return
		}
		c.say("entries are limit orders now, at most %s beyond the best price", limit)
	default:
		limit = market.Offset{}
		c.say("entries are market orders now")
	}
	c.entryCap, c.capUnread = limit, false
	c.remember(func(s *store.Settings) { s.EntryCap, s.CapUnread = limit, false })
}

// entryLimit works out the limit of an entry from the newest price on the other side of
// the book. It returns zero for a market order. When there is no price to go by it says
// why: neither the last price nor a market order takes its place.
//
// A coin has none. What a cancelled order filled can often be read only from the wallet,
// and a wallet that is late can make it too much or too little: then coins would have no
// stop, or coins that the trader had before would be sold.
func (c *core) entryLimit(ref market.Ref, side trade.Side) (limit decimal.Decimal, why string) {
	switch {
	case !c.entryCap.IsSet():
		return decimal.Zero, ""
	case c.noLimits(ref):
		return decimal.Zero, "limit entries are not possible in a coin yet. For market orders press Esc and then n"
	}
	best, name := c.bestFor(ref, side)
	switch {
	case best.held.IsPositive():
		return decimal.Zero, "the " + name + " has just jumped, so no limit can be worked out yet"
	case !best.value.IsPositive() || c.now.Sub(c.currentAt(ref, best)) > staleAfter ||
		!best.asked.IsZero() && c.now.Sub(best.asked) > staleAfter: // an answer is as old as the question
		return decimal.Zero, "there is no fresh " + name + ", so no limit can be worked out"
	}
	limit, err := c.instrument(ref).LimitFrom(best.value, c.entryCap, side == trade.Buy)
	if err != nil {
		return decimal.Zero, err.Error()
	}
	return limit, ""
}

// noLimits reports whether an entry in this contract cannot be a limit order.
func (c *core) noLimits(ref market.Ref) bool {
	return c.instrument(ref).Kind == market.KindSpot && !c.cfg.coinLimits
}

// bestFor returns the price that an entry on this side trades at, and its name.
func (c *core) bestFor(ref market.Ref, side trade.Side) (best *field, name string) {
	p := c.prices[ref]
	if p == nil {
		p = newPrices(c.now)
	}
	if side == trade.Buy {
		return &p.ask, "ask"
	}
	return &p.bid, "bid"
}

// currentAt returns when a side of the book was last known to be current. Where stops
// run on the book, one that only repeats itself proves nothing.
func (c *core) currentAt(ref market.Ref, side *field) time.Time {
	if c.onBook(ref) {
		return side.alive
	}
	return side.at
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
			if p.clearing {
				limit = cancelWithin
				why = "the limit order before it took too long to cancel"
			}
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

// keepPresses lets the presses that wait act although scalping is off.
func (a *contract) keepPresses() {
	for _, p := range a.waiting {
		p.kept = true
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
	case c.now.Sub(p.at) > pressWait && p.readFrom.IsZero() && !p.freeing && !p.clearing:
		if c.awaitsOrders() {
			return pressRefused, "the order book could not be read in time, press again"
		}
		if slices.ContainsFunc(flying, (*order).limited) {
			return pressRefused, "the limit order before it is still open"
		}
		if c.hangs(a) {
			return pressRefused, "the answer to the limit order before it has not come yet"
		}
		return pressRefused, "it waited too long, press again"
	case p.needsScalping() && !c.on && !p.kept:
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
		if a.adds(p.side) && !a.reduced {
			if !p.readFrom.IsZero() {
				return pressRefused, "the position changed, look and press again" // it was to close, not to open
			}
			if p.clearing {
				return pressRefused, "there is no position" // the limit order that was in the way filled nothing
			}
			if slices.ContainsFunc(flying, func(o *order) bool { return o.phase == phaseSending || o.limited() }) || c.hangs(a) {
				return pressWaits, ""
			}
			if c.awaitsOrders() {
				return pressWaits, ""
			}
			return c.enter(a, p, store.PurposeEntry)
		}
	}
	if a.limitOpen() != nil {
		p.clearing = true
		c.callOff(a)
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

// hangs reports whether a limit entry can still be placed although a row of the order
// book was taken for it: its request has not been answered.
func (c *core) hangs(a *contract) bool {
	return slices.ContainsFunc(c.history, func(o *order) bool {
		return o.open && o.guessed && o.limited() && o.mode == a.mode && o.key == a.key
	})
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
		if a.limitOpen() != nil {
			return pressRefused, err.Error() + ": the last order may have filled, wait until that is known"
		}
		return pressRefused, err.Error()
	}
	if why := c.unsafe(a); why != "" {
		return pressRefused, why
	}
	if why := c.limitWhy(); why != "" {
		return pressRefused, why
	}
	if !c.on {
		return pressRefused, "scalping is off" // a kept press, and the day of the limit has ended since
	}
	if p.noLimit != "" {
		return pressRefused, p.noLimit
	}
	c.selected = a.key
	c.placeEntry(a, &order{
		purpose: purpose, side: p.side, quantity: p.quantity, limit: p.limit,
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
	if c.closesOnly(a, p.at, p.shown) {
		return pressDone, ""
	}
	if err := a.in.CheckEntry(market.Entry{
		Quantity: side.Signed(held.Abs()), MaxLots: c.maxLots, Sandbox: a.mode == trade.ModeSandbox,
	}); err != nil {
		return pressRefused, err.Error()
	}
	if why := c.unsafe(a); why != "" {
		return pressRefused, why
	}
	limit, why := c.entryLimit(a.ref(), side)
	if why != "" {
		return pressRefused, why + ". Press x to close it"
	}
	c.startExit(a, store.PurposeReverse, p.at, p.shown)
	if a.exit != nil {
		a.exit.reverse = &press{
			kind: pressOrder, side: side, quantity: held.Abs(), limit: limit, shown: p.shown, protection: c.standard, at: p.at,
			clearing: p.clearing,
		}
	}
	return pressDone, ""
}

// closesOnly closes a position that was to be reversed, when the loss limit allows no entry.
// The trader wants to be out of it, and refusing that would cost most just then.
func (c *core) closesOnly(a *contract, pressedAt time.Time, shown decimal.Decimal) bool {
	why := c.limitWhy()
	if why == "" {
		return false
	}
	c.warn("%s will be closed but not reversed: %s", c.name(a.ref()), why)
	c.startExit(a, store.PurposeClose, pressedAt, shown)
	return true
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
		if (c.on || c.locked()) && a.cannot(pressReverse) == "" && c.closesOnly(a, c.pressedAt(cmd.PressedAt), cmd.ShownPrice) {
			return
		}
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
