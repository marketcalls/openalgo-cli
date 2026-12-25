package terminal

import (
	"bytes"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/vt"
	"golang.org/x/term"
)

// How long the screen gets to close by itself, and then by force. The terminal
// library waits for a terminal that does not take output, for ever.
const (
	closeGrace = 2 * time.Second
	killGrace  = time.Second
)

// Run shows the terminal and returns when the trader quits or wants the scalper, when
// Config.Done is closed, or when the window is gone, which is ErrClosed. Whatever
// happens, it gives the terminal back as it was. A panic of a panel is written in its
// pane, and everything else goes on.
func Run(cfg Config) (Leaving, error) {
	m, err := newShell(cfg, Specs(), time.Now())
	if err != nil {
		return Leaving{}, err
	}
	defer m.close()
	saved := saveTerminal(cfg.Input, cfg.Output)
	keys := &keyboard{File: cfg.Input}
	m.pasteCut = func() bool { return keys.cut.Swap(false) }
	// Signals belong to the caller, who closes Done.
	options := []tea.ProgramOption{
		tea.WithInput(keys), tea.WithOutput(cfg.Output), tea.WithEnvironment(cfg.Env), tea.WithoutSignalHandler(), tea.WithFPS(30),
	}
	if cfg.NoColor {
		options = append(options, tea.WithColorProfile(colorprofile.Ascii))
	}
	p := tea.NewProgram(m, options...)
	keys.lost = func(err error) {
		m.log.Error("the keyboard is gone", "error", err)
		p.Send(inputMsg{})
	}

	ended := make(chan error, 1)
	go func() {
		_, err := p.Run()
		ended <- err
	}()
	err = waitFor(p, cfg.Done, ended, func() { saved.restore(m.recolored.Load()) })
	if m.wheelArrows.Load() {
		saved.write(wheelArrowsOn)
	}
	switch {
	case m.lost.Load(), err != nil && keys.gone.Load():
		return Leaving{}, ErrClosed
	case err != nil:
		return Leaving{}, fmt.Errorf("the screen failed: %w", err)
	}
	if left := m.left.Load(); left != nil {
		return *left, nil
	}
	return Leaving{}, nil
}

// waitFor returns when the screen has closed. After done it does not wait for ever:
// force then gives the terminal back, because the library cannot while it waits for
// a terminal that takes no output.
func waitFor(p interface{ Kill() }, done <-chan struct{}, ended <-chan error, force func()) error {
	select {
	case err := <-ended:
		return err
	case <-done:
	}
	select {
	case err := <-ended:
		return err
	case <-time.After(closeGrace):
	}
	go p.Kill()
	select {
	case <-ended:
	case <-time.After(killGrace):
		force()
	}
	return nil // the caller has ended it, so nothing went wrong
}

// keyboard is the terminal's input. It makes up for two things that would leave a
// screen that no key can close: the library says nothing when the input ends, and when
// the end of a paste gets lost it takes every later key for a part of the paste.
type keyboard struct {
	*os.File
	lost func(error)
	gone atomic.Bool
	// cut is set when a paste without an end was ended here. Its text is not whole.
	cut atomic.Bool

	pasting bool
	tail    []byte    // the end of what was read, which can hold a part of a mark
	readAt  time.Time // when something was last read
	rest    []byte    // what did not fit into the last answer
}

const (
	pasteStarts = "\x1b[200~"
	pasteEnds   = "\x1b[201~"
	// pasteSilence is how long nothing may have come before ctrl+c or esc ends a paste.
	// Inside a paste these come together with the text around them, if at all.
	pasteSilence = time.Second
)

// endsPaste matches ctrl+c and esc in all the ways in which terminals send them.
var endsPaste = regexp.MustCompile(`^(\x03|\x1b|\x1b\[99(:\d*)*;(5|69|133|197)(:1)?(;[\d:]*)?u|\x1b\[27(;\d*(:1)?(;[\d:]*)?)?u|\x1b\[27;5;99~|\x1b\[27;\d+;27~)$`)

func (k *keyboard) Read(p []byte) (int, error) {
	if len(k.rest) > 0 {
		n := copy(p, k.rest)
		k.rest = k.rest[n:]
		return n, nil
	}
	n, err := k.File.Read(p)
	if err != nil && !k.gone.Swap(true) {
		go k.lost(err)
	}
	now := time.Now()
	quiet := now.Sub(k.readAt)
	if n > 0 {
		k.readAt = now
	}
	if k.pasting && quiet >= pasteSilence && endsPaste.Match(p[:n]) {
		k.cut.Store(true)
		k.pasting, k.tail = false, nil
		text := append([]byte(pasteEnds), p[:n]...)
		n = copy(p, text)
		k.rest = text[n:]
		return n, err //nolint:wrapcheck // the library compares it with io.EOF
	}
	k.follow(p[:n])
	return n, err //nolint:wrapcheck // the library compares it with io.EOF
}

// follow finds out whether a paste is open after this input.
func (k *keyboard) follow(input []byte) {
	text := append(k.tail, input...)
	start, end := bytes.LastIndex(text, []byte(pasteStarts)), bytes.LastIndex(text, []byte(pasteEnds))
	if start != end { // one of them is there
		k.pasting = start > end
	}
	k.tail = bytes.Clone(text[max(len(text)-len(pasteEnds)+1, 0):])
}

// savedTerminal is how the terminal was before the screen opened.
type savedTerminal struct {
	files  []*os.File
	states []*term.State
	output *os.File
}

func saveTerminal(input, output *os.File) savedTerminal {
	saved := savedTerminal{output: output}
	for _, f := range []*os.File{input, output} {
		if state, err := term.GetState(int(f.Fd())); err == nil {
			saved.files, saved.states = append(saved.files, f), append(saved.states, state)
		}
	}
	return saved
}

// leaveScreen undoes everything the screen turned on: the mouse, pastes with a mark,
// key reports, the hidden cursor and the second page.
var leaveScreen = strings.Join([]string{
	ansi.ResetModeMouseButtonEvent, ansi.ResetModeMouseAnyEvent, ansi.ResetModeMouseExtSgr,
	ansi.ResetModeBracketedPaste, ansi.ResetModeSynchronizedOutput, ansi.PopKittyKeyboard(1), ansi.ResetModifyOtherKeys,
	ansi.ResetStyle, ansi.SetModeTextCursorEnable, ansi.ResetModeAltScreenSaveCursor,
}, "")

// ownColors gives the terminal its own text and ground back. It is not a part of
// leaveScreen: where no theme has changed them, somebody else may have.
const ownColors = ansi.ResetForegroundColor + ansi.ResetBackgroundColor

// restore gives the terminal back by force. The settings of the device come first,
// since writing to a terminal that takes no output does not return.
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
