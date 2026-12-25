//go:build darwin || linux

package cmd

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// confirm presses a key of the window that asks, until it has done its work. A figure
// that arrives in the window right before the key makes the window ask to be read again,
// and this terminal does not say whether a key is held, so the same key counts again only
// after two seconds. The screen says both.
func (r *tuiRun) confirm(key, what string, done func() bool) {
	r.t.Helper()
	for range 4 {
		r.press(key)
		if done() {
			return
		}
		time.Sleep(2 * time.Second)
		if done() {
			return
		}
	}
	r.t.Fatalf("%s did not happen, and the last words are %q", what, r.shown()[max(len(r.shown())-600, 0):])
}

// shown is everything that was written, without the control sequences.
func (r *tuiRun) shown() string { return ansi.Strip(r.Output()) }

// TestTUISwitchesTheMode switches the server to sandbox, and quits while it is on its
// way back to live.
func TestTUISwitchesTheMode(t *testing.T) {
	r := startTUI(t)
	r.WaitFor("LIVE")
	r.WaitFor("Watchlist")
	r.press("M")
	r.WaitFor("Switch the server to SANDBOX?")
	if n := len(r.server.Requests(fakeoa.TogglePath)); n != 0 {
		t.Fatal("the key alone switches")
	}
	r.WaitFor("enter switch to SANDBOX")
	r.confirm("\r", "the switch to sandbox", func() bool { return len(r.server.Requests(fakeoa.TogglePath)) == 1 })
	r.WaitFor("The server is now in SANDBOX. Orders are simulated.")
	if mode := r.server.Mode(); mode != trade.ModeSandbox {
		t.Fatalf("the server is in %s mode", mode)
	}

	// Longer than it takes to quit, also on a slow computer.
	r.server.Inject(fakeoa.TogglePath, fakeoa.Slow(10*time.Second))
	r.press("M")
	r.WaitFor("Switch the server to LIVE?")
	r.WaitFor("yes, trade with real money")
	r.confirm("y", "the yes", func() bool { return strings.Contains(r.shown(), "enter switch to LIVE") })
	if n := len(r.server.Requests(fakeoa.TogglePath)); n != 1 {
		t.Fatal("y alone switches")
	}
	r.confirm("\r", "the switch to live", func() bool { return len(r.server.Requests(fakeoa.TogglePath)) == 2 })
	r.WaitFor("SWITCHING")
	r.press("\x1b", "q")
	r.WaitFor("Quit now?")
	r.press("y")
	e := r.end()
	if e.err != nil || !strings.Contains(e.stderr, "Waiting for OpenAlgo to say which mode it is in.") || !strings.Contains(e.stderr, "The server is now LIVE. Orders are real.") {
		t.Errorf("ended with %v and said %q", e.err, e.stderr)
	}
	if n := len(r.server.Requests(fakeoa.TogglePath)); n != 2 || r.server.Mode() != trade.ModeLive {
		t.Errorf("%d requests, and the server is in %s mode", n, r.server.Mode())
	}
}
