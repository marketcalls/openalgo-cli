package tui

import (
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// These tests put something over the switch window, and a switch under the other
// windows.

// switches lists the requests to change the mode.
func (s *session) switches() []string {
	return slices.DeleteFunc(s.did(), func(did string) bool { return !strings.HasPrefix(did, "switch to ") })
}

// anEnter is an Enter for whatever is on top, typed in a way that could reach the
// layer below as well.
type anEnter struct {
	timing store.KeyTiming
	first  string // what the terminal says about itself
	keys   []any
}

func reportedEnter(gap time.Duration) []any { return []any{enterPress, 90 * ms, enterRel, gap} }

var enters = map[string]anEnter{
	"held":                               {typical, "", held(enter, 500*ms, 33*ms, 4*time.Second)},
	"held until it repeats once":         {typical, "", []any{enter, 500 * ms, enter}},
	"held in a fast terminal":            {store.KeyTiming{Delay: 310 * ms, Gap: 30 * ms}, "", held(enter, 310*ms, 30*ms, 4*time.Second)},
	"held in a terminal not measured":    {store.KeyTiming{}, "", held(enter, 1500*ms, 90*ms, 6*time.Second)},
	"held and reported":                  {typical, kitty, join(enterPress, 500*ms, times(60, enterRepeat, 33*ms), enterRel)},
	"pressed twice":                      {typical, "", []any{enter, 400 * ms, enter}},
	"pressed twice and reported":         {typical, kitty, join(reportedEnter(400*ms), reportedEnter(0*ms))},
	"pressed again and again, reported":  {typical, kitty, times(8, reportedEnter(400*ms)...)},
	"pressed twice, slowly and reported": {typical, kitty, join(reportedEnter(800*ms), reportedEnter(0*ms))},
}

var covers = map[string]func(*engine.Snapshot){
	"an alarm":   func(s *engine.Snapshot) { s.Alarms = []engine.Alarm{exitAlarm()} },
	"a question": func(s *engine.Snapshot) { s.Questions = []engine.Question{quitQuestion()} },
}

// The Enter for an alarm or a question must not confirm anything in another window
// below it: it would turn scalping on, set a stop or open another symbol.
func TestWindowsUnderAnotherLayer(t *testing.T) {
	const pause = 2 * time.Second
	stops := offScene()
	stops.Positions, stops.Selected = []engine.Position{callIn(trade.ModeSandbox)}, callKey
	gold := engine.SearchResult{Symbol: "GOLD", Exchange: "MCX", Options: true, Match: market.MatchExact}
	for window, below := range map[string]struct {
		snap engine.Snapshot
		open []any
		want string
	}{
		"turning on": {offScene(), []any{"a"}, "on 41"},
		"stops":      {stops, []any{"s"}, "protect NIFTY29DEC2624500CE SL 10 TGT 20 TRAIL 10"},
		"search":     {offScene(), join("/", 400*ms, typed("gold"), 400*ms, results("GOLD", gold)), "open MCX:GOLD"},
	} {
		for name, test := range enters {
			for cover, over := range covers {
				t.Run(window+"/"+name+"/"+cover, func(t *testing.T) {
					t.Parallel()
					synctest.Test(t, func(t *testing.T) {
						s := start(t, below.snap, test.timing)
						s.do(func(m *model) { m.skipped = true }) // the key is not measured
						s.do(test.first, 100*ms)
						s.do(below.open...)
						s.do(pause, change(over), pause)
						s.do(test.keys...)
						s.do(pause)
						if slices.Contains(s.did(), below.want) {
							t.Fatalf("an Enter for %s did %q", cover, s.did())
						}
						s.do(enter, pause) // and now it is meant
						if !slices.Contains(s.did(), below.want) {
							t.Errorf("a real Enter did %q", s.did())
						}
					})
				})
			}
		}
	}
}

// One held Enter ends one alarm, not every alarm that lies below it, and gives no
// answer to a question.
func TestAHeldEnterEndsOneAlarm(t *testing.T) {
	for name, test := range enters {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				snap := optionsScene()
				second := exitAlarm()
				second.Key = putKey
				snap.Alarms = []engine.Alarm{exitAlarm(), second}
				snap.Questions = []engine.Question{quitQuestion()}
				s := start(t, snap, test.timing)
				s.do(test.first, 2*time.Second)
				s.do(test.keys...)
				alarm := func() (a *engine.Alarm) {
					s.do(func(m *model) { a = m.alarm() })
					return a
				}
				if a := alarm(); a == nil || a.Key != putKey {
					t.Fatalf("the alarm on screen is %+v", a)
				}
				s.do(2*time.Second, enter, 400*ms, enter, 2*time.Second)
				if a, did := alarm(), s.did(); a != nil || len(did) != 0 {
					t.Fatalf("alarm %+v, did %q", a, did)
				}
				s.do(enter, 100*ms)
				if did := s.did(); !slices.Equal(did, []string{"answer 7 stay"}) {
					t.Errorf("did %q", did)
				}
			})
		})
	}
}

