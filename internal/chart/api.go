// Package chart builds candles from price history and live prices, and draws
// them as text.
//
// It may calculate and return text. It may not do any I/O, start goroutines,
// read a clock, or cause an order: prices from candles never trigger anything.
// It knows nothing about exchanges; its caller passes in the time zone and the
// session open.
package chart

import (
	"time"

	"charm.land/lipgloss/v2"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/shopspring/decimal"
)

// Config sets up a Builder for one instrument and one interval. To change
// either, make a new Builder.
type Config struct {
	// Interval must be an intraday one; see market.Interval.Intraday.
	Interval market.Interval
	// SessionOpen is when the exchange opened today. Candles are aligned to it
	// until there is history to align to. When it is zero they are aligned to
	// midnight in Location.
	SessionOpen time.Time
	// Location is the exchange's time zone.
	Location *time.Location
	// Keep is how many candles to hold, at least one. Older ones are dropped.
	Keep int
}

// Tick is one live price for the chart. Pass only prices from while the market is
// open or its hours are unknown: one from before the open or after the close
// would start a candle that never existed.
type Tick struct {
	// At is the time the price belongs to: the server's when it sent one that is
	// within a minute or two of the time of receipt, else the time of receipt. A
	// time that is far in the future holds up the chart until the next Merge.
	At    time.Time
	Price decimal.Decimal
	// DayVolume is the running total of the day, not the size of one trade.
	DayVolume decimal.NullDecimal
}

// Builder keeps the candles of one instrument and interval up to date. It is not
// safe for concurrent use: the engine calls it from one goroutine, and never on
// the way to an order. NewBuilder makes one.
type Builder interface {
	// Merge takes in a history reply: the first load, and every later refresh. It
	// sorts, removes duplicates, and drops rows with a missing or impossible
	// price. For the period from its first to its last row the server's candles
	// replace the ones here. The current one keeps the highest high, the lowest
	// low and the larger volume of both, and the live close; its open comes from
	// history only when it was opened late.
	//
	// When the newest row is more than two minutes in the future, the server's
	// time zone is wrong. Live prices are then not added, and Notice says so,
	// until a later reply is right. A server that is behind cannot be told from an
	// instrument that has not traded for a while.
	Merge(history []market.Candle, now time.Time)
	// Tick adds one live price to the current candle, or opens the next. A price
	// that belongs to an earlier candle is ignored, as is one that is not above
	// zero. Volume is the difference in DayVolume. When that falls to less than
	// half a new day has begun and counting starts again; a smaller fall is an
	// older frame and is ignored. Volume is unknown for a candle whose beginning
	// was missed, until history gives it.
	Tick(tick Tick)
	// Gap says that live prices were interrupted, so the current candle and the
	// next may be incomplete until history is merged.
	Gap()
	// Series returns the candles as they are now. What it returns never changes
	// afterwards.
	Series() Series
}

// Series is a finished list of candles, ready to draw. It is immutable.
type Series struct {
	Interval market.Interval
	// Candles is in order of time, the newest last. There is one per interval
	// that had trades, so nights and holidays leave no gap.
	Candles []market.Candle
	// Live is true when the last candle is still changing.
	Live bool
	// Notice is something the trader must know about this chart, or "".
	Notice string
}

// LineKind is what a horizontal line marks.
type LineKind uint8

// The kinds of line. Each is drawn with its name and its price, so that they can
// be told apart without color. One too far away to show has an arrow head, ^ or
// v, before its name.
const (
	LineEntry  LineKind = iota // ENT
	LineStop                   // SL
	LineTarget                 // TGT
)

// Line is one price to mark across the chart.
type Line struct {
	Kind  LineKind
	Price decimal.Decimal
}

// Styles holds the colors. The zero Styles draws without any. Rising and falling
// candles have different shapes as well as different colors. Set only colors and
// text attributes: a width, a margin or a border would break the block.
type Styles struct {
	Rising  lipgloss.Style
	Falling lipgloss.Style
	Axis    lipgloss.Style
	Last    lipgloss.Style
	Entry   lipgloss.Style
	Stop    lipgloss.Style
	Target  lipgloss.Style
	Notice  lipgloss.Style
}

// Options says how to draw.
type Options struct {
	// Width and Height are the size of the block in cells, axes included.
	Width  int
	Height int
	// Location is the time zone of the times on the axis: the exchange's.
	Location *time.Location
	// ShowZone writes the name of the time zone at the end of the time axis. Set it
	// when Location is not the zone of this computer.
	ShowZone bool
	// FormatPrice writes the prices on the axis and the lines. Pass
	// market.Instrument.FormatPrice.
	FormatPrice func(decimal.Decimal) string
	// Last is marked LTP on the price axis. Zero marks nothing.
	Last   decimal.Decimal
	Lines  []Line
	Styles Styles
	// ASCII draws with plain ASCII characters only, for a terminal or a font
	// without block and line characters.
	ASCII bool
}
