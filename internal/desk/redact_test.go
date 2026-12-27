package desk

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// The values that every field of a snapshot is filled with.
const (
	canaryText   = "canary"
	canaryNumber = 987654321
)

// fill gives every field a canary, every list one element and every pointer a
// value.
func fill(v reflect.Value) {
	switch v.Interface().(type) {
	case decimal.Decimal:
		v.Set(reflect.ValueOf(decimal.NewFromInt(canaryNumber)))
		return
	case decimal.NullDecimal:
		v.Set(reflect.ValueOf(decimal.NewNullDecimal(decimal.NewFromInt(canaryNumber))))
		return
	case time.Time:
		return
	}
	switch v.Kind() {
	case reflect.String:
		v.SetString(canaryText)
	case reflect.Int, reflect.Int64:
		v.SetInt(canaryNumber)
	case reflect.Uint64:
		v.SetUint(canaryNumber)
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Field(i).CanSet() {
				fill(v.Field(i))
			}
		}
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fill(v.Elem())
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fill(v.Index(0))
	case reflect.Map:
		key, value := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
		fill(key)
		fill(value)
		v.Set(reflect.MakeMap(v.Type()))
		v.SetMapIndex(key, value)
	}
}

// canaries lists the fields that still hold one.
func canaries(v reflect.Value, path string) []string {
	switch value := v.Interface().(type) {
	case decimal.Decimal:
		return when(value.Equal(decimal.NewFromInt(canaryNumber)), path)
	case decimal.NullDecimal:
		return when(value.Valid, path)
	case time.Time:
		return nil
	}
	var found []string
	switch v.Kind() {
	case reflect.String:
		return when(v.String() == canaryText, path)
	case reflect.Int, reflect.Int64:
		return when(v.Int() == canaryNumber, path)
	case reflect.Uint64:
		return when(v.Uint() == canaryNumber, path)
	case reflect.Struct:
		for i := range v.NumField() {
			if field := v.Type().Field(i); field.IsExported() {
				found = append(found, canaries(v.Field(i), path+"."+field.Name)...)
			}
		}
	case reflect.Pointer:
		return canaries(v.Elem(), path)
	case reflect.Slice:
		if v.Len() == 0 {
			return nil
		}
		return canaries(v.Index(0), path)
	case reflect.Map:
		if v.Len() == 0 {
			return nil
		}
		return canaries(v.MapIndex(v.MapKeys()[0]), path)
	}
	return found
}

func when(yes bool, path string) []string {
	if yes {
		return []string{strings.TrimPrefix(path, ".")}
	}
	return nil
}

// private lists every field that must not survive. A field in neither list fails
// the test, so that whoever adds one decides.
var private = []string{
	"Server.Message", "Server.Broker", "Feed.Message",
	"Prices.Problem", "Depth.Read.Problem", "Charts.Read.Problem", "Chain.Read.Problem", "Chain.Names.Problem",
	"Unknown", "Intervals.Read.Problem", "Search.Problem",
	"Positions.Read.Problem", "Positions.Rows.Position.Quantity", "Positions.Rows.Position.AveragePrice",
	"Positions.Rows.Position.PnL", "Positions.Rows.Position.Multiplier", "Positions.Rows.Profit", "Positions.Rows.Problem",
	"Positions.Totals.Currency", "Positions.Totals.Amount",
	"Orders.Read.Problem", "Orders.Rows.Order.ID", "Orders.Rows.Order.Quantity", "Orders.Rows.Order.Filled",
	"Orders.Rows.Order.AveragePrice", "Orders.Rows.Order.Reason", "Orders.Reasons", "Orders.Rows.Order.StatusText",
	"Orders.Rows.Price", "Orders.Rows.Order.Limit", "Orders.Rows.Order.Trigger", // of a filled order, which this one is
	"Trades.Read.Problem", "Trades.Rows.Trade.OrderID", "Trades.Rows.Trade.Quantity", "Trades.Rows.Trade.Price",
	"Holdings.Read.Problem", "Holdings.Book.Rows.Quantity", "Holdings.Book.Rows.AveragePrice",
	"Holdings.Book.Rows.PnL", "Holdings.Book.Rows.PnLPercent",
	"Holdings.Book.Value", "Holdings.Book.Invested", "Holdings.Book.PnL", "Holdings.Book.PnLPercent",
	"Funds.Read.Problem", "Funds.Funds.Book.Mode", "Funds.Funds.Available", "Funds.Funds.Collateral", "Funds.Funds.Used",
	"Funds.Funds.Realized", "Funds.Funds.Unrealized", "Funds.Funds.ChargesToday",
	"GTTs.Read.Problem", "GTTs.Rows.ID", "GTTs.Rows.Legs.Quantity", "GTTs.Rows.Legs.OrderID", "GTTs.Rows.Legs.Reason",
	"Strategies.Read.Problem", "Strategies.RunsRead.Problem", "Strategies.Rows.LastPnL", "Strategies.Runs.Realized",
	"Strategies.Events.Message",
}

