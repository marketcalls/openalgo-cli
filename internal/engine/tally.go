package engine

import (
	"fmt"
	"runtime/debug"
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// This file counts what was won and lost here on one trading day, from the orders of this
// program and their prices. The figure of the server is not used: brokers mean different
// things by it. The rules are in docs/specs/2026-12-27-loss-limit-design.md.

const (
	// markEvery is how often the last price of an open position is written to disk.
	markEvery = time.Minute
	// markOld is the age from which the last price of a day is only roughly the one the
	// next day counts from.
	markOld = 5 * time.Minute
	// hoursWait is how long a new day waits for the market hours. Without them a session
	// across midnight would look over at midnight.
	hoursWait = 2 * time.Minute
	// clockWait is how long a clock that says an earlier day than the count may be wrong. A
	// computer often starts with a wrong one and puts it right a moment later.
	clockWait = 10 * time.Minute
	// valueWait is how long the value of a point may take to be reported with a position.
	valueWait = 10 * time.Second
	// priceLate is how long a loss waits for a price that the trade book can still name.
	priceLate = 5 * time.Second
	// nameLate is the same for an order whose answer was lost, until the order book names it.
	nameLate = 10 * time.Second
)

// tally is one trading day in one mode, and the loss limit on it.
type tally struct {
	date  market.Date
	clock string // the exchange whose date it is, or "" before anything was traded
	until time.Time
	due   time.Time // since when the next day seems to have begun, or zero
	early time.Time // since when the clock says a day before this one, or zero
	rows  []*tallyRow
	limit *lossLimit
	// failed is true when the count itself broke, so that the loss is not known.
	failed bool
}

// tallyRow is one contract. net is always what is open here of the contract, which proves
// that nothing was forgotten and nothing counted twice.
type tallyRow struct {
	key      market.Key
	net      decimal.Decimal
	cash     decimal.Decimal // paid and received, without the bookings
	value    decimal.Decimal // the money of a point, or zero while not known
	currency string
	rough    bool      // a price in cash is no fill price
	coarse   bool      // prices read by REST are of no use, because they are rounded
	since    time.Time // when the row was made
	bookings []*booking
	// over is what closes have filled beyond what was known to be open here, while an entry
	// was still on its way: the entry, or a part of it, was closed before it was counted.
	over []*booking
	away departed

	mark   decimal.Decimal // the last price
	markAt time.Time
	saved  decimal.Decimal // the mark on disk
	seen   bool            // the mark is a price of this run
}

// booking is a quantity whose price can still change, or that a restart will count again.
type booking struct {
	order    *order // nil when no order explains it
	quantity decimal.Decimal
	price    decimal.Decimal // set when the day before ended at it, whatever the order says
	told     decimal.Decimal // the price that was saved last
}

// departed is a quantity that went without an order, and the price by then. What comes back
// is booked at the same price: a position book can be wrong for a moment.
type departed struct {
	quantity, price decimal.Decimal
	at              time.Time
}

// at returns the price of a booking and whether it is only near the true one. It is zero
// while nobody has named any.
func (r *tallyRow) at(b *booking) (price decimal.Decimal, rough bool) {
	switch o := b.order; {
	case b.price.IsPositive():
		return b.price, true
	case o == nil:
	case o.average.IsPositive():
		return o.average, false
	case o.rough.IsPositive() && !r.coarse:
		return o.rough, true
	default:
		return o.quote, true
	}
	return decimal.Zero, true
}

func (r *tallyRow) ref() market.Ref { return r.key.Ref() }

// paid adds up what was paid and received. known is false while a quantity has no price.
func (r *tallyRow) paid() (cash decimal.Decimal, rough, known bool) {
	cash, rough = r.cash, r.rough || !r.away.quantity.IsZero()
	for _, b := range r.bookings {
		price, near := r.at(b)
		if !price.IsPositive() {
			return cash, true, false
		}
		cash, rough = cash.Sub(b.quantity.Mul(price)), rough || near
	}
	return cash, rough, true
}

func (t *tally) row(key market.Key) *tallyRow {
	for _, r := range t.rows {
		if r.key == key {
			return r
		}
	}
	return nil
}

// counting runs a part of the count. An error in it must not reach the order it is about.
// Without a limit nothing depends on the count, so it is only written down.
func (c *core) counting(mode trade.Mode, run func(t *tally)) {
	if t := c.days[mode]; t != nil && !c.watching() {
		c.guard(t, func() { run(t) })
	}
}

func (c *core) guard(t *tally, run func()) {
	defer func() {
		if problem := recover(); problem != nil {
			t.failed = true
			if t.limit != nil {
				c.broke("the loss of the day", problem)
				return
			}
			c.log.Error("the loss of the day could not be counted", "problem", fmt.Sprint(problem), "stack", string(debug.Stack()))
		}
	}()
	run()
}

// rowOf returns the row of a contract and makes one when there is none.
func (c *core) rowOf(t *tally, a *contract) *tallyRow {
	if r := t.row(a.key); r != nil {
		return r
	}
	if t.clock == "" {
		t.clock = a.key.Exchange
		t.date, t.until = market.DayOf(c.sessions, t.clock, c.now)
	}
	r := &tallyRow{key: a.key, since: c.now}
	c.learnValue(r, a)
	t.rows = append(t.rows, r)
	return r
}

// learnValue notes what money the points of a contract are, as soon as that is known. It
// then holds for everything in the row, also for what was traded before.
func (c *core) learnValue(r *tallyRow, a *contract) {
	if currency := a.in.MoneyIn(); currency != "" {
		r.currency = currency
	}
	if value, known := a.in.PointValue(); known == market.Yes {
		r.value = value
	}
	r.coarse = a.coarse()
}

// bookFill counts a change of what is open here that an order has made, at the price of that
// order. A change beyond what the order has filled is left to level.
func (c *core) bookFill(a *contract, o *order, change decimal.Decimal) {
	fill := o.signedFill()
	own := within(change, fill)
	c.counting(a.mode, func(t *tally) {
		if rest := fill.Sub(own); o.reduces() && !rest.IsZero() && slices.ContainsFunc(a.orders, func(other *order) bool { return !other.reduces() }) {
			r := c.rowOf(t, a)
			r.over = append(r.over, &booking{order: o, quantity: rest})
		}
		if !own.IsZero() {
			c.rowOf(t, a).book(o, own)
		}
		if t.limit != nil && !fill.IsZero() {
			c.wantPrice(a, o)
		}
	})
}

// averageOf returns the price of an order that is the whole position, from the average in the
// position book. Some brokers work what earlier trades of the day made or lost into that. This
// is then taken out again, or it would be counted twice. Which of the two a broker does shows
// in the price at which the order was sent.
func (c *core) averageOf(a *contract, o *order, size decimal.Decimal) decimal.Decimal {
	average, sent := c.bookAverage(a), o.shown
	if t := c.days[a.mode]; t != nil && average.IsPositive() && sent.IsPositive() && !size.IsZero() {
		if made, known := t.row(a.key).madeBefore(o); known {
			if other := average.Add(made.Div(size)); other.Sub(sent).Abs().LessThan(average.Sub(sent).Abs()) {
				return other
			}
		}
	}
	return average
}

// madeBefore returns what the trades before an order have made, in points. It is not known
// while one of them has no price, or when something of them is still open.
func (r *tallyRow) madeBefore(o *order) (made decimal.Decimal, known bool) {
	if r == nil || len(r.over) > 0 || !r.away.quantity.IsZero() {
		return decimal.Zero, false
	}
	made, open := r.cash, r.net
	for _, b := range r.bookings {
		if b.order == o {
			open = open.Sub(b.quantity)
			continue
		}
		price, _ := r.at(b)
		if !price.IsPositive() {
			return decimal.Zero, false
		}
		made = made.Sub(b.quantity.Mul(price))
	}
	return made, open.IsZero()
}

// book adds a quantity that an order has bought or sold.
func (r *tallyRow) book(o *order, quantity decimal.Decimal) {
	r.net = r.net.Add(quantity)
	for _, b := range r.bookings {
		if b.order == o && b.price.IsZero() {
			b.quantity = b.quantity.Add(quantity)
			return
		}
	}
	r.bookings = append(r.bookings, &booking{order: o, quantity: quantity})
}

// namePrice looks for the fill price of an order that got its id only now.
func (c *core) namePrice(o *order) {
	c.counting(o.mode, func(t *tally) {
		if a := c.find(o.mode, o.key); a != nil && t.limit != nil {
			c.wantPrice(a, o)
		}
	})
}

// wantPrice looks for the fill price of an order in the trade book. For an entry that is
// done anyway. A close needs it only for the loss limit.
func (c *core) wantPrice(a *contract, o *order) {
	if o.average.IsPositive() || a.coarse() || slices.Contains(c.pricing, o) {
		return
	}
	o.priceTries, o.priceAt = 0, c.now
	c.pricing = append(c.pricing, o)
}

// level compares every row with what is open here. What no order explains was closed or
// opened by somebody else, or the position book was wrong. This one comparison takes the
// place of telling the count at every spot where that happens.
func (c *core) level() {
	for _, mode := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		c.counting(mode, func(t *tally) {
			for _, a := range c.contracts {
				if a.mode == mode && !a.here.IsZero() {
					c.rowOf(t, a)
				}
			}
			for _, r := range t.rows {
				a, here := c.find(mode, r.key), decimal.Zero
				if a != nil {
					here = a.here
					c.learnValue(r, a)
				}
				c.unexplained(r, here.Sub(r.net))
				c.reviewRow(mode, t, r, a)
			}
		})
	}
}

