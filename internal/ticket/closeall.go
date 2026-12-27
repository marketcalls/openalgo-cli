package ticket

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// ---------------------------------------------------------------------------
// The review
// ---------------------------------------------------------------------------

// Why a position stays as it is.
const (
	staysEarlier = "an earlier order from here is not over"
	staysAdded   = "an order was added to it since"
	staysSold    = "it was sold from your holdings, and closing it would buy it back"
	staysLarge   = "it is larger than one order may be"
)

// baseline is what a position and its orders were when the list was made. The orders were
// read first, so that a fill between the two reads makes the position look older than it is
// and not newer: that costs time, and the other way round would cost money.
type baseline struct {
	orders trade.OrderRows
	// trades is only read when an open order does not say how much of it is filled.
	trades trade.TradeRows
	sizes  map[market.Key]decimal.NullDecimal
	fills  map[string]decimal.NullDecimal
}

// at is when the books were read that have to come before the positions, or zero.
func (b baseline) at() time.Time { return later(b.orders.At, b.trades.At) }

// asksTrades reports whether only the trade book can say how much of an open order is filled.
func (b baseline) asksTrades() bool {
	return b.trades.At.IsZero() && slices.ContainsFunc(b.orders.Rows, func(o trade.OrderRow) bool { return !o.Status.Ended() && !o.Filled.Valid })
}

// tradesWait is how long the list waits for the trade book. The run can do without it.
const tradesWait = time.Second

// tradesOf adds up what an order has traded. It is not known from a book without any row, which
// many brokers answer when they could not read it, or when the rows do not fit the order.
func tradesOf(o trade.OrderRow, rows []trade.TradeRow) (sum decimal.NullDecimal) {
	sum.Valid = len(rows) > 0
	for _, row := range rows {
		switch {
		case row.OrderID == o.ID:
			sum.Decimal = sum.Decimal.Add(row.Quantity)
			sum.Valid = sum.Valid && row.Quantity.IsPositive()
		case row.OrderID == "" && row.Ref == o.Ref:
			sum.Valid = false // it can be one of this order
		}
	}
	if !sum.Valid || sum.Decimal.GreaterThan(o.Quantity) {
		return decimal.NullDecimal{}
	}
	return sum
}

// firstOrders takes the first order book of a review that can be believed. The positions are
// read after it.
func (e *engine) firstOrders(r *openReview) {
	list := &r.list
	if !list.base.orders.At.IsZero() || !e.readSince(orderBook, r.Mode, r.began) {
		return
	}
	orders := e.booksOf.orders
	// Many brokers answer a read that failed with an empty book. The sandbox reads its own
	// table.
	if list.empty = len(orders.Rows) == 0 && list.had && r.Mode != trade.ModeSandbox; !list.empty {
		list.base.orders = orders
	}
}

// listPositions fills the request of a review with the positions to close, once, and brings
// their figures up to date after that. It reports whether the trader has to look again.
func (e *engine) listPositions(r *openReview, view *desk.Snapshot, now time.Time) (again bool) {
	list := &r.list
	if view.Server.Mode != r.Mode {
		return false
	}
	if !list.made {
		if e.firstOrders(r); list.base.orders.At.IsZero() {
			return false
		}
		if list.base.asksTrades() {
			if e.readSince(tradeBook, r.Mode, list.base.orders.At) {
				list.base.trades = e.booksOf.trades
			} else if now.Sub(list.base.orders.At) < tradesWait {
				return false
			}
		}
		if !e.readSince(positionBook, r.Mode, list.base.at()) {
			return false
		}
		r.Request = e.choosePositions(r, view, now)
		return false
	}
	all := r.Request.(CloseAll)
	all.Positions = slices.Clone(all.Positions)
	for i := range all.Positions {
		again = e.refresh(&all.Positions[i], view, now) || again
	}
	r.Request = all
	list.appeared = 0
	for _, row := range e.booksOf.positions.Rows {
		key := keyOf(row)
		if e.booksOf.positions.Mode != r.Mode || !openPosition(row) || list.seen[name(key)] {
			continue
		}
		list.appeared++
		if !list.later[name(key)] {
			list.later[name(key)], again = true, true
		}
	}
	return again
}

func name(key market.Key) string { return fmt.Sprint(key) }

func openPosition(p trade.Position) bool { return !p.Quantity.Valid || !p.Quantity.Decimal.IsZero() }

// choosePositions makes the request from the first books of a review.
func (e *engine) choosePositions(r *openReview, view *desk.Snapshot, now time.Time) CloseAll {
	list, book := &r.list, e.booksOf.positions
	list.seen, list.later = map[string]bool{}, map[string]bool{}
	list.base.sizes, list.base.fills = map[market.Key]decimal.NullDecimal{}, map[string]decimal.NullDecimal{}
	for _, o := range list.base.orders.Rows {
		list.base.fills[o.ID] = o.Filled
		if !o.Filled.Valid {
			list.base.fills[o.ID] = tradesOf(o, list.base.trades.Rows)
		}
	}
	newest := openRows(e.booksOf.orders.Rows)
	var rows []SweepPosition
	for _, held := range book.Rows {
		key := keyOf(held)
		if !openPosition(held) || list.seen[name(key)] {
			continue
		}
		list.seen[name(key)], list.base.sizes[key] = true, held.Quantity
		row := SweepPosition{Position: held}
		for _, o := range newest {
			if o.ID != "" && market.NewKey(o.Ref, o.Product) == key {
				row.Orders = append(row.Orders, o)
			}
		}
		// If something goes wrong in the middle, the stop is what should be left.
		slices.SortStableFunc(row.Orders, func(a, b trade.OrderRow) int { return lastIf(isStop(a)) - lastIf(isStop(b)) })
		row.Stays = e.stays(row, view, now)
		rows = append(rows, row)
	}
	list.emptyPositions = len(book.Rows) == 0 && list.hadPositions && r.Mode != trade.ModeSandbox
	list.nothing = len(rows) == 0 && !list.emptyPositions
	list.made = len(rows) > 0
	list.emptyOrders = len(list.base.orders.Rows) == 0 && r.Mode != trade.ModeSandbox
	// The short ones go first, so that a hedge is not sold while the one that it covers is
	// still open. Those without orders of their own then show whether the market takes a
	// close at all, before a stop is given up.
	slices.SortStableFunc(rows, func(a, b SweepPosition) int {
		rank := func(p SweepPosition) int {
			return 4*lastIf(p.Stays != "") + 2*lastIf(!p.Quantity.Decimal.IsNegative()) + lastIf(len(p.Orders) > 0)
		}
		return rank(a) - rank(b)
	})
	more := max(len(rows)-MaxCloses, 0)
	return CloseAll{Positions: rows[:len(rows)-more], More: more}
}

func lastIf(last bool) int {
	if last {
		return 1
	}
	return 0
}