// TestSwitchWindowUnderAnotherLayer covers the window with an alarm or a question.
// The Enter that was meant for that must never reach the window below, neither when
// it is held nor when it is pressed twice.
func TestSwitchWindowUnderAnotherLayer(t *testing.T) {
	const pause = 2 * time.Second
	for name, test := range enters {
		for cover, over := range covers {
			for _, mode := range []trade.Mode{trade.ModeSandbox, trade.ModeLive} {
				t.Run(name+"/"+cover+"/"+string(mode), func(t *testing.T) {
					t.Parallel()
					synctest.Test(t, func(t *testing.T) {
						s := start(t, switchScene(mode), test.timing)
						s.do(test.first, 100*ms, "M", pause)
						if mode == trade.ModeSandbox {
							s.do("y", pause)
							s.wantPage("Enter switches the server to LIVE.")
						}
						s.do(change(over), pause)
						s.do(test.keys...)
						s.do(pause)
						if got := s.switches(); len(got) > 0 {
							t.Fatalf("an Enter for %s did %q", cover, got)
						}
						if mode == trade.ModeSandbox {
							s.wantPage("Press y if you want real orders.") // y has to be given again
							s.do("y", pause)
						}
						s.do(enter, pause) // and now it is meant
						if got := s.switches(); len(got) != 1 {
							t.Errorf("a real Enter did %q", got)
						}
					})
				})
			}
		}
	}
}

// The y that was held while an alarm went away by itself is no y for the window.
func TestHeldYUnderAnAlarm(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := start(t, switchScene(trade.ModeSandbox), typical)
		s.do("M", 2*time.Second, change(func(s *engine.Snapshot) { s.Alarms = []engine.Alarm{exitAlarm()} }), time.Second)
		s.do("y", 100*ms, change(func(s *engine.Snapshot) { s.Alarms = nil }), 400*ms)
		s.do(times(60, "y", 33*ms)...)
		s.wantPage("Press y if you want real orders.")
	})
}

// TestReopenedSwitchWindow opens the window while a switch runs. It must not name a
// mode as the present one, and tells how it ends.
func TestReopenedSwitchWindow(t *testing.T) {
	ends := func(mode, to trade.Mode, result string) func(*engine.Snapshot) {
		return func(s *engine.Snapshot) {
			s.Mode, s.Switch = mode, engine.Switch{To: to, Asked: 1, Result: result}
		}
	}
	noMode := func(s *session) {
		s.t.Helper()
		text := flow(s.model.popup.view(s.model, 116, 37))
		for _, wrong := range []string{"The mode now", "The mode after", "no real orders", "every order is real", "Something else"} {
			if strings.Contains(text, wrong) {
				s.t.Errorf("a mode is named during the switch: %q in\n%s", wrong, s.page())
			}
		}
	}
	reopened := func(t *testing.T, open ...any) *session {
		s := start(t, switchScene(trade.ModeSandbox), typical)
		s.do("M", time.Second, "y", time.Second, enter, 100*ms)
		s.do(open...)
		s.wantPage("Not now: a switch is already running", "is being switched to LIVE", "The server was asked, waiting for its answer.")
		noMode(s)
		return s
	}
	for name, open := range map[string][]any{
		"after the engine has begun":  {change(runs(trade.ModeLive)), 100 * ms, esc, time.Second, "M", time.Second},
		"before the engine has begun": {esc, 200 * ms, "M", time.Second, change(runs(trade.ModeLive)), time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := reopened(t, open...)
				s.do("y", 2*time.Second, enter, 2*time.Second)
				noMode(s)
				s.do(change(ends(trade.ModeLive, trade.ModeSandbox, "")), time.Second)
				if s.model.popup != nil {
					t.Errorf("the switch is done, and a window is open:\n%s", s.page())
				}
				if got := s.switches(); len(got) != 1 {
					t.Errorf("did %q", got)
				}
			})
			synctest.Test(t, func(t *testing.T) {
				s := reopened(t, open...)
				s.do(change(ends(trade.ModeSandbox, trade.ModeLive, "It did not make this switch: approval is on")), time.Second)
				s.wantPage("The mode now SANDBOX no real orders", "It did not make this switch: approval is on")
			})
		})
	}
}

