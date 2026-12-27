package desk

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

const (
	// pulse is how often the owner looks what is due and shows prices that moved.
	pulse = 100 * time.Millisecond
	// setBack is how much the clock of the computer may go back before that counts. It
	// is corrected by less all the time.
	setBack = time.Second
	// showEvery is the least that a snapshot is made, so that ages move on.
	showEvery = time.Second
	// linger is how long something is kept after it left the screen.
	linger = 2 * time.Second
)

// desk is what may be called from any goroutine. The work is done by core, which
// belongs to the goroutine of Run.
type desk struct {
	core   *core
	newest atomic.Pointer[Snapshot]
	wake   chan struct{} // holds a token while there is something in calls

	mu        sync.Mutex
	calls     calls
	listeners map[chan struct{}]bool
}

// calls is what was asked for since the owner last looked.
type calls struct {
	needs   *Needs
	refresh Topic
	search  *string
	change  []func(*core) // a change of the mode begins or ends
}

// New returns a Desk that has not asked anything yet.
func New(cfg Config) Desk {
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	d := &desk{wake: make(chan struct{}, 1), listeners: map[chan struct{}]bool{}}
	d.core = newCore(cfg, d.show)
	d.core.publish()
	return d
}

func (d *desk) Snapshot() *Snapshot { return d.newest.Load() }

func (d *desk) show(s *Snapshot) {
	d.newest.Store(s)
	d.mu.Lock()
	defer d.mu.Unlock()
	for listener := range d.listeners {
		signal(listener)
	}
}

// signal puts a token into a channel that holds one.
func signal(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

func (d *desk) Listen() (changed <-chan struct{}, stop func()) {
	listener := make(chan struct{}, 1)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.listeners[listener] = true
	return listener, func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		delete(d.listeners, listener)
	}
}

func (d *desk) call(change func(*calls)) {
	d.mu.Lock()
	change(&d.calls)
	d.mu.Unlock()
	signal(d.wake)
}

func (d *desk) Watch(needs Needs)    { d.call(func(c *calls) { c.needs = &needs }) }
func (d *desk) Refresh(topics Topic) { d.call(func(c *calls) { c.refresh |= topics }) }
func (d *desk) Search(text string)   { d.call(func(c *calls) { c.search = &text }) }

func (d *desk) takeCalls() calls {
	d.mu.Lock()
	defer d.mu.Unlock()
	taken := d.calls
	d.calls = calls{}
	return taken
}

func (d *desk) Run(ctx context.Context) error {
	ctx, stop := context.WithCancel(ctx)
	c := d.core
	c.ctx = ctx
	defer c.running.Wait()
	defer stop()
	pulses := time.NewTicker(pulse)
	defer pulses.Stop()

	ticks, orders, states := c.cfg.Feed.Ticks(), c.cfg.Feed.Orders(), c.cfg.Feed.States()
	c.step(c.start)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-d.wake:
			c.step(func() { c.take(d.takeCalls()) })
		case answer := <-c.answers:
			c.step(answer)
		case <-pulses.C:
			c.step(c.beat)
		case tick, open := <-ticks:
			if !open {
				ticks = nil
				continue
			}
			c.step(func() { c.tick(tick) })
		case update, open := <-orders:
			if !open {
				orders = nil
				continue
			}
			c.step(func() { c.orderUpdate(update) })
		case state, open := <-states:
			if !open {
				states = nil
				continue
			}
			c.step(func() { c.feedChanged(state) })
		}
	}
}

