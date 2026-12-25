package ticket

import (
	"slices"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// MaxCharged is how many orders of a basket the charges are asked for. The server
// takes one at a time and writes a log line for each.
const MaxCharged = 5

// costed lists the orders whose cost is asked for. It is empty for a request that
// costs nothing that could be told before.
//
// A standing order counts as the dearer of the two that it can send.
func costed(request Request, s *desk.Snapshot) []trade.NewOrder {
	switch r := request.(type) {
	case Place:
		return []trade.NewOrder{r.Order}
	case Modify:
		return []trade.NewOrder{r.Order}
	case PlaceBasket:
		return r.Legs
	case PlaceSplit:
		return []trade.NewOrder{r.Order}
	case PlaceGTT:
		return []trade.NewOrder{dearest(r.Order)}
	case ModifyGTT:
		return []trade.NewOrder{dearest(r.Order)}
	case Close:
		if now, there := position(s, market.NewKey(r.Position.Ref, r.Position.Product)); there && now.Quantity.Valid && !now.Quantity.Decimal.IsZero() {
			return []trade.NewOrder{{
				Ref: now.Ref, Product: now.Product, Side: trade.ClosingSide(now.Quantity.Decimal), PriceType: trade.PriceMarket, Quantity: now.Quantity.Decimal.Abs(),
			}}
		}
	}
	return nil
}

func dearest(o trade.NewGTT) trade.NewOrder {
	order := trade.NewOrder{Ref: o.Ref, Product: o.Product, Side: o.Side, PriceType: trade.PriceLimit, Quantity: o.Quantity, Mode: o.Mode}
	for _, t := range triggers(o) {
		price := t.Limit
		if price.IsZero() {
			price = t.Trigger
		}
		order.Price = decimal.Max(order.Price, price)
	}
	return order
}

// expected is the price an order would trade at as far as anyone knows, or zero.
func expected(o trade.NewOrder, now desk.Price) decimal.Decimal {
	best := now.Ask
	if o.Side == trade.Sell {
		best = now.Bid
	}
	switch {
	case o.Price.IsPositive():
		return o.Price
	case o.Trigger.IsPositive():
		return o.Trigger
	case best.IsPositive():
		return best
	}
	return now.Last
}

// value adds up what the orders are worth, for each currency. An unknown one is
// never added to anything. It is empty when anything is not known.
func value(orders []trade.NewOrder, s *desk.Snapshot) []Value {
	var values []Value
	for _, o := range orders {
		in := s.Instruments[o.Ref]
		if held, there := position(s, market.NewKey(o.Ref, o.Product)); there {
			in = in.WithReportedMultiplier(held.Multiplier)
		}
		price := expected(o, s.Prices[o.Ref])
		amount, ok := in.Money(price, o.Quantity)
		if !ok || !price.IsPositive() {
			return nil
		}
		i := slices.IndexFunc(values, func(v Value) bool { return v.Currency != "" && v.Currency == in.Currency })
		if i < 0 {
			i = len(values)
			values = append(values, Value{Currency: in.Currency})
		}
		if o.Side == trade.Sell {
			values[i].Sell = values[i].Sell.Add(amount)
		} else {
			values[i].Buy = values[i].Buy.Add(amount)
		}
	}
	return values
}

// charge is one order whose charges are asked for, and how often it is sent.
type charge struct {
	order trade.NewOrder
	price decimal.Decimal
	times int64
}

// charged lists what to ask the charges for. known is false while a price is
// missing.
func charged(request Request, s *desk.Snapshot) (list []charge, known bool) {
	orders := costed(request, s)
	if split, ok := request.(PlaceSplit); ok {
		orders = nil
		for _, quantity := range pieces(split) {
			piece := split.Order
			piece.Quantity = quantity
			orders = append(orders, piece)
		}
	}
	for _, o := range orders {
		price := expected(o, s.Prices[o.Ref])
		if !price.IsPositive() {
			return nil, false
		}
		if last := len(list) - 1; last >= 0 && list[last].order.Ref == o.Ref && list[last].order.Quantity.Equal(o.Quantity) {
			list[last].times++ // another piece of the same size
			continue
		}
		list = append(list, charge{o, price, 1})
	}
	return list, true
}
