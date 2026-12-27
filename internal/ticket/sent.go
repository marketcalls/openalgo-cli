package ticket

import (
	"maps"
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// search is how far the search for something without a certain outcome is.
type search struct {
	since time.Time // the answer that said nothing, or the start of the program
	// refused is true when the broker gave a reason. Only then can it be NotFound.
	refused bool
	reads   int // good reads without it
}

// missed counts a good read without it, and reports whether it was most probably
// not done.
func (s *search) missed(read trade.Book) bool {
	s.reads++
	return s.refused && s.reads >= NotFoundReads && read.SentAt.Sub(s.since) >= NotFoundAfter
}

// sentOrder is one order, or one standing order, that a request from here makes.
type sentOrder struct {
	Sought
	search
	mode     trade.Mode
	standing bool // it is in the list of standing orders
	full     bool // a full close, whose quantity the server decides
	state    ReportState
	id       string
	message  string // of the answer
	line     string // of the request
	sentAt   time.Time

	// What the order book says. row.ID is "" until the order was seen there, readAt
	// is when the newest read started, shownAt the same for the newest one that lists
	// the order, and endedAt when a read showed its end.
	row     trade.OrderRow
	readAt  time.Time
	shownAt time.Time
	endedAt time.Time

	// What the position book says, for the next full close. before is the position when
	// the order was sent, and size what the read at sizeAt said after it had ended.
	before decimal.NullDecimal
	size   decimal.NullDecimal
	sizeAt time.Time
	// settled is true once a position book shows what the order did.
	settled bool
	// behind is true while the newest one still shows the size from before the order.
	behind bool

	// others is what other orders have traded in the same position since the first
	// order book after the answer. traded is their sum in that book.
	others, traded decimal.NullDecimal
}

// settleTime is how old a position book may be that the server uses for a full
// close. It keeps the last one for a second.
const settleTime = 1100 * time.Millisecond

func (o *sentOrder) key() market.Key { return market.NewKey(o.Ref, o.Product) }

// unsure reports whether there is no certain outcome, now or ever. An order in the
// wrong mode that has no number is one too.
func (o *sentOrder) unsure() bool { return unsure(o.state) || o.state == WrongMode && o.id == "" }

func unsure(s ReportState) bool {
	return s == Sending || s == Looking || s == Found || s == Unknown
}

// placed reports whether the order reached the broker for certain.
func (o *sentOrder) placed() bool {
	return o.state == Accepted || o.state == Refused || o.state == WrongMode && o.id != ""
}

// reduces reports whether the order takes away from a position that is closed with
// side, or may still do so.
func (o *sentOrder) reduces(mode trade.Mode, key market.Key, side trade.Side) bool {
	return o.mode == mode && !o.standing && !o.settled && o.key() == key && (o.full || o.Side == side) &&
		(o.unsure() || o.placed() || o.state == Queued)
}

// looksLike reports whether a row of the order book can be this order. Some brokers
// report another product than the one that was sent, so it does not count.
func (o *sentOrder) looksLike(row trade.OrderRow) bool {
	return row.Ref == o.Ref && row.Side == o.Side && (o.full || row.Quantity.Equal(o.Quantity))
}

// saw takes what the order book says about the order. An ended one never changes
// again.
func (o *sentOrder) saw(rows []trade.OrderRow, sentAt, at time.Time) {
	o.tally(rows, sentAt)
	if o.standing || !o.placed() || o.row.Status.Ended() || sentAt.Before(o.readAt) {
		return
	}
	o.readAt = sentAt
	i := slices.IndexFunc(rows, func(row trade.OrderRow) bool { return row.ID == o.id })
	if i < 0 {
		return
	}
	o.row, o.shownAt = rows[i], sentAt
	if !o.row.Status.Ended() {
		return
	}
	o.endedAt = at
	if o.state == Accepted && (o.row.Status == trade.OrderRejected || o.full && o.row.Status == trade.OrderCancelled) {
		o.state = Refused
	}
}

// tally adds up what other orders trade in the same position, as long as every one of
// them says it. A book without the order itself is not the whole book.
func (o *sentOrder) tally(rows []trade.OrderRow, sentAt time.Time) {
	if o.standing || !o.placed() || o.settled || sentAt.Before(o.since) ||
		!slices.ContainsFunc(rows, func(row trade.OrderRow) bool { return row.ID == o.id }) {
		return
	}
	sum := decimal.Zero
	for _, row := range rows {
		if row.ID == o.id || market.NewKey(row.Ref, row.Product) != o.key() {
			continue
		}
		quantity, known := filled(row)
		if !known || row.Side != trade.Buy && row.Side != trade.Sell {
			o.others = decimal.NullDecimal{}
			return
		}
		sum = sum.Add(row.Side.Signed(quantity))
	}
	if !o.traded.Valid {
		o.traded = decimal.NewNullDecimal(sum)
	}
	o.others = decimal.NewNullDecimal(sum.Sub(o.traded.Decimal))
}

// filled is how much of an order was traded, when that is known.
func filled(row trade.OrderRow) (quantity decimal.Decimal, known bool) {
	switch {
	case row.Filled.Valid:
		return row.Filled.Decimal, true
	case row.Status == trade.OrderComplete:
		return row.Quantity, true
	}
	return decimal.Zero, false
}

// settle compares the position book with what the order did. A book can run behind,
// so the position it had before the order proves nothing, unless the order book says
// that other orders have brought it back to that size.
func (o *sentOrder) settle(book trade.PositionBook) {
	if o.settled || o.endedAt.IsZero() || book.SentAt.Before(o.endedAt.Add(settleTime)) {
		return
	}
	read := book.Find(o.mode, o.Ref, o.Product)
	if read.Reading == trade.ReadFailed {
		return
	}
	size := read.Position.Quantity.Decimal // zero when it is not listed any more
	quantity, known := filled(o.row)
	o.behind = false
	if known && o.before.Valid && (read.Reading == trade.Reported || len(book.Rows) > 0) {
		after := o.before.Decimal.Add(o.row.Side.Signed(quantity))
		switch {
		case size.Equal(after), o.others.Valid && size.Equal(after.Add(o.others.Decimal)):
			o.settled = true
			return
		case size.Equal(o.before.Decimal):
			o.behind = true
			return
		}
	}
	// Something else traded too, or it is not known what to expect. The same twice is
	// then taken for the truth.
	switch {
	case !o.size.Valid || !o.size.Decimal.Equal(size):
		o.size, o.sizeAt = decimal.NewNullDecimal(size), book.SentAt
	case book.SentAt.Sub(o.sizeAt) >= settleTime:
		o.settled = true
	}
}

// sentRequest is one request that was confirmed, or one that is left over from the
// last start.
type sentRequest struct {
	Report
	search    // for a request that makes no orders, and for the time of the others
	orders    []*sentOrder
	seen      []string // numbers of similar orders that were there before
	blind     bool     // the order book was not read just before
	old       bool     // from the last start
	unwritten bool     // it has no entry in the journal, only a text
	closing   bool     // the pieces that close a whole position
	changes   uint64   // desk.Server.ModeChanges when it was confirmed
	astray    bool     // see followMode
	stayed    bool     // the server was still in its mode when the search was over
	looked    string   // what the search for a change found
	run       trade.StrategyResult
	wasRun    int64 // the run of the strategy before the request

	sweep  *sweep       // of a CancelAll or a CloseAll, whose own report this is
	parent *sentRequest // the one of these that this was sent for, or nil
	cut    bool         // one of these that the last program did not finish
	bare   bool         // the close of a position whose orders were cancelled before
	until  time.Time    // a bare one may leave before that
	// leftAt is when its last attempt left, and missedAt when the last one that got no
	// connection was over. It goes on until until.
	leftAt, missedAt time.Time

	// What was open on the contract when a book was first read after the position was
	// closed, and still is. nil until then.
	leftOrders, leftGTTs map[string]bool
}

// followMode finds out whether an order without a certain outcome can have reached the
// other account, because the server was in the other mode before the search for it was
// over. The books of its own mode then prove nothing. What only changes an order needs
// this not, since the other account has no order with that number.
func (r *sentRequest) followMode(server desk.Server) {
	if r.astray || r.stayed || server.Mode == trade.ModeUnknown || r.Mode == trade.ModeUnknown || len(r.orders) == 0 || !unsure(r.State) {
		return
	}
	switch {
	case server.Mode != r.Mode:
		r.astray = true
	case r.State == Unknown && !server.ModeAt.Before(r.since.Round(0)):
		r.stayed = true // a later change has nothing to do with it
	}
}

// makes lists the orders that a request makes, before it is sent.
func makes(request Request, mode trade.Mode, line string, at time.Time) []*sentOrder {
	one := func(o trade.NewOrder, quantity decimal.Decimal) *sentOrder {
		return &sentOrder{Sought: Sought{Ref: o.Ref, Side: o.Side, Product: o.Product, Quantity: quantity}, mode: mode, line: line, sentAt: at}
	}
	var orders []*sentOrder
	switch r := request.(type) {
	case Place:
		orders = append(orders, one(r.Order, r.Order.Quantity))
	case Close:
		full := one(trade.NewOrder{Ref: r.Position.Ref, Product: r.Position.Product, Side: trade.ClosingSide(r.Position.Quantity.Decimal)}, decimal.Zero)
		full.full = true
		orders = append(orders, full)
	case PlaceBasket:
		for _, leg := range r.Legs {
			orders = append(orders, one(leg, leg.Quantity))
		}
	case PlaceSplit:
		for _, quantity := range pieces(r) {
			orders = append(orders, one(r.Order, quantity))
		}
	case PlaceGTT:
		o := r.Order
		order := one(trade.NewOrder{Ref: o.Ref, Product: o.Product, Side: o.Side}, o.Quantity)
		order.standing = true
		orders = append(orders, order)
	}
	return orders
}

// fromEntry returns the request of an entry in the journal.
func fromEntry(e Entry, now time.Time) *sentRequest {
	r := &sentRequest{
		Report: Report{Line: e.Line, Mode: e.Mode, State: Looking, Result: trade.OrderResult{SentAt: e.SentAt}},
		search: search{since: now}, seen: e.Seen, blind: e.Blind, astray: e.Astray, old: true,
	}
	if e.Sweep {
		r.cut, r.State = true, Unknown
	}
	for _, sought := range e.Orders {
		r.orders = append(r.orders, &sentOrder{
			Sought: sought, search: search{since: now}, mode: e.Mode, full: sought.Quantity.IsZero(), state: Looking, line: e.Line, sentAt: e.SentAt,
		})
	}
	if len(r.orders) == 0 || now.Sub(e.SentAt) >= journalTime {
		r.giveUp()
		r.overall()
		r.stayed = true
	}
	return r
}

// journalTime is how long after a request its order may still be in the order book
// of the day.
const journalTime = 12 * time.Hour

// entry is what the journal keeps of the request. needed is false once the outcome is
// certain.
func (r *sentRequest) entry() (e Entry, needed bool) {
	if r.sweep != nil {
		return Entry{Mode: r.Mode, SentAt: r.Result.SentAt, Line: r.sweep.progress(), Sweep: true}, !r.sweep.over
	}
	e = Entry{Mode: r.Mode, SentAt: r.Result.SentAt, Line: r.Line, Seen: r.seen, Blind: r.blind, Astray: r.astray, Sweep: r.cut}
	for _, o := range r.orders {
		if o.unsure() && !o.standing {
			e.Orders = append(e.Orders, o.Sought)
		}
	}
	return e, unsure(r.State) && !r.unwritten
}

// giveUp ends every search of the request.
func (r *sentRequest) giveUp() {
	for _, o := range r.orders {
		if o.state == Looking {
			o.state = Unknown
		}
	}
	if len(r.orders) == 0 && r.State == Looking {
		r.State = Unknown
	}
}

// overall works out the state of a request from those of its orders: the one that
// needs the trader most.
func (r *sentRequest) overall() {
	if len(r.orders) == 0 {
		return
	}
	for _, state := range []ReportState{Sending, WrongMode, Looking, Unknown, Found, Accepted, Refused, NotFound, Queued, NothingToClose, NotSent} {
		in := func(o *sentOrder) bool { return o.state == state }
		if !slices.ContainsFunc(r.orders, in) {
			continue
		}
		r.State = state
		if state == Accepted && slices.ContainsFunc(r.orders, func(o *sentOrder) bool { return !in(o) }) {
			r.State = Partly
		}
		return
	}
}

// closedAt is when this program knew that the request had closed a whole position. ok is
// false for one that has not.
func (r *sentRequest) closedAt() (at time.Time, ok bool) {
	if _, closes := r.Request.(Close); !closes && !r.closing || len(r.orders) == 0 {
		return time.Time{}, false
	}
	if r.State == NothingToClose {
		return r.since, true
	}
	for _, o := range r.orders {
		if o.state != Accepted || o.row.Status != trade.OrderComplete {
			return time.Time{}, false
		}
		at = later(at, o.endedAt)
	}
	return at, true
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// countLeft counts what is still open on the contract after its position was closed.
// The first book from after that says what was left, and later ones how much of it still
// is: an order that was placed since then was not left.
func (r *sentRequest) countLeft(s *desk.Snapshot) {
	at, closed := r.closedAt()
	if !closed || s.Server.Mode != r.Mode {
		return
	}
	follow := func(left *map[string]bool, book desk.Read, mode trade.Mode, open []openOne) {
		if mode != r.Mode || book.At.IsZero() || book.SentAt.Before(at) {
			return
		}
		now := map[string]bool{}
		for _, o := range open {
			now[o.id] = *left == nil || (*left)[o.id]
		}
		maps.DeleteFunc(now, func(_ string, was bool) bool { return !was })
		*left = now
	}
	orders, waiting := openOn(s, r.orders[0].key())
	if len(s.Orders.Rows) > 0 { // the order that closed it is in every real one
		follow(&r.leftOrders, s.Orders.Read, s.Orders.Mode, orders)
	}
	follow(&r.leftGTTs, s.GTTs.Read, s.GTTs.Mode, waiting)
	r.Left = len(r.leftOrders) + len(r.leftGTTs)
}

// open reports whether the program still finds something out about the request, so
// that its report has to stay.
func (r *sentRequest) open() bool {
	switch r.State {
	case Sending, Looking, Found, Unknown, WrongMode, Queued:
		return true
	}
	return slices.ContainsFunc(r.orders, func(o *sentOrder) bool { return o.full && o.state == Accepted && o.endedAt.IsZero() })
}
