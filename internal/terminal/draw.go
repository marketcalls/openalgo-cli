package terminal

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// spot is the inside of a pane or an overlay on the screen. Its border and one blank
// cell on both sides are around it.
type spot struct{ x, y, width, height int }

func (s spot) inside(x, y int) bool {
	return x >= s.x && x < s.x+s.width && y >= s.y && y < s.y+s.height
}

// around is inside, or on the border.
func (s spot) around(x, y int) bool {
	return spot{s.x - 2, s.y - 1, s.width + 4, s.height + 2}.inside(x, y)
}

// tab is where the name of a workspace is on its line.
type tab struct{ index, from, to int }

// View draws the newest state, if anything has changed since the last time. A panic
// in it does not end the program.
func (m *shell) View() (v tea.View) {
	defer func() {
		if r := recover(); r != nil {
			m.failures[""]++
			if m.failures[""] <= 5 {
				m.logPanic("drawing", r)
			}
			m.page = "The screen cannot be drawn. Orders are not affected. ctrl+c quits."
			v = tea.NewView(m.page)
			v.AltScreen = true
		}
		m.ready = time.Now()
		m.gate.handled(m.ready)
	}()
	if m.dirty {
		m.dirty = false
		m.page = strings.Join(m.draw(), "\n")
	}
	v = tea.NewView(m.page)
	v.AltScreen = true
	if m.theme.Ground != nil { // the library gives the terminal its own colors back
		v.BackgroundColor, v.ForegroundColor = m.theme.Ground, m.theme.Text
		m.recolored.Store(true)
	}
	if m.cfg.Prefs.Get().Mouse {
		v.MouseMode = tea.MouseModeCellMotion
	}
	// Ask for repeats and releases of every key. A terminal that knows these answers
	// with a KeyboardEnhancementsMsg.
	v.KeyboardEnhancements = tea.KeyboardEnhancements{
		ReportEventTypes: true, ReportAllKeysAsEscapeCodes: m.allKeys, ReportAssociatedText: m.allKeys,
	}
	return v
}

// haltedAfter is the age of a snapshot that shows that nothing makes new ones any more.
// The desk makes one at least every second.
const haltedAfter = 3 * time.Second

// halted reports whether the figures stand still because of a fault in this program. The
// clock on the screen goes on then, so nothing else would show it.
func halted(f Frame) bool { return f.Now.Sub(f.Desk.At) > haltedAfter }

// aged makes the figures of a program that stands still look as old as they are: every
// price is marked as old, no profit as live, and the mode is not named for longer than
// an answer about it is believed.
func aged(f Frame) Frame {
	if !halted(f) {
		return f
	}
	s := *f.Desk
	s.Prices, s.Depth = maps.Clone(s.Prices), maps.Clone(s.Depth)
	for ref, price := range s.Prices {
		price.Stale = price.Last.IsPositive()
		s.Prices[ref] = price
	}
	for ref, depth := range s.Depth {
		depth.Stale = !depth.At.IsZero()
		s.Depth[ref] = depth
	}
	s.Positions.Rows = slices.Clone(s.Positions.Rows)
	for i := range s.Positions.Rows {
		s.Positions.Rows[i].Live = false
	}
	if f.Now.Sub(s.Server.ModeAt) >= desk.UnreachableAfter {
		s.Server.Mode = trade.ModeUnknown
	}
	f.Desk = &s
	return f
}

// quietAfter is how long nothing may be heard of a price before its age is shown where
// an order is decided. The desk asks for a quote of those sooner.
const quietAfter = 15 * time.Second

// ageOf says how old a price or an order book is when that matters: "from 40s ago", or
// "". A price that is only quiet keeps its color. Its instrument may just not trade, and
// nothing is broken then.
func (f Frame) ageOf(ref market.Ref, at time.Time, stale bool) string {
	age := f.Now.Sub(at)
	quiet := !at.IsZero() && age >= quietAfter && f.Desk.Markets[ref.Exchange] == market.MarketOpen
	if !stale && !quiet {
		return ""
	}
	return "from " + Age(age) + " ago"
}

