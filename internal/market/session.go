package market

import (
	"strconv"
	"time"

	"github.com/shopspring/decimal"
)

// Session is one period an exchange is open, as the server reports it.
type Session struct {
	Exchange string
	// Open is the first moment of the session and Close the first moment after
	// it. They may be on different dates.
	Open, Close time.Time
}

// MarketState says whether a market is open. Its zero value is MarketUnknown.
type MarketState uint8

// The market states.
const (
	MarketUnknown MarketState = iota
	MarketOpen
	MarketClosed
)

// StateAt says whether an exchange is open at a moment, from the sessions the
// server reported for the dates around it. An exchange the server did not list
// is MarketUnknown: the server leaves out exchanges it has no hours for as well
// as those with a holiday.
func StateAt(sessions []Session, exchange string, at time.Time) MarketState {
	if Lookup(exchange).AlwaysOpen {
		return MarketOpen
	}
	state := MarketUnknown
	for _, s := range sessions {
		if s.Exchange != exchange {
			continue
		}
		if !at.Before(s.Open) && at.Before(s.Close) {
			return MarketOpen
		}
		state = MarketClosed
	}
	return state
}

// Interval is a chart interval in the server's spelling, such as "5m" or "D".
type Interval struct {
	Code string
	// Length is how long one candle lasts. It is 0 for a day and longer, whose
	// candles follow the calendar and not the clock.
	Length time.Duration
}

// Intraday reports whether a candle is shorter than a day. Only these can take
// live prices: servers stamp daily candles in different ways, so a live price
// cannot be placed in one safely.
func (i Interval) Intraday() bool { return i.Length > 0 }

// ParseInterval reads an interval code. ok is false for one it does not know, and for
// hours, minutes or seconds that make a day or more: those codes are D and longer.
func ParseInterval(code string) (interval Interval, ok bool) {
	switch code {
	case "D", "W", "M", "Q", "Y":
		return Interval{Code: code}, true
	case "":
		return Interval{}, false
	}
	units := map[byte]time.Duration{'s': time.Second, 'm': time.Minute, 'h': time.Hour}
	last := len(code) - 1
	unit, known := units[code[last]]
	count, err := strconv.ParseUint(code[:last], 10, 16)
	length := time.Duration(count) * unit // fits, since the count has 16 bits
	if !known || err != nil || count == 0 || length >= 24*time.Hour {
		return Interval{}, false
	}
	return Interval{Code: code, Length: length}, true
}

// Candle is one bar of price history.
type Candle struct {
	// Start is the moment the candle opens.
	Start                  time.Time
	Open, High, Low, Close decimal.Decimal
	// Volume is not Valid when the server did not report it. Unknown volume is
	// shown as unknown, never as 0.
	Volume decimal.NullDecimal
}
