package cmd

import (
	"bytes"
	"strings"
	"testing"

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
