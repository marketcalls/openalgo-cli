// Package trade makes typed calls to the OpenAlgo REST API for the scalping
// terminal, and says exactly what became of every order.
//
// It may send one request per call, decode the reply, and classify the result.
// It may not retry an order, decide whether to trade, remember positions, or
// turn a failed read into an empty answer. Those decisions belong to
// internal/engine.
//
// The API key goes into requests only. It must never appear in an error, a
// message, a log line or any value in this package. Note that GET requests
// carry it in the URL.
package trade

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/shopspring/decimal"
)

// Gateway is the OpenAlgo server as the engine sees it. All methods are safe to
// call from several goroutines at once, and the engine does so: a slow history
// call must never hold up an order.
//
// Contexts: a read ends when its context does, and gives up by itself after a
// time suited to the call. An order stays open for up to 35 seconds whatever
// happens, because the server can hold it that long and still place it. Ending
// the context of an order that has left the machine does not undo it: the result
// is then OutcomeUnknown.
//
// The implementation is made with
//
//	func New(cfg Config) *Client
//
// where Config holds the base URL, the API key, the strategy name and the user
// agent. New makes no request.
type Gateway interface {
	// Mode asks the server which mode it is in. The call is slow on the server,
	// so use it at the start, before turning scalping on and to confirm a
	// change. Otherwise read the mode from the position book.
	Mode(ctx context.Context) (Mode, error)
	// Broker returns the name of the connected broker, as the server spells it.
	Broker(ctx context.Context) (string, error)

	// Quote reads one quote.
	Quote(ctx context.Context, ref market.Ref) (Quote, error)
	// Quotes reads several quotes in one call. An instrument the server had no
	// usable quote for is missing from the map.
	Quotes(ctx context.Context, refs []market.Ref) (map[market.Ref]Quote, error)
	// Depth reads the order book of one instrument.
	Depth(ctx context.Context, ref market.Ref) (Depth, error)

	// Positions reads the whole position book. A failure is inside the book, so
	// that it cannot be mistaken for having no positions.
	Positions(ctx context.Context) PositionBook
	// OrderStatus reads one order. NotReported means the server answered that
	// it does not know the id, which is normal just after an order is accepted.
	OrderStatus(ctx context.Context, orderID string) OrderRead
	// OrderBook reads today's orders, from every program.
	OrderBook(ctx context.Context) OrderBook
	// TradeBook reads today's trades, from every program.
	TradeBook(ctx context.Context) TradeBook

	// PlaceMarket sends one plain market order: an entry, a half, a piece of a
	// position that is too large, the entry of a reverse, or the sale of a coin.
	// It can open a position. Never use it for a full close.
	PlaceMarket(ctx context.Context, order MarketOrder) OrderResult
	// PlaceLimit sends one limit order. It is for entries only: an order that has to
	// get out of a position must not wait for a price.
	PlaceLimit(ctx context.Context, order LimitOrder) OrderResult
	// CloseFull closes a whole position. The server reads the position and sends
	// exactly the opposite, so this call cannot open a new one. It is sent as a
	// smart order with target size 0 and quantity 0, which is why it takes no
	// quantity. When the server answers with an error, CloseFull reads the
	// position once to tell OutcomeNothingToClose from the others.
	CloseFull(ctx context.Context, order FullClose) OrderResult
	// PlaceStop leaves a stop order at the broker.
	PlaceStop(ctx context.Context, order StopOrder) OrderResult
	// Cancel asks to cancel one order. The outcome is about the request:
	// OutcomeAccepted means it was taken, and OutcomeNotSent that it had no
	// effect. Whatever the outcome, read the order's status to know what became
	// of the order: it may have filled first. OutcomeQueued and
	// OutcomeNothingToClose do not occur.
	Cancel(ctx context.Context, order CancelOrder) OrderResult

	// History reads candles in the order the server sent them, which is not
	// always by time. Rows that cannot be read are left out. Never call it on
	// the way to an order.
	History(ctx context.Context, request HistoryRequest) ([]market.Candle, error)
	// Intervals lists the chart intervals the broker supports, from short to
	// long. An empty list is a valid answer.
	Intervals(ctx context.Context) ([]market.Interval, error)
	// Expiries lists the expiries of an underlying, earliest first. The ref holds
	// the exchange of the derivatives and the name of the underlying, such as
	// NFO and NIFTY. kind is market.KindOption or market.KindFuture. An empty
	// list means there are no such contracts.
	Expiries(ctx context.Context, underlying market.Ref, kind market.Kind) ([]market.Date, error)
	// OptionChain reads the strikes and contracts of one expiry. It can take more
	// than 20 seconds. Call it once per underlying and expiry, in the background,
	// and never because of a key press.
	OptionChain(ctx context.Context, request ChainRequest) (OptionChain, error)
	// Search finds instruments by text, on every exchange when exchange is "".
	// The server matches any part of the symbol, so a search for GOLD also
	// returns GOLDM: use market.Instrument.Match before choosing one.
	Search(ctx context.Context, text, exchange string) ([]market.Instrument, error)
	// Instrument reads the details of one exact symbol, including the freeze
	// quantity, which an option chain does not have. The error is a ReadError with
	// FailureNotFound when there is no such symbol.
	Instrument(ctx context.Context, ref market.Ref) (market.Instrument, error)
	// Timings lists the sessions on one date of the exchange's calendar. The
	// server leaves out exchanges that are closed all day, and those it has no
	// hours for. Ask for the day before as well where a session can cross
	// midnight.
	Timings(ctx context.Context, date market.Date) ([]market.Session, error)
}

