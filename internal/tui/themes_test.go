package tui

import (
	"errors"
	"fmt"
	"image/color"
	"log/slog"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/look"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// restingScene has a position while scalping is off, so that every key has something to do.
func restingScene() engine.Snapshot {
	s := optionsScene()
	s.Activation = engine.Activation{Off: engine.OffByTrader, OffText: "turned off by you"}
	return s
}

// answers is what a terminal says whose colors can be set.
func answers(ground string) func(*model) {
	return func(m *model) {
		m.Update(tea.ColorProfileMsg{Profile: colorprofile.TrueColor})
		m.Update(tea.BackgroundColorMsg{Color: lipgloss.Color(ground)})
	}
}

// inUse starts with a theme that was saved before.
func inUse(name string) func(*model) { return func(m *model) { m.prefs.Theme = name } }

// drawn returns the page with its colors, the background and the text of the window, and
// the theme they are made of.
func (s *session) drawn() (page string, ground, text color.Color, theme string) {
	s.t.Helper()
	s.do(func(m *model) {
		v := m.View()
		page, ground, text, theme = v.Content, v.BackgroundColor, v.ForegroundColor, m.themeName
	})
	return page, ground, text, theme
}

func (s *session) listOpen() (open bool) {
	s.do(func(m *model) { open = m.choosingTheme() })
	return open
}

func isColor(c color.Color, want string) bool {
	if want == "" {
		return c == nil
	}
	return c == lipgloss.Color(want)
}

// Moving through the list shows each theme on the whole screen with the mode in view, saves
// nothing, and Esc leaves everything exactly as it was.
func TestThemesArePreviewed(t *testing.T) {
	for _, at := range []size{{80, 24}, {120, 40}, {160, 34}} {
		synctest.Test(t, func(t *testing.T) {
			s := start(t, offScene(), typical)
			s.do(answers("#101010"), inUse(prefs.ThemeOcean), func(m *model) { m.Update(tea.WindowSizeMsg{Width: at.width, Height: at.height}) })
			before, _, _, _ := s.drawn()
			sandbox := newTheme(prefs.Palette{Name: prefs.ThemeStandard}, look.Canvas{Colors: true}).sandbox.Render(" SANDBOX ")
			s.do("T", 400*ms)
			s.wantPage("COLOR THEMES", "> ocean", "in use")
			last := before
			for _, name := range prefs.Themes()[slices.Index(prefs.Themes(), prefs.ThemeOcean)+1:] {
				s.do(down, 100*ms)
				page, ground, text, theme := s.drawn()
				p, _ := prefs.PaletteOf(name)
				if theme != name || page == last || !isColor(ground, p.Ground) || !isColor(text, p.Text) {
					t.Errorf("%v %s: the screen is in %s, on %v with %v", at, name, theme, ground, text)
				}
				last = page
				lines := strings.Split(page, "\n")
				if name == prefs.ThemePlain { // it has the word alone
					sandbox = " SANDBOX "
				}
				if !strings.Contains(lines[0], sandbox) || !strings.Contains(lines[1], "KEYBOARD SCALPING OFF") {
					t.Errorf("%v %s hides the mode:\n%s", at, name, ansi.Strip(page))
				}
				for i, line := range lines {
					if len(lines) != at.height || lipgloss.Width(line) != at.width {
						t.Fatalf("%v %s: line %d of %d has %d cells", at, name, i, len(lines), lipgloss.Width(line))
					}
				}
			}
			s.do(down, 100*ms, esc, 400*ms)
			after, ground, text, theme := s.drawn()
			if s.listOpen() || after != before || ground != nil || text != nil || theme != prefs.ThemeOcean {
				t.Errorf("%v: after Esc the screen is in %s, on %v with %v", at, theme, ground, text)
			}
			if saved := s.themes.all(); len(saved) != 0 || len(s.did()) != 0 {
				t.Errorf("looking saves %q and does %q", saved, s.did())
			}
		})
	}
}

func TestEnterKeepsATheme(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := start(t, offScene(), typical)
		s.do(answers("#FFFFFF"), "T", 400*ms, "\x1b[F", 100*ms, up, 100*ms, up, 100*ms, enter, 400*ms)
		_, ground, _, theme := s.drawn()
		p, _ := prefs.PaletteOf(prefs.ThemePorcelain)
		if s.listOpen() || theme != p.Name || !isColor(ground, p.Ground) || !slices.Equal(s.themes.all(), []string{p.Name}) {
			t.Errorf("the screen is in %s on %v, saved is %q", theme, ground, s.themes.all())
		}
		if said := s.fake.reports(); !slices.Equal(said, []string{"The theme porcelain is in use."}) || len(s.did()) != 0 {
			t.Errorf("said %q, did %q", said, s.did())
		}
		s.do("T", 400*ms)
		s.wantPage("> porcelain")
		s.do(up, 100*ms, esc, 400*ms)
		if _, _, _, theme := s.drawn(); theme != p.Name {
			t.Errorf("Esc goes back to %s", theme)
		}
	})
}

