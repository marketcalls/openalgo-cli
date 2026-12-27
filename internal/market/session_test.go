package market

import (
	"testing"
	"time"
	_ "time/tzdata"
)

func TestDayOf(t *testing.T) {
	india := Lookup("NSE").Location
	at := func(zone *time.Location, text string) time.Time {
		t.Helper()
		when, err := time.ParseInLocation("2006-01-02 15:04", text, zone)
		if err != nil {
			t.Fatal(err)
		}
		return when
	}
	session := func(exchange, open, close string) Session {
		return Session{Exchange: exchange, Open: at(india, open), Close: at(india, close)}
	}
	byDay := []Session{session("NSE", "2026-12-24 09:15", "2026-12-24 15:30"), session("NSE", "2026-12-28 09:15", "2026-12-28 15:30")}
	overnight := []Session{
		session("MCX", "2026-12-28 17:00", "2026-12-29 02:00"), session("MCX", "2026-12-29 17:00", "2026-12-30 02:00"),
	}
	double := []Session{session("MCX", "2026-12-28 09:00", "2026-12-28 12:00"), session("MCX", "2026-12-28 17:00", "2026-12-28 23:30")}
	for _, test := range []struct {
		name     string
		sessions []Session
		exchange string
		at       time.Time
		day      string
		until    time.Time
	}{
		{"in a session by day", byDay, "NSE", at(india, "2026-12-28 10:00"), "2026-12-28", at(india, "2026-12-29 00:00")},
		{"after it", byDay, "NSE", at(india, "2026-12-28 20:00"), "2026-12-28", at(india, "2026-12-29 00:00")},
		{"the first moment of a day", byDay, "NSE", at(india, "2026-12-28 00:00"), "2026-12-28", at(india, "2026-12-29 00:00")},
		{"on a holiday", byDay, "NSE", at(india, "2026-12-25 10:00"), "2026-12-25", at(india, "2026-12-26 00:00")},
		{"an exchange with the hours of another", byDay, "NSE_INDEX", at(india, "2026-12-28 10:00"), "2026-12-28", at(india, "2026-12-29 00:00")},
		{"before a session across midnight", overnight, "MCX", at(india, "2026-12-28 10:00"), "2026-12-28", at(india, "2026-12-29 02:00")},
		{"in it, before midnight", overnight, "MCX", at(india, "2026-12-28 23:00"), "2026-12-28", at(india, "2026-12-29 02:00")},
		{"in it, after midnight", overnight, "MCX", at(india, "2026-12-29 00:30"), "2026-12-28", at(india, "2026-12-29 02:00")},
		{"right after it", overnight, "MCX", at(india, "2026-12-29 02:00"), "2026-12-29", at(india, "2026-12-30 02:00")},
		{"between two sessions of a day", double, "MCX", at(india, "2026-12-28 14:00"), "2026-12-28", at(india, "2026-12-29 00:00")},
		{"a market that never closes", nil, "CRYPTO", at(time.UTC, "2026-12-28 23:59"), "2026-12-28", at(time.UTC, "2026-12-29 00:00")},
		{"the same at another place", nil, "CRYPTO", at(india, "2026-12-29 03:00"), "2026-12-28", at(time.UTC, "2026-12-29 00:00")},
		{"no hours known", nil, "NSE", at(india, "2026-12-29 03:00"), "2026-12-29", at(india, "2026-12-30 00:00")},
		{"no zone known", nil, "NEWX", at(india, "2026-12-29 03:00"), "2026-12-28", at(time.UTC, "2026-12-29 00:00")},
	} {
		day, until := DayOf(test.sessions, test.exchange, test.at)
		if day.String() != test.day || !until.Equal(test.until) {
			t.Errorf("%s: %s until %s, want %s until %s", test.name, day, until, test.day, test.until)
		}
	}
}

// A day has 23 or 25 hours when the summer time changes.
func TestDayAfterSummerTimeChanges(t *testing.T) {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 3, 8, 0, 0, 0, 0, zone)
	if end := (Date{2026, 3, 8}).End(zone); end.Sub(start) != 23*time.Hour {
		t.Errorf("the day ends after %s", end.Sub(start))
	}
}