// Mode is the side of the server an order, a position or a reply belongs to.
// The two have separate orders and positions.
type Mode string

// The modes. The words are the ones shown to the trader, in upper case.
const (
	ModeUnknown Mode = ""
	ModeLive    Mode = "live"
	ModeSandbox Mode = "sandbox"
)

// ParseMode reads the mode field of a successful reply or an order update. The
// server leaves it out in live mode, so no mode is live.
//
// That is not so for an error: a refused key or a rate limit has no mode in
// either case, so the mode of an error reply without the field is ModeUnknown.
// The one exception is "order not found", where the sandbox always sends it.
func ParseMode(text string) Mode {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "", "live":
		return ModeLive
	case "analyze":
		return ModeSandbox
	}
	return ModeUnknown
}

// Side is the direction of an order.
type Side string

// The sides. An empty Side means it is not known.
const (
	Buy  Side = "BUY"
	Sell Side = "SELL"
)

// ParseSide reads the server's action field. It returns "" for anything else.
func ParseSide(text string) Side {
	switch side := Side(strings.ToUpper(strings.TrimSpace(text))); side {
	case Buy, Sell:
		return side
	}
	return ""
}

// ClosingSide returns the side that reduces a position of this signed quantity.
func ClosingSide(position decimal.Decimal) Side {
	if position.IsNegative() {
		return Buy
	}
	return Sell
}

// Opposite returns the other side.
func (s Side) Opposite() Side {
	if s == Buy {
		return Sell
	}
	return Buy
}

// Signed gives a quantity the sign of this side: positive for a buy.
func (s Side) Signed(quantity decimal.Decimal) decimal.Decimal {
	if s == Sell {
		return quantity.Neg()
	}
	return quantity
}

// PriceType is the kind of price an order has.
type PriceType string

// The price types. An empty PriceType means it is not known.
const (
	PriceMarket     PriceType = "MARKET"
	PriceLimit      PriceType = "LIMIT"
	PriceStopLimit  PriceType = "SL"
	PriceStopMarket PriceType = "SL-M"
)

// Outcome is what became of an order request. There are exactly six.
type Outcome uint8

const (
	// OutcomeUnknown is everything that is not certainly one of the others: a
	// timeout, HTTP 500, 502, 503 or 504, a broker's own error code, a success
	// without an order id, or a reply that is not JSON. The order may be working
	// or filled. It is the zero value on purpose.
	OutcomeUnknown Outcome = iota
	// OutcomeAccepted: success, an order id, and the expected mode. It is not a
	// fill.
	OutcomeAccepted
	// OutcomeQueued: the server keeps the order until someone approves it. It is
	// not placed, and it may still be placed much later.
	OutcomeQueued
	// OutcomeWrongMode: accepted, but in the other mode. It is a real order
	// there.
	OutcomeWrongMode
	// OutcomeNothingToClose: a full close found no position. Only CloseFull
	// returns it, for a success without an order id, or for an error reply when
	// the position's row then shows quantity 0 in the expected mode.
	OutcomeNothingToClose
	// OutcomeNotSent: certainly not placed. The request never reached the server,
	// or OpenAlgo itself refused it: validation, key, rate limit, or it could
	// not read its mode. In sandbox mode every HTTP 4xx is one of these.
	OutcomeNotSent
)

