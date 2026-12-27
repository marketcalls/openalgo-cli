package desk

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"sync/atomic"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

const (
	// refreshGap is the least time between two requests for the same book, however
	// many order updates ask for it.
	refreshGap = 500 * time.Millisecond
	// retryAfter is when something that is read rarely is tried again.
	retryAfter = 10 * time.Second
	// limitFirst and limitMost are how long a job waits after a refusal for too many
	// requests: twice as long each time.
	limitFirst = 5 * time.Second
	limitMost  = time.Minute
	// refusedFirst and refusedMost are the same after a refused key. The server
	// counts those, and can shut out an address that sends too many.
	refusedFirst = 10 * time.Second
	refusedMost  = 5 * time.Minute
	// slowAnswer is how long the position book may take before the mode is asked for
	// beside it.
	slowAnswer = 2 * time.Second
	probeEvery = 3 * time.Second
	probeLimit = 3 * time.Second
	// modeSoon is how old the mode may get before it is asked for by itself, so that a
	// position book that is only a little slow does not let it run out.
	modeSoon = 4 * time.Second
)

// invalidKey is the server's text for a wrong key and for a broker that is logged
// out. Any other refusal is about the one request that got it.
const invalidKey = "Invalid openalgo apikey"

// errBroken stands for an answer when the code that asks has a bug.
var errBroken = errors.New("this could not be read because of a fault in this program")

// job is one kind of request that is made again and again, one at a time.
type job struct {
	name  string // for the log
	lane  Lane
	every time.Duration
	// heavy says that the next request waits for at least five times as long as the
	// last one took.
	heavy bool
	// tellsKey says that a refusal of this request is about the key.
	tellsKey bool
	topic    Topic
	read     *Read // the section it fills, or nil

	trip   *trip // the request on its way, or nil
	sent   time.Time
	next   time.Time // when it is due
	failed bool      // the last one did
	// refusals counts those for too many requests in a row. Nothing is asked before
	// until then. This holds up no other job: the server counts each route by itself.
	refusals int
	until    time.Time
	logged   string // why, so that a log line is written once for each reason
	again    bool   // it was asked for after the request on its way had left
	once     bool   // read it even if it is not on screen
	light    bool   // the next request is smaller, so how long the last one took says nothing about it
}

// trip is one request on its way.
type trip struct {
	stop context.CancelFunc
	sent atomic.Int64  // when it left, or 0 while it waits for its turn
	left time.Duration // the same by core.ran, to be read when the answer is there
}

// jobs are all of them.
type jobs struct {
	positions, probe, broker                      *job
	orders, trades, holdings, funds, gtts         *job
	strategies, runs, events, lastModes           *job
	details, heldDetails, listDetails             *job
	hours, pastHours, intervals                   *job
	quotes, depth, expiries, chain, history, find *job
	strikes                                       *job
}

func newJobs(c *core) jobs {
	return jobs{
		positions: &job{name: "positions", lane: LaneAccount, tellsKey: true, read: &c.positions.Read},
		probe:     &job{name: "mode", lane: LaneAccount, tellsKey: true},
		broker:    &job{name: "broker", lane: LaneScreen, every: time.Minute, tellsKey: true},

		orders:   &job{name: "orders", lane: LaneScreen, every: OrdersEvery, topic: TopicOrders, read: &c.orders.Read},
		trades:   &job{name: "trades", lane: LaneScreen, every: TradesEvery, topic: TopicTrades, read: &c.trades.Read},
		holdings: &job{name: "holdings", lane: LaneScreen, every: HoldingsEvery, topic: TopicHoldings, read: &c.holdings.Read},
		funds:    &job{name: "funds", lane: LaneScreen, every: FundsEvery, topic: TopicFunds, read: &c.funds.Read},
		gtts:     &job{name: "standing orders", lane: LaneScreen, every: GTTsEvery, topic: TopicGTTs, read: &c.gtts.Read},

		strategies: &job{name: "strategies", lane: LaneScreen, every: StrategiesEvery, topic: TopicStrategies, read: &c.strategies.Read},
		runs:       &job{name: "strategy runs", lane: LaneScreen, every: StrategiesEvery, read: &c.strategies.RunsRead},
		events:     &job{name: "strategy events", lane: LaneScreen, every: StrategiesEvery},
		lastModes:  &job{name: "strategy results", lane: LaneIdle},

		details:     &job{name: "details", lane: LaneAccount},
		heldDetails: &job{name: "details of what is held", lane: LaneScreen},
		listDetails: &job{name: "details of a list", lane: LaneIdle},
		hours:       &job{name: "market hours", lane: LaneScreen},
		pastHours:   &job{name: "market hours of past days", lane: LaneIdle},
		intervals:   &job{name: "chart intervals", lane: LaneScreen, every: time.Hour, read: &c.library.intervals.Read},

		quotes:   &job{name: "quotes", lane: LaneScreen, every: QuotesEvery, heavy: true},
		depth:    &job{name: "depth", lane: LaneScreen},
		expiries: &job{name: "expiries", lane: LaneScreen, every: retryAfter},
		chain:    &job{name: "option chain", lane: LaneSlow, every: ChainEvery, heavy: true, read: &c.chain.Read},
		strikes:  &job{name: "strikes", lane: LaneSlow, every: retryAfter, read: &c.chain.Names},
		history:  &job{name: "history", lane: LaneSlow},
		find:     &job{name: "search", lane: LaneScreen},
	}
}

