package ticket

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

const (
	// farPrice is how much worse than the market a limit may be, in percent.
	farPrice = 5
	// similarTime is how long the same order again looks like a mistake.
	similarTime = 10 * time.Second
)

// textQueued is about a request that waits for approval. The server decides about
// the approval before it looks at its mode.
const textQueued = "It waits for approval in OpenAlgo and will run in the mode OpenAlgo is in when it is approved, LIVE included."

// situation is all that the warnings of a review depend on.
type situation struct {
	desk *desk.Snapshot
	now  time.Time
	cost Cost
	// waiting is true while the cost may still arrive in time.
	waiting bool
	// earlier has the orders from here that were sent before.
	earlier []*sentOrder
	// unsureRun is the last request about the same strategy without a certain
	// outcome, or "".
	unsureRun string
	// approval is true when the server kept the last request for approval.
	approval bool
	// oldBook is true when the order book could not be read since the review began.
	oldBook bool
	// lagging names an order that has ended although the position book does not show
	// it, even after a long time.
	lagging string
	// sweep and unread are for a CancelAll: what is known about its list, and the books
	// that did not come in time.
	sweep  sweepList
	unread []bookName
}

// warner collects the warnings of one review.
type warner struct {
	situation
	list []Warning
}

// warn adds a warning. There is one of each kind, which names every leg that it is
// about.
func (w *warner) warn(kind WarningKind, level Level, format string, args ...any) {
	w.add(Warning{Kind: kind, Level: level, Text: fmt.Sprintf(format, args...)})
}

// private is like warn, for a text with a figure of the account. hidden says the
// same without one.
func (w *warner) private(kind WarningKind, level Level, hidden, format string, args ...any) {
	w.add(Warning{Kind: kind, Level: level, Text: fmt.Sprintf(format, args...), Private: true, Hidden: hidden})
}

func (w *warner) add(more Warning) {
	i := slices.IndexFunc(w.list, func(other Warning) bool { return other.Kind == more.Kind })
	if i < 0 {
		w.list = append(w.list, more)
		return
	}
	if there := &w.list[i]; !strings.Contains(there.Text, more.Text) {
		there.Text += " " + more.Text
		if !strings.Contains(there.Hidden, more.Hidden) {
			there.Hidden += " " + more.Hidden
		}
	}
}

// warnings returns what the trader should know before sending, the gravest first.
func warnings(request Request, s situation) []Warning {
	w := &warner{situation: s}
	switch r := request.(type) {
	case Place:
		w.newOrder(r.Order)
	case Modify:
		w.order(r.Order, r.Was.ID)
		w.changing(r)
		w.warn(WarnDisclosed, LevelNote, "The order book does not say whether a part of the order was hidden. After the change all of it is shown to the market.")
	case CancelAll:
		w.cancellingAll(r)
	case Close:
		w.closing(r)
	case PlaceBasket:
		for _, leg := range r.Legs {
			w.newOrder(leg)
		}
		if len(r.Legs) > 1 {
			w.warn(WarnNotTogether, LevelNote, "These are separate orders. OpenAlgo sends the buys first, but up to ten at the same time, and one can fail while the others are placed.")
		}
	case PlaceSplit:
		w.newOrder(r.Order)
		w.pieces(r)
	case PlaceGTT:
		w.standing(r.Order)
		w.again(Sought{Ref: r.Order.Ref, Side: r.Order.Side, Product: r.Order.Product, Quantity: r.Order.Quantity}, true)
	case ModifyGTT:
		w.standing(r.Order)
	case StartStrategy:
		w.start(r)
	case StopStrategy:
		w.warn(WarnStopMarket, LevelNote, "Every open leg of the run is closed at the market.")
	}
	w.costs(request)
	switch request.(type) {
	case Place, Close, PlaceBasket, PlaceSplit, PlaceGTT:
		if s.approval {
			w.warn(WarnApproval, LevelMustAccept, "An earlier request from here was not placed at once, so expect the same for this one. %s", textQueued)
		}
	}
	slices.SortStableFunc(w.list, func(a, b Warning) int { return cmp.Compare(b.Level, a.Level) })
	return w.list
}

