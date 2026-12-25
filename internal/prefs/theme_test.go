package prefs

import (
	"fmt"
	"math"
	"slices"
	"testing"
)

// The usual backgrounds of terminals. The user's own is not known.
var grounds = map[bool][]string{
	false: {"#FFFFFF", "#FAF4E8"},
	true:  {"#000000", "#1E1E1E", "#282C34"},
}

func TestContrast(t *testing.T) {
	for _, known := range []struct {
		a, b string
		want float64
	}{{"#000000", "#FFFFFF", 21}, {"#ffffff", "#767676", 4.54}, {"#0000FF", "#FFFFFF", 8.59}, {"#123456", "#123456", 1}} {
		if got := contrast(known.a, known.b); math.Abs(got-known.want) > 0.005 {
			t.Fatalf("%s on %s has %f", known.a, known.b, got)
		}
	}
	for _, p := range palettes {
		text, border := 4.5, 2.0
		if p.Name == ThemeContrast {
			text, border = 7, 3
		}
		for dark, usual := range grounds {
			if p.Ground != "" && p.Dark() == dark {
				usual = append(slices.Clone(usual), p.Ground)
			}
			for name, shade := range map[string]Shade{
				"dim": p.Dim, "key": p.Key, "gain": p.Gain, "loss": p.Loss, "warn": p.Warn,
				"line 1": p.Lines[0], "line 2": p.Lines[1], "line 3": p.Lines[2], "line 4": p.Lines[3],
			} {
				for _, ground := range usual {
					if got := contrast(shade.On(dark), ground); got < text {
						t.Errorf("%s: %s %s on %s has a contrast of %.2f, want %.1f", p.Name, name, shade.On(dark), ground, got, text)
					}
				}
				for _, row := range []Shade{p.Pick, p.Mark} {
					if got := contrast(shade.On(dark), row.On(dark)); got < 4.5 {
						t.Errorf("%s: %s on a row %s has a contrast of %.2f", p.Name, name, row.On(dark), got)
					}
				}
			}
			for _, ground := range usual {
				if got := contrast(p.Border.On(dark), ground); got < border {
					t.Errorf("%s: the border on %s has a contrast of %.2f", p.Name, ground, got)
				}
				if pick, mark := contrast(p.Pick.On(dark), ground), contrast(p.Mark.On(dark), ground); pick < 1.15 || mark < 1.05 || pick <= mark {
					t.Errorf("%s: on %s the selected row has %.2f and the marked one %.2f", p.Name, ground, pick, mark)
				}
			}
		}
		for i, line := range p.Lines {
			for _, other := range p.Lines[:i] {
				if got := min(apart(line.Light, other.Light), apart(line.Dark, other.Dark)); got < 0.05 {
					t.Errorf("%s: the lines %v and %v are only %.3f apart", p.Name, line, other, got)
				}
			}
		}
	}
}

// A theme with a ground of its own also decides about the ordinary text, and the blocks
// of the program must stand out from that ground.
func TestGrounds(t *testing.T) {
	light, dark := 0, 0
	for i, p := range palettes {
		if (p.Ground == "") != (p.Text == "") {
			t.Errorf("%s has the ground %q and the text %q", p.Name, p.Ground, p.Text)
		}
		if p.Ground == "" {
			continue
		}
		if p.Dark() {
			dark++
		} else {
			light++
		}
		if got := contrast(p.Text, p.Ground); got < 10 {
			t.Errorf("%s: the text on its ground has a contrast of %.2f", p.Name, got)
		}
		for name, row := range map[string]Shade{"selected": p.Pick, "marked": p.Mark} {
			if got := contrast(p.Text, row.On(p.Dark())); got < 7 {
				t.Errorf("%s: the text on the %s row has a contrast of %.2f", p.Name, name, got)
			}
		}
		for name, block := range map[string]string{"LIVE": LiveGround, "SANDBOX": SandboxGround, "alarm": AlarmGround} {
			if got := contrast(block, p.Ground); got < 1.5 {
				t.Errorf("%s: the %s block on its ground has a contrast of %.2f", p.Name, name, got)
			}
		}
		for _, other := range palettes[:i] {
			if other.Ground != "" && other.Dark() == p.Dark() && apart(p.Ground, other.Ground) < 0.03 {
				t.Errorf("%s and %s have nearly the same ground: %s, %s", p.Name, other.Name, p.Ground, other.Ground)
			}
		}
	}
	if light < 2 || dark < 5 {
		t.Errorf("%d light and %d dark themes have a ground", light, dark)
	}
}