// The newest choice is the one that stays on the disk, however slow that is, and a choice
// that cannot be saved is told.
func TestChoicesAreSavedInOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := start(t, offScene(), typical)
		s.themes.takes = 10 * time.Second
		next := []any{"T", 1200 * ms, down, 100 * ms, enter, 1200 * ms}
		s.do(times(3, next...)...)
		if got := s.themes.all(); len(got) != 0 {
			t.Fatalf("saved %q already, so this proves nothing", got)
		}
		s.do(30 * time.Second)
		if got, want := s.themes.all(), []string{prefs.ThemeContrast, prefs.ThemeOcean}; !slices.Equal(got, want) {
			t.Errorf("saved %q, want %q", got, want)
		}
		s.themes.mu.Lock()
		s.themes.err = errors.New("prefs.json: no space is left")
		s.themes.mu.Unlock()
		s.do(next...)
		s.do(30 * time.Second)
		if said := strings.Join(s.fake.reports(), "\n"); !strings.Contains(said, "The theme forest could not be saved, so it ends with this window. prefs.json: no space is left") {
			t.Errorf("said %q", said)
		}
		if _, _, _, theme := s.drawn(); theme != prefs.ThemeForest {
			t.Errorf("the screen is in %s", theme)
		}
	})
}

// T opens the list only when nothing else can need the keyboard.
func TestWhenThemesCanBeChosen(t *testing.T) {
	line := edited(busyScene(), func(s *engine.Snapshot) { s.Activation = offScene().Activation }) // an alarm that covers nothing
	const pause = 2 * time.Second
	for name, test := range map[string]struct {
		snap  engine.Snapshot
		steps []any
		open  bool
		want  []string
		says  string
	}{
		"off":                         {offScene(), []any{"T", pause}, true, nil, ""},
		"off, with a position":        {restingScene(), []any{"T", pause}, true, nil, ""},
		"reported":                    {offScene(), []any{kitty, 100 * ms, "\x1b[116:84;2:1;84u", 90 * ms, "\x1b[116:84;2:3u", pause}, true, nil, ""},
		"on":                          {optionsScene(), []any{"T", pause}, false, nil, whyThemeOn},
		"on, then esc":                {optionsScene(), []any{"T", pause, esc, pause, "T", pause}, true, []string{offByTrader}, whyThemeOn},
		"just turned on":              {offScene(), []any{func(s *session) { s.fake.set(func(f *fakeEngine) { f.slow = true }) }, "a", 400 * ms, enter, 400 * ms, "T", 400 * ms}, false, []string{"on 41"}, whyThemeOn},
		"an alarm":                    {line, []any{"T", pause}, false, nil, whyThemeAlarm},
		"an alarm on the page":        {edited(offScene(), covers["an alarm"]), []any{"T", pause}, false, nil, ""},
		"an alarm that was read":      {edited(offScene(), covers["an alarm"]), []any{enter, pause, "T", pause}, false, nil, whyThemeAlarm},
		"a question":                  {edited(offScene(), covers["a question"]), []any{"T", pause}, false, nil, ""},
		"a small window":              {offScene(), []any{func(m *model) { m.Update(tea.WindowSizeMsg{Width: 60, Height: 20}) }, "T", pause}, false, nil, ""},
		"another window":              {offScene(), []any{"s", pause, "T", pause}, false, nil, ""},
		"typed into a search":         {offScene(), []any{"/", pause, "T", pause}, false, nil, ""},
		"pasted":                      {offScene(), []any{pasteOn + "T" + pasteOff, pause}, false, nil, "Pasted text is ignored"},
		"together with other letters": {offScene(), []any{"STOP\r", pause}, false, nil, whyTogether},
		"held":                        {offScene(), join(held("T", 500*ms, 33*ms, 3*time.Second), pause), true, nil, ""},
		"pressed again and again":     {offScene(), join(times(9, "T", 300*ms), pause), true, nil, ""},
		"held when an alarm ends":     {line, join("T", 500*ms, times(20, "T", 33*ms), change(func(s *engine.Snapshot) { s.Alarms = nil }), times(20, "T", 33*ms), pause), false, nil, ""},
		"held after esc":              {offScene(), join("T", 500*ms, times(20, "T", 33*ms), esc, 110*ms, times(20, "T", 33*ms), pause), false, nil, ""},
		"held while scalping is on":   {optionsScene(), join(held("T", 500*ms, 33*ms, 3*time.Second), pause), false, nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := start(t, test.snap, typical)
				s.do(test.steps...)
				if s.listOpen() != test.open {
					t.Errorf("open is %t:\n%s", !test.open, s.page())
				}
				if got := s.did(); !slices.Equal(got, test.want) {
					t.Errorf("did %q, want %q", got, test.want)
				}
				if said := strings.Join(s.fake.reports(), "\n"); !strings.Contains(said, test.says) {
					t.Errorf("said %q, want %q", said, test.says)
				}
				if saved := s.themes.all(); len(saved) != 0 {
					t.Errorf("saved %q", saved)
				}
				if _, _, _, theme := s.drawn(); theme != prefs.ThemeStandard {
					t.Errorf("the screen is in %s", theme)
				}
			})
		})
	}
}

