package tui

import (
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// shown draws a scene at one size, without colors, with single spaces.
func shown(snap engine.Snapshot, at size, open func(*model)) string {
	return flow(scene{"", snap, open}.draw(at, true, false))
}

func edited(snap engine.Snapshot, change func(*engine.Snapshot)) engine.Snapshot {
	change(&snap)
	return snap
}

// frozen is an alarm over the whole screen while no position can be closed.
func frozen() engine.Snapshot {
	return edited(offScene(), func(s *engine.Snapshot) {
		s.Alarms = []engine.Alarm{{Kind: engine.AlarmModeChanged, FullScreen: true, Title: "STOPS ARE FROZEN", Text: "One position.", Since: sceneTime}}
	})
}

// A key that does nothing says why on whatever is on top, also in the smallest
// window. The messages of the main screen are covered then.
func TestRefusalsAreInView(t *testing.T) {
	switching := switchScene(trade.ModeSandbox)
	for name, test := range map[string]struct {
		snap  engine.Snapshot
		open  func(*model)
		small bool
		keys  []any
		want  string
	}{
		"alarm, nothing selected": {snap: frozen(), keys: []any{"x"}, want: whyNoTarget},
		"search, nothing selected": {snap: edited(offScene(), func(s *engine.Snapshot) {
			s.Search = engine.SearchState{Text: "NIFT", Results: []engine.SearchResult{{Symbol: "NIFTYBEES", Exchange: "NSE"}, {Symbol: "NIFTYIT", Exchange: "NSE"}}}
		}), open: func(m *model) { m.popup = &searchBox{text: "NIFT", choice: -1} }, keys: []any{enter}, want: "select a symbol with Down first"},
		"help, capital letter":     {snap: optionsScene(), open: func(m *model) { m.popup = &help{} }, keys: []any{"X"}, want: whyCaps},
		"question, no choice":      {snap: edited(optionsScene(), func(s *engine.Snapshot) { s.Questions = []engine.Question{pastStopQuestion()} }), keys: []any{enter}, want: whyNoChoice},
		"arrow under a window":     {snap: optionsScene(), open: func(m *model) { m.popup = newProtectionForm(m.snap) }, keys: []any{"r"}, want: whyOpen},
		"held Enter in the switch": {snap: switching, keys: []any{"M", 1500 * time.Millisecond, "y", enter}, want: "Enter ignored"},
		"small window":             {snap: edited(optionsScene(), func(s *engine.Snapshot) { s.Selected = market.Key{} }), small: true, keys: []any{"x"}, want: whyNoTarget},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := start(t, test.snap, typical)
				at := size{80, 24}
				if test.small {
					at = size{70, 14}
				}
				s.do(func(m *model) {
					m.Update(tea.WindowSizeMsg{Width: at.width, Height: at.height})
					if test.open != nil {
						test.open(m)
					}
				}, 2*time.Second)
				s.do(test.keys...)
				page := ""
				s.do(func(m *model) { page = flow(m.page()) })
				if !strings.Contains(page, test.want) {
					t.Errorf("%q is not in view:\n%s", test.want, s.page())
				}
			})
		})
	}
}

// The reason comes from the engine when the screen has let the key through.
func TestAnswersOfTheEngineAreInView(t *testing.T) {
	snap := edited(busyScene(), func(s *engine.Snapshot) {
		s.Alarms = []engine.Alarm{exitAlarm()}
		s.Messages = append(s.Messages, engine.Message{At: sceneTime, Text: "NOT DONE: nothing can be sent now", Warning: true})
	})
	for _, at := range []size{{80, 24}, {70, 14}} {
		if page := shown(snap, at, func(m *model) { m.pressedAt = sceneTime }); !strings.Contains(page, "NOT DONE: nothing can be sent now") {
			t.Errorf("%v: %s", at, page)
		}
	}
}

