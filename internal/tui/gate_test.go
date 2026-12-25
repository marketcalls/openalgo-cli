package tui

import (
	"math"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
)

const ms = time.Millisecond

var typical = store.KeyTiming{Delay: 500 * ms, Gap: 33 * ms}

// at is a moment a number of milliseconds after an arbitrary start.
func at(millis int) time.Time {
	return time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC).Add(time.Duration(millis) * ms)
}

// pressAll sends presses of one key at the given times and returns the times at
// which one of them acted, running the waits in between.
func pressAll(g *gate, key string, millis ...int) (acted []int, ignored int) {
	type timer struct {
		at     int
		ticket int
	}
	var timers []timer
	run := func(until int) {
		for i := 0; i < len(timers); i++ {
			if t := timers[i]; t.at <= until {
				command, again := g.settle(key, t.ticket, at(t.at))
				if command != nil {
					acted = append(acted, t.at)
				}
				if again > 0 {
					timers = append(timers, timer{t.at + int(again/ms), t.ticket})
				}
				timers = append(timers[:i], timers[i+1:]...)
				i = -1
			}
		}
	}
	for _, millis := range millis {
		run(millis - 1)
		ticket, dropped := g.press(key, engine.CloseAll{}, at(millis))
		ignored += dropped
		if ticket > 0 {
			timers = append(timers, timer{millis + int(settleTime/ms), ticket})
		}
	}
	run(1 << 30)
	return acted, ignored
}

// hold gives the times of a key held for a number of milliseconds.
func hold(from, delay, gap, length int) []int {
	times := []int{from}
	for t := delay; t <= length; t += gap {
		times = append(times, from+t)
	}
	return times
}

func TestPressesOfOneKey(t *testing.T) {
	tests := []struct {
		name    string
		timing  store.KeyTiming
		presses []int
		acted   []int
		ignored int
	}{
		{"one press acts at once", typical, []int{0}, []int{25}, 0},
		{"a held key acts once", typical, hold(0, 500, 33, 3000), []int{25}, 76},
		{"a held key with a slow repeat acts once", store.KeyTiming{Delay: 1800 * ms, Gap: 400 * ms}, hold(0, 1800, 400, 9000), []int{25}, 19},
		{"a second press soon after waits to see that it is not a repeat", typical, []int{0, 400}, []int{25, 700}, 0},
		{"presses with time between them all act", typical, []int{0, 400, 900, 1400}, []int{25, 700, 1200, 1700}, 0},
		{"fast presses after the first are dropped", typical, []int{0, 100, 190, 280}, []int{25}, 3},
		{"after a hold the key works again once it was silent", typical, []int{0, 500, 533, 566, 1700}, []int{25, 1725}, 3},
		{"after a hold a press that comes too soon is dropped", typical, []int{0, 500, 533, 566, 1500}, []int{25}, 4},
		{"a held key that repeats at 130 ms acts once", typical, hold(0, 500, 130, 3000), []int{25}, 20},
		{"a held key that repeats at 180 ms acts once", typical, hold(0, 500, 180, 3000), []int{25}, 14},
		{"a held key that repeats at 250 ms acts once", typical, hold(0, 500, 250, 3000), []int{25}, 11},
		{"one late repeat at the start of a hold is no press", typical, []int{0, 500, 660, 693, 726, 759}, []int{25}, 5},
		{"presses at the same moment come from a wheel", typical, []int{0, 0, 0}, nil, 3},
		{"not measured: one press acts", store.KeyTiming{}, []int{0}, []int{25}, 0},
		{"not measured: one order in two seconds", store.KeyTiming{}, []int{0, 1200, 2500}, []int{25, 2525}, 1},
		{"not measured: a held key acts once", store.KeyTiming{}, hold(0, 500, 33, 9000), []int{25}, 258},
		{"not measured: a held key with a long delay acts once", store.KeyTiming{}, hold(0, 1800, 90, 9000), []int{25}, 81},
		{"not measured: a wheel", store.KeyTiming{}, []int{0, 0, 0}, nil, 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := newGate(tt.timing)
			acted, ignored := pressAll(g, "up", tt.presses...)
			if !equal(acted, tt.acted) || ignored != tt.ignored {
				t.Errorf("acted at %v and ignored %d, want %v and %d", acted, ignored, tt.acted, tt.ignored)
			}
		})
	}
}

