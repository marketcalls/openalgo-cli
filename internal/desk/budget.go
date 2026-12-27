package desk

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// cost is the time in which the budget for one read grows back.
const cost = time.Second / ReadsPerSecond

// laneRules hold back the lanes whose requests are heavy or can wait.
var laneRules = [...]struct {
	open int           // how many at the same time, or 0 for any number
	gap  time.Duration // the least time between two starts
}{
	LaneAccount: {}, LaneScreen: {},
	LaneChart: {gap: time.Second / 2},
	LaneSlow:  {open: 2, gap: time.Second / 2},
	LaneIdle:  {open: 1, gap: time.Second},
}

type pacer struct {
	mu sync.Mutex
	// full is when the whole budget is there again. Every request moves it on by its
	// cost.
	full  time.Time
	lanes [len(laneRules)]laneState
	queue []*waiter // by lane, and in each the first to ask first
	timer *time.Timer
}

type laneState struct {
	open     int       // requests that have no answer yet
	next     time.Time // when the gap after the last start is over
	refusals int       // in a row
	until    time.Time // the pause after a refusal
}

type waiter struct {
	lane Lane
	went chan struct{} // closed when it may go
	gone bool          // went is closed
}

// NewPacer returns a Pacer with its whole budget.
func NewPacer() Pacer { return &pacer{} }

func (p *pacer) Wait(ctx context.Context, lane Lane) error {
	w := &waiter{lane: lane, went: make(chan struct{})}
	p.mu.Lock()
	at := slices.IndexFunc(p.queue, func(other *waiter) bool { return other.lane > lane })
	if at < 0 {
		at = len(p.queue)
	}
	p.queue = slices.Insert(p.queue, at, w)
	p.letGo()
	p.mu.Unlock()

	select {
	case <-w.went:
		return nil
	case <-ctx.Done():
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if w.gone {
		return nil // both at the same moment: the caller has to call Done
	}
	p.queue = slices.DeleteFunc(p.queue, func(other *waiter) bool { return other == w })
	p.letGo()
	return ctx.Err()
}

// letGo lets every waiter go that may, and sets the timer for the next one. The
// lock is held.
func (p *pacer) letGo() {
	now := time.Now()
	var next time.Time // when the first of those left may go
	for i := 0; i < len(p.queue); {
		w := p.queue[i]
		at, possible := p.ready(w.lane)
		switch {
		case !possible: // Done lets it go
		case at.After(now):
			if next.IsZero() || at.Before(next) {
				next = at
			}
		default:
			lane := &p.lanes[w.lane]
			lane.open++
			lane.next = now.Add(laneRules[w.lane].gap)
			p.spend(now)
			w.gone = true
			close(w.went)
			p.queue = slices.Delete(p.queue, i, i+1)
			continue
		}
		i++
	}
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
	if !next.IsZero() {
		p.timer = time.AfterFunc(next.Sub(now), func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.letGo()
		})
	}
}

// ready returns when a read of a lane may go. possible is false while it has to
// wait for another one to end.
func (p *pacer) ready(lane Lane) (at time.Time, possible bool) {
	state, rule := p.lanes[lane], laneRules[lane]
	at = latest(p.full.Add(-(ReadBurst-1)*cost), state.next, state.until)
	return at, rule.open == 0 || state.open < rule.open
}

// spend takes one request out of the budget, which never holds less than none.
func (p *pacer) spend(now time.Time) {
	p.full = latest(p.full, now).Add(cost)
	if empty := now.Add(ReadBurst * cost); p.full.After(empty) {
		p.full = empty
	}
}

func (p *pacer) Done(lane Lane, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	state := &p.lanes[lane]
	state.open--
	switch {
	case trade.FailureOf(err) == trade.FailureRateLimited:
		state.refusals++
		state.until = time.Now().Add(min(time.Duration(state.refusals)*time.Second, MaxPause))
	case err == nil:
		state.refusals, state.until = 0, time.Time{}
	}
	p.letGo()
}

func (p *pacer) Order() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.spend(time.Now())
	p.letGo()
}

func (p *pacer) SlowedUntil() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	var until time.Time
	for _, lane := range p.lanes {
		until = latest(until, lane.until)
	}
	if !until.After(time.Now()) {
		return time.Time{}
	}
	return until
}

func latest(times ...time.Time) time.Time {
	return slices.MaxFunc(times, time.Time.Compare)
}
