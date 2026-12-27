//go:build darwin || linux

package tui

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/tui/ptytest"
)

// run opens the screen in a real pseudo-terminal.
func run(t *testing.T, fake *fakeEngine) (*ptytest.Terminal, <-chan error) {
	t.Helper()
	return runIn(t, fake, prefs.ThemeStandard, nil)
}

// runIn does the same in a theme that was chosen before.
func runIn(t *testing.T, fake *fakeEngine, theme string, save func(string) error) (*ptytest.Terminal, <-chan error) {
	t.Helper()
	term := ptytest.Open(t, 100, 30)
	ended := make(chan error, 1)
	go func() {
		_, err := Run(Config{
			Engine: fake, Timings: &fakeTimings{timing: typical}, Log: slog.New(slog.DiscardHandler),
			Prefs: prefs.Prefs{Theme: theme}, SaveTheme: save,
			Env: []string{"TERM=xterm-256color", "COLORTERM=truecolor"}, Input: term.Program, Output: term.Program,
		})
		ended <- err
	}()
	return term, ended
}

func endOf(t *testing.T, ended <-chan error) error {
	t.Helper()
	select {
	case err := <-ended:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("the screen did not end")
		return nil
	}
}

// restored checks that everything that was turned on is off again. The last bytes
// can still be on their way when the program has ended.
func restored(t *testing.T, term *ptytest.Terminal) {
	t.Helper()
	if term.Raw() {
		t.Error("the terminal is still raw")
	}
	var on []string
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if on = stillOn(term.Output()); len(on) == 0 {
			return
		}
	}
	t.Errorf("still on: %q", on)
}

// stillOn lists what the output of a program has turned on and not off again.
func stillOn(output string) []string {
	var on []string
	last := func(name, turnsOn, turnsOff string) {
		if strings.LastIndex(output, turnsOn) > strings.LastIndex(output, turnsOff) {
			on = append(on, name)
		}
	}
	for mode, name := range map[string]string{"1049": "second page", "1002": "mouse", "1004": "focus", "2004": "paste"} {
		last(name, "\x1b[?"+mode+"h", "\x1b[?"+mode+"l")
	}
	last("a hidden cursor", "\x1b[?25l", "\x1b[?25h")
	last("the long form of keys", "\x1b[>27u", "\x1b[<1u")
	return on
}

func TestTerminalIsGivenBack(t *testing.T) {
	t.Run("after the engine", func(t *testing.T) {
		t.Parallel()
		fake := newFakeEngine(optionsScene())
		term, ended := run(t, fake)
		term.Read()
		term.WaitFor("KEYBOARD SCALPING ON")
		if !term.Raw() {
			t.Error("the terminal is not raw while the screen is open")
		}
		term.Type("\x1b[?1007;1$y") // the wheel sent arrows before
		term.Type("x")
		waitUntil(t, func() bool { return len(fake.commands()) == 1 })
		fake.finish()
		if err := endOf(t, ended); err != nil {
			t.Error(err)
		}
		waitUntil(t, func() bool { return strings.HasSuffix(term.Output(), wheelArrowsOn) })
		restored(t, term)
	})

	t.Run("without the engine", func(t *testing.T) {
		t.Parallel()
		fake := newFakeEngine(optionsScene())
		fake.set(func(f *fakeEngine) { f.stopped = true })
		term, ended := run(t, fake)
		term.Read()
		term.WaitFor("NOT WORKING")
		term.Type("q")
		term.WaitFor("LEAVE ANYWAY?")
		time.Sleep(enterGuard + 50*time.Millisecond)
		term.Type("\r")
		if err := endOf(t, ended); !errors.Is(err, ErrClosed) {
			t.Errorf("ended with %v", err)
		}
		restored(t, term)
	})

	// Nothing reads the output, so the library waits for ever.
	t.Run("a terminal that takes no output", func(t *testing.T) {
		t.Parallel()
		fake := newFakeEngine(optionsScene())
		term, ended := run(t, fake)
		time.Sleep(500 * time.Millisecond)
		fake.finish()
		if err := endOf(t, ended); err != nil {
			t.Error(err)
		}
		if term.Raw() {
			t.Error("the terminal is still raw")
		}
	})
}

