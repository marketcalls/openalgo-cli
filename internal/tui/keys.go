package tui

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// How soon a key that does one thing per press may do it again. A held key comes
// faster than that. A browser window takes longer to appear.
const (
	onceTime    = 150 * time.Millisecond
	browserTime = 2 * time.Second
)

// typistTime is how long letters stay harmless when something covers a text
// field: the trader may still be typing into it. It is the same for the arrows when the
// window with the themes closes by itself.
const typistTime = 1500 * time.Millisecond

// brokenHeads are what the start of an escape sequence looks like when the rest
// of it came too late. The rest follows as letters and digits.
var brokenHeads = map[string]string{
	"alt+[": "\x1b[", "alt+shift+o": "\x1bO", "alt+]": "\x1b]",
	"alt+shift+p": "\x1bP", "alt+shift+x": "\x1bX", "alt+_": "\x1b_", "alt+^": "\x1b^",
}

// press deals with one key press.
func (m *model) press(msg tea.KeyPressMsg) tea.Cmd {
	name, text, repeat := msg.String(), msg.Key().Text, msg.IsRepeat
	types := text != "" || name == keyEnter || name == keyTab
	if dropped := m.gate.arrive(name, types, m.now); dropped > 0 {
		m.refuse(whyTogether, "", dropped)
	}

	defer m.took(name, m.layer, m.enterWasElsewhere())
	m.note, m.pressedAt = "", m.now
	// What was pressed for the trading terminal does nothing here. While scalping is on,
	// Esc turns it off, whatever else is the matter.
	if why := m.over.Ignore(name, repeat, m.gate.reports, m.now); why != "" && name != "ctrl+c" && (name != keyEsc || !m.on()) {
		m.gate.seen(name, m.now)
		m.refuse(why, name, 1)
		return nil
	}

	// Keys that close, reverse and quit are lower-case on every layer, so there it is
	// said too, unless the letter is text.
	if lower, ok := upper(text); ok && strings.Contains("xhrq", lower) && (!m.typing() || m.covered()) {
		m.refuse(whyCaps, text, 1)
		return nil
	}

	switch {
	case name == keyEsc, name == "alt+esc":
		m.escape()
		return nil
	case name == "ctrl+c":
		if repeat {
			return nil
		}
		return m.quit(true)
	case name == "ctrl+z":
		m.say("Ctrl+Z does nothing here, because a program that is stopped runs no stops.")
		return nil
	case brokenHeads[name] != "" && !m.gate.reports:
		m.garbled(brokenHeads[name])
		return nil
	case msg.Mod.Contains(tea.ModAlt) && (m.on() || m.choosingTheme()) && !m.gate.reports:
		// Esc and the next key arrived as one. Esc is the one that matters.
		if m.on() {
			m.turnOff(engine.OffByTrader)
		} else {
			m.popup = nil
		}
		m.refuse("Esc arrived together with another key and only Esc was used", strings.TrimPrefix(name, "alt+"), 1)
		return nil
	}

	if m.exitPress(name, repeat) {
		return m.waits(name)
	}
	switch {
	case m.themesCutOff() && (isArrow(name) || name == keyEnter):
		m.gate.seen(name, m.now)
		m.refuse(whyThemesCut, name, 1)
		return nil
	case m.tooSmall():
		return m.pressCovered(name, repeat, whySmall)
	case m.alarm() != nil:
		if name == keyEnter && !repeat && m.confirmed() {
			m.seenAlarms[idOf(*m.alarm())] = true
		}
		return m.pressCovered(name, repeat, whyAlarm)
	case m.question() != nil:
		return m.pressQuestion(name, repeat)
	case m.popup != nil:
		return m.pressPopup(name, text, repeat)
	}
	return m.pressMain(name, text, repeat)
}

// measureAgain is for a measurement that a held key does not follow, because it was
// made with another keyboard or another setting. It is forgotten, on disk as well, and
// scalping stays off until the key was measured again or the trader skips that.
func (m *model) measureAgain() tea.Cmd {
	if !m.gate.misfit {
		return nil
	}
	m.gate.misfit, m.skipped = false, false
	if m.on() {
		m.turnOff(engine.OffHeldKey)
	}
	m.say("A key repeats evenly, like one that is held, but not as it was measured here. Press a to measure it again.")
	return m.saveTiming(store.KeyTiming{})
}

