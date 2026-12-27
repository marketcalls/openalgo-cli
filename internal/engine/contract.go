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
	// twoReads is how far apart two reads of the position must be to count as
	// two. The server may answer with the same position book for one second.
	twoReads = 1100 * time.Millisecond
	// bookLate is how long the position book may lag behind an order that has
	// ended before the trader is told.
	bookLate = 5 * time.Second
	// notReportedFor is how long a position may be missing from the book before
	// the trader is asked about its stop.
	notReportedFor = 10 * time.Second
	// restoreFor is how long the stop of a position that was believed closed is
	// kept, in case the server goes on to report the position after all.
	restoreFor = time.Minute
)

// contract is everything known about one position in one mode: its size, the
// orders that may still change it, its stop, and what is being done with it.
//
// The size is worked out like an account book. base is the last size on which
// our own orders and the position book agreed, fills is what orders have filled
// since then, and orders holds those whose effect is not known yet. A read of the
// position book is believed only when it fits.
type contract struct {
	mode    trade.Mode
	key     market.Key
	in      market.Instrument
	product market.Product // the one to send: from the position row, else from the entry

	base      decimal.Decimal
	baseKnown bool
	fills     decimal.Decimal // signed
	orders    []*order        // not ended, or ended with a filled quantity nobody reported
	booked    []*order        // ended and counted in fills, not seen in the position book yet

	// past lists sizes the book may still show for a while. There was no telling
	// whether it already included the last orders: they brought the position back to
	// a size it had before, or it did not list the position at all.
	past      []decimal.Decimal
	pastUntil time.Time

	// ownUntil is until when an order of the last session can still have opened what
	// appears here.
	ownUntil time.Time

	trusted  time.Time // when the trader said to go by what the server shows next, or zero
	settling time.Time // since when an ended order has not been seen in the book, or zero
	reduced  bool      // one of those orders reduced the position
	closed   bool      // one of them was a full close or a stop at the broker, and completed
	touched  time.Time // when an order was last sent or ended; an earlier read proves nothing
	opened   time.Time // when its first entry filled

	seen    decimal.NullDecimal // the quantity in the newest read that reported one
	average decimal.Decimal     // the average price in that read
	before  decimal.Decimal     // the same from before a time in which nobody here watched, until it is compared, or zero
	readAt  time.Time
	seenBy  time.Time // when that read was sent
	readBy  time.Time // when the newest good read was sent
	missing time.Time // since when good reads have not mentioned the position, or zero
	failed  bool      // the newest read failed
	same    sighting  // the current run of equal reads
	hold    time.Time // nothing is sent before a good read made after this, or zero

	here   decimal.Decimal // the signed part opened by this program
	ours   decimal.Decimal // the same part of base, before the orders above
	legs   []leg
	entry  decimal.Decimal // the average entry price, or zero
	approx bool

	want      *wanted // the stop to set up as soon as there is a price
	stop      *store.Stop
	anchor    decimal.Decimal // the price the stop was worked out from
	filled    bool            // the position is known to exist, so its best price counts
	shared    bool            // the trader was told that the stop covers more than what was opened here
	verify    bool            // the price may have passed the stop while nobody watched
	passed    hit             // the level it had passed by then
	keep      bool            // the trader decided to keep the stop of a missing position
	atBroker  *brokerStop
	unclaimed bool        // it appeared unexplained, although an order of ours may have opened it
	puzzle    *order      // the wallet has had more since this order than the orders explain, or nil
	puzzled   time.Time   // since when that has been so
	doubted   *brokerStop // a stop order that may be at the broker although nobody can find it

	unseen []decimal.Decimal // sales of a coin that the wallet has not shown yet
	peak   decimal.Decimal   // the most it has shown since before the first of them
	listed bool              // the server listed the wallet before the first of them, so peak is known

	dropped  []*dropped // what may still turn out to be there, the newest last
	vanished vanished   // the last position opened here that was taken for closed without an order that did it

	waiting    []*press
	exit       *exit
	closeAfter time.Time // no full close before this: the server's position book can be old
}

// wanted is the protection of an entry that has no stop yet.
type wanted struct {
	market.Protection
	long bool
}

// vanished is a position that was taken for closed although no order explained it.
type vanished struct {
	long bool
	at   time.Time
}

// dropped is what a position had when it was believed closed although our own
// orders did not close it, or what a limit entry may have opened although neither
// its status nor a book said so. A server that answers with an old or an empty book
// for a moment must not cost the trader the stop.
type dropped struct {
	stop *store.Stop
	want market.Protection // what to set up when stop is nil
	long bool
	here decimal.Decimal // the signed part that was, or would be, opened here
	at   time.Time
	// entry is the limit entry, or nil. What it opened comes on top of what is held.
	entry *order
	told  bool // the trader was told that nobody can say what the entry bought
	// looked is set once the wallet of a coin could be compared with the orders. Until then
	// it is not known whether the entry bought more, however long that takes.
	looked bool
}

// drop keeps what may still turn out to be there, and forgets what is too old for that.
func (a *contract) drop(d *dropped) {
	a.dropped = append(slices.DeleteFunc(a.dropped, func(old *dropped) bool { return d.at.Sub(old.at) > restoreFor && !a.open(old) }), d)
}

// mayAppear reports whether something may still turn out to be there.
func (a *contract) mayAppear(now time.Time) bool {
	return slices.ContainsFunc(a.dropped, func(d *dropped) bool { return now.Sub(d.at) <= restoreFor || a.open(d) })
}

// open reports whether a cancelled limit entry may have bought more of a coin than was
// counted, and the wallet has not answered that yet.
func (a *contract) open(d *dropped) bool {
	return a.spot() && d.entry != nil && !d.here.IsZero() && !d.looked
}

// doubts lists the limit entries that may have filled more than was seen so far, the oldest
// first.
func (a *contract) doubts(now time.Time) []*dropped {
	return slices.DeleteFunc(slices.Clone(a.dropped), func(d *dropped) bool {
		return d.entry == nil || d.here.IsZero() || now.Sub(d.at) > restoreFor
	})
}

