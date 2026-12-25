package tui

import (
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

const (
	f8                    = "\x1b[19~"
	bigMPress, bigMRepeat = "\x1b[109:77;2:1;77u", "\x1b[109:77;2:2;77u"
	yPress, yRelease      = "\x1b[121;1:1;121u", "\x1b[121;1:3u"
	enterPress, enterRel  = "\x1b[13;1:1u", "\x1b[13;1:3u"
	enterRepeat           = "\x1b[13;1:2u"

	toLive, toSandbox = "switch to live", "switch to sandbox"
)

// switchScene is a screen with scalping off, in a mode that can be left.
func switchScene(mode trade.Mode) engine.Snapshot {
	s := offScene()
	s.Mode = mode
	s.Switch = engine.Switch{To: trade.ModeLive, Leaves: engine.Leaves{Known: true, Positions: 1, Stops: 1}}
	if mode == trade.ModeLive {
		s.Switch = engine.Switch{To: trade.ModeSandbox, Leaves: engine.Leaves{Known: true, Positions: 2}}
	}
	return s
}

// shown is the whole screen, and the window that is open as it is when nothing cuts it. Both
// are drawn where the program draws, because drawing uses and changes the model.
func (s *session) shown() (page, window []string) {
	s.t.Helper()
	s.do(func(m *model) {
		page = m.page()
		if m.popup != nil {
			window = m.popup.view(m, m.width-4, m.height-3)
		}
	})
	return page, window
}

func (s *session) page() string {
	s.t.Helper()
	page, _ := s.shown()
	return ansi.Strip(strings.Join(page, "\n"))
}

// flow is a screen or a window as running text, without its frame.
func flow(lines []string) string {
	text := strings.NewReplacer("┃", " ", "━", " ").Replace(ansi.Strip(strings.Join(lines, "\n")))
	return strings.Join(strings.Fields(text), " ")
}

// wantPage looks for texts in the window that is open, and on the whole screen.
func (s *session) wantPage(parts ...string) {
	s.t.Helper()
	lines, window := s.shown()
	page := flow(lines) + "\n" + flow(window)
	for _, part := range parts {
		if !strings.Contains(page, part) {
			s.t.Errorf("the screen does not say %q:\n%s", part, s.page())
		}
	}
}

func change(edit func(*engine.Snapshot)) func(*session) {
	return func(s *session) { s.fake.change(edit) }
}

// TestSwitchKeys types into the window. Nothing but one deliberate press may
// switch.
func TestSwitchKeys(t *testing.T) {
	const pause = 2 * time.Second
	live, sandbox := switchScene(trade.ModeLive), switchScene(trade.ModeSandbox)
	on := optionsScene()
	on.Switch = engine.Switch{To: trade.ModeSandbox, Blocked: "keyboard scalping is on, press Esc first"}
	blocked := switchScene(trade.ModeLive)
	blocked.Switch.Blocked = "the BUY order of NIFTY29DEC2624500CE is on its way, wait for the answer"
	block := change(func(s *engine.Snapshot) { s.Switch.Blocked = "a press waits" })
	unblock := change(func(s *engine.Snapshot) { s.Switch.Blocked = "" })
	more := change(func(s *engine.Snapshot) { s.Switch.Leaves.Positions++ })
	fast := store.KeyTiming{Delay: 250 * ms, Gap: 30 * ms}

	tests := []struct {
		name   string
		snap   engine.Snapshot
		timing store.KeyTiming
		steps  []any
		want   []string
		shows  string // on screen at the end, or "" when no window may be open
	}{
		// Opening.
		{"M opens a question", live, typical, []any{"M", pause}, nil, "SWITCH THE SERVER TO SANDBOX?"},
		{"F8 opens a question", sandbox, typical, []any{f8, pause}, nil, "SWITCH THE SERVER TO LIVE?"},
		{"M in a terminal that reports keys", live, typical, []any{kitty, bigMPress, pause}, nil, "SWITCH THE SERVER TO SANDBOX?"},
		{"m does nothing", live, typical, []any{"m", pause}, nil, ""},
		{"esc closes it", live, typical, []any{"M", pause, esc, pause}, nil, ""},
		{"M again does not switch", live, typical, []any{"M", pause, "M", pause, f8, pause}, nil, "SWITCH THE SERVER TO SANDBOX?"},
		{"pasted", live, typical, []any{pasteOn + "M" + pasteOff, pause}, nil, ""},
		{"pasted by a terminal that does not say so", live, typical, []any{"NIFTY M\r", pause}, nil, ""},
		{"with scalping on", on, typical, []any{"M", pause, f8, pause}, nil, ""},
		{"not over another window", live, typical, []any{"?", pause, "M", pause, f8, pause}, nil, "turn keyboard scalping on"},

		// Confirming.
		{"to sandbox", live, typical, []any{"M", pause, enter}, []string{toSandbox}, "SWITCHING TO SANDBOX"},
		{"to live", sandbox, typical, []any{"M", pause, "y", pause, enter}, []string{toLive}, "SWITCHING TO LIVE"},
		{"to live in a terminal that reports keys", sandbox, typical, []any{kitty, f8, pause, yPress, 90 * ms, yRelease, pause, enterPress, 90 * ms, enterRel}, []string{toLive}, "SWITCHING TO LIVE"},
		{"to live without y", sandbox, typical, []any{"M", pause, enter, pause, enter, pause}, nil, "Press y if you want real orders."},
		{"y shows the line for enter", sandbox, typical, []any{"M", pause, "y", pause}, nil, "Enter switches the server to LIVE."},
		{"y alone does nothing on the way to sandbox", live, typical, []any{"M", pause, "y", pause}, nil, "SWITCH THE SERVER TO SANDBOX?"},
		{"only once", live, typical, []any{"M", pause, enter, pause, enter, pause, enter, pause}, []string{toSandbox}, "SWITCHING TO SANDBOX"},

		// What does not count.
		{"enter at once", live, typical, []any{"M", 100 * ms, enter, pause}, nil, "SWITCH THE SERVER TO SANDBOX?"},
		{"enter at once after y", sandbox, typical, []any{"M", pause, "y", 100 * ms, enter, pause}, nil, "SWITCH THE SERVER TO LIVE?"},
		{"M and enter in one piece", live, typical, []any{"M\r", pause}, nil, "SWITCH THE SERVER TO SANDBOX?"},
		{"y and enter in one piece", sandbox, typical, []any{"M", pause, "y\r", pause}, nil, "Press y if you want real orders."},
		{"pasted into the window", sandbox, typical, []any{"M", pause, pasteOn + "y\r" + pasteOff, pause, enter, pause}, nil, "Press y if you want real orders."},
		{"a held enter", live, typical, join("M", 100*ms, held(enter, 375*ms, 90*ms, 5*time.Second)), nil, "SWITCH THE SERVER TO SANDBOX?"},
		{"a held enter in a fast terminal", live, fast, join("M", 100*ms, held(enter, 250*ms, 30*ms, 5*time.Second)), nil, "SWITCH THE SERVER TO SANDBOX?"},
		{"a held enter in an unknown terminal", live, store.KeyTiming{}, join("M", 100*ms, held(enter, 1500*ms, 90*ms, 5*time.Second)), nil, "SWITCH THE SERVER TO SANDBOX?"},
		{"a held enter that is reported", live, typical, []any{kitty, bigMPress, 100 * ms, enterPress, 500 * ms, enterRepeat, 500 * ms, enterRepeat, pause, enterRepeat}, nil, "SWITCH THE SERVER TO SANDBOX?"},
		{"a mouse", live, typical, []any{"M", pause, "\x1b[<0;60;20M\x1b[<0;60;20m", pause, wheelUp, pause}, nil, "SWITCH THE SERVER TO SANDBOX?"},
		{"a name typed without a text field", live, typical, join("M", pause, typed("IDCPNIFTY"), enter, pause), nil, "SWITCH THE SERVER TO SANDBOX?"},
		{"a name with y in it", sandbox, typical, join("M", 400*ms, typed("ystock"), enter, pause), nil, "Press y if you want real orders."},
		{"a letter after y", sandbox, typical, []any{"M", pause, "y", pause, "z", pause, enter, pause}, nil, "Press y if you want real orders."},
		{"a real enter after all that", live, typical, join("M", pause, typed("IDCPNIFTY"), enter, pause, pause, enter), []string{toSandbox}, "SWITCHING TO SANDBOX"},

		// Its content changes.
		{"refused", blocked, typical, []any{"M", pause, "y", pause, enter, pause}, nil, "Not now: the BUY order of NIFTY29DEC2624500CE is on its way"},
		{"refused for a while", live, typical, []any{"M", pause, block, pause, enter, pause, unblock, 100 * ms, enter, pause}, nil, "SWITCH THE SERVER TO SANDBOX?"},
		{"possible again", live, typical, []any{"M", pause, block, pause, unblock, pause, enter}, []string{toSandbox}, "SWITCHING TO SANDBOX"},
		{"y is asked again when it was refused", sandbox, typical, []any{"M", pause, "y", pause, block, pause, unblock, pause, enter, pause}, nil, "Press y if you want real orders."},
		{"y is asked again when more is open", sandbox, typical, []any{"M", pause, "y", pause, more, pause, enter, pause}, nil, "Press y if you want real orders."},
		{"enter just after more is open", live, typical, []any{"M", pause, more, 100 * ms, enter, pause}, nil, "SWITCH THE SERVER TO SANDBOX?"},

		// The keys that must always work.
		{"F6 and F7", live, typical, []any{"M", pause, f6, pause, f7, pause}, []string{"close all", "cancel all"}, "SWITCH THE SERVER TO SANDBOX?"},
		{"F6, F7 and esc at once", live, typical, []any{"M", f6, f7, esc, pause}, []string{"close all", "cancel all"}, ""},
		{"F6 while it runs", live, typical, []any{"M", pause, enter, pause, f6, pause}, []string{toSandbox, "close all"}, "SWITCHING TO SANDBOX"},
		{"q quits", live, typical, []any{"M", pause, "q", pause}, []string{"Quit"}, "SWITCH THE SERVER TO SANDBOX?"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := start(t, test.snap, test.timing)
				s.do(test.steps...)
				if got := s.did(); !slices.Equal(got, test.want) {
					t.Errorf("did %q, want %q", got, test.want)
				}
				if test.shows == "" && s.model.popup != nil {
					t.Errorf("a window is open:\n%s", s.page())
				}
				s.wantPage(test.shows)
			})
		})
	}
}