func (o Outcome) String() string {
	switch o {
	case OutcomeAccepted:
		return "accepted"
	case OutcomeQueued:
		return "queued for approval"
	case OutcomeWrongMode:
		return "accepted in the wrong mode"
	case OutcomeNothingToClose:
		return "nothing to close"
	case OutcomeNotSent:
		return "not sent"
	}
	return "unknown"
}

// OrderResult is the answer to an order request. There is no separate error:
// Outcome says everything a caller may act on.
type OrderResult struct {
	Outcome Outcome
	// OrderID is set for OutcomeAccepted and OutcomeWrongMode.
	OrderID string
	// PendingID is set for OutcomeQueued when the server gave one. It is not an
	// order id and cannot be used to find or cancel anything.
	PendingID string
	// Mode is the mode the reply came from, or ModeUnknown when there was no
	// reply or it did not say.
	Mode Mode
	// Message is the reason given by the server or by this program, for the
	// trader to read. Never decide anything by its text.
	Message string
	// SentAt is when the request started and EndedAt when it ended, with a reply
	// or without one. The position read of CloseFull is not counted. Waits are
	// measured from EndedAt, never from SentAt.
	SentAt  time.Time
	EndedAt time.Time
}

// MarketOrder is a plain market order for a fixed quantity.
type MarketOrder struct {
	market.Ref
	Product market.Product
	Side    Side
	// Quantity is above zero and a whole number of lots.
	Quantity decimal.Decimal
	// Mode is the mode the order is meant for. The server cannot be told, so it
	// is only compared with the reply.
	Mode Mode
}

// LimitOrder is an entry that fills at its limit or better, and rests otherwise. The
// server knows no order that ends by itself, so whoever sends one has to cancel it.
type LimitOrder struct {
	market.Ref
	Product  market.Product
	Side     Side
	Quantity decimal.Decimal
	// Limit is the worst price: the highest of a buy, the lowest of a sell.
	Limit decimal.Decimal
	Mode  Mode
}

// FullClose closes a whole position. It has no quantity on purpose: with one,
// the same call opens a new position when the old one is already closed.
type FullClose struct {
	// Ref and Product are copied from the position row, not from the entry.
	market.Ref
	Product market.Product
	// Side is the side that reduces the position; see ClosingSide. The server
	// requires it but works out the real one itself.
	Side Side
	// Mode is the mode the position belongs to.
	Mode Mode
}

// StopOrder is a stop that rests at the broker.
type StopOrder struct {
	market.Ref
	Product  market.Product
	Side     Side
	Quantity decimal.Decimal
	Trigger  decimal.Decimal
	// Limit is the worst price for a stop-limit order. When it is zero the order
	// is a stop-market order.
	Limit decimal.Decimal
	Mode  Mode
}

// CancelOrder names an order to cancel.
type CancelOrder struct {
	OrderID string
	// Mode is the mode the order was placed in.
	Mode Mode
}

// Reading says whether the server reported something. Its zero value is
// ReadFailed, and only Reported allows a conclusion about the position or order
// itself.
type Reading uint8

const (
	// ReadFailed: no usable answer. Nothing is known, and nothing changes.
	ReadFailed Reading = iota
	// NotReported: a good answer that does not mention it. For a position that is
	// not the same as flat: some brokers answer a failed read with an empty book.
	NotReported
	// Reported: the server reported it.
	Reported
)

// Position is one row of the position book.
type Position struct {
	market.Ref
	Product market.Product
	// Quantity is negative for a short position. It is not Valid when the row had
	// no quantity that could be read. Zero is a real answer: flat.
	Quantity decimal.NullDecimal
	// AveragePrice is zero when not known, which is normal for a flat row. The
	// server rounds it to two decimals, too coarse for a tick below 0.01.
	AveragePrice decimal.Decimal
	LastPrice    decimal.Decimal
	// PnL is the server's own figure. Brokers do not agree on what it covers: the
	// profit of the day or since the position was opened, with or without what was
	// already taken. Its currency is not reported.
	PnL decimal.NullDecimal
	// Multiplier is the row's lot_size field, which holds the contract
	// multiplier and not the lot size. Pass it to
	// market.Instrument.WithReportedMultiplier, which knows where to trust it.
	Multiplier decimal.Decimal
}

