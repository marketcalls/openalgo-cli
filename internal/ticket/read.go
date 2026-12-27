package ticket

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// bookName is one of the books that the engine reads for itself.
type bookName uint8

const (
	orderBook bookName = iota
	gttBook
	positionBook
	strategyBook
	tradeBook
)

// reader is one book, which is read once at a time.
type reader struct {
	busy  bool
	asked time.Time // when the last read began to wait for its turn
}

var errFault = errors.New("this program failed while it read")

// ask does one read in a goroutine of its own, and gives its result to done, with the
// lock held. The lock is held.
func (e *engine) ask(ctx context.Context, read func(ctx context.Context) error, done func(err error)) {
	e.background(func() {
		err := e.inTurn(ctx, read)
		e.mu.Lock()
		done(err)
		e.mu.Unlock()
		e.poke()
	})
}

// inTurn does one read once it is its turn.
func (e *engine) inTurn(ctx context.Context, read func(ctx context.Context) error) error {
	err := e.cfg.Pace.Wait(ctx, desk.LaneAccount)
	if err != nil {
		return err
	}
	err = errFault
	func() {
		defer func() {
			if fault := recover(); fault != nil {
				e.log.Error("a read failed", "reason", fmt.Sprint(fault), "stack", string(debug.Stack()))
			}
		}()
		err = read(ctx)
	}()
	e.cfg.Pace.Done(desk.LaneAccount, err)
	return err
}

// want reads a book, unless a read is under way or the last one is less than
// LookEvery old. A last one from before a moment is no reason to wait.
func (e *engine) want(name bookName, before time.Time, now time.Time) {
	r := e.reads[name]
	if e.run == nil || r.busy || !r.asked.Before(before) && now.Sub(r.asked) < LookEvery {
		return
	}
	r.busy, r.asked = true, now
	read, use := e.book(name)
	e.ask(e.run, read, func(err error) {
		r.busy = false
		if err == nil {
			use()
		}
	})
}

// readBook reads a book now and waits for it, also after Run has begun to end. The lock is
// not held.
func (e *engine) readBook(ctx context.Context, name bookName) error {
	e.mu.Lock()
	e.reads[name].asked = time.Now()
	read, use := e.book(name)
	e.mu.Unlock()
	err := e.inTurn(ctx, read)
	if err == nil {
		e.hold(use)
	}
	return err
}

// book returns how a book is read, and what is done with a good answer while the lock is
// held.
func (e *engine) book(name bookName) (read func(ctx context.Context) error, use func()) {
	records := e.cfg.Records
	switch name {
	case orderBook:
		var b trade.OrderRows
		read = func(ctx context.Context) error { b = records.OrderRows(ctx); return b.Err }
		use = func() { e.sawOrders(b) }
	case gttBook:
		var b trade.GTTBook
		mode := e.cfg.Desk.Snapshot().Server.Mode
		read = func(ctx context.Context) error {
			if b = records.GTTs(ctx); b.Unsupported {
				return nil
			}
			return b.Err
		}
		use = func() {
			if b.Unsupported {
				e.unsupported[mode] = true
			} else {
				e.sawGTTs(b)
			}
		}
	case positionBook:
		var b trade.PositionBook
		read = func(ctx context.Context) error { b = e.cfg.Server.Positions(ctx); return b.Err }
		use = func() {
			if b.SentAt.Before(e.booksOf.positions.SentAt) {
				return // two reads can be under way
			}
			e.booksOf.positions = b
			for _, o := range e.orders() {
				o.settle(b)
			}
			for _, r := range e.sent {
				if r.sweep != nil && b.Mode == r.Mode {
					r.sweep.sawPositions(b)
				}
			}
		}
	case tradeBook:
		var b trade.TradeRows
		read = func(ctx context.Context) error { b = records.TradeRows(ctx); return b.Err }
		use = func() {
			if b.SentAt.Before(e.booksOf.trades.SentAt) {
				return
			}
			e.booksOf.trades = b
			for _, r := range e.sent {
				if r.sweep != nil {
					r.sweep.sawTrades(b)
				}
			}
		}
	case strategyBook:
		var list []trade.Strategy
		var b trade.Book
		read = func(ctx context.Context) (err error) {
			b.SentAt = time.Now()
			list, err = records.Strategies(ctx)
			b.At = time.Now()
			return err
		}
		use = func() { e.sawStrategies(b, list) }
	}
	return read, use
}

