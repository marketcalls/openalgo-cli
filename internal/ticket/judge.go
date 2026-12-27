package ticket

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// openReview is the review on screen, with what is needed to judge it.
type openReview struct {
	Review
	began   time.Time
	changes uint64 // desk.Server.ModeChanges when it began
	// closing is true for a split that closes a whole position.
	closing bool
	list    sweepList // for a CancelAll or a CloseAll

	ctx            context.Context //nolint:containedctx // the reads for the cost end with the review
	stop           context.CancelFunc
	margin, charge progress
}

// progress is how far one read for the cost is.
type progress uint8

const (
	notAsked progress = iota
	asked
	answeredOrFailed
)

func keyOf(p trade.Position) market.Key { return market.NewKey(p.Ref, p.Product) }

func (e *engine) Review(request Request) uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.closeReview()
	e.lastID++
	view, now := e.view(), time.Now()
	r := &openReview{began: now, changes: view.Server.ModeChanges}
	r.ctx, r.stop = context.WithCancel(context.Background())
	r.Review = Review{ID: e.lastID, Request: inMode(request, view.Server.Mode), Mode: view.Server.Mode, ChangedAt: now}
	if split, ok := request.(PlaceSplit); ok {
		held, _ := position(view, market.NewKey(split.Order.Ref, split.Order.Product))
		size := held.Quantity.Decimal
		all := view.Instruments[split.Order.Ref].WholeLots(size.Abs())
		r.closing = all.IsPositive() && split.Order.Side == trade.ClosingSide(size) && split.Order.Quantity.Equal(all)
	}
	r.list.had = view.Orders.Mode == r.Mode && len(openRows(view.Orders.Rows)) > 0
	r.list.hadPositions = view.Positions.Mode == r.Mode && slices.ContainsFunc(view.Positions.Rows, func(p desk.Position) bool { return openPosition(p.Position) })
	e.review = r
	e.judge(r, view, now)
	e.publish()
	e.poke()
	return r.ID
}

// inMode returns a copy of a request with its mode filled in, which shares nothing
// with the original.
func inMode(request Request, mode trade.Mode) Request {
	switch r := request.(type) {
	case Place:
		r.Order.Mode = mode
		return r
	case Modify:
		r.Order.Mode = mode
		return r
	case CancelAll:
		return CancelAll{}
	case CloseAll:
		return CloseAll{}
	case PlaceBasket:
		r.Legs = slices.Clone(r.Legs)
		for i := range r.Legs {
			r.Legs[i].Mode = mode
		}
		return r
	case PlaceSplit:
		r.Order.Mode = mode
		return r
	case PlaceGTT:
		r.Order.Mode = mode
		return r
	case ModifyGTT:
		r.Order.Mode = mode
		r.Was.Triggers, r.Was.Legs = slices.Clone(r.Was.Triggers), slices.Clone(r.Was.Legs)
		return r
	case CancelGTT:
		r.Was.Triggers, r.Was.Legs = slices.Clone(r.Was.Triggers), slices.Clone(r.Was.Legs)
		return r
	}
	return request
}

func (e *engine) closeReview() {
	if e.review != nil {
		e.review.stop()
		e.review = nil
	}
}

func (e *engine) Drop(id uint64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.review != nil && e.review.ID == id {
		e.closeReview()
		e.publish()
	}
}

func (e *engine) Accept(id uint64, kind WarningKind) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.review == nil || e.review.ID != id {
		return
	}
	for i := range e.review.Warnings {
		if w := &e.review.Warnings[i]; w.Kind == kind && w.Level == LevelMustAccept {
			w.Accepted = true
		}
	}
	e.publish()
}