func (w *warner) newOrder(o trade.NewOrder) {
	w.again(Sought{Ref: o.Ref, Side: o.Side, Product: o.Product, Quantity: o.Quantity}, false)
	w.order(o, "")
}

// order warns about a new order, or a changed one with the number id.
func (w *warner) order(o trade.NewOrder, id string) {
	w.market(o.Ref)
	last := w.desk.Prices[o.Ref].Last
	switch o.PriceType {
	case trade.PriceLimit:
		w.far(o.Ref, o.Side, o.Price, last, "the last price")
	case trade.PriceStopLimit:
		w.far(o.Ref, o.Side, o.Price, o.Trigger, "its trigger")
		if o.Side == trade.Buy && o.Price.LessThan(o.Trigger) || o.Side == trade.Sell && o.Price.GreaterThan(o.Trigger) {
			w.warn(WarnLimitSide, LevelMustAccept, "When the price of %s reaches the trigger of %s, a %s limit of %s does not trade at once: the order waits, and a stop would not protect you. For a stop choose a limit at the trigger or %s it.",
				o.Symbol, inWords(w.desk, o.Ref, o.Trigger), o.Side, inWords(w.desk, o.Ref, o.Price), beyond(o.Side))
		}
	}
	passed := o.Side == trade.Buy && last.GreaterThanOrEqual(o.Trigger) || o.Side == trade.Sell && last.LessThanOrEqual(o.Trigger)
	if o.Trigger.IsPositive() && last.IsPositive() && passed {
		w.warn(WarnTriggerPassed, LevelWarning, "The last price of %s is %s, so the trigger is already reached.", o.Symbol, inWords(w.desk, o.Ref, last))
	}
	w.held(Sought{Ref: o.Ref, Side: o.Side, Product: o.Product, Quantity: o.Quantity}, id)
}

// changing says what the order to change has already done.
func (w *warner) changing(r Modify) {
	if w.oldBook {
		w.warn(WarnOldBook, LevelWarning, "The order book could not be read again. This is the order as it was at %s: it may have been filled or changed since.", timeOfDay(w.desk.Orders.At))
	}
	now, there := orderNow(w.desk, r.Was.ID)
	filled, all := now.Filled, r.Order.Quantity
	switch {
	case !there:
	case !filled.Valid:
		w.warn(WarnPartFilled, LevelNote, "The broker does not say how much of the order is filled already. The cost shown is that of all %s.", all)
	case filled.Decimal.IsPositive():
		w.private(WarnPartFilled, LevelNote, "A part of the order is filled already. This changes the rest, and the cost shown is that of the whole order.",
			"%s of %s are filled already. This changes the other %s, and the cost shown is that of all %s.", filled.Decimal, now.Quantity, all.Sub(filled.Decimal), all)
	}
}

func (w *warner) market(ref market.Ref) {
	if w.desk.Markets[ref.Exchange] == market.MarketClosed {
		w.warn(WarnClosed, LevelWarning, "%s is closed now. The order may be refused, or wait until it opens.", ref.Exchange)
	}
	w.price(ref)
}

func (w *warner) price(ref market.Ref) {
	if now := w.desk.Prices[ref]; !now.Last.IsPositive() || now.Stale {
		w.warn(WarnNoPrice, LevelWarning, "There is no live price of %s to compare with.", ref.Symbol)
	}
}

