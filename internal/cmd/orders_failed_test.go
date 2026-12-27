package cmd

import (
	"encoding/json"
	"strings"
	"testing"
)

// A hedge that was refused beside an option that was sold must not end with exit code
// 0: a script would go on with an open risk.
func TestFailedOrdersOfAList(t *testing.T) {
	basket := []string{"order", "basket", "--orders", `[{"symbol":"SBIN","exchange":"NSE","action":"BUY","quantity":1},{"symbol":"INFY","exchange":"NSE","action":"SELL","quantity":1}]`}
	split := []string{"order", "split", "--symbol", "SBIN", "--exchange", "NSE", "--action", "BUY", "--quantity", "10", "--splitsize", "5"}
	legs := []string{"option", "multi-order", "--underlying", "NIFTY", "--exchange", "NSE_INDEX", "--expiry-date", "27OCT26", "--legs", `[{"offset":"ATM","option_type":"CE","action":"BUY","quantity":65}]`}
	option := []string{"option", "order", "--underlying", "NIFTY", "--exchange", "NSE_INDEX", "--expiry-date", "27OCT26", "--offset", "ATM", "--option-type", "CE", "--action", "BUY", "--quantity", "130", "--splitsize", "65"}
	raw := []string{"api", "POST", "/basketorder", "--body", `{"orders":[]}`}
	quotes := []string{"data", "quotes", "--symbols", `[{"symbol":"SBIN","exchange":"NSE"}]`}

	const (
		placed  = `{"symbol":"SBIN","status":"success","orderid":"1"}`
		refused = `{"symbol":"INFY","status":"error","message":"insufficient funds"}`
	)
	tests := []struct {
		name    string
		args    []string
		results string
		exit    int
		want    []string // in the error
	}{
		{"all placed", basket, placed, 0, nil},
		{"some failed", basket, placed + "," + refused, 3, []string{"1 of 2 orders failed", "INFY: insufficient funds"}},
		{"all failed", basket, refused + "," + refused, 1, []string{"2 of 2 orders failed"}},
		{"through api", raw, placed + "," + refused, 3, []string{"1 of 2 orders failed"}},
		{"many failed", basket, strings.Repeat(refused+",", 5) + placed, 3, []string{"5 of 6 orders failed", "and 2 more"}},
		{"part of a split", split, `{"order_num":1,"quantity":5,"status":"success","orderid":"1"},{"order_num":2,"quantity":5,"status":"error","message":"no margin"}`, 3, []string{"1 of 2 orders failed", "order 2: no margin"}},
		{"split option order", option, `{"order_num":1,"status":"error","message":"no margin"},{"order_num":2,"status":"error","message":"no margin"}`, 1, []string{"2 of 2 orders failed"}},
		{"a leg", legs, `{"leg":1,"symbol":"NIFTY27OCT2626000CE","status":"error","message":"not listed"},{"leg":2,"status":"success","orderid":"2"}`, 3, []string{"1 of 2 orders failed", "leg 1 NIFTY27OCT2626000CE: not listed"}},
		// The server calls a leg a success when one of the orders it was split into worked.
		{"part of a leg", legs, `{"leg":1,"symbol":"NIFTY27OCT2626000CE","status":"success","split_results":[{"order_num":1,"status":"success","orderid":"1"},{"order_num":2,"status":"error","message":"no margin"}]}`, 3, []string{"1 of 2 orders failed", "leg 1 NIFTY27OCT2626000CE, order 2: no margin"}},
		{"a read has no orders", quotes, `{"symbol":"SBIN","exchange":"NSE","error":"no data"}`, 0, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reply := `{"status":"success","results":[` + tt.results + `]}`
			setupMockClients(t, 200, reply)
			t.Setenv("OPENALGO_HOST", apiClient.BaseURL) // api takes the host from the config
			stdout, err := runRoot(t, tt.args...)
			if got := exitCodeOf(err); got != tt.exit {
				t.Fatalf("exit code = %d, want %d (%v)", got, tt.exit, err)
			}
			if !json.Valid([]byte(stdout)) || strings.Count(stdout, `"status"`) != strings.Count(reply, `"status"`) {
				t.Errorf("stdout must stay the server's reply:\n%s", stdout)
			}
			for _, want := range tt.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %q, want %q in it", err, want)
				}
			}
		})
	}

	// A mistake in --jq must not hide that an order failed.
	setupMockClients(t, 200, `{"status":"success","results":[`+placed+","+refused+`]}`)
	_, stderr, err := runRootStderr(t, append(basket, "--jq", ".results[].status | tonumber")...)
	if exitCodeOf(err) != 3 || !strings.Contains(stderr, "Error: ") {
		t.Errorf("err = %v, stderr = %q", err, stderr)
	}
}