// sighting is a run of reads that all showed the same.
type sighting struct {
	size     decimal.Decimal
	reported bool
	first    time.Time // when the first of them arrived, or zero when there is none
	last     time.Time // when the newest of them was sent
}

// add takes in one read and reports whether two reads far enough apart now agree.
func (s *sighting) add(size decimal.Decimal, reported bool, sent, at time.Time) bool {
	if s.first.IsZero() || s.reported != reported || !s.size.Equal(size) {
		*s = sighting{size: size, reported: reported, first: at}
	}
	s.last = sent
	return sent.Sub(s.first) > twoReads
}

// leg is one part of a position with its own entry price.
type leg struct {
	order    *order // nil for what was there before
	quantity decimal.Decimal
	price    decimal.Decimal // zero while not known
	approx   bool
}

func (a *contract) ref() market.Ref { return a.key.Ref() }

// spot reports whether this is a coin bought outright. Its position row is a
// wallet balance, so only our own fills count.
func (a *contract) spot() bool { return a.in.Kind == market.KindSpot }

// flying returns the orders that have not ended.
func (a *contract) flying() []*order {
	var out []*order
	for _, o := range a.orders {
		if o.phase != phaseEnded {
			out = append(out, o)
		}
	}
	return out
}

// against reports whether an order works against the position. An entry never
// does when it is sent, but one that was given up or landed in the wrong mode can.
func (a *contract) against(o *order) bool {
	held := a.held()
	return !held.IsZero() && o.side == trade.ClosingSide(held)
}

// opposed reports whether an order has filled on the other side that the book has
// not confirmed yet. One of the two then made the position smaller, even if there
// seemed to be none when they ended.
func (a *contract) opposed(o *order) bool {
	return slices.ContainsFunc(a.booked, func(other *order) bool {
		return other.side != o.side && !other.signedFill().IsZero()
	})
}

// point is the size with everything counted that is known to have filled.
func (a *contract) point() decimal.Decimal {
	size := a.base.Add(a.fills)
	for _, o := range a.orders {
		size = size.Add(o.signedFill())
	}
	return size
}

// span returns the smallest and the largest size the position can have, given
// what the orders whose effect is not known may still do.
func (a *contract) span() (low, high decimal.Decimal) {
	low, high = a.point(), a.point()
	full := false
	for _, o := range a.orders {
		switch rest := o.rest(); {
		case o.full():
			full = true
		case rest.IsPositive():
			high = high.Add(rest)
		default:
			low = low.Add(rest)
		}
	}
	if full {
		low, high = decimal.Min(low, decimal.Zero), decimal.Max(high, decimal.Zero)
	}
	return low, high
}

// adds reports whether an order on this side can only add to the position, or open one.
func (a *contract) adds(side trade.Side) bool {
	low, high := a.span()
	if side == trade.Sell {
		return !high.IsPositive()
	}
	return !low.IsNegative()
}

// possible reports whether the position can have this size without anybody else
// having traded.
func (a *contract) possible(size decimal.Decimal) bool {
	low, high := a.span()
	fits := size.GreaterThanOrEqual(low) && size.LessThanOrEqual(high)
	return !a.baseKnown || fits && (!size.IsZero() || !a.behind())
}

// held returns the size to act on: what the book shows when that is possible,
// and otherwise what the orders say.
func (a *contract) held() decimal.Decimal {
	if !a.seen.Valid || a.spot() {
		return a.point()
	}
	if a.possible(a.seen.Decimal) {
		return a.seen.Decimal
	}
	return a.point()
}

// settled reports whether nothing is in flight and the position book agrees with
// our orders.
func (a *contract) settled() bool {
	return a.baseKnown && len(a.orders) == 0 && a.settling.IsZero()
}

// fillsKnown reports whether every ended order said how much of it filled.
func (a *contract) fillsKnown() bool {
	return !slices.ContainsFunc(a.orders, func(o *order) bool { return o.phase == phaseEnded })
}

// behind reports whether an entry has filled that the book has not shown yet. A
// flat read then says that the book is late, not that the position is closed.
func (a *contract) behind() bool {
	return !a.point().IsZero() && slices.ContainsFunc(slices.Concat(a.booked, a.orders), func(o *order) bool {
		return o.phase == phaseEnded && o.entered() && !o.inBook
	})
}

// shows notes which filled entries a size in the position book includes. After a
// close that is not certain: an old size can be larger than the new one. It says nothing
// about an order of which nobody knows yet that it has filled.
func (a *contract) shows(size decimal.Decimal) {
	total := a.base
	for _, o := range slices.Concat(a.booked, a.orders) {
		if o.phase != phaseEnded || o.signedFill().IsZero() {
			continue
		}
		total = total.Add(o.signedFill())
		if !a.reduced && size.Sign() == total.Sign() && size.Abs().GreaterThanOrEqual(total.Abs()) {
			o.inBook = true
		}
	}
}

// mayRepeat notes the sizes the book may still show although it is taken to
// agree with our orders: those the position went through after it first had this
// size, or all of them when the book did not report the position at all or had
// shown this size before an order made the position smaller.
func (a *contract) mayRepeat(size decimal.Decimal, reported bool, at time.Time) {
	past := a.between(size, reported)
	for _, o := range a.booked {
		if o.reduces() && !o.signedFill().IsZero() && !size.IsZero() && slices.ContainsFunc(o.shows, size.Equal) {
			past = append(past, a.between(size, false)...)
		}
	}
	if len(past) > 0 {
		a.past, a.pastUntil = past, at.Add(notReportedFor)
	}
}

