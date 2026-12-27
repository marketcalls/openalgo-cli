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
	// brokerPoll is how often a stop resting at the broker is checked.
	brokerPoll = 5 * time.Second
	// restWithin is how long a stop order may take to rest at the broker.
	restWithin = 10 * time.Second
	// missingReads is how many good reads in a row must not list a stop order
	// before it counts as missing.
	missingReads = 3
)

// brokerStop is a stop order at the broker: one that rests there and is then the
// only stop of the position, or one that is being placed while quitting.
type brokerStop struct {
	id    string // our own name for it
	stop  store.BrokerStop
	side  trade.Side
	since time.Time // when the current step began

	limited bool // a stop-limit order, for a broker that refuses the other kind
	sent    bool // the request has left
	lost    bool // nobody knows whether it was placed, so it is looked for
	resting bool // the broker has shown it as waiting for its trigger
	seenIDs []string

	reading bool
	readAt  time.Time
	unseen  int // good reads in a row that did not list it

	// releasing means the stop is being cancelled, so that ours can take over.
	releasing bool
	cancelAt  time.Time
	replace   *market.Protection // the new distances for our own stop, or nil
}

func restoredBrokerStop(saved store.Stop, now time.Time) *brokerStop {
	b := &brokerStop{id: "broker-" + saved.Broker.OrderID, stop: *saved.Broker, side: trade.Buy, sent: true, resting: true, since: now, readAt: now}
	if saved.Long {
		b.side = trade.Sell
	}
	return b
}

// fits reports whether the stop closes exactly a position of this size.
func (b *brokerStop) fits(held decimal.Decimal) bool {
	return held.Add(b.side.Signed(b.stop.Quantity)).IsZero()
}

// tendBroker takes the next step with the stop order at the broker.
func (c *core) tendBroker(a *contract) {
	b := a.atBroker
	switch {
	case c.frozen(a):
	case b == nil && a.doubted != nil:
		c.findBrokerStop(a, a.doubted)
	case b == nil:
	case !b.sent:
		c.sendBrokerStop(a, b)
	case b.lost:
		c.findBrokerStop(a, b)
	case b.stop.OrderID != "":
		c.followBrokerStop(a, b)
	}
}

// followBrokerStop reads the status of the stop, and cancels it when it has to go.
func (c *core) followBrokerStop(a *contract, b *brokerStop) {
	switch {
	case b.resting && !b.releasing && a.settled() && !b.fits(a.held()):
		// It would leave a part open, or open a position on the other side.
		c.warn("%s: the position is %s now, which the stop at the broker does not fit. It is being cancelled", c.name(a.ref()), a.held())
		c.releaseBroker(a)
	case !b.resting && c.now.Sub(b.since) > restWithin:
		c.releaseBroker(a)
	}
	if b.releasing && !c.now.Before(b.cancelAt) {
		b.cancelAt = c.now.Add(cancelAgain)
		order := trade.CancelOrder{OrderID: b.stop.OrderID, Mode: a.mode}
		done := func() { b.readAt = c.now }
		c.do(job{name: "cancel broker stop", order: true, failed: done, run: func(ctx context.Context) func() {
			c.gw.Cancel(ctx, order)
			return done
		}})
	}
	if b.reading || c.now.Before(b.readAt) {
		return
	}
	b.reading = true
	id, mode := b.stop.OrderID, a.mode
	c.read("broker stop status", statusLimit, func(ctx context.Context) func() {
		read := c.gw.OrderStatus(ctx, id).In(mode)
		return func() { c.brokerStopRead(a, b, read) }
	}, func() { c.brokerStopRead(a, b, trade.OrderRead{}) })
}

