package engine

import (
	"errors"
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// trailSave is how often a trailing stop is written to disk at most.
const trailSave = time.Second

// givenUp marks a saved entry that nobody looks for any more. It is still
// recognized when it appears after all.
const givenUp store.Purpose = "given_up"

// save writes the state of a mode to disk and returns the write,
// so that an order can wait for it. It returns nil when nothing can be written.
func (c *core) save(mode trade.Mode) *save {
	if c.watching() || mode == trade.ModeUnknown || errors.As(c.damaged[mode], new(*store.DamagedError)) {
		return nil
	}
	delete(c.saveAt, mode)
	state := c.state(mode)
	s := newSave(mode, func() error { return c.disk.Save(state) }, func(err error) { c.saved(mode, err) })
	c.out.saves = append(c.out.saves, s)
	return s
}

// saveSoon writes the state within a second, for changes that come with every
// price.
func (c *core) saveSoon(mode trade.Mode) { c.saveWithin(mode, trailSave) }

// saveWithin writes the state after this time at the latest.
func (c *core) saveWithin(mode trade.Mode, wait time.Duration) {
	if at, waiting := c.saveAt[mode]; !waiting || at.After(c.now.Add(wait)) {
		c.saveAt[mode] = c.now.Add(wait)
	}
}

func (c *core) saved(mode trade.Mode, err error) {
	if err != nil {
		c.damaged[mode] = err
		c.log.Error("state not saved", "mode", mode, "error", err)
	} else {
		delete(c.damaged, mode)
	}
	c.urgent = true
}

// saveDue writes what has waited long enough, and tries again after a failure.
func (c *core) saveDue() {
	for mode, at := range c.saveAt {
		if !c.now.Before(at) {
			c.save(mode)
		}
	}
	for mode := range c.damaged {
		c.saveSoon(mode)
	}
}

// state collects what has to survive a restart.
func (c *core) state(mode trade.Mode) store.State {
	state := store.State{Version: store.Version, Mode: mode, SavedAt: c.now, Day: c.savedDay(mode)}
	for _, a := range c.contracts {
		if a.mode != mode {
			continue
		}
		// The size before all of these orders, from which their effect is worked out
		// again after a restart.
		held := decimal.NullDecimal{Decimal: a.base, Valid: a.baseKnown}
		for _, o := range slices.Concat(a.booked, a.orders) {
			if o.phase == phaseEnded && o.orderID == "" && !o.nameless() {
				continue // it never reached the server
			}
			state.Orders = append(state.Orders, store.Order{
				ID: o.id, Ref: a.ref(), Product: o.product, Side: o.side, Quantity: o.quantity,
				Limit: o.limit, Purpose: o.purpose, SentAt: o.sentAt, OrderID: o.orderID, Queued: o.phase == phaseQueued,
				Held: held, SeenIDs: o.seenIDs, Blind: o.blind,
			})
		}
		b := a.atBroker
		if b == nil {
			b = a.doubted
		}
		if b != nil && b.sent && b.stop.OrderID == "" {
			state.Orders = append(state.Orders, store.Order{
				ID: b.id, Ref: a.ref(), Product: a.product, Side: b.side, Quantity: b.stop.Quantity,
				Purpose: store.PurposeBrokerStop, SentAt: b.stop.PlacedAt, Held: held, SeenIDs: b.seenIDs,
			})
		}
		late := len(a.past) > 0 && c.now.Before(a.pastUntil)
		unclaimed := a.unclaimed
		if a.ours.IsZero() && a.stop == nil {
			// What the server shows against our orders, or shows late, may be of one of them.
			unclaimed = unclaimed || a.mayGrow(nil, c.now) || !a.same.size.IsZero() && a.disputed(c.now) && c.mayBeOurs(mode, a.key)
			if !unclaimed && !late {
				continue
			}
		}
		position := store.Position{
			Ref: a.ref(), Product: a.product, Here: a.ours, Entry: a.entry, EntryApproximate: a.approx, Unclaimed: unclaimed,
			BookAverage: a.before, // not compared yet, or the trader has not answered
		}
		if position.BookAverage.IsZero() {
			position.BookAverage = c.bookAverage(a)
		}
		if late {
			position.Past, position.PastUntil = a.past, a.pastUntil
		}
		if until := c.ownUntil(a); c.now.Before(until) {
			position.OwnUntil = until
		}
		if a.stop != nil {
			stop := *a.stop
			position.Stop = &stop
			if stop.Provisional {
				position.Entry, position.EntryApproximate = a.anchor, true
			}
		}
		state.Positions = append(state.Positions, position)
	}
	for _, o := range c.ghosts {
		// After a restart nobody knows which other orders were ours.
		a := c.find(mode, o.key)
		if o.mode != mode || o.reduces() || a == nil {
			continue
		}
		state.Orders = append(state.Orders, store.Order{
			ID: o.id, Ref: o.key.Ref(), Product: o.product, Side: o.side, Quantity: o.quantity,
			Limit: o.limit, Purpose: givenUp, SentAt: o.sentAt, Held: decimal.NullDecimal{Decimal: a.base, Valid: a.baseKnown},
			SeenIDs: slices.Concat(o.seenIDs, c.ownOrders(mode, o.key)), Blind: o.blind,
		})
	}
	return state
}

// restore reads what an earlier run left behind. Nothing is acted on before the
// positions have been read, and a stop that was passed meanwhile asks first.
func (c *core) restore(mode trade.Mode) {
	state, err := c.disk.Load(mode)
	if err != nil {
		c.damaged[mode] = err
		c.log.Error("saved state not read", "mode", mode, "error", err)
		return
	}
	c.restoreDay(mode, state.Day)
	for _, saved := range state.Positions {
		a := c.contract(mode, c.instrument(saved.Ref), saved.Product)
		a.here, a.ours, a.base, a.unclaimed = saved.Here, saved.Here, saved.Here, saved.Unclaimed
		a.past, a.pastUntil, a.ownUntil = saved.Past, saved.PastUntil, saved.OwnUntil
		a.hold = c.now
		a.entry, a.approx, a.anchor = saved.Entry, saved.EntryApproximate, saved.Entry
		a.before = saved.BookAverage
		if saved.Entry.IsPositive() && !saved.Here.IsZero() {
			a.legs = []leg{{quantity: saved.Here.Abs(), price: saved.Entry, approx: saved.EntryApproximate}}
		}
		if saved.Stop == nil {
			continue
		}
		stop := *saved.Stop
		a.stop, a.verify, a.filled = &stop, true, true
		if a.anchor.IsZero() {
			a.anchor = stop.Best
		}
		if stop.Broker != nil {
			a.atBroker = restoredBrokerStop(stop, c.now)
			c.noteOrder(mode, trade.Order{ID: stop.Broker.OrderID, Ref: a.ref()})
		}
		c.say("%s: found a stop from the last session in %s mode, checking the position", c.name(a.ref()), mode)
	}
	for _, saved := range state.Orders {
		a := c.contract(mode, c.instrument(saved.Ref), saved.Product)
		a.hold, a.before = c.now, decimal.Zero // the order can change the price
		if len(a.orders) == 0 && saved.Held.Valid {
			a.base, a.baseKnown = saved.Held.Decimal, true
			// These orders are counted again when they are found.
			a.here = within(a.here, a.base)
			a.ours = a.here
		}
		o := &order{
			id: saved.ID, key: a.key, purpose: saved.Purpose, side: saved.Side, quantity: saved.Quantity,
			limit: saved.Limit, calledOff: saved.Limit.IsPositive(),
			product: saved.Product, mode: mode, restored: true, seenIDs: saved.SeenIDs, blind: saved.Blind, held: a.base, protection: c.standard,
			sentAt: saved.SentAt, repliedAt: c.now, pressedAt: saved.SentAt,
		}
		switch {
		case saved.Purpose == givenUp:
			o.purpose, o.phase, o.final, o.endedAt = store.PurposeEntry, phaseEnded, OrderNotPlaced, saved.SentAt
			c.ghosts = append(c.ghosts, o)
			continue
		case saved.OrderID != "":
			o.phase, o.orderID, o.acceptedAt, o.pollGap, o.pollAt = phaseAccepted, saved.OrderID, c.now, firstPoll, c.now
			c.byID[orderKey{mode, o.orderID}] = o
			if !o.reduces() && a.stop == nil {
				// It was not saved that a stop is owed: there was no price yet to work it out
				// from. An order that is only found now gets it in the same way.
				a.want = &wanted{o.protection, o.side == trade.Buy}
			}
		case saved.Queued:
			o.phase = phaseQueued
		default:
			o.phase = phaseUnknown
		}
		a.orders = append(a.orders, o)
		c.history = append(c.history, o)
		c.say("%s: following the %s order of the last session", c.name(a.ref()), o.side)
	}
}

// instrument returns what is known about an instrument, at least what its symbol
// says.
func (c *core) instrument(ref market.Ref) market.Instrument {
	if l := c.lookups[ref]; l != nil {
		return l.in
	}
	return market.NewInstrument(market.Row{Symbol: ref.Symbol, Exchange: ref.Exchange})
}

// keyOf names the position of a row of the position book.
func keyOf(row trade.Position) market.Key { return market.NewKey(row.Ref, row.Product) }

var keyOfNothing market.Key
