package prefs

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// The scalper starts with whatever there is, and looking changes nothing on the disk.
func TestReadChangesNothing(t *testing.T) {
	newer := strings.Replace(string(encode(full())), `"version": 1`, `"version": 99`, 1)
	for name, test := range map[string]struct {
		content string // "" for no file
		theme   string
		problem string
	}{
		"no file":               {"", ThemeStandard, ""},
		"a file":                {string(encode(full())), ThemeDusk, ""},
		"a newer file":          {newer, ThemeDusk, ""},
		"half a file":           {string(encode(full()))[:200], ThemeStandard, "prefs.json could not be read"},
		"nothing in it":         {" ", ThemeStandard, "prefs.json could not be read"},
		"another list":          {`[1, 2]`, ThemeStandard, "prefs.json could not be read"},
		"a theme that is gone":  {`{"theme": "my desk"}`, ThemeStandard, "does not exist"},
		"a theme of no name":    {`{"theme": 7}`, ThemeStandard, "does not exist"},
		"another field damaged": {`{"theme": "ocean", "workspace": "x"}`, ThemeOcean, ""},
		"one of the user's own": {`{"theme": "my desk", "themes": [{"name": "my desk"}]}`, "my desk", ""},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "terminal", "prefs.json")
			if test.content != "" {
				if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(test.content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			p, problem := Read(path)
			if p.Theme != test.theme || !strings.Contains(problem, test.problem) || test.problem == "" && problem != "" {
				t.Errorf("the theme is %q, %q", p.Theme, problem)
			}
			if test.content == "" {
				if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
					t.Errorf("a folder was made: %v", err)
				}
				return
			}
			files, err := os.ReadDir(filepath.Dir(path))
			if err != nil || len(files) != 1 || read(t, path) != test.content {
				t.Errorf("the folder has %v, %v", files, err)
			}
		})
	}
}

func TestReadWithoutPermission(t *testing.T) {
	if p, problem := Read(t.TempDir()); p.Theme != ThemeStandard || !strings.Contains(problem, "could not be read") {
		t.Errorf("a folder in place of the file gives %q, %q", p.Theme, problem)
	}
}

func TestSaveTheme(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cfg", "terminal", "prefs.json")
	if err := SaveTheme(path, ThemeOcean); err != nil {
		t.Fatal(err)
	}
	want := Default()
	want.Theme = ThemeOcean
	if p, problem := Read(path); !reflect.DeepEqual(p, want) || problem != "" {
		t.Errorf("a new file has %+v, %q", p, problem)
	}

	want = full()
	if err := os.WriteFile(path, encode(want), 0o600); err != nil {
		t.Fatal(err)
	}
	want.Theme = "desk & lamp"
	if err := SaveTheme(path, want.Theme); err != nil {
		t.Fatal(err)
	}
	if p, _ := Read(path); !reflect.DeepEqual(p, want) {
		t.Errorf("something else has changed:\n%+v\nwant\n%+v", p, want)
	}
}

// Only the name of the theme changes in the file. The user edits it by hand, and what this
// program does not know, or leaves out when it reads the file, may be of use to another.
func TestSaveThemeChangesNothingElse(t *testing.T) {
	for content, want := range map[string]string{
		`{"theme": "dusk"}`: `{"theme": "ocean"}`,
		"{\r\n\t\"note\": \"a \\u0026 b\",\r\n\t\"theme\":\"dusk\"  ,\r\n\t\"private\":true}":      "{\r\n\t\"note\": \"a \\u0026 b\",\r\n\t\"theme\":\"ocean\"  ,\r\n\t\"private\":true}",
		`{"chart": {"theme": "dusk", "note": [1, {"theme": 2}]}, "theme": {"a": [1, 2]} , "x": 1}`: `{"chart": {"theme": "dusk", "note": [1, {"theme": 2}]}, "theme": "ocean" , "x": 1}`,
		`{"theme": null, "watchlists": [{"name": "Mine", "symbols": [], "color": "red"}]}`:         `{"theme": "ocean", "watchlists": [{"name": "Mine", "symbols": [], "color": "red"}]}`,
		`{"theme": 7}`: `{"theme": "ocean"}`,
		`{"theme": "dusk", "quiet": true, "theme": "ember"}`: `{"theme": "dusk", "quiet": true, "theme": "ocean"}`,
		`{"Theme": "dusk", "quiet": true}`:                   "{\n  \"theme\": \"ocean\",\"Theme\": \"dusk\", \"quiet\": true}",
		"{\n  \"quiet\": true\n}\n":                          "{\n  \"theme\": \"ocean\",\n  \"quiet\": true\n}\n",
		`{}`:                                                 "{\n  \"theme\": \"ocean\"\n}",
		`null`:                                               "{\"theme\": \"ocean\"}\n",
		`{"future": {"deep": [{"er": 1.50}]}, "theme": "x"}  `: `{"future": {"deep": [{"er": 1.50}]}, "theme": "ocean"}  `,
	} {
		path := filepath.Join(t.TempDir(), "prefs.json")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := SaveTheme(path, ThemeOcean); err != nil {
			t.Errorf("%s: %v", content, err)
		}
		if got := read(t, path); got != want {
			t.Errorf("%s has become\n%s, want\n%s", content, got, want)
		}
		if p, problem := Read(path); p.Theme != ThemeOcean || problem != "" {
			t.Errorf("%s: the theme is %q, %q", content, p.Theme, problem)
		}
	}
}