// refresh brings one row of the review up to date. It reports whether the trader has to look
// at it again.
func (e *engine) refresh(p *SweepPosition, view *desk.Snapshot, now time.Time) (again bool) {
	was := *p
	if newest, there := position(view, keyOf(p.Position)); there && view.Positions.Mode == view.Server.Mode {
		p.Position = newest
	}
	p.Closed = !openPosition(p.Position)
	p.Orders = slices.Clone(p.Orders)
	for i, o := range p.Orders {
		if newest, there := orderNow(view, o.ID); there && !o.Status.Ended() {
			p.Orders[i] = newest
		}
	}
	p.Stays = e.stays(*p, view, now)
	sign := p.Quantity.Decimal.Sign()
	if again = (p.Stays == "") != (was.Stays == "") || sign != 0 && sign != was.Quantity.Decimal.Sign(); again {
		p.Changes++
	}
	return again
}

// stays returns why a position must not be closed together with others, or "". c still works
// for it.
func (e *engine) stays(p SweepPosition, view *desk.Snapshot, now time.Time) string {
	key, own := keyOf(p.Position), orderIDs(p.Orders)
	in, known := view.Instruments[p.Ref]
	switch {
	case p.Closed:
		return ""
	case !p.Quantity.Valid:
		return "OpenAlgo sent no usable quantity"
	case !slices.Contains([]market.Product{market.ProductMIS, market.ProductNRML, market.ProductCNC}, p.Product):
		return "its product cannot be sent"
	case view.Markets[p.Exchange] == market.MarketClosed:
		return "the market is closed"
	case isCoin(view, p.Ref) && known:
		return "it is a coin, and closing it sells your whole balance of it"
	case isCoin(view, p.Ref):
		return "it may be a coin, and closing it would sell your whole balance of it"
	case market.SoldFromHoldings(p.Ref, p.Product, p.Quantity.Decimal):
		return staysSold
	case in.FreezeQty.IsPositive() && p.Quantity.Decimal.Abs().GreaterThan(in.FreezeQty):
		return staysLarge
	}
	orders, waiting := openOn(view, key)
	if len(waiting) > 0 {
		return "it has a standing order"
	}
	for _, o := range orders {
		if o.id == "" {
			return "it has an order without a number, which cannot be cancelled"
		}
		if !slices.Contains(own, o.id) {
			return staysAdded
		}
	}
	if problems, missing, lagging := e.earlierFor(key, own, time.Time{}, view, now, map[string]Problem{}); len(problems)+len(missing) > 0 || lagging != "" || e.queuedFor(key, view) {
		return staysEarlier
	}
	// Its close may be refused for its size, and then its orders would be gone.
	if !known && len(openRows(p.Orders)) > 0 {
		return "it has open orders, and its details are not known"
	}
	return ""
}

// queuedFor reports whether a close of a position from here still waits for approval. Approved
// after another one, it would open a new position.
func (e *engine) queuedFor(key market.Key, view *desk.Snapshot) bool {
	held, _ := position(view, key)
	return slices.ContainsFunc(e.orders(), func(o *sentOrder) bool {
		return o.state == Queued && o.reduces(view.Server.Mode, key, trade.ClosingSide(held.Quantity.Decimal))
	})
}

// problemsOf is why there is nothing to confirm.
func (list *sweepList) problemsOf(all CloseAll) []Problem {
	if list.nothing {
		return []Problem{{Text: "OpenAlgo lists no open position"}}
	}
	if !list.made {
		return nil
	}
	stay, soon := 0, false
	for _, p := range all.Positions {
		switch {
		case p.Sent():
			return nil
		case p.Stays != "":
			stay++
			soon = soon || p.Stays == staysEarlier
		}
	}
	switch {
	case soon:
		return nil // it can be over in a moment
	case stay > 0:
		return []Problem{{Text: "none of these positions can be closed now"}}
	}
	return []Problem{{Text: "there is nothing left to do"}}
}

// closeAllMissing is what a CloseAll cannot do without and still waits for.
func (list *sweepList) closeAllMissing(all CloseAll) []string {
	switch {
	case list.base.orders.At.IsZero():
		return []string{theOrderBook}
	case !list.made:
		return []string{thePositionBook}
	case !slices.ContainsFunc(all.Positions, SweepPosition.Sent):
		return []string{earlierOrders}
	}
	return nil
}

const (
	thePositionBook = "the position book"
	earlierOrders   = "an earlier order"
)

// closeAllLate is what to say when something of that did not come in time.
func (list *sweepList) closeAllLate() map[string]Problem {
	const still = ". The positions can still be closed one by one with c"
	const readAsNothing = " at all, although some were open a moment ago. Many brokers answer that when it could not be read" + still
	late := map[string]Problem{
		theOrderBook:    {Text: "OpenAlgo did not answer in time with the order book" + still},
		thePositionBook: {Text: "OpenAlgo did not answer in time with the position book" + still},
		earlierOrders:   {Text: "earlier orders from here for these positions are not over"},
	}
	if list.empty {
		late[theOrderBook] = Problem{Text: "OpenAlgo lists no order" + readAsNothing}
	}
	if list.emptyPositions {
		late[thePositionBook] = Problem{Text: "OpenAlgo lists no position" + readAsNothing}
	}
	return late
}

// detailsMissing reports whether the details of a listed contract may still arrive. They
// say whether it is a coin and how large one order may be.
func detailsMissing(all CloseAll, view *desk.Snapshot) bool {
	return slices.ContainsFunc(all.Positions, func(p SweepPosition) bool {
		_, known := view.Instruments[p.Ref]
		_, refused := view.Unknown[p.Ref]
		return !known && !refused
	})
}

