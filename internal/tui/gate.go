package tui

import (
	"runtime"
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
)

// The times that decide whether a key press counts. They follow "Keyboard
// safety" in the design.
const (
	// settleTime is how long a press waits for company before it acts. A mouse
	// wheel or a trackpad that sends arrows sends several, a few milliseconds
	// apart, and so does a paste. Nobody presses one key twice in this time.
	settleTime = 25 * time.Millisecond
	// burstTime is the pause that shows that two keys were pressed one by one. The
	// clock of Windows moves in steps of up to 15.6 ms. A shorter pause than that would
	// be no pause: text that arrives as keys would look like single presses whenever
	// the clock moves.
	burstTime = 18 * time.Millisecond
	// minSilence and minGap are the least a measured terminal is given. The keyboard
	// can be set to repeat more slowly after the measurement, and a connection can
	// hold a repeat back.
	minSilence = time.Second
	minGap     = 300 * time.Millisecond
	// evenly is how much the gaps between repeats of a held key can differ. The clock
	// of Windows adds one of its steps.
	evenly        = 10 * time.Millisecond
	evenlyWindows = 20 * time.Millisecond
	// A hand can keep an even beat for a while, so evenGaps of them only drop the
	// press, and sureGaps of them mean a held key.
	evenGaps = 3
	sureGaps = 5
	// Repeats that a busy computer delays by a few milliseconds are seldom that even.
	// longGaps within loosely more mean a held key too. A hand hardly keeps that up.
	longGaps = 8
	loosely  = 20 * time.Millisecond
	// slowestRepeat is more than a key that is held can take to come again.
	slowestRepeat = 2500 * time.Millisecond
	// unmeasuredEvery is how often a key may act when nothing is known about how
	// the terminal repeats it.
	unmeasuredEvery = 2 * time.Second
	unmeasuredGap   = minGap
	// exitEvery is how often an exit key acts on the same position.
	exitEvery = 500 * time.Millisecond
	// garbledTime is how long keys are ignored after a sequence that could not be
	// read, since the rest of it arrives as letters and digits.
	garbledTime = 100 * time.Millisecond
	// delayLimit is how long the program may be blocked before keys that waited
	// are too old, and delaySilence the pause that shows a new press.
	delayLimit   = 250 * time.Millisecond
	delaySilence = 100 * time.Millisecond
)

// Why a press is ignored, in words for the trader.
const (
	whyHeld     = "too fast or held"
	whyPaste    = "text was pasted"
	whyGarbled  = "the terminal sent something unreadable, press again"
	whyDelayed  = "input was delayed, press again"
	whyTogether = "several keys arrived together, press again"
)

// kind is what a key can do, which decides how much is asked of a press.
type kind uint8

const (
	plainKey    kind = iota // changes something on screen
	entryKey                // may open a position
	exitKey                 // a letter that closes one
	functionKey             // a function key that closes or cancels: no text contains it
	confirmKey              // Enter
)

// ruling is what to do with a press.
type ruling uint8

const (
	ignore ruling = iota
	act
	wait // ask settle later
)

// gate decides whether a key press is one deliberate press. It knows the time
// only from its callers, and nothing about orders: it hands back the command it
// was given, or does not.
type gate struct {
	// reports is true when the terminal reports repeats and releases.
	reports bool
	// timing is zero while a held key was never measured in this terminal. misfit is
	// true when it was, and a key has repeated in another way since.
	timing store.KeyTiming
	misfit bool
	evenly time.Duration // how much the gaps of a held key can differ on this system
	keys   map[string]*keyState
	ticket int

	pasteSince time.Time
	garbledAt  time.Time
	delayed    bool
	lastKey    time.Time

	// lastText is the newest key that types something, and textDone when the
	// screen was done with it. company is true when the current key arrived
	// together with another one, and run counts the others before it.
	lastText string
	sawText  bool
	textDone time.Time
	company  bool
	run      int
}

type keyState struct {
	last    time.Time // the newest press, whether it counted or not
	sent    time.Time // the newest one that acted
	down    bool      // no release since the last press; known only with reports
	held    bool      // ignored until it was silent
	target  market.Key
	waiting *waiting
	gaps    []time.Duration // between the presses since it was last silent for long
}

// waiting is a press that has not acted yet.
type waiting struct {
	ticket  int
	command engine.Command
	target  market.Key
	settled bool
	more    time.Duration // how much longer to wait once settled
}

func newGate(timing store.KeyTiming) *gate {
	g := &gate{timing: timing, evenly: evenly, keys: map[string]*keyState{}}
	if runtime.GOOS == "windows" {
		g.evenly = evenlyWindows
	}
	return g
}

func (g *gate) measured() bool { return g.timing.Gap > 0 }

