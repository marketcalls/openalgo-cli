// Package terminal draws the full trading terminal and turns keys into requests to
// the packages that do the work.
//
// It may read snapshots, keep what is only about the screen (focus, scrolling, what
// is typed), and call desk.Desk, ticket.Tickets, alert.Alerts and prefs.Store. It
// may not use the network or the disk, wait for anything, start a goroutine that
// trades, or build an order that a ticket did not review.
//
// The package is made of one shell and many panels. The shell owns the program:
// keys, focus, layout, notices, the common dialogs and the privacy switch. A panel
// fills one rectangle and knows nothing about the others. Each panel lives in its
// own file, panel_<name>.go, and adds itself to the registry there, so that nobody
// has to edit a file of somebody else to add one. Unexported names in such a file
// begin with the name of the panel, since all of them share this package.
//
// Everything in this package but Run and Register is called from one goroutine.
package terminal

import (
	"errors"
	"log/slog"
	"os"

	"github.com/marketcalls/openalgo-cli/internal/alert"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
)

// Config is what Run needs. The caller starts Run of the desk, the tickets and the
// alerts before, and ends them after.
type Config struct {
	Desk    desk.Desk
	Tickets ticket.Tickets
	Alerts  alert.Alerts
	Prefs   prefs.Store
	Log     *slog.Logger
	// Notices are shown at the start until dismissed, such as that stops of the
	// scalper do not run while this terminal is open.
	Notices []Notice
	// Kept is what the terminal still knew when it was left for the scalper, and LastKey
	// the key that has ended the scalper. Both are empty when there was no scalper.
	Kept    *Kept
	LastKey string
	NoColor bool
	// Done, when set, ends Run when it is closed: a signal has ended the program.
	Done <-chan struct{}
	// Env is the environment, for the name and the abilities of the terminal.
	Env []string
	// Input and Output are the terminal.
	Input  *os.File
	Output *os.File
}

// Notice is something that the trader should know at the start.
type Notice struct {
	Level ticket.Level
	Text  string
	// Hidden is shown instead while the privacy switch is on. It is empty when nothing
	// in Text is private.
	Hidden string
}

// ErrClosed is returned by Run when the terminal window is gone.
var ErrClosed = errors.New("the terminal was closed")

// The sizes that decide the layout.
const (
	// MinWidth and MinHeight are the smallest screen. A smaller one shows only a
	// request to make the window larger, the mode, and nothing private.
	MinWidth  = 80
	MinHeight = 24
	// WideWidth and WideHeight are the least for several panes. Below either, the
	// focused pane has the whole screen and the others are named above it.
	WideWidth  = 110
	WideHeight = 32
)