// PositionBook is one read of the position book.
type PositionBook struct {
	// Mode is the mode the reply came from.
	Mode Mode
	// SentAt is when the request started. A fill after it may be missing.
	SentAt time.Time
	// At is when the reply arrived. It is zero when there was none.
	At   time.Time
	Rows []Position
	// Err is set when the read failed. Rows is then empty and says nothing.
	Err error
}

// PositionRead is what one read of the book says about one position.
type PositionRead struct {
	Reading Reading
	// Position is set when Reading is Reported, and its Quantity is then Valid.
	Position Position
	Mode     Mode
	SentAt   time.Time
	At       time.Time
	// Err is why the read failed.
	Err error
}

// Flat reports whether the row is there and shows quantity 0. One flat read is
// not enough to drop a stop; the engine decides when flat is believed.
func (r PositionRead) Flat() bool {
	return r.Reading == Reported && r.Position.Quantity.Valid && r.Position.Quantity.Decimal.IsZero()
}

var errOtherMode = errors.New("the reply came from the other mode")

// check returns why a reply cannot be used for the mode asked about.
func check(asked, got Mode, at time.Time, err error) error {
	switch {
	case err != nil:
		return err
	case at.IsZero():
		return errors.New("there was no reply")
	case got != asked:
		return errOtherMode
	}
	return nil
}

// Find returns what this read says about one position in one mode. A reply from
// the other mode is a failed read, never a flat position.
//
// Where the server keeps one position per symbol, a row with another product
// also counts, since it may report its own. When several rows there are open
// and none has this product, it is a failed read: which one is meant is not
// known.
func (b PositionBook) Find(asked Mode, ref market.Ref, product market.Product) PositionRead {
	read := PositionRead{Mode: b.Mode, SentAt: b.SentAt, At: b.At}
	if read.Err = check(asked, b.Mode, b.At, b.Err); read.Err != nil {
		return read
	}

	var open, flat, unreadable []Position
	key := market.NewKey(ref, product)
	for _, row := range b.Rows {
		if market.NewKey(row.Ref, row.Product) != key {
			continue
		}
		switch {
		case !row.Quantity.Valid:
			unreadable = append(unreadable, row)
		case row.Quantity.Decimal.IsZero():
			flat = append(flat, row)
		case row.Product == product:
			open = append([]Position{row}, open...)
		default:
			open = append(open, row)
		}
	}

	switch {
	case len(unreadable) > 0:
		read.Err = fmt.Errorf("the server sent no usable quantity for %s", ref.Symbol)
	case len(open) > 1 && open[0].Product != product:
		read.Err = fmt.Errorf("the server reports %d open positions in %s", len(open), ref.Symbol)
	case len(open) > 0:
		read.Reading, read.Position = Reported, open[0]
	case len(flat) > 0:
		read.Reading, read.Position = Reported, flat[0]
	default:
		read.Reading = NotReported
	}
	return read
}

// OrderStatus is how far an order is, reduced from the many words brokers use.
type OrderStatus uint8

const (
	// OrderWorking is any status this program does not recognize. The order is
	// still working as far as anyone knows. It is never a fill.
	OrderWorking OrderStatus = iota
	// OrderOpen: resting at the broker, including a stop waiting for its trigger.
	OrderOpen
	// OrderComplete: filled in full.
	OrderComplete
	// OrderRejected and OrderCancelled ended the order, but part of it may have
	// filled first: read the position again. An expired order is cancelled.
	OrderRejected
	OrderCancelled
)

// ParseOrderStatus reads the server's order_status in any letter case.
func ParseOrderStatus(text string) OrderStatus {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "open", "trigger pending", "trigger_pending":
		return OrderOpen
	case "complete":
		return OrderComplete
	case "rejected":
		return OrderRejected
	case "cancelled", "canceled", "expired":
		return OrderCancelled
	}
	return OrderWorking
}

// Ended reports whether nothing more can happen to the order. An ended order
// never goes back to working, whatever a later message says.
func (s OrderStatus) Ended() bool {
	return s == OrderComplete || s == OrderRejected || s == OrderCancelled
}

// Resting reports whether the order is known to be waiting at the broker.
func (s OrderStatus) Resting() bool { return s == OrderOpen }