// took takes note of a key press once it was dealt with. Whatever a confirming key was
// for: held down, it must not confirm something that lies below. layer is what was on
// top when it was pressed.
func (m *model) took(name, layer string, elsewhere bool) {
	m.lastPress = name
	m.leaving.Store(&Leaving{Everything: m.everything, Key: name})
	if name != keyEnter && name != keyYes {
		return
	}
	m.gate.seen(name, m.now)
	if name == keyEnter && !elsewhere {
		m.enterLayer = layer
	}
}

// typing reports whether letters are text at the moment.
func (m *model) typing() bool {
	if _, ok := m.popup.(*searchBox); !ok {
		return false
	}
	return !m.covered() || m.now.Sub(m.layerSince) < typistTime
}

// covered reports whether something lies over the popup.
func (m *model) covered() bool {
	return m.tooSmall() || m.alarm() != nil || m.question() != nil
}

// escape turns scalping off before anything else. Only when it is off already
// does it close what is open.
func (m *model) escape() {
	if !m.gate.reports {
		// A sequence that was split may start like this. Its rest would come now.
		m.gate.garbled(m.now)
	}
	if at := m.snap.Activation; !at.On && at.Off == engine.OffLossLimit {
		// Presses that waited when the loss limit was reached may still close something.
		m.send(engine.TurnOff{Reason: engine.OffByTrader})
	}
	switch q := m.question(); {
	case m.on():
		m.turnOff(engine.OffByTrader)
	case m.tooSmall():
	case m.themesCutOff() && m.covered():
		m.refuse(whyThemesCut, keyEsc, 1)
	case m.alarm() != nil:
		m.seenAlarms[idOf(*m.alarm())] = true
	case q != nil && q.Esc == "":
		// No answer leaves everything as it is, so the question stays.
		m.refuse(whyNoChoice, keyEsc, 1)
	case q != nil:
		m.answer(q, q.Esc)
	default:
		switch w := m.popup.(type) {
		case *entryOrders:
			m.popup = w.back
		case *lossWindow:
			w.close(m)
		default:
			m.popup = nil
		}
	}
}

