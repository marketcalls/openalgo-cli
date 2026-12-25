package terminal

import (
	"strings"
	"testing"
	"time"
)

// at is a moment so many milliseconds after an arbitrary start.
func at(ms int) time.Time { return time.Unix(1_000_000, 0).Add(time.Duration(ms) * time.Millisecond) }

// key lets one key press arrive, as the shell does it, and answers whether a
// careful action would wait.
type gateStep struct {
	at      int
	key     string
	repeat  bool
	release bool
	paste   int // 1 starts a paste, 2 ends it
	garbled bool
	delay   bool // the program was blocked until now
	settle  bool // the pause of the waiting press is over
	want    string
}

const (
	stepWaits = "waits" // it is run after a pause
	stepRuns  = "runs"
	stepGone  = "gone" // nothing waits any more
)

// play runs the steps. Every key press is judged as a careful one.
func play(t *testing.T, g *gate, steps []gateStep) (ran int) {
	t.Helper()
	ticket := 0
	for i, s := range steps {
		now, got := at(s.at), ""
		switch {
		case s.release:
			g.release(s.key)
		case s.paste == 1:
			g.pasteStart(now)
		case s.paste == 2:
			g.pasteEnd()
		case s.garbled:
			g.garbled(now)
		case s.delay:
			g.delay(now)
		case s.settle:
			got = stepGone
			if run, why := g.settle(ticket, now); run != nil {
				run()
				got = stepRuns
			} else if why != "" {
				got = why
			}
		default:
			g.arrive(s.key, now)
			n, _, why := g.careful(s.key, s.repeat, now, func() { ran++ })
			got = why
			if n > 0 {
				ticket, got = n, stepWaits
			}
			g.handled(now.Add(3 * time.Millisecond))
		}
		if got != s.want {
			t.Errorf("step %d (%+v): %q, want %q", i, s, got, s.want)
		}
	}
	return ran
}

func TestCarefulPresses(t *testing.T) {
	held := func(from, to, gap int, want string) (steps []gateStep) {
		for ms := from; ms <= to; ms += gap {
			steps = append(steps, gateStep{at: ms, key: "enter", want: want})
		}
		return steps
	}
	for _, test := range []struct {
		name    string
		reports bool
		steps   []gateStep
		ran     int
	}{
		{"one press after a long silence", false, []gateStep{
			{at: 0, key: "enter", want: stepWaits}, {at: 25, settle: true, want: stepRuns}, {at: 60, settle: true, want: stepGone},
		}, 1},
		{"a second press soon after the first may be the first repeat of a held key", false, []gateStep{
			{at: 0, key: "enter", want: stepWaits},
			{at: 25, settle: true, want: stepRuns},
			{at: 700, key: "enter", want: whySoon},
			{at: 950, settle: true, want: stepGone},
			{at: 2600, key: "enter", want: whySoon}, // counted from the press before, not from the first
			{at: 4700, key: "enter", want: stepWaits},
			{at: 4725, settle: true, want: stepRuns},
		}, 2},
		{"a held key", false, append([]gateStep{
			{at: 0, key: "enter", want: stepWaits},
			{at: 25, settle: true, want: stepRuns},
		}, held(500, 1500, 33, whySoon)...), 1},
		{"slow repeats", false, append([]gateStep{
			{at: 0, key: "enter", want: stepWaits},
			{at: 25, settle: true, want: stepRuns},
		}, held(1000, 9000, 1800, whySoon)...), 1},
		{"after a held key was let go it counts again", false, []gateStep{
			{at: 0, key: "enter", want: stepWaits},
			{at: 30, key: "enter", want: whyHeld},
			{at: 60, key: "enter", want: whyHeld},
			{at: 2100, key: "enter", want: stepWaits},
			{at: 2125, settle: true, want: stepRuns},
		}, 1},
		{"another key ends the repeats of the one before", false, []gateStep{
			{at: 0, key: "enter", want: stepWaits},
			{at: 25, settle: true, want: stepRuns},
			{at: 400, key: "y", want: stepWaits},
			{at: 700, key: "enter", want: stepWaits},
			{at: 950, settle: true, want: stepRuns},
		}, 2},
		{"the terminal says that it is a repeat", true, []gateStep{
			{at: 0, key: "enter", want: stepWaits}, {at: 25, settle: true, want: stepRuns}, {at: 500, key: "enter", repeat: true, want: whyHeld},
		}, 1},
		{"the terminal says that it was let go", true, []gateStep{
			{at: 0, key: "enter", want: stepWaits},
			{at: 25, settle: true, want: stepRuns},
			{at: 90, key: "enter", release: true},
			{at: 400, key: "enter", want: stepWaits},
			{at: 425, settle: true, want: stepRuns},
		}, 2},
		{"the terminal did not say that it was let go", true, []gateStep{
			{at: 0, key: "enter", want: stepWaits},
			{at: 25, settle: true, want: stepRuns},
			{at: 400, key: "enter", want: whyHeld},
			{at: 2500, key: "enter", want: stepWaits},
		}, 1},
		{"inside a paste", false, []gateStep{
			{at: 0, paste: 1}, {at: 5, key: "enter", want: whyPaste}, {at: 10, paste: 2}, {at: 3000, key: "enter", want: stepWaits},
		}, 0},
		{"a paste that begins while it waits", false, []gateStep{
			{at: 0, key: "enter", want: stepWaits}, {at: 10, paste: 1}, {at: 25, settle: true, want: whyPaste},
		}, 0},
		{"the end of text that was pasted as keys", false, []gateStep{
			{at: 0, key: "a", want: stepWaits}, {at: 5, key: "enter", want: whyTogether},
		}, 0},
		{"another key right behind it", false, []gateStep{
			{at: 0, key: "enter", want: stepWaits}, {at: 8, key: "x", want: whyTogether}, {at: 25, settle: true, want: stepGone},
		}, 0},
		{"two keys one after the other by hand", false, []gateStep{
			{at: 0, key: "down", want: stepWaits}, {at: 60, key: "enter", want: stepWaits}, {at: 85, settle: true, want: stepRuns},
		}, 1},
		{"after a sequence nobody could read", false, []gateStep{
			{at: 0, garbled: true}, {at: 20, key: "enter", want: whyGarbled}, {at: 2100, key: "enter", want: stepWaits},
		}, 0},
		{"pressed while the program was blocked", false, []gateStep{
			{at: 0, delay: true}, {at: 1, key: "enter", want: whyDelayed}, {at: 2100, key: "enter", want: stepWaits}, {at: 2125, settle: true, want: stepRuns},
		}, 1},
		{"blocked while it waits", false, []gateStep{
			{at: 0, key: "enter", want: stepWaits}, {at: 900, delay: true}, {at: 901, settle: true, want: whyDelayed},
		}, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			g := newGate()
			g.reports = test.reports
			if ran := play(t, g, test.steps); ran != test.ran {
				t.Errorf("ran %d times, want %d", ran, test.ran)
			}
		})
	}
}

