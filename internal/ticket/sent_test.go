package ticket

import (
	"errors"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// What the position book must show after an order, before a full close may follow it.
func TestSettle(t *testing.T) {
	ended := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	at := func(after time.Duration, quantity string) trade.PositionBook {
		book := trade.PositionBook{Mode: trade.ModeLive, SentAt: ended.Add(after), At: ended.Add(after)}
		book.Rows = append(book.Rows, held(stock, market.ProductMIS, "1"))
		if quantity != "" {
			book.Rows = append(book.Rows, held(contract, market.ProductNRML, quantity))
		}
		return book
	}
	failed, empty := at(5*time.Second, ""), at(5*time.Second, "")
	failed.Err, failed.Rows, empty.Rows = errors.New("no answer"), nil, nil
	other := at(5*time.Second, "65")
	other.Mode = trade.ModeSandbox
	for name, tt := range map[string]struct {
		before, filled string // "" is unknown
		books          []trade.PositionBook
		want           bool
	}{
		"it shows the new size":                {"130", "65", []trade.PositionBook{at(2*time.Second, "65")}, true},
		"it can be an old one":                 {"130", "65", []trade.PositionBook{at(time.Second, "65")}, false},
		"it lags":                              {"130", "65", []trade.PositionBook{at(2*time.Second, "130"), at(20*time.Second, "130")}, false},
		"it is not listed any more":            {"65", "65", []trade.PositionBook{at(2*time.Second, "")}, true},
		"an empty book proves nothing":         {"65", "65", []trade.PositionBook{empty}, false},
		"a failed read proves nothing":         {"65", "65", []trade.PositionBook{failed}, false},
		"the other mode proves nothing":        {"130", "65", []trade.PositionBook{other}, false},
		"nothing was filled":                   {"130", "0", []trade.PositionBook{at(2*time.Second, "130")}, true},
		"something else traded, seen once":     {"130", "65", []trade.PositionBook{at(2*time.Second, "195")}, false},
		"something else traded, seen twice":    {"130", "65", []trade.PositionBook{at(2*time.Second, "195"), at(4*time.Second, "195")}, true},
		"something else traded, and goes on":   {"130", "65", []trade.PositionBook{at(2*time.Second, "195"), at(4*time.Second, "260")}, false},
		"the same book twice is one":           {"130", "65", []trade.PositionBook{at(2*time.Second, "195"), at(2*time.Second, "195")}, false},
		"nobody knows what to expect":          {"", "", []trade.PositionBook{at(2*time.Second, "130")}, false},
		"nobody knows what to expect, but two": {"", "", []trade.PositionBook{at(2*time.Second, "130"), at(4*time.Second, "130")}, true},
	} {
		t.Run(name, func(t *testing.T) {
			o := &sentOrder{Sought: Sought{Ref: contract, Side: trade.Sell, Product: market.ProductNRML, Quantity: d("65")}, mode: trade.ModeLive, state: Accepted, id: "1", endedAt: ended}
			o.row = trade.OrderRow{Order: trade.Order{ID: "1", Side: trade.Sell, Quantity: d("65"), Status: trade.OrderCancelled}}
			if tt.before != "" {
				o.before, o.row.Filled = decimal.NewNullDecimal(d(tt.before)), decimal.NewNullDecimal(d(tt.filled))
			}
			for _, book := range tt.books {
				o.settle(book)
			}
			if o.settled != tt.want {
				t.Errorf("settled is %v", o.settled)
			}
		})
	}
}

// Reads can arrive in another order than they were asked for.
func TestAnOlderReadDoesNotReplaceANewerOne(t *testing.T) {
	now := time.Now()
	row := func(filled string, status trade.OrderStatus) []trade.OrderRow {
		return []trade.OrderRow{{Order: trade.Order{ID: "1", Quantity: d("65"), Filled: decimal.NewNullDecimal(d(filled)), Status: status}}}
	}
	o := &sentOrder{state: Accepted, id: "1"}
	o.saw(row("30", trade.OrderOpen), now, now)
	o.saw(row("0", trade.OrderOpen), now.Add(-time.Second), now)
	if !o.row.Filled.Decimal.Equal(d("30")) {
		t.Errorf("filled is %s", o.row.Filled.Decimal)
	}
	o.saw(row("65", trade.OrderComplete), now.Add(time.Second), now)
	o.saw(row("30", trade.OrderOpen), now.Add(2*time.Second), now)
	if o.row.Status != trade.OrderComplete {
		t.Error("an order that has ended is open again")
	}
}
