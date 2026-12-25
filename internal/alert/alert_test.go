package alert

import (
	"testing"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/shopspring/decimal"
)

func TestDirectionFrom(t *testing.T) {
	for _, test := range []struct {
		last, level string
		want        Direction
		ok          bool
	}{
		{"100", "110", Rises, true},
		{"100", "90", Falls, true},
		{"100", "100.00", "", false},
		{"0", "90", "", false},
	} {
		got, ok := DirectionFrom(decimal.RequireFromString(test.last), decimal.RequireFromString(test.level))
		if got != test.want || ok != test.ok {
			t.Errorf("from %s to %s: %q, %t", test.last, test.level, got, ok)
		}
	}
}

func TestWaitingAndRinging(t *testing.T) {
	ref := func(symbol string) market.Ref { return market.Ref{Exchange: "NSE", Symbol: symbol} }
	s := Snapshot{Alerts: []Alert{
		{ID: "1", Ref: ref("A"), State: Waiting},
		{ID: "2", Ref: ref("B"), State: Rang},
		{ID: "3", Ref: ref("C"), State: Rang, Seen: true},
	}}
	if got := s.Waiting(); len(got) != 1 || got[0] != ref("A") {
		t.Errorf("Waiting = %v", got)
	}
	if got := s.Ringing(); len(got) != 1 || got[0].ID != "2" {
		t.Errorf("Ringing = %v", got)
	}
}