// Order is one order as the server reports it: a row of the order book, the
// answer to a status call, or the content of an order update. Brokers leave out
// different fields.
type Order struct {
	ID string
	market.Ref
	Product   market.Product
	Side      Side
	PriceType PriceType
	Status    OrderStatus
	// StatusText is the server's own word, for showing and logging.
	StatusText string
	Quantity   decimal.Decimal
	// Filled is not Valid when the server did not say, which is common. Do not
	// read that as zero.
	Filled decimal.NullDecimal
	// AveragePrice is zero when not known, even for a complete order. From a
	// status call it can be the price of only one of several trades; prefer an
	// order update or TradeBook.Fill.
	AveragePrice decimal.Decimal
	// Limit is the price the order names, or zero for none. Some brokers name the average
	// price here once a part has filled.
	Limit   decimal.Decimal
	Trigger decimal.Decimal
	// Reason is why the order was rejected, when the server says.
	Reason string
}

// OrderRead is what one read says about one order.
type OrderRead struct {
	Reading Reading
	Order   Order // set when Reading is Reported
	Mode    Mode
	At      time.Time // when the reply arrived
	Err     error     // why the read failed
}

// In returns the read as an answer about one mode. A reply from the other mode
// becomes a failed read, never "not found". Call it on every OrderStatus
// result.
func (r OrderRead) In(asked Mode) OrderRead {
	if err := check(asked, r.Mode, r.At, r.Err); err != nil {
		return OrderRead{Mode: r.Mode, At: r.At, Err: err}
	}
	return r
}

// OrderBook is one read of the order book.
type OrderBook struct {
	Mode   Mode
	At     time.Time // when the reply arrived; zero when there was none
	Orders []Order
	// Blank is true when the server sent one row without a word in it. It makes that of
	// a book without orders at some brokers, and also of one that the broker did not
	// send. So it does not show which orders there are.
	Blank bool
	// Err is set when the read failed. Orders is then empty and says nothing.
	Err error
}

// Find returns what this read says about one order in one mode.
func (b OrderBook) Find(asked Mode, orderID string) OrderRead {
	read := OrderRead{Mode: b.Mode, At: b.At}
	if read.Err = check(asked, b.Mode, b.At, b.Err); read.Err != nil {
		return read
	}
	read.Reading = NotReported
	for _, order := range b.Orders {
		if order.ID == orderID {
			read.Reading, read.Order = Reported, order
		}
	}
	return read
}

// Trade is one execution. An order can have several.
type Trade struct {
	OrderID string
	market.Ref
	Product  market.Product
	Side     Side
	Quantity decimal.Decimal
	Price    decimal.Decimal
}

// TradeBook is one read of the trade book.
type TradeBook struct {
	Mode   Mode
	At     time.Time // when the reply arrived; zero when there was none
	Trades []Trade
	// Err is set when the read failed. Trades is then empty and says nothing.
	Err error
}

// Fill adds up the trades of one order and returns the quantity and the average
// price weighted by quantity. ok is false when there are none, when any of them
// lacks a price or a quantity, or when the read is not about this mode.
func (b TradeBook) Fill(asked Mode, orderID string) (quantity, price decimal.Decimal, ok bool) {
	if check(asked, b.Mode, b.At, b.Err) != nil {
		return decimal.Zero, decimal.Zero, false
	}
	value := decimal.Zero
	for _, trade := range b.Trades {
		if trade.OrderID != orderID {
			continue
		}
		if !trade.Quantity.IsPositive() || !trade.Price.IsPositive() {
			return decimal.Zero, decimal.Zero, false
		}
		quantity = quantity.Add(trade.Quantity)
		value = value.Add(trade.Quantity.Mul(trade.Price))
	}
	if quantity.IsZero() {
		return decimal.Zero, decimal.Zero, false
	}
	return quantity, value.Div(quantity), true
}

// Quote is a snapshot of an instrument's prices. A price the server did not
// send, or sent as zero or less, is zero here and must not be used.
type Quote struct {
	market.Ref
	Last decimal.Decimal
	Bid  decimal.Decimal
	Ask  decimal.Decimal
	// Volume is the running total of the day.
	Volume decimal.NullDecimal
	// At is when the reply arrived. The server's own time is not used for
	// freshness.
	At time.Time
}

