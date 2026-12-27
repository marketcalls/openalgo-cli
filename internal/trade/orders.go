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

// orderTimeout is how long an order may take. The server can hold one that long
// and still place it, so giving up earlier would only hide what happened.
const orderTimeout = 35 * time.Second

// closeReadTimeout is how long CloseFull looks at the position after an error.
const closeReadTimeout = 5 * time.Second

// PlaceMarket implements Gateway.
func (c *Client) PlaceMarket(ctx context.Context, order MarketOrder) OrderResult {
	if err := checkOrder(order.Ref, order.Product, order.Side, order.Mode); err != nil {
		return notSent(err)
	}
	if !order.Quantity.IsPositive() {
		return notSent(errNoQuantity)
	}
	body := orderBody(order.Ref, order.Product, order.Side, order.Quantity, PriceMarket)
	result, _ := c.submit(ctx, "/placeorder", body, order.Mode)
	return result
}

// PlaceLimit implements Gateway.
func (c *Client) PlaceLimit(ctx context.Context, order LimitOrder) OrderResult {
	if err := checkOrder(order.Ref, order.Product, order.Side, order.Mode); err != nil {
		return notSent(err)
	}
	switch {
	case !order.Quantity.IsPositive():
		return notSent(errNoQuantity)
	case !order.Limit.IsPositive():
		return notSent(errors.New("the limit order has no limit price"))
	}
	body := orderBody(order.Ref, order.Product, order.Side, order.Quantity, PriceLimit)
	body["price"] = number(order.Limit)
	result, _ := c.submit(ctx, "/placeorder", body, order.Mode)
	return result
}

// CloseFull implements Gateway.
func (c *Client) CloseFull(ctx context.Context, order FullClose) OrderResult {
	if err := checkOrder(order.Ref, order.Product, order.Side, order.Mode); err != nil {
		return notSent(err)
	}
	// With any other target or quantity this call can open a position.
	body := orderBody(order.Ref, order.Product, order.Side, decimal.Zero, PriceMarket)
	body["position_size"] = 0
	result, reply := c.submit(ctx, "/placesmartorder", body, order.Mode)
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
			result.Outcome = OutcomeNothingToClose
		}
	}
	return result
}

// PlaceStop implements Gateway.
func (c *Client) PlaceStop(ctx context.Context, order StopOrder) OrderResult {
	if err := checkOrder(order.Ref, order.Product, order.Side, order.Mode); err != nil {
		return notSent(err)
	}
	switch {
	case !order.Quantity.IsPositive():
		return notSent(errNoQuantity)
	case !order.Trigger.IsPositive():
		return notSent(errors.New("the stop order has no trigger price"))
	case order.Limit.IsNegative():
		return notSent(errors.New("the limit price is below zero"))
	}
	body := orderBody(order.Ref, order.Product, order.Side, order.Quantity, PriceStopMarket)
	body["trigger_price"] = number(order.Trigger)
	if order.Limit.IsPositive() {
		body["pricetype"] = PriceStopLimit
		body["price"] = number(order.Limit)
	}
	result, _ := c.submit(ctx, "/placeorder", body, order.Mode)
	return result
}

// Cancel implements Gateway.
func (c *Client) Cancel(ctx context.Context, order CancelOrder) OrderResult {
	switch {
	case order.OrderID == "":
		return notSent(errors.New("there is no order id to cancel"))
	case !order.Mode.known():
		return notSent(errNoMode)
	}
	result, _ := c.submit(ctx, "/cancelorder", map[string]any{"orderid": order.OrderID}, order.Mode)
	if result.Outcome == OutcomeQueued {
		// The server never queues a cancel, so there is no telling what this means.
		result.Outcome, result.PendingID = OutcomeUnknown, ""
	}
	return result
}

var (
	errNoQuantity = errors.New("the order has no quantity")
	errNoMode     = errors.New("it is not known whether the server is in live or sandbox mode")
)

