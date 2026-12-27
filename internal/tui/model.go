package tui

import (
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/handover"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

const (
	// heartbeat keeps messages coming, so that a longer pause between two of them
	// means the program was blocked.
	heartbeat = 100 * time.Millisecond
	// staleAfter is the age at which a snapshot shows that the engine stopped.
	staleAfter = 3 * time.Second
	// enterGuard is how long Enter does nothing after something new opened.
	enterGuard = 300 * time.Millisecond
	// reportAfter is the pause after which ignored presses are counted up and
	// written to the messages.
	reportAfter = 400 * time.Millisecond
	// pasteLimit is how long a paste may take before the trader is told.
	pasteLimit = time.Second
	// answerTime is more than the engine needs to turn scalping on.
	answerTime = 2 * time.Second
	// localFor is how long a message of the screen itself stays.
	localFor = 10 * time.Second
)

// More reasons why a press is not sent.
const (
	whyOff      = "scalping is off, a turns it on"
	whyOpen     = "close this window first"
	whyAlarm    = "read the alarm first"
	whyQuestion = "answer the question first"
	whyNoChoice = "choose an answer with the arrows first"
	whySmall    = "the window is too small to trade"
	whyStale    = "the engine does not answer"
	whyCaps     = "keys are lower-case, is Caps Lock on?"
	whyModified = "keys with Shift, Ctrl or Alt send nothing"
	whyNoTarget = "no position is selected"
	whyEntryOn  = "scalping is on, press Esc first to change the entry orders"
	whyMoved    = "that position has ended and another one is selected, press again"

	// movedTime is how long a key about the selected position counts as meant for the
	// one before, when that one has ended by itself.
	movedTime = time.Second
	whyNoSuch = "there is no contract on that side"

	whyHeldEnter = "too fast or held, wait a moment and press it once"
)

// The names of the keys, as the terminal library spells them.
const (
	keyUp    = "up"
	keyDown  = "down"
	keyLeft  = "left"
	keyRight = "right"
	keyEnter = "enter"
	keyEsc   = "esc"
	keyTab   = "tab"
	keyBack  = "backspace"
	keyBackH = "ctrl+h" // the same key in some terminals
	keyPaste = "paste"  // no key: a window gets pasted text under this name
)

// Messages of the screen to itself.
type (
	changedMsg   struct{} // there is a new snapshot
	endedMsg     struct{} // the engine has ended
	heartbeatMsg struct{}
	settleMsg    struct { // a press has waited long enough
		key    string
		ticket int
	}
	searchMsg struct{ edit int } // typing has paused
	sayMsg    struct{ text string }
	inputMsg  struct{ err error } // the keyboard is gone
)

// model is the screen. It holds nothing about trading except the newest snapshot
// of the engine.
type model struct {
	engine   engine.Engine
	timings  KeyTimings
	terminal string // what this terminal calls itself
	// connection names the remote connection this terminal comes over, or is empty.
	connection string
	openChart  func(market.Ref) error
	log        *slog.Logger

	theme     theme
	themeName string      // the one that theme was made of, or "" to make it anew
	prefs     prefs.Prefs // the settings of openalgo tui, for the theme in use and the user's own
	saveTheme func(name string) error
	themesCut time.Time   // when something else closed the window with the themes
	writing   atomic.Bool // the choice of a theme is on its way to the disk
	recolored atomic.Bool // the terminal was given another background at some time

	dark, colors  bool
	groundKnown   bool // the terminal has named the color of its background
	profile       colorprofile.Profile
	ascii         bool // the terminal cannot draw lines and blocks
	width, height int

	snap    *engine.Snapshot
	now     time.Time // when the newest message arrived
	started time.Time
	ready   time.Time // when the last message was dealt with

	gate     *gate
	pasteCut func() bool // whether the end of the newest paste never came
	popup    popup
	skipped  bool // the trader did not want to measure the held key
	// allKeys asks the terminal to report letters the way it reports arrows.
	allKeys bool
	// turnedOn is when scalping was asked to turn on, until the engine has
	// answered. Esc and a lost focus must turn it off in that time as well.
	turnedOn time.Time
	moved    time.Time  // when another position was selected because the one before had ended by itself
	closing  market.Key // the selected position, when x is closing it
	closedAt time.Time  // when x was pressed for it, or a question about it answered

	// layer names what has the keyboard, and since when.
	layer      string
	layerSince time.Time
	// lastPress is the newest key, and enterLayer the layer the newest Enter was for.
	lastPress, enterLayer string

	seenAlarms map[alarmID]bool
	offered    bool   // the search was opened once because nothing was open
	choice     int    // the selected answer of the question on screen, or -1
	answered   uint64 // the newest question that was answered

	// wantChart is the trader's choice where there is room for a chart beside the
	// rest, and fullChart where there is not. toldChart is what the engine knows.
	wantChart, fullChart, toldChart bool

	refused refusal
	local   string // a message the engine did not take
	localAt time.Time
	// note is why the newest key did nothing, for whatever is on top.
	note              string
	noteAt, pressedAt time.Time

	// fromTerminal is Config.FromTerminal, and over ignores the keys that were pressed for
	// the trading terminal. leaving is how the screen would be left by the newest key.
	fromTerminal bool
	over         *handover.Keys
	everything   bool // the engine was asked to end with ctrl+c
	leaving      atomic.Pointer[Leaving]

	wheelArrows atomic.Bool // the terminal turned the wheel into arrows before we came
	failures    int         // panics caught
	err         error       // why the screen ended, when that was not the engine's doing
}

// refusal counts presses that were ignored for one reason.
type refusal struct {
	why   string
	key   string
	count int
	last  time.Time
}

func (r refusal) String() string {
	if r.count == 1 {
		return fmt.Sprintf("%s: %s ignored", r.why, keyLabel(r.key))
	}
	return fmt.Sprintf("%s: %d presses ignored", r.why, r.count)
}

// keyLabel is a key as it is written on the keyboard.
func keyLabel(name string) string {
	switch name {
	case keyUp, keyDown, keyLeft, keyRight, keyEnter, keyEsc, keyTab, "f6", "f7", "f8":
		return strings.ToUpper(name[:1]) + name[1:]
	case "":
		return "a key"
	}
	return name
}

// alarmID names an alarm the trader has seen. One that comes back is another.
type alarmID struct {
	kind  engine.AlarmKind
	key   market.Key
	since time.Time
}

func idOf(a engine.Alarm) alarmID { return alarmID{a.Kind, a.Key, a.Since.Round(0)} }

func newModel(cfg Config) *model {
	now := time.Now()
	terminal, connection := terminalName(cfg.Env), connectionName(cfg.Env)
	timing, _ := cfg.Timings.KeyTiming(terminal)
	if timing.Connection != connection {
		timing = store.KeyTiming{} // another computer, and another keyboard, may be at the other end
	}
	m := &model{
		engine: cfg.Engine, timings: cfg.Timings, terminal: terminal, connection: connection, openChart: cfg.OpenChart, log: cfg.Log,
		dark: true, colors: !cfg.NoColor, ascii: plainTerminal(cfg.Env), allKeys: true,
		snap: cfg.Engine.Snapshot(), now: now, started: now, ready: now,
		prefs: cfg.Prefs, saveTheme: cfg.SaveTheme,
		gate:       newGate(timing),
		seenAlarms: map[alarmID]bool{},
		wantChart:  !cfg.HideChart, toldChart: !cfg.HideChart,
	}
	if m.prefs.Theme == "" {
		m.prefs.Theme = prefs.ThemeStandard
	}
	m.applyTheme()
	m.leaving.Store(&Leaving{})
	if m.fromTerminal = cfg.FromTerminal; m.fromTerminal {
		m.over = handover.After(cfg.LastKey, now)
	}
	return m
}

// Mode 1007 makes a terminal turn the mouse wheel into arrow keys on a
// full-screen page. Ask how it was set, so that it can be put back, and turn it
// off.
const wheelMode = ansi.DECMode(1007)

var (
	wheelArrowsOff = ansi.RequestMode(wheelMode) + ansi.ResetMode(wheelMode)
	wheelArrowsOn  = ansi.SetMode(wheelMode)
)

func (m *model) Init() tea.Cmd {
	return tea.Batch(tea.Raw(wheelArrowsOff), tea.RequestBackgroundColor, beat(), m.waitForEngine)
}

func beat() tea.Cmd {
	return tea.Tick(heartbeat, func(time.Time) tea.Msg { return heartbeatMsg{} })
}

// waitForEngine runs outside the screen's own loop.
func (m *model) waitForEngine() tea.Msg {
	select {
	case <-m.engine.Done():
		return endedMsg{}
	case <-m.engine.Changed():
		return changedMsg{}
	}
}

// Update must never do anything slow. A panic in it must not end the program,
// because the stops end with it.
func (m *model) Update(msg tea.Msg) (_ tea.Model, cmd tea.Cmd) {
	// These two keep the screen going, so they do not depend on what follows.
	var next tea.Cmd
	switch msg.(type) {
	case heartbeatMsg:
		next = beat()
	case changedMsg:
		next = m.waitForEngine
	}
	defer func() {
		if r := recover(); r != nil {
			m.failed("a message", r)
			cmd = nil
		}
		cmd = tea.Batch(cmd, next)
	}()
	cmd = m.handle(msg, time.Now())
	return m, cmd
}

// failed deals with a panic of the screen: keys go off, the engine goes on.
func (m *model) failed(what string, reason any) {
	m.failures++
	m.log.Error("the screen failed on "+what, "reason", fmt.Sprint(reason), "stack", string(debug.Stack()))
	m.gate.cancel()
	m.popup = nil
	m.engine.Send(engine.TurnOff{Reason: engine.OffByTrader})
	m.engine.Send(engine.Report{Text: "The screen had a fault, so scalping was turned off. Stops keep running."})
}

// followSelection notices when the selected position has ended by itself, as by its
// stop, and another one has taken its place. When x closed it, the next x is meant
// for the next one.
func (m *model) followSelection(before market.Key) {
	selected := m.snap.Selected
	p, there := m.snap.Position(before)
	if before == selected {
		// It is still open and nothing is going on with it, so x has not closed it, as
		// when the trader was asked first and left it. Its stop can end it much later.
		if there && p.Busy == "" && m.now.Sub(m.closedAt) > movedTime {
			m.closing = market.Key{}
		}
		return
	}
	if !before.IsZero() && !selected.IsZero() && !there && before != m.closing {
		m.moved = m.now
	}
	m.closing = market.Key{}
}

// justMoved reports whether a key about the selected position can still be meant for
// the one that was selected before.
func (m *model) justMoved() bool { return !m.moved.IsZero() && m.now.Sub(m.moved) < movedTime }

func (m *model) handle(msg tea.Msg, now time.Time) tea.Cmd {
	// By the wall clock, so that a sleeping computer counts as well.
	if now.Sub(m.ready) > delayLimit || now.Round(0).Sub(m.ready.Round(0)) > delayLimit {
		m.gate.delay(now)
	}
	m.now = now
	before := m.snap.Selected
	m.snap = m.engine.Snapshot()
	m.followSelection(before)
	m.followSwitch()
	m.followThemes()
	m.updateLayer() // what this snapshot has just put on top was not read yet
	if m.snap.Activation.On || now.Sub(m.turnedOn) > answerTime {
		m.turnedOn = time.Time{}
	}

	var cmd tea.Cmd
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		cmd = tea.Batch(m.press(msg), m.measureAgain())
	case tea.KeyReleaseMsg:
		m.gate.release(msg.String())
	case tea.PasteStartMsg:
		m.gate.pasteStart(now)
	case tea.PasteEndMsg:
		m.gate.pasteEnd()
	case tea.PasteMsg:
		cmd = m.paste(msg.Content)
	case uv.UnknownEvent:
		m.garbled(string(msg))
	case uv.UnknownCsiEvent:
		m.garbled(string(msg))
	case uv.UnknownSs3Event:
		m.garbled(string(msg))
	case uv.UnknownOscEvent, uv.UnknownDcsEvent, uv.UnknownApcEvent, uv.UnknownPmEvent, uv.UnknownSosEvent:
		m.garbled("") // a reply of the terminal

	case settleMsg:
		cmd = m.settle(msg)
	case searchMsg:
		if box, ok := m.popup.(*searchBox); ok {
			box.paused(m, msg.edit)
		}
	case heartbeatMsg:
		m.beat()
	case changedMsg:
		m.dropClosedLayers()
	case sayMsg:
		m.say(msg.text)

	case tea.BlurMsg:
		m.lostFocus()
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		if m.tooSmall() && m.on() {
			m.turnOff(engine.OffByTrader)
			m.say("Scalping was turned off because the window is too small.")
		}
	case tea.KeyboardEnhancementsMsg:
		// Half of it is worse than nothing: without the text of a key, ? and +
		// cannot be told from / and = with Shift.
		m.allKeys = msg.SupportsEventTypes() && msg.SupportsAllKeysAsEscapeCodes() && msg.SupportsAssociatedText()
		m.gate.setReports(m.allKeys)
		if _, measuring := m.popup.(*measureKeys); measuring && m.gate.reports {
			m.popup = &turnOn{}
		}
	case tea.BackgroundColorMsg:
		m.dark, m.groundKnown = msg.IsDark(), msg.Color != nil
		m.themeName = ""
	case tea.ColorProfileMsg:
		m.profile = msg.Profile
		m.themeName = ""
	case themeSavedMsg:
		cmd = m.themeSaved(msg)
	case tea.ModeReportMsg:
		if msg.Mode == wheelMode {
			m.wheelArrows.Store(msg.Value.IsSet())
		}

	case inputMsg:
		m.err = fmt.Errorf("the keyboard is gone: %w", msg.err)
		return tea.Quit
	case endedMsg:
		return tea.Quit
	}
	m.updateLayer()
	m.updateChart()
	return cmd
}

