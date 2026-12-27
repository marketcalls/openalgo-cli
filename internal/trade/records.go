package trade

import (
	"context"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/shopspring/decimal"
)

// Records is what the terminal reads and the scalper does not: the rows with
// every field a table can show, funds, holdings, Greeks, standing orders and
// strategies. *Client implements it in records_client.go, with the same rules as
// Gateway: one request per call, no retries, and every error is a *ReadError.
//
// Every book holds its own error, so that a failed read cannot be mistaken for
// an empty book. All methods are safe to call from several goroutines.
type Records interface {
	// Funds reads /funds.
	Funds(ctx context.Context) Funds
	// Holdings reads /holdings. In sandbox mode that is the sandbox's own list.
	// Never use /portfolio/holdings: it reads the live account in both modes.
	Holdings(ctx context.Context) HoldingBook
	// OrderRows reads /orderbook, newest first as far as the server's order
	// allows.
	OrderRows(ctx context.Context) OrderRows
	// TradeRows reads /tradebook.
	TradeRows(ctx context.Context) TradeRows

	// FullQuotes reads /multiquotes, at most MaxQuotes instruments. One that has
	// no usable quote is missing from the map.
	FullQuotes(ctx context.Context, refs []market.Ref) (map[market.Ref]FullQuote, error)
	// FullDepth reads /depth.
	FullDepth(ctx context.Context, ref market.Ref) (FullDepth, error)
	// GreekChain reads /optionchain with with_greeks true. It can take more than
	// 20 seconds. Greeks cost the broker nothing extra: the server works them out
	// from the same prices.
	GreekChain(ctx context.Context, request ChainRequest) (GreekChain, error)

	// GTTs reads /gttorderbook with status "all".
	GTTs(ctx context.Context) GTTBook

	// Strategies reads /strategy/list.
	Strategies(ctx context.Context) ([]Strategy, error)
	// StrategyRuns reads the newest runs of one strategy, at most limit (1 to 500).
	StrategyRuns(ctx context.Context, strategyID int64, limit int) ([]StrategyRun, error)
	// StrategyEvents reads the newest events of one run, at most limit (1 to 1000).
	StrategyEvents(ctx context.Context, strategyID, runID int64, limit int) ([]StrategyEvent, error)
}

// MaxQuotes is how many instruments one FullQuotes call may name. The server has
// no limit of its own, but asks some brokers for one quote at a time.
const MaxQuotes = 50

// Book is what every read of a book says about itself.
type Book struct {
	// Mode is the mode the reply came from.
	Mode Mode
	// SentAt is when the request started. What happened after it may be missing.
	SentAt time.Time
	// At is when the reply arrived. It is zero when there was none.
	At time.Time
	// Err is set when the read failed. The rows are then empty and say nothing.
	Err error
}

// Funds is one read of the account's money. The server reports no currency, so
// none may be shown or assumed. A figure that was not sent is not Valid.
type Funds struct {
	Book
	Available decimal.NullDecimal // availablecash
	// Collateral is collateral.
	Collateral decimal.NullDecimal
	Used       decimal.NullDecimal // utiliseddebits
	Realized   decimal.NullDecimal // m2mrealized
	Unrealized decimal.NullDecimal // m2munrealized
	// ChargesToday is today_charges. Only the sandbox sends it.
	ChargesToday decimal.NullDecimal
}

// Holding is one row of the holdings. Brokers leave out different fields.
type Holding struct {
	market.Ref
	Product  market.Product
	Quantity decimal.NullDecimal
	// AveragePrice and LastPrice are zero when not sent.
	AveragePrice decimal.Decimal
	LastPrice    decimal.Decimal
	PnL          decimal.NullDecimal
	PnLPercent   decimal.NullDecimal
}

// HoldingBook is one read of the holdings.
type HoldingBook struct {
	Book
	Rows []Holding
	// The statistics of the server. None names a currency.
	Value      decimal.NullDecimal // totalholdingvalue
	Invested   decimal.NullDecimal // totalinvvalue
	PnL        decimal.NullDecimal // totalprofitandloss
	PnLPercent decimal.NullDecimal // totalpnlpercentage
}

// OrderRow is one order with the fields that Order leaves out.
type OrderRow struct {
	Order
	// Price is the limit price, or zero for none, as the order book named it last.
	Price decimal.Decimal
	// Time is the server's text for when the order was placed, on one line.
	// Its format differs from broker to broker: show it, never calculate with it.
	Time string
}

// OrderRows is one read of the order book.
type OrderRows struct {
	Book
	Rows []OrderRow
}

// TradeRow is one execution with the fields that Trade leaves out.
type TradeRow struct {
	Trade
	// Time is the server's text; see OrderRow.Time.
	Time string
}

// TradeRows is one read of the trade book.
type TradeRows struct {
	Book
	Rows []TradeRow
}

// FullQuote is a quote with the prices of the day. Each is zero when the server
// did not send one, or sent zero, which many brokers do for "not known".
type FullQuote struct {
	Quote
	Open  decimal.Decimal
	High  decimal.Decimal
	Low   decimal.Decimal
	Close decimal.Decimal // prev_close: the close of the session before
	// OpenInterest is Valid only when above zero: a zero can mean "not sent".
	OpenInterest decimal.NullDecimal
}

