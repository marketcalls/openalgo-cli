package market

import "github.com/shopspring/decimal"

// MoneyIn returns the currency that a profit or a loss in the instrument is in, or ""
// when nobody says so. Unlike Currency it also goes by the symbol of a perpetual or a coin,
// which names one: USD for BTCUSDFUT, and INR for BTCINR.
func (in Instrument) MoneyIn() string {
	if in.Currency != "" || in.Kind != KindPerpetual && in.Kind != KindSpot {
		return in.Currency
	}
	for _, quote := range Lookup(in.Exchange).quoteSuffixes {
		if coinOf(in.Symbol, []string{quote}) != "" {
			return quote
		}
	}
	return ""
}

// PointValue returns the money that one point is worth on a quantity of one. Unknown means
// that the server reports it with the first position, and No that it never does. A coin that
// was bought outright is worth its price.
func (in Instrument) PointValue() (value decimal.Decimal, known Answer) {
	switch {
	case in.Multiplier.IsPositive():
		return in.Multiplier, Yes
	case in.Kind == KindSpot && in.MoneyIn() != "":
		return decimal.NewFromInt(1), Yes
	case Lookup(in.Exchange).multiplier == multiplierReported:
		return decimal.Zero, Unknown
	}
	return decimal.Zero, No
}
