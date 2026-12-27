package tui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// This file is the window that switches the server between live and sandbox. The
// rules are in docs/specs/2026-12-24-mode-switch-design.md. The engine decides
// whether it is possible and carries it out; here it is only asked and shown.

const (
	whySwitchOn  = "scalping is on, press Esc first to switch the mode"
	whyNoSwitch  = "the server cannot be switched now"
	whyYesFirst  = "press y first"
	whyWasTyping = "you were typing, press again"
	whyAppeared  = "this has just appeared, read it and press again"
	whyNoMode    = "the mode of the server is not certain"

	keyYes = "y"

	notKnown = "not known"
)

// modeSwitch asks before the server changes its mode, and shows what became of it.
type modeSwitch struct {
	to   trade.Mode // the window is about this one for as long as it is open
	yes  bool       // y was pressed, which only a switch to live asks for
	over string     // why the window has ended, or ""

	asks    string    // what the trader was asked, to notice a change of it
	typedAt time.Time // the newest key that has no meaning here
	covered time.Time // when something last lay over it, or a key came too soon after

	sent uint64     // the number of the request, or 0
	seen trade.Mode // the mode when its result came
	// joined is true when the switch was running before this window was opened.
	joined bool
}

// pressSwitch opens the window. It changes nothing by itself.
func (m *model) pressSwitch(name string, repeat bool) {
	why := m.gate.distrust(plainKey, m.now)
	switch {
	case why != "":
	case m.gate.repeated(name, onceTime, m.now) || repeat:
		why = whyHeld
	case m.on():
		why = whySwitchOn
	}
	if why != "" {
		m.refuse(why, name, 1)
		return
	}
	p := &modeSwitch{to: m.snap.Switch.To}
	if p.to == trade.ModeUnknown {
		p.over = "The server cannot be switched now: " + m.snap.Switch.Blocked + "."
	}
	p.join(m.snap.Switch)
	p.asks = p.question(m)
	m.popup = p
}

// join makes the window about a switch that is running already. It then asks
// nothing, and does not name a mode as the present one.
func (p *modeSwitch) join(s engine.Switch) {
	if s.Running && p.sent == 0 {
		p.to, p.sent, p.joined, p.over = s.To, s.Asked, true, ""
	}
}

// followSwitch brings the window up to date with a new snapshot. It ends when it
// is about something else than it was opened for.
func (m *model) followSwitch() {
	switch w := m.popup.(type) {
	case *protectionForm:
		w.follow(m.snap)
	case *lossWindow:
		w.follow(m.snap)
	}
	p, ok := m.popup.(*modeSwitch)
	if !ok || p.over != "" {
		return
	}
	if m.covered() {
		p.covered, p.yes = m.now, false
	}
	s := m.snap
	p.join(s.Switch)
	switch {
	case p.sent == 0 && s.Switch.To == trade.ModeUnknown:
		p.over = "The mode of the server is not certain any more, so this has ended. Nothing was switched here."
	case p.sent == 0 && s.Switch.To != p.to:
		p.over = "The server is in " + modeName(s.Mode) + " mode now. Something else has changed it, so this has ended. Nothing was switched here."
	case p.sent == 0:
		if asks := p.question(m); asks != p.asks {
			p.asks, p.yes = asks, false
		}
	case !p.done(m):
	case s.Switch.Result == "":
		m.popup = nil // the server did what was asked, and the first line says so
	case p.seen == "" || p.seen == s.Mode:
		p.seen = s.Mode
	default:
		p.over = "The mode of the server has changed again. The first line shows it."
	}
}

// done reports whether the request is over.
func (p *modeSwitch) done(m *model) bool {
	return m.snap.Switch.Asked >= p.sent && !m.snap.Switch.Running
}

// question is everything the trader decides about.
func (p *modeSwitch) question(m *model) string {
	s := m.snap.Switch
	return fmt.Sprint(p.to, s.Running, s.Blocked, s.Leaves, s.Resumes)
}

func (p *modeSwitch) name(m *model) string {
	s := m.snap.Switch
	return fmt.Sprint("switch ", p.asks, p.yes, p.over, p.sent, s.Running, s.Result)
}

func (p *modeSwitch) press(m *model, key, text string, repeat bool) (tea.Cmd, bool) {
	switch {
	case key == keyYes || key == keyEnter:
		p.confirm(m, key, repeat)
		return nil, true
	case text != "" && key != keyPaste && key != "q":
		// Someone who types a name and does not see that no text field is open.
		p.typedAt, p.yes = m.now, false
	}
	return nil, false
}