// core holds everything the desk knows and decides what to read. Only one
// goroutine uses it. The slices and maps that a snapshot shares are replaced and
// never changed.
type core struct {
	cfg     Config
	show    func(*Snapshot)
	ctx     context.Context
	running sync.WaitGroup
	answers chan func()

	// now is the time of this step, without the monotonic clock, which stands still
	// while the computer sleeps: a price from before is then old.
	now   time.Time
	began time.Time     // when the program started, by the clock as it is set now
	ran   time.Duration // how long the program runs already, which nobody can set
	// asked is ran when the request left whose answer is taken in now, and modeAsked the
	// same for the answer that server.ModeAt is about.
	asked, modeAsked time.Duration
	seq              uint64
	shownAt          time.Time
	dirty            bool   // there is something to show with the next pulse
	urgent           bool   // there is something to show at once
	fault            string // the last fault that was logged
	// loginAt is when the server first took the key, or took it again after it had refused
	// it: the trader has just logged in to the broker, or may have before this program was
	// started.
	loginAt time.Time

	needs Needs

	account
	tape
	graphs  map[ChartKey]*graph
	loading *graph // the last one that was asked for
	chain   chainState
	library library
	jobs    jobs
	change  change
}

func newCore(cfg Config, show func(*Snapshot)) *core {
	if cfg.clock == nil {
		started := time.Now()
		cfg.clock = func() (time.Time, time.Duration) {
			now := time.Now()
			return now.Round(0), now.Sub(started)
		}
	}
	now, running := cfg.clock()
	c := &core{
		cfg: cfg, show: show, now: now, began: now.Add(-running), answers: make(chan func()),
		account: newAccount(), tape: newTape(), graphs: map[ChartKey]*graph{}, library: newLibrary(),
		chain: chainState{expiries: map[market.Ref]*expiryList{}},
	}
	c.server.Since, c.feed.Since, c.heardAt = c.now, c.now, c.now
	c.jobs = newJobs(c)
	return c
}

// step does one piece of the owner's work and shows what is new.
func (c *core) step(work func()) {
	now, running := c.cfg.clock()
	began := now.Add(-running)
	c.now, c.ran = now, running
	if began.Before(c.began.Add(-setBack)) {
		c.began = began
		c.guard(c.startAgain)
	}
	if began.After(c.began) {
		c.began = began // set forward, or the computer slept
	}
	c.ageMode()
	c.guard(work)
	if c.urgent {
		c.guard(c.publish)
	}
}

// startAgain forgets everything that was read, because the clock of the computer was
// set back. Everything is measured by that clock: what was read before would look new
// for as long as it was set back, the next reads would wait that long, and the mode of
// a new reply would count as the older one. A change of the mode goes on, and the server
// is asked for its mode anew.
func (c *core) startAgain() {
	c.cfg.Log.Warn("the clock of the computer was set back, everything is read again")
	for _, j := range c.jobs.all() {
		c.drop(j)
	}
	server, refusals, keys, feed, rejected, searched := c.server, c.refusals, c.keys, c.feed, c.rejected, c.library.search.Text
	c.account, c.tape, c.library = newAccount(), newTape(), newLibrary()
	c.graphs, c.loading, c.chain = map[ChartKey]*graph{}, nil, chainState{expiries: map[market.Ref]*expiryList{}}
	c.jobs = newJobs(c)
	c.loginAt = time.Time{}

	c.server = Server{Reach: server.Reach, Since: c.now, Message: server.Message, Broker: server.Broker, Mode: server.Mode, ModeChanges: server.ModeChanges, Switching: server.Switching}
	c.setMode(trade.ModeUnknown)
	if c.switching() {
		c.drop(c.change.ask)
		c.change.ask, c.change.named = askAfterChange(), trade.ModeUnknown
	}
	c.refusals, c.keys, c.rejected = refusals, keys, rejected
	c.feed, c.feed.Since, c.heardAt = feed, c.now, c.now
	c.library.search = newSearch(searched, c.now)
	c.urgent = true
}

// guard does something that costs nothing else when it has a bug: that is logged,
// and ok is false.
func (c *core) guard(work func()) (ok bool) {
	defer func() {
		if fault := recover(); fault != nil {
			ok = false
			if text := fmt.Sprint(fault); text != c.fault {
				c.fault = text
				c.cfg.Log.Error("the desk failed", "fault", text, "stack", string(debug.Stack()))
			}
		}
	}()
	work()
	return true
}