// setReports says whether the terminal reports repeats and releases.
func (g *gate) setReports(on bool) {
	g.reports = on
	for _, k := range g.keys {
		k.down = false
	}
}

func (g *gate) key(name string) *keyState {
	if g.keys[name] == nil {
		g.keys[name] = &keyState{}
	}
	return g.keys[name]
}

// arrive takes note of any key press, before it is judged. text is true for a
// key that types something. It returns how many waiting presses it dropped,
// because this key shows that they were not presses.
func (g *gate) arrive(name string, text bool, now time.Time) (dropped int) {
	if g.delayed && now.Sub(g.lastKey) >= delaySilence {
		g.delayed = false
	}
	g.lastKey = now

	together := g.lastText != "" && now.Sub(g.textDone) < burstTime
	switch {
	case !together:
		g.company, g.run = false, 0
	case name != g.lastText:
		g.company, g.run = true, g.run+1
	}
	if text {
		g.lastText, g.sawText = name, true
	} else if !g.company {
		return 0 // two arrows at once are two presses
	}
	for other, k := range g.keys {
		if other != name && k.waiting != nil && !k.waiting.settled {
			k.waiting, g.company = nil, true
			dropped++
		}
	}
	return dropped
}

// handled says the screen is done with the last key and ready for the next.
func (g *gate) handled(now time.Time) {
	if g.sawText {
		g.textDone, g.sawText = now, false
	}
}

func (g *gate) pasteStart(now time.Time) { g.pasteSince = now }
func (g *gate) pasteEnd()                { g.pasteSince = time.Time{} }
func (g *gate) pasting() bool            { return !g.pasteSince.IsZero() }

// garbled takes note of a sequence nobody could read.
func (g *gate) garbled(now time.Time) { g.garbledAt = now }

// delay takes note that the program was blocked. Keys pressed meanwhile arrive
// now, with nothing to show that they are old.
func (g *gate) delay(now time.Time) { g.delayed, g.lastKey = true, now }

// distrust returns why the key that just arrived cannot be a press the trader
// means now, or "".
func (g *gate) distrust(k kind, now time.Time) string {
	switch {
	case k == functionKey:
		return ""
	case g.pasting():
		return whyPaste
	case now.Sub(g.garbledAt) < garbledTime:
		g.garbledAt = now
		return whyGarbled
	case g.delayed && (k == entryKey || k == confirmKey):
		return whyDelayed
	case g.company && k != exitKey, g.run >= 2:
		return whyTogether
	}
	return ""
}

// seen records a press that is not judged here, such as an arrow that only
// moves the strike. Holding it over a change of what it does must not trade.
func (g *gate) seen(name string, now time.Time) {
	k := g.key(name)
	k.last, k.down = now, true
}

// repeated reports whether a key that should act once per press came again
// within a time, and takes note of it.
func (g *gate) repeated(name string, within time.Duration, now time.Time) bool {
	since := now.Sub(g.key(name).last)
	g.seen(name, now)
	return since < within
}

func (g *gate) release(name string) { g.key(name).down = false }

// silence is how long a key must have been silent to be a new press for sure,
// and gap how long to wait for a repeat otherwise.
func (g *gate) silence() time.Duration { return max(g.timing.Delay*3/2, g.gap(), minSilence) }
func (g *gate) gap() time.Duration     { return max(g.timing.Gap*3/2, minGap) }

// rhythm takes note of the time since the last press of a key.
func (k *keyState) rhythm(since, silence time.Duration) {
	if since >= silence {
		k.gaps = k.gaps[:0]
		return
	}
	k.gaps = append(k.gaps, since)
}

// repeats reports whether a key comes again and again as evenly as one that is held,
// although the gaps are longer than those of a held key should be.
func (k *keyState) repeats(count int, gap, evenly time.Duration) bool {
	n := len(k.gaps)
	if n < count {
		return false
	}
	last := k.gaps[n-count:]
	shortest, longest := slices.Min(last), slices.Max(last)
	return shortest > gap && longest-shortest <= evenly
}

// even judges a press that comes at an even beat: whether it is dropped. When the beat
// goes on, the key is held and the measurement is wrong.
func (g *gate) even(k *keyState, gap time.Duration) bool {
	if k.repeats(sureGaps, gap, g.evenly) || k.repeats(longGaps, gap, g.evenly+loosely) {
		k.held = true
		g.distrustTiming()
		return true
	}
	return k.repeats(evenGaps, gap, g.evenly)
}

// distrustTiming forgets a measurement that a held key does not follow.
func (g *gate) distrustTiming() {
	if g.measured() {
		g.timing, g.misfit = store.KeyTiming{}, true
	}
}

