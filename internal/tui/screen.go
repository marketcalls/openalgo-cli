package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	tea "charm.land/bubbletea/v2"
	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// The smallest window that shows everything a trader must see.
const (
	minWidth  = 80
	minHeight = 24
)

// View draws the newest state. A panic in it must not end the program.
func (m *model) View() (v tea.View) {
	defer func() {
		if r := recover(); r != nil {
			if m.failures < 5 { // it is drawn many times a second
				m.failed("drawing", r)
			}
			v = m.view("The screen cannot be drawn. Stops keep running.\nx closes the selected position, F6 closes all, q quits.")
		}
		m.ready = time.Now()
		m.gate.handled(m.ready)
	}()
	return m.view(m.plain(strings.Join(m.page(), "\n")))
}

func (m *model) view(content string) tea.View {
	v := tea.NewView(content)
	v.AltScreen = true
	v.ReportFocus = true
	if m.theme.ground != nil { // the library gives the terminal its own colors back
		v.BackgroundColor, v.ForegroundColor = m.theme.ground, m.theme.text
		m.recolored.Store(true)
	}
	// Take the wheel, so that the terminal does not turn it into arrow keys.
	v.MouseMode = tea.MouseModeCellMotion
	// Ask for repeats and releases of every key. A terminal that knows these
	// answers with a KeyboardEnhancementsMsg; without one, held keys are measured.
	v.KeyboardEnhancements = tea.KeyboardEnhancements{
		ReportEventTypes: true, ReportAllKeysAsEscapeCodes: m.allKeys, ReportAssociatedText: m.allKeys,
	}
	return v
}

// page returns the whole screen, one string per line, each as wide as the
// window.
func (m *model) page() []string {
	if m.width < 1 || m.height < 1 {
		return nil // the size is not known yet
	}
	m.applyTheme()
	if m.tooSmall() {
		return m.smallPage()
	}
	rows := []string{m.header(), m.bar()}
	if a := m.alarm(); a != nil {
		return append(rows, m.alarmPage(*a, m.height-2)...)
	}
	rows = append(rows, m.body()...)

	var box []string
	switch {
	case m.question() != nil:
		box = m.questionBox(*m.question(), m.width-4)
	case m.popup != nil:
		box = m.popup.view(m, m.width-4, m.height-3)
	default:
		return rows
	}
	if p, ok := m.snap.Position(m.snap.Selected); ok && p.Mode == m.snap.Mode && m.snap.HeldBy == nil && !m.typing() && !m.choosingTheme() {
		// The box can hide the position, and x closes it all the same.
		rows[len(rows)-1] = left(" "+m.theme.key.Render("x")+" closes "+quantity(p.Quantity)+" "+label(p.Instrument, m.snap.Setup), m.width)
	}
	// The first two lines stay in view: they say whether keys are orders.
	top := 2 + max(m.height-2-len(box), 0)/3
	return place(rows, box, top, (m.width-lipgloss.Width(box[0]))/2)
}

// header says which account, mode and symbol this is.
func (m *model) header() string {
	t, s := m.theme, m.snap
	bar := t.frameOff.Render(" │ ")

	mode := t.quiet.Render(" MODE NOT KNOWN ")
	switch s.Mode {
	case trade.ModeLive:
		mode = t.live.Render(" LIVE ")
	case trade.ModeSandbox:
		mode = t.sandbox.Render(" SANDBOX ")
	}
	if s.Switch.Running {
		mode = t.quiet.Render(" SWITCHING ")
	}
	broker := orUnknown(s.Broker)
	broker = left(broker, min(lipgloss.Width(broker), 12))

	setup := s.Setup
	name := flat(setup.Name)
	switch {
	case setup.Kind == engine.SetupNone:
		name = "nothing open"
	case s.Ladder != nil:
		name = t.bold.Render(name) + " " + flat(setup.Exchange) + " " + price(s.Ladder.Reference, s.Ladder.ReferencePrice.Last)
		if s.Ladder.ReferencePrice.Stale {
			name += t.warn.Render(" old")
		}
	default:
		name = t.bold.Render(name) + " " + flat(setup.Exchange)
	}
	if setup.Market == market.MarketClosed {
		name += t.warn.Render(" closed")
	}
	expiry := ""
	if !setup.Expiry.IsZero() {
		expiry = setup.Expiry.Compact()
	}
	parts := []string{broker, mode, name, expiry, flat(string(setup.Product)), m.feed()}
	day := "  " + m.day() + " "
	for _, spare := range []int{-1, 0, 4, 3} { // when it is too long, the broker goes first
		if spare >= 0 {
			parts[spare] = ""
		}
		line := " " + strings.Join(slices.DeleteFunc(slices.Clone(parts), func(p string) bool { return p == "" }), bar)
		if lipgloss.Width(line)+lipgloss.Width(day) <= m.width || spare == 3 {
			return between(line, day, m.width)
		}
	}
	return ""
}

