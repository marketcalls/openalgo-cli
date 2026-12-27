package ticket

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// tick is how often the engine looks at the desk and at the clock.
const tick = 100 * time.Millisecond

// engine is the Tickets that New returns.
//
// Everything below mu is only used while holding it. The work that has to wait for
// something runs in goroutines of its own, which come back with their result: reads,
// writes of the journal, and one for each request that is sent.
type engine struct {
	cfg    Config
	log    *slog.Logger
	newest atomic.Pointer[Snapshot]
	wake   chan struct{}
	work   sync.WaitGroup // every goroutine that Run has to wait for
	saving chan struct{}  // has room for one: one write of the journal at a time

	mu        sync.Mutex
	run       context.Context //nolint:containedctx // the life of Run, or nil while it does not work
	listeners map[chan struct{}]bool
	lastID    uint64
	review    *openReview
	sent      []*sentRequest // the newest first
	loose     []*sentOrder
	placed    map[trade.Mode][]string // see Snapshot.Placed
	approval  bool
	change    *modeSwitch
	mode      trade.Mode      // the last one that was known
	modeFrom  time.Time       // what was read in it before is from before a change
	known     map[number]bool // every order that a read has shown

	booksOf     books // the newest good reads that this package made
	reads       map[bookName]*reader
	unsupported map[trade.Mode]bool // where the broker has no standing orders

	written        []Entry // what the journal was last asked to keep
	unwritten      bool    // it could not
	slowDisk       bool    // the last write took longer than saveTime, or still does
	journalProblem string
}

// books are the newest good reads that the engine made for itself. The desk reads the
// same ones only while they are on screen.
type books struct {
	orders     trade.OrderRows
	gtts       trade.GTTBook
	positions  trade.PositionBook
	strategies []trade.Strategy
	listed     trade.Book // when the strategies were read
	trades     trade.TradeRows
}

// New returns a Tickets that has not read or sent anything yet.
func New(cfg Config) Tickets {
	e := &engine{
		cfg: cfg, log: cfg.Log, wake: make(chan struct{}, 1), saving: make(chan struct{}, 1), listeners: map[chan struct{}]bool{},
		known: map[number]bool{}, reads: map[bookName]*reader{}, unsupported: map[trade.Mode]bool{},
	}
	if e.log == nil {
		e.log = slog.New(slog.DiscardHandler)
	}
	for _, name := range []bookName{orderBook, gttBook, positionBook, strategyBook, tradeBook} {
		e.reads[name] = &reader{}
	}
	e.newest.Store(&Snapshot{HeldBy: cfg.HeldBy})
	return e
}

func (e *engine) Run(ctx context.Context) error {
	e.load()
	e.mu.Lock()
	e.run = ctx
	e.mu.Unlock()
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	for ctx.Err() == nil {
		e.step()
		select {
		case <-ctx.Done():
		case <-e.wake:
		case <-ticker.C:
		}
	}
	e.mu.Lock()
	e.run = nil // from here on nothing new begins
	e.closeReview()
	e.publish()
	e.mu.Unlock()
	e.work.Wait()
	e.awaitSwitch()
	_ = e.save() // the last snapshot has the problem
	return nil
}

// poke makes the loop go round at once.
func (e *engine) poke() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

// step brings everything up to date with the desk and the clock, and starts the reads
// that this needs.
func (e *engine) step() {
	defer func() {
		if fault := recover(); fault != nil {
			e.log.Error("a step of the tickets failed", "reason", fmt.Sprint(fault), "stack", string(debug.Stack()))
		}
	}()
	e.mu.Lock()
	defer e.mu.Unlock()
	now := time.Now()
	e.clockSetBack(now)
	view := e.view()
	e.followSwitch(view.Server)
	if view.Orders.Mode != trade.ModeUnknown {
		ids := orderIDs(view.Orders.Rows)
		e.know(view.Orders.Mode, false, ids)
		for _, o := range e.orders() {
			if o.mode == view.Orders.Mode {
				o.saw(view.Orders.Rows, view.Orders.SentAt, now)
				o.row.Reason = cmp.Or(o.row.Reason, view.Orders.Reasons[o.id]) // it can come later
			}
		}
	}
	if view.GTTs.Mode != trade.ModeUnknown {
		e.know(view.GTTs.Mode, true, gttIDs(view.GTTs.Rows))
	}
	e.loose = slices.DeleteFunc(e.loose, func(o *sentOrder) bool { return o.settled })
	for _, r := range e.sent {
		r.followMode(view.Server)
	}
	e.giveUpOld(now)
	for _, r := range e.sent {
		if r.sweep == nil {
			r.overall()
			r.countLeft(view)
			r.tell(view)
		}
	}
	for _, r := range e.sent { // after the requests that they are about
		if r.sweep != nil {
			r.sweep.follow(view, now)
			r.sweep.sum(false)
		}
	}
	if e.review != nil {
		e.judge(e.review, view, now)
		e.askCost(e.review, view, now)
	}
	e.startReads(view, now)
	e.publish()
	// While the disk hangs there is one write that waits for it, and not ten more a second.
	if len(e.saving) == 0 && !reflect.DeepEqual(e.entries(), e.written) {
		e.background(func() { _ = e.save() })
	}
}

