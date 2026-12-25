package market

import (
	"regexp"
	"strings"

	"github.com/shopspring/decimal"
)

// Kind is what an instrument is.
type Kind uint8

// The kinds of instrument.
const (
	// KindUnknown is an instrument type this program does not handle, or one
	// the server did not name. On a known exchange it cannot be traded here.
	KindUnknown Kind = iota
	KindEquity
	KindIndex
	KindFuture
	KindPerpetual // a crypto future without an expiry
	KindOption
	KindSpot // a coin bought outright
)

// Right is what an option gives the right to do, in the server's spelling. It
// is empty for anything that is not an option.
type Right string

// The rights.
const (
	Call Right = "CE"
	Put  Right = "PE"
)

// Contract is what an OpenAlgo derivative symbol says about itself.
type Contract struct {
	Underlying string // such as "NIFTY"
	Kind       Kind   // KindFuture or KindOption
	Expiry     Date
	Strike     decimal.Decimal // zero for a future
	Right      Right
}

// The underlying may contain digits, as in NIFTYNXT50 and 360ONE. That is not
// ambiguous: the date always has exactly two digits before its month.
var contractPattern = regexp.MustCompile(`^(.+)(\d{2}[A-Z]{3}\d{2})(?:FUT|(\d+(?:\.\d+)?)(CE|PE))$`)

// ParseContract reads a dated derivative symbol: NIFTY29DEC26FUT or
// NIFTY29DEC2624500CE. ok is false for any other symbol, including a perpetual,
// which has no date.
func ParseContract(symbol string) (c Contract, ok bool) {
	m := contractPattern.FindStringSubmatch(symbol)
	if m == nil {
		return Contract{}, false
	}
	expiry, err := ParseExpiry(m[2])
	if err != nil {
		return Contract{}, false
	}
	c = Contract{Underlying: m[1], Kind: KindFuture, Expiry: expiry}
	if m[3] == "" {
		return c, true
	}
	strike, err := decimal.NewFromString(m[3])
	if err != nil || !strike.IsPositive() {
		return Contract{}, false
	}
	c.Kind, c.Strike, c.Right = KindOption, strike, Right(m[4])
	return c, true
}

// Row is what the server reports about one instrument, not yet interpreted. Any
// field it did not send, or that could not be read, is left at its zero value.
type Row struct {
	Symbol   string
	Exchange string
	// Type is the server's instrumenttype.
	Type      string
	Expiry    string
	Strike    decimal.Decimal
	LotSize   decimal.Decimal
	TickSize  decimal.Decimal
	FreezeQty decimal.Decimal
}

// Instrument is one thing that can be watched, and usually traded. Zero values
// mean not known; see the package comment.
type Instrument struct {
	Ref
	Kind Kind
	// Underlying is the exact root of a derivative, such as "GOLDM". It is empty
	// for a stock or an index, and when it cannot be read from the symbol.
	Underlying string
	// Expiry is zero for a perpetual and anything else without one.
	Expiry Date
	Strike decimal.Decimal
	Right  Right
	// LotSize is the smallest quantity and the step between quantities, in the
	// unit orders are sent in. It can be a fraction. Without it nothing can be
	// traded.
	LotSize decimal.Decimal
	// TickSize is the step between prices.
	TickSize decimal.Decimal
	// FreezeQty is the largest quantity the exchange takes in one order. Zero is
	// "not known", not "no limit".
	FreezeQty decimal.Decimal
	// Multiplier is the money one price point is worth on a quantity of one. It
	// is not the lot size. While it is not known, show points and not money.
	Multiplier decimal.Decimal
	// Currency is "" when the server does not say. Never add amounts in
	// different currencies, or in unknown ones.
	Currency string
}

