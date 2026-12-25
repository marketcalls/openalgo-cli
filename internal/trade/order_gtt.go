package trade

import (
	"context"
	"errors"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/shopspring/decimal"
)

// PlaceGTT implements Tickets.
func (c *Client) PlaceGTT(ctx context.Context, order NewGTT) SentResult {
	if err := order.check(); err != nil {
		return SentResult{OrderResult: notSent(err)}
	}
	result, _ := c.sendOrder(ctx, "/placegttorder", triggerIDField, order.body(), order.Mode)
	return result
}

// ModifyGTT implements Tickets.
func (c *Client) ModifyGTT(ctx context.Context, id string, order NewGTT) SentResult {
	err := order.check()
	if id == "" {
		err = errors.New("there is no standing order to change")
	}
	if err != nil {
		return SentResult{OrderResult: notSent(err)}
	}
	body := order.body()
	body[triggerIDField] = id
	result, _ := c.sendOrder(ctx, "/modifygttorder", triggerIDField, body, order.Mode)
	return neverQueued(result)
}

// CancelGTT implements Tickets.
func (c *Client) CancelGTT(ctx context.Context, order CancelOrder) SentResult {
	switch {
	case order.OrderID == "":
		return SentResult{OrderResult: notSent(errors.New("there is no standing order to cancel"))}
	case !order.Mode.known():
		return SentResult{OrderResult: notSent(errNoMode)}
	}
	result, _ := c.sendOrder(ctx, "/cancelgttorder", triggerIDField, map[string]any{triggerIDField: order.OrderID}, order.Mode)
	return neverQueued(result)
}

func (o NewGTT) check() error {
	if err := checkContract(o.Ref, o.Product, o.Side, o.Quantity, o.Mode); err != nil {
		return err
	}
	atMarket := o.PriceType == PriceMarket
	switch {
	case o.Product == market.ProductMIS:
		return errors.New("a standing order cannot be MIS, which ends with the day")
	case !atMarket && o.PriceType != PriceLimit:
		return errors.New("a standing order is LIMIT or MARKET")
	case o.Kind == GTTSingle && o.Below.IsSet() == o.Above.IsSet():
		return errors.New("a standing order with one trigger needs exactly one")
	case o.Kind == GTTPair && (!o.Below.IsSet() || !o.Above.Trigger.GreaterThan(o.Below.Trigger)):
		return errors.New("a standing order with two triggers needs one below the other")
	case o.Kind == GTTPair && atMarket:
		return errors.New("a standing order with two triggers needs a limit price for each")
	case o.Kind != GTTSingle && o.Kind != GTTPair:
		return errors.New("the standing order has no kind")
	}
	for _, t := range []GTTTrigger{o.Below, o.Above} {
		if t.IsSet() && t.Limit.IsPositive() == atMarket || t.Limit.IsNegative() || !t.IsSet() && !t.Limit.IsZero() {
			return errors.New("the limit price of a trigger does not fit the price type")
		}
	}
	return nil
}

func (o NewGTT) body() map[string]any {
	body := orderBody(o.Ref, o.Product, o.Side, o.Quantity, o.PriceType)
	body["trigger_type"] = o.Kind
	body["triggerprice_sl"] = number(o.Below.Trigger)
	body["triggerprice_tg"] = number(o.Above.Trigger)
	if o.Kind == GTTPair {
		body["price"] = number(decimal.Zero)
		body["stoploss"] = number(o.Below.Limit)
		body["target"] = number(o.Above.Limit)
	} else {
		body["price"] = number(o.Below.Limit.Add(o.Above.Limit)) // only one of them is there
	}
	return body
}
