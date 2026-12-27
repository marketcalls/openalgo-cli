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

// The smallest and the largest cap of a limit entry, in percent of the best price.
var minCap, maxCap = decimal.New(1, -1), decimal.NewFromInt(20)

// ErrCap says what a cap can be.
var ErrCap = fmt.Errorf("the cap must be from %s%% to %s%% of the best price", minCap, maxCap)

// ValidateCap returns nil when the offset can be how far a limit entry may go beyond
// the best price. It is a percentage: the same number of points is little for one
// contract and more than the whole price of another.
func (o Offset) ValidateCap() error {
	if !o.Percent || o.Value.LessThan(minCap) || o.Value.GreaterThan(maxCap) {
		return ErrCap
	}
	return nil
}

// LimitFrom works out the limit of an entry that may be at most a cap worse than the
// best price on the other side of the book: the ask for a buy and the bid for a sell. It
// is rounded to a tick towards the best price, so that the cap is never exceeded.
func (in Instrument) LimitFrom(best decimal.Decimal, limit Offset, buy bool) (decimal.Decimal, error) {
	switch {
	case !in.TickSize.IsPositive():
		return decimal.Zero, errors.New("its tick size is not known, so no limit can be worked out")
	case !best.IsPositive():
		return decimal.Zero, errors.New("there is no price to work out a limit from")
	}
	if err := limit.ValidateCap(); err != nil {
		return decimal.Zero, err
	}
	price := in.RoundPrice(best.Add(limit.Points(best)), RoundDown)
	if !buy {
		price = in.RoundPrice(best.Sub(limit.Points(best)), RoundUp)
	}
	if !price.IsPositive() {
		return decimal.Zero, errors.New("the price is too low to work out a limit")
	}
	return price, nil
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
