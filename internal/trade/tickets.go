package trade

import (
	"context"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/shopspring/decimal"
)

// Tickets sends what the terminal's order tickets ask for and Gateway cannot.
// *Client implements it in the files order_*.go, and its order methods follow
// Gateway: one request, never retried, open for up to 35 seconds, and the
// Outcome says everything. Only internal/ticket may call the methods that send.
type Tickets interface {
	// Place sends one order of any price type to /placeorder.
	Place(ctx context.Context, order NewOrder) SentResult
	// Modify replaces price, trigger and quantity of a resting order. The server
	// needs every field again. In Semi-Auto it refuses with HTTP 403, which is
	// OutcomeNotSent. OutcomeQueued does not occur. An error of the broker leaves it
	// OutcomeUnknown: the order may have changed all the same.
	Modify(ctx context.Context, order ModifyOrder) SentResult
	// Cancel is the one of Gateway.
	Cancel(ctx context.Context, order CancelOrder) OrderResult
	// ClosePosition does what Gateway.CloseFull does, with the same request and the
	// same outcomes, and also says whether the broker gave a reason.
	ClosePosition(ctx context.Context, order FullClose) SentResult
	// Positions is the one of Gateway. After an order the ticket needs a position
	// book that was asked for later than the order ended.
	Positions(ctx context.Context) PositionBook

	// PlaceBasket sends several orders with one request to /basketorder. It waits
	// up to 60 seconds. The server sends buys first, but up to ten at the same
	// time, and one leg can fail while others are placed.
	PlaceBasket(ctx context.Context, basket Basket) GroupResult
	// PlaceSplit sends one order in pieces with one request to /splitorder. It
	// waits up to 60 seconds. The server sends the pieces one after the other.
	PlaceSplit(ctx context.Context, split Split) GroupResult

	// PlaceGTT leaves a standing order at the broker. OrderResult.OrderID is the
	// trigger id, and a success without one is OutcomeUnknown. HTTP 501 is
	// OutcomeNotSent.
	PlaceGTT(ctx context.Context, order NewGTT) SentResult
	// ModifyGTT replaces the prices and quantity of a standing order. For GTTPair
	// the broker may replace one side and refuse the other, so an error leaves it
	// OutcomeUnknown.
	ModifyGTT(ctx context.Context, id string, order NewGTT) SentResult
	CancelGTT(ctx context.Context, order CancelOrder) SentResult

	// StartStrategy starts a run, which sends its entry orders at once. It waits
	// up to 60 seconds. HTTP 400, 403, 404 and 409 are OutcomeNotSent, with two
	// exceptions: "Every entry order was rejected" means that orders did go out, and
	// "Could not start the strategy" can mean it. Both are OutcomeUnknown.
	StartStrategy(ctx context.Context, strategyID int64, mode RunMode) StrategyResult
	// StopStrategy closes every open leg of the running run at the market. It
	// waits up to 60 seconds. A refusal is OutcomeNotSent only when it lists no
	// exits and does not say that the stop is pending: with either, exits went out
	// or will.
	StopStrategy(ctx context.Context, strategyID int64) StrategyResult

	// Margin asks /margin what these orders need together, at most MaxMarginLegs.
	// The server asks the live broker, in sandbox mode too, and says so nowhere.
	// It takes whole quantities only. FailureNotFound or HTTP 501 means that this
	// broker cannot answer.
	Margin(ctx context.Context, legs []NewOrder) (Margin, error)
	// Charges asks /charges for an estimate for one order at this price. It is
	// worked out from the plan saved in OpenAlgo and not by the broker. The server
	// writes a log line for each call, so never repeat it by a timer.
	Charges(ctx context.Context, order NewOrder, price decimal.Decimal) (Charges, error)
}

// The most the terminal puts into one request. A person can still check that many
// lines, and the answer arrives within a minute.
const (
	MaxBasketLegs = 20
	MaxPieces     = 20
	MaxMarginLegs = 50 // the server's own limit
)

// SentResult is the answer to one order of a ticket.
type SentResult struct {
	OrderResult
	// Refused is true for an OutcomeUnknown when the server answered with an error
	// and a reason that somebody gave: the broker, or the sandbox. The order was then
	// most probably not placed, but only the order book can tell. It is false when
	// there was no reply, or one that does not say what happened: HTTP 502, 503 and
	// 504, anything that is not JSON, a failure inside the server, and the text that
	// says that the broker did not answer.
	Refused bool
	// Unreached is true for an OutcomeNotSent when no connection to the server was made.
	Unreached bool
}

