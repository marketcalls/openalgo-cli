package prefs

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// own reads one theme the way the terminal does, from a file with nothing else.
func own(t *testing.T, texts ...string) []Own {
	t.Helper()
	p, lost, err := decode([]byte(`{"version": 1, "themes": [` + strings.Join(texts, ",") + `]}`))
	if err != nil || len(lost) > 0 {
		t.Fatalf("%s: lost %q, %v", texts, lost, err)
	}
	return p.OwnThemes()
}

func TestOwnTheme(t *testing.T) {
	standard, _ := PaletteOf(ThemeStandard)
	paper, _ := PaletteOf(ThemePaper)
	for _, test := range []struct {
		name, text string
		change     func(p *Palette) // what is different from the base
		base       Palette
	}{
		{"only a name", `{"name":"x"}`, func(*Palette) {}, standard},
		{"a base", `{"name":"x","base":"paper"}`, func(*Palette) {}, paper},
		{"a color for a dark ground", `{"name":"x","gain":"#66DD88"}`, func(p *Palette) { p.Gain.Dark = "#66DD88" }, standard},
		{"a color for a light ground", `{"name":"x","gain":"#005522"}`, func(p *Palette) { p.Gain.Light = "#005522" }, standard},
		{"one for each", `{"name":"x","loss":{"light":"#880000","dark":"#FFAAAA"}}`, func(p *Palette) { p.Loss = Shade{"#880000", "#FFAAAA"} }, standard},
		{"small letters", `{"name":"x","key":{"dark":"#ffcc66"}}`, func(p *Palette) { p.Key.Dark = "#ffcc66" }, standard},
		{"lines, with one left out", `{"name":"x","lines":[null,"#FFCC66"]}`, func(p *Palette) { p.Lines[1].Dark = "#FFCC66" }, standard},
		{"rows", `{"name":"x","pick":"#223355","mark":"#222A38"}`, func(p *Palette) { p.Pick.Dark, p.Mark.Dark = "#223355", "#222A38" }, standard},
		{"a dark ground", `{"name":"x","ground":"#101418"}`, func(p *Palette) { p.Ground, p.Text = "#101418", textOnDark }, standard},
		{"a light ground", `{"name":"x","ground":"#F0F4F0"}`, func(p *Palette) { p.Ground, p.Text = "#F0F4F0", textOnLight }, standard},
		{"a ground like that of the base keeps its text", `{"name":"x","base":"paper","ground":"#F4F0E6"}`, func(p *Palette) { p.Ground = "#F4F0E6" }, paper},
		{"the other kind of ground does not", `{"name":"x","base":"paper","ground":"#101418"}`, func(p *Palette) { p.Ground, p.Text = "#101418", textOnDark }, paper},
		{"a ground with a text", `{"name":"x","ground":"#101418","text":"#FFE0B0"}`, func(p *Palette) { p.Ground, p.Text = "#101418", "#FFE0B0" }, standard},
		{"a color is for the ground of the theme", `{"name":"x","ground":"#101418","gain":"#5C9A3C"}`, func(p *Palette) { p.Ground, p.Text, p.Gain.Dark = "#101418", textOnDark, "#5C9A3C" }, standard},
	} {
		got := own(t, test.text)
		want := test.base
		test.change(&want)
		want.Name, want.About = "x", aboutOwn
		if len(got) != 1 || got[0].Wrong != "" || got[0].Palette != want {
			t.Errorf("%s:\n%+v\nwant\n%+v", test.name, got, want)
		}
	}
}