// While the list is open no key reaches the engine, whatever it does elsewhere, and each
// letter that would have done something is told. After Esc they all work again.
func TestNoKeyReachesTheEngineBehindTheThemes(t *testing.T) {
	keys := []string{
		"x", "h", "r", "X", "H", "R", f6, f7, "\x1b[19~", tab, "q", "Q", "a", "s", "M", "/", "?", "e", "p", "t", "c", "o", "[", "]", "+", "=", "-",
		"1", "2", "9", "T", " ", up, down, left_, right_, "\x1b[1;2A", "\x1b[H", "\x1b[F", "\x1b[5~", "\x1b[6~", backspace, wheelUp, wheelDown,
		pasteOn + "x\r" + pasteOff, "\x1a", "\x1b[99;99;99X",
	}
	open := func(s *session) {
		s.do("T", time.Second)
		if !s.listOpen() {
			t.Fatal("the list is not open, so this proves nothing")
		}
	}
	for name, reports := range map[string]string{"plain": "", "reported": kitty} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := start(t, restingScene(), typical)
				s.do(reports, 100*ms)
				open(s)
				for _, key := range keys {
					s.do(key, 1100*ms)
					if did := s.did(); len(did) != 0 || !s.listOpen() {
						t.Fatalf("%q does %q, the list is open: %t", key, did, s.listOpen())
					}
				}
				for key, label := range map[string]string{"x": "x", f6: "F6", "r": "r", "q": "q"} {
					s.do(key, 50*ms)
					s.wantPage(whyOpen + ": " + label + " ignored")
					s.do(time.Second)
				}
				if page := s.page(); strings.Contains(page, "x closes") {
					t.Errorf("the screen offers x:\n%s", page)
				}
				if len(s.themes.all()) != 0 {
					t.Errorf("saved %q", s.themes.all())
				}
				s.do(esc, time.Second, "x", time.Second, f6, time.Second)
				if did := s.did(); !slices.Equal(did, []string{closeCall, "close all"}) {
					t.Errorf("after Esc: did %q", did)
				}
			})
		})
	}
	t.Run("at random", func(t *testing.T) {
		t.Parallel()
		for seed := range uint64(6) {
			synctest.Test(t, func(t *testing.T) {
				random := rand.New(rand.NewPCG(seed, 9))
				s := start(t, restingScene(), typical)
				open(s)
				for range 150 {
					s.do(keys[random.IntN(len(keys))], time.Duration(random.IntN(400))*ms)
				}
				failures := 0
				s.do(func(m *model) { failures = m.failures })
				if did := s.did(); len(did) != 0 || !s.listOpen() || failures > 0 {
					t.Errorf("seed %d: did %q, open %t", seed, did, s.listOpen())
				}
			})
		}
	})
}

// Enter keeps one theme, once, however it is typed, and it does nothing behind the list.
func TestEnterOnAThemeIsOnePress(t *testing.T) {
	for name, test := range enters {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := start(t, restingScene(), test.timing)
				s.do(test.first, 100*ms, "T", 1500*ms, down, 100*ms)
				s.do(test.keys...)
				s.do(2 * time.Second)
				if saved, did := s.themes.all(), s.did(); !slices.Equal(saved, []string{prefs.ThemeContrast}) || len(did) != 0 || s.listOpen() {
					t.Errorf("saved %q, did %q, open %t", saved, did, s.listOpen())
				}
			})
		})
	}
	for name, keys := range map[string][]any{
		"together with T":       {"T\r"},
		"right after T":         {"T", 200 * ms, enter},
		"right after T, held":   join("T", 100*ms, held(enter, 500*ms, 33*ms, 4*time.Second)),
		"pasted into the list":  {"T", 400 * ms, pasteOn + "\r" + pasteOff},
		"left over from before": {"T", 400 * ms, "\x1b[99;99;99X\r"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := start(t, restingScene(), typical)
				s.do(keys...)
				s.do(2 * time.Second)
				if saved := s.themes.all(); len(saved) != 0 || len(s.did()) != 0 {
					t.Errorf("saved %q, did %q", saved, s.did())
				}
			})
		})
	}
}

