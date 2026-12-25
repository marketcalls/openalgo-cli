//go:build darwin || linux

// Package ptytest opens pseudo-terminals, so that tests can run a full-screen
// program the way a terminal does.
package ptytest

import (
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"golang.org/x/sys/unix"
)

// Terminal is the side of a pseudo-terminal that a terminal window holds. It
// keeps everything the program writes.
type Terminal struct {
	// Program is the side the program reads and writes.
	Program *os.File

	t      *testing.T
	window *os.File
	stop   atomic.Bool
	mu     sync.Mutex
	text   strings.Builder
}

// Open makes a terminal of a size, and closes it at the end of the test.
func Open(t *testing.T, width, height uint16) *Terminal {
	t.Helper()
	window, program := openPair(t)
	term := &Terminal{Program: program, t: t, window: window}
	// The side of the program stays open until nothing uses it: a screen that was
	// given up can still be working with it when the test has ended.
	t.Cleanup(term.Close)
	if err := unix.IoctlSetWinsize(int(window.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Col: width, Row: height}); err != nil {
		t.Fatal(err)
	}
	return term
}

// Read starts to take what the program writes. Until then the program finds a
// terminal that takes no output.
func (x *Terminal) Read() {
	go func() {
		buf := make([]byte, 32<<10)
		for {
			n, err := x.window.Read(buf)
			x.mu.Lock()
			x.text.Write(buf[:n])
			x.mu.Unlock()
			if err != nil || x.stop.Load() {
				return
			}
		}
	}()
}

// Stall stops reading, like a remote connection that has dropped without a word. The
// program can go on writing until what lies between is full.
func (x *Terminal) Stall() { x.stop.Store(true) }

// Type sends keys.
func (x *Terminal) Type(keys string) {
	x.t.Helper()
	if _, err := io.WriteString(x.window, keys); err != nil {
		x.t.Fatal(err)
	}
}

// Output is everything the program has written, with its control sequences.
func (x *Terminal) Output() string {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.text.String()
}

// WaitFor waits until the program has written a text, not counting control
// sequences.
func (x *Terminal) WaitFor(text string) {
	x.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if strings.Contains(ansi.Strip(x.Output()), text) {
			return
		}
	}
	x.t.Fatalf("the program did not write %q but %q", text, ansi.Strip(x.Output()))
}

// Raw reports whether the terminal hands over each key at once and unseen, as a
// full-screen program wants it. A shell needs the opposite.
func (x *Terminal) Raw() bool {
	x.t.Helper()
	settings, err := unix.IoctlGetTermios(int(x.Program.Fd()), getSettings)
	if err != nil {
		x.t.Fatal(err)
	}
	return settings.Lflag&(unix.ICANON|unix.ECHO) == 0
}

// Close closes the window, like someone who clicks it away.
func (x *Terminal) Close() { _ = x.window.Close() }
