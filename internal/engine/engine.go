package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/trade"
)

const (
	beat = 50 * time.Millisecond
	// showEvery is the longest time without a new snapshot, so that an alarm that
	// only time can raise is on screen soon.
	showEvery = 200 * time.Millisecond

	maxCommands  = 64
	moreCommands = 64 // kept free for commands that close, cancel, or turn off

	// entrySave is how long an entry waits for the disk before it is not sent at
	// all. An exit goes out after exitSave even without having been saved.
	entrySave = 700 * time.Millisecond
	exitSave  = 300 * time.Millisecond
	// lastWait is how long the end waits for answers to open orders, and then for
	// the disk.
	lastWait = 2 * time.Second
)

// engine runs the core: it brings it events one at a time and does what the core
// wants done.
type engine struct {
	core     *core
	cfg      Config
	started  atomic.Bool
	snapshot atomic.Pointer[Snapshot]
	changed  chan struct{}
	done     chan struct{}
	shownAt  time.Time

	commands queue[Command]
	results  queue[result]
	saves    queue[*save]
	orders   atomic.Int64 // order requests that are open
}

// result is the answer of a job, to be worked into the state by the core.
type result struct {
	name  string
	apply func()
}

// queue passes values to one goroutine without ever making the sender wait.
type queue[T any] struct {
	mu     sync.Mutex
	items  []T
	closed bool
	ready  chan struct{} // holds a value when there may be items
}

func newQueue[T any]() queue[T] { return queue[T]{ready: make(chan struct{}, 1)} }

// put adds a value, and reports false when limit are waiting or the queue is
// closed. A limit of 0 means none.
func (q *queue[T]) put(item T, limit int) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed || limit > 0 && len(q.items) >= limit {
		return false
	}
	q.items = append(q.items, item)
	notify(q.ready)
	return true
}

func (q *queue[T]) take() []T {
	q.mu.Lock()
	defer q.mu.Unlock()
	items := q.items
	q.items = nil
	return items
}

func (q *queue[T]) close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.closed {
		q.closed = true
		notify(q.ready)
	}
}

func notify(ready chan struct{}) {
	select {
	case ready <- struct{}{}:
	default:
	}
}

