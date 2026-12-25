package market

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func dec(text string) decimal.Decimal { return decimal.RequireFromString(text) }

func wantDec(t *testing.T, what string, got decimal.Decimal, want string) {
	t.Helper()
	if !got.Equal(dec(want)) {
		t.Errorf("%s = %s, want %s", what, got, want)
	}
}

func TestParseContract(t *testing.T) {
	dec29 := Date{Year: 2026, Month: time.December, Day: 29}
	tests := []struct {
		symbol string
		base   string
		kind   Kind
		expiry Date
		strike string
		right  Right
	}{
		{"NIFTY29DEC2624500CE", "NIFTY", KindOption, dec29, "24500", Call},
		{"NIFTY29DEC2624500PE", "NIFTY", KindOption, dec29, "24500", Put},
		{"VEDL29DEC26292.5CE", "VEDL", KindOption, dec29, "292.5", Call},
		{"NIFTYNXT5029DEC2668000PE", "NIFTYNXT50", KindOption, dec29, "68000", Put},
		{"360ONE29DEC261200CE", "360ONE", KindOption, dec29, "1200", Call},
		{"M&M29DEC26FUT", "M&M", KindFuture, dec29, "0", ""},
		{"BAJAJ-AUTO29DEC26FUT", "BAJAJ-AUTO", KindFuture, dec29, "0", ""},
		{"BTC29DEC2680000CE", "BTC", KindOption, dec29, "80000", Call},
	}
	for _, tt := range tests {
		t.Run(tt.symbol, func(t *testing.T) {
			got, ok := ParseContract(tt.symbol)
			if !ok {
				t.Fatal("not recognized")
			}
			if got.Underlying != tt.base || got.Kind != tt.kind || got.Expiry != tt.expiry || got.Right != tt.right {
				t.Errorf("got %+v", got)
			}
			wantDec(t, "strike", got.Strike, tt.strike)
		})
	}
	for _, symbol := range []string{
		"", "RELIANCE", "BTCUSDFUT", "NIFTY", "29DEC26FUT", "NIFTY31FEB2624500CE",
		"NIFTY29DEC26", "NIFTY29DEC2624500", "NIFTY29DEC2624500XX", "NIFTY29DEC26CE", "NIFTY29DEC260CE",
	} {
		if got, ok := ParseContract(symbol); ok {
			t.Errorf("ParseContract(%q) = %+v, want not recognized", symbol, got)
		}
	}
}

// GOLD, GOLDM, GOLDPETAL and GOLDTEN are different contracts with different
// sizes. Picking one for another would trade the wrong thing.
func TestMatch(t *testing.T) {
	future := func(symbol string) Row { return Row{Symbol: symbol, Exchange: "MCX", Type: "FUT"} }
	option := func(symbol string) Row { return Row{Symbol: symbol, Exchange: "NFO", Type: "CE"} }
	stock := func(symbol string) Row { return Row{Symbol: symbol, Exchange: "NSE", Type: "EQ"} }
	coin := func(symbol, kind string) Row { return Row{Symbol: symbol, Exchange: "CRYPTO", Type: kind} }
	tests := []struct {
		row  Row
		name string
		want Match
	}{
		{future("GOLD05FEB27FUT"), "GOLD", MatchContract},
		{future("GOLDM05FEB27FUT"), "GOLD", MatchOther},
		{future("GOLDPETAL29DEC26FUT"), "GOLD", MatchOther},
		{future("GOLDTEN29DEC26FUT"), "gold", MatchOther},
		{future("GOLDM05FEB27FUT"), "goldm", MatchContract},
		{option("NIFTY29DEC2624500CE"), "NIFTY", MatchContract},
		{option("BANKNIFTY29DEC2652000CE"), "NIFTY", MatchOther},
		{option("NIFTYNXT5029DEC2668000CE"), "NIFTY", MatchOther},
		{stock("RELIANCE"), " reliance ", MatchExact},
		{stock("RELIANCE-BE"), "RELIANCE", MatchOther},
		{stock("SBIN"), "INFY", MatchNone},
		{stock("SBIN"), "", MatchNone},
		{coin("BTCUSDFUT", "PERPFUT"), "BTC", MatchContract},
		{coin("BTCUSDTFUT", "PERPFUT"), "BTC", MatchContract},
		{coin("BTCUSDFUT", "PERPFUT"), "BTCUSDFUT", MatchExact},
		{coin("BTCDOMUSDFUT", "PERPFUT"), "BTC", MatchOther},
		{coin("BTC29DEC26FUT", "FUT"), "BTC", MatchContract},
		{coin("BTCINR", "SPOT"), "BTC", MatchContract},
		{coin("BTCUSDT", "SPOT"), "BTC", MatchContract},
	}
	for _, tt := range tests {
		if got := NewInstrument(tt.row).Match(tt.name); got != tt.want {
			t.Errorf("%s matched against %q = %v, want %v", tt.row.Symbol, tt.name, got, tt.want)
		}
	}
	if MatchExact <= MatchContract || MatchContract <= MatchOther || MatchOther <= MatchNone {
		t.Error("a better match must have a higher value, so results can be sorted by it")
	}
}

