package ticket

import (
	"errors"
	"fmt"
	"slices"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// checks collects what is wrong with one request.
type checks struct {
	desk     *desk.Snapshot
	leg      int
	problems []Problem
	missing  []string
}

// check returns what is wrong with a request, and what the desk does not know yet
// although it is needed to be sure.
func check(request Request, s *desk.Snapshot) (problems []Problem, missing []string) {
	c := &checks{desk: s}
	switch r := request.(type) {
	case Place:
		c.order(r.Order, true)
	case Modify:
		c.modify(r)
	case Cancel:
		c.restingOrder(r.Order)
	case Close:
		c.closing(r.Position)
	case PlaceBasket:
		c.basket(r.Legs)
	case PlaceSplit:
		c.split(r)
	case PlaceGTT:
		c.standingBook()
		c.standing(r.Order)
	case ModifyGTT:
		c.modifyStanding(r)
	case CancelGTT:
		c.activeStanding(r.Was)
	case StartStrategy:
		c.start(r)
	case StopStrategy:
		c.stop(r)
	default:
		c.add(FieldNone, "nothing is chosen")
	}
	return c.problems, c.missing
}

func (c *checks) add(field Field, format string, args ...any) {
	c.problems = append(c.problems, Problem{Leg: c.leg, Field: field, Text: fmt.Sprintf(format, args...)})
}

func (c *checks) sandbox() bool { return c.desk.Server.Mode == trade.ModeSandbox }

// readIn reports whether a book was read in the mode the server is in now.
func (c *checks) readIn(read desk.Read, mode trade.Mode, name string) bool {
	if read.At.IsZero() || mode != c.desk.Server.Mode {
		c.missing = append(c.missing, name)
		return false
	}
	return true
}

// contract checks the instrument. ok is false when nothing else can be said about the
// order. The details are empty while they are not known.
func (c *checks) contract(ref market.Ref) (in market.Instrument, ok bool) {
	in, known := c.desk.Instruments[ref]
	reason, refused := c.desk.Unknown[ref]
	before := len(c.problems)
	switch {
	case ref.Symbol == "" || ref.Exchange == "":
		c.add(FieldContract, "choose a contract")
	case known:
		if err := in.Tradable(); err != nil {
			c.add(FieldContract, "%s", err)
		}
	case market.Lookup(ref.Exchange).Trading == market.No:
		c.add(FieldContract, "%s", market.ErrNotTradable)
	case refused:
		const text = "OpenAlgo has no details of this contract"
		c.problems = append(c.problems, Problem{Leg: c.leg, Field: FieldContract, Text: text + ": " + reason, Private: true, Hidden: text})
	default:
		c.missing = append(c.missing, "the details of "+ref.Symbol)
	}
	return in, len(c.problems) == before
}

func (c *checks) side(side trade.Side) {
	if side != trade.Buy && side != trade.Sell {
		c.add(FieldSide, "choose BUY or SELL")
	}
}

func (c *checks) product(ref market.Ref, product market.Product) {
	products := market.Lookup(ref.Exchange).Products
	switch {
	case product == "":
		c.add(FieldProduct, "choose a product")
	case len(products) > 0 && !slices.Contains(products, product):
		c.add(FieldProduct, "%s has no %s", ref.Exchange, product)
	}
}

// quantity checks how much is traded. whole says that it goes out in one order.
func (c *checks) quantity(in market.Instrument, quantity decimal.Decimal, whole bool) {
	freeze := in.WholeLots(in.FreezeQty)
	switch _, lots := in.Lots(quantity); {
	case !quantity.IsPositive():
		c.add(FieldQuantity, "enter a quantity")
	case c.sandbox() && !quantity.IsInteger():
		c.add(FieldQuantity, "%s", market.ErrFractionInSandbox)
	case in.LotSize.IsPositive() && !lots:
		c.add(FieldQuantity, "it trades in whole lots of %s", in.LotSize)
	case whole && freeze.IsPositive() && quantity.GreaterThan(freeze):
		c.add(FieldQuantity, "the exchange takes at most %s in one order: split it", freeze)
	}
}

// price checks one price or trigger. what names it, such as "a trigger".
func (c *checks) price(field Field, in market.Instrument, price decimal.Decimal, what string) {
	switch {
	case !price.IsPositive():
		c.add(field, "enter %s", what)
	case !in.RoundPrice(price, market.RoundDown).Equal(price):
		c.add(field, "%s goes in steps of %s", what, in.TickSize)
	}
}

const (
	aPrice   = "a price"
	aTrigger = "a trigger"
)

// order checks a new order, or a changed one as a whole. whole says that it goes out
// in one piece.
func (c *checks) order(o trade.NewOrder, whole bool) {
	in, ok := c.contract(o.Ref)
	if !ok {
		return
	}
	c.side(o.Side)
	c.product(o.Ref, o.Product)
	c.quantity(in, o.Quantity, whole)

	wantsPrice := o.PriceType == trade.PriceLimit || o.PriceType == trade.PriceStopLimit
	wantsTrigger := o.PriceType == trade.PriceStopLimit || o.PriceType == trade.PriceStopMarket
	if o.PriceType != trade.PriceMarket && !wantsPrice && !wantsTrigger {
		c.add(FieldPriceType, "choose a price type")
		return
	}
	switch {
	case wantsPrice:
		c.price(FieldPrice, in, o.Price, aPrice)
	case !o.Price.IsZero():
		c.add(FieldPrice, "a %s order has no price", o.PriceType)
	}
	switch {
	case wantsTrigger:
		c.price(FieldTrigger, in, o.Trigger, aTrigger)
	case !o.Trigger.IsZero():
		c.add(FieldTrigger, "a %s order has no trigger", o.PriceType)
	}
	if o.PriceType == trade.PriceStopLimit && o.Price.IsPositive() && o.Trigger.IsPositive() {
		c.limitAfterTrigger(o)
	}
	switch {
	case o.Disclosed.IsNegative() || !o.Disclosed.IsInteger():
		c.add(FieldDisclosed, "it has to be a whole number")
	case o.Disclosed.IsPositive() && o.Disclosed.GreaterThan(o.Quantity):
		c.add(FieldDisclosed, "it can be up to the quantity")
	}
}

// limitAfterTrigger refuses a stop whose limit is on the wrong side of its trigger. Once the
// price has gone through the trigger it is already beyond such a limit, so the order would
// only wait, and the trader would think that a position is protected.
func (c *checks) limitAfterTrigger(o trade.NewOrder) {
	if wrong := o.Side == trade.Buy && o.Price.LessThan(o.Trigger) || o.Side == trade.Sell && o.Price.GreaterThan(o.Trigger); wrong {
		c.add(FieldPrice, "the limit of a %s stop has to be at its trigger or %s it: when the price reaches %s, a limit of %s does not trade",
			o.Side, beyond(o.Side), inWords(c.desk, o.Ref, o.Trigger), inWords(c.desk, o.Ref, o.Price))
	}
}

// beyond says on which side of its trigger the limit of a stop trades.
func beyond(side trade.Side) string {
	if side == trade.Sell {
		return "below"
	}
	return "above"
}

func (c *checks) basket(legs []trade.NewOrder) {
	switch {
	case len(legs) == 0:
		c.add(FieldNone, "the basket is empty")
		return
	case len(legs) > trade.MaxBasketLegs:
		c.add(FieldNone, "a basket has at most %d legs", trade.MaxBasketLegs)
		return
	}
	symbols := map[string]bool{}
	for i, leg := range legs {
		c.leg = i
		// The answer names only the symbol, so two of them could not be told apart.
		if leg.Symbol != "" && symbols[leg.Symbol] {
			c.add(FieldContract, "%s is in the basket already: send these in two baskets", leg.Symbol)
			continue
		}
		symbols[leg.Symbol] = true
		c.order(leg, true)
	}
}

func (c *checks) split(r PlaceSplit) {
	c.order(r.Order, false)
	if len(c.problems) > 0 {
		return
	}
	in := c.desk.Instruments[r.Order.Ref]
	freeze := in.WholeLots(in.FreezeQty)
	_, lots := in.Lots(r.Piece)
	switch {
	case !r.Order.Disclosed.IsZero():
		c.add(FieldDisclosed, "an order in pieces cannot hide a part")
	case !r.Order.Quantity.IsInteger():
		c.add(FieldQuantity, "only whole quantities can be split")
	case !r.Piece.IsPositive():
		c.add(FieldPiece, "enter the size of the pieces")
	case !r.Piece.IsInteger():
		c.add(FieldPiece, "only whole quantities can be split")
	case in.LotSize.IsPositive() && !lots:
		c.add(FieldPiece, "it trades in whole lots of %s", in.LotSize)
	case freeze.IsPositive() && r.Piece.GreaterThan(freeze):
		c.add(FieldPiece, "the exchange takes at most %s in one order", freeze)
	case len(pieces(r)) > trade.MaxPieces:
		count, rest := r.Order.Quantity.QuoRem(r.Piece, 0)
		if rest.IsPositive() {
			count = count.Add(decimal.NewFromInt(1))
		}
		c.add(FieldPiece, "that makes %s pieces, and at most %d can be sent", count, trade.MaxPieces)
	}
}

// pieces returns the orders the server makes of a split: whole pieces, and then the
// rest. It returns nil without a size, and never more than one above the limit.
func pieces(r PlaceSplit) []decimal.Decimal {
	var list []decimal.Decimal
	for rest := r.Order.Quantity; r.Piece.IsPositive() && rest.IsPositive() && len(list) <= trade.MaxPieces; rest = rest.Sub(r.Piece) {
		list = append(list, decimal.Min(r.Piece, rest))
	}
	return list
}

// restingOrder checks an order that is to be changed or cancelled, and returns its
// newest row. known is false when nothing more can be said about it.
func (c *checks) restingOrder(was trade.OrderRow) (now trade.OrderRow, known bool) {
	if was.ID == "" {
		c.add(FieldNone, "the order has no number")
		return was, false
	}
	if !c.readIn(c.desk.Orders.Read, c.desk.Orders.Mode, "the order book") {
		return was, false
	}
	i := slices.IndexFunc(c.desk.Orders.Rows, func(o trade.OrderRow) bool { return o.ID == was.ID })
	if i < 0 {
		c.add(FieldNone, "the order is not in the order book any more")
		return was, false
	}
	if now = c.desk.Orders.Rows[i]; now.Status.Ended() {
		c.add(FieldNone, "the order has ended")
		return was, false
	}
	return now, true
}

func (c *checks) modify(r Modify) {
	now, known := c.restingOrder(r.Was)
	if !known {
		return
	}
	o := r.Order
	switch {
	case o.Ref != now.Ref:
		c.add(FieldContract, "the contract of an order cannot be changed")
	case o.Side != now.Side:
		c.add(FieldSide, "the side of an order cannot be changed")
	case now.Product != "" && o.Product != now.Product:
		c.add(FieldProduct, "the product of an order cannot be changed")
	case !sameOrder(r.Was, now):
		c.changedSince("order", orderAt(r.Was, c.desk), orderAt(now, c.desk))
	case o.PriceType != now.PriceType && c.sandbox():
		// The sandbox answers with a success and keeps the old type.
		c.add(FieldPriceType, "the price type cannot be changed in sandbox mode: cancel the order and place another")
	case !o.Quantity.Equal(now.Quantity) && !now.Filled.Valid:
		c.add(FieldQuantity, "the broker does not say whether part of the order is filled, so its quantity cannot be changed")
	case !o.Quantity.Equal(now.Quantity) && !now.Filled.Decimal.IsZero():
		c.add(FieldQuantity, "part of the order is filled, so its quantity cannot be changed: cancel it and place another")
	case o.PriceType == now.PriceType && o.Quantity.Equal(now.Quantity) && o.Price.Equal(now.Price) && o.Trigger.Equal(now.Trigger) && o.Disclosed.IsZero():
		c.add(FieldNone, "nothing is changed")
	default:
		c.order(o, true)
	}
}

// sameOrder reports whether an order still has the type, the quantity and the prices that
// the trader saw. A price that the type has no use for does not count, since brokers put
// different things there.
func sameOrder(was, now trade.OrderRow) bool {
	limit := now.PriceType == trade.PriceLimit || now.PriceType == trade.PriceStopLimit
	stop := now.PriceType == trade.PriceStopLimit || now.PriceType == trade.PriceStopMarket
	return was.PriceType == now.PriceType && was.Quantity.Equal(now.Quantity) &&
		(!limit || shows(was.Price, now.Price)) && (!stop || shows(was.Trigger, now.Trigger))
}

// changedSince refuses a change of something that another program has changed since the
// trader opened it. A change sends every value again, so it would undo the other one.
func (c *checks) changedSince(what, was, now string) {
	text := "the " + what + " has changed since you opened it"
	const again = ". Go back and open it again"
	c.problems = append(c.problems, Problem{Leg: c.leg, Text: text + ": it was " + was + " and is " + now + " now" + again, Private: true, Hidden: text + again})
}

// closing checks a full close. It never waits for the details of the contract:
// getting out must not depend on them.
func (c *checks) closing(p trade.Position) {
	s := c.desk
	if !c.readIn(s.Positions.Read, s.Positions.Mode, "the position book") {
		return
	}
	now, there := position(s, market.NewKey(p.Ref, p.Product))
	in := s.Instruments[p.Ref]
	switch {
	case !there:
		c.add(FieldNone, "the position is not in the position book")
	case !now.Quantity.Valid:
		c.add(FieldNone, "OpenAlgo sent no usable quantity for this position: close it at your broker")
	case now.Quantity.Decimal.IsZero():
		c.add(FieldNone, "the position is closed already")
	case in.FreezeQty.IsPositive() && now.Quantity.Decimal.Abs().GreaterThan(in.FreezeQty):
		c.add(FieldQuantity, "the position is larger than one order may be: close it in pieces")
	}
}

// position returns the row of a position. An open one wins over a flat one.
func position(s *desk.Snapshot, key market.Key) (row trade.Position, there bool) {
	for _, p := range s.Positions.Rows {
		if market.NewKey(p.Ref, p.Product) == key && (!there || !p.Quantity.Decimal.IsZero()) {
			row, there = p.Position, true
		}
	}
	return row, there
}

// ClosePieces returns the request that closes a position too large for a full close,
// in orders of the size the exchange takes. ok is false when a Close can do it. What
// is less than a lot stays. Its review has a warning that must be accepted, since
// these are plain orders.
func ClosePieces(p trade.Position, in market.Instrument) (split PlaceSplit, ok bool) {
	held := p.Quantity.Decimal
	piece := in.WholeLots(in.FreezeQty)
	if !piece.IsPositive() || !held.Abs().GreaterThan(in.FreezeQty) {
		return PlaceSplit{}, false
	}
	return PlaceSplit{Piece: piece, Order: trade.NewOrder{
		Ref: p.Ref, Product: p.Product, Side: trade.ClosingSide(held), PriceType: trade.PriceMarket, Quantity: in.WholeLots(held.Abs()),
	}}, true
}

const standingOrders = "the standing orders"

func (c *checks) standingBook() bool {
	if c.desk.GTTs.Unsupported {
		c.add(FieldNone, "this broker has no standing orders through OpenAlgo")
		return false
	}
	return c.readIn(c.desk.GTTs.Read, c.desk.GTTs.Mode, standingOrders)
}

// activeStanding is like restingOrder.
func (c *checks) activeStanding(was trade.GTT) (now trade.GTT, known bool) {
	if was.ID == "" {
		c.add(FieldNone, "the standing order has no number")
		return was, false
	}
	if !c.standingBook() {
		return was, false
	}
	i := slices.IndexFunc(c.desk.GTTs.Rows, func(g trade.GTT) bool { return g.ID == was.ID })
	if i < 0 {
		c.add(FieldNone, "the standing order is not in the list any more")
		return was, false
	}
	if now = c.desk.GTTs.Rows[i]; !now.Active {
		c.add(FieldNone, "the standing order has ended")
		return was, false
	}
	return now, true
}

func (c *checks) modifyStanding(r ModifyGTT) {
	now, known := c.activeStanding(r.Was)
	if !known {
		return
	}
	o := r.Order
	if o.Ref != now.Ref {
		c.add(FieldContract, "the contract of a standing order cannot be changed")
		return
	}
	if Uneven(now) {
		c.add(FieldNone, "%s", ErrUneven)
		return
	}
	if len(now.Legs) > 0 {
		switch leg := now.Legs[0]; {
		case o.Side != leg.Side:
			c.add(FieldSide, "the side of a standing order cannot be changed")
			return
		case leg.Product != "" && o.Product != leg.Product:
			c.add(FieldProduct, "the product of a standing order cannot be changed")
			return
		}
	}
	switch {
	case !unchangedStanding(r.Was, now):
		c.changedSince("standing order", standingAt(r.Was, c.desk), standingAt(now, c.desk))
	case o.Kind != now.Kind && now.Kind == trade.GTTSingle:
		c.add(FieldNone, "a standing order with one trigger cannot get a second: cancel it and place another")
	case o.Kind != now.Kind:
		c.add(FieldNone, "a standing order with two triggers keeps both: cancel it and place another")
	case sameStanding(o, now):
		c.add(FieldNone, "nothing is changed")
	default:
		c.standing(o)
	}
}

// ErrUneven is why a standing order whose sides differ is not changed. Its text is for the
// trader.
var ErrUneven = errors.New("the two sides of this standing order differ, and a change from here would make them alike: change it where it was made, or cancel it and leave a new one")

// Uneven reports whether the sides of a standing order differ in more than their prices.
// A change has one side, quantity, product and price type for all of them.
func Uneven(g trade.GTT) bool {
	return slices.ContainsFunc(g.Legs, func(leg trade.GTTLeg) bool {
		first := g.Legs[0]
		return leg.Side != first.Side || !leg.Quantity.Equal(first.Quantity) || leg.Product != first.Product || leg.PriceType != first.PriceType
	})
}

// unchangedStanding is like sameOrder.
func unchangedStanding(was, now trade.GTT) bool {
	return slices.EqualFunc(was.Triggers, now.Triggers, decimal.Decimal.Equal) && slices.EqualFunc(was.Legs, now.Legs, func(was, now trade.GTTLeg) bool {
		return was.PriceType == now.PriceType && was.Quantity.Equal(now.Quantity) && was.Price.Equal(now.Price)
	})
}

// triggers lists the triggers that are set, the lower one first.
func triggers(o trade.NewGTT) []trade.GTTTrigger {
	return slices.DeleteFunc([]trade.GTTTrigger{o.Below, o.Above}, func(t trade.GTTTrigger) bool { return !t.IsSet() })
}

// sameStanding reports whether a row of the book is this standing order.
func sameStanding(o trade.NewGTT, row trade.GTT) bool {
	set := triggers(o)
	if row.Ref != o.Ref || len(row.Triggers) != len(set) || len(row.Legs) != len(set) {
		return false
	}
	for i, t := range set {
		leg := row.Legs[i]
		if !row.Triggers[i].Equal(t.Trigger) || leg.Side != o.Side || !leg.Quantity.Equal(o.Quantity) || !leg.Price.Equal(t.Limit) {
			return false
		}
	}
	return true
}

// shows reports whether a price in a book of the server can be this one. The server
// rounds the prices of its books to two decimal places, however fine the steps of the
// contract are.
func shows(listed, asked decimal.Decimal) bool {
	return listed.Sub(asked).Abs().LessThanOrEqual(roundedAway)
}

var roundedAway = decimal.New(5, -3)

// listsStanding reports whether a row of the list shows these triggers, this side and
// this quantity, and with limits also these limits.
func listsStanding(o trade.NewGTT, row trade.GTT, limits bool) bool {
	set := triggers(o)
	if row.Ref != o.Ref || len(row.Triggers) != len(set) || limits && len(row.Legs) != len(set) {
		return false
	}
	for i, t := range set {
		if !shows(row.Triggers[i], t.Trigger) || limits && !shows(row.Legs[i].Price, t.Limit) {
			return false
		}
	}
	return !slices.ContainsFunc(row.Legs, func(leg trade.GTTLeg) bool { return leg.Side != o.Side || !leg.Quantity.Equal(o.Quantity) })
}

// canBeStanding reports whether a row of the list can be a new standing order. Brokers
// list the same one in different ways: without its limit, with the trigger or a
// protected price in its place, or as two rows with one trigger each. So what counts is
// the contract, the side, the quantity and one trigger.
func canBeStanding(o trade.NewGTT, row trade.GTT) bool {
	return row.Ref == o.Ref &&
		!slices.ContainsFunc(row.Legs, func(leg trade.GTTLeg) bool { return leg.Side != o.Side || !leg.Quantity.Equal(o.Quantity) }) &&
		slices.ContainsFunc(triggers(o), func(t trade.GTTTrigger) bool {
			return slices.ContainsFunc(row.Triggers, func(listed decimal.Decimal) bool { return shows(listed, t.Trigger) })
		})
}

// besideStanding reports whether a row is for the same contract and side.
func besideStanding(o trade.NewGTT, row trade.GTT) bool {
	return row.Ref == o.Ref && (len(row.Legs) == 0 || slices.ContainsFunc(row.Legs, func(leg trade.GTTLeg) bool { return leg.Side == o.Side }))
}

func (c *checks) standing(o trade.NewGTT) {
	in, ok := c.contract(o.Ref)
	if !ok {
		return
	}
	c.side(o.Side)
	if o.Product == market.ProductMIS {
		c.add(FieldProduct, "a standing order cannot be MIS, which ends with the day")
	} else {
		c.product(o.Ref, o.Product)
	}
	c.quantity(in, o.Quantity, true)
	switch {
	case o.PriceType != trade.PriceLimit && o.PriceType != trade.PriceMarket:
		c.add(FieldPriceType, "a standing order is LIMIT or MARKET")
		return
	case o.Kind == trade.GTTPair && o.PriceType == trade.PriceMarket:
		c.add(FieldPriceType, "a standing order with two triggers is always LIMIT")
		return
	}
	switch {
	case o.Kind != trade.GTTSingle && o.Kind != trade.GTTPair:
		c.add(FieldNone, "choose one trigger or two")
		return
	case o.Kind == trade.GTTSingle && o.Below.IsSet() && o.Above.IsSet():
		c.add(FieldAbove, "this standing order has only one trigger")
		return
	case !o.Below.IsSet() && (o.Kind == trade.GTTPair || !o.Above.IsSet()):
		c.add(FieldBelow, "enter %s", aTrigger)
		return
	case o.Kind == trade.GTTPair && !o.Above.IsSet():
		c.add(FieldAbove, "enter %s", aTrigger)
		return
	}
	c.trigger(FieldBelow, in, o.Below, o.PriceType)
	c.trigger(FieldAbove, in, o.Above, o.PriceType)
	switch last := c.desk.Prices[o.Ref].Last; {
	case o.Kind == trade.GTTPair && !o.Below.Trigger.LessThan(o.Above.Trigger):
		c.add(FieldBelow, "one trigger has to be below the other")
	case !last.IsPositive():
	case o.Below.IsSet() && !o.Below.Trigger.LessThan(last):
		c.add(FieldBelow, "it has to be below the last price")
	case o.Above.IsSet() && !o.Above.Trigger.GreaterThan(last):
		c.add(FieldAbove, "it has to be above the last price")
	}
}

func (c *checks) trigger(field Field, in market.Instrument, t trade.GTTTrigger, kind trade.PriceType) {
	switch {
	case !t.IsSet():
		if !t.Limit.IsZero() {
			c.add(field, "a price without a trigger does nothing")
		}
		return
	case kind == trade.PriceLimit:
		c.price(field, in, t.Limit, aPrice)
	case !t.Limit.IsZero():
		c.add(field, "a MARKET order has no price")
	}
	c.price(field, in, t.Trigger, aTrigger)
}

const strategyList = "the list of strategies"

// strategy returns the newest row of a strategy.
func (c *checks) strategy(id int64) (now trade.Strategy, known bool) {
	switch {
	case id == 0:
		c.add(FieldNone, "choose a strategy")
		return now, false
	case c.desk.Strategies.At.IsZero():
		c.missing = append(c.missing, strategyList)
		return now, false
	}
	i := slices.IndexFunc(c.desk.Strategies.Rows, func(s trade.Strategy) bool { return s.ID == id })
	if i < 0 {
		c.add(FieldNone, "the strategy is not in the list any more")
		return now, false
	}
	return c.desk.Strategies.Rows[i], true
}

func (c *checks) start(r StartStrategy) {
	now, known := c.strategy(r.Strategy.ID)
	switch {
	case !known:
	case now.Signal:
		c.add(FieldNone, "this strategy starts by itself on its first signal")
	case now.RunID != 0 || now.Status == trade.StrategyRunning:
		c.add(FieldNone, "this strategy runs already")
	case r.Mode != trade.RunLive && r.Mode != trade.RunSandbox:
		c.add(FieldRunMode, "choose whether it runs live or in sandbox mode")
	case r.Mode == trade.RunLive && !now.LiveAllowed:
		c.add(FieldRunMode, "this strategy is not allowed to trade live: allow it on its page in OpenAlgo")
	}
}

func (c *checks) stop(r StopStrategy) {
	now, known := c.strategy(r.Strategy.ID)
	switch {
	case !known:
	case r.Run.ID == 0:
		c.add(FieldNone, "choose a run")
	case now.RunID == 0:
		c.add(FieldNone, "the run has ended")
	case now.RunID != r.Run.ID:
		c.add(FieldNone, "another run is on its way now, so look at it first")
	}
}