func (c *core) brokerStopRead(a *contract, b *brokerStop, read trade.OrderRead) {
	b.reading, b.readAt = false, c.now.Add(brokerPoll)
	if b.releasing || !b.resting || b.unseen > 0 {
		b.readAt = c.now.Add(exitPoll)
	}
	if a.atBroker != b {
		return
	}
	switch read.Reading {
	case trade.ReadFailed:
		return
	case trade.NotReported:
		b.unseen++
		// Such an order ends with the trading day, and the next day's order book
		// does not list it. On the same day it may still exist.
		zone := market.Lookup(a.key.Exchange).Location
		if b.unseen >= missingReads && market.DateOf(b.stop.PlacedAt, zone).Before(market.DateOf(c.now, zone)) {
			c.brokerStopEnded(a, b, trade.Order{Ref: a.ref(), Status: trade.OrderCancelled, Reason: "the trading day is over"})
		}
		return
	}
	b.unseen = 0
	switch status := read.Order.Status; {
	case status.Ended():
		c.brokerStopEnded(a, b, read.Order)
	case status.Resting() && !b.resting:
		b.resting = true
		c.quitDecided[a.key] = true
		c.say("%s: the stop %s rests at the broker, order %s", c.name(a.ref()), a.in.FormatPrice(b.stop.Trigger), b.stop.OrderID)
		c.save(a.mode)
	}
}

// releaseBroker cancels the stop at the broker. Until that is confirmed nothing
// else is sent for the contract, because both could fire.
func (c *core) releaseBroker(a *contract) {
	b := a.atBroker
	switch {
	case b == nil || b.releasing:
	case !b.sent:
		a.atBroker = nil // nothing has left yet
	default:
		b.releasing, b.since, b.cancelAt = true, c.now, c.now
	}
}

// brokerStopEnded takes in the end of the broker's stop, filled or not. From here
// on it is an order like any other, whose effect on the position has to show
// before anything else is sent. Our own stop then takes over.
func (c *core) brokerStopEnded(a *contract, b *brokerStop, row trade.Order) {
	a.atBroker = nil
	if a.stop != nil {
		stop := *a.stop
		stop.Broker = nil
		a.stop = &stop
	}
	a.hold = c.now
	before, fill := b.side.Signed(b.stop.Quantity).Neg(), b.side.Signed(row.Filled.Decimal)
	if row.Filled.Valid && !fill.IsZero() && a.settled() && a.base.Equal(before.Add(fill)) {
		// The position book was faster, and the fill is counted below.
		a.base, a.here = before, within(a.here.Sub(fill), before)
		a.ours = a.here
	}
	o := c.stopOrder(a, b)
	o.phase, o.orderID = phaseAccepted, b.stop.OrderID
	c.byID[orderKey{a.mode, o.orderID}] = o
	a.orders = append(a.orders, o)
	c.learn(a, o, row, false)

	switch {
	case row.Status == trade.OrderComplete:
		c.warn("%s: the stop at the broker has fired", c.name(a.ref()))
	case b.replace != nil:
		c.newStop(a, *b.replace)
	case b.releasing && a.stop == nil:
		c.say("%s: the stop at the broker is cancelled", c.name(a.ref()))
	case b.releasing:
		c.say("%s: the stop at the broker is cancelled, the stop of this terminal takes over", c.name(a.ref()))
	case !b.resting:
		c.brokerRefused(a, b, row.Reason)
	default:
		c.warn("%s: the stop at the broker has ended%s. The stop of this terminal takes over", c.name(a.ref()), because(row.Reason))
		a.verify = a.stop != nil
	}
	c.save(a.mode)
}

// stopOrder makes an order like any other of a stop at the broker.
func (c *core) stopOrder(a *contract, b *brokerStop) *order {
	at := b.stop.PlacedAt
	o := &order{
		id: b.id, key: a.key, purpose: store.PurposeBrokerStop, side: b.side, quantity: b.stop.Quantity,
		product: a.product, mode: a.mode, held: a.held(), sentAt: at, repliedAt: at, acceptedAt: at, pressedAt: at,
	}
	c.history = append(c.history, o)
	return o
}

