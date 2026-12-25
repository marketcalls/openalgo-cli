//go:build integration

package integration

import (
	"strings"
	"testing"
)

const testHoldings = `[{"symbol":"SBIN","weight":60},{"symbol":"INFY","weight":40}]`

func TestPortfolioBenchmarks(t *testing.T) {
	t.Parallel()
	resp := requireSuccess(t, openalgo(t, "portfolio", "benchmarks"))
	requireFields(t, resp, "data")
}

func TestPortfolioBacktest(t *testing.T) {
	t.Parallel()
	// Needs price history in Historify; accept a structured error.
	resp, ok := openalgoJSONOrStructuredError(t, "portfolio", "backtest",
		"--holdings", testHoldings, "--start-date", daysAgo(400), "--end-date", daysAgo(5))
	if ok {
		requireFields(t, resp, "meta", "equity", "metrics", "items", "costs")
	}
}

func TestPortfolioTearsheet(t *testing.T) {
	t.Parallel()
	stdout, stderr, exitCode := openalgoWithStderr(t, "portfolio", "tearsheet",
		"--holdings", testHoldings, "--start-date", daysAgo(400), "--end-date", daysAgo(5))
	if exitCode == 0 {
		if !strings.Contains(strings.ToLower(string(stdout)), "<html") {
			t.Errorf("tearsheet is not HTML: %.200s", stdout)
		}
		return
	}
	if len(stdout) != 0 {
		t.Errorf("wrote stdout on error: %.200s", stdout)
	}
	requireFields(t, parseJSONMap(t, stderr), "error", "status")
}

func TestPortfolioHoldings(t *testing.T) {
	t.Parallel()
	// Reads the broker account; accept a structured error (no login, no
	// holdings).
	resp, ok := openalgoJSONOrStructuredError(t, "portfolio", "holdings")
	if ok {
		requireFields(t, resp, "summary", "analysis", "analysis_error", "skipped", "meta")
	}
}
