// Package store keeps on disk what the scalping terminal must still know after
// a crash or a restart: orders that have not ended, the quantity bought here,
// and the stops. It also makes sure that only one terminal on this computer
// trades an account.
//
// It may read and write files in <config>/scalp/ and hold the lock file. It may
// not contact the server or decide anything about an order or a stop. It never
// writes the API key, only a short hash that names the account.
package store

import (
	"errors"
	"fmt"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// Store is the saved state of one account. Its methods are safe to call from
// several goroutines. Open makes one, for the folder "scalp" in config.Dir() and
// the account that AccountID names.
//
// Every file has permissions 0600 and is replaced as a whole: written to a
// temporary file in the same folder, synced, and renamed. After a crash a file
// holds either the old content or the new.
type Store interface {
	// HeldBy returns the terminal that already trades this account, or nil when
	// this one does. When it is not nil, this terminal must not trade or run
	// stops, and every method that writes State returns ErrReadOnly.
	//
	// The lock is one of the operating system, so it goes away with the process
	// that holds it. It covers this computer only.
	HeldBy() *Holder
	// LookAgain returns who holds the account at this moment, for a terminal where
	// HeldBy is not nil. When it returns nil, that terminal has ended and its stops do
	// not run. It changes nothing: this terminal does not take the account over.
	LookAgain() *Holder

	// Load reads the state of one mode. When nothing was saved it returns a State
	// with only Mode set. When the file is there but cannot be read or understood
	// it returns a DamagedError: there may be stops in it, so the trader has to be
	// told. The file stays as it is, and a copy is kept that Save never touches.
	Load(mode trade.Mode) (State, error)
	// Save writes the state of State.Mode and returns when it is on disk, which
	// takes some milliseconds. It sets Version and SavedAt itself. The two modes
	// are separate files, so saving one never touches the other. When it fails,
	// what was saved before is still there. It fails rather than replace a damaged
	// file of which no copy could be kept.
	Save(state State) error

	// Settings reads what the trader chose last. Damaged or missing settings are
	// returned as zero Settings. Only the cap of the entries matters beyond comfort, so
	// CapUnread says when that could not be read.
	Settings() Settings
	// UpdateSettings changes the settings, also while another terminal holds the
	// account. The change is applied to the newest content, so two callers do not
	// undo each other.
	UpdateSettings(change func(*Settings)) error

	// KeyTiming returns the measured timing of a held key in a terminal, named by
	// what the terminal calls itself. ok is false when it was never measured. It
	// is shared by all accounts.
	KeyTiming(terminal string) (timing KeyTiming, ok bool)
	SaveKeyTiming(terminal string, timing KeyTiming) error

	// Close releases the lock. After it, Save fails.
	Close() error
}

// ErrReadOnly is returned for a write while another terminal holds the account.
var ErrReadOnly = errors.New("another terminal is trading this account")

// DamagedError says a state file is there but cannot be read.
type DamagedError struct {
	Path string
	// Copy is where a copy is kept, or "" when there is none: another terminal
	// holds the account, or Err says why it could not be made.
	Copy string
	Err  error
}

func (e *DamagedError) Error() string {
	text := fmt.Sprintf("the saved stops in %s cannot be read: %v", e.Path, e.Err)
	if e.Copy != "" {
		text += "; a copy is kept in " + e.Copy
	}
	return text
}

func (e *DamagedError) Unwrap() error { return e.Err }

// Holder is the terminal that holds an account. Its fields are zero when it did
// not say who it is.
type Holder struct {
	PID       int       `json:"pid"`
	StartedAt time.Time `json:"started_at"`
}

// Version is the format of State written by this program. A file with a higher
// one is a DamagedError: a newer program wrote it.
const Version = 1

// State is everything saved for one account in one mode.
type State struct {
	Version int        `json:"version"`
	Mode    trade.Mode `json:"mode"`
	SavedAt time.Time  `json:"saved_at"`
	// Orders holds every order that has not ended or is not explained yet. An
	// order is saved before it is sent. It is removed when it has ended and its
	// effect on the position is known.
	Orders []Order `json:"orders"`
	// Positions holds every position opened here and every stop, including one set
	// on a position opened elsewhere.
	Positions []Position `json:"positions"`
	// Day is nil when nothing was traded here today and there is no loss limit.
	Day *Day `json:"day,omitempty"`
}

// Day is what was won and lost here on one trading day, and the loss limit on it.
type Day struct {
	Date market.Date `json:"date"`
	// Clock is the exchange whose date it is.
	Clock string     `json:"clock"`
	Rows  []DayRow   `json:"rows,omitempty"`
	Limit *LossLimit `json:"limit,omitempty"`
}

// DayRow is one contract of a Day. What it has won or lost is Cash and Net at the price
// now, times Value.
type DayRow struct {
	Key market.Key `json:"key"`
	// Net is the signed quantity that was opened here and is still open. Orders the
	// position book has not shown yet are in Orders and not in here.
	Net decimal.Decimal `json:"net"`
	// Cash is what was paid and received for it, in points times quantity.
	Cash decimal.Decimal `json:"cash"`
	// Value is the money of one point on a quantity of one, or zero while not known.
	Value    decimal.Decimal `json:"value,omitzero"`
	Currency string          `json:"currency,omitempty"`
	// Mark is the last price, from which the next day counts.
	Mark   decimal.Decimal `json:"mark,omitzero"`
	MarkAt time.Time       `json:"mark_at,omitzero"`
	// Approximate is true when a price in Cash is a quote and not a fill.
	Approximate bool `json:"approximate,omitempty"`
}

// LossLimit is the most the trader wants to lose here in a day.
type LossLimit struct {
	Amount   decimal.Decimal `json:"amount"` // above zero
	Currency string          `json:"currency"`
	// LockedAt is when it was reached on that day, or zero, and Loss the loss by then.
	LockedAt time.Time       `json:"locked_at,omitzero"`
	Loss     decimal.Decimal `json:"loss,omitzero"`
	// Warned is true when the trader was told on that day that most of it is used.
	Warned bool `json:"warned,omitempty"`
	// Ends is true when the limit is over with the day.
	Ends bool `json:"ends,omitempty"`
}

// validate reports a limit that would not limit anything.
func (l *LossLimit) validate() error {
	switch {
	case l == nil:
		return nil
	case !l.Amount.IsPositive():
		return fmt.Errorf("the loss limit in it is %s", l.Amount)
	case l.Currency == "":
		return errors.New("the loss limit in it has no currency")
	}
	return nil
}

// Purpose is why an order was sent.
type Purpose string

// The purposes.
const (
	PurposeEntry      Purpose = "entry"
	PurposeClose      Purpose = "close"       // a full close asked for by the trader
	PurposeStop       Purpose = "stop"        // a full close because the stop was reached
	PurposeTarget     Purpose = "target"      // a full close because the target was reached
	PurposeHalf       Purpose = "half"        // half of the position
	PurposePiece      Purpose = "piece"       // part of a position too large for one order
	PurposeReverse    Purpose = "reverse"     // the full close that starts a reverse
	PurposeReentry    Purpose = "reentry"     // the entry that completes a reverse
	PurposeBrokerStop Purpose = "broker_stop" // a stop left at the broker
)

// Order is one order that may still change a position. After a restart its
// fields say how to find out what became of it:
//
//   - OrderID is set: read its status.
//   - Queued: it waits for approval in OpenAlgo and may be placed at any time.
//   - neither: the outcome is unknown. Look in the order book for an id that is
//     not in SeenIDs, with the same contract, side, product and quantity.
type Order struct {
	// ID is this program's own name for the order, unique in the file.
	ID string `json:"id"`
	market.Ref
	Product market.Product `json:"product"`
	Side    trade.Side     `json:"side"`
	// Quantity is zero for a full close, where the server decides.
	Quantity decimal.Decimal `json:"quantity"`
	// Limit is the worst price of an entry that is a limit order, or zero for one at
	// the market. A limit order rests at the broker until it is cancelled.
	Limit   decimal.Decimal `json:"limit,omitzero"`
	Purpose Purpose         `json:"purpose"`
	SentAt  time.Time       `json:"sent_at"`
	OrderID string          `json:"order_id,omitempty"`
	Queued  bool            `json:"queued,omitempty"`
	// Held is the signed position before the order, from which the expected size
	// after it is worked out. It is not Valid when it was not known.
	Held decimal.NullDecimal `json:"held"`
	// SeenIDs lists the ids of similar orders that were in the order book before
	// this one was sent.
	SeenIDs []string `json:"seen_ids,omitempty"`
	// Blind is true when the order book had not been read by then, so SeenIDs is
	// not complete, and an older order can look just like this one.
	Blind bool `json:"blind,omitempty"`
}

// Position is what this program knows about one position that the server does
// not: how much of it was opened here, and its stop.
type Position struct {
	market.Ref
	// Product is the one to send, from the position row or the entry.
	Product market.Product `json:"product"`
	// Here is the signed quantity opened by this program and not closed yet, from
	// its own fills. For a coin bought outright it is the only record of the
	// holding, since the wallet does not say what was bought here.
	Here decimal.Decimal `json:"here"`
	// Entry is the average entry price, or zero when it is not known.
	Entry decimal.Decimal `json:"entry"`
	// EntryApproximate is true when Entry is a quote and not a fill.
	EntryApproximate bool `json:"entry_approximate,omitempty"`
	// BookAverage is the average price the position book showed, or zero when it
	// showed none. When it shows another one after the next start, the position may
	// be a new one.
	BookAverage decimal.Decimal `json:"book_average,omitzero"`
	Stop        *Stop           `json:"stop,omitempty"`
	// Unclaimed is true when the position has no stop, was not opened here as far
	// as this program can tell, and may still be the work of one of its orders.
	Unclaimed bool `json:"unclaimed,omitempty"`
	// Past lists sizes from before the last orders, which a late position book may
	// still show until PastUntil. They are not to be believed.
	Past      []decimal.Decimal `json:"past,omitempty"`
	PastUntil time.Time         `json:"past_until,omitzero"`
	// OwnUntil is until when an order of this program that has ended can have opened what
	// the position book shows. It is zero when none has ended a moment ago.
	OwnUntil time.Time `json:"own_until,omitzero"`
}

// Stop is the protection of one position. Every price is zero when it is not
// set, and one that is not set does not exist.
type Stop struct {
	// Long is the side of the position the stop belongs to. A stop is never used
	// for a position of the other side.
	Long bool `json:"long"`
	// Protection is what the trader asked for, from which the prices came.
	Protection market.Protection `json:"protection"`
	// Provisional is true until the fill price is known: the prices below were
	// worked out from the last price.
	Provisional bool            `json:"provisional,omitempty"`
	StopPrice   decimal.Decimal `json:"stop_price"`
	TargetPrice decimal.Decimal `json:"target_price"`
	// TrailPoints is how far StopPrice follows behind Best, in points.
	TrailPoints decimal.Decimal `json:"trail_points"`
	// Best is the best price since entry: the highest when long, the lowest when
	// short.
	Best decimal.Decimal `json:"best"`
	// Broker is set while a stop order rests at the broker. It is then the only
	// stop, and the terminal must not run its own beside it.
	Broker *BrokerStop `json:"broker,omitempty"`
}

// BrokerStop is a stop order left at the broker.
type BrokerStop struct {
	OrderID  string          `json:"order_id"`
	Quantity decimal.Decimal `json:"quantity"`
	Trigger  decimal.Decimal `json:"trigger"`
	Limit    decimal.Decimal `json:"limit"` // zero for a stop-market order
	PlacedAt time.Time       `json:"placed_at"`
}

// Settings is what the trader chose last in this account.
type Settings struct {
	Last Choice `json:"last"`
	// Recent lists earlier choices, the newest first, at most nine.
	Recent []Choice `json:"recent"`
	Lots   int      `json:"lots"`
	// Protection is the standard stop, target and trail for new entries.
	Protection market.Protection `json:"protection"`
	// EntryCap is how far the limit of an entry may be from the best price. Entries are
	// market orders when it is not set.
	EntryCap market.Offset `json:"entry_cap"`
	// CapUnread is true when a cap may have been saved, but the file or the cap in it
	// could not be read. EntryCap is not set then. It stays true, also when something else
	// is saved, until whoever takes in the choice of the trader sets it to false.
	CapUnread bool `json:"cap_unread,omitempty"`
	// Interval is the code of the chart interval.
	Interval string `json:"interval"`
}

// Choice is something the trader opened: one contract, or the options of an
// underlying.
type Choice struct {
	// Ref is an exact symbol, or the name of the underlying when Options is true.
	market.Ref
	Options bool `json:"options"`
	// Expiry is the one chosen for Options. When it has passed, the nearest is
	// used.
	Expiry  market.Date    `json:"expiry"`
	Product market.Product `json:"product"`
}

// KeyTiming is how a terminal repeats a held key.
type KeyTiming struct {
	// Delay is the time before the first repeat and Gap the time between repeats.
	Delay      time.Duration `json:"delay_ns"`
	Gap        time.Duration `json:"gap_ns"`
	MeasuredAt time.Time     `json:"measured_at"`
	// Connection is the remote connection it was measured over, or empty.
	Connection string `json:"connection,omitempty"`
}
