// Package indicator works out the lines a chart shows over or under its candles.
//
// It is pure arithmetic: no I/O, no clock, no goroutines, and no knowledge of
// exchanges or orders. It uses float64, which is good enough to draw a line and
// not good enough for money, so nothing here may ever become part of an order, a
// trigger or an alert.
package indicator

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Kind names an indicator.
type Kind string

// The indicators. The first three are drawn over the candles, since their values
// are prices. The other two have their own scale and their own pane.
const (
	SMA       Kind = "sma"
	EMA       Kind = "ema"
	Bollinger Kind = "bollinger"
	RSI       Kind = "rsi"
	MACD      Kind = "macd"
)

// Kinds lists every indicator in the order a menu shows them.
func Kinds() []Kind { return []Kind{SMA, EMA, Bollinger, RSI, MACD} }

// OwnPane reports whether the indicator is drawn under the candles on its own
// scale, and not over them.
func (k Kind) OwnPane() bool { return k == RSI || k == MACD }

// Spec is one indicator with its settings. It is comparable, so two equal ones
// are the same indicator.
type Spec struct {
	Kind Kind `json:"kind"`
	// Length is the number of candles. For MACD it is the fast one.
	Length int `json:"length"`
	// Width is the number of standard deviations of the bands. Only Bollinger uses
	// it; it is 0 for the others.
	Width float64 `json:"width,omitempty"`
	// Slow and Signal are the other two lengths of MACD, and 0 for the others.
	Slow   int `json:"slow,omitempty"`
	Signal int `json:"signal,omitempty"`
}

// The limits of a Spec. MaxLength is the most candles any setting may name, so
// that the history a chart loads is always enough for the slowest indicator.
const (
	MaxLength = 200
	MaxWidth  = 10
)

// Default returns an indicator with its usual settings: SMA 20, EMA 9,
// Bollinger 20 and 2, RSI 14, and MACD 12, 26 and 9.
func Default(kind Kind) Spec {
	switch kind {
	case EMA:
		return Spec{Kind: EMA, Length: 9}
	case Bollinger:
		return Spec{Kind: Bollinger, Length: 20, Width: 2}
	case RSI:
		return Spec{Kind: RSI, Length: 14}
	case MACD:
		return Spec{Kind: MACD, Length: 12, Slow: 26, Signal: 9}
	}
	return Spec{Kind: SMA, Length: 20}
}

// Validate says what is wrong with the settings, in words for the trader.
func (s Spec) Validate() error {
	inRange := func(n int) bool { return n >= 1 && n <= MaxLength }
	switch {
	case s.Kind != SMA && s.Kind != EMA && s.Kind != Bollinger && s.Kind != RSI && s.Kind != MACD:
		return fmt.Errorf("there is no indicator called %q", s.Kind)
	case !inRange(s.Length):
		return fmt.Errorf("the length must be from 1 to %d", MaxLength)
	case s.Kind == Bollinger && (math.IsNaN(s.Width) || s.Width <= 0 || s.Width > MaxWidth):
		return fmt.Errorf("the width must be above 0 and at most %d", MaxWidth)
	case s.Kind == MACD && (!inRange(s.Slow) || !inRange(s.Signal)):
		return fmt.Errorf("the lengths must be from 1 to %d", MaxLength)
	case s.Kind == MACD && s.Slow <= s.Length:
		return errors.New("the slow length must be above the fast one")
	}
	return nil
}

// String names the indicator with its settings, such as "SMA 20", "BB 20,2",
// "RSI 14" or "MACD 12,26,9".
func (s Spec) String() string {
	name, settings := strings.ToUpper(string(s.Kind)), strconv.Itoa(s.Length)
	switch s.Kind {
	case Bollinger:
		name = "BB"
		settings += "," + strconv.FormatFloat(s.Width, 'f', -1, 64)
	case MACD:
		settings += fmt.Sprintf(",%d,%d", s.Slow, s.Signal)
	}
	return name + " " + settings
}

// Role is what one line of an indicator stands for, which decides its style.
type Role uint8

const (
	RoleMain      Role = iota // the average, the RSI, the MACD, the middle of the bands
	RoleUpper                 // the upper band
	RoleLower                 // the lower band
	RoleSignal                // the signal line of MACD
	RoleHistogram             // MACD less its signal, drawn as columns around zero
)

// Line is one value for each candle, in the same order. A candle without a value
// has NaN: before the first full window, or when a price in the window is not a
// finite number. Test it with Known.
type Line struct {
	Role   Role
	Values []float64
}

// Known reports whether a value may be drawn or written.
func Known(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }

// Result is a finished indicator. It is immutable.
type Result struct {
	Spec Spec
	// Lines has one line for SMA, EMA and RSI; RoleMain, RoleUpper and RoleLower
	// for Bollinger; and RoleMain, RoleSignal and RoleHistogram for MACD. Every
	// line has the length of the closes.
	Lines []Line
}

// Candle conventions, which Compute follows exactly so that a value here is the one
// the OpenAlgo web chart shows:
//
//   - SMA(n): the sum of the last n closes, added afresh for every candle from the
//     oldest, divided by n. First value at index n-1.
//   - EMA(n): the first value is the SMA of the first n closes, at index n-1; then
//     previous + (close - previous) * 2 / (n + 1).
//   - Bollinger(n, w): the middle is SMA(n). The bands are w times the standard
//     deviation of the whole window (divided by n, not by n-1) above and below.
//   - RSI(n), after Wilder: the first average gain and loss are the plain means of
//     the first n changes, so the first value is at index n; then
//     (previous * (n - 1) + current) / n. When the average loss is 0 the value is
//     100, for a flat window too.
//   - MACD(fast, slow, signal): EMA(fast) - EMA(slow), from index slow-1. The
//     signal is the EMA of that line, seeded with the mean of its first values, from
//     index slow+signal-2. The histogram is the MACD less the signal.
//
// A close that is not finite gives NaN for every window that holds it. EMA, RSI and
// MACD have no value there, and go on after it from the averages they had. One that
// had none yet needs its first closes in a row.
