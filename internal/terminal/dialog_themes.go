package terminal

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
)

const dialogThemes PanelID = "themes"

// wrongLines is the room for what is wrong with a theme. Some themes must stay in view.
const wrongLines = 6

// themeDialog is the list of themes. The selected one is on the whole screen while the
// window is open, see shell.applyTheme, and only enter saves it.
type themeDialog struct {
	menuDialog // the text field, the list and the mouse
	used       string
	grounds    map[string]string // of the themes that have one
	wrong      map[string]string // see prefs.Own; "" has those that are left out
}

func (m *shell) openThemes() {
	settings := m.cfg.Prefs.Get()
	d := &themeDialog{menuDialog: menuDialog{shell: m}, used: settings.Theme, grounds: map[string]string{}, wrong: map[string]string{}}
	add := func(p prefs.Palette) {
		d.grounds[p.Name] = p.Ground
		d.commands = append(d.commands, command{name: p.Name, where: p.About, run: func() {
			_ = m.cfg.Prefs.Update(func(change *prefs.Prefs) error { change.Theme = p.Name; return nil })
			m.Say(ticket.LevelNote, "The theme "+p.Name+" is in use.")
		}})
	}
	for _, name := range Themes() {
		p, _ := prefs.PaletteOf(name)
		add(p)
	}
	for _, own := range m.own {
		d.wrong[own.Name] = strings.TrimSpace(d.wrong[own.Name] + " " + own.Wrong)
		if own.Name == "" {
			continue
		}
		if own.Wrong != "" {
			own.About += ", with mistakes"
		}
		add(own.Palette)
	}
	d.settle()
	m.push(&layer{id: dialogThemes, title: "Color themes", panel: d, width: 52, height: 18})
}

// settle selects the theme in use while nothing is typed. Otherwise the best match is
// selected already.
func (d *themeDialog) settle() {
	if d.input.String() == "" {
		d.at = slices.IndexFunc(d.commands, func(c command) bool { return c.name == d.used })
	}
}

// selected is the theme to show: the one in use while no name has the letters typed.
func (d *themeDialog) selected() string {
	if list := d.matching(); d.at >= 0 && d.at < len(list) {
		return list[d.at].name
	}
	return d.used
}

func (d *themeDialog) Text(h Host, f Frame, text string) {
	d.menuDialog.Text(h, f, text)
	d.settle()
}

func (d *themeDialog) Edit(h Host, f Frame, key string) {
	d.menuDialog.Edit(h, f, key)
	d.settle()
}

func (d *themeDialog) View(f Frame) string {
	list, foot := d.matching(), d.foot(f)
	lines := []string{inputLine(f, &d.input, f.Width), f.Theme.Dim.Render(d.status(f, len(list))), ""}
	names := 0
	for _, c := range d.commands {
		names = max(names, lipgloss.Width(c.name))
	}
	from, to := d.window(len(list), f.Height-len(lines)-len(foot))
	for i := from; i < to; i++ {
		used := ""
		if list[i].name == d.used {
			used = "  in use"
		}
		lines = append(lines, d.line(f, i, Between(Left(list[i].name, names)+"  "+list[i].where, used, f.Width-2)))
	}
	blank := slices.Repeat([]string{""}, max(f.Height-len(lines)-len(foot), 0))
	return Block(slices.Concat(lines, blank, foot), f.Width, f.Height)
}

// status says how many themes there are, and why the selected one may look other than
// described.
func (d *themeDialog) status(f Frame, found int) string {
	switch {
	case found == 0:
		return "No theme has these letters."
	case d.shell.cfg.NoColor:
		return "Colors are off, so every theme looks the same."
	case d.shell.profile == colorprofile.ANSI:
		return "With 16 colors, most themes look the same."
	case d.grounds[d.selected()] != "" && f.Theme.Ground == nil:
		return "This terminal keeps its own background."
	case found == 1:
		return "1 theme"
	}
	return fmt.Sprintf("%d themes", found)
}

// foot is a sample of the colors, since the window can cover those of the panes. Below it
// is what is wrong with the selected theme, or else with those that are not in the list:
// a notice has room for the start of it only.
func (d *themeDialog) foot(f Frame) []string {
	t := f.Theme
	foot := []string{
		"",
		t.Gain.Render("gain +1.25%") + "  " + t.Loss.Render("loss -1.25%") + "  " + t.Warn.Render("warning") + "  " + t.Key.Render("key") + "  " + t.Dim.Render("caption"),
		"chart lines",
	}
	for i, line := range t.Indicators {
		foot[2] += "  " + line.Render(fmt.Sprintf("line %d", i+1))
	}
	why := cmp.Or(d.wrong[d.selected()], d.wrong[""])
	if why == "" {
		return foot
	}
	lines := sheetWrap("! "+Flat(why), f.Width)
	if len(lines) > wrongLines {
		lines = append(lines[:wrongLines-1], "There is more. Correct this first.")
	}
	for _, line := range lines {
		foot = append(foot, t.Warn.Render(line))
	}
	return foot
}

func (d *themeDialog) Actions() []Action {
	return pickerActions(dialogThemes, &d.picker, func(Frame) int { return len(d.matching()) }, Action{
		Name: "Use this theme", Short: "use it",
		Ready: func(Frame) (bool, string) { return len(d.matching()) > 0, "No theme has these letters." },
		Run: func(h Host, _ Frame) {
			c := d.matching()[d.at]
			h.Close()
			c.run()
		},
	})
}