// firedAlone makes an entry of a stop order at the broker that has fired although
// there was no position it could close: what it has opened needs a stop.
func (c *core) firedAlone(a *contract, o *order) {
	before := a.point().Sub(o.signedFill())
	if o.purpose != store.PurposeBrokerStop || o.signedFill().IsZero() || o.side.Signed(before).Neg().GreaterThanOrEqual(o.quantity) {
		return
	}
	c.warn("%s: a stop order at the broker has fired and opened a position", c.name(a.ref()))
	o.purpose, a.closed = store.PurposeEntry, false
	a.want = &wanted{c.standard, o.side == trade.Buy}
}

// ---------------------------------------------------------------------------
// Quitting
// ---------------------------------------------------------------------------

// endsLater is said when nobody knows for the moment which positions are open.
const endsLater = "this ends as soon as the server has confirmed its mode. Press q again to leave now, without knowing it"

// quit takes in the q key. Each open position with a stop has to be decided on
// first, because the stop ends with the program.
func (c *core) quit() {
	c.quitAgain = c.quitting // then even what is still being closed can be left
	c.quitting = true
	c.turnOff(OffQuitting, "the program is ending")
	switch {
	case c.quitAgain:
	case c.suspect:
		c.warn("%s", endsLater)
	case slices.ContainsFunc(c.contracts, c.unread):
		c.warn("this ends as soon as the positions were read. Press q again to leave now, without knowing them")
	case slices.ContainsFunc(c.contracts, c.cancelling):
		c.warn("a limit order is being cancelled. Press q again to leave now")
	}
}

// cancelling reports whether a limit entry of this mode has not ended, or it is not known
// yet how much of it has filled. The question about the position waits for that.
func (c *core) cancelling(a *contract) bool { return a.mode == c.mode && a.limitOpen() != nil }

// unread reports whether a stop of this mode may have a position to protect that was
// not read since the start.
func (c *core) unread(a *contract) bool { return a.mode == c.mode && a.guarded() && !a.exposed() }

// needsAnswer reports whether the trader still has to decide about a position
// before the program can end.
func (c *core) needsAnswer(a *contract) bool {
	if c.cancelling(a) && (!c.quitAgain || a.held().IsZero()) {
		return false // its size is not known yet, and it can be 0
	}
	return a.mode == c.mode && !c.suspect && !c.quitDecided[a.key] && a.exposed() &&
		(a.stop != nil && a.atBroker == nil && a.exit == nil || a.exit != nil && c.quitAgain)
}

// reviewQuit asks what is left to ask, and ends the program when everything is
// decided and done.
func (c *core) reviewQuit() {
	if !c.quitting || c.finished || c.suspect && !c.quitAgain {
		return // as during a switch, nobody knows what is open
	}
	busy := false
	for _, a := range c.contracts {
		busy = busy || !c.quitAgain && slices.ContainsFunc(a.flying(), (*order).strayStop) // it could open a position
		if a.mode != c.mode || c.quitDecided[a.key] || c.watching() {
			continue
		}
		if c.cancelling(a) && !c.quitAgain {
			busy = true
			continue
		}
		if c.needsAnswer(a) {
			c.askQuit(a)
			busy = true
		}
		busy = busy || c.unread(a) && !c.quitAgain
		sending := slices.ContainsFunc(c.history, func(o *order) bool { return o.open && o.mode == a.mode && o.key == a.key })
		closing := a.exit != nil && !a.exitQueued()
		placing := a.atBroker != nil && !a.atBroker.resting
		busy = busy || sending && !c.quitAgain || closing || placing
	}
	c.finished = !busy
}

func (c *core) askQuit(a *contract) {
	stop := decimal.Zero
	if a.stop != nil {
		stop = a.stop.StopPrice
	}
	var choices []Choice
	text := "The stop works only while this program runs."
	if a.exit == nil {
		choices = append(choices, Choice{AnswerClose, "close it"})
		if stop.IsPositive() && !a.spot() && a.doubted == nil {
			choices = append(choices, Choice{AnswerBrokerStop, "leave a stop order at the broker"})
			text += " A stop order at the broker normally ends with the trading day."
		}
	} else {
		text = "It is still being closed."
	}
	choices = append(choices, Choice{AnswerLeave, "leave it without a stop"}, Choice{AnswerStay, "do not quit"})
	c.ask(Question{
		Kind: AskQuit, Key: a.key, Title: "What to do with " + c.name(a.ref()) + " " + a.held().String() + "?",
		Text: text, Choices: choices, Enter: AnswerStay, Esc: AnswerStay,
	})
}

