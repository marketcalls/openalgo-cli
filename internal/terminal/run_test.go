//go:build darwin || linux

package terminal

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/tui/ptytest"
	"golang.org/x/term"
)

// running is Run on a pseudo-terminal, with a made-up account.
type running struct {
	*ptytest.Terminal
	t     *testing.T
	done  chan struct{}
	ended chan error
}

func start(t *testing.T) *running { return startIn(t, ThemeStandard) }

func startIn(t *testing.T, theme string) *running {
	t.Helper()
	f := sampleFrame(120, 40, false)
	f.Prefs.Theme = theme
	f.Now, f.Tickets.Reports[0].State = time.Now(), ticket.Accepted
	host := newFakeHost(f)
	r := &running{ptytest.Open(t, 120, 40), t, make(chan struct{}), make(chan error, 1)}
	go func() {
		_, err := Run(Config{
			Desk: host.Desk(), Tickets: host.Tickets(), Alerts: host.Alerts(), Prefs: host.Prefs(), Log: slog.New(slog.DiscardHandler),
			Env: []string{"TERM=xterm-256color", "LANG=en_US.UTF-8"}, Input: r.Program, Output: r.Program, Done: r.done,
		})
		r.ended <- err
	}()
	return r
}

func (r *running) end() error {
	r.t.Helper()
	select {
	case err := <-r.ended:
		return err
	case <-time.After(10 * time.Second):
		r.t.Fatal("Run does not return")
		return nil
	}
}

func TestRun(t *testing.T) {
	r := start(t)
	r.Read()
	r.WaitFor("Watchlist")
	if !r.Raw() {
		t.Error("keys are not read one by one")
	}
	r.Type("?")
	r.WaitFor("Sort by name")
	r.Type("\x1b")
	time.Sleep(400 * time.Millisecond) // so that Esc and q are not taken for one key
	r.Type("q")
	if err := r.end(); err != nil {
		t.Errorf("q ends it with %v", err)
	}
	if r.Raw() {
		t.Error("the terminal was not given back")
	}
	if out := r.Output(); strings.LastIndex(out, "\x1b[?1049l") < strings.LastIndex(out, "\x1b[?1049h") {
		t.Error("the full screen was not left")
	}
}

// The end of a paste can get lost on the way. The library then takes every key for a
// part of it, for ever.
func TestAPasteWithoutAnEnd(t *testing.T) {
	r := start(t)
	r.Read()
	r.WaitFor("Watchlist")
	r.Type("/")
	r.WaitFor("Find a symbol")
	r.Type("\x1b[200~unfinished")
	r.WaitFor("has no end")
	r.Type("q") // is taken for a part of it
	time.Sleep(pasteSilence + 200*time.Millisecond)
	r.Type("\x1b")
	r.WaitFor("nothing was pasted")
	r.Type("\x1b")
	time.Sleep(400 * time.Millisecond)
	r.Type("\x1b[200~unfinished")
	time.Sleep(pasteSilence + 200*time.Millisecond)
	r.Type("\x03")
	if err := r.end(); err != nil {
		t.Errorf("ctrl+c ends it with %v", err)
	}
}

// Windows gives the keys to the library without our help, so there only the end of
// another paste ends this one.
func TestAnotherPasteEndsAPaste(t *testing.T) {
	r := start(t)
	r.Read()
	r.WaitFor("Watchlist")
	r.Type("\x1b[200~unfinished")
	r.WaitFor("Paste again")
	r.Type("\x1b[200~again\x1b[201~")
	time.Sleep(400 * time.Millisecond)
	r.Type("q")
	if err := r.end(); err != nil {
		t.Errorf("q ends it with %v", err)
	}
}

func TestKeyboardEndsAPaste(t *testing.T) {
	const first, last = "\x1b[200~", "\x1b[201~"
	for _, test := range []struct {
		name string
		sent []string // each a moment after the one before, or pasteSilence later with a leading "|"
		want string
		cut  bool
	}{
		{"keys as ever", []string{"q", "|\x03", "\x1b"}, "q\x03\x1b", false},
		{"a whole paste", []string{first + "ab\x03c" + last, "|\x03"}, first + "ab\x03c" + last + "\x03", false},
		{"marks in two parts", []string{first[:3], first[3:] + "ab" + last[:4], last[4:], "|\x03"}, first + "ab" + last + "\x03", false},
		{"a slow paste", []string{first + "ab", "|cd", "|" + last}, first + "abcd" + last, false},
		{"a key in the middle of a burst", []string{first + "ab", "\x03", "cd" + last}, first + "ab\x03cd" + last, false},
		{"ctrl+c after an unfinished one", []string{first + "ab", "|\x03"}, first + "ab" + last + "\x03", true},
		{"esc after an unfinished one", []string{first + "ab", "|x", "|\x1b", "q"}, first + "abx" + last + "\x1bq", true},
		{"reported as a sequence", []string{first + "ab", "|\x1b[99;5u"}, first + "ab" + last + "\x1b[99;5u", true},
		{"esc reported as a sequence", []string{first + "ab", "|\x1b[27u"}, first + "ab" + last + "\x1b[27u", true},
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

func TestRunEndsWithDone(t *testing.T) {
	r := start(t)
	r.Read()
	r.WaitFor("Watchlist")
	close(r.done)
	if err := r.end(); err != nil {
		t.Errorf("ended with %v", err)
	}
	if r.Raw() {
		t.Error("the terminal was not given back")
	}
}

// However the program ends, the terminal has its own colors again.
func TestTheGroundComesBack(t *testing.T) {
	const set, back = "\x1b]11;#080f24\x07", "\x1b]111\x07"
	for name, end := range map[string]func(r *running){
		"q":        func(r *running) { r.Type("q") },
		"ctrl+c":   func(r *running) { r.Type("\x03") },
		"a signal": func(r *running) { close(r.done) },
		"while looking at a theme": func(r *running) {
			r.Type("T")
			r.WaitFor("in use")
			r.Type("plum")
			r.WaitFor("dark purple ground")
			time.Sleep(200 * time.Millisecond)
			r.Type("\x03")
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := startIn(t, prefs.ThemeMidnight)
			r.Read()
			r.WaitFor("Watchlist")
			if strings.Contains(r.Output(), set) {
				t.Error("the ground was set before the terminal has named its own")
			}
			r.Type("\x1b]11;rgb:ffff/ffff/ffff\x07")
			for deadline := time.Now().Add(5 * time.Second); !strings.Contains(strings.ToLower(r.Output()), set); time.Sleep(5 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("the ground was not set: %q", r.Output())
				}
			}
			time.Sleep(200 * time.Millisecond)
			end(r)
			if err := r.end(); err != nil {
				t.Errorf("ended with %v", err)
			}
			out := r.Output()
			for _, colors := range []struct{ set, back string }{{"\x1b]11;#", back}, {"\x1b]10;#", "\x1b]110\x07"}} {
				if last := strings.LastIndex(out, colors.back); last < strings.LastIndex(out, colors.set) {
					t.Errorf("%q does not follow the last %q", colors.back, colors.set)
				}
			}
		})
	}
}

