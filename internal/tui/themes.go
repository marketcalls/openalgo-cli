package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/marketcalls/openalgo-cli/internal/look"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
)

// This file is about the color themes: which one is on screen, the window that chooses
// one, and the file that keeps the choice.

const (
	whyThemeOn    = "scalping is on, press Esc first to choose a theme"
	whyThemeAlarm = "there is an alarm, choose a theme when it is over"
	whyThemesCut  = "the window with the themes has just closed, press again"
)

// themeSavedMsg says what became of writing the choice.
type themeSavedMsg struct {
	name string
	err  error
}

// themeList is the window that chooses the colors. The selected theme is on the whole
// screen while it is open, see applyTheme, and only Enter keeps it. No key does anything
// else here. Those that close and cancel do not either, unlike in every other window:
// whoever looks at colors does not look at positions. They work again after Esc.
type themeList struct {
	themes []prefs.Own // the palettes, and what is wrong with those of the user's own
	left   string      // why some of the user's own are not in the list, or ""
	at     int
}

func newThemeList(settings prefs.Prefs) *themeList {
	l := &themeList{}
	for _, name := range prefs.Themes() {
		p, _ := prefs.PaletteOf(name)
		l.themes = append(l.themes, prefs.Own{Palette: p})
	}
	for _, own := range settings.OwnThemes() {
		if own.Name == "" {
			l.left = strings.TrimSpace(l.left + " " + own.Wrong)
			continue
		}
		if own.Wrong != "" {
			own.About += ", with mistakes"
		}
		l.themes = append(l.themes, own)
	}
	l.at = max(slices.IndexFunc(l.themes, func(t prefs.Own) bool { return t.Name == settings.Theme }), 0)
	return l
}

// noThemes says why the window with the themes cannot be open now, or "".
func (m *model) noThemes() string {
	switch {
	case m.on():
		return whyThemeOn
	case len(m.snap.Alarms) > 0: // also one that is only a line below the window
		return whyThemeAlarm
	case m.tooSmall():
		return whySmall
	case m.question() != nil:
		return whyQuestion
	}
	return ""
}

func (m *model) openThemes(name string, repeat bool) {
	why := m.gate.distrust(plainKey, m.now)
	if why == "" && (m.gate.repeated(name, onceTime, m.now) || repeat) {
		why = whyHeld
	}
	if why == "" {
		why = m.noThemes()
	}
	if why != "" {
		m.refuse(why, name, 1)
		return
	}
	m.popup = newThemeList(m.prefs)
}

// choosingTheme reports whether the window with the themes is open.
func (m *model) choosingTheme() bool {
	_, open := m.popup.(*themeList)
	return open
}

// followThemes closes the window when something needs the trader. What it has shown ends
// with it.
func (m *model) followThemes() {
	if m.choosingTheme() && m.noThemes() != "" {
		m.popup, m.themesCut = nil, m.now
	}
}

// themesCutOff reports whether followThemes has closed the window a moment ago. The keys
// of that window may still be meant for it then. What came up instead takes the same ones:
// the arrows move the strike, or trade when scalping has turned on, and Enter and Esc
// answer a question or put an alarm away that nobody has read.
func (m *model) themesCutOff() bool { return m.now.Sub(m.themesCut) < typistTime }

func (*themeList) name(*model) string { return "themes" }

func (l *themeList) press(m *model, key, text string, repeat bool) (tea.Cmd, bool) {
	switch key {
	case keyUp:
		l.at = max(l.at-1, 0)
	case keyDown:
		l.at = min(l.at+1, len(l.themes)-1)
	case "home":
		l.at = 0
	case "end":
		l.at = len(l.themes) - 1
	case keyEnter:
		if !repeat && m.confirmed() {
			return m.keepTheme(l.themes[l.at].Name), true
		}
	case keyPaste:
		return nil, false
	case "T": // held: it may not open the window again after Esc
		m.gate.seen(key, m.now)
	default:
		if text != "" || key == "f8" {
			m.gate.seen(key, m.now)
			m.refuse(whyOpen, key, 1)
		}
	}
	return nil, true
}