// closingAll warns about what goes with the positions, and about what stays.
func (w *warner) closingAll(all CloseAll) {
	listed := map[market.Key]bool{}
	own, stops := 0, 0
	var unsure []string
	for _, p := range all.Positions {
		listed[keyOf(p.Position)] = true
		if !p.Sent() {
			continue
		}
		if open := openRows(p.Orders); len(open) > 0 {
			own++
			stops += lastIf(slices.ContainsFunc(open, isStop))
		}
		if w.desk.Markets[p.Exchange] == market.MarketUnknown && !market.Lookup(p.Exchange).AlwaysOpen && !slices.Contains(unsure, p.Exchange) {
			unsure = append(unsure, p.Exchange)
		}
	}
	running := 0
	for _, s := range w.desk.Strategies.Rows {
		running += lastIf(s.RunID != 0)
	}
	if running > 0 {
		w.warn(WarnStrategies, LevelMustAccept, "%s running. If %s one of these, its own exit can later open a new position. Stop it first.",
			some(running, "strategy is", "strategies are"), oneOr(running, "it holds", "one of them holds"))
	}
	if own > 0 {
		text := some(own, "position has open orders of its own", "positions have open orders of their own") + ". They are cancelled first"
		if stops > 0 {
			text += ", so for a few seconds " + oneOr(own, "it has", "they have") + " no stop. If its close then fails, " + oneOr(own, "it", "a position") + " stays open without one"
		}
		w.warn(WarnGap, LevelWarning, "%s.", text)
	}
	if n := w.sweep.appeared; n > 0 {
		w.warn(WarnAppeared, LevelWarning, "%s appeared since. %s open. Go back and begin again to include %s.",
			some(n, "more position has", "more positions have"), oneOr(n, "It stays", "They stay"), oneOr(n, "it", "them"))
	}
	if all.More > 0 {
		w.warn(WarnMore, LevelWarning, "%s not in this list. Do this again afterwards.", some(all.More, "more is", "more are"))
	}
	others := 0
	if w.desk.Orders.Mode == w.desk.Server.Mode {
		for _, o := range openRows(w.desk.Orders.Rows) {
			others += lastIf(!listed[market.NewKey(o.Ref, o.Product)])
		}
	}
	if others > 0 {
		w.warn(WarnOthersOpen, LevelWarning, "%s, and can open a new position. Cancel %s afterwards.",
			some(others, "open order on another contract or product stays", "open orders on other contracts or products stay"), oneOr(others, "it", "them"))
	}
	if w.sweep.emptyOrders {
		w.warn(WarnEmptyBook, LevelWarning, "The order book is empty. Some brokers also answer that when it could not be read. Look at your broker first if one of these positions has a stop.")
	}
	for _, name := range w.unread {
		switch name {
		case gttBook:
			w.warn(WarnNotRead, LevelWarning, "The standing orders could not be read. One on these positions would stay, and can open a new one.")
		case strategyBook:
			w.warn(WarnNotRead, LevelWarning, "The strategies could not be read. The exit of one that is running can later open a new position.")
		}
	}
	if len(unsure) > 0 {
		w.warn(WarnClosed, LevelWarning, "It is not known whether %s open. If %s closed, a close can be refused, also after its orders were cancelled.",
			enumerate(unsure)+oneOr(len(unsure), " is", " are"), oneOr(len(unsure), "it is", "one is"))
	}
}

func closeAllLine(r CloseAll) string {
	sent := 0
	for _, p := range r.Positions {
		sent += lastIf(p.Sent())
	}
	switch all := len(r.Positions) + r.More; {
	case sent < all:
		return fmt.Sprintf("close %d of %d positions", sent, all)
	case sent == 1:
		return "close the one open position"
	default:
		return fmt.Sprintf("close all %d positions", sent)
	}
}

// isCoin reports whether a full close sells the whole free balance of a coin. One without
// details may be one.
func isCoin(s *desk.Snapshot, ref market.Ref) bool {
	in := s.Instruments[ref]
	_, dated := market.ParseContract(ref.Symbol)
	return in.Kind == market.KindSpot || in.Kind == market.KindUnknown && market.Lookup(ref.Exchange).Kind == market.ExchangeCrypto && !dated
}

// ---------------------------------------------------------------------------
// The run
// ---------------------------------------------------------------------------

const (
	// closeGap is the least time between two closes. OpenAlgo has a limit of its own for
	// them, and one that it refuses would come after the stop is gone.
	closeGap = 600 * time.Millisecond
	// probeWait is how long a position with orders of its own waits for the last close on the
	// same exchange and product, and how long the run waits for an order book.
	probeWait = 5 * time.Second
	// lineFor is how long after its last cancel, or after its orders were seen as ended, a
	// position may still be closed. That is longer than its books are waited for, since the
	// server can be out of reach just then. A computer that slept is not to go on with it.
	lineFor = 30 * time.Second
	// answerSoon is how long the report still says that OpenAlgo takes no connection when a
	// close has left again. Most attempts are over sooner.
	answerSoon = 500 * time.Millisecond
)

// closeLine is one position of a CloseAll that is being closed.
type closeLine struct {
	position trade.Position      // the newest row from before it was closed
	orders   []*sweepLine        // its own, the stops last. They are in sweep.lines too
	size     decimal.NullDecimal // when the list was made, together with sweepLine.was
	begun    bool
	beganAt  time.Time
	request  *sentRequest // the close, or nil

	// left is how it ended without a close, and why. Zero while that is open.
	left    SweepEnd
	why     string
	private bool // why is a text of the server
	// flat is true once a position book proves that nothing is open, and blind when it was
	// closed although no order book showed whether its orders have ended.
	flat, blind bool
	// awayAt is when OpenAlgo was last out of reach: nobody knew its mode then.
	awayAt time.Time

	// What the position book says after one of its orders was filled. endedAt is when all of
	// them were seen as ended.
	endedAt time.Time
	until   time.Time // for how long a book may be waited for
	asked   int       // how often the trade book was asked for
	settled bool
	showsAt time.Time // when a book first showed the fill, or zero
	seen    decimal.NullDecimal
	seenAt  time.Time

	// What it says after the close. rest is what it still shows as open, and other is true when
	// that is certain and no size from before the close. zeroAt is when it first showed nothing.
	rest   decimal.NullDecimal
	restAt time.Time
	other  bool
	zeroAt time.Time
}

func (c *closeLine) key() market.Key { return keyOf(c.position) }

// leave ends the line without a close.
func (c *closeLine) leave(end SweepEnd, why string, private bool) {
	c.begun, c.left, c.why, c.private = true, end, why, private
}

// open lists the orders of the line that have not ended as far as anyone knows.
func (c *closeLine) open() []*sweepLine {
	return slices.DeleteFunc(slices.Clone(c.orders), func(l *sweepLine) bool { return l.row.Status.Ended() })
}

// working reports whether the line has begun and is not finished.
func (c *closeLine) working() bool { return c.begun && c.request == nil && c.left == 0 && !c.flat }

// closingNow reports whether a CloseAll is at a position at this moment.
func (e *engine) closingNow(mode trade.Mode, key market.Key) bool {
	return slices.ContainsFunc(e.sent, func(r *sentRequest) bool {
		return r.sweep != nil && r.Mode == mode && slices.ContainsFunc(r.sweep.closes, func(c *closeLine) bool { return c.working() && c.key() == key })
	})
}

// closeLines makes the lines of a confirmed CloseAll.
func (s *sweep) closeLines(all CloseAll, base baseline) {
	for _, p := range all.Positions {
		if !p.Sent() {
			s.stays = s.stays || openPosition(p.Position)
			continue
		}
		c := &closeLine{position: p.Position, size: base.sizes[keyOf(p.Position)]}
		for _, o := range p.Orders {
			l := &sweepLine{row: o, was: base.fills[o.ID]}
			c.orders, s.lines = append(c.orders, l), append(s.lines, l)
		}
		s.closes = append(s.closes, c)
	}
}