func (m *model) feed() string {
	t, feed := m.theme, m.snap.Feed
	switch {
	case feed.Status == stream.Refused:
		return t.warn.Render("feed refused")
	case feed.Status == stream.Connecting:
		return t.warn.Render("feed down")
	case feed.FromQuotes:
		return t.warn.Render("feed slow")
	}
	return t.gain.Render("feed ok")
}

// day is the profit and loss of the day, one amount for each currency.
func (m *model) day() string {
	t, s := m.theme, m.snap
	var amounts []string
	for _, a := range s.Day {
		text := plus(a.Amount) + market.Lookup(s.Setup.Exchange).FormatNumber(a.Amount, 0)
		if len(s.Day) > 1 {
			text += " " + flat(a.Currency)
		}
		amounts = append(amounts, t.amount(a.Amount.Sign()).Render(text))
	}
	if len(amounts) == 0 {
		return t.dim.Render("day " + unknown)
	}
	about := "" // something could not be counted
	if s.DayPartial {
		about = "~"
	}
	return t.dim.Render("day "+about) + strings.Join(amounts, " ")
}

// amount is the style of a profit or a loss.
func (t theme) amount(sign int) lipgloss.Style {
	switch {
	case sign > 0:
		return t.gain
	case sign < 0:
		return t.loss
	}
	return t.plain
}

// bar says whether keys are orders. It is the one line that must never be wrong.
func (m *model) bar() string {
	t, s := m.theme, m.snap
	kind, lots := entryKind(s), ""
	if s.Setup.Kind != engine.SetupNone {
		lots = fmt.Sprintf("  lots %d (%s)", s.Setup.Lots, pressQuantity(s.Setup))
	}
	switch {
	case m.stale():
		text := " NOT WORKING  No answer for " + since(m.snap.At, m.now) + ". Stops may not run. Check your broker."
		if s.At.IsZero() {
			text = " NOT WORKING  The engine has not started. No stop is running."
		}
		return t.alarm.Render(left(text, m.width))
	case s.HeldBy != nil:
		if s.HolderEnded {
			return t.alarm.Render(left(" WATCHING ONLY  The other terminal has ended, no stop runs. Quit, start again.", m.width))
		}
		name := holderName(s)
		name = strings.ToUpper(name[:1]) + name[1:]
		text := " WATCHING ONLY  " + name + " trades here"
		if !s.HeldBy.StartedAt.IsZero() {
			text += " since " + s.HeldBy.StartedAt.Local().Format("15:04")
		}
		return t.quiet.Render(left(text+". No orders, no stops.", m.width))
	case s.Switch.Running:
		return m.switchBar()
	case s.Activation.On:
		mode, real := "LIVE", ", real orders"
		if s.Mode == trade.ModeSandbox {
			mode, real = "SANDBOX", ", no real orders"
		}
		text, rest := "", ""
		for _, try := range [][2]string{ // what goes first when it gets tight; the kind never does
			{" KEYBOARD SCALPING ON   " + mode + real, "       "},
			{" SCALPING ON   " + mode + real, "       "},
			{" SCALPING ON   " + mode + real, "  "},
			{" SCALPING ON   " + mode, "  "},
		} {
			if text, rest = try[0], "  "+kind+lots+try[1]+"Esc = off "; lipgloss.Width(text+rest) <= m.width {
				break
			}
		}
		return t.bar(s.Mode).Render(between(text, rest, m.width))
	}

	why, how := s.Activation.OffText, "       a = on "
	if s.Activation.Blocked != "" {
		why, how = "Not now: "+s.Activation.Blocked, " "
	}
	if s.EntryCapUnread {
		kind = t.warn.Render(kind)
	}
	text, rest := "", ""
	for _, try := range [][2]string{{" KEYBOARD SCALPING OFF", lots}, {" KEYBOARD SCALPING OFF", ""}, {" SCALPING OFF", ""}} { // the reason matters more
		text, rest = t.bold.Render(try[0])+"   "+t.dim.Render(flat(why)), "  "+kind+try[1]+t.key.Render(how)
		if lipgloss.Width(text+rest) <= m.width {
			break
		}
	}
	return between(text, rest, m.width)
}

