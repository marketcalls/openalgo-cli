package market

import (
	"testing"

	"github.com/shopspring/decimal"
)

func TestMoneyIn(t *testing.T) {
	for _, test := range []struct {
		row      Row
		currency string
	}{
		{Row{Symbol: "NIFTY29DEC2624500CE", Exchange: "NFO", Type: "CE", LotSize: decimal.NewFromInt(65)}, "INR"},
		{Row{Symbol: "RELIANCE", Exchange: "NSE", Type: "EQ"}, "INR"},
		{Row{Symbol: "BTCUSDFUT", Exchange: "CRYPTO", Type: "PERPFUT"}, "USD"},
		{Row{Symbol: "BTCUSDTFUT", Exchange: "CRYPTO", Type: "PERPFUT"}, "USDT"},
		{Row{Symbol: "BTCINR", Exchange: "CRYPTO", Type: "SPOT"}, "INR"},
		// A dated contract does not name one, and none is claimed.
		{Row{Symbol: "BTC29DEC2690000CE", Exchange: "CRYPTO", Type: "CE"}, ""},
		{Row{Symbol: "BTC29DEC26FUT", Exchange: "CRYPTO", Type: "FUT"}, ""},
		{Row{Symbol: "ABC", Exchange: "NEWX", Type: "EQ"}, ""},
	} {
		if got := NewInstrument(test.row).MoneyIn(); got != test.currency {
			t.Errorf("%s: %q, want %q", test.row.Symbol, got, test.currency)
		}
	}
	// The day figure of the account uses the currency of the instrument, which stays as it was.
	if in := NewInstrument(Row{Symbol: "BTCUSDFUT", Exchange: "CRYPTO", Type: "PERPFUT"}); in.Currency != "" {
		t.Errorf("the currency of a perpetual was filled in: %q", in.Currency)
	}
}

func TestPointValue(t *testing.T) {
	for _, test := range []struct {
		row   Row
		value int64
		known Answer
	}{
		{Row{Symbol: "NIFTY29DEC2624500CE", Exchange: "NFO", Type: "CE"}, 1, Yes},
		{Row{Symbol: "BTCINR", Exchange: "CRYPTO", Type: "SPOT"}, 1, Yes},
		{Row{Symbol: "BTCUSDFUT", Exchange: "CRYPTO", Type: "PERPFUT"}, 0, Unknown}, // reported with a position
		{Row{Symbol: "GOLD05FEB27FUT", Exchange: "MCX", Type: "FUT"}, 0, No},
		{Row{Symbol: "USDINR29DEC26FUT", Exchange: "CDS", Type: "FUT"}, 0, No},
		{Row{Symbol: "ABC", Exchange: "NEWX", Type: "EQ"}, 0, No},
	} {
		value, known := NewInstrument(test.row).PointValue()
		if known != test.known || !value.Equal(decimal.NewFromInt(test.value)) {
			t.Errorf("%s: %s %v, want %d %v", test.row.Symbol, value, known, test.value, test.known)
		}
	}
	reported := NewInstrument(Row{Symbol: "BTCUSDFUT", Exchange: "CRYPTO", Type: "PERPFUT"}).WithReportedMultiplier(decimal.New(1, -3))
	if value, known := reported.PointValue(); known != Yes || !value.Equal(decimal.New(1, -3)) {
		t.Errorf("a reported value is %s %v", value, known)
	}
}
