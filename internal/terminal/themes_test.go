package terminal

import (
	"fmt"
	"image/color"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// answers is what a terminal says whose colors can be set.
func (r *rig) answers(ground string) {
	r.send(tea.ColorProfileMsg{Profile: colorprofile.TrueColor})
	r.send(tea.BackgroundColorMsg{Color: lipgloss.Color(ground)})
}

// frozen is the page as it would be at sampleTime, with all its colors.
func (r *rig) frozen() string {
	now := r.m.now
	defer func() { r.m.now = now }()
	r.m.now, r.m.dirty = sampleTime, true
	r.m.View()
	return r.m.page
}

func (r *rig) ground() (ground, text color.Color) {
	v := r.m.View()
	return v.BackgroundColor, v.ForegroundColor
}

func isColor(c color.Color, want string) bool {
	if want == "" {
		return c == nil
	}
	return c == lipgloss.Color(want)
}

// Moving through the list shows each theme on the whole screen, saves nothing, and esc
// leaves everything exactly as it was.
func TestThemesArePreviewed(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {120, 40}} {
		change := func(f *Frame) { f.Prefs.Theme = prefs.ThemeOcean }
		inRig(t, size[0], size[1], change, func(r *rig) {
			r.answers("#101010")
			before := r.frozen()
			r.tap("T")
			if r.open() != dialogThemes || r.m.theme.Name != prefs.ThemeOcean {
				t.Fatalf("open %q in %s\n%s", r.open(), r.m.theme.Name, r.screen())
			}
			r.has("> ocean", "in use")
			at := slices.Index(Themes(), prefs.ThemeOcean)
			for _, name := range Themes()[at+1:] {
				page := r.frozen()
				r.tap("down")
				p, _ := prefs.PaletteOf(name)
				ground, text := r.ground()
				if r.m.theme.Name != name || r.frozen() == page || !isColor(ground, p.Ground) || !isColor(text, p.Text) {
					t.Errorf("%s: the screen is in %s, with the ground %v and the text %v", name, r.m.theme.Name, ground, text)
				}
				if first := strings.SplitN(r.m.page, "\n", 2)[0]; !strings.Contains(first, r.m.theme.Mode(trade.ModeLive)) {
					t.Errorf("%s: the first line is %q", name, first)
				}
				if saved := r.host.frame.Prefs.Theme; saved != prefs.ThemeOcean {
					t.Fatalf("looking at %s saves %s", name, saved)
				}
				for i, line := range strings.Split(r.screen(), "\n") {
					if lipgloss.Width(line) != size[0] {
						t.Errorf("%s: line %d has %d cells", name, i, lipgloss.Width(line))
					}
				}
			}
			r.tap("down") // there is none below the last one
			r.tap("esc")
			if ground, text := r.ground(); r.open() != "" || r.m.theme.Name != prefs.ThemeOcean || ground != nil || text != nil {
				t.Errorf("after esc: open %q in %s, ground %v, text %v", r.open(), r.m.theme.Name, ground, text)
			}
			r.wait(saidFor)
			if r.frozen() != before || r.host.frame.Prefs.Theme != prefs.ThemeOcean {
				t.Error("esc does not bring back the screen of before")
			}
		})
	}
}

func TestEnterKeepsATheme(t *testing.T) {
	inRig(t, 120, 40, nil, func(r *rig) {
		r.answers("#FFFFFF")
		r.tap("T")
		r.enter("paper")
		r.tap("enter")
		ground, _ := r.ground()
		if r.open() != "" || r.host.frame.Prefs.Theme != prefs.ThemePaper || r.m.theme.Name != prefs.ThemePaper || ground == nil {
			t.Errorf("open %q, saved %s, on screen %s, ground %v", r.open(), r.host.frame.Prefs.Theme, r.m.theme.Name, ground)
		}
		if !strings.Contains(r.said(), "The theme paper is in use.") {
			t.Errorf("says %q", r.said())
		}
		r.tap(":")
		r.enter("color theme")
		r.tap("enter")
		if r.open() != dialogThemes {
			t.Fatalf("the command menu opens %q", r.open())
		}
		r.has("> paper")
	})
}

