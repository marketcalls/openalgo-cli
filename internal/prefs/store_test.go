package prefs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/indicator"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

func openAt(t *testing.T, path string) *fileStore {
	t.Helper()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s.(*fileStore)
}

func update(t *testing.T, s Store, change func(*Prefs)) {
	t.Helper()
	if err := s.Update(func(p *Prefs) error { change(p); return nil }); err != nil {
		t.Fatal(err)
	}
}

func closeStore(t *testing.T, s Store) {
	t.Helper()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func kept(t *testing.T, path string) []string {
	t.Helper()
	names, err := filepath.Glob(filepath.Join(filepath.Dir(path), "*.damaged-*"))
	if err != nil {
		t.Fatal(err)
	}
	return names
}

// full has another value than Default in every field.
func full() Prefs {
	return Prefs{
		Version: Version,
		Watchlists: []Watchlist{
			{Name: "Stocks", Symbols: []market.Ref{ref("B"), ref("A")}, Sort: SortChange},
			{Name: "Coins", Symbols: []market.Ref{{Exchange: "CRYPTO", Symbol: "BTCUSDFUT"}}, Sort: SortVolume},
		},
		Watchlist: 1, Symbol: ref("A"), Workspace: 3, Layouts: map[int]Layout{3: {Focus: "funds", Zoomed: true}}, Theme: ThemeDusk,
		Private: true, Quiet: true, Mouse: false,
		Chart:    Chart{Interval: "D", Volume: false, Indicators: []indicator.Spec{indicator.Default(indicator.Bollinger), indicator.Default(indicator.MACD)}},
		Chain:    Chain{Underlying: market.Ref{Exchange: "NFO", Symbol: "NIFTY"}, Expiry: market.Date{Year: 2027, Month: time.January, Day: 5}, Strikes: 25, All: true, Greeks: true},
		Channels: []trade.Channel{trade.Discord, trade.Telegram}, TelegramUser: "trader",
		Themes: []OwnTheme{`{"name":"desk & lamp","base":"dusk","gain":"#33CC77"}`, `{"name":"","note":"not ready"}`},
	}
}

func TestEverythingSurvivesARestart(t *testing.T) {
	want, plain := full(), Default()
	for i, value := range reflect.ValueOf(want).Fields() {
		if i.Name != "Version" && reflect.DeepEqual(value.Interface(), reflect.ValueOf(plain).FieldByIndex(i.Index).Interface()) {
			t.Errorf("full has the default %s, so this test does not cover it", i.Name)
		}
	}
	path := filepath.Join(t.TempDir(), "cfg", "terminal", "prefs.json")
	s := openAt(t, path)
	if got := s.Get(); !reflect.DeepEqual(got, plain) || s.Problem() != "" {
		t.Errorf("the first start has %+v, %q", got, s.Problem())
	}
	update(t, s, func(p *Prefs) { *p = want })
	if !reflect.DeepEqual(s.Get(), want) {
		t.Error("a change is not there at once")
	}
	closeStore(t, s)
	again := openAt(t, path)
	if got := again.Get(); !reflect.DeepEqual(got, want) || again.Problem() != "" {
		t.Errorf("after a restart:\n%+v\nwant\n%+v\n%s", got, want, again.Problem())
	}
	if runtime.GOOS != "windows" {
		for name, want := range map[string]os.FileMode{path: 0o600, filepath.Dir(path): 0o700} {
			if info, err := os.Stat(name); err != nil || info.Mode().Perm() != want {
				t.Errorf("%s has the permissions %v, %v", name, info.Mode().Perm(), err)
			}
		}
	}
}

func TestNothingIsWrittenWithoutAChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prefs.json")
	s := openAt(t, path)
	update(t, s, func(p *Prefs) { p.Theme = ThemeOcean })
	update(t, s, func(p *Prefs) { p.Theme = ThemeStandard })
	refused := errors.New("no")
	if err := s.Update(func(p *Prefs) error { p.Theme = ThemeOcean; return refused }); !errors.Is(err, refused) {
		t.Errorf("Update = %v", err)
	}
	if got := s.Get().Theme; got != ThemeStandard {
		t.Errorf("a change that failed left the theme %q", got)
	}
	closeStore(t, s)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a file was written: %v", err)
	}
}