// beat does what depends on time alone.
func (m *model) beat() {
	if m.refused.count > 0 && m.now.Sub(m.refused.last) >= reportAfter {
		m.report()
	}
	if p, ok := m.popup.(*measureKeys); ok {
		p.check(m)
	}
}

// ---------------------------------------------------------------------------
// Talking to the engine and to the trader
// ---------------------------------------------------------------------------

// send hands a command to the engine. One that is not taken is always reported.
func (m *model) send(command engine.Command) bool {
	if c, ok := command.(engine.ClosePosition); ok {
		m.closing, m.closedAt = c.Key, m.now
	}
	if m.engine.Send(command) {
		return true
	}
	m.sayLocal("NOT DONE, press again: the engine is busy or has ended.")
	return false
}

// say puts a line in the messages and the log.
func (m *model) say(text string) {
	m.note, m.noteAt = text, m.now
	if !m.engine.Send(engine.Report{Text: text}) {
		m.sayLocal(text)
	}
}

func (m *model) sayLocal(text string) {
	m.local, m.localAt = text, m.now
	m.note, m.noteAt = text, m.now
}

// news is why the newest key did nothing, or "". It is for the windows and pages that
// cover the messages. What the engine warned of since that key is news as well.
func (m *model) news() string {
	if m.note != "" && m.now.Sub(m.noteAt) < localFor {
		return m.note
	}
	if n := len(m.snap.Messages); n > 0 {
		last := m.snap.Messages[n-1]
		if last.Warning && !m.pressedAt.IsZero() && !last.At.Before(m.pressedAt) && m.now.Sub(last.At) < localFor {
			return last.Text
		}
	}
	return ""
}

