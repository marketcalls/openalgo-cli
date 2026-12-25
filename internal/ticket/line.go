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

// inWords formats a price of one contract, also before its details are known.
func inWords(s *desk.Snapshot, ref market.Ref, price decimal.Decimal) string {
	in := s.Instruments[ref]
	in.Ref = ref
	return in.FormatPrice(price)
}

func orderLine(o trade.NewOrder, s *desk.Snapshot) string {
	at := "market"
	switch o.PriceType {
	case trade.PriceLimit:
		at = inWords(s, o.Ref, o.Price)
	case trade.PriceStopLimit:
		at = "trigger " + inWords(s, o.Ref, o.Trigger) + ", limit " + inWords(s, o.Ref, o.Price)
	case trade.PriceStopMarket:
		at = "trigger " + inWords(s, o.Ref, o.Trigger) + ", then market"
	}
	return fmt.Sprintf("%s %s %s at %s", o.Side, o.Quantity, o.Name(), at)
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