func equal(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// A key that repeats even more slowly cannot be told from presses at first. Its even
// gaps give it away, and then the measurement is not believed any more.
func TestAHeldKeyThatWasMeasuredOtherwise(t *testing.T) {
	for name, tt := range map[string]struct {
		presses []int
		acted   int
		misfit  bool
	}{
		"held, 400 ms":                      {hold(0, 500, 400, 9000), 4, true},
		"held, 600 ms":                      {hold(0, 800, 600, 9000), 4, true},
		"held, as slow to begin as after":   {hold(0, 500, 500, 9000), 3, true},
		"held, a little unevenly":           {[]int{0, 500, 905, 1300, 1702, 2100, 2500}, 4, true},
		"held right after a press":          {[]int{0, 800, 1300, 1700, 2100, 2500, 2900, 3300, 3700}, 5, true},
		"pressed again and again by a hand": {[]int{0, 400, 900, 1350, 1900, 2370, 2900}, 7, false},
		"pressed at an even beat for once":  {[]int{0, 450, 900, 1350, 1870, 2350}, 5, false},
		"held, as it was measured":          {hold(0, 500, 33, 9000), 1, false},
		"held, 1350 ms":                     {hold(0, 1800, 1350, 60000), 4, true},
		"pressed slowly by a hand":          {[]int{0, 1300, 2650, 3900, 5300, 6520}, 6, false},
	} {
		t.Run(name, func(t *testing.T) {
			g := newGate(typical)
			acted, _ := pressAll(g, "up", tt.presses...)
			if len(acted) != tt.acted || g.misfit != tt.misfit || g.measured() == tt.misfit {
				t.Errorf("acted at %v, misfit %v, measured %v", acted, g.misfit, g.measured())
			}
		})
	}
}

// The repeats of a held key can come a few milliseconds late when the computer is busy, and
// the clock of Windows moves in steps. Neither may make it look like a hand for ever.
func TestAHeldKeyWithUnevenRepeats(t *testing.T) {
	const most = 15 // orders. A key that is held for 60 seconds would send 60 to 180
	onTime := func(now time.Time) time.Time { return now }
	for name, test := range map[string]struct {
		clock  func(time.Time) time.Time
		evenly time.Duration
	}{"a fine clock": {onTime, evenly}, "a coarse clock": {onACoarseClock, evenlyWindows}} {
		t.Run(name, func(t *testing.T) {
			random := rand.New(rand.NewPCG(7, 7))
			for _, gap := range []int{320, 400, 500, 750, 950, 1350} { // 500 is as slow as Windows can be set
				for round := range 500 {
					g := newGate(typical)
					g.evenly = test.evenly
					var presses []int
					for _, millis := range hold(round%16, 600, gap, 60000) {
						late := time.Duration(math.Abs(random.NormFloat64()) * 4 * float64(ms))
						presses = append(presses, int(test.clock(at(millis).Add(late)).Sub(at(0))/ms))
					}
					if acted, _ := pressAll(g, "up", presses...); len(acted) > most || !g.misfit {
						t.Fatalf("repeats every %d ms: %d orders, misfit %v, at %v", gap, len(acted), g.misfit, acted)
					}
				}
			}
		})
	}
}

// Whatever a keyboard does within what was measured, holding a key is one order.
func TestAnyHeldKeyActsOnce(t *testing.T) {
	for _, delay := range []int{150, 225, 400, 500, 1000, 1800} {
		for _, gap := range []int{25, 30, 90, 200, 500, 800, 1500} {
			timing := store.KeyTiming{Delay: time.Duration(delay) * ms, Gap: time.Duration(gap) * ms}
			if acted, _ := pressAll(newGate(timing), "up", hold(0, delay, gap, delay+20*gap)...); len(acted) != 1 {
				t.Errorf("delay %d gap %d: acted at %v", delay, gap, acted)
			}
		}
	}
}

func TestPressesWhenTheTerminalReportsReleases(t *testing.T) {
	g := newGate(store.KeyTiming{})
	g.setReports(true)
	act := func(millis int) bool {
		ticket, _ := g.press("up", engine.CloseAll{}, at(millis))
		if ticket == 0 {
			return false
		}
		command, again := g.settle("up", ticket, at(millis+10))
		return command != nil && again == 0
	}
	if !act(0) {
		t.Error("the first press must act")
	}
	if act(50) {
		t.Error("a press without a release before it is a repeat")
	}
	g.release("up")
	if !act(100) {
		t.Error("a press after a release must act, however soon")
	}
	if !act(1200) {
		t.Error("a lost release must not block the key for ever")
	}
}

func TestKeysDoNotAffectEachOther(t *testing.T) {
	g := newGate(typical)
	up, _ := g.press("up", engine.CloseAll{}, at(0))
	right, _ := g.press("right", engine.CancelAll{}, at(3))
	first, _ := g.settle("up", up, at(10))
	second, _ := g.settle("right", right, at(13))
	if first != (engine.CloseAll{}) || second != (engine.CancelAll{}) {
		t.Errorf("got %v and %v: two arrows pressed together are two orders", first, second)
	}
}

func TestCancelDropsWhatWaits(t *testing.T) {
	g := newGate(typical)
	ticket, _ := g.press("up", engine.CloseAll{}, at(0))
	if n := g.cancel(); n != 1 {
		t.Errorf("cancel dropped %d presses, want 1", n)
	}
	if command, again := g.settle("up", ticket, at(10)); command != nil || again != 0 {
		t.Error("a cancelled press must not act")
	}
	if n := g.cancel(); n != 0 {
		t.Errorf("a second cancel dropped %d", n)
	}
}

func TestExitKeys(t *testing.T) {
	a := market.Key{Exchange: "NFO", Symbol: "A"}
	b := market.Key{Exchange: "NFO", Symbol: "B"}
	type press struct {
		millis int
		target market.Key
		want   ruling
	}
	tests := []struct {
		name    string
		timing  store.KeyTiming
		presses []press
	}{
		{"the first press acts, measured or not", store.KeyTiming{}, []press{{0, a, act}}},
		{"the same position again: at most twice a second", typical, []press{
			{0, a, act}, {200, a, ignore}, {500, a, act}, {533, a, ignore}, {1000, a, act},
		}},
		{"a held key does not go on to the next position", typical, []press{
			{0, a, act}, {500, b, wait}, {533, b, ignore}, {566, b, ignore}, {599, b, ignore}, {1500, b, ignore}, {2600, b, act},
		}},
		{"not measured either", store.KeyTiming{}, []press{
			{0, a, act}, {500, b, wait}, {533, b, ignore}, {566, b, ignore}, {5000, b, act},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := newGate(tt.timing)
			for _, p := range tt.presses {
				if got, _, _ := g.exit("x", p.target, engine.ClosePosition{Key: p.target}, at(p.millis)); got != p.want {
					t.Errorf("at %d: %v, want %v", p.millis, got, p.want)
				}
			}
		})
	}

	t.Run("a press on the next position that stays alone acts", func(t *testing.T) {
		g := newGate(typical)
		g.exit("x", a, engine.ClosePosition{Key: a}, at(0))
		_, ticket, _ := g.exit("x", b, engine.ClosePosition{Key: b}, at(400))
		_, again := g.settle("x", ticket, at(410))
		command, _ := g.settle("x", ticket, at(410).Add(again))
		if command != (engine.ClosePosition{Key: b}) {
			t.Errorf("got %v", command)
		}
	})
}

func TestWhatMakesAPressUntrustworthy(t *testing.T) {
	type step struct {
		do     func(*gate)
		millis int
		key    string
		text   bool
		kind   kind
		want   string
	}
	tests := []struct {
		name  string
		steps []step
	}{
		{"a paste", []step{
			{func(g *gate) { g.pasteStart(at(0)) }, 1, "up", false, entryKey, whyPaste},
			{nil, 2, "x", true, exitKey, whyPaste},
			{nil, 3, "f6", false, functionKey, ""},
			{func(g *gate) { g.pasteEnd() }, 500, "up", false, entryKey, ""},
		}},
		{"an unreadable sequence", []step{
			{func(g *gate) { g.garbled(at(0)) }, 50, "1", true, plainKey, whyGarbled},
			{nil, 120, "x", true, exitKey, whyGarbled}, // the ignored key starts the time again
			{nil, 130, "f6", false, functionKey, ""},
			{nil, 260, "up", false, entryKey, ""},
		}},
		{"a delay", []step{
			{func(g *gate) { g.delay(at(0)) }, 0, "up", false, entryKey, whyDelayed},
			{nil, 1, "x", true, exitKey, ""},
			{nil, 60, "enter", false, confirmKey, whyDelayed},
			{nil, 100, "right", false, entryKey, whyDelayed},
			{nil, 300, "up", false, entryKey, ""},
		}},
		{"letters that arrive together", []step{
			{nil, 0, "f", true, plainKey, ""},
			{nil, 0, "r", true, entryKey, whyTogether},
			{nil, 1, "x", true, exitKey, whyTogether},
			{nil, 1, "1", true, plainKey, whyTogether},
			{nil, 1, "up", false, entryKey, whyTogether},
			{nil, 2, "enter", false, confirmKey, whyTogether},
			{nil, 60, "x", true, exitKey, ""},
		}},
		{"a repeated letter is not a paste", []step{
			{nil, 0, "x", true, exitKey, ""},
			{nil, 0, "x", true, exitKey, ""},
			{nil, 0, "x", true, exitKey, ""},
			{nil, 0, "x", true, exitKey, ""},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := newGate(typical)
			for _, s := range tt.steps {
				if s.do != nil {
					s.do(g)
				}
				g.arrive(s.key, s.text, at(s.millis))
				if got := g.distrust(s.kind, at(s.millis)); got != s.want {
					t.Errorf("%s at %d: %q, want %q", s.key, s.millis, got, s.want)
				}
				g.handled(at(s.millis))
			}
		})
	}
}

// onACoarseClock is the time that Windows tells: it moves in steps of up to 15.6 ms.
func onACoarseClock(now time.Time) time.Time { return now.Truncate(15625 * time.Microsecond) }

// A console that does not mark pasted text sends it as keys. An x in it must not close
// a position because the clock has just moved on. Keys pressed one by one still count.
func TestTextAsKeysOnACoarseClock(t *testing.T) {
	for _, test := range []struct {
		name    string
		apart   time.Duration
		refused bool
	}{
		{"pasted", 700 * time.Microsecond, true},
		{"pressed quickly by hand", 45 * ms, false},
	} {
		for phase := range 16 { // of the clock, when the first key arrives
			g, now := newGate(typical), at(phase)
			for i, name := range strings.Split("sell 2 x and 5 x or x", "") {
				g.arrive(name, true, onACoarseClock(now))
				why := g.distrust(exitKey, onACoarseClock(now))
				if i >= 2 && (why != "") != test.refused {
					t.Fatalf("%s, phase %d: key %d (%s) gives %q", test.name, phase, i, name, why)
				}
				g.handled(onACoarseClock(now.Add(200 * time.Microsecond)))
				now = now.Add(test.apart)
			}
		}
	}
}

// A slow screen must not make keys that arrive together look separate.
func TestTogetherIsMeasuredFromWhenTheLastKeyWasHandled(t *testing.T) {
	g := newGate(typical)
	g.arrive("a", true, at(0))
	g.handled(at(40))
	g.arrive("r", true, at(41))
	if got := g.distrust(entryKey, at(41)); got != whyTogether {
		t.Errorf("got %q", got)
	}
}

func TestLettersRightAfterAPressDropIt(t *testing.T) {
	g := newGate(typical)
	g.arrive("r", true, at(0))
	ticket, _ := g.press("r", engine.CloseAll{}, at(0))
	if n := g.arrive("e", true, at(1)); n != 1 {
		t.Errorf("%d presses dropped, want the r", n)
	}
	if command, _ := g.settle("r", ticket, at(10)); command != nil {
		t.Error("the first letter of a pasted word must not act")
	}
}

func TestMeasureAHeldKey(t *testing.T) {
	t.Run("held for two seconds", func(t *testing.T) {
		var m measurement
		for _, millis := range hold(0, 500, 33, 2100) {
			m.press(at(millis))
		}
		timing, done := m.result(at(2100))
		if !done || timing.Delay != 500*ms || timing.Gap != 33*ms || !timing.MeasuredAt.Equal(at(2100)) {
			t.Errorf("got %+v, %v", timing, done)
		}
	})
	t.Run("the longest gap counts, since a repeat may be late", func(t *testing.T) {
		var m measurement
		for _, millis := range []int{0, 500, 530, 560, 640, 670, 700, 2050} {
			m.press(at(millis))
		}
		m.press(at(2080))
		if timing, _ := m.result(at(2080)); timing.Gap != 1350*ms {
			t.Errorf("gap = %v", timing.Gap)
		}
	})
	t.Run("let go too early", func(t *testing.T) {
		var m measurement
		for _, millis := range hold(0, 500, 33, 900) {
			m.press(at(millis))
		}
		if _, done := m.result(at(900)); done {
			t.Error("done after 0.9 seconds")
		}
		if m.gaveUp(at(1500)) || !m.gaveUp(at(4000)) {
			t.Error("the trader let go: say so and start again")
		}
	})
	t.Run("never repeats", func(t *testing.T) {
		var m measurement
		m.press(at(0))
		if m.gaveUp(at(2000)) || !m.gaveUp(at(3500)) {
			t.Error("a key can take up to two seconds to repeat, and not much longer")
		}
	})
	t.Run("not started", func(t *testing.T) {
		var m measurement
		if _, done := m.result(at(0)); done || m.gaveUp(at(9000)) {
			t.Error("nothing was pressed yet")
		}
	})
}
