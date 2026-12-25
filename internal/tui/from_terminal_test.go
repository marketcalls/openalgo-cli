package tui

import (
	"log/slog"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// These tests are about the scalper that the trading terminal has opened.

// The line of keys says where q goes, and no other key is cut for that.
func TestTheHintForGoingBack(t *testing.T) {
	for _, s := range scenes() {
		if s.name != "single-on" && s.name != "options-live-on" {
			continue
		}
		for width := 80; width <= 200; width++ {
			for lines := 1; lines <= 2; lines++ {
				draw := func(from bool) string {
					m := newModel(Config{Engine: newFakeEngine(s.snap), Timings: &fakeTimings{}, Log: slog.New(slog.DiscardHandler), NoColor: true, FromTerminal: from})
					snap := s.snap
					m.snap, m.width, m.height = &snap, width, 40
					return ansi.Strip(strings.Join(m.hints(lines), "\n"))
				}
				alone, from := draw(false), draw(true)
				if !strings.Contains(alone, "q quit") {
					continue // it does not fit there either
				}
				back := strings.TrimRight(from[strings.Index(from, "q ")+2:], " ")
				if !slices.Contains(quitHints, back) {
					t.Errorf("%s at %d in %d lines ends with %q", s.name, width, lines, back)
				}
				if width >= 120 && lines == 2 && back != quitHints[0] {
					t.Errorf("%s at %d has room for more than %q", s.name, width, back)
				}
				if before, _, _ := strings.Cut(alone, "q quit"); !strings.HasPrefix(from, before) {
					t.Errorf("%s at %d: the other keys are\n%s\nwant\n%s", s.name, width, from, before)
				}
			}
		}
	}
}

func TestTheHelpForGoingBack(t *testing.T) {
	for _, from := range []bool{false, true} {
		m := newModel(Config{Engine: newFakeEngine(optionsScene()), Timings: &fakeTimings{}, Log: slog.New(slog.DiscardHandler), NoColor: true, FromTerminal: from})
		for _, width := range []int{76, 100} {
			text := ansi.Strip(strings.Join((&help{}).view(m, width, 200), "\n"))
			if got := strings.Contains(text, "go back to the trading terminal; Ctrl+C ends both"); got != from {
				t.Errorf("opened from the terminal: %t, says that q goes back: %t\n%s", from, got, text)
			}
		}
	}
}

// Both q and ctrl+c ask the engine to end, but only q goes back.
func TestHowTheScreenIsLeft(t *testing.T) {
	const pause = 500 * ms
	for _, test := range []struct {
		name  string
		steps []any
		want  Leaving
	}{
		{"q", []any{"q", pause}, Leaving{Key: "q"}},
		{"ctrl+c", []any{"\x03", pause}, Leaving{Everything: true, Key: "ctrl+c"}},
		{"ctrl+c in a window", []any{"?", pause, "\x03", pause}, Leaving{Everything: true, Key: "ctrl+c"}},
		{"q after a ctrl+c that did not end it", []any{"\x03", pause, "q", pause}, Leaving{Key: "q"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := startWith(t, offScene(), typical, Config{FromTerminal: true, LastKey: "K"})
				s.do(2 * time.Second)
				s.do(test.steps...)
				s.fake.finish()
				if err := <-s.ended; err != nil {
					t.Fatal(err)
				}
				if got := *s.model.leaving.Load(); got != test.want {
					t.Errorf("left with %+v, want %+v", got, test.want)
				}
				if did := s.did(); len(did) == 0 || did[len(did)-1] != "Quit" {
					t.Errorf("the engine was asked to %q", did)
				}
			})
		})
	}
}

// Keys that were pressed for the terminal are held down or arrive late. None may do
// anything here, and least of all lead to an order.
func TestKeysOfTheTerminalDoNothing(t *testing.T) {
	const pause = 500 * ms
	for _, test := range []struct {
		name  string
		last  string
		steps []any
		want  []string
	}{
		{"typed ahead", "K", []any{"a", 30 * ms, enter, 30 * ms, enter, "x", "q", 100 * ms, "[", "+", pause}, nil},
		{"an enter that is held", "enter", join(held(enter, 500*ms, 30*ms, 4*time.Second), "a", pause, enter, pause), nil},
		{"an arrow that is held", "down", held(down, 500*ms, 30*ms, 4*time.Second), nil},
		{"a key a moment later", "K", []any{1100 * ms, "q", pause}, []string{"Quit"}},
		{"the same key twice", "K", []any{1100 * ms, "+", 100 * ms, "+", pause}, []string{"lots +1", "lots +1"}},
		{"a held q", "q", append(held("q", 500*ms, 30*ms, 4*time.Second), 2100*ms), nil},
		{"a q after that", "q", append(held("q", 500*ms, 30*ms, 4*time.Second), 2100*ms, "q", pause), []string{"Quit"}},
		{"ctrl+c works at once", "K", []any{"\x03", pause}, []string{"Quit"}},
		{"a terminal that reports", "K", []any{kitty, 1100 * ms, xRepeat, 30 * ms, xRepeat, 30 * ms, xRelease, "\x1b[113;1:1;113u", pause}, []string{"Quit"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := startWith(t, offScene(), typical, Config{FromTerminal: true, LastKey: test.last})
				s.do(test.steps...)
				if did := s.did(); !slices.Equal(did, test.want) {
					t.Errorf("the engine was asked to %q, want %q", did, test.want)
				}
			})
		})
	}
	// Scalping cannot be on so soon, but if it were, Esc turns it off.
	synctest.Test(t, func(t *testing.T) {
		s := startWith(t, optionsScene(), typical, Config{FromTerminal: true, LastKey: "esc"})
		s.do(up, 30*ms, esc, pause)
		if did := s.did(); !slices.Equal(did, []string{offByTrader}) {
			t.Errorf("the engine was asked to %q", did)
		}
	})
}

// A scalper that was started by itself takes keys at once, as ever.
func TestTheScalperAloneTakesKeysAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := startWith(t, offScene(), typical, Config{})
		s.do("q", 500*ms)
		if did := s.did(); !slices.Equal(did, []string{"Quit"}) {
			t.Errorf("the engine was asked to %q", did)
		}
	})
}