func (c *core) answerQuit(a *contract, answer Answer) {
	switch answer {
	case AnswerStay:
		c.quitting, c.quitAgain, c.quitDecided = false, false, map[market.Key]bool{}
		c.say("still running")
	case AnswerLeave:
		c.quitDecided[a.key] = true
	case AnswerClose:
		c.startExit(a, store.PurposeClose, c.now, decimal.Zero)
	case AnswerBrokerStop:
		c.leaveStop(a, false)
	}
}

// ---------------------------------------------------------------------------
// Leaving a stop at the broker
// ---------------------------------------------------------------------------

// leaveStop begins to place a stop order at the broker, for the quantity from a
// fresh read.
func (c *core) leaveStop(a *contract, limited bool) {
	a.atBroker = &brokerStop{limited: limited, since: c.now}
	a.hold = c.now
	c.wantRead()
}

// sendBrokerStop sends the stop order once the position has been read.
func (c *core) sendBrokerStop(a *contract, b *brokerStop) {
	switch {
	case !a.hold.IsZero() || !a.settled():
		if c.now.Sub(b.since) > restWithin {
			b.limited = true // another kind of order would not help
			c.brokerRefused(a, b, "the position could not be read")
		}
		return
	case a.held().IsZero() || a.stop == nil:
		a.atBroker = nil
		return
	}
	held := a.held()
	request, ok := c.brokerStopOrder(a, held, b.limited)
	if !ok {
		b.limited = true
		c.brokerRefused(a, b, "the stop price is too low for a stop order")
		return
	}
	c.orderCount++
	b.id = c.runID + "-" + decimal.NewFromInt(int64(c.orderCount)).String()
	b.sent, b.since, b.side = true, c.now, request.Side
	b.stop = store.BrokerStop{Quantity: request.Quantity, Trigger: request.Trigger, Limit: request.Limit, PlacedAt: c.now}
	b.seenIDs = c.similarOrders(a.mode, a.ref())
	c.do(job{
		name: "broker stop", order: true, after: c.save(a.mode),
		run: func(ctx context.Context) func() {
			result := c.gw.PlaceStop(ctx, request)
			return func() { c.brokerStopReplied(a, b, result) }
		},
		failed: func() { c.brokerStopReplied(a, b, trade.OrderResult{}) },
	})
}

// brokerStopOrder works out the stop order. The limit of a stop-limit order is 5%
// beyond the trigger, and at least 10 ticks.
func (c *core) brokerStopOrder(a *contract, held decimal.Decimal, limited bool) (trade.StopOrder, bool) {
	long, away := held.IsPositive(), market.RoundDown
	if !long {
		away = market.RoundUp
	}
	request := trade.StopOrder{
		Ref: a.ref(), Product: a.product, Side: trade.ClosingSide(held), Quantity: held.Abs(),
		Trigger: a.in.RoundPrice(a.stop.StopPrice, away), Mode: a.mode,
	}
	if limited {
		room := decimal.Max(request.Trigger.Mul(decimal.New(5, -2)), a.in.TickSize.Mul(decimal.NewFromInt(10)))
		request.Limit = a.in.RoundPrice(ahead(long, request.Trigger, room.Neg()), away)
		if !request.Limit.IsPositive() {
			request.Limit = a.in.TickSize
		}
	}
	return request, request.Trigger.IsPositive()
}

