package ticket

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

const (
	modeChanged = "OpenAlgo changed its mode"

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

// sweepList is what the review of a CancelAll or a CloseAll knows besides its rows.
type sweepList struct {
	had     bool // orders were open when it began
	made    bool // the rows are chosen, and none is added any more
	empty   bool // the newest order book lists nothing at all, although there were open orders
	nothing bool // the newest book lists nothing open, and is believed
	// seen has every open row of the book that the rows were chosen from, and later the open
	// ones that have come since.
	seen, later map[string]bool
	nameless    int // open orders without a number
	appeared    int // how many of later are still open

	// These are only for a CloseAll.
	base           baseline
	hadPositions   bool // positions were open when it began
	emptyPositions bool // the newest position book lists nothing at all, although there were some
	emptyOrders    bool // the order book lists nothing at all, and nothing speaks against it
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

// sweep is a confirmed CancelAll or CloseAll. It is called so because a run is something of
// a strategy. Each cancel and each close is a request like any other and leaves through
// deliver; its report is a line of the parent. Everything in it is guarded by engine.mu,
// except life and news.
type sweep struct {
	parent *sentRequest
	lines  []*sweepLine    // every order that it cancels
	closes []*closeLine    // the positions of a CloseAll, or nil
	life   context.Context //nolint:containedctx // of Run
	news   chan struct{}   // has room for one: an answer, Halt or the end of the program

	stays    bool // the list has a position that is open and is not closed
	halted   bool
	over     bool      // it sends nothing more, and reads nothing of its own
	leftAt   time.Time // when the last request left
	closedAt time.Time // when the last close left
	unreadAt time.Time // since when no order book could be read
	queued   string    // a contract whose close waits for approval
	slow     bool      // OpenAlgo has refused one
	refused  int       // how many it has refused in a row, and why the last one
	refusal  string
	strayed  bool      // an answer came in the other mode
	other    bool      // the server was seen in the other mode
	silent   time.Time // since when nothing new was heard of the mode
	sentAll  time.Time // when nothing more was to be sent
}

// sweepLine is one order of it.
type sweepLine struct {
	row     trade.OrderRow
	was     decimal.NullDecimal // for a CloseAll: how much was filled when the list was made
	trades  decimal.NullDecimal // the same by the trade book when it had ended, if the order book is silent
	begun   bool
	request *sentRequest // the cancel for it, or nil. It can be one that the trader sent beside it
	// skipped is why no cancel is sent for it, private when the server said so.
	skipped string
	private bool
	// readAt is when the newest order book was asked for, and openAt is the same when that
	// one showed the order as open.
	readAt, openAt time.Time
	// workedAt is when the newest order book that shows it as open was asked for, also when a
	// later one does not list it.
	workedAt time.Time
}

// hold does something while it has the lock, and lets go of it whatever happens.
func (e *engine) hold(do func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	do()
}

// sweeping reports whether a CancelAll or a CloseAll is not over yet.
func (e *engine) sweeping() bool {
	return slices.ContainsFunc(e.sent, func(r *sentRequest) bool { return r.sweep != nil && !r.sweep.over })
}

// startSweep begins to send what was confirmed. The lock is held.
func (e *engine) startSweep(r *openReview, view *desk.Snapshot, now time.Time) {
	s := &sweep{life: e.run, news: make(chan struct{}, 1)}
	switch all := r.Request.(type) {
	case CancelAll:
		for _, row := range all.Orders {
			s.lines = append(s.lines, &sweepLine{row: row})
		}
	case CloseAll:
		s.closeLines(all, r.list.base)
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

// runSweep sends the requests one after the other, and then reads the books until they show
// what became of the orders and positions. Run waits for it, so it also works while the
// program ends; then it begins nothing more.
func (e *engine) runSweep(s *sweep) {
	defer e.endSweep(s)
	defer func() {
		if fault := recover(); fault != nil {
			e.log.Error("a cancel all or close all failed", "reason", fmt.Sprint(fault), "stack", string(debug.Stack()))
			e.hold(func() { s.skip("this program failed", false) })
		}
	}()
	stop := context.AfterFunc(s.life, s.poke)
	defer stop()
	if s.closes != nil {
		e.runCloses(s)
	} else {
		e.runCancels(s)
	}
	e.hold(func() { s.sentAll = time.Now() })
	for !e.settled(s) {
		e.readOrders(s)
		wait := sweepEvery
		if from, asks := e.asksPosition(s); asks && time.Until(from) > 0 {
			wait = min(wait, time.Until(from))
		} else if asks {
			e.readNow(s, positionBook, probeWait)
		}
		if e.settled(s) {
			return
		}
		s.pause(wait)
	}
}

// asksPosition is asksPosition of the first position that needs a position book.
func (e *engine) asksPosition(s *sweep) (from time.Time, asks bool) {
	e.hold(func() {
		for _, c := range s.closes {
			if at, does := c.asksPosition(); does && (!asks || at.Before(from)) {
				from, asks = at, true
			}
		}
	})
	return from, asks
}

func (e *engine) runCancels(s *sweep) {
	for next := 0; next < len(s.lines); {
		var wait time.Duration
		e.hold(func() {
			view, now := e.view(), time.Now()
			s.know(view)
			if why, private := s.ends(view.Server, now); why != "" {
				s.skip(why, private)
				next = len(s.lines)
			} else if wait = s.wait(view.Server, now, nil); wait <= 0 {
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
}

// ends returns why no further cancel may leave, or "".
func (s *sweep) ends(server desk.Server, now time.Time) (why string, private bool) {
	mode := s.otherMode(server)
	switch {
	case s.halted:
		return "stopped by you", false
	case s.life.Err() != nil:
		return "the program ended", false
	case passed(now, s.parent.Result.SentAt) > sweepFor && s.closes != nil:
		return "it took too long, and the prices may be somewhere else by now", false
	case passed(now, s.parent.Result.SentAt) > sweepFor:
		return "it took too long, and the orders may be others by now", false
	case s.queued != "":
		return "the close of " + s.queued + " waits for approval in OpenAlgo, so expect the same for these", false
	case s.strayed:
		return modeChanged, false
	case errors.Is(mode, ErrModeUnknown):
		return "it is not known any more whether OpenAlgo is in live or sandbox mode", false
	case errors.Is(mode, ErrModeLost):
		return "it was not known for a while whether OpenAlgo is in live or sandbox mode", false
	case mode != nil:
		return modeChanged, false
	case s.refused >= maxRefused:
		return s.refusal, true
	case !s.silent.IsZero() && now.Sub(s.silent) >= ModeTime && !recent(server.ModeAt, now):
		return "OpenAlgo does not answer", false
	}
	return "", false
}

// otherMode is otherModeNow for the requests of a run. It does not say that the mode has
// changed when that was never seen.
func (s *sweep) otherMode(server desk.Server) error {
	err := otherModeNow(server, s.parent.changes)
	if errors.Is(err, ErrModeChanged) && server.Mode == s.parent.Mode && !s.other {
		return ErrModeLost
	}
	return err
}

// wait returns how long the next line has to wait. closes is the position of a CloseAll that
// is next, or nil.
func (s *sweep) wait(server desk.Server, now time.Time, closes *closeLine) time.Duration {
	if !recent(server.ModeAt, now) {
		if s.silent.IsZero() {
			s.silent = now
		}
		return tick
	}
	s.silent = time.Time{}
	switch {
	case closes == nil:
		return s.pace(now, cancelGap, maxUnanswered)
	case len(closes.open()) > 0: // it needs two requests, and gives up a stop with the first
		return s.pace(now, cancelGap, maxUnanswered-1)
	}
	return max(s.pace(now, cancelGap, maxUnanswered), s.closePace(now, false))
}

// pace returns how long the next request has to wait for those before it. Fewer than most may
// be without an answer.
func (s *sweep) pace(now time.Time, gap time.Duration, most int) time.Duration {
	waiting := s.unanswered()
	if len(waiting) >= most {
		return sweepEvery // an answer ends the wait at once
	}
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

// unanswered lists the requests without an answer, the last one at the end.
func (s *sweep) unanswered() []*sentRequest {
	var list []*sentRequest
	for _, l := range s.lines {
		if l.request != nil && l.request.State == Sending {
			list = append(list, l.request)
		}
	}
	for _, c := range s.closes {
		if c.request != nil && c.request.State == Sending {
			list = append(list, c.request)
		}
	}
	slices.SortStableFunc(list, func(a, b *sentRequest) int { return a.Result.SentAt.Compare(b.Result.SentAt) })
	return list
}

// skip gives up every line that has not begun.
func (s *sweep) skip(why string, private bool) {
	for _, c := range s.closes {
		if !c.begun {
			c.leave(SweepNotSent, why, private)
		}
	}
	if s.closes != nil {
		return
	}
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

// answered takes note of the answer to one of its requests.
func (s *sweep) answered(r *sentRequest) {
	switch r.State {
	case Queued:
		s.queued = Contracts(r.Request)[0].Symbol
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

// missed is called when the close of a position that has lost its orders got no connection.
func (s *sweep) missed() {
	s.sum(false)
	s.poke()
}

// leaves takes note of a request that is about to leave.
func (s *sweep) leaves(request Request, now time.Time) {
	s.leftAt = now
	if _, closes := request.(Close); closes {
		s.closedAt = now
	}
}

func (s *sweep) sawPositions(b trade.PositionBook) {
	for _, c := range s.closes {
		if len(b.Rows) > 0 || !s.holds(c) {
			c.sawPosition(b, s.parent.Mode, s.over)
		}
	}
}

// holds reports whether another position of the list is still open as far as anyone knows. An
// empty position book is not the truth then.
func (s *sweep) holds(but *closeLine) bool {
	return s.stays || slices.ContainsFunc(s.closes, func(c *closeLine) bool {
		return c != but && c.request == nil && !c.flat && openPosition(c.position) && c.sinceMade() == nothingFilled
	})
}

// know takes the orders that the desk already shows as ended: an update can be faster than
// a read.
func (s *sweep) know(view *desk.Snapshot) {
	s.other = s.other || view.Server.Mode == OtherMode(s.parent.Mode)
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
			l.openAt, l.workedAt = b.SentAt, b.SentAt
		}
	}
}

// settled reports whether reading the order book again can say nothing more, or has gone
// on for long enough.
func (e *engine) settled(s *sweep) (done bool) {
	e.hold(func() {
		now, view := time.Now(), e.view()
		s.follow(view, now)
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
		for _, c := range s.closes {
			done = done && (gone || c.found(s, now, limit))
		}
		if s.closes != nil {
			return
		}
		for _, l := range s.lines {
			if l.request == nil || l.end(now, false, s.parent.Report).End != SweepChecking {
				continue
			}
			refused := l.request.State == NotSent && l.stillOpen(now)
			done = done && (gone || refused || now.Sub(l.request.since) >= limit)
		}
	})
	return done
}

// readOrders reads the order book now. When the program ends it does not wait long.
func (e *engine) readOrders(s *sweep) { e.readNow(s, orderBook, probeWait) }

// readNow reads a book and waits for it. A read that hangs may never get an answer although
// OpenAlgo gives one to the next, so patience is always shorter than what the book is needed
// for. The read goes on after that, since a slow broker can take longer: a late answer counts too.
func (e *engine) readNow(s *sweep, name bookName, patience time.Duration) {
	done := make(chan struct{})
	var late atomic.Bool
	e.work.Go(func() {
		defer close(done)
		defer func() {
			if fault := recover(); fault != nil {
				e.log.Error("taking in a book failed", "reason", fmt.Sprint(fault), "stack", string(debug.Stack()))
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), max(patience, endFor))
		defer cancel()
		stop := context.AfterFunc(s.life, func() { time.AfterFunc(quitFor, cancel) })
		defer stop()
		if err := e.readBook(ctx, name); err != nil {
			e.log.Info("a book could not be read for a cancel all or close all", "error", err)
			return
		}
		if late.Load() {
			s.poke() // nobody waits for it any more, but something may wait for what it says
		}
	})
	select {
	case <-done:
	case <-time.After(patience):
		late.Store(true)
	}
}

// endSweep writes down what became of it. Nothing more is read for it after that. A close
// without a certain outcome is looked for like any other, and its line follows.
func (e *engine) endSweep(s *sweep) {
	e.hold(func() {
		for _, c := range s.closes {
			if c.working() {
				c.leave(SweepKept, "this program failed", false)
			}
		}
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
		// One without a certain outcome stays in the journal until the report is dismissed. A
		// close stays in any case: another one for the same position has to wait for it.
		e.sent = slices.DeleteFunc(e.sent, func(r *sentRequest) bool { return r.parent == s.parent && len(r.orders) == 0 && !unsure(r.State) })
		e.publish()
	})
	e.cfg.Desk.Refresh(desk.TopicOrders | desk.TopicPositions)
	_ = e.save()
	e.poke()
}

// ---------------------------------------------------------------------------
// The report
// ---------------------------------------------------------------------------

// stillOpen reports whether the newest order book, from after the answer and from the last
// seconds, shows the order as open. An older one says nothing about a cancel that is on its way.
func (l *sweepLine) stillOpen(now time.Time) bool {
	return !l.openAt.IsZero() && !l.openAt.Before(l.request.since) && passed(now, l.openAt) <= bookTime
}

// worked reports whether any order book from after the answer to its cancel shows it as open.
func (l *sweepLine) worked() bool { return !l.workedAt.IsZero() && !l.workedAt.Before(l.request.since) }

// workedNow is worked by a book from the last seconds.
func (l *sweepLine) workedNow(now time.Time) bool {
	return l.worked() && passed(now, l.workedAt) <= bookTime
}

// works reports whether the order is still there as far as anyone can know: nothing was done
// to it, OpenAlgo has refused to cancel it, or the newest order book shows it.
func (l *sweepLine) works(now time.Time) bool {
	switch r := l.request; {
	case l.row.Status.Ended():
		return false
	case r == nil:
		return true
	case r.State == NotSent:
		return l.worked()
	}
	return l.stillOpen(now)
}

// end works out what became of the order as it is known now. last is true when nothing more
// is read.
func (l *sweepLine) end(now time.Time, last bool, whole Report) SweepLine {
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
	switch open := l.stillOpen(now); {
	case r.State == NotSent && open:
		return is(SweepStillOpen, r.Result.Message, true)
	case r.State == NotSent:
		return is(SweepNotSent, r.Result.Message, true)
	case r.State == Accepted && open:
		return is(SweepStillOpen, "OpenAlgo accepted the cancel, and it may still arrive. Look at the order", false)
	case open:
		return is(SweepStillOpen, "it is not known whether the cancel arrived, and it may still do so. Look at the order", false)
	case !l.openAt.IsZero() && !l.openAt.Before(r.since):
		return is(SweepUnknown, "the order book could not be read again after the cancel. Look at the order book of your broker", false)
	case l.readAt.Before(r.since):
		return is(SweepUnknown, "the order book could not be read. Look at the order book of your broker", false)
	}
	return is(SweepUnknown, "the order book does not list it any more. Look at the order book of your broker", false)
}

// sum works out the lines of the report, its state and its text.
func (s *sweep) sum(last bool) {
	if s.over && s.closes == nil {
		return
	}
	r, now := &s.parent.Report, time.Now()
	if s.over {
		last, now = true, r.Result.EndedAt
	}
	r.Lines = make([]SweepLine, 0, len(s.lines))
	if s.closes == nil {
		for _, l := range s.lines {
			r.Lines = append(r.Lines, l.end(now, last, *r))
		}
	}
	for _, c := range s.closes {
		r.Lines = append(r.Lines, c.end(now, last, *r))
	}
	count, good := map[SweepEnd]int{}, 0
	for _, l := range r.Lines {
		count[l.End]++
		if l.End.Good() {
			good++
		}
	}
	switch {
	case count[SweepWaiting]+count[SweepSending]+count[SweepUnanswered] > 0:
		r.State = Sending
	case count[SweepChecking] > 0 || !last:
		r.State = Looking
	case count[SweepWrongMode] > 0:
		r.State = WrongMode
	case count[SweepUnknown] > 0:
		r.State = Unknown
	case good == len(r.Lines):
		r.State = Accepted
	case good > 0 || count[SweepLook] > 0:
		r.State = Partly
	case count[SweepQueued] > 0:
		r.State = Queued
	default:
		r.State = NotSent
	}
	r.Text = r.sumUp()
}

// Closes reports whether Lines are the positions of a CloseAll. It also knows that when the
// request itself was taken out by Redacted.
func (r Report) Closes() bool { return len(r.Lines) > 0 && r.Lines[0].Position.Symbol != "" }

// Running reports whether this is a CancelAll or a CloseAll that is not over yet.
func (r Report) Running() bool { return r.Lines != nil && !r.State.Ended() }

// Waits reports whether a line of a CancelAll or a CloseAll has not begun yet.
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
	if len(r.Lines) > 0 && r.Lines[0].Position.Symbol != "" {
		return strings.Join(r.howFar(r.sumUpCloses(of), of), " ")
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
		parts = append(parts, fmt.Sprintf("%d not sent%s.", len(list), sameReason(list)))
	}
	cancelled, before := of(SweepCancelled), of(SweepBefore)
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
	return strings.Join(r.howFar(parts, of), " ")
}

// howFar adds how far it is while it runs.
func (r Report) howFar(parts []string, of func(ends ...SweepEnd) []SweepLine) []string {
	switch waiting, open := len(of(SweepWaiting)), len(of(SweepWaiting, SweepSending, SweepUnanswered, SweepChecking)); {
	case r.State == Sending:
		parts = append(parts, fmt.Sprintf("Now at %d of %d.", len(r.Lines)-waiting, len(r.Lines)))
	case open > 0:
		parts = append(parts, fmt.Sprintf("%d being checked in the order book.", open))
	}
	return parts
}

// sameReason is why some lines have their end, or "" when it is not the same for all.
func sameReason(list []SweepLine) string {
	if slices.ContainsFunc(list, func(l SweepLine) bool { return l.Reason != list[0].Reason }) {
		return ""
	}
	return because(list[0].Reason)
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
	names := symbolsIn(lines)
	if len(names) > 3 {
		names = append(names[:3], fmt.Sprintf("and %d more", len(names)-3))
	}
	return strings.Join(names, ", ")
}

func symbolsIn(lines []SweepLine) []string {
	refs := make([]market.Ref, len(lines))
	for i, l := range lines {
		if refs[i] = l.Order.Ref; refs[i].Symbol == "" {
			refs[i] = l.Position.Ref
		}
	}
	return namesOf(refs)
}

// progress is what the journal says about it while it runs.
func (s *sweep) progress() string {
	done, at := 0, market.Ref{}
	for i, l := range s.parent.Lines {
		ref, begun := l.Position.Ref, false
		if s.closes != nil {
			begun = s.closes[i].begun
		} else {
			ref, begun = l.Order.Ref, s.lines[i].begun
		}
		if begun || i == 0 {
			at = ref
		}
		if l.End.Over() {
			done++
		}
	}
	return fmt.Sprintf("%s: %d done, then at %s on %s", s.parent.Line, done, at.Symbol, at.Exchange)
}
