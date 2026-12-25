package ticket

import (
	"context"
	"fmt"
	"runtime/debug"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// answer is what the server said to a request of any kind.
type answer struct {
	trade.OrderResult
	refused bool
	legs    []trade.LegResult
	run     trade.StrategyResult
}

// deliver sends a request, once, and works out what the answer means. Nothing else
// sends anything.
func (e *engine) deliver(r *sentRequest) {
	e.save() // before it leaves
	e.cfg.Pace.Order()
	a := answer{OrderResult: trade.OrderResult{Outcome: trade.OutcomeNotSent, Message: e.lastLook(r), SentAt: time.Now(), EndedAt: time.Now()}}
	if a.Message == "" {
		a = e.send(r.Request, r.Mode)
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
	e.publish()
	e.mu.Unlock()

	e.cfg.Desk.Refresh(topics(r.Request))
	e.save()
	e.poke()
}

// lastLook returns why a confirmed request must not leave after all, or "".
func (e *engine) lastLook(r *sentRequest) string {
	if split, ok := r.Request.(PlaceSplit); ok && r.closing && !e.stillFits(split) {
		return "the position is not what these pieces were made for any more, or it could not be read"
	}
	if err := otherModeNow(e.cfg.Desk.Snapshot().Server, r.changes); err != nil {
		return err.Error()
	}
	return ""
}

// stillFits reads the position directly before it is closed in pieces. These are plain
// orders for a fixed quantity, so on another position they would open a new one.
func (e *engine) stillFits(split PlaceSplit) (fits bool) {
	defer func() {
		if fault := recover(); fault != nil {
			e.log.Error("reading the position failed", "reason", fmt.Sprint(fault), "stack", string(debug.Stack()))
			fits = false
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), DetailsTime)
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
	one := func(r trade.SentResult) answer { return answer{OrderResult: r.OrderResult, refused: r.Refused} }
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