// draw returns the whole screen, one string for each line, each as wide as the
// window, and tells the desk what is on it.
func (m *shell) draw() []string {
	if m.width < 1 || m.height < 1 {
		return nil // the size is not known yet
	}
	m.applyTheme()
	f := m.drawn()
	m.endForms(f.Desk.Server, f.Tickets.Switch) // before any of it is drawn under the new mode
	f = aged(f)
	if m.tooSmall() {
		m.watch(f, desk.Needs{})
		return m.plain(m.smallPage(f))
	}

	rows := []string{m.statusLine(f), m.workspaceLine()}
	if alarm := m.alarmLine(f); alarm != "" {
		rows = append(rows, alarm)
	}
	top, height := len(rows), m.height-len(rows)-2
	area := Workspaces()[m.workspace].Area
	if m.single() {
		area = pane(1, m.focused())
	}
	var needs []desk.Needs
	rows = append(rows, m.drawArea(f, area, 0, top, m.width, height, &needs)...)
	rows = append(rows, m.noticeLine(f), m.keyLine(f.Private))

	if l := m.top(); l != nil {
		m.placeLayer(l)
		rows = place(rows, m.drawLayer(f, l), l.at.x-2, l.at.y-1)
	}
	var above []desk.Needs
	for _, l := range slices.Backward(m.layers) {
		m.guard(l.id, "its needs", func() { above = append(above, l.panel.Needs(m.inLayer(f, l))) })
	}
	m.watch(f, append(above, needs...)...)
	return m.plain(rows)
}

// watch tells the desk what is on screen, when that has changed, and what alerts
// wait for.
func (m *shell) watch(f Frame, needs ...desk.Needs) {
	merged := desk.Merge(append([]desk.Needs{{Alerts: f.Alerts.Waiting()}}, needs...)...)
	form := slices.ContainsFunc(m.layers, func(l *layer) bool { return l.id == PanelTicket || l.id == PanelReview })
	merged.Closely = merged.Closely || form || f.Tickets.Waiting()
	if slices.ContainsFunc(f.Tickets.Reports, func(r ticket.Report) bool { return r.Left > 0 && !elsewhere(f, r) && !m.dismissed[leftID(r)] }) {
		merged.Topics |= desk.TopicOrders | desk.TopicGTTs // the notice says where they are, and ends with them
	}
	if m.watched && merged.Equal(m.needs) {
		return
	}
	m.needs, m.watched = merged, true
	m.cfg.Desk.Watch(merged)
}

// ---------------------------------------------------------------------------
// The panes
// ---------------------------------------------------------------------------

// drawArea draws an area and everything in it as exactly height lines of exactly
// width cells, and collects what its panes need, the focused one first.
func (m *shell) drawArea(f Frame, a Area, x, y, width, height int, needs *[]desk.Needs) []string {
	if len(a.Parts) == 0 {
		return m.drawPane(f, a.Panel, spot{x + 2, y + 1, width - 4, height - 2}, needs)
	}
	total, before := 0, 0
	for _, part := range a.Parts {
		total += part.Share
	}
	rows := make([]string, 0, height)
	for i, part := range a.Parts {
		size := width
		if !a.Across {
			size = height
		}
		from, to := size*before/total, size*(before+part.Share)/total
		before += part.Share
		if !a.Across {
			rows = append(rows, m.drawArea(f, part, x, y+from, width, to-from, needs)...)
			continue
		}
		lines := m.drawArea(f, part, x+from, y, to-from, height, needs)
		if i == 0 {
			rows = lines
			continue
		}
		for n := range rows {
			rows[n] += lines[n]
		}
	}
	return rows
}

func (m *shell) drawPane(f Frame, id PanelID, at spot, needs *[]desk.Needs) []string {
	m.spots[id] = at
	in := m.inPane(f, id)
	lines, caption, need := m.drawPanel(in, id, m.panels[id])
	if id == m.focused() {
		*needs = slices.Insert(*needs, 0, need)
	} else {
		*needs = append(*needs, need)
	}

	title := m.theme.Bold.Render(m.specs[id].Title)
	if m.single() {
		title = m.paneNames(id)
	}
	if caption != "" {
		title += "  " + caption
	}
	style, b := m.theme.Border, thin
	if id == m.focused() {
		style, b = m.theme.Focused, thick
	}
	return box(b, style, title, "", lines, at.width)
}