// What needs the trader closes the list. The theme of before is back, and the keys of the
// alarm or the question work at once.
func TestTheListGivesWay(t *testing.T) {
	for name, test := range map[string]struct {
		happens func(*engine.Snapshot)
		shows   string
	}{
		"an alarm over the page": {covers["an alarm"], "NIFTY29DEC2624500CE IS NOT CLOSED"},
		"an alarm in one line":   {func(s *engine.Snapshot) { s.Alarms = busyScene().Alarms }, "ALARM NO PRICE FOR NIFTY29DEC2624450PE"},
		"a question":             {covers["a question"], "QUIT WITH AN OPEN POSITION?"},
		"scalping turns on":      {func(s *engine.Snapshot) { s.Activation = engine.Activation{On: true} }, "SCALPING ON"},
	} {
		for _, at := range []size{{80, 24}, {120, 40}} {
			t.Run(fmt.Sprint(name, " ", at), func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					s := start(t, restingScene(), typical)
					s.do(answers("#000000"), func(m *model) { m.Update(tea.WindowSizeMsg{Width: at.width, Height: at.height}) })
					s.do("T", 400*ms, "\x1b[F", 100*ms, up, 100*ms)
					if _, ground, _, _ := s.drawn(); ground == nil {
						t.Fatal("no theme with a background is shown, so this proves nothing")
					}
					s.do(change(test.happens), 100*ms)
					page, ground, _, theme := s.drawn()
					if text := flow([]string{page}); !strings.Contains(text, test.shows) || strings.Contains(text, "COLOR THEMES") {
						t.Errorf("%q is not in view:\n%s", test.shows, ansi.Strip(page))
					}
					if theme != prefs.ThemeStandard || ground != nil || len(s.themes.all()) != 0 {
						t.Errorf("the screen is in %s on %v, saved is %q", theme, ground, s.themes.all())
					}
					s.do(enter, 100*ms) // it was meant for the list
					if did := s.did(); len(did) != 0 {
						t.Errorf("Enter did %q", did)
					}
					s.do("x", time.Second)
					if did := s.did(); !slices.Equal(did, []string{closeCall}) {
						t.Errorf("x did %q", did)
					}
				})
			})
		}
	}
	t.Run("a small window", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := start(t, restingScene(), typical)
			s.do("T", 400*ms, down, 100*ms, func(m *model) { m.Update(tea.WindowSizeMsg{Width: 60, Height: 20}) }, 200*ms, "x", time.Second)
			if _, _, _, theme := s.drawn(); s.listOpen() || theme != prefs.ThemeStandard || !slices.Equal(s.did(), []string{closeCall}) {
				t.Errorf("open %t in %s, did %q", s.listOpen(), theme, s.did())
			}
		})
	})
	t.Run("ctrl+c", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := start(t, offScene(), typical)
			s.do("T", 400*ms, down, 100*ms, "\x03", time.Second)
			if did := s.did(); !slices.Equal(did, []string{"Quit"}) || len(s.themes.all()) != 0 {
				t.Errorf("did %q, saved %q", did, s.themes.all())
			}
		})
	})
	t.Run("a fault of the screen", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := start(t, offScene(), typical)
			s.do("T", 400*ms, down, 100*ms, func(m *model) { m.failed("a test", whyThemesCut) }, 100*ms)
			if _, _, _, theme := s.drawn(); s.listOpen() || theme != prefs.ThemeStandard {
				t.Errorf("open %t in %s", s.listOpen(), theme)
			}
		})
	})
}

// Whoever moves through the list does not see at once that it has closed by itself. The next
// keys were meant for it, so they do nothing on the screen below: a Down there would sell
// when scalping has turned on, and Enter or Esc would put away an alarm that nobody has read.
func TestKeysMeantForTheThemes(t *testing.T) {
	const downPress, downRelease = "\x1b[1;1:1B", "\x1b[1;1:3B"
	press := map[string][]any{"plain": {down}, "reported": {downPress, 60 * ms, downRelease}}
	turnsOn := func(s *engine.Snapshot) { s.Activation = engine.Activation{On: true} }
	inOneLine := func(s *engine.Snapshot) { s.Alarms = busyScene().Alarms }
	for name, test := range map[string]struct {
		happens func(*engine.Snapshot)
		keys    []any // in place of Down
		later   []string
	}{
		"arrows, scalping turns on":          {turnsOn, nil, []string{sellCall}},
		"arrows, an alarm in one line":       {inOneLine, nil, []string{"strike +1"}},
		"arrows, a question":                 {covers["a question"], nil, nil},
		"enter, a question":                  {covers["a question"], []any{enter}, nil},
		"down and enter in time, a question": {covers["a question"], []any{down, 250 * ms, enter}, nil},
		"esc, a question":                    {covers["a question"], []any{esc}, nil},
		"enter, an alarm":                    {covers["an alarm"], []any{enter}, nil},
		"esc, an alarm":                      {covers["an alarm"], []any{esc}, nil},
	} {
		for terminal, keys := range press {
			t.Run(name+", "+terminal, func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					s := start(t, restingScene(), typical)
					if terminal == "reported" {
						s.do(kitty, 100*ms)
					}
					s.do("T", 1200*ms)
					s.do(join(keys, 400*ms, keys, 400*ms)...)
					s.do(change(test.happens), 400*ms)
					choice, covered := 0, false
					s.do(func(m *model) { choice, covered = m.choice, m.covered() })
					meant := test.keys
					if meant == nil {
						meant = keys
					}
					s.do(meant...)
					s.do(100 * ms)
					s.wantPage(whyThemesCut)
					s.do(300 * ms)
					s.do(func(m *model) {
						if m.choice != choice || m.covered() != covered {
							t.Errorf("the choice was %d and is %d, covered was %t and is %t", choice, m.choice, covered, m.covered())
						}
					})
					if did := s.did(); len(did) != 0 {
						t.Errorf("did %q", did)
					}
					s.do(2 * time.Second)
					s.do(keys...)
					s.do(time.Second)
					if did := s.did(); !slices.Equal(did, test.later) {
						t.Errorf("a moment later: did %q, want %q", did, test.later)
					}
				})
			})
		}
	}
	t.Run("esc still turns scalping off", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := start(t, restingScene(), typical)
			s.do("T", 400*ms, down, 100*ms, change(turnsOn), 100*ms, esc, time.Second)
			if did := s.did(); !slices.Equal(did, []string{offByTrader}) {
				t.Errorf("did %q", did)
			}
		})
	})
	t.Run("closed by hand", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := start(t, restingScene(), typical)
			s.do("T", 400*ms, down, 100*ms, esc, 400*ms, down, time.Second)
			if did := s.did(); !slices.Equal(did, []string{"strike +1"}) {
				t.Errorf("did %q", did)
			}
		})
	})
}

