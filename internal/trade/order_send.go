package trade

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/client"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/wire"
	"github.com/shopspring/decimal"
)

var _ Tickets = (*Client)(nil)

// groupTimeout is how long a request may take that makes several orders.
const groupTimeout = 60 * time.Second

// The fields of a reply that hold the number of an order.
const (
	orderIDField   = "orderid"
	triggerIDField = "trigger_id"
)

// Place implements Tickets.
func (c *Client) Place(ctx context.Context, order NewOrder) SentResult {
	if err := order.check(); err != nil {
		return SentResult{OrderResult: notSent(err)}
	}
	result, _ := c.sendOrder(ctx, "/placeorder", orderIDField, order.body(), order.Mode)
	return result
}

// Modify implements Tickets.
func (c *Client) Modify(ctx context.Context, order ModifyOrder) SentResult {
	err := order.check()
	if order.ID == "" {
		err = errors.New("there is no order id to change")
	}
	if err != nil {
		return SentResult{OrderResult: notSent(err)}
	}
	body := orderBody(order.Ref, order.Product, order.Side, order.Quantity, order.PriceType)
	body["orderid"] = order.ID
	body["price"] = number(order.Price)
	body["trigger_price"] = number(order.Trigger)
	body["disclosed_quantity"] = number(order.Disclosed)
	result, _ := c.sendOrder(ctx, "/modifyorder", orderIDField, body, order.Mode)
	return neverQueued(result)
}

// ClosePosition implements Tickets.
func (c *Client) ClosePosition(ctx context.Context, order FullClose) SentResult {
	if err := checkOrder(order.Ref, order.Product, order.Side, order.Mode); err != nil {
		return SentResult{OrderResult: notSent(err)}
	}
	// With any other target or quantity this call can open a position.
	body := orderBody(order.Ref, order.Product, order.Side, decimal.Zero, PriceMarket)
	body["position_size"] = 0
	result, reply := c.sendOrder(ctx, "/placesmartorder", orderIDField, body, order.Mode)
	if result.Outcome != OutcomeUnknown || reply == nil {
		return result
	}
	switch {
	case reply.placedNothing() && result.Mode == order.Mode:
		result.Outcome = OutcomeNothingToClose
	case reply.placedNothing() && result.Mode != ModeUnknown:
		// The other mode has no such position. That says nothing about this one.
		result.Outcome = OutcomeNotSent
	case reply.isFinalError():
		// Many brokers behind the server report "already flat" as an error.
		readCtx, cancel := context.WithTimeout(ctx, closeReadTimeout)
		defer cancel()
		if c.Positions(readCtx).Find(order.Mode, order.Ref, order.Product).Flat() {
			result.Outcome, result.Refused = OutcomeNothingToClose, false
		}
	}
	return result
}

// check refuses an order that the server would complete with its own defaults, or
// whose fields say two things.
func (o NewOrder) check() error {
	if err := checkOrder(o.Ref, o.Product, o.Side, o.Mode); err != nil {
		return err
	}
	wantsPrice, wantsTrigger := false, false
	switch o.PriceType {
	case PriceMarket:
	case PriceLimit:
		wantsPrice = true
	case PriceStopLimit:
		wantsPrice, wantsTrigger = true, true
	case PriceStopMarket:
		wantsTrigger = true
	default:
		return errors.New("the order has no price type")
	}
	switch {
	case !o.Quantity.IsPositive():
		return errNoQuantity
	case o.Price.IsPositive() != wantsPrice || !wantsPrice && !o.Price.IsZero():
		return errors.New("the limit price does not fit the price type")
	case o.Trigger.IsPositive() != wantsTrigger || !wantsTrigger && !o.Trigger.IsZero():
		return errors.New("the trigger price does not fit the price type")
	case o.Disclosed.IsNegative() || !o.Disclosed.IsInteger() || o.Disclosed.GreaterThan(o.Quantity):
		return errors.New("the disclosed quantity must be a whole number up to the quantity")
	}
	return nil
}

func (o NewOrder) body() map[string]any {
	body := orderBody(o.Ref, o.Product, o.Side, o.Quantity, o.PriceType)
	if o.Price.IsPositive() {
		body["price"] = number(o.Price)
	}
	if o.Trigger.IsPositive() {
		body["trigger_price"] = number(o.Trigger)
	}
	if o.Disclosed.IsPositive() {
		body["disclosed_quantity"] = number(o.Disclosed)
	}
	return body
}

// neverQueued is for a request that the server never keeps for approval. When a
// reply says so all the same, there is no telling what it means.
func neverQueued(result SentResult) SentResult {
	if result.Outcome == OutcomeQueued {
		result.Outcome, result.PendingID = OutcomeUnknown, ""
	}
	return result
}