// New returns an engine for one account. It checks the configuration and does
// nothing else.
func New(cfg Config) (Engine, error) {
	switch {
	case cfg.Gateway == nil || cfg.Feed == nil || cfg.Store == nil:
		return nil, errors.New("engine: the gateway, the feed and the store are all needed")
	case cfg.MaxLots < 0:
		return nil, errors.New("the limit of lots must be at least 1")
	case cfg.Start.Lots < 0:
		return nil, errors.New("the number of lots must be at least 1")
	}
	if cfg.Start.Protection != nil {
		if err := cfg.Start.Protection.Validate(); err != nil {
			return nil, err
		}
	}
	if cfg.MaxLots == 0 {
		cfg.MaxLots = DefaultMaxLots
	}
	if cfg.Start.Lots > cfg.MaxLots {
		return nil, fmt.Errorf("%d lots is more than the limit of %d", cfg.Start.Lots, cfg.MaxLots)
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	e := &engine{
		core: newCore(cfg, time.Now()), cfg: cfg,
		changed: make(chan struct{}, 1), done: make(chan struct{}),
		commands: newQueue[Command](), results: newQueue[result](), saves: newQueue[*save](),
	}
	e.snapshot.Store(e.core.snapshot())
	return e, nil
}

func (e *engine) Snapshot() *Snapshot      { return e.snapshot.Load() }
func (e *engine) Changed() <-chan struct{} { return e.changed }
func (e *engine) Done() <-chan struct{}    { return e.done }

func (e *engine) Send(command Command) bool {
	limit := maxCommands
	switch command.(type) {
	case nil:
		return false
	case ClosePosition, HalvePosition, CloseAll, CancelAll, TurnOff, Reply, Quit:
		limit += moreCommands
	}
	return e.commands.put(command, limit)
}

func (e *engine) Run(ctx context.Context) error {
	if !e.started.CompareAndSwap(false, true) {
		return errors.New("engine: Run was called twice")
	}
	defer close(e.done)
	defer e.commands.close()

	signals := e.cfg.Signals
	if signals == nil {
		received := make(chan os.Signal, 1)
		signal.Notify(received, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
		defer signal.Stop(received)
		signals = received
	}
	saved := make(chan struct{})
	go func() {
		defer close(saved)
		e.writeSaves()
	}()

	reading, stopReading := context.WithCancel(ctx)
	defer stopReading()
	e.step(reading, "the start", e.core.start)

	ticker := time.NewTicker(beat)
	defer ticker.Stop()
	ticks, updates, states := e.cfg.Feed.Ticks(), e.cfg.Feed.Orders(), e.cfg.Feed.States()
	for why := ""; why == "" && !e.core.finished; {
		select {
		case <-ctx.Done():
			why = "stopped from outside"
		case s := <-signals:
			why = "signal"
			if s != nil {
				why = s.String()
			}
		case <-ticker.C:
			e.step(reading, "the beat", func() {})
		case <-e.commands.ready:
			for _, command := range e.commands.take() {
				e.step(reading, fmt.Sprintf("the command %T", command), func() { e.core.handle(command) })
				e.show()
			}
		case <-e.results.ready:
			e.applyResults(reading)
		case tick, ok := <-ticks:
			if !ok {
				ticks = nil
				continue
			}
			e.core.price(time.Now(), tick)
			e.act(reading)
		case update, ok := <-updates:
			if !ok {
				updates = nil
				continue
			}
			e.step(reading, "an order update", func() { e.core.update(update) })
		case state, ok := <-states:
			if !ok {
				states = nil
				continue
			}
			e.step(reading, "the live connection", func() { e.core.connection(state) })
		}
		if why != "" {
			e.core.now = time.Now()
			e.core.safely("the end", func() { e.core.end(why) })
			e.act(reading)
		}
	}
	e.finish(reading)
	e.saves.close()
	select {
	case <-saved:
	case <-time.After(lastWait):
		e.cfg.Log.Error("ending without the last state on disk")
	}
	return nil
}

// finish waits a moment for answers to open orders, so that their ids are saved,
// and then saves everything a last time. Nothing new is sent any more.
func (e *engine) finish(ctx context.Context) {
	e.core.ending = true
	patience := time.After(lastWait)
	for waiting := true; waiting; {
		// An answer is there before its request stops counting, so when none is open the
		// last answer is taken in below. What follows from it can be a request again.
		over := e.orders.Load() == 0
		e.applyResults(ctx)
		if e.orders.Load() == 0 {
			waiting = !over
			continue
		}
		select {
		case <-e.results.ready:
		case <-patience:
			waiting = false
		}
	}
	e.applyResults(ctx)
	e.core.safely("the last save", e.core.saveAll)
	e.act(ctx)
	e.show()
}

func (e *engine) applyResults(ctx context.Context) {
	for _, r := range e.results.take() {
		e.step(ctx, "the answer to "+r.name, r.apply)
		e.show()
	}
}

// step lets the core work once and does what it wants done.
func (e *engine) step(ctx context.Context, what string, run func()) {
	e.core.step(time.Now(), what, run)
	e.act(ctx)
}

// act starts what the core wants done, and shows the new state when it is time.
func (e *engine) act(ctx context.Context) {
	out := e.core.out
	e.core.out = effects{}
	for _, s := range out.saves {
		e.saves.put(s, 0)
	}
	for _, j := range out.jobs {
		if j.order {
			if e.core.ending && !j.last {
				continue // it stays in the saved state with an unknown outcome
			}
			e.orders.Add(1)
		}
		go e.work(ctx, j)
	}
	if out.subscribe {
		e.core.safely("the subscriptions", func() { e.cfg.Feed.SetSubscriptions(out.subscriptions) })
	}
	if since := time.Since(e.shownAt); e.core.urgent || since >= showEvery || e.core.dirty && since >= beat {
		e.show()
	}
}

// show publishes the state.
func (e *engine) show() {
	e.shownAt = time.Now()
	e.core.now = e.shownAt
	e.core.urgent, e.core.dirty = false, false
	e.core.safely("the screen", func() { e.snapshot.Store(e.core.snapshot()) })
	notify(e.changed)
}

// work does one call to the server and brings the answer back.
func (e *engine) work(ctx context.Context, j job) {
	apply := j.failed
	defer func() {
		if problem := recover(); problem != nil {
			e.cfg.Log.Error("part of the program failed", "in", j.name, "problem", fmt.Sprint(problem), "stack", string(debug.Stack()))
			apply = j.failed
			if j.order {
				apply = func() {
					e.core.broke("an order", problem)
					j.failed()
				}
			}
		}
		e.results.put(result{name: j.name, apply: apply}, 0)
		if j.order && e.orders.Add(-1) == 0 {
			notify(e.results.ready) // the end waits for this, and not only for the answer
		}
	}()
	if j.after != nil {
		if err := e.waitForSave(j); err != nil {
			if j.unsaved != nil {
				apply = func() { j.unsaved(err) }
				return
			}
			e.cfg.Log.Error("sent without having been saved", "job", j.name, "error", err)
		}
	}
	if j.order {
		ctx = context.WithoutCancel(ctx) // ending it would not undo it
	} else {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, j.limit)
		defer cancel()
	}
	apply = j.run(ctx)
}

// waitForSave waits until the state with the order in it is on disk.
func (e *engine) waitForSave(j job) error {
	patience := exitSave
	if j.unsaved != nil {
		patience = entrySave
	}
	timer := time.NewTimer(patience)
	defer timer.Stop()
	select {
	case <-j.after.written:
		if j.after.err != nil {
			return j.after.err
		}
	case <-timer.C:
		return errors.New("the disk did not answer in time")
	}
	// The timer stands still while the computer sleeps or this program is stopped. An
	// entry must not leave then, at a price the trader has never seen.
	if j.unsaved != nil && time.Now().Round(0).Sub(j.decided) > entrySave {
		return errors.New("that took too long, press again")
	}
	return nil
}

// writeSaves writes to disk, one after the other, until the queue is closed. Of
// several waiting states of one mode only the newest has to be written, since it
// holds everything.
func (e *engine) writeSaves() {
	for range e.saves.ready {
		waiting := e.saves.take()
		replaced := map[trade.Mode][]*save{}
		for i, s := range waiting {
			newer := func(other *save) bool { return s.mode != trade.ModeUnknown && other.mode == s.mode }
			if slices.ContainsFunc(waiting[i+1:], newer) {
				replaced[s.mode] = append(replaced[s.mode], s)
				continue
			}
			err := e.write(s)
			for _, older := range replaced[s.mode] {
				older.finish(err)
			}
			s.finish(err)
			e.results.put(result{name: "a write to disk", apply: func() { s.done(err) }}, 0)
		}
		e.saves.mu.Lock()
		over := e.saves.closed && len(e.saves.items) == 0
		e.saves.mu.Unlock()
		if over {
			return
		}
	}
}

func (e *engine) write(s *save) (err error) {
	defer func() {
		if problem := recover(); problem != nil {
			e.cfg.Log.Error("part of the program failed", "in", "saving", "problem", fmt.Sprint(problem), "stack", string(debug.Stack()))
			err = fmt.Errorf("saving failed: %v", problem)
		}
	}()
	return s.run()
}
