package tui

import (
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

var update = flag.Bool("update", false, "rewrite the golden screens")

type size struct{ width, height int }

func (s size) String() string { return fmt.Sprintf("%dx%d", s.width, s.height) }

var sizes = []size{{80, 24}, {120, 40}, {200, 60}}

// scene is one screen: a snapshot, and what the trader has open.
type scene struct {
	name string
	snap engine.Snapshot
	open func(*model)
}

func scenes() []scene {
	with := func(s engine.Snapshot, edit func(*engine.Snapshot)) engine.Snapshot { edit(&s); return s }
	found := func(s *engine.Snapshot) {
		s.Search.Text = "NIFTY"
		s.Search.Results = []engine.SearchResult{
			{Symbol: "NIFTY", Exchange: "NFO", Options: true, Match: market.MatchExact},
			{Symbol: "NIFTY29DEC26FUT", Exchange: "NFO", Match: market.MatchOther, Instrument: market.NewInstrument(market.Row{
				Symbol: "NIFTY29DEC26FUT", Exchange: "NFO", Type: "FUT", LotSize: dec("65"), TickSize: dec("0.1"),
			})},
			{Symbol: "NIFTYBEES", Exchange: "NSE", Match: market.MatchOther, Instrument: market.NewInstrument(market.Row{
				Symbol: "NIFTYBEES", Exchange: "NSE", Type: "EQ", LotSize: dec("1"),
			})},
		}
	}
	measured := func(m *model) { m.gate.timing = store.KeyTiming{Delay: 375e6, Gap: 90e6} }

	return []scene{
		{"options-live-on", optionsScene(), nil},
		{"options-sandbox-on", with(optionsScene(), func(s *engine.Snapshot) {
			s.Mode, s.Messages = trade.ModeSandbox, []engine.Message{{At: clock(11, 0, 2), Text: "Keyboard scalping is on. SANDBOX, no real orders."}}
		}), nil},
		{"options-off", offScene(), nil},
		{"options-busy", busyScene(), nil},
		{"options-chart", optionsScene(), func(m *model) { m.fullChart = true }},
		{"options-no-chart", optionsScene(), func(m *model) { m.wantChart = false }},
		{"single-on", singleScene(), nil},
		{"coin-on", coinScene(), nil},
		{"coin-chart", coinScene(), func(m *model) { m.fullChart = true }},
		{"coin-alarm", with(coinScene(), func(s *engine.Snapshot) { s.Alarms = []engine.Alarm{exitAlarm()} }), nil},
		{"single-chart", singleScene(), func(m *model) { m.fullChart = true }},
		{"nothing-open", with(offScene(), func(s *engine.Snapshot) {
			s.Setup, s.Ladder, s.Chart = engine.Setup{}, nil, nil
			s.Activation.Blocked = "no symbol is open"
		}), nil},
		{"not-opened", with(offScene(), func(s *engine.Snapshot) {
			s.Setup, s.Ladder, s.Chart = engine.Setup{Problem: "CRYPTO has no symbol BTCUSDT, and no options on it", Advice: "Press / to open another symbol"}, nil, nil
			s.Activation.Blocked = "nothing is open, search for a symbol first"
		}), nil},
		{"key-refused", engine.Snapshot{At: sceneTime, Setup: engine.Setup{
			Problem: "the server refused the key: either the broker login has ended or the key is wrong",
			Advice:  "Log in to the broker in OpenAlgo, or run openalgo doctor",
		}, Activation: engine.Activation{Off: engine.OffAtStart, Blocked: "broker logged out, or a wrong key"}}, nil},
		{"starting", engine.Snapshot{At: sceneTime, Activation: engine.Activation{Off: engine.OffAtStart, Blocked: "reading the mode and the positions"}}, nil},
		{"feed-lost", with(optionsScene(), func(s *engine.Snapshot) {
			s.Activation = engine.Activation{Off: engine.OffFeedLost, OffText: "live prices were lost"}
			s.Feed = engine.Feed{Status: stream.Connecting, Since: clock(11, 2, 20)}
			for i := range s.Setup.Panels {
				s.Setup.Panels[i].Price.Stale, s.Setup.Panels[i].Price.At = true, clock(11, 2, 18)
			}
			s.Ladder.ReferencePrice.Stale = true
		}), nil},
		{"watching", with(offScene(), func(s *engine.Snapshot) {
			s.HeldBy = &store.Holder{PID: 4127, StartedAt: clock(9, 12, 0)}
		}), nil},
		{"watching-position", watchingScene(false), nil},
		{"watching-ended", watchingScene(true), nil},
		{"stale", with(optionsScene(), func(s *engine.Snapshot) { s.At = clock(11, 2, 20) }), nil},
		{"alarm", with(busyScene(), func(s *engine.Snapshot) { s.Alarms = append([]engine.Alarm{exitAlarm()}, s.Alarms...) }), nil},
		{"question", with(optionsScene(), func(s *engine.Snapshot) { s.Questions = []engine.Question{quitQuestion()} }), nil},
		{"question-past-stop", with(optionsScene(), func(s *engine.Snapshot) {
			s.Activation, s.Positions[0].Stop.State = offScene().Activation, engine.StopAsking
			s.Questions = []engine.Question{pastStopQuestion()}
		}), nil},
		{"question-same-position", with(optionsScene(), func(s *engine.Snapshot) {
			s.Activation = offScene().Activation
			s.Questions = []engine.Question{samePositionQuestion()}
		}), nil},
		{"turn-on-live", with(offScene(), func(s *engine.Snapshot) { s.Mode = trade.ModeLive }), func(m *model) { measured(m); m.popup = &turnOn{} }},
		{"turn-on-sandbox", offScene(), func(m *model) { m.popup = &turnOn{} }},
		{"turn-on-blocked", with(offScene(), func(s *engine.Snapshot) { s.Activation.Blocked = "the positions have not been read" }), func(m *model) { m.popup = &turnOn{} }},
		{"measure", offScene(), func(m *model) {
			m.popup = &measureKeys{measurement: measurement{first: sceneTime.Add(-1e9), last: sceneTime, repeats: 4}}
		}},
		{"stops", optionsScene(), func(m *model) { m.popup = newProtectionForm(m.snap) }},
		{"stops-new", offScene(), func(m *model) {
			f := newProtectionForm(m.snap)
			f.fields[2], f.at, f.problem = "10..5", 2, `"10..5" is not a number`
			m.popup = f
		}},
		{"limit-on", limitScene(), nil},
		{"limit-position", withCap(optionsScene(), "2%"), nil},
		{"limit-no-price", with(withCap(flatScene(), "2%"), func(s *engine.Snapshot) {
			s.Setup.Panels[0].Price.Ask, s.Setup.Panels[0].BuyLimit = decimal.Decimal{}, decimal.Decimal{}
			s.Setup.Panels[1].Price.Bid, s.Setup.Panels[1].SellLimit = decimal.Decimal{}, decimal.Decimal{}
		}), nil},
		{"limit-off", withCap(offScene(), "0.5%"), nil},
		{"limit-single", withCap(singleScene(), "0.1%"), nil},
		{"limit-coin", withCap(coinScene(), "0.125%"), nil},
		{"limit-chart", limitScene(), func(m *model) { m.fullChart = true }},
		{"limit-single-chart", withCap(singleScene(), "0.1%"), func(m *model) { m.fullChart = true }},
		{"limit-alarm", with(limitScene(), func(s *engine.Snapshot) { s.Alarms = []engine.Alarm{limitAlarm()} }), nil},
		{"turn-on-limit-live", with(withCap(offScene(), "2%"), func(s *engine.Snapshot) { s.Mode = trade.ModeLive }), func(m *model) { measured(m); m.popup = &turnOn{} }},
		{"turn-on-limit-sandbox", withCap(offScene(), "2%"), func(m *model) { m.popup = &turnOn{} }},
		{"turn-on-cap-unread", with(offScene(), func(s *engine.Snapshot) { s.EntryCapUnread = true }), func(m *model) { m.popup = &turnOn{} }},
		{"entry-orders-market", offScene(), func(m *model) { m.popup = newEntryOrders(m.snap, nil) }},
		{"entry-orders-limit", withCap(offScene(), "2%"), func(m *model) { m.popup = newEntryOrders(m.snap, nil) }},
		{"entry-orders-no-cap", offScene(), func(m *model) {
			f := newEntryOrders(m.snap, nil)
			f.limit = true
			f.save(m)
			m.popup = f
		}},
		{"search-recent", offScene(), func(m *model) { m.popup = &searchBox{choice: 1} }},
		{"search-found", with(offScene(), found), func(m *model) { m.popup = &searchBox{text: "NIFTY", choice: -1} }},
		{"loss-counting", withLoss(optionsScene(), engine.LimitCounting, "3120.75"), nil},
		{"loss-near", withLoss(optionsScene(), engine.LimitNear, "4050", func(l *engine.Limit) { l.Approximate = true }), nil},
		{"loss-checking", withLoss(optionsScene(), engine.LimitChecking, "5010"), nil},
		{"loss-locked", withLoss(offScene(), engine.LimitLocked, "5010"), nil},
		{"loss-locked-position", withLoss(optionsScene(), engine.LimitLocked, "5010"), nil},
		{"loss-alarm", with(withLoss(optionsScene(), engine.LimitLocked, "5010"), func(s *engine.Snapshot) { s.Alarms = []engine.Alarm{lossAlarm()} }), nil},
		{"loss-no-price", withLoss(optionsScene(), engine.LimitNotWorking, "3120", func(l *engine.Limit) { l.NoPrice = "NIFTY29DEC2624500CE" }), nil},
		{"loss-not-counted", withLoss(optionsScene(), engine.LimitCounting, "3120", func(l *engine.Limit) { l.NotCounted = []market.Ref{{Exchange: "MCX", Symbol: "GOLD05FEB27FUT"}} }), nil},
		{"loss-chart", withLoss(optionsScene(), engine.LimitNear, "4050"), func(m *model) { m.fullChart = true }},
		{"loss-window", offScene(), func(m *model) { m.openLossLimit(nil) }},
		{"loss-window-set", withLoss(optionsScene(), engine.LimitNear, "4050", func(l *engine.Limit) {
			l.NotCounted = []market.Ref{{Exchange: "CRYPTO", Symbol: "BTCUSDFUT"}}
		}), func(m *model) { m.openLossLimit(nil) }},
		{"loss-window-lost-already", withLoss(offScene(), engine.LimitCounting, "3120"), func(m *model) {
			m.openLossLimit(nil)
			m.popup.press(m, "3", "3", false)
		}},
		{"loss-window-remove", withLoss(offScene(), engine.LimitCounting, "3120"), func(m *model) {
			m.openLossLimit(nil)
			for range 4 {
				m.popup.press(m, keyBack, "", false)
			}
		}},
		{"loss-window-refused", with(offScene(), func(s *engine.Snapshot) {
			s.Limit.Unset = "the loss in GOLD05FEB27FUT cannot be counted in money, so a limit would not protect you here"
		}), func(m *model) { m.openLossLimit(nil) }},
		{"loss-raise-waits", raising(47 * time.Second), func(m *model) { openRaise(m) }},
		{"loss-raise-ready", raising(0), func(m *model) { openRaise(m) }},
		{"turn-on-loss-limit", withLoss(withCap(with(offScene(), func(s *engine.Snapshot) { s.Mode = trade.ModeLive }), "2%"), engine.LimitCounting, "3120"), func(m *model) { m.popup = &turnOn{} }},
		{"turn-on-loss-limit-sandbox", withLoss(withCap(offScene(), "2%"), engine.LimitCounting, "3120", func(l *engine.Limit) {
			l.NotCounted = []market.Ref{{Exchange: "CRYPTO", Symbol: "BTCUSDFUT"}}
		}), func(m *model) { m.popup = &turnOn{} }},
		{"turn-on-loss-locked", withLoss(offScene(), engine.LimitLocked, "5010"), func(m *model) { m.popup = &turnOn{} }},
		{"help", offScene(), func(m *model) { m.popup = &help{} }},
		{"themes", offScene(), func(m *model) {
			m.prefs.Themes = []prefs.OwnTheme{`{"name":"my desk","base":"midnight","gain":"green"}`, `{"name":"ocean"}`}
			m.popup = newThemeList(m.prefs)
		}},
		{"leave", with(optionsScene(), func(s *engine.Snapshot) { s.At = clock(11, 2, 20) }), func(m *model) { m.popup = &leaveAnyway{} }},
	}
}

// raising is a scene in which the limit is reached and the wait to raise it goes on.
func raising(left time.Duration) engine.Snapshot {
	return withLoss(offScene(), engine.LimitLocked, "5010", func(l *engine.Limit) {
		l.Raising = &engine.Raising{Number: 3, To: dec("8000"), ReadyAt: sceneTime.Add(left)}
	})
}

func openRaise(m *model) {
	m.openLossLimit(nil)
	w := m.popup.(*lossWindow)
	w.amount, w.typed, w.raising = "8000", true, true
}

// watchingScene is a second terminal beside the one that trades, while a position is
// open.
func watchingScene(ended bool) engine.Snapshot {
	s := optionsScene()
	s.Activation = engine.Activation{Off: engine.OffAtStart, Blocked: "another terminal trades this account"}
	s.HeldBy, s.HolderEnded = &store.Holder{PID: 4127, StartedAt: clock(9, 12, 0)}, ended
	s.Orders, s.Messages = nil, nil
	for i := range s.Positions {
		s.Positions[i].Stop = engine.Stop{State: engine.StopWatching}
	}
	if ended {
		s.Alarms = []engine.Alarm{{
			Kind: engine.AlarmNobodyTrades, Title: "THE OTHER TERMINAL HAS ENDED", Since: clock(11, 2, 14),
			Text: "The terminal that traded this account (process 4127) does not run any more, so no stop runs here or there. This window only watches. " +
				"Press q to close it and start openalgo scalp again: it takes the open positions and their stops over.",
		}}
	}
	return s
}

// draw makes the screen of a scene.
func (s scene) draw(at size, dark, colors bool) []string {
	fake := newFakeEngine(s.snap)
	m := newModel(Config{Engine: fake, Timings: &fakeTimings{}, Log: slog.New(slog.DiscardHandler), NoColor: !colors})
	m.dark, m.themeName = dark, ""
	snap := s.snap
	m.snap, m.now, m.started = &snap, sceneTime, clock(9, 15, 0)
	m.width, m.height = at.width, at.height
	if s.open != nil {
		s.open(m)
	}
	m.updateLayer()
	return m.page()
}

// futureScene is one future with a long name, whose chart has the screen.
func futureScene() engine.Snapshot {
	s := singleScene()
	crude := market.NewInstrument(market.Row{Symbol: "CRUDEOIL19JAN27FUT", Exchange: "MCX", Expiry: "19-JAN-27", Type: "FUT", LotSize: dec("100"), TickSize: dec("1")})
	s.Setup.Name, s.Setup.Exchange, s.Setup.Product = crude.Symbol, crude.Exchange, "NRML"
	s.Setup.Panels = slices.Clone(s.Setup.Panels)
	s.Setup.Panels[0].Instrument, s.Setup.Panels[0].Price = crude, livePrice("5285", "5284", "5286")
	s.Positions, s.Orders, s.Selected = nil, nil, market.Key{}
	s.Chart.Instrument, s.Chart.Series = crude, candles("5285")
	return s
}

// Above a chart that has the screen, the whole name of the one contract is there, with its
// prices and its keys, however narrow the window is.
func TestTheNameAboveTheChartIsWhole(t *testing.T) {
	blocked := edited(futureScene(), func(s *engine.Snapshot) { s.Setup.Panels[0].Blocked = "the market is closed" })
	long := edited(futureScene(), func(s *engine.Snapshot) {
		s.Setup.Panels[0].Price = livePrice("98512345.65", "98512340.15", "98512351.05")
	})
	off := edited(futureScene(), func(s *engine.Snapshot) { s.Activation = offScene().Activation })
	for _, at := range []size{{80, 24}, {116, 30}, {120, 33}} {
		for name, test := range map[string]struct {
			snap engine.Snapshot
			want []string
		}{
			"on":          {futureScene(), []string{"CRUDEOIL FUT 19JAN27 5,285 bid 5,284 ask 5,286", "Up BUY 100 Down SELL 100"}},
			"off":         {off, []string{"CRUDEOIL FUT 19JAN27 5,285 bid 5,284 ask 5,286", "Up buy (off) Down sell (off)"}},
			"blocked":     {blocked, []string{"CRUDEOIL FUT 19JAN27 5,285 bid 5,284 ask 5,286", "blocked: the market is closed"}},
			"long prices": {long, []string{"CRUDEOIL FUT 19JAN27 9,85,12,346 bid 9,85,12,340 ask 9,85,12,351"}},
		} {
			lines := scene{name, test.snap, func(m *model) { m.fullChart = true }}.draw(at, true, false)
			for i, line := range lines {
				if lipgloss.Width(line) != at.width {
					t.Errorf("%v, %s: line %d has %d cells", at, name, i, lipgloss.Width(line))
				}
			}
			for i, want := range test.want {
				if got := strings.Trim(flow(lines[3+i:4+i]), "│ "); got != want {
					t.Errorf("%v, %s: %q, want %q", at, name, got, want)
				}
			}
		}
	}
	// A wide window has the chart beside the panel, whose title is the name.
	if page := flow(scene{"wide", futureScene(), nil}.draw(size{160, 34}, true, false)); !strings.Contains(page, "CRUDEOIL FUT 19JAN27 ") || strings.Contains(page, "19J…") {
		t.Errorf("160 columns:\n%s", page)
	}
}

// x closes the selected position on every layer, so what that is must be in view on
// every layer: also below a window, below several alarms and far down the list.
func TestWhatIsClosedIsInView(t *testing.T) {
	names := []string{"AAA", "BBB", "CCC", "DDD", "EEE", "FFF", "GGG", "HHH", "III"}
	snap := optionsScene()
	first := snap.Positions[0]
	snap.Positions = nil
	for _, name := range names {
		p := first
		p.Instrument = market.NewInstrument(market.Row{Symbol: name, Exchange: "NSE", Type: "EQ", LotSize: dec("1"), TickSize: dec("0.05")})
		p.Key = market.NewKey(p.Instrument.Ref, "NRML")
		p.Quantity, p.Here = dec("1234"), dec("1234")
		snap.Positions = append(snap.Positions, p)
	}
	with := func(edit func(*engine.Snapshot)) engine.Snapshot { s := snap; edit(&s); return s }
	layers := []scene{
		{"main", snap, nil},
		{"chart alone", snap, func(m *model) { m.fullChart = true }},
		{"question", with(func(s *engine.Snapshot) { s.Questions = []engine.Question{quitQuestion()} }), nil},
		{"help", snap, func(m *model) { m.popup = &help{} }},
		{"stops", snap, func(m *model) { m.popup = newProtectionForm(m.snap) }},
		{"turning on", snap, func(m *model) { m.popup = &turnOn{} }},
		{"leaving", snap, func(m *model) { m.popup = &leaveAnyway{} }},
		{"alarm", with(func(s *engine.Snapshot) { s.Alarms = []engine.Alarm{exitAlarm()} }), nil},
		{"many alarms", with(func(s *engine.Snapshot) {
			for i := range 15 {
				a := exitAlarm()
				a.Key.Symbol, a.Title = names[i%len(names)], fmt.Sprintf("ALARM %d", i)
				s.Alarms = append(s.Alarms, a)
			}
		}), nil},
	}
	for _, layer := range layers {
		t.Run(layer.name, func(t *testing.T) {
			t.Parallel()
			for _, at := range []size{{40, 9}, {79, 24}, {80, 10}, {80, 24}, {80, 33}, {80, 60}, {109, 24}, {120, 40}, {150, 24}, {160, 33}, {200, 60}} {
				for _, p := range snap.Positions {
					layer.snap.Selected = p.Key
					page := ansi.Strip(strings.Join(layer.draw(at, true, true), "\n"))
					if !regexp.MustCompile(`(?m)^.*(` + p.Key.Symbol + `.*\+?1,?234|\+?1,?234.*` + p.Key.Symbol + `).*$`).MatchString(page) {
						t.Fatalf("at %v x closes %s, which is not in view:\n%s", at, p.Key.Symbol, page)
					}
				}
			}
		})
	}
}

func TestScreensInASCII(t *testing.T) {
	for _, s := range scenes() {
		var m *model
		open := s.open
		s.open = func(drawn *model) {
			m = drawn
			m.ascii = true
			if open != nil {
				open(m)
			}
		}
		for _, at := range sizes {
			s.draw(at, true, false)
			page := m.View().Content
			if i := strings.IndexFunc(page, func(r rune) bool { return r > unicode.MaxASCII }); i >= 0 {
				t.Errorf("%s at %v has %q:\n%s", s.name, at, []rune(page[i:])[0], page)
			}
		}
	}
}

func TestPlainTerminal(t *testing.T) {
	for env, want := range map[string]bool{
		"LANG=en_US.UTF-8": false, "LC_ALL=C": true, "": false, "TERM=linux LANG=de_DE.UTF-8": true, "LANG=C LC_ALL=en_IN.utf8": false,
	} {
		if m := newModel(Config{Engine: newFakeEngine(offScene()), Timings: &fakeTimings{}, Env: strings.Fields(env)}); m.ascii != want {
			t.Errorf("%q: %t", env, m.ascii)
		}
	}
}

// TestScreensFillTheWindow checks that no line is too long, too short or
// missing, at every size, so that nothing moves when a number changes, and that
// every number can be read wherever trading is possible.
func TestScreensFillTheWindow(t *testing.T) {
	for _, s := range scenes() {
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			for _, width := range []int{20, 79, 80, 81, 99, 101, 119, 149, 150, 178, 200, 231} {
				for _, height := range []int{8, 23, 24, 25, 33, 34, 40, 60, 80} {
					at := size{width, height}
					rows := s.draw(at, true, true)
					if len(rows) != height {
						t.Fatalf("%v: %d lines", at, len(rows))
					}
					for i, row := range rows {
						if w := lipgloss.Width(row); w != width {
							t.Fatalf("%v: line %d is %d wide: %q", at, i, w, ansi.Strip(row))
						}
						if width >= minWidth && height >= minHeight && strings.Contains(row, "##") {
							t.Fatalf("%v: a number does not fit in %q", at, ansi.Strip(row))
						}
					}
				}
			}
		})
	}
}

