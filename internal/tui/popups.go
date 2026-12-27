package tui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// popup is a window over the main screen that the trader opened.
type popup interface {
	// name changes when the trader has to read the popup again before Enter may
	// count.
	name(m *model) string
	// press deals with a key and reports whether it had a use for it.
	press(m *model, key, text string, repeat bool) (cmd tea.Cmd, used bool)
	// view returns the window, at most width wide and height high.
	view(m *model, width, height int) []string
}

// ---------------------------------------------------------------------------
// Turning scalping on
// ---------------------------------------------------------------------------

// turnOn asks before keys become orders, and shows what they will do.
type turnOn struct{}

func (*turnOn) name(m *model) string {
	return fmt.Sprint("turn on ", m.snap.Setup.Number, m.snap.Mode, m.snap.Activation.Blocked, m.snap.Limit.Amount, m.snap.Limit.NotCounted)
}

func (*turnOn) press(m *model, key, _ string, repeat bool) (tea.Cmd, bool) {
	switch {
	case key == keyEnter && !repeat:
		switch {
		case m.stale():
			m.refuse(whyStale, key, 1)
		case m.snap.Activation.Blocked != "":
			m.refuse("scalping cannot be turned on yet", key, 1)
		case m.confirmed():
			if m.send(engine.TurnOn{Setup: m.snap.Setup.Number}) {
				m.popup, m.turnedOn = nil, m.now
			}
		}
	case key == "m" && !m.gate.reports:
		m.popup = &measureKeys{}
	case key == "n" && !repeat:
		m.popup = newEntryOrders(m.snap, &turnOn{})
	case key == "l" && !repeat:
		m.openLossLimit(&turnOn{})
	default:
		return nil, false
	}
	return nil, true
}

func (*turnOn) view(m *model, width, _ int) []string {
	t, s := m.theme, m.snap
	setup := s.Setup
	width = min(width, 64)
	inner := width - 4

	row := func(label, value string) string { return t.dim.Render(left(label, 14)) + left(value, inner-14) }
	mode := t.quiet.Render(" NOT KNOWN ")
	switch s.Mode {
	case trade.ModeLive:
		mode = t.live.Render(" LIVE ") + "  " + t.bold.Render("every order is real")
	case trade.ModeSandbox:
		mode = t.sandbox.Render(" SANDBOX ") + "  no real orders"
	}
	lines := []string{"", row("Mode", mode), row("Broker", orUnknown(s.Broker)), row("Symbol", setupLabel(setup))}
	for i, p := range setup.Panels {
		label := ""
		if i == 0 {
			label = "Contract"
		}
		lines = append(lines, row(label, orUnknown(p.Instrument.Symbol)))
	}
	lines = append(lines,
		row("Product", t.bold.Render(orUnknown(string(setup.Product)))),
		row("One press", t.bold.Render(lotsLabel(setup))),
		row("Stops", protectionLabel(s.Standard)),
		row("Loss limit", t.lossLabel(s.Limit)),
		row("Entries", entriesLabel(s)),
		row("Held keys", heldKeysLabel(m.gate)), "")

	if s.EntryCapUnread {
		for _, line := range wrap(unreadCap+".", inner, 2) {
			lines = append(lines, t.warn.Render(left(line, inner)))
		}
	}
	if s.Activation.Blocked != "" {
		for _, line := range wrap("Not now: "+s.Activation.Blocked, inner, 3) {
			lines = append(lines, t.warn.Render(left(line, inner)))
		}
		return m.window(t.frameOff, "TURN ON KEYBOARD SCALPING", lines, width, "Esc close")
	}
	text := "The arrow keys buy and sell at the market at once, with no further question. Esc turns them off."
	if s.EntryCap.IsSet() {
		if text = limitNote; s.Mode == trade.ModeSandbox {
			text += sandboxNote
		}
	}
	for _, line := range wrap(text, inner, 4) {
		lines = append(lines, left(line, inner))
	}
	return m.window(m.frameFor(s.Mode), "TURN ON KEYBOARD SCALPING?", lines, width, "Enter turn on   Esc cancel")
}