// However the scalper ends, the terminal has its own colors again.
func TestTheGroundComesBack(t *testing.T) {
	const set, back = "\x1b]11;#080f24\x07", "\x1b]111\x07"
	for name, end := range map[string]func(*testing.T, *ptytest.Terminal, *fakeEngine){
		"the engine ends": func(_ *testing.T, _ *ptytest.Terminal, fake *fakeEngine) { fake.finish() },
		"ctrl+c": func(t *testing.T, term *ptytest.Terminal, fake *fakeEngine) {
			term.Type("\x03")
			waitUntil(t, func() bool { return slices.Contains(fake.commands(), engine.Command(engine.Quit{})) })
			fake.finish()
		},
		"while looking at a theme": func(t *testing.T, term *ptytest.Terminal, fake *fakeEngine) {
			term.Type("T")
			term.WaitFor("COLOR THEMES")
			time.Sleep(200 * time.Millisecond)
			term.Type(down)
			time.Sleep(200 * time.Millisecond)
			fake.finish()
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := newFakeEngine(offScene())
			term, ended := runIn(t, fake, prefs.ThemeMidnight, nil)
			term.Read()
			term.WaitFor("KEYBOARD SCALPING OFF")
			if strings.Contains(term.Output(), "\x1b]11;#") {
				t.Error("the background was set before the terminal has named its own")
			}
			term.Type("\x1b]11;rgb:ffff/ffff/ffff\x07")
			waitUntil(t, func() bool { return strings.Contains(strings.ToLower(term.Output()), set) })
			time.Sleep(200 * time.Millisecond)
			end(t, term, fake)
			if err := endOf(t, ended); err != nil {
				t.Errorf("ended with %v", err)
			}
			restored(t, term)
			out := term.Output()
			for _, colors := range []struct{ set, back string }{{"\x1b]11;#", back}, {"\x1b]10;#", "\x1b]110\x07"}} {
				if last := strings.LastIndex(out, colors.back); last < strings.LastIndex(out, colors.set) {
					t.Errorf("%q does not follow the last %q", colors.back, colors.set)
				}
			}
		})
	}
}

// A theme without a background leaves the colors of the terminal alone, also at the end:
// somebody may have set them for this window only.
func TestTheGroundIsLeftAlone(t *testing.T) {
	t.Parallel()
	fake := newFakeEngine(offScene())
	term, ended := run(t, fake)
	term.Read()
	term.WaitFor("KEYBOARD SCALPING OFF")
	term.Type("\x1b]11;rgb:1010/1010/1010\x07")
	time.Sleep(200 * time.Millisecond)
	fake.finish()
	if err := endOf(t, ended); err != nil {
		t.Error(err)
	}
	restored(t, term)
	for _, colors := range []string{"\x1b]11;#", "\x1b]10;#", "\x1b]110", "\x1b]111"} {
		if strings.Contains(term.Output(), colors) {
			t.Errorf("the program wrote %q", colors)
		}
	}
}

// When the library cannot close the screen, Run does it by force.
func TestForceGivesTheColorsBack(t *testing.T) {
	for _, recolored := range []bool{true, false} {
		term := ptytest.Open(t, 100, 30)
		term.Read()
		saveTerminal(term.Program, term.Program).restore(recolored)
		waitUntil(t, func() bool { return strings.Contains(term.Output(), ansi.ResetModeAltScreenSaveCursor) })
		if got := strings.Contains(term.Output(), "\x1b]110\x07\x1b]111\x07"); got != recolored {
			t.Errorf("recolored %t: it writes %q", recolored, term.Output())
		}
	}
}

// A choice made right before the end is on the disk when the program has ended, and a disk
// that does not answer does not hold the program.
func TestTheLastChoiceIsWritten(t *testing.T) {
	for name, takes := range map[string]time.Duration{"a slow disk": 800 * time.Millisecond, "a disk that hangs": time.Hour} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake, saved := newFakeEngine(offScene()), make(chan string, 1)
			begun := make(chan struct{})
			term, ended := runIn(t, fake, prefs.ThemeStandard, func(name string) error {
				close(begun)
				time.Sleep(takes)
				saved <- name
				return nil
			})
			term.Read()
			term.WaitFor("KEYBOARD SCALPING OFF")
			term.Type("T")
			term.WaitFor("COLOR THEMES")
			time.Sleep(enterGuard + 100*time.Millisecond)
			term.Type(down)
			time.Sleep(200 * time.Millisecond)
			term.Type("\r")
			<-begun
			fake.finish()
			if err := endOf(t, ended); err != nil {
				t.Error(err)
			}
			if done := len(saved) == 1; done != (takes < time.Second) {
				t.Errorf("the choice was written: %t", done)
			}
		})
	}
}

func TestLostKeyboard(t *testing.T) {
	t.Parallel()
	fake := newFakeEngine(optionsScene())
	term, ended := run(t, fake)
	term.Read()
	term.WaitFor("KEYBOARD SCALPING ON")
	term.Close()
	if err := endOf(t, ended); err == nil || !errors.Is(err, ErrClosed) {
		t.Errorf("ended with %v", err)
	}
}