// confirm deals with y and Enter.
func (p *modeSwitch) confirm(m *model, key string, repeat bool) {
	held := m.held(key, repeat)
	if p.over != "" || p.sent != 0 {
		return
	}
	// What lay over it was closed with Enter as well. That one has to be over, and
	// a second one right after it was not for this window either.
	soon := m.now.Sub(p.covered) < m.gate.silence()
	if soon {
		p.covered = m.now
	}
	why := m.gate.distrust(confirmKey, m.now)
	switch {
	case why != "":
		p.yes = false
	case held:
		why = whyHeld
	case m.now.Sub(p.typedAt) < typistTime:
		p.typedAt, p.yes = m.now, false
		why = whyWasTyping
	case soon, m.now.Sub(m.layerSince) < enterGuard:
		why = whyAppeared
	case m.stale():
		why = whyStale
	case m.snap.Switch.Blocked != "":
		why = whyNoSwitch
	case key == keyYes:
		p.yes = p.to == trade.ModeLive
		return
	case p.to == trade.ModeLive && !p.yes:
		why = whyYesFirst
	}
	if why != "" {
		m.refuse(why, key, 1)
		return
	}
	sent := m.snap.Switch.Asked + 1
	if m.send(engine.SwitchMode{To: p.to}) {
		p.sent = sent
	}
}

// held reports whether a key may only be held down, by the rules for a key that
// sends an order, and takes note of the press.
func (m *model) held(name string, repeat bool) bool {
	k := m.gate.key(name)
	silent, down := m.now.Sub(k.last), k.down
	m.gate.seen(name, m.now)
	switch {
	case repeat:
		return true
	case m.gate.reports:
		return down && silent < minSilence
	case !m.gate.measured():
		return silent < unmeasuredEvery
	}
	return silent < m.gate.silence()
}

// ---------------------------------------------------------------------------
// What it shows
// ---------------------------------------------------------------------------

func modeName(mode trade.Mode) string { return strings.ToUpper(string(mode)) }

// modeRow names a mode in the block and the words of the first line.
func (t theme) modeRow(mode trade.Mode) string {
	switch mode {
	case trade.ModeLive:
		return t.live.Render(" LIVE ") + "     " + t.bold.Render("every order is real")
	case trade.ModeSandbox:
		return t.sandbox.Render(" SANDBOX ") + "  no real orders"
	}
	return t.quiet.Render(" NOT KNOWN ")
}

func (p *modeSwitch) view(m *model, width, _ int) []string {
	t, s := m.theme, m.snap
	width = min(width, 74)
	inner := width - 4
	lines := []string{""}
	say := func(text string) {
		for _, line := range wrap(text, inner, 8) {
			lines = append(lines, left(line, inner))
		}
	}
	warn := func(text string) {
		for _, line := range wrap(text, inner, 8) {
			lines = append(lines, t.warn.Render(left(line, inner)))
		}
	}
	row := func(label, value string) {
		lines = append(lines, t.dim.Render(left(label, 19))+left(value, inner-19))
	}
	to := modeName(p.to)

	switch {
	case p.over != "":
		warn(p.over)
		return m.window(t.frameOff, "SWITCH THE SERVER", append(lines, ""), width, m.escHint("close"))
	case p.sent != 0 && p.done(m):
		row("The mode now", t.modeRow(s.Mode))
		lines = append(lines, "")
		warn(s.Switch.Result)
		return m.window(t.warn, "SWITCH THE SERVER", append(lines, ""), width, m.escHint("close"))
	case p.sent != 0:
		if p.joined {
			warn("Not now: a switch is already running.")
			lines = append(lines, "")
		}
		say("The mode of the server is being switched to " + to + ". " + sentence(s.Switch.Text))
		lines = append(lines, "")
		say("Until the server has confirmed its mode nothing is sent: no order, no close, no cancel, no stop. This can take a minute.")
		return m.window(t.frameOff, "SWITCHING TO "+to, append(lines, ""), width, "Esc close this window, the switch goes on")
	}

	from := trade.ModeLive
	if p.to == trade.ModeLive {
		from = trade.ModeSandbox
	}
	row("The mode now", t.modeRow(from))
	row("The mode after", t.modeRow(p.to))
	lines = append(lines, "")
	if s.Switch.Blocked != "" {
		warn("Not now: " + s.Switch.Blocked + ".")
		return m.window(t.frameOff, "SWITCH THE SERVER TO "+to, append(lines, ""), width, m.escHint("close"))
	}

	if p.to == trade.ModeLive {
		say("This is for the whole server. New orders of every program that uses it are then real, with real money: strategies, webhooks, other windows, scripts.")
		lines = append(lines, "")
		say("What is open in SANDBOX stays there. While the server is live its open orders may not fill and its positions may not be squared off:")
	} else {
		say("This is for the whole server. New orders of every program that uses it are then simulated: strategies, webhooks, other windows, scripts.")
		lines = append(lines, "")
		say("What is open in LIVE stays at the broker, and is not watched here:")
	}
	leaves := s.Switch.Leaves
	positions, orders, stops := notKnown, notKnown, notKnown
	if leaves.Known {
		positions = fmt.Sprint(leaves.Positions)
		orders = fmt.Sprintf("%d placed here, others not known", leaves.Orders)
		stops = fmt.Sprint(leaves.Stops)
		if leaves.Stops > 0 {
			stops = fmt.Sprintf("%d, they wait until the server is back in %s", leaves.Stops, modeName(from))
		}
	}
	row("  Positions", positions)
	row("  Open orders", orders)
	row("  Standing orders", notKnown)
	row("  Stops run here", stops)
	if leaves.Unsure > 0 {
		warn(fmt.Sprintf("Orders without a certain outcome: %d. Look for them in %s.", leaves.Unsure, modeName(from)))
	}
	if s.Switch.Resumes > 0 {
		warn(fmt.Sprintf("Stops and closes waiting in %s: %d. They can send orders at once.", to, s.Switch.Resumes))
	}
	lines = append(lines, "")

	keys := "Enter switch to " + to
	switch {
	case p.to == trade.ModeSandbox:
	case p.yes:
		lines = append(lines, t.bold.Render(left("Enter switches the server to LIVE. Orders are then real.", inner)))
	default:
		lines = append(lines, left("Press y if you want real orders.", inner))
		keys = "y yes, real orders"
	}
	return m.window(m.frameFor(p.to), "SWITCH THE SERVER TO "+to+"?", lines, width, keys+"   "+m.escHint("cancel"))
}