// runCloses closes the positions one after the other. One that has begun is always finished.
func (e *engine) runCloses(s *sweep) {
	for _, c := range s.closes {
		if !e.begin(s, c) {
			continue
		}
		for e.endOrders(s, c) && !e.sendClose(s, c) { // something was seen while the close waited
		}
	}
}

// look brings the run up to date, does something with it, and shows the result. This works
// also while the program ends, when nothing else does it.
func (e *engine) look(s *sweep, do func(view *desk.Snapshot, now time.Time)) {
	e.hold(func() {
		view, now := e.view(), time.Now()
		s.follow(view, now)
		do(view, now)
		s.sum(false)
		e.publish()
	})
}

// follow takes what the books of the desk say about the run.
func (s *sweep) follow(view *desk.Snapshot, now time.Time) {
	for _, c := range s.closes {
		if c.request != nil {
			c.request.follow(view, now)
		}
	}
	if s.over {
		return // what the trader does with the rest is not a part of it
	}
	s.know(view)
	away := errors.Is(sameMode(view.Server, s.parent.Mode), ErrModeUnknown)
	for _, c := range s.closes {
		if away {
			c.awayAt = now
		}
		if row, there := position(view, c.key()); there && c.request == nil && view.Positions.Mode == s.parent.Mode && row.Quantity.Valid {
			c.position = row
		}
	}
}

// follow does for one request what engine.step does for all of them.
func (r *sentRequest) follow(view *desk.Snapshot, now time.Time) {
	for _, o := range r.orders {
		if o.mode == view.Orders.Mode {
			o.saw(view.Orders.Rows, view.Orders.SentAt, now)
			o.row.Reason = cmp.Or(o.row.Reason, view.Orders.Reasons[o.id])
		}
	}
	r.overall()
	r.countLeft(view)
	r.tell(view)
}

// begin waits until it is the turn of a line. It returns false when nothing is done about it.
func (e *engine) begin(s *sweep, c *closeLine) (begun bool) {
	for read := false; ; {
		var wait time.Duration
		look := false
		e.look(s, func(view *desk.Snapshot, now time.Time) {
			if c.begun { // it was given up with all others
				return
			}
			if why, private := s.ends(view.Server, now); why != "" {
				s.skip(why, private)
				return
			}
			if wait = s.wait(view.Server, now, c); wait > 0 {
				return
			}
			fresh := e.readSince(orderBook, s.parent.Mode, now.Round(0).Add(-bookTime))
			if fresh {
				s.unreadAt = time.Time{}
			} else if s.unreadAt.IsZero() {
				s.unreadAt = now
			}
			open := len(c.open()) > 0
			refused, probe := s.tried(c, now)
			switch {
			case open && refused != "":
				c.leave(SweepKept, "the close of "+refused+" was refused on the same exchange and product", false)
				return
			case open && probe > 0:
				wait, look = min(probe, sweepEvery), true
				return
			case !fresh && now.Sub(s.unreadAt) < probeWait:
				wait, look = sweepEvery, true
				return
			case !fresh && open:
				c.leave(SweepKept, "the order book could not be read", false)
				return
			}
			if why := e.stays(c.asRow(), view, now); why != "" {
				c.leave(SweepKept, why, false)
				return
			}
			c.begun, c.beganAt = true, now
			c.flat = !openPosition(c.position) && !open && c.sinceMade() == nothingFilled
			begun = !c.flat
		})
		switch {
		case begun || wait <= 0:
			return begun
		case look && !read:
			read = true
			e.readNow(s, orderBook, probeWait)
		default:
			read = false
			s.pause(wait)
		}
	}
}

// asRow is the line as the review shows a position.
func (c *closeLine) asRow() SweepPosition {
	row := SweepPosition{Position: c.position, Closed: !openPosition(c.position)}
	for _, l := range c.orders {
		row.Orders = append(row.Orders, l.row)
	}
	return row
}

// tried says what became of the closes on the same exchange and product before a line. Only
// they can show that the market does not take one any more, such as after a square-off time.
// refused names one that was refused, and wait is how long to wait for the last one while
// none has filled yet, or for one that gets no connection.
func (s *sweep) tried(c *closeLine, now time.Time) (refused string, wait time.Duration) {
	filled := false
	for _, before := range s.closes {
		r := before.request
		if before == c {
			break
		}
		if r != nil && r.State == Sending && !r.missedAt.IsZero() {
			// The next one would be without its stop as well. An attempt that has left and is not
			// back after the time for a connection has got one.
			if !r.leftAt.After(r.missedAt) {
				return "", sweepEvery
			}
			if wait = r.leftAt.Add(probeWait + sweepEvery).Sub(now); wait > 0 {
				return "", wait
			}
			wait = 0
		}
		if r == nil || before.key().Exchange != c.key().Exchange || before.key().Product != c.key().Product {
			continue
		}
		switch {
		case r.State == Refused || r.State == NotSent || r.State == NotFound || unsure(r.State) && r.orders[0].refused:
			return before.position.Symbol, 0
		case r.State == Accepted && r.orders[0].row.Status == trade.OrderComplete:
			filled = true
		case r.State != NothingToClose:
			wait = r.Result.SentAt.Add(probeWait).Sub(now)
		}
	}
	if filled {
		wait = 0
	}
	return "", wait
}

// endOrders cancels the orders of a line and waits until they are known to have ended. It
// returns false when the position must not be closed.
func (e *engine) endOrders(s *sweep, c *closeLine) (ended bool) {
	for read := false; ; {
		var what verdict
		var wait time.Duration
		trades := false
		e.look(s, func(view *desk.Snapshot, now time.Time) {
			var l *sweepLine
			var at time.Time
			switch what, l, at = c.next(now); what {
			case cancelIt:
				if wait = s.pace(now, cancelGap, maxUnanswered); wait <= 0 {
					e.cancelLine(s, l, view, now)
				}
			case waitForPosition:
				if wait, trades = at.Sub(now), c.asksTrades(now); trades {
					c.asked++
				}
			}
		})
		switch {
		case what == closeIt || what == leaveIt:
			return what == closeIt
		case trades: // while the position book is not worth a look yet
			e.readNow(s, tradeBook, answerWait)
		case wait > 0:
			read = false
			s.pause(wait)
		case what == cancelIt:
		case read: // the books that were just read did not decide it
			read = false
			s.pause(sweepEvery)
		case what == waitForOrders:
			read = true
			e.readNow(s, orderBook, min(time.Until(c.until), probeWait))
		case what == waitForPosition:
			read = true
			e.readNow(s, positionBook, min(time.Until(c.until), probeWait))
		}
	}
}

// verdict is what to do next about a line that has begun.
type verdict uint8

const (
	cancelIt verdict = iota // one of its orders
	waitForOrders
	waitForPosition
	closeIt
	leaveIt
)