// Gain and loss differ by more than their brightness.
func TestGainAndLossDiffer(t *testing.T) {
	for _, p := range palettes {
		for _, dark := range []bool{false, true} {
			if got := apart(p.Gain.On(dark), p.Loss.On(dark)); got < 0.15 {
				t.Errorf("%s, dark %t: gain %s and loss %s are only %.2f apart", p.Name, dark, p.Gain.On(dark), p.Loss.On(dark), got)
			}
		}
	}
}

// Many terminals know only 256 colors. What must be told apart still is.
func TestThemesIn256Colors(t *testing.T) {
	for n, want := range map[int]string{16: "#000000", 21: "#0000FF", 196: "#FF0000", 226: "#FFFF00", 231: "#FFFFFF", 232: "#080808", 255: "#EEEEEE"} {
		if color256(n) != want || Of256(want) != n {
			t.Errorf("number %d is %s, and %s is number %d", n, color256(n), want, Of256(want))
		}
	}
	few := func(color string) string { return color256(Of256(color)) }
	for _, p := range palettes {
		for _, dark := range []bool{false, true} {
			if p.Ground != "" && p.Dark() != dark {
				continue
			}
			gain, loss, pick, mark := few(p.Gain.On(dark)), few(p.Loss.On(dark)), few(p.Pick.On(dark)), few(p.Mark.On(dark))
			if got := apart(gain, loss); got < 0.12 {
				t.Errorf("%s, dark %t: gain %s and loss %s are only %.2f apart", p.Name, dark, gain, loss, got)
			}
			taken := map[string]string{}
			if p.Ground != "" {
				taken[gain], taken[loss] = "gain", "loss"
			}
			for i, line := range p.Lines {
				color := few(line.On(dark))
				if taken[color] != "" {
					t.Errorf("%s, dark %t: line %d looks like %s, %s", p.Name, dark, i+1, taken[color], color)
				}
				taken[color] = fmt.Sprint("line ", i+1)
			}
			for _, w := range p.words() {
				color := few(w.shade.On(dark))
				if got := min(contrast(color, p.below(dark)), contrast(color, pick), contrast(color, mark)); got < 3.5 {
					t.Errorf("%s, dark %t: %s %s has a contrast of %.2f", p.Name, dark, w.name, color, got)
				}
			}
			if got := contrast(pick, p.below(dark)); got < 1.15 {
				t.Errorf("%s, dark %t: the selected row has a contrast of %.2f", p.Name, dark, got)
			}
		}
	}
}

func TestThemes(t *testing.T) {
	names := Themes()
	for _, old := range []string{"standard", "contrast", "blue-orange", "ocean", "forest", "dusk", "ember", "slate", "plain"} {
		if !slices.Contains(names, old) {
			t.Errorf("the theme %s is gone", old)
		}
	}
	if len(names) != 19 || names[0] != Default().Theme || names[len(names)-1] != ThemePlain {
		t.Errorf("Themes = %q", names)
	}
	seen := map[string]bool{}
	for _, name := range names {
		if p, ok := PaletteOf(name); seen[name] || ok != (name != ThemePlain) || ok && p.Name != name {
			t.Errorf("%s: %q, %t", name, p.Name, ok)
		}
		seen[name] = true
	}
	for _, p := range palettes {
		if n := len(p.About); n == 0 || n > 24 {
			t.Errorf("%s is described with %q", p.Name, p.About)
		}
	}
	if p, ok := PaletteOf("from another version"); ok || p.Name != ThemeStandard {
		t.Errorf("a name that is not known gives %q, %t", p.Name, ok)
	}
}