// The end of a paste can get lost on the way. The library then takes every key for a
// part of it, for ever, while a position is open.
func TestAPasteWhoseEndIsLost(t *testing.T) {
	t.Parallel()
	fake := newFakeEngine(optionsScene())
	term, ended := run(t, fake)
	term.Read()
	term.WaitFor("KEYBOARD SCALPING ON")
	did := func(want ...string) {
		t.Helper()
		var got []string
		waitUntil(t, func() bool { return len(fake.commands()) >= len(want) })
		for _, c := range fake.commands() {
			got = append(got, words(c))
		}
		if !slices.Equal(got, want) {
			t.Fatalf("did %q, want %q", got, want)
		}
	}
	silence := func() { time.Sleep(pasteSilence + 200*time.Millisecond) }

	term.Type(pasteOn + "x\rq")
	term.WaitFor("A paste has not ended")
	term.Type("x") // is taken for a part of it
	silence()
	did()
	term.Type(esc)
	did("off trader")
	if said := fake.reports(); len(said) != 1 || !strings.Contains(said[0], "nothing was pasted") {
		t.Errorf("said %q", said)
	}
	silence()
	term.Type("x")
	did("off trader", "close NIFTY29DEC2624500CE")

	term.Type(pasteOn + "xh")
	silence()
	for range 3 {
		term.Type("\x03")
		time.Sleep(200 * time.Millisecond)
	}
	waitUntil(t, func() bool { return slices.Contains(fake.commands(), engine.Command(engine.Quit{})) })
	for _, c := range fake.commands()[2:] {
		if c != engine.Command(engine.Quit{}) {
			t.Errorf("the text of the paste did %q", words(c))
		}
	}
	fake.finish()
	if err := endOf(t, ended); err != nil {
		t.Error(err)
	}
}

func TestKeyboardEndsAPaste(t *testing.T) {
	const kittyCtrl, kittyCtrlC, kittyF6 = "\x1b[57442;5:1u", "\x1b[99;5:1u", "\x1b[17;1:1~"
	for _, test := range []struct {
		name string
		sent []string // each a moment after the one before, or pasteSilence later with a leading "|"
		want string
		cut  bool
	}{
		{"keys as ever", []string{"q", "|\x03", esc, "|" + f6}, "q\x03" + esc + f6, false},
		{"a whole paste", []string{pasteOn + "ab\x03c" + pasteOff, "|\x03"}, pasteOn + "ab\x03c" + pasteOff + "\x03", false},
		{"marks in two parts", []string{pasteOn[:3], pasteOn[3:] + "ab" + pasteOff[:4], pasteOff[4:], "|\x03"}, pasteOn + "ab" + pasteOff + "\x03", false},
		{"a slow paste", []string{pasteOn + "ab", "|cd", "|" + pasteOff}, pasteOn + "abcd" + pasteOff, false},
		{"a slow paste with keys in it", []string{pasteOn + "ab", "|xhr\r", "|" + up, "|" + pasteOff}, pasteOn + "abxhr\r" + up + pasteOff, false},
		{"a key in the middle of a burst", []string{pasteOn + "ab", "\x03", "cd" + pasteOff}, pasteOn + "ab\x03cd" + pasteOff, false},
		{"ctrl+c after an unfinished one", []string{pasteOn + "ab", "|\x03"}, pasteOn + "ab" + pasteOff + "\x03", true},
		{"esc after an unfinished one", []string{pasteOn + "ab", "|x", "|" + esc, "q"}, pasteOn + "abx" + pasteOff + esc + "q", true},
		{"f6 after an unfinished one", []string{pasteOn + "ab", "|" + f6}, pasteOn + "ab" + pasteOff + f6, true},
		{"reported as sequences", []string{pasteOn + "ab", xRelease, "|" + kittyCtrl, kittyCtrlC}, pasteOn + "ab" + xRelease + kittyCtrl + pasteOff + kittyCtrlC, true},
		{"reported together", []string{pasteOn + "ab", "|" + kittyCtrl + kittyCtrlC}, pasteOn + "ab" + pasteOff + kittyCtrl + kittyCtrlC, true},
		{"esc reported as a sequence", []string{pasteOn + "ab", "|" + escPress}, pasteOn + "ab" + pasteOff + escPress, true},
		{"f6 reported as a sequence", []string{pasteOn + "ab", "|" + kittyF6}, pasteOn + "ab" + pasteOff + kittyF6, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			in, out, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = in.Close() }()
			k := &keyboard{File: in, lost: func(error) {}}
			go func() {
				defer func() { _ = out.Close() }()
				for _, text := range test.sent {
					wait := 30 * time.Millisecond
					if after, late := strings.CutPrefix(text, "|"); late {
						text, wait = after, pasteSilence+50*time.Millisecond
					}
					time.Sleep(wait)
					_, _ = out.WriteString(text)
				}
			}()
			got, _ := io.ReadAll(k)
			if string(got) != test.want || k.cut.Load() != test.cut {
				t.Errorf("got %q, cut %t, want %q", got, k.cut.Load(), test.want)
			}
		})
	}
}

// Someone who presses the key again and again gets out as well.
func TestKeyboardEndsAPasteForAnImpatientHand(t *testing.T) {
	t.Parallel()
	in, out, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close() }()
	k := &keyboard{File: in, lost: func(error) {}}
	go func() {
		defer func() { _ = out.Close() }()
		_, _ = out.WriteString(pasteOn + "ab")
		for range 8 {
			time.Sleep(200 * time.Millisecond)
			_, _ = out.WriteString("\x03")
		}
	}()
	if got, _ := io.ReadAll(k); !strings.Contains(string(got), pasteOff+"\x03") {
		t.Errorf("the paste goes on: %q", got)
	}
}

func waitUntil(t *testing.T, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !done(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("it did not happen")
		}
	}
}