// callIn is the position of the first scene in a mode.
func callIn(mode trade.Mode) engine.Position {
	p := optionsScene().Positions[0]
	p.Mode = mode
	return p
}

// TestStopWindowDuringASwitch has the same contract open in both modes. What was
// typed for the position of one must never be set on that of the other.
func TestStopWindowDuringASwitch(t *testing.T) {
	const pause = time.Second
	in := func(mode trade.Mode) func(*engine.Snapshot) {
		return func(s *engine.Snapshot) {
			*s = switchScene(mode)
			s.Positions, s.Selected = []engine.Position{callIn(mode)}, callKey
			if mode == trade.ModeLive {
				s.Positions[0].Stop = engine.Stop{}
				s.Positions = append(s.Positions, callIn(trade.ModeSandbox)) // it waits there
			}
		}
	}
	running := func(s *engine.Snapshot) { runs(trade.ModeLive)(s) }
	scene := engine.Snapshot{}
	in(trade.ModeSandbox)(&scene)
	for name, test := range map[string]struct {
		steps []any
		says  string
	}{
		"opened before it":                 {[]any{"s", pause, change(running), pause, change(in(trade.ModeLive)), pause}, "The mode of the server became uncertain"},
		"opened before it, and changed":    {[]any{"s", pause, "5", pause, change(in(trade.ModeLive)), pause}, "This position is in SANDBOX, and the server is in LIVE mode now."},
		"opened while it runs":             {[]any{change(running), pause, "s", pause, change(in(trade.ModeLive)), pause}, "The mode of the server became uncertain"},
		"opened before one that came back": {[]any{"s", pause, change(running), pause, change(in(trade.ModeSandbox)), pause}, "The mode of the server became uncertain"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := start(t, scene, typical)
				s.do(test.steps...)
				s.wantPage(test.says)
				s.do("7", pause, enter, pause)
				s.wantPage(test.says)
				if did := s.did(); len(did) > 0 {
					t.Fatalf("did %q", did)
				}
				s.do(tab, pause) // the others can still be reached
				if strings.Contains(flow(s.model.popup.view(s.model, 116, 37)), test.says) {
					t.Errorf("Tab does not leave the position:\n%s", s.page())
				}
			})
		})
	}
	t.Run("for new entries", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) { // these do not belong to a mode
			s := start(t, scene, typical)
			s.do("s", pause, tab, pause, change(running), pause, change(in(trade.ModeLive)), pause, enter, pause)
			if did := s.did(); !slices.Equal(did, []string{"protect  SL 10 TGT 20 TRAIL 10"}) {
				t.Errorf("did %q", did)
			}
		})
	})
}

// TestSmallWindowCountsTheModes checks that a position that waits in the other mode
// is not counted as one of this mode.
func TestSmallWindowCountsTheModes(t *testing.T) {
	for _, test := range []struct {
		mode      trade.Mode
		positions []engine.Position
		want, not string
	}{
		{trade.ModeLive, []engine.Position{callIn(trade.ModeSandbox)}, "LIVE: 0 open, 1 waits in SANDBOX, day ", "1 open"},
		{trade.ModeLive, []engine.Position{callIn(trade.ModeLive), callIn(trade.ModeSandbox), callIn(trade.ModeSandbox)}, "LIVE: 1 open, 2 wait in SANDBOX, day ", "3 open"},
		{trade.ModeSandbox, []engine.Position{callIn(trade.ModeLive)}, "SANDBOX: 0 open, 1 waits in LIVE, day ", "1 open"},
		{trade.ModeLive, []engine.Position{callIn(trade.ModeLive)}, "LIVE: 1 open, day ", "wait"},
	} {
		s := switchScene(test.mode)
		s.Positions = test.positions
		page := ansi.Strip(strings.Join(scene{"", s, nil}.draw(size{70, 18}, true, true), "\n"))
		if !strings.Contains(page, test.want) || strings.Contains(page, test.not) {
			t.Errorf("want %q:\n%s", test.want, page)
		}
	}
}

// The live position was closed while the same contract waits in the sandbox. That
// is another position, and the window must not go over to it.
func TestStopWindowOfAClosedPositionWithATwin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		snap := switchScene(trade.ModeLive)
		snap.Positions, snap.Selected = []engine.Position{callIn(trade.ModeLive), callIn(trade.ModeSandbox)}, callKey
		s := start(t, snap, typical)
		s.do("s", time.Second, change(func(s *engine.Snapshot) { s.Positions = s.Positions[1:] }), time.Second, enter, time.Second)
		s.wantPage("this position is closed")
		if did := s.did(); len(did) > 0 {
			t.Errorf("did %q", did)
		}
	})
}