func TestSavedWithinHalfASecond(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "prefs.json")
		s := openAt(t, path)
		started := time.Now()
		for _, theme := range []string{ThemeOcean, ThemeDusk, ThemeEmber} {
			update(t, s, func(p *Prefs) { p.Theme = theme })
			time.Sleep(100 * time.Millisecond)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Error("every change is written by itself")
		}
		time.Sleep(time.Until(started.Add(500*time.Millisecond)) + time.Nanosecond)
		synctest.Wait()
		if got := read(t, path); !strings.Contains(got, `"theme": "ember"`) {
			t.Errorf("the file has %s", got)
		}
		closeStore(t, s)
	})
}

func TestADamagedFileIsKept(t *testing.T) {
	for name, damaged := range map[string]string{
		"cut": `{"version":1,"watchlists":[{"na`, "empty": "", "not an object": `[1,2]`, "zeros": "\x00\x00\x00",
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "secret-name")
			path := filepath.Join(dir, "prefs.json")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(damaged), 0o600); err != nil {
				t.Fatal(err)
			}
			s := openAt(t, path)
			files := kept(t, path)
			if len(files) != 1 || read(t, files[0]) != damaged {
				t.Fatalf("kept %q", files)
			}
			if got := s.Problem(); !strings.Contains(got, filepath.Base(files[0])) || strings.Contains(got, "secret") {
				t.Errorf("Problem = %q", got)
			}
			want := Default()
			want.Private = true // the file may have said so
			if !reflect.DeepEqual(s.Get(), want) {
				t.Errorf("started with %+v", s.Get())
			}
			update(t, s, func(p *Prefs) { p.Theme = ThemeSlate })
			closeStore(t, s)
			if again := openAt(t, path); again.Problem() != "" || again.Get().Theme != ThemeSlate {
				t.Errorf("the next start has %q, %q", again.Get().Theme, again.Problem())
			}
			if len(kept(t, path)) != 1 || read(t, files[0]) != damaged {
				t.Error("the copy did not stay")
			}
		})
	}
}

