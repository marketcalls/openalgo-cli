package terminal

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/marketcalls/openalgo-cli/internal/alert"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// This file is the way into the keyboard scalper and back. The scalper is a program of
// its own, with its own rules for keys, and only one of the two may trade. So this one
// ends for it: Run returns and says so, and the command opens the scalper and then the
// terminal again, with what it had kept.

// Leaving says how the screen was left. The zero value means that the trader has quit.
type Leaving struct {
	// Scalper is true when the trader wants the keyboard scalper now.
	Scalper bool
	// Symbol is the selected instrument, or the underlying of the option chain on
	// screen. Then Expiry is that of the chain. Symbol is zero when nothing was selected.
	Symbol market.Ref
	Expiry market.Date
	// Key was pressed last, so it can still be held down.
	Key string
	// Kept goes into the Config of the next Run.
	Kept *Kept
}

// Kept is what the terminal knows only as long as it runs, or what another window could
// change in the settings meanwhile: where the trader was, the panes with their selected
// rows and the basket, and what has not been put away.
type Kept struct {
	workspace int
	layouts   map[int]prefs.Layout
	symbol    market.Ref
	chain     prefs.Chain
	private   bool
	panes     map[PanelID]Panel
	notices   []Notice
	dismissed map[string]bool
}

const dialogScalper PanelID = "scalper"

// openScalper leaves for the scalper, after a question when something here stops
// meanwhile.
func (m *shell) openScalper() {
	f := m.base()
	if why := scalperWaits(f); why != "" {
		m.Say(ticket.LevelWarning, sentence(why))
		return
	}
	if len(scalperStops(f)) == 0 {
		m.toScalper()
		return
	}
	const width = 60
	lines := max(len(scalperLines(f, width)), len(scalperLines(m.drawn(), width)))
	m.push(&layer{id: dialogScalper, title: "Keyboard scalper", panel: &scalperDialog{leave: m.toScalper}, width: width, height: lines + 1})
}

// scalperWaits returns why the terminal cannot be left now, or "". The answer to an order
// has to be seen here, and an order of the scalper must not meet a change of the mode.
func scalperWaits(f Frame) string {
	running := slices.IndexFunc(f.Tickets.Reports, ticket.Report.Running)
	switch {
	case running >= 0:
		return "a " + runName(f.Tickets.Reports[running]) + " is still running, so wait for its end before you open the scalper"
	case slices.ContainsFunc(f.Tickets.Reports, func(r ticket.Report) bool { return r.State == ticket.Sending }):
		return "an order is on its way, so wait for its answer before you open the scalper"
	case f.Tickets.Switch.Running():
		return "the server is changing its mode, so wait for that before you open the scalper"
	}
	return ""
}

// scalperStops says what the terminal does not do while the scalper is open.
func scalperStops(f Frame) (texts []string) {
	switch n := len(f.Alerts.Waiting()); {
	case n == 1:
		texts = append(texts, "1 price alert is on. It does not ring while the scalper is open.")
	case n > 1:
		texts = append(texts, fmt.Sprintf("%d price alerts are on. They do not ring while the scalper is open.", n))
	}
	if slices.ContainsFunc(f.Alerts.Alerts, isSending) {
		texts = append(texts, "The message of an alert is on its way. It is cut off, so it may not arrive.")
	}
	if unknown, _ := f.Tickets.Uncertain(); len(unknown) > 0 {
		next := "The terminal goes on with that when you come back."
		if f.Tickets.JournalProblem != "" {
			next = "It could not be written down, so look it up at your broker."
		}
		texts = append(texts, "It is not known what became of "+switchNames(unknown, true)+". The scalper does not look for it. "+next)
	}
	if f.Private {
		texts = append(texts, "The figures are hidden here. The scalper cannot hide them: it shows quantities and profits.")
	}
	return texts
}

// isSending reports whether a message of an alert waits or has no answer yet.
func isSending(a alert.Alert) bool {
	return slices.ContainsFunc(a.Deliveries, func(d alert.Delivery) bool { return !d.Done && d.Problem == "" })
}

func scalperLines(f Frame, width int) (lines []string) {
	texts := scalperStops(f)
	if len(texts) == 0 { // the answers came in the meantime
		texts = []string{"Nothing here is waiting any more."}
	}
	for _, text := range texts {
		lines = append(lines, append([]string{""}, sheetWrap(text, width)...)...)
	}
	return lines
}

// toScalper ends the screen.
func (m *shell) toScalper() {
	ref, expiry := m.toScalp()
	m.left.Store(&Leaving{Scalper: true, Symbol: ref, Expiry: expiry, Key: m.gate.last, Kept: m.keep()})
	m.cmds = append(m.cmds, tea.Quit)
}

// toScalp is the instrument that the scalper is to open. The panes of an option chain
// are about its underlying as long as no contract is selected there, and so is the chart
// beside it: the index in it cannot be traded, but the chain can.
func (m *shell) toScalp() (ref market.Ref, expiry market.Date) {
	f, id := m.drawn(), m.focused()
	pane, isChain := m.panels[id].(*chainPanel)
	if _, isChart := m.panels[id].(*underlyingPanel); isChart || isChain && pane.Selected(m.inPane(f, id)) == (market.Ref{}) {
		if need := chainNeed(f); need.Underlying != (market.Ref{}) {
			if open := f.Desk.Chain; open != nil && open.Need.Underlying == need.Underlying && open.Need.Expiry == need.Expiry {
				return need.Underlying, open.Expiry
			}
			return need.Underlying, need.Expiry
		}
	}
	ref, _ = m.selection()
	return ref, market.Date{}
}