func TestNewInstrument(t *testing.T) {
	dec29 := Date{Year: 2026, Month: time.December, Day: 29}
	tests := []struct {
		name       string
		row        Row
		kind       Kind
		underlying string
		expiry     Date
		strike     string
		right      Right
		multiplier string
		currency   string
	}{
		{
			name: "index option",
			row:  Row{Symbol: "NIFTY29DEC2624500CE", Exchange: "nfo", Type: "CE", Expiry: "29-DEC-26", Strike: dec("24500"), LotSize: dec("65"), TickSize: dec("0.05"), FreezeQty: dec("1755")},
			kind: KindOption, underlying: "NIFTY", expiry: dec29, strike: "24500", right: Call, multiplier: "1", currency: "INR",
		},
		{
			name: "option type spelled the old way",
			row:  Row{Symbol: "NIFTY29DEC2624500PE", Exchange: "NFO", Type: "OPTIDX", LotSize: dec("65")},
			kind: KindOption, underlying: "NIFTY", expiry: dec29, strike: "24500", right: Put, multiplier: "1", currency: "INR",
		},
		{
			name: "commodity future: its price is not always per unit",
			row:  Row{Symbol: "GOLD29DEC26FUT", Exchange: "MCX", Type: "FUT", Expiry: "29-DEC-26", LotSize: dec("1000"), TickSize: dec("1")},
			kind: KindFuture, underlying: "GOLD", expiry: dec29, strike: "0", multiplier: "0", currency: "INR",
		},
		{
			name: "future type spelled the old way",
			row:  Row{Symbol: "USDINR29DEC26FUT", Exchange: "CDS", Type: "FUTCUR", LotSize: dec("1")},
			kind: KindFuture, underlying: "USDINR", expiry: dec29, strike: "0", multiplier: "0", currency: "INR",
		},
		{
			name: "stock, whatever the series is called",
			row:  Row{Symbol: "RELIANCE", Exchange: "NSE", Type: "BE", LotSize: dec("1"), TickSize: dec("0.1")},
			kind: KindEquity, strike: "0", multiplier: "1", currency: "INR",
		},
		{
			name: "index",
			row:  Row{Symbol: "NIFTY", Exchange: "NSE_INDEX", Type: "EQ"},
			kind: KindIndex, strike: "0", multiplier: "0", currency: "",
		},
		{
			name: "crypto perpetual",
			row:  Row{Symbol: "BTCUSDFUT", Exchange: "CRYPTO", Type: "PERPFUT", LotSize: dec("1"), TickSize: dec("0.5")},
			kind: KindPerpetual, underlying: "BTC", strike: "0", multiplier: "0", currency: "",
		},
		{
			name: "crypto spot",
			row:  Row{Symbol: "BTCINR", Exchange: "CRYPTO", Type: "SPOT", LotSize: dec("0.00001")},
			kind: KindSpot, underlying: "BTC", strike: "0", multiplier: "0", currency: "",
		},
		{
			name: "crypto type we do not handle",
			row:  Row{Symbol: "MOVEBTC29DEC26", Exchange: "CRYPTO", Type: "MOVE", LotSize: dec("1")},
			kind: KindUnknown, strike: "0", multiplier: "0",
		},
		{
			name: "type and symbol disagree",
			row:  Row{Symbol: "NIFTY29DEC2624500CE", Exchange: "NFO", Type: "PE", LotSize: dec("65")},
			kind: KindUnknown, strike: "0", multiplier: "1", currency: "INR",
		},
		{
			name: "type missing, symbol is clear",
			row:  Row{Symbol: "NIFTY29DEC26FUT", Exchange: "NFO", LotSize: dec("65")},
			kind: KindFuture, underlying: "NIFTY", expiry: dec29, strike: "0", multiplier: "1", currency: "INR",
		},
		{
			name: "exchange nobody told us about, own symbol style",
			row:  Row{Symbol: "SPX 6500 C", Exchange: "XCBO", Type: "CE", Expiry: "29-DEC-26", Strike: dec("6500"), LotSize: dec("100")},
			kind: KindOption, expiry: dec29, strike: "6500", right: Call, multiplier: "0", currency: "",
		},
		{
			name: "exchange nobody told us about, stock",
			row:  Row{Symbol: "ACME", Exchange: "XNYS", Type: "EQ", LotSize: dec("1")},
			kind: KindEquity, strike: "0", multiplier: "0", currency: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := NewInstrument(tt.row)
			if in.Kind != tt.kind || in.Underlying != tt.underlying || in.Expiry != tt.expiry || in.Right != tt.right || in.Currency != tt.currency {
				t.Errorf("got %+v", in)
			}
			wantDec(t, "strike", in.Strike, tt.strike)
			wantDec(t, "multiplier", in.Multiplier, tt.multiplier)
			if in.Symbol != tt.row.Symbol || in.Exchange != Lookup(tt.row.Exchange).Code {
				t.Errorf("ref = %v", in.Ref)
			}
		})
	}
}