func (l *themeList) view(m *model, width, height int) []string {
	t := m.theme
	width = min(width, 52)
	inner := width - 4
	selected := l.themes[l.at]
	foot := []string{"", t.gain.Render("BUY +1.25%") + "  " + t.loss.Render("SELL -1.25%") + "  " + t.warn.Render("warning") + "  " + t.key.Render("key") + "  " + t.dim.Render("caption")}
	for _, line := range wrap(cmp.Or(selected.Wrong, l.left), inner, 4) {
		foot = append(foot, t.warn.Render(line))
	}
	lines := []string{t.dim.Render(m.themeNote(selected.Palette, len(l.themes))), ""}

	names := 0
	for _, theme := range l.themes {
		names = max(names, lipgloss.Width(theme.Name))
	}
	room := max(min(height-2-len(wrap(m.news(), inner, 2))-len(lines)-len(foot), 9), 1)
	first := max(min(l.at-room/2, len(l.themes)-room), 0)
	for i, theme := range l.themes[first:min(first+room, len(l.themes))] {
		mark, used := "  ", ""
		if theme.Name == m.prefs.Theme {
			used = "  in use"
		}
		if first+i == l.at {
			mark = "> "
		}
		line := between(mark+left(theme.Name, names)+"  "+theme.About, used, inner)
		if first+i == l.at {
			line = t.pick.Render(line)
		}
		lines = append(lines, line)
	}
	return m.window(t.frameOff, "COLOR THEMES", append(lines, foot...), width, "Up Down look   Enter keep   Esc go back")
}

// themeNote says how many themes there are, or why the selected one may look other than
// it is described.
func (m *model) themeNote(selected prefs.Palette, count int) string {
	switch {
	case !m.colors:
		return "Colors are off, so every theme looks the same."
	case m.profile == colorprofile.ANSI:
		return "With 16 colors, most themes look the same."
	case selected.Ground != "" && m.theme.ground == nil:
		return "This terminal keeps its own background."
	}
	return fmt.Sprintf("%d themes, also for openalgo tui", count)
}

// applyTheme makes the styles again when the theme or the terminal has changed. Nothing
// stores a theme that is only looked at: it is worked out from the open window, so it ends
// with the window, however that closes.
func (m *model) applyTheme() {
	settings := m.prefs
	if l, ok := m.popup.(*themeList); ok {
		settings.Theme = l.themes[l.at].Name
	}
	if settings.Theme == m.themeName {
		return
	}
	m.themeName = settings.Theme
	p, _ := settings.Palette()
	m.theme = newTheme(p, look.Canvas{
		Dark: m.dark, Colors: m.colors, Only256: m.profile == colorprofile.ANSI256, Only16: m.profile == colorprofile.ANSI,
		// With 16 colors the terminal shows those that its user has chosen for its own ground.
		Ground: m.groundKnown && m.profile >= colorprofile.ANSI256,
	})
}

// keepTheme closes the window and goes on with a theme.
func (m *model) keepTheme(name string) tea.Cmd {
	m.popup, m.prefs.Theme = nil, name
	m.say("The theme " + name + " is in use.")
	return m.writeTheme()
}

// writeTheme writes the choice to disk, outside the screen's loop. One write ends before
// the next begins, so that the newest choice is the one that stays.
func (m *model) writeTheme() tea.Cmd {
	if m.saveTheme == nil || m.writing.Load() {
		return nil // themeSaved looks for a newer choice
	}
	m.writing.Store(true)
	name := m.prefs.Theme
	return func() tea.Msg {
		defer m.writing.Store(false)
		return themeSavedMsg{name, m.saveTheme(name)}
	}
}

func (m *model) themeSaved(msg themeSavedMsg) tea.Cmd {
	if msg.err != nil {
		m.say("The theme " + msg.name + " could not be saved, so it ends with this window. " + msg.err.Error())
	}
	if msg.name != m.prefs.Theme {
		return m.writeTheme()
	}
	return nil
}

// finishWriting waits a moment for a choice that is on its way to the disk.
func (m *model) finishWriting() {
	for end := time.Now().Add(killGrace); m.writing.Load() && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
	}
}