// askedAt is when the last cancel for the line left.
func (c *closeLine) askedAt() time.Time {
	last := c.beganAt
	for _, l := range c.orders {
		if l.request != nil {
			last = later(last, l.request.Result.SentAt)
		}
	}
	return last
}

// next looks at the orders of a line. Each one is cancelled when the one before is known to
// have ended. The first one that cannot be cancelled ends it, and the others stay then. at is
// when a position book has to be asked for that can show what they did.
func (c *closeLine) next(now time.Time) (what verdict, l *sweepLine, at time.Time) {
	leave := func(end SweepEnd, why string, private bool) (verdict, *sweepLine, time.Time) {
		c.leave(end, why, private)
		return leaveIt, nil, time.Time{}
	}
	last := c.askedAt()
	c.blind = false
	since := func(moment time.Time) time.Duration { return passed(now, moment) }
	// While OpenAlgo is out of reach nothing is decided without a book. One has a moment to
	// arrive when it is back.
	patience, tooLong := endFor, "it took too long, and the market may be somewhere else by now"
	if !c.awayAt.IsZero() && since(c.awayAt) < answerWait {
		patience, tooLong = lineFor, ErrModeUnknown.Error()
	}
	late := since(last) >= patience
	c.until = last.Add(patience)
	if c.endedAt.IsZero() && since(last) > lineFor {
		return leave(SweepKept, tooLong, false)
	}

	// stays is for the one that was cancelled first and is not known to have ended.
	stays := func(l *sweepLine) (verdict, *sweepLine, time.Time) {
		switch {
		case l.workedNow(now) && l.request.State == Accepted:
			return leave(SweepKept, "OpenAlgo accepted the cancel of its order, and it may still arrive. Look at the order", false)
		case l.workedNow(now):
			return leave(SweepKept, "it is not known whether the cancel of its order arrives, and it may still do so. Look at the order", false)
		}
		return leave(SweepKept, "no order book has shown whether the cancel of its order worked. Look at the order", false)
	}
	var waiting []*sweepLine // with a cancel, and nothing shows yet that it has worked
	for _, l := range c.open() {
		switch r := l.request; {
		case r == nil && len(waiting) == 0:
			return cancelIt, l, at
		case r == nil && !late:
			return waitForOrders, nil, at
		case r == nil && slices.ContainsFunc(waiting, func(l *sweepLine) bool {
			return isStop(l.row) && l.request.State == Accepted && !l.workedNow(now)
		}):
			return cancelIt, l, at // a stop is most probably gone, so the position has to be closed
		case r == nil:
			return stays(waiting[0]) // and the ones after it, the stops, are not touched
		case r.State == WrongMode:
			return leave(SweepWrongMode, "the cancel of its order was taken "+otherMode(r.Mode, r.Result.Mode), false)
		case r.State == NotSent && l.worked():
			return leave(SweepKept, r.Result.Message, true)
		case r.State == NotSent && late:
			return leave(SweepUnknown, strings.TrimSuffix(r.Result.Message, ".")+". No order book has shown its order since, so it was not closed. Look at both", true)
		case r.State == NotSent: // it may have been filled just then
			return waitForOrders, nil, at
		}
		waiting = append(waiting, l)
	}
	if len(waiting) > 0 && !late {
		return waitForOrders, nil, at
	}
	for _, l := range waiting {
		// One that was seen as open some time ago and not since is like one that was never seen.
		switch {
		case l.workedNow(now):
			return stays(l)
		case l.request.State != Accepted:
			return leave(SweepUnknown, "it is not known whether its order was cancelled, so it was not closed. Look at both", false)
		}
	}

	switch fills := c.sinceMade(); {
	case len(waiting) > 0 && fills == someFilled && since(last) < patience+probeWait:
		// The book that shows the fill was slow. The one that shows the end is on its way.
		c.until = last.Add(patience + probeWait)
		return waitForOrders, nil, at
	case len(waiting) > 0 && fills == someFilled:
		return leave(SweepUnknown, "one of its orders was filled, and it could not be seen whether another has ended. Look at both", false)
	case len(waiting) > 0:
		// The cancels were accepted, so its stop is most probably gone. The server works out the
		// size, so a close cannot open anything.
		c.blind = true
		return closeIt, nil, at
	case fills == nothingFilled:
		return closeIt, nil, at
	}
	if c.endedAt.IsZero() {
		c.endedAt = now
	}
	patience = max(patience, endFor+settleTime+sweepEvery) // a position book can take that long
	c.until = c.endedAt.Add(patience)
	switch waited := since(c.endedAt); {
	case c.flat:
		return leaveIt, nil, at
	case waited > lineFor:
		return leave(SweepKept, tooLong, false)
	case c.settled && now.Sub(c.showsAt) < settleTime:
		return waitForPosition, nil, c.showsAt.Add(settleTime) // OpenAlgo can still have the one from before that
	case c.settled:
		return closeIt, nil, at
	case waited < patience && c.seen.Valid: // the same again is enough
		return waitForPosition, nil, c.seenAt.Add(settleTime)
	case waited < patience:
		return waitForPosition, nil, c.endedAt.Add(settleTime)
	case c.sinceMade() == someFilled:
		return leave(SweepUnknown, "one of its orders was filled, and the position book does not show it. Look at the position", false)
	}
	return closeIt, nil, at
}

// filling is what the orders of a line have traded since the list was made.
type filling uint8

const (
	nothingFilled filling = iota
	perhapsFilled         // the broker does not say it of one that was cancelled
	someFilled
)

func (c *closeLine) sinceMade() filling {
	most := nothingFilled
	for _, l := range c.orders {
		most = max(most, l.sinceMade())
	}
	return most
}

func (l *sweepLine) sinceMade() filling {
	quantity, known := l.traded()
	_, told := filled(l.row)
	switch {
	case known && !quantity.Equal(l.was.Decimal): // one that is not known counts as nothing
		return someFilled
	case !told && l.row.Status == trade.OrderCancelled: // the trade book can be late too
		return perhapsFilled
	}
	return nothingFilled
}

// traded is how much of the order was traded, by the order book or else by the trade book.
func (l *sweepLine) traded() (quantity decimal.Decimal, known bool) {
	if quantity, known = filled(l.row); known {
		return quantity, true
	}
	return l.trades.Decimal, l.trades.Valid
}

// hidden lists its cancelled orders without a word about how much of them was traded.
func (c *closeLine) hidden() []*sweepLine {
	return slices.DeleteFunc(slices.Clone(c.orders), func(l *sweepLine) bool {
		_, known := l.traded()
		return known || l.row.Status != trade.OrderCancelled
	})
}

// asksTrades reports whether to read the trade book now. A second time only while that costs
// nothing.
func (c *closeLine) asksTrades(now time.Time) bool {
	return len(c.hidden()) > 0 && (c.asked == 0 || c.asked == 1 && now.Sub(c.endedAt) < settleTime)
}

