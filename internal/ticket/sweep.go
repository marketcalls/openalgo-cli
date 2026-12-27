package ticket

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

const (
	// sweepFor is how long after Confirm another cancel may leave, by the clock on the
	// wall. The trader who reviewed the list may have changed the orders by then.
	sweepFor = 90 * time.Second
	// cancelGap is the least time between two cancels, and slowGap after one that
	// OpenAlgo has refused.
	cancelGap = 250 * time.Millisecond
	slowGap   = time.Second
	// answerWait is how long a cancel without an answer keeps the next one back, and
	// maxUnanswered is how many may be without one at the same time.
	answerWait    = 3 * time.Second
	maxUnanswered = 3
	// maxRefused is how many refusals in a row end it: the next would be refused too.
	maxRefused = 3
	// endFor is how long the order book is read after the last answer, every sweepEvery,
	// until it shows every order as ended. quitFor is the same when the program ends.
	endFor     = 10 * time.Second
	quitFor    = 3 * time.Second
	sweepEvery = time.Second
)

// ---------------------------------------------------------------------------
// The review
// ---------------------------------------------------------------------------

// sweepList is what the review of a CancelAll knows besides its rows.
type sweepList struct {
	had     bool // orders were open when it began
	made    bool // the rows are chosen, and none is added any more
	empty   bool // the newest book lists nothing at all, although there were open orders
	nothing bool // it lists no open order, and is believed
	// seen has every open order of the book that the rows were chosen from, and later the
	// open ones that have come since.
	seen, later map[string]bool
	nameless    int // open orders without a number
	appeared    int // how many of later are still open
}

func openRows(rows []trade.OrderRow) []trade.OrderRow {
	return slices.DeleteFunc(slices.Clone(rows), func(o trade.OrderRow) bool { return o.Status.Ended() })
}

// listOrders fills the request of a review with the orders to cancel, once, and brings
// their figures up to date after that. The rows come from a book that was asked for after
// the review began: what is on screen may be old. It reports whether the trader has to
// look again.
func (e *engine) listOrders(r *openReview, view *desk.Snapshot, now time.Time) (again bool) {
	list := &r.list
	if view.Server.Mode != r.Mode {
		return false
	}
	if !list.made {
		// The positions say which orders come last, so they have a moment to arrive.
		if e.readSince(orderBook, r.Mode, r.began) && (e.readSince(positionBook, r.Mode, r.began) || now.Sub(r.began) >= CostTime) {
			r.Request = list.choose(e.booksOf.orders.Rows, view, r.Mode)
		}
		return false
	}
	if view.Orders.Mode != r.Mode {
		return false
	}
	all := r.Request.(CancelAll)
	all.Orders = slices.Clone(all.Orders)
	for i, row := range all.Orders {
		if newest, there := orderNow(view, row.ID); there && !row.Status.Ended() {
			all.Orders[i] = newest
		}
	}
	r.Request = all
	list.appeared = 0
	for _, row := range openRows(view.Orders.Rows) {
		if row.ID == "" || list.seen[row.ID] {
			continue
		}
		list.appeared++
		if !list.later[row.ID] {
			list.later[row.ID], again = true, true
		}
	}
	return again
}

// choose makes the request from an order book.
func (list *sweepList) choose(rows []trade.OrderRow, view *desk.Snapshot, mode trade.Mode) CancelAll {
	list.seen, list.later, list.nameless = map[string]bool{}, map[string]bool{}, 0
	var orders []trade.OrderRow
	for _, row := range openRows(rows) {
		switch {
		case row.ID == "":
			list.nameless++
		case !list.seen[row.ID]:
			list.seen[row.ID] = true
			orders = append(orders, row)
		}
	}
	// Many brokers answer a read that failed with an empty book. The sandbox reads its own
	// table.
	list.empty = len(rows) == 0 && list.had && mode != trade.ModeSandbox
	list.nothing = len(orders) == 0 && !list.empty
	list.made = len(orders) > 0
	// When it ends in the middle, the stops are what should be left.
	slices.SortStableFunc(orders, func(a, b trade.OrderRow) int {
		last := func(o trade.OrderRow) int {
			if takesAway(view, o) {
				return 1
			}
			return 0
		}
		return last(a) - last(b)
	})
	more := max(len(orders)-MaxCancels, 0)
	return CancelAll{Orders: orders[:len(orders)-more], More: more}
}