// In a terminal without reports, Esc and a key soon after it arrive as one. Here Esc has to
// come before x, so that is not rare. Esc counts, and it is told that x did not.
func TestEscTogetherWithAKeyClosesTheThemes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := start(t, restingScene(), typical)
		s.do("T", 400*ms, down, 100*ms, "\x1bx", 100*ms)
		if did := s.did(); s.listOpen() || len(did) != 0 {
			t.Errorf("open %t, did %q", s.listOpen(), did)
		}
		s.do(time.Second)
		if said := strings.Join(s.fake.reports(), "\n"); !strings.Contains(said, "only Esc was used: x ignored") {
			t.Errorf("said %q", said)
		}
		s.do("x", time.Second)
		if did := s.did(); !slices.Equal(did, []string{closeCall}) {
			t.Errorf("did %q", did)
		}
	})
}

// The terminal gets another background only when it has said that it has one, and when it
// knows enough colors for what is written on it.
func TestWhenTheGroundIsSet(t *testing.T) {
	profile := func(p colorprofile.Profile) tea.Msg { return tea.ColorProfileMsg{Profile: p} }
	white := tea.BackgroundColorMsg{Color: lipgloss.Color("#FFFFFF")}
	midnight, _ := prefs.PaletteOf(prefs.ThemeMidnight)
	for _, test := range []struct {
		name  string
		msgs  []tea.Msg
		off   bool // colors are off
		theme string
		want  bool
		gain  string
		note  string
	}{
		{"an answer", []tea.Msg{profile(colorprofile.TrueColor), white}, false, prefs.ThemeMidnight, true, midnight.Gain.Dark, "19 themes"},
		{"the other way round", []tea.Msg{white, profile(colorprofile.ANSI256)}, false, prefs.ThemeMidnight, true, "", "19 themes"},
		{"no answer", []tea.Msg{profile(colorprofile.TrueColor)}, false, prefs.ThemeMidnight, false, midnight.Gain.Dark, "keeps its own background"},
		{"an answer that names no color", []tea.Msg{profile(colorprofile.TrueColor), tea.BackgroundColorMsg{}}, false, prefs.ThemeMidnight, false, midnight.Gain.Dark, "keeps its own background"},
		{"16 colors", []tea.Msg{profile(colorprofile.ANSI), white}, false, prefs.ThemeMidnight, false, "", "With 16 colors, most themes look the same."},
		{"no colors", []tea.Msg{profile(colorprofile.ASCII), white}, false, prefs.ThemeMidnight, false, midnight.Gain.Light, "keeps its own background"},
		{"NO_COLOR", []tea.Msg{profile(colorprofile.TrueColor), white}, true, prefs.ThemeMidnight, false, "", "Colors are off"},
		{"plain", []tea.Msg{profile(colorprofile.TrueColor), white}, false, prefs.ThemePlain, false, "", "19 themes"},
		{"standard", []tea.Msg{profile(colorprofile.TrueColor), white}, false, prefs.ThemeStandard, false, "#117A37", "19 themes"},
		{"a name that is not known", []tea.Msg{profile(colorprofile.TrueColor), white}, false, "gone", false, "#117A37", "19 themes"},
	} {
		settings := prefs.Default()
		settings.Theme = test.theme
		m := newModel(Config{Engine: newFakeEngine(offScene()), Timings: &fakeTimings{}, Log: slog.New(slog.DiscardHandler), NoColor: test.off, Prefs: settings})
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		for _, msg := range test.msgs {
			m.Update(msg)
		}
		v := m.View()
		if (v.BackgroundColor != nil) != test.want || (v.ForegroundColor != nil) != test.want || m.recolored.Load() != test.want {
			t.Errorf("%s: on %v with %v, recolored %t", test.name, v.BackgroundColor, v.ForegroundColor, m.recolored.Load())
		}
		if test.gain != "" && m.theme.gain.GetForeground() != lipgloss.Color(test.gain) {
			t.Errorf("%s: gain is %v, want %s", test.name, m.theme.gain.GetForeground(), test.gain)
		}
		m.openThemes("T", false)
		if page := ansi.Strip(m.View().Content); !strings.Contains(page, test.note) {
			t.Errorf("%s: the list does not say %q:\n%s", test.name, test.note, page)
		}
	}
}