// paneNames names all panes of the workspace while only one is on screen.
func (m *shell) paneNames(shown PanelID) string {
	var names []string
	for _, id := range Workspaces()[m.workspace].Area.Panels() {
		name := m.theme.Dim.Render(m.specs[id].Title)
		if id == shown {
			name = m.theme.Bold.Render("[" + m.specs[id].Title + "]")
		}
		names = append(names, name)
	}
	return strings.Join(names, "  ")
}

// drawPanel lets a panel draw itself, and makes sure that it fills its rectangle.
func (m *shell) drawPanel(f Frame, id PanelID, p Panel) (lines []string, caption string, needs desk.Needs) {
	drawn := ""
	ok := m.guard(id, "drawing", func() {
		drawn = p.View(f)
		if c, ok := p.(Captioned); ok {
			caption = Flat(c.Caption(f))
		}
		needs = p.Needs(f)
	})
	if !ok {
		drawn = "This part has failed. The reason is in the log.\nThe others go on, and orders are not affected."
	}
	return strings.Split(Block(strings.Split(drawn, "\n"), f.Width, f.Height), "\n"), caption, needs
}

// ---------------------------------------------------------------------------
// Overlays
// ---------------------------------------------------------------------------

// placeLayer works out where an overlay goes. The first line of the screen always
// stays in view, since it says LIVE or SANDBOX.
func (m *shell) placeLayer(l *layer) {
	width, height := min(l.width, m.width-6), min(l.height, m.height-4)
	l.at = spot{x: (m.width - width) / 2, y: 2 + (m.height-3-height)/3, width: width, height: height}
}

func (m *shell) drawLayer(f Frame, l *layer) []string {
	in := m.inLayer(f, l)
	failures := m.failures[l.id]
	lines, caption, _ := m.drawPanel(in, l.id, l.panel)
	if asksBeforeSending(l.id) {
		l.failed = m.failures[l.id] != failures
		if mark := markOfLayer(f, l, lines); mark != l.seen {
			l.seen, l.seenAt = mark, m.now
		}
	}
	title := m.theme.Bold.Render(l.title)
	if caption != "" {
		title += "  " + caption
	}
	hints := m.hints(l.panel.Actions())
	return box(thick, m.theme.Focused, title, fitHints(hints, []string{m.hint("esc", "close")}, l.at.width), lines, l.at.width)
}