// far warns about a limit that is much worse than what it is compared with.
func (w *warner) far(ref market.Ref, side trade.Side, limit, than decimal.Decimal, what string) {
	if !than.IsPositive() {
		return
	}
	worse, word := limit.Sub(than), "above"
	if side == trade.Sell {
		worse, word = worse.Neg(), "below"
	}
	if worse.Mul(decimal.NewFromInt(100)).GreaterThan(than.Mul(decimal.NewFromInt(farPrice))) {
		w.warn(WarnFarPrice, LevelWarning, "The limit of %s for %s is more than %d%% %s %s of %s. It can trade at once at a bad price.",
			inWords(w.desk, ref, limit), ref.Symbol, farPrice, word, what, inWords(w.desk, ref, than))
	}
}

// held warns about an order that is larger than the position it reduces.
func (w *warner) held(o Sought, id string) {
	key := market.NewKey(o.Ref, o.Product)
	row, there := position(w.desk, key)
	size := row.Quantity.Decimal
	if !there || size.IsZero() || o.Side != trade.ClosingSide(size) {
		w.otherProduct(o, key)
		return
	}
	taken := decimal.Zero
	for _, other := range w.earlier {
		if other.reduces(w.desk.Server.Mode, key, o.Side) && other.state != Queued && (id == "" || other.id != id) {
			if other.full {
				taken = size.Abs()
				break
			}
			taken = taken.Add(other.Quantity)
		}
	}
	if !o.Quantity.Add(taken).GreaterThan(size.Abs()) {
		return
	}
	have, does, instead := "You hold", "sells", "sell"
	if size.IsNegative() {
		have, does, instead = "You are short", "buys", "buy back"
	}
	middle := ""
	if taken.IsPositive() {
		middle = fmt.Sprintf(", orders from here may still take %s of it", taken)
	}
	w.private(WarnMoreThanHeld, LevelWarning, "This can "+instead+" more than there is and opens a position the other way.",
		"%s %s %s%s, and this %s %s: it opens a position the other way.", have, size.Abs(), o.Symbol, middle, does, o.Quantity)
}

// otherProduct warns about an order that looks like the close of something that is
// held in another product.
func (w *warner) otherProduct(o Sought, key market.Key) {
	warn := func(ref market.Ref, product market.Product, size decimal.Decimal) {
		if ref != o.Ref || market.NewKey(ref, product) == key || size.IsZero() || o.Side != trade.ClosingSide(size) {
			return
		}
		have := "You hold"
		if size.IsNegative() {
			have = "You are short"
		}
		in := cmp.Or(string(product), "a product that is not known")
		w.private(WarnOtherProduct, LevelWarning, "What there is of this contract is in another product. This leaves that as it is and opens a second position.",
			"%s %s %s in %s. This order is in %s, so it leaves that as it is and opens a second position.", have, size.Abs(), o.Symbol, in, o.Product)
	}
	for _, row := range w.desk.Positions.Rows {
		warn(row.Ref, row.Product, row.Quantity.Decimal)
	}
	for _, row := range w.desk.Holdings.Book.Rows {
		warn(row.Ref, row.Product, row.Quantity.Decimal)
	}
}

// again warns when the same was sent before and may still happen.
func (w *warner) again(o Sought, standing bool) {
	key := market.NewKey(o.Ref, o.Product)
	for _, other := range w.earlier {
		if other.mode != w.desk.Server.Mode || other.standing != standing || other.Ref != o.Ref || other.Side != o.Side {
			continue
		}
		at := timeOfDay(other.sentAt)
		switch other.state {
		case Sending, Looking, Found, Unknown:
			// A broker may report another product than the one that was sent.
			w.unsure("It is not known what became of an earlier order: %s, sent at %s. Sending again can double it.", other.line, at)
		case Queued:
			w.unsure("An earlier order still waits for approval in OpenAlgo: %s, sent at %s. When it is approved, both are placed.", other.line, at)
		case Accepted, Refused, WrongMode:
			if w.now.Sub(other.sentAt) <= similarTime && other.key() == key && other.Quantity.Equal(o.Quantity) {
				w.warn(WarnSimilar, LevelWarning, "The same order for %s was sent from here a moment ago.", o.Symbol)
			}
		}
	}
}