func TestCapsLockIsNamedOnEveryLayer(t *testing.T) {
	for layer, change := range map[string]func(*engine.Snapshot, *model){
		"alarm":    func(s *engine.Snapshot, _ *model) { s.Alarms = []engine.Alarm{exitAlarm()} },
		"question": func(s *engine.Snapshot, _ *model) { s.Questions = []engine.Question{quitQuestion()} },
		"help":     func(_ *engine.Snapshot, m *model) { m.popup = &help{} },
		"stops":    func(_ *engine.Snapshot, m *model) { m.popup = newProtectionForm(m.snap) },
		"measure":  func(_ *engine.Snapshot, m *model) { m.popup = &measureKeys{} },
		"small":    func(_ *engine.Snapshot, m *model) { m.width, m.height = 60, 12 },
		"main":     func(*engine.Snapshot, *model) {},
	} {
		for _, key := range []string{"X", "H", "R", "Q"} {
			t.Run(layer+" "+key, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					s := start(t, optionsScene(), typical)
					s.do(func(m *model) {
						s.fake.change(func(snap *engine.Snapshot) { change(snap, m) })
					}, 2*time.Second, key, time.Second)
					if got := s.did(); slices.ContainsFunc(got, func(did string) bool { return did != offByTrader }) {
						t.Errorf("did %q", got) // a window that gets small turns scalping off
					}
					if said := strings.Join(s.fake.reports(), " "); !strings.Contains(said, whyCaps) {
						t.Errorf("said %q", said)
					}
				})
			})
		}
	}
	t.Run("a search takes them as text", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := start(t, offScene(), typical)
			s.do("/", 500*time.Millisecond, "XRHQ", time.Second)
			s.wantPage("> XRHQ_")
			if said := s.fake.reports(); len(said) > 0 {
				t.Errorf("said %q", said)
			}
		})
	})
}

// An alarm page offers only the keys that do something.
func TestAlarmPageOffersWhatWorks(t *testing.T) {
	const closes = "x close selected"
	other := edited(optionsScene(), func(s *engine.Snapshot) {
		s.Alarms = []engine.Alarm{exitAlarm()}
		for i := range s.Positions {
			s.Positions[i].Mode = trade.ModeSandbox
		}
	})
	for name, test := range map[string]struct {
		snap engine.Snapshot
		want bool
	}{
		"nothing open":            {frozen(), false},
		"a position":              {edited(optionsScene(), func(s *engine.Snapshot) { s.Alarms = []engine.Alarm{exitAlarm()} }), true},
		"it is of the other mode": {other, false},
		"another terminal has it": {edited(watchingScene(false), func(s *engine.Snapshot) { s.Alarms = []engine.Alarm{exitAlarm()} }), false},
	} {
		if page := shown(test.snap, size{80, 24}, nil); strings.Contains(page, closes) != test.want {
			t.Errorf("%s: %q offered is %v, want %v: %s", name, closes, !test.want, test.want, page)
		}
	}
}

// A window that only watches does not know the stops of the other one.
func TestWatchingSaysNothingAboutStopsItCannotSee(t *testing.T) {
	for _, at := range []size{{80, 24}, {120, 40}, {200, 60}} {
		for _, ended := range []bool{false, true} {
			page := shown(watchingScene(ended), at, nil)
			for _, wrong := range []string{"no stop is set", "s sets one", "none"} {
				if strings.Contains(page, wrong) {
					t.Errorf("%v: %q in %s", at, wrong, page)
				}
			}
			want := "is run by process 4127"
			if ended {
				want = "The other terminal has ended, no stop runs."
			}
			if !strings.Contains(page, want) {
				t.Errorf("%v: no %q in %s", at, want, page)
			}
		}
	}
}

func TestWatchingShowsTheTimeOfThisComputer(t *testing.T) {
	was := time.Local
	defer func() { time.Local = was }()
	time.Local = time.FixedZone("here", 5*3600+30*60)
	snap := edited(watchingScene(false), func(s *engine.Snapshot) {
		s.HeldBy = &store.Holder{PID: 4127, StartedAt: time.Date(2026, 12, 24, 3, 42, 0, 0, time.UTC)}
	})
	if page := shown(snap, size{80, 24}, nil); !strings.Contains(page, "trades here since 09:12") {
		t.Error(page)
	}
}

// The page of a small window is all there is to see, so it must not promise a stop
// that does not work.
func TestSmallWindowTellsTheTruthAboutStops(t *testing.T) {
	state := func(state engine.StopState) engine.Snapshot {
		return edited(optionsScene(), func(s *engine.Snapshot) { s.Positions[0].Stop.State = state })
	}
	const works = "Stops keep running"
	for name, test := range map[string]struct {
		snap engine.Snapshot
		want string
	}{
		"they work":     {optionsScene(), works},
		"asking":        {state(engine.StopAsking), "Not every stop works"},
		"frozen":        {state(engine.StopFrozen), "Not every stop works"},
		"no price":      {state(engine.StopNoPrice), "Not every stop works"},
		"an alarm":      {edited(optionsScene(), func(s *engine.Snapshot) { s.Alarms = []engine.Alarm{exitAlarm()} }), "Not every stop works"},
		"no stop":       {edited(optionsScene(), func(s *engine.Snapshot) { s.Positions = nil }), "No stop is set"},
		"watching":      {watchingScene(false), "No stop runs here. This window only watches process 4127."},
		"nobody trades": {watchingScene(true), "No stop runs. The terminal that ran them has ended."},
	} {
		page := shown(test.snap, size{70, 14}, nil)
		if !strings.Contains(page, test.want) || test.want != works && strings.Contains(page, works) {
			t.Errorf("%s: want %q in %s", name, test.want, page)
		}
	}
	if page := shown(state(engine.StopFrozen), size{70, 14}, nil); !strings.Contains(page, "stop 102.35") {
		t.Errorf("the stop of the selected position is missing: %s", page)
	}
}