func isStop(o trade.OrderRow) bool {
	return o.PriceType == trade.PriceStopLimit || o.PriceType == trade.PriceStopMarket
}

// takesAway reports whether an order takes away from an open position. While that
// is not known, a stop is taken for one.
func takesAway(view *desk.Snapshot, o trade.OrderRow) bool {
	if view.Positions.Mode != view.Server.Mode || view.Positions.At.IsZero() {
		return isStop(o)
	}
	held, there := position(view, market.NewKey(o.Ref, o.Product))
	if there && !held.Quantity.Valid {
		return isStop(o)
	}
	size := held.Quantity.Decimal
	return there && !size.IsZero() && o.Side == trade.ClosingSide(size)
}

// problems is why there is nothing to confirm.
func (list *sweepList) problems(all CancelAll) []Problem {
	switch {
	case list.nothing && list.nameless > 0:
		return []Problem{{Text: "OpenAlgo sent no number for the open orders, so they cannot be cancelled from here"}}
	case list.nothing:
		return []Problem{{Text: "OpenAlgo lists no open order"}}
	case list.made && len(openRows(all.Orders)) == 0:
		return []Problem{{Text: "there is nothing left to do"}}
	}
	return nil
}

// tooLate is what to say when no usable order book came in time.
func (list *sweepList) tooLate() Problem {
	const still = ". The orders can still be cancelled one by one"
	if list.empty {
		return Problem{Text: "OpenAlgo lists no order at all, although some were open a moment ago. Many brokers answer that when the order book could not be read" + still}
	}
	return Problem{Text: "OpenAlgo did not answer in time with the order book" + still}
}

// unreadBooks lists the books that would tell more about a CancelAll and that did not
// come in time.
func (e *engine) unreadBooks(r *openReview, view *desk.Snapshot) []bookName {
	var list []bookName
	for _, name := range []bookName{positionBook, gttBook, strategyBook} {
		if (name != gttBook || !view.GTTs.Unsupported) && !e.readSince(name, r.Mode, r.began) {
			list = append(list, name)
		}
	}
	return list
}

func some(n int, one, more string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, more)
}

// cancellingAll warns about what goes with the orders, and about what stays.
func (w *warner) cancellingAll(all CancelAll) {
	var stops, closed []string
	var of []market.Ref
	positions := map[market.Key]bool{}
	for i, o := range all.Orders {
		if o.Status.Ended() {
			continue
		}
		if isStop(o) && takesAway(w.desk, o) {
			stops, of = append(stops, fmt.Sprint(i+1)), append(of, o.Ref)
			positions[market.NewKey(o.Ref, o.Product)] = true
		}
		if w.desk.Markets[o.Exchange] == market.MarketClosed && !slices.Contains(closed, o.Exchange) {
			closed = append(closed, o.Exchange)
		}
	}
	names := strings.Join(namesOf(of), ", ")
	switch {
	case len(stops) == 1:
		w.warn(WarnStopsGo, LevelMustAccept, "Order %s is the stop of an open position: %s. That position has no stop then.", stops[0], names)
	case len(positions) == 1:
		w.warn(WarnStopsGo, LevelMustAccept, "Orders %s are stops of an open position: %s. That position has no stop then.", enumerate(stops), names)
	case len(stops) > 1:
		w.warn(WarnStopsGo, LevelMustAccept, "Orders %s are stops of open positions: %s. Those positions have no stop then.", enumerate(stops), names)
	}
	running := 0
	for _, s := range w.desk.Strategies.Rows {
		if s.RunID != 0 {
			running++
		}
	}
	if running > 0 {
		w.warn(WarnStrategies, LevelWarning, "%s running. Orders of a strategy can be in this list, and it can send new ones.", some(running, "strategy is", "strategies are"))
	}
	if n := w.sweep.appeared; n > 0 {
		w.warn(WarnAppeared, LevelWarning, "%s appeared since. %s open. Go back and begin again to include %s.",
			some(n, "more order has", "more orders have"), oneOr(n, "It stays", "They stay"), oneOr(n, "it", "them"))
	}
	if all.More > 0 {
		w.warn(WarnMore, LevelWarning, "%s not in this list. Do this again afterwards.", some(all.More, "more is", "more are"))
	}
	if n := w.sweep.nameless; n > 0 {
		w.warn(WarnMore, LevelWarning, "%s no number and cannot be cancelled from here.", some(n, "more has", "more have"))
	}
	for _, name := range w.unread {
		switch name {
		case positionBook:
			w.warn(WarnNotRead, LevelWarning, "The positions could not be read, so look for yourself whether an order is the stop of one.")
		case gttBook:
			w.warn(WarnNotRead, LevelWarning, "The standing orders could not be read. They stay, if there are any.")
		case strategyBook:
			w.warn(WarnNotRead, LevelWarning, "The strategies could not be read. One that is running can send new orders.")
		}
	}
	for _, exchange := range closed {
		w.warn(WarnClosed, LevelNote, "%s is closed now, so the broker may refuse the cancel.", exchange)
	}
	if standing := w.standingOnes(); standing > 0 {
		w.warn(WarnStanding, LevelNote, "%s.", some(standing, "standing order stays", "standing orders stay"))
	}
}