// refuse takes note of presses that are not sent. The reason is on screen at
// once, and in the messages when the presses have stopped.
func (m *model) refuse(why, key string, count int) {
	if m.refused.count > 0 && m.refused.why != why {
		m.report()
	}
	m.refused.why, m.refused.key, m.refused.last = why, key, m.now
	m.refused.count += count
	m.note, m.noteAt = m.refused.String(), m.now
}

func (m *model) report() {
	note, at := m.note, m.noteAt
	m.say(m.refused.String())
	m.note, m.noteAt = note, at // it is no news, only a line in the messages
	m.refused = refusal{}
}

// garbled deals with a sequence nobody could read. When it starts like a key it
// may have been an order; the rest are replies of the terminal.
func (m *model) garbled(sequence string) {
	m.gate.garbled(m.now)
	if strings.HasPrefix(sequence, "\x1b[") || strings.HasPrefix(sequence, "\x1bO") {
		m.refuse(whyGarbled, "", 1)
	}
}

// stale reports whether the engine has stopped answering.
func (m *model) stale() bool {
	newest := m.snap.At
	if newest.Before(m.started) {
		newest = m.started
	}
	return m.now.Sub(newest) > staleAfter
}

// on reports whether scalping is on or may just be turning on.
func (m *model) on() bool { return m.snap.Activation.On || !m.turnedOn.IsZero() }