// TestSwitchSaysWhy checks that a key that does nothing says so.
func TestSwitchSaysWhy(t *testing.T) {
	on := optionsScene()
	tests := []struct {
		name  string
		snap  engine.Snapshot
		steps []any
		says  string
	}{
		{"M with scalping on", on, []any{"M"}, "scalping is on, press Esc first to switch the mode: M ignored"},
		{"F8 with scalping on", on, []any{f8}, "scalping is on, press Esc first to switch the mode: F8 ignored"},
		{"no y", switchScene(trade.ModeSandbox), []any{"M", time.Second, enter}, "press y first: Enter ignored"},
		{"too early", switchScene(trade.ModeLive), []any{"M", 100 * ms, enter}, "read it and press again: Enter ignored"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := start(t, test.snap, typical)
				s.do(append(test.steps, 100*ms)...)
				s.wantPage(test.says)
				if did := s.did(); len(did) > 0 {
					t.Errorf("did %q", did)
				}
			})
		})
	}
}

// TestNoLetterOfASearchOpensTheSwitch types every letter and F8 into the search.
func TestNoLetterOfASearchOpensTheSwitch(t *testing.T) {
	for _, first := range []string{"", kitty} {
		synctest.Test(t, func(t *testing.T) {
			s := start(t, switchScene(trade.ModeLive), typical)
			s.do(first, "/", 500*ms)
			for r := 'A'; r <= 'Z'; r++ {
				s.do(string(r), 60*ms, string(r+'a'-'A'), 60*ms)
			}
			s.do(f8, 100*ms, "MIDCPNIFTY", 100*ms, typedAll("Mm"), pasteOn+"M-M"+pasteOff, time.Second)
			box, ok := s.model.popup.(*searchBox)
			if !ok {
				t.Fatalf("the search is gone, %T is open", s.model.popup)
			}
			if !strings.Contains(strings.ToUpper(box.text), "M") {
				t.Errorf("M did not reach the text field: %q", box.text)
			}
			for _, did := range s.did() {
				if !strings.HasPrefix(did, "search ") {
					t.Errorf("did %q", did)
				}
			}
		})
	}
}

