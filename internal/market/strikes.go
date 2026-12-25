package market

import (
	"slices"

	"github.com/shopspring/decimal"
)

// Strikes is the list of strikes that really exist for one expiry, from low to
// high with no duplicates. The steps between them are often uneven. Make it with
// [NewStrikes].
type Strikes []decimal.Decimal

// NewStrikes sorts a list of strikes and drops duplicates and anything that is
// not above zero.
func NewStrikes(list []decimal.Decimal) Strikes {
	out := make(Strikes, 0, len(list))
	for _, strike := range list {
		if strike.IsPositive() {
			out = append(out, strike)
		}
	}
	slices.SortFunc(out, decimal.Decimal.Compare)
	return slices.CompactFunc(out, decimal.Decimal.Equal)
}

// find returns the position of a strike, or where it would be inserted.
func (s Strikes) find(strike decimal.Decimal) (index int, found bool) {
	return slices.BinarySearchFunc(s, strike, decimal.Decimal.Compare)
}

// AtTheMoney returns the strike nearest to the price of the underlying, and the
// lower one when two are equally near, as the server does. ok is false when
// there are no strikes or the price is not known.
func (s Strikes) AtTheMoney(price decimal.Decimal) (strike decimal.Decimal, ok bool) {
	if len(s) == 0 || !price.IsPositive() {
		return decimal.Zero, false
	}
	return s[s.nearest(price)], true
}

func (s Strikes) nearest(price decimal.Decimal) int {
	above, found := s.find(price)
	switch {
	case found || above == 0:
		return above
	case above == len(s):
		return above - 1
	case price.Sub(s[above-1]).LessThanOrEqual(s[above].Sub(price)):
		return above - 1
	}
	return above
}

// Step returns the strike that many places above from, or below it when steps
// is negative, stopping at the end of the list. moved is false when there is no
// strike that way. A from that is not in the list steps to the next one in that
// direction.
func (s Strikes) Step(from decimal.Decimal, steps int) (strike decimal.Decimal, moved bool) {
	if len(s) == 0 || steps == 0 {
		return from, false
	}
	index, found := s.find(from)
	if !found && steps > 0 {
		index-- // find gave the next strike above, which is already one step
	}
	target := s[min(max(index+steps, 0), len(s)-1)]
	if steps > 0 && target.GreaterThan(from) || steps < 0 && target.LessThan(from) {
		return target, true
	}
	return from, false
}

// StepsBetween returns how many places to is above from, negative when it is
// below. ok is false when either is not in the list.
func (s Strikes) StepsBetween(from, to decimal.Decimal) (steps int, ok bool) {
	a, foundA := s.find(from)
	b, foundB := s.find(to)
	if !foundA || !foundB {
		return 0, false
	}
	return b - a, true
}

// Around returns up to rows strikes with the one nearest to center in the
// middle, or as near the middle as the ends of the list allow.
func (s Strikes) Around(center decimal.Decimal, rows int) Strikes {
	if len(s) == 0 || rows <= 0 {
		return nil
	}
	first := min(max(s.nearest(center)-rows/2, 0), max(len(s)-rows, 0))
	return s[first:min(first+rows, len(s))]
}