func (m *model) turnOff(reason engine.OffReason) {
	m.turnedOn = time.Time{}
	if n := m.gate.cancel(); n > 0 {
		m.refuse("scalping was turned off", "", n)
	}
	m.send(engine.TurnOff{Reason: reason})
}

func (m *model) lostFocus() {
	m.gate.setReports(m.gate.reports) // a release can be missed from now on
	if m.on() {
		m.turnOff(engine.OffFocusLost)
	}
}

// ---------------------------------------------------------------------------
// Layers: what has the keyboard
// ---------------------------------------------------------------------------

func (m *model) tooSmall() bool {
	return m.width > 0 && (m.width < minWidth || m.height < minHeight)
}

// alarm is the alarm that covers the screen, or nil.
func (m *model) alarm() *engine.Alarm {
	for i, a := range m.snap.Alarms {
		if a.FullScreen && !m.seenAlarms[idOf(a)] {
			return &m.snap.Alarms[i]
		}
	}
	return nil
}

// question is the question on screen, or nil.
func (m *model) question() *engine.Question {
	for i, q := range m.snap.Questions {
		if q.ID != m.answered {
			return &m.snap.Questions[i]
		}
	}
	return nil
}

// currentLayer names what is on top. The name changes with everything the trader
// has to read again before Enter may count.
func (m *model) currentLayer() string {
	switch {
	case m.tooSmall():
		return "small"
	case m.alarm() != nil:
		a := m.alarm()
		return fmt.Sprint("alarm ", a.Kind, a.Key, a.Since.UnixNano())
	case m.question() != nil:
		return fmt.Sprint("question ", m.question().ID)
	case m.popup != nil:
		return "popup " + m.popup.name(m)
	}
	return ""
}

