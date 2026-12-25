package terminal

import "time"

// The times that decide whether a key press counts. They follow "Keyboard safety"
// in the design of the scalper.
const (
	// settleTime is how long a careful press waits for company. Text that arrives as
	// keys comes a few milliseconds apart.
	settleTime = 25 * time.Millisecond
	// holdGap is how long it waits instead when the key was pressed not long ago. A
	// held key usually comes again within this time.
	holdGap = 250 * time.Millisecond
	// longSilence is a pause after which a key was certainly let go. The first
	// repeat of a held key takes less, and so does every one after it: the slowest
	// setting of a common system is 1.8 seconds for both.
	longSilence = 2 * time.Second
	// letGo is the pause that ends a held key once its repeats have begun.
	letGo = 500 * time.Millisecond
	// burstTime is the pause that shows that two keys were pressed one by one. The
	// clock of Windows moves in steps of up to 15.6 ms. A shorter pause than that would
	// be no pause: text that arrives as keys would look like single presses whenever
	// the clock moves.
	burstTime = 18 * time.Millisecond
	// onceTime is how soon a letter may do its work again.
	onceTime = 150 * time.Millisecond
	// garbledTime is how long keys are ignored after a sequence that could not be
	// read, since the rest of it arrives as letters and digits.
	garbledTime = 100 * time.Millisecond
	// delayLimit is how long the program may be blocked before the keys that waited
	// are too old, and delaySilence the pause that shows a new press.
	delayLimit   = 250 * time.Millisecond
	delaySilence = 100 * time.Millisecond
)

// Why a press is ignored, in words for the trader.
const (
	whyHeld     = "the key is held or was pressed too fast, let go and press again"
	whySoon     = "this key may still be held down, leave it alone for two seconds and press it again"
	whyPaste    = "text was pasted, which presses no keys here"
	whyGarbled  = "the terminal sent something unreadable, press again"
	whyDelayed  = "input was delayed, press again"
	whyTogether = "several keys arrived together, press again"
)

// gate decides whether a key press is one deliberate press. It knows the time only
// from its callers and nothing about what a key does.
type gate struct {
	// reports is true when the terminal reports repeats and releases.
	reports bool
	keys    map[string]*keyState

	waiting *waitingPress
	ticket  int

	pasting   bool
	garbledAt time.Time
	delayed   bool

	lastKey time.Time // when the newest key arrived
	done    time.Time // when the screen was done with it
	busy    bool      // it is not done with it yet
	last    string
	run     int // how many other keys arrived together with the newest one, before it
}

type keyState struct {
	last   time.Time // the press before the newest
	newest time.Time
	down   bool // no release since the newest press; known only with reports
	was    bool // down, when the newest press arrived
	again  bool // no other key was pressed between the last two presses
	held   bool
}

// waitingPress is a careful press that has not run yet.
type waitingPress struct {
	ticket int
	key    string
	run    func()
}

func newGate() *gate { return &gate{keys: map[string]*keyState{}} }

func (g *gate) key(name string) *keyState {
	if g.keys[name] == nil {
		g.keys[name] = &keyState{}
	}
	return g.keys[name]
}

// arrive takes note of a key press before anything judges it.
func (g *gate) arrive(name string, now time.Time) {
	if g.delayed && now.Sub(g.lastKey) >= delaySilence {
		g.delayed = false
	}
	switch {
	case now.Sub(g.done) >= burstTime:
		g.run = 0
	case name != g.last:
		g.run++
	}
	k := g.key(name)
	k.last, k.newest = k.newest, now
	k.was, k.down = k.down, true
	k.again = g.last == name
	g.last, g.lastKey, g.busy = name, now, true
}

// handled says that the screen is ready for the next message. It matters only after a
// key: what is drawn between two keys, such as the clock, does not bring them closer.
func (g *gate) handled(now time.Time) {
	if g.busy {
		g.done, g.busy = now, false
	}
}