// public lists what may stay, by the beginning of the path.
var public = []string{
	"Seq", "Server.Mode", "Server.Switching", "Feed.Silent", "Markets", "Prices.", "Depth.", "Charts.Series.", "Chain.", "Instruments.",
	"Intervals.List.", "Search.Text", "Search.Results.",
	"Positions.Mode", "Positions.Rows.Position.Ref.", "Positions.Rows.Position.Product",
	"Positions.Rows.Position.LastPrice", "Positions.Rows.Instrument.", "Positions.Rows.Key", "Positions.NotAdded",
	"Orders.Mode", "Orders.Keys", "Orders.Rows.Order.Ref.", "Orders.Rows.Order.Product", "Orders.Rows.Order.Side",
	"Orders.Rows.Order.PriceType", "Orders.Rows.Time",
	"Trades.Mode", "Trades.Rows.Trade.Ref.", "Trades.Rows.Trade.Product", "Trades.Rows.Trade.Side", "Trades.Rows.Time",
	"Holdings.Book.Book.Mode", "Holdings.Book.Rows.Ref.", "Holdings.Book.Rows.Product", "Holdings.Book.Rows.LastPrice",
	"GTTs.Mode", "GTTs.Keys", "GTTs.Rows.Status", "GTTs.Rows.Ref.", "GTTs.Rows.Kind", "GTTs.Rows.Triggers", "GTTs.Rows.LastPrice",
	"GTTs.Rows.Legs.Side", "GTTs.Rows.Legs.Price", "GTTs.Rows.Legs.PriceType", "GTTs.Rows.Legs.Product",
	"GTTs.Rows.Created", "GTTs.Rows.Expires",
	"Strategies.Rows.", "Strategies.LastModes", "Strategies.Selected", "Strategies.Runs.", "Strategies.Events.",
}

func TestRedacted(t *testing.T) {
	var full Snapshot
	fill(reflect.ValueOf(&full).Elem())
	before := fmt.Sprintf("%+v", full)

	var left []string
	all := canaries(reflect.ValueOf(full), "")
	kept := canaries(reflect.ValueOf(*full.Redacted()), "")
	for _, path := range kept {
		if slices.Contains(private, path) {
			t.Errorf("%s is private and still there", path)
		}
	}
	for _, path := range all {
		isPrivate := slices.Contains(private, path)
		isPublic := slices.ContainsFunc(public, func(start string) bool { return strings.HasPrefix(path, start) })
		if !isPrivate && !isPublic {
			left = append(left, path)
		}
		if !isPrivate && !slices.Contains(kept, path) {
			t.Errorf("%s is public and was removed", path)
		}
	}
	if len(left) > 0 {
		t.Errorf("private or public? decide for %s", strings.Join(left, ", "))
	}
	for _, path := range private {
		if !slices.Contains(all, path) {
			t.Errorf("%s is no field any more", path)
		}
	}
	if after := fmt.Sprintf("%+v", full); after != before {
		t.Error("Redacted changed the snapshot it was called on")
	}
}

func TestRedactedKeepsWhatIsMissing(t *testing.T) {
	got := (&Snapshot{}).Redacted()
	if got.Chain != nil || got.Prices != nil || got.Orders.Rows != nil || got.Funds.Problem != "" {
		t.Errorf("something appeared in an empty snapshot: %+v", got)
	}
}

// What an order asks for may be shown, and what it paid may not.
func TestRedactedOrders(t *testing.T) {
	number := decimal.NewFromInt(100)
	tests := []struct {
		name      string
		order     trade.Order
		text      string
		showsText bool
		showsAsk  bool
	}{
		{"open", trade.Order{Status: trade.OrderOpen}, "open", true, true},
		{"partly filled", trade.Order{Status: trade.OrderOpen, Filled: decimal.NewNullDecimal(number)}, "open", true, false},
		{"complete", trade.Order{Status: trade.OrderComplete}, "complete", true, false},
		{"rejected", trade.Order{Status: trade.OrderRejected}, "rejected", true, true},
		{"a word of the broker", trade.Order{}, "queued for client 42", false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.order.StatusText, tt.order.Trigger = tt.text, number
			full := &Snapshot{Orders: Orders{Rows: []trade.OrderRow{{Order: tt.order, Price: number}}, Keys: []uint64{7}}}
			got := full.Redacted().Orders
			row, there := got.Find(7)
			if !there || (row.StatusText == tt.text) != tt.showsText || row.Price.Equal(number) != tt.showsAsk || row.Trigger.Equal(number) != tt.showsAsk {
				t.Errorf("got %+v", row)
			}
			if real, _ := full.Orders.Find(7); real.StatusText != tt.text || !real.Price.Equal(number) {
				t.Errorf("the key does not lead to the real order: %+v", real)
			}
		})
	}
}
