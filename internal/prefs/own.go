package prefs

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// OwnTheme is one theme of the user's own, word for word as it is in the file, so that
// nothing is lost of what cannot be used. It is JSON:
//
//	{"name": "my desk", "base": "ocean", "ground": "#101418", "gain": "#66DD88",
//	 "loss": {"light": "#A3231E", "dark": "#FF9A8F"}}
//
// Everything but the name can be left out and then comes from the base, which is a
// theme of the program or one of the user's own further up, or else the standard one.
// The colors are ground, text, dim, key, gain, loss, warn, border, pick, mark and
// lines, a list. Each is that of Palette with the same name. There is none for the
// blocks that say LIVE and SANDBOX: they look the same in every theme.
type OwnTheme string

func (t OwnTheme) MarshalJSON() ([]byte, error) { return []byte(t), nil }

func (t *OwnTheme) UnmarshalJSON(data []byte) error {
	var text bytes.Buffer
	err := json.Compact(&text, data)
	*t = OwnTheme(text.String())
	return err
}

// ownThemes reads the list in the file. Anything else than a list is taken for its only
// element, so that it stays in the file as well. ok is false for a text that is nested so
// deep that the file cannot hold it as an element.
func ownThemes(raw json.RawMessage) (themes []OwnTheme, ok bool) {
	if raw == nil || json.Unmarshal(raw, &themes) == nil {
		return themes, true
	}
	var file struct{ Themes []OwnTheme }
	ok = json.Unmarshal(slices.Concat([]byte(`{"themes":[`), raw, []byte(`]}`)), &file) == nil
	return file.Themes, ok
}

// Own is what can be used of an OwnTheme.
type Own struct {
	Palette // without a Name when nothing can be used
	// Wrong says what cannot be used and why, for the user, or "".
	Wrong string
}

const (
	aboutOwn = "your own"

	// The text of a theme that names a ground and no text.
	textOnDark  = "#E3E5E8"
	textOnLight = "#22262C"

	// readable is the least contrast between a color and what is below it. It is lower
	// than that of the themes of the program: a matter of taste is left to the user, and
	// only a figure that nobody can see is refused.
	readable = 3.0
	// alike is how far gain and loss must be apart, and a ground from the blocks on it.
	alike = 0.1
	// maxWrong is how many mistakes of one theme are named.
	maxWrong = 5
)

// OwnThemes reads the themes of the user's own, in the order of the file.
func (p Prefs) OwnThemes() (own []Own) {
	for i, text := range p.Themes {
		own = append(own, text.read(i+1, own))
	}
	return own
}

// ThemeNames lists the names of all themes in the order of the menu: those of the
// program, then the user's own.
func (p Prefs) ThemeNames() []string {
	names := Themes()
	for _, own := range p.OwnThemes() {
		if own.Name != "" {
			names = append(names, own.Name)
		}
	}
	return names
}

// Palette returns the colors of the theme in use. See PaletteOf for ok.
func (p Prefs) Palette() (palette Palette, ok bool) { return lookUp(p.Theme, p.OwnThemes()) }

func lookUp(name string, own []Own) (p Palette, ok bool) {
	for _, theme := range own {
		if name != "" && theme.Name == name {
			return theme.Palette, true
		}
	}
	return PaletteOf(name)
}

