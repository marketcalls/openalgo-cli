//go:build integration

package integration

import "testing"

func TestSectorOptions(t *testing.T) {
	t.Parallel()
	resp := requireSuccess(t, openalgo(t, "sector", "options"))
	data, _ := resp["data"].(map[string]any)
	requireFields(t, data, "benchmarks", "timeframes", "exchanges", "sectors")
}

func TestSectorRotation(t *testing.T) {
	t.Parallel()
	// Needs price history in Historify; accept a structured error.
	resp, ok := openalgoJSONOrStructuredError(t, "sector", "rotation")
	if !ok {
		return
	}
	data, _ := resp["data"].(map[string]any)
	requireFields(t, data, "benchmark", "timeframe", "instruments", "unavailable")
}
