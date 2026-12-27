package market

import (
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // Windows has no time zone files of its own

	"github.com/shopspring/decimal"
)

// Answer is a yes or no that may not be known. Its zero value is Unknown.
type Answer uint8

// The answers.
const (
	Unknown Answer = iota
	Yes
	No
)

// ExchangeKind is what an exchange lists.
type ExchangeKind uint8

// The kinds of exchange.
const (
	ExchangeUnknown ExchangeKind = iota
	ExchangeEquity
	ExchangeDerivative
	ExchangeIndex // prices only, nothing can be traded
	ExchangeCrypto
)

// Product is an OpenAlgo product type. The list is OpenAlgo's own and closed.
type Product string

// The products. An empty Product means it is not known.
const (
	ProductMIS  Product = "MIS"
	ProductNRML Product = "NRML"
	ProductCNC  Product = "CNC"
)

// StopPrice is the price that decides whether a stop or target is reached.
type StopPrice uint8

// The stop prices.
const (
	// StopPriceUnknown is for an exchange we know nothing about: use the last
	// price, and say so beside the stop.
	StopPriceUnknown StopPrice = iota
	// StopOnLast uses the last traded price.
	StopOnLast
	// StopOnBook uses the best bid for a long position and the best ask for a
	// short one, because the "last price" there can be a mark price that no one
	// trades at.
	StopOnBook
)

// multiplierRule says where the money value of one price point comes from.
type multiplierRule uint8

const (
	// multiplierUnknown: the server does not say, so show points, not money.
	// Commodity quantities are in units, but gold is weighed in grams and
	// quoted per ten grams, so price times quantity is not money there.
	multiplierUnknown multiplierRule = iota
	// multiplierOne: one point on a quantity of one is one unit of money.
	multiplierOne
	// multiplierReported: the position book reports it per contract.
	multiplierReported
)

// Exchange is everything the program knows about one exchange.
type Exchange struct {
	// Code is the OpenAlgo code in upper case, such as "NFO".
	Code string
	// Known is false for an exchange that is not in the table. It can still be
	// used: every other field then holds its "unknown" value.
	Known bool
	Kind  ExchangeKind
	// Location is the exchange's time zone. It is never nil, so it is safe to
	// pass to time.Time.In. When the zone is not known it is UTC and ZoneKnown
	// is false.
	Location  *time.Location
	ZoneKnown bool
	// Products lists the products an order may use, the default first. It is
	// empty where nothing can be traded, and all of them when not known.
	Products []Product
	// Trading says whether orders can be sent to this exchange at all.
	Trading   Answer
	StopPrice StopPrice
	// AlwaysOpen is true for a market that never closes. It is false when not
	// known: ask the server for the hours.
	AlwaysOpen bool
	// ProductIgnored is true where the server keeps one position per symbol and
	// may report another product than the one an order was sent with.
	ProductIgnored bool
	// Currency is the currency everything on this exchange is priced in, or ""
	// when that is not known or differs between instruments.
	Currency string
	// HoursOf is the code of the exchange whose hours this one has too, or "" for
	// its own. An index moves only while its shares or commodities are traded, and
	// the server does not list hours for it.
	HoursOf string

	multiplier    multiplierRule
	lakhGrouping  bool
	quoteSuffixes []string
}

// exchanges is the only list of exchange names in the program.
var exchanges = buildExchanges()

func buildExchanges() map[string]Exchange {
	india, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		panic(err) // cannot happen: the time zone data is compiled in
	}
	equity := Exchange{
		Kind: ExchangeEquity, Location: india, ZoneKnown: true, Trading: Yes, StopPrice: StopOnLast,
		Products: []Product{ProductMIS, ProductCNC},
		Currency: "INR", multiplier: multiplierOne, lakhGrouping: true,
	}
	derivative := Exchange{
		Kind: ExchangeDerivative, Location: india, ZoneKnown: true, Trading: Yes, StopPrice: StopOnLast,
		Products: []Product{ProductNRML, ProductMIS},
		Currency: "INR", multiplier: multiplierOne, lakhGrouping: true,
	}
	// The quantity on these is not always in the unit the price is quoted in,
	// and the server does not report the difference.
	otherUnits := derivative
	otherUnits.multiplier = multiplierUnknown
	index := Exchange{Kind: ExchangeIndex, Location: india, ZoneKnown: true, Trading: No, lakhGrouping: true}
	indexOf := func(exchange string) Exchange {
		ex := index
		ex.HoursOf = exchange
		return ex
	}
	worldIndex := Exchange{Kind: ExchangeIndex, Location: time.UTC, Trading: No}
	crypto := Exchange{
		Kind: ExchangeCrypto, Location: time.UTC, ZoneKnown: true, Trading: Yes, StopPrice: StopOnBook,
		Products:   []Product{ProductNRML},
		AlwaysOpen: true, ProductIgnored: true, multiplier: multiplierReported,
		quoteSuffixes: []string{"USDT", "USDC", "USD", "INR"},
	}

	table := map[string]Exchange{
		"NSE":          equity,
		"BSE":          equity,
		"NFO":          derivative,
		"BFO":          derivative,
		"MCX":          otherUnits,
		"CDS":          otherUnits,
		"BCD":          otherUnits,
		"NCDEX":        otherUnits,
		"NCO":          otherUnits,
		"NSE_INDEX":    indexOf("NSE"),
		"BSE_INDEX":    indexOf("BSE"),
		"MCX_INDEX":    indexOf("MCX"),
		"GLOBAL_INDEX": worldIndex,
		"CRYPTO":       crypto,
	}
	for code, ex := range table {
		ex.Code, ex.Known = code, true
		table[code] = ex
	}
	return table
}