func (m Mode) known() bool { return m == ModeLive || m == ModeSandbox }

// checkOrder refuses an order the server would complete with its own defaults,
// or that could not be compared with the reply.
func checkOrder(ref market.Ref, product market.Product, side Side, mode Mode) error {
	products := []market.Product{market.ProductMIS, market.ProductNRML, market.ProductCNC}
	switch {
	case !mode.known():
		return errNoMode
	case ref.Symbol == "" || ref.Exchange == "":
		return errors.New("the order names no contract")
	case !slices.Contains(products, product):
		return errors.New("the order has no valid product: choose MIS, NRML or CNC")
	case side != Buy && side != Sell:
		return errors.New("the order is neither a buy nor a sell")
	}
	return nil
}

// notSent is the result of an order refused by this program.
func notSent(err error) OrderResult {
	now := time.Now()
	return OrderResult{Outcome: OutcomeNotSent, Message: err.Error(), SentAt: now, EndedAt: now}
}

func orderBody(ref market.Ref, product market.Product, side Side, quantity decimal.Decimal, price PriceType) map[string]any {
	return map[string]any{
		"symbol":    ref.Symbol,
		"exchange":  ref.Exchange,
		"action":    side,
		"product":   product,
		"pricetype": price,
		"quantity":  number(quantity),
	}
}

// number writes a decimal as a JSON number with every digit it has.
func number(d decimal.Decimal) json.Number { return json.Number(d.String()) }

// submit sends one order request, once, and works out what became of it from the
// reply alone. The reply is nil when there was none.
func (c *Client) submit(ctx context.Context, path string, body map[string]any, asked Mode) (OrderResult, *orderReply) {
	ctx, cancel := context.WithTimeout(ctx, orderTimeout)
	defer cancel()
	body["strategy"] = c.strategy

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

	reply := readOrderReply(raw)
	result.Mode = reply.mode
	result.Outcome = reply.outcome(asked)
	result.Message = c.clean(reply.message)
	switch result.Outcome {
	case OutcomeAccepted, OutcomeWrongMode:
		result.OrderID = reply.orderID
	case OutcomeQueued:
		result.PendingID = reply.pendingID
	}
	if result.Message == "" {
		result.Message = reply.explain(result.Outcome)
	}
	return result, reply
}

// orderReply is a reply to an order request, before anything is concluded.
type orderReply struct {
	code int
	// success and failure say what the status field holds. Both are false when the
	// reply is not JSON from an OpenAlgo handler.
	success, failure bool
	message          string
	// mode is ModeUnknown when the reply does not say, except that a success
	// without a mode is live.
	mode Mode
	// queued is true when the server keeps the order for approval.
	queued    bool
	pendingID string
	orderID   string
	// namesOrder is true when there is an order id field, even an empty one.
	namesOrder bool
}

func readOrderReply(raw client.Reply) *orderReply {
	reply := &orderReply{code: raw.StatusCode}
	status, message, ok := raw.Envelope()
	var fields map[string]json.RawMessage
	if !ok || wire.Decode(raw.Body, &fields) != nil {
		return reply
	}
	reply.success = status == statusSuccess && raw.StatusCode < http.StatusMultipleChoices
	reply.failure = status == "error"
	reply.message = message

	modeText, hasMode := field(fields, "mode")
	reply.pendingID, _ = field(fields, "pending_order_id")
	reply.queued = reply.success && (modeText == "semi_auto" || reply.pendingID != "")
	if (hasMode || reply.success) && !reply.queued {
		reply.mode = ParseMode(modeText)
	}
	reply.orderID, reply.namesOrder = field(fields, "orderid")
	return reply
}

// field reads one field as text. ok says whether the field is there at all.
func field(fields map[string]json.RawMessage, name string) (value string, ok bool) {
	raw, ok := fields[name]
	var text wire.Text
	_ = text.UnmarshalJSON(raw)
	return string(text), ok
}