// read takes what can be used. number is its place in the file, and before are those
// above it.
func (t OwnTheme) read(number int, before []Own) Own {
	r := &themeReader{}
	leftOut := func(why string) Own {
		return Own{Wrong: fmt.Sprintf("Number %d of your own themes is left out: %s.", number, why)}
	}
	if json.Unmarshal([]byte(t), &r.fields) != nil || r.fields == nil {
		return leftOut("it is " + shown(json.RawMessage(t)) + ", not a theme in { }")
	}
	var name string
	_ = json.Unmarshal(r.field("name"), &name) // no name is as good as a wrong one
	name = strings.TrimSpace(name)
	same := func(other string) bool { return strings.EqualFold(other, name) }
	switch n := utf8.RuneCountInString(name); {
	case n == 0 || n > MaxName || strings.ContainsFunc(name, func(c rune) bool { return !unicode.IsPrint(c) }):
		return leftOut(fmt.Sprintf("its name must have 1 to %d letters or signs", MaxName))
	case slices.ContainsFunc(Themes(), same):
		return leftOut(fmt.Sprintf("the name %q belongs to a theme of the program", name))
	case slices.ContainsFunc(before, func(o Own) bool { return same(o.Name) }):
		return leftOut(fmt.Sprintf("the name %q is there twice", name))
	}

	base := ThemeStandard
	if raw := r.field("base"); raw != nil {
		var wanted string
		_ = json.Unmarshal(raw, &wanted)
		if _, ok := lookUp(wanted, before); ok {
			base = wanted
		} else {
			r.say("base %s is no theme with colors, or not further up in the list, so it begins with %s", shown(raw), base)
		}
	}
	r.p, _ = lookUp(base, before)
	r.read()
	r.p.Name, r.p.About = name, aboutOwn
	if len(r.wrong) == 0 {
		return Own{Palette: r.p}
	}
	if more := len(r.wrong) - maxWrong; more > 0 {
		r.wrong = append(r.wrong[:maxWrong], fmt.Sprintf("and %d more", more))
	}
	return Own{Palette: r.p, Wrong: fmt.Sprintf("Your theme %q: %s.", name, strings.Join(r.wrong, "; "))}
}

// themeReader puts the colors of one theme over those of its base.
type themeReader struct {
	fields map[string]json.RawMessage // what was not read yet
	p      Palette
	wrong  []string
}

func (r *themeReader) say(format string, args ...any) {
	r.wrong = append(r.wrong, fmt.Sprintf(format, args...))
}

// field takes one field out, or returns nil when it is missing or null.
func (r *themeReader) field(name string) json.RawMessage {
	raw := r.fields[name]
	delete(r.fields, name)
	if string(raw) == "null" {
		return nil
	}
	return raw
}

// read goes from the bottom up: the ground must suit the colors of the base, the rows
// the ground, and what is written the rows.
func (r *themeReader) read() {
	r.ground()
	base := r.p
	shows := func(color string, dark bool) bool {
		onOwn := base.Ground != "" && base.Dark() == dark
		return !base.hiddenOn(color, dark) && (!onOwn || contrast(base.Text, color) >= readable)
	}
	r.shade("pick", r.field("pick"), &r.p.Pick, "hides what is written on it", shows)
	r.shade("mark", r.field("mark"), &r.p.Mark, "hides what is written on it", shows)
	r.shade("border", r.field("border"), &r.p.Border, "cannot be seen on the ground", func(color string, dark bool) bool {
		return contrast(color, r.p.below(dark)) >= 1.2
	})
	for _, dark := range []bool{false, true} {
		if (r.p.Ground == "" || r.p.Dark() == dark) && contrast(r.p.Pick.On(dark), r.p.below(dark)) < 1.1 {
			r.say("a selected row looks like the ground, so give pick another color than %s", r.p.Pick.On(dark))
		}
	}
	const unreadable = "cannot be read on the ground and on a selected row"
	for _, word := range r.p.words() {
		r.shade(word.name, r.field(word.name), word.shade, unreadable, r.p.reads)
	}
	if raw := r.field("lines"); raw != nil {
		var lines []json.RawMessage
		if json.Unmarshal(raw, &lines) != nil {
			r.say("lines is %s, not a list of colors", shown(raw))
		}
		if len(lines) > MaxIndicators {
			r.say("lines has more than %d colors, and the others are not used", MaxIndicators)
			lines = lines[:MaxIndicators]
		}
		for i, line := range lines {
			r.shade(fmt.Sprintf("line %d", i+1), line, &r.p.Lines[i], unreadable, r.p.reads)
		}
	}
	if apart(r.p.Gain.Light, r.p.Loss.Light) < alike || apart(r.p.Gain.Dark, r.p.Loss.Dark) < alike {
		r.say("gain and loss look the same, so both come from its base")
		r.p.Gain, r.p.Loss = base.Gain, base.Loss
	}
	for _, name := range slices.Sorted(maps.Keys(r.fields)) {
		r.say("%q is nothing that a theme can change", name)
	}
}

