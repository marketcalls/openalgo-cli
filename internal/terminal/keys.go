package terminal

import (
	"cmp"
	"errors"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// enterKey is the name of the key that takes or sends what a window shows.
const enterKey = "enter"

// brokenHeads are what the start of an escape sequence looks like when the rest of
// it came too late. The rest follows as letters and digits.
var brokenHeads = map[string]bool{
	"alt+[": true, "alt+shift+o": true, "alt+]": true, "alt+shift+p": true, "alt+shift+x": true, "alt+_": true, "alt+^": true,
}

const (
	whySmall = "the window is too small"
	whyNew   = "this has just opened, read it and press again"
	whyGone  = "a window has just closed, press again"
)

// press deals with one key press.
func (m *shell) press(name, text string, repeat, alt bool) {
	m.gate.arrive(name, m.now)
	if w := m.gate.waiting; w != nil && w.key != name {
		m.gate.drop()
		m.refuse(whyTogether)
	}

	if why := m.over.Ignore(name, repeat, m.gate.reports, m.now); why != "" && name != "ctrl+c" {
		m.refuse(why)
		return
	}

	switch {
	case brokenHeads[name] && !m.gate.reports:
		m.gate.garbled(m.now)
		m.refuse(whyGarbled)
		return
	case name == "esc", alt && !m.gate.reports:
		// Esc and the next key can arrive as one. Esc is the one that matters.
		if !m.gate.reports {
			m.gate.garbled(m.now) // a sequence that was split may start like this
		}
		if !repeat {
			m.back()
		}
		return
	case name == "ctrl+z":
		m.Say(ticket.LevelNote, "ctrl+z does nothing here, because an order could be on its way.")
		return
	}

	typist, typing := m.typing()
	if g, ok := globalFor(name); ok && (g.Always || len(m.layers) == 0) && (!typing || text == "") {
		if g.Always || !m.tooSmall() || g.ID == GlobalQuit {
			m.runGlobal(g.ID, name, repeat)
			return
		}
	}
	if m.tooSmall() {
		m.refuse(whySmall)
		return
	}
	if m.justVanished() {
		m.refuse(whyGone)
		return
	}

	id, panel, act := m.target()
	if typing {
		switch {
		case text != "":
			if why := m.gate.suspicious(m.now); why != "" {
				m.refuse(why)
				return
			}
			m.guard(id, "typing", func() { typist.Text(m, act, Flat(text)) })
			return
		case slices.Contains(Editing(), name):
			m.guard(id, "editing", func() { typist.Edit(m, act, name) })
			return
		}
	}
	if len(m.layers) == 0 {
		for i, w := range Workspaces() {
			if name == w.Key {
				if why := m.gate.plain(name, repeat, m.now); why != "" {
					m.refuse(why)
					return
				}
				m.goTo(i)
				return
			}
		}
	}
	for _, action := range panel.Actions() {
		if slices.Contains(action.Keys, name) {
			m.pressAction(action, name, repeat)
			return
		}
	}
}

// target is the panel that has the keyboard, with the frame to act on.
func (m *shell) target() (PanelID, Panel, Frame) {
	if l := m.top(); l != nil {
		return l.id, l.panel, m.inLayer(m.base(), l)
	}
	id := m.focused()
	return id, m.panels[id], m.inPane(m.base(), id)
}

// typing returns the panel with the cursor, if it has a text field that is in use.
func (m *shell) typing() (Typist, bool) {
	_, panel, _ := m.target()
	typist, ok := panel.(Typist)
	return typist, ok && typist.Typing()
}

// pressAction runs an action for a key press, if it was one deliberate press.
func (m *shell) pressAction(action Action, name string, repeat bool) {
	l := m.top()
	if action.Sends {
		m.pressSend(l, action, name, repeat)
		return
	}
	why := m.gate.plain(name, repeat, m.now)
	if why == "" && l != nil && (name == enterKey || name == "y") && m.now.Sub(l.since) < ticket.GuardTime {
		why = whyNew
	}
	if why != "" {
		m.refuse(why)
		return
	}
	do := func() {
		id, _, act := m.target()
		m.run(id, action, act)
	}
	if action.Careful {
		m.pressCareful(name, repeat, func() {
			if m.top() == l {
				do()
			}
		})
		return
	}
	do()
}

// pressCareful does something for one deliberate press only. It waits a moment, so that
// a held key or a paste shows itself.
func (m *shell) pressCareful(name string, repeat bool, do func()) {
	number, wait, why := m.gate.careful(name, repeat, m.now, do)
	if why != "" {
		m.refuse(why)
		return
	}
	m.cmds = append(m.cmds, tea.Tick(wait, func(time.Time) tea.Msg { return settleMsg{number} }))
}

// run does an action that sends nothing, or says why it cannot be done now.
func (m *shell) run(id PanelID, action Action, act Frame) {
	m.follow()
	m.guard(id, action.ID, func() {
		if action.Ready != nil {
			if ok, why := action.Ready(act); !ok {
				m.Say(ticket.LevelNote, sentence(why))
				return
			}
		}
		action.Run(m, act)
	})
}

// pressSend starts what an action with Sends needs: one deliberate press, about a
// review that has been on screen for a while. The press then waits a moment, so that
// a held key or a paste shows itself.
func (m *shell) pressSend(l *layer, action Action, name string, repeat bool) {
	if l == nil || !asksBeforeSending(l.id) {
		return // no other panel may have such an action, and a test says so
	}
	read := l.seen
	ticketNumber, wait, why := m.gate.careful(name, repeat, m.now, func() { m.send(l, read, action) })
	if why == whySoon && action.Ready != nil { // a pause does not help a key that does nothing anyway
		ready, first := true, ""
		m.guard(l.id, action.ID, func() { ready, first = action.Ready(m.inLayer(m.base(), l)) })
		if !ready {
			m.Say(ticket.LevelNote, sentence(first))
			return
		}
	}
	if why == "" {
		why = m.unread(l, read)
	}
	if why != "" {
		m.gate.drop()
		m.refuseSend(why)
		return
	}
	m.cmds = append(m.cmds, tea.Tick(wait, func(time.Time) tea.Msg { return settleMsg{ticketNumber} }))
}

// refuseSend is refuse for a key that sends. Where the terminal does not say whether a
// key is held, the same key counts again only after a pause, so the reason says that.
func (m *shell) refuseSend(why string) {
	if strings.HasSuffix(why, "press again") && !m.gate.reports {
		why += " after two seconds"
	}
	m.refuse(why)
}

// unread returns why the review on screen was not read yet, or "".
func (m *shell) unread(l *layer, read reviewMark) string {
	switch {
	case m.tooSmall():
		return whySmall
	case l.failed, read == reviewMark{}:
		return "the " + readName(l) + " is not on screen"
	case m.markNow(l) != read:
		return "the " + readName(l) + " has changed, read it and press again"
	case m.now.Sub(l.seenAt) < ticket.GuardTime, m.now.Sub(l.since) < ticket.GuardTime:
		return whyNew
	}
	return ""
}

// send runs the action that sends, for the review the trader has read.
func (m *shell) send(l *layer, read reviewMark, action Action) {
	if m.top() != l {
		m.refuse("the " + readName(l) + " was closed")
		return
	}
	if why := m.unread(l, read); why != "" {
		m.refuseSend(why)
		return
	}
	m.sending = true
	defer func() { m.sending = false }()
	m.run(l.id, action, m.inLayer(m.base(), l))
}

// paste goes into a text field and nowhere else.
func (m *shell) paste(content string) {
	if m.pasteCut != nil && m.pasteCut() {
		m.refuse("the end of the pasted text never came, so nothing was pasted")
		return
	}
	content = strings.TrimSpace(Flat(content))
	if content == "" {
		return
	}
	typist, typing := m.typing()
	if !typing || m.tooSmall() {
		m.refuse(whyPaste)
		return
	}
	id, _, act := m.target()
	m.guard(id, "a paste", func() { typist.Text(m, act, content) })
}

// ---------------------------------------------------------------------------
// Keys that work everywhere
// ---------------------------------------------------------------------------

func globalFor(name string) (Global, bool) {
	for _, g := range Globals() {
		if slices.Contains(g.Keys, name) {
			return g, true
		}
	}
	return Global{}, false
}

func (m *shell) runGlobal(id, name string, repeat bool) {
	switch id {
	case GlobalPrivate:
		m.pressPrivate(name, repeat)
		return
	case GlobalScalper: // its keys send orders, so nothing but a press may lead there
		m.pressCareful(name, repeat, func() { m.global(id) })
		return
	case GlobalLeave:
		if !repeat {
			m.leave()
		}
		return
	}
	if why := m.gate.plain(name, repeat, m.now); why != "" {
		m.refuse(why)
		return
	}
	m.global(id)
}

// global does what a global key does, for the key and for the command menu.
func (m *shell) global(id string) {
	switch id {
	case GlobalNext:
		m.step(1)
	case GlobalPrev:
		m.step(-1)
	case GlobalZoom:
		if m.width < WideWidth || m.height < WideHeight {
			m.Say(ticket.LevelNote, "The window shows one pane at a time. Make it larger to see several.")
			return
		}
		focus, zoomed := m.layout()
		m.setLayout(focus, !zoomed)
	case GlobalMenu:
		m.openMenu()
	case GlobalHelp:
		m.openHelp()
	case GlobalFind:
		m.Find("Find a symbol", FindAll, chosen)
	case GlobalPrivate:
		m.setPrivate(!m.cfg.Prefs.Get().Private)
	case GlobalBuy:
		m.newTicket(trade.Buy)
	case GlobalSell:
		m.newTicket(trade.Sell)
	case GlobalAlert:
		if ref, ok := m.selected(); ok {
			m.overlay(PanelAlert).symbol = ref
		}
	case GlobalWatch:
		m.keepSymbol()
	case GlobalRefresh:
		m.cfg.Desk.Refresh(m.needs.Topics | desk.TopicPositions)
		m.Say(ticket.LevelNote, "Reading everything on screen again.")
	case GlobalThemes:
		m.openThemes()
	case GlobalSwitch:
		m.openSwitch(trade.ModeUnknown)
	case GlobalScalper:
		m.openScalper()
	case GlobalQuit, GlobalLeave:
		m.leave()
	}
}

// keepSymbol puts the selected symbol at the end of the watchlist that is shown.
func (m *shell) keepSymbol() {
	ref, ok := m.selected()
	if !ok {
		return
	}
	text := " is in the watchlist now."
	switch err := m.Prefs().Update(func(p *prefs.Prefs) error { return p.List().Add(ref) }); {
	case errors.Is(err, prefs.ErrThere):
		text = " was in the watchlist already."
	case err != nil:
		text = " was not added: " + err.Error() + "."
	}
	m.Say(ticket.LevelNote, Flat(ref.Name())+text)
}

// chosen opens what the symbol search found.
func chosen(h Host, found desk.SearchResult) {
	if found.Options {
		_ = h.Prefs().Update(func(p *prefs.Prefs) error { p.Chain.Show(found.Ref); return nil })
		h.Show(PanelChain)
		return
	}
	h.Select(found.Ref)
	h.Show(PanelChart) // where b, s and a are about it, and not about a row of a table
	keys := " is selected: b buys, s sells, a sets an alert, w adds it to the watchlist."
	if market.Lookup(found.Exchange).Trading == market.No {
		keys = " is selected: a sets an alert, w adds it to the watchlist."
	}
	h.Say(ticket.LevelNote, Flat(found.Name())+keys)
}

// selected is the instrument that the keys for tickets and alerts are about: the
// selected row of the pane, or the symbol of the program where a pane has no rows. In
// a table whose selected row has gone it is neither, because the trader has the table
// in view and not the symbol.
func (m *shell) selected() (ref market.Ref, ok bool) {
	ref, gone := m.selection()
	switch {
	case gone:
		m.Say(ticket.LevelNote, sentence(sheetNoRow))
	case ref == (market.Ref{}):
		m.Say(ticket.LevelNote, "Find a symbol with / first.")
	}
	return ref, ref != (market.Ref{})
}

// selection is selected without a word. gone is true when the selected row has gone.
func (m *shell) selection() (ref market.Ref, gone bool) {
	f, id, rows := m.drawn(), m.focused(), false
	if s, isTable := m.panels[id].(Selector); isTable {
		m.guard(id, "naming the selected row", func() {
			pane := m.inPane(f, id)
			ref, rows = s.Selected(pane), s.HasRows(pane)
		})
	}
	if ref != (market.Ref{}) || rows {
		return ref, ref == (market.Ref{})
	}
	return f.Symbol, false
}

// newTicket opens the form for an order. It starts as a limit order, since that is
// the one that cannot trade at a surprising price.
func (m *shell) newTicket(side trade.Side) {
	ref, ok := m.selected()
	if !ok {
		return
	}
	m.Ticket(ticket.Place{Order: trade.NewOrder{Ref: ref, Side: side, PriceType: trade.PriceLimit, Product: m.product(ref)}})
}

// product is that of the selected row, when ref is from one, and otherwise the usual
// one of the exchange. An order in another product would leave what is held as it is
// and open a second position.
func (m *shell) product(ref market.Ref) (product market.Product) {
	exchange, id := market.Lookup(ref.Exchange), m.focused()
	if s, ok := m.panels[id].(ProductSelector); ok && !exchange.ProductIgnored {
		m.guard(id, "naming the product", func() { product = s.SelectedProduct(m.inPane(m.drawn(), id)) })
	}
	return cmp.Or(product, exchange.DefaultProduct())
}

// back closes what is open, or puts away the notice on screen: one thing for each
// press.
func (m *shell) back() {
	if m.justVanished() {
		return // it was for the window that has closed, and not for the notice below it
	}
	if len(m.layers) > 0 {
		m.gate.drop()
		m.Close()
		return
	}
	if m.said.shown(m.now) {
		m.said = said{}
		return
	}
	if list := m.notices(m.drawn()); len(list) > 0 {
		m.dismiss(list[0])
	}
}

// pressPrivate turns the privacy switch. Hiding works at once and always. Showing
// again needs one deliberate press, so that a held key or a paste cannot show what is
// hidden.
func (m *shell) pressPrivate(name string, repeat bool) {
	if !m.cfg.Prefs.Get().Private {
		if repeat {
			return
		}
		m.setPrivate(true)
		return
	}
	m.pressCareful(name, repeat, func() { m.setPrivate(false) })
}

func (m *shell) setPrivate(on bool) {
	_ = m.cfg.Prefs.Update(func(p *prefs.Prefs) error { p.Private = on; return nil })
	text := "Private figures are on screen again."
	if on {
		text = "Private figures are hidden. The review of a new order still shows that order."
	}
	m.Say(ticket.LevelNote, text)
}

// leave ends the program. While the outcome of an order is open it asks first; a
// second ctrl+c does not ask again.
func (m *shell) leave() {
	quit := func(Host) { m.cmds = append(m.cmds, tea.Quit) }
	l, now := m.top(), m.drawn().Tickets
	orders, changing, running := len(waitingOrders(now)) > 0, switchQuestion(now) != "", runQuestion(now) != ""
	over := "Cancel all is over now."
	if slices.ContainsFunc(now.Reports, func(r ticket.Report) bool { return r.Running() && r.Closes() }) {
		over = "Close all is over now."
	}
	if !orders && !changing && !running || l != nil && l.id == dialogAsk && l.title == titleQuit {
		quit(m)
		return
	}
	m.ask(titleQuit, func(f Frame) string {
		var text []string
		if changing {
			question := switchQuestion(f.Tickets)
			if question == "" { // the server has named its mode in the meantime
				question = "The switch is over. " + ticket.ModeSentence(f.Desk.Server.Mode)
			}
			text = append(text, question)
		}
		if running {
			text = append(text, cmp.Or(runQuestion(f.Tickets), over))
		}
		if waiting := waitingOrders(f.Tickets); len(waiting) > 0 {
			text = append(text, "It is not known yet what became of: "+strings.Join(waiting, "; ")+
				". This is looked up again at the next start, and the order book at your broker shows it.")
		} else if orders { // the answers came in the meantime
			text = append(text, "It is known now what became of every order.")
		}
		return strings.Join(append(text, "Quit now?"), " ")
	}, quit)
}

const titleQuit = "Quit?"

// WaitingFor names a request without an outcome, with the account that it was meant for
// and a warning when the other one may have it.
func WaitingFor(r ticket.Report) string {
	line := Flat(r.Line)
	if r.Mode != trade.ModeUnknown {
		line += " in " + strings.ToUpper(string(r.Mode))
	}
	if r.Astray != "" {
		line += " (" + strings.TrimSuffix(r.Astray, ".") + ")"
	}
	return line
}

// waitingOrders names the requests without an outcome, but a cancel all or a close all that
// is running: runQuestion is about that.
func waitingOrders(s *ticket.Snapshot) (lines []string) {
	for _, r := range s.Reports {
		if !r.State.Ended() && !r.Running() {
			lines = append(lines, WaitingFor(r))
		}
	}
	return lines
}

// ---------------------------------------------------------------------------
// The mouse
// ---------------------------------------------------------------------------

// click selects. It closes nothing, and never does what a key with Sends does.
func (m *shell) click(at tea.Mouse) {
	if at.Button != tea.MouseLeft || m.tooSmall() {
		return
	}
	if _, dropped := m.gate.drop(); dropped {
		m.refuse(whyTogether)
	}
	if l := m.top(); l != nil {
		if !asksBeforeSending(l.id) { // a click does nothing in the review
			m.pointAt(l.id, l.panel, l.at, at, func(p Pointer, x, y int) { p.Click(m, m.inLayer(m.base(), l), x, y) })
		}
		return
	}
	for _, t := range m.tabs {
		if at.Y == 1 && at.X >= t.from && at.X < t.to {
			m.goTo(t.index)
			return
		}
	}
	for _, id := range m.onScreen() {
		if spot := m.spots[id]; spot.around(at.X, at.Y) {
			m.setFocus(id)
			m.pointAt(id, m.panels[id], spot, at, func(p Pointer, x, y int) { p.Click(m, m.inPane(m.base(), id), x, y) })
			return
		}
	}
}

// wheel scrolls the pane under the mouse.
func (m *shell) wheel(at tea.Mouse) {
	lines := map[tea.MouseButton]int{tea.MouseWheelUp: -3, tea.MouseWheelDown: 3}[at.Button]
	if lines == 0 || m.tooSmall() {
		return
	}
	if l := m.top(); l != nil {
		m.pointAt(l.id, l.panel, l.at, at, func(p Pointer, _, _ int) { p.Wheel(m, m.inLayer(m.base(), l), lines) })
		return
	}
	for _, id := range m.onScreen() {
		m.pointAt(id, m.panels[id], m.spots[id], at, func(p Pointer, _, _ int) { p.Wheel(m, m.inPane(m.base(), id), lines) })
	}
}

// pointAt calls a panel that uses the mouse when the mouse is inside it.
func (m *shell) pointAt(id PanelID, panel Panel, spot spot, at tea.Mouse, use func(p Pointer, x, y int)) {
	if p, ok := panel.(Pointer); ok && spot.inside(at.X, at.Y) {
		m.guard(id, "the mouse", func() { use(p, at.X-spot.x, at.Y-spot.y) })
	}
}