func pressQuantity(s engine.Setup) string {
	for _, p := range s.Panels {
		if p.Quantity.IsPositive() {
			return p.Quantity.String()
		}
	}
	return "?"
}

// ---------------------------------------------------------------------------
// The plan of the main screen
// ---------------------------------------------------------------------------

type chartPlace uint8

const (
	chartNone   chartPlace = iota
	chartBeside            // to the right of everything else
	chartBelow             // between the panels and the positions
	chartAlone             // instead of the panels and the books, which shrink to a line each
)

// The least a chart needs to say anything.
const (
	chartRows = 9
	besideMin = 150
	belowMin  = 34
)

// layout is how many lines each part gets, and how wide the left side is.
type layout struct {
	chart    chartPlace
	main     int // the width of the left side with its borders
	panels   int
	chartRow int // the height of the chart
	books    int // positions
	orders   int
	messages int
	hints    int
}

// roomy reports whether a chart fits beside or below the rest.
func (m *model) roomy() bool { return m.width >= besideMin || m.height >= belowMin }

func (m *model) chartVisible() bool {
	switch {
	case m.width < 1, m.tooSmall(), m.snap.Setup.Kind == engine.SetupNone:
		return false
	case m.roomy():
		return m.wantChart
	}
	return m.fullChart
}

func (m *model) toggleChart() {
	if m.roomy() {
		m.wantChart = !m.wantChart
	} else {
		m.fullChart = !m.fullChart
	}
}

// updateChart tells the engine whether anyone is looking at the chart, so that
// no history is read for nothing.
func (m *model) updateChart() {
	if m.width < 1 || m.snap.Setup.Kind == engine.SetupNone {
		return
	}
	if on := m.chartVisible(); on != m.toldChart && m.engine.Send(engine.ShowChart{On: on}) {
		m.toldChart = on
	}
}

func (m *model) layout() layout {
	l := layout{main: m.width, hints: 2}
	if m.width >= besideMin {
		l.hints = 1
	}
	body := m.height - 2 - l.hints
	if m.chartVisible() {
		switch {
		case m.width >= besideMin:
			l.chart, l.main = chartBeside, max(m.width*45/100, minWidth)
		case m.roomy():
			l.chart = chartBelow
		default:
			l.chart = chartAlone
		}
	}

	const panels, books, orders, messages = 5, 4, 4, 2
	switch l.chart {
	case chartAlone:
		l.panels, l.books, l.orders, l.messages = 2, 1, 1, 1
		l.chartRow = body - 4 - 5 // four lines of the frame
		return l
	case chartBelow:
		body-- // one more line of the frame
	}
	extra := body - 5 - panels - books - orders - messages
	if l.chart == chartBelow {
		extra -= chartRows
		l.chartRow = chartRows + extra*6/10
		extra -= extra * 6 / 10
	}
	morePanels := min(extra*3/10, 6) &^ 1
	moreMessages := min(extra/6, 3)
	moreBooks := min((extra-morePanels-moreMessages)*4/10, 8)
	l.panels, l.messages, l.books = panels+morePanels, messages+moreMessages, books+moreBooks
	l.orders = orders + extra - morePanels - moreMessages - moreBooks
	if l.chart == chartBeside {
		l.chartRow = body - 2
	}
	return l
}