// press judges a press of a key that may send an order. With a ticket above
// zero, call settle after settleTime. Otherwise it is ignored, and dropped is
// how many presses that was: an earlier one that was still waiting counts too.
func (g *gate) press(name string, command engine.Command, now time.Time) (ticket, dropped int) {
	k := g.key(name)
	since := now.Sub(k.last)
	k.last = now
	k.rhythm(since, max(g.silence(), slowestRepeat)) // held, it can also come after a silence
	if k.waiting != nil {
		k.waiting, k.held = nil, true
		return 0, 2
	}
	if !g.reports && g.even(k, g.gap()) {
		return 0, 1
	}

	var more time.Duration
	switch {
	case g.reports:
		if k.down && since < minSilence {
			return 0, 1
		}
		k.down = true
	case !g.measured():
		if since < minSilence || now.Sub(k.sent) < unmeasuredEvery {
			return 0, 1
		}
	case since >= g.silence():
		k.held = false
	case k.held:
		return 0, 1
	default:
		more = g.gap() - settleTime
	}
	return g.hold(k, command, market.Key{}, more), 0
}

// exit judges a press of a key that closes something. The first press always
// acts at once. target is what it closes: a held key must not go on to the next
// position when the first one is closed.
func (g *gate) exit(name string, target market.Key, command engine.Command, now time.Time) (r ruling, ticket, dropped int) {
	k := g.key(name)
	since, down := now.Sub(k.last), k.down
	k.last, k.down = now, true
	if k.waiting != nil {
		k.waiting, k.held = nil, true
		return ignore, 0, 2
	}

	silence, gap := g.silence(), g.gap()
	if !g.measured() {
		silence, gap = unmeasuredEvery, unmeasuredGap
	}
	k.rhythm(since, silence)
	switch {
	case target == k.target && !k.sent.IsZero():
		if now.Sub(k.sent) < exitEvery {
			return ignore, 0, 1
		}
	case since >= silence, g.reports && !down:
		k.held = false
	case k.held, g.reports:
		return ignore, 0, 1
	case g.even(k, gap):
		return ignore, 0, 1
	default:
		return wait, g.hold(k, command, target, gap-settleTime), 0
	}
	k.sent, k.target = now, target
	return act, 0, 0
}

func (g *gate) hold(k *keyState, command engine.Command, target market.Key, more time.Duration) int {
	g.ticket++
	k.waiting = &waiting{ticket: g.ticket, command: command, target: target, more: more}
	return g.ticket
}

// settle returns the command of a press that has waited long enough. When again
// is above zero, ask once more after that time. Both are zero when the press was
// dropped meanwhile.
func (g *gate) settle(name string, ticket int, now time.Time) (command engine.Command, again time.Duration) {
	k := g.key(name)
	w := k.waiting
	if w == nil || w.ticket != ticket {
		return nil, 0
	}
	if !w.settled && w.more > 0 {
		w.settled = true
		return nil, w.more
	}
	k.waiting, k.sent, k.target = nil, now, w.target
	return w.command, 0
}

// cancel drops every press that has not acted yet and returns how many.
func (g *gate) cancel() (dropped int) {
	for _, k := range g.keys {
		if k.waiting != nil {
			k.waiting = nil
			dropped++
		}
	}
	return dropped
}

// How long a held key is watched, and how long a silence means it was let go. A
// key can take almost two seconds to repeat for the first time.
const (
	measureTime    = 2 * time.Second
	measureRepeats = 5
	noRepeatTime   = slowestRepeat
	letGoTime      = time.Second
)

// measurement watches a held key once, to learn how this terminal repeats it.
type measurement struct {
	first, last time.Time
	delay, gap  time.Duration
	repeats     int
}

func (m *measurement) press(now time.Time) {
	switch {
	case m.first.IsZero():
		m.first = now
	case m.repeats == 0:
		m.delay = now.Sub(m.first)
		m.repeats = 1
	default:
		m.gap = max(m.gap, now.Sub(m.last))
		m.repeats++
	}
	m.last = now
}

// result returns the timing once the key was held long enough. It is the longest
// gap that counts: taking a late repeat for a press is the error to avoid.
func (m *measurement) result(now time.Time) (timing store.KeyTiming, done bool) {
	if m.repeats < measureRepeats || now.Sub(m.first) < measureTime {
		return store.KeyTiming{}, false
	}
	return store.KeyTiming{Delay: m.delay, Gap: m.gap, MeasuredAt: now}, true
}

// gaveUp reports whether the key was let go before the measurement was done.
func (m *measurement) gaveUp(now time.Time) bool {
	limit := letGoTime
	if m.repeats == 0 {
		limit = noRepeatTime
	}
	return !m.first.IsZero() && now.Sub(m.last) > limit
}