// follow ends the window for the stop of a position when the server is not in the
// mode of that position any more, or may not be. The same contract can be open in
// both modes, and what was typed for one must not be set on the other.
func (f *protectionForm) follow(s *engine.Snapshot) {
	switch {
	case f.key.IsZero(), f.over != "", s.Mode == f.mode: // stops for new entries have no mode
	case s.Mode == trade.ModeUnknown:
		f.over = "The mode of the server became uncertain, so this has ended. Nothing was changed here."
	default:
		f.over = "This position is in " + modeName(f.mode) + ", and the server is in " + modeName(s.Mode) + " mode now. Nothing was changed here."
	}
}

// position returns the position the window is about. One in the same contract and
// the other mode is another position.
func (f *protectionForm) position(s *engine.Snapshot) (engine.Position, bool) {
	p, ok := s.Position(f.key)
	return p, ok && p.Mode == f.mode
}

// ended is what the window shows when follow has ended it.
func (f *protectionForm) ended(m *model, width int) []string {
	t, inner := m.theme, width-4
	lines := []string{"", t.dim.Render(left("For", 9)) + left(t.pick.Render(" "+flat(f.key.Symbol+" "+f.key.Exchange)+" "), inner-9), ""}
	for _, line := range wrap(f.over, inner, 4) {
		lines = append(lines, t.warn.Render(left(line, inner)))
	}
	return m.window(t.frameOff, "STOP, TARGET AND TRAIL", append(lines, ""), width, "Tab other position   "+m.escHint("close"))
}

// modeOf returns the mode of a position as it is on screen.
func (m *model) modeOf(key market.Key) trade.Mode {
	if p, ok := m.snap.Position(key); ok {
		return p.Mode
	}
	return m.snap.Mode
}

// openHere counts the positions in the mode the server is in, and names those that
// wait in the other one. While the mode is not certain it counts them all.
func (m *model) openHere() string {
	here, waiting, other := 0, 0, ""
	for _, p := range m.snap.Positions {
		if m.snap.Mode == trade.ModeUnknown || p.Mode == m.snap.Mode {
			here++
		} else {
			waiting, other = waiting+1, modeName(p.Mode)
		}
	}
	text := fmt.Sprintf("%d open, ", here)
	switch waiting {
	case 0:
	case 1:
		text += "1 waits in " + other + ", "
	default:
		text += fmt.Sprintf("%d wait in %s, ", waiting, other)
	}
	return text
}

// leftOpen reports whether an order is still open in the mode the server is not in.
// The engine leaves out the others.
func (m *model) leftOpen(o engine.Order) bool {
	switch o.State {
	case engine.OrderWaiting, engine.OrderSending, engine.OrderWorking, engine.OrderPartial, engine.OrderQueued, engine.OrderUnknown:
		return m.snap.Mode != trade.ModeUnknown && o.Mode != m.snap.Mode
	}
	return false
}

// sentence makes a sentence of a part of one.
func sentence(text string) string {
	text = strings.TrimRight(text, ". ")
	if text == "" {
		return ""
	}
	return strings.ToUpper(text[:1]) + text[1:] + "."
}

// switchBar is the status line during a switch. It names neither mode as the one
// the server is in.
func (m *model) switchBar() string {
	s := m.snap.Switch
	text := " SWITCHING to " + modeName(s.To) + "   Nothing is sent until the server confirms it."
	return m.theme.quiet.Render(between(text, since(s.Since, m.now)+" ", m.width))
}