func TestThemesAreFiltered(t *testing.T) {
	inRig(t, 120, 40, func(f *Frame) { f.Prefs.Theme = prefs.ThemeDusk }, func(r *rig) {
		r.tap("T")
		r.enter("mid")
		r.has("> midnight")
		r.hasNot("  standard  ", "  dusk  ")
		if r.m.theme.Name != prefs.ThemeMidnight {
			t.Errorf("the first one found is not shown but %s", r.m.theme.Name)
		}
		r.enter("qq")
		if r.m.theme.Name != prefs.ThemeDusk {
			t.Errorf("with nothing found the screen is in %s", r.m.theme.Name)
		}
		r.tap("enter")
		if r.open() != dialogThemes || !strings.Contains(r.said(), "No theme has these letters") {
			t.Errorf("enter on nothing: open %q, says %q", r.open(), r.said())
		}
		r.tap("ctrl+u")
		r.has("> dusk")
		r.enter("light ground") // what a theme looks like counts as well
		r.has("paper")
		r.hasNot("midnight")
		r.tap("ctrl+u", "up")
		if r.m.theme.Name != prefs.ThemeForest {
			t.Errorf("above dusk is %s", r.m.theme.Name)
		}
		row := slices.IndexFunc(strings.Split(r.screen(), "\n"), func(line string) bool { return strings.Contains(line, " ember ") })
		r.send(tea.MouseClickMsg{X: r.m.top().at.x + 4, Y: row, Button: tea.MouseLeft})
		if r.m.theme.Name != prefs.ThemeEmber || r.host.frame.Prefs.Theme != prefs.ThemeDusk || r.open() != dialogThemes {
			t.Errorf("a click shows %s, saved is %s", r.m.theme.Name, r.host.frame.Prefs.Theme)
		}
		at := r.m.top().at
		r.send(tea.MouseWheelMsg{X: at.x + 4, Y: at.y + 5, Button: tea.MouseWheelUp})
		if r.m.theme.Name == prefs.ThemeEmber {
			t.Error("the wheel does nothing")
		}
	})
}

// Whatever ends the program or the window while somebody looks at a theme, the one in
// use stays.
func TestAPreviewIsNeverSaved(t *testing.T) {
	for name, end := range map[string]func(r *rig){
		"ctrl+c":            func(r *rig) { r.tap("ctrl+c") },
		"a signal":          func(r *rig) { r.send(doneMsg{}) },
		"the window closes": func(r *rig) { r.send(inputMsg{}) },
		"the server is gone": func(r *rig) {
			r.change(func(d *desk.Snapshot, _ *ticket.Snapshot) {
				d.Server.Reach, d.Server.Mode, d.Server.Since = desk.Down, trade.ModeUnknown, time.Now()
			})
			r.wait(time.Minute)
			r.has("OpenAlgo does not answer", "> ")
		},
		"a small window": func(r *rig) {
			r.send(tea.WindowSizeMsg{Width: 60, Height: 20})
			r.tap("enter")
		},
		"the window of the switch": func(r *rig) {
			r.tap("f8")
			if r.open() != PanelSwitch {
				t.Errorf("f8 opens %q", r.open())
			}
			r.tap("esc")
		},
	} {
		t.Run(name, func(t *testing.T) {
			inRig(t, 120, 40, func(f *Frame) { f.Prefs.Theme = prefs.ThemeSlate }, func(r *rig) {
				r.tap("T", "down", "down")
				if r.m.theme.Name == prefs.ThemeSlate {
					t.Fatal("nothing is shown, so this proves nothing")
				}
				end(r)
				if got := r.host.frame.Prefs.Theme; got != prefs.ThemeSlate {
					t.Errorf("%s was saved", got)
				}
			})
		})
	}
}

// While the window is open, every key of every pane is typed into it, moves in it, or
// does nothing.
func TestNoKeyReachesAPaneBehindTheThemes(t *testing.T) {
	var keys []string
	for _, spec := range Specs() {
		for _, a := range spec.New().Actions() {
			keys = append(keys, a.Keys...)
		}
	}
	for _, g := range Globals() {
		if g.ID != GlobalBack && g.ID != GlobalLeave {
			keys = append(keys, g.Keys...)
		}
	}
	for _, w := range Workspaces() {
		keys = append(keys, w.Key)
	}
	slices.Sort(keys)
	keys = slices.DeleteFunc(slices.Compact(keys), func(key string) bool { return key == "enter" || key == "f8" })
	for i, w := range Workspaces() {
		inRig(t, 120, 40, nil, func(r *rig) {
			r.m.goTo(i)
			r.do(func() {})
			focus := r.m.focused()
			r.tap("T")
			r.host.calls = nil
			for _, key := range keys {
				r.send(keyMsg(key))
				r.wait(200 * time.Millisecond)
				if r.open() != dialogThemes || len(r.m.layers) != 1 || r.m.workspace != i || r.m.focused() != focus {
					t.Fatalf("%s: %s opens %q, focus %s", w.Name, key, r.open(), r.m.focused())
				}
			}
			r.send(tea.MouseClickMsg{X: 2, Y: r.m.height - 5, Button: tea.MouseLeft})
			for _, call := range r.host.calls {
				if !strings.HasPrefix(call, "watch") {
					t.Errorf("%s: a key does %q", w.Name, call)
				}
			}
		})
	}
}

