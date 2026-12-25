package tui

import (
	"testing"
	"testing/synctest"

	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// The same contract can be open in both modes, so a question says which one it is
// about.
func TestQuestionNamesItsMode(t *testing.T) {
	for mode, want := range map[trade.Mode]string{
		trade.ModeLive:    "LIVE every order is real",
		trade.ModeSandbox: "SANDBOX no real orders",
	} {
		synctest.Test(t, func(t *testing.T) {
			snap := offScene()
			q := quitQuestion()
			q.Mode, snap.Mode = mode, mode
			snap.Questions = []engine.Question{q}
			start(t, snap, store.KeyTiming{}).wantPage(want)
		})
	}
}