// ---------------------------------------------------------------------------
// Colors
// ---------------------------------------------------------------------------

// canvases are the terminals that a theme can be drawn on, with the color below it when
// that is not the one of the theme.
var canvases = map[string]struct {
	on     look.Canvas
	below  []string
	theirs bool // only for themes without a background of their own
}{
	"light":        {look.Canvas{Colors: true}, []string{"#FFFFFF", "#FAF4E8"}, false},
	"dark":         {look.Canvas{Colors: true, Dark: true}, []string{"#000000", "#1E1E1E", "#282C34"}, false},
	"their own":    {look.Canvas{Colors: true, Dark: true, Ground: true}, []string{"#1E1E1E"}, false},
	"256 colors":   {look.Canvas{Colors: true, Dark: true, Ground: true, Only256: true}, []string{"#1E1E1E"}, false},
	"256 on white": {look.Canvas{Colors: true, Ground: true, Only256: true}, []string{"#FFFFFF"}, false},
}

// ownThemes are two that somebody could have written, one of them trying to change what no
// theme may change.
var ownThemes = []prefs.OwnTheme{
	`{"name":"mine","base":"paper","live":"#101010","LIVE":"#101010","sandbox":{"dark":"#F5A524"},"alarm":"#00FF00","mode":"#000000","pick":"#EEDDCC"}`,
	`{"name":"dark mine","ground":"#101418","gain":"#66DD88"}`,
}

// everyTheme calls do with the palette of each theme.
func everyTheme(do func(p prefs.Palette)) {
	settings := prefs.Default()
	settings.Themes = ownThemes
	for _, settings.Theme = range settings.ThemeNames() {
		p, _ := settings.Palette()
		do(p)
	}
}

// Nothing that says whether orders are real can be changed by a theme.
func TestTheBlocksAreTheSameInEveryTheme(t *testing.T) {
	block := func(text, ground string) string {
		return lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(text)).Background(lipgloss.Color(ground)).Render("x")
	}
	everyTheme(func(p prefs.Palette) {
		if p.Name == prefs.ThemePlain {
			return
		}
		for name, canvas := range canvases {
			theme := newTheme(p, canvas.on)
			for what, pair := range map[string][2]string{
				"LIVE":    {theme.mode(trade.ModeLive).Render("x"), block("#1A1200", prefs.LiveGround)},
				"SANDBOX": {theme.mode(trade.ModeSandbox).Render("x"), block("#FFFFFF", prefs.SandboxGround)},
				"ALARM":   {theme.alarm.Render("x"), block("#FFFFFF", prefs.AlarmGround)},
				"the bar": {theme.bar(trade.ModeLive).Render("x"), block("#1A1200", prefs.LiveGround)},
			} {
				if pair[0] != pair[1] {
					t.Errorf("%s, %s: %s is %q, want %q", p.Name, name, what, pair[0], pair[1])
				}
			}
			usual := newTheme(prefs.Palette{Name: prefs.ThemeStandard}, look.Canvas{Colors: true, Dark: look.New(p, canvas.on).Dark})
			if theme.frameLive.Render("x") != usual.frameLive.Render("x") || theme.frameSandbox.Render("x") != usual.frameSandbox.Render("x") || theme.frameAlarm.Render("x") != usual.frameAlarm.Render("x") {
				t.Errorf("%s, %s: the thick frame has another color", p.Name, name)
			}
		}
	})
}

// contrast is the ratio that the web accessibility guidelines define: 1 for equal colors
// and 21 for black on white.
func contrast(a, b color.Color) float64 {
	bright := func(c color.Color) float64 {
		linear := func(part uint32) float64 {
			if x := float64(part) / 0xFFFF; x > 0.04045 {
				return math.Pow((x+0.055)/1.055, 2.4)
			} else {
				return x / 12.92
			}
		}
		r, g, b, _ := c.RGBA()
		return 0.2126*linear(r) + 0.7152*linear(g) + 0.0722*linear(b) + 0.05
	}
	x, y := bright(a), bright(b)
	return max(x, y) / min(x, y)
}

// frameSigns are no text. A window over the page has a thick frame in the color of a thin
// one.
const frameSigns = "─│┌┐└┘├┤┬┴━┃┏┓┗┛┣┫┳┻"