// TestMain puts the computer into the zone of the scenes, because the screen shows
// its time.
func TestMain(m *testing.M) {
	time.Local = market.Lookup("NFO").Location
	os.Exit(m.Run())
}

// TestGoldenScreens compares the main screens at every size, and the windows
// over them at the smallest one, with and without color.
func TestGoldenScreens(t *testing.T) {
	main := map[string]bool{"options-live-on": true, "options-off": true, "options-busy": true, "single-on": true, "alarm": true}
	for _, s := range scenes() {
		for _, at := range sizes {
			if at != sizes[0] && !main[s.name] {
				continue
			}
			for _, colors := range []bool{false, true} {
				name := fmt.Sprintf("%s-%v", s.name, at)
				if colors {
					name += "-color"
				}
				t.Run(name, func(t *testing.T) {
					got := strings.Join(s.draw(at, true, colors), "\n") + "\n"
					path := filepath.Join("testdata", name+".golden")
					if *update {
						if err := os.WriteFile(path, []byte(got), 0o600); err != nil {
							t.Fatal(err)
						}
						return
					}
					want, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					if got != string(want) {
						t.Errorf("the screen has changed; if that is right, run the test with -update\ngot:\n%s\nwant:\n%s", got, want)
					}
				})
			}
		}
	}
}