func (c *core) brokerStopReplied(a *contract, b *brokerStop, result trade.OrderResult) {
	if a.atBroker != b || b.stop.OrderID != "" {
		return
	}
	switch result.Outcome {
	case trade.OutcomeAccepted:
		c.brokerStopPlaced(a, b, result.OrderID)
	case trade.OutcomeNotSent:
		c.brokerRefused(a, b, result.Message)
	case trade.OutcomeQueued:
		b.limited = true // another kind of order would be queued as well
		c.brokerRefused(a, b, "it waits for approval in OpenAlgo, reject it there")
	case trade.OutcomeWrongMode:
		b.limited = true
		c.brokerRefused(a, b, "it was placed in the other mode as order "+result.OrderID)
		c.strayed(a, c.stopOrder(a, b), result) // where it is cancelled
	default:
		b.lost, b.since, b.readAt = true, c.now, c.now
	}
}

// findBrokerStop looks for a stop order nobody knows the outcome of. After three
// good reads without it our own stop goes on alone, but no other order is sent to
// the broker: when both were there, the second would turn the position. The order
// is looked for a while longer, and the trader is told to do the same.
func (c *core) findBrokerStop(a *contract, b *brokerStop) {
	if b.reading || c.now.Before(b.readAt) {
		return
	}
	b.reading = true
	c.read("order book", 8*time.Second, func(ctx context.Context) func() {
		book := c.gw.OrderBook(ctx)
		return func() { c.lookForBrokerStop(a, b, book) }
	}, func() { c.lookForBrokerStop(a, b, trade.OrderBook{}) })
}

func (c *core) lookForBrokerStop(a *contract, b *brokerStop, book trade.OrderBook) {
	b.reading, b.readAt = false, c.now.Add(time.Second)
	if a.atBroker != b && a.doubted != b || book.Err != nil || book.At.IsZero() || book.Mode != a.mode {
		return
	}
	index := slices.IndexFunc(book.Orders, func(row trade.Order) bool {
		return row.Ref == a.ref() && row.Side == b.side && row.Quantity.Equal(b.stop.Quantity) &&
			!row.Status.Ended() && !slices.Contains(b.seenIDs, row.ID) && c.byID[orderKey{a.mode, row.ID}] == nil
	})
	if index >= 0 {
		late := a.doubted == b
		a.atBroker, a.doubted = b, nil
		c.brokerStopPlaced(a, b, book.Orders[index].ID)
		if late && !c.quitting {
			c.releaseBroker(a) // ours has been at work since
		}
		return
	}
	b.unseen++
	switch waited := c.now.Sub(b.since); {
	case a.doubted == b && waited >= ghostFor:
		a.doubted = nil
		c.say("%s: no stop order was placed at the broker", c.name(a.ref()))
		c.save(a.mode)
	case a.doubted == b:
		b.readAt = c.now.Add(brokerPoll)
	case b.unseen >= missingReads && waited >= restWithin:
		a.atBroker, a.doubted = nil, b
		c.warn("%s: no telling whether the broker took the stop order. The stop of this terminal goes on", c.name(a.ref()))
		c.save(a.mode)
	}
}

func (c *core) brokerStopPlaced(a *contract, b *brokerStop, id string) {
	b.lost, b.unseen = false, 0
	b.stop.OrderID, b.since, b.readAt = id, c.now, c.now.Add(firstPoll)
	c.noteOrder(a.mode, trade.Order{ID: id, Ref: a.ref()})
	if a.stop != nil {
		// From now on there are two stops, and only one may act.
		stop, saved := *a.stop, b.stop
		stop.Broker = &saved
		a.stop = &stop
	}
	c.save(a.mode)
}

// brokerRefused goes back to our own stop, and tries a stop-limit order when the
// broker did not take the first kind.
func (c *core) brokerRefused(a *contract, b *brokerStop, why string) {
	if a.atBroker == b {
		a.atBroker = nil
	}
	if !b.limited && !b.releasing && a.exit == nil && a.stop != nil && c.quitting {
		c.warn("%s: the broker did not take the stop order%s. Trying a stop-limit order", c.name(a.ref()), because(why))
		c.leaveStop(a, true)
		return
	}
	c.warn("%s: no stop order was left at the broker%s", c.name(a.ref()), because(why))
	c.save(a.mode)
}
