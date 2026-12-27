// Package desk keeps everything the terminal shows up to date.
//
// It is the only part of the terminal that reads the server on a timer and the
// only owner of the price connection. It is told what is on screen, reads and
// subscribes that and nothing else, puts live prices into what it read, and
// publishes the whole as a Snapshot that never changes afterwards.
//
// It may not place, change or cancel an order, decide anything about one, write a
// file, or import a terminal library. An answer that failed never empties a
// section: what was known stays, with the reason and its age.
package desk

import (
	"context"
	"log/slog"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// Desk is the account and the market as the rest of the terminal sees them. New
// makes one. No method but Run waits for anything, so all of them are safe to
// call while handling a key, from any goroutine.
type Desk interface {
	// Run does all the work until ctx ends, and then returns nil. Call it once, in
	// its own goroutine. Every goroutine it starts recovers from a panic, logs it
	// and lets the others go on; the section it worked for then says that it
	// failed. The caller closes the feed after Run has returned.
	Run(ctx context.Context) error
	// Snapshot returns the newest state. It is never nil.
	Snapshot() *Snapshot
	// Listen returns a channel that gets a value after there is a new snapshot. It
	// holds one value, so a slow listener misses states in between and never the
	// last one. Each listener has its own. Call stop when done with it.
	//
	// There are at most 10 snapshots a second while prices move, one at once when a
	// mode, a connection or a section changes, and at least one every second.
	Listen() (changed <-chan struct{}, stop func())
	// Watch replaces the list of what is on screen. What is no longer wanted stops
	// being read and subscribed after 2 seconds, so that changing the workspace
	// back and forth costs nothing.
	Watch(needs Needs)
	// Refresh reads these books as soon as the budget allows, and not twice when
	// asked twice. Call it after an order and for the refresh key.
	Refresh(topics Topic)
	// Search looks for instruments. The answer is Snapshot.Search. It sends one
	// request 250 ms after the last call and drops the answer to an older one. A
	// text with fewer than two characters only clears the answer.
	Search(text string)
}

// Config is what New needs.
type Config struct {
	Gateway trade.Gateway
	Records trade.Records
	// Feed is the only price connection. The desk reads all three of its channels
	// without a pause until they are closed.
	Feed stream.Session
	Pace Pacer
	// OnPrice, when set, gets every last price as it arrives, from the price
	// connection and from quotes, before prices are thinned out for the screen. It is
	// never zero or less. It is called from the goroutine that reads the feed: it must
	// return at once and never call the desk.
	OnPrice func(ref market.Ref, last decimal.Decimal, at time.Time)
	Log     *slog.Logger

	// clock is what the clock of the computer shows, and how long the program runs
	// already, which nobody can set back. Nil is the real one: tests replace it.
	clock func() (wall time.Time, running time.Duration)
}

// Topic is a set of books that are read while they are on screen. The position
// book is not one of them: it is always read, since it also tells the mode.
type Topic uint8

const (
	TopicOrders Topic = 1 << iota
	TopicTrades
	TopicHoldings
	TopicFunds
	TopicGTTs
	TopicStrategies
	// TopicPositions is only for Refresh.
	TopicPositions
)

// Has reports whether the set contains all of these.
func (t Topic) Has(topics Topic) bool { return t&topics == topics }

// How often a section is read while it is wanted. The time counts from the end of
// one read to the start of the next, so a slow server is asked less often. Every
// read also waits for the Pacer.
const (
	PositionsEvery = 3 * time.Second
	// PositionsClose is for while Needs.Closely is set. A position read that then
	// takes longer than 2 seconds must not keep an order waiting for the mode: the
	// desk asks trade.Gateway.Mode beside it, which does not need the broker.
	PositionsClose  = time.Second
	OrdersEvery     = 3 * time.Second
	TradesEvery     = 5 * time.Second
	FundsEvery      = 10 * time.Second
	GTTsEvery       = 15 * time.Second
	HoldingsEvery   = 60 * time.Second
	StrategiesEvery = 5 * time.Second
	// HistoryEvery is for each chart, to correct what live prices built.
	HistoryEvery = 30 * time.Second
	// ChainEvery is the least time between two reads of the chain. The real one is
	// this or five times as long as the last read took, whichever is more. Between
	// them the prices of the chain are live and its Greeks are not.
	ChainEvery = 10 * time.Second
	// StaleAfter is how long the price connection may carry nothing at all, while a
	// market is open, before it is no longer believed. Prices are then read as quotes
	// every QuotesEvery, or five times as long as the last read took, whichever is
	// more: at most trade.MaxQuotes in one request, the most important first.
	StaleAfter  = 5 * time.Second
	QuotesEvery = 2 * time.Second
	// QuietEvery is for an instrument without a tick on a connection that works. Most
	// of these have only not traded, and a quote says so. QuietDetails is for those in
	// Needs.Details, which the next key can trade: the server may have stopped sending
	// just this one, and nothing else would show that.
	QuietEvery   = time.Minute
	QuietDetails = 10 * time.Second
	// FullQuotesEvery is for the prices of the day, such as the close before.
	FullQuotesEvery = 5 * time.Minute
	// UnreachableAfter is how long no reply may come before Server.Reach becomes Down.
	// An error of OpenAlgo is a reply, a page of something in front of it is not. It is
	// also how long the mode is believed that a reply told.
	UnreachableAfter = 6 * time.Second
	// KeepCandles is how many candles a chart holds: enough for the longest
	// indicator and a few screens to step back through.
	KeepCandles = 1000
)
