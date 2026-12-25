package engine

import (
	"testing"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// A snapshot nobody filled in must not claim that keys are live, that the feed
// works, or that a stop does.
func TestZeroSnapshotClaimsNothing(t *testing.T) {
	var s Snapshot
	if s.Activation.On || s.Mode != trade.ModeUnknown || s.Feed.Status == stream.Connected || s.Setup.Kind != SetupNone {
		t.Errorf("zero snapshot = %+v", s)
	}
	if (Position{}).Confirmed || (Position{}).Stop.State != StopNone || (Position{}).PnL.Money.Valid {
		t.Error("a zero position must not look confirmed, protected or valued")
	}
	if (Price{}).Source != PriceNone {
		t.Error("a zero price has no source")
	}
}

func TestSnapshotPosition(t *testing.T) {
	ref := market.Ref{Exchange: "NFO", Symbol: "NIFTY29DEC2624500CE"}
	nrml, mis := market.NewKey(ref, market.ProductNRML), market.NewKey(ref, market.ProductMIS)
	s := Snapshot{Positions: []Position{{Key: nrml, Busy: "closing"}}}
	if got, ok := s.Position(nrml); !ok || got.Busy != "closing" {
		t.Errorf("Position = %+v, %v", got, ok)
	}
	if _, ok := s.Position(mis); ok {
		t.Error("the other product is another position")
	}
	if _, ok := s.Position(s.Selected); ok {
		t.Error("nothing is selected, so nothing may be found")
	}
}
