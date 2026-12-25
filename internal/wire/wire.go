// Package wire reads the JSON that OpenAlgo sends. The types in it vary with
// the broker behind the server: a number may be a text, an order id may be a
// number, a missing price may be null, NaN or left out.
//
// It may decode, and it keeps "missing" apart from "zero". It may not contact
// the server or know what a field means.
package wire

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/shopspring/decimal"
)

// Decode reads JSON into v. It accepts the bare NaN and Infinity that the server
// writes for a number it does not have, and reads them as null.
func Decode(data []byte, v any) error {
	return json.Unmarshal(replaceNaN(data), v)
}

var null = []byte("null")

// replaceNaN writes null for each NaN, Infinity and -Infinity outside a text.
func replaceNaN(data []byte) []byte {
	if !bytes.Contains(data, []byte("NaN")) && !bytes.Contains(data, []byte("Infinity")) {
		return data
	}
	out := make([]byte, 0, len(data))
	inText := false
scan:
	for i := 0; i < len(data); i++ {
		switch c := data[i]; {
		case inText && c == '\\' && i+1 < len(data):
			out = append(out, c)
			i++
		case c == '"':
			inText = !inText
		case !inText:
			for _, token := range []string{"NaN", "Infinity", "-Infinity"} {
				if bytes.HasPrefix(data[i:], []byte(token)) {
					out = append(out, null...)
					i += len(token) - 1
					continue scan
				}
			}
		}
		out = append(out, data[i])
	}
	return out
}

// maxExponent is more than any price or quantity needs. Beyond it a value is a
// placeholder, such as the largest number a float can hold, and calculating
// with one can use up all memory.
const maxExponent = 40

// Number is a number the server may have left out or sent in an unreadable form.
// It is then not Valid, which is not the same as zero.
type Number struct{ decimal.NullDecimal }

// UnmarshalJSON never fails: one odd field must not cost the whole reply.
func (n *Number) UnmarshalJSON(data []byte) error {
	*n = Number{}
	var text Text
	_ = text.UnmarshalJSON(data)
	value, err := decimal.NewFromString(string(text))
	if err == nil && value.Exponent() <= maxExponent && value.Exponent() >= -maxExponent {
		n.NullDecimal = decimal.NewNullDecimal(value)
	}
	return nil
}

// Positive returns the number, or zero when it is missing or not above zero. Use
// it for a price, where all of these mean that there is none.
func (n Number) Positive() decimal.Decimal {
	if n.Valid && n.Decimal.IsPositive() {
		return n.Decimal
	}
	return decimal.Zero
}

// Text is a text, or a number written out. Anything else reads as "".
type Text string

// UnmarshalJSON never fails, like that of Number.
func (t *Text) UnmarshalJSON(data []byte) error {
	*t = ""
	var text string
	if json.Unmarshal(data, &text) == nil {
		*t = Text(strings.TrimSpace(text))
		return nil
	}
	var number json.Number
	if json.Unmarshal(data, &number) == nil {
		*t = Text(number)
	}
	return nil
}

// Line makes a message from the server safe to show in a terminal: one line,
// without control characters.
func Line(text string) string {
	text = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case r == utf8.RuneError || !unicode.IsPrint(r):
			return -1
		}
		return r
	}, text)
	return strings.Join(strings.Fields(text), " ")
}

// Time reads seconds or milliseconds since 1970, which brokers use at random.
// ok is false when there is no usable time.
func Time(n Number) (t time.Time, ok bool) {
	// As seconds this is the year 5138, as milliseconds 1973.
	const firstMilliseconds = 100_000_000_000
	if !n.Positive().IsPositive() {
		return time.Time{}, false
	}
	value := n.Decimal
	if value.LessThan(decimal.NewFromInt(firstMilliseconds)) {
		value = value.Shift(3)
	}
	// The same year in milliseconds. Beyond it are other units, not times.
	if value.GreaterThanOrEqual(decimal.NewFromInt(firstMilliseconds * 1000)) {
		return time.Time{}, false
	}
	return time.UnixMilli(value.IntPart()), true
}