// Lookup returns what is known about an exchange. It never fails: a code that
// is not in the table gives an Exchange with Known false.
func Lookup(code string) Exchange {
	code = strings.ToUpper(strings.TrimSpace(code))
	if ex, ok := exchanges[code]; ok {
		return ex
	}
	return Exchange{
		Code:     code,
		Location: time.UTC,
		Products: []Product{ProductNRML, ProductMIS, ProductCNC},
	}
}

// DefaultProduct is the product to use when the trader has not chosen one. It
// is "" when that is not known; the trader must then choose before trading.
func (ex Exchange) DefaultProduct() Product {
	if !ex.Known || len(ex.Products) == 0 {
		return ""
	}
	return ex.Products[0]
}

// NextProduct returns the product after current, going round, for the key that
// switches product. It returns "" where nothing can be traded.
func (ex Exchange) NextProduct(current Product) Product {
	if len(ex.Products) == 0 {
		return ""
	}
	return ex.Products[(slices.Index(ex.Products, current)+1)%len(ex.Products)]
}

// FormatNumber writes a number with this many decimal places, grouped the way
// the exchange's country writes it: 12,34,567.00 or 1,234,567.00.
func (ex Exchange) FormatNumber(d decimal.Decimal, places int32) string {
	text := d.StringFixed(places)
	sign := ""
	if strings.HasPrefix(text, "-") {
		sign, text = "-", text[1:]
	}
	whole, fraction, hasFraction := strings.Cut(text, ".")
	groups := []string{}
	size := 3
	for len(whole) > size {
		groups = append(groups, whole[len(whole)-size:])
		whole = whole[:len(whole)-size]
		if ex.lakhGrouping {
			size = 2
		}
	}
	groups = append(groups, whole)
	slices.Reverse(groups)
	out := sign + strings.Join(groups, ",")
	if hasFraction {
		out += "." + fraction
	}
	return out
}

// Ref names one instrument. It is comparable, so it can be a map key.
type Ref struct {
	Exchange string `json:"exchange"`
	Symbol   string `json:"symbol"`
}

// Name writes the instrument as EXCHANGE:SYMBOL. It is not called String because
// many types embed a Ref, and printing one of those would then show only this.
func (r Ref) Name() string { return r.Exchange + ":" + r.Symbol }

// Key names one position, and everything kept per position: its orders in
// flight and its stop. It is comparable, so it can be a map key. Always make it
// with [NewKey]. The zero Key names nothing.
type Key struct {
	Exchange string `json:"exchange"`
	Symbol   string `json:"symbol"`
	// Product is "" on an exchange that keeps one position per symbol. Do not
	// send it in an order: use the product of the position row.
	Product Product `json:"product,omitempty"`
}

// NewKey returns the key of the position an order for ref with this product
// changes.
func NewKey(ref Ref, product Product) Key {
	if Lookup(ref.Exchange).ProductIgnored {
		product = ""
	}
	return Key{Exchange: ref.Exchange, Symbol: ref.Symbol, Product: product}
}

// SoldFromHoldings reports whether a position is a sale of shares that were held before.
// Where the products are kept apart, a delivery product below zero can be nothing else, and
// closing it would buy the shares back.
func SoldFromHoldings(ref Ref, product Product, quantity decimal.Decimal) bool {
	exchange := Lookup(ref.Exchange)
	return product == ProductCNC && quantity.IsNegative() && exchange.Kind == ExchangeEquity && !exchange.ProductIgnored
}

// Ref returns the instrument the position is in.
func (k Key) Ref() Ref { return Ref{Exchange: k.Exchange, Symbol: k.Symbol} }

// IsZero reports whether k names nothing.
func (k Key) IsZero() bool { return k == Key{} }
