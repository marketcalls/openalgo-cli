package stream

import (
	"context"
	"log/slog"
	"net"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// Session is one live connection that carries prices and order updates and
// stays up: it reconnects by itself with a growing delay, restores every
// subscription, and tells its owner about each change. It is for the scalping
// terminal; [Run] is for the stream commands.
//
// [Open] makes one. It returns at once and connects in the background, so a
// server that is down is reported through States and not as an error.
//
// The session passes on what the server sent. It may not judge a price, thin
// out ticks, or decide that a price is stale: the engine does that.
//
// The three channels are closed after Close, once nothing more will be sent.
// The owner must keep reading all of them. The session never stops reading the
// network because of a slow owner, since one slow client delays every other
// client of the server.
type Session interface {
	// SetSubscriptions replaces the whole list of wanted instruments. It does not
	// block. The session works out what to add and remove, subscribes before it
	// unsubscribes, and applies the list again after every reconnect. Listing an
	// instrument twice keeps the highest level.
	SetSubscriptions(wanted []Subscription)
	// Ticks delivers every price frame in the order it arrived, except a frame
	// with no usable last price, bid or ask, which says nothing. If the owner
	// falls more than a few thousand frames behind, the oldest waiting ones are
	// dropped and counted in State.Dropped.
	Ticks() <-chan Tick
	// Orders delivers every order update of the account, from every program and
	// from both modes. None is ever dropped. A frame can arrive before the reply
	// to the order itself, twice, or out of order. Many brokers send none, so
	// silence means nothing.
	Orders() <-chan OrderUpdate
	// States delivers every change of the connection. None is ever dropped.
	States() <-chan State
	// Close ends the connection and returns when every goroutine has stopped. It
	// takes at most a few seconds.
	Close() error
}

// SessionConfig is what a Session needs to connect.
type SessionConfig struct {
	URL string
	// APIKey is sent in the first frame. It must never be logged.
	APIKey    string
	UserAgent string
	// Log receives connection problems. Nil discards them.
	Log *slog.Logger
	// Dial replaces the network, for tests with a server in memory. Nil uses the
	// network.
	Dial func(ctx context.Context, network, address string) (net.Conn, error)
}

// Level is how much a subscription delivers. A higher level includes the lower
// ones, sometimes in frames of their own: the order book of some brokers comes
// without the last price, so the session subscribes the quotes along with
// ModeDepth. The values are ModeLTP, ModeQuote and ModeDepth.
type Level string

// Subscription is one instrument and how much of it is wanted.
type Subscription struct {
	market.Ref
	Level Level
}

// Tick is one price frame. A field the frame did not have, or that was zero or
// less where that makes no sense, is left at its zero value. It is never filled
// in from an earlier frame.
type Tick struct {
	market.Ref
	// Level is the subscription the frame answers.
	Level Level
	// Last is zero when the frame had no usable last price. Such a frame must
	// never reach a stop that runs on the last price. On some feeds Last is a
	// mark price; see market.StopOnBook.
	Last decimal.Decimal
	// Bid and Ask are the best prices of the frame, from its depth when it has
	// one. Either can be missing.
	Bid decimal.Decimal
	Ask decimal.Decimal
	// Bids and Asks are set for a depth frame, the best price first.
	Bids []trade.Level
	Asks []trade.Level
	// Volume is the running total of the day.
	Volume decimal.NullDecimal
	// ServerTime is the frame's own time, read from seconds or milliseconds, or
	// zero. It decides which candle a price belongs to and nothing else.
	ServerTime time.Time
	// ReceivedAt is this computer's time when the frame arrived. It decides how
	// fresh the price is.
	ReceivedAt time.Time
}

// OrderUpdate is one pushed change of an order.
type OrderUpdate struct {
	trade.Order
	// Mode is the mode the order belongs to. It says nothing about the mode the
	// server is in now: match an order on its id and this mode together.
	Mode       trade.Mode
	ReceivedAt time.Time
}

// Status is what the connection is doing. Its zero value is Connecting.
type Status uint8

const (
	// Connecting: no prices are arriving, and the session is trying.
	Connecting Status = iota
	// Connected: authenticated, with every subscription sent.
	Connected
	// Refused: the server did not accept the API key. The session tries again
	// every 30 seconds.
	Refused
)

// State describes the connection after a change.
type State struct {
	Status Status
	At     time.Time
	// Message is the reason for the last failure, for the trader to read.
	Message string
	// OrderUpdates is true once the server accepted the subscription to order
	// updates. It does not mean this broker sends any.
	OrderUpdates bool
	// Rejected lists the wanted instruments the server or broker would not
	// subscribe, with the reason. They get no ticks: read their quotes instead.
	// The session asks for them again every 30 seconds.
	Rejected map[market.Ref]string
	// Dropped is how many ticks have been dropped since Open.
	Dropped uint64
}