func typedAll(text string) func(*session) { return func(s *session) { s.do(typed(text)...) } }

// TestSwitchWindowEnds changes the mode while the question is open. It must never
// become a question about the other direction.
func TestSwitchWindowEnds(t *testing.T) {
	changed := func(s *engine.Snapshot) {
		s.Mode, s.Switch.To = trade.ModeSandbox, trade.ModeLive
	}
	lost := func(s *engine.Snapshot) { s.Switch = engine.Switch{Blocked: "the server may be changing"} }
	back := func(s *engine.Snapshot) {
		s.Mode, s.Switch = trade.ModeLive, engine.Switch{To: trade.ModeSandbox}
	}
	for name, test := range map[string]struct {
		edit func(*engine.Snapshot)
		says string
	}{
		"another mode": {changed, "The server is in SANDBOX mode now. Something else has changed it"},
		"not certain":  {lost, "The mode of the server is not certain any more"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := start(t, switchScene(trade.ModeLive), typical)
				s.do("M", time.Second, change(test.edit), 2*time.Second)
				s.wantPage(test.says)
				s.do("y", 2*time.Second, enter, 2*time.Second)
				s.do(change(back), 2*time.Second, enter, 2*time.Second) // it stays ended
				s.wantPage(test.says)
				if did := s.did(); len(did) > 0 {
					t.Errorf("did %q", did)
				}
				s.do(esc, 500*ms)
				if s.model.popup != nil {
					t.Error("Esc does not close it")
				}
			})
		})
	}

	t.Run("not known when it was opened", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			snap := switchScene(trade.ModeLive)
			snap.Mode, snap.Switch = trade.ModeUnknown, engine.Switch{Blocked: "the server has not said yet"}
			s := start(t, snap, typical)
			s.do("M", time.Second, change(back), 2*time.Second, enter, 2*time.Second)
			s.wantPage("The server cannot be switched now: the server has not said yet.")
			if did := s.did(); len(did) > 0 {
				t.Errorf("did %q", did)
			}
		})
	})
}