func (w *warner) standingOnes() int {
	n := 0
	if w.desk.GTTs.Mode == w.desk.Server.Mode {
		for _, g := range w.desk.GTTs.Rows {
			if g.Active {
				n++
			}
		}
	}
	return n
}

func oneOr(n int, one, more string) string {
	if n == 1 {
		return one
	}
	return more
}

// enumerate writes "1, 2 and 3".
func enumerate(words []string) string {
	last := len(words) - 1
	if last < 1 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:last], ", ") + " and " + words[last]
}

// ---------------------------------------------------------------------------
// The run
// ---------------------------------------------------------------------------

// sweep is a confirmed CancelAll. It is called so because a run is something of a
// strategy. Each cancel is a request like any other and leaves through deliver; its
// report is a line of the parent. Everything in it is guarded by engine.mu, except
// life and news.
type sweep struct {
	parent *sentRequest
	lines  []*sweepLine
	life   context.Context //nolint:containedctx // of Run
	news   chan struct{}   // has room for one: an answer, Halt or the end of the program

	halted  bool
	over    bool      // nothing about it changes any more
	leftAt  time.Time // when the last cancel left
	slow    bool      // OpenAlgo has refused one
	refused int       // how many it has refused in a row, and why the last one
	refusal string
	strayed bool      // an answer came in the other mode
	silent  time.Time // since when nothing new was heard of the mode
}

// sweepLine is one order of it.
type sweepLine struct {
	row     trade.OrderRow
	begun   bool
	request *sentRequest // the cancel for it, or nil. It can be one that the trader sent beside it
	// skipped is why no cancel is sent for it, private when the server said so.
	skipped string
	private bool
	// readAt is when the newest order book was asked for, and openAt is the same when that
	// one showed the order as open.
	readAt, openAt time.Time
}

// hold does something while it has the lock, and lets go of it whatever happens.
func (e *engine) hold(do func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	do()
}

// sweeping reports whether a CancelAll is not over yet.
func (e *engine) sweeping() bool {
	return slices.ContainsFunc(e.sent, func(r *sentRequest) bool { return r.sweep != nil && !r.sweep.over })
}

// startSweep begins to send what was confirmed. The lock is held.
func (e *engine) startSweep(r *openReview, all CancelAll, view *desk.Snapshot, now time.Time) {
	s := &sweep{life: e.run, news: make(chan struct{}, 1)}
	for _, row := range all.Orders {
		s.lines = append(s.lines, &sweepLine{row: row})
	}
	s.parent = &sentRequest{
		Report: Report{ID: r.ID, Request: r.Request, Line: line(r.Request, view), Mode: r.Mode, Result: trade.OrderResult{SentAt: now}},
		sweep:  s, changes: r.changes,
	}
	s.sum(false)
	e.sent = slices.Insert(e.sent, 0, s.parent)
	e.makeRoom()
	e.work.Go(func() { e.runSweep(s) })
}