// ticketReply is a reply to a ticket: what every reply to an order says, and all of
// its fields.
type ticketReply struct {
	*orderReply
	fields map[string]json.RawMessage
}

// post sends one request, once. The reply is nil when there was none; the result
// then already says whether the request may have arrived.
func (c *Client) post(ctx context.Context, limit time.Duration, path string, body map[string]any) (OrderResult, *ticketReply) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	result := OrderResult{SentAt: time.Now()}
	raw, err := c.orders.Once(ctx, http.MethodPost, path, nil, body)
	result.EndedAt = time.Now()
	if err != nil {
		result.Message = wire.Line(err.Error())
		var noReply *client.NoReplyError
		if errors.As(err, &noReply) && !noReply.Sent {
			result.Outcome = OutcomeNotSent
		}
		return result, nil
	}
	reply := &ticketReply{orderReply: readOrderReply(raw)}
	if wire.Decode(raw.Body, &reply.fields) != nil {
		reply.fields = nil
	}
	result.Mode, result.Message = reply.mode, c.clean(reply.message)
	return result, reply
}

// sendOrder sends a request about one order and works out what became of it from
// the reply alone. idField is the field of the reply with the order's number.
func (c *Client) sendOrder(ctx context.Context, path, idField string, body map[string]any, asked Mode) (SentResult, *ticketReply) {
	body["strategy"] = c.strategy
	result, reply := c.post(ctx, orderTimeout, path, body)
	if reply == nil {
		return SentResult{OrderResult: result, Unreached: result.Outcome == OutcomeNotSent}, nil
	}
	reply.orderID, reply.namesOrder = field(reply.fields, idField)
	result.Outcome = reply.outcomeOfTicket(asked)
	switch result.Outcome {
	case OutcomeAccepted, OutcomeWrongMode:
		result.OrderID = reply.orderID
	case OutcomeQueued:
		result.PendingID = reply.pendingID
	}
	if result.Message == "" {
		result.Message = reply.explain(result.Outcome)
	}
	return SentResult{OrderResult: result, Refused: result.Outcome == OutcomeUnknown && reply.gaveReason()}, reply
}

// ticketRefusals are the errors like refusals that only the calls in these files
// get, word for word from the server's source.
var ticketRefusals = []refusal{
	{400, regexp.MustCompile(`^\{'(?:trigger_type|triggerprice_sl|triggerprice_tg|stoploss|target|trigger_id|orders|splitsize)': [\[{]`)},
	{400, regexp.MustCompile(`^trigger_id is missing$`)},
	{400, regexp.MustCompile(`^Total number of orders would exceed maximum limit of \d+$`)},
	{400, regexp.MustCompile(`^Split size must be greater than 0$`)},
	{400, regexp.MustCompile(`^Invalid quantity or split size$`)},
	{403, regexp.MustCompile(`^Modify order operation is not allowed in Semi-Auto mode\.`)},
	{403, regexp.MustCompile(`^(?:Modify|Cancel) GTT order is not allowed in Semi-Auto mode\.`)},
	{501, regexp.MustCompile(`^GTT orders are not supported for broker `)},
}

// outcomeOfTicket is outcome with the refusals of these files.
func (r *ticketReply) outcomeOfTicket(asked Mode) Outcome {
	outcome := r.outcome(asked)
	if outcome == OutcomeUnknown && r.failure && slices.ContainsFunc(ticketRefusals, func(known refusal) bool {
		return known.code == r.code && known.text.MatchString(r.message)
	}) {
		return OutcomeNotSent
	}
	return outcome
}

// noReason matches the errors that do not say what became of an order: the broker
// did not answer or not in full, the server failed, or it got no text to pass on.
// After any of them the order may be there.
var noReason = regexp.MustCompile(`(?i)^$` +
	`|^The connection to the broker dropped after the order was sent` +
	`|^An unexpected error occurred` +
	`|^Failed to (?:place|modify|cancel|queue) (?:smart )?(?:order|GTT)(?: due to internal error)?$` +
	`|^(?:HTTP|General|Unexpected|Connection|Network|Request) error\b` +
	`|^Invalid JSON\b` +
	`|\btime(?:d )?out\b` +
	`|\bmay or may not\b` +
	`|\bdid not (?:answer|return an? (?:order )?id|return its id)\b` +
	`|\banswer could not be read\b`)

// gaveReason is about an error whose outcome is unknown; see SentResult.Refused.
func (r *ticketReply) gaveReason() bool { return r.isFinalError() && !noReason.MatchString(r.message) }

// checkContract refuses an order without a contract, product, side, mode or quantity.
func checkContract(ref market.Ref, product market.Product, side Side, quantity decimal.Decimal, mode Mode) error {
	if err := checkOrder(ref, product, side, mode); err != nil {
		return err
	}
	if !quantity.IsPositive() {
		return errNoQuantity
	}
	return nil
}