// between lists the other sizes the book can still show when it shows this one,
// or any when it does not report the position. Orders reach the book in any
// order and in parts, so what it shows can be the sum of some of them.
func (a *contract) between(size decimal.Decimal, reported bool) []decimal.Decimal {
	base := a.base
	var fills []decimal.Decimal
	for _, o := range a.booked {
		if fill := o.signedFill(); !fill.IsZero() {
			fills = append(fills, fill)
		}
	}
	for len(fills) > maxTogether {
		base, fills = base.Add(fills[0]), fills[1:]
	}
	working := a.point().Sub(a.base).Sub(a.fills) // orders at work may be in it or not
	var sizes []decimal.Decimal
	for _, start := range []decimal.Decimal{base, base.Add(working)} {
		sums := []decimal.Decimal{start} // of the orders in the bits of the index
		for _, fill := range fills {
			for _, sum := range slices.Clone(sums) {
				sums = append(sums, sum.Add(fill))
			}
		}
		possible := make([]bool, len(sums))
		for shown, sum := range sums {
			possible[shown] = possible[shown] || !reported || size.Equal(sum)
			for i, fill := range fills {
				if next := shown | 1<<i; next != shown && onTheWay(sum, size, sum.Add(fill)) {
					possible[next] = true
				}
			}
		}
		for later, sum := range sums {
			if !size.Equal(sum) && slices.ContainsFunc(subsets(later), func(shown int) bool { return possible[shown] }) {
				sizes = append(sizes, sum)
			}
		}
	}
	return sizes
}

// beyond reports whether a size lies outside everything the book can show on the
// way from the size before our orders to the one after them.
func (a *contract) beyond(size decimal.Decimal) bool {
	low, high := a.base, a.base
	for _, o := range a.booked {
		if fill := o.signedFill(); fill.IsPositive() {
			high = high.Add(fill)
		} else {
			low = low.Add(fill)
		}
	}
	return size.LessThan(low) || size.GreaterThan(high)
}

// maxTogether is how many orders are told apart in between.
const maxTogether = 5

// subsets lists the sets of bits that are part of this one.
func subsets(set int) []int {
	all := []int{0}
	for part := set; part > 0; part = (part - 1) & set {
		all = append(all, part)
	}
	return all
}

// onTheWay reports whether a size lies between two others, but is not the first.
func onTheWay(from, size, to decimal.Decimal) bool {
	return !size.Equal(from) && within(size.Sub(from), to.Sub(from)).Equal(size.Sub(from))
}

// outdated reports whether a size can be one from before an order that has
// changed the position. The book may be late then, and it says nothing about
// orders that did not report what they filled.
func (a *contract) outdated(size decimal.Decimal, now time.Time) bool {
	return a.repeats(size, now) ||
		!size.IsZero() && a.same.last.Sub(a.same.first) < notReportedFor && slices.ContainsFunc(a.booked, func(o *order) bool {
			return !o.signedFill().IsZero() && slices.ContainsFunc(o.shows, size.Equal)
		})
}

// repeats reports whether a size can still come from an old book although the
// book was taken to agree with our orders.
func (a *contract) repeats(size decimal.Decimal, now time.Time) bool {
	return now.Before(a.pastUntil) && slices.ContainsFunc(a.past, size.Equal)
}

// disputed reports whether the book has long shown another size than our orders
// say, and is not followed because that size can still come from an old book.
func (a *contract) disputed(now time.Time) bool {
	return a.settled() && a.same.reported && !a.same.first.IsZero() && now.Sub(a.same.first) >= bookLate &&
		!a.same.size.Equal(a.base) && a.repeats(a.same.size, now)
}

// closedAll reports whether a full close has completed, and no entry has filled
// that the server may not have known of then.
func (a *contract) closedAll() bool {
	return slices.ContainsFunc(a.booked, func(o *order) bool {
		return o.full() && o.final == OrderFilled && !slices.ContainsFunc(a.booked, func(e *order) bool {
			return e.entered() && e.endedAt.After(o.sentAt.Add(-twoReads))
		})
	})
}

// overclosed reports whether a full close is known to have closed more than there
// was, and so has turned the position. A flat read can be a book on its way there.
func (a *contract) overclosed() bool {
	point := a.point()
	return !point.IsZero() && slices.ContainsFunc(a.booked, func(o *order) bool {
		return o.full() && o.signedFill().Sign() == point.Sign()
	})
}

// readsFlat reports whether the newest read since the last order showed the
// position's row with quantity 0.
func (a *contract) readsFlat() bool {
	return !a.same.first.IsZero() && a.same.reported && a.same.size.IsZero()
}

// late reports whether the book has not caught up with our orders for so long
// that the trader has to be told.
func (a *contract) late(now time.Time) bool {
	return !a.spot() && !a.settling.IsZero() && now.Sub(a.settling) >= bookLate
}

// contradicted reports whether the book has gone on listing the position for long
// after our orders had closed it. The server may have closed only a part, because
// it works out the size from the same late book.
func (a *contract) contradicted() bool {
	return a.seen.Valid && !a.seen.Decimal.IsZero() && !a.settling.IsZero() && a.seenBy.Sub(a.settling) >= bookLate
}

// long reports the side of the position, or of the entry that will open it.
func (a *contract) long() bool {
	if held := a.held(); !held.IsZero() {
		return held.IsPositive()
	}
	low, high := a.span()
	return high.IsPositive() || !low.IsNegative()
}

// exposed reports whether there is a position, or an entry that may open one.
func (a *contract) exposed() bool {
	low, high := a.span()
	return !a.held().IsZero() || !low.IsZero() || !high.IsZero()
}

// idle reports whether nothing is left to remember about the contract.
func (a *contract) idle(now time.Time) bool { return a.unused(now) && now.After(a.ownUntil) }

// unused reports whether nothing is left of the contract but that an order of the last
// session was for it.
func (a *contract) unused(now time.Time) bool {
	return !a.exposed() && a.stop == nil && a.exit == nil && a.atBroker == nil && a.doubted == nil && a.here.IsZero() && !a.unclaimed && a.puzzle == nil &&
		len(a.orders) == 0 && len(a.waiting) == 0 && a.settling.IsZero() && now.After(a.closeAfter) && now.After(a.pastUntil) &&
		!a.mayAppear(now)
}

// find returns what is known about a position in a mode, or nil.
func (c *core) find(mode trade.Mode, key market.Key) *contract {
	for _, a := range c.contracts {
		if a.mode == mode && a.key == key {
			return a
		}
	}
	return nil
}