// Negative numbers from the server are nonsense for these fields, so they
// count as not reported.
func TestNewInstrumentDropsImpossibleNumbers(t *testing.T) {
	in := NewInstrument(Row{Symbol: "NIFTY29DEC26FUT", Exchange: "NFO", Type: "FUT", LotSize: dec("-1"), TickSize: dec("-0.05"), FreezeQty: dec("-5")})
	if !in.LotSize.IsZero() || !in.TickSize.IsZero() || !in.FreezeQty.IsZero() {
		t.Errorf("got %+v", in)
	}
}

func TestWithReportedMultiplier(t *testing.T) {
	perp := NewInstrument(Row{Symbol: "BTCUSDFUT", Exchange: "CRYPTO", Type: "PERPFUT", LotSize: dec("1")})
	wantDec(t, "crypto", perp.WithReportedMultiplier(dec("0.001")).Multiplier, "0.001")
	wantDec(t, "crypto, not reported", perp.WithReportedMultiplier(decimal.Zero).Multiplier, "0")
	// Elsewhere the position row's figure is a default, not a fact.
	gold := NewInstrument(Row{Symbol: "GOLD29DEC26FUT", Exchange: "MCX", Type: "FUT", LotSize: dec("1000")})
	wantDec(t, "commodity", gold.WithReportedMultiplier(dec("1")).Multiplier, "0")
	stock := NewInstrument(Row{Symbol: "SBIN", Exchange: "NSE", Type: "EQ", LotSize: dec("1")})
	wantDec(t, "stock", stock.WithReportedMultiplier(dec("5")).Multiplier, "1")
}

func TestMoney(t *testing.T) {
	option := NewInstrument(Row{Symbol: "NIFTY29DEC2624500CE", Exchange: "NFO", Type: "CE", LotSize: dec("65")})
	got, ok := option.Money(dec("4.15"), dec("130"))
	if !ok {
		t.Fatal("money is known for an index option")
	}
	wantDec(t, "money", got, "539.50")
	short, _ := option.Money(dec("-2"), dec("-130"))
	wantDec(t, "money of a short", short, "260")
	perp := NewInstrument(Row{Symbol: "BTCUSDFUT", Exchange: "CRYPTO", Type: "PERPFUT", LotSize: dec("1")})
	if _, ok := perp.Money(dec("4"), dec("1")); ok {
		t.Error("money must be unknown while the multiplier is")
	}
}
