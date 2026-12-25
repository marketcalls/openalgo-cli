// Package tui is the screen and the keyboard of the scalping terminal.
//
// It holds no trading rules. It draws the newest engine.Snapshot and turns key
// presses into engine commands. What it does decide is whether a key press was
// one deliberate press: a held key, a paste, a mouse wheel or a broken sequence
// must never become an order. Those rules are in gate.go, and the design has them
// under "Keyboard safety".
//
// Nothing here does network or slow work in Update, and the engine never waits
// for this package. A stalled terminal can therefore stop the screen, but not
// the stops.
package tui

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/vt"
	"golang.org/x/term"
)

// ErrClosed means that the trader closed the screen without the engine, or that
// the terminal is gone. The program must then end. After any other error the
// engine can go on without a screen.
var ErrClosed = errors.New("the screen was closed")

// ErrNoAnswer comes together with ErrClosed when the terminal is still there, and the
// trader has left because the engine did not answer.
var ErrNoAnswer = errors.New("the engine did not answer, so the terminal was closed without it; check your positions and orders at your broker")

// KeyTimings keeps how each terminal repeats a held key. store.Store is one.
type KeyTimings interface {
	KeyTiming(terminal string) (timing store.KeyTiming, ok bool)
	SaveKeyTiming(terminal string, timing store.KeyTiming) error
}

// Config is what the screen works with.
type Config struct {
	Engine  engine.Engine
	Timings KeyTimings
	// OpenChart opens the web chart of an instrument in the browser.
	OpenChart func(market.Ref) error
	Log       *slog.Logger
	// HideChart starts without a chart.
	HideChart bool
	NoColor   bool
	// Prefs are the settings of openalgo tui. The theme in use and the user's own themes
	// come from there. SaveTheme, when set, writes another choice into them. It may wait
	// for the disk.
	Prefs     prefs.Prefs
	SaveTheme func(name string) error
	// FromTerminal is set when the trading terminal has opened the scalper: q then goes
	// back to it. LastKey is the key that has ended the terminal, which can still be held.
	FromTerminal bool
	LastKey      string
	// Env is the environment, for the name and the abilities of the terminal.
	Env []string
	// Input and Output are the terminal.
	Input  *os.File
	Output *os.File
}

// How long the screen gets to close by itself, and then by force. The terminal
// library waits for a terminal that does not take output, for ever.
const (
	closeGrace = 2 * time.Second
	killGrace  = time.Second
)

// Leaving says how the screen was left.
type Leaving struct {
	// Everything is true when the trader pressed Ctrl+C and not q. It matters when the
	// scalper was opened from the trading terminal, which then stays closed.
	Everything bool
	// Key was pressed last, so it can still be held down.
	Key string
}

// Run shows the screen until the engine has ended, and gives the terminal back
// the way it was. The engine must be running.
func Run(cfg Config) (Leaving, error) {
	saved := saveTerminal(cfg.Input, cfg.Output)
	m := newModel(cfg)
	keys := &keyboard{File: cfg.Input}
	p := newProgram(m, cfg, tea.WithInput(keys), tea.WithOutput(cfg.Output))
	keys.lost = func(err error) { p.Send(inputMsg{err}) }

	ended := make(chan error, 1)
	go func() {
		_, err := p.Run()
		ended <- err
	}()
	err := m.wait(p, ended, func() { saved.restore(m.recolored.Load()) })
	if m.wheelArrows.Load() {
		saved.write(wheelArrowsOn)
	}
	m.finishWriting()
	if err != nil && keys.gone.Load() && !errors.Is(err, ErrClosed) {
		err = fmt.Errorf("%w: %w", ErrClosed, err)
	}
	return *m.leaving.Load(), err
}

// newProgram sets up the terminal library. Signals belong to the engine.
func newProgram(m *model, cfg Config, options ...tea.ProgramOption) *tea.Program {
	options = append(options, tea.WithoutSignalHandler(), tea.WithEnvironment(cfg.Env), tea.WithFPS(30))
	if cfg.NoColor {
		options = append(options, tea.WithColorProfile(colorprofile.Ascii))
	}
	return tea.NewProgram(m, options...)
}

// wait returns when the screen has closed. force gives the terminal back when
// the library cannot, because it waits for a terminal that takes no output.
func (m *model) wait(p interface{ Kill() }, ended <-chan error, force func()) error {
	var err error
	select {
	case err = <-ended:
	case <-m.engine.Done():
		select {
		case err = <-ended:
		case <-time.After(closeGrace):
			go p.Kill()
			select {
			case <-ended:
			case <-time.After(killGrace):
				force()
			}
			return nil // the engine had ended, so nothing went wrong
		}
	}
	if err != nil {
		return fmt.Errorf("the screen failed: %w", err)
	}
	if m.err != nil {
		return fmt.Errorf("%w: %w", ErrClosed, m.err)
	}
	return nil
}

// keyboard is the terminal's input. The library says nothing when it ends, which
// would leave a screen that no key can close.
type keyboard struct {
	*os.File
	lost func(error)
	gone atomic.Bool
}

func (k *keyboard) Read(p []byte) (int, error) {
	n, err := k.File.Read(p)
	if err != nil && !k.gone.Swap(true) {
		go k.lost(err)
	}
	return n, err //nolint:wrapcheck // the library compares it with io.EOF
}

// savedTerminal is how the terminal was before the screen opened.
type savedTerminal struct {
	files  []*os.File
	states []*term.State
	output *os.File
}

func saveTerminal(files ...*os.File) savedTerminal {
	saved := savedTerminal{output: files[len(files)-1]}
	for _, f := range files {
		if state, err := term.GetState(int(f.Fd())); err == nil {
			saved.files = append(saved.files, f)
			saved.states = append(saved.states, state)
		}
	}
	return saved
}

// leaveScreen undoes everything the screen turned on: the mouse, focus reports,
// pastes with a mark, key reports, the hidden cursor and the second page.
var leaveScreen = strings.Join([]string{
	ansi.ResetModeMouseButtonEvent, ansi.ResetModeMouseAnyEvent, ansi.ResetModeMouseExtSgr,
	ansi.ResetModeFocusEvent, ansi.ResetModeBracketedPaste,
	ansi.ResetModeSynchronizedOutput, ansi.PopKittyKeyboard(1), ansi.ResetModifyOtherKeys,
	ansi.ResetStyle, ansi.SetModeTextCursorEnable, ansi.ResetModeAltScreenSaveCursor,
}, "")

// ownColors gives the terminal its own text and background back. It is not a part of
// leaveScreen: where no theme has changed them, somebody else may have.
const ownColors = ansi.ResetForegroundColor + ansi.ResetBackgroundColor

// restore gives the terminal back by force. The settings of the device come
// first, since writing to a terminal that takes no output does not return.
func (s savedTerminal) restore(recolored bool) {
	for i, f := range s.files {
		_ = term.Restore(int(f.Fd()), s.states[i])
	}
	text := leaveScreen
	if recolored {
		text = ownColors + text
	}
	s.write(text)
}

// write writes to the terminal, but does not wait long for it.
func (s savedTerminal) write(text string) {
	written := make(chan struct{})
	go func() {
		defer close(written)
		_ = vt.Write(s.output, text)
	}()
	select {
	case <-written:
	case <-time.After(killGrace):
	}
}