// sawTrades takes a good read of the trade book.
func (s *sweep) sawTrades(b trade.TradeRows) {
	if s.over || b.Mode != s.parent.Mode {
		return
	}
	for _, c := range s.closes {
		if c.request != nil || c.endedAt.IsZero() || b.SentAt.Before(c.endedAt) {
			continue
		}
		for _, l := range c.hidden() {
			// Trades from before the list was made cannot be told from later ones.
			if sum := tradesOf(l.row, b.Rows); sum.Valid && (l.was.Valid || sum.Decimal.IsZero()) {
				l.trades = sum
			}
		}
	}
}

// sawPosition takes a good read of the position book. It has to show what the orders of the
// line have traded, before the server may work out a close from its own: that one can be a
// second older, and a broker can be later than that.
func (c *closeLine) sawPosition(b trade.PositionBook, mode trade.Mode, over bool) {
	read := b.Find(mode, c.position.Ref, c.position.Product)
	if read.Reading == trade.ReadFailed {
		return
	}
	size := read.Position.Quantity.Decimal // zero when it is not listed any more
	listed := read.Reading == trade.Reported || len(b.Rows) > 0
	if c.request != nil {
		if from, asks := c.asksPosition(); asks && !b.SentAt.Before(from) {
			c.sawRest(size, listed, b.SentAt, over)
		}
		return
	}
	if c.settled || c.endedAt.IsZero() || b.SentAt.Before(c.endedAt.Add(settleTime)) {
		return
	}
	done := false // whether its own orders have closed it, if nothing is held
	if c.size.Valid {
		after, known := c.after(), len(c.hidden()) == 0
		done = after.IsZero()
		fills := c.sinceMade()
		switch {
		case !listed && (fills != someFilled || !done):
			return // nobody knows whether an empty book could be read
		case !listed: // it can be, since the order book agrees, when it says so twice
		case known && size.Equal(after):
			if c.settled, c.flat = true, done; fills == someFilled {
				c.showsAt = b.SentAt
			}
			return
		case fills == someFilled && !size.Equal(after) && between(c.size.Decimal, size, after):
			c.seen = decimal.NullDecimal{} // it runs behind, also when it has a part of the fills
			return
		}
	}
	// Something else traded too, or it is not known what to expect. The same twice is then
	// taken for the truth.
	switch {
	case !c.seen.Valid || !c.seen.Decimal.Equal(size):
		c.seen, c.seenAt = decimal.NewNullDecimal(size), b.SentAt
	case b.SentAt.Sub(c.seenAt) >= settleTime:
		c.settled, c.flat = true, done && size.IsZero()
	}
}

// sawRest takes what the position book shows after the close. OpenAlgo works out the size of a
// close from a book that can be old, so what was left is only known from here. listed is false
// for a book without any row. When the run is over, only a position that is closed after all is
// news: anything else can be a new one.
func (c *closeLine) sawRest(size decimal.Decimal, listed bool, at time.Time, over bool) {
	late, even := c.late()
	// Any size on the way to zero can be from before the close.
	old := func(size decimal.Decimal) bool { return between(decimal.Zero, size, c.position.Quantity.Decimal) }
	switch {
	case !size.IsZero():
		c.zeroAt = time.Time{}
	case late && !even: // it is from before one of the fills
		return
	case listed && (c.request.State == NothingToClose || c.evens()):
		c.flat = true
		return
	case !listed && (!c.closed() || c.rest.Valid && !old(c.rest.Decimal)): // nobody knows whether an empty book could be read
		return
	case c.zeroAt.IsZero():
		c.zeroAt = at
		return
	case !listed && c.rest.Valid: // that was an old size, or this is no answer
		c.flat = at.Sub(c.zeroAt) >= bookTime
		return
	default: // the same twice, although something else traded too
		c.flat = at.Sub(c.zeroAt) >= settleTime
		return
	}
	switch {
	case over:
	case !c.rest.Valid || !c.rest.Decimal.Equal(size):
		c.rest, c.restAt, c.other = decimal.NewNullDecimal(size), at, false
	case at.Sub(c.restAt) >= settleTime:
		c.other = !old(size)
	}
}

// between reports whether a size is one on the way from another one to a third.
func between(from, size, to decimal.Decimal) bool {
	if from.GreaterThan(to) {
		from, to = to, from
	}
	return !size.LessThan(from) && !size.GreaterThan(to)
}

// sendClose sends the full close of a line. Its orders are gone by now, so it does not wait
// for the answers of others for long. It returns false when it is not the time for it any more.
func (e *engine) sendClose(s *sweep, c *closeLine) (sent bool) {
	since := time.Now()
	for {
		var wait time.Duration
		e.look(s, func(view *desk.Snapshot, now time.Time) {
			if what, _, _ := c.next(now); what != closeIt {
				return
			}
			bare := slices.ContainsFunc(c.orders, func(l *sweepLine) bool { return l.request != nil })
			if bare && errors.Is(sameMode(view.Server, s.parent.Mode), ErrModeUnknown) {
				wait = tick
				return
			}
			if wait = s.closePace(now, now.Sub(since) >= answerWait); wait > 0 {
				return
			}
			position := c.position
			if !openPosition(position) {
				position.Quantity = c.size // for the side, by which it is looked for when no answer comes
			}
			e.lastID++
			child := e.requestFor(e.lastID, Close{position}, s.parent.Mode, s.parent.changes, false, s.parent.Result.SentAt, view, now)
			child.parent, child.bare, c.request = s.parent, bare, child
			child.until = later(c.askedAt().Add(lineFor), now.Add(leaveTime))
			e.sent = slices.Insert(e.sent, 0, child)
			e.work.Go(func() { e.deliver(child) })
			sent = true
		})
		if wait <= 0 {
			return sent
		}
		s.pause(wait)
	}
}

// closePace returns how long a close has to wait. all is true when it waits for no answer any
// more.
func (s *sweep) closePace(now time.Time, all bool) time.Duration {
	most := maxUnanswered
	if all {
		most = len(s.unanswered()) + 1
	}
	return max(s.pace(now, 0, most), s.closedAt.Add(closeGap).Sub(now))
}

// asksPosition reports whether only a position book can still say what became of the position,
// and from when on: the close has filled, OpenAlgo found nothing to close, or no order book
// lists the order.
func (c *closeLine) asksPosition() (from time.Time, asks bool) {
	switch r := c.request; {
	case r == nil || c.flat || c.other:
		return time.Time{}, false
	case c.closed():
		return r.orders[0].endedAt.Add(settleTime), true
	case r.State == NothingToClose || r.State == Accepted && r.orders[0].row.ID == "":
		return r.since, true
	}
	return time.Time{}, false
}

