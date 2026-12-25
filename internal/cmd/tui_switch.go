package cmd

import (
	"fmt"
	"io"
	"strings"

	"github.com/marketcalls/openalgo-cli/internal/ticket"
)

// sayModeSwitch says how a change of the mode went that was still running when the
// screen was closed. Nobody can see it there any more.
func sayModeSwitch(w io.Writer, s *ticket.ModeSwitch) {
	if s.Running() || s == nil || s.Text == "" {
		to := "another"
		if s != nil {
			to = strings.ToUpper(string(s.To))
		}
		fmt.Fprintf(w, "OpenAlgo was asked for %s mode and has not named its mode since. Check it with `openalgo analyzer status` before you trade.\n", to)
		return
	}
	fmt.Fprintln(w, s.Text)
}