func (j *jobs) all() []*job {
	return []*job{
		j.positions, j.probe, j.broker, j.orders, j.trades, j.holdings, j.funds, j.gtts, j.strategies, j.runs, j.events, j.lastModes,
		j.details, j.heldDetails, j.listDetails, j.hours, j.pastHours, j.intervals, j.quotes, j.depth, j.expiries, j.chain, j.strikes, j.history, j.find,
	}
}

// books are those that belong to the account of one mode, apart from positions.
func (j *jobs) books() []*job { return []*job{j.orders, j.trades, j.holdings, j.funds, j.gtts} }

// due reports whether the next request of a job may be made now.
func (c *core) due(j *job) bool {
	return j.trip == nil && !c.now.Before(j.next) && !c.now.Before(j.until)
}

// soon makes a job due as soon as it can say something new.
func (c *core) soon(j *job) {
	switch {
	case j.trip == nil:
		j.next = latest(c.now, j.sent.Add(refreshGap))
	case j.trip.sent.Load() != 0:
		j.again = true
	}
}

// drop ends the request of a job because nobody waits for its answer any more.
func (c *core) drop(j *job) {
	if j.trip != nil {
		if left := j.trip.sent.Load(); left != 0 {
			j.sent = time.Unix(0, left)
		}
		j.trip.stop()
		j.trip = nil
	}
	j.again = false
	c.soon(j)
}

// ask makes the request of a job when its turn comes. send runs in a goroutine of
// its own: it may only use what does not change, and leaves the answer in variables
// of its own. Then use takes that in, on the goroutine of the owner, also after an
// error. It reports whether the answer was of any use.
func (c *core) ask(j *job, send func(ctx context.Context) error, use func(sent time.Time, err error) bool) {
	ctx, stop := context.WithCancel(c.ctx)
	t := &trip{stop: stop}
	j.trip, j.again, j.once, j.light = t, false, false, false
	if j.read != nil && j.read.At.IsZero() {
		j.read.Busy, c.urgent = true, true
	}
	lane := j.lane
	c.running.Add(1)
	go func() {
		defer c.running.Done()
		defer stop()
		if c.cfg.Pace.Wait(ctx, lane) != nil {
			return // drop or the end of the program
		}
		sent, left := c.cfg.clock()
		t.left = left
		t.sent.Store(sent.UnixNano())
		err := c.send(ctx, j.name, send)
		c.cfg.Pace.Done(lane, err)
		_, arrived := c.cfg.clock()
		took := arrived - left
		select {
		case c.answers <- func() { c.got(j, t, sent, took, use, err) }:
		case <-c.ctx.Done():
		}
	}()
}

// send makes a request and turns a bug on the way into a failed one.
func (c *core) send(ctx context.Context, name string, send func(context.Context) error) (err error) {
	defer func() {
		if fault := recover(); fault != nil {
			c.cfg.Log.Error("a read failed", "what", name, "fault", fmt.Sprint(fault), "stack", string(debug.Stack()))
			err = errBroken
		}
	}()
	return send(ctx)
}