// body draws everything below the first two lines.
func (m *model) body() []string {
	l := m.layout()
	b, style := m.mainFrame()
	side := style.Render(b.v)
	inner := l.main - 2

	var rows []string
	add := func(lines []string, height int) {
		for i := range height {
			line := ""
			if i < len(lines) {
				line = lines[i]
			}
			rows = append(rows, side+left(line, inner)+side)
		}
	}

	if l.chart == chartAlone {
		rows = append(rows, rule(b, style, b.tl, b.tr, l.main, caption(2, setupLabel(m.snap.Setup), m.theme.bold)))
		add(m.panelLines(inner), l.panels)
		rows = append(rows, m.chartRule(b, style, b.l, b.r, l.main))
		add(m.chartLines(inner, l.chartRow), l.chartRow)
		rows = append(rows, m.positionRule(b, style, l.main))
		add(m.positionLines(inner, l.books), l.books)
		add(m.orderLines(inner, l.orders), l.orders)
		add(m.messageLines(inner, l.messages), l.messages)
		return append(append(rows, rule(b, style, b.bl, b.br, l.main, m.lossMarks(l.main, 0)...)), m.hints(l.hints)...)
	}

	panelMarks, panels, joints := m.panels(b, style, inner, l.panels)
	rows = append(rows, rule(b, style, b.tl, b.tr, l.main, panelMarks...))
	add(panels, l.panels)
	if l.chart == chartBelow {
		rows = append(rows, m.chartRule(b, style, b.l, b.r, l.main, joints...))
		add(m.chartLines(inner, l.chartRow), l.chartRow)
		joints = nil
	}
	rows = append(rows, m.positionRule(b, style, l.main, joints...))
	add(m.positionLines(inner, l.books), l.books)
	rows = append(rows, m.orderRule(b, style, l.main))
	add(m.orderLines(inner, l.orders), l.orders)
	rows = append(rows, rule(b, style, b.l, b.r, l.main, append(m.lossMarks(l.main, len(" MESSAGES ")), caption(2, "MESSAGES", m.theme.dim))...))
	add(m.messageLines(inner, l.messages), l.messages)
	rows = append(rows, rule(b, style, b.bl, b.br, l.main))

	if l.chart == chartBeside {
		width := m.width - l.main
		right := []string{m.chartRule(b, style, b.tl, b.tr, width)}
		for _, line := range m.chartLines(width-2, l.chartRow) {
			right = append(right, side+line+side)
		}
		right = append(right, rule(b, style, b.bl, b.br, width))
		for i := range rows {
			rows[i] += right[i]
		}
	}
	return append(rows, m.hints(l.hints)...)
}

// ---------------------------------------------------------------------------
// The keys at the bottom
// ---------------------------------------------------------------------------

var (
	tradeHints = [][2]string{
		{"[ ]", "strike"}, {"+ -", "lots"}, {"x", "close"}, {"h", "half"}, {"r", "reverse"}, {"F6", "close all"}, {"F7", "cancel"},
	}
	moreHints = [][2]string{
		{"Tab", "next"}, {"s", "stops"}, {"/", "symbol"}, {"e", "expiry"}, {"p", "product"}, {"c", "chart"}, {"?", "help"}, {"q", "quit"},
	}
)

// quitHints say where q goes when the trading terminal has opened the scalper. The longest
// one that cuts nothing is used, and the last is as short as "quit".
var quitHints = []string{"back to the terminal", "terminal", "back"}

func (m *model) hints(lines int) []string {
	drawn := m.hintLines("quit", lines)
	if m.fromTerminal {
		for _, quit := range quitHints {
			drawn = m.hintLines(quit, lines)
			if !slices.ContainsFunc(drawn, func(line string) bool { return lipgloss.Width(line) > m.width }) {
				break
			}
		}
	}
	for i, line := range drawn {
		drawn[i] = left(line, m.width)
	}
	return drawn
}

// hintLines are the keys in one or two lines, which can be too long.
func (m *model) hintLines(quit string, lines int) []string {
	draw := func(list [][2]string) string {
		text := " "
		for _, k := range list {
			if m.snap.Setup.Kind == engine.SetupSingle && (k[1] == "strike" || k[1] == "expiry") {
				continue // it has neither
			}
			if k[0] == "q" {
				k[1] = quit
			}
			text += m.theme.key.Render(k[0]) + " " + m.theme.dim.Render(k[1]) + "  "
		}
		return strings.TrimRight(text, " ")
	}
	if lines == 1 {
		return []string{draw(tradeHints) + "  " + draw(moreHints)}
	}
	return []string{draw(tradeHints), draw(moreHints)}
}
