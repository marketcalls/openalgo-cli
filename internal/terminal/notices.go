package terminal

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/marketcalls/openalgo-cli/internal/alert"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"

	tea "charm.land/bubbletea/v2"
)

const (
	// saidFor is how long a line of Host.Say stays.
	saidFor = 5 * time.Second
	// goodNewsFor is how long an order that went well is named.
	goodNewsFor = 10 * time.Second
)

// said is the line of Host.Say and SayPrivate.
type said struct {
	level   ticket.Level
	text    string
	at      time.Time
	private bool
}

func (s said) shown(now time.Time) bool { return s.text != "" && now.Sub(s.at) < saidFor }

// ends reports whether the line is over.
func (s said) ends(now time.Time) bool { return !s.shown(now) }

// notice is something that stays on screen until the trader has put it away.
type notice struct {
	id    string
	level ticket.Level
	text  string
	alert string // the alert it is about, or ""
	brief bool   // it goes by itself
}

// notices lists what the trader should know, the most urgent first. It reads the
// frame that is drawn, so nothing private is in it while the privacy switch is on.
func (m *shell) notices(f Frame) (list []notice) {
	add := func(n notice) {
		if n.text == "" || m.dismissed[n.id] {
			return
		}
		if m.firstSeen[n.id].IsZero() {
			m.firstSeen[n.id] = m.now
		}
		if !n.brief || m.now.Sub(m.firstSeen[n.id]) < goodNewsFor {
			list = append(list, n)
		}
	}
	if m.gate.unfinished(m.now) {
		add(notice{id: fmt.Sprint("paste ", m.gate.garbledAt), level: ticket.LevelWarning, text: "Paste again, or wait a second and press esc: a pasted text has no end and takes every key."})
	}
	// What the trader needs to know at the start comes before what happens here, and what is
	// only worth knowing after it.
	starting := func(which func(level ticket.Level) bool) {
		for i, n := range m.cfg.Notices {
			if which(n.Level) {
				add(startNotice(f, fmt.Sprint("start ", i), n))
			}
		}
	}
	bare := func(r ticket.Report) bool {
		return r.State != ticket.WrongMode && slices.ContainsFunc(r.Lines, withoutStop)
	}
	for _, r := range f.Tickets.Reports {
		if bare(r) {
			add(runNotice(f, r)) // nothing is more urgent
		}
	}
	starting(func(level ticket.Level) bool { return level > ticket.LevelNote })
	if m.cfg.Kept != nil {
		for i, n := range m.cfg.Kept.notices {
			add(startNotice(f, keptID(i), n))
		}
	}
	add(switchNotice(f))
	for _, r := range f.Tickets.Reports {
		switch {
		case r.State == ticket.WrongMode, bare(r):
		case r.Left > 0:
			add(leftNotice(f, r)) // says more than that the close went well
		case r.Lines != nil:
			add(runNotice(f, r))
		default:
			add(reportNotice(f, r))
		}
	}
	for _, a := range f.Alerts.Ringing() {
		add(notice{id: ringID(a), text: ringText(f, a), alert: a.ID, level: ticket.LevelWarning})
	}
	if problem := f.Tickets.JournalProblem; problem != "" {
		add(notice{id: "journal", level: ticket.LevelWarning, text: "New orders are not sent now, only cancels and closes, and one without an answer would be forgotten if this program ended: " + Flat(problem)})
	}
	for _, file := range []struct{ name, problem, private string }{
		{"settings", m.cfg.Prefs.Problem(), "The settings file could not be read or saved. More is said here while the figures are shown."},
		{"alerts", m.cfg.Alerts.Snapshot().Problem, "The alerts file could not be read or saved, so look which alerts are there. More is said here while the figures are shown."},
	} {
		text := Flat(file.problem)
		if f.Private && text != "" {
			text = file.private // the reason can hold words of the system
		}
		add(notice{id: file.name + " " + file.problem, level: ticket.LevelWarning, text: text})
	}
	for _, text := range wrongThemes(m.own) { // the user's own words, and nothing of the account
		add(notice{id: themeNotice + text, level: ticket.LevelWarning, text: Flat(text)})
	}
	starting(func(level ticket.Level) bool { return level == ticket.LevelNote })
	return list
}

