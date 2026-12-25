// Package handover keeps a key that was pressed for one full-screen program from
// working in the next one.
//
// The trading terminal and the scalper run one after the other in the same process and
// window. A key that is held down while they change keeps coming, and the program that
// has just opened cannot know that by itself: to it the first repeat looks like a press.
//
// The package only judges presses. It does no I/O and knows nothing about what a key
// does.
package handover

import "time"

const (
	// early is how long no key counts after the change. It is longer than the usual time
	// after which a held key repeats for the first time, so that a key which was pressed
	// between the two programs shows itself.
	early = time.Second
	// letGo is the pause that ends a held key once its repeats have begun.
	letGo = 500 * time.Millisecond
	// longSilence is the pause that ends the key that closed the program before. It may
	// not have repeated yet, which takes up to 1.8 seconds.
	longSilence = 2 * time.Second
)

// Why a press is ignored, in words for the trader.
const (
	WhyEarly = "the screen has just changed, press again"
	WhyHeld  = "this key may still be held down from before, leave it alone for two seconds"
)

// Keys judges the presses of a program that follows another one. A nil Keys, which is
// what a program has that was started by itself, ignores nothing.
type Keys struct {
	began time.Time
	last  string
	// ignored is when each key that was not let go yet came last.
	ignored map[string]time.Time
	pressed map[string]bool // keys that have counted here
}

// After returns the Keys of a program that begins now. last is the key that ended the
// program before.
func After(last string, now time.Time) *Keys {
	return &Keys{began: now, last: last, ignored: map[string]time.Time{last: now}, pressed: map[string]bool{}}
}

// Ignore returns why a press must not count, or "". repeat is what the terminal says
// about it, and reports whether this terminal says such things at all.
func (k *Keys) Ignore(name string, repeat, reports bool, now time.Time) (why string) {
	if k == nil {
		return ""
	}
	before, ignored := k.ignored[name]
	silence := letGo
	if name == k.last {
		silence = longSilence
	}
	switch {
	case now.Sub(k.began) < early:
		why = WhyEarly
	case reports && !repeat:
	case ignored && now.Sub(before) < silence, repeat && !k.pressed[name]:
		why = WhyHeld
	}
	if why != "" {
		k.ignored[name] = now
		return why
	}
	delete(k.ignored, name)
	k.pressed[name] = true
	return ""
}