func (e *engine) Halt(id uint64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range e.sent {
		if r.sweep != nil && r.ID == id {
			r.sweep.halted = true
			r.sweep.poke()
		}
	}
}

func (s *sweep) poke() {
	select {
	case s.news <- struct{}{}:
	default:
	}
}

// pause waits for some time, or until there is something new.
func (s *sweep) pause(d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-s.news:
	}
}

// runSweep sends the cancels one after the other, and then reads the order book until it
// shows what became of the orders. Run waits for it, so it also works while the program
// ends; then it sends nothing more.
func (e *engine) runSweep(s *sweep) {
	defer e.endSweep(s)
	defer func() {
		if fault := recover(); fault != nil {
			e.log.Error("cancelling all failed", "reason", fmt.Sprint(fault), "stack", string(debug.Stack()))
			e.hold(func() { s.skip("this program failed", false) })
		}
	}()
	stop := context.AfterFunc(s.life, s.poke)
	defer stop()
	for next := 0; next < len(s.lines); {
		var wait time.Duration
		e.hold(func() {
			view, now := e.view(), time.Now()
			s.know(view)
			if why, private := s.ends(view.Server, now); why != "" {
				s.skip(why, private)
				next = len(s.lines)
			} else if wait = s.wait(view.Server, now); wait <= 0 {
				e.cancelLine(s, s.lines[next], view, now)
				next++
			}
			s.sum(false)
			e.publish()
		})
		if wait > 0 {
			s.pause(wait)
		}
	}
	for !e.settled(s) {
		e.readOrders(s)
		if e.settled(s) {
			return
		}
		s.pause(sweepEvery)
	}
}

// ends returns why no further cancel may leave, or "".
func (s *sweep) ends(server desk.Server, now time.Time) (why string, private bool) {
	mode := otherModeNow(server, s.parent.changes)
	switch {
	case s.halted:
		return "stopped by you", false
	case s.life.Err() != nil:
		return "the program ended", false
	case now.Round(0).Sub(s.parent.Result.SentAt.Round(0)) > sweepFor:
		return "it took too long, and the orders may be others by now", false
	case errors.Is(mode, ErrModeUnknown):
		return "it is not known any more whether OpenAlgo is in live or sandbox mode", false
	case mode != nil, s.strayed:
		return "OpenAlgo changed its mode", false
	case s.refused >= maxRefused:
		return s.refusal, true
	case !s.silent.IsZero() && now.Sub(s.silent) >= ModeTime && !recent(server.ModeAt, now):
		return "OpenAlgo does not answer", false
	}
	return "", false
}

// wait returns how long the next cancel has to wait.
func (s *sweep) wait(server desk.Server, now time.Time) time.Duration {
	if !recent(server.ModeAt, now) {
		if s.silent.IsZero() {
			s.silent = now
		}
		return tick
	}
	s.silent = time.Time{}
	waiting := s.unanswered()
	if len(waiting) >= maxUnanswered {
		return sweepEvery // an answer ends the wait at once
	}
	gap := cancelGap
	if s.slow {
		gap = slowGap
	}
	wait := s.leftAt.Add(gap).Sub(now)
	if len(waiting) > 0 {
		last := waiting[len(waiting)-1]
		wait = max(wait, last.Result.SentAt.Add(answerWait).Sub(now))
	}
	return wait
}

// unanswered lists the cancels without an answer, the last one at the end.
func (s *sweep) unanswered() []*sentRequest {
	var list []*sentRequest
	for _, l := range s.lines {
		if l.request != nil && l.request.State == Sending {
			list = append(list, l.request)
		}
	}
	return list
}

// skip gives up every line that has not begun.
func (s *sweep) skip(why string, private bool) {
	for _, l := range s.lines {
		if !l.begun {
			l.begun, l.skipped, l.private = true, why, private
		}
	}
}