// One bad value gets its default and never costs the others. The file is kept,
// since the next save writes over the bad value.
func TestOneBadValueCostsOnlyItself(t *testing.T) {
	good := encode(full())
	for _, test := range []struct {
		old, bad string
		problem  string // what Problem names, or "" when nothing is lost
		change   func(*Prefs)
	}{
		{`"theme": "dusk"`, `"theme": "removed"`, "theme", func(p *Prefs) { p.Theme = ThemeStandard }},
		{`"theme": "dusk"`, `"theme": 7`, "theme", func(p *Prefs) { p.Theme = ThemeStandard }},
		{`"theme": "dusk",`, ``, "", func(p *Prefs) { p.Theme = ThemeStandard }},
		{`"private": true`, `"private": null`, "", func(p *Prefs) { p.Private = false }},
		{`"private": true`, `"private": "yes"`, "private", func(p *Prefs) { p.Private = true }},
		{`"workspace": 3`, `"workspace": 0`, "workspace", func(p *Prefs) { p.Workspace = 1 }},
		{`"workspace": 3`, `"workspace": 12`, "workspace", func(p *Prefs) { p.Workspace = 1 }},
		{`"watchlist": 1`, `"watchlist": 9`, "", func(p *Prefs) { p.Watchlist = 1 }},
		{`"interval": "D"`, `"interval": "soon"`, "chart.interval", func(p *Prefs) { p.Chart.Interval = "5m" }},
		{`"interval": "D"`, `"interval": "65535h"`, "chart.interval", func(p *Prefs) { p.Chart.Interval = "5m" }},
		{`"width": 2`, `"width": -2`, "chart.indicators", func(p *Prefs) { p.Chart.Indicators = p.Chart.Indicators[1:] }},
		{`"strikes": 25`, `"strikes": 500`, "chain.strikes", func(p *Prefs) { p.Chain.Strikes = 10 }},
		{`"strikes": 25`, `"strikes": 0`, "chain.strikes", func(p *Prefs) { p.Chain.Strikes = 10 }},
		{`"all": true`, `"all": 1`, "chain.all", func(p *Prefs) { p.Chain.All = false }},
		{`"all": true`, `"all": null`, "", func(p *Prefs) { p.Chain.All = false }},
		{`"all": true,`, ``, "", func(p *Prefs) { p.Chain.All = false }},
		{`"expiry": "2027-01-05"`, `"expiry": "05JAN27"`, "chain.expiry", func(p *Prefs) { p.Chain.Expiry = market.Date{} }},
		{`"discord"`, `"pigeon"`, "channels", func(p *Prefs) { p.Channels = p.Channels[1:] }},
		{`"sort": "change"`, `"sort": "color"`, "watchlists.sort", func(p *Prefs) { p.Watchlists[0].Sort = SortOwn }},
		{`"symbol": "B"`, `"symbol": 5`, "watchlists.symbols", func(p *Prefs) { p.Watchlists[0].Symbols = p.Watchlists[0].Symbols[1:] }},
		{`"name": "Coins"`, `"name": ""`, "watchlists.name", func(p *Prefs) { p.Watchlists[1].Name = "List 2" }},
		{`"name": "Coins"`, `"name": "stocks"`, "watchlists.name", func(p *Prefs) { p.Watchlists[1].Name = "List 2" }},
		{`"layouts": {`, `"layouts": 4, "x": {`, "layouts", func(p *Prefs) { p.Layouts = map[int]Layout{} }},
	} {
		if !strings.Contains(string(good), test.old) {
			t.Fatalf("there is no %s in %s", test.old, good)
		}
		path := filepath.Join(t.TempDir(), "prefs.json")
		written := strings.Replace(string(good), test.old, test.bad, 1)
		if err := os.WriteFile(path, []byte(written), 0o600); err != nil {
			t.Fatal(err)
		}
		s, want := openAt(t, path), full()
		test.change(&want)
		if got := s.Get(); !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n%+v\nwant\n%+v", test.bad, got, want)
		}
		if test.problem == "" {
			if s.Problem() != "" || len(kept(t, path)) != 0 {
				t.Errorf("%s: %q, kept %q", test.bad, s.Problem(), kept(t, path))
			}
			continue
		}
		if !strings.Contains(s.Problem(), "("+test.problem+")") {
			t.Errorf("%s: Problem = %q", test.bad, s.Problem())
		}
		if files := kept(t, path); len(files) != 1 || read(t, files[0]) != written {
			t.Errorf("%s: kept %q", test.bad, files)
		}
	}
}

func TestANewerFileIsNotWritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prefs.json")
	newer := `{"version":2,"theme":"dusk","workspace":"left","hologram":true}`
	if err := os.WriteFile(path, []byte(newer), 0o600); err != nil {
		t.Fatal(err)
	}
	s := openAt(t, path)
	if s.Get().Theme != ThemeDusk || s.Get().Workspace != 1 || !strings.Contains(s.Problem(), "newer version") {
		t.Errorf("read %+v, %q", s.Get(), s.Problem())
	}
	closeStore(t, s) // there is nothing to save yet
	update(t, s, func(p *Prefs) { p.Theme = ThemeSlate })
	if err := s.Close(); err == nil {
		t.Error("a change that is not saved is no error")
	}
	if got := read(t, path); got != newer || len(kept(t, path)) != 0 {
		t.Errorf("the file has %s", got)
	}
	if s.Get().Theme != ThemeSlate {
		t.Error("the change does not even last until the end")
	}
}

