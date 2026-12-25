package market

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/shopspring/decimal"
)

// Rounding is the direction a price is moved to reach a tick.
type Rounding uint8

// The directions. RoundNearest goes up from exactly half way.
const (
	RoundNearest Rounding = iota
	RoundDown
	RoundUp
)

// RoundPrice moves a price to a multiple of the tick size. A price is returned
// as it is when the tick size is not known.
func (in Instrument) RoundPrice(price decimal.Decimal, r Rounding) decimal.Decimal {
	if !in.TickSize.IsPositive() {
		return price
	}
	ticks, rest := price.QuoRem(in.TickSize, 0) // exact, unlike a division
	if rest.IsNegative() {
		ticks, rest = ticks.Sub(decimal.NewFromInt(1)), rest.Add(in.TickSize)
	}
	up := r == RoundUp && rest.IsPositive() ||
		r == RoundNearest && rest.Mul(decimal.NewFromInt(2)).GreaterThanOrEqual(in.TickSize)
	if up {
		ticks = ticks.Add(decimal.NewFromInt(1))
	}
	return ticks.Mul(in.TickSize)
}

// The places shown when the tick size is not known.
const (
	minPlaces = 2
	maxPlaces = 8
)

// FormatPrice writes a price with the decimals of the tick size, grouped as the
// exchange's country does. When the tick size is not known it shows the price's
// own decimals, at least two and at most eight.
func (in Instrument) FormatPrice(price decimal.Decimal) string {
	places := decimalsOf(in.TickSize)
	if !in.TickSize.IsPositive() {
		places = min(max(decimalsOf(price), minPlaces), maxPlaces)
	}
	return Lookup(in.Exchange).FormatNumber(price, places)
}

// decimalsOf counts the decimals needed to write d, without trailing zeros.
func decimalsOf(d decimal.Decimal) int32 {
	_, fraction, _ := strings.Cut(d.String(), ".")
	return int32(len(fraction))
}

// Offset is a distance from a price, in points or in percent of that price. The
// zero Offset is not set.
type Offset struct {
	Value   decimal.Decimal
	Percent bool
}

var offsetPattern = regexp.MustCompile(`^(\d+(?:\.\d+)?)\s*(%?)$`)

// ParseOffset reads "10" as points and "5%" as percent. An empty text gives an
// Offset that is not set.
func ParseOffset(text string) (Offset, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return Offset{}, nil
	}
	m := offsetPattern.FindStringSubmatch(trimmed)
	if m == nil {
		return Offset{}, fmt.Errorf("%q is not a distance: write 10 for points or 5%% for percent", text)
	}
	value, err := decimal.NewFromString(m[1])
	if err != nil {
		return Offset{}, err
	}
	if !value.IsPositive() {
		return Offset{}, errors.New("a distance must be above zero; leave it empty to turn it off")
	}
	return Offset{Value: value, Percent: m[2] != ""}, nil
}

// IsSet reports whether there is a distance at all.
func (o Offset) IsSet() bool { return o.Value.IsPositive() }

// Points returns the distance in points from this price. It is zero when the
// Offset is not set. It is not rounded to a tick.
func (o Offset) Points(price decimal.Decimal) decimal.Decimal {
	if o.Percent {
		return price.Abs().Mul(o.Value).Shift(-2)
	}
	return o.Value
}

// String writes the offset the way ParseOffset reads it.
func (o Offset) String() string {
	switch {
	case !o.IsSet():
		return ""
	case o.Percent:
		return o.Value.String() + "%"
	}
	return o.Value.String()
}

// MarshalText writes the offset as String does.
func (o Offset) MarshalText() ([]byte, error) { return []byte(o.String()), nil }

// UnmarshalText reads what MarshalText wrote.
func (o *Offset) UnmarshalText(text []byte) error {
	parsed, err := ParseOffset(string(text))
	if err != nil {
		return err
	}
	*o = parsed
	return nil
}

// Protection is how far the stop, the target and the trailing stop are from the
// entry price, as the trader set them. Each one may be off: one that is not set
// does not exist, and is never replaced by the entry price.
type Protection struct {
	Stop   Offset `json:"stop"`
	Target Offset `json:"target"`
	// Trail is how far the stop follows behind the best price since entry.
	Trail Offset `json:"trail"`
}

// IsSet reports whether any of the three is set.
func (p Protection) IsSet() bool { return p.Stop.IsSet() || p.Target.IsSet() || p.Trail.IsSet() }

// Validate refuses distances that can never be reached: a stop or a trail of the
// whole price or more. A target may be any size.
func (p Protection) Validate() error {
	hundred := decimal.NewFromInt(100)
	for _, o := range []struct {
		name   string
		offset Offset
	}{{"stop", p.Stop}, {"trail", p.Trail}} {
		if o.offset.Percent && o.offset.Value.GreaterThanOrEqual(hundred) {
			return fmt.Errorf("the %s must be less than 100%%", o.name)
		}
	}
	return nil
}