// poison puts a newline and control sequences into every text of a snapshot.
func poison(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			copied := reflect.New(v.Type().Elem())
			copied.Elem().Set(v.Elem())
			poison(copied.Elem())
			v.Set(copied)
		}
	case reflect.Slice:
		copied := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		reflect.Copy(copied, v)
		for i := range copied.Len() {
			poison(copied.Index(i))
		}
		v.Set(copied)
	case reflect.Struct:
		if v.Type() == reflect.TypeFor[time.Time]() {
			return
		}
		for i := range v.NumField() {
			if v.Field(i).CanSet() {
				poison(v.Field(i))
			}
		}
	case reflect.String:
		switch v.Interface().(type) {
		case engine.OrderState, store.Purpose, trade.Mode, trade.Side, engine.Answer, engine.OffReason:
			return // words of our own
		}
		v.SetString(v.String() + "\n\x1b[2J\x1b]0;title\x07\r\u202eEVIL\x9b1m")
	}
}

// TestEveryStateOfAStopIsShown checks that a stop that does not work never looks
// like one that does.
func TestEveryStateOfAStopIsShown(t *testing.T) {
	m := newModel(Config{Engine: newFakeEngine(optionsScene()), Timings: &fakeTimings{}, Log: slog.New(slog.DiscardHandler)})
	snap := optionsScene()
	m.snap = &snap
	p := snap.Positions[0]
	p.Stop.Protection = protect("10", "", "")
	p.Stop.State, p.Stop.StopPrice = engine.StopWorking, dec("90")
	works, _ := m.positionNote(p)
	for state := engine.StopNone; state <= engine.StopAsking; state++ {
		if p.Stop.State = state; m.stopText(p) == "" && state != engine.StopClosing { // there Busy says it
			t.Errorf("state %d: nothing says what the stop does", state)
		}
		note, _ := m.positionNote(p)
		if working := state == engine.StopWorking || state == engine.StopProvisional || state == engine.StopWatching; note == works && !working {
			t.Errorf("state %d looks like a stop that works", state)
		}
	}
}

