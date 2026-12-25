package wire

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func TestDecodeNumbers(t *testing.T) {
	tests := []struct {
		name, json string
		want       string // "" when the number must be missing
	}{
		{"integer", `{"n":65}`, "65"},
		{"fraction, exactly", `{"n":0.1}`, "0.1"},
		{"exponent", `{"n":1e-07}`, "0.0000001"},
		{"negative", `{"n":-65}`, "-65"},
		{"zero is a real answer", `{"n":0}`, "0"},
		{"text", `{"n":"65.50"}`, "65.5"},
		{"text with spaces", `{"n":" 65 "}`, "65"},
		{"null", `{"n":null}`, ""},
		{"no field", `{}`, ""},
		{"empty text", `{"n":""}`, ""},
		{"words", `{"n":"n/a"}`, ""},
		{"text not a number", `{"n":"nan"}`, ""},
		{"not a number", `{"n":NaN}`, ""},
		{"infinity", `{"n":Infinity}`, ""},
		{"minus infinity", `{"n":-Infinity}`, ""},
		{"yes or no", `{"n":true}`, ""},
		{"object", `{"n":{"a":1}}`, ""},
		{"list", `{"n":[1]}`, ""},
		{"placeholder for no price", `{"n":1.7976931348623157e+308}`, ""},
		{"absurdly small", `{"n":1e-999999999}`, ""},
		{"absurdly large text", `{"n":"1e999999999"}`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got struct {
				N Number `json:"n"`
			}
			if err := Decode([]byte(tt.json), &got); err != nil {
				t.Fatal(err)
			}
			if got.N.Valid != (tt.want != "") {
				t.Fatalf("known is %v, want %v", got.N.Valid, tt.want != "")
			}
			if got.N.Valid && !got.N.Decimal.Equal(decimal.RequireFromString(tt.want)) {
				t.Errorf("got %s, want %s", got.N.Decimal, tt.want)
			}
		})
	}
}

// A price that is missing, zero or negative must never look like a price.
func TestPositive(t *testing.T) {
	for text, want := range map[string]string{`24500.5`: "24500.5", `0`: "0", `-1`: "0", `null`: "0", `"x"`: "0"} {
		var n Number
		if err := Decode([]byte(text), &n); err != nil {
			t.Fatal(err)
		}
		if got := n.Positive(); !got.Equal(decimal.RequireFromString(want)) {
			t.Errorf("Positive of %s is %s, want %s", text, got, want)
		}
	}
}

func TestDecodeText(t *testing.T) {
	tests := []struct{ json, want string }{
		{`"251224000001"`, "251224000001"},
		{`251224000000001234`, "251224000000001234"}, // too large for a float64
		{`" x "`, "x"},
		{`null`, ""},
		{`true`, ""},
		{`{"a":1}`, ""},
		{`[1]`, ""},
	}
	for _, tt := range tests {
		got := Text("before")
		if err := Decode([]byte(tt.json), &got); err != nil {
			t.Fatal(err)
		}
		if string(got) != tt.want {
			t.Errorf("Text of %s is %q, want %q", tt.json, got, tt.want)
		}
	}
}

func TestDecodeReplacesOnlyBareTokens(t *testing.T) {
	var got struct {
		A Text   `json:"a"`
		B Number `json:"b"`
		C []Number
	}
	data := `{"a":"NaN \" Infinity \\","b":NaN,"c":[-Infinity,1,NaN]}`
	if err := Decode([]byte(data), &got); err != nil {
		t.Fatal(err)
	}
	if got.A != `NaN " Infinity \` {
		t.Errorf("a text was changed: %q", got.A)
	}
	if got.B.Valid || len(got.C) != 3 || got.C[0].Valid || !got.C[1].Valid || got.C[2].Valid {
		t.Errorf("got %+v", got)
	}
}

func TestDecodeReportsBrokenJSON(t *testing.T) {
	for _, data := range []string{"", "<html>", `{"a":`, `{"a":NaNa}`} {
		var got map[string]any
		if Decode([]byte(data), &got) == nil {
			t.Errorf("%q was accepted", data)
		}
	}
}

// Messages from the server are shown in a terminal, where control characters
// can do harm.
func TestLine(t *testing.T) {
	tests := map[string]string{
		"plain":                           "plain",
		"  two\n lines\t here ":           "two lines here",
		"\x1b[2Jcleared\x07":              "[2Jcleared",
		"price is \u20b9100":              "price is \u20b9100",
		"turned \u202egnirts":             "turned gnirts",
		"":                                "",
		"bad \xff\xfe bytes":              "bad bytes",
		"zero\x00width\u200bspace \u0085": "zerowidthspace",
	}
	for text, want := range tests {
		if got := Line(text); got != want {
			t.Errorf("Line(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestTime(t *testing.T) {
	want := time.Date(2026, time.December, 24, 3, 45, 0, 0, time.UTC)
	tests := []struct {
		json string
		want time.Time // zero when there must be none
	}{
		{"1798083900", want},
		{"1798083900.0", want},
		{"1798083900000", want},
		{`"1798083900"`, want},
		{"1798083900.25", want.Add(250 * time.Millisecond)},
		{"1798083900250", want.Add(250 * time.Millisecond)},
		{"946684800000", time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)},
		{"0", time.Time{}},
		{"-1", time.Time{}},
		{"null", time.Time{}},
		{`"now"`, time.Time{}},
		{"1798083900000000", time.Time{}},
	}
	for _, tt := range tests {
		var n Number
		if err := Decode([]byte(tt.json), &n); err != nil {
			t.Fatal(err)
		}
		got, ok := Time(n)
		if ok == tt.want.IsZero() || !got.Equal(tt.want) {
			t.Errorf("Time of %s is %v, %v; want %v", tt.json, got, ok, tt.want)
		}
	}
}