// NewOrder is one order as the trader reviewed it.
type NewOrder struct {
	market.Ref
	Product   market.Product
	Side      Side
	PriceType PriceType
	// Quantity is above zero. Whole lots are checked by internal/ticket.
	Quantity decimal.Decimal
	// Price is set for PriceLimit and PriceStopLimit, and zero otherwise.
	Price decimal.Decimal
	// Trigger is set for PriceStopLimit and PriceStopMarket, and zero otherwise.
	Trigger decimal.Decimal
	// Disclosed is the part shown to the market, or zero for all of it. It is a
	// whole number.
	Disclosed decimal.Decimal
	// Mode is the mode the order is meant for. It is only compared with the reply.
	Mode Mode
}

// ModifyOrder is a resting order as it should be. ID names it, and everything
// but quantity, price, trigger and price type must be as it was. The order book
// does not report a disclosed quantity, so Disclosed is always sent, and zero
// removes one that was set.
type ModifyOrder struct {
	ID string
	NewOrder
}

// Basket is several orders sent together. No two legs may name the same contract:
// the server's reply names only the symbol, so they could not be told apart.
type Basket struct {
	Legs []NewOrder // at most MaxBasketLegs, all with the same Mode
	Mode Mode
}

// Split is one order sent in pieces.
type Split struct {
	NewOrder
	// Piece is the quantity of each piece, a whole number. The last piece may be
	// smaller.
	Piece decimal.Decimal
}

// GroupResult is the answer to a request that makes several orders.
type GroupResult struct {
	// OrderResult is about the request itself. OutcomeAccepted means that there is
	// a list of answers, not that every order was placed: read Legs. OutcomeWrongMode
	// is the same in the other mode. OrderID is always "". When the outcome is
	// OutcomeNotSent or OutcomeQueued none was placed, and when it is OutcomeUnknown
	// any of them may be.
	OrderResult
	// Legs has one answer for each order, and none when none was placed. For a
	// basket they are in the order of Basket.Legs. For a split they are the pieces
	// in the order they were sent. An order that the reply does not name, or names
	// twice, is OutcomeUnknown.
	Legs []LegResult
}

// LegResult is what became of one order of a group.
type LegResult struct {
	market.Ref
	Quantity decimal.Decimal
	// Outcome is OutcomeAccepted, OutcomeNotSent or OutcomeUnknown. A leg that
	// failed is OutcomeNotSent only in sandbox mode or when its text proves that
	// nothing was placed; a success without an id is OutcomeUnknown.
	Outcome Outcome
	// Refused is as in SentResult.
	Refused bool
	OrderID string
	Message string
}

// NewGTT is a standing order. The server takes NRML and CNC only.
type NewGTT struct {
	market.Ref
	Kind      GTTKind
	Product   market.Product
	Side      Side
	Quantity  decimal.Decimal
	PriceType PriceType // PriceLimit or PriceMarket
	// Below is the trigger under the last price and Above the one over it. A
	// GTTSingle has exactly one of them, a GTTPair both.
	Below GTTTrigger
	Above GTTTrigger
	Mode  Mode
}

// GTTTrigger is one trigger and the limit price of the order it sends. The zero
// value is no trigger.
type GTTTrigger struct {
	Trigger decimal.Decimal
	Limit   decimal.Decimal // zero with PriceMarket
}

// IsSet reports whether there is a trigger.
func (t GTTTrigger) IsSet() bool { return t.Trigger.IsPositive() }

// StrategyResult is the answer to starting or stopping a strategy. OrderID is
// always "", and OrderResult.Mode is ModeUnknown: a run has its own mode.
type StrategyResult struct {
	OrderResult
	RunID int64
	// RunMode is the mode the run was started in, or "" for a stop.
	RunMode RunMode
	// Stopping is true when a stop was accepted and exits are still open.
	Stopping bool
	// Failed lists the entries or exits that did not work, one line of text each.
	Failed []string
}

// Margin is what the broker would block for orders. Each figure is not Valid when
// it was not sent. No currency is reported.
type Margin struct {
	Required decimal.NullDecimal // total_margin_required
	Span     decimal.NullDecimal
	Exposure decimal.NullDecimal
}

// Charges is an estimate of the cost of one order. No currency is reported.
type Charges struct {
	Total     decimal.NullDecimal
	Brokerage decimal.NullDecimal
	Taxes     decimal.NullDecimal // the sum of what the reply lists under taxes
	Other     decimal.NullDecimal // the sum of other_charges
}