// In 80 columns nothing may run into the next word, and no key may be cut.
func TestNothingRunsTogether(t *testing.T) {
	coin := edited(coinScene(), func(s *engine.Snapshot) {
		s.Mode, s.Setup.Lots, s.Setup.Panels[0].Quantity = trade.ModeSandbox, 1, dec("0.00001")
	})
	off := edited(offScene(), func(s *engine.Snapshot) { s.Activation.OffText = "press a to turn it on" })
	blocked := edited(offScene(), func(s *engine.Snapshot) { s.Activation.Blocked = "the mode of the server is not known yet" })
	for want, snap := range map[string]engine.Snapshot{
		"SCALPING ON SANDBOX, no real orders lots 1 (0.00001) Esc = off":         coin,
		"KEYBOARD SCALPING OFF press a to turn it on lots 2 (130) a = on":        off,
		"KEYBOARD SCALPING OFF Not now: the mode of the server is not known yet": blocked,
	} {
		if page := shown(snap, size{80, 24}, nil); !strings.Contains(page, want) {
			t.Errorf("no %q in %s", want, page)
		}
	}
	for _, open := range []func(*model){nil, func(m *model) { m.fullChart = true }} {
		for name, keys := range map[string][]string{"options": {"Up BUY", "Down SELL", "Right BUY", "Left SELL"}, "single": {"BUY", "SELL"}} {
			snap := optionsScene()
			if name == "single" {
				snap = singleScene()
			}
			for _, key := range keys {
				if page := shown(snap, size{80, 24}, open); !strings.Contains(page, key) {
					t.Errorf("%s: no %q in %s", name, key, page)
				}
			}
		}
	}
	for _, line := range (scene{"", offScene(), func(m *model) { m.popup = &help{} }}).draw(size{80, 24}, true, false) {
		if text := ansi.Strip(line); strings.Contains(text, "M  F8") && strings.Contains(text, "...") {
			t.Errorf("cut: %s", text)
		}
	}
}

// The chart has the times of the exchange, and the messages those of this computer.
func TestChartNamesItsZone(t *testing.T) {
	was := time.Local
	defer func() { time.Local = was }()
	for name, test := range map[string]struct {
		here *time.Location
		want bool
	}{
		"the same zone": {market.Lookup("NFO").Location, false},
		"the same time": {time.FixedZone("here", 5*3600+30*60), false},
		"another zone":  {time.UTC, true},
	} {
		time.Local = test.here
		if page := shown(optionsScene(), size{120, 40}, nil); strings.Contains(page, " IST") != test.want {
			t.Errorf("%s: the zone is named: %v, want %v", name, !test.want, test.want)
		}
	}
}

// F6 and F7 say which mode was on screen, because the server can be in the other one
// by the time they arrive.
func TestKeysForAllNameTheMode(t *testing.T) {
	for _, mode := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		synctest.Test(t, func(t *testing.T) {
			s := start(t, edited(optionsScene(), func(s *engine.Snapshot) { s.Mode = mode }), typical)
			s.do(f6, time.Second, f7, time.Second)
			modes := map[string]trade.Mode{}
			for _, c := range s.fake.commands() {
				switch c := c.(type) {
				case engine.CloseAll:
					modes["F6"] = c.Mode
				case engine.CancelAll:
					modes["F7"] = c.Mode
				}
			}
			if modes["F6"] != mode || modes["F7"] != mode {
				t.Errorf("in %s the keys were for %v", mode, modes)
			}
		})
	}
}

// The same contract can be open in both modes. The keys act on the position of the mode
// the server is in, so only that one has the mark.
func TestOnlyThePositionTheKeysActOnIsMarked(t *testing.T) {
	snap := edited(optionsScene(), func(s *engine.Snapshot) {
		other := s.Positions[0]
		other.Mode, other.Stop.State = trade.ModeSandbox, engine.StopFrozen
		s.Positions, s.Selected = []engine.Position{s.Positions[0], other}, other.Key
	})
	page := shown(snap, size{120, 40}, nil)
	if n := strings.Count(page, "> 24500 CE"); n != 1 {
		t.Errorf("%d positions are marked: %s", n, page)
	}
}
