package market

import (
	"errors"
	"fmt"
	"math"

	"github.com/shopspring/decimal"
)

// The reasons an entry cannot be sent. Compare with errors.Is; the text is
// written for the trader.
var (
	ErrNotTradable       = errors.New("this symbol cannot be traded here")
	ErrNoLotSize         = errors.New("the server does not report a lot size for this symbol, so it cannot be traded here")
	ErrNotWholeLots      = errors.New("the quantity is not a whole number of lots")
	ErrAboveLimit        = errors.New("the position would be too large")
	ErrFractionInSandbox = errors.New("sandbox mode only trades whole quantities, and this symbol trades in fractions")
)

// Tradable returns nil when orders for the instrument can be sent, or the
// reason they cannot.
func (in Instrument) Tradable() error {
	ex := Lookup(in.Exchange)
	switch {
	case ex.Trading == No, in.Kind == KindIndex, ex.Known && in.Kind == KindUnknown:
		return ErrNotTradable
	case !in.LotSize.IsPositive():
		return ErrNoLotSize
	}
	return nil
}

// Quantity returns the quantity of a number of lots.
func (in Instrument) Quantity(lots int) (decimal.Decimal, error) {
	if !in.LotSize.IsPositive() {
		return decimal.Zero, ErrNoLotSize
	}
	if lots <= 0 {
		return decimal.Zero, ErrNotWholeLots
	}
	return in.LotSize.Mul(decimal.NewFromInt(int64(lots))), nil
}

// Lots returns how many whole lots are in a quantity of either sign, and
// whether that is all of it. It returns 0 and false when the lot size is not
// known, and math.MaxInt for more lots than an int can hold.
func (in Instrument) Lots(quantity decimal.Decimal) (lots int, whole bool) {
	if !in.LotSize.IsPositive() {
		return 0, false
	}
	count, rest := quantity.Abs().QuoRem(in.LotSize, 0)
	if count.GreaterThan(decimal.NewFromInt(math.MaxInt)) {
		return math.MaxInt, rest.IsZero()
	}
	return int(count.IntPart()), rest.IsZero()
}

// WholeLots rounds a quantity towards zero to whole lots, keeping its sign. It
// returns zero when the lot size is not known.
func (in Instrument) WholeLots(quantity decimal.Decimal) decimal.Decimal {
	if !in.LotSize.IsPositive() {
		return decimal.Zero
	}
	count, _ := quantity.QuoRem(in.LotSize, 0)
	return count.Mul(in.LotSize)
}

// Half returns the quantity to send to halve a position: half its lots, rounded
// down, never negative. It is zero for a single lot, which cannot be halved.
func (in Instrument) Half(position decimal.Decimal) decimal.Decimal {
	return in.WholeLots(position.Abs().Div(decimal.NewFromInt(2)))
}

// Pieces cuts a quantity of either sign into whole-lot orders of at most limit
// each, all positive. rest is what is left over because it is less than one
// lot; it is the whole quantity when no order is possible.
func (in Instrument) Pieces(quantity, limit decimal.Decimal) (pieces []decimal.Decimal, rest decimal.Decimal) {
	rest = quantity.Abs()
	size := in.WholeLots(limit)
	if !size.IsPositive() {
		return nil, rest
	}
	for rest.GreaterThanOrEqual(size) {
		pieces = append(pieces, size)
		rest = rest.Sub(size)
	}
	if last := in.WholeLots(rest); last.IsPositive() {
		pieces = append(pieces, last)
		rest = rest.Sub(last)
	}
	return pieces, rest
}

// PieceLimit returns the largest quantity to send in one plain order when a
// position is too large to close at once: one freeze quantity in whole lots, or
// maxLots when the freeze quantity is not known.
func (in Instrument) PieceLimit(maxLots int) decimal.Decimal {
	if freeze := in.WholeLots(in.FreezeQty); freeze.IsPositive() {
		return freeze
	}
	return in.LotSize.Mul(decimal.NewFromInt(int64(max(maxLots, 0))))
}

// PositionLimit returns the largest position, long or short, this program may
// build in the instrument: maxLots, and within one freeze quantity when that is
// known, so that a single order can always close it.
func (in Instrument) PositionLimit(maxLots int) decimal.Decimal {
	byLots := in.LotSize.Mul(decimal.NewFromInt(int64(max(maxLots, 0))))
	return decimal.Min(byLots, in.PieceLimit(maxLots))
}

// Entry is an entry about to be sent.
type Entry struct {
	// Quantity is positive to buy and negative to sell.
	Quantity decimal.Decimal
	// Position is the signed quantity held, counting every entry in flight as
	// filled.
	Position decimal.Decimal
	// MaxLots is the trader's limit for the position in this contract.
	MaxLots int
	// Sandbox is true when the order goes to sandbox mode.
	Sandbox bool
}

// CheckEntry returns nil when the entry may be sent, or the reason it may not.
func (in Instrument) CheckEntry(e Entry) error {
	if err := in.Tradable(); err != nil {
		return err
	}
	if lots, whole := in.Lots(e.Quantity); lots == 0 || !whole {
		return fmt.Errorf("%w: %s, and one lot is %s", ErrNotWholeLots, e.Quantity.Abs(), in.LotSize)
	}
	// The sandbox drops the fraction of a quantity without saying so.
	if e.Sandbox && !in.LotSize.IsInteger() {
		return ErrFractionInSandbox
	}
	if limit := in.PositionLimit(e.MaxLots); e.Position.Add(e.Quantity).Abs().GreaterThan(limit) {
		return fmt.Errorf("%w: %s, and the limit is %s", ErrAboveLimit, e.Position.Add(e.Quantity).Abs(), limit)
	}
	return nil
}