// place puts a box over a page. Both are made of whole lines.
func place(page, box []string, x, y int) []string {
	out := slices.Clone(page)
	for i, line := range box {
		if row := y + i; row >= 0 && row < len(out) {
			under := out[row]
			end := x + lipgloss.Width(line)
			out[row] = ansi.Cut(under, 0, x) + ansi.ResetStyle + line + ansi.Cut(under, end, lipgloss.Width(under))
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Boxes
// ---------------------------------------------------------------------------

type border struct{ h, v, tl, tr, bl, br string }

// The focused pane has the thick border, so that it shows without color.
var (
	thin  = border{"─", "│", "┌", "┐", "└", "┘"}
	thick = border{"━", "┃", "┏", "┓", "┗", "┛"}
)

// box draws a border around lines of this width, with one blank cell on both sides,
// a title in the first line and a foot in the last.
func box(b border, style lipgloss.Style, title, foot string, lines []string, width int) []string {
	rule := func(left, right, text string) string {
		if text == "" {
			return style.Render(left + strings.Repeat(b.h, width+2) + right)
		}
		if lipgloss.Width(text) > width-2 {
			text = ansi.Truncate(text, max(width-2, 0), "…")
		}
		rest := max(width-1-lipgloss.Width(text), 0)
		return style.Render(left+b.h) + " " + text + " " + style.Render(strings.Repeat(b.h, rest)+right)
	}
	side := style.Render(b.v)
	out := make([]string, 0, len(lines)+2)
	out = append(out, rule(b.tl, b.tr, title))
	for _, line := range lines {
		out = append(out, side+" "+line+" "+side)
	}
	return append(out, rule(b.bl, b.br, foot))
}

// asciiSigns replaces what a terminal without line characters cannot draw.
var asciiSigns = strings.NewReplacer(
	"─", "-", "│", "|", "┌", "+", "┐", "+", "└", "+", "┘", "+",
	"━", "=", "┃", "#", "┏", "#", "┓", "#", "┗", "#", "┛", "#", "…", ".",
)

// plain makes the page fit for a terminal that knows only ASCII.
func (m *shell) plain(rows []string) []string {
	if m.ascii {
		for i := range rows {
			rows[i] = asciiSigns.Replace(rows[i])
		}
	}
	return rows
}

// ---------------------------------------------------------------------------
// The first two lines
// ---------------------------------------------------------------------------

// statusLine says the mode, what is wrong with the connections, and the profit.
func (m *shell) statusLine(f Frame) string {
	t := m.theme
	server := f.Desk.Server
	parts := []statusPart{{t.Server(server), 0}, {Flat(server.Broker), 4}}
	add := func(rank int, text string) { parts = append(parts, statusPart{text, rank}) }
	if f.Tickets.HeldBy != nil {
		add(0, t.Warn.Render("WATCHING ONLY"))
	}
	switch server.Reach {
	case desk.Starting:
		add(0, t.Dim.Render("connecting to OpenAlgo"))
	case desk.Down:
		add(0, t.Alarm.Render(" OpenAlgo does not answer, "+Age(f.Now.Sub(server.Since))+" "))
	case desk.Refused:
		add(0, t.Alarm.Render(strings.TrimRight(" refused: "+Flat(server.Message), ": ")+" "))
	}
	switch feed := f.Desk.Feed; {
	case halted(f):
		add(0, t.Alarm.Render(" the figures have stopped, "+Age(f.Now.Sub(f.Desk.At))+" old "))
	case feed.Status == stream.Connected && !feed.Silent:
		add(3, "prices live")
	case feed.Status == stream.Connected:
		add(1, t.Warn.Render("live prices silent"))
	case feed.Status == stream.Refused:
		add(1, t.Warn.Render("live prices refused"))
	default:
		add(1, t.Warn.Render("no live prices"))
	}
	if server.SlowedUntil.After(f.Now) {
		add(2, t.Warn.Render("slowed, figures are older"))
	}
	profit := profitLine(f)
	if halted(f) {
		profit += t.Warn.Render(" old")
	}
	add(1, profit)
	if f.Private {
		add(3, t.Key.Render("figures hidden"))
	}

	clock := " " + t.Dim.Render(f.Now.Format("15:04:05 MST")) + " "
	line := ""
	for rank := 4; rank >= 0; rank-- { // the least important part goes first
		line = ""
		for _, part := range parts {
			if part.text != "" && part.rank <= rank {
				line += "   " + part.text
			}
		}
		line = " " + strings.TrimPrefix(line, "   ")
		if lipgloss.Width(line)+lipgloss.Width(clock) <= m.width {
			break
		}
	}
	return Between(line, clock, m.width)
}

// statusPart is one piece of the first line. A lower rank stays longer when there is
// little room, and 0 is never left out.
type statusPart struct {
	text string
	rank int
}

// profitLine is the profit of all positions, one amount for each currency.
func profitLine(f Frame) string {
	switch positions := f.Desk.Positions; {
	case f.Private:
		return "P&L " + Masked
	case positions.At.IsZero():
		return "P&L " + Unknown
	case len(positions.Rows) == 0:
		return "no positions"
	default:
		totals := positionTotals(f)
		if len(totals) == 0 {
			totals = []string{Unknown}
		}
		text := "P&L " + strings.Join(totals, "  ")
		if n := positions.NotAdded; n > 0 { // the positions pane says why
			text += f.Theme.Warn.Render(fmt.Sprintf(" + %d not added", n))
		}
		return text
	}
}

// workspaceLine names the workspaces, in full when there is room.
func (m *shell) workspaceLine() string {
	for _, long := range []bool{true, false} {
		line, tabs := "", []tab(nil)
		for i, w := range Workspaces() {
			name := w.Key
			if long || i == m.workspace {
				name += " " + w.Name
			}
			from := lipgloss.Width(line)
			if i == m.workspace {
				line += m.theme.Bold.Render("[" + name + "]")
			} else {
				line += " " + name + " "
			}
			tabs = append(tabs, tab{i, from, lipgloss.Width(line)})
			if long {
				line += "  "
			}
		}
		if lipgloss.Width(line) <= m.width || !long {
			m.tabs = tabs
			return Left(line, m.width)
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// The keys at the bottom
// ---------------------------------------------------------------------------

// keyLabel is a key as it is written on the screen.
func keyLabel(key string) string {
	switch key {
	case "pgup":
		return "page up"
	case "pgdown":
		return "page down"
	}
	return key
}

func (m *shell) hint(key, what string) string {
	return m.theme.Key.Render(keyLabel(key)) + " " + m.theme.Dim.Render(what)
}

// hints writes the actions that have a short name, each with its first key.
func (m *shell) hints(actions []Action) []string {
	var hints []string
	for _, a := range actions {
		if a.Short != "" && len(a.Keys) > 0 {
			hint := m.hint(a.Keys[0], a.Short)
			if a.Other != "" {
				hint = m.theme.Key.Render(keyLabel(a.Other)) + " " + hint
			}
			hints = append(hints, hint)
		}
	}
	return hints
}

// fitHints writes as many of the first list as there is room for, and all of the
// last.
func fitHints(first, last []string, width int) string {
	const gap = "   "
	end := strings.Join(last, gap)
	line := ""
	for _, hint := range first {
		if lipgloss.Width(line+hint+gap+end) > width {
			break
		}
		line += hint + gap
	}
	return line + end
}

// keyLine lists the keys that matter now.
func (m *shell) keyLine(private bool) string {
	named := map[string]string{}
	for _, g := range Globals() {
		key := g.Keys[0]
		if len(m.layers) > 0 {
			key = g.Keys[len(g.Keys)-1] // a letter may be needed for a text
		}
		if g.ID == GlobalPrivate && private {
			g.Short = "show"
		}
		named[g.ID] = m.hint(key, g.Short)
	}
	if len(m.layers) > 0 {
		return Left(" "+fitHints(nil, []string{named[GlobalBack], named[GlobalPrivate] + m.theme.Dim.Render(" figures"), named[GlobalLeave]}, m.width-2), m.width)
	}
	// The keys of the pane come before those that are the same everywhere.
	first := append([]string{named[GlobalBuy], named[GlobalSell]}, m.hints(m.panels[m.focused()].Actions())...)
	first = append(first, named[GlobalFind], named[GlobalAlert])
	last := []string{named[GlobalPrivate], named[GlobalMenu], named[GlobalHelp]}
	if m.single() {
		last = slices.Insert(last, 0, named[GlobalNext])
	} else {
		first = append(first, named[GlobalZoom])
		last = append(last, named[GlobalQuit])
	}
	return Left(" "+fitHints(first, last, m.width-2), m.width)
}

// ---------------------------------------------------------------------------
// A window that is too small
// ---------------------------------------------------------------------------

func (m *shell) smallPage(f Frame) []string {
	lines := []string{
		m.theme.Server(f.Desk.Server), "",
		"This window is too small.",
		fmt.Sprintf("It has %d by %d,", m.width, m.height),
		fmt.Sprintf("and needs %d by %d.", MinWidth, MinHeight),
		"", "q quits.",
	}
	return strings.Split(Block(lines, m.width, m.height), "\n")
}

// plainTerminal reports whether a terminal knows only ASCII.
func plainTerminal(env []string) bool {
	value := map[string]string{}
	for _, entry := range env {
		if name, v, ok := strings.Cut(entry, "="); ok {
			value[name] = v
		}
	}
	if value["TERM"] == "linux" {
		return true
	}
	for _, name := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if v := value[name]; v != "" {
			v = strings.ToUpper(v)
			return !strings.Contains(v, "UTF-8") && !strings.Contains(v, "UTF8")
		}
	}
	return false
}

// positionTotals writes the sum of the profits for each currency that is known.
// Amounts without one cannot be added to anything.
func positionTotals(f Frame) (totals []string) {
	for _, total := range f.Desk.Positions.Totals {
		if total.Currency == "" {
			continue
		}
		exchange := ""
		for _, row := range f.Desk.Positions.Rows {
			if row.Instrument.Currency == total.Currency {
				exchange = row.Exchange
			}
		}
		text := Amount(exchange, decimal.NewNullDecimal(total.Amount)) + " " + Flat(total.Currency)
		if !total.Complete {
			text += "*" // the positions pane says why
		}
		totals = append(totals, f.Theme.Signed(total.Amount.Sign()).Render(text))
	}
	return totals
}