// contract returns the record of a position and makes one when there is none.
func (c *core) contract(mode trade.Mode, in market.Instrument, product market.Product) *contract {
	key := market.NewKey(in.Ref, product)
	if a := c.find(mode, key); a != nil {
		return a
	}
	a := &contract{mode: mode, key: key, in: in, product: product}
	a.baseKnown = a.spot() // our own fills are the only record there is
	c.contracts = append(c.contracts, a)
	c.priceOf(in.Ref)
	c.lookUp(in.Ref)
	return a
}

// frozen reports whether nothing may be sent for the contract, because the
// server is, or may be, in the other mode.
func (c *core) frozen(a *contract) bool {
	return a.mode != c.mode || c.suspect || c.watching() || c.ending
}

// observe takes in what one good read of the position book says about a contract.
func (c *core) observe(a *contract, read trade.PositionRead) {
	if a.failed = read.Reading == trade.ReadFailed; a.failed {
		return
	}
	if !read.SentAt.Before(a.hold) {
		a.hold = time.Time{}
	}
	a.readBy = read.SentAt
	reported := read.Reading == trade.Reported
	size := decimal.Zero
	if reported {
		size = read.Position.Quantity.Decimal
		if a.stop != nil && !size.IsZero() && !read.Position.AveragePrice.Equal(a.average) {
			c.saveSoon(a.mode)
		}
		a.seen, a.average = decimal.NewNullDecimal(size), read.Position.AveragePrice
		a.readAt, a.seenBy, a.missing, a.keep = read.At, read.SentAt, time.Time{}, false
		if read.Position.Product != "" {
			a.product = read.Position.Product
		}
		a.in = a.in.WithReportedMultiplier(read.Position.Multiplier)
		for _, o := range a.flying() {
			if !slices.ContainsFunc(o.shows, size.Equal) {
				o.shows = append(o.shows, size)
			}
		}
	} else if a.missing.IsZero() {
		a.missing = read.At
	}
	if a.spot() {
		a.seeSales(size, reported, c.now)
		c.lateCoins(a)
	}
	if a.spot() || pending(a.in) || read.SentAt.Before(a.touched) {
		return
	}
	c.conclude(a, size, reported, read.SentAt, read.At)
	if a.hold.IsZero() && reported && !c.repricedElsewhere(a) && (!a.settled() || a.average.IsPositive()) {
		a.before = decimal.Zero // it is the same one, or an order from here changes its price now
	}
}

// unwatched is called when positions can change without being seen here for a
// while: another mode, or a sleep.
func (c *core) unwatched(a *contract) {
	if a.stop != nil && a.settled() && a.before.IsZero() {
		a.before = c.bookAverage(a)
	}
}

// replaced reports whether the position may be another one than the stop was set
// for: the server names another average price than before a time in which nobody
// here watched, and no order from here explains it. It can also be the same one,
// because some brokers work out the price anew for each trading day.
func (c *core) replaced(a *contract) bool {
	return a.stop != nil && !a.spot() && a.atBroker == nil && a.exit == nil && a.hold.IsZero() && a.settled() && !a.held().IsZero() &&
		c.repricedElsewhere(a)
}

// repricedElsewhere reports whether the average price differs from the one
// before nobody watched.
func (c *core) repricedElsewhere(a *contract) bool {
	average := c.bookAverage(a)
	return a.before.IsPositive() && average.IsPositive() && average.Sub(a.before).Abs().GreaterThan(roundedAway)
}

// conclude compares the size in the book with what our orders say, and decides
// whether the book has caught up, is late, or was changed by somebody else.
func (c *core) conclude(a *contract, size decimal.Decimal, reported bool, sent, at time.Time) {
	twice := a.same.add(size, reported, sent, at)
	unchanged := sent.Sub(a.same.first)
	point := a.point()
	a.shows(size)

	switch flying := a.flying(); {
	case len(flying) == 0 && reported && !a.trusted.IsZero() && sent.After(a.trusted) && (!size.IsZero() || !a.behind()):
		c.attribute(a, size.Sub(point))
		if twice {
			at = at.Add(-twoReads) // the server has had it for long, so a close need not wait
		}
		c.settle(a, size, at)
	case len(flying) > 0:
		c.concludeInFlight(a, flying, size, reported, twice, at)
	case !a.fillsKnown() && a.possible(size):
		// Nobody said how much filled. Two equal reads do, but a size that has not
		// changed says so only together with the trade book. A row that is missing
		// only counts when the book has never listed one, or after our own close.
		unclear := size.Equal(point) && unchanged < notReportedFor && slices.ContainsFunc(a.orders, (*order).mayHaveTraded)
		if twice && !unclear && !a.outdated(size, at) && (reported || a.closed || a.baseKnown && a.base.IsZero() && a.fills.IsZero() && a.seen.Decimal.IsZero()) {
			c.attribute(a, size.Sub(point))
			c.settle(a, size, at)
		}
	case !a.baseKnown:
		c.firstSize(a, size, reported, twice, at)
	case a.settling.IsZero():
		c.changedElsewhere(a, size, reported, twice, at)
	case a.closedAll() && a.outdated(size, at):
		// an old book: the server closed all it knew of, and nothing was added
	case size.Equal(point) && !reported && a.contradicted() && unchanged < notReportedFor:
		// one empty book does not outweigh all that listed the position after the close
	case size.Equal(point) && (reported || a.closed || a.base.IsZero()):
		c.settle(a, size, at)
	case reported && size.IsZero() && twice && !a.behind() && (unchanged >= bookLate || !a.overclosed()):
		c.settle(a, size, at) // somebody else closed the rest
	case reported && twice && a.beyond(size) && !a.outdated(size, at) && c.adopt(a, size):
		// an order that was given up was placed after all
	case !a.reduced && !size.IsZero() && unchanged >= notReportedFor:
		// Only entries have ended, and the book has long shown something else. A
		// full close can only close too little here, so believing it is safe.
		if !c.adopt(a, size) {
			c.appeared(a, size.Sub(point))
			c.settle(a, size, at)
		}
	}
}