// Everything on the main screens can be read in every theme: each cell is compared with
// what is really below it.
func TestEveryThemeCanBeRead(t *testing.T) {
	wanted := map[string]func(*model){
		"options-live-on": nil, "options-sandbox-on": nil, "options-busy": nil, "single-on": nil, "single-chart": nil, "alarm": nil,
		"stops": nil, "question": nil, "themes": nil, "search-recent": nil,
	}
	for _, scene := range scenes() {
		if _, ok := wanted[scene.name]; !ok {
			continue
		}
		delete(wanted, scene.name)
		t.Run(scene.name, func(t *testing.T) {
			t.Parallel()
			everyTheme(func(p prefs.Palette) {
				if p.Name == prefs.ThemePlain {
					return
				}
				for name, canvas := range canvases {
					theme := newTheme(p, canvas.on)
					open := scene.open
					scene := scene
					scene.open = func(m *model) {
						if open != nil {
							open(m)
						}
						m.prefs.Themes, m.prefs.Theme = ownThemes, p.Name
						if m.choosingTheme() {
							m.popup = newThemeList(m.prefs)
						}
						m.themeName, m.theme = p.Name, theme // as it is on this terminal
					}
					page := strings.Join(scene.draw(sizes[1], true, true), "\n")
					below, text := canvas.below, "#1A1A1A"
					if canvas.on.Dark {
						text = "#E0E0E0"
					}
					if theme.ground != nil {
						below, text = []string{p.Ground}, p.Text
					}
					for _, ground := range below {
						if bad := unreadable(page, sizes[1], lipgloss.Color(ground), lipgloss.Color(text), p.Name); len(bad) > 0 {
							t.Errorf("%s, %s on %s:\n%s", p.Name, name, ground, strings.Join(bad, "\n"))
						}
					}
				}
			})
		})
	}
	if len(wanted) > 0 {
		t.Errorf("these scenes are gone: %v", wanted)
	}
}

// unreadable lists the kinds of cells whose contrast is too low.
func unreadable(page string, at size, ground, text color.Color, theme string) (bad []string) {
	screen := uv.NewScreenBuffer(at.width, at.height)
	uv.NewStyledString(page).Draw(screen, screen.Bounds())
	seen := map[string]bool{}
	for y := range at.height {
		for x := range at.width {
			cell := screen.CellAt(x, y)
			if cell == nil || strings.TrimSpace(cell.Content) == "" {
				continue
			}
			on, in := ground, text
			if cell.Style.Bg != nil {
				on = cell.Style.Bg
			}
			if cell.Style.Fg != nil {
				in = cell.Style.Fg
			}
			least := 4.5
			switch {
			case strings.Contains(frameSigns, cell.Content):
				least = 1.8 // it only separates; see TestTheThickFrameStandsOut for the one that matters
			case theme == "mine" || theme == "dark mine":
				least = 3 // what prefs asks of a theme of the user's own
			}
			if got := contrast(in, on); got < least {
				what := fmt.Sprintf("%q in %v on %v has a contrast of %.2f", cell.Content, in, on, got)
				if kind := fmt.Sprint(in, on); !seen[kind] {
					seen[kind] = true
					bad = append(bad, what)
				}
			}
		}
	}
	return bad
}

// The frame that means that keys are orders shows better than the thin one, and no theme
// gives the thin one a color that could be taken for it.
func TestTheThickFrameStandsOut(t *testing.T) {
	everyTheme(func(p prefs.Palette) {
		if p.Name == prefs.ThemePlain {
			return
		}
		for name, canvas := range canvases {
			theme := newTheme(p, canvas.on)
			grounds := canvas.below
			if theme.ground != nil {
				grounds = []string{p.Ground}
			}
			off := theme.frameOff.GetForeground()
			for mode, frame := range map[string]lipgloss.Style{"live": theme.frameLive, "sandbox": theme.frameSandbox, "alarm": theme.frameAlarm} {
				for _, ground := range grounds {
					on, thin := contrast(frame.GetForeground(), lipgloss.Color(ground)), contrast(off, lipgloss.Color(ground))
					if on < 2.8 || on < thin {
						t.Errorf("%s, %s on %s: the %s frame has a contrast of %.2f and the thin one %.2f", p.Name, name, ground, mode, on, thin)
					}
				}
			}
			// Thin frames are nearly gray, and the others are not.
			vivid := func(c color.Color) float64 {
				r, g, b, _ := c.RGBA()
				return float64(max(r, g, b)-min(r, g, b)) / 0xFFFF
			}
			if got := vivid(off); got > 0.2 || vivid(theme.frameLive.GetForeground()) < 0.5 || vivid(theme.frameSandbox.GetForeground()) < 0.5 {
				t.Errorf("%s, %s: the thin frame is not gray but %v", p.Name, name, off)
			}
		}
	})
	for _, on := range []bool{true, false} {
		for _, theme := range prefs.Themes() {
			snap := optionsScene()
			snap.Activation.On = on
			m := newModel(Config{Engine: newFakeEngine(snap), Timings: &fakeTimings{}, Prefs: prefs.Prefs{Theme: theme}})
			if b, _ := m.mainFrame(); (b == thick) != on {
				t.Errorf("%s: with scalping %t the frame is %v", theme, on, b)
			}
		}
	}
}