// cancelLine sends the cancel for one order, unless it has ended or one is on its way
// already. The lock is held.
func (e *engine) cancelLine(s *sweep, l *sweepLine, view *desk.Snapshot, now time.Time) {
	l.begun = true
	if l.row.Status.Ended() {
		return
	}
	for _, r := range e.sent {
		was, cancels := r.Request.(Cancel)
		if !cancels || was.Order.ID != l.row.ID || r.Mode != s.parent.Mode {
			continue
		}
		if r.State == Sending || r.State != NotSent && !r.Result.SentAt.Before(s.parent.Result.SentAt) {
			l.request = r
			return
		}
	}
	e.lastID++
	request := Cancel{Order: l.row}
	l.request = &sentRequest{
		Report: Report{ID: e.lastID, Request: request, Line: line(request, view), Mode: s.parent.Mode, Result: trade.OrderResult{SentAt: now}},
		parent: s.parent, changes: s.parent.changes,
	}
	e.sent = slices.Insert(e.sent, 0, l.request)
	child := l.request
	e.work.Go(func() { e.deliver(child) })
}

// answered takes note of the answer to one of its cancels.
func (s *sweep) answered(r *sentRequest) {
	switch r.State {
	case NotSent:
		s.slow, s.refusal = true, r.Result.Message
		s.refused++
	case WrongMode:
		s.strayed, s.parent.Result.Mode = true, r.Result.Mode
	default:
		s.refused = 0
	}
	s.sum(false)
	s.poke()
}

// know takes the orders that the desk already shows as ended: an update can be faster than
// a read.
func (s *sweep) know(view *desk.Snapshot) {
	if view.Orders.Mode != s.parent.Mode {
		return
	}
	for _, l := range s.lines {
		if row, there := orderNow(view, l.row.ID); there && row.Status.Ended() && !l.row.Status.Ended() {
			l.row = row
		}
	}
}

// saw takes a good read of the order book that this package made.
func (s *sweep) saw(b trade.OrderRows) {
	if s.over || b.Mode != s.parent.Mode {
		return
	}
	for _, l := range s.lines {
		if b.SentAt.Before(l.readAt) || l.row.Status.Ended() {
			continue
		}
		l.readAt, l.openAt = b.SentAt, time.Time{}
		i := slices.IndexFunc(b.Rows, func(row trade.OrderRow) bool { return row.ID == l.row.ID })
		if i < 0 {
			continue
		}
		if l.row = b.Rows[i]; !l.row.Status.Ended() {
			l.openAt = b.SentAt
		}
	}
}

// settled reports whether reading the order book again can say nothing more, or has gone
// on for long enough.
func (e *engine) settled(s *sweep) (done bool) {
	e.hold(func() {
		now, view := time.Now(), e.view()
		s.know(view)
		s.sum(false)
		e.publish()
		if len(s.unanswered()) > 0 {
			return
		}
		limit := endFor
		if s.life.Err() != nil {
			limit = quitFor
		}
		// Nothing can be read about an account that the server does not serve any more.
		gone := view.Server.Mode != trade.ModeUnknown && view.Server.Mode != s.parent.Mode
		done = true
		for _, l := range s.lines {
			if l.request == nil || l.end(false, s.parent.Report).End != SweepChecking {
				continue
			}
			refused := l.request.State == NotSent && l.stillOpen()
			done = done && (gone || refused || now.Sub(l.request.since) >= limit)
		}
	})
	return done
}

// readOrders reads the order book now. When the program ends it does not wait long.
func (e *engine) readOrders(s *sweep) {
	ctx, cancel := context.WithTimeout(context.Background(), endFor)
	defer cancel()
	stop := context.AfterFunc(s.life, func() { time.AfterFunc(quitFor, cancel) })
	defer stop()
	if err := e.readBook(ctx, orderBook); err != nil {
		e.log.Info("the order book could not be read after a cancel all", "error", err)
	}
}

