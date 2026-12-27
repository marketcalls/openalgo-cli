package engine

import (
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// keptOrders is how many orders of the session a snapshot lists.
const keptOrders = 200

// snapshot collects the whole state for the screen. It shares nothing that will
// be changed later.
func (c *core) snapshot() *Snapshot {
	s := &Snapshot{
		At: c.now, Broker: c.broker, Mode: c.mode, ModeAt: c.modeAt, HeldBy: c.heldBy, HolderEnded: c.holderEnded,
		Activation: Activation{On: c.on, ChangedAt: c.changedAt},
		Feed:       c.feed,
		Setup:      c.setupSnapshot(),
		Ladder:     c.ladder(),
		Standard:   c.standard,
		EntryCap:   c.entryCap, EntryCapUnread: c.capUnread,
		Day: slices.Clone(c.day), DayPartial: c.dayPartial, Limit: c.limitSnapshot(),
		Alarms:    c.alarms(),
		Questions: slices.Clone(c.questions),
		Messages:  slices.Clone(c.messages),
		Chart:     c.chart.snapshot(),
		Search:    c.found,
	}
	s.Feed.FromQuotes = c.fromQuotes
	s.Search.Recent = slices.Clone(c.recent)
	if !c.on {
		s.Activation.Off, s.Activation.OffText, s.Activation.Blocked = c.off, c.offText, c.blocked()
	}
	for _, a := range c.listed() {
		s.Positions = append(s.Positions, c.positionSnapshot(a))
	}
	s.Selected = c.selected
	orders := c.ordersToShow()
	for _, o := range orders[max(len(orders)-keptOrders, 0):] {
		s.Orders = append(s.Orders, c.orderSnapshot(o))
	}
	for _, a := range c.contracts {
		for _, p := range a.waiting {
			s.Orders = append(s.Orders, c.waitingSnapshot(a, p))
		}
	}
	c.showSwitch(s)
	return s
}

// listed returns the positions to show: those opened here, then the others, then
// those frozen in the other mode.
func (c *core) listed() []*contract {
	var out []*contract
	for _, a := range c.contracts {
		open := !a.held().IsZero() || a.exit != nil
		switch {
		case a.mode == c.mode && open, a.mode != c.mode && open && a.stop != nil:
			out = append(out, a)
		}
	}
	group := func(a *contract) int {
		switch {
		case a.mode != c.mode:
			return 2
		case a.here.IsZero():
			return 1
		}
		return 0
	}
	slices.SortStableFunc(out, func(a, b *contract) int { return group(a) - group(b) })
	return out
}

// reviewSelection keeps the selection on a position that exists.
func (c *core) reviewSelection() {
	list := c.listed()
	if a := c.find(c.mode, c.selected); a != nil && (slices.Contains(list, a) || a.exposed()) {
		return
	}
	c.selected = keyOfNothing
	if len(list) > 0 && list[0].mode == c.mode {
		c.selected = list[0].key
	}
}

func (c *core) nextPosition() {
	var keys []market.Key
	for _, a := range c.listed() {
		if a.mode == c.mode {
			keys = append(keys, a.key)
		}
	}
	if len(keys) > 0 {
		c.selected = keys[(slices.Index(keys, c.selected)+1)%len(keys)]
	}
}

func (c *core) priceSnapshot(ref market.Ref) Price {
	p := c.prices[ref]
	if p == nil {
		return Price{}
	}
	return Price{
		Last: p.last.value, Bid: p.bid.value, Ask: p.ask.value,
		At: p.at(), Source: p.source, Stale: c.stale(ref),
	}
}

func (c *core) setupSnapshot() Setup {
	s := &c.setup
	out := Setup{
		Number: s.number, Kind: s.kind, Name: s.name, Exchange: s.exchange, Expiry: s.expiry,
		Product: s.product, Lots: s.lots, Market: c.marketOf(s.exchange), Loading: s.loading, Problem: s.problem, Advice: s.advice,
	}
	for _, ref := range s.panels() {
		if ref.Symbol == "" {
			out.Panels = append(out.Panels, Panel{Blocked: c.panelBlocked(market.Instrument{})})
			continue
		}
		in := c.instrument(ref)
		quantity, _ := in.Quantity(s.lots)
		panel := Panel{Instrument: in, Quantity: quantity, Price: c.priceSnapshot(ref), Blocked: c.panelBlocked(in)}
		if p := c.prices[ref]; p != nil {
			panel.Bids, panel.Asks = slices.Clone(p.bids), slices.Clone(p.asks)
		}
		panel.BuyLimit, _ = c.entryLimit(ref, trade.Buy)
		panel.SellLimit, _ = c.entryLimit(ref, trade.Sell)
		panel.NoLimits = c.noLimits(ref)
		if a := c.find(c.mode, market.NewKey(ref, s.product)); a != nil {
			panel.BuyCloses, panel.SellCloses = !a.adds(trade.Buy), !a.adds(trade.Sell)
		}
		out.Panels = append(out.Panels, panel)
	}
	return out
}

func (c *core) ladder() *Ladder {
	s := &c.setup
	if s.kind != SetupOptions || s.chain == nil {
		return nil
	}
	out := &Ladder{
		Reference: c.instrument(s.chain.reference), ReferencePrice: c.priceSnapshot(s.chain.reference),
		Expiries: slices.Clone(s.expiries), Strike: s.strike, Right: s.right,
	}
	money, known := s.chain.strikes.AtTheMoney(out.ReferencePrice.Last)
	if known {
		out.FromMoney, out.FromMoneyKnown = s.chain.strikes.StepsBetween(money, s.strike)
	}
	last := func(leg *trade.ChainLeg) decimal.Decimal { return c.priceSnapshot(legRef(leg)).Last }
	for _, strike := range s.chain.strikes.Around(s.strike, ladderRows) {
		row := s.chain.row(strike)
		out.Rows = append(out.Rows, LadderRow{
			Strike: strike, Call: last(row.Call), Put: last(row.Put),
			AtMoney: known && strike.Equal(money), Selected: strike.Equal(s.strike),
		})
	}
	return out
}

func (c *core) positionSnapshot(a *contract) Position {
	held := a.held()
	out := Position{
		Key: a.key, Instrument: a.in, Product: a.product, Mode: a.mode, Quantity: held, Here: a.here,
		Confirmed: !a.failed && a.missing.IsZero() && a.settling.IsZero() && a.mode == c.mode,
		ReadAt:    a.readAt, Entry: a.entry, Approximate: a.approx,
		Price: c.priceSnapshot(a.ref()), Stop: c.stopSnapshot(a), Busy: c.busy(a),
	}
	if out.Entry.IsZero() && a.stop != nil && a.stop.Provisional {
		out.Entry, out.Approximate = a.anchor, true
	}
	out.PnL.Currency = a.in.Currency
	if out.Entry.IsPositive() && out.Price.Last.IsPositive() && !held.IsZero() {
		move := out.Price.Last.Sub(out.Entry)
		if held.IsNegative() {
			out.PnL.Points = decimal.NewNullDecimal(move.Neg())
		} else {
			out.PnL.Points = decimal.NewNullDecimal(move)
		}
		if money, ok := a.in.Money(move, held); ok {
			out.PnL.Money = decimal.NewNullDecimal(money)
		}
	}
	return out
}

func (c *core) stopSnapshot(a *contract) Stop {
	if c.watching() {
		return Stop{State: StopWatching} // only the other terminal knows
	}
	if a.stop == nil || !a.stop.Protection.IsSet() && a.stop.Broker == nil {
		return Stop{}
	}
	s := a.stop
	out := Stop{
		Protection: s.Protection, StopPrice: s.StopPrice, Target: s.TargetPrice, Trail: s.TrailPoints,
	}
	if first := levels(s.Long, s.Protection, a.anchor); s.TrailPoints.IsPositive() {
		out.Trailing = !s.StopPrice.IsZero() && !s.StopPrice.Equal(first.StopPrice)
	}
	p, ex := c.priceOf(a.ref()), market.Lookup(a.key.Exchange)
	price, ok := c.stopPrice(a)
	_, fallback := p.forStop(ex.StopPrice, s.Long)
	closed := c.marketOf(a.key.Exchange) == market.MarketClosed
	switch {
	case a.mode != c.mode || c.suspect:
		out.State = StopFrozen
	case s.Broker != nil:
		out.State = StopAtBroker
	case a.exit != nil:
		out.State = StopClosing
	case a.passed != hitNothing:
		out.State = StopAsking
	case !a.hold.IsZero(), !closed && !ok && c.now.Sub(later(p.freshAt(ex.StopPrice, s.Long), p.from)) >= noPriceAfter,
		!closed && price.IsZero():
		out.State = StopNoPrice
	case s.Provisional:
		out.State = StopProvisional
	default:
		out.State = StopWorking
	}
	switch {
	case !a.hold.IsZero():
		out.Note = "waiting for the position to be read"
	case fallback:
		out.Note = "uses the last price, because there is no order book"
	case ex.StopPrice == market.StopPriceUnknown:
		out.Note = "uses the last price, because nothing better is known about this exchange"
	case s.Protection.Stop.IsSet() && s.StopPrice.IsZero():
		out.Note = "the stop distance is larger than the price, so it can never be reached"
	case s.StopPrice.IsZero() && s.TrailPoints.IsPositive():
		out.Note = "the trail begins once the price has moved in your favor"
	}
	return out
}

// busy says what is going on with a position.
func (c *core) busy(a *contract) string {
	x := a.exit
	switch {
	case a.atBroker != nil && a.atBroker.releasing:
		return "canceling the stop at the broker"
	case a.atBroker != nil && !a.atBroker.resting:
		return "placing a stop order at the broker"
	case x != nil && a.exitQueued():
		return "the close waits for approval in OpenAlgo"
	case x != nil && c.now.Before(a.closeAfter) && a.closing() == nil && !a.reduced:
		return "closing, waiting for the server's position to be up to date"
	case x != nil && a.reduced, x == nil && !a.settling.IsZero():
		return "waiting for the position to update"
	case x != nil && x.purpose == store.PurposeStop:
		return "the stop was reached, closing"
	case x != nil && x.purpose == store.PurposeTarget:
		return "the target was reached, closing"
	case x != nil:
		return "closing"
	case a.unexplained() != nil:
		return "looking for an order"
	case a.limitOpen() != nil:
		return "a limit order is open"
	case len(a.waiting) > 0:
		return "a press is waiting"
	}
	return ""
}

func (c *core) orderSnapshot(o *order) Order {
	out := Order{
		ID: o.id, OrderID: o.orderID, Purpose: o.purpose, Instrument: c.instrument(o.key.Ref()), Product: o.product,
		Mode: o.mode, WrongMode: o.strayed, Side: o.side, Quantity: o.quantity, State: o.state(), Filled: o.filled,
		Limit: o.limit, AveragePrice: o.average, ShownPrice: o.shown, PressedAt: o.pressedAt, Reason: o.reason,
	}
	if a := c.find(o.mode, o.key); a != nil {
		out.MayGrow = a.mayGrow(o, c.now)
	}
	if o.full() {
		out.Quantity = o.held.Abs()
	}
	if out.AveragePrice.IsZero() {
		out.AveragePrice = o.rough
	}
	if out.AveragePrice.IsPositive() && o.shown.IsPositive() {
		out.Slippage = decimal.NewNullDecimal(o.side.Signed(out.AveragePrice.Sub(o.shown)))
	}
	if !o.acceptedAt.IsZero() && !o.restored {
		out.Latency = max(o.acceptedAt.Sub(o.pressedAt), time.Duration(0))
	}
	return out
}

// waitingSnapshot describes a press that waits its turn.
func (c *core) waitingSnapshot(a *contract, p *press) Order {
	out := Order{
		Purpose: store.PurposeEntry, Instrument: a.in, Product: a.product, Mode: a.mode, Side: p.side,
		Quantity: p.quantity, Limit: p.limit, State: OrderWaiting, ShownPrice: p.shown, PressedAt: p.at,
	}
	if p.kind != pressOrder {
		out.Side = trade.ClosingSide(a.held())
		out.Purpose, out.Quantity = store.PurposeReverse, a.held().Abs()
	}
	if p.kind == pressHalf {
		out.Purpose, out.Quantity = store.PurposeHalf, a.in.Half(a.held())
	}
	return out
}

func (o *order) state() OrderState {
	switch o.phase {
	case phaseSending:
		return OrderSending
	case phaseUnknown:
		return OrderUnknown
	case phaseQueued:
		return OrderQueued
	case phaseEnded:
		return o.final
	}
	if o.filled.Valid && o.filled.Decimal.IsPositive() {
		return OrderPartial
	}
	return OrderWorking
}