func (m *model) updateLayer() {
	layer := m.currentLayer()
	if layer == m.layer {
		return
	}
	m.layer, m.layerSince = layer, m.now
	if q := m.question(); q != nil && strings.HasPrefix(layer, "question") {
		m.choice = -1
		for i, c := range q.Choices {
			if q.Enter != "" && c.Answer == q.Enter {
				m.choice = i
			}
		}
	}
}

// dropClosedLayers closes what a new snapshot has made pointless.
func (m *model) dropClosedLayers() {
	if _, ok := m.popup.(*turnOn); ok && m.snap.Activation.On {
		m.popup = nil
	}
	if m.popup == nil && m.nothingOpen() && !m.offered {
		m.popup, m.offered = &searchBox{choice: -1}, true
	}
}

// nothingOpen reports whether the engine is ready and has nothing to show.
func (m *model) nothingOpen() bool {
	s := m.snap.Setup
	return s.Kind == engine.SetupNone && !s.Loading && s.Problem == "" && !m.snap.At.IsZero() && m.snap.Mode != trade.ModeUnknown
}

// confirmed reports whether an Enter counts: not as part of a paste, not when it
// is old, not just after something new appeared, and not when it may be the Enter
// before it, held down or pressed twice.
func (m *model) confirmed() bool {
	elsewhere := m.enterWasElsewhere()
	// Another key in between shows that the Enter before it was let go.
	held := m.held(keyEnter, false) && m.lastPress == keyEnter
	why := m.gate.distrust(confirmKey, m.now)
	switch {
	case why != "":
	case m.now.Sub(m.layerSince) < enterGuard:
		why = whyAppeared
	case held, elsewhere:
		why = whyHeldEnter
	}
	if why != "" {
		m.refuse(why, keyEnter, 1)
		return false
	}
	return true
}