// The terminal gets another ground only when it has said that it has one, and when it
// knows enough colors for what is written on it.
func TestWhenTheGroundIsSet(t *testing.T) {
	midnight, _ := prefs.PaletteOf(prefs.ThemeMidnight)
	profile := func(p colorprofile.Profile) tea.Msg { return tea.ColorProfileMsg{Profile: p} }
	white := tea.BackgroundColorMsg{Color: lipgloss.Color("#FFFFFF")}
	for _, test := range []struct {
		name  string
		msgs  []tea.Msg
		off   bool // colors are off
		theme string
		want  bool
		gain  string // where the terminal's own ground decides
	}{
		{"an answer", []tea.Msg{profile(colorprofile.TrueColor), white}, false, prefs.ThemeMidnight, true, midnight.Gain.Dark},
		{"the other way round", []tea.Msg{white, profile(colorprofile.ANSI256)}, false, prefs.ThemeMidnight, true, ""},
		{"no answer", []tea.Msg{profile(colorprofile.TrueColor)}, false, prefs.ThemeMidnight, false, midnight.Gain.Dark},
		{"an answer that names no color", []tea.Msg{profile(colorprofile.TrueColor), tea.BackgroundColorMsg{}}, false, prefs.ThemeMidnight, false, midnight.Gain.Dark},
		{"16 colors", []tea.Msg{profile(colorprofile.ANSI), white}, false, prefs.ThemeMidnight, false, ""},
		{"no colors", []tea.Msg{profile(colorprofile.ASCII), white}, false, prefs.ThemeMidnight, false, midnight.Gain.Light},
		{"NO_COLOR", []tea.Msg{profile(colorprofile.TrueColor), white}, true, prefs.ThemeMidnight, false, ""},
		{"plain", []tea.Msg{profile(colorprofile.TrueColor), white}, false, prefs.ThemePlain, false, ""},
		{"a theme without one", []tea.Msg{profile(colorprofile.TrueColor), white}, false, prefs.ThemeOcean, false, ""},
	} {
		inRig(t, 80, 24, func(f *Frame) { f.Prefs.Theme = test.theme }, func(r *rig) {
			r.m.cfg.NoColor, r.m.themeName = test.off, ""
			for _, msg := range test.msgs {
				r.send(msg)
			}
			ground, text := r.ground()
			if (ground != nil) != test.want || (text != nil) != test.want {
				t.Errorf("%s: the ground is %v and the text %v", test.name, ground, text)
			}
			if r.m.recolored.Load() != test.want {
				t.Errorf("%s: recolored is %t", test.name, r.m.recolored.Load())
			}
			if test.gain != "" && r.m.theme.Gain.GetForeground() != lipgloss.Color(test.gain) {
				t.Errorf("%s: gain is %v, want %s", test.name, r.m.theme.Gain.GetForeground(), test.gain)
			}
			if test.want {
				return
			}
			r.tap("T")
			switch {
			case test.off:
				r.has("Colors are off")
			case test.name == "16 colors":
				r.has("With 16 colors, most themes look the same.")
			case test.theme == prefs.ThemeMidnight:
				r.has("keeps its own background")
			}
		})
	}
}