// after is what its own orders have left of the position.
func (c *closeLine) after() decimal.Decimal {
	size := c.size.Decimal
	for _, l := range c.orders {
		quantity, _ := l.traded()
		size = size.Add(l.row.Side.Signed(quantity.Sub(l.was.Decimal)))
	}
	return size
}

// late reports whether one of its orders turned out to be filled after a blind close was
// sent. even is then whether these fills and that of the close have together closed the
// position, and nothing more. A position book can be from before one of them.
func (c *closeLine) late() (late, even bool) {
	if !c.blind || c.request == nil || c.sinceMade() != someFilled {
		return false, false
	}
	return true, c.evens()
}

// evens reports whether the fills of the close and of the other orders of the position add up
// to what was held.
func (c *closeLine) evens() bool {
	o := c.request.orders[0]
	quantity, known := filled(o.row)
	known = known || c.request.State != Accepted // then it has traded nothing
	return known && c.size.Valid && len(c.hidden()) == 0 && c.after().Add(o.Side.Signed(quantity)).IsZero()
}

// ---------------------------------------------------------------------------
// The report
// ---------------------------------------------------------------------------

// risky reports whether the position may have lost a stop: one was cancelled or may have been,
// or a cancel is on its way to one that is still there.
func (c *closeLine) risky(now time.Time) bool {
	works, _ := c.stopWorks(now)
	return slices.ContainsFunc(c.orders, func(l *sweepLine) bool {
		if !isStop(l.row) || l.row.Status.Ended() && l.row.Status != trade.OrderCancelled {
			return false
		}
		return !works || l.request != nil && l.request.State != NotSent
	})
}

// bare reports whether an order of the position was cancelled and none is left. stop is true
// when no stop is left of those that it had. unseen is true when nobody knows of an order
// whether it was cancelled.
func (c *closeLine) bare(now time.Time) (bare, stop, unseen bool) {
	gone, left := false, false
	stopGone, stopLeft := false, false // the second also when one may be left
	for _, l := range c.orders {
		switch {
		case l.row.Status == trade.OrderCancelled && l.request != nil:
			gone, stopGone = true, stopGone || isStop(l.row)
		case !l.row.Status.Ended():
			left, stopLeft = true, stopLeft || isStop(l.row)
			unseen = unseen || !l.works(now)
		}
	}
	stop = stopGone && !stopLeft
	return gone && !left || stop, stop, unseen
}

// stopWorks reports whether the position still has every stop that it had, as far as the order
// book said after the last thing that was done to them. part is true when only some are left.
func (c *closeLine) stopWorks(now time.Time) (all, part bool) {
	works, gone, unseen := false, false, false
	for _, l := range c.orders {
		switch {
		case !isStop(l.row):
		case l.works(now):
			works = true
		case l.row.Status == trade.OrderCancelled:
			gone = true
		case !l.row.Status.Ended():
			unseen = true
		}
	}
	return works && !gone && !unseen, works && gone
}

// closed reports whether the close of the line has filled. Whether nothing is left is another
// question, see sawRest.
func (c *closeLine) closed() bool {
	r := c.request
	return r != nil && r.State == Accepted && r.orders[0].row.Status == trade.OrderComplete
}

// end works out what became of the position as it is known now. last is true when nothing more
// is sent, and the books have been read for long enough.
func (c *closeLine) end(now time.Time, last bool, whole Report) SweepLine {
	bare, stopGone, unseen := c.bare(now)
	is := func(end SweepEnd, reason string, private bool) SweepLine {
		return SweepLine{Position: c.position, End: end, Reason: strings.TrimPrefix(because(reason), ": "), Private: private}
	}
	unknown := func(reason string, private bool) SweepLine {
		line := is(SweepUnknown, reason, private)
		line.Stop = c.risky(now)
		return line
	}
	// open is for a position that was not closed.
	open := func(end SweepEnd, reason string, private bool) SweepLine {
		works, part := c.stopWorks(now)
		if part {
			reason = "only a part of its stops is left" + because(reason)
		}
		line := is(end, reason, private)
		switch line.Stop = works; {
		case bare:
			line.End, line.Stop = SweepBare, stopGone
		case line.Stop || !unseen:
		case last: // the order may as well have been filled
			return unknown(reason, private)
		default:
			return is(SweepChecking, "", false)
		}
		return line
	}
	// look is for one that is closed, when nothing shows whether an order on it is gone.
	look := func(end SweepEnd, reason string) SweepLine {
		switch unseen := c.blind && len(c.open()) > 0; {
		case unseen && last:
			return is(SweepLook, "it could not be seen whether its order has ended: look at it", false)
		case unseen:
			return is(SweepChecking, "", false)
		}
		return is(end, reason, false)
	}
	r := c.request
	if r == nil {
		switch {
		case c.flat && c.sinceMade() == someFilled:
			return is(SweepBefore, "its own order closed it", false)
		case c.flat:
			return is(SweepBefore, "", false)
		case c.left == SweepUnknown:
			return unknown(c.why, c.private)
		case c.left == SweepWrongMode:
			return is(c.left, c.why, c.private)
		case c.left != 0 && !openPosition(c.position) && len(c.open()) > 0:
			return is(SweepLook, "it was closed before, and an order on it is still open and can open a new position", false)
		case c.left != 0:
			return open(c.left, c.why, c.private)
		case c.begun:
			return is(SweepSending, "its orders are cancelled first", false)
		}
		return is(SweepWaiting, "", false)
	}
	o := r.orders[0]
	const (
		together       = "one of its orders was filled at about the same time as its close. Look at the position"
		restsOnNothing = "the order that was to close it is still open and can open a new position"
	)
	late, even := c.late()
	if late && !unsure(r.State) && r.State != WrongMode && r.State != Queued && r.State != Accepted {
		switch {
		case even:
			return look(SweepBefore, "its own order closed it")
		case !last:
			return is(SweepChecking, "", false)
		}
		return unknown(together, false)
	}
	// unanswered is for a close that got no connection before. The trader has seen that the
	// position is open without its stop, and may be about to close it by hand.
	unanswered := func(reason string, line SweepLine) SweepLine {
		if !r.missedAt.IsZero() && c.risky(now) {
			line = is(SweepUnanswered, reason, false)
			line.Stop = true
		}
		return line
	}
	const noAnswer = "its close has left again, and there is no answer to it yet"
	switch r.State {
	case Sending:
		const again = "OpenAlgo takes no connection, so its close is tried again every second, for 30 seconds at most"
		switch line := is(SweepSending, again, false); {
		case r.missedAt.IsZero():
			return is(SweepSending, "", false)
		case r.leftAt.After(r.missedAt) && now.Sub(r.leftAt) >= answerSoon:
			return unanswered(noAnswer, is(SweepSending, "", false))
		case !stopGone:
			return unanswered(again, line)
		default:
			line.Stop = true
			return line
		}
	case WrongMode:
		reason := "its close was placed " + otherMode(whole.Mode, r.Result.Mode)
		if stopGone {
			reason += ", and its stop was cancelled before"
		}
		return is(SweepWrongMode, reason, false)
	case Queued:
		if bare {
			return open(SweepBare, "its close waits for approval in OpenAlgo, and can run at any later time", false)
		}
		return is(SweepQueued, "", false)
	case NothingToClose:
		switch {
		case c.flat:
			return look(SweepBefore, "")
		case !last:
			return is(SweepChecking, "", false)
		}
		return unknown("OpenAlgo found nothing to close. Look at your broker", false)
	case NotSent:
		return open(SweepStillOpen, r.Result.Message, true)
	case NotFound:
		return open(SweepStillOpen, "its close was most probably not placed"+because(o.message), true)
	case Refused:
		reason := "the broker rejected its close" + because(o.row.Reason)
		if o.row.Status == trade.OrderCancelled {
			reason = "its close was cancelled before it had filled"
		}
		return open(SweepStillOpen, reason, true)
	case Accepted:
		switch complete := c.closed(); {
		case c.flat && (complete || last): // the order book also says what is left on the contract
		case complete && c.other:
			return open(SweepStillOpen, "its close was filled, and the position book shows "+c.rest.Decimal.String(), true)
		case !last:
			return is(SweepChecking, "", false)
		case late && !even:
			return unknown(together, false)
		case complete && c.rest.Valid:
			return unknown("its close was filled, and the position book still shows "+c.rest.Decimal.String()+". Look at the position", true)
		case complete:
			return unknown("its close was filled, and no position book has shown it since. Look at the position", false)
		case o.row.ID == "":
			return unknown("its close was accepted, and the books do not show what became of it. Look at the position", false)
		case o.shownAt.Before(o.readAt) || passed(now, o.shownAt) > bookTime: // it may have filled since
			return unknown("its close was accepted, and the last order books do not show whether it has filled. Look at the order", false)
		case late: // its own order has closed it
			return is(SweepLook, restsOnNothing, false)
		default:
			return open(SweepStillOpen, "its close was accepted, and has not filled yet. Look at the order", false)
		}
		switch {
		case !c.closed() && o.row.ID != "":
			return is(SweepLook, restsOnNothing, false)
		case r.Left > 0:
			return is(SweepLook, some(r.Left, "order on it is", "orders on it are")+" still open and can open a new position", false)
		}
		return look(SweepClosed, "")
	}
	if !last {
		return unanswered(noAnswer, is(SweepChecking, "", false))
	}
	switch {
	case r.Astray != "":
		return unknown(strings.TrimSuffix(r.Astray, "."), false)
	case r.State == Found:
		return unknown("it is not certain, but an order that looks like its close is there. Look at the position", false)
	}
	return unknown("it is not known whether its close was placed. Look at the order book of your broker", false)
}

