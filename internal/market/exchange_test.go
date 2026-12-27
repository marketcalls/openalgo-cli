package market

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func TestLookupKnownExchanges(t *testing.T) {
	tests := []struct {
		code    string
		kind    ExchangeKind
		zone    string
		product Product
		trading Answer
		stops   StopPrice
	}{
		{"NSE", ExchangeEquity, "Asia/Kolkata", ProductMIS, Yes, StopOnLast},
		{"BSE", ExchangeEquity, "Asia/Kolkata", ProductMIS, Yes, StopOnLast},
		{"NFO", ExchangeDerivative, "Asia/Kolkata", ProductNRML, Yes, StopOnLast},
		{"BFO", ExchangeDerivative, "Asia/Kolkata", ProductNRML, Yes, StopOnLast},
		{"MCX", ExchangeDerivative, "Asia/Kolkata", ProductNRML, Yes, StopOnLast},
		{"CDS", ExchangeDerivative, "Asia/Kolkata", ProductNRML, Yes, StopOnLast},
		{"BCD", ExchangeDerivative, "Asia/Kolkata", ProductNRML, Yes, StopOnLast},
		{"NCDEX", ExchangeDerivative, "Asia/Kolkata", ProductNRML, Yes, StopOnLast},
		{"NCO", ExchangeDerivative, "Asia/Kolkata", ProductNRML, Yes, StopOnLast},
		{"NSE_INDEX", ExchangeIndex, "Asia/Kolkata", "", No, StopPriceUnknown},
		{"BSE_INDEX", ExchangeIndex, "Asia/Kolkata", "", No, StopPriceUnknown},
		{"MCX_INDEX", ExchangeIndex, "Asia/Kolkata", "", No, StopPriceUnknown},
		{"GLOBAL_INDEX", ExchangeIndex, "UTC", "", No, StopPriceUnknown},
		{"CRYPTO", ExchangeCrypto, "UTC", ProductNRML, Yes, StopOnBook},
	}
	for _, tt := range tests {
		t.Run(tt.code, func(t *testing.T) {
			ex := Lookup(tt.code)
			if !ex.Known || ex.Code != tt.code {
				t.Fatalf("Lookup(%q) = %+v, want a known exchange", tt.code, ex)
			}
			if ex.Kind != tt.kind || ex.Location.String() != tt.zone || ex.DefaultProduct() != tt.product ||
				ex.Trading != tt.trading || ex.StopPrice != tt.stops {
				t.Errorf("Lookup(%q) = %+v, want kind %v zone %s product %q trading %v stops %v",
					tt.code, ex, tt.kind, tt.zone, tt.product, tt.trading, tt.stops)
			}
		})
	}
	if len(exchanges) != len(tests) {
		t.Errorf("the table has %d exchanges and this test covers %d", len(exchanges), len(tests))
	}
}

func TestLookupIgnoresCaseAndSpaces(t *testing.T) {
	if got := Lookup(" nfo "); !got.Known || got.Code != "NFO" {
		t.Errorf("Lookup(\" nfo \") = %+v", got)
	}
}

// An exchange the program has never heard of must be usable, with everything
// marked unknown and nothing borrowed from another market.
func TestLookupUnknownExchange(t *testing.T) {
	ex := Lookup("XNYS")
	if ex.Known || ex.Code != "XNYS" {
		t.Fatalf("Lookup = %+v, want an unknown exchange that keeps its code", ex)
	}
	if ex.Kind != ExchangeUnknown || ex.Trading != Unknown || ex.StopPrice != StopPriceUnknown ||
		ex.DefaultProduct() != "" || ex.Currency != "" || ex.ZoneKnown || ex.AlwaysOpen || ex.ProductIgnored {
		t.Errorf("Lookup = %+v, want every fact unknown", ex)
	}
	if ex.Location == nil {
		t.Fatal("Location is nil: time.Time.In would panic")
	}
	_ = time.Now().In(ex.Location)
}