// With 16 colors every theme takes them by name, as in openalgo tui. The nearest ones by
// numbers gave the standard theme white on cyan for the chosen strike, dark blue captions
// and warnings in the red of a loss.
func TestThemesOf16Colors(t *testing.T) {
	everyTheme(func(p prefs.Palette) {
		if p.Name == prefs.ThemePlain {
			return
		}
		for _, dark := range []bool{false, true} {
			theme := newTheme(p, look.Canvas{Colors: true, Dark: dark, Only16: true})
			gain, loss := colorprofile.ANSI.Convert(theme.gain.GetForeground()), colorprofile.ANSI.Convert(theme.loss.GetForeground())
			if gain == loss {
				t.Errorf("%s, dark %t: gain and loss are both %v", p.Name, dark, gain)
			}
			if theme.live.Render("x") == theme.sandbox.Render("x") || theme.frameLive.Render("x") == theme.frameSandbox.Render("x") {
				t.Errorf("%s, dark %t: the two modes look the same", p.Name, dark)
			}
			gray, warn := ansi.BrightBlack, ansi.Magenta
			if dark {
				gray, warn = ansi.White, ansi.BrightYellow
			}
			if theme.dim.GetForeground() != gray || theme.warn.GetForeground() != warn {
				t.Errorf("%s, dark %t: captions are %v and warnings %v", p.Name, dark, theme.dim.GetForeground(), theme.warn.GetForeground())
			}
			if theme.pick.GetBackground() != (lipgloss.NoColor{}) || !theme.pick.GetReverse() {
				t.Errorf("%s, dark %t: the selected row is on %v", p.Name, dark, theme.pick.GetBackground())
			}
		}
	})
}

// The frame of an alarm does not take the loss of the theme: where that is orange, it was
// nearly the frame that says that keys are live orders.
func TestTheFrameOfAnAlarmIsNotThatOfLive(t *testing.T) {
	alarm := scene{"alarm", edited(offScene(), covers["an alarm"]), nil}
	everyTheme(func(p prefs.Palette) {
		if p.Name == prefs.ThemePlain {
			return
		}
		alarm.open = func(m *model) { m.prefs.Themes, m.prefs.Theme = ownThemes, p.Name }
		corner := func(style lipgloss.Style) string { return strings.TrimSuffix(style.Render(thick.tl), "\x1b[m") }
		theme := newTheme(p, look.Canvas{Colors: true, Dark: true})
		page := strings.Join(alarm.draw(sizes[0], true, true), "\n")
		if !strings.Contains(page, corner(theme.frameAlarm)) || strings.Contains(page, corner(theme.frameLive)) {
			t.Errorf("%s: the alarm has another frame:\n%q", p.Name, strings.SplitN(page, "\n", 4)[2])
		}
		red, green, blue, _ := theme.frameAlarm.GetForeground().RGBA()
		if green > red/2 || blue > red/2 {
			t.Errorf("%s: the frame of an alarm is not red but %v", p.Name, theme.frameAlarm.GetForeground())
		}
	})
}

// The candles and lines of the chart have the colors of the theme.
func TestTheChartFollowsTheTheme(t *testing.T) {
	seen := map[string]string{}
	for _, name := range []string{prefs.ThemeStandard, prefs.ThemeBlueOrange, prefs.ThemeLagoon} {
		m := newModel(Config{Engine: newFakeEngine(optionsScene()), Timings: &fakeTimings{}, Prefs: prefs.Prefs{Theme: name}})
		p, _ := prefs.PaletteOf(name)
		if name == prefs.ThemeStandard {
			p = usual(p)
		}
		chart := strings.Join(m.chartLines(70, 20), "\n")
		for what, shade := range map[string]prefs.Shade{"rising": p.Gain, "falling": p.Loss, "axis": p.Dim, "entry": p.Key} {
			r, g, b, _ := lipgloss.Color(shade.Dark).RGBA()
			if !strings.Contains(chart, fmt.Sprintf("38;2;%d;%d;%d", r>>8, g>>8, b>>8)) {
				t.Errorf("%s: %s is not in %s", name, what, shade.Dark)
			}
		}
		for other, drawn := range seen {
			if drawn == chart {
				t.Errorf("the charts of %s and %s are the same", name, other)
			}
		}
		seen[name] = chart
	}
}

// The user's own themes are in the list, and what is wrong with them is said there.
func TestOwnThemesInTheList(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := start(t, offScene(), store.KeyTiming{})
		s.do(answers("#000000"), func(m *model) {
			m.prefs.Themes = []prefs.OwnTheme{`{"name":"my desk","base":"paper","gain":"red"}`, `{"name":"ocean"}`}
		})
		s.do("T", 400*ms)
		s.wantPage("20 themes", "Number 2 of your own themes is left out")
		s.do("\x1b[F", 100*ms)
		s.wantPage("> my desk", "your own, with mistakes", `Your theme "my desk": gain is "red", not a color such as #1A2B3C.`)
		paper, _ := prefs.PaletteOf(prefs.ThemePaper)
		if _, ground, _, _ := s.drawn(); !isColor(ground, paper.Ground) {
			t.Errorf("its background is %v", ground)
		}
		s.do(400*ms, enter, time.Second)
		if saved := s.themes.all(); !slices.Equal(saved, []string{"my desk"}) {
			t.Errorf("saved %q", saved)
		}
	})
}