func runs(to trade.Mode) func(*engine.Snapshot) {
	return func(s *engine.Snapshot) {
		s.Mode, s.Day = trade.ModeUnknown, nil
		s.Switch = engine.Switch{
			To: to, Running: true, Since: s.At, Asked: 1, Blocked: "a switch is already running",
			Text: "the server was asked, waiting for its answer",
		}
	}
}

// TestSwitchOnScreen follows a switch from the question to the end.
func TestSwitchOnScreen(t *testing.T) {
	ends := func(mode trade.Mode, result string) func(*engine.Snapshot) {
		return func(s *engine.Snapshot) {
			to := trade.ModeLive
			if mode == trade.ModeLive {
				to = trade.ModeSandbox
			}
			s.Mode, s.Switch = mode, engine.Switch{To: to, Asked: 1, Result: result}
		}
	}
	firstLines := func(s *session) string { return strings.Join(strings.Split(s.page(), "\n")[:2], "\n") }
	start := func(t *testing.T) *session {
		s := start(t, switchScene(trade.ModeSandbox), typical)
		s.do("M", time.Second, "y", time.Second, enter, 100*ms)
		s.wantPage("SWITCHING TO LIVE")
		s.do(change(runs(trade.ModeLive)), 5*time.Second)
		s.wantPage("The server was asked, waiting for its answer.", "nothing is sent: no order, no close, no cancel, no stop")
		lines := firstLines(s)
		if !strings.Contains(lines, " SWITCHING ") || strings.Contains(lines, " LIVE ") && !strings.Contains(lines, "SWITCHING to LIVE ") || strings.Contains(lines, "SANDBOX") {
			t.Errorf("the first lines are:\n%s", lines)
		}
		return s
	}

	t.Run("done", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := start(t)
			s.do(change(ends(trade.ModeLive, "")), time.Second)
			if s.model.popup != nil {
				t.Errorf("the window is still open:\n%s", s.page())
			}
			if lines := firstLines(s); !strings.Contains(lines, " LIVE ") || !strings.Contains(lines, "KEYBOARD SCALPING OFF") {
				t.Errorf("the first lines are:\n%s", lines)
			}
		})
	})
	t.Run("with a result", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := start(t)
			s.do(change(ends(trade.ModeSandbox, "The server is now in SANDBOX. Orders are simulated. It did not make this switch: approval is on")), time.Second)
			s.wantPage("The mode now SANDBOX no real orders", "It did not make this switch: approval is on")
			s.do(enter, 2*time.Second, "y", 2*time.Second, enter, 2*time.Second)
			if did := s.did(); !slices.Equal(did, []string{toLive}) {
				t.Errorf("did %q", did)
			}
			s.do(change(ends(trade.ModeLive, "The server is now in SANDBOX. Orders are simulated.")), time.Second)
			s.wantPage("The mode of the server has changed again.")
		})
	})
	t.Run("closed meanwhile", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := start(t)
			s.do(esc, time.Second)
			if s.model.popup != nil || !strings.Contains(firstLines(s), " SWITCHING ") {
				t.Errorf("want no window and SWITCHING:\n%s", s.page())
			}
			s.do("M", time.Second) // it says what runs, and asks nothing
			s.wantPage("Not now: a switch is already running")
		})
	})
	t.Run("the engine is full", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := s0(t)
			s.fake.set(func(f *fakeEngine) { f.full = true })
			s.do(enter, 100*ms)
			s.wantPage("SWITCH THE SERVER TO SANDBOX?", "NOT DONE, press again")
		})
	})
	t.Run("the engine does not answer", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := s0(t)
			s.fake.set(func(f *fakeEngine) { f.stopped = true })
			s.do(5*time.Second, enter, 100*ms)
			if did := s.did(); len(did) > 0 {
				t.Errorf("did %q", did)
			}
		})
	})
}