func TestNextProduct(t *testing.T) {
	tests := []struct {
		exchange string
		current  Product
		want     Product
	}{
		{"NFO", ProductNRML, ProductMIS},
		{"NFO", ProductMIS, ProductNRML},
		{"NSE", ProductMIS, ProductCNC},
		{"NSE", ProductCNC, ProductMIS},
		{"CRYPTO", ProductNRML, ProductNRML},
		{"NFO", ProductCNC, ProductNRML},
		{"XNYS", "", ProductNRML},
		{"XNYS", ProductNRML, ProductMIS},
		{"XNYS", ProductMIS, ProductCNC},
		{"XNYS", ProductCNC, ProductNRML},
		{"NSE_INDEX", "", ""},
	}
	for _, tt := range tests {
		if got := Lookup(tt.exchange).NextProduct(tt.current); got != tt.want {
			t.Errorf("%s after %q = %q, want %q", tt.exchange, tt.current, got, tt.want)
		}
	}
}

func TestNewKey(t *testing.T) {
	nfo := Ref{Exchange: "NFO", Symbol: "NIFTY29DEC2624500CE"}
	if NewKey(nfo, ProductMIS) == NewKey(nfo, ProductNRML) {
		t.Error("two products of one contract are two positions")
	}
	coin := Ref{Exchange: "CRYPTO", Symbol: "BTCUSDFUT"}
	if NewKey(coin, ProductMIS) != NewKey(coin, ProductNRML) {
		t.Error("a crypto position is one per symbol, whatever the product")
	}
	if !(Key{}).IsZero() || NewKey(coin, ProductNRML).IsZero() {
		t.Error("IsZero must be true for the zero key only")
	}
	if got := NewKey(nfo, ProductMIS).Ref(); got != nfo {
		t.Errorf("Ref() = %v, want %v", got, nfo)
	}
	if got := nfo.Name(); got != "NFO:NIFTY29DEC2624500CE" {
		t.Errorf("Name() = %q", got)
	}
}