// unexplained books a change that no order explains at the price now, or what comes back
// at the price it left at.
func (c *core) unexplained(r *tallyRow, change decimal.Decimal) {
	for _, b := range r.over {
		part := within(change, b.quantity)
		if part.IsZero() {
			continue
		}
		r.book(b.order, part)
		b.quantity, change = b.quantity.Sub(part), change.Sub(part)
	}
	r.over = slices.DeleteFunc(r.over, func(b *booking) bool { return b.quantity.IsZero() || c.now.Sub(b.order.endedAt) > ghostFor })
	if change.IsZero() {
		return
	}
	before := r.net
	r.net = before.Add(change)
	if !r.away.quantity.IsZero() && c.now.Sub(r.away.at) > ghostFor {
		r.away, r.rough = departed{}, true // it has gone for good
	}
	if back := within(change, r.away.quantity); !back.IsZero() {
		r.cash, r.away.quantity = r.cash.Sub(back.Mul(r.away.price)), r.away.quantity.Sub(back)
		change = change.Sub(back)
	}
	price, _ := c.priceNow(r, before.IsPositive() || before.IsZero() && r.net.IsPositive())
	switch {
	case change.IsZero():
		return
	case !price.IsPositive():
		r.bookings = append(r.bookings, &booking{quantity: change}) // at the first price there is
		return
	}
	r.cash = r.cash.Sub(change.Mul(price))
	if before.Sign() != -change.Sign() || r.away.quantity.Sign() == change.Sign() {
		r.rough = true
		return
	}
	gone := r.away.quantity.Sub(change)
	r.away = departed{
		quantity: gone, at: c.now,
		price: r.away.quantity.Mul(r.away.price).Sub(change.Mul(price)).Div(gone),
	}
}