// judge works out the state, the problems and the warnings of the review from what is
// known now. The lock is held.
func (e *engine) judge(r *openReview, view *desk.Snapshot, now time.Time) {
	if r.State == Blocked {
		return // for good
	}
	turned := false
	if request, closes := r.Request.(Close); closes {
		// The review shows the position as it is now. When it has turned around, the
		// trader has to look at it again.
		if now, there := position(view, keyOf(request.Position)); there && now.Quantity.Valid {
			turned = now.Quantity.Decimal.Sign() != request.Position.Quantity.Decimal.Sign()
			r.Request = Close{now}
		}
	}
	problems, missing := e.refusals(r, view), []string(nil)
	soon, lagging, late := false, "", map[string]Problem{}
	if len(problems) == 0 {
		switch r.Request.(type) {
		case CancelAll:
			turned = e.listOrders(r, view, now)
			problems, late[theOrderBook] = r.list.problems(r.Request.(CancelAll)), r.list.tooLate()
		case CloseAll:
			turned = e.listPositions(r, view, now)
			problems, late = r.list.problemsOf(r.Request.(CloseAll)), r.list.closeAllLate()
		}
	}
	if len(problems) == 0 {
		problems, missing = check(r.Request, view)
	}
	if len(problems) == 0 {
		var more []string
		more, soon = e.waitsFor(r, view, now)
		missing = append(missing, more...)
		problems, more, lagging = e.earlier(r, view, now, late)
		missing = append(missing, more...)
	}
	r.Cost.Value = value(costed(r.Request, view), view)
	waiting := e.costOpen(r, view, now)
	r.Cost.Busy = waiting || r.margin == asked || r.charge == asked

	_, closes := r.Request.(Close)
	state := Ready
	switch {
	case len(problems) > 0:
		state = Blocked
	case len(missing) > 0 && now.Sub(r.began) >= DetailsTime:
		state = Blocked
		for _, name := range missing {
			problem, there := late[name]
			if !there {
				problem = Problem{Text: "OpenAlgo did not answer in time with " + name}
			}
			problems = append(problems, problem)
		}
	case len(missing) > 0 || soon || waiting && !closes:
		state = Checking
	}
	if state == Blocked {
		r.stop()
		r.Cost.Busy = false
		if modifies(r.Request) {
			e.cfg.Desk.Refresh(topics(r.Request)) // so that the trader goes back to what is there now
		}
	}

	var unread []bookName
	if sweeps(r.Request) && !soon {
		unread = e.unreadBooks(r, view)
	}
	_, order := r.Request.(Modify)
	list := warnings(r.Request, situation{
		desk: view, now: now, cost: r.Cost, waiting: waiting, earlier: e.orders(), unsureRun: e.unsureRun(r.Request), approval: e.approval, lagging: lagging,
		sweep: r.list, unread: unread,
		oldBook: order && !soon && (!e.readSince(orderBook, r.Mode, r.began) || now.Sub(view.Orders.At) > DetailsTime),
	})
	changed := turned || state != r.State
	for i := range list {
		w := &list[i]
		at := slices.IndexFunc(r.Warnings, func(old Warning) bool { return old.Kind == w.Kind })
		// What was accepted is the text, not only the kind.
		if at >= 0 && (w.Level < LevelMustAccept || r.Warnings[at].Text == w.Text) {
			w.Accepted = r.Warnings[at].Accepted
		} else if w.Level > LevelNote {
			changed = true
		}
	}
	r.State, r.Problems, r.Warnings = state, problems, list
	if changed {
		r.ChangedAt = now
	}
}

// refusals is why nothing at all can be sent.
func (e *engine) refusals(r *openReview, view *desk.Snapshot) []Problem {
	mode := otherModeNow(view.Server, r.changes)
	switch {
	case e.cfg.HeldBy != nil:
		return []Problem{{Text: ErrHeld.Error()}}
	case mode != nil:
		return []Problem{{Text: mode.Error()}}
	}
	if sweeps(r.Request) && e.sweeping() {
		return []Problem{{Text: ErrSweeping.Error()}}
	}
	return nil
}

