package terminal

import (
	"slices"
	"strings"
	"unicode"

	"github.com/marketcalls/openalgo-cli/internal/prefs"
)

// settings are the commands that only change how the terminal looks and sounds.
func (m *shell) settings() (list []command) {
	now := m.cfg.Prefs.Get()
	change := func(name string, edit func(*prefs.Prefs)) command {
		return command{name: name, where: "setting", run: func() {
			_ = m.cfg.Prefs.Update(func(p *prefs.Prefs) error { edit(p); return nil })
		}}
	}
	for _, theme := range now.ThemeNames() {
		c := change("Use the theme "+theme, func(p *prefs.Prefs) { p.Theme = theme })
		if theme == now.Theme {
			c.why = "it is in use"
		}
		list = append(list, c)
	}
	sound, mouse := "Turn the sound of alerts off", "Leave the mouse to the terminal, to select text"
	if now.Quiet {
		sound = "Turn the sound of alerts on"
	}
	if !now.Mouse {
		mouse = "Use the mouse here again"
	}
	return append(list,
		change(sound, func(p *prefs.Prefs) { p.Quiet = !now.Quiet }),
		change(mouse, func(p *prefs.Prefs) { p.Mouse = !now.Mouse }),
	)
}

// search returns the commands whose name or place has all the letters typed, in
// their order, the best match first.
func search(commands []command, typed string) []command {
	if typed == "" {
		return commands
	}
	type hit struct {
		command
		score int
	}
	var hits []hit
	for _, c := range commands {
		if score, ok := match(c.name+" "+c.where, typed); ok {
			hits = append(hits, hit{c, score})
		}
	}
	slices.SortStableFunc(hits, func(a, b hit) int { return b.score - a.score })
	out := make([]command, len(hits))
	for i, h := range hits {
		out[i] = h.command
	}
	return out
}

// match reports whether text has the letters of typed in this order, in any letter
// case and with anything in between. Letters at the start of a word and letters side
// by side score higher.
func match(text, typed string) (score int, ok bool) {
	letters := []rune(strings.ToLower(text))
	best, found := 0, false
	want := slices.DeleteFunc([]rune(strings.ToLower(typed)), unicode.IsSpace)
	if len(want) == 0 {
		return 0, true
	}
	for start, r := range letters { // the best place to begin is not always the first
		if r != want[0] {
			continue
		}
		at, total, previous := 0, 0, start-1
		for i := start; i < len(letters) && at < len(want); i++ {
			if letters[i] != want[at] {
				continue
			}
			switch {
			case i == 0 || !unicode.IsLetter(letters[i-1]) && !unicode.IsDigit(letters[i-1]):
				total += 8
			case i == previous+1 && at > 0:
				total += 5
			}
			total -= min(i-previous-1, 3)
			previous = i
			at++
		}
		if at == len(want) && (!found || total > best) {
			best, found = total, true
		}
	}
	return best, found
}