// reviewRow keeps the last price of an open row, gives a price to what had none, and adds
// up what nothing can change any more.
func (c *core) reviewRow(mode trade.Mode, t *tally, r *tallyRow, a *contract) {
	price, at := c.priceNow(r, r.net.IsPositive())
	if !r.net.IsZero() && t.due.IsZero() && !at.IsZero() {
		if r.mark, r.markAt, r.seen = price, at, true; !r.mark.Equal(r.saved) {
			c.saveWithin(mode, markEvery)
		}
	}
	r.bookings = slices.DeleteFunc(r.bookings, func(b *booking) bool {
		if b.order == nil {
			if !price.IsPositive() {
				return false
			}
			r.cash, r.rough = r.cash.Sub(b.quantity.Mul(price)), true
			c.saveSoon(mode)
			return true
		}
		now, rough := r.at(b)
		if !now.Equal(b.told) {
			b.told = now
			c.saveSoon(mode)
		}
		if !now.IsPositive() {
			if b.order.quote = price; price.IsPositive() {
				c.saveSoon(mode)
			}
			return false
		}
		if a != nil && slices.Contains(a.booked, b.order) || c.now.Sub(b.order.endedAt) < ghostFor {
			return false
		}
		r.cash, r.rough = r.cash.Sub(b.quantity.Mul(now)), r.rough || rough
		return true
	})
}

// priceNow returns the price an open row counts at, which is the one its stop uses, and
// when that was last known to be current. After a start it is the last one of the run before.
func (c *core) priceNow(r *tallyRow, long bool) (price decimal.Decimal, at time.Time) {
	if p := c.prices[r.ref()]; p != nil {
		rule := market.Lookup(r.key.Exchange).StopPrice
		if price, _ = p.forStop(rule, long); price.IsPositive() {
			return price, p.freshAt(rule, long)
		}
		if p.last.value.IsPositive() {
			return p.last.value, p.last.at
		}
	}
	return r.mark, time.Time{}
}

// ---------------------------------------------------------------------------
// The day
// ---------------------------------------------------------------------------

// turnDays begins the next trading day when it has come. The day of a mode ends also while
// the server is in the other one.
func (c *core) turnDays() {
	for _, mode := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		c.counting(mode, func(t *tally) { c.turnDay(mode, t) })
	}
}