// found reports whether reading again can say nothing more about a line, or has gone on for
// long enough.
func (c *closeLine) found(s *sweep, now time.Time, limit time.Duration) bool {
	r := c.request
	if r == nil {
		// The cancel of an order that stayed may have arrived while others were closed.
		return now.Sub(s.sentAll) >= limit || !slices.ContainsFunc(c.open(), func(l *sweepLine) bool {
			return l.request != nil && l.request.State != NotSent && l.readAt.Before(s.sentAll)
		})
	}
	since := r.since
	if at, closed := r.closedAt(); closed {
		since = at
	}
	if unsure(r.State) && r.orders[0].refused && limit == endFor {
		limit += 2 * sweepEvery // only then it can be told that it was not placed
	}
	over := c.end(now, false, s.parent.Report).End.Over() && (!c.closed() || r.leftOrders != nil)
	return over || now.Sub(since) >= limit
}

// sumUpCloses is sumUp for the lines of a CloseAll.
func (r Report) sumUpCloses(of func(ends ...SweepEnd) []SweepLine) []string {
	var parts []string
	add := func(list []SweepLine, one, more string) {
		if len(list) > 0 {
			parts = append(parts, fmt.Sprintf("%d %s: %s.", len(list), oneOr(len(list), one, more), symbolsOf(list)))
		}
	}
	// Every position without its stop is named.
	alarm := func(list []SweepLine, one, more string) {
		if len(list) > 0 {
			parts = append(parts, fmt.Sprintf("%d %s: %s.", len(list), oneOr(len(list), one, more), strings.Join(symbolsIn(list), ", ")))
		}
	}
	split := func(list []SweepLine) (stops, others []SweepLine) {
		for _, l := range list {
			if l.Stop {
				stops = append(stops, l)
			} else {
				others = append(others, l)
			}
		}
		return stops, others
	}
	stops, others := split(of(SweepBare))
	missed, _ := split(of(SweepSending))
	risky, unknown := split(of(SweepUnknown))
	wrong := "answered " + otherMode(r.Mode, r.Result.Mode)
	alarm(of(SweepWrongMode), wrong, wrong)
	alarm(append(missed, stops...), "IS OPEN WITHOUT ITS STOP", "ARE OPEN WITHOUT THEIR STOPS")
	if len(missed) > 0 {
		parts = append(parts, "OpenAlgo takes no connection, so the close is tried again.")
	}
	add(others, "IS STILL OPEN, and its orders were cancelled", "ARE STILL OPEN, and their orders were cancelled")
	unanswered := of(SweepUnanswered)
	alarm(append(unanswered, risky...), "MAY BE OPEN WITHOUT ITS STOP", "MAY BE OPEN WITHOUT THEIR STOPS")
	if len(unanswered) > 0 {
		parts = append(parts, "There is no answer to the close yet. Look at the position before you close it yourself.")
	}
	add(unknown, "UNKNOWN", "UNKNOWN")
	add(of(SweepStillOpen), "STILL OPEN", "STILL OPEN")
	add(of(SweepQueued), "waits for approval in OpenAlgo", "wait for approval in OpenAlgo")
	add(of(SweepLook), "closed, but look at its orders", "closed, but look at their orders")
	add(of(SweepKept), "not closed", "not closed")
	if list := of(SweepNotSent); len(list) > 0 {
		parts = append(parts, fmt.Sprintf("%d not sent%s.", len(list), sameReason(list)))
	}
	switch closed := of(SweepClosed); {
	case len(closed) == len(r.Lines) && len(closed) == 1:
		parts = append(parts, "It is closed.")
	case len(closed) == len(r.Lines):
		parts = append(parts, fmt.Sprintf("All %d are closed.", len(closed)))
	case len(closed) > 0:
		parts = append(parts, fmt.Sprintf("%d closed.", len(closed)))
	}
	if before := of(SweepBefore); len(before) > 0 {
		parts = append(parts, fmt.Sprintf("%d %s closed before.", len(before), oneOr(len(before), "was", "were")))
	}
	return parts
}
