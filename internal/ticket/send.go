package ticket

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/savefile"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

const (
	// saveTime is how long a request waits for the disk. The price that the trader saw is
	// gone when an order leaves later, and the trader may have placed it elsewhere.
	saveTime = time.Second
	// leaveTime is how long after Confirm a request may still leave. It leaves a slow
	// broker a few seconds to say what the position is.
	leaveTime = 5 * time.Second
)

// answer is what the server said to a request of any kind.
type answer struct {
	trade.OrderResult
	refused   bool
	unreached bool
	legs      []trade.LegResult
	run       trade.StrategyResult
}

// deliver sends a request, once, and works out what the answer means. Nothing else
// sends anything. What got no connection was not sent.
func (e *engine) deliver(r *sentRequest) {
	problem := e.writeDown(r)
	var a answer
	for leaves := true; leaves; {
		e.cfg.Pace.Order()
		for wait := tick; problem == "" && wait > 0; {
			if problem = e.lastLook(r); problem == "" {
				if wait = e.takeTurn(r); wait > 0 {
					time.Sleep(wait) // and look again
				}
			}
		}
		if problem == "" {
			a = e.send(r.Request, r.Mode)
		} else if a.EndedAt.IsZero() {
			a = answer{OrderResult: trade.OrderResult{Outcome: trade.OutcomeNotSent, Message: problem, SentAt: time.Now(), EndedAt: time.Now()}}
		} else {
			a.Message = problem // it tells more than that there was no connection
		}
		// Only the close of a position that has lost its stop is worth another attempt, and
		// only when no connection was made: then nothing has reached OpenAlgo.
		if leaves = problem == "" && a.unreached && r.bare && left(time.Now(), r.until) > sweepEvery; leaves {
			e.hold(func() {
				r.missedAt = time.Now()
				r.parent.sweep.missed()
				e.publish()
			})
			time.Sleep(sweepEvery)
			e.cfg.Desk.Refresh(desk.TopicPositions) // which tells the mode as well
		}
	}

	e.mu.Lock()
	switch a.Outcome {
	case trade.OutcomeQueued:
		e.approval = true
	case trade.OutcomeAccepted, trade.OutcomeWrongMode, trade.OutcomeNothingToClose:
		if queueable(r.Request) {
			e.approval = false
		}
	}
	r.take(a, time.Now())
	r.tell(e.view())
	if r.parent != nil {
		r.parent.sweep.answered(r)
	}
	e.publish()
	e.mu.Unlock()

	if r.parent == nil { // a CancelAll and a CloseAll read the books themselves
		e.cfg.Desk.Refresh(topics(r.Request))
	}
	_ = e.save()
	e.poke()
}

// takeTurn notes that a request of a CancelAll or a CloseAll leaves now, or returns how long a
// close has to wait until the one before is long enough ago.
func (e *engine) takeTurn(r *sentRequest) (wait time.Duration) {
	if r.parent == nil {
		return 0
	}
	e.hold(func() {
		s, now := r.parent.sweep, time.Now()
		if _, closes := r.Request.(Close); closes {
			wait = s.closedAt.Add(closeGap).Sub(now)
		}
		if wait <= 0 {
			s.leaves(r.Request, now)
			r.leftAt = now
		}
	})
	return wait
}

// writeDown puts a confirmed request in the journal. It returns why the request must not
// leave, or "". When the disk answers after all, the entry is taken out again.
func (e *engine) writeDown(r *sentRequest) string {
	saved := make(chan error, 1)
	e.work.Go(func() { saved <- e.save() })
	patience := saveTime
	e.hold(func() {
		if e.slowDisk && endsRisk(r) {
			patience = 0 // it leaves in any case, and the ones before it have waited
		}
	})
	var problem string
	select {
	case err := <-saved:
		if err == nil {
			return ""
		}
		problem = savefile.Reason(err)
	case <-time.After(patience):
		problem = "the disk did not answer within a second"
		e.hold(func() { e.slowDisk = e.slowDisk || patience > 0 })
	}
	if endsRisk(r) {
		return "" // what it ends is a greater risk than a request that this program forgets
	}
	return "it could not be written down on this computer first: " + problem
}