// clockSetBack forgets what seems to be read later than now: that was before the clock
// of the computer was set back, and it would hide what is read from now on. The lock
// is held.
func (e *engine) clockSetBack(now time.Time) {
	limit := now.Round(0).Add(time.Second)
	later := func(at time.Time) bool { return at.Round(0).After(limit) }
	own := &e.booksOf
	if later(own.orders.At) || later(own.gtts.At) || later(own.positions.At) || later(own.listed.At) || later(own.trades.At) {
		*own = books{}
	}
	if later(e.modeFrom) {
		e.modeFrom = now.Round(0) // or what is read now would be from before the change
	}
	for _, o := range e.orders() {
		if later(o.readAt) {
			o.readAt = time.Time{}
		}
	}
}

// background runs something that Run waits for. The lock is held.
func (e *engine) background(do func()) {
	if e.run == nil {
		return
	}
	e.work.Go(do)
}

// view is the desk, with the books that this package has read later. The lock is
// held.
func (e *engine) view() *desk.Snapshot {
	view := *e.cfg.Desk.Snapshot()
	mode, own := view.Server.Mode, e.booksOf
	e.noteMode(view.Server)
	newer := func(b trade.Book, than desk.Read, thanMode trade.Mode) bool {
		return b.Mode == mode && !b.At.IsZero() && !b.SentAt.Before(e.modeFrom) && (thanMode != mode || b.At.After(than.At))
	}
	read := func(b trade.Book) desk.Read { return desk.Read{At: b.At, SentAt: b.SentAt} }
	if newer(own.orders.Book, view.Orders.Read, view.Orders.Mode) {
		view.Orders = desk.Orders{Read: read(own.orders.Book), Mode: mode, Rows: own.orders.Rows, Reasons: view.Orders.Reasons}
	}
	if newer(own.gtts.Book, view.GTTs.Read, view.GTTs.Mode) {
		view.GTTs = desk.GTTs{Read: read(own.gtts.Book), Mode: mode, Rows: own.gtts.Rows}
	}
	if e.unsupported[mode] {
		view.GTTs = desk.GTTs{Read: desk.Read{Unsupported: true}, Mode: mode}
	}
	if own.listed.At.After(view.Strategies.At) {
		view.Strategies.Read, view.Strategies.Rows = read(own.listed), own.strategies
	}
	if p := own.positions; p.Mode == mode && view.Positions.Mode == mode && p.SentAt.After(view.Positions.SentAt) {
		// A row that is not listed any more proves nothing, so the desk's stays.
		rows := slices.Clone(view.Positions.Rows)
		for _, row := range p.Rows {
			key := market.NewKey(row.Ref, row.Product)
			i := slices.IndexFunc(rows, func(other desk.Position) bool { return market.NewKey(other.Ref, other.Product) == key })
			if i < 0 {
				rows = append(rows, desk.Position{Position: row})
			} else {
				rows[i].Position = row
			}
		}
		view.Positions.Rows = rows
	}
	return &view
}

func (e *engine) Snapshot() *Snapshot { return e.newest.Load() }

func (e *engine) Listen() (changed <-chan struct{}, stop func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	listener := make(chan struct{}, 1)
	e.listeners[listener] = true
	return listener, func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		delete(e.listeners, listener)
	}
}

// numbers takes note of the orders that have a number now, and returns all of them. One that
// was only found in the book is not sure to be from here.
func (e *engine) numbers() map[trade.Mode][]string {
	for _, o := range e.orders() {
		if o.id != "" && !o.standing && o.state != Found && !slices.Contains(e.placed[o.mode], o.id) {
			if e.placed == nil {
				e.placed = map[trade.Mode][]string{}
			}
			e.placed[o.mode] = append(slices.Clone(e.placed[o.mode]), o.id)
		}
	}
	return maps.Clone(e.placed)
}