func (c *core) start() {
	c.heardAt = c.now
	c.work()
}

func (c *core) beat() {
	c.work()
	if c.dirty || c.now.Sub(c.shownAt) >= showEvery {
		c.publish()
	}
}

func (c *core) take(asked calls) {
	for _, tell := range asked.change {
		tell(c)
	}
	if asked.needs != nil {
		if asked.needs.Closely && !c.needs.Closely {
			c.soon(c.jobs.positions) // a ticket needs to know the mode of now
		}
		c.needs = *asked.needs
		c.urgent = true
	}
	if asked.search != nil {
		c.find(*asked.search)
	}
	c.refresh(asked.refresh)
	c.work()
}

// work reads everything that is due. Only the account is read until the server has
// answered, so that a wrong key is not sent more often than needed.
func (c *core) work() {
	pieces := []func(){c.confirmMode, c.keepWatched, c.keepCharts, c.keepChain, c.watchServer, c.readPositions}
	switch c.server.Reach {
	case Starting:
		pieces = append(pieces, c.readBroker)
	case Up:
		pieces = append(pieces, c.readBroker, c.readDetails, c.readBooks, c.readStrategies, c.readSearch, c.readHours,
			c.readIntervals, c.readQuotes, c.readDepth, c.readChain, c.readHistory)
	}
	for _, piece := range pieces {
		c.guard(piece)
	}
}

// publish makes a snapshot and shows it.
func (c *core) publish() {
	c.seq++
	c.dirty, c.urgent, c.shownAt = false, false, c.now
	s := &Snapshot{
		Seq: c.seq, At: c.now, Server: c.server, Feed: c.feed, Markets: c.marketStates(),
		Prices: c.pricesNow(), Depth: c.depthNow(), Charts: c.chartsNow(), Chain: c.chainNow(),
		Instruments: c.library.instruments, Unknown: c.library.unknown, Intervals: c.library.intervals, Search: c.searchNow(),
		Positions: c.positionsNow(), Orders: c.orders, Trades: c.trades, Holdings: c.holdings, Funds: c.funds,
		GTTs: c.gtts, Strategies: c.strategies,
	}
	s.Server.SlowedUntil = c.slowedUntil()
	s.Feed.Silent = c.feed.Status == stream.Connected && !c.works
	c.show(s)
}

// seen remembers when each thing was last wanted.
type seen[K comparable] map[K]time.Time

// want marks things as wanted now. It reports whether one of them is new.
func (s seen[K]) want(now time.Time, keys ...K) (added bool) {
	for _, key := range keys {
		if _, there := s[key]; !there {
			added = true
		}
		s[key] = now
	}
	return added
}

// tidy forgets what has not been wanted for a while. It reports whether there was
// something.
func (s seen[K]) tidy(now time.Time) (removed bool) {
	for key, at := range s {
		if now.Sub(at) >= linger {
			delete(s, key)
			removed = true
		}
	}
	return removed
}

func (s seen[K]) has(key K) bool {
	_, there := s[key]
	return there
}

// feedChanged takes in a new state of the price connection.
func (c *core) feedChanged(state stream.State) {
	if state.Status != c.feed.Status {
		c.feed.Since = c.now
		for _, g := range c.graphs {
			if g.builder != nil {
				g.builder.Gap() // prices were missed, or are about to be
				if state.Status == stream.Connected {
					g.next = c.now // the server has the candles that are missing here
				}
			}
		}
	}
	c.feed.Status, c.feed.Message, c.rejected = state.Status, state.Message, state.Rejected
	c.urgent = true
}

// problemOf is what a trader reads about an error.
func problemOf(err error) string {
	if trade.FailureOf(err) == trade.FailureRateLimited {
		return "OpenAlgo gets too many requests: " + err.Error()
	}
	return err.Error()
}