// orUnknown is a text of the server, or words for a missing one.
func orUnknown(text string) string {
	if text == "" {
		return "not known"
	}
	return flat(text)
}

func entriesLabel(s *engine.Snapshot) string {
	if s.EntryCap.IsSet() {
		return "LIMIT, at most " + s.EntryCap.String() + " beyond the best price"
	}
	return "MARKET, n changes it"
}

func heldKeysLabel(g *gate) string {
	switch {
	case g.reports:
		return "one order each, reported by the terminal"
	case g.measured():
		return "one order each, m measures again"
	}
	return "1 order in 2 seconds, m measures the key"
}

// ---------------------------------------------------------------------------
// Measuring a held key
// ---------------------------------------------------------------------------

// measureKeys asks once to hold a key, in a terminal that does not say whether a
// key is held. Scalping is off meanwhile.
type measureKeys struct {
	measurement
	again bool // the key was let go too early
}

func (*measureKeys) name(*model) string { return "measure" }

func (p *measureKeys) press(m *model, key, _ string, repeat bool) (tea.Cmd, bool) {
	switch {
	case key == keyUp:
		p.measurement.press(m.now)
		timing, done := p.result(m.now)
		if !done {
			return nil, true
		}
		m.gate.timing = timing
		m.popup = &turnOn{}
		m.say(fmt.Sprintf("Measured: a held key repeats after %d ms, then every %d ms.", timing.Delay.Milliseconds(), timing.Gap.Milliseconds()))
		return m.saveTiming(timing), true
	case key == keyEnter && !repeat:
		if m.confirmed() {
			m.skipped = true
			m.popup = &turnOn{}
		}
		return nil, true
	}
	return nil, false
}

// check starts again when the key was let go.
func (p *measureKeys) check(m *model) {
	if p.gaveUp(m.now) {
		*p = measureKeys{again: true}
	}
}

func (p *measureKeys) view(m *model, width, _ int) []string {
	t := m.theme
	width = min(width, 64)
	inner := width - 4
	text := "This terminal does not say whether a key is held down or pressed again. " +
		"To make sure that holding a key never sends a second order, hold the Up key down for two seconds, once. No order is sent."
	lines := []string{""}
	for _, line := range wrap(text, inner, 5) {
		lines = append(lines, left(line, inner))
	}
	const cells = 30
	filled := 0
	state := "waiting for the Up key"
	switch {
	case !p.first.IsZero():
		filled = min(int(m.now.Sub(p.first)*cells/measureTime), cells)
		state = "keep holding"
	case p.again:
		state = "let go too early, try again"
	}
	bar := t.key.Render(strings.Repeat("█", filled)) + t.dim.Render(strings.Repeat("░", cells-filled))
	lines = append(lines, "", left(bar+"  "+state, inner), "")
	for _, line := range wrap("Without this, each key sends at most one order every 2 seconds.", inner, 2) {
		lines = append(lines, t.dim.Render(left(line, inner)))
	}
	return m.window(t.frameOff, "HOLD THE UP KEY", lines, width, "Enter skip   Esc cancel")
}

// ---------------------------------------------------------------------------
// Leaving when the engine does not answer
// ---------------------------------------------------------------------------

type leaveAnyway struct{}

func (*leaveAnyway) name(*model) string { return "leave" }

func (*leaveAnyway) press(m *model, key, _ string, repeat bool) (tea.Cmd, bool) {
	if key != keyEnter || repeat {
		return nil, false
	}
	if !m.confirmed() {
		return nil, true
	}
	m.err = ErrNoAnswer
	return tea.Quit, true
}