// enterWasElsewhere reports whether the newest Enter was for something else than what
// is on top now, and so short ago that this one may belong to it as well.
func (m *model) enterWasElsewhere() bool {
	silence := m.gate.silence()
	if !m.gate.reports && !m.gate.measured() {
		silence = unmeasuredEvery
	}
	return m.enterLayer != m.layer && m.now.Sub(m.gate.key(keyEnter).last) < silence
}

// upper reports whether text is one capital letter, and gives the small one.
func upper(text string) (lower string, ok bool) {
	r, size := utf8.DecodeRuneInString(text)
	if size != len(text) || !unicode.IsUpper(r) {
		return "", false
	}
	return string(unicode.ToLower(r)), true
}

// terminalName is what the terminal calls itself. Over a remote connection the
// keyboard belongs to another computer, so that is another name.
func terminalName(env []string) string {
	e := uv.Environ(env)
	name := e.Getenv("TERM_PROGRAM")
	if name == "" {
		name = e.Getenv("LC_TERMINAL")
	}
	if name == "" {
		name = e.Getenv("TERM")
	}
	if e.Getenv("SSH_CONNECTION") != "" || e.Getenv("SSH_TTY") != "" {
		name += " over ssh"
	}
	return name
}

// plainTerminal reports whether a terminal knows only ASCII.
func plainTerminal(env []string) bool {
	e := uv.Environ(env)
	if e.Getenv("TERM") == "linux" { // its font has no thick lines and no half ones
		return true
	}
	for _, name := range []string{"LC_ALL", "LC_CTYPE", "LANG"} { // the first that is set counts
		if locale := strings.ToUpper(e.Getenv(name)); locale != "" {
			return !strings.Contains(locale, "UTF-8") && !strings.Contains(locale, "UTF8")
		}
	}
	return false
}

// connectionName names a remote connection, and is empty without one. It is another
// name each time someone connects.
func connectionName(env []string) string {
	e := uv.Environ(env)
	if name := e.Getenv("SSH_CONNECTION"); name != "" {
		return name
	}
	return e.Getenv("SSH_TTY")
}

// saveTiming writes a measurement to disk, outside the screen's loop. An empty one
// takes the last one back.
func (m *model) saveTiming(timing store.KeyTiming) tea.Cmd {
	timing.Connection = m.connection
	return func() tea.Msg {
		if err := m.timings.SaveKeyTiming(m.terminal, timing); err != nil {
			return sayMsg{"The key measurement could not be saved: " + err.Error()}
		}
		return nil
	}
}