// isInput reports whether a message comes from the hand of the trader, or carries out
// what a key has begun.
func isInput(msg tea.Msg) bool {
	switch msg.(type) {
	case tea.KeyPressMsg, tea.PasteMsg, tea.MouseClickMsg, tea.MouseWheelMsg, settleMsg:
		return true
	}
	return false
}

// keep takes note of everything that the next Run needs.
func (m *shell) keep() *Kept {
	m.follow()
	settings := m.cfg.Prefs.Get()
	k := &Kept{
		workspace: m.workspace + 1, layouts: maps.Clone(settings.Layouts), symbol: settings.Symbol, chain: settings.Chain, private: settings.Private,
		panes: map[PanelID]Panel{}, dismissed: map[string]bool{},
	}
	for id, panel := range m.panels {
		if !m.specs[id].Overlay {
			k.panes[id] = panel
		}
	}
	// The next desk and the next tickets count their orders and reports from one again.
	delete(k.panes, PanelReports)
	if basket, ok := k.panes[PanelBasket].(*basketPanel); ok {
		basket.keep()
	}
	for id := range m.dismissed {
		if strings.HasPrefix(id, themeNotice) {
			k.dismissed[id] = true
		}
	}
	if m.cfg.Kept != nil {
		for i, n := range m.cfg.Kept.notices {
			if !m.dismissed[keptID(i)] {
				k.notices = append(k.notices, n)
			}
		}
	}
	k.notices = slices.Concat(m.switchToKeep(), m.reportsToKeep(), k.notices)
	return k
}

// themeNotice begins the ids of the notices about the user's own themes, which stay put
// away. All others are news again when the terminal comes back.
const themeNotice = "theme "

func keptID(i int) string { return fmt.Sprint("kept ", i) }

// switchToKeep is what stays true of a change of the mode without a certain answer: it can
// still happen, and nothing else remembers it.
func (m *shell) switchToKeep() []Notice {
	f := m.base()
	s := f.Tickets.Switch
	if s == nil || s.Outcome != trade.SwitchUnknown || s.Mode == s.To || f.Desk.Server.Mode == s.To || m.dismissed[switchNotice(f).id] {
		return nil
	}
	to := strings.ToUpper(string(s.To))
	return []Notice{{Level: ticket.LevelWarning, Text: "Earlier: the server was asked to switch to " + to + " and gave no certain answer, so it may still do so. Look at the mode before every order."}}
}

// reportsToKeep are the reports that need the trader and that nothing else remembers: the
// journal only has the requests without a certain outcome.
func (m *shell) reportsToKeep() (list []Notice) {
	f := m.base()
	hidden := redacted(f)
	unknown, _ := f.Tickets.Uncertain()
	for i, r := range f.Tickets.Reports {
		// Of a cancel all or a close all it has only what was sent without a certain outcome.
		journaled := f.Tickets.JournalProblem == "" && r.Lines == nil && slices.ContainsFunc(unknown, func(u ticket.Report) bool { return u.ID == r.ID })
		write := reportNotice
		if r.Left > 0 {
			write = leftNotice
		}
		n := write(f, r)
		if journaled || n.brief || n.level == ticket.LevelNote || m.dismissed[n.id] {
			continue
		}
		if r.State == ticket.WrongMode {
			n.level = ticket.LevelMustAccept
		}
		list = append(list, Notice{Level: n.level, Text: "Earlier: " + n.text, Hidden: "Earlier: " + write(hidden, hidden.Tickets.Reports[i]).text})
	}
	return list
}

// restore brings a new shell to where the last one was.
func (k *Kept) restore(m *shell) {
	maps.Copy(m.panels, k.panes)
	maps.Copy(m.dismissed, k.dismissed)
	_ = m.cfg.Prefs.Update(func(p *prefs.Prefs) error {
		p.Workspace, p.Symbol, p.Private = k.workspace, k.symbol, p.Private || k.private
		p.Chain.Underlying, p.Chain.Expiry = k.chain.Underlying, k.chain.Expiry
		maps.Copy(p.Layouts, k.layouts)
		return nil
	})
}

// ---------------------------------------------------------------------------
// The question
// ---------------------------------------------------------------------------

// scalperDialog says what stops while the scalper is open.
type scalperDialog struct{ leave func() }

func (d *scalperDialog) View(f Frame) string {
	return Block(scalperLines(f, f.Width), f.Width, f.Height)
}

func (d *scalperDialog) Needs(Frame) desk.Needs { return desk.Needs{} }

func (d *scalperDialog) Actions() []Action {
	return []Action{{
		ID: string(dialogScalper) + ".open", Name: "Open the scalper", Short: "open the scalper", Keys: []string{enterKey}, Careful: true,
		Ready: func(f Frame) (bool, string) {
			why := scalperWaits(f)
			return why == "", why
		},
		Run: func(Host, Frame) { d.leave() },
	}}
}