// concludeInFlight looks for signs in the book that an order has filled of which
// nothing else is known.
func (c *core) concludeInFlight(a *contract, flying []*order, size decimal.Decimal, reported, twice bool, at time.Time) {
	if !reported {
		return
	}
	other := a.stop != nil && !size.IsZero() && a.stop.Long != size.IsPositive()
	if size.Equal(a.point()) && a.fillsKnown() && a.baseKnown && !a.settling.IsZero() {
		c.caughtUp(a)
		if other {
			c.turnStop(a, size)
			other = false
		}
	}
	for _, o := range flying {
		if o.phase != phaseAccepted && !o.reduces() && o.side.Signed(size.Sub(a.point())).IsPositive() {
			// The position grew although nobody has said yet that the entry was placed.
			// It needs its stop now.
			a.want = &wanted{o.protection, o.side == trade.Buy}
			c.exists(a)
		}
	}
	if !twice {
		return
	}
	if other {
		c.turnStop(a, size)
	}
	reducing := !slices.ContainsFunc(flying, func(o *order) bool {
		return !o.reduces() || o.phase != phaseUnknown && o.phase != phaseQueued
	})
	if size.IsZero() && reducing && !a.behind() {
		// It is closed, whether our order did it or somebody else.
		for _, o := range flying {
			c.finish(a, o, OrderUnknown, decimal.NewNullDecimal(a.point().Abs()))
		}
		return
	}
	filling := slices.ContainsFunc(flying, func(o *order) bool {
		return o.reduces() || !o.signedFill().IsZero() && a.same.last.Sub(a.same.first) < notReportedFor
	})
	if a.baseKnown && a.fillsKnown() && a.settling.IsZero() && !filling && !a.possible(size) && !a.repeats(size, at) {
		// Somebody else has traded while an entry is looked for.
		if !c.adopt(a, size) {
			c.appeared(a, size.Sub(a.point()))
			c.settleAround(a, size, at)
		}
		return
	}
	// An entry that no status call and no order book can find, while the position
	// has long had exactly the size it would have with it.
	low, high := a.span()
	blind := a.fillsKnown() && !slices.ContainsFunc(flying, func(o *order) bool { return o.reduces() || o.phase != phaseUnknown })
	if blind && !a.behind() && a.same.last.Sub(a.same.first) >= bookLate && !a.outdated(size, at) && (size.Equal(high) || size.Equal(low)) && !size.Equal(a.point()) {
		for _, o := range flying {
			c.finish(a, o, OrderFilled, decimal.NewNullDecimal(o.quantity))
		}
	}
}

// caughtUp is called when the book shows every order that has ended, while others
// are still in flight.
func (c *core) caughtUp(a *contract) {
	if a.reduced {
		a.closeAfter = later(a.closeAfter, c.now.Add(twoReads))
	}
	a.mayRepeat(a.point(), true, c.now)
	a.base, a.fills, a.booked, a.ours = a.base.Add(a.fills), decimal.Zero, nil, a.here
	a.settling, a.reduced = time.Time{}, false
	a.closed = a.closed && a.base.IsZero()
	if a.shrinkLegs(a.base); a.base.IsZero() {
		a.legs = nil
	}
	c.save(a.mode)
}

// firstSize takes in the first size after a start, when it is not known what the
// position was before.
func (c *core) firstSize(a *contract, size decimal.Decimal, reported, twice bool, at time.Time) {
	twice = twice || size.IsZero() && a.unused(c.now) // nothing was open here, and nothing can be late
	switch {
	case !reported:
		// Nothing was held and nothing has filled, so there is nothing to report.
		if twice && a.point().IsZero() && a.here.IsZero() && (a.stop == nil || a.stop.Provisional) {
			c.settle(a, size, at)
		}
	case a.behind() && size.IsZero(), a.outdated(size, at):
		// It can be from before an order that has filled since the start.
	case size.IsZero(), a.stop != nil && a.stop.Long != size.IsPositive():
		if twice {
			c.settle(a, size, at)
		}
	default:
		if a.stop != nil && a.settling.IsZero() {
			c.say("%s: the position is still open", c.name(a.ref()))
		}
		c.settle(a, size, at)
	}
}

// changedElsewhere takes in a read made while no order of ours was at work.
func (c *core) changedElsewhere(a *contract, size decimal.Decimal, reported, twice bool, at time.Time) {
	turned := !size.IsZero() && !a.base.IsZero() && size.IsPositive() != a.base.IsPositive()
	switch {
	case reported && a.repeats(size, at):
		// an old book, not a change
		if a.disputed(c.now) {
			c.saveSoon(a.mode) // a restart must know that this may be ours
		}
	case !reported:
		if twice && at.Sub(a.missing) >= notReportedFor && a.here.IsZero() && a.stop == nil {
			c.settle(a, decimal.Zero, at) // opened elsewhere, without a stop: nothing depends on it
		}
	case size.Equal(a.base):
	case size.IsZero(), turned:
		if twice && !c.adopt(a, size) {
			c.appeared(a, size.Sub(a.base))
			c.settle(a, size, at)
		}
	default:
		if c.adopt(a, size) {
			return
		}
		if !c.appeared(a, size.Sub(a.base)) && a.stop != nil {
			c.warn("%s changed outside this terminal: the stop now covers %s", c.name(a.ref()), size)
		}
		c.settle(a, size, at)
	}
}

// appeared looks for an explanation of a change that no order explains among what may
// still turn out to be there, and gives it back its stop. It reports whether it found one.
func (c *core) appeared(a *contract, change decimal.Decimal) bool {
	fresh := a.point().IsZero()
	found := false
	for _, d := range slices.Backward(slices.Clone(a.dropped)) {
		if c.now.Sub(d.at) > restoreFor || d.long != change.IsPositive() || change.IsZero() || d.entry == nil && !fresh {
			continue
		}
		found = true
		part := within(d.here, change)
		change, d.here = change.Sub(part), d.here.Sub(part)
		a.here = a.here.Add(part)
		if d.entry != nil {
			if d.entry.quote.IsZero() {
				d.entry.quote = c.reference(a, part.IsNegative())
			}
			d.entry.filled = decimal.NewNullDecimal(d.entry.filled.Decimal.Add(part.Abs()))
			if fresh && !a.spot() && d.entry.rough.IsZero() {
				d.entry.rough = c.averageOf(a, d.entry, change.Add(part)) // the position is this order alone
			}
			c.bookFill(a, d.entry, part)
		}
		if d.entry == nil || d.here.IsZero() {
			a.dropped = slices.DeleteFunc(a.dropped, func(other *dropped) bool { return other == d })
		}
		c.giveBack(a, d)
	}
	return found
}

