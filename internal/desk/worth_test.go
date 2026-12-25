package desk

import (
	"testing"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// Nobody says what a point of these contracts is worth. The row of the server shows it.
func TestWorthOfAPointFromTheRow(t *testing.T) {
	tests := []struct {
		name                             string
		quantity, average, reported, pnl string
		want                             string // at a live price two points above the reported one
		wantLive                         bool
	}{
		{"long", "100", "280", "261.3", "-1870", "-1670", true},
		{"short", "-1250", "294.1", "291.5", "3250", "750", true},
		{"a rounded average", "30", "7528.33", "7517", "-340", "-280", true},
		{"with a realized part", "100", "280", "261.3", "-1370", "-1370", false},
		{"a point is worth a tenth", "100", "125000", "125100", "1000", "1000", false},
		{"a point is worth a hundred", "1", "7500", "7510", "1000", "1000", false},
		{"too near the average to tell", "100", "280", "280.1", "10", "10", false},
		{"at the average", "100", "280", "280", "0", "0", false},
	}
	ref := market.Ref{Exchange: "MCX", Symbol: "CRUDEOIL15JAN277500CE"}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newCore(Config{}, nil)
			row := trade.Position{
				Ref: ref, Product: market.ProductNRML, Quantity: decimal.NewNullDecimal(dec(tt.quantity)),
				AveragePrice: dec(tt.average), LastPrice: dec(tt.reported), PnL: decimal.NewNullDecimal(dec(tt.pnl)),
			}
			c.prices[ref] = &price{Price: Price{Last: row.LastPrice.Add(dec("2")), At: c.now}}
			in := market.Instrument{Ref: ref, TickSize: dec("0.1")}
			c.learnWorth("row", row)
			got, live := c.profit(held{Position: row}, in)
			if !got.Decimal.Equal(dec(tt.want)) || live != tt.wantLive {
				t.Errorf("got %v, live %v, want %v, live %v", got.Decimal, live, tt.want, tt.wantLive)
			}

			// What was shown once stays known when the price is back at the average.
			row.LastPrice, row.PnL = row.AveragePrice, decimal.NewNullDecimal(decimal.Zero)
			c.learnWorth("row", row)
			if _, live := c.profit(held{Position: row}, in); live != tt.wantLive {
				t.Errorf("at the average: live %v, want %v", live, tt.wantLive)
			}
			// It says nothing about the same name on another exchange.
			row.Exchange = "NCO"
			c.prices[row.Ref] = c.prices[ref]
			if _, live := c.profit(held{Position: row}, market.Instrument{Ref: row.Ref, TickSize: dec("0.1")}); live {
				t.Error("taken over for another exchange")
			}
		})
	}
}

// A contract that was traded before today carries what it made then in its profit. Two
// reports of the same position still show what a point is worth.
func TestWorthOfAPointFromTwoRows(t *testing.T) {
	type report struct{ quantity, average, last, pnl string }
	tests := []struct {
		name     string
		reports  []report
		want     string // at a live price two points above the last reported one
		wantLive bool
	}{
		// These are rows of a real server in sandbox mode, 1030 lost before.
		{"with a realized part", []report{{"100", "277", "273.9", "-1340"}, {"100", "277", "274.5", "-1280"}}, "-1080", true},
		{"short", []report{{"-100", "277", "273.9", "-720"}, {"-100", "277", "274.5", "-780"}}, "-980", true},
		{"in small steps", []report{{"100", "277", "273.9", "-1340"}, {"100", "277", "274", "-1330"}, {"100", "277", "274.1", "-1320"}, {"100", "277", "274.2", "-1310"}}, "-1110", true},
		{"one report", []report{{"100", "277", "273.9", "-1340"}}, "-1340", false},
		{"too small a move", []report{{"100", "277", "273.9", "-1340"}, {"100", "277", "274", "-1330"}}, "-1330", false},
		{"a point is worth a tenth", []report{{"100", "125000", "125100", "500"}, {"100", "125000", "125200", "1500"}}, "1500", false},
		{"the quantity changed", []report{{"100", "277", "273.9", "-1340"}, {"200", "277", "274.5", "-1280"}}, "-1280", false},
		{"the average changed", []report{{"100", "277", "273.9", "-1340"}, {"100", "276", "274.5", "-1280"}}, "-1280", false},
		{"closed and opened again between", []report{{"100", "277", "273.9", "-1340"}, {"100", "277", "274.5", "-1500"}, {"100", "277", "275.5", "-1400"}}, "-1200", true},
	}
	ref := market.Ref{Exchange: "MCX", Symbol: "CRUDEOIL15JAN277500CE"}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newCore(Config{}, nil)
			var row trade.Position
			for _, r := range tt.reports {
				row = trade.Position{
					Ref: ref, Product: market.ProductNRML, Quantity: decimal.NewNullDecimal(dec(r.quantity)),
					AveragePrice: dec(r.average), LastPrice: dec(r.last), PnL: decimal.NewNullDecimal(dec(r.pnl)),
				}
				c.learnWorth("row", row)
			}
			c.prices[ref] = &price{Price: Price{Last: row.LastPrice.Add(dec("2")), At: c.now}}
			got, live := c.profit(held{Position: row}, market.Instrument{Ref: ref, TickSize: dec("0.1")})
			if !got.Decimal.Equal(dec(tt.want)) || live != tt.wantLive {
				t.Errorf("got %v, live %v, want %v, live %v", got.Decimal, live, tt.want, tt.wantLive)
			}
		})
	}
}

// A multiplier that is known is never replaced by one from a row.
func TestWorthOfAPointThatIsKnown(t *testing.T) {
	ref := market.Ref{Exchange: "CRYPTO", Symbol: "ABCUSD"}
	c := newCore(Config{}, nil)
	row := trade.Position{Ref: ref, Quantity: decimal.NewNullDecimal(dec("10")), AveragePrice: dec("100"), LastPrice: dec("110"), PnL: decimal.NewNullDecimal(dec("100"))}
	c.learnWorth("row", row)
	c.prices[ref] = &price{Price: Price{Last: dec("120"), At: c.now}}
	got, live := c.profit(held{Position: row}, market.Instrument{Ref: ref, TickSize: dec("0.5"), Multiplier: dec("0.01")})
	if !live || !got.Decimal.Equal(dec("101")) {
		t.Errorf("got %v, live %v, want 101", got.Decimal, live)
	}
}