// NewInstrument works out what an instrument is from the server's row. The
// symbol wins over the other fields, since the symbol is what orders name.
func NewInstrument(row Row) Instrument {
	ex := Lookup(row.Exchange)
	contract, dated := ParseContract(row.Symbol)
	in := Instrument{
		Ref:       Ref{Exchange: ex.Code, Symbol: row.Symbol},
		Kind:      kindOf(ex, strings.ToUpper(strings.TrimSpace(row.Type)), contract),
		LotSize:   positive(row.LotSize),
		TickSize:  positive(row.TickSize),
		FreezeQty: positive(row.FreezeQty),
	}
	if ex.Trading != No {
		in.Currency = ex.Currency
		if ex.multiplier == multiplierOne {
			in.Multiplier = decimal.NewFromInt(1)
		}
	}

	switch in.Kind {
	case KindFuture, KindOption:
		if dated {
			in.Underlying, in.Expiry, in.Strike, in.Right = contract.Underlying, contract.Expiry, contract.Strike, contract.Right
			break
		}
		// Another symbol style: take what the row says and leave the rest unknown.
		in.Expiry, _ = ParseExpiry(row.Expiry)
		if in.Kind == KindOption {
			in.Strike = positive(row.Strike)
			in.Right = Right(strings.ToUpper(strings.TrimSpace(row.Type)))
		}
	case KindPerpetual, KindSpot:
		in.Underlying = coinOf(row.Symbol, ex.quoteSuffixes)
	}
	return in
}

// kindOf classifies by the server's type, from a list of the types this program
// handles. Anything else stays unknown and is not traded.
func kindOf(ex Exchange, typ string, c Contract) Kind {
	kind := KindUnknown
	switch {
	case ex.Kind == ExchangeIndex, typ == "INDEX":
		return KindIndex
	case ex.Kind == ExchangeEquity: // the type is the series there, and varies by broker
		return KindEquity
	case typ == "PERPFUT":
		return KindPerpetual
	case typ == "SPOT":
		return KindSpot
	case typ == "EQ" && !ex.Known:
		return KindEquity
	case typ == string(Call), typ == string(Put):
		if c.Kind != KindUnknown && c.Right != Right(typ) {
			return KindUnknown // the type and the symbol disagree
		}
		return KindOption
	case typ == "FUT":
		kind = KindFuture
	case typ == "":
		return c.Kind
	case strings.HasPrefix(typ, "OPT"): // older spellings, such as OPTIDX; they do not name the right
		if c.Kind == KindOption {
			return KindOption
		}
		return KindUnknown
	case strings.HasPrefix(typ, "FUT"):
		kind = KindFuture
	}
	if c.Kind != KindUnknown && c.Kind != kind {
		return KindUnknown // the type and the symbol disagree
	}
	return kind
}

// coinOf removes the quote currency from a perpetual or spot symbol: BTC for
// BTCUSDFUT and BTCINR. It returns "" when it finds none.
func coinOf(symbol string, quotes []string) string {
	pair := strings.TrimSuffix(symbol, "FUT")
	for _, quote := range quotes {
		if coin, ok := strings.CutSuffix(pair, quote); ok && coin != "" {
			return strings.TrimSuffix(coin, "_")
		}
	}
	return ""
}

func positive(d decimal.Decimal) decimal.Decimal {
	if !d.IsPositive() {
		return decimal.Zero
	}
	return d
}

// WithReportedMultiplier returns the instrument with the multiplier the position
// book reported for it (its field is called lot_size). It changes nothing on an
// exchange where that figure is only a default, or when none was reported.
func (in Instrument) WithReportedMultiplier(reported decimal.Decimal) Instrument {
	if Lookup(in.Exchange).multiplier == multiplierReported && reported.IsPositive() {
		in.Multiplier = reported
	}
	return in
}

// Money turns a price move into money for a signed quantity, negative when
// short. ok is false when the multiplier is not known: show the points instead.
func (in Instrument) Money(points, quantity decimal.Decimal) (money decimal.Decimal, ok bool) {
	if !in.Multiplier.IsPositive() {
		return decimal.Zero, false
	}
	return points.Mul(quantity).Mul(in.Multiplier), true
}

// Match says how well an instrument answers a search. A higher value is a better
// match.
type Match uint8

// The matches. Only MatchExact and MatchContract may be chosen without the
// trader picking the row: MatchOther includes GOLDM for a search for GOLD.
const (
	MatchNone     Match = iota
	MatchOther          // the text appears somewhere in the symbol
	MatchContract       // a contract on exactly this underlying
	MatchExact          // exactly this symbol
)

// Match compares the instrument with a name typed by the trader, in any letter
// case.
func (in Instrument) Match(name string) Match {
	name = strings.ToUpper(strings.TrimSpace(name))
	symbol := strings.ToUpper(in.Symbol)
	switch {
	case name == "" || !strings.Contains(symbol, name):
		return MatchNone
	case symbol == name:
		return MatchExact
	case strings.EqualFold(in.Underlying, name):
		return MatchContract
	}
	return MatchOther
}