// startNotice is one that the terminal was opened with.
func startNotice(f Frame, id string, n Notice) notice {
	text := n.Text
	if f.Private && n.Hidden != "" {
		text = n.Hidden
	}
	return notice{id: id, level: n.Level, text: Flat(text)}
}

// wrongThemes says what is wrong with the user's own themes. Each notice has to be put away,
// so many become one: the list of themes has the rest.
func wrongThemes(own []prefs.Own) (texts []string) {
	for _, theme := range own {
		if theme.Wrong != "" {
			texts = append(texts, theme.Wrong)
		}
	}
	if len(texts) > 3 {
		return []string{fmt.Sprintf("%d of your own themes have mistakes. The list of color themes says which.", len(texts))}
	}
	return texts
}

// reportWords says what a state means, for when the exact text is private.
var reportWords = map[ticket.ReportState]string{
	ticket.Sending:        "on its way",
	ticket.Accepted:       "accepted",
	ticket.Queued:         "not placed, it waits for approval in OpenAlgo",
	ticket.NotSent:        "not sent",
	ticket.WrongMode:      "placed in the other mode",
	ticket.Looking:        "no certain answer, looking for it in the order book",
	ticket.Found:          "no certain answer, but an order that looks like this one is there",
	ticket.NotFound:       "most probably not placed",
	ticket.Unknown:        "not known whether it was placed, look at the order book",
	ticket.NothingToClose: "nothing to close",
	ticket.Refused:        "refused by the broker",
	ticket.Partly:         "only a part of it was placed",
}

// runNotice is the one notice about a cancel all or a close all.
func runNotice(f Frame, r ticket.Report) notice {
	n := reportNotice(f, r)
	if !n.brief {
		n.text += " Press " + workspaceKey(PanelReports) + " to see it."
	}
	return n
}

func reportNotice(f Frame, r ticket.Report) notice {
	n := notice{id: fmt.Sprint("report ", r.ID, " ", r.State), level: ticket.LevelWarning}
	switch r.State {
	case ticket.Sending:
		n.level = ticket.LevelNote
	case ticket.Accepted, ticket.NothingToClose:
		n.level, n.brief = ticket.LevelNote, true
	}
	if r.Running() {
		n.level = ticket.LevelNote
	}
	what := reportWords[r.State]
	if r.Text != "" && (!f.Private || r.Lines != nil) { // the text about many orders has nothing private then
		what = Flat(r.Text)
	}
	// The word comes first: the end of a long line is cut.
	mode := strings.ToUpper(modeWord(ticket.ModeOf(r.Request, r.Mode)))
	n.text = stateOf(r).word + "  " + mode + Flat(r.Line) + ": " + what
	var bare []int
	for i, l := range r.Lines {
		if withoutStop(l) {
			bare = append(bare, i)
		}
	}
	if len(bare) > 0 && r.State != ticket.WrongMode { // each one is news, whatever was put away before
		n.id += fmt.Sprint(" without a stop: ", bare)
		n.level, n.text = ticket.LevelMustAccept, mode+what+" "+stateOf(r).word+"  "+Flat(r.Line)+"."
	}
	return n
}

func leftID(r ticket.Report) string { return fmt.Sprint("left ", r.ID) }

// elsewhere reports whether a request went to the account that the server is not in now.
// The books on screen are then not about it.
func elsewhere(f Frame, r ticket.Report) bool {
	return r.Mode != trade.ModeUnknown && r.Mode != f.Desk.Server.Mode
}