func (c *core) turnDay(mode trade.Mode, t *tally) {
	if t.clock == "" {
		return
	}
	day, until := market.DayOf(c.sessions, t.clock, c.now)
	if !day.Before(t.date) {
		t.early = time.Time{}
	}
	switch {
	case day == t.date:
		t.until, t.due = until, time.Time{}
		return
	case day.Before(t.date):
		// The clock was set back, or is about to be put right: then this is no new day. What
		// was counted stays in both cases, and so does a lock.
		if t.early.IsZero() || c.now.Before(t.early) {
			t.early = c.now
		}
		t.until, t.due = until, time.Time{}
		if c.now.Sub(t.early) >= clockWait {
			t.date = day
			c.save(mode)
		}
		return
	case t.due.IsZero():
		t.due = c.now
	}
	if c.now.Before(t.until) || !c.hoursKnown(t.clock, day) && c.now.Sub(t.due) < hoursWait {
		return
	}
	c.newDay(mode, t, day, until)
}

// hoursKnown reports whether the market hours of a day were read, so that a session that
// began the day before would be known.
func (c *core) hoursKnown(exchange string, day market.Date) bool {
	return market.Lookup(exchange).AlwaysOpen || !c.hoursFor.Before(day) && slices.Contains(c.hoursOf, exchange)
}

// newDay starts to count from zero. What is still open counts from the last price of the
// day before.
func (c *core) newDay(mode trade.Mode, t *tally, day market.Date, until time.Time) {
	limited := t.limit != nil
	t.date, t.until, t.due, t.failed = day, until, time.Time{}, false
	t.rows = slices.DeleteFunc(t.rows, func(r *tallyRow) bool { return r.net.IsZero() })
	for _, r := range t.rows {
		open, a := r.net, c.find(mode, r.key)
		r.rough = !r.seen || c.now.Sub(r.markAt) > markOld && c.marketOf(r.key.Exchange) != market.MarketClosed
		r.cash, r.away, r.over = decimal.Zero, departed{}, nil
		var kept []*booking
		for _, b := range r.bookings {
			if a != nil && b.order != nil && slices.Contains(a.booked, b.order) && r.mark.IsPositive() {
				b.price = r.mark // a restart counts it again
				kept, open = append(kept, b), open.Sub(b.quantity)
			}
		}
		if r.bookings = kept; r.mark.IsPositive() {
			r.cash = open.Mul(r.mark).Neg()
		} else {
			r.bookings = []*booking{{quantity: r.net}}
		}
	}
	c.newDayForLimit(mode, t)
	if t.limit == nil && len(t.rows) == 0 {
		t.date, t.clock, t.until = market.Date{}, "", time.Time{}
	}
	c.log.Info("a new trading day", "mode", mode, "date", day.String(), "limited", limited)
	c.save(mode)
}

// ---------------------------------------------------------------------------
// On disk
// ---------------------------------------------------------------------------

// savedDay returns the day as it is written to disk, or nil when there is nothing to keep.
func (c *core) savedDay(mode trade.Mode) (day *store.Day) {
	t := c.days[mode]
	if t == nil || t.limit == nil && len(t.rows) == 0 {
		return nil
	}
	c.counting(mode, func(t *tally) { day = c.dayToSave(mode, t) })
	if day == nil { // the count is broken, but the limit and a lock are not lost with it
		day = &store.Day{Date: t.date, Clock: t.clock, Limit: t.limit.saved()}
	}
	return day
}

// dayToSave leaves the bookings of some orders out: those the position book has not shown yet
// are saved as orders, and counted again after a start.
func (c *core) dayToSave(mode trade.Mode, t *tally) *store.Day {
	day := &store.Day{Date: t.date, Clock: t.clock}
	for _, r := range t.rows {
		a := c.find(mode, r.key)
		saved := store.DayRow{
			Key: r.key, Net: r.net, Cash: r.cash, Value: r.value, Currency: r.currency,
			Mark: r.mark, MarkAt: r.markAt, Approximate: r.rough || !r.away.quantity.IsZero(),
		}
		for _, b := range r.bookings {
			price, rough := r.at(b)
			if !price.IsPositive() || a != nil && slices.Contains(a.booked, b.order) {
				saved.Net = saved.Net.Sub(b.quantity) // without a price it is booked again at the first one
				continue
			}
			saved.Cash, saved.Approximate = saved.Cash.Sub(b.quantity.Mul(price)), saved.Approximate || rough
		}
		r.saved = r.mark
		day.Rows = append(day.Rows, saved)
	}
	day.Limit = t.limit.saved()
	return day
}

// restoreDay goes on with a saved day.
func (c *core) restoreDay(mode trade.Mode, day *store.Day) {
	if day == nil {
		return
	}
	t := &tally{date: day.Date, clock: day.Clock, limit: restoredLimit(day.Limit)}
	for _, r := range day.Rows {
		t.rows = append(t.rows, &tallyRow{
			key: r.Key, net: r.Net, cash: r.Cash, value: r.Value, currency: r.Currency, rough: r.Approximate,
			mark: r.Mark, markAt: r.MarkAt, saved: r.Mark, since: c.now,
		})
	}
	c.days[mode] = t
}
