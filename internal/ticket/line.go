package ticket

import (
	"fmt"
	"strings"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// line writes a request in one line of words, for the reports and the journal. It names
// the exchange too: another one can list a contract with the same symbol.
func line(request Request, s *desk.Snapshot) string {
	switch r := request.(type) {
	case Place:
		return orderLine(r.Order, s)
	case Modify:
		return fmt.Sprintf("change order %s to %s", r.Was.ID, orderLine(r.Order, s))
	case Cancel:
		return fmt.Sprintf("cancel order %s, %s %s %s", r.Order.ID, r.Order.Side, r.Order.Quantity, r.Order.Name())
	case CancelAll:
		return cancelAllLine(r)
	case CloseAll:
		return closeAllLine(r)
	case Close:
		return strings.TrimSpace(fmt.Sprintf("close %s %s", r.Position.Name(), r.Position.Product))
	case PlaceBasket:
		legs := make([]string, len(r.Legs))
		for i, leg := range r.Legs {
			legs[i] = orderLine(leg, s)
		}
		return fmt.Sprintf("basket of %d: %s", len(legs), strings.Join(legs, ", "))
	case PlaceSplit:
		return fmt.Sprintf("%s, in %d pieces of up to %s", orderLine(r.Order, s), len(pieces(r)), r.Piece)
	case PlaceGTT:
		return "standing order: " + standingLine(r.Order, s)
	case ModifyGTT:
		return fmt.Sprintf("change standing order %s to %s", r.Was.ID, standingLine(r.Order, s))
	case CancelGTT:
		return fmt.Sprintf("cancel standing order %s on %s", r.Was.ID, r.Was.Name())
	case StartStrategy:
		return fmt.Sprintf("start strategy %s, a %s run", r.Strategy.Name, r.Mode)
	case StopStrategy:
		return fmt.Sprintf("stop strategy %s, run %d", r.Strategy.Name, r.Run.ID)
	}
	return ""
}

func cancelAllLine(r CancelAll) string {
	if len(r.Orders) == 1 {
		return "cancel the one open order"
	}
	return fmt.Sprintf("cancel all %d open orders", len(r.Orders))
}

// inWords formats a price of one contract, also before its details are known.
func inWords(s *desk.Snapshot, ref market.Ref, price decimal.Decimal) string {
	in := s.Instruments[ref]
	in.Ref = ref
	return in.FormatPrice(price)
}

func orderLine(o trade.NewOrder, s *desk.Snapshot) string {
	return fmt.Sprintf("%s %s %s at %s", o.Side, o.Quantity, o.Name(), pricedAt(s, o.Ref, o.PriceType, o.Price, o.Trigger))
}

// pricedAt says at what price an order trades.
func pricedAt(s *desk.Snapshot, ref market.Ref, kind trade.PriceType, price, trigger decimal.Decimal) string {
	switch kind {
	case trade.PriceLimit:
		return inWords(s, ref, price)
	case trade.PriceStopLimit:
		return "trigger " + inWords(s, ref, trigger) + ", limit " + inWords(s, ref, price)
	case trade.PriceStopMarket:
		return "trigger " + inWords(s, ref, trigger) + ", then market"
	}
	return "market"
}

// orderAt writes the quantity and the price of an order in the order book.
func orderAt(o trade.OrderRow, s *desk.Snapshot) string {
	return fmt.Sprintf("%s at %s", o.Quantity, pricedAt(s, o.Ref, o.PriceType, o.Price, o.Trigger))
}

// standingAt is like orderAt, for each side of a standing order.
func standingAt(g trade.GTT, s *desk.Snapshot) string {
	sides := make([]string, len(g.Triggers))
	for i, trigger := range g.Triggers {
		sides[i] = fmt.Sprintf("trigger %s", inWords(s, g.Ref, trigger))
		if i < len(g.Legs) {
			leg := g.Legs[i]
			sides[i] = fmt.Sprintf("%s at %s with %s", leg.Quantity, pricedAt(s, g.Ref, leg.PriceType, leg.Price, decimal.Zero), sides[i])
		}
	}
	return strings.Join(sides, ", ")
}

func standingLine(o trade.NewGTT, s *desk.Snapshot) string {
	var when []string
	for _, side := range []struct {
		word    string
		trigger trade.GTTTrigger
	}{{"falls", o.Below}, {"rises", o.Above}} {
		if side.trigger.IsSet() {
			at := "market"
			if side.trigger.Limit.IsPositive() {
				at = inWords(s, o.Ref, side.trigger.Limit)
			}
			when = append(when, fmt.Sprintf("%s to %s at %s", side.word, inWords(s, o.Ref, side.trigger.Trigger), at))
		}
	}
	return fmt.Sprintf("%s %s %s when it %s", o.Side, o.Quantity, o.Name(), strings.Join(when, " or "))
}