// leftNotice names the orders that are still open on a contract whose position was
// closed, and where they are. It stays until the trader has decided about them.
func leftNotice(f Frame, r ticket.Report) notice {
	contract := Flat(r.Line) // which is only the contract while the privacy switch is on
	var ref market.Ref
	if refs := ticket.Contracts(r.Request); len(refs) > 0 {
		ref, contract = refs[0], Flat(refs[0].Name())
	} else if len(r.Orders) > 0 {
		ref = r.Orders[0].Row.Ref
	}
	if elsewhere(f, r) {
		were, they := "1 order was", "it was last read. It"
		if r.Left > 1 {
			were, they = fmt.Sprint(r.Left, " orders were"), "they were last read. They"
		}
		return notice{id: leftID(r), level: ticket.LevelWarning, text: were + " still open on " + contract + " in " + reviewModeName(r.Mode) +
			" after the close, when " + they + " can open a new position there."}
	}
	var keys []string
	add := func(id PanelID, there bool) {
		if key := workspaceKey(id); there && key != "" {
			keys = append(keys, key)
		}
	}
	add(PanelOrders, slices.ContainsFunc(f.Desk.Orders.Rows, func(o trade.OrderRow) bool {
		return !o.Status.Ended() && (o.Ref == ref || o.Name() == contract)
	}))
	add(PanelGTTs, slices.ContainsFunc(f.Desk.GTTs.Rows, func(g trade.GTT) bool {
		return g.Active && (g.Ref == ref || g.Name() == contract)
	}))
	text, them, they := "1 order is", "it", "It"
	if r.Left > 1 {
		text, them, they = fmt.Sprint(r.Left, " orders are"), "them", "They"
	}
	text += " still open on " + contract + " after the close."
	if len(keys) > 0 {
		text += " Press " + strings.Join(keys, " and ") + " to see " + them + "."
	}
	return notice{id: leftID(r), level: ticket.LevelWarning, text: text + " " + they + " can open a new position."}
}

func modeWord(mode trade.Mode) string {
	if mode == trade.ModeUnknown {
		return ""
	}
	return string(mode) + " "
}

// ringID names one ring. An alert that rings again is news again.
func ringID(a alert.Alert) string { return fmt.Sprint("alert ", a.ID, " ", a.Rings) }

func ringText(f Frame, a alert.Alert) string {
	text := fmt.Sprintf("Alert: %s The price was %s at %s.", Flat(a.Event()),
		Price(sheetInstrument(f, a.Ref), a.RangPrice), a.RangAt.In(f.Now.Location()).Format("15:04:05"))
	if a.Note != "" {
		text += " " + Flat(a.Note)
	}
	return text
}

// dismiss puts a notice away.
func (m *shell) dismiss(n notice) {
	if n.alert != "" {
		m.cfg.Alerts.Dismiss(n.alert)
	}
	m.dismissed[n.id] = true
}

// ring plays the sound for alerts that have just rung.
func (m *shell) ring() {
	quiet := m.cfg.Prefs.Get().Quiet
	for _, a := range m.cfg.Alerts.Snapshot().Ringing() {
		if id := ringID(a); !m.rung[id] {
			m.rung[id] = true
			if !quiet {
				m.cmds = append(m.cmds, tea.Raw("\a"))
			}
		}
	}
}

// levelStyle is how loud a line is.
func (m *shell) levelStyle(level ticket.Level) lipgloss.Style {
	switch level {
	case ticket.LevelNote:
		return m.theme.Plain
	case ticket.LevelWarning:
		return m.theme.Warn
	}
	return m.theme.Alarm
}

// noticeLine is the answer to the last key, or else the most urgent notice.
func (m *shell) noticeLine(f Frame) string {
	list := m.notices(f)
	if m.said.shown(m.now) {
		text := m.said.text
		if m.said.private && f.Private {
			text = desk.Hidden
		}
		return m.levelStyle(m.said.level).Render(Left(" "+Flat(text), m.width))
	}
	if len(list) == 0 {
		return strings.Repeat(" ", m.width)
	}
	end := " (esc to dismiss)"
	if len(list) > 1 {
		end = fmt.Sprintf(" (esc to dismiss, %d more)", len(list)-1)
	}
	return m.levelStyle(list[0].level).Render(Between(" "+list[0].text, m.fitEnd(list[0].text, end), m.width))
}

// fitEnd puts the end right behind a short text and at the edge for a long one.
func (m *shell) fitEnd(text, end string) string {
	return end + strings.Repeat(" ", max(m.width-1-lipgloss.Width(text)-lipgloss.Width(end), 0))
}

// alarmLine is for an order that landed in the other mode. It has a line of its own,
// so that nothing else can cover it. The account that has the order comes first: the rest
// can be cut, and what follows names the mode that it was meant for.
func (m *shell) alarmLine(f Frame) string {
	for _, r := range f.Tickets.Reports {
		if r.State == ticket.WrongMode {
			n, reached := reportNotice(f, r), ""
			if got := r.Result.Mode; got != trade.ModeUnknown && got != r.Mode {
				reached = "REACHED " + strings.ToUpper(string(got)) + "  "
			}
			return m.theme.Alarm.Render(Between(" ALARM  "+reached+n.text, "  (dismiss it under 4 Orders) ", m.width))
		}
	}
	return ""
}