// A file that cannot be read whole has more in it than a color, so it stays as it is.
func TestSaveThemeLeavesADamagedFile(t *testing.T) {
	for content, why := range map[string]string{
		`{"theme": "dusk", "watchlists"`:                 "unexpected end",
		`{"theme": "dusk", "workspace": "x"}`:            "something in it cannot be read: workspace",
		`{"version": 99, "theme": "dusk"}`:               "newer version",
		`{"theme": "dusk", "themes": [{"name": "old"}]}`: `no theme "ocean lamp"`,
	} {
		path := filepath.Join(t.TempDir(), "prefs.json")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		name := ThemeOcean
		if strings.Contains(why, "ocean lamp") {
			name = "ocean lamp"
		}
		if err := SaveTheme(path, name); err == nil || !strings.Contains(err.Error(), why) || strings.Contains(err.Error(), filepath.Dir(path)) {
			t.Errorf("%s: %v, want %q", content, err, why)
		}
		if read(t, path) != content || len(kept(t, path)) != 0 {
			t.Errorf("%s has become %s", content, read(t, path))
		}
	}
	path := filepath.Join(t.TempDir(), "prefs.json")
	if err := os.WriteFile(path, []byte(`{"theme": "gone"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SaveTheme(path, ThemeOcean); err != nil {
		t.Errorf("a theme that is gone cannot be replaced: %v", err)
	}
}

// An open terminal and the scalper write the same file. Neither loses what the other did.
func TestSaveThemeBesideAnOpenTerminal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prefs.json")
	s := openAt(t, path)
	update(t, s, func(p *Prefs) { p.Theme = ThemeDusk; _ = p.List().Add(ref("A")) })
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	update(t, s, func(p *Prefs) { _ = p.List().Add(ref("B")) }) // not saved yet
	if err := SaveTheme(path, ThemeOcean); err != nil {
		t.Fatal(err)
	}
	if got := s.Get(); got.Theme != ThemeDusk || len(got.List().Symbols) != 2 {
		t.Errorf("the open terminal has %+v", got)
	}
	closeStore(t, s)
	if s.Get().Theme != ThemeDusk {
		t.Error("the open terminal has changed its theme")
	}
	if p, _ := Read(path); p.Theme != ThemeOcean || len(p.List().Symbols) != 2 {
		t.Errorf("the file has %+v", p)
	}

	var all sync.WaitGroup
	for range 10 {
		all.Go(func() {
			if err := SaveTheme(path, ThemeEmber); err != nil {
				t.Error(err)
			}
		})
	}
	next := openAt(t, path)
	for _, symbol := range []string{"C", "D", "E", "F"} {
		update(t, next, func(p *Prefs) { _ = p.List().Add(ref(symbol)) })
		if err := next.save(); err != nil {
			t.Error(err)
		}
	}
	all.Wait()
	if p, _ := Read(path); p.Theme != ThemeEmber || len(p.List().Symbols) != 6 {
		t.Errorf("after many at once the file has %+v", p)
	}
}