// Whatever is wrong costs only itself and is said in words.
func TestWrongOwnTheme(t *testing.T) {
	for _, test := range []struct {
		name, text string
		says       []string
		check      func(p, base Palette) bool
	}{
		{
			"no color", `{"name":"x","gain":"red","loss":"#FFAAAA"}`,
			[]string{`Your theme "x"`, `gain is "red", not a color such as #1A2B3C`},
			func(p, base Palette) bool { return p.Gain == base.Gain && p.Loss.Dark == "#FFAAAA" },
		},
		{"three digits", `{"name":"x","gain":"#abc"}`, []string{`gain is "#abc"`}, nil},
		{"six signs", `{"name":"x","gain":"#+12345"}`, []string{`gain is "#+12345"`}, nil},
		{"a number", `{"name":"x","warn":7}`, []string{"warn is 7, not a color"}, nil},
		{
			"half of a pair", `{"name":"x","key":{"light":"blue","dark":"#99CCFF"}}`,
			[]string{`key is "blue"`},
			func(p, base Palette) bool { return p.Key == Shade{base.Key.Light, "#99CCFF"} },
		},
		{"a third kind of ground", `{"name":"x","key":{"dim":"#99CCFF"}}`, []string{`key has "dim"`, "light and dark"}, nil},
		{"a field nobody knows", `{"name":"x","profit":"#00AA00"}`, []string{`"profit" is nothing that a theme can change`}, nil},
		{
			"a base nobody knows", `{"name":"x","base":"oceen","dim":"#AAAAAA"}`,
			[]string{`"oceen"`, "begins with standard"},
			func(p, _ Palette) bool { return p.Dim.Dark == "#AAAAAA" },
		},
		{"plain has no colors", `{"name":"x","base":"plain"}`, []string{`"plain"`, "begins with standard"}, nil},
		{"lines", `{"name":"x","lines":"#FFCC66"}`, []string{"lines", "not a list"}, nil},
		{
			"many lines", `{"name":"x","lines":["#FFCC66",null,null,null,"#FFFFFF"]}`,
			[]string{"lines", "more than 4"},
			func(p, _ Palette) bool { return p.Lines[0].Dark == "#FFCC66" },
		},
		{"a text without a ground", `{"name":"x","text":"#FFFFFF"}`, []string{"text", "ground"}, func(p, _ Palette) bool { return p.Text == "" }},
		{
			"a text like the ground", `{"name":"x","ground":"#101418","text":"#202428"}`,
			[]string{"text #202428 cannot be read"},
			func(p, _ Palette) bool { return p.Text == textOnDark },
		},
		{
			"a loss like the ground", `{"name":"x","ground":"#101418","loss":"#201010"}`,
			[]string{"loss #201010 cannot be read"},
			func(p, base Palette) bool { return p.Loss == base.Loss },
		},
		{"a loss that is only for the other ground", `{"name":"x","loss":{"dark":"#660000"}}`, []string{"loss #660000 cannot be read"}, nil},
		{
			"a row that hides what is on it", `{"name":"x","pick":{"dark":"#E0E0E0"}}`,
			[]string{"pick #E0E0E0", "hides"},
			func(p, base Palette) bool { return p.Pick == base.Pick },
		},
		{"a ground that hides the SANDBOX block", `{"name":"x","ground":"#1A44C0"}`, []string{"ground #1A44C0 is too close to the color of the SANDBOX block"}, func(p, _ Palette) bool { return p.Ground == "" && p.Text == "" }},
		{"a ground that hides the LIVE block", `{"name":"x","base":"contrast","ground":"#F5A524"}`, []string{"ground #F5A524 is too close to the color of the LIVE block"}, func(p, _ Palette) bool { return p.Ground == "" }},
		{
			"a ground in the middle", `{"name":"x","ground":"#808080"}`,
			[]string{"ground #808080", "neither dark nor light enough"},
			func(p, _ Palette) bool { return p.Ground == "" && p.Text == "" },
		},
		{
			"gain and loss alike", `{"name":"x","gain":"#66DD88","loss":"#66DD90"}`,
			[]string{"gain and loss look the same"},
			func(p, base Palette) bool { return p.Gain == base.Gain && p.Loss == base.Loss },
		},
		{
			"a ground like the selected row of the base", `{"name":"x","ground":"#2E3C55"}`,
			[]string{"a selected row looks like the ground", "#2E3C55"},
			func(p, _ Palette) bool { return p.Ground == "#2E3C55" },
		},
		{"a selected row like the ground", `{"name":"x","ground":"#FFFFFF","pick":"#FDFDFD"}`, []string{"a selected row looks like the ground"}, nil},
		{"a base further down", `{"name":"x","base":"y"}`, []string{`base "y" is no theme with colors, or not further up`}, nil},
		{"loss like the gain of the base", `{"name":"x","loss":"#67CD87"}`, []string{"gain and loss look the same"}, nil},
	} {
		got := own(t, test.text)
		base, _ := PaletteOf(ThemeStandard)
		if len(got) != 1 || got[0].Name != "x" {
			t.Errorf("%s: %+v", test.name, got)
			continue
		}
		for _, text := range test.says {
			if !strings.Contains(got[0].Wrong, text) {
				t.Errorf("%s: says %q, not %q", test.name, got[0].Wrong, text)
			}
		}
		if test.check != nil && !test.check(got[0].Palette, base) {
			t.Errorf("%s: %+v", test.name, got[0].Palette)
		}
	}
}