// mayGrow reports whether a limit entry that was cancelled, or any when o is nil, can still
// turn out to have filled more than the books showed.
func (a *contract) mayGrow(o *order, now time.Time) bool {
	return slices.ContainsFunc(a.dropped, func(d *dropped) bool {
		return d.entry != nil && (o == nil || d.entry == o) && !d.here.IsZero() && now.Sub(d.at) <= restoreFor
	})
}

// giveBack sets the stop up again that belongs to what has appeared.
func (c *core) giveBack(a *contract, d *dropped) {
	what := " is reported again: "
	if d.entry != nil {
		what = ": the limit order that was cancelled has filled after all, "
	}
	a.filled = true
	switch {
	case a.stop != nil:
		c.warn("%s%sthe stop covers it too", c.name(a.ref()), what)
		return
	case d.stop != nil:
		stop := *d.stop
		a.stop, a.anchor, a.verify = &stop, stop.Best, true
	case d.want.IsSet():
		a.want, a.verify = &wanted{d.want, d.long}, true
	default:
		c.warn("%s%sno stop is set for it", c.name(a.ref()), what)
		return
	}
	c.warn("%s%sits stop is back", c.name(a.ref()), what)
}

// doubt keeps what a cancelled limit entry may have filled in spite of what the books
// showed.
func (c *core) doubt(a *contract, o *order, left decimal.Decimal) {
	if !left.IsPositive() {
		return
	}
	d := &dropped{want: o.protection, long: o.side == trade.Buy, here: o.side.Signed(left), at: c.now, entry: o}
	switch {
	case a.stop == nil || a.stop.Long != d.long:
	case a.point().IsZero():
		stop := *a.stop
		d.stop = &stop
	default:
		d.want = a.stop.Protection
	}
	a.drop(d)
}

// seeSales compares the wallet with the sales it has to show: each is in it once the balance
// has gone down by as much. After a while any lower balance will do, because something can
// have been bought at the same time. When the server did not list the wallet before the sale,
// there is nothing to compare with, and one that was read long enough after it will do.
func (a *contract) seeSales(balance decimal.Decimal, reported bool, now time.Time) {
	if len(a.unseen) == 0 && len(a.orders) == 0 {
		a.peak, a.listed = balance, reported
		return
	}
	if reported && len(a.unseen) == 0 && !slices.ContainsFunc(a.orders, (*order).reduces) {
		a.listed = true
	}
	a.peak = decimal.Max(a.peak, balance)
	for len(a.unseen) > 0 && a.peak.Sub(balance).GreaterThanOrEqual(a.unseen[0]) {
		a.peak, a.unseen = a.peak.Sub(a.unseen[0]), a.unseen[1:]
	}
	if len(a.orders) == 0 && balance.LessThan(a.peak) && now.Sub(a.touched) >= bookLate {
		a.unseen = nil
	}
	if len(a.orders) == 0 && reported && !a.listed && a.seenBy.Sub(a.touched) >= bookLate {
		a.unseen = nil
	}
}

// lateCoins looks in the wallet for coins that cancelled limit entries have bought after
// all. No row of the position book would show them. While the wallet does not show a sale
// yet, the coins that were sold look just like that.
func (c *core) lateCoins(a *contract) {
	doubts := a.doubts(c.now)
	if len(a.orders) > 0 || c.book.Find(a.mode, a.ref(), a.product).Reading != trade.Reported {
		return
	}
	puzzle := c.puzzleIn(a)
	if puzzle != nil && a.puzzle == nil {
		a.puzzled = c.now
	}
	a.puzzle = puzzle
	if len(a.unseen) > 0 {
		if len(doubts) == 0 {
			return
		}
		if last := doubts[len(doubts)-1]; c.now.Sub(last.at) > restoreFor-bookLate && !last.told {
			last.told = true
			c.warn("%s: the wallet does not show your last sale, so it is not known whether the limit order before it bought more. Look at your broker", c.name(a.ref()))
		}
		return
	}
	for _, d := range a.dropped {
		if d.entry != nil && (!d.entry.wallet.Valid || c.comparable(a, d.entry)) {
			d.looked = true
		}
	}
	// An order that was given up can have bought them as well. It names them itself when it is
	// found, so they are not given to another one.
	if len(doubts) == 0 || c.ghostTraded(a, trade.Buy) {
		return
	}
	more, room := c.moreCoins(a, doubts[0].entry), decimal.Zero
	was := make([]decimal.Decimal, len(doubts))
	for i, d := range doubts {
		was[i], room = d.here, room.Add(d.here)
	}
	if !more.IsPositive() || more.LessThan(a.in.LotSize) || more.GreaterThan(room) {
		return
	}
	c.appeared(a, more)
	a.base, a.ours = a.base.Add(more), a.here
	for i, d := range doubts {
		bought := was[i].Sub(d.here)
		if !bought.IsPositive() {
			continue
		}
		o := d.entry
		o.quote = c.reference(a, false)
		a.legs = append(a.legs, leg{order: o, quantity: bought})
		c.reprice(a, o)
	}
	c.save(a.mode)
}