// got takes in the end of a request.
func (c *core) got(j *job, t *trip, sent time.Time, took time.Duration, use func(time.Time, error) bool, err error) {
	if j.trip != t {
		return // dropped
	}
	j.trip, j.sent, j.failed = nil, sent, err != nil
	c.asked = t.left
	c.heard(j, err)
	c.limited(j, err)
	if j.read != nil {
		j.read.Busy = false
		j.read.Problem = ""
	}
	taken := false
	if !c.guard(func() { taken = use(sent, err) }) {
		err = errBroken
	}
	switch {
	case j.read == nil:
	case err != nil:
		j.read.Problem = problemOf(err)
	case taken && j.read.Problem != listedNothing && j.read.Problem != sentNoPrices:
		j.read.At, j.read.SentAt = c.now, sent
	}

	wait := j.every
	if err != nil {
		wait = max(PositionsEvery, min(wait, retryAfter))
		// The text of the server is for the screen only: it can hold figures of the
		// account, which the trader may have hidden there.
		if kind := kindOf(err); kind != j.logged {
			j.logged = kind
			c.cfg.Log.Warn("a read failed", "what", j.name, "failure", kind)
		}
	} else {
		j.logged = ""
	}
	if j.heavy && !j.light {
		wait = max(wait, 5*took)
	}
	if err == nil && !taken {
		wait = min(wait, PositionsEvery) // it was about the other mode
	}
	if j.read != nil && j.read.Problem == listedNothing {
		wait = min(wait, TradesEvery) // find out soon whether it is true
	}
	if j == c.jobs.positions {
		wait = c.positionsEvery()
	}
	j.next = c.now.Add(wait)
	if j.again {
		j.again, j.once = false, true
		c.soon(j)
	}
	c.urgent = true
	c.work()
}

// limited leaves something alone for a while after a refusal for too many requests.
// What the account needs is never left alone for long.
func (c *core) limited(j *job, err error) {
	if trade.FailureOf(err) != trade.FailureRateLimited {
		j.refusals = 0
		return
	}
	pause := min(limitFirst<<min(j.refusals, 8), limitMost)
	if j.lane == LaneAccount {
		pause = min(time.Duration(j.refusals+1)*time.Second, MaxPause)
	}
	j.refusals++
	j.until = c.now.Add(pause)
}

func (c *core) slowedUntil() time.Time {
	until := c.cfg.Pace.SlowedUntil()
	for _, j := range c.jobs.all() {
		if j.until.After(c.now) {
			until = latest(until, j.until)
		}
	}
	return until
}

// ---------------------------------------------------------------------------
// Whether the server answers, and its mode
// ---------------------------------------------------------------------------

// kindOf says how a read failed, without a word of the server.
func kindOf(err error) string {
	if errors.Is(err, errBroken) {
		return errBroken.Error()
	}
	return trade.KindOf(err)
}

// heard learns from how a request ended whether the server is there. A page of a proxy
// in front of it says that it is not.
func (c *core) heard(j *job, err error) {
	if errors.Is(err, errBroken) {
		return
	}
	if !trade.Answered(err) {
		c.instead = trade.KindOf(err)
		return
	}
	c.heardAt = c.now
	switch refused := trade.FailureOf(err) == trade.FailureRefused; {
	case j.tellsKey && refused && err.Error() == invalidKey:
		c.reach(Refused, "OpenAlgo does not accept the API key, or the broker is not logged in there")
		c.refusals++
	case c.server.Reach == Refused && (!j.tellsKey || refused || trade.FailureOf(err) == trade.FailureRateLimited):
		// This says nothing about the key.
	default:
		c.reach(Up, "")
	}
}

func (c *core) reach(to Reach, message string) {
	c.server.Message = message
	if to == c.server.Reach {
		return
	}
	if to == Up && c.server.Reach != Down {
		c.loginAt = c.now
	}
	c.server.Reach, c.server.Since = to, c.now
	c.urgent = true
	if to != Up {
		c.setMode(trade.ModeUnknown)
		return
	}
	c.refusals = 0
	for _, j := range c.jobs.all() {
		if j.trip == nil && j != c.jobs.positions {
			j.next = c.now
		}
	}
}