// TestNoStopIsNeverCalledActive is about positions for which something is set, and
// still nothing would close them at a loss.
func TestNoStopIsNeverCalledActive(t *testing.T) {
	m := newModel(Config{Engine: newFakeEngine(optionsScene()), Timings: &fakeTimings{}, Log: slog.New(slog.DiscardHandler)})
	snap := optionsScene()
	m.snap = &snap
	for name, stop := range map[string]engine.Stop{
		"a stop the price cannot reach":   {Protection: protect("500", "", ""), Note: "the stop distance is larger than the price, so it can never be reached"},
		"only a target":                   {Protection: protect("", "20", ""), Target: dec("132")},
		"a trail that has not begun":      {Protection: protect("", "", "10"), Trail: dec("10"), Note: "the trail begins once the price has moved in your favor"},
		"a target, and a trail not begun": {Protection: protect("", "20", "10"), Trail: dec("10"), Target: dec("132")},
	} {
		for _, stop.State = range []engine.StopState{engine.StopWorking, engine.StopProvisional} {
			p := snap.Positions[0]
			p.Stop, p.Busy, p.Confirmed = stop, "", true
			if note, _ := m.positionNote(p); note != "NO STOP" {
				t.Errorf("%s: the row says %q", name, note)
			}
			text := m.stopText(p)
			if !strings.HasPrefix(text, "NO STOP WORKS") || strings.Contains(text, "active") || !strings.Contains(text, stop.Note) {
				t.Errorf("%s: it says %q", name, text)
			}
			if target := strings.Contains(text, "only the target does"); target == stop.Target.IsZero() {
				t.Errorf("%s: it says %q", name, text)
			}
		}
	}
}