// Every command about a position names the mode it had on screen, also when the
// screen says SWITCHING, and one that has no known mode is not sent.
func TestCommandsNameTheModeOfThePosition(t *testing.T) {
	const pause = time.Second
	modes := func(s *session) (modes []trade.Mode) {
		for _, c := range s.fake.commands() {
			switch c := c.(type) {
			case engine.ClosePosition:
				modes = append(modes, c.Mode)
			case engine.HalvePosition:
				modes = append(modes, c.Mode)
			case engine.SetProtection:
				modes = append(modes, c.Mode)
			}
		}
		return modes
	}
	for _, mode := range []trade.Mode{trade.ModeSandbox, trade.ModeLive} {
		synctest.Test(t, func(t *testing.T) {
			snap := switchScene(mode)
			snap.Positions, snap.Selected = []engine.Position{callIn(mode)}, callKey
			s := start(t, snap, typical)
			s.do("x", pause, "h", pause, "s", pause, enter, pause, change(runs(trade.ModeLive)), pause, "x", pause, "h", pause)
			if got := modes(s); !slices.Equal(got, []trade.Mode{mode, mode, mode, mode, mode}) {
				t.Errorf("%s: the commands name %q", mode, got)
			}
			// Selected, but not listed: an order that has not filled yet.
			s.do(change(func(s *engine.Snapshot) { s.Positions = nil }), pause, "x", pause, "h", pause)
			if got := modes(s); len(got) != 5 {
				t.Errorf("%s: a command without a mode was sent: %q", mode, got)
			}
			if said := s.fake.reports(); !slices.ContainsFunc(said, func(text string) bool { return strings.HasPrefix(text, whyNoMode) }) {
				t.Errorf("%s: nothing was said: %q", mode, said)
			}
		})
	}
}

// The first picture after the key is right already, before anything else happens.
func TestFirstPictureDuringASwitch(t *testing.T) {
	snap := switchScene(trade.ModeSandbox)
	snap.Positions, snap.Selected = []engine.Position{callIn(trade.ModeSandbox)}, callKey
	runs(trade.ModeLive)(&snap)
	for name, test := range map[string]struct {
		open      func(*model)
		says, not string
	}{
		"the switch window": {func(m *model) { m.pressSwitch("M", false) }, "is being switched to LIVE", "The mode now"},
		"the stop window":   {func(m *model) { m.popup = newProtectionForm(m.snap) }, "The mode of the server became uncertain", "Enter save"},
	} {
		page := flow(scene{"", snap, test.open}.draw(size{80, 24}, true, true))
		if !strings.Contains(page, test.says) || strings.Contains(page, test.not) {
			t.Errorf("%s: want %q and not %q:\n%s", name, test.says, test.not, page)
		}
	}
}

// Tab goes round the positions whose stop can be changed now, and comes back to new
// entries, also when the same contract waits in the other mode.
func TestTabInTheStopWindowStaysInTheMode(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		snap := switchScene(trade.ModeLive)
		other := callIn(trade.ModeSandbox)
		other.Key, other.Instrument = putKey, put24450
		snap.Positions, snap.Selected = []engine.Position{callIn(trade.ModeLive), callIn(trade.ModeSandbox), other}, callKey
		s := start(t, snap, typical)
		s.do("s", time.Second)
		for range 2 {
			s.wantPage("For NIFTY29DEC2624500CE NFO +130")
			s.do(tab, 200*ms)
			s.wantPage("For new entries")
			s.do(tab, 200*ms)
		}
	})
}

// The reason why a switch does not end is long, and has to fit into the smallest
// window.
func TestWhyASwitchDoesNotEndFits(t *testing.T) {
	const why = "the server refused: Invalid openalgo apikey: the API key is wrong, or the broker login has ended. The mode cannot be read: Invalid openalgo apikey"
	snap := switchScene(trade.ModeSandbox)
	runs(trade.ModeLive)(&snap)
	snap.Switch.Text = why
	for _, at := range sizes {
		var drawn *model
		page := scene{"", snap, func(m *model) { drawn = m; m.pressSwitch("M", false) }}.draw(at, true, false)
		box := drawn.popup.view(drawn, at.width-4, at.height-3)
		if len(page) != at.height || len(box) > at.height-3 {
			t.Errorf("%s: the window is cut off:\n%s", at, strings.Join(page, "\n"))
		}
		for _, part := range []string{"Not now: a switch is already running.", "The" + why[3:] + ".", "This can take a minute.", "Esc close this window, the switch goes on"} {
			if !strings.Contains(flow(box), part) {
				t.Errorf("%s: it does not say %q:\n%s", at, part, strings.Join(page, "\n"))
			}
		}
	}
}
