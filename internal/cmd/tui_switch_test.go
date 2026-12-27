package cmd

import (
	"bytes"
	"strings"
	"testing"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// A mode is only named when the server has named it.
func TestTUINamesTheModeAtTheEnd(t *testing.T) {
	for _, tt := range []struct {
		name string
		s    *ticket.ModeSwitch
		want string
	}{
		{"over", &ticket.ModeSwitch{To: trade.ModeLive, State: ticket.SwitchEnded, Mode: trade.ModeLive, Text: ticket.ModeSentence(trade.ModeLive)}, "The server is now LIVE. Orders are real.\n"},
		{"not over", &ticket.ModeSwitch{To: trade.ModeSandbox, State: ticket.SwitchChecking, Text: "wait"}, "asked for SANDBOX mode and has not named its mode since"},
		{"not known again", &ticket.ModeSwitch{To: trade.ModeLive, State: ticket.SwitchEnded, Mode: trade.ModeSandbox}, "asked for LIVE mode and has not named its mode since"},
		{"changed by something else since", nil, "asked for another mode and has not named its mode since"},
	} {
		var out bytes.Buffer
		sayModeSwitch(&out, tt.s)
		if got := out.String(); !strings.Contains(got, tt.want) || strings.Count(got, "\n") != 1 {
			t.Errorf("%s: said %q", tt.name, got)
		}
	}
}

// Ctrl+C while a close all finishes is not the same as during any other order.
func TestWhatTheProgramWaitsFor(t *testing.T) {
	position := trade.Position{Ref: market.Ref{Exchange: "NSE", Symbol: "ABC"}}
	closing := ticket.Report{State: ticket.Sending, Lines: []ticket.SweepLine{{Position: position, End: ticket.SweepSending}}}
	closed := ticket.Report{State: ticket.Accepted, Lines: []ticket.SweepLine{{Position: position, End: ticket.SweepClosed}}}
	order := ticket.Report{State: ticket.Sending}
	for name, tt := range map[string]struct {
		reports []ticket.Report
		want    string
	}{
		"a close all":              {[]ticket.Report{order, closing}, "without one"},
		"an order":                 {[]ticket.Report{order}, "the next start looks for the order again"},
		"an order after close all": {[]ticket.Report{order, closed}, "the next start looks for the order again"},
	} {
		if got := waitingText(&ticket.Snapshot{Reports: tt.reports}); !strings.Contains(got, tt.want) {
			t.Errorf("%s: %q", name, got)
		}
	}
}