func TestNamesOfOwnThemes(t *testing.T) {
	got := own(t, `{"name":" My desk "}`, `{"name":"my DESK"}`, `{"name":"Ocean"}`, `{"name":""}`, `{"base":"ocean"}`, `{"name":7}`,
		`{"name":"a name of far too many letters"}`, `{"name":"bell\u0007"}`, `"midnight"`, `null`, `{"name":"second","base":"My desk"}`)
	says := []string{"", "twice", "belongs to", "1 to 20", "1 to 20", "1 to 20", "1 to 20", "1 to 20", "not a theme", "not a theme", ""}
	if len(got) != len(says) {
		t.Fatalf("%d themes, want %d", len(got), len(says))
	}
	for i, want := range says {
		if usable := got[i].Name != ""; usable != (want == "") || !strings.Contains(got[i].Wrong, want) || (got[i].Wrong == "") != (want == "") {
			t.Errorf("number %d: %q, says %q", i+1, got[i].Name, got[i].Wrong)
		}
	}
	p, _, _ := decode([]byte(`{"themes": [{"name":" My desk "},{"name":""}]}`))
	if names := p.ThemeNames(); !slices.Equal(names, append(Themes(), "My desk")) {
		t.Errorf("the names are %q", names)
	}
}

// The user writes these by hand, so the program keeps every letter, also of what it
// cannot use, and makes no second file for it.
func TestTheTextOfOwnThemesStays(t *testing.T) {
	for name, themes := range map[string]string{
		"good and wrong": `[{"name":"a & b","gain":"red","live":"#000000","note":"<try>"},{"gain":"#00AA00"},17,null]`,
		"one without []": `{"name":"mine","gain":"#66DD88"}`,
		"by name":        `{"mine":{"gain":"#66DD88"}}`,
		"a text":         `"midnight"`,
	} {
		path := filepath.Join(t.TempDir(), "prefs.json")
		if err := os.WriteFile(path, []byte(`{"version":1,"theme":"dusk","themes":`+themes+`}`), 0o600); err != nil {
			t.Fatal(err)
		}
		s := openAt(t, path)
		if s.Problem() != "" || s.Get().Theme != ThemeDusk {
			t.Errorf("%s: %q, %q", name, s.Problem(), s.Get().Theme)
		}
		update(t, s, func(p *Prefs) { p.Quiet = true })
		closeStore(t, s)
		var kept strings.Builder
		for line := range strings.Lines(read(t, path)) {
			kept.WriteString(strings.TrimSpace(line))
		}
		if got := strings.ReplaceAll(kept.String(), `": `, `":`); !strings.Contains(got, strings.Trim(themes, "[]")) {
			t.Errorf("%s: the file has %s", name, got)
		}
		if again := openAt(t, path).Get(); !slices.Equal(again.Themes, s.Get().Themes) || !again.Quiet {
			t.Errorf("%s: the next start has %q", name, again.Themes)
		}
	}
}