// FullDepth is an order book with the totals of both sides.
type FullDepth struct {
	Depth
	// TotalBids and TotalAsks are the quantities of the whole book, not only of
	// the levels shown.
	TotalBids    decimal.NullDecimal // totalbuyqty
	TotalAsks    decimal.NullDecimal // totalsellqty
	OpenInterest decimal.NullDecimal // Valid only when above zero
	Volume       decimal.NullDecimal
}

// GreekChain is an option chain with open interest and Greeks.
type GreekChain struct {
	OptionChain
	// Forward is the price of the underlying the Greeks were worked out from, or
	// zero when there was none.
	Forward decimal.Decimal
	// Greeks is keyed by the contract. A contract is missing when it had nothing
	// to report.
	Greeks map[market.Ref]Greeks
	// At is when the reply arrived.
	At time.Time
}

// Greeks is what the server worked out for one contract. Each is not Valid when
// it could not be worked out, for example without a price. They are for reading
// and never become part of an order.
type Greeks struct {
	OpenInterest decimal.NullDecimal // Valid only when above zero
	Volume       decimal.NullDecimal
	IV           decimal.NullDecimal // implied_volatility, in percent
	Delta        decimal.NullDecimal
	Gamma        decimal.NullDecimal
	Theta        decimal.NullDecimal // for one day
	Vega         decimal.NullDecimal // for one percentage point of volatility
	// Note is why the Greeks are missing, in the server's words.
	Note string
}

// GTTBook is one read of the standing orders.
type GTTBook struct {
	Book
	Rows []GTT
	// Unsupported is true when the server answered 501: this broker has no
	// standing orders through OpenAlgo. Err is then set as well.
	Unsupported bool
}

// GTT is one standing order: it waits at the broker, for days if need be, until
// the price reaches a trigger.
type GTT struct {
	ID     string // trigger_id
	Status string // the server's own word, on one line
	// Active is true when Status says that it still waits.
	Active bool
	market.Ref
	Kind      GTTKind
	Triggers  []decimal.Decimal // lowest first
	LastPrice decimal.Decimal
	// Legs are in the order of Triggers. When it is not clear which limit belongs to
	// which of two triggers, the Price of both is zero.
	Legs []GTTLeg
	// Created and Expires are the server's texts; see OrderRow.Time.
	Created string
	Expires string
}

// GTTLeg is the order that one trigger sends.
type GTTLeg struct {
	Side      Side
	Quantity  decimal.Decimal
	Price     decimal.Decimal
	PriceType PriceType
	Product   market.Product
	// OrderID is the order the trigger sent, or "" when it has not.
	OrderID string
	Reason  string // why that order was rejected
}

// GTTKind is how many triggers a standing order has.
type GTTKind string

// The kinds, spelled as the server takes them. The order book spells them
// "single" and "two-leg".
const (
	GTTSingle GTTKind = "SINGLE"
	GTTPair   GTTKind = "OCO"
)

// RunMode is where a strategy run trades. It is chosen for each run and has
// nothing to do with the mode of the server: a live run sends real orders while
// the server is in sandbox mode. Always show it beside every strategy action.
type RunMode string

// The run modes, spelled as the server takes them. An empty one is not known.
const (
	RunLive    RunMode = "live"
	RunSandbox RunMode = "sandbox"
)

// StrategyStatus is whether a strategy runs.
type StrategyStatus string

// The states the server reports. Treat any other text as "not known" and show it
// as it is.
const (
	StrategyStopped StrategyStatus = "stopped"
	StrategyRunning StrategyStatus = "running"
	StrategyPaused  StrategyStatus = "paused"
	StrategyErrored StrategyStatus = "errored"
)

// Strategy is one strategy that is set up on the server. The server sends its ids as
// whole JSON numbers, and null for none.
type Strategy struct {
	ID   int64
	Name string // on one line
	// Signal is true for strategy_kind "signal": it starts by itself on the first
	// signal, and the server refuses to start it by hand.
	Signal     bool
	Underlying string
	Exchange   string // underlying_exchange
	Product    market.Product
	EntryTime  string // "09:20", in the server's time zone; "" for none
	ExitTime   string
	// LiveAllowed is live_enabled. Without it the server refuses a live run.
	LiveAllowed bool
	Status      StrategyStatus
	// RunID is current_run_id, or 0 when it does not run.
	RunID int64
	// LastRunID is the last finished run, or 0 when there was none, and LastPnL its
	// realized result. The list does not say whether that run was live: look it up
	// in the runs, and never show a sandbox result as money. No currency is
	// reported.
	LastRunID int64
	LastPnL   decimal.NullDecimal
}

// StrategyRun is one run of a strategy.
type StrategyRun struct {
	ID         int64
	StrategyID int64
	Mode       RunMode
	StartedAt  time.Time
	StoppedAt  time.Time // zero while it runs
	StopReason string
	// Stopping is true while a stop was asked for and exits are still open.
	Stopping bool
	// Realized is written when the run ends; before that it says nothing.
	Realized decimal.NullDecimal
}

// StrategyEvent is one line of a run's log.
type StrategyEvent struct {
	ID       int64
	At       time.Time
	Severity string // "info", "warn" or "critical"
	Message  string // on one line
}