// s0 is a session with the question about the sandbox open.
func s0(t *testing.T) *session {
	s := start(t, switchScene(trade.ModeLive), typical)
	s.do("M", time.Second)
	return s
}

// TestSwitchWindowSays checks what the question tells in both directions, with and
// without colors, in the smallest window.
func TestSwitchWindowSays(t *testing.T) {
	var drawn *model
	open := func(m *model) { drawn = m; m.pressSwitch("M", false) }
	confirmed := func(m *model) { open(m); m.popup.(*modeSwitch).yes = true }
	edit := func(mode trade.Mode, edit func(*engine.Switch)) engine.Snapshot {
		s := switchScene(mode)
		edit(&s.Switch)
		return s
	}
	never := []string{"Enter switch to LIVE", "Enter switches"}
	for _, test := range []struct {
		scene
		says, not []string
	}{
		{scene{"to sandbox", switchScene(trade.ModeLive), open}, []string{
			"The mode now LIVE every order is real", "The mode after SANDBOX no real orders", "This is for the whole server.",
			"are then simulated: strategies, webhooks, other windows, scripts.", "What is open in LIVE stays at the broker, and is not watched here:",
			"Positions 2", "Open orders 0 placed here, others not known", "Standing orders not known", "Stops run here 0", "Enter switch to SANDBOX Esc cancel",
		}, nil},
		{scene{"to live", switchScene(trade.ModeSandbox), open}, []string{
			"The mode now SANDBOX no real orders", "The mode after LIVE every order is real", "real, with real money",
			"its open orders may not fill and its positions may not be squared off", "Positions 1", "Stops run here 1, they wait until the server is back in SANDBOX",
			"Press y if you want real orders.", "y yes, real orders Esc cancel",
		}, never},
		{scene{"to live after y", switchScene(trade.ModeSandbox), confirmed}, []string{"Enter switches the server to LIVE. Orders are then real.", "Enter switch to LIVE Esc cancel"}, []string{"Press y"}},
		{scene{"old figures", edit(trade.ModeSandbox, func(s *engine.Switch) { s.Leaves.Known = false }), open}, []string{"Positions not known", "Open orders not known", "Stops run here not known"}, never},
		{scene{"unsure orders and stops that go on", edit(trade.ModeSandbox, func(s *engine.Switch) { s.Leaves.Unsure, s.Resumes = 1, 2 }), open}, []string{
			"Orders without a certain outcome: 1. Look for them in SANDBOX.", "Stops and closes waiting in LIVE: 2. They can send orders at once.",
		}, never},
		{scene{"refused", edit(trade.ModeLive, func(s *engine.Switch) {
			s.Blocked = "NIFTY29DEC2624500CE is open, and its stop runs only here. In sandbox mode it would have none. F6 closes it"
		}), open}, []string{"Not now: NIFTY29DEC2624500CE is open, and its stop runs only here. In sandbox mode it would have none. F6 closes it.", "Esc close"}, []string{"Enter", "Press y"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, at := range sizes {
				for _, colors := range []bool{true, false} {
					page := test.draw(at, true, colors)
					for i, line := range page {
						if w := len([]rune(ansi.Strip(line))); w != at.width {
							t.Fatalf("%s: line %d is %d wide", at, i, w)
						}
					}
					box := drawn.popup.view(drawn, at.width-4, at.height-3)
					all, text := ansi.Strip(strings.Join(page, "\n")), flow(box)
					if len(page) != at.height || len(box) > at.height-3 {
						t.Fatalf("%s: the window is cut off:\n%s", at, all)
					}
					for _, part := range test.says {
						if !strings.Contains(text, part) {
							t.Errorf("%s: it does not say %q:\n%s", at, part, all)
						}
					}
					for _, part := range test.not {
						if strings.Contains(text, part) {
							t.Errorf("%s: it says %q:\n%s", at, part, all)
						}
					}
				}
			}
		})
	}
}