// TestColumnsMakeRoom checks who gives up room for what does not fit.
func TestColumnsMakeRoom(t *testing.T) {
	plan := func() []column {
		return []column{{width: 6, text: true}, {width: 10, text: true}, {title: "QTY", width: 6}, {title: "P&L", width: 8}, {width: 4, text: true}}
	}
	for name, test := range map[string]struct {
		row  []string
		want []int
	}{
		"everything fits":                        {[]string{" ABC ", "open ", "100", "1.00", ""}, []int{6, 10, 6, 8, 4}},
		"a long name takes room from a text":     {[]string{" ABCDEFG ", "open ", "100", "1.00", ""}, []int{9, 7, 6, 8, 4}},
		"but never from a number":                {[]string{" ABCDEFGHIJKLM ", "open ", "100", "1.00", ""}, []int{11, 5, 6, 8, 4}},
		"a number takes room from the texts":     {[]string{" ABC ", "open ", "1000000", "1.00", ""}, []int{5, 9, 8, 8, 4}},
		"then from numbers, and last at the end": {[]string{" ABC ", "cancelled ", "1000000000000", "1.00", ""}, []int{5, 10, 14, 5, 0}},
	} {
		var widths []int
		for _, c := range fit(plan(), [][]string{test.row}) {
			widths = append(widths, c.width)
		}
		if !slices.Equal(widths, test.want) {
			t.Errorf("%s: %v, want %v", name, widths, test.want)
		}
	}
}