// watchServer asks for the mode by itself when the position book does not tell it,
// and finds out that the server is gone.
func (c *core) watchServer() {
	if c.server.Reach == Refused {
		return
	}
	silent := c.now.Sub(c.heardAt)
	if silent >= UnreachableAfter && c.probeFailedAt.After(c.heardAt) && c.server.Reach != Down {
		c.reach(Down, "no answer for "+silent.Round(time.Second).String()+", the last try: "+c.instead)
	}
	told := c.now.Sub(c.server.ModeAt)
	if told >= UnreachableAfter {
		c.setMode(trade.ModeUnknown) // it can have changed since
	}
	p, probe := c.jobs.positions, c.jobs.probe
	// At the start the position book is on its way already, and a wrong key must not be
	// sent more often than needed. While the mode is changing no answer to this would be
	// believed: confirmMode asks after it.
	aged := told >= modeSoon && !c.server.ModeAt.IsZero() && !c.switching()
	trouble := p.failed || aged
	if p.trip != nil {
		left := p.trip.sent.Load()
		trouble = trouble || left != 0 && c.now.Sub(time.Unix(0, left)) >= slowAnswer
	}
	needed := c.needs.Closely || c.server.Mode == trade.ModeUnknown || silent >= probeEvery || told >= probeEvery
	if !trouble || !needed || !c.due(probe) || c.now.Before(probe.sent.Add(probeEvery)) {
		return
	}
	var mode trade.Mode
	c.ask(probe, func(ctx context.Context) (err error) {
		ctx, stop := context.WithTimeout(ctx, probeLimit)
		defer stop()
		mode, err = c.cfg.Gateway.Mode(ctx)
		return err
	}, func(sent time.Time, err error) bool {
		if err != nil {
			c.probeFailedAt = c.now
			return false
		}
		c.tellMode(mode, sent)
		return true
	})
}

// tellMode takes in the mode that a reply came from. A request that started before
// the one that set the mode can only tell what was true before. Which one that is does
// not depend on the clock of the computer, since somebody can have corrected it between
// the two.
func (c *core) tellMode(mode trade.Mode, sent time.Time) {
	if mode == trade.ModeUnknown || c.asked < c.modeAsked || c.switching() {
		return
	}
	c.believeMode(mode, sent)
}

// believeMode is for the answer that is taken in now.
func (c *core) believeMode(mode trade.Mode, sent time.Time) {
	c.server.ModeAt, c.modeAsked = sent.Round(0), c.asked
	c.ageMode()
	c.setMode(mode)
}

// ageMode makes the mode as old as it really is after the clock was corrected back by
// too little for startAgain. It would be believed for longer than UnreachableAfter
// otherwise, and an order could be sent by it.
func (c *core) ageMode() {
	const little = 50 * time.Millisecond
	really := c.now.Add(c.modeAsked - c.ran)
	if !c.server.ModeAt.IsZero() && c.server.ModeAt.Sub(really) > little {
		c.server.ModeAt, c.urgent = really, true
	}
}

func (c *core) setMode(mode trade.Mode) {
	if mode == c.server.Mode {
		return
	}
	c.server.Mode = mode
	c.server.ModeChanges++
	c.urgent = true
	if mode == trade.ModeUnknown || mode == c.mode {
		return // the books stay as they are, with their age
	}
	c.changeAccount(mode)
}

// belongs takes in what a reply says about the mode, and reports whether its rows
// are about the account the server is in now.
func (c *core) belongs(b trade.Book) bool {
	c.tellMode(b.Mode, b.SentAt)
	return b.Err == nil && b.Mode != trade.ModeUnknown && b.Mode == c.server.Mode
}

func (c *core) readBroker() {
	if !c.due(c.jobs.broker) {
		return
	}
	var name string
	c.ask(c.jobs.broker, func(ctx context.Context) (err error) {
		name, err = c.cfg.Gateway.Broker(ctx)
		return err
	}, func(_ time.Time, err error) bool {
		if err != nil {
			return false
		}
		if c.server.Broker != "" && name != c.server.Broker {
			c.changeBroker()
		}
		c.server.Broker = name
		return true
	})
}

// changeBroker forgets what only the last broker said.
func (c *core) changeBroker() {
	c.gtts = GTTs{}
	searched := c.library.search.Text
	c.library = newLibrary()
	c.library.search = newSearch(searched, c.now)
	c.chain.expiries, c.chain.names = map[market.Ref]*expiryList{}, map[chainKey]*strikeList{}
	for _, j := range []*job{
		c.jobs.gtts, c.jobs.details, c.jobs.heldDetails, c.jobs.listDetails, c.jobs.hours, c.jobs.pastHours, c.jobs.intervals, c.jobs.expiries, c.jobs.strikes, c.jobs.find,
	} {
		c.drop(j) // what is on its way is from the last one
	}
	c.layRows()
}

// refresh makes books due now.
func (c *core) refresh(topics Topic) {
	if topics.Has(TopicPositions) {
		c.soon(c.jobs.positions)
	}
	for _, j := range append(c.jobs.books(), c.jobs.strategies) {
		if topics.Has(j.topic) {
			j.once = j.once || j.trip == nil
			c.soon(j)
		}
	}
	if topics.Has(TopicStrategies) {
		c.soon(c.jobs.runs)
		c.soon(c.jobs.events)
	}
}