// The other window may be newer than this one and start after it.
func TestTheFileBecomesNewerWhileOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prefs.json")
	s := openAt(t, path)
	newer := `{"version":2,"theme":"dusk"}`
	if err := os.WriteFile(path, []byte(newer), 0o600); err != nil {
		t.Fatal(err)
	}
	update(t, s, func(p *Prefs) { p.Quiet = true })
	if err := s.Close(); err == nil || !strings.Contains(s.Problem(), "newer version") {
		t.Errorf("Close = %v, Problem = %q", err, s.Problem())
	}
	if got := read(t, path); got != newer {
		t.Errorf("the file has %s", got)
	}
}

func TestTheFileIsDamagedWhileOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prefs.json")
	s := openAt(t, path)
	if err := os.WriteFile(path, []byte("{oops"), 0o600); err != nil {
		t.Fatal(err)
	}
	update(t, s, func(p *Prefs) { p.Theme = ThemeForest })
	closeStore(t, s)
	if files := kept(t, path); len(files) != 1 || read(t, files[0]) != "{oops" || !strings.Contains(s.Problem(), filepath.Base(files[0])) {
		t.Errorf("kept %q, Problem = %q", files, s.Problem())
	}
	if got := openAt(t, path).Get().Theme; got != ThemeForest {
		t.Errorf("the change is lost: %q", got)
	}
}