func (g *gate) release(name string) { g.key(name).down = false }

func (g *gate) pasteStart(now time.Time) { g.pasting, g.garbledAt = true, now }
func (g *gate) pasteEnd()                { g.pasting = false }

// unfinished reports whether a paste takes so long that its end was lost.
func (g *gate) unfinished(now time.Time) bool { return g.pasting && now.Sub(g.garbledAt) > longSilence }

// garbled takes note of a sequence nobody could read.
func (g *gate) garbled(now time.Time) { g.garbledAt = now }

// delay takes note that the program was blocked. Keys pressed meanwhile arrive now,
// with nothing to show that they are old.
func (g *gate) delay(now time.Time) { g.delayed, g.lastKey = true, now }

// suspicious returns why no key that arrives now can be believed, or "".
func (g *gate) suspicious(now time.Time) string {
	switch {
	case g.pasting:
		return whyPaste
	case now.Sub(g.garbledAt) < garbledTime:
		return whyGarbled
	}
	return ""
}

// moving are the keys that go on while they are held.
var moving = map[string]bool{
	"up": true, "down": true, "left": true, "right": true, "pgup": true, "pgdown": true, "home": true, "end": true,
	"shift+up": true, "shift+down": true, "+": true, "=": true, "-": true, "[": true, "]": true, "tab": true, "shift+tab": true,
}

// plain judges a press of an ordinary key, after arrive. It returns "" when the key
// may do its work.
func (g *gate) plain(name string, repeat bool, now time.Time) string {
	if why := g.suspicious(now); why != "" {
		return why
	}
	if g.run >= 2 {
		return whyTogether
	}
	if !moving[name] && (repeat || now.Sub(g.key(name).last) < onceTime) {
		return whyHeld
	}
	return ""
}

// careful judges a press that needs the trader's full intent, after arrive. With a
// ticket above zero, call settle with it after wait: only then it may run. Any other
// key and any paste in the meantime ends it.
//
// A terminal that does not report repeats sends the same for a key that is held and
// for one that is pressed twice, and nobody knows how slowly it repeats. The second
// press then counts only after longSilence, or when another key was pressed between
// them, since that ends the repeats of the first.
func (g *gate) careful(name string, repeat bool, now time.Time, run func()) (ticket int, wait time.Duration, why string) {
	waiting := g.waiting
	g.waiting = nil
	k := g.key(name)
	since := now.Sub(k.last)
	switch {
	case g.suspicious(now) != "":
		return 0, 0, g.suspicious(now)
	case g.delayed:
		return 0, 0, whyDelayed
	case waiting != nil && waiting.key == name:
		k.held = true
		return 0, 0, whyHeld
	case g.run > 0:
		return 0, 0, whyTogether
	case repeat, g.reports && k.was && since < longSilence, k.held && since < letGo:
		return 0, 0, whyHeld
	case !g.reports && k.again && since < longSilence:
		return 0, 0, whySoon
	}
	k.held = false
	wait = settleTime
	if !g.reports && since < longSilence {
		wait = holdGap
	}
	g.ticket++
	g.waiting = &waitingPress{ticket: g.ticket, key: name, run: run}
	return g.ticket, wait, ""
}

// drop ends a careful press that still waits, and returns its key.
func (g *gate) drop() (key string, dropped bool) {
	if g.waiting == nil {
		return "", false
	}
	key = g.waiting.key
	g.waiting = nil
	return key, true
}

// settle returns what a press that stayed alone may do now. Both are zero when the
// press was dropped meanwhile.
func (g *gate) settle(ticket int, now time.Time) (run func(), why string) {
	w := g.waiting
	if w == nil || w.ticket != ticket {
		return nil, ""
	}
	g.waiting = nil
	switch {
	case g.suspicious(now) != "":
		return nil, g.suspicious(now)
	case g.delayed:
		return nil, whyDelayed
	}
	return w.run, ""
}
