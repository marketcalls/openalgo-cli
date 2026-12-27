package ticket

import (
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// number names an order, or a standing one, in one mode.
type number struct {
	mode     trade.Mode
	standing bool
	id       string
}

// orders returns every order from here that is still of interest: those of the
// reports, and those whose report is gone but that a full close has to wait for.
func (e *engine) orders() []*sentOrder {
	list := slices.Clone(e.loose)
	for _, r := range e.sent {
		list = append(list, r.orders...)
	}
	return list
}

// reallyRead reports whether a read shows the book as it is. Many brokers answer a
// read that failed with an empty book, so only one that has an order seen before
// counts. The sandbox reads its own table.
func (e *engine) reallyRead(mode trade.Mode, standing bool, ids []string) bool {
	return mode == trade.ModeSandbox || slices.ContainsFunc(ids, func(id string) bool { return e.known[number{mode, standing, id}] })
}

func (e *engine) know(mode trade.Mode, standing bool, ids []string) {
	for _, id := range ids {
		if id != "" { // a row without a number proves nothing
			e.known[number{mode, standing, id}] = true
		}
	}
}

func orderIDs(rows []trade.OrderRow) []string {
	ids := make([]string, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	return ids
}

func gttIDs(rows []trade.GTT) []string {
	ids := make([]string, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	return ids
}

// sawOrders takes a good read of the order book that this package made.
func (e *engine) sawOrders(b trade.OrderRows) {
	ids := orderIDs(b.Rows)
	real := e.reallyRead(b.Mode, false, ids)
	e.know(b.Mode, false, ids)
	for _, o := range e.orders() {
		if o.mode == b.Mode {
			o.saw(b.Rows, b.SentAt, b.At)
		}
	}
	for _, r := range e.searched(b.Book) {
		switch was := r.Request.(type) {
		case Modify:
			r.lookForChange(was, b, real)
		case Cancel:
			r.lookForCancel(was, b, real)
		case CancelAll, CloseAll:
			// See sweep.saw.
		default:
			e.match(r, false, b.Book, real, ids, func(o *sentOrder, i int) bool { return o.looksLike(b.Rows[i]) }, nil)
		}
	}
	for _, r := range e.sent {
		if r.sweep != nil {
			r.sweep.saw(b)
		}
	}
	if !b.SentAt.Before(e.booksOf.orders.SentAt) { // two reads can be under way
		e.booksOf.orders = b
	}
}

// sawGTTs is like sawOrders, for the standing orders.
func (e *engine) sawGTTs(b trade.GTTBook) {
	ids := gttIDs(b.Rows)
	real := e.reallyRead(b.Mode, true, ids)
	e.know(b.Mode, true, ids)
	for _, r := range e.searched(b.Book) {
		row := func(id string) (trade.GTT, bool) {
			i := slices.Index(ids, id)
			if i < 0 {
				return trade.GTT{}, false
			}
			return b.Rows[i], true
		}
		switch was := r.Request.(type) {
		case PlaceGTT:
			e.match(r, true, b.Book, real, ids,
				func(_ *sentOrder, i int) bool { return canBeStanding(was.Order, b.Rows[i]) },
				func(_ *sentOrder, i int) bool { return besideStanding(was.Order, b.Rows[i]) })
			e.otherHalf(r, was.Order, b.Rows)
		case ModifyGTT:
			if now, there := row(was.Was.ID); there {
				r.lookForStandingChange(was, now, b.Book, real)
			}
		case CancelGTT:
			if now, there := row(was.Was.ID); there && !now.Active {
				r.finish(Accepted, "The list of standing orders says: "+now.Status+".")
			} else if there && real && r.missed(b.Book) {
				r.finish(NotFound, "")
			}
		}
	}
	e.booksOf.gtts = b
}

// sawStrategies takes a good read of the list of strategies.
func (e *engine) sawStrategies(book trade.Book, list []trade.Strategy) {
	for _, r := range e.sent {
		if r.State != Looking || book.SentAt.Before(r.since) {
			continue
		}
		runs := func(id int64) (run int64, there bool) {
			i := slices.IndexFunc(list, func(s trade.Strategy) bool { return s.ID == id })
			if i < 0 {
				return 0, false
			}
			return list[i].RunID, true
		}
		switch was := r.Request.(type) {
		case StartStrategy:
			if run, there := runs(was.Strategy.ID); there && run != 0 && run != r.wasRun {
				r.finish(Found, "")
			}
		case StopStrategy:
			if run, there := runs(was.Strategy.ID); there && run != was.Run.ID {
				r.finish(Accepted, "The run has ended.")
			}
		}
	}
	e.booksOf.strategies, e.booksOf.listed = list, book
}

// searched lists the requests that a read of a book can say something about.
func (e *engine) searched(read trade.Book) []*sentRequest {
	return slices.DeleteFunc(slices.Clone(e.sent), func(r *sentRequest) bool {
		return r.State != Looking || r.Mode != read.Mode || read.SentAt.Before(r.since)
	})
}

// finish ends the search for what a change did. text is "" for the usual words.
func (r *sentRequest) finish(state ReportState, text string) { r.State, r.looked = state, text }

func (r *sentRequest) lookForChange(was Modify, b trade.OrderRows, real bool) {
	i := slices.IndexFunc(b.Rows, func(row trade.OrderRow) bool { return row.ID == was.Was.ID })
	if i < 0 {
		return
	}
	now, asked := b.Rows[i], was.Order
	changed := func(row trade.OrderRow) bool {
		return row.PriceType == asked.PriceType && row.Quantity.Equal(asked.Quantity) && shows(row.Price, asked.Price) && shows(row.Trigger, asked.Trigger)
	}
	switch hidden := changed(was.Was); {
	case hidden && !now.Status.Ended():
		// The book looks the same with the change and without it.
		r.finish(Unknown, "The order book has only two decimal places and does not say how much of an order is hidden, so it cannot show this change. "+wordsFor(was).before)
	case !hidden && changed(now):
		r.finish(Accepted, "The order book shows the new values.")
	case now.Status.Ended():
		r.finish(Unknown, "The order has ended: "+now.StatusText+". It is not known whether the change reached it before.")
	case real && r.missed(b.Book):
		r.finish(NotFound, "")
	}
}

// lookForStandingChange compares the list with what a change asked for. Some brokers
// list another limit than the one that was sent, so when only that was changed, a list
// without it says nothing.
func (r *sentRequest) lookForStandingChange(was ModifyGTT, now trade.GTT, read trade.Book, real bool) {
	changed := func(limits bool) bool {
		return listsStanding(was.Order, now, limits) && !listsStanding(was.Order, was.Was, limits)
	}
	switch {
	case changed(false) || changed(true):
		r.finish(Accepted, "The list of standing orders shows the new values.")
	case !listsStanding(was.Order, was.Was, false) && real && r.missed(read):
		r.finish(NotFound, "")
	}
}

// otherHalf names the second row of a standing order that the broker lists as two,
// one for each trigger.
func (e *engine) otherHalf(r *sentRequest, o trade.NewGTT, rows []trade.GTT) {
	if o.Kind != trade.GTTPair || len(r.Found) != 1 {
		return
	}
	first := slices.IndexFunc(rows, func(row trade.GTT) bool { return row.ID == r.Found[0] })
	if first < 0 || len(rows[first].Triggers) != 1 {
		return
	}
	taken := e.taken(r, true)
	for _, row := range rows {
		if !taken[row.ID] && len(row.Triggers) == 1 && canBeStanding(o, row) && !row.Triggers[0].Equal(rows[first].Triggers[0]) {
			r.Found = append(r.Found, row.ID)
			return
		}
	}
}

func (r *sentRequest) lookForCancel(was Cancel, b trade.OrderRows, real bool) {
	i := slices.IndexFunc(b.Rows, func(row trade.OrderRow) bool { return row.ID == was.Order.ID })
	if i < 0 {
		return
	}
	switch now := b.Rows[i]; {
	case now.Status == trade.OrderCancelled:
		r.finish(Accepted, "The order book shows the order as cancelled.")
	case now.Status.Ended():
		r.finish(Refused, "The order had ended before: "+now.StatusText+".")
	case real && r.missed(b.Book):
		r.finish(NotFound, "")
	}
}

// taken lists the numbers in the book that cannot be what a request made: those that
// were there before it, and those of other orders from here.
func (e *engine) taken(r *sentRequest, standing bool) map[string]bool {
	taken := map[string]bool{"": true}
	for _, id := range r.seen {
		taken[id] = true
	}
	for _, o := range e.orders() {
		if o.mode == r.Mode && o.standing == standing {
			taken[o.id] = true
		}
	}
	for _, other := range e.sent {
		_, one := other.Request.(PlaceGTT)
		if other.Mode != r.Mode || one != standing {
			continue
		}
		for _, id := range other.Found {
			taken[id] = true
		}
	}
	return taken
}

// match gives each order that is looked for a new row of the book that looks like
// it, one for each. While there is a new row beside it, which only could be it, the
// book does not prove that it is not there; beside is nil where that cannot be.
func (e *engine) match(r *sentRequest, standing bool, read trade.Book, real bool, ids []string, like, beside func(o *sentOrder, i int) bool) {
	taken := e.taken(r, standing)
	var others []*sentOrder
	for _, o := range e.orders() {
		if o.mode == r.Mode && o.standing == standing && o.state == Sending {
			others = append(others, o)
		}
	}
	for _, o := range r.orders {
		if o.state != Looking {
			continue
		}
		// One of the same that still has no answer can be the one in the book.
		if slices.ContainsFunc(others, func(other *sentOrder) bool {
			return other.Ref == o.Ref && other.Side == o.Side && (other.full || o.full || other.Quantity.Equal(o.Quantity))
		}) {
			continue
		}
		found := false
		for i, id := range ids {
			if !taken[id] && like(o, i) {
				o.state, o.id, found = Found, id, true
				r.Found = append(r.Found, id)
				taken[id] = true
				break
			}
		}
		open := beside != nil && slices.ContainsFunc(ids, func(id string) bool { return !taken[id] && beside(o, slices.Index(ids, id)) })
		if !found && !open && real && o.missed(read) && !r.astray {
			o.state = NotFound
		}
	}
	r.overall()
}

// giveUpOld ends the searches that took too long, and those of the last start that
// belong to another mode.
func (e *engine) giveUpOld(now time.Time) {
	mode := e.cfg.Desk.Snapshot().Server.Mode
	for _, r := range e.sent {
		if r.State != Looking || r.sweep != nil {
			continue
		}
		if now.Sub(r.since) >= LookFor || r.old && mode != trade.ModeUnknown && mode != r.Mode {
			r.giveUp()
			r.overall()
		}
	}
}