func TestAFolderThatCannotBeWritten(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs folders that cannot be written")
	}
	dir := filepath.Join(t.TempDir(), "secret-name")
	path := filepath.Join(dir, "prefs.json")
	s := openAt(t, path)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(dir, 0o700) }()
	update(t, s, func(p *Prefs) { p.Theme = ThemeForest })
	s.save()
	if got := s.Problem(); !strings.Contains(got, "permission denied") || strings.Contains(got, "secret") {
		t.Errorf("Problem = %q", got)
	}
	if s.Get().Theme != ThemeForest {
		t.Error("the terminal does not go on with what it has")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	closeStore(t, s)
	if s.Problem() != "" || openAt(t, path).Get().Theme != ThemeForest {
		t.Errorf("after the folder could be written: %q", s.Problem())
	}
	if err := os.WriteFile(filepath.Join(dir, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(filepath.Join(dir, "file", "prefs.json")); err == nil {
		t.Error("a folder that cannot be made is no error")
	}
}

// Two windows are open at once. Each one saves what it changed.
func TestTwoWindows(t *testing.T) {
	list := func(p *Prefs, name string) *Watchlist {
		for i := range p.Watchlists {
			if p.Watchlists[i].Name == name {
				p.Watchlist = i
				return &p.Watchlists[i]
			}
		}
		t.Fatalf("there is no list %q in %+v", name, p.Watchlists)
		return nil
	}
	lists := func(p Prefs) string {
		var out []string
		for _, w := range p.Watchlists {
			out = append(out, w.Name+":"+names(w))
		}
		return strings.Join(out, " ")
	}
	for _, test := range []struct {
		name          string
		first, second func(*Prefs)
		want          string
		check         func(Prefs) bool
	}{
		{
			"other settings",
			func(p *Prefs) { p.Theme = ThemeOcean }, func(p *Prefs) { p.Quiet = true }, "One:ABC Two:DE",
			func(p Prefs) bool { return p.Theme == ThemeOcean && p.Quiet },
		},
		{
			"the same setting: the later one counts",
			func(p *Prefs) { p.Theme = ThemeOcean }, func(p *Prefs) { p.Theme = ThemeEmber }, "One:ABC Two:DE",
			func(p Prefs) bool { return p.Theme == ThemeEmber },
		},
		{
			"themes added",
			func(p *Prefs) { p.Themes = append(p.Themes, `{"name":"first"}`) }, func(p *Prefs) { p.Themes = append(p.Themes, `{"name":"second"}`) }, "One:ABC Two:DE",
			func(p Prefs) bool {
				return len(p.Themes) == 2 && len(p.OwnThemes()) == 2 && p.OwnThemes()[1].Wrong == ""
			},
		},
		{
			"a theme of the other window stays when this one changes something else",
			func(p *Prefs) { p.Themes = append(p.Themes, `{"name":"first"}`) }, func(p *Prefs) { p.Quiet = true }, "One:ABC Two:DE",
			func(p Prefs) bool { return len(p.Themes) == 1 && p.Quiet },
		},
		{
			"parts of the chart settings",
			func(p *Prefs) { p.Chart.Interval = "1h" }, func(p *Prefs) { p.Chart.Volume = false }, "One:ABC Two:DE",
			func(p Prefs) bool { return p.Chart.Interval == "1h" && !p.Chart.Volume },
		},
		{
			"layouts of other workspaces",
			func(p *Prefs) { p.Layouts[1] = Layout{Zoomed: true} }, func(p *Prefs) { p.Layouts[2] = Layout{Focus: "chain"} }, "One:ABC Two:DE",
			func(p Prefs) bool { return p.Layouts[1].Zoomed && p.Layouts[2].Focus == "chain" },
		},
		{
			"symbols added to one list",
			func(p *Prefs) { _ = p.List().Add(ref("X")) }, func(p *Prefs) { _ = p.List().Add(ref("Y")) }, "One:ABCYX Two:DE", nil,
		},
		{
			"added and removed",
			func(p *Prefs) { p.List().Remove(ref("A")) }, func(p *Prefs) { _ = p.List().Add(ref("Y")) }, "One:BCY Two:DE", nil,
		},
		{
			"moved and added",
			func(p *Prefs) { _ = p.List().Add(ref("X")) }, func(p *Prefs) { p.List().Move(ref("C"), -2) }, "One:CABX Two:DE", nil,
		},
		{
			"lists added",
			func(p *Prefs) { _ = p.AddList("Three") }, func(p *Prefs) { _ = p.AddList("Four"); _ = p.List().Add(ref("Z")) }, "One:ABC Two:DE Three: Four:Z", nil,
		},
		{
			"a list removed that nobody touched",
			func(p *Prefs) { list(p, "Two"); _ = p.RemoveList() }, func(p *Prefs) { _ = p.List().Add(ref("Y")) }, "One:ABCY", nil,
		},
		{
			"a list removed that the other one changed",
			func(p *Prefs) { list(p, "Two"); _ = p.RemoveList() }, func(p *Prefs) { _ = list(p, "Two").Add(ref("Y")) }, "One:ABC Two:DEY", nil,
		},
		{
			"a list renamed that the other one changed",
			func(p *Prefs) { _ = p.Rename("New") }, func(p *Prefs) { _ = p.List().Add(ref("Y")) }, "New:ABC Two:DE One:ABCY", nil,
		},
		{
			"each removed the list that the other one kept",
			func(p *Prefs) { list(p, "Two"); _ = p.RemoveList() }, func(p *Prefs) { _ = p.RemoveList() }, "Two:DE", nil,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "prefs.json")
			start := openAt(t, path)
			update(t, start, func(p *Prefs) {
				p.Watchlists = []Watchlist{{Name: "One", Symbols: []market.Ref{ref("A"), ref("B"), ref("C")}}, {Name: "Two", Symbols: []market.Ref{ref("D"), ref("E")}}}
			})
			closeStore(t, start)

			first, second := openAt(t, path), openAt(t, path)
			update(t, first, test.first)
			update(t, second, test.second)
			closeStore(t, first)
			closeStore(t, second)
			got := openAt(t, path).Get()
			if lists(got) != test.want {
				t.Errorf("the lists are %q, want %q", lists(got), test.want)
			}
			if test.check != nil && !test.check(got) {
				t.Errorf("a change is lost: %+v", got)
			}
			if lists(second.Get()) != test.want {
				t.Errorf("the second window shows %q", lists(second.Get()))
			}
		})
	}
}

