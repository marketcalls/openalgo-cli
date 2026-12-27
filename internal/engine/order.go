package engine

import (
	"context"
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

const (
	// The status of an order is asked for soon after it is accepted, since many
	// brokers never push updates, and then less and less often.
	firstPoll    = 300 * time.Millisecond
	slowestPoll  = 2 * time.Second
	exitPoll     = time.Second // the slowest for an order that reduces a position
	statusLimit  = 5 * time.Second
	unseenFor    = 10 * time.Second // an accepted order no status call can find is then searched for
	cancelAgain  = 2 * time.Second
	cancelWithin = 5 * time.Second // a cancel that is not confirmed by then raises an alarm

	// restsFor is how long a limit entry may wait for its price. The server knows no
	// order that ends by itself. seenFirst is how long it is left alone after it was
	// accepted, so that one status call can show that it has filled.
	restsFor  = 2 * time.Second
	seenFirst = 500 * time.Millisecond
	// cancelFirst is how long a close waits for the answer to the cancel of a limit entry.
	// What is left of that entry can be the best price there is, and the close would trade
	// with it.
	cancelFirst = 500 * time.Millisecond

	// hangsFor is how long a request stays open before its order is looked for.
	hangsFor = 3 * time.Second
	// lookFor is how long the program looks for an entry with an unknown outcome.
	lookFor = 2 * time.Minute
	// ghostFor is how long an order that was given up is still recognized when it
	// appears after all.
	ghostFor = 5 * time.Minute
	// strayFor is how long after its request an order can explain a change of the
	// position in the other mode.
	strayFor = 30 * time.Second
	// earlyFor is how long an order update waits for the reply it belongs to: as
	// long as an order request can stay open.
	earlyFor = 40 * time.Second
	maxEarly = 500
	// namelessLooks is how many reads of the order book are used to learn the id of
	// an order that filled without one, or what became of one of the last session.
	namelessLooks = 3
	// blankFor is how long after an order was seen a blank order book is taken for one
	// that could not be read. Later it can be the empty book of a new trading day.
	blankFor = time.Hour
)

// phase is how far an order is, as far as this program knows.
type phase uint8

const (
	phaseSending  phase = iota // the request is open
	phaseUnknown               // there is no telling whether it was placed
	phaseQueued                // held in OpenAlgo until someone approves it
	phaseAccepted              // it has an order id
	phaseEnded
)

// order is one order of this program.
type order struct {
	id       string // our own name for it
	key      market.Key
	purpose  store.Purpose
	side     trade.Side
	quantity decimal.Decimal // zero for a full close, where the server decides
	limit    decimal.Decimal // the worst price of an entry that is a limit order, or zero
	product  market.Product
	mode     trade.Mode
	strayed  bool // it landed in the other mode

	phase    phase
	final    OrderState // how it ended
	open     bool       // the request has not returned
	gap      bool       // the computer slept while it was open
	guessed  bool       // it was found by its looks while it was open, so the row can be another program's
	restored bool       // it comes from an earlier run
	asked    bool       // the trader was asked whether to go on looking for it

	orderID string
	status  trade.OrderStatus
	filled  decimal.NullDecimal
	least   decimal.Decimal // how much had filled for certain when it ended without saying how much
	sold    decimal.Decimal // how much of filled was there when the coins were last sold
	average decimal.Decimal // from an order update, or added up from the trades
	// averageOf is how much the update said had filled, or zero.
	averageOf decimal.Decimal
	rough     decimal.Decimal // from a status call, where it can be one trade of several
	reason    string

	held       decimal.Decimal     // the position before it
	shows      []decimal.Decimal   // the sizes the position book showed until it ended
	wallet     decimal.NullDecimal // what the wallet held before it, for a coin
	walletAt   time.Time           // when that was asked for
	shown      decimal.Decimal     // the price on screen at the press
	quote      decimal.Decimal     // the price when it was known to have filled
	protection market.Protection

	pressedAt, sentAt, repliedAt, acceptedAt, endedAt time.Time

	polling   bool
	pollAt    time.Time
	pollGap   time.Duration
	found     bool // a status call or an update has named it
	inBook    bool // the position book has shown what it filled
	canceling bool
	cancelled time.Time // when it was first asked to be cancelled, or zero
	cancelAt  time.Time // when it may be asked again
	answered  bool      // one of these requests has had an answer, whatever it said

	cancelBy  time.Time // when what has not filled of a limit entry is cancelled
	calledOff bool      // a limit entry nobody wants any more: it is cancelled as soon as it has an id

	seenIDs   []string  // similar orders that existed before it, in both modes
	blind     bool      // the orders of its own mode had not been read by then, so an old one could be taken for it
	unsure    bool      // the order book has a row that can be this order or another one
	alikeOpen bool      // and such a row is still open
	denied    bool      // the trader was told of such a row and ended the wait
	everSeen  bool      // the orders of the other mode had been read by then
	looks     int       // good reads of the order book that did not show it
	lookedAt  time.Time // when the newest of them was sent

	unsaid     bool // only the books show how much of a limit entry filled, and they can be late
	untraded   bool // it ended without saying what it filled, and the trade book does not know it
	priceTries int
	priceAt    time.Time
}

// full reports whether this is a full close, whose size the server works out.
func (o *order) full() bool { return o.quantity.IsZero() }

// reduces reports whether the order makes a position smaller.
func (o *order) reduces() bool {
	return o.purpose != store.PurposeEntry && o.purpose != store.PurposeReentry
}

// limited reports whether the order is an entry that rests at its limit until it is
// cancelled.
func (o *order) limited() bool { return o.limit.IsPositive() && !o.reduces() }

// overdue reports whether what is left of a limit entry has to be cancelled.
func (o *order) overdue(now time.Time) bool {
	return o.limited() && (o.calledOff || !now.Before(o.cancelBy))
}

// strayStop reports whether the order is a stop that landed in the other mode.
func (o *order) strayStop() bool { return o.strayed && o.purpose == store.PurposeBrokerStop }

// inherited reports whether the order comes from an earlier run and nobody has
// looked for it properly yet.
func (o *order) inherited() bool { return o.restored && !o.found && o.looks < namelessLooks }

// entered reports whether the order is an entry that has filled, at least partly.
func (o *order) entered() bool { return !o.reduces() && !o.signedFill().IsZero() }

// mayHaveTraded reports whether an order that did not say what it filled may
// still turn up in the trade book.
func (o *order) mayHaveTraded() bool { return o.orderID != "" && !o.untraded }

func (o *order) signedFill() decimal.Decimal {
	if !o.filled.Valid {
		return o.side.Signed(o.least)
	}
	return o.side.Signed(o.filled.Decimal)
}

// rest is the signed quantity that may still fill. It is zero for a full close.
func (o *order) rest() decimal.Decimal {
	if o.full() {
		return decimal.Zero
	}
	return o.side.Signed(o.quantity).Sub(o.signedFill())
}

// size is how much the order can fill at most, as far as it is known.
func (o *order) size() decimal.Decimal {
	if o.full() {
		return o.held.Abs()
	}
	return o.quantity
}

// orderKey names an order at the server. The two modes have separate orders.
type orderKey struct {
	mode trade.Mode
	id   string
}

// place saves an order and sends it. An entry that cannot be saved is not sent;
// an order that reduces a position goes out in any case.
func (c *core) place(a *contract, o *order, call func(ctx context.Context) trade.OrderResult) {
	c.orderCount++
	o.id = c.runID + "-" + decimal.NewFromInt(int64(c.orderCount)).String()
	o.key, o.mode, o.product = a.key, a.mode, a.product
	o.phase, o.open, o.sentAt = phaseSending, true, c.now
	o.held = a.held()
	o.shows = append(o.shows, o.held, a.seen.Decimal)
	if a.spot() {
		o.wallet, o.walletAt = c.wallet(a), c.book.SentAt
		switch {
		case a.missing.IsZero() || o.held.IsZero():
		case a.seen.Valid: // it is not empty, only not listed just now
			o.wallet, o.walletAt = a.seen, a.seenBy
		default: // it was never listed, so go by what was bought here
			o.wallet, o.walletAt = decimal.NewNullDecimal(o.held), c.now.Add(twoReads)
		}
	}
	other := otherMode(a.mode)
	o.seenIDs = append(c.similarOrders(a.mode, a.ref()), c.similarOrders(other, a.ref())...)
	o.blind, o.everSeen = !c.ordersKnown[a.mode] || c.now.Sub(c.orderBookAt) > ordersStale, c.ordersKnown[other]
	a.orders = append(a.orders, o)
	a.touched, a.trusted, a.same = c.now, time.Time{}, sighting{}
	c.history = append(c.history, o)

	work := job{
		name: string(o.purpose), order: true, after: c.save(a.mode),
		run: func(ctx context.Context) func() {
			result := call(ctx)
			return func() { c.replied(a, o, result) }
		},
		failed: func() {
			c.replied(a, o, trade.OrderResult{Message: "part of the program failed while the order was sent", EndedAt: c.now})
		},
	}
	if !o.reduces() {
		work.decided = c.now.Round(0)
		work.unsaved = func(err error) {
			o.gap = false // it never left, also when the computer slept meanwhile
			c.replied(a, o, trade.OrderResult{
				Outcome: trade.OutcomeNotSent, Message: "the order could not be saved first: " + err.Error(), EndedAt: c.now,
			})
		}
	}
	c.do(work)
}

// placeMarket sends a plain market order.
func (c *core) placeMarket(a *contract, o *order) {
	order := trade.MarketOrder{Ref: a.ref(), Product: a.product, Side: o.side, Quantity: o.quantity, Mode: a.mode}
	c.place(a, o, func(ctx context.Context) trade.OrderResult { return c.gw.PlaceMarket(ctx, order) })
}

// placeEntry sends an entry: a limit order when it has a limit, else a market order.
func (c *core) placeEntry(a *contract, o *order) {
	if !o.limited() {
		c.placeMarket(a, o)
		return
	}
	order := trade.LimitOrder{Ref: a.ref(), Product: a.product, Side: o.side, Quantity: o.quantity, Limit: o.limit, Mode: a.mode}
	c.place(a, o, func(ctx context.Context) trade.OrderResult { return c.gw.PlaceLimit(ctx, order) })
}

// callOff makes sure that no limit entry of a contract stays open: each is cancelled now,
// or as soon as it has an id.
func (c *core) callOff(a *contract) {
	for _, o := range a.flying() {
		if !o.limited() {
			continue
		}
		o.calledOff = true
		if !c.frozen(a) {
			c.cancel(o)
		}
	}
}

// limitOpen returns a limit entry of which it is not known yet how much has filled in
// all, or nil.
func (a *contract) limitOpen() *order {
	index := slices.IndexFunc(a.orders, (*order).limited)
	if index < 0 {
		return nil
	}
	return a.orders[index]
}

// replied takes in the answer to an order request.
func (c *core) replied(a *contract, o *order, result trade.OrderResult) {
	o.open = false
	if o.repliedAt = result.EndedAt; o.repliedAt.IsZero() {
		o.repliedAt = c.now
	}
	if result.Message != "" {
		o.reason = result.Message
	}
	outcome := result.Outcome
	if o.gap && (outcome == trade.OutcomeNotSent || outcome == trade.OutcomeNothingToClose) {
		outcome = trade.OutcomeUnknown // it may have left before the computer slept
	}
	if o.mode != a.mode {
		// The position showed it in the other mode before the answer came.
		if a = c.find(o.mode, o.key); a == nil {
			return
		}
		if outcome == trade.OutcomeAccepted || outcome == trade.OutcomeWrongMode {
			outcome = trade.OutcomeAccepted
			if result.Mode != trade.ModeUnknown && result.Mode != o.mode {
				outcome = trade.OutcomeWrongMode
			}
		}
	} else {
		// Another order may have been taken for this one, and its position forgotten.
		a = c.contract(o.mode, a.in, a.product)
	}
	if o.orderID != "" {
		// The order book was faster. When the id is another one, the row there was
		// that of an equal order that had been given up, and the two change places.
		found := o
		if o = c.twin(found, result.OrderID); o == nil {
			o = c.other(a, found, result.OrderID)
		}
		if o == nil {
			return
		}
	}
	if o.phase == phaseEnded { // it had been given up
		if outcome != trade.OutcomeAccepted && outcome != trade.OutcomeWrongMode && outcome != trade.OutcomeQueued {
			return
		}
		c.revive(a, o)
	}

	switch outcome {
	case trade.OutcomeAccepted:
		c.accepted(a, o, result.OrderID)
	case trade.OutcomeWrongMode:
		c.strayed(a, o, result)
	case trade.OutcomeQueued:
		o.phase = phaseQueued
		c.turnOff(OffQueued, "OpenAlgo holds orders for approval, so keyboard scalping cannot work")
		if o.reduces() {
			c.dropReverse(a, "the close waits for approval")
		}
	case trade.OutcomeNotSent:
		c.finish(a, o, OrderNotSent, zeroFill)
	case trade.OutcomeNothingToClose:
		c.finish(a, o, OrderNothing, zeroFill)
	default:
		o.phase, o.looks = phaseUnknown, 0
		c.warn("%s: no telling whether the %s order was placed. Looking for it", c.name(a.ref()), o.side)
		if a.exit != nil && o.reduces() {
			c.dropReverse(a, "the outcome of the close is not known")
		}
	}
	c.save(o.mode)
}

var zeroFill = decimal.NewNullDecimal(decimal.Zero)

// twin returns an order that was given up and that looks like this one, when a
// late reply shows that the id found for this one was not its own. The two change places:
// what was sent with a limit is followed as a limit entry, so that it is cancelled.
func (c *core) twin(o *order, id string) *order {
	if id == "" || id == o.orderID {
		return nil
	}
	var twin *order
	for _, ghost := range c.ghosts {
		if ghost.mode != o.mode || ghost.key != o.key || ghost.side != o.side || !ghost.quantity.Equal(o.quantity) {
			continue
		}
		if twin == nil || ghost.limit.Equal(o.limit) && !twin.limit.Equal(o.limit) {
			twin = ghost
		}
	}
	switch {
	case twin == nil:
	case o.limited():
		twin.limit = o.limit
	default:
		o.limit, twin.limit = twin.limit, o.limit
	}
	return twin
}

// other returns a new order to follow under the id of a late reply, when the row that
// was taken for this one belongs to another program. What that one did stays counted
// here until the position book has the last word: that sends less than to forget it.
func (c *core) other(a *contract, found *order, id string) *order {
	if !found.guessed || found.full() || id == "" || id == found.orderID || c.byID[orderKey{found.mode, id}] != nil {
		return nil
	}
	c.warn("%s: the order %s was not this terminal's %s order. That one has id %s", c.name(found.key.Ref()), found.orderID, found.side, id)
	c.orderCount++
	o := &order{
		id: c.runID + "-" + decimal.NewFromInt(int64(c.orderCount)).String(), key: found.key, mode: found.mode, product: found.product,
		purpose: found.purpose, side: found.side, quantity: found.quantity, limit: found.limit, calledOff: found.calledOff,
		protection: found.protection, shown: found.shown,
		phase: phaseSending, pressedAt: found.pressedAt, sentAt: found.sentAt, repliedAt: found.repliedAt,
		held: a.held(), wallet: found.wallet, walletAt: found.walletAt,
		seenIDs: append(slices.Clone(found.seenIDs), found.orderID), blind: found.blind, everSeen: found.everSeen,
	}
	c.history = append(c.history, o)
	c.opens(a, o)
	a.orders = append(a.orders, o)
	a.touched, a.same = c.now, sighting{}
	return o
}

// guesses adds up the entries whose request is still open although a row of the order
// book was taken for them. Each can still be placed.
func (c *core) guesses(a *contract) (sells, buys decimal.Decimal) {
	for _, o := range c.history {
		if !o.open || !o.guessed || o.reduces() || o.mode != a.mode || o.key != a.key {
			continue
		}
		if o.side == trade.Buy {
			buys = buys.Add(o.quantity)
		} else {
			sells = sells.Sub(o.quantity)
		}
	}
	return sells, buys
}

// accepted gives an order its id and starts to follow it.
func (c *core) accepted(a *contract, o *order, id string) {
	name := orderKey{o.mode, id}
	if other := c.byID[name]; id == "" || other != nil && other != o {
		// Some brokers answer with an id that means nothing.
		o.phase = phaseUnknown
		return
	}
	c.byID[name] = o
	c.noteOrder(o.mode, trade.Order{ID: id, Ref: o.key.Ref()})
	c.orderSeenAt[o.mode] = c.now
	o.phase, o.orderID, o.acceptedAt = phaseAccepted, id, c.now
	o.pollGap, o.pollAt = firstPoll, c.now.Add(firstPoll)
	if o.limited() {
		o.cancelBy = later(o.sentAt.Add(restsFor), c.now.Add(seenFirst))
		o.calledOff = o.calledOff || !c.on || a.exit != nil
		if c.ending {
			c.cancel(o) // nobody will be there to do it later
		}
	}
	if !o.reduces() {
		a.want = &wanted{o.protection, o.side == trade.Buy}
		c.protect(a)
	}
	c.save(o.mode)
	// Updates can arrive before the reply.
	early := c.early
	c.early = nil
	for _, update := range early {
		c.update(update)
	}
}

// update takes in a pushed order update.
func (c *core) update(u stream.OrderUpdate) {
	if o := c.byID[orderKey{u.Mode, u.ID}]; o != nil {
		if a := c.find(o.mode, o.key); a != nil {
			c.learn(a, o, u.Order, true)
		} else {
			o.priced(u.Order, true) // its contract is forgotten, but its price still counts
		}
		return
	}
	c.noteOrder(u.Mode, u.Order)
	c.early = slices.DeleteFunc(c.early, func(e stream.OrderUpdate) bool { return c.now.Sub(e.ReceivedAt) > earlyFor })
	if len(c.early) < maxEarly {
		c.early = append(c.early, u)
	}
}

// learn takes in what the server says about an order. An ended order never goes
// back to working; only what it filled and at what price can still improve.
func (c *core) learn(a *contract, o *order, row trade.Order, pushed bool) {
	o.found = true
	if o.full() && o.phase != phaseEnded && row.Side != "" {
		o.side = row.Side // the server decides it, from the position it sees
	}
	if row.Reason != "" {
		o.reason = row.Reason
	}
	o.priced(row, pushed)
	filled := a.reportedFill(o, row, pushed)
	if o.phase == phaseEnded {
		if row.Status.Ended() && !o.filled.Valid && filled.Valid && slices.Contains(a.orders, o) {
			o.filled = decimal.NewNullDecimal(decimal.Max(filled.Decimal, o.least))
			c.count(a, o)
		}
		c.reprice(a, o)
		return
	}

	if o.phase == phaseUnknown {
		o.phase = phaseAccepted
	}
	o.status = row.Status
	switch row.Status {
	case trade.OrderComplete:
		c.finish(a, o, OrderFilled, filled)
	case trade.OrderRejected:
		c.finish(a, o, OrderRejected, filled)
	case trade.OrderCancelled:
		c.finish(a, o, OrderCancelled, filled)
	default:
		if filled.Valid && filled.Decimal.IsPositive() && (!o.filled.Valid || filled.Decimal.GreaterThan(o.filled.Decimal)) {
			o.filled = filled
			a.touched, a.same = c.now, sighting{}
			if !o.reduces() {
				c.exists(a)
			}
		}
	}
}

// priced notes the average that the server names. One in an order update is exact, but only
// for what had filled by then: the updates after it can be lost. While the order works, one
// that does not say how much that was is not taken for the whole.
func (o *order) priced(row trade.Order, pushed bool) {
	switch {
	case !row.AveragePrice.IsPositive():
	case pushed && row.Status.Ended():
		o.average, o.averageOf = row.AveragePrice, decimal.Zero
	case pushed && row.Filled.Decimal.IsPositive() && !o.beyond(row.Filled.Decimal):
		o.average, o.averageOf = row.AveragePrice, row.Filled.Decimal
	default:
		o.rough = row.AveragePrice
	}
}

// beyond reports whether more has filled than this, where zero means that nobody said.
func (o *order) beyond(filled decimal.Decimal) bool {
	return filled.IsPositive() && o.filled.Decimal.GreaterThan(filled)
}

// reportedFill reads the filled quantity. It is not Valid when the server did
// not say, which must never be read as zero: brokers report a cancelled order
// that filled in part as cancelled, and an update without the figure as 0. At some
// brokers the status of a cancelled order says 0 as well, whatever it filled. So a
// 0 counts as not said for a live limit entry, which is cancelled all the time, and
// for a coin that was bought, since no position would ever show it. The sandbox
// knows it.
func (a *contract) reportedFill(o *order, row trade.Order, pushed bool) decimal.NullDecimal {
	filled, quantity := row.Filled, o.quantity
	unsaid := pushed || row.Status == trade.OrderComplete ||
		(o.limited() || a.spot() && !o.reduces()) && o.mode != trade.ModeSandbox && row.Status == trade.OrderCancelled
	if filled.Valid && filled.Decimal.IsZero() && unsaid {
		filled = decimal.NullDecimal{}
	}
	if !filled.Valid && row.Status == trade.OrderComplete {
		if !quantity.IsPositive() {
			quantity = row.Quantity
		}
		filled = decimal.NullDecimal{Decimal: quantity, Valid: quantity.IsPositive()}
	}
	if filled.Valid && quantity.IsPositive() {
		filled.Decimal = decimal.Min(filled.Decimal, quantity)
	}
	return filled
}

// finish ends an order. The position book must now catch up with it.
func (c *core) finish(a *contract, o *order, final OrderState, filled decimal.NullDecimal) {
	if o.phase == phaseEnded {
		return
	}
	reached := o.phase == phaseAccepted || final == OrderFilled || final == OrderUnknown
	o.phase, o.final, o.endedAt, o.looks = phaseEnded, final, c.now, 0
	switch {
	case !filled.Valid:
		// A part may be known to have filled, but not whether that was all.
		o.least, o.filled = o.filled.Decimal, decimal.NullDecimal{}
	case !o.filled.Valid || filled.Decimal.GreaterThan(o.filled.Decimal):
		o.filled = filled
	}
	if !o.filled.Valid && (a.spot() || o.orderID != "") {
		o.priceAt = c.now // the trades will tell
		c.pricing = append(c.pricing, o)
	}

	c.firedAlone(a, o)
	a.touched, a.trusted, a.same = c.now, time.Time{}, sighting{}
	nothing := o.filled.Valid && o.filled.Decimal.IsZero()
	switch {
	case !reached:
	case !a.spot():
		a.settling = c.now // a coin has no row that could catch up
	case o.restored:
		// Nobody knows since when the wallet has shown it. From then on it does.
		a.hold = later(a.hold, c.now.Add(twoReads))
	}
	if reached {
		if (o.reduces() || a.against(o) || a.opposed(o)) && !nothing {
			a.reduced = true
			a.closeAfter = later(a.closeAfter, c.now.Add(twoReads))
		}
	}
	if final == OrderFilled && (o.full() || o.purpose == store.PurposeBrokerStop) {
		a.closed = true
	}
	if o.filled.Valid {
		c.count(a, o)
	}
	if !reached && a.baseKnown && !a.exposed() {
		c.forget(a) // a stop set meanwhile was for a position that never came about
	}
	if o.reduces() {
		c.exitEnded(a, o)
	} else if o.limited() && final == OrderCancelled {
		if !o.filled.Valid {
			c.warn("%s %s was cancelled. It is not known yet how much of it filled%s", o.side, c.name(a.ref()), stopStays(a))
		}
	} else if final == OrderRejected || final == OrderCancelled || final == OrderNotSent {
		c.warn("%s %s %s %s%s", o.side, o.quantity, c.name(a.ref()), final, because(o.reason))
	}
	c.wantRead()
	c.save(o.mode)
}

func stopStays(a *contract) string {
	if a.stop == nil {
		return ""
	}
	return ", its stop stays"
}

// sayFilled tells the trader once what a cancelled limit entry has filled.
func (c *core) sayFilled(a *contract, o *order) {
	if !o.limited() || o.final != OrderCancelled {
		return
	}
	switch filled := o.filled.Decimal; {
	case filled.GreaterThanOrEqual(o.quantity):
		o.final = OrderFilled
	case filled.IsPositive():
		c.warn("%s %s: %s of %s filled, the rest was cancelled", o.side, c.name(a.ref()), filled, o.quantity)
	default:
		seen := ""
		if o.unsaid {
			seen = " as far as the books show"
		}
		c.warn("%s %s: nothing filled %s %s%s, the order was cancelled", o.side, c.name(a.ref()), reach(o), a.in.FormatPrice(o.limit), seen)
		if o.purpose == store.PurposeReentry {
			c.warn("%s is closed, but not reversed: nothing filled %s %s%s", c.name(a.ref()), reach(o), a.in.FormatPrice(o.limit), seen)
		}
	}
}

func because(reason string) string {
	if reason == "" {
		return ""
	}
	return ": " + reason
}

// count moves an ended order whose filled quantity is known into the account of
// the position.
func (c *core) count(a *contract, o *order) {
	c.firedAlone(a, o)
	a.orders = slices.DeleteFunc(a.orders, func(other *order) bool { return other == o })
	a.booked = append(a.booked, o)
	o.inBook = false // the book may have shown a part of it only
	if o.beyond(o.averageOf) {
		o.rough, o.average, o.averageOf = o.average, decimal.Zero, decimal.Zero
	}
	c.sayFilled(a, o)
	fill := o.signedFill()
	a.fills = a.fills.Add(fill)
	a.touched, a.same = c.now, sighting{}
	if o.reduces() {
		if a.spot() && !fill.IsZero() {
			a.unseen = append(a.unseen, fill.Abs())
		}
		c.explainBy(a, o)
		before := a.here
		a.here = within(before.Add(fill), a.point())
		o.quote = c.reference(a, fill.IsNegative())
		c.bookFill(a, o, a.here.Sub(before)) // the rest was opened elsewhere
		if a.stop == nil && o.side.Signed(a.here).IsPositive() {
			a.unclaimed = true // it closed nothing and has opened this, which no stop belongs to
		}
	} else {
		a.here = a.here.Add(fill)
	}
	if !fill.IsZero() && !o.reduces() {
		if a.exit != nil && o.filled.Decimal.GreaterThan(o.sold) {
			a.exit.sold, a.exit.bought = false, c.now // there is something new to sell
		}
		o.quote = c.reference(a, fill.IsNegative()) // a buy fills at the ask
		c.bookFill(a, o, fill)
		a.legs = append(a.legs, leg{order: o, quantity: o.filled.Decimal})
		c.exists(a)
		c.reprice(a, o)
	}
	if a.spot() && a.fillsKnown() && len(a.orders) == 0 {
		a.baseKnown = true
		c.settle(a, a.point(), c.now)
	}
}

// explainBy uses what a close has filled to explain entries nobody could find: it
// cannot have closed more than there was, so the rest must have come from them, unless
// another entry may have filled unseen.
func (c *core) explainBy(a *contract, closed *order) {
	missing := closed.side.Signed(a.point())
	for _, o := range a.orders {
		if !o.reduces() && o.phase != phaseUnknown && (o.phase != phaseEnded || !o.filled.Valid) {
			missing = missing.Sub(o.rest().Abs())
		}
	}
	for _, o := range a.flying() {
		if o.reduces() || o.phase != phaseUnknown || !missing.IsPositive() {
			continue
		}
		filled := decimal.Min(missing, o.rest().Abs())
		missing = missing.Sub(filled)
		o.filled = decimal.NewNullDecimal(o.filled.Decimal.Add(filled))
		if o.rest().IsZero() {
			c.finish(a, o, OrderFilled, o.filled)
		}
	}
}

// exists is called at the first sign that an entry has filled. From then on the
// best price since entry counts for the trail.
func (c *core) exists(a *contract) {
	c.protect(a)
	if a.stop != nil && a.stop.Provisional && !a.filled {
		a.stop.Best = c.reference(a, a.stop.Long)
	}
	if !a.filled {
		a.filled, a.opened = true, c.now
	}
}

// ---------------------------------------------------------------------------
// Fill price
// ---------------------------------------------------------------------------

const priceTries = 5

// reprice gives the leg of an entry its price: the average from an order update,
// else from the trades of the order.
func (c *core) reprice(a *contract, o *order) {
	index := slices.IndexFunc(a.legs, func(l leg) bool { return l.order == o })
	if index < 0 {
		return
	}
	switch l := &a.legs[index]; {
	case o.average.IsPositive():
		l.price, l.approx = o.average, false
	case a.coarse():
		// Prices read by REST are rounded to two decimals. Take the quote until an
		// update brings a better one.
		l.price, l.approx = o.quote, true
	case !slices.Contains(c.pricing, o):
		o.priceAt = c.now
		c.pricing = append(c.pricing, o)
	}
	c.repriced(a)
}

// readTrades asks for the trades of orders that have filled at a price nobody
// has reported yet.
func (c *core) readTrades() {
	c.pricing = slices.DeleteFunc(c.pricing, func(o *order) bool { return o.average.IsPositive() && o.filled.Valid })
	due := slices.ContainsFunc(c.pricing, func(o *order) bool { return o.mode == c.mode && !o.priceAt.After(c.now) })
	if c.readingTrades || !due || c.suspect {
		return
	}
	c.readingTrades = true
	c.read("trade book", 8*time.Second, func(ctx context.Context) func() {
		book := c.gw.TradeBook(ctx)
		return func() { c.gotTrades(book) }
	}, func() { c.gotTrades(trade.TradeBook{}) })
}

func (c *core) gotTrades(book trade.TradeBook) {
	c.readingTrades = false
	good := book.Err == nil && !book.At.IsZero() && book.Mode == c.mode
	// Orders with trades come first. What the wallet says about another one is only what
	// these leave of it.
	untraded := func(o *order) bool { _, _, ok := book.Fill(o.mode, o.orderID); return !ok }
	traded, others := slices.DeleteFunc(slices.Clone(c.pricing), untraded), slices.Clone(c.pricing)
	others = slices.DeleteFunc(others, func(o *order) bool { return !untraded(o) })
	for _, o := range slices.Concat(traded, others) {
		a := c.find(o.mode, o.key)
		if o.mode != c.mode {
			continue
		}
		if a == nil && (!o.filled.Valid || !c.limited(o.mode)) {
			c.donePricing(o)
			continue
		}
		if !o.filled.Valid && !slices.Contains(a.orders, o) {
			c.donePricing(o) // the size was settled without it
			continue
		}
		o.priceTries++
		o.priceAt = c.now.Add(time.Duration(o.priceTries) * 500 * time.Millisecond)
		quantity, price, ok := book.Fill(o.mode, o.orderID)
		exact := !coarse(c.instrument(o.key.Ref())) // else the price is rounded too much
		switch {
		case ok:
			// Trades can trickle in, so they give the quantity only of an order that
			// did not say itself.
			if !o.filled.Valid {
				if quantity.LessThan(o.least) {
					break // more is known to have filled than the trades show so far
				}
				if a.spot() && o.limited() {
					c.doubt(a, o, o.quantity.Sub(quantity)) // the wallet can show that there were more
				}
				o.filled = decimal.NewNullDecimal(quantity)
				if exact {
					o.average = price
				}
				c.count(a, o)
			}
			if quantity.GreaterThanOrEqual(o.filled.Decimal) {
				if exact {
					o.average = price
				}
				c.donePricing(o)
				if a != nil {
					c.reprice(a, o)
				}
			}
		case !o.filled.Valid && good && o.priceTries >= 3:
			// Three good reads without a single trade. The position book decides, or for
			// a coin the wallet.
			if !a.spot() {
				o.untraded = true
				c.donePricing(o)
				continue
			}
			change, known := c.walletChange(a, o)
			if !known {
				continue
			}
			if change = decimal.Max(change, o.least); o.limited() {
				o.unsaid = true
				c.doubt(a, o, o.quantity.Sub(change))
			}
			o.filled = decimal.NewNullDecimal(change)
			c.donePricing(o)
			c.count(a, o)
		case o.filled.Valid && (o.priceTries >= priceTries || o.orderID == "" && (a == nil || a.settled())):
			c.donePricing(o)
			if a != nil {
				c.guessPrice(a, o)
			}
		}
	}
}

// wallet returns what the newest position book shows of a coin. It is not Valid
// when there is no book of this mode yet.
func (c *core) wallet(a *contract) decimal.NullDecimal {
	read := c.book.Find(a.mode, a.ref(), a.product)
	return decimal.NullDecimal{Decimal: read.Position.Quantity.Decimal, Valid: read.Reading != trade.ReadFailed}
}

// walletChange works out from the wallet how much of a coin an order filled, by
// taking away what the other orders since then are known to have filled. It is
// not known before the wallet was read again, while another order is at work, or
// while the trades can still say what another one filled.
func (c *core) walletChange(a *contract, o *order) (filled decimal.Decimal, known bool) {
	if !o.wallet.Valid {
		return decimal.Zero, true
	}
	others := c.othersOf(o)
	for _, other := range others {
		if other.phase != phaseEnded || !other.filled.Valid && other.priceTries < 3 && slices.Contains(c.pricing, other) {
			return decimal.Zero, false // it may have filled as well
		}
	}
	change, ended := c.walletGain(a, o, others)
	change = o.side.Signed(change)
	// The wallet can be behind. What a limit entry still bought is found later, see lateCoins.
	late := bookLate
	if o.limited() || change.Equal(o.quantity) {
		late = twoReads
	}
	shown := later(o.endedAt.Add(late), ended.Add(bookLate))
	if change.IsPositive() && c.ghostTraded(a, o.side) {
		return decimal.Zero, false
	}
	room := decimal.Zero // what others may have bought as well
	if !o.reduces() {
		for _, other := range others {
			if !other.reduces() && !other.filled.Valid {
				room = room.Add(other.rest())
			}
		}
		for _, d := range a.doubts(c.now) {
			room = room.Add(d.here)
		}
	}
	now, vanished := c.wallet(a), c.book.Find(a.mode, a.ref(), a.product).Reading != trade.Reported
	switch known = now.Valid && c.book.SentAt.After(shown); {
	case vanished && change.IsPositive(), o.reduces() && change.GreaterThan(o.quantity):
		return decimal.Zero, false // it was filled, or the wallet is not reported just now
	case !change.GreaterThan(o.quantity.Add(room)):
		return decimal.Max(decimal.Zero, decimal.Min(change, o.quantity)), known
	default:
		return decimal.Zero, known // more than was bought, so it says nothing
	}
}

// ghostTraded reports whether an order on this side that was given up can have changed the
// wallet: it holds more, or less, than just before that order, without what the orders that
// are known have bought and sold since then.
func (c *core) ghostTraded(a *contract, side trade.Side) bool {
	return slices.ContainsFunc(c.ghosts, func(o *order) bool {
		if o.mode != a.mode || o.key != a.key || o.side != side {
			return false
		}
		if !o.wallet.Valid {
			return true
		}
		change, _ := c.walletGain(a, o, c.othersOf(o))
		return side.Signed(change).IsPositive()
	})
}

// othersOf lists the other orders on the same contract that can have changed the wallet.
// One that never left has not.
func (c *core) othersOf(o *order) (others []*order) {
	for _, other := range c.history {
		if other != o && other.mode == o.mode && other.key == o.key && (other.phase != phaseEnded || other.final != OrderNotSent) {
			others = append(others, other)
		}
	}
	return others
}

// walletGain returns by how much the wallet has changed since before an order, without what
// the others have filled since then, and when the last of these ended. An order that was at
// work a moment before may or may not have been in the wallet by then, so it counts from
// the wallet before that one. Of an order of the last session that wallet is not known, and of
// one from before the wallet was first listed it is a guess.
func (c *core) walletGain(a *contract, o *order, others []*order) (change decimal.Decimal, ended time.Time) {
	since := func(first *order) func(*order) bool {
		return func(other *order) bool {
			if other.wallet.Valid && !other.walletAt.After(other.sentAt) {
				return other.endedAt.Add(bookLate).After(first.walletAt)
			}
			// It can have filled long before anybody said so. When that wallet may have shown
			// it, a cancelled limit entry on the other side is not given the difference: its
			// trades say that it bought nothing, and the coins from before would be sold.
			if other.sentAt.Before(first.walletAt) && o.limited() && other.side != o.side {
				return false
			}
			// What it bought can be on its way into the wallet. Taken for what another order
			// bought, it would be sold twice.
			if other.side == trade.Buy && o.side == trade.Buy {
				return other.endedAt.Add(bookLate).After(first.walletAt)
			}
			return other.endedAt.Add(twoReads).After(first.walletAt)
		}
	}
	first := o
	for {
		index := slices.IndexFunc(others, func(other *order) bool {
			return since(first)(other) && other.wallet.Valid && other.walletAt.Before(first.walletAt)
		})
		if index < 0 {
			break
		}
		first = others[index]
	}
	change = c.wallet(a).Decimal.Sub(first.wallet.Decimal)
	for _, other := range others {
		if since(first)(other) {
			change, ended = change.Sub(other.signedFill()), later(ended, other.endedAt)
		}
	}
	return change, ended
}

func (c *core) donePricing(o *order) {
	c.pricing = slices.DeleteFunc(c.pricing, func(other *order) bool { return other == o })
}

// guessPrice is used when neither an update nor the trades gave a price: the
// average of the position, else one of the trades, else the quote at the fill.
func (c *core) guessPrice(a *contract, o *order) {
	for i := range a.legs {
		if l := &a.legs[i]; l.order == o && l.price.IsZero() {
			switch average := c.bookAverage(a); {
			case average.IsPositive() && a.settled():
				if o.rough.IsZero() && !a.spot() && len(a.legs) == 1 && a.held().Equal(o.signedFill()) {
					o.rough = c.averageOf(a, o, a.held()) // the position is this order alone, so the loss counts from it too
				}
				a.setLeg(a.held(), average)
			case o.rough.IsPositive():
				l.price = o.rough
			default:
				l.price, l.approx = o.quote, true
			}
			c.repriced(a)
			return
		}
	}
}

// ---------------------------------------------------------------------------
// Following orders
// ---------------------------------------------------------------------------

// tend follows the orders of a contract: it asks for their status, cancels what
// must not stay open, and gives up on what cannot be found.
func (c *core) tend(a *contract) {
	if c.frozen(a) {
		return
	}
	for _, o := range slices.Clone(a.orders) {
		switch o.phase {
		case phaseEnded:
			if o.orderID != "" {
				c.poll(a, o) // it may still say how much it filled
			}
		case phaseAccepted:
			c.poll(a, o)
			waited := c.now.Sub(o.acceptedAt)
			if !o.found && waited >= unseenFor {
				o.phase, o.repliedAt, o.looks = phaseUnknown, c.now, 0
				continue
			}
			// An order that reduces a position that is already closed would open one.
			if !o.cancelled.IsZero() || o.overdue(c.now) || o.reduces() && (waited >= exitPatience || waited >= time.Second && a.readsFlat()) {
				c.cancel(o)
			}
		case phaseUnknown:
			if o.orderID != "" && !o.cancelled.IsZero() {
				c.cancel(o) // no status call finds it, but it may be open under this id
			}
			// The sale of a coin is not given up here: another would go out at once.
			sale := a.spot() && o.reduces()
			if !o.open && !o.full() && !sale && !o.unsure && c.now.Sub(o.repliedAt) >= lookFor && o.looks >= 3 && c.unchanged(a, o) {
				c.giveUp(a, o)
			}
		}
	}
}

// callBack cancels what is left of limit entries. That needs nothing but their ids.
func (c *core) callBack(a *contract) {
	if c.frozen(a) {
		return
	}
	for _, o := range a.flying() {
		if o.overdue(c.now) {
			c.cancel(o)
		}
	}
}

// unchanged reports whether the position, or the wallet, was read after the
// order and shows no sign of it.
func (c *core) unchanged(a *contract, o *order) bool {
	if a.spot() {
		change, known := c.walletChange(a, o)
		same := c.wallet(a).Decimal.Equal(o.wallet.Decimal)
		return (same || known && change.IsZero()) && c.book.SentAt.After(o.repliedAt)
	}
	return a.same.last.After(o.repliedAt) && a.held().Equal(a.point())
}

// poll asks for the status of an order when it is time to.
func (c *core) poll(a *contract, o *order) {
	if o.polling || c.now.Before(o.pollAt) {
		return
	}
	o.polling = true
	c.read("order status", statusLimit, func(ctx context.Context) func() {
		read := c.gw.OrderStatus(ctx, o.orderID).In(o.mode)
		return func() { c.polled(a, o, read) }
	}, func() { c.polled(a, o, trade.OrderRead{}) })
}

func (c *core) polled(a *contract, o *order, read trade.OrderRead) {
	o.polling = false
	slowest := slowestPoll
	if o.reduces() {
		slowest = exitPoll
	}
	o.pollGap = min(o.pollGap*3/2, slowest)
	o.pollAt = c.now.Add(o.pollGap)
	if read.Reading == trade.Reported {
		c.learn(a, o, read.Order, false)
	}
}

// cancel asks the server to cancel an order, again every two seconds until the
// order has ended. Only its status says whether it worked.
func (c *core) cancel(o *order) {
	open := o.phase == phaseAccepted || o.phase == phaseUnknown && o.orderID != "" && o.limited()
	if !open || o.canceling || c.now.Before(o.cancelAt) || o.mode != c.mode {
		return
	}
	if o.cancelled.IsZero() {
		o.cancelled = c.now
	}
	o.canceling = true
	order := trade.CancelOrder{OrderID: o.orderID, Mode: o.mode}
	done := func() {
		o.canceling, o.answered = false, true
		o.cancelAt = c.now.Add(cancelAgain)
		o.pollAt, o.pollGap = c.now, firstPoll
	}
	c.do(job{
		name: "cancel", order: true, last: o.limited(), failed: done,
		run: func(ctx context.Context) func() { c.gw.Cancel(ctx, order); return done },
	})
}

// cancelAll cancels every order in the list that can be cancelled.
func (c *core) cancelAll(orders []*order) {
	for _, o := range orders {
		c.cancel(o)
	}
}

// ---------------------------------------------------------------------------
// Orders with an unknown outcome
// ---------------------------------------------------------------------------

// noteOrder remembers that an order exists, so that it is not mistaken for one of
// ours later.
func (c *core) noteOrder(mode trade.Mode, row trade.Order) {
	if c.known[mode] == nil {
		c.known[mode] = map[string]market.Ref{}
	}
	c.known[mode][row.ID] = row.Ref
}

// similarOrders lists the ids already known in a contract. An update can leave
// out what an order is in; such an order counts as well, since it is an old one.
func (c *core) similarOrders(mode trade.Mode, ref market.Ref) []string {
	var ids []string
	for id, r := range c.known[mode] {
		if r == ref || r.Symbol == "" || r.Exchange == "" && r.Symbol == ref.Symbol {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

// ownOrders lists the ids of the orders this program placed in a contract.
func (c *core) ownOrders(mode trade.Mode, key market.Key) []string {
	var ids []string
	for name, o := range c.byID {
		if name.mode == mode && o.key == key {
			ids = append(ids, name.id)
		}
	}
	slices.Sort(ids)
	return ids
}

// missing reports whether the order has to be looked for in the order book: its
// outcome is unknown, or the server has not answered for long.
func (o *order) missing(now time.Time) bool {
	return (o.phase == phaseUnknown || o.phase == phaseSending) && (!o.open || now.Sub(o.sentAt) >= hangsFor)
}

// lost lists the orders of the current mode that have to be looked for in the
// order book.
func (c *core) lost() (urgent, patient []*order) {
	for _, a := range c.contracts {
		if a.mode != c.mode {
			continue
		}
		for _, o := range a.flying() {
			switch {
			case o.missing(c.now):
				urgent = append(urgent, o)
			case o.phase == phaseQueued:
				patient = append(patient, o)
			}
		}
	}
	for _, o := range c.ghosts {
		if o.mode == c.mode {
			patient = append(patient, o)
		}
	}
	return urgent, patient
}

// astray lists the orders with an unknown outcome that were meant for the other
// mode. The server may have changed its mode before it placed them, and then they
// are real orders in this one. A full close is not among them, since it opens
// nothing.
func (c *core) astray() []*order {
	var orders []*order
	for _, a := range c.contracts {
		orders = append(orders, a.flying()...)
	}
	return slices.DeleteFunc(append(orders, c.ghosts...), func(o *order) bool {
		return o.mode == c.mode || o.full() || c.now.Sub(o.sentAt) > ghostFor ||
			o.phase != phaseEnded && o.phase != phaseSending && o.phase != phaseUnknown
	})
}

const (
	// ordersEvery is how often the order book is read without a need.
	ordersEvery = 30 * time.Second
	// ordersStale is how old that read may be for a new order. After it another
	// program may have placed one just like it that nobody has seen here.
	ordersStale = ordersEvery + 10*time.Second
)

// readOrders reads the order book when an order has to be found, and now and
// then to know which orders exist already. A stop can fire with scalping off too,
// so that goes on for as long as there is a position.
func (c *core) readOrders() {
	c.ghosts = slices.DeleteFunc(c.ghosts, func(o *order) bool { return c.now.Sub(o.endedAt) > ghostFor })
	urgent, patient := c.lost()
	gap := ordersEvery
	switch {
	case len(urgent) > 0, c.orderBookAt.IsZero(), slices.ContainsFunc(c.history, func(o *order) bool { return c.unnamed(o) && o.looks < namelessLooks }):
		gap = time.Second
	case len(patient) > 0, len(c.astray()) > 0, slices.ContainsFunc(c.history, func(o *order) bool { return c.unnamed(o) && o.limited() }):
		gap = 5 * time.Second
	case !c.on && c.turning == nil && !slices.ContainsFunc(c.contracts, func(a *contract) bool { return a.mode == c.mode && (a.exposed() || a.guarded()) }):
		return
	case c.now.Sub(c.ordersReplyAt) > ordersEvery+time.Second:
		gap = 5 * time.Second // the last read failed
	}
	if c.readingOrders || c.suspect || c.mode == trade.ModeUnknown || c.now.Sub(c.ordersReadAt) < gap {
		return
	}
	c.readingOrders, c.ordersReadAt = true, c.now
	sent := c.now
	c.read("order book", 8*time.Second, func(ctx context.Context) func() {
		book := c.gw.OrderBook(ctx)
		return func() { c.gotOrders(book, sent) }
	}, func() { c.gotOrders(trade.OrderBook{}, sent) })
}

func (c *core) gotOrders(book trade.OrderBook, sent time.Time) {
	c.readingOrders = false
	if sent.Before(c.modeSince) {
		return // asked before the mode changed
	}
	if book.Err != nil || book.At.IsZero() {
		return
	}
	if book.Mode != c.mode {
		c.suspectMode(book.Mode)
		return
	}
	// A blank book can be one that the broker did not send, and is when there was an
	// order a moment ago. Without one it does not count as knowing which orders exist,
	// but it does as an answer, since at some brokers it is all there is before the
	// first order of the day.
	if book.Blank && c.now.Sub(c.orderSeenAt[book.Mode]) < blankFor {
		return
	}
	if !book.Blank {
		c.ordersKnown[book.Mode] = true
	}
	if len(book.Orders) > 0 {
		c.orderSeenAt[book.Mode] = c.now
	}
	c.ordersReplyAt = c.now
	if !book.Blank || c.orderBookAt.IsZero() {
		c.orderBookAt = c.now
	}
	c.nameOrders(book, sent)
	urgent, patient := c.lost()
	// Entries first. A sale explains entries nobody could find, and this book may list
	// them, so that they would count twice.
	entries, exits := split(urgent)
	for _, o := range slices.Concat(entries, exits, patient) {
		if o.repliedAt.After(sent) {
			continue // the read is older than the order
		}
		index := slices.IndexFunc(book.Orders, func(row trade.Order) bool {
			return c.matches(o, book.Mode, row) && (o.phase != phaseEnded && !o.full() || !c.claimed(o, book.Mode, row)) &&
				(o.limited() || !c.ofLimitEntry(book.Mode, row))
		})
		if index < 0 {
			index = c.boughtCoins(o, book)
		}
		if index < 0 {
			if book.Blank && len(c.known[book.Mode]) > 0 && o.reduces() {
				continue // there are orders, so this is a failed read, and a second close could open a position
			}
			o.looks++
			o.lookedAt = sent
			alike := func(row trade.Order) bool { return c.fits(o, book.Mode, row) }
			c.lookedAlike(o, slices.ContainsFunc(book.Orders, alike))
			o.alikeOpen = slices.ContainsFunc(book.Orders, func(row trade.Order) bool { return row.Status.Resting() && alike(row) })
			continue
		}
		o.guessed = o.open
		c.foundOrder(o, book.Orders[index])
	}
	strays := c.astray()
	for _, o := range strays {
		if o.phase != phaseEnded && !o.missing(c.now) {
			continue
		}
		o.alikeOpen = false
		for _, row := range book.Orders {
			taken := c.claimed(o, book.Mode, row) || o.phase == phaseEnded && slices.ContainsFunc(strays, func(other *order) bool {
				return other.phase != phaseEnded && c.matches(other, book.Mode, row)
			}) || slices.ContainsFunc(c.ghosts, func(ghost *order) bool {
				return ghost.full() && ghost.mode == book.Mode && c.matches(ghost, book.Mode, row) && !restsAt(o, row)
			})
			if !taken && o.everSeen && o.sentAt.Before(sent) && c.matches(o, book.Mode, row) {
				o.alikeOpen = false
				c.foundAstray(o, book.Mode, row)
				break
			}
			o.alikeOpen = o.alikeOpen || !taken && row.Status.Resting() && c.fits(o, book.Mode, row)
		}
	}
	for _, row := range book.Orders {
		c.noteOrder(book.Mode, row)
	}
}

// ofLimitEntry reports whether a row with a limit can be that of a limit entry that is looked
// for, in this mode or because the server had changed. A market order comes after it: only
// some brokers make a limit order of that.
func (c *core) ofLimitEntry(mode trade.Mode, row trade.Order) bool {
	if row.PriceType != trade.PriceLimit {
		return false
	}
	urgent, patient := c.lost()
	return slices.ContainsFunc(slices.Concat(urgent, patient, c.astray()), func(o *order) bool {
		return o.limited() && c.matches(o, mode, row)
	})
}

// boughtCoins returns the index of the row of an entry that was sent before
// anybody knew which orders exist, or -1. An old order looks just like it, so by
// itself no row proves anything. For most positions the position book then shows
// that the entry has filled. Of a coin only the wallet can: once it holds more by
// what the entry can have bought, the entry is one of the rows like it. Of several
// it is the one nearest to the price on screen, because the stop comes from there.
func (c *core) boughtCoins(o *order, book trade.OrderBook) int {
	a := c.find(o.mode, o.key)
	if a == nil || !a.spot() || o.reduces() || !o.blind || o.phase == phaseEnded || o.looks < namelessLooks {
		return -1
	}
	if change, known := c.walletChange(a, o); !known || !change.IsPositive() {
		return -1
	}
	best, distance := -1, decimal.Zero
	for i, row := range book.Orders {
		if row.Status != trade.OrderComplete || !c.fits(o, book.Mode, row) {
			continue
		}
		if away := row.AveragePrice.Sub(o.shown).Abs(); best < 0 || away.LessThan(distance) {
			best, distance = i, away
		}
	}
	return best
}

// split parts orders into those that open something and those that reduce.
func split(orders []*order) (entries, exits []*order) {
	for _, o := range orders {
		if o.reduces() {
			exits = append(exits, o)
		} else {
			entries = append(entries, o)
		}
	}
	return entries, exits
}

// nameless reports whether an order was counted without having an id, or with one
// that nobody has ever seen: only the position showed that it had filled.
func (o *order) nameless() bool {
	return o.phase == phaseEnded && (o.orderID == "" || !o.found) && (o.final == OrderFilled || o.final == OrderUnknown)
}

// unnamed reports whether a nameless order of this mode can still get its id.
func (c *core) unnamed(o *order) bool {
	return o.mode == c.mode && o.nameless() && c.now.Sub(o.endedAt) <= ghostFor && !slices.Contains(c.ghosts, o)
}

// nameOrders gives nameless orders the id they turn out to have, so that their
// row is not taken for another order. After three looks they come last.
func (c *core) nameOrders(book trade.OrderBook, sent time.Time) {
	for _, o := range c.history {
		if !c.unnamed(o) || !sent.After(o.endedAt) {
			continue
		}
		fits := func(row trade.Order) bool {
			return c.matches(o, book.Mode, row) && (o.looks < namelessLooks || !c.claimed(o, book.Mode, row))
		}
		// A full close fits a row of any quantity. The one with its own comes first, and only
		// that one tells its price: another can be the order of another program.
		own := func(row trade.Order) bool { return !o.full() || row.Quantity.Equal(o.filled.Decimal) }
		index := slices.IndexFunc(book.Orders, func(row trade.Order) bool { return own(row) && fits(row) })
		if index < 0 {
			index = slices.IndexFunc(book.Orders, fits)
		}
		if index < 0 {
			o.looks++
			continue
		}
		if row := book.Orders[index]; row.Status.Resting() {
			// A limit entry counted as filled because the position had just that size. It
			// has not: it is followed again and cancelled, once the position is settled.
			if a := c.find(o.mode, o.key); a == nil || !slices.Contains(a.booked, o) {
				o.calledOff = true
				c.foundOrder(o, row)
			}
			continue
		}
		o.orderID, o.found = book.Orders[index].ID, true
		c.byID[orderKey{o.mode, o.orderID}] = o
		if own(book.Orders[index]) {
			o.priced(book.Orders[index], false)
			c.namePrice(o)
		}
	}
}

// claimed reports whether a row can also be another order, which comes before one
// that was given up: one that is still being sent or looked for, or one that is
// known to have filled. A full close can have any quantity. So before it, and
// before an order that has long been known to have filled, comes any order whose
// quantity fits, even one that was given up or was meant for the other mode. An open order
// with the limit of a limit entry is that entry, and no market order.
func (c *core) claimed(ghost *order, mode trade.Mode, row trade.Order) bool {
	fits := func(o *order) bool {
		return o != ghost && (o.orderID == "" || !o.found) && c.matches(o, mode, row) && (o.limited() || !restsAt(ghost, row))
	}
	return slices.ContainsFunc(c.contracts, func(a *contract) bool {
		return a.mode == mode && slices.ContainsFunc(a.flying(), fits)
	}) || slices.ContainsFunc(c.history, func(o *order) bool {
		return c.unnamed(o) && o.looks < namelessLooks && fits(o)
	}) || (ghost.full() || ghost.nameless()) && slices.ContainsFunc(append(c.astray(), c.ghosts...), func(o *order) bool {
		return !o.full() && fits(o)
	})
}

// restsAt reports whether a row that can be this limit entry shows an open limit order. A row
// with another limit is not one of those, see otherLimit.
func restsAt(o *order, row trade.Order) bool {
	return o.limited() && row.PriceType == trade.PriceLimit && row.Status.Resting()
}

// matches reports whether a row of the order book can be this order: an id that
// was not there before, with the same contract, side, product and quantity.
func (c *core) matches(o *order, mode trade.Mode, row trade.Order) bool {
	return !o.blind && c.fits(o, mode, row)
}

// fits is like matches, but says nothing about when the row appeared if the order
// book had not been read before the order. A stop at the broker only fits an
// order that is one, and a market order none with a limit.
func (c *core) fits(o *order, mode trade.Mode, row trade.Order) bool {
	owner := c.byID[orderKey{mode, row.ID}]
	switch {
	case row.ID == "" || slices.Contains(o.seenIDs, row.ID) || owner != nil && owner != o:
		return false
	case (o.final == OrderFilled || o.final == OrderUnknown) && row.Status.Resting() && !o.limited():
		return false // that one still waits, and this one is in the position already
	case row.PriceType != "" && isStop(row.PriceType) != (o.purpose == store.PurposeBrokerStop):
		return false
	case o.limited() && (row.PriceType == trade.PriceMarket || c.otherLimit(o, row)):
		return false // the other way round it is possible: some brokers make limit orders of market orders
	case slices.ContainsFunc(c.contracts, func(a *contract) bool {
		return a.mode == mode && a.atBroker != nil && a.atBroker.stop.OrderID == row.ID
	}):
		return false
	case row.Ref != o.key.Ref() || row.Side != o.side:
		return false
	case row.Product != "" && market.NewKey(row.Ref, row.Product) != o.key:
		return false
	}
	return o.full() || row.Quantity.IsZero() || row.Quantity.Equal(o.quantity)
}

// otherLimit reports whether the price in a row of the order book shows that this limit
// order is another one. Once a part has filled, some brokers name the average price there.
// That is never worse than the limit, so a better price only tells something when nothing
// has filled, or when it is the limit of another order whose id is not known.
func (c *core) otherLimit(o *order, row trade.Order) bool {
	is := func(o *order) bool {
		away := row.Limit.Sub(o.limit).Abs()
		return away.LessThan(c.instrument(o.key.Ref()).TickSize) || !away.GreaterThan(rounding)
	}
	switch {
	case !row.Limit.IsPositive() || is(o):
		return false
	case o.side.Signed(row.Limit.Sub(o.limit)).IsPositive(), row.Status.Resting() && row.Filled.Valid && row.Filled.Decimal.IsZero():
		return true
	}
	return slices.ContainsFunc(c.history, func(other *order) bool {
		return other != o && other.limited() && !other.found && other.key == o.key && other.side == o.side && is(other)
	})
}

// rounding is how far a price can be from the true one, since the order book rounds them
// to two decimals.
var rounding = decimal.New(5, -3)

func isStop(kind trade.PriceType) bool {
	return kind == trade.PriceStopLimit || kind == trade.PriceStopMarket
}

func (c *core) foundOrder(o *order, row trade.Order) {
	a := c.find(o.mode, o.key)
	if a == nil {
		a = c.contract(o.mode, c.instrument(o.key.Ref()), o.product)
	}
	if o.phase == phaseEnded {
		c.revive(a, o)
	}
	c.say("%s: the %s order was placed after all, id %s", c.name(o.key.Ref()), o.side, row.ID)
	c.accepted(a, o, row.ID)
	c.learn(a, o, row, false)
}

func (c *core) foundAstray(o *order, mode trade.Mode, row trade.Order) {
	a := c.contract(o.mode, c.instrument(o.key.Ref()), o.product)
	if o.phase == phaseEnded {
		c.revive(a, o)
	}
	c.strayed(a, o, trade.OrderResult{Mode: mode, OrderID: row.ID})
}

// revive puts an order back to work that had been given up.
func (c *core) revive(a *contract, o *order) {
	c.ghosts = slices.DeleteFunc(c.ghosts, func(other *order) bool { return other == o })
	o.phase, o.final, o.endedAt, o.filled, o.inBook = phaseSending, "", time.Time{}, decimal.NullDecimal{}, false
	a.booked = slices.DeleteFunc(a.booked, func(other *order) bool { return other == o })
	c.opens(a, o)
	a.orders = append(a.orders, o)
	if !slices.Contains(c.history, o) {
		c.history = append(c.history, o) // it was given up in the last session
	}
	a.touched, a.same = c.now, sighting{}
	gone := a.vanished
	if o.sentAt.Before(gone.at) && c.now.Sub(gone.at) <= restoreFor && !o.reduces() && gone.long != (o.side == trade.Buy) {
		// This order may be what made that position go. Then nothing is left, and a
		// book that shows what the order opened has yet to show the other one: a
		// close would open the other side.
		a.closeAfter = later(a.closeAfter, c.now.Add(notReportedFor))
	}
}

// opens makes an entry of an order that was to reduce a position, when there is
// nothing it could reduce: whatever it was meant for, it opens something. A stop
// at the broker does so only when it fires, and is cancelled before.
func (c *core) opens(a *contract, o *order) {
	left := decimal.Zero
	if held := a.held(); held.Sign() == -o.side.Signed(o.quantity).Sign() {
		left = held.Abs()
	}
	if o.full() || a.spot() || !o.reduces() || o.purpose == store.PurposeBrokerStop || !o.quantity.GreaterThan(left) {
		return
	}
	o.purpose = store.PurposeEntry
	if !o.protection.IsSet() {
		o.protection = c.standard
	}
}

// giveUp ends the search for an order. If it appears after all it is recognized.
func (c *core) giveUp(a *contract, o *order) {
	c.warn("%s %s was not placed%s", o.side, c.name(a.ref()), because(o.reason))
	o.denied = o.unsure
	c.ghosts = append(c.ghosts, o)
	c.finish(a, o, OrderNotPlaced, zeroFill)
}

// adopt recognizes orders by the change they made to the position, and reports
// whether they explain all of it: orders that were given up, those that were
// meant for the other mode and have not been explained, and closes that were
// taken to have done nothing because another order explained the change by then.
func (c *core) adopt(a *contract, size decimal.Decimal) bool {
	change := size.Sub(a.point())
	// A close that was given up comes before an order meant for the other mode.
	closed := size.IsZero() && slices.ContainsFunc(c.ghosts, func(o *order) bool {
		return o.full() && o.mode == a.mode && o.key == a.key && o.side.Signed(change).IsPositive()
	})
	var candidates []*order
	for _, o := range append(slices.Clone(c.ghosts), c.astray()...) {
		own := o.mode == a.mode && !o.full()
		stray := o.mode != a.mode && !closed && (o.open || a.same.first.Sub(o.repliedAt) <= strayFor)
		if (own || stray) && o.key == a.key && !slices.Contains(candidates, o) && o.side.Signed(change).IsPositive() {
			candidates = append(candidates, o)
		}
	}
	for _, o := range c.history {
		idle := o.final == OrderUnknown && o.filled.Valid && o.filled.Decimal.IsZero()
		if idle && o.full() && o.mode == a.mode && o.key == a.key && c.now.Sub(o.endedAt) <= notReportedFor && o.side.Signed(change).IsPositive() {
			candidates = append(candidates, o)
		}
	}
	found := explain(change, candidates)
	for _, o := range found {
		if o.mode != a.mode {
			c.foundAstray(o, a.mode, trade.Order{}) // its id is looked for from now on
			if !o.everSeen {
				o.blind = true // or never, since an old order could be taken for it
				if !o.reduces() {
					a.want = &wanted{o.protection, o.side == trade.Buy}
				}
				c.finish(a, o, OrderFilled, decimal.NewNullDecimal(o.quantity))
			}
			continue
		}
		c.warn("%s: the %s order was placed after all", c.name(a.ref()), o.side)
		c.revive(a, o)
		switch {
		case !o.reduces():
			a.want = &wanted{o.protection, o.side == trade.Buy}
		case a.held().IsZero():
			a.want = &wanted{c.standard, o.side == trade.Buy} // what the other order opened is left
		}
		c.finish(a, o, OrderFilled, decimal.NewNullDecimal(o.size()))
	}
	return len(found) > 0
}

// explain returns the fewest of these orders that together make up a change, or
// nothing when they cannot.
func explain(change decimal.Decimal, orders []*order) []*order {
	orders = orders[:min(len(orders), maxTogether)]
	var best []*order
	for _, set := range subsets(1<<len(orders) - 1) {
		var picked []*order
		rest := change
		for i, o := range orders {
			if set&(1<<i) != 0 {
				picked, rest = append(picked, o), rest.Sub(o.side.Signed(o.size()))
			}
		}
		if rest.IsZero() && (best == nil || len(picked) < len(best)) {
			best = picked
		}
	}
	return best
}