// TestTextOfTheServer checks that no text from outside breaks the screen or
// reaches the terminal as a command.
func TestTextOfTheServer(t *testing.T) {
	for _, s := range scenes() {
		poison(reflect.ValueOf(&s.snap).Elem())
		for _, at := range sizes {
			rows := s.draw(at, true, true)
			if len(rows) != at.height {
				t.Fatalf("%s %v: %d lines", s.name, at, len(rows))
			}
			for i, row := range rows {
				if strings.ContainsAny(ansi.Strip(row), "\n\r\x07\x1b\u202e\u009b") || strings.Contains(row, "[2J") || lipgloss.Width(row) != at.width {
					t.Fatalf("%s %v: line %d: %q", s.name, at, i, row)
				}
			}
		}
	}
}

// TestNoColor checks that no color is written without color, and that the two
// modes and on and off can still be told apart.
func TestNoColor(t *testing.T) {
	color := regexp.MustCompile(`\x1b\[[0-9;]*(3[0-8]|4[0-8]|9[0-7]|10[0-7])[;m]`)
	seen := map[string]string{}
	for _, s := range scenes() {
		page := strings.Join(s.draw(sizes[0], true, false), "\n")
		if found := color.FindString(page); found != "" {
			t.Errorf("%s has the color %q", s.name, found)
		}
		seen[s.name] = ansi.Strip(page)
	}
	for name, words := range map[string][]string{
		"options-live-on":    {" LIVE ", "KEYBOARD SCALPING ON", "real orders", "━━━"},
		"options-sandbox-on": {" SANDBOX ", "SCALPING ON", "no real orders", "━━━"},
		"options-off":        {" SANDBOX ", "KEYBOARD SCALPING OFF", "a = on", "───"},
		"watching":           {"WATCHING ONLY", "4127"},
		"stale":              {"NOT WORKING", "Stops may not run"},
	} {
		for _, word := range words {
			if !strings.Contains(seen[name], word) {
				t.Errorf("%s does not say %q", name, word)
			}
		}
	}
}

func BenchmarkPage(b *testing.B) {
	for _, at := range sizes {
		b.Run(at.String(), func(b *testing.B) {
			fake := newFakeEngine(busyScene())
			m := newModel(Config{Engine: fake, Timings: &fakeTimings{}, Log: slog.New(slog.DiscardHandler)})
			m.width, m.height, m.now = at.width, at.height, m.snap.At
			for b.Loop() {
				m.page()
			}
		})
	}
}

func TestHintsNameOnlyKeysThatWork(t *testing.T) {
	for _, s := range scenes() {
		if s.name != "single-on" && s.name != "options-live-on" {
			continue
		}
		for _, at := range sizes {
			page := ansi.Strip(strings.Join(s.draw(at, true, false), "\n"))
			for _, hint := range []string{"[ ] strike", "e expiry"} {
				if got, want := strings.Contains(page, hint), s.name == "options-live-on"; got != want {
					t.Errorf("%s at %s shows %q: %t, want %t", s.name, at, hint, got, want)
				}
			}
		}
	}
}
