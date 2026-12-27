// Package ticket is the only part of the terminal that sends orders. It checks
// what the trader filled in, shows it for review with its cost and its dangers,
// sends it once, and finds out what became of it.
//
// It may use the server through trade.Tickets, look at the account through
// desk.Desk, and write its journal. It may not import a terminal library, start an
// order by itself, repeat one, or say that an order failed when it is not certain.
//
// The rules, in the order they matter:
//
//  1. Nothing is sent without a Review that was confirmed. One Confirm sends at
//     most one request, or for CancelAll and CloseAll at most one for each order and
//     each position of the review, and no request is ever sent again.
//  2. What is sent is exactly Review.Request. It cannot be changed: to change
//     anything, drop the review and start another.
//  3. A review belongs to one mode of the server. When the mode changes, even back
//     again, the review can no longer be confirmed.
//  4. An answer that is not certain is Unknown, and is looked for in the order
//     book. It is never reported as failed.
//  5. While another window of this computer holds the account, nothing is sent.
package ticket

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// Tickets is what the screen may do. New makes one. No method but Run waits for
// anything, so all of them are safe to call while handling a key, from any
// goroutine.
type Tickets interface {
	// Run does all the work until ctx ends. It first reads the journal and looks
	// for the orders whose outcome was unknown when the program last ended. When
	// ctx ends while a request is on its way, Run waits for its answer, up to the
	// time the request may take, and writes what it knows to the journal. Call it
	// once, in its own goroutine.
	Run(ctx context.Context) error
	// Snapshot returns the newest state. It is never nil.
	Snapshot() *Snapshot
	// Listen is like desk.Desk.Listen.
	Listen() (changed <-chan struct{}, stop func())

	// Check says what is wrong with a request, for a form while it is filled in. It
	// is pure arithmetic on what the desk already knows and sends nothing. The
	// result is empty when it may be reviewed.
	Check(request Request) []Problem
	// Review starts the review of a request and returns its number. It replaces the
	// review that was open. The request is copied. Cost and warnings arrive later,
	// in Snapshot.Review.
	Review(request Request) (id uint64)
	// Accept marks a warning of LevelMustAccept as read. Without that the review
	// cannot be confirmed.
	Accept(id uint64, kind WarningKind)
	// Confirm sends the request of a review, once. It returns nil when the request
	// was handed over, and the review is then gone and a Report has its place. Any
	// error means that nothing was sent; the errors are listed below. A second call
	// for the same review returns ErrGone. It works while an earlier request still
	// has no answer: that can take 35 seconds, and closing a position cannot wait.
	Confirm(id uint64) error
	// Drop ends a review without sending anything.
	Drop(id uint64)
	// Dismiss removes a report from the list. It does nothing while the outcome is
	// not known yet.
	Dismiss(id uint64)
	// Halt makes a CancelAll or a CloseAll send nothing more. id is that of its report. The
	// request that is on its way is not called back, and a position whose orders are being
	// cancelled is still closed.
	Halt(id uint64)

	Switcher
}

// Config is what New needs.
type Config struct {
	Server  trade.Tickets
	Records trade.Records // for the order book, funds and standing orders
	Desk    desk.Desk
	Pace    desk.Pacer
	Journal Journal
	// HeldBy is the other window that trades this account, from store.HeldBy, or
	// nil when this one holds it.
	HeldBy *store.Holder
	Log    *slog.Logger
	// Modes changes the mode of the server, or is nil when that is not offered. The
	// Desk must then be a desk.Switcher.
	Modes trade.ModeSetter
	// Others are the numbers of orders that another program is known to have sent since the
	// journal was written, so none of them is one that is looked for.
	Others map[trade.Mode][]string
}

// Why Confirm refuses. Their texts are for the trader.
var (
	ErrGone        = errors.New("this review has ended")
	ErrTooEarly    = errors.New("read the order first, then press Enter")
	ErrNotReady    = errors.New("the order is still being checked")
	ErrBlocked     = errors.New("this order cannot be sent")
	ErrNotAccepted = errors.New("read the warning and press y first")
	ErrModeChanged = errors.New("OpenAlgo changed its mode, so nothing was sent; review the order again")
	ErrModeUnknown = errors.New("it is not known whether OpenAlgo is in live or sandbox mode, so nothing was sent")
	// ErrModeLost is about a run that began before: nobody can say whether the mode has
	// changed there and back meanwhile.
	ErrModeLost = errors.New("it was not known for a while whether OpenAlgo is in live or sandbox mode, so nothing was sent")
	ErrHeld     = errors.New("another window on this computer trades this account")
	ErrSweeping = errors.New("the last cancel all or close all is not over yet: look at its report first")
)

const (
	// GuardTime is how long Confirm refuses after Review.ChangedAt, so that a key
	// pressed for something else cannot confirm.
	GuardTime = 300 * time.Millisecond
	// SweepGuardTime is the same for CancelAll and CloseAll. Their keys are one shift away
	// from those for a single order or position, so the habit of pressing Enter after those
	// must not confirm it.
	SweepGuardTime = 1500 * time.Millisecond
	// CostTime is how long a review waits for margin and charges. After it, or once
	// they failed, the order can be confirmed and the review says that its cost is
	// not known: getting out of a position must not depend on an estimate.
	CostTime = 3 * time.Second
	// DetailsTime is how long a review waits for the details of its contracts.
	// Without them it is blocked.
	DetailsTime = 10 * time.Second
	// ModeTime is how old desk.Server.ModeAt may be when an order is sent. An older
	// one is ErrModeUnknown, and so is one that lies in the future.
	ModeTime = 5 * time.Second
	// LookEvery and LookFor are how often and how long the order book is searched
	// for an order whose outcome is unknown.
	LookEvery = 2 * time.Second
	LookFor   = 2 * time.Minute
	// NotFoundAfter and NotFoundReads say when an order that got an error reply is
	// believed not to have been placed: so many good reads of the order book over at
	// least this time, all without it. After a request with no reply at all it is
	// searched for the whole of LookFor and stays Unknown.
	NotFoundAfter = 10 * time.Second
	NotFoundReads = 3
	// KeepReports is how many reports the list holds. Unknown ones are never
	// removed to make room.
	KeepReports = 50
)

// Snapshot is the review and the reports at one moment. It never changes.
type Snapshot struct {
	Seq uint64
	// HeldBy is Config.HeldBy. While it is set every review is blocked.
	HeldBy *store.Holder
	// Review is the one on screen, or nil.
	Review *Review
	// Reports has every request sent from this window and those left over from the
	// last time, the newest first.
	Reports []Report
	// JournalProblem is why the journal cannot be written, or "". While that lasts
	// only what takes away an order or a position leaves; the screen must say so, and that
	// an unknown one from before would be forgotten if the program ended now.
	JournalProblem string
	// Switch is the last change of the mode from this window, or nil.
	Switch *ModeSwitch
	// Placed has the number of every order that the server has given one since the start,
	// also when its report is gone. It is for the program that follows this one.
	Placed map[trade.Mode][]string
}

// Waiting reports whether the outcome of any request is still open. While it is
// true, ask before the program ends and set desk.Needs.Closely.
func (s *Snapshot) Waiting() bool {
	for _, r := range s.Reports {
		if !r.State.Ended() {
			return true
		}
	}
	return false
}
