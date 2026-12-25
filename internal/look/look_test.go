package look

import (
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
)

// The blocks that say what is real are the same in every theme and on every terminal that
// has colors, and without colors LIVE is still not SANDBOX.
func TestTheBlocks(t *testing.T) {
	block := func(text, ground string) string {
		return lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(text)).Background(lipgloss.Color(ground)).Render("x")
	}
	for _, name := range prefs.Themes() {
		p, _ := prefs.PaletteOf(name)
		for _, on := range []Canvas{{}, {Dark: true}, {Colors: true}, {Colors: true, Dark: true}, {Colors: true, Ground: true}, {Colors: true, Only256: true, Ground: true}, {Colors: true, Only16: true}} {
			s := New(p, on)
			if s.Colors != (on.Colors && name != prefs.ThemePlain) {
				t.Errorf("%s on %+v: colors are %t", name, on, s.Colors)
			}
			if s.Live.Render("x") == s.Sandbox.Render("x") {
				t.Errorf("%s on %+v: LIVE and SANDBOX look the same", name, on)
			}
			if !s.Colors {
				continue
			}
			for what, pair := range map[string][2]string{
				"LIVE":    {s.Live.Render("x"), block("#1A1200", prefs.LiveGround)},
				"SANDBOX": {s.Sandbox.Render("x"), block("#FFFFFF", prefs.SandboxGround)},
				"ALARM":   {s.Alarm.Render("x"), block("#FFFFFF", prefs.AlarmGround)},
			} {
				if pair[0] != pair[1] {
					t.Errorf("%s on %+v: %s is %q, want %q", name, on, what, pair[0], pair[1])
				}
			}
		}
	}
}

// A background of its own comes with a text that can be read on it, and it decides whether
// the light or the dark colors are used, whatever the terminal has.
func TestTheGroundOfATheme(t *testing.T) {
	for _, name := range prefs.Themes() {
		p, _ := prefs.PaletteOf(name)
		for _, dark := range []bool{false, true} {
			s := New(p, Canvas{Colors: true, Dark: dark, Ground: true})
			if own := p.Ground != ""; (s.Ground != nil) != own || (s.Text != nil) != own || s.Dark != (own && p.Dark() || !own && dark) {
				t.Errorf("%s: on %v with %v, dark %t", name, s.Ground, s.Text, s.Dark)
			}
			if s := New(p, Canvas{Colors: true, Dark: dark}); s.Ground != nil || s.Text != nil || s.Dark != dark {
				t.Errorf("%s changes the background of a terminal that cannot have another", name)
			}
		}
	}
}