func (*leaveAnyway) view(m *model, width, _ int) []string {
	t := m.theme
	width = min(width, 60)
	lines := []string{""}
	for _, line := range wrap("The engine does not answer. Stops may not be working. Leaving now keeps your positions open and without a stop. Check them at your broker.", width-4, 6) {
		lines = append(lines, left(line, width-4))
	}
	return m.window(t.warn, "LEAVE ANYWAY?", lines, width, "Enter leave   "+m.escHint("stay"))
}

// ---------------------------------------------------------------------------
// Help
// ---------------------------------------------------------------------------

type help struct{ top int }

func (*help) name(*model) string { return "help" }

func (p *help) press(m *model, key, _ string, _ bool) (tea.Cmd, bool) {
	switch key {
	case keyUp:
		p.top = max(p.top-1, 0)
	case keyDown:
		p.top++ // view stops it at the end
	case "?":
		m.popup = nil
	default:
		return nil, false
	}
	return nil, true
}

var helpKeys = [][2]string{
	{"a, Enter", "turn keyboard scalping on"},
	{"Esc", "turn it off, always first; then close a window"},
	{"Up Down", "ON: buy, sell the call or the symbol. OFF: move the strike"},
	{"Right Left", "ON: buy, sell the put or the symbol. OFF: put or call"},
	{"x  h", "close, or halve, the selected position"},
	{"r", "ON: reverse it (close, then enter the other way)"},
	{"F6", "close every position opened here"},
	{"F7", "cancel every order placed here"},
	{"Tab", "select the next position"},
	{"[ ]  + -", "strike, lots"},
	{"s", "stop, target and trail"},
	{"l", "loss limit of the day"},
	{"n", "OFF: entries as market orders, or as limit orders with a cap"},
	{"/  1-9", "find a symbol, open a recent one"},
	{"e  p  t", "next expiry, product, chart interval"},
	{"c  o", "chart on or off, open it in the browser"},
	{"M  F8", "OFF: switch the server between LIVE and SANDBOX"},
	{"T", "OFF: color themes, the same as in openalgo tui"},
	{"q", "quit"},
}

var helpNotes = []string{
	"Stops run in this terminal, and only while it is open. They stop working when you close it, when the computer sleeps, or when the connection is lost.",
	"A stop set in the web scalper for the same contract runs as well. Use only one of the two.",
	"Entries go to the market unless n has set a cap. Closing, stops and targets always go to the market. The price you get can differ from the price on screen.",
	"What a limit entry has not filled after 2 seconds is cancelled. If this program is killed or the computer fails in that time, the order stays at the broker and can fill without a stop, until you cancel it there or start the scalper again.",
	"The loss limit of the day counts what this scalper bought and sold, without charges and without what was traded anywhere else. It stops entries until the next day and closes nothing.",
	"One key press sends at most one order. Holding a key sends one, once it was measured in this terminal how a held key repeats.",
	"A single wrong price that is close to the real one cannot be told apart from a real one, and can set off a stop.",
}

func (p *help) view(m *model, width, height int) []string {
	t := m.theme
	width = min(width, 78)
	inner := width - 4
	var lines []string
	for _, k := range helpKeys {
		if k[0] == "q" && m.fromTerminal {
			k[1] = "go back to the trading terminal; Ctrl+C ends both"
		}
		lines = append(lines, t.key.Render(left(k[0], 11))+left(k[1], inner-11))
	}
	for _, note := range helpNotes {
		lines = append(lines, "")
		for _, line := range wrap(note, inner, 4) {
			lines = append(lines, left(line, inner))
		}
	}
	room := height - 2 - len(wrap(m.news(), inner, 2))
	p.top = min(p.top, max(len(lines)-room, 0))
	title := "HELP"
	keys := m.escHint("close")
	if len(lines) > room {
		lines = lines[p.top : p.top+room]
		keys = "Up Down more   " + keys
	}
	return m.window(t.frameOff, title, lines, width, keys)
}

// since says how long ago a moment was, in whole seconds.
func since(at, now time.Time) string {
	d := max(now.Sub(at), 0)
	if d >= time.Minute {
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%ds", int(d.Seconds()))
}