// readSince reports whether a good read of a book in this mode began at or after a
// moment.
func (e *engine) readSince(name bookName, mode trade.Mode, moment time.Time) bool {
	var got trade.Mode
	var at time.Time
	switch name {
	case orderBook:
		got, at = e.booksOf.orders.Mode, e.booksOf.orders.SentAt
	case gttBook:
		got, at = e.booksOf.gtts.Mode, e.booksOf.gtts.SentAt
	case positionBook:
		got, at = e.booksOf.positions.Mode, e.booksOf.positions.SentAt
	case tradeBook:
		got, at = e.booksOf.trades.Mode, e.booksOf.trades.SentAt
	case strategyBook:
		got, at = mode, e.booksOf.listed.SentAt // the list is the same in both modes
	}
	return got == mode && !at.IsZero() && !at.Before(moment)
}

// startReads starts the reads that something waits for now. The lock is held.
func (e *engine) startReads(view *desk.Snapshot, now time.Time) {
	if r := e.review; r != nil && r.State != Blocked {
		for _, name := range e.needed(r, view) {
			// The run, the size of a position and the order to change can be another one
			// while the review is open.
			since := r.began
			if _, all := r.Request.(CloseAll); all && (name == positionBook || name == tradeBook) {
				since = r.list.base.at()
			}
			if keepsReading(r.Request, name) || !e.readSince(name, r.Mode, since) {
				e.want(name, since, now)
			}
		}
	}
	for _, r := range e.sent {
		if r.sweep != nil && !r.sweep.over {
			e.want(orderBook, time.Time{}, now)
		}
		if r.State != Looking {
			continue
		}
		switch r.Request.(type) {
		case PlaceGTT, ModifyGTT, CancelGTT:
			e.want(gttBook, r.since, now)
		case StartStrategy, StopStrategy:
			e.want(strategyBook, r.since, now)
		default:
			e.want(orderBook, r.since, now)
		}
	}
	for _, o := range e.orders() {
		if o.mode != view.Server.Mode || o.standing || !o.placed() || o.settled {
			continue
		}
		ended := !o.endedAt.IsZero()
		switch {
		case !ended && (o.full || now.Sub(o.since) < LookFor):
			e.want(orderBook, o.since, now)
		case ended && now.Sub(o.endedAt) >= settleTime && now.Sub(o.endedAt) < LookFor:
			e.want(positionBook, o.endedAt.Add(settleTime), now)
			if o.behind { // other orders may explain it
				e.want(orderBook, o.endedAt.Add(settleTime), now)
			}
		}
	}
	for _, r := range e.sent {
		at, closed := r.closedAt()
		if !closed || r.Mode != view.Server.Mode || now.Sub(at) >= LookFor {
			continue
		}
		if !e.readSince(orderBook, r.Mode, at) {
			e.want(orderBook, at, now)
		}
		if !view.GTTs.Unsupported && !e.readSince(gttBook, r.Mode, at) {
			e.want(gttBook, at, now)
		}
	}
}

// keepsReading reports whether a book is read again and again while a review is open.
func keepsReading(request Request, name bookName) bool {
	if sweeps(request) {
		return name == orderBook || name == positionBook
	}
	return name == strategyBook || name == positionBook || modifies(request)
}

