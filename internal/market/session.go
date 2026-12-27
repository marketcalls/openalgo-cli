package market

import (
	"slices"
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
// as those with a holiday. One without hours of its own has those of
// [Exchange.HoursOf].
func StateAt(sessions []Session, exchange string, at time.Time) MarketState {
	if Lookup(exchange).AlwaysOpen {
		return MarketOpen
	}
	listed := listedAs(sessions, exchange)
	state := MarketUnknown
	for _, s := range sessions {
		if s.Exchange != listed {
			continue
		}
		if !at.Before(s.Open) && at.Before(s.Close) {
			return MarketOpen
		}
		state = MarketClosed
	}
	return state
}

// LastOpen returns when the newest session of an exchange began that has begun at
// this moment, or zero when the server reported none.
func LastOpen(sessions []Session, exchange string, at time.Time) (open time.Time) {
	listed := listedAs(sessions, exchange)
	for _, s := range sessions {
		if s.Exchange == listed && !s.Open.After(at) && s.Open.After(open) {
			open = s.Open
		}
	}
	return open
}

// DayOf returns the trading day at an exchange and the moment it ends. That is the date
// there, or while a session is running the date on which that one opened: a session across
// midnight is one day.
func DayOf(sessions []Session, exchange string, at time.Time) (day Date, until time.Time) {
	zone, listed := Lookup(exchange).Location, listedAs(sessions, exchange)
	day = DateOf(at, zone)
	for _, s := range sessions {
		if s.Exchange == listed && !at.Before(s.Open) && at.Before(s.Close) {
			day = DateOf(s.Open, zone)
		}
	}
	until = day.End(zone)
	for _, s := range sessions {
		if s.Exchange == listed && s.Open.Before(until) && until.Before(s.Close) {
			until = s.Close
			break
		}
	}
	return day, until
}

// listedAs returns the exchange whose sessions are those of this one: itself when
// the server lists it, or else the one it has its hours from.
func listedAs(sessions []Session, exchange string) string {
	of := Lookup(exchange).HoursOf
	if of == "" || slices.ContainsFunc(sessions, func(s Session) bool { return s.Exchange == exchange }) {
		return exchange
	}
	return of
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
