package ticket

import (
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// Report is what became of a request that was sent.
type Report struct {
	ID uint64
	// Request is what was sent. It is nil for one left over from the last time;
	// Line then says what it was.
	Request Request
	// Line is the request in one line of words, without its mode, such as
	// "BUY 130 NIFTY29DEC2624500CE at 101.50".
	Line  string
	Mode  trade.Mode
	State ReportState
	// Result is the answer, complete once State is not Sending.
	Result trade.OrderResult
	// Legs has one entry for each order of a basket or a split.
	Legs []trade.LegResult
	// Orders has one entry for each order that the request makes: one for Place and
	// Close, as many as Legs for a group, and none for the others.
	Orders []Followed
	// Found lists orders in the order book that look like this one and were not
	// there before it was sent. Another program may have placed them: say "looks
	// like this one".
	Found []string
	// Left is how many orders, standing ones included, are still open on the contract
	// after this request has closed the position in it. They can open a new one. It is
	// 0 while the position is not closed or the books were not read since.
	Left int
	// Lines has one entry for each order of a CancelAll, or for each position that a CloseAll
	// was to close, in the order of the review, and is nil for every other request. State says
	// for the whole: Sending while something is still to be sent or has no answer, Looking
	// while the order book is read after that, Accepted when every line is Good, Partly when
	// some are, and NotSent when none is. What is sent for a line has no report of its own.
	Lines []SweepLine
	// Astray warns that what became of this is not known and that the other account may
	// have it. Text begins with it. It is "" where that cannot be.
	Astray string
	// Text is the outcome in a sentence for the trader.
	Text string
}

// SweepLine is what became of one order of a CancelAll or one position of a CloseAll.
type SweepLine struct {
	// Order is its newest row in the order book, and empty for a CloseAll.
	Order trade.OrderRow
	// Position is the row from before it was closed, and empty for a CancelAll.
	Position trade.Position
	End      SweepEnd
	// Stop is about the stops among the orders of a position that is not closed. For SweepKept
	// all of them still work, for SweepUnknown one may be gone, and otherwise it was cancelled.
	// With SweepSending the close is still tried then, but gets no connection. SweepUnanswered
	// always has it.
	Stop bool
	// Reason says more about End, without a full stop. Private is true when it is a text
	// of the server.
	Reason  string
	Private bool
}

// SweepEnd is how far one line is. The order book decides about it and not the answer
// to the cancel.
type SweepEnd uint8

const (
	// SweepWaiting: its turn has not come.
	SweepWaiting SweepEnd = iota
	// SweepSending: there is no answer yet.
	SweepSending
	// SweepUnanswered: the close of a position whose stop may be gone has left again after it
	// got no connection, and nobody can tell yet whether it has arrived.
	SweepUnanswered
	// SweepChecking: there is an answer, and the order book is being read.
	SweepChecking
	// SweepCancelled: the order book shows it as cancelled.
	SweepCancelled
	// SweepBefore: it had ended before without being filled in full.
	SweepBefore
	// SweepFilled: it was filled in full before it could be cancelled.
	SweepFilled
	// SweepNotSent: no cancel was sent for it, or OpenAlgo refused it.
	SweepNotSent
	// SweepStillOpen: the order book still shows it as open after the answer.
	SweepStillOpen
	// SweepUnknown: nothing is certain. Show it like Unknown.
	SweepUnknown
	// SweepWrongMode: a request was taken in the other mode. Show it like WrongMode.
	SweepWrongMode
	// The others are only for a position.
	// SweepClosed: the order book shows the order that closed it as filled in full.
	SweepClosed
	// SweepLook: it is closed, but an order on it is open or may be.
	SweepLook
	// SweepKept: it was not closed, and it still has the orders that it had.
	SweepKept
	// SweepBare: it is still open, and its orders were cancelled. Show it like an alarm.
	SweepBare
	// SweepQueued: its close waits for approval in OpenAlgo.
	SweepQueued
)

// Good reports whether nothing is left to do about the line. SweepBefore is good for a
// position too: it was closed already.
func (e SweepEnd) Good() bool { return e == SweepCancelled || e == SweepBefore || e == SweepClosed }

// Over reports whether nothing more is found out about the line.
func (e SweepEnd) Over() bool { return e > SweepChecking }

// Followed is one order that was sent and what the order book says about it.
type Followed struct {
	// State is like Report.State, for this order alone.
	State ReportState
	// Row is its newest row in the order book. Its ID is "" while there is none.
	Row trade.OrderRow
}

// ReportState is what is known about a request that was sent.
type ReportState uint8

const (
	// Sending: there is no answer yet.
	Sending ReportState = iota
	// Accepted: the server took it. For an order that is not a fill: the order book
	// says what follows. For a group read Legs.
	Accepted
	// Queued: it waits for approval in OpenAlgo and is not placed. It may be placed
	// at any later time, and cannot be withdrawn from here.
	Queued
	// NotSent: certainly not placed.
	NotSent
	// WrongMode: placed, but in the other mode. It is a real order there. This is an
	// alarm: show it until it is dismissed.
	WrongMode
	// Looking: the outcome is unknown and the order book is being searched.
	Looking
	// Found: unknown, but an order that looks like it is there.
	Found
	// NotFound: it got an error reply, and the order book did not show it in time.
	// It was most probably not placed.
	NotFound
	// Unknown: the search is over and says nothing. Show it until it is dismissed.
	Unknown
	// NothingToClose: a full close found no position.
	NothingToClose
	// Refused: the server took it, and the broker then rejected it, or ended a full
	// close before it had filled. The position is still open. Show it as a warning.
	Refused
	// Partly: one part of a group was placed and the other certainly was not. Legs
	// says which. The account then holds something nobody asked for by itself, so show
	// it as a warning.
	Partly
)

// Ended reports whether this program does nothing more to find out.
func (s ReportState) Ended() bool { return s != Sending && s != Looking }

// Journal keeps the orders that have no certain outcome, so that the next start
// can still look for them. OpenJournal makes one for a file.
type Journal interface {
	// Load returns what was written last. A file that is not there is empty. One
	// that cannot be read is moved aside, and the error says where.
	Load() ([]Entry, error)
	// Save replaces the whole list: first a temporary file, then a rename.
	Save(entries []Entry) error
}

// Entry is one request without a certain outcome. It is written before the
// request leaves, and removed when the outcome is certain.
type Entry struct {
	Mode   trade.Mode `json:"mode"`
	SentAt time.Time  `json:"sent_at"`
	Line   string     `json:"line"` // Report.Line
	// Orders are the orders to look for in the order book. It is empty for a
	// request that makes none there, such as a cancel; then only Line is shown.
	Orders []Sought `json:"orders,omitempty"`
	// Seen lists the ids of similar orders that were there before.
	Seen []string `json:"seen,omitempty"`
	// Blind is true when the order book could not be read before the request, so that
	// Seen may miss some.
	Blind bool `json:"blind,omitempty"`
	// Astray is true when the server was in the other mode before the outcome was known,
	// so that the orders may be in that account.
	Astray bool `json:"astray,omitempty"`
	// Sweep is true for the entry of a whole CancelAll or CloseAll, which is there until it is
	// over. Line then says how far it is.
	Sweep bool `json:"sweep,omitempty"`
}

// Sought is how an order is recognized in the order book. An order with another
// product is recognized too, since some brokers report their own.
type Sought struct {
	market.Ref
	Side    trade.Side     `json:"side"`
	Product market.Product `json:"product"`
	// Quantity is zero for a full close, whose quantity the server decides.
	Quantity decimal.Decimal `json:"quantity"`
}