// endSweep writes down what became of it. Nothing is read about it after that.
func (e *engine) endSweep(s *sweep) {
	e.hold(func() {
		s.sum(true)
		s.over = true
		s.parent.Result.EndedAt = time.Now()
		for _, l := range s.lines {
			if r := l.request; r != nil && r.parent == s.parent && r.State == Looking {
				r.State = Unknown
				if l.row.Status.Ended() {
					r.State = Accepted
				}
			}
		}
		// One without a certain outcome stays in the journal until the report is dismissed.
		e.sent = slices.DeleteFunc(e.sent, func(r *sentRequest) bool { return r.parent == s.parent && !unsure(r.State) })
		e.publish()
	})
	e.cfg.Desk.Refresh(desk.TopicOrders | desk.TopicPositions)
	_ = e.save()
	e.poke()
}

// ---------------------------------------------------------------------------
// The report
// ---------------------------------------------------------------------------

// stillOpen reports whether an order book from after the answer shows the order as open.
func (l *sweepLine) stillOpen() bool { return !l.openAt.IsZero() && !l.openAt.Before(l.request.since) }

// end works out what became of the order. last is true when nothing more is read.
func (l *sweepLine) end(last bool, whole Report) SweepLine {
	is := func(end SweepEnd, reason string, private bool) SweepLine {
		return SweepLine{Order: l.row, End: end, Reason: strings.TrimPrefix(because(reason), ": "), Private: private}
	}
	r, status := l.request, l.row.Status
	switch {
	case r != nil && r.State == WrongMode:
		return is(SweepWrongMode, "the cancel was taken "+otherMode(whole.Mode, r.Result.Mode), false)
	case status == trade.OrderComplete:
		return is(SweepFilled, "", false)
	case status == trade.OrderCancelled && r != nil:
		if part := l.row.Filled.Decimal; part.IsPositive() {
			return is(SweepCancelled, fmt.Sprintf("%s of %s was filled before", part, l.row.Quantity), true)
		}
		return is(SweepCancelled, "", false)
	case status.Ended():
		return is(SweepBefore, "", false)
	case l.skipped != "":
		return is(SweepNotSent, l.skipped, l.private)
	case r == nil:
		return is(SweepWaiting, "", false)
	case r.State == Sending:
		return is(SweepSending, "", false)
	case !last:
		return is(SweepChecking, "", false)
	}
	switch open := l.stillOpen(); {
	case r.State == NotSent && open:
		return is(SweepStillOpen, r.Result.Message, true)
	case r.State == NotSent:
		return is(SweepNotSent, r.Result.Message, true)
	case r.State == Accepted && open:
		return is(SweepStillOpen, "OpenAlgo accepted the cancel, and it may still arrive. Look at the order", false)
	case open:
		return is(SweepStillOpen, "it is not known whether the cancel arrived, and it may still do so. Look at the order", false)
	case l.readAt.Before(r.since):
		return is(SweepUnknown, "the order book could not be read. Look at the order book of your broker", false)
	}
	return is(SweepUnknown, "the order book does not list it any more. Look at the order book of your broker", false)
}

// sum works out the lines of the report, its state and its text.
func (s *sweep) sum(last bool) {
	if s.over {
		return
	}
	r := &s.parent.Report
	r.Lines = make([]SweepLine, len(s.lines))
	count, good := map[SweepEnd]int{}, 0
	for i, l := range s.lines {
		r.Lines[i] = l.end(last, *r)
		count[r.Lines[i].End]++
		if r.Lines[i].End.Good() {
			good++
		}
	}
	switch {
	case count[SweepWaiting]+count[SweepSending] > 0:
		r.State = Sending
	case count[SweepChecking] > 0 || !last:
		r.State = Looking
	case count[SweepWrongMode] > 0:
		r.State = WrongMode
	case count[SweepUnknown] > 0:
		r.State = Unknown
	case good == len(r.Lines):
		r.State = Accepted
	case good > 0:
		r.State = Partly
	default:
		r.State = NotSent
	}
	r.Text = r.sumUp()
}

// Running reports whether this is a CancelAll that is not over yet.
func (r Report) Running() bool { return r.Lines != nil && !r.State.Ended() }