func (w *warner) unsure(format string, args ...any) {
	w.private(WarnUnknownBefore, LevelMustAccept, "It is not certain what became of an earlier request for the same. Sending again can double it.", format, args...)
}

func (w *warner) pieces(r PlaceSplit) {
	row, there := position(w.desk, market.NewKey(r.Order.Ref, r.Order.Product))
	size := row.Quantity.Decimal
	all := w.desk.Instruments[r.Order.Ref].WholeLots(size.Abs())
	if there && !size.IsZero() && r.Order.Side == trade.ClosingSide(size) && r.Order.Quantity.GreaterThanOrEqual(all) {
		w.warn(WarnOvershoot, LevelMustAccept, "The pieces are plain orders for a fixed quantity, so this can overshoot if the position changes: it then opens one the other way.")
	}
	w.warn(WarnPieces, LevelNote, "These are %d separate orders, sent one after the other. Some can fail while others are placed.", len(pieces(r)))
}

func (w *warner) standing(o trade.NewGTT) {
	w.price(o.Ref)
	for _, t := range triggers(o) {
		if t.Limit.IsPositive() {
			w.far(o.Ref, o.Side, t.Limit, t.Trigger, "its trigger")
		}
	}
	w.held(Sought{Ref: o.Ref, Side: o.Side, Product: o.Product, Quantity: o.Quantity}, "")
	if o.Kind == trade.GTTPair {
		level := LevelNote
		if w.desk.Server.Mode == trade.ModeLive {
			level = LevelMustAccept
		}
		w.warn(WarnPair, level, "Depending on the broker, this may first open the position at the market, and one side may stay when the other has traded. OpenAlgo does not say which applies.")
	}
	if o.PriceType == trade.PriceMarket {
		w.warn(WarnStandingMarket, LevelMustAccept, "Some brokers turn a standing MARKET order into a LIMIT order near the price of now, not near the trigger. It may then not trade when the trigger is reached, and a stop would not protect you. To set the limit yourself, choose LIMIT with a price a little %s the trigger.", beyond(o.Side))
	}
}

func (w *warner) start(r StartStrategy) {
	if r.Mode == trade.RunLive {
		w.warn(WarnRunMode, LevelMustAccept, "This run sends real orders, also while OpenAlgo is in sandbox mode. Its orders are sent at once, also when OpenAlgo is set to ask for your approval first.")
	}
	if w.unsureRun != "" {
		w.unsure("It is not known what became of an earlier request: %s. Sending again can start a second run.", w.unsureRun)
	}
}

func (w *warner) closing(r Close) {
	ref, key := r.Position.Ref, market.NewKey(r.Position.Ref, r.Position.Product)
	w.market(ref)
	in, exchange := w.desk.Instruments[ref], market.Lookup(ref.Exchange)
	_, dated := market.ParseContract(ref.Symbol)
	switch {
	case in.Kind == market.KindSpot:
		w.warn(WarnSellAll, LevelMustAccept, "This sells your whole free balance of %s, also what you held before.", cmp.Or(in.Underlying, ref.Symbol))
	case in.Kind == market.KindUnknown && exchange.Kind == market.ExchangeCrypto && !dated:
		w.warn(WarnSellAll, LevelMustAccept, "The details of %s are not known. If it is a coin, this sells your whole free balance of it, also what you held before.", ref.Symbol)
	}
	if w.lagging != "" {
		w.unsure("The position book still does not show what %s did. If it has closed the position, this can open a new one.", w.lagging)
	}
	for _, other := range w.earlier {
		if other.state == Queued && other.reduces(w.desk.Server.Mode, key, trade.ClosingSide(r.Position.Quantity.Decimal)) {
			w.unsure("An earlier order still waits for approval in OpenAlgo: %s, sent at %s. When it is approved after this, it can open a new position.",
				other.line, timeOfDay(other.sentAt))
		}
	}

	var left []string
	orders, waiting := openOn(w.desk, key)
	for _, o := range append(orders, waiting...) {
		left = append(left, o.words)
	}
	switch list := strings.Join(left, ", "); len(left) {
	case 0:
	case 1:
		w.warn(WarnOrdersLeft, LevelWarning, "1 order on this contract stays open and can open a new position: %s.", list)
	default:
		w.warn(WarnOrdersLeft, LevelWarning, "%d orders on this contract stay open and can open a new position: %s.", len(left), list)
	}
}