// A console that does not mark pasted text sends it as keys, and the clock of Windows
// moves in steps of up to 15.6 ms. An action in the text must not run because the clock
// has just moved on. Keys pressed one by one still count.
func TestTextAsKeysOnACoarseClock(t *testing.T) {
	clock := func(now time.Time) time.Time { return now.Truncate(15625 * time.Microsecond) }
	for _, test := range []struct {
		name    string
		apart   time.Duration
		refused bool
	}{
		{"pasted", 700 * time.Microsecond, true},
		{"pressed quickly by hand", 45 * time.Millisecond, false},
	} {
		for phase := range 16 { // of the clock, when the first key arrives
			g, now := newGate(), at(phase)
			for i, name := range strings.Split("abcdefghijklmnopqrstuvwxyz", "") {
				g.arrive(name, clock(now))
				why := g.plain(name, false, clock(now))
				if i >= 2 && (why != "") != test.refused {
					t.Fatalf("%s, phase %d: key %d gives %q", test.name, phase, i, why)
				}
				g.handled(clock(now.Add(200 * time.Microsecond)))
				now = now.Add(test.apart)
			}
		}
	}
}

// However a terminal repeats a held key, holding it runs a careful action at most
// once. When the first press opens the review, that is not at all.
func TestHoldingNeverRunsTwice(t *testing.T) {
	for _, delay := range []int{150, 250, 375, 500, 1000, 1800} {
		for _, gap := range []int{15, 30, 50, 90, 120, 200, 240, 300, 450, 900, 1800} {
			g, ran, ticket, due := newGate(), 0, 0, 0
			settle := func(until int) {
				if ticket > 0 && due <= until {
					if run, _ := g.settle(ticket, at(due)); run != nil {
						run()
					}
					ticket = 0
				}
			}
			for ms := 0; ms < 12_000; {
				settle(ms)
				g.arrive("enter", at(ms))
				if ms == 0 {
					_ = g.plain("enter", false, at(ms)) // it opens the review
				} else if n, wait, _ := g.careful("enter", false, at(ms), func() { ran++ }); n > 0 {
					ticket, due = n, ms+int(wait.Milliseconds())
				}
				g.handled(at(ms).Add(2 * time.Millisecond))
				if ms == 0 {
					ms = delay
				} else {
					ms += gap
				}
			}
			settle(20_000)
			if ran > 0 {
				t.Errorf("held with a delay of %d ms and a gap of %d ms it ran %d times", delay, gap, ran)
			}
		}
	}
}

func TestPlainPresses(t *testing.T) {
	g := newGate()
	press := func(ms int, name string, repeat bool) string {
		g.arrive(name, at(ms))
		why := g.plain(name, repeat, at(ms))
		g.handled(at(ms + 2))
		return why
	}
	for i, step := range []struct {
		ms     int
		key    string
		repeat bool
		want   string
	}{
		{0, "x", false, ""},
		{400, "x", false, ""},
		{430, "x", false, whyHeld},
		{460, "x", false, whyHeld},
		{900, "x", false, ""},
		{2000, "x", true, whyHeld},
		{3000, "down", false, ""},
		{3030, "down", false, ""},
		{3040, "down", true, ""}, // moving goes on
		{4000, "a", false, ""},
		{4004, "b", false, ""},
		{4008, "x", false, whyTogether}, // text that arrives as keys
		{5000, "x", false, ""},
	} {
		if got := press(step.ms, step.key, step.repeat); got != step.want {
			t.Errorf("step %d (%s at %d): %q, want %q", i, step.key, step.ms, got, step.want)
		}
	}
	g.garbled(at(6000))
	if got := press(6050, "x", false); got != whyGarbled {
		t.Errorf("after a broken sequence: %q", got)
	}
	g.pasteStart(at(7000))
	if got := press(7050, "x", false); got != whyPaste {
		t.Errorf("inside a paste: %q", got)
	}
}