// publish makes the new snapshot, when there is anything new. The lock is held.
func (e *engine) publish() {
	old := e.newest.Load()
	next := &Snapshot{Seq: old.Seq, HeldBy: e.cfg.HeldBy, JournalProblem: e.journalProblem}
	if e.review != nil {
		review := e.review.Review
		review.Problems, review.Warnings = slices.Clone(review.Problems), slices.Clone(review.Warnings)
		review.Cost.Value = slices.Clone(review.Cost.Value)
		next.Review = &review
	}
	if e.change != nil {
		change := e.change.ModeSwitch
		next.Switch = &change
	}
	for _, r := range e.sent {
		if r.parent != nil {
			continue // it is a line of its parent
		}
		report := r.Report
		report.Legs, report.Found = slices.Clone(r.Legs), slices.Clone(r.Found)
		for _, o := range r.orders {
			if !o.standing {
				report.Orders = append(report.Orders, Followed{State: o.state, Row: o.row})
			}
		}
		next.Reports = append(next.Reports, report)
	}
	next.Placed = e.numbers()
	if reflect.DeepEqual(old, next) {
		return
	}
	next.Seq++
	e.newest.Store(next)
	for listener := range e.listeners {
		select {
		case listener <- struct{}{}:
		default:
		}
	}
}

func (e *engine) Check(request Request) []Problem {
	e.mu.Lock()
	defer e.mu.Unlock()
	problems, _ := check(request, e.view())
	return problems
}

func (e *engine) Confirm(id uint64) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	r, now := e.review, time.Now()
	if r == nil || r.ID != id {
		return ErrGone
	}
	if e.cfg.HeldBy != nil {
		return ErrHeld
	}
	if e.change != nil && e.change.Running() {
		return ErrSwitching
	}
	view := e.view()
	e.judge(r, view, now)
	defer e.publish()
	if err := otherModeNow(view.Server, r.changes); err != nil {
		return err
	}
	switch {
	case !recent(view.Server.ModeAt, now):
		return ErrModeUnknown
	case r.State == Blocked:
		return ErrBlocked
	case r.State != Ready || e.run == nil:
		return ErrNotReady
	case now.Sub(r.ChangedAt) < Guard(r.Request):
		return ErrTooEarly
	case slices.ContainsFunc(r.Warnings, func(w Warning) bool { return w.Level == LevelMustAccept && !w.Accepted }):
		return ErrNotAccepted
	}
	e.closeReview()
	if sweeps(r.Request) {
		e.startSweep(r, view, now)
		return nil
	}
	sent := e.requestFor(r.ID, r.Request, r.Mode, r.changes, r.closing, r.began, view, now)
	e.sent = slices.Insert(e.sent, 0, sent)
	e.makeRoom()
	e.work.Go(func() { e.deliver(sent) })
	return nil
}

// recent reports whether the mode of the server was seen a moment ago. One that was
// seen later than now was seen before the clock of the computer was set back, and
// nobody knows how long ago that is.
func recent(modeAt, now time.Time) bool {
	age := now.Sub(modeAt)
	return age <= ModeTime && age >= -time.Second
}

// otherModeNow returns why something that was reviewed after so many changes of the
// mode must not be sent now, or nil.
func otherModeNow(server desk.Server, changes uint64) error {
	switch {
	case server.Switching != trade.ModeUnknown:
		return ErrSwitching
	case server.Mode == trade.ModeUnknown:
		return ErrModeUnknown
	case server.ModeChanges != changes:
		return ErrModeChanged
	}
	return nil
}

// requestFor makes the report of a request that is sent now. A book from before began proves
// nothing about what was there before. The lock is held.
func (e *engine) requestFor(id uint64, request Request, mode trade.Mode, changes uint64, closing bool, began time.Time, view *desk.Snapshot, now time.Time) *sentRequest {
	words := line(request, view)
	sent := &sentRequest{
		Report: Report{ID: id, Request: request, Line: words, Mode: mode, Result: trade.OrderResult{SentAt: now}},
		orders: makes(request, mode, words, now), closing: closing, changes: changes,
	}
	if start, ok := request.(StartStrategy); ok {
		for _, s := range view.Strategies.Rows {
			if s.ID == start.Strategy.ID {
				sent.wasRun = s.RunID
			}
		}
	}
	for _, o := range sent.orders {
		if row, there := position(view, o.key()); there {
			o.before = row.Quantity
		}
		if o.standing {
			sent.seen, sent.blind = gttIDs(view.GTTs.Rows), !e.readSince(gttBook, mode, began)
			continue
		}
		sent.blind = !e.readSince(orderBook, mode, began)
		for _, row := range slices.Concat(view.Orders.Rows, e.booksOf.orders.Rows) {
			if o.looksLike(row) && !slices.Contains(sent.seen, row.ID) {
				sent.seen = append(sent.seen, row.ID)
			}
		}
	}
	sent.tell(view)
	return sent
}