// Somebody writes a theme into the file and chooses it there while a window is open.
func TestAThemeWrittenWhileAWindowIsOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prefs.json")
	s := openAt(t, path)
	update(t, s, func(p *Prefs) { p.Quiet = true })
	s.save()
	edited := strings.Replace(read(t, path), `"themes": null`, `"themes": [{"name": "mine", "base": "ember"}]`, 1)
	edited = strings.Replace(edited, `"theme": "standard"`, `"theme": "mine"`, 1)
	if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	update(t, s, func(p *Prefs) { p.Mouse = false })
	closeStore(t, s)
	next := openAt(t, path)
	if p, ok := next.Get().Palette(); !ok || p.Name != "mine" || next.Get().Mouse || next.Problem() != "" {
		t.Errorf("the next start has %q, %t, %q", p.Name, ok, next.Problem())
	}
}

// Whatever is in the file, what is said about it can be read, and saving works.
func TestStrangeOwnThemes(t *testing.T) {
	var many strings.Builder
	for i := range 5000 {
		fmt.Fprintf(&many, `,"field %d":%d`, i, i)
	}
	got := own(t, `{"name":"huge"`+many.String()+`}`)[0]
	if got.Name != "huge" || len(got.Wrong) > 1000 || !strings.Contains(got.Wrong, "and 4995 more") {
		t.Errorf("%q says %d letters: %.300s", got.Name, len(got.Wrong), got.Wrong)
	}
	// As deep as the reader goes, so that nothing fits around it any more.
	path := filepath.Join(t.TempDir(), "prefs.json")
	text := `{"version":1,"themes":{"name":` + strings.Repeat("[", 9998) + strings.Repeat("]", 9998) + `}}`
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	s := openAt(t, path)
	update(t, s, func(p *Prefs) { p.Quiet = true })
	closeStore(t, s)
	kept, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "*.damaged-*"))
	if len(kept) != 1 || read(t, kept[0]) != text || !strings.Contains(s.Problem(), "themes") {
		t.Errorf("%d files were kept, and it says %q", len(kept), s.Problem())
	}
}

func TestPalette(t *testing.T) {
	p := Default()
	p.Themes = []OwnTheme{`{"name":"mine","base":"ember"}`}
	for theme, want := range map[string]string{ThemeMidnight: ThemeMidnight, "mine": "mine", "removed": ThemeStandard, ThemePlain: ThemePlain} {
		p.Theme = theme
		if got, ok := p.Palette(); got.Name != want || ok != (theme == want && want != ThemePlain) {
			t.Errorf("%s gives %q, %t", theme, got.Name, ok)
		}
	}
}

// The reference names every theme and every color, and its example works.
func TestThemesInTheReference(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "openalgo-cli.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, text, _ := strings.Cut(strings.ReplaceAll(string(data), "\r\n", "\n"), "### Color Themes\n")
	text, _, _ = strings.Cut(text, "\n## ")
	names := append(Themes(), "name", "base", "ground", "text", "border", "pick", "mark", "lines")
	for _, w := range new(Palette).words() {
		names = append(names, w.name)
	}
	for _, name := range names {
		if !strings.Contains(text, "`"+name+"`") {
			t.Errorf("%s is not named", name)
		}
	}
	_, example, _ := strings.Cut(text, "```json\n")
	example, _, _ = strings.Cut(example, "```")
	p, lost, err := decode([]byte(example))
	own := p.OwnThemes()
	if err != nil || len(lost) > 0 || len(own) != 2 {
		t.Fatalf("the example gives %d themes, lost %q: %v", len(own), lost, err)
	}
	for _, theme := range own {
		if theme.Name == "" || theme.Wrong != "" {
			t.Errorf("wrong in the example: %q", theme.Wrong)
		}
	}
}