// Level is one line of an order book.
type Level struct {
	Price    decimal.Decimal
	Quantity decimal.Decimal
}

// Depth is an order book, the best price first on both sides. Levels without a
// price are left out, so an empty side means there is no one there.
type Depth struct {
	market.Ref
	Last decimal.Decimal // zero when not sent
	Bids []Level
	Asks []Level
	At   time.Time // when the reply arrived
}

// HistoryRequest asks for candles. The server takes whole dates, both included, and
// may read them in another time zone than the exchange's: ask for a day more than
// needed at the start. Do not do so at the end where the date of the exchange is known:
// some brokers have the candles of today only for a range that ends today.
type HistoryRequest struct {
	market.Ref
	Interval market.Interval
	From, To market.Date
}

// ChainRequest asks for the options of one expiry.
type ChainRequest struct {
	// Underlying is the bare name, such as "NIFTY", never a contract symbol.
	Underlying string
	// Exchange is where the options are listed, such as "NFO".
	Exchange string
	Expiry   market.Date
	// Strikes is how many strikes to return on each side of the money, up to
	// 100. Zero returns all of them. More strikes make the call slower.
	Strikes int
}

// OptionChain is the list of options of one expiry.
type OptionChain struct {
	Underlying string
	Expiry     market.Date
	// Reference is the instrument whose price decides which strike is at the
	// money: an index, a stock, a perpetual, or the future these options are
	// written on. Always subscribe this one; do not work it out.
	Reference      market.Ref
	ReferencePrice decimal.Decimal // zero when not known
	// Rows is sorted by strike, lowest first.
	Rows []ChainRow
}

// ChainRow is one strike.
type ChainRow struct {
	Strike decimal.Decimal
	// Call and Put are nil when that contract does not exist.
	Call *ChainLeg
	Put  *ChainLeg
}

// ChainLeg is one contract of a chain with its prices at that moment, each zero
// when there was none. The instrument has no freeze quantity: read it with
// Gateway.Instrument before the first order.
type ChainLeg struct {
	Instrument market.Instrument
	Last       decimal.Decimal
	Bid        decimal.Decimal
	Ask        decimal.Decimal
}

// Failure is why a read did not work.
type Failure uint8

const (
	FailureOther       Failure = iota
	FailureUnreachable         // no reply: refused, reset or timed out
	FailureRefused             // HTTP 401 or 403: a wrong key, or the broker is logged out
	FailureRateLimited         // HTTP 429: wait before asking again
	FailureNotFound            // HTTP 404
	FailureServer              // HTTP 5xx
	FailureBadReply            // a reply that cannot be read
)

// ReadError is the error of every read in Gateway, including the Err fields.
type ReadError struct {
	Failure Failure
	// Message is for the trader to read. It can be the text of the broker, with figures
	// of the account in it: a log gets KindOf instead.
	Message string
	// Status is the HTTP status, or 0 when there was no reply or no request.
	Status int
	// Foreign is true when the reply was not one of OpenAlgo but a page, such as that
	// of a proxy in front of it.
	Foreign bool
}

func (e *ReadError) Error() string { return e.Message }

// Answered reports whether OpenAlgo itself said something, be it an error. A refusal
// for too many requests counts, whoever sent it.
func Answered(err error) bool {
	var read *ReadError
	if !errors.As(err, &read) {
		return true
	}
	return read.Failure != FailureUnreachable && (!read.Foreign || read.Failure == FailureRateLimited)
}

// KindOf says what kind of failure a read ended with, without a word of the server or
// the broker.
func KindOf(err error) string {
	var read *ReadError
	switch {
	case !errors.As(err, &read):
		return "another failure"
	case read.Failure == FailureUnreachable:
		return "no answer"
	case read.Status == 0:
		return "a reply without what was asked for"
	}
	kind := strings.TrimSpace(fmt.Sprintf("HTTP %d %s", read.Status, http.StatusText(read.Status)))
	switch {
	case read.Foreign:
		kind += ", not from OpenAlgo"
	case read.Failure == FailureBadReply:
		kind += ", cannot be read"
	}
	return kind
}

// FailureOf returns why a read failed, or FailureOther when the error does not
// say.
func FailureOf(err error) Failure {
	var read *ReadError
	if errors.As(err, &read) {
		return read.Failure
	}
	return FailureOther
}
