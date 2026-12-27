package market

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Date is a calendar date with no time and no time zone. It is comparable with
// ==. The zero Date means there is none, or it is not known.
type Date struct {
	Year  int
	Month time.Month
	Day   int
}

// The server's two ways of writing an expiry: 29DEC26 in symbols and option
// chain requests, 29-DEC-26 or 29-DEC-2026 in lists.
var expiryPattern = regexp.MustCompile(`^(\d{2})(-?)([A-Z]{3})(-?)(\d{2}|\d{4})$`)

// ParseExpiry reads an expiry in either of the server's styles, in any letter
// case.
func ParseExpiry(text string) (Date, error) {
	upper := strings.ToUpper(strings.TrimSpace(text))
	m := expiryPattern.FindStringSubmatch(upper)
	if m == nil || m[2] != m[4] || (m[2] == "" && len(m[5]) == 4) {
		return Date{}, fmt.Errorf("%q is not an expiry date: write it like 29DEC26", text)
	}
	layout := "02Jan06"
	if len(m[5]) == 4 {
		layout = "02Jan2006"
	}
	t, err := time.Parse(layout, m[1]+m[3]+m[5])
	if err != nil {
		return Date{}, fmt.Errorf("%q is not a date in the calendar", text)
	}
	return DateOf(t, time.UTC), nil
}

// DateOf returns the date a moment falls on in a time zone. Pass the zone of
// the exchange, not of this computer.
func DateOf(t time.Time, zone *time.Location) Date {
	year, month, day := t.In(zone).Date()
	return Date{Year: year, Month: month, Day: day}
}

// IsZero reports whether there is no date.
func (d Date) IsZero() bool { return d == Date{} }

// Compact writes the date as in symbols and option chain requests: 29DEC26. It
// is empty for the zero Date, as are Dashed and String.
func (d Date) Compact() string { return strings.ToUpper(d.format("02Jan06")) }

// Dashed writes the date as in the server's lists: 29-DEC-26.
func (d Date) Dashed() string { return strings.ToUpper(d.format("02-Jan-06")) }

// String writes the date as in history and timings requests: 2026-12-29.
func (d Date) String() string { return d.format(time.DateOnly) }

func (d Date) format(layout string) string {
	if d.IsZero() {
		return ""
	}
	return d.midnight().Format(layout)
}

func (d Date) midnight() time.Time {
	return time.Date(d.Year, d.Month, d.Day, 0, 0, 0, 0, time.UTC)
}

// End returns the first moment after the date in a time zone.
func (d Date) End(zone *time.Location) time.Time {
	return time.Date(d.Year, d.Month, d.Day+1, 0, 0, 0, 0, zone)
}

// AddDays returns the date n days later, or earlier when n is negative.
func (d Date) AddDays(n int) Date { return DateOf(d.midnight().AddDate(0, 0, n), time.UTC) }

// Before reports whether d is an earlier date than other.
func (d Date) Before(other Date) bool { return d.midnight().Before(other.midnight()) }

// MarshalText writes the date as 2026-12-29, or as nothing for the zero Date.
func (d Date) MarshalText() ([]byte, error) { return []byte(d.String()), nil }

// UnmarshalText reads what MarshalText wrote.
func (d *Date) UnmarshalText(text []byte) error {
	if len(text) == 0 {
		*d = Date{}
		return nil
	}
	t, err := time.Parse(time.DateOnly, string(text))
	if err != nil {
		return err
	}
	*d = DateOf(t, time.UTC)
	return nil
}
