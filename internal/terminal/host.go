package terminal

import (
	"errors"
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/alert"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
)

// layer is one thing that is open above the panes: an overlay from the registry or a
// dialog of the shell.
type layer struct {
	id     PanelID
	title  string
	panel  Panel
	width  int // the size it would like, without the border
	height int
	// symbol is what it was opened for. Zero follows the symbol of the program.
	symbol market.Ref
	since  time.Time
	at     spot // where it was drawn last

	// What follows is only for the review, and from seen on for the switch too.
	review uint64
	sent   bool
	// seen is the review as it was last on screen, and seenAt since when. Enter is
	// about that one and no other.
	seen   reviewMark
	seenAt time.Time
	failed bool // it could not be drawn, so nobody has read it
}

// reviewMark tells one state of a review from the next.
type reviewMark struct {
	id        uint64
	changedAt time.Time
	text      string // see markOfLayer
}

func markOf(review *ticket.Review) reviewMark {
	if review == nil {
		return reviewMark{}
	}
	return reviewMark{id: review.ID, changedAt: review.ChangedAt.Round(0)}
}

// top is the layer that has the keyboard, or nil.
func (m *shell) top() *layer {
	if len(m.layers) == 0 {
		return nil
	}
	return m.layers[len(m.layers)-1]
}

// push opens a layer. There is at most one of each.
func (m *shell) push(l *layer) {
	m.layers = slices.DeleteFunc(m.layers, func(other *layer) bool { return other.id == l.id })
	l.since = m.now
	m.layers = append(m.layers, l)
}

// overlay opens a panel of the registry.
func (m *shell) overlay(id PanelID) *layer {
	spec := m.specs[id]
	if p, ok := m.panels[id].(Opener); ok && !slices.ContainsFunc(m.layers, func(l *layer) bool { return l.id == id }) {
		m.guard(id, "opening", p.Opened)
	}
	l := &layer{id: id, title: spec.Title, panel: m.panels[id], width: spec.Width, height: spec.Height}
	m.push(l)
	return l
}

// take opens a panel for a request.
func (m *shell) take(id PanelID, request ticket.Request) *layer {
	l := m.overlay(id)
	m.placeLayer(l)
	m.guard(id, "taking a request", func() { l.panel.(Taker).Take(m, m.inLayer(m.base(), l), request) })
	return l
}

// The shell is the Host of every panel.

func (m *shell) Desk() desk.Desk         { return m.cfg.Desk }
func (m *shell) Tickets() ticket.Tickets { return guardedTickets{m.cfg.Tickets, m} }
func (m *shell) Alerts() alert.Alerts    { return m.cfg.Alerts }
func (m *shell) Prefs() prefs.Store      { return m.cfg.Prefs }

// guardedTickets is what panels get. Confirm works once inside the Run of an action
// with Sends, which the shell starts for one deliberate press of its key. From
// anywhere else, such as a click or the command menu, it sends nothing.
type guardedTickets struct {
	ticket.Tickets
	shell *shell
}

var errNotPressed = errors.New("an order is sent only by pressing its key in the review")

func (g guardedTickets) Confirm(id uint64) error {
	if l := g.shell.top(); !g.shell.sending || l == nil || l.id != PanelReview {
		return errNotPressed
	}
	g.shell.sending = false
	err := g.Tickets.Confirm(id)
	if l := g.shell.top(); err == nil && l != nil {
		l.sent = true
	}
	return err //nolint:wrapcheck // the panel compares it
}

func (m *shell) Select(ref market.Ref) {
	_ = m.cfg.Prefs.Update(func(p *prefs.Prefs) error { p.Symbol = ref; return nil })
}

func (m *shell) Ticket(request ticket.Request) {
	for _, ref := range ticket.Contracts(request) {
		if market.Lookup(ref.Exchange).Trading == market.No {
			m.Say(ticket.LevelNote, Flat(ref.Symbol)+" is an index and cannot be traded. Choose a future or an option.")
			return
		}
	}
	m.take(PanelTicket, request)
}

func (m *shell) Review(request ticket.Request) {
	id := m.cfg.Tickets.Review(request)
	m.take(PanelReview, request).review = id
}

func (m *shell) AddLeg(request ticket.Request) {
	m.guard(PanelBasket, "taking a leg", func() {
		m.panels[PanelBasket].(Taker).Take(m, m.inPane(m.base(), PanelBasket), request)
	})
}

func (m *shell) Show(id PanelID) {
	index := m.workspace
	if !slices.Contains(Workspaces()[index].Area.Panels(), id) {
		index = slices.IndexFunc(Workspaces(), func(w Workspace) bool { return slices.Contains(w.Area.Panels(), id) })
	}
	if index < 0 {
		return // it is an overlay
	}
	for len(m.layers) > 0 {
		m.Close()
	}
	m.goTo(index)
	m.setFocus(id)
}

func (m *shell) Open(id PanelID) {
	if spec, ok := m.specs[id]; ok && spec.Overlay {
		m.overlay(id)
	}
}

func (m *shell) Close() {
	l := m.top()
	if l == nil {
		return
	}
	m.layers = m.layers[:len(m.layers)-1]
	if l.id != PanelReview {
		return
	}
	if !l.sent {
		m.cfg.Tickets.Drop(l.review)
	} else if form := m.top(); form != nil && form.id == PanelTicket {
		m.Close()
	}
}

func (m *shell) Find(title string, what FindWhat, then func(Host, desk.SearchResult)) {
	m.push(&layer{id: dialogFind, title: title, panel: newFindDialog(what, then), width: 74, height: 18})
	m.cfg.Desk.Search("")
}

func (m *shell) Choose(title string, choices []string, selected int, then func(Host, int)) {
	m.push(&layer{id: dialogChoose, title: title, panel: newChooseDialog(choices, selected, then), width: 44, height: min(len(choices), 16)})
}

func (m *shell) Ask(question string, then func(Host)) {
	m.ask("Sure?", func(Frame) string { return question }, then)
}

// ask is Ask with a question that depends on what may be shown.
func (m *shell) ask(title string, question func(f Frame) string, then func(Host)) {
	const width = 60
	lines := max(len(sheetWrap(question(m.base()), width)), len(sheetWrap(question(m.drawn()), width)))
	m.push(&layer{id: dialogAsk, title: title, panel: &askDialog{question: question, then: then}, width: width, height: lines + 2})
}

func (m *shell) Say(level ticket.Level, text string) {
	m.said = said{level: level, text: text, at: m.now}
}

func (m *shell) SayPrivate(level ticket.Level, text string) {
	m.said = said{level: level, text: text, at: m.now, private: true}
}

// refuse says why a key did nothing. No press is dropped without a word.
func (m *shell) refuse(why string) { m.Say(ticket.LevelWarning, "Ignored: "+why+".") }