// puzzleIn returns the order since which the wallet has had coins that no order explains
// although one that was given up can have bought them, or nil. A cancelled limit entry counts
// too while nothing else looks for what it bought: a sale is not seen in the wallet, or the
// time for it is over. The trader is told for as long as the coins are there, also when that
// order is not looked for any more.
func (c *core) puzzleIn(a *contract) *order {
	extra := func(o *order) decimal.Decimal {
		if !o.wallet.Valid {
			return decimal.Zero
		}
		return c.extraCoins(a, o)
	}
	if a.puzzle != nil && !extra(a.puzzle).LessThan(a.in.LotSize) {
		return a.puzzle
	}
	var candidates []*order
	room := decimal.Zero // more than this is not from here
	for _, o := range c.ghosts {
		if o.mode == a.mode && o.key == a.key && o.side == trade.Buy {
			candidates, room = append(candidates, o), room.Add(o.quantity)
		}
	}
	doubts := a.doubts(c.now)
	searched := len(candidates) == 0 && len(a.unseen) == 0 // lateCoins finds them itself
	var entries []*order
	for _, d := range a.dropped {
		over := a.open(d) && !slices.Contains(doubts, d)
		if searched = searched && !over; over || slices.Contains(doubts, d) {
			entries, room = append(entries, d.entry), room.Add(d.here)
		}
	}
	switch {
	case len(entries) == 0:
	case extra(entries[0]).GreaterThan(room):
		// What the wallet held before the oldest one was not known, but the others can tell.
		candidates = append(candidates, entries...)
	case !searched:
		candidates = append(candidates, entries[0])
	}
	index := slices.IndexFunc(candidates, func(o *order) bool {
		more := extra(o)
		return !more.LessThan(a.in.LotSize) && !more.GreaterThan(room)
	})
	if index < 0 {
		return nil
	}
	return candidates[index]
}

// moreCoins returns how much more of a coin the wallet holds than the orders since then
// explain, that one included. It is zero when that cannot be told now.
func (c *core) moreCoins(a *contract, first *order) decimal.Decimal {
	if !first.wallet.Valid || !c.comparable(a, first) {
		return decimal.Zero
	}
	return c.extraCoins(a, first)
}

// comparable reports whether the newest wallet was read long enough after an order and those
// since then to show all of them.
func (c *core) comparable(a *contract, first *order) bool {
	_, ended := c.walletGain(a, first, c.othersOf(first))
	return c.book.SentAt.After(later(first.endedAt.Add(twoReads), ended.Add(bookLate)))
}

// extraCoins is the same from the newest wallet, which can be late.
func (c *core) extraCoins(a *contract, first *order) decimal.Decimal {
	change, _ := c.walletGain(a, first, c.othersOf(first))
	return change.Sub(first.signedFill())
}

// attribute gives a change of the position to the ended orders that did not say
// how much they filled.
func (c *core) attribute(a *contract, change decimal.Decimal) {
	for _, o := range slices.Clone(a.orders) {
		if o.phase != phaseEnded {
			continue
		}
		filled := decimal.Max(decimal.Zero, o.side.Signed(change)).Add(o.least)
		if !o.quantity.IsZero() {
			filled = decimal.Min(filled, o.quantity)
		}
		change = change.Sub(o.side.Signed(filled.Sub(o.least)))
		if o.limited() && !o.filled.Valid {
			o.unsaid = true
			c.doubt(a, o, o.quantity.Sub(filled))
		}
		o.filled = decimal.NewNullDecimal(filled)
		c.count(a, o)
	}
}

// settle accepts a size as the truth: nothing of ours is outstanding, and the
// position book agrees.
func (c *core) settle(a *contract, size decimal.Decimal, at time.Time) {
	if a.spot() && size.LessThan(a.in.LotSize) {
		size = decimal.Zero // less than one step cannot be sold
	}
	if slices.ContainsFunc(a.orders, func(o *order) bool { return o.phase == phaseEnded && o.limited() }) {
		c.attribute(a, size.Sub(a.point())) // it was not asked how much of it filled
	}
	if a.reduced {
		a.closeAfter = later(a.closeAfter, at.Add(twoReads))
	}
	// After a restart the stop is there from before, also when its limit entry fills nothing.
	never := a.point().IsZero() && slices.ContainsFunc(a.booked, (*order).limited)
	if size.IsZero() && a.stop != nil && a.exit == nil && !a.reduced && !never && (a.filled || !a.base.IsZero()) {
		c.warn("%s was closed outside this terminal: its stop is dropped", c.name(a.ref()))
	}
	if size.IsZero() && a.stop != nil && !a.point().IsZero() && a.filled {
		stop := *a.stop
		a.drop(&dropped{stop: &stop, long: stop.Long, here: a.here, at: c.now})
	}
	if size.IsZero() && a.filled && (a.exit == nil || !a.reduced) && !a.point().IsZero() {
		a.vanished = vanished{long: a.point().IsPositive(), at: c.now}
	}
	turned := a.stop != nil && !size.IsZero() && a.stop.Long != size.IsPositive()
	change := size.Sub(a.point())
	// A close that was given up and did work after all is in this size now. It must
	// not be counted again when its order appears, so it only gets its id then.
	c.ghosts = slices.DeleteFunc(c.ghosts, func(o *order) bool {
		worked := o.mode == a.mode && o.key == a.key && o.reduces() && o.side.Signed(change).IsPositive()
		if worked {
			o.final, o.endedAt, o.looks = OrderUnknown, c.now, 0
		}
		return worked
	})
	a.mayRepeat(size, a.same.reported, at)
	a.base, a.baseKnown, a.fills = size, true, decimal.Zero
	a.orders, a.booked = nil, nil
	a.settling, a.trusted, a.reduced = time.Time{}, time.Time{}, false
	a.here = within(a.here, size)
	a.ours = a.here
	if !change.IsZero() {
		a.unclaimed = a.stop == nil && (a.unclaimed || a.here.IsZero() && c.mayBeOurs(a.mode, a.key))
	}
	switch {
	case size.IsZero():
		c.flat(a)
	case turned && a.here.IsZero():
		c.warn("%s has changed sides outside this terminal: its stop is dropped", c.name(a.ref()))
		c.forget(a)
		a.unclaimed = c.mayBeOurs(a.mode, a.key)
		a.setLeg(size, c.bookAverage(a))
	case turned:
		c.turnStop(a, size)
	case !change.IsZero() || len(a.legs) == 0:
		a.setLeg(size, c.bookAverage(a))
		c.repriced(a)
	default:
		a.shrinkLegs(size)
	}
	a.closed = false
	if a.stop != nil && !a.here.IsZero() && !a.shared {
		c.sayShared(a, size)
	}
	c.save(a.mode)
}

