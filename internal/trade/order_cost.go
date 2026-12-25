package trade

import (
	"context"
	"fmt"

	"github.com/marketcalls/openalgo-cli/internal/wire"
	"github.com/shopspring/decimal"
)

// Margin implements Tickets.
func (c *Client) Margin(ctx context.Context, legs []NewOrder) (Margin, error) {
	if len(legs) == 0 || len(legs) > MaxMarginLegs {
		return Margin{}, &ReadError{Message: fmt.Sprintf("the margin can be asked for 1 to %d orders", MaxMarginLegs)}
	}
	positions := make([]map[string]any, len(legs))
	for i, order := range legs {
		if !order.Quantity.IsInteger() {
			return Margin{}, &ReadError{Message: "OpenAlgo works out a margin for whole quantities only"}
		}
		// This path takes the numbers as text.
		positions[i] = map[string]any{
			"symbol": order.Symbol, "exchange": order.Exchange, "action": order.Side, "product": order.Product, "pricetype": order.PriceType,
			"quantity": order.Quantity.String(), "price": order.Price.String(), "trigger_price": order.Trigger.String(),
		}
	}
	var reply struct {
		Data struct {
			Required wire.Number `json:"total_margin_required"`
			Span     wire.Number `json:"span_margin"`
			Exposure wire.Number `json:"exposure_margin"`
		} `json:"data"`
	}
	if _, err := c.read(ctx, quickRead, "/margin", map[string]any{"positions": positions}, &reply); err != nil {
		return Margin{}, err
	}
	if !reply.Data.Required.Valid {
		return Margin{}, errBadReply
	}
	return Margin{reply.Data.Required.NullDecimal, reply.Data.Span.NullDecimal, reply.Data.Exposure.NullDecimal}, nil
}

// Charges implements Tickets.
func (c *Client) Charges(ctx context.Context, order NewOrder, price decimal.Decimal) (Charges, error) {
	if !price.IsPositive() {
		return Charges{}, &ReadError{Message: "charges cannot be worked out without a price"}
	}
	var reply struct {
		Data struct {
			Charges struct {
				Total     wire.Number            `json:"total"`
				Brokerage wire.Number            `json:"brokerage"`
				Taxes     map[string]wire.Number `json:"taxes"`
				Other     map[string]wire.Number `json:"other_charges"`
			} `json:"charges"`
		} `json:"data"`
	}
	body := map[string]any{
		"symbol": order.Symbol, "exchange": order.Exchange, "action": order.Side, "product": order.Product,
		"quantity": number(order.Quantity), "price": number(price),
	}
	if _, err := c.read(ctx, quickRead, "/charges", body, &reply); err != nil {
		return Charges{}, err
	}
	charges := reply.Data.Charges
	if !charges.Total.Valid {
		return Charges{}, errBadReply
	}
	return Charges{charges.Total.NullDecimal, charges.Brokerage.NullDecimal, sum(charges.Taxes), sum(charges.Other)}, nil
}

// sum adds up the parts that were sent. It is not Valid when there is none.
func sum(parts map[string]wire.Number) decimal.NullDecimal {
	var total decimal.NullDecimal
	for _, part := range parts {
		if part.Valid {
			total = decimal.NewNullDecimal(total.Decimal.Add(part.Decimal))
		}
	}
	return total
}
