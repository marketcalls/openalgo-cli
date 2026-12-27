// Package engine makes every trading decision of the scalping terminal: which
// key press becomes an order, what became of it, when a stop is reached, how a
// position is closed, and when scalping turns itself off.
//
// It may use the server through trade.Gateway, prices through stream.Session,
// and the disk through store.Store. It may not import a terminal library, wait
// for the screen, or compare exchange names. It runs in its own goroutines, and
// every one of them recovers from a panic, logs it, and fails safe. Signals,
// including a closed window, are handled here and not by the screen.
//
// The rules are in docs/specs/2026-12-24-scalper-design.md. The one that comes
// before all others: the account never ends up with a position the trader did
// not ask for, and an open protected position always has a working stop or an
// alarm on screen.
//
// This file is the whole surface the screen may use.
package engine

import (
	"context"
	"log/slog"
	"os"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/chart"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// Engine is the engine as the screen and the scalp command see it.
//
// The implementation is made with
//
//	func New(cfg Config) (Engine, error)
//
// New checks the configuration and does nothing else.
type Engine interface {
	// Run does all the work and returns when it is over: after the trader has
	// quit, after SIGTERM or a closed window, or when ctx ends. In the last two
	// cases it cannot ask anything, so it saves its state and leaves positions
	// as they are. It never waits for the screen. Call it once, in its own
	// goroutine; the caller closes the feed and the store after it returns.
	Run(ctx context.Context) error
	// Send hands a command to the engine and returns at once: it never blocks,
	// whatever the engine is doing. Commands are handled in the order they were
	// sent. It returns false when the command was not taken, because the engine
	// has ended or its queue is full; the screen must then say so. Room is kept
	// in the queue for the commands that close, cancel, or turn scalping off.
	Send(command Command) bool
	// Snapshot returns the newest state. It never blocks and never returns nil.
	// Before Run has done its first checks it says that scalping is off and why.
	Snapshot() *Snapshot
	// Changed delivers a value after there is a new snapshot. It holds at most
	// one, so a slow screen misses intermediate states and never the last one.
	Changed() <-chan struct{}
	// Done is closed when Run has returned. The screen then closes itself.
	Done() <-chan struct{}
}

// DefaultMaxLots is the largest position in one contract when the trader does
// not set a limit.
const DefaultMaxLots = 20

// Config is what the engine works with. The engine does not close any of it.
type Config struct {
	// Gateway is the server. When it is a trade.ModeSetter as well, the trader can
	// switch the server between live and sandbox.
	Gateway trade.Gateway
	Feed    stream.Session
	Store   store.Store
	// Log receives everything worth keeping, and never the API key. Nil discards
	// it.
	Log *slog.Logger
	// Start is what to open.
	Start Start
	// MaxLots limits the position in one contract. Zero means DefaultMaxLots.
	MaxLots int
	// HideChart starts without a chart. No history is read until it is shown.
	HideChart bool
	// Signals ends the engine without questions, like SIGTERM. Nil makes the
	// engine listen to the operating system itself: SIGTERM, an interrupt, and a
	// closed window. Tests that run in a testing/synctest bubble must set it.
	Signals <-chan os.Signal

	// coinLimits allows limit entries in a coin. Only the tests of this package set it, see
	// entryLimit.
	coinLimits bool
}

// Start is what the command line asked for. Every field may be left at its zero
// value; the saved settings, and then the defaults, are used instead.
type Start struct {
	// Symbol and Exchange are read the way Choose reads them.
	Symbol   string
	Exchange string
	Expiry   market.Date
	Lots     int
	Product  market.Product
	// Protection replaces the saved stop, target and trail. Nil keeps them.
	Protection *market.Protection
}

// ---------------------------------------------------------------------------
// Commands
// ---------------------------------------------------------------------------

// Command is something the trader asked for. The types below are all there are.
//
// One key press is one command, and one command leads to at most one entry. The
// screen decides whether a key press counts, following "Keyboard safety" in the
// design; the engine decides whether it may become an order. Everything that is
// refused appears in Snapshot.Messages with the reason.
type Command interface{ command() }

type (
	// TurnOn turns scalping on. Setup is the Setup.Number that was on screen when
	// the trader confirmed. The engine refuses when anything in the setup, or the
	// mode, has changed since, and while Activation.Blocked is not empty.
	TurnOn struct{ Setup uint64 }

	// TurnOff turns scalping off and discards every press still waiting. It
	// always works. Reason is OffByTrader, OffFocusLost or OffHeldKey.
	TurnOff struct{ Reason OffReason }

	// PressEntry is an arrow key while scalping is on: buy or sell one contract, at the
	// market or with a limit, see SetEntryCap. Against a position it sells at most what is
	// held, always at the market.
	//
	// The order is for what the trader saw: the engine refuses when Setup is not
	// the current Setup.Number or Contract is not in that setup.
	PressEntry struct {
		Setup    uint64
		Contract market.Ref
		Side     trade.Side
		// ShownPrice is the last price on screen at the press, or zero.
		ShownPrice decimal.Decimal
		// PressedAt is when the key arrived. Set it with time.Now, before any work.
		PressedAt time.Time
	}

	// ClosePosition closes a whole position. It works with scalping on or off. For
	// a position opened elsewhere the engine asks first.
	//
	// Mode, here and in the other commands about one position, is that of the
	// position on screen. The same contract can be open in both modes, so the engine
	// refuses when the server is in the other one by now. Unknown is not checked.
	ClosePosition struct {
		Key       market.Key
		Mode      trade.Mode
		PressedAt time.Time
	}

	// HalvePosition closes half the lots, rounded down.
	HalvePosition struct {
		Key       market.Key
		Mode      trade.Mode
		PressedAt time.Time
	}

	// ReversePosition closes the position and then enters the other way. It is an
	// entry, so it is refused while scalping is off.
	ReversePosition struct {
		Key        market.Key
		ShownPrice decimal.Decimal
		PressedAt  time.Time
	}

	// CloseAll closes every position opened here in one mode, one by one.
	CloseAll struct {
		Mode      trade.Mode
		PressedAt time.Time
	}

	// CancelAll cancels every working order placed here in one mode, one by one. The
	// engine asks before it cancels a stop held by the broker.
	CancelAll struct {
		Mode      trade.Mode
		PressedAt time.Time
	}

	// NextPosition selects the next position in Snapshot.Positions.
	NextPosition struct{}

	// MoveStrike moves the strike, up when Steps is above zero.
	MoveStrike struct{ Steps int }

	// ChooseRight chooses the call or the put, for the chart. It never trades.
	ChooseRight struct{ Right market.Right }

	// ChangeLots adds to the number of lots, or takes away. The result stays
	// between 1 and the limit.
	ChangeLots struct{ By int }

	// SetProtection sets the stop, target and trail of one open position, or the
	// standard ones for new entries when Key is the zero Key.
	SetProtection struct {
		Key        market.Key
		Mode       trade.Mode
		Protection market.Protection
	}

	// SetEntryCap makes new entries limit orders that are at most this much worse than
	// the best price on the other side of the book, or market orders when Cap is the zero
	// Offset. It is one choice for every symbol. The engine refuses while scalping is on.
	SetEntryCap struct{ Cap market.Offset }

	// SetLimit sets the loss limit of the day in one mode, or lowers it. It works with
	// scalping on too. Currency is the one the trader saw beside the amount. LockNow says
	// that the trader knows that this much is lost already, which ends the entries of the
	// day at once; without it such an amount is refused. So is one above the limit there is.
	SetLimit struct {
		Mode     trade.Mode
		Amount   decimal.Decimal
		Currency string
		LockNow  bool
	}

	// RaiseLimit raises the loss limit, which only works while scalping is off. With Wait 0
	// it begins a wait, see Limit.Raising. After that the same amount is sent again with
	// the number of the wait. DropRaise ends the wait.
	RaiseLimit struct {
		Mode   trade.Mode
		Amount decimal.Decimal
		Wait   uint64
	}
	DropRaise struct{}

	// RemoveLimit ends the loss limit: at once when nothing was traded here today, and
	// else when the next day begins.
	RemoveLimit struct{ Mode trade.Mode }

	// Choose opens another symbol. An exact symbol of the exchange opens as a
	// single instrument. Otherwise Symbol is taken as the name of an underlying,
	// and its options open when the server returns expiries for it. Expiry may be
	// zero for the nearest.
	Choose struct {
		Symbol   string
		Exchange string
		Expiry   market.Date
	}

	// Search looks for symbols. The answer appears in Snapshot.Search. The screen
	// waits for a short pause in typing before it sends one.
	Search struct{ Text string }

	// NextExpiry, NextProduct and NextInterval go to the next one, going round.
	NextExpiry   struct{}
	NextProduct  struct{}
	NextInterval struct{}

	// ShowChart says whether the chart is on screen. While it is not, no history
	// is read.
	ShowChart struct{ On bool }

	// SwitchMode asks the server for the other mode, once. To is the one the trader
	// has just confirmed. The engine refuses when that is not the other mode any
	// more, and while Switch.Blocked is not empty.
	SwitchMode struct{ To trade.Mode }

	// Reply answers a question in Snapshot.Questions. It is ignored when that
	// question is no longer there. The answer must be one of its choices.
	Reply struct {
		Question uint64
		Answer   Answer
	}

	// Report adds something the screen has to say to Snapshot.Messages and the
	// log, such as "too fast or held: 3 presses ignored".
	Report struct{ Text string }

	// Quit starts to end the program. With a protected position open the engine
	// asks what to do with it first. Done is closed when it is over.
	Quit struct{}
)

func (TurnOn) command()          {}
func (TurnOff) command()         {}
func (PressEntry) command()      {}
func (ClosePosition) command()   {}
func (HalvePosition) command()   {}
func (ReversePosition) command() {}
func (CloseAll) command()        {}
func (CancelAll) command()       {}
func (NextPosition) command()    {}
func (MoveStrike) command()      {}
func (ChooseRight) command()     {}
func (ChangeLots) command()      {}
func (SetProtection) command()   {}
func (SetEntryCap) command()     {}
func (SetLimit) command()        {}
func (RaiseLimit) command()      {}
func (DropRaise) command()       {}
func (RemoveLimit) command()     {}
func (Choose) command()          {}
func (Search) command()          {}
func (NextExpiry) command()      {}
func (NextProduct) command()     {}
func (NextInterval) command()    {}
func (ShowChart) command()       {}
func (SwitchMode) command()      {}
func (Reply) command()           {}
func (Report) command()          {}
func (Quit) command()            {}

// ---------------------------------------------------------------------------
// Snapshot
// ---------------------------------------------------------------------------

// Snapshot is the complete state at one moment. It is immutable: the engine
// never changes one it has handed out, and nobody else may change it or
// anything it points to. The slices are never shared with a later snapshot that
// differs.
//
// A new one is published after every command and after every change of an order,
// a position, an alarm or a question, otherwise at most 20 times a second, and
// always at least once a second. When At is more than 3 seconds old the engine
// is not working, and the screen must say that stops may not be either.
//
// As everywhere, a zero price means "not known". The screen must show that as
// unknown and never as 0.
type Snapshot struct {
	At time.Time

	// Broker is the broker's name as the server returns it.
	Broker string
	// Mode is live, sandbox or not known, and ModeAt when that was last read. It is
	// not known before the first read and while Switch.Running is true.
	Mode   trade.Mode
	ModeAt time.Time
	// Switch says whether the trader can change the mode, and how far a change is.
	Switch Switch
	// HeldBy is the other terminal that trades this account. While it is not nil,
	// this one only watches: no orders and no stops.
	HeldBy *store.Holder
	// HolderEnded is true when that terminal has ended. This one still only watches,
	// so nothing runs the stops.
	HolderEnded bool

	Activation Activation
	Feed       Feed
	Setup      Setup
	// Ladder is nil when a single symbol is open.
	Ladder *Ladder
	// Standard is the protection given to new entries.
	Standard market.Protection
	// EntryCap is how far the limit of a new entry may be from the best price. Entries
	// are market orders when it is not set. EntryCapUnread is true when that is so only
	// because the saved cap could not be read, until the trader has chosen again.
	EntryCap       market.Offset
	EntryCapUnread bool

	// Positions lists every open position of the account in the current mode,
	// those opened here first, and those with a frozen stop in the other mode
	// last. A position stays in the list until it is believed closed.
	Positions []Position
	// Selected is the position that x, h and r act on. It is the zero Key when
	// there is none.
	Selected market.Key
	// Day is the profit and loss of the day by currency. Amounts in currencies
	// that are not known are left out, and DayPartial is then true.
	Day        []Money
	DayPartial bool
	// Limit is the loss limit of the day in the mode the server is in.
	Limit Limit

	// Orders lists the orders of this session, the newest last. Those of the other
	// mode are left out once they have ended, unless they landed there by mistake.
	Orders []Order
	// Alarms lists what needs attention now, the most serious first.
	Alarms []Alarm
	// Questions lists what waits for an answer. Show the first one.
	Questions []Question
	// Messages lists recent short messages, the newest last.
	Messages []Message

	// Chart is nil while the chart is hidden or nothing is open.
	Chart  *Chart
	Search SearchState
}

// Position returns the position with this key.
func (s *Snapshot) Position(key market.Key) (position Position, ok bool) {
	for _, p := range s.Positions {
		if p.Key == key {
			return p, true
		}
	}
	return Position{}, false
}

// LimitState is how far the loss limit of the day is used.
type LimitState uint8

// The states.
const (
	LimitOff        LimitState = iota // none is set, or it is not known
	LimitCounting                     // it works, and is far away
	LimitNear                         // 80% is used
	LimitChecking                     // it looks reached: no entry is sent until that is certain
	LimitLocked                       // reached: no entry is sent before Until
	LimitNotWorking                   // the loss is not known at the moment, see NoPrice
)

// Limit is the loss limit of the day. It is about what was bought and sold in this program,
// and not about the account.
type Limit struct {
	State LimitState
	// Unset is why no limit can be set or changed now, or "" when one can.
	Unset  string
	Amount decimal.Decimal
	// Currency is that of the amount, or of the contract on screen while there is none.
	Currency string
	// Loss is what was lost today in this currency, below zero for a profit. It is not
	// Valid when it is not known. Approximate means that a price in it is no fill price or
	// not current.
	Loss        decimal.NullDecimal
	Approximate bool
	// NoPrice names an open position without a current price, or is "".
	NoPrice string
	// NotCounted lists what is on screen or was traded today and is in another currency, or
	// has a loss that cannot be told in money.
	NotCounted []market.Ref
	// Clock is the exchange whose day it is, and Until when that day ends. See DayEnd.
	Clock string
	Until time.Time
	// Traded is true when something was traded here today, and Ends when the limit is
	// removed as soon as the next day begins.
	Traded bool
	Ends   bool
	// Raising is the wait before the limit can be raised, or nil.
	Raising *Raising
}

// Raising is the wait that RaiseLimit has begun.
type Raising struct {
	Number  uint64
	To      decimal.Decimal
	ReadyAt time.Time
}

// Switch is about changing the mode of the server with SwitchMode.
type Switch struct {
	// To is the mode a change would lead to, or the one that was asked for while
	// Running. It is unknown while the mode of the server is not certain.
	To trade.Mode
	// Blocked is why the mode cannot be changed now, or "" when it can.
	Blocked string
	// Leaves is what stays open in the mode that is left.
	Leaves Leaves
	// Resumes is how many stops and closes of the mode To go on when the server is
	// there. They can send an order at once.
	Resumes int

	// Running is true from the request until the server has confirmed its mode.
	// Nothing is sent in that time, and the screen must say neither LIVE nor
	// SANDBOX. Text says what is waited for.
	Running bool
	Since   time.Time
	Text    string

	// Asked counts the SwitchMode commands, also those that were refused. Result is
	// what the trader has to know about the newest one when it is over, or "" when
	// the server did what was asked.
	Asked  uint64
	Result string
}

// Leaves is what stays open in a mode when the server leaves it, as far as this
// program knows. It does not know open orders and standing orders of others.
type Leaves struct {
	// Known is false when the positions were not read lately. The numbers are then
	// old and must not be shown.
	Known     bool
	Positions int
	Orders    int // placed here and still open, with stops at the broker
	Unsure    int // placed here, and nobody knows what became of them
	Stops     int // run by this program: they wait until the server is back
}

// Activation says whether keyboard scalping is on.
type Activation struct {
	// On is true while the arrows and r send orders.
	On bool
	// Blocked is why scalping cannot be turned on now, or "" when it can.
	Blocked string
	// Off is why it is off, and OffText the same in words for the screen. Both
	// are empty while it is on.
	Off       OffReason
	OffText   string
	ChangedAt time.Time
}

// OffReason is why scalping is off.
type OffReason string

// The reasons.
const (
	OffAtStart       OffReason = "start"
	OffByTrader      OffReason = "trader"
	OffModeChanged   OffReason = "mode_changed"
	OffFeedLost      OffReason = "feed_lost"
	OffServerLost    OffReason = "server_lost"
	OffFocusLost     OffReason = "focus_lost"
	OffHeldKey       OffReason = "held_key" // it repeats in another way than was measured
	OffQueued        OffReason = "queued_for_approval"
	OffWrongMode     OffReason = "wrong_mode"
	OffSymbolChanged OffReason = "symbol_changed" // not a strike, an expiry, or call and put
	OffLotChanged    OffReason = "lot_changed"    // the server has a new lot size for a contract on screen
	OffQuitting      OffReason = "quitting"
	OffFault         OffReason = "fault" // part of the program failed
	OffLossLimit     OffReason = "loss_limit"
)

// Feed is the state of the live connection.
type Feed struct {
	Status stream.Status
	Since  time.Time
	// Text says what is wrong, or "".
	Text string
	// FromQuotes is true while at least one open or traded contract gets its
	// price from REST quotes, because the connection does not deliver it.
	FromQuotes bool
}

// PriceSource is where a price came from.
type PriceSource uint8

// The sources.
const (
	PriceNone   PriceSource = iota
	PriceStream             // the live connection
	PriceQuote              // a REST quote, once a second at best
)

// Price is what is known about the price of one instrument.
type Price struct {
	Last decimal.Decimal
	Bid  decimal.Decimal
	Ask  decimal.Decimal
	// At is when the last usable price arrived, by this computer's clock. The
	// zero time means never.
	At     time.Time
	Source PriceSource
	// Stale is true when no usable price has arrived for 5 seconds while the
	// market is open or its hours are not known. Show the age, which is
	// Snapshot.At less At.
	Stale bool
}

// SetupKind is what is open on screen.
type SetupKind uint8

// The kinds of setup.
const (
	SetupNone    SetupKind = iota // nothing yet: show the search
	SetupOptions                  // Panels holds the call and then the put
	SetupSingle                   // Panels holds the one instrument
)

// Setup is what the next key press would trade.
type Setup struct {
	// Number changes whenever anything a key press depends on does: a contract,
	// the product, the lots, the cap of the entries, the mode or the broker. Send back the one that was
	// on screen.
	Number uint64
	Kind   SetupKind
	// Name is the name of the underlying, or the symbol itself for a single
	// instrument.
	Name     string
	Exchange string
	Expiry   market.Date // zero without one
	Product  market.Product
	Lots     int
	Panels   []Panel
	Market   market.MarketState
	// Loading is true while the contracts are being read.
	Loading bool
	// Problem is why nothing could be opened, or "", and Advice what to do about it.
	Problem string
	Advice  string
}

// Panel is one contract that can be traded with two arrow keys.
type Panel struct {
	// Instrument has an empty Symbol when no such contract exists.
	Instrument market.Instrument
	// Quantity is what one press sends, or zero when that cannot be worked out.
	Quantity decimal.Decimal
	Price    Price
	// Bids and Asks are the order book, the best price first. They are empty when
	// not known.
	Bids []trade.Level
	Asks []trade.Level
	// BuyLimit and SellLimit are the limits that the next entries would have. One is
	// zero while Snapshot.EntryCap is set and the price it comes from is not known, or
	// not current: such an entry is refused.
	BuyLimit  decimal.Decimal
	SellLimit decimal.Decimal
	// NoLimits is true for a contract in which limit entries are not possible: all are
	// refused while Snapshot.EntryCap is set.
	NoLimits bool
	// BuyCloses and SellCloses are true when that arrow is against what is open here, or
	// against what an open order may have filled by now. Then it opens nothing: it closes
	// or reduces, at the market.
	BuyCloses  bool
	SellCloses bool
	// Blocked is why entries in this contract are refused at the moment, or "".
	// Exits still work.
	Blocked string
}

// Ladder is the list of strikes around the chosen one.
type Ladder struct {
	// Reference is the instrument that decides which strike is at the money.
	Reference      market.Instrument
	ReferencePrice Price
	Expiries       []market.Date
	Rows           []LadderRow // by strike, lowest first
	Strike         decimal.Decimal
	// FromMoney is how many strikes the chosen one is above the money, or below
	// it when negative. It is not known when FromMoneyKnown is false. The strike
	// never moves by itself while scalping is on.
	FromMoney      int
	FromMoneyKnown bool
	// Right is the option chosen for the chart.
	Right market.Right
}

// LadderRow is one strike.
type LadderRow struct {
	Strike   decimal.Decimal
	Call     decimal.Decimal // last prices
	Put      decimal.Decimal
	AtMoney  bool
	Selected bool
}

// Money is an amount in one currency, which is "" when it is not known. Amounts
// in different currencies are never added.
type Money struct {
	Currency string
	Amount   decimal.Decimal
}

// PnL is the open profit or loss of a position.
type PnL struct {
	// Points is the price move in the position's favor for a quantity of one.
	Points decimal.NullDecimal
	// Money is not Valid when the contract multiplier or the entry price is not
	// known. Show Points then.
	Money    decimal.NullDecimal
	Currency string
}

// Position is one position of the account.
type Position struct {
	Key        market.Key
	Instrument market.Instrument
	// Product is the one the server reports.
	Product market.Product
	Mode    trade.Mode
	// Quantity is the signed quantity of the account.
	Quantity decimal.Decimal
	// Here is the signed part of it that was opened by this program. When it
	// differs from Quantity, the rest was opened elsewhere, and closing closes
	// all of it.
	Here decimal.Decimal
	// Confirmed is false when the newest read of the position failed or did not
	// report it. Quantity is then the last one known.
	Confirmed bool
	ReadAt    time.Time
	// Entry is the average entry price. Approximate means it is a quote and not a
	// fill.
	Entry       decimal.Decimal
	Approximate bool
	Price       Price
	PnL         PnL
	Stop        Stop
	// Busy says what is going on with the position, such as "closing" or "waiting
	// for the position to update", or "".
	Busy string
}

// StopState is what the stop of a position is doing.
type StopState uint8

// The states.
const (
	// StopNone: no stop, target or trail is set.
	StopNone StopState = iota
	// StopProvisional: working from the last price until the fill price is known.
	StopProvisional
	// StopWorking: checked on every price.
	StopWorking
	// StopNoPrice: there is no usable price, so it cannot work. An alarm is up.
	StopNoPrice
	// StopClosing: the position is being closed, for whatever reason. Busy says it.
	StopClosing
	// StopFrozen: it belongs to the mode the server is not in.
	StopFrozen
	// StopAtBroker: a stop order at the broker is the only stop.
	StopAtBroker
	// StopWatching: another terminal trades this account. This one does nothing.
	StopWatching
	// StopAsking: the price passed it while nobody watched. It does nothing until
	// the trader has answered. An alarm is up.
	StopAsking
)

// Stop is the protection of a position. Each price is zero when it is not set.
type Stop struct {
	State StopState
	// Protection is what the trader asked for.
	Protection market.Protection
	StopPrice  decimal.Decimal
	Target     decimal.Decimal
	// Trail is the distance the stop follows behind, in points. Trailing is true
	// once it has begun to follow.
	Trail    decimal.Decimal
	Trailing bool
	// Note is something to say beside the stop, such as that it uses the last
	// price because there is no bid, or "".
	Note string
}

// OrderState is how far an order of this session is.
type OrderState string

// The states. The words can be shown as they are.
const (
	OrderWaiting   OrderState = "waiting"              // pressed, waits its turn
	OrderSending   OrderState = "sending"              // no reply yet
	OrderWorking   OrderState = "working"              // accepted, not filled
	OrderPartial   OrderState = "partly filled"        // accepted, filled in part
	OrderFilled    OrderState = "filled"               // ended, filled in full
	OrderCancelled OrderState = "cancelled"            // ended, maybe filled in part
	OrderRejected  OrderState = "rejected"             // ended, maybe filled in part
	OrderNotSent   OrderState = "not sent"             // refused or dropped before the server took it
	OrderNothing   OrderState = "nothing to close"     // a close that found no position
	OrderQueued    OrderState = "waiting for approval" // held in OpenAlgo
	OrderUnknown   OrderState = "unknown"              // it may be working or filled
	OrderNotPlaced OrderState = "not placed"           // was unknown, and found not to exist
)

// Order is one order of this session, from the key press on.
type Order struct {
	// ID is the engine's own name for the order.
	ID string
	// OrderID is the server's, or "".
	OrderID    string
	Purpose    store.Purpose
	Instrument market.Instrument
	Product    market.Product
	// Mode is the one the order was meant for, or the one it landed in when the
	// two differ. WrongMode is then true.
	Mode      trade.Mode
	WrongMode bool
	Side      trade.Side
	// Quantity is the quantity sent. For a full close it is the size held before,
	// since the server decides.
	Quantity decimal.Decimal
	// Limit is the worst price of an entry that is a limit order, else zero.
	Limit decimal.Decimal
	State OrderState
	// Filled is not Valid when it is not known.
	Filled decimal.NullDecimal
	// MayGrow is true for a limit entry that was cancelled a moment ago, when only the
	// books say how much of it filled. They can be late, so it can be more than Filled.
	MayGrow      bool
	AveragePrice decimal.Decimal
	// ShownPrice is the price on screen at the press, and Slippage how much worse
	// than that the fill was. It is negative when the fill was better.
	ShownPrice decimal.Decimal
	Slippage   decimal.NullDecimal
	// PressedAt is when the key was pressed or the stop was reached.
	PressedAt time.Time
	// Latency is the time from then to acceptance, or zero before it.
	Latency time.Duration
	// Reason is why it was rejected, not sent or not placed.
	Reason string
}

// Reach says how far a limit order can fill, such as "up to 114.60" for a buy. It is empty
// for a market order.
func (o Order) Reach() string {
	switch {
	case !o.Limit.IsPositive():
		return ""
	case o.Side == trade.Sell:
		return "down to " + o.Instrument.FormatPrice(o.Limit)
	}
	return "up to " + o.Instrument.FormatPrice(o.Limit)
}

// AlarmKind says what an alarm is about.
type AlarmKind string

// The kinds of alarm.
const (
	AlarmNoPrice       AlarmKind = "stops_not_working"    // no usable price for an open position
	AlarmExitFailed    AlarmKind = "exit_failed"          // a close was tried and the position is open
	AlarmExitUnknown   AlarmKind = "exit_unknown"         // no answer to a close, or to the sale of a coin
	AlarmExitQueued    AlarmKind = "exit_queued"          // a close waits for approval in OpenAlgo
	AlarmNotCancelled  AlarmKind = "cancel_not_confirmed" // nothing more is sent until it is
	AlarmPositionLate  AlarmKind = "position_not_updated" // the book still shows the size before an order
	AlarmWrongMode     AlarmKind = "wrong_mode"           // an order landed in the other mode
	AlarmModeChanged   AlarmKind = "mode_changed"         // stops of the other mode are frozen
	AlarmNotReported   AlarmKind = "position_not_reported"
	AlarmNoStop        AlarmKind = "no_stop"         // a position that may be ours has no stop
	AlarmPastStop      AlarmKind = "past_stop"       // a stop was passed unwatched and waits for an answer
	AlarmStateNotSaved AlarmKind = "state_not_saved" // the disk refuses, or the saved state is damaged
	AlarmFault         AlarmKind = "fault"           // part of the program failed
	AlarmNobodyTrades  AlarmKind = "nobody_trades"   // the terminal that this one watches has ended
	AlarmLossLimit     AlarmKind = "loss_limit"      // it is reached, and something is still open
)

// Alarm is something wrong that the trader must know about. It stays until the
// cause is gone. It cannot be dismissed.
type Alarm struct {
	Kind AlarmKind
	// Key is the position it is about, or the zero Key.
	Key market.Key
	// FullScreen alarms cover the screen until the trader has seen them, and then
	// stay in view. Keys that close positions work all the time.
	FullScreen bool
	Title      string
	// Text says what happened and what the trader can do.
	Text  string
	Since time.Time
}

// QuestionKind says what a question is about.
type QuestionKind string

// The kinds of question.
const (
	// AskPastStop: the price passed the stop while the program was not running or
	// the computer slept. Close the position now, or keep it and its stop? The
	// stop does not fire until this is answered.
	AskPastStop QuestionKind = "past_stop"
	// AskSamePosition: the average price of a position changed while nobody here
	// watched. Is it still the one the stop was set for, or was that one closed and
	// another opened? The stop stays as it is until this is answered, and while its
	// level is passed it waits.
	AskSamePosition QuestionKind = "same_position"
	// AskNotReported: the server stopped reporting a position. Drop its stop?
	AskNotReported QuestionKind = "not_reported"
	// AskCloseElsewhere: close a position that was not opened here?
	AskCloseElsewhere QuestionKind = "close_elsewhere"
	// AskCancelBrokerStop: cancel the stop order at the broker?
	AskCancelBrokerStop QuestionKind = "cancel_broker_stop"
	// AskEndWait: an order has an unknown outcome, or waits for approval. Stop
	// waiting for it?
	AskEndWait QuestionKind = "end_wait"
	// AskQuit: what to do with the open protected positions before quitting. Asked
	// once per position.
	AskQuit QuestionKind = "quit"
)

// Answer is a choice in a question.
type Answer string

// The answers.
const (
	AnswerYes        Answer = "yes"
	AnswerNo         Answer = "no"
	AnswerClose      Answer = "close"       // close the position
	AnswerKeep       Answer = "keep"        // keep the position and its stop
	AnswerNew        Answer = "new"         // it is another position: work out its stop again
	AnswerBrokerStop Answer = "broker_stop" // leave a stop order at the broker
	AnswerLeave      Answer = "leave"       // leave the position without a stop
	AnswerStay       Answer = "stay"        // do not quit
)

// Question is something only the trader can decide. The engine carries on with
// everything else while it waits, and withdraws the question when it no longer
// matters.
type Question struct {
	ID   uint64
	Kind QuestionKind
	Key  market.Key // the position it is about, or the zero Key
	// Mode is the one of that position. The same contract can be open in both, so the
	// question ends with the mode.
	Mode trade.Mode
	// Title and Text are ready to show.
	Title   string
	Text    string
	Choices []Choice
	// Enter is the answer the Enter key gives. It is "" when the trader did not
	// start this question, so that an Enter meant for something else decides
	// nothing: a choice must then be selected first.
	Enter Answer
	// Esc is the answer the Esc key gives while scalping is off. It never changes
	// anything. While scalping is on, Esc only turns it off. It is "" when every
	// answer changes something: Esc then answers nothing and the question stays.
	Esc     Answer
	AskedAt time.Time
}

// Choice is one answer to a question, with the words for it.
type Choice struct {
	Answer Answer
	Label  string
}

// Message is a short line for the trader.
type Message struct {
	At   time.Time
	Text string
	// Warning is true when something was refused or went wrong.
	Warning bool
}

// Chart is the chart of one instrument.
type Chart struct {
	Instrument market.Instrument
	Interval   market.Interval
	// Intervals lists those that can be chosen. They are all shorter than a day.
	Intervals []market.Interval
	Series    chart.Series
}

// SearchState is the answer to the newest search.
type SearchState struct {
	Text string
	// Busy is true while the server is being asked.
	Busy    bool
	Problem string // why it failed, or ""
	Results []SearchResult
	// Recent lists what was opened before, the newest first, for the keys 1 to 9.
	// It does not depend on Text.
	Recent []store.Choice
}

// SearchResult is one thing that can be opened. Open it with Choose.
type SearchResult struct {
	Symbol   string
	Exchange string
	// Options is true when Symbol is the name of an underlying with options.
	Options bool
	// Instrument is set when Options is false.
	Instrument market.Instrument
	// Match says how exact it is. Only an exact one may be opened by Enter without
	// having been selected.
	Match market.Match
}