// A theme without a ground leaves the colors of the terminal alone, also at the end:
// somebody may have set them for this window only.
func TestTheGroundIsLeftAlone(t *testing.T) {
	r := start(t)
	r.Read()
	r.WaitFor("Watchlist")
	r.Type("\x1b]11;rgb:1010/1010/1010\x07")
	time.Sleep(200 * time.Millisecond)
	r.Type("q")
	if err := r.end(); err != nil {
		t.Errorf("ended with %v", err)
	}
	for _, colors := range []string{"\x1b]11;#", "\x1b]10;#", "\x1b]110", "\x1b]111"} {
		if strings.Contains(r.Output(), colors) {
			t.Errorf("the program wrote %q", colors)
		}
	}
}

// When the library cannot close the screen, Run does it by force.
func TestForceGivesTheColorsBack(t *testing.T) {
	for _, recolored := range []bool{true, false} {
		x := ptytest.Open(t, 120, 40)
		x.Read()
		saveTerminal(x.Program, x.Program).restore(recolored)
		for deadline := time.Now().Add(5 * time.Second); !strings.Contains(x.Output(), ansi.ResetModeAltScreenSaveCursor) && time.Now().Before(deadline); {
			time.Sleep(5 * time.Millisecond)
		}
		if got := strings.Contains(x.Output(), "\x1b]110\x07\x1b]111\x07"); got != recolored {
			t.Errorf("recolored %t: it writes %q", recolored, x.Output())
		}
	}
}

func TestRunWithoutAWindow(t *testing.T) {
	r := start(t)
	r.Read()
	r.WaitFor("Watchlist")
	r.Close()
	if err := r.end(); !errors.Is(err, ErrClosed) {
		t.Errorf("ended with %v", err)
	}
}

// A terminal that takes no output, such as one that was stopped with ctrl+s, must
// not keep the program from ending. Run itself is not used here: it would leave the
// library behind, still waiting for the terminal, as it does in the real program.
func TestRestoreOfAStalledTerminal(t *testing.T) {
	x := ptytest.Open(t, 120, 40) // nobody reads what is written
	saved := saveTerminal(x.Program, x.Program)
	if _, err := term.MakeRaw(int(x.Program.Fd())); err != nil {
		t.Fatal(err)
	}
	if !x.Raw() {
		t.Fatal("the terminal is not raw, so this proves nothing")
	}
	stuck := make(chan struct{})
	go func() {
		defer close(stuck)
		_, _ = x.Program.WriteString(strings.Repeat("x", 1<<20))
	}()
	time.Sleep(50 * time.Millisecond)
	select {
	case <-stuck:
		t.Fatal("the terminal takes everything, so this proves nothing")
	default:
	}
	restored := make(chan struct{})
	go func() { defer close(restored); saved.restore(true) }()
	select {
	case <-restored:
	case <-time.After(killGrace + 5*time.Second):
		t.Fatal("it waits for the terminal")
	}
	if x.Raw() {
		t.Error("the terminal was not given back")
	}
}

func TestWaitFor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		done, ended, forced := make(chan struct{}), make(chan error, 1), false
		began := time.Now()
		result := make(chan error)
		go func() {
			result <- waitFor(killer{func() { ended <- errors.New("killed") }}, done, ended, func() { forced = true })
		}()
		time.Sleep(time.Minute)
		close(done)
		if err := <-result; err != nil || forced || time.Since(began) != time.Minute+closeGrace {
			t.Errorf("a screen that only Kill ends: %v, forced %t, after %v", err, forced, time.Since(began))
		}

		began = time.Now()
		if err := waitFor(killer{func() {}}, done, make(chan error), func() { forced = true }); err != nil || !forced || time.Since(began) != closeGrace+killGrace {
			t.Errorf("a screen that nothing ends: %v, forced %t, after %v", err, forced, time.Since(began))
		}
	})
}

type killer struct{ kill func() }

func (k killer) Kill() { k.kill() }