// outcome is what the reply says about an order meant for the mode asked. What
// is not certain is unknown.
func (r *orderReply) outcome(asked Mode) Outcome {
	switch {
	case r.queued:
		return OutcomeQueued
	case r.success && r.orderID != "" && r.mode == asked:
		return OutcomeAccepted
	case r.success && r.orderID != "" && r.mode.known():
		return OutcomeWrongMode
	case r.failure && r.refusedByOpenAlgo():
		return OutcomeNotSent
	}
	return OutcomeUnknown
}

// placedNothing reports whether a smart order found that there was nothing to
// do: a success that does not mention an order. An order id that is there but
// empty is another matter: the broker took the order and its id got lost.
func (r *orderReply) placedNothing() bool { return r.success && !r.queued && !r.namesOrder }

// isFinalError reports whether a handler of the server answered with an error of
// its own accord. After 502, 503 and 504 the order may still be on its way to
// the broker, even when the position reads flat now.
func (r *orderReply) isFinalError() bool {
	return r.failure && (r.code < http.StatusMultipleChoices ||
		r.code >= http.StatusBadRequest && r.code <= http.StatusInternalServerError)
}

func (r *orderReply) explain(outcome Outcome) string {
	switch {
	case outcome == OutcomeAccepted:
		return ""
	case outcome == OutcomeWrongMode:
		return "the server is in " + string(r.mode) + " mode and accepted the order there"
	case r.success && r.orderID != "":
		return "the server accepted order " + wire.Line(r.orderID) + " in a mode this program does not know"
	case r.success:
		return "the server reported success but gave no order id"
	}
	return readError(r.code, "").Message
}

// refusal is an error reply that proves that nothing was placed.
type refusal struct {
	code int
	text *regexp.Regexp
}

// refusals are the errors that OpenAlgo itself gives before it contacts the
// broker, word for word from its source. A broker's error passes through the
// server with the broker's own status and text, so a status alone proves
// nothing, and a text counts only under its own status.
var refusals = []refusal{
	{400, regexp.MustCompile(`^\{'(?:apikey|strategy|exchange|symbol|action|quantity|position_size|pricetype|product|price|trigger_price|disclosed_quantity|orderid|_schema)': \[`)},
	{400, regexp.MustCompile(`^Missing mandatory field\(s\): `)},
	{400, regexp.MustCompile(`^Invalid (?:exchange|action|price type|product type)\. Must be one of: `)},
	{403, regexp.MustCompile(`^Invalid (?:openalgo apikey|API key)$`)},
	{403, regexp.MustCompile(`^Cancel order operation is not allowed in Semi-Auto mode\.`)},
	{404, regexp.MustCompile(`^Broker-specific module not found$`)},
	{429, regexp.MustCompile(`^Rate limit exceeded\. Please slow down your requests\.$`)},
	{429, regexp.MustCompile(`^OpenAlgo is pacing requests to stay within your broker's rate limit, and this one would have had to wait too long for its turn\.`)},
	{429, regexp.MustCompile(`OpenAlgo has already used that allowance for now\. This order was not sent\.`)},
	{429, regexp.MustCompile(`^Another smart order for .+ is still being placed, and this one waited too long for it to finish\.`)},
	{500, regexp.MustCompile(`^OpenAlgo could not read your open position from .+, so no order was sent\.`)},
	{503, regexp.MustCompile(`^OpenAlgo could not read whether this account needs your approval for orders, so nothing was sent\.`)},
}

// refusedByOpenAlgo reports whether an error certainly means that no order was
// placed.
func (r *orderReply) refusedByOpenAlgo() bool {
	if r.mode == ModeSandbox && r.code >= http.StatusBadRequest && r.code < http.StatusInternalServerError {
		return true // the sandbox has no broker behind it
	}
	return slices.ContainsFunc(refusals, func(known refusal) bool {
		return known.code == r.code && known.text.MatchString(r.message)
	})
}