// endsRisk reports whether a request only takes something away: an order or a position.
// It opens nothing, also when it is sent later than it was confirmed.
func endsRisk(r *sentRequest) bool {
	switch r.Request.(type) {
	case Cancel, CancelGTT, Close, StopStrategy:
		return true
	case PlaceSplit:
		return r.closing // stillFits reads the position before they leave
	}
	return false
}

// lastLook returns why a confirmed request must not leave after all, or "".
func (e *engine) lastLook(r *sentRequest) string {
	if split, ok := r.Request.(PlaceSplit); ok && r.closing && !e.stillFits(split, r.Result.SentAt.Add(leaveTime)) {
		return "the position is not what these pieces were made for any more, or it could not be read"
	}
	if err := e.otherModeFor(r); err != nil {
		return err.Error()
	}
	if now := time.Now(); r.bare && left(now, r.until) < 0 || !r.bare && passed(now, r.Result.SentAt) > leaveTime {
		return "it could not leave within a few seconds, and the market may be somewhere else by now; review it again"
	}
	return ""
}

// otherModeFor returns why the mode of the server speaks against a confirmed request, or nil.
// The close of a position whose orders were cancelled has nothing to do with what was reviewed
// under which mode any more: it leaves as long as the server is in the mode of the run, and
// waits when nobody knows that at this moment. After an attempt without a connection OpenAlgo
// may have started again in the other mode, so only what it has said since then counts.
func (e *engine) otherModeFor(r *sentRequest) (err error) {
	if r.parent == nil {
		return otherModeNow(e.cfg.Desk.Snapshot().Server, r.changes)
	}
	if !r.bare {
		e.hold(func() { err = r.parent.sweep.otherMode(e.cfg.Desk.Snapshot().Server) })
		return err
	}
	for {
		server := e.cfg.Desk.Snapshot().Server
		if err = sameMode(server, r.Mode); err == nil && !r.missedAt.IsZero() && passed(time.Now(), server.ModeAt) >= time.Since(r.missedAt) {
			err = ErrModeUnknown
		}
		if err == nil || errors.Is(err, ErrModeChanged) || left(time.Now(), r.until) <= 0 {
			return err
		}
		time.Sleep(tick)
	}
}

// sameMode returns why nobody can say that the server is in a mode now, or nil.
func sameMode(server desk.Server, mode trade.Mode) error {
	if err := otherModeNow(server, server.ModeChanges); err != nil || server.Mode == mode {
		return err
	}
	return ErrModeChanged
}

// passed is how much time has passed since a moment, by the clock on the wall or by the one
// that only runs, whichever says more. The first can be set back, and the second stands still
// while the computer sleeps.
func passed(now, since time.Time) time.Duration {
	return max(now.Round(0).Sub(since.Round(0)), now.Sub(since))
}

// left is how much time there is until a moment, by the clock that says less.
func left(now, until time.Time) time.Duration { return -passed(now, until) }

// stillFits reads the position directly before it is closed in pieces. These are plain
// orders for a fixed quantity, so on another position they would open a new one.
func (e *engine) stillFits(split PlaceSplit, until time.Time) (fits bool) {
	defer func() {
		if fault := recover(); fault != nil {
			e.log.Error("reading the position failed", "reason", fmt.Sprint(fault), "stack", string(debug.Stack()))
			fits = false
		}
	}()
	ctx, cancel := context.WithDeadline(context.Background(), until)
	defer cancel()
	o := split.Order
	read := e.cfg.Server.Positions(ctx).Find(o.Mode, o.Ref, o.Product)
	size := read.Position.Quantity.Decimal
	all := e.cfg.Desk.Snapshot().Instruments[o.Ref].WholeLots(size.Abs())
	return read.Reading == trade.Reported && all.Equal(o.Quantity) && trade.ClosingSide(size) == o.Side
}

// queueable reports whether the server keeps such a request back when it is set to
// ask for approval.
func queueable(request Request) bool {
	switch request.(type) {
	case Place, Close, PlaceBasket, PlaceSplit, PlaceGTT:
		return true
	}
	return false
}

// topics are the books that a request changes.
func topics(request Request) desk.Topic {
	switch request.(type) {
	case PlaceGTT, ModifyGTT, CancelGTT:
		return desk.TopicGTTs
	case StartStrategy, StopStrategy:
		return desk.TopicStrategies | desk.TopicOrders | desk.TopicPositions
	}
	return desk.TopicOrders | desk.TopicPositions
}