// TestOrderLeftOpenInTheOtherMode checks that the row of an order names its mode
// when the server is not in it.
func TestOrderLeftOpenInTheOtherMode(t *testing.T) {
	s := switchScene(trade.ModeLive)
	o := optionsScene().Orders[0]
	o.Mode, o.State = trade.ModeSandbox, engine.OrderWorking
	s.Orders = []engine.Order{o}
	page := func() string { return flow(scene{"", s, nil}.draw(size{80, 24}, true, true)) }
	if text := page(); !strings.Contains(text, "entry IN SANDBOX") {
		t.Errorf("the order does not name its mode:\n%s", text)
	}
	s.Mode = trade.ModeSandbox
	if text := page(); strings.Contains(text, "IN SANDBOX") || !strings.Contains(text, "entry "+strings.TrimSpace(stateWords[engine.OrderWorking])) {
		t.Errorf("an order of this mode is not shown as usual:\n%s", text)
	}
}

// TestSwitchingInASmallWindow checks the page that replaces everything else.
func TestSwitchingInASmallWindow(t *testing.T) {
	s := switchScene(trade.ModeLive)
	runs(trade.ModeSandbox)(&s)
	page := ansi.Strip(strings.Join(scene{"", s, nil}.draw(size{60, 12}, true, true), "\n"))
	if !strings.Contains(page, "SWITCHING: ") || strings.Contains(page, "LIVE") || strings.Contains(page, "SANDBOX") {
		t.Errorf("want SWITCHING:\n%s", page)
	}
}