// Waits reports whether something of a CancelAll is still to be sent.
func (r Report) Waits() bool {
	return slices.ContainsFunc(r.Lines, func(l SweepLine) bool { return l.End == SweepWaiting })
}

// sumUp says how the lines stand, what needs the trader first. It goes by nothing but the
// lines, so that it hides what they hide.
func (r Report) sumUp() string {
	of := func(ends ...SweepEnd) (list []SweepLine) {
		for _, l := range r.Lines {
			if slices.Contains(ends, l.End) {
				list = append(list, l)
			}
		}
		return list
	}
	var parts []string
	for _, bad := range []struct {
		end   SweepEnd
		words string
	}{
		{SweepWrongMode, "cancelled " + otherMode(r.Mode, r.Result.Mode)},
		{SweepUnknown, "UNKNOWN"},
		{SweepStillOpen, "STILL OPEN"},
		{SweepFilled, "FILLED before it was cancelled"},
	} {
		if list := of(bad.end); len(list) > 0 {
			parts = append(parts, fmt.Sprintf("%d %s: %s.", len(list), bad.words, symbolsOf(list)))
		}
	}
	if list := of(SweepNotSent); len(list) > 0 {
		why := because(list[0].Reason)
		if slices.ContainsFunc(list, func(l SweepLine) bool { return l.Reason != list[0].Reason }) {
			why = ""
		}
		parts = append(parts, fmt.Sprintf("%d not sent%s.", len(list), why))
	}
	cancelled, before, open := of(SweepCancelled), of(SweepBefore), of(SweepWaiting, SweepSending, SweepChecking)
	switch {
	case len(cancelled) == len(r.Lines) && len(cancelled) == 1:
		parts = append(parts, "It is cancelled.")
	case len(cancelled) == len(r.Lines):
		parts = append(parts, fmt.Sprintf("All %d are cancelled.", len(cancelled)))
	case len(cancelled) > 0:
		parts = append(parts, fmt.Sprintf("%d cancelled.", len(cancelled)))
	}
	if len(before) > 0 {
		parts = append(parts, fmt.Sprintf("%d had ended before.", len(before)))
	}
	if partly := slices.DeleteFunc(slices.Clone(cancelled), func(l SweepLine) bool { return l.Reason == "" }); len(partly) > 0 {
		parts = append(parts, fmt.Sprintf("%s filled in part before.", some(len(partly), "of them was", "of them were")))
	}
	switch waiting := len(of(SweepWaiting)); {
	case r.State == Sending:
		parts = append(parts, fmt.Sprintf("Now at %d of %d.", len(r.Lines)-waiting, len(r.Lines)))
	case len(open) > 0:
		parts = append(parts, fmt.Sprintf("%d being checked in the order book.", len(open)))
	}
	return strings.Join(parts, " ")
}

// namesOf lists the symbols of some contracts, each once. Two exchanges can list the same
// one, and then it is named with its exchange.
func namesOf(refs []market.Ref) []string {
	var names []string
	for i, ref := range refs {
		if slices.Contains(refs[:i], ref) {
			continue
		}
		name := ref.Symbol
		if slices.ContainsFunc(refs, func(other market.Ref) bool { return other.Symbol == ref.Symbol && other != ref }) {
			name = ref.Name()
		}
		names = append(names, name)
	}
	return names
}

// symbolsOf names the contracts of some lines, the first three of them.
func symbolsOf(lines []SweepLine) string {
	refs := make([]market.Ref, len(lines))
	for i, l := range lines {
		refs[i] = l.Order.Ref
	}
	names := namesOf(refs)
	if len(names) > 3 {
		names = append(names[:3], fmt.Sprintf("and %d more", len(names)-3))
	}
	return strings.Join(names, ", ")
}

// progress is what the journal says about it while it runs.
func (s *sweep) progress() string {
	done, at := 0, s.lines[0].row.Ref
	for i, l := range s.lines {
		if l.begun {
			at = l.row.Ref
		}
		if s.parent.Lines[i].End.Over() {
			done++
		}
	}
	return fmt.Sprintf("%s: %d done, then at %s on %s", s.parent.Line, done, at.Symbol, at.Exchange)
}