// The blocks that say the mode are the same in every theme, whatever a file says.
func TestTheBlocksAreTheSameEverywhere(t *testing.T) {
	settings := prefs.Default()
	settings.Themes = []prefs.OwnTheme{
		`{"name":"mine","base":"paper","live":"#101010","LIVE":"#101010","sandbox":{"dark":"#F5A524"},"alarm":"#00FF00","mode":"#000000","pick":"#EEDDCC"}`,
		`{"name":"dark mine","ground":"#000000","text":"#FFFFFF","gain":"#F5A524","loss":"#1D4ED8"}`,
	}
	names := settings.ThemeNames()
	if len(names) != len(Themes())+2 {
		t.Fatalf("the names are %q", names)
	}
	standard := themed(ThemeStandard, true, true)
	for want, block := range map[string]lipgloss.Style{"#F5A524": standard.Live, "#1D4ED8": standard.Sandbox, "#C01C28": standard.Alarm} {
		if block.GetBackground() != lipgloss.Color(want) {
			t.Errorf("a block is on %v, want %s", block.GetBackground(), want)
		}
	}
	for _, name := range names {
		if name == ThemePlain {
			continue
		}
		settings.Theme = name
		p, _ := settings.Palette()
		for _, canvas := range []Canvas{{Colors: true}, {Dark: true, Colors: true}, {Colors: true, Ground: true}, {Colors: true, Only256: true, Ground: true}} {
			theme := NewTheme(p, canvas)
			for what, pair := range map[string][2]lipgloss.Style{"LIVE": {theme.Live, standard.Live}, "SANDBOX": {theme.Sandbox, standard.Sandbox}, "alarm": {theme.Alarm, standard.Alarm}} {
				if pair[0].Render("x") != pair[1].Render("x") {
					t.Errorf("%s changes the %s block", name, what)
				}
			}
		}
	}
	for _, own := range settings.OwnThemes()[:1] {
		for _, field := range []string{`"LIVE"`, `"alarm"`, `"live"`, `"mode"`, `"sandbox"`} {
			if !strings.Contains(own.Wrong, field+" is nothing that a theme can change") {
				t.Errorf("%s in the file is not named: %q", field, own.Wrong)
			}
		}
	}
}

// A theme from the file is in the list, and what is wrong with it is said at the start
// and in the window.
func TestOwnThemesOnScreen(t *testing.T) {
	change := func(f *Frame) {
		f.Prefs.Themes = []prefs.OwnTheme{`{"name":"my desk","base":"paper","gain":"red"}`, `{"name":"ocean"}`}
		f.Prefs.Private = true
	}
	for _, size := range [][2]int{{80, 24}, {160, 45}} {
		inRig(t, size[0], size[1], change, func(r *rig) {
			r.answers("#000000")
			seen := ""
			for range 8 {
				seen += r.said()
				r.tap("esc")
			}
			for _, want := range []string{`Your theme "my desk": gain is "red"`, "Number 2 of your own themes is left out"} {
				if !strings.Contains(seen, want) {
					t.Errorf("at the start %q is not said but %q", want, seen)
				}
			}
			r.tap("T")
			r.has("! Number 2 of your own themes is left out:", "belongs to a theme of the program.")
			r.enter("desk")
			r.has("> my desk", "your own", `! Your theme "my desk": gain is "red"`, "such as #1A2B3C.")
			ground, _ := r.ground()
			if paper, _ := prefs.PaletteOf(prefs.ThemePaper); !isColor(ground, paper.Ground) {
				t.Errorf("its ground is %v", ground)
			}
			r.tap("enter")
			if got := r.host.frame.Prefs.Theme; got != "my desk" {
				t.Errorf("saved is %q", got)
			}
			r.tap(":")
			r.enter("use the theme my desk")
			r.has("it is in use")
		})
	}
}

// However much is wrong, the list keeps some rows and the text its first words.
func TestMuchIsWrongWithOwnThemes(t *testing.T) {
	change := func(f *Frame) {
		wrong := `{"name":"mine","gain":1,"loss":2,"warn":3,"dim":4,"key":5,"border":6,"pick":7,"mark":8,"ground":9,"text":10}`
		f.Prefs.Themes = []prefs.OwnTheme{prefs.OwnTheme(wrong), "1", "2", "3", "4", "5", "6"}
	}
	inRig(t, 80, 24, change, func(r *rig) {
		r.tap("T")
		r.has("> standard", "! Number 2", "There is more.")
		r.enter("mine")
		r.has("> mine", `! Your theme "mine"`, "and 5 more.")
	})
}