// openOne is an order that is open, or one leg of a standing one.
type openOne struct{ id, words string }

// openOn lists the orders that are open on one position, and the standing ones.
func openOn(s *desk.Snapshot, key market.Key) (orders, waiting []openOne) {
	if s.Orders.Mode == s.Server.Mode {
		for _, o := range s.Orders.Rows {
			if !o.Status.Ended() && market.NewKey(o.Ref, o.Product) == key {
				orders = append(orders, openOne{o.ID, openOrder(s, o)})
			}
		}
	}
	if s.GTTs.Mode == s.Server.Mode {
		for _, g := range s.GTTs.Rows {
			for i, leg := range g.Legs {
				if g.Active && i < len(g.Triggers) && market.NewKey(g.Ref, leg.Product) == key {
					waiting = append(waiting, openOne{g.ID, fmt.Sprintf("a standing %s with trigger %s", leg.Side, inWords(s, g.Ref, g.Triggers[i]))})
				}
			}
		}
	}
	return orders, waiting
}

func openOrder(s *desk.Snapshot, o trade.OrderRow) string {
	text := fmt.Sprintf("%s %s", o.Side, o.PriceType)
	switch {
	case o.Trigger.IsPositive():
		text += " with trigger " + inWords(s, o.Ref, o.Trigger)
	case o.Price.IsPositive():
		text += " at " + inWords(s, o.Ref, o.Price)
	}
	return text
}

// unworthy names the first contract of which nobody says what a point is worth, or "".
func (w *warner) unworthy(orders []trade.NewOrder) string {
	for _, o := range orders {
		if in, there := w.desk.Instruments[o.Ref]; there && !in.Multiplier.IsPositive() {
			return o.Symbol
		}
	}
	return ""
}

// costs says what is not known about the cost, and whether the money is enough.
func (w *warner) costs(request Request) {
	orders := costed(request, w.desk)
	if len(orders) == 0 || w.waiting {
		return
	}
	var missing []string
	if len(w.cost.Value) == 0 {
		missing = append(missing, "the value")
	}
	if _, closes := request.(Close); !closes && !w.cost.Margin.Required.Valid {
		missing = append(missing, "the margin")
	}
	if !w.cost.Charges.Total.Valid {
		missing = append(missing, "the charges")
	}
	switch last := len(missing) - 1; {
	case last == 0 && missing[0] == "the value" && w.unworthy(orders) != "":
		w.warn(WarnCostUnknown, LevelNote, "The value is not known: OpenAlgo does not say what one point of %s is worth.", w.unworthy(orders))
	case last == 0:
		verb := "is"
		if strings.HasSuffix(missing[0], "s") {
			verb = "are"
		}
		w.warn(WarnCostUnknown, LevelNote, "%s %s not known.", capital(missing[0]), verb)
	case last > 0:
		w.warn(WarnCostUnknown, LevelNote, "%s and %s are not known.", capital(strings.Join(missing[:last], ", ")), missing[last])
	}
	needs, has := w.cost.Margin.Required, w.cost.Available
	if needs.Valid && has.Valid && needs.Decimal.GreaterThan(has.Decimal) {
		exchange := market.Lookup(orders[0].Exchange)
		w.private(WarnFunds, LevelWarning, "This needs more money than is available.",
			"It needs %s, and %s is available.", exchange.FormatNumber(needs.Decimal, 2), exchange.FormatNumber(has.Decimal, 2))
	}
}

func capital(text string) string { return strings.ToUpper(text[:1]) + text[1:] }
