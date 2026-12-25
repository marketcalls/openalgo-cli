//go:build integration

package integration

import "testing"

func TestSipFrequencies(t *testing.T) {
	t.Parallel()
	first := parseJSONMap(t, openalgo(t, "sip", "frequencies", "--jq", ".data[0]"))
	requireFields(t, first, "value", "label")
}

func TestSipBacktest(t *testing.T) {
	t.Parallel()
	// Needs price history in Historify; accept a structured error.
	resp, ok := openalgoJSONOrStructuredError(t, "sip", "backtest",
		"--symbol", "SBIN", "--start-date", daysAgo(730), "--end-date", daysAgo(5), "--amount", "5000", "--include-grids=false")
	if !ok {
		return
	}
	requireFields(t, resp, "headline", "yearly", "charges", "installments")
	if _, found := resp["start_date_heatmap"]; found {
		t.Error("--include-grids=false still returned the grids")
	}
}
