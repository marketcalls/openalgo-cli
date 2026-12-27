package engine

import (
	"fmt"
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// This file holds the loss limit of the day: when it is reached, and how it is set, raised
// and removed. It only ever refuses entries. Nothing that closes a position asks it.

const (
	// lockAfter is how long the loss has to stay at the limit with prices that are current.
	// One wrong price must not cost the trader the day. Entries are refused from the first
	// moment.
	lockAfter = 10 * time.Second
	// nearAfter is the same for the word that most of the limit is used.
	nearAfter = time.Second
	// blindFor is how long an open position may be without a price. After it no entry is
	// sent in any contract, because the limit does not work.
	blindFor = 30 * time.Second
	// raiseWait is how long the trader waits before the limit can be raised.
	raiseWait = time.Minute
)

// mostOf is the share of the limit from which the trader is told.
var mostOf = decimal.New(8, -1)

// lossLimit is the most the trader wants to lose here in a day.
type lossLimit struct {
	amount   decimal.Decimal
	currency string
	lockedAt time.Time // when it was reached today, or zero
	loss     decimal.Decimal
	warned   bool // the trader was told today that most of it is used
	ends     bool // it is over with the day

	over, near time.Time // since when the loss has been at the limit, and near it, or zero
}

func restoredLimit(saved *store.LossLimit) *lossLimit {
	if saved == nil {
		return nil
	}
	return &lossLimit{
		amount: saved.Amount, currency: saved.Currency, lockedAt: saved.LockedAt, loss: saved.Loss, warned: saved.Warned, ends: saved.Ends,
	}
}

func (l *lossLimit) saved() *store.LossLimit {
	if l == nil {
		return nil
	}
	return &store.LossLimit{Amount: l.amount, Currency: l.currency, LockedAt: l.lockedAt, Loss: l.loss, Warned: l.warned, Ends: l.ends}
}

func (l *lossLimit) locked() bool { return l != nil && !l.lockedAt.IsZero() }

// raising is the wait before the limit is raised.
type raising struct {
	number  uint64
	mode    trade.Mode
	to      decimal.Decimal
	readyAt time.Time
}

// limited reports whether there is a loss limit in a mode.
func (c *core) limited(mode trade.Mode) bool { return c.days[mode] != nil && c.days[mode].limit != nil }

// locked reports whether the limit of the mode the server is in is reached for today.
func (c *core) locked() bool { return c.limited(c.mode) && c.days[c.mode].limit.locked() }

// reckoning is the loss of the day in one currency, with what is not certain about it.
type reckoning struct {
	loss    decimal.Decimal // below zero is a profit; the last known price stands in for one that is missing
	rough   bool
	open    bool         // a position is in it, so it goes with the prices
	waits   bool         // a book can still name a price
	blind   []market.Ref // open positions without a current price, and quantities without any
	since   time.Time    // since when the first of them has had none
	missing bool         // no price is known at all for one of them, so the loss is not known
	others  []market.Ref // what was traded and cannot be counted in this currency
}

// reckon adds up the day in one currency.
func (c *core) reckon(t *tally, currency string) (sum reckoning) {
	if !t.failed {
		c.guard(t, func() { sum = c.addUp(t, currency) })
	}
	if t.failed {
		return reckoning{missing: true}
	}
	return sum
}

func (c *core) addUp(t *tally, currency string) (sum reckoning) {
	blind := func(r *tallyRow, since time.Time) {
		sum.blind = append(sum.blind, r.ref())
		if sum.since.IsZero() || since.Before(sum.since) {
			sum.since = since
		}
	}
	for _, r := range t.rows {
		if r.currency != currency || !r.value.IsPositive() {
			if !c.valueComes(r) {
				sum.others = append(sum.others, r.ref())
			}
			continue
		}
		cash, rough, known := r.paid()
		sum.rough = sum.rough || rough
		sum.waits = sum.waits || slices.ContainsFunc(r.bookings, func(b *booking) bool {
			return b.order != nil && c.priceComes(r, b)
		})
		if !known {
			sum.missing = true
			blind(r, r.since)
			continue
		}
		if !r.net.IsZero() {
			sum.open = true
			price, at := c.priceNow(r, r.net.IsPositive())
			if !price.IsPositive() {
				sum.missing = true
			}
			if c.marketOf(r.key.Exchange) != market.MarketClosed && c.now.Sub(at) > staleAfter || !price.IsPositive() {
				if p := c.prices[r.ref()]; p != nil {
					at = later(at, p.from)
				}
				blind(r, at)
			}
			cash = cash.Add(r.net.Mul(price))
		}
		sum.loss = sum.loss.Sub(cash.Mul(r.value))
	}
	return sum
}

// priceComes reports whether the books can still name the price of an order that counts at a
// guess: the trade book of one with an id, and the order book of one whose answer was lost.
func (c *core) priceComes(r *tallyRow, b *booking) bool {
	o, passed := b.order, c.now.Sub(b.order.endedAt)
	switch {
	case o.average.IsPositive():
		return false
	case slices.Contains(c.pricing, o):
		return passed < priceLate
	}
	_, rough := r.at(b)
	return rough && !r.coarse && o.rough.IsZero() && c.unnamed(o) && passed < nameLate
}

// valueComes reports whether the server can still say what a point of the contract is
// worth. It does so with the position, a moment after the first entry.
func (c *core) valueComes(r *tallyRow) bool {
	in := c.instrument(r.ref())
	_, known := in.PointValue()
	return !r.value.IsPositive() && (known == market.Unknown || pending(in)) && c.now.Sub(r.since) < valueWait
}

// blindFor reports whether an open position has been without a price for too long to rely
// on the limit.
func (r reckoning) blindFor(now time.Time) bool {
	return len(r.blind) > 0 && now.Sub(r.since) >= blindFor
}

// limitWhy returns why the loss limit allows no entry now, or "". It is asked for entries
// only, and for the entry of a reverse. It works the loss out from the prices of this moment.
func (c *core) limitWhy() string {
	if !c.limited(c.mode) {
		return ""
	}
	t := c.days[c.mode]
	if t.limit.locked() {
		return "the loss limit of the day is reached"
	}
	sum := c.reckon(t, t.limit.currency)
	switch {
	case t.failed:
		return "the loss of the day could not be counted, so the loss limit does not work. Start openalgo scalp again"
	case sum.loss.GreaterThanOrEqual(t.limit.amount):
		return "the loss limit of the day may be reached, checking"
	}
	return c.blindWhy(sum)
}

func (c *core) blindWhy(sum reckoning) string {
	if !sum.blindFor(c.now) {
		return ""
	}
	return "there is no price for " + c.name(sum.blind[0]) + ", so the loss limit does not work"
}

// limitBlocks returns why scalping cannot be turned on because of the loss limit, or "".
func (c *core) limitBlocks() string {
	switch t := c.days[c.mode]; {
	case !c.limited(c.mode):
		return ""
	case t.limit.locked():
		return "loss limit reached, locked to " + c.dayEnds(t)
	case t.failed:
		return c.limitWhy()
	default:
		return c.blindWhy(c.reckon(t, t.limit.currency))
	}
}

// dayEnds writes when the day is over, at the exchange. The zone is named when it is not
// the one of this computer.
func (c *core) dayEnds(t *tally) string { return DayEnd(t.until, t.clock, c.now.Location()) }

// DayEnd writes when a trading day is over in the time of its exchange. The zone is named
// when it is not that of the computer.
func DayEnd(until time.Time, exchange string, here *time.Location) string {
	there := until.In(market.Lookup(exchange).Location)
	_, offset := there.Zone()
	if _, own := until.In(here).Zone(); own != offset {
		return there.Format("2 Jan 15:04 MST")
	}
	return there.Format("2 Jan 15:04")
}

// watchLimit locks the entries for the day once the limit is reached for certain.
func (c *core) watchLimit() {
	if c.mode == trade.ModeUnknown || c.suspect {
		return
	}
	c.counting(c.mode, func(t *tally) {
		l := t.limit
		if l == nil || l.locked() || t.failed {
			return
		}
		sum := c.reckon(t, l.currency)
		stays := func(since *time.Time, amount decimal.Decimal, wait time.Duration) bool {
			switch {
			case sum.loss.LessThan(amount), len(sum.blind) > 0 && c.now.Sub(sum.since) > 2*staleAfter:
				*since = time.Time{}
				return false
			case len(sum.blind) > 0:
				return false // a book that stands still is read again when it is this old
			case since.IsZero():
				*since = c.now
			}
			return !sum.waits && (!sum.open || c.now.Sub(*since) >= wait)
		}
		if stays(&l.over, l.amount, lockAfter) {
			c.lock(t, sum.loss)
			return
		}
		if stays(&l.near, l.amount.Mul(mostOf), nearAfter) && !l.warned {
			l.warned = true
			c.warn("80%% of the loss limit of the day is used")
			c.logLimit("most of the loss limit is used", t, sum.loss)
			c.save(c.mode)
		}
	})
}

// lock ends the entries of the day. It closes nothing: a close at a bad moment can cost more
// than it saves, and the stops are there for that.
func (c *core) lock(t *tally, loss decimal.Decimal) {
	t.limit.lockedAt, t.limit.loss, t.limit.warned = c.now, loss, true
	c.raising = nil
	c.save(c.mode)
	c.warn("the loss limit of the day is reached: no entry is sent until %s, positions stay open", c.dayEnds(t))
	c.logLimit("loss limit reached", t, loss)
	c.turnOff(OffLossLimit, "the loss limit of the day is reached")
}

// newDayForLimit lets a limit count from zero again, or ends one that was removed.
func (c *core) newDayForLimit(mode trade.Mode, t *tally) {
	if c.raising != nil && c.raising.mode == mode {
		c.raising = nil
	}
	l := t.limit
	switch {
	case l == nil:
		return
	case l.ends:
		t.limit = nil
		c.say("there is no loss limit any more")
		return
	}
	t.limit = &lossLimit{amount: l.amount, currency: l.currency}
	c.say("a new day: the loss limit counts from zero again")
	if l.locked() && c.off == OffLossLimit && mode == c.mode {
		c.offText = "the loss limit was reached the day before"
	}
}

// logLimit writes amounts to the log and not into the messages, so that the screen never
// shows more than the trader wants to see there.
func (c *core) logLimit(what string, t *tally, loss decimal.Decimal, more ...any) {
	c.log.Info(what, append([]any{"mode", c.mode, "currency", t.limit.currency, "amount", t.limit.amount, "loss", loss}, more...)...)
}

// ---------------------------------------------------------------------------
// Setting it
// ---------------------------------------------------------------------------

// shown returns the first contract on screen, or false when there is none.
func (c *core) shown() (market.Instrument, bool) {
	for _, ref := range c.setup.panels() {
		if ref.Symbol != "" {
			return c.instrument(ref), true
		}
	}
	return market.Instrument{}, false
}

// limitUnset returns why no limit can be set now, or "". The first one is in the currency of
// the contract on screen.
func (c *core) limitUnset() string {
	switch {
	case c.watching():
		return "the other terminal keeps the loss limit, set it there"
	case c.mode == trade.ModeUnknown || c.suspect:
		return "the server has not said for certain whether it is live or in sandbox mode"
	case c.damaged[c.mode] != nil:
		return "the saved state cannot be read or written, so a limit would not last"
	case c.limited(c.mode):
		return ""
	}
	in, ok := c.shown()
	_, known := in.PointValue()
	switch {
	case !ok:
		return "open a symbol first, the amount is in its currency"
	case pending(in):
		return c.name(in.Ref) + " is still being looked up"
	case known == market.No:
		return "the loss in " + c.name(in.Ref) + " cannot be counted in money, so a limit would not protect you here"
	case in.MoneyIn() == "":
		return "nobody says in which currency the loss in " + c.name(in.Ref) + " is, so an amount would mean nothing"
	}
	return ""
}

// setLimit sets the loss limit or lowers it. Raising it takes longer, see raiseLimit.
func (c *core) setLimit(cmd SetLimit) {
	refuse := func(why string) { c.warn("the loss limit stays as it is: %s", why) }
	if why := c.limitUnset(); why != "" {
		refuse(why)
		return
	}
	t := c.days[c.mode]
	currency, _ := c.limitCurrency()
	switch {
	case !cmd.Amount.IsPositive():
		refuse("type an amount above zero")
		return
	case cmd.Currency != currency:
		refuse("the screen had just changed, look and try again")
		return
	case t.limit != nil && cmd.Amount.GreaterThan(t.limit.amount):
		refuse("it can only be raised with scalping off and after a wait")
		return
	}
	sum := c.reckon(t, currency)
	reached := sum.loss.GreaterThanOrEqual(cmd.Amount)
	if reached && !cmd.LockNow && !t.limit.locked() {
		refuse("you have lost that much today already")
		return
	}
	what := "a loss limit of the day is set"
	if t.limit == nil {
		in, _ := c.shown()
		t.limit = &lossLimit{currency: currency}
		t.clock = in.Exchange
		t.date, t.until = market.DayOf(c.sessions, t.clock, c.now)
		t.due = time.Time{}
	} else if cmd.Amount.LessThan(t.limit.amount) {
		what = "the loss limit is lower now"
		t.limit.warned = false
	} else if !t.limit.ends {
		what = "the loss limit stays as it is"
	}
	t.limit.amount, t.limit.ends, t.limit.near = cmd.Amount, false, time.Time{}
	c.raising = nil
	c.say("%s", what)
	c.logLimit("loss limit set", t, sum.loss)
	c.save(c.mode)
	if reached && !t.limit.locked() {
		c.lock(t, sum.loss)
	}
}

// limitCurrency returns the currency the limit is in, or that a new one would be in.
func (c *core) limitCurrency() (currency string, ok bool) {
	if c.limited(c.mode) {
		return c.days[c.mode].limit.currency, true
	}
	in, ok := c.shown()
	return in.MoneyIn(), ok
}

// raiseLimit begins the wait before a higher limit, or ends it when the time is over. It is
// the only way out of a lock, so it takes as long as it takes to think again.
func (c *core) raiseLimit(cmd RaiseLimit) {
	refuse := func(why string) {
		c.raising = nil
		c.warn("the loss limit stays as it is: %s", why)
	}
	t, wait := c.days[c.mode], c.raising
	why := c.limitUnset()
	if why == "" && t.limit == nil {
		why = "there is none to raise"
	}
	if why != "" {
		refuse(why)
		return
	}
	sum := c.reckon(t, t.limit.currency)
	switch {
	case c.on || c.turning != nil:
		refuse("scalping is on, press Esc first to raise it")
	case !cmd.Amount.GreaterThan(t.limit.amount):
		refuse("the amount is not above " + t.limit.amount.String())
	case t.failed || sum.missing || len(sum.blind) > 0:
		refuse("the loss of the day is not known at the moment")
	case !cmd.Amount.GreaterThan(sum.loss):
		refuse("you have lost that much today already")
	case cmd.Wait == 0:
		c.raiseCount++
		c.raising = &raising{number: c.raiseCount, mode: c.mode, to: cmd.Amount, readyAt: c.now.Add(raiseWait)}
		c.urgent = true
	case wait == nil || wait.number != cmd.Wait || !wait.to.Equal(cmd.Amount):
		refuse("the wait to raise it has started again")
	case c.now.Before(wait.readyAt):
		c.warn("the loss limit is not raised yet: the wait is not over")
	default:
		c.raise(t, cmd.Amount, sum.loss)
	}
}

func (c *core) raise(t *tally, to, loss decimal.Decimal) {
	was := t.limit
	t.limit = &lossLimit{amount: to, currency: was.currency}
	c.raising = nil
	c.warn("you raised the loss limit of the day")
	c.log.Warn("loss limit raised", "mode", c.mode, "currency", was.currency, "from", was.amount, "to", to, "loss", loss, "locked", was.locked())
	c.save(c.mode)
}

// dropRaise ends the wait to raise the limit.
func (c *core) dropRaise() {
	if c.raising != nil {
		c.raising, c.urgent = nil, true
	}
}

// removeLimit ends the loss limit: at once while nothing was traded here today, and else with
// the day.
func (c *core) removeLimit() {
	if why := c.limitUnset(); why != "" {
		c.warn("the loss limit stays as it is: %s", why)
		return
	}
	t := c.days[c.mode]
	if t.limit == nil {
		c.say("there is no loss limit")
		return
	}
	c.raising = nil
	if len(t.rows) > 0 || t.limit.locked() {
		t.limit.ends = true
		c.say("the loss limit ends when the next day begins")
	} else {
		t.limit = nil
		t.date, t.clock, t.until = market.Date{}, "", time.Time{}
		c.say("there is no loss limit any more")
	}
	c.log.Info("loss limit removed", "mode", c.mode, "at_once", t.limit == nil)
	c.save(c.mode)
}

// ---------------------------------------------------------------------------
// What the screen shows
// ---------------------------------------------------------------------------

// limitSnapshot returns the limit of the mode the server is in, and the loss of the day also
// while there is none.
func (c *core) limitSnapshot() Limit {
	out := Limit{Unset: c.limitUnset()}
	t := c.days[c.mode]
	if t == nil || c.watching() || t.limit == nil && (c.suspect || c.damaged[c.mode] != nil) {
		return out
	}
	var ok bool
	if out.Currency, ok = c.limitCurrency(); !ok {
		return out
	}
	sum := c.reckon(t, out.Currency)
	out.Loss = decimal.NullDecimal{Decimal: sum.loss, Valid: !sum.missing && !t.failed}
	out.Approximate = sum.rough || len(sum.blind) > 0
	if len(sum.blind) > 0 {
		out.NoPrice = c.name(sum.blind[0])
	}
	if out.Clock, out.Until = t.clock, t.until; t.limit == nil {
		in, _ := c.shown()
		out.Clock = in.Exchange
		_, out.Until = market.DayOf(c.sessions, out.Clock, c.now)
		return out
	}
	l := t.limit
	out.Amount, out.Ends, out.NotCounted = l.amount, l.ends, c.notCounted(sum, l.currency)
	out.Traded = len(t.rows) > 0
	switch {
	case l.locked():
		out.State, out.Loss = LimitLocked, decimal.NewNullDecimal(decimal.Max(l.loss, sum.loss))
	case t.failed || sum.missing:
		out.State = LimitNotWorking
	case sum.loss.GreaterThanOrEqual(l.amount):
		out.State = LimitChecking
	case len(sum.blind) > 0:
		out.State = LimitNotWorking
	case sum.loss.GreaterThanOrEqual(l.amount.Mul(mostOf)):
		out.State = LimitNear
	default:
		out.State = LimitCounting
	}
	if r := c.raising; r != nil && r.mode == c.mode {
		out.Raising = &Raising{Number: r.number, To: r.to, ReadyAt: r.readyAt}
	}
	return out
}

// notCounted lists what is on screen or was traded today and does not count, since its loss
// is in another currency or cannot be told in money.
func (c *core) notCounted(sum reckoning, currency string) []market.Ref {
	out := slices.Clone(sum.others)
	for _, ref := range c.setup.panels() {
		if ref.Symbol == "" || slices.Contains(out, ref) {
			continue
		}
		in := c.instrument(ref)
		if _, known := in.PointValue(); !pending(in) && (known == market.No || in.MoneyIn() != currency) {
			out = append(out, ref)
		}
	}
	return out
}

// limitAlarm says that the limit is reached while something is still open here.
func (c *core) limitAlarm(raise raiser) {
	if !c.locked() || c.suspect || c.watching() {
		return
	}
	var open []*contract
	for _, a := range c.contracts {
		if a.mode == c.mode && !a.here.IsZero() {
			open = append(open, a)
		}
	}
	if len(open) == 0 {
		return
	}
	what := fmt.Sprintf("%d positions are", len(open))
	if len(open) == 1 {
		what = signed(open[0].here) + " " + c.name(open[0].ref()) + " is"
	}
	raise(AlarmLossLimit, c.mode, keyOfNothing, "LOSS LIMIT REACHED",
		"What you lost in this scalper today has reached your limit. No entry is sent until %s. This closes nothing: %s still open and the loss can grow. x closes the selected position, F6 closes every position opened here.",
		c.dayEnds(c.days[c.mode]), what)
}

func signed(quantity decimal.Decimal) string {
	if quantity.IsPositive() {
		return "+" + quantity.String()
	}
	return quantity.String()
}
