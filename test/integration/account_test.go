//go:build integration

package integration

import "testing"

func TestAccountFunds(t *testing.T) {
	t.Parallel()
	resp := requireSuccess(t, openalgo(t, "account", "funds"))
	data, _ := resp["data"].(map[string]any)
	requireFields(t, data, "availablecash", "utiliseddebits")
}

func TestAccountHoldings(t *testing.T) {
	t.Parallel()
	resp := requireSuccess(t, openalgo(t, "account", "holdings"))
	requireFields(t, resp, "data")
}

func TestPositionList(t *testing.T) {
	t.Parallel()
	requireSuccess(t, openalgo(t, "position", "list"))
}

func TestOrderList(t *testing.T) {
	t.Parallel()
	resp := requireSuccess(t, openalgo(t, "order", "list"))
	data, _ := resp["data"].(map[string]any)
	requireFields(t, data, "orders", "statistics")
}

func TestOrderTrades(t *testing.T) {
	t.Parallel()
	requireSuccess(t, openalgo(t, "order", "trades"))
}

func TestAccountMargin(t *testing.T) {
	t.Parallel()
	// Margin needs broker support; accept a structured error.
	openalgoJSONOrStructuredError(t, "account", "margin",
		"--positions", `[{"symbol":"SBIN","exchange":"NSE","action":"BUY","quantity":"1","product":"CNC","pricetype":"MARKET"}]`)
}

func TestAccountCharges(t *testing.T) {
	t.Parallel()
	// Worked out on the server; a structured error means SBIN is not in the
	// instrument master.
	resp, ok := openalgoJSONOrStructuredError(t, "account", "charges",
		"--symbol", "SBIN", "--exchange", "NSE", "--action", "BUY", "--product", "CNC", "--quantity", "10", "--price", "800")
	if !ok {
		return
	}
	data, _ := resp["data"].(map[string]any)
	requireFields(t, data, "segment", "trade_value", "charges")
	charges, _ := data["charges"].(map[string]any)
	requireFields(t, charges, "total", "brokerage", "taxes", "other_charges")
}
