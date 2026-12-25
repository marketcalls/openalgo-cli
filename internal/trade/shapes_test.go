package trade

import (
	"strings"
	"testing"
)

// One broker lists the triggers of a pair from low to high and its legs with the
// target first. A change that takes the wrong limit for the stop can never trade.
func TestLimitsOfAPairBelongToTheirTriggers(t *testing.T) {
	for _, tt := range []struct {
		name           string
		triggers, legs string
		below, above   string // the limits as they are taken, "0" for one that is not clear
	}{
		{"in the order of the triggers", "1470,1530", "1469,1531", "1469", "1531"},
		{"both from high to low", "1530,1470", "1531,1469", "1469", "1531"},
		{"the target first", "1470,1530", "1530,1469", "1469", "1530"},
		{"the target first, for a buy", "1470,1530", "1531,1471", "1471", "1531"},
		{"the triggers as limits, the target first", "1470,1530", "1530,1470", "1470", "1530"},
		{"the same limit twice", "1470,1530", "1400,1400", "1400", "1400"},
		{"both limits below both triggers", "1470,1530", "1469,1460", "0", "0"},
		{"both limits below both triggers, the other way around", "1470,1530", "1460,1469", "0", "0"},
		{"both limits above both triggers", "1470,1530", "1531,1540", "0", "0"},
		{"without limits", "1470,1530", "0,0", "0", "0"},
		{"one limit is missing", "1470,1530", "1469,0", "1469", "0"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			first, second, _ := strings.Cut(tt.legs, ",")
			c, _ := newStub(t, only("/gttorderbook", says(200, `{"status":"success","data":[{"trigger_id":"1","trigger_type":"two-leg","status":"active",
				"symbol":"ABC","exchange":"NSE","trigger_prices":[`+tt.triggers+`],"legs":[
				{"action":"SELL","quantity":40,"price":`+first+`,"pricetype":"LIMIT","product":"CNC"},
				{"action":"SELL","quantity":40,"price":`+second+`,"pricetype":"LIMIT","product":"CNC"}]}]}`)))
			row := c.GTTs(t.Context()).Rows[0]
			if !row.Triggers[0].Equal(dec("1470")) || !row.Triggers[1].Equal(dec("1530")) {
				t.Errorf("triggers %v", row.Triggers)
			}
			if !row.Legs[0].Price.Equal(dec(tt.below)) || !row.Legs[1].Price.Equal(dec(tt.above)) {
				t.Errorf("limits %s and %s, want %s and %s", row.Legs[0].Price, row.Legs[1].Price, tt.below, tt.above)
			}
			if !row.Legs[0].Quantity.Equal(dec("40")) || row.Legs[1].Side != Sell {
				t.Errorf("got %+v", row.Legs)
			}
		})
	}
}

// The server makes one blank row of an order book that its broker did not send.
func TestABlankRowIsNoOrder(t *testing.T) {
	const (
		blank    = `{"orderid":"","symbol":"","exchange":"","action":"","quantity":0,"price":0.0,"trigger_price":0.0,"pricetype":"","product":"","order_status":"","timestamp":""}`
		order    = `{"orderid":"1","symbol":"ABC","exchange":"NSE","action":"BUY","quantity":1,"price":100,"pricetype":"LIMIT","product":"CNC","order_status":"open"}`
		nameless = `{"orderid":"","symbol":"ABC","exchange":"NSE","action":"BUY","quantity":1,"price":100,"pricetype":"LIMIT","product":"CNC","order_status":"open"}`
	)
	for name, tt := range map[string]struct {
		rows string
		want int
	}{
		"only a blank one":            {blank, 0},
		"an order beside a blank one": {order + "," + blank, 1},
		"an order without a number":   {nameless, 1},
	} {
		t.Run(name, func(t *testing.T) {
			c, _ := newStub(t, only("/orderbook", says(200, `{"data":{"orders":[`+tt.rows+`]},"status":"success"}`)))
			if got := c.OrderRows(t.Context()); got.Err != nil || len(got.Rows) != tt.want {
				t.Errorf("OrderRows: got %+v", got)
			}
			if got := c.OrderBook(t.Context()); got.Err != nil || len(got.Orders) != tt.want {
				t.Errorf("OrderBook: got %+v", got)
			}
		})
	}
}