// earlier says whether an order from here keeps a close back. The server works out a
// full close from a position book that can run behind, so two orders that take away
// from the same position must never be on their way together.
//
// lagging names an order that has ended, although no position book shows it even
// after a long time. The trader then decides. late is given what to say about something
// missing when it does not come in time, where that is more than that it did not.
func (e *engine) earlier(r *openReview, view *desk.Snapshot, now time.Time, late map[string]Problem) (problems []Problem, missing []string, lagging string) {
	var p trade.Position
	switch request := r.Request.(type) {
	case Close:
		p = request.Position
	case PlaceSplit:
		if !r.closing {
			return nil, nil, ""
		}
		p = trade.Position{Ref: request.Order.Ref, Product: request.Order.Product}
		held, _ := position(view, keyOf(p))
		if all := view.Instruments[p.Ref].WholeLots(held.Quantity.Decimal.Abs()); !all.Equal(request.Order.Quantity) {
			return []Problem{{Text: "the position has changed, so these pieces do not fit it any more: start again"}}, nil, ""
		}
	default:
		return nil, nil, ""
	}
	if e.closingNow(r.Mode, keyOf(p)) {
		return []Problem{{Text: "close all is working on this contract"}}, nil, ""
	}
	return e.earlierFor(keyOf(p), nil, r.began, view, now, late)
}

// earlierFor is earlier for one position. The orders in own do not count, and an order book
// from before since proves nothing.
func (e *engine) earlierFor(key market.Key, own []string, since time.Time, view *desk.Snapshot, now time.Time, late map[string]Problem) (problems []Problem, missing []string, lagging string) {
	held, _ := position(view, key)
	side := trade.ClosingSide(held.Quantity.Decimal)
	block := func(format string, args ...any) ([]Problem, []string, string) {
		return []Problem{{
			Text: fmt.Sprintf(format, args...), Private: true, Hidden: "an earlier order from here for this contract is not over, so another could open a new position",
		}}, nil, ""
	}
	for _, o := range e.orders() {
		if !o.reduces(view.Server.Mode, key, side) || o.state == Queued || o.id != "" && slices.Contains(own, o.id) {
			continue
		}
		name := "order " + o.id
		switch {
		case o.state == Sending:
			return block("an earlier request has no answer yet: %s", o.line)
		case o.unsure():
			return block("it is not known what became of an earlier request: %s, sent at %s. Look at the order book, and then dismiss its report", o.line, timeOfDay(o.sentAt))
		case !o.endedAt.IsZero() && now.Sub(o.endedAt) < LookFor:
			book := "a position book that shows " + name
			missing = append(missing, book)
			if o.behind {
				late[book] = Problem{
					Text:    fmt.Sprintf("the position book still shows the size from before %s, so a close could open a new position. If you do hold it, send a %s from the ticket", name, side),
					Private: true, Hidden: "the position book still shows the size from before an earlier order from here, so a close could open a new position",
				}
			}
		case !o.endedAt.IsZero(), o.row.ID == "" && now.Sub(o.since) >= LookFor:
			lagging = name
		case o.row.ID == "" || o.readAt.Before(since):
			missing = append(missing, "an order book that shows "+name)
		default:
			return block("%s from here has not ended: %s. Cancel it first, or wait", name, cmp.Or(o.line, o.Symbol))
		}
	}
	return nil, missing, lagging
}

// unsureRun returns the last request about the same strategy whose outcome is not
// certain.
func (e *engine) unsureRun(request Request) string {
	start, ok := request.(StartStrategy)
	if !ok {
		return ""
	}
	for _, r := range e.sent {
		var strategy trade.Strategy
		switch was := r.Request.(type) {
		case StartStrategy:
			strategy = was.Strategy
		case StopStrategy:
			strategy = was.Strategy
		default:
			continue
		}
		if strategy.ID == start.Strategy.ID && unsure(r.State) {
			return r.Line
		}
	}
	return ""
}

// costOpen reports whether the review should still wait for its cost.
func (e *engine) costOpen(r *openReview, view *desk.Snapshot, now time.Time) bool {
	if len(costed(r.Request, view)) == 0 || now.Sub(r.began) >= CostTime {
		return false
	}
	return r.margin != answeredOrFailed || r.charge != answeredOrFailed
}