func (r *themeReader) ground() {
	if raw := r.field("ground"); raw != nil {
		if color, ok := r.color("ground", raw); ok {
			with := r.p
			with.Ground = color
			switch block := blockLike(color); {
			case block != "":
				r.say("ground %s is too close to the color of the %s block", color, block)
			case with.hiddenOn(color, with.Dark()):
				r.say("ground %s is neither dark nor light enough to read on", color)
			default:
				r.p.Ground = color
			}
		}
	}
	if r.p.Ground != "" && (r.p.Text == "" || !r.p.reads(r.p.Text, r.p.Dark())) {
		r.p.Text = Shade{Light: textOnLight, Dark: textOnDark}.On(r.p.Dark())
	}
	if raw := r.field("text"); raw != nil {
		color, ok := r.color("text", raw)
		switch {
		case !ok:
		case r.p.Ground == "":
			r.say("text is only for a theme with a ground of its own")
		case !r.p.reads(color, r.p.Dark()):
			r.say("text %s cannot be read on the ground and on a selected row", color)
		default:
			r.p.Text = color
		}
	}
}

// blockLike names the block that would not stand out from a ground, or returns "".
func blockLike(ground string) string {
	switch {
	case apart(ground, LiveGround) < alike:
		return "LIVE"
	case apart(ground, SandboxGround) < alike:
		return "SANDBOX"
	case apart(ground, AlarmGround) < alike:
		return "ALARM"
	}
	return ""
}

// color reads one color.
func (r *themeReader) color(name string, raw json.RawMessage) (color string, ok bool) {
	if json.Unmarshal(raw, &color) == nil {
		_, _, _, ok = rgb(color)
	}
	if !ok {
		r.say("%s is %s, not a color such as #1A2B3C", name, shown(raw))
	}
	return color, ok
}

// shade reads the colors for light and dark grounds. A single one is for the ground of
// the theme, or, when that is left to the terminal, for the kind on which it fits. why
// is what is wrong with one that does not.
func (r *themeReader) shade(name string, raw json.RawMessage, into *Shade, why string, fits func(color string, dark bool) bool) {
	if raw == nil {
		return
	}
	var pair map[string]json.RawMessage
	if json.Unmarshal(raw, &pair) != nil {
		color, ok := r.color(name, raw)
		if !ok {
			return
		}
		// The other kind of ground is never below a theme that has its own.
		light := fits(color, false) && (r.p.Ground == "" || !r.p.Dark())
		dark := fits(color, true) && (r.p.Ground == "" || r.p.Dark())
		if light {
			into.Light = color
		}
		if dark {
			into.Dark = color
		}
		if !light && !dark {
			r.say("%s %s %s", name, color, why)
		}
		return
	}
	for _, kind := range slices.Sorted(maps.Keys(pair)) {
		side := map[string]*string{"light": &into.Light, "dark": &into.Dark}[kind]
		if side == nil {
			r.say("%s has %q, and only light and dark are known", name, kind)
		} else if color, ok := r.color(name, pair[kind]); ok && fits(color, kind == "dark") {
			*side = color
		} else if ok {
			r.say("%s %s %s", name, color, why)
		}
	}
}

// word is one color that something is written in, by its name in the file.
type word struct {
	name  string
	shade *Shade
}

// words lists all of them but Text and Lines.
func (p *Palette) words() []word {
	return []word{{"dim", &p.Dim}, {"key", &p.Key}, {"gain", &p.Gain}, {"loss", &p.Loss}, {"warn", &p.Warn}}
}

// below is the ground of one kind: that of the theme, or a usual one.
func (p Palette) below(dark bool) string {
	if p.Ground != "" && p.Dark() == dark {
		return p.Ground
	}
	return Shade{Light: "#FFFFFF", Dark: "#1E1E1E"}.On(dark)
}

// reads reports whether something written in a color can be read wherever it can be.
func (p Palette) reads(color string, dark bool) bool {
	return min(contrast(color, p.below(dark)), contrast(color, p.Pick.On(dark)), contrast(color, p.Mark.On(dark))) >= readable
}

// hiddenOn reports whether something written in the colors of the theme cannot be read
// on a color.
func (p Palette) hiddenOn(color string, dark bool) bool {
	shades := p.Lines[:]
	for _, w := range p.words() {
		shades = append(shades, *w.shade)
	}
	return slices.ContainsFunc(shades, func(s Shade) bool { return contrast(s.On(dark), color) < readable })
}

// shown is a value of the file as a message can show it.
func shown(raw json.RawMessage) string {
	text := []rune(string(raw))
	if len(text) > 24 {
		return string(text[:24]) + "..."
	}
	return string(text)
}