// The window opens at once also with a long list, and a start does not ask to put away one
// notice after the other.
func TestManyOwnThemes(t *testing.T) {
	change := func(f *Frame) {
		for i := range 500 {
			f.Prefs.Themes = append(f.Prefs.Themes, prefs.OwnTheme(fmt.Sprintf(`{"name":"mine %d","base":"paper","gain":"red"}`, i)))
		}
	}
	f := sampleFrame(80, 24, false)
	change(&f)
	host := newFakeHost(f)
	m, err := newShell(Config{
		Desk: host.Desk(), Tickets: host.Tickets(), Alerts: host.Alerts(), Prefs: host.Prefs(), Log: slog.New(slog.DiscardHandler),
	}, Specs(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	begin := time.Now()
	m.openThemes()
	if took := time.Since(begin); took > 2*time.Second {
		t.Errorf("the window needs %s to open", took)
	}
	inRig(t, 80, 24, change, func(r *rig) {
		about := 0
		for _, n := range r.m.notices(r.m.drawn()) {
			if strings.HasPrefix(n.id, "theme") {
				about++
				if !strings.Contains(n.text, "500 of your own themes") {
					t.Errorf("the notice says %q", n.text)
				}
			}
		}
		if about != 1 {
			t.Errorf("%d notices are about themes", about)
		}
		r.tap("T")
		r.enter("mine 77")
		r.has("> mine 77", "your own, with mistakes", `gain is "red"`)
	})
}

// A terminal with 16 colors takes them by what they are called. All of them are its user's
// choice, so no theme can put one of them behind another.
func TestThemesOf16Colors(t *testing.T) {
	settings := prefs.Default()
	settings.Themes = []prefs.OwnTheme{`{"name":"gold","gain":{"light":"#7A5A00","dark":"#FFD700"}}`, `{"name":"the other way round","gain":{"light":"#B92A28","dark":"#FD9186"},"loss":{"light":"#067138","dark":"#67CD87"}}`}
	for _, name := range settings.ThemeNames() {
		if name == ThemePlain {
			continue
		}
		settings.Theme = name
		p, _ := settings.Palette()
		for _, dark := range []bool{false, true} {
			theme := NewTheme(p, Canvas{Dark: dark, Colors: true, Only16: true})
			color := func(s lipgloss.Style) color.Color { return colorprofile.ANSI.Convert(s.GetForeground()) }
			want := map[bool][2]ansi.BasicColor{false: {ansi.Green, ansi.Red}, true: {ansi.BrightGreen, ansi.BrightRed}}[dark]
			switch name {
			case prefs.ThemeBlueOrange:
				want[0] += ansi.Blue - ansi.Green
			case "the other way round":
				want[0], want[1] = want[1], want[0]
			}
			if color(theme.Gain) != want[0] || color(theme.Loss) != want[1] {
				t.Errorf("%s, dark %t: gain is %v and loss %v, want %v", name, dark, color(theme.Gain), color(theme.Loss), want)
			}
			if color(theme.Warn) == color(theme.Loss) || color(theme.Warn) == color(theme.Gain) {
				t.Errorf("%s, dark %t: a warning looks like gain or loss", name, dark)
			}
			if theme.Quiet.Render("x") != NewTheme(p, Canvas{Dark: dark, Colors: true}).Quiet.Render("x") {
				t.Errorf("%s, dark %t: the block of an unknown mode has changed", name, dark)
			}
			seen := map[any]bool{}
			for _, line := range theme.Indicators {
				seen[color(line)] = true
			}
			if len(seen) != len(theme.Indicators) {
				t.Errorf("%s, dark %t: two lines look the same", name, dark)
			}
			for what, row := range map[string]lipgloss.Style{"selected": theme.Pick, "marked": theme.Mark} {
				if row.Render("x") == theme.Plain.Render("x") {
					t.Errorf("%s: the %s row looks like any other", name, what)
				}
				for _, word := range []lipgloss.Style{theme.Plain, theme.Dim, theme.Key, theme.Gain, theme.Loss, theme.Warn} {
					if in := word.Inherit(row); in.GetBackground() != lipgloss.NewStyle().GetBackground() {
						t.Errorf("%s, dark %t: %v is written on %v in the %s row", name, dark, color(in), colorprofile.ANSI.Convert(in.GetBackground()), what)
					}
				}
			}
		}
	}
}

func TestThemeOf256Colors(t *testing.T) {
	p, _ := prefs.PaletteOf(prefs.ThemeEmber)
	theme := NewTheme(p, Canvas{Colors: true, Only256: true})
	gain, loss := theme.Gain.GetForeground(), theme.Loss.GetForeground()
	if _, ok := gain.(ansi.IndexedColor); !ok || gain == loss {
		t.Errorf("gain is %v and loss %v", gain, loss)
	}
}

func TestThemeWindow(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {120, 40}} {
		inRig(t, size[0], size[1], nil, func(r *rig) {
			r.answers("#000000")
			r.tap("T")
			r.enter("midn")
			name := "screen-themes-" + map[int]string{80: "80x24", 120: "120x40"}[size[0]]
			golden(t, name+"-color", r.frozen())
			golden(t, name, ansi.Strip(r.frozen()))
		})
	}
}