// askCost asks for the margin, the money available and the charges, each once for
// every review. The lock is held.
func (e *engine) askCost(r *openReview, view *desk.Snapshot, now time.Time) {
	orders := costed(r.Request, view)
	if r.State == Blocked || len(orders) == 0 {
		return
	}
	for _, o := range orders {
		if _, known := view.Instruments[o.Ref]; !known {
			return // it may not even be a contract
		}
	}
	if r.margin == notAsked {
		e.askMargin(r, orders)
	}
	if r.charge != notAsked {
		return
	}
	list, known := charged(r.Request, view)
	switch {
	case len(orders) > MaxCharged:
		r.charge, r.Cost.ChargesProblem = answeredOrFailed, fmt.Sprintf("OpenAlgo works them out for one order at a time, and this has more than %d", MaxCharged)
	case known:
		r.Cost.ChargesProblem = ""
		e.askCharges(r, list)
	case now.Sub(r.began) >= CostTime:
		r.Cost.ChargesProblem = "there is no price to work them out with"
	}
}

func (e *engine) askMargin(r *openReview, orders []trade.NewOrder) {
	if _, closes := r.Request.(Close); closes {
		r.margin, r.Cost.MarginProblem = answeredOrFailed, "it is not asked for when a position is closed"
		return
	}
	r.margin = asked
	var funds trade.Funds
	e.ask(r.ctx, func(ctx context.Context) error {
		funds = e.cfg.Records.Funds(ctx)
		return funds.Err
	}, func(err error) {
		if err == nil && funds.Mode == r.Mode {
			r.Cost.Available = funds.Available
		}
	})
	var margin trade.Margin
	e.ask(r.ctx, func(ctx context.Context) (err error) {
		margin, err = e.cfg.Server.Margin(ctx, orders)
		return err
	}, func(err error) {
		r.margin, r.Cost.Margin, r.Cost.MarginProblem = answeredOrFailed, margin, r.problemOf(err)
	})
}

// askCharges asks for the charges of each order and adds them up. The sum is only
// known when every part is.
func (e *engine) askCharges(r *openReview, list []charge) {
	r.charge = asked
	sums := make([]trade.Charges, len(list))
	left, problem := len(list), ""
	for i, c := range list {
		e.ask(r.ctx, func(ctx context.Context) (err error) {
			sums[i], err = e.cfg.Server.Charges(ctx, c.order, c.price)
			return err
		}, func(err error) {
			if text := r.problemOf(err); text != "" {
				problem = text
			}
			if left--; left > 0 {
				return
			}
			r.charge, r.Cost.ChargesProblem = answeredOrFailed, problem
			if problem == "" {
				r.Cost.Charges = addCharges(list, sums)
			}
		})
	}
}

// problemOf says why a part of the cost is not known. A review that has ended has
// stopped its own reads, and that says nothing about the server.
func (r *openReview) problemOf(err error) string {
	if err == nil || r.ctx.Err() != nil {
		return ""
	}
	return err.Error()
}

func addCharges(list []charge, sums []trade.Charges) trade.Charges {
	add := func(part func(trade.Charges) decimal.NullDecimal) decimal.NullDecimal {
		total := decimal.Zero
		for i, one := range sums {
			if !part(one).Valid {
				return decimal.NullDecimal{}
			}
			total = total.Add(part(one).Decimal.Mul(decimal.NewFromInt(list[i].times)))
		}
		return decimal.NewNullDecimal(total)
	}
	return trade.Charges{
		Total:     add(func(c trade.Charges) decimal.NullDecimal { return c.Total }),
		Brokerage: add(func(c trade.Charges) decimal.NullDecimal { return c.Brokerage }),
		Taxes:     add(func(c trade.Charges) decimal.NullDecimal { return c.Taxes }),
		Other:     add(func(c trade.Charges) decimal.NullDecimal { return c.Other }),
	}
}
