package market

import (
	"encoding/json"
	"testing"
	"time"
)

func TestParseExpiry(t *testing.T) {
	want := Date{Year: 2026, Month: time.December, Day: 29}
	for _, text := range []string{"29DEC26", "29dec26", "29-DEC-26", "29-Dec-2026", " 29-DEC-26 "} {
		got, err := ParseExpiry(text)
		if err != nil || got != want {
			t.Errorf("ParseExpiry(%q) = %v, %v, want %v", text, got, err, want)
		}
	}
	for _, text := range []string{"", "29DEC", "2026-12-29", "31FEB26", "00DEC26", "29DEX26", "29/12/26", "9DEC26", "29DEC2026X", "+9DEC26"} {
		if got, err := ParseExpiry(text); err == nil {
			t.Errorf("ParseExpiry(%q) = %v, want an error", text, got)
		}
	}
}

func TestDateFormats(t *testing.T) {
	d := Date{Year: 2026, Month: time.January, Day: 5}
	if got := d.Compact(); got != "05JAN26" {
		t.Errorf("Compact = %q", got)
	}
	if got := d.Dashed(); got != "05-JAN-26" {
		t.Errorf("Dashed = %q", got)
	}
	if got := d.String(); got != "2026-01-05" {
		t.Errorf("String = %q", got)
	}
	if (Date{}).Compact() != "" || (Date{}).Dashed() != "" || (Date{}).String() != "" {
		t.Error("no date must format as nothing")
	}
}

func TestDateArithmetic(t *testing.T) {
	d := Date{Year: 2026, Month: time.December, Day: 31}
	if got := d.AddDays(1); got != (Date{Year: 2027, Month: time.January, Day: 1}) {
		t.Errorf("AddDays(1) = %v", got)
	}
	if got := d.AddDays(-31); got != (Date{Year: 2026, Month: time.November, Day: 30}) {
		t.Errorf("AddDays(-31) = %v", got)
	}
	if !d.Before(d.AddDays(1)) || d.Before(d) || d.AddDays(1).Before(d) {
		t.Error("Before is wrong")
	}
}

// The date is the one on the exchange's calendar, not on this computer's.
func TestDateOf(t *testing.T) {
	at := time.Date(2026, 12, 29, 20, 0, 0, 0, time.UTC)
	if got := DateOf(at, Lookup("NFO").Location); got != (Date{Year: 2026, Month: time.December, Day: 30}) {
		t.Errorf("DateOf in India = %v", got)
	}
	if got := DateOf(at, time.UTC); got != (Date{Year: 2026, Month: time.December, Day: 29}) {
		t.Errorf("DateOf in UTC = %v", got)
	}
}

func TestDateJSON(t *testing.T) {
	type saved struct {
		Expiry Date `json:"expiry"`
	}
	for _, in := range []saved{{}, {Expiry: Date{Year: 2026, Month: time.December, Day: 29}}} {
		data, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		var out saved
		if err := json.Unmarshal(data, &out); err != nil || out != in {
			t.Errorf("round trip of %v gave %v, %v (%s)", in, out, err, data)
		}
	}
	var bad saved
	if json.Unmarshal([]byte(`{"expiry":"29DEC26"}`), &bad) == nil {
		t.Error("a saved date in another form must be refused")
	}
}