// makeRoom removes the oldest report that may be removed, when there are too many.
func (e *engine) makeRoom() {
	reports := slices.DeleteFunc(slices.Clone(e.sent), func(r *sentRequest) bool { return r.parent != nil })
	for i := len(reports) - 1; i > 0 && len(reports) > KeepReports; i-- {
		if !slices.ContainsFunc(e.sent, func(r *sentRequest) bool { return (r == reports[i] || r.parent == reports[i]) && r.open() }) {
			e.remove(reports[i])
			reports = slices.Delete(reports, i, i+1)
		}
	}
}

// remove takes a report off the list, with what was sent for its lines. A full close still
// has to wait for its orders, unless their outcome was never certain: then the trader has
// looked.
func (e *engine) remove(gone *sentRequest) {
	e.sent = slices.DeleteFunc(e.sent, func(r *sentRequest) bool {
		if r != gone && r.parent != gone {
			return false
		}
		for _, o := range r.orders {
			if o.placed() && !o.settled && !o.standing {
				e.loose = append(e.loose, o)
			}
		}
		return true
	})
}

func (e *engine) Dismiss(id uint64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	i := slices.IndexFunc(e.sent, func(r *sentRequest) bool { return r.ID == id && r.parent == nil })
	if i < 0 || !e.sent[i].State.Ended() {
		return
	}
	e.remove(e.sent[i])
	e.publish()
	e.poke()
}

// load takes over what the last start left. The journal belongs to the window that
// holds the account.
func (e *engine) load() {
	if e.cfg.HeldBy != nil {
		return
	}
	entries, err := e.cfg.Journal.Load()
	e.mu.Lock()
	defer e.mu.Unlock()
	now := time.Now()
	add := func(r *sentRequest) {
		e.lastID++
		r.ID = e.lastID
		e.sent = append(e.sent, r)
	}
	if err != nil {
		add(&sentRequest{unwritten: true, Report: Report{
			Line: "requests from before this start", State: Unknown,
			Text: "The list of requests without a certain outcome could not be read" + because(err.Error()) + ". Look at the order book of your broker.",
		}})
	}
	newest := slices.Clone(entries)
	slices.Reverse(newest)
	// A run comes before what was sent for it: only that one says that a stop may be gone.
	slices.SortStableFunc(newest, func(a, b Entry) int { return lastIf(!a.Sweep) - lastIf(!b.Sweep) })
	for _, entry := range newest {
		entry.Seen = slices.Concat(entry.Seen, e.cfg.Others[entry.Mode])
		add(fromEntry(entry, now))
	}
	e.written = entries
}

func (e *engine) entries() []Entry {
	var entries []Entry
	for _, r := range slices.Backward(e.sent) {
		if entry, needed := r.entry(); needed {
			entries = append(entries, entry)
		}
	}
	return entries
}

// save writes the journal, if there is anything new to write. It returns nil once
// everything is on disk, and takes as long as the disk does.
func (e *engine) save() error {
	if e.cfg.HeldBy != nil {
		return nil
	}
	e.saving <- struct{}{}
	defer func() { <-e.saving }()
	e.mu.Lock()
	entries := e.entries()
	same := !e.unwritten && reflect.DeepEqual(entries, e.written)
	e.written = entries
	e.mu.Unlock()
	if same {
		return nil
	}
	err, began := errors.New("this program failed while it wrote the list"), time.Now()
	func() {
		defer func() {
			if fault := recover(); fault != nil {
				e.log.Error("the journal failed", "reason", fmt.Sprint(fault), "stack", string(debug.Stack()))
			}
		}()
		err = e.cfg.Journal.Save(entries)
	}()
	e.mu.Lock()
	defer e.mu.Unlock()
	e.journalProblem, e.unwritten, e.slowDisk = "", err != nil, time.Since(began) > saveTime
	if err != nil {
		e.journalProblem = err.Error()
		e.log.Error("the journal cannot be written", "error", err)
	}
	e.publish()
	return err
}
