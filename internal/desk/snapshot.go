package desk

import (
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/chart"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// Snapshot is everything the desk knows at one moment. It never changes, and
// neither does anything it points to: the next one shares the sections that are
// the same. Read it, never write to its maps and slices.
//
// Values that are not known follow the rule of the whole program: a decimal that
// cannot really be zero is zero, and one that can is a NullDecimal that is not
// Valid. Show both as "--", never as 0.
//
// Every field is either public or private. The private ones are listed in
// Redacted, and a test fails for a field that is in neither list.
type Snapshot struct {
	// Seq grows by one with every snapshot.
	Seq uint64
	At  time.Time

	Server Server
	Feed   Feed
	// Markets says for each exchange on screen whether it is open now. One that is
	// missing is not known.
	Markets map[string]market.MarketState

	// Prices has every instrument in Needs.Prices, Needs.Charts and the chain, once
	// there is anything to say about it.
	Prices map[market.Ref]Price
	Depth  map[market.Ref]Depth
	Charts map[ChartKey]Chart
	// Chain is nil when none is wanted.
	Chain *Chain
	// Instruments has the exact details of everything in Needs.Details and of what
	// is held. One the server does not know is in Unknown instead.
	Instruments map[market.Ref]market.Instrument
	Unknown     map[market.Ref]string // why its details could not be read
	Intervals   Intervals
	Search      Search

	Positions  Positions
	Orders     Orders
	Trades     Trades
	Holdings   Holdings
	Funds      Funds
	GTTs       GTTs
	Strategies Strategies
}

// Reach is whether the server answers.
type Reach uint8

const (
	Starting Reach = iota // nothing has been answered yet
	Up                    // it answers, even if only to say that something failed
	Down                  // OpenAlgo itself has not replied for UnreachableAfter
	Refused               // it refused the API key, or the broker is logged out
)

// Server is the OpenAlgo server and the one broker behind it.
type Server struct {
	Reach Reach
	Since time.Time // when Reach last changed
	// Message is why Reach is Down or Refused, for the trader to read.
	Message string
	Broker  string // as the server spells it, or "" when not known
	// Mode is the newest mode any reply told. It becomes ModeUnknown when Reach is not
	// Up, and when no reply has told it for UnreachableAfter, whatever else the server
	// answers. Nothing may be sent then.
	Mode trade.Mode
	// ModeAt is when the request started whose reply last told the mode. A reply to
	// an older request never changes the mode.
	ModeAt time.Time
	// ModeChanges counts the changes of Mode since the start, from and to unknown
	// included. A review remembers it: if it differs when the trader confirms,
	// nothing is sent.
	ModeChanges uint64
	// Switching is the mode that this program has asked the server for, from just
	// before the request until the server has named its mode after it, and ModeUnknown
	// otherwise. Mode is ModeUnknown meanwhile: say SWITCHING, neither LIVE nor SANDBOX.
	Switching trade.Mode
	// SlowedUntil is set while reads wait because the server said that there were
	// too many. Say so on screen: figures are then older than usual.
	SlowedUntil time.Time
}

// Feed is the price connection.
type Feed struct {
	Status  stream.Status
	Since   time.Time // when Status last changed
	Message string    // the reason for the last failure
	// Silent is true when Status is Connected but no price at all has come for
	// StaleAfter while a market is open. It is then not believed, and prices are read
	// as quotes.
	Silent bool
}

// Read says how old a section is and whether the last try worked. The section
// keeps what it had when a try fails.
type Read struct {
	// At is when the newest good answer arrived, or zero when there was none, and
	// SentAt when its request started: what happened after SentAt may be missing.
	At     time.Time
	SentAt time.Time
	// Busy is true while the first answer is on its way.
	Busy bool
	// Problem is why the last try failed, for the trader to read, or what is wrong
	// with a good answer, such as a position that it does not list any more. It is ""
	// when all is well.
	Problem string
	// Unsupported is true when this server or broker cannot do it at all. It is
	// then not asked again before the mode or the broker changes.
	Unsupported bool
}

// Source is where a price came from.
type Source uint8

const (
	SourceNone Source = iota
	SourceLive        // the price connection
	SourceQuote
)

// Price is what is known about the price of one instrument. Each price is zero
// when it is not known.
type Price struct {
	Last   decimal.Decimal
	Bid    decimal.Decimal
	Ask    decimal.Decimal
	Volume decimal.NullDecimal
	// Open, High, Low and Close are of today and Close is of the session before.
	// They come with a quote and are not live.
	Open  decimal.Decimal
	High  decimal.Decimal
	Low   decimal.Decimal
	Close decimal.Decimal
	// OpenInterest is as old as the last quote or chain.
	OpenInterest decimal.NullDecimal
	InterestAt   time.Time // when that was asked for
	Source       Source
	// At is when Last arrived here, or Bid and Ask when there is no Last, as for some
	// options far from the money. For a price that only came with an option chain it is
	// when that read started, since it can take half a minute.
	At time.Time
	// Stale is true when At is longer ago than StaleAfter, its market is not known to be
	// closed, and the price connection does not work or does not carry this
	// instrument, or has only just begun to: a price from before the instrument came on
	// screen is stale until a tick or a quote confirms it. Show it dimmed, and never as if
	// it were live. A price that is only old because nobody trades is not stale: show its
	// age.
	Stale bool
	// Problem is why there is no live price, or "".
	Problem string
}

// Change returns how far the last price is from the close before, in points and
// in percent. ok is false when one of them is not known.
func (p Price) Change() (points, percent decimal.Decimal, ok bool) {
	if !p.Last.IsPositive() || !p.Close.IsPositive() {
		return decimal.Zero, decimal.Zero, false
	}
	points = p.Last.Sub(p.Close)
	return points, points.Shift(2).DivRound(p.Close, 2), true
}

// Depth is one order book, the best price first on both sides.
type Depth struct {
	Read
	Bids      []trade.Level
	Asks      []trade.Level
	TotalBids decimal.NullDecimal // from the last REST read only
	TotalAsks decimal.NullDecimal
	Source    Source
	Stale     bool
}

// Chart is one chart. For an intraday interval its last candle is live. For a day
// or longer it is history only, and the last candle is as old as the last read.
type Chart struct {
	Read
	Series chart.Series
}

// Intervals lists the chart intervals of the server, from short to long.
type Intervals struct {
	Read
	List []market.Interval
}

// Chain is the option chain on screen.
type Chain struct {
	Read       // of the chain itself, with its Greeks and open interest
	Need       ChainNeed
	Expiry     market.Date   // the one shown; Need.Expiry can be zero
	Expiries   []market.Date // all of them, the nearest first
	Underlying string
	// Reference is the instrument whose price decides what is at the money. Chart
	// this one; never work it out from the name.
	Reference market.Ref
	// AtTheMoney is the strike nearest to the live price of Reference, or zero when
	// it is not known.
	AtTheMoney decimal.Decimal
	// Width is how many strikes on each side of the money the newest read asked for, or 0
	// before the first one. It is less than what is wanted until the wide read is there.
	Width int
	// Names is how the list of all strikes was read, when all are wanted. Listed is how many
	// strikes it has, or 0 without one, and Incomplete says that the server has more, or may
	// have more.
	Names      Read
	Listed     int
	Incomplete bool
	// Rows is sorted by strike, lowest first. Prices are in Snapshot.Prices.
	Rows []ChainRow
}

// ChainRow is one strike. Call and Put are nil when there is no such contract.
type ChainRow struct {
	Strike decimal.Decimal
	Call   *ChainLeg
	Put    *ChainLeg
}

// ChainLeg is one contract. Its instrument has no freeze quantity: name it in
// Needs.Details before a ticket.
type ChainLeg struct {
	Instrument market.Instrument
	Greeks     trade.Greeks
	// Far is true for one that the last read of the chain does not have. It has no Greeks,
	// and its open interest is the one in Snapshot.Prices.
	Far bool
}

// Search is the answer to the newest text.
type Search struct {
	Text    string
	Busy    bool
	Problem string
	// Results has the best match first, at most 50.
	Results []SearchResult
}

// SearchResult is one instrument, or an underlying with options.
type SearchResult struct {
	// Ref is an exact symbol. When Options is true it is the exchange of the
	// options and the bare name of the underlying, which fits ChainNeed.Underlying
	// and nothing else: it has no price and cannot be traded.
	market.Ref
	Options    bool
	Instrument market.Instrument // set when Options is false
	Match      market.Match
}

// Positions is the position book with live prices.
type Positions struct {
	Read
	Mode trade.Mode
	// Rows has open positions first and then those closed today, each in the order
	// of the server. An open one that the server stopped to list stays for a while,
	// with a Problem: some brokers answer a failed read with an empty book.
	Rows []Position
	// Totals has one amount for each known currency, since they cannot be added. It
	// is the profit of the positions, not of the day: say "P&L of positions".
	Totals []Total
	// NotAdded counts the rows in an unknown currency that are open or have a profit.
	// They are in no total.
	// Say so beside the totals.
	NotAdded int
}

// Find returns the row with this key.
func (p Positions) Find(key uint64) (row Position, ok bool) {
	i := slices.IndexFunc(p.Rows, func(row Position) bool { return row.Key == key })
	if i < 0 {
		return Position{}, false
	}
	return p.Rows[i], true
}

// Position is one row.
type Position struct {
	trade.Position // as the server reported it
	// Key names the row from read to read. It says nothing about it and is never
	// shown: the screen keeps it for the selected row, and finds the real one with
	// Positions.Find in the snapshot that is not redacted.
	Key uint64
	// Problem says what is wrong with this row, or "".
	Problem string
	// Instrument has only Ref set until its details are known.
	Instrument market.Instrument
	// Profit is the server's PnL moved on to the live price:
	//
	//	PnL + (live last price - LastPrice) * Quantity * Multiplier
	//
	// It is never worked out from the average price, because the server's figure
	// can hold a realized part and some brokers restate the average. When the live
	// price or the multiplier is missing, or the tick is finer than the two decimals
	// to which the server rounds, it is the server's figure as it is, and Live is
	// false. So it is for a broker that sends a profit without a last price. An open row
	// without an average, or whose profit was worked out from a last price that is
	// missing, has none that can be believed: it is then not Valid.
	Profit decimal.NullDecimal
	Live   bool
}

// Total is one sum of amounts in the same currency.
type Total struct {
	Currency string
	Amount   decimal.Decimal
	// Complete is false when a row had no amount and is missing from the sum. The
	// screen then marks it.
	Complete bool
}

// Orders is the order book, changed at once by order updates that arrive between
// two reads.
type Orders struct {
	Read
	Mode trade.Mode
	Rows []trade.OrderRow
	Keys []uint64 // one for each row; see Position.Key
	// Reasons is why orders were rejected, by the ID of the order. The order book
	// does not say it, only the order updates do.
	Reasons map[string]string
}

// Find returns the row with this key.
func (o Orders) Find(key uint64) (row trade.OrderRow, ok bool) { return find(o.Rows, o.Keys, key) }

func find[T any](rows []T, keys []uint64, key uint64) (row T, ok bool) {
	i := slices.Index(keys, key)
	if i < 0 || i >= len(rows) {
		return row, false
	}
	return rows[i], true
}

// Trades is the trade book.
type Trades struct {
	Read
	Mode trade.Mode
	Rows []trade.TradeRow
}

// Holdings is what is owned outright. Its figures are the server's own and are not
// moved by live prices.
type Holdings struct {
	Read
	Book trade.HoldingBook
}

// Funds is the account's money.
type Funds struct {
	Read
	Funds trade.Funds
}

// GTTs lists the standing orders. Read.Unsupported is true when the broker has
// none.
type GTTs struct {
	Read
	Mode trade.Mode
	Rows []trade.GTT
	Keys []uint64 // one for each row; see Position.Key
}

// Find returns the row with this key.
func (g GTTs) Find(key uint64) (row trade.GTT, ok bool) { return find(g.Rows, g.Keys, key) }

// Strategies lists the strategies, and the runs and events of the selected one.
type Strategies struct {
	Read
	// Rows has a LastPnL only for those in LastModes, so that no sandbox result is
	// taken for money.
	Rows []trade.Strategy
	// LastModes says, for the id of a strategy, where its last finished run traded.
	LastModes map[int64]trade.RunMode
	// Selected is the last Needs.Strategy that was not 0. Runs and Events belong to it.
	Selected int64
	Runs     []trade.StrategyRun
	Events   []trade.StrategyEvent
	RunsRead Read
}