// send makes the one call for a request. It ends by itself within about a minute, so
// it is not cut short when the program is asked to end.
func (e *engine) send(request Request, mode trade.Mode) (a answer) {
	began := time.Now()
	defer func() {
		if fault := recover(); fault != nil {
			e.log.Error("sending failed", "reason", fmt.Sprint(fault), "stack", string(debug.Stack()))
			a = answer{OrderResult: trade.OrderResult{Message: "this program failed while it sent the request", SentAt: began, EndedAt: time.Now()}}
		}
	}()
	one := func(r trade.SentResult) answer {
		return answer{OrderResult: r.OrderResult, refused: r.Refused, unreached: r.Unreached}
	}
	group := func(r trade.GroupResult) answer { return answer{OrderResult: r.OrderResult, legs: r.Legs} }
	run := func(r trade.StrategyResult) answer { return answer{OrderResult: r.OrderResult, run: r} }
	ctx, server := context.Background(), e.cfg.Server
	switch r := request.(type) {
	case Place:
		return one(server.Place(ctx, r.Order))
	case Modify:
		return one(server.Modify(ctx, trade.ModifyOrder{ID: r.Was.ID, NewOrder: r.Order}))
	case Cancel:
		return answer{OrderResult: server.Cancel(ctx, trade.CancelOrder{OrderID: r.Order.ID, Mode: mode})}
	case Close:
		return one(server.ClosePosition(ctx, trade.FullClose{
			Ref: r.Position.Ref, Product: r.Position.Product, Side: trade.ClosingSide(r.Position.Quantity.Decimal), Mode: mode,
		}))
	case PlaceBasket:
		return group(server.PlaceBasket(ctx, trade.Basket{Legs: r.Legs, Mode: mode}))
	case PlaceSplit:
		return group(server.PlaceSplit(ctx, trade.Split{NewOrder: r.Order, Piece: r.Piece}))
	case PlaceGTT:
		return one(server.PlaceGTT(ctx, r.Order))
	case ModifyGTT:
		return one(server.ModifyGTT(ctx, r.Was.ID, r.Order))
	case CancelGTT:
		return one(server.CancelGTT(ctx, trade.CancelOrder{OrderID: r.Was.ID, Mode: mode}))
	case StartStrategy:
		return run(server.StartStrategy(ctx, r.Strategy.ID, r.Mode))
	case StopStrategy:
		return run(server.StopStrategy(ctx, r.Strategy.ID))
	}
	return answer{OrderResult: trade.OrderResult{Outcome: trade.OutcomeNotSent, Message: "nothing was chosen"}}
}

// states says what an outcome means for a request, or for an order of it.
var states = map[trade.Outcome]ReportState{
	trade.OutcomeUnknown: Looking, trade.OutcomeAccepted: Accepted, trade.OutcomeQueued: Queued, trade.OutcomeWrongMode: WrongMode,
	trade.OutcomeNothingToClose: NothingToClose, trade.OutcomeNotSent: NotSent,
}

// take puts the answer into the report.
func (r *sentRequest) take(a answer, now time.Time) {
	r.Result, r.Legs = a.OrderResult, a.legs
	r.search = search{since: now, refused: a.refused}
	r.run = a.run
	if len(r.orders) == 0 {
		r.State = states[a.Outcome]
		if stop, ok := r.Request.(StopStrategy); ok && r.State == Accepted && a.run.RunID != stop.Run.ID {
			r.State = Unknown // an alarm: that was not the run on screen
		}
		return
	}
	for i, o := range r.orders {
		outcome, refused, id, message := a.Outcome, a.refused, a.OrderID, a.Message
		if i < len(a.legs) {
			leg := a.legs[i]
			outcome, refused, id, message = leg.Outcome, leg.Refused, leg.OrderID, leg.Message
		}
		if a.Outcome == trade.OutcomeWrongMode && outcome != trade.OutcomeNotSent {
			outcome = trade.OutcomeWrongMode // also one without an answer: the book of that mode is out of reach
			o.mode = a.Mode
		}
		o.search = search{since: now, refused: refused}
		o.state, o.id, o.message = states[outcome], id, message
	}
	r.overall()
}
