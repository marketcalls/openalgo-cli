package terminal

import (
	"testing"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// A position larger than one order may be is refused by the server as a whole, so the
// same key closes it in pieces.
func TestPositionsCloses(t *testing.T) {
	for _, test := range []struct {
		name, quantity string
		pieces         bool
	}{
		{"one order", "1755", false},
		{"larger than one order may be", "3900", true},
		{"short and larger", "-3900", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := sampleFrame(118, 12, false)
			f.Desk.Positions.Rows[0].Quantity = null(test.quantity)
			reviewed, _, why := newHand(t, panelOf(t, PanelPositions), f).requests("c")
			if len(reviewed) != 1 {
				t.Fatalf("c reviews %+v (%s)", reviewed, why)
			}
			split, pieces := reviewed[0].(ticket.PlaceSplit)
			if pieces != test.pieces {
				t.Fatalf("c reviews %+v", reviewed[0])
			}
			if pieces && (!split.Order.Quantity.Equal(dec("3900")) || !split.Piece.Equal(dec("1755")) || split.Order.Side != trade.ClosingSide(dec(test.quantity))) {
				t.Errorf("the pieces are %+v", split)
			}
		})
	}
}

// The freeze quantity is not known at once. Until then the position cannot be
// closed in the wrong way: the review looks again.
func TestPositionsCloseWithoutDetails(t *testing.T) {
	f := sampleFrame(118, 12, false)
	f.Desk.Positions.Rows[0].Quantity = null("3900")
	delete(f.Desk.Instruments, sampleCall)
	f.Desk.Positions.Rows[0].Instrument = market.Instrument{Ref: sampleCall}
	reviewed, _, _ := newHand(t, panelOf(t, PanelPositions), f).requests("c")
	if _, whole := reviewed[0].(ticket.Close); !whole {
		t.Errorf("c reviews %+v", reviewed)
	}
}