// quit asks the engine to end. When the engine does not answer, the trader must
// still be able to leave. everything says that no trading terminal is to come back.
func (m *model) quit(everything bool) tea.Cmd {
	m.everything = everything
	if m.stale() || !m.send(engine.Quit{}) {
		m.popup = &leaveAnyway{}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Keys that send orders
// ---------------------------------------------------------------------------

// exitPress deals with the keys that close and cancel. They work on every layer
// except while text is typed, where only the function keys do, and in the window with
// the themes.
func (m *model) exitPress(name string, repeat bool) bool {
	letter := name == "x" || name == "h"
	switch {
	case !letter && name != "f6" && name != "f7":
		return false
	case m.choosingTheme():
		m.gate.seen(name, m.now)
		m.refuse(whyOpen, name, 1)
		return true
	case letter && m.typing():
		if !m.covered() {
			return false // it goes into the text field
		}
		m.refuse("you were typing, press again", name, 1)
		return true
	case repeat:
		m.gate.seen(name, m.now)
		m.refuse(whyHeld, name, 1)
		return true
	}

	what := functionKey
	if letter {
		what = exitKey
	}
	if why := m.gate.distrust(what, m.now); why != "" {
		m.gate.seen(name, m.now)
		m.refuse(why, name, 1)
		return true
	}
	target := m.snap.Selected
	if letter && target.IsZero() {
		m.gate.seen(name, m.now)
		m.refuse(whyNoTarget, name, 1)
		return true
	}
	if letter && m.justMoved() {
		m.gate.seen(name, m.now)
		m.refuse(whyMoved, name, 1)
		return true
	}
	mode := m.modeOf(target)
	if letter && mode == trade.ModeUnknown {
		m.gate.seen(name, m.now)
		m.refuse(whyNoMode, name, 1)
		return true
	}

	var command engine.Command
	switch name {
	case "x":
		command = engine.ClosePosition{Key: target, Mode: mode, PressedAt: m.now}
	case "h":
		if _, dropped := m.gate.press(name, engine.HalvePosition{Key: target, Mode: mode, PressedAt: m.now}, m.now); dropped > 0 {
			m.refuse(whyHeld, name, dropped)
		}
		return true
	case "f6":
		command, target = engine.CloseAll{Mode: m.snap.Mode, PressedAt: m.now}, market.Key{}
	case "f7":
		command, target = engine.CancelAll{Mode: m.snap.Mode, PressedAt: m.now}, market.Key{}
	}
	switch verdict, _, dropped := m.gate.exit(name, target, command, m.now); verdict {
	case act:
		m.send(command)
	case ignore:
		m.refuse(whyHeld, name, dropped)
	}
	return true
}

// entryPress deals with a key that may open a position.
func (m *model) entryPress(name string, repeat bool, command engine.Command) tea.Cmd {
	why := whyHeld
	if !repeat {
		why = m.gate.distrust(entryKey, m.now)
	}
	if why == "" && m.stale() {
		why = whyStale
	}
	if why != "" {
		m.gate.seen(name, m.now)
		m.refuse(why, name, 1)
		return nil
	}
	if _, dropped := m.gate.press(name, command, m.now); dropped > 0 {
		m.refuse(whyHeld, name, dropped)
	}
	return m.waits(name)
}

// waits asks for a settleMsg when a press of this key waits.
func (m *model) waits(name string) tea.Cmd {
	w := m.gate.key(name).waiting
	if w == nil || w.settled {
		return nil
	}
	return settleAfter(settleTime, name, w.ticket)
}

func settleAfter(d time.Duration, name string, ticket int) tea.Cmd {
	return tea.Tick(d, func(time.Time) tea.Msg { return settleMsg{name, ticket} })
}

// settle sends a press that stayed alone.
func (m *model) settle(msg settleMsg) tea.Cmd {
	command, again := m.gate.settle(msg.key, msg.ticket, m.now)
	if again > 0 {
		return settleAfter(again, msg.key, msg.ticket)
	}
	switch command.(type) {
	case nil:
		return nil
	case engine.PressEntry, engine.ReversePosition:
		if m.gate.delayed {
			m.refuse(whyDelayed, msg.key, 1)
			return nil
		}
	}
	m.send(command)
	return nil
}

// arrow gives the panel and the side of an arrow key: up and down trade the
// first panel, right and left the put, or the same instrument when there is one.
func arrow(setup engine.Setup, name string) (panel int, side trade.Side) {
	if setup.Kind == engine.SetupOptions && (name == keyLeft || name == keyRight) {
		panel = 1
	}
	if name == keyUp || name == keyRight {
		return panel, trade.Buy
	}
	return panel, trade.Sell
}

func isArrow(name string) bool {
	return name == keyUp || name == keyDown || name == keyLeft || name == keyRight
}

// pressArrow trades while scalping is on. Otherwise it moves the strike or
// chooses the call or the put.
func (m *model) pressArrow(name string, repeat bool) tea.Cmd {
	setup := m.snap.Setup
	if m.snap.Activation.On {
		panel, side := arrow(setup, name)
		if panel >= len(setup.Panels) || setup.Panels[panel].Instrument.Symbol == "" {
			m.gate.seen(name, m.now)
			m.refuse(whyNoSuch, name, 1)
			return nil
		}
		p := setup.Panels[panel]
		return m.entryPress(name, repeat, engine.PressEntry{
			Setup: setup.Number, Contract: p.Instrument.Ref, Side: side, ShownPrice: p.Price.Last, PressedAt: m.now,
		})
	}

	m.gate.seen(name, m.now)
	why := m.gate.distrust(plainKey, m.now)
	if why == "" && setup.Kind != engine.SetupOptions {
		why = whyOff
	}
	if why != "" {
		m.refuse(why, name, 1)
		return nil
	}
	// The list of strikes has the lowest on top, and the call on the left.
	switch name {
	case keyUp:
		m.send(engine.MoveStrike{Steps: -1})
	case keyDown:
		m.send(engine.MoveStrike{Steps: 1})
	case keyLeft:
		m.send(engine.ChooseRight{Right: market.Call})
	case keyRight:
		m.send(engine.ChooseRight{Right: market.Put})
	}
	return nil
}

func (m *model) pressReverse(repeat bool) tea.Cmd {
	key := m.snap.Selected
	switch {
	case !m.snap.Activation.On && m.snap.Limit.State != engine.LimitLocked: // then it only closes
		m.gate.seen("r", m.now)
		m.refuse(whyOff, "r", 1)
		return nil
	case key.IsZero():
		m.gate.seen("r", m.now)
		m.refuse(whyNoTarget, "r", 1)
		return nil
	case m.justMoved():
		m.gate.seen("r", m.now)
		m.refuse(whyMoved, "r", 1)
		return nil
	}
	position, _ := m.snap.Position(key)
	return m.entryPress("r", repeat, engine.ReversePosition{Key: key, ShownPrice: position.Price.Last, PressedAt: m.now})
}

// ---------------------------------------------------------------------------
// The other layers
// ---------------------------------------------------------------------------

// pressElsewhere deals with keys where only a few of them do something. A key
// that would trade on the main screen is never dropped without a word.
func (m *model) pressElsewhere(name, why string) tea.Cmd {
	switch {
	case name == "q":
		return m.quit(false)
	case isArrow(name), name == "r":
		m.gate.seen(name, m.now)
		if m.snap.Activation.On {
			m.refuse(why, name, 1)
		}
	}
	return nil
}

// pressCovered deals with keys while the main screen is out of sight, but the
// positions are not. Tab chooses the one that x closes.
func (m *model) pressCovered(name string, repeat bool, why string) tea.Cmd {
	if name == keyTab && !repeat && !m.gate.repeated(name, onceTime, m.now) {
		m.send(engine.NextPosition{})
	}
	return m.pressElsewhere(name, why)
}

func (m *model) pressQuestion(name string, repeat bool) tea.Cmd {
	q := m.question()
	// It appeared under the fingers of someone who was trading.
	if isArrow(name) && m.snap.Activation.On && m.now.Sub(m.layerSince) < enterGuard {
		return m.pressElsewhere(name, whyQuestion)
	}
	switch {
	case isArrow(name), name == keyTab:
		m.gate.seen(name, m.now)
		step := 1
		if name == keyUp || name == keyLeft {
			step = -1
		}
		if m.choice < 0 && step < 0 {
			m.choice = 0
		}
		m.choice = (m.choice + step + len(q.Choices)) % max(len(q.Choices), 1)
	case name == keyEnter && !repeat:
		if m.choice < 0 {
			m.refuse(whyNoChoice, keyEnter, 1)
		} else if m.confirmed() {
			m.answer(q, q.Choices[m.choice].Answer)
		}
	default:
		return m.pressElsewhere(name, whyQuestion)
	}
	return nil
}

func (m *model) answer(q *engine.Question, answer engine.Answer) {
	if !m.send(engine.Reply{Question: q.ID, Answer: answer}) {
		return
	}
	m.answered = q.ID
	if q.Kind == engine.AskCloseElsewhere && answer == engine.AnswerYes || q.Kind == engine.AskPastStop && answer == engine.AnswerClose {
		m.closing, m.closedAt = q.Key, m.now
	}
}

func (m *model) pressPopup(name, text string, repeat bool) tea.Cmd {
	if isArrow(name) {
		m.gate.seen(name, m.now) // so that holding it does not trade when the popup closes
	}
	if cmd, used := m.popup.press(m, name, text, repeat); used {
		return cmd
	}
	return m.pressElsewhere(name, whyOpen)
}

// pressMain deals with the main screen.
func (m *model) pressMain(name, text string, repeat bool) tea.Cmd {
	switch {
	case isArrow(name):
		return m.pressArrow(name, repeat)
	case name == "r":
		return m.pressReverse(repeat)
	case name == "M", name == "f8":
		m.pressSwitch(name, repeat)
		return nil
	case name == "T":
		m.openThemes(name, repeat)
		return nil
	}
	if lower, ok := upper(text); ok && strings.Contains("axhrsnleptcoq", lower) {
		m.refuse(whyCaps, text, 1)
		return nil
	}
	if at := strings.LastIndex(name, "+"); at > 0 && isArrow(name[at+1:]) {
		m.refuse(whyModified, name, 1)
		return nil
	}
	if text == "" && name != keyTab {
		return nil // a key without a meaning, such as Shift alone
	}
	if why := m.gate.distrust(plainKey, m.now); why != "" {
		m.refuse(why, name, 1)
		return nil
	}

	// Holding these goes on; holding the others does nothing more.
	switch name {
	case "[":
		m.send(engine.MoveStrike{Steps: -1})
		return nil
	case "]":
		m.send(engine.MoveStrike{Steps: 1})
		return nil
	case "+", "=": // = is + without Shift on many keyboards
		m.send(engine.ChangeLots{By: 1})
		return nil
	case "-":
		m.send(engine.ChangeLots{By: -1})
		return nil
	}
	within := onceTime
	if name == "o" {
		within = browserTime
	}
	if m.gate.repeated(name, within, m.now) || repeat {
		m.refuse(whyHeld, name, 1)
		return nil
	}
	switch name {
	case "a":
		m.openTurnOn()
	case "s":
		m.popup = newProtectionForm(m.snap)
	case "n":
		if m.on() {
			m.refuse(whyEntryOn, name, 1)
			return nil
		}
		m.popup = newEntryOrders(m.snap, nil)
	case "l":
		m.openLossLimit(nil)
	case "/":
		m.popup = &searchBox{choice: -1}
	case "?":
		m.popup = &help{}
	case keyTab:
		m.send(engine.NextPosition{})
	case "e":
		m.send(engine.NextExpiry{})
	case "p":
		m.send(engine.NextProduct{})
	case "t":
		m.send(engine.NextInterval{})
	case "c":
		m.toggleChart()
	case "o":
		return m.openInBrowser()
	case "q":
		return m.quit(false)
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		m.openRecent(int(name[0] - '1'))
	}
	return nil
}

func (m *model) openTurnOn() {
	switch {
	case m.snap.Activation.On:
		m.say("Keyboard scalping is on already.")
	case !m.gate.reports && !m.gate.measured() && !m.skipped:
		m.popup = &measureKeys{}
	default:
		m.popup = &turnOn{}
	}
}

func (m *model) openRecent(index int) {
	recent := m.snap.Search.Recent
	if index >= len(recent) {
		m.say("There is no recent symbol with that number.")
		return
	}
	c := recent[index]
	m.send(engine.Choose{Symbol: c.Symbol, Exchange: c.Exchange, Expiry: c.Expiry})
}

// openInBrowser opens the chart of the instrument on screen in the web chart. It
// runs outside the screen's loop.
func (m *model) openInBrowser() tea.Cmd {
	ref, ok := m.charted()
	if !ok {
		m.say("Nothing is open.")
		return nil
	}
	return func() tea.Msg {
		if err := m.openChart(ref); err != nil {
			return sayMsg{"The browser could not be opened: " + err.Error()}
		}
		return nil
	}
}

// charted is the instrument the chart is about.
func (m *model) charted() (ref market.Ref, ok bool) {
	setup := m.snap.Setup
	switch {
	case m.snap.Chart != nil:
		return m.snap.Chart.Instrument.Ref, true
	case len(setup.Panels) == 0:
		return market.Ref{}, false
	case len(setup.Panels) > 1 && m.snap.Ladder != nil && m.snap.Ladder.Right == market.Put:
		return setup.Panels[1].Instrument.Ref, true
	}
	return setup.Panels[0].Instrument.Ref, true
}

// paste goes into a text field and nowhere else.
func (m *model) paste(content string) tea.Cmd {
	if m.pasteCut != nil && m.pasteCut() {
		m.gate.garbled(m.now) // more of the text that comes at once presses no keys
		m.say("The end of the pasted text never came, so nothing was pasted.")
		return nil
	}
	if content == "" {
		return nil
	}
	if m.popup != nil && !m.covered() {
		if cmd, used := m.popup.press(m, keyPaste, content, false); used {
			return cmd
		}
	}
	m.say("Pasted text is ignored here.")
	return nil
}

// clean keeps what can be part of a symbol or a number.
func clean(text string) string {
	return strings.Map(func(r rune) rune {
		if r < ' ' || r > '~' {
			return -1
		}
		return r
	}, strings.TrimSpace(text))
}