// What one window shows must not change because of the other: the trader could be
// about to buy the symbol on screen, or be recording it.
func TestTheOtherWindowDoesNotTouchThisScreen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prefs.json")
	first, second := openAt(t, path), openAt(t, path)
	update(t, first, func(p *Prefs) {
		p.Symbol, p.Private = ref("A"), true
		_ = p.AddList("Mine")
	})
	first.save()
	update(t, second, func(p *Prefs) {
		p.Symbol, p.Workspace, p.Theme = ref("B"), 4, ThemeEmber
		_ = p.AddList("Other")
		_ = p.List().Add(ref("O"))
	})
	second.save()
	update(t, first, func(p *Prefs) { _ = p.List().Add(ref("M")) })
	first.save()

	p := first.Get()
	if p.Symbol != ref("A") || !p.Private || p.Workspace != 1 || p.Theme != ThemeStandard {
		t.Errorf("the first window now shows %+v", p)
	}
	if list := p.List(); list.Name != "Mine" || names(*list) != "M" || len(p.Watchlists) != 3 {
		t.Errorf("the first window shows the list %+v of %+v", list, p.Watchlists)
	}
	if saved := openAt(t, path).Get(); saved.Symbol != ref("B") || saved.Workspace != 4 || saved.Theme != ThemeEmber || saved.List().Name != "Other" {
		t.Errorf("the next start has %+v", saved)
	}
}

// Two windows save again and again while both are used. Nothing may be lost, and
// the race detector watches.
func TestWindowsThatSaveAtTheSameTime(t *testing.T) {
	const each = 15
	path := filepath.Join(t.TempDir(), "prefs.json")
	stores := []*fileStore{openAt(t, path), openAt(t, path)}
	var all sync.WaitGroup
	for w, s := range stores {
		all.Go(func() {
			for i := range each {
				update(t, s, func(p *Prefs) { _ = p.List().Add(ref(fmt.Sprintf("%c%d", 'a'+w, i))) })
				if i%3 == 0 {
					s.save()
				}
			}
		})
		all.Go(func() {
			for range each * 10 {
				p := s.Get()
				_ = len(p.List().Symbols)
				_ = s.Problem()
			}
		})
	}
	all.Wait()
	for _, s := range stores {
		closeStore(t, s)
	}
	saved := openAt(t, path).Get()
	if n := len(saved.List().Symbols); n != 2*each || len(saved.Watchlists) != 1 {
		t.Errorf("%d symbols were added and %d are saved: %v", 2*each, n, saved.Watchlists)
	}
}

func TestRedacted(t *testing.T) {
	p := full()
	if got := p.Redacted().TelegramUser; got != "hidden" || p.TelegramUser != "trader" {
		t.Errorf("Redacted has the user %q, the original %q", got, p.TelegramUser)
	}
	if got := Default().Redacted().TelegramUser; got != "" {
		t.Errorf("without a user: %q", got)
	}
}

// Nobody knows what a lost file said about the privacy switch, so nothing is shown.
func TestALostFileHidesTheFigures(t *testing.T) {
	path := filepath.Join(t.TempDir(), "terminal.json")
	if err := os.WriteFile(path, []byte("{\"private\": true, \"wat"), 0o600); err != nil {
		t.Fatal(err)
	}
	for start := range 2 { // also when nothing is changed until the next start
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if !s.Get().Private {
			t.Errorf("start %d shows the figures", start+1)
		}
		if hidden := strings.Contains(s.Problem(), "are hidden"); hidden != (start == 0) {
			t.Errorf("start %d says %q", start+1, s.Problem())
		}
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	}
	// A first start has no file, and nothing was hidden before.
	s, err := Open(filepath.Join(t.TempDir(), "terminal.json"))
	if err != nil || s.Get().Private {
		t.Errorf("a first start hides the figures (%v)", err)
	}
}