func TestStateAt(t *testing.T) {
	open := time.Date(2026, 12, 29, 9, 15, 0, 0, Lookup("NFO").Location)
	sessions := []Session{
		{Exchange: "NFO", Open: open, Close: open.Add(6 * time.Hour)},
		// Yesterday's session of this one runs past midnight.
		{Exchange: "LATE", Open: open.Add(-12 * time.Hour), Close: open.Add(time.Hour)},
		{Exchange: "LATE", Open: open.Add(12 * time.Hour), Close: open.Add(25 * time.Hour)},
		// The server lists no exchange of indices, but if it does, that counts.
		{Exchange: "NSE", Open: open, Close: open.Add(5 * time.Hour)},
		{Exchange: "BSE", Open: open, Close: open.Add(5 * time.Hour)},
		{Exchange: "BSE_INDEX", Open: open, Close: open.Add(7 * time.Hour)},
	}
	tests := []struct {
		name     string
		exchange string
		at       time.Time
		want     MarketState
	}{
		{"at the open", "NFO", open, MarketOpen},
		{"before the open", "NFO", open.Add(-time.Second), MarketClosed},
		{"last moment", "NFO", open.Add(6*time.Hour - time.Second), MarketOpen},
		{"at the close", "NFO", open.Add(6 * time.Hour), MarketClosed},
		{"session across midnight", "LATE", open, MarketOpen},
		{"between two sessions", "LATE", open.Add(2 * time.Hour), MarketClosed},
		{"not reported", "NCDEX", open, MarketUnknown},
		{"never closes", "CRYPTO", open.Add(100 * time.Hour), MarketOpen},
		{"an index in the session", "NSE_INDEX", open, MarketOpen},
		{"an index before the open", "NSE_INDEX", open.Add(-8 * time.Minute), MarketClosed},
		{"an index in the evening", "NSE_INDEX", open.Add(11 * time.Hour), MarketClosed},
		{"an index with its own hours", "BSE_INDEX", open.Add(6 * time.Hour), MarketOpen},
		{"an index whose exchange is not reported", "MCX_INDEX", open, MarketUnknown},
		{"an index of the world", "GLOBAL_INDEX", open, MarketUnknown},
		{"an exchange nobody knows", "XNYS", open, MarketUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := StateAt(sessions, tt.exchange, tt.at); got != tt.want {
				t.Errorf("StateAt = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestLastOpen(t *testing.T) {
	open := time.Date(2026, 12, 29, 9, 15, 0, 0, Lookup("NSE").Location)
	sessions := []Session{
		{Exchange: "NSE", Open: open, Close: open.Add(6 * time.Hour)},
		{Exchange: "NSE", Open: open.AddDate(0, 0, -1), Close: open.AddDate(0, 0, -1).Add(6 * time.Hour)},
		{Exchange: "MCX", Open: open.Add(-time.Hour), Close: open.Add(time.Hour)},
	}
	for _, tt := range []struct {
		exchange string
		at, want time.Time
	}{
		{"NSE", open, open},
		{"NSE", open.Add(20 * time.Hour), open},
		{"NSE", open.Add(-time.Second), open.AddDate(0, 0, -1)},
		{"NSE_INDEX", open.Add(time.Minute), open},
		{"NSE", open.AddDate(0, 0, -5), time.Time{}},
		{"XNYS", open, time.Time{}},
	} {
		if got := LastOpen(sessions, tt.exchange, tt.at); !got.Equal(tt.want) {
			t.Errorf("%s at %v: %v, want %v", tt.exchange, tt.at, got, tt.want)
		}
	}
}

func TestParseInterval(t *testing.T) {
	tests := []struct {
		code     string
		length   time.Duration
		ok       bool
		intraday bool
	}{
		{"30s", 30 * time.Second, true, true},
		{"1m", time.Minute, true, true},
		{"15m", 15 * time.Minute, true, true},
		{"4h", 4 * time.Hour, true, true},
		{"D", 0, true, false},
		{"W", 0, true, false},
		{"M", 0, true, false},
		{"Q", 0, true, false},
		{"Y", 0, true, false},
		{"", 0, false, false},
		{"0m", 0, false, false},
		{"-5m", 0, false, false},
		{"5", 0, false, false},
		{"5x", 0, false, false},
		{"m", 0, false, false},
		{"99999999999999h", 0, false, false},
		{"23h", 23 * time.Hour, true, true},
		{"24h", 0, false, false}, // a day is D
		{"65535h", 0, false, false},
	}
	for _, tt := range tests {
		got, ok := ParseInterval(tt.code)
		if ok != tt.ok || got.Length != tt.length || got.Intraday() != tt.intraday {
			t.Errorf("ParseInterval(%q) = %+v, %v", tt.code, got, ok)
		}
		if ok && got.Code != tt.code {
			t.Errorf("ParseInterval(%q).Code = %q", tt.code, got.Code)
		}
	}
}

func TestSoldFromHoldings(t *testing.T) {
	for _, tt := range []struct {
		exchange string
		product  Product
		quantity string
		want     bool
	}{
		{"NSE", ProductCNC, "-5", true},
		{"BSE", ProductCNC, "-1", true},
		{"NSE", ProductCNC, "5", false},
		{"NSE", ProductCNC, "0", false},
		{"NSE", ProductMIS, "-5", false},
		{"NFO", ProductNRML, "-65", false},
		{"CRYPTO", ProductCNC, "-1", false}, // the product says nothing there
		{"XNYS", ProductCNC, "-5", false},
	} {
		if got := SoldFromHoldings(Ref{Exchange: tt.exchange, Symbol: "ABC"}, tt.product, decimal.RequireFromString(tt.quantity)); got != tt.want {
			t.Errorf("%s %s %s: %t", tt.exchange, tt.product, tt.quantity, got)
		}
	}
}