// mayBeOurs reports whether an order of this terminal can have opened a position
// that nothing explains: one that ended a moment ago, or one of which nobody
// ever learned for certain what became of it. One that the other mode is known to
// have cannot.
func (c *core) mayBeOurs(mode trade.Mode, key market.Key) bool {
	if a := c.find(mode, key); a != nil && c.now.Before(a.ownUntil) {
		return true
	}
	return slices.ContainsFunc(slices.Concat(c.history, c.ghosts), func(o *order) bool {
		if o.key != key || o.final == OrderNotSent || o.final == OrderNothing || o.mode != mode && o.found {
			return false
		}
		return !o.found || o.phase != phaseEnded || c.now.Sub(o.endedAt) <= restoreFor
	})
}

// ownUntil is until when an order of ours that has ended can have opened what appears in
// the contract, for the next start, which knows nothing of these orders.
func (c *core) ownUntil(a *contract) time.Time {
	until := a.ownUntil
	for _, o := range c.history {
		if o.key == a.key && o.mode == a.mode && o.phase == phaseEnded && o.final != OrderNotSent && o.final != OrderNothing {
			until = later(until, o.endedAt.Add(restoreFor))
		}
	}
	return until
}

// settleAround accepts a size although orders are still in flight. What they are
// known to have filled is in it.
func (c *core) settleAround(a *contract, size decimal.Decimal, at time.Time) {
	flying := a.flying()
	c.settle(a, size, at)
	for _, o := range flying {
		a.orders = append(a.orders, o)
		a.base, a.ours = a.base.Sub(o.signedFill()), a.ours.Sub(o.signedFill())
		if o.phase == phaseAccepted && !o.reduces() && a.stop == nil {
			a.want = &wanted{o.protection, o.side == trade.Buy}
		}
	}
	c.save(a.mode)
}

// turnStop gives a position that our own orders have turned a stop for its new
// side, with the same distances.
func (c *core) turnStop(a *contract, size decimal.Decimal) {
	want := &wanted{a.stop.Protection, size.IsPositive()}
	c.forget(a)
	a.setLeg(size, c.bookAverage(a))
	c.repriced(a)
	a.want, a.filled = want, true
	c.protect(a)
}

// within limits a quantity to the part of size it can be.
func within(quantity, size decimal.Decimal) decimal.Decimal {
	low, high := decimal.Min(size, decimal.Zero), decimal.Max(size, decimal.Zero)
	return decimal.Max(low, decimal.Min(quantity, high))
}

// flat is called when the position is believed closed.
func (c *core) flat(a *contract) {
	x, completed := a.exit, a.closed
	a.base, a.fills, a.here, a.ours = decimal.Zero, decimal.Zero, decimal.Zero, decimal.Zero
	a.settling, a.reduced, a.closed = time.Time{}, false, false
	a.seen, a.missing = decimal.NullDecimal{}, time.Time{}
	c.forget(a)
	c.save(a.mode)
	if x != nil {
		a.exit = nil
		c.exited(a, x, completed)
	}
}

// forget drops the protection and the entry price of a position that is gone.
func (c *core) forget(a *contract) {
	a.legs, a.entry, a.approx, a.before = nil, decimal.Zero, false, decimal.Zero
	a.want, a.stop, a.anchor, a.filled = nil, nil, decimal.Zero, false
	a.verify, a.passed, a.shared, a.unclaimed = false, hitNothing, false, false
}

// ---------------------------------------------------------------------------
// Entry price
// ---------------------------------------------------------------------------

// roundedAway is how much two average prices of the same position can differ,
// because the server rounds them to two decimals.
var roundedAway = decimal.New(1, -2)

// coarse reports whether prices rounded to two decimals are useless here.
func (a *contract) coarse() bool { return coarse(a.in) }

func coarse(in market.Instrument) bool {
	return in.TickSize.IsPositive() && in.TickSize.LessThan(decimal.New(1, -2))
}

// bookAverage returns the average price from the position book, or zero when it
// is not known or too coarse.
func (c *core) bookAverage(a *contract) decimal.Decimal {
	if a.coarse() || !a.average.IsPositive() {
		return decimal.Zero
	}
	return a.average
}

func (a *contract) setLeg(size, price decimal.Decimal) {
	a.legs = []leg{{quantity: size.Abs(), price: price}}
}

// shrinkLegs brings the legs down to the size that is left. Closing a part does
// not change the average price of the rest.
func (a *contract) shrinkLegs(size decimal.Decimal) {
	total := decimal.Zero
	for _, l := range a.legs {
		total = total.Add(l.quantity)
	}
	if !total.GreaterThan(size.Abs()) {
		return
	}
	price, approx, _ := a.averageEntry()
	a.legs = []leg{{quantity: size.Abs(), price: price, approx: approx}}
}

// averageEntry works out the entry price from the legs. ok is false while the
// price of one of them is not known.
func (a *contract) averageEntry() (price decimal.Decimal, approx, ok bool) {
	quantity, value := decimal.Zero, decimal.Zero
	for _, l := range a.legs {
		if !l.price.IsPositive() {
			return decimal.Zero, false, false
		}
		quantity = quantity.Add(l.quantity)
		value = value.Add(l.quantity.Mul(l.price))
		approx = approx || l.approx
	}
	if !quantity.IsPositive() {
		return decimal.Zero, false, false
	}
	return value.Div(quantity), approx, true
}

// repriced works out the entry price again, and the stop from it.
func (c *core) repriced(a *contract) {
	entry, approx, ok := a.averageEntry()
	if !ok || entry.Equal(a.entry) && approx == a.approx {
		return
	}
	a.entry, a.approx, a.anchor = entry, approx, entry
	switch {
	case a.stop == nil:
	case a.stop.Provisional:
		next := levels(a.stop.Long, a.stop.Protection, entry)
		if a.filled {
			next.Best = better(next.Long, entry, a.stop.Best)
		}
		next.Broker = a.stop.Broker
		a.stop = &next
	default:
		next := added(*a.stop, entry)
		next.Broker = a.stop.Broker
		a.stop = &next
	}
	c.save(a.mode)
	c.judge(a)
}