// needed lists the books that a review wants from the time after it began.
func (e *engine) needed(r *openReview, view *desk.Snapshot) []bookName {
	mode := view.Server.Mode
	noOrders, noGTTs := view.Orders.Mode != mode || view.Orders.At.IsZero(), view.GTTs.Mode != mode || view.GTTs.At.IsZero()
	switch r.Request.(type) {
	case Place, PlaceBasket:
		return []bookName{orderBook}
	case PlaceSplit:
		if r.closing {
			return []bookName{orderBook, positionBook}
		}
		return []bookName{orderBook}
	case Close:
		list := []bookName{orderBook}
		if noGTTs && !view.GTTs.Unsupported {
			list = append(list, gttBook)
		}
		return list
	case Modify:
		return []bookName{orderBook}
	case Cancel:
		if noOrders {
			return []bookName{orderBook}
		}
	case CancelAll, CloseAll:
		list := []bookName{orderBook, strategyBook}
		if _, closes := r.Request.(CloseAll); !closes || !r.list.base.orders.At.IsZero() {
			list = append(list, positionBook)
		}
		if !r.list.made && r.list.base.asksTrades() {
			list = append(list, tradeBook)
		}
		if !view.GTTs.Unsupported {
			list = append(list, gttBook)
		}
		return list
	case PlaceGTT:
		if !view.GTTs.Unsupported {
			return []bookName{gttBook}
		}
	case ModifyGTT:
		if !view.GTTs.Unsupported {
			return []bookName{gttBook}
		}
	case CancelGTT:
		if noGTTs && !view.GTTs.Unsupported {
			return []bookName{gttBook}
		}
	case StartStrategy, StopStrategy:
		return []bookName{strategyBook}
	}
	return nil
}

// waitsFor lists the books that a review cannot do without. The others only have
// CostTime to arrive.
func (e *engine) waitsFor(r *openReview, view *desk.Snapshot, now time.Time) (missing []string, soon bool) {
	since := func(name bookName) bool { return e.readSince(name, r.Mode, r.began) }
	switch request := r.Request.(type) {
	case Place, PlaceBasket, PlaceSplit:
		if r.closing && !since(positionBook) {
			missing = append(missing, "the position book")
		}
		return missing, !since(orderBook) && now.Sub(r.began) < CostTime
	case CancelAll:
		if !r.list.made {
			missing = append(missing, theOrderBook)
		}
		return missing, now.Sub(r.began) < CostTime && len(e.unreadBooks(r, view)) > 0
	case CloseAll:
		wanted := len(e.unreadBooks(r, view)) > 0 || detailsMissing(request, view)
		return r.list.closeAllMissing(request), now.Sub(r.began) < CostTime && wanted
	case Modify:
		switch {
		case !changesQuantity(request, view):
			return nil, !since(orderBook) && now.Sub(r.began) < CostTime
		case !since(orderBook) || now.Sub(e.booksOf.orders.At) > DetailsTime:
			return []string{theOrderBook}, false
		}
		// Once a part is filled the quantity must not be changed any more.
		return nil, now.Sub(e.booksOf.orders.At) > bookTime
	case ModifyGTT:
		// It sends the triggers, the limits and the quantity again, so it has to know that
		// nobody has changed them since.
		if !since(gttBook) || now.Sub(e.booksOf.gtts.At) > DetailsTime {
			return []string{standingOrders}, false
		}
		return nil, now.Sub(e.booksOf.gtts.At) > bookTime
	case PlaceGTT:
		return nil, !since(gttBook) && now.Sub(r.began) < CostTime
	case StartStrategy, StopStrategy:
		if !since(strategyBook) {
			return []string{strategyList}, false
		}
		// A run can end and another begin while the review is open.
		return nil, now.Sub(e.booksOf.listed.At) > listTime
	}
	return nil, false
}

// modifies reports whether a request changes something that is already at the server.
func modifies(request Request) bool {
	switch request.(type) {
	case Modify, ModifyGTT:
		return true
	}
	return false
}

// changesQuantity reports whether a change sends another quantity than the order had
// when the trader looked at it, or has in the newest order book.
func changesQuantity(r Modify, view *desk.Snapshot) bool {
	now, there := orderNow(view, r.Was.ID)
	return !r.Order.Quantity.Equal(r.Was.Quantity) || there && !r.Order.Quantity.Equal(now.Quantity)
}

// orderNow returns the newest row of an order.
func orderNow(view *desk.Snapshot, id string) (row trade.OrderRow, there bool) {
	i := slices.IndexFunc(view.Orders.Rows, func(o trade.OrderRow) bool { return o.ID == id })
	if i < 0 {
		return trade.OrderRow{}, false
	}
	return view.Orders.Rows[i], true
}

const theOrderBook = "the order book"

// bookTime is how old the order book may be when the quantity of an order is changed, and
// the list of standing orders when one of them is.
const bookTime = 5 * time.Second

// listTime is how old the list of strategies may be when a run is stopped.
const listTime = 3 * time.Second
