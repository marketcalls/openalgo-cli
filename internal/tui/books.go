package tui

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// column is one column of a table. Numbers are on the right, so that they do not
// jump when they change.
type column struct {
	title string
	width int
	text  bool // written from the left
}

const (
	// widestName is as wide as the name of an instrument needs to be.
	widestName = 28
	// reasonWidth is the least room worth giving to the reason beside an order.
	// Without it the reason has a line of its own.
	reasonWidth = 30
)

// fit makes every column of numbers wide enough for what is in it, so that all of
// them can be read. The room comes from the texts that need less than they have,
// then from such numbers, and then from the text at the end. A text that is too
// long takes what the other texts can spare, but nothing from the numbers, which
// would then move whenever it changes. A text that is not among the rows keeps
// its room.
func fit(columns []column, rows [][]string) []column {
	need, missing := make([]int, len(columns)), 0
	for i := range columns {
		c := &columns[i]
		for _, row := range rows {
			need[i] = widest(need[i], row[i])
		}
		if c.text && need[i] > 0 {
			need[i] = widest(need[i], c.title+" ")
		}
		if c.text || c.width == 0 {
			continue
		}
		need[i] = widest(need[i], c.title) + 1 // with the space before it
		if need[i] > c.width {
			missing += need[i] - c.width
			c.width = need[i]
		}
	}
	take := func(i, least int) {
		spare := max(min(missing, columns[i].width-least), 0)
		columns[i].width -= spare
		missing -= spare
	}
	for _, text := range []bool{true, false} {
		for i, c := range columns {
			if c.text == text && need[i] > 0 {
				take(i, need[i])
			}
		}
	}
	take(len(columns)-1, 0)
	for i := range columns {
		c := &columns[i]
		short := need[i] - c.width
		if !c.text || short <= 0 {
			continue
		}
		missing = short
		for j, other := range columns {
			if other.text && need[j] > 0 {
				take(j, need[j])
			}
		}
		c.width += short - missing
	}
	return columns
}

// titles places the title of each column in the line above a table.
func (t theme) titles(name string, columns []column) []mark {
	marks := []mark{caption(2, name, t.bold)}
	at := 1
	for _, c := range columns {
		if c.title != "" {
			from := at - 1
			if !c.text {
				from = at + c.width - lipgloss.Width(c.title) - 1
			}
			marks = append(marks, caption(from, c.title, t.dim))
		}
		at += c.width
	}
	return marks
}

// cell is one value of a table and how it looks.
type cell struct {
	text  string
	style lipgloss.Style
}

func tableRow(columns []column, cells []cell) string {
	var line strings.Builder
	for i, c := range cells {
		text := right(c.text, columns[i].width)
		if columns[i].text {
			text = left(c.text, columns[i].width)
		}
		line.WriteString(c.style.Render(text))
	}
	return line.String()
}

// ---------------------------------------------------------------------------
// Positions
// ---------------------------------------------------------------------------

// positionColumns is the plan of the table of positions, wide enough for the
// numbers that are in it now.
func (m *model) positionColumns(width int) []column {
	last, note, size, amount := 0, 12, 7, 12
	if width >= 100 {
		last, note, size, amount = 11, 16, 9, 15
	}
	name := width - size - 10 - last - amount - 10 - 10 - note
	if spare := name - widestName; spare > 0 {
		name, note = widestName, note+spare
	}
	columns := []column{
		{width: name, text: true},
		{title: "QTY", width: size},
		{title: "ENTRY", width: 10},
		{title: titleIf(last > 0, "LAST"), width: last},
		{title: "P&L", width: amount},
		{title: "STOP", width: 10},
		{title: "TARGET", width: 10},
		{width: note, text: true},
	}
	rows := make([][]string, 0, len(m.snap.Positions))
	for _, p := range m.snap.Positions {
		rows = append(rows, m.positionTexts(p, columns))
	}
	return fit(columns, rows)
}

// positionTexts writes the name and the numbers of a position into their columns.
func (m *model) positionTexts(p engine.Position, columns []column) []string {
	entry, stop, last := price(p.Instrument, p.Entry), price(p.Instrument, p.Stop.StopPrice), ""
	if p.Approximate {
		entry = "~" + entry
	}
	switch {
	case p.Stop.State == engine.StopWatching:
		stop = unknown // the other terminal knows
	case p.Stop.StopPrice.IsZero():
		stop = "none"
	}
	if columns[3].width > 0 {
		last = price(p.Instrument, p.Price.Last)
	}
	return []string{"   " + label(p.Instrument, m.snap.Setup), quantity(p.Quantity), entry, last, profit(p, columns[4].width-1), stop, price(p.Instrument, p.Stop.Target), ""}
}

func titleIf(show bool, title string) string {
	if show {
		return title
	}
	return ""
}

func (m *model) positionRule(b border, style lipgloss.Style, width int, joints ...mark) string {
	marks := m.theme.titles("POSITION", m.positionColumns(width-2))
	return rule(b, style, b.l, b.r, width, append(marks, joints...)...)
}

// positionLines lists the open positions. The selected one is always in view and
// has a line of its own that says what its stop is doing.
func (m *model) positionLines(width, height int) []string {
	t, s := m.theme, m.snap
	if len(s.Positions) == 0 {
		return []string{t.dim.Render("   no open position")}
	}
	columns := m.positionColumns(width)
	var lines []string
	from, acts := 0, m.modeOf(s.Selected)
	for _, p := range s.Positions {
		selected := p.Key == s.Selected && p.Mode == acts // it can be open in both modes
		if selected && height > 1 {
			from = max(len(lines)+2-height, 0)
		} else if selected {
			from = len(lines)
		}
		lines = append(lines, m.positionRow(p, columns, selected))
		if selected {
			for _, detail := range wrap(m.stopText(p), width-4, 1) {
				lines = append(lines, "   "+m.detailStyle(p).Render(detail))
			}
		}
	}
	end := min(from+height, len(lines))
	shown := lines[from:end]
	if hidden := len(lines) - end; hidden > 0 && height > 2 {
		shown = append(append([]string(nil), shown[:height-1]...), t.dim.Render(fmt.Sprintf("   %d more, Tab goes to the next", hidden+1)))
	}
	return shown
}

func (m *model) positionRow(p engine.Position, columns []column, selected bool) string {
	t, s := m.theme, m.snap
	n, name := m.positionTexts(p, columns), t.plain
	if selected {
		n[0], name = " >"+n[0][2:], t.pick
	}
	here := t.plain
	if p.Mode != s.Mode || p.Here.IsZero() {
		here = t.dim // not in play here
	}
	sign := p.PnL.Points.Decimal.Sign()
	if p.PnL.Money.Valid {
		sign = p.PnL.Money.Decimal.Sign()
	}
	note, noteStyle := m.positionNote(p)
	return tableRow(columns, []cell{
		{n[0], name},
		{n[1], here.Bold(true)},
		{n[2], here},
		{n[3], here},
		{n[4], t.amount(sign)},
		{n[5], here},
		{n[6], here},
		{"  " + note, noteStyle},
	})
}

// positionNote is the one word that matters most about a position.
func (m *model) positionNote(p engine.Position) (string, lipgloss.Style) {
	t := m.theme
	switch p.Stop.State {
	case engine.StopNoPrice:
		return "NO PRICE", t.alarm
	case engine.StopAsking:
		return "PASSED", t.alarm
	case engine.StopFrozen:
		return strings.ToUpper(string(p.Mode)), t.warn
	case engine.StopAtBroker:
		return "at broker", t.warn
	case engine.StopClosing:
		return "closing", t.warn
	}
	switch {
	case p.Busy != "":
		return "busy", t.warn
	case !p.Confirmed:
		return "not read", t.warn
	case p.Here.IsZero():
		return "elsewhere", t.dim
	case p.Stop.State == engine.StopNone, stopless(p):
		return "NO STOP", t.warn
	case p.Stop.Protection.Trail.IsSet():
		return "trail " + p.Stop.Protection.Trail.String(), t.plain
	}
	return "", t.plain
}

// stopless reports whether nothing would close the position at a loss although
// something is set: only a target, a trail that has not begun, or a stop so far away
// that the price can never be there.
func stopless(p engine.Position) bool {
	return (p.Stop.State == engine.StopWorking || p.Stop.State == engine.StopProvisional) && p.Stop.StopPrice.IsZero()
}

func (m *model) detailStyle(p engine.Position) lipgloss.Style {
	if stopless(p) || p.Busy != "" || !p.Confirmed || p.Stop.State != engine.StopWorking || p.Stop.Note != "" {
		return m.theme.warn
	}
	return m.theme.dim
}

// activeText says how a stop that works does so.
func (m *model) activeText(p engine.Position) string {
	switch {
	case p.Stop.State == engine.StopProvisional:
		return "stop active from the last price until the fill price is known"
	case p.Stop.Trailing:
		return "stop active, follows " + price(p.Instrument, p.Stop.Trail) + " behind the best price"
	}
	return "stop active"
}

// stopText says in words what protects a position, and what else is going on.
func (m *model) stopText(p engine.Position) string {
	var parts []string
	if p.Busy != "" {
		parts = append(parts, flat(p.Busy))
	}
	switch p.Stop.State {
	case engine.StopNone:
		parts = append(parts, "no stop is set, s sets one")
	case engine.StopProvisional, engine.StopWorking:
		if stopless(p) {
			parts = append(parts, "NO STOP WORKS")
			if !p.Stop.Target.IsZero() {
				parts = append(parts, "only the target does")
			}
			break
		}
		parts = append(parts, m.activeText(p))
	case engine.StopNoPrice:
		parts = append(parts, "STOP NOT WORKING, no price arrives")
	case engine.StopAsking:
		parts = append(parts, "STOP NOT WORKING, it was passed and waits for your answer")
	case engine.StopFrozen:
		parts = append(parts, "stop frozen until the server is back in "+strings.ToUpper(string(p.Mode)))
	case engine.StopAtBroker:
		parts = append(parts, "stop held by broker")
	case engine.StopWatching:
		if m.snap.HolderEnded {
			return "no stop runs, the terminal that ran it has ended"
		}
		return "the stop, if there is one, is run by " + holderName(m.snap) + ". Close it there"
	}
	if p.Stop.Note != "" {
		parts = append(parts, flat(p.Stop.Note))
	}
	if !p.Confirmed && m.snap.At.Sub(p.ReadAt) >= 2*time.Second {
		parts = append(parts, "last read "+since(p.ReadAt, m.snap.At)+" ago")
	}
	if other := p.Quantity.Sub(p.Here); !other.IsZero() {
		parts = append(parts, quantity(other)+" opened elsewhere, closing closes all")
	}
	return strings.Join(parts, "; ")
}

// ---------------------------------------------------------------------------
// Orders
// ---------------------------------------------------------------------------

// orderColumns is the plan of the table of orders, wide enough for the numbers
// that are in it now.
func (m *model) orderColumns(width int) []column {
	average, slip, size, reason := 9, 7, 6, 1
	if width >= 100 {
		average, slip, size = 11, 9, 9
	}
	name := width - 10 - 5 - size - 8 - 14 - average - slip - 8 - reason
	if spare := name - widestName; spare > 0 {
		name, reason = widestName, reason+spare
	}
	columns := []column{
		{width: 10, text: true},
		{width: 5, text: true},
		{title: "QTY", width: size},
		{width: name, text: true},
		{title: "FOR", width: 8, text: true},
		{title: "STATE", width: 14, text: true},
		{title: "AVERAGE", width: average},
		{title: "SLIP", width: slip},
		{title: "TOOK", width: 8},
		{width: reason, text: true},
	}
	rows := make([][]string, 0, shownOrders)
	for _, o := range m.snap.Orders[max(len(m.snap.Orders)-shownOrders, 0):] {
		rows = append(rows, m.orderTexts(o))
	}
	return fit(columns, rows)
}

// shownOrders is how many orders there can be room for.
const shownOrders = 30

// orderTexts writes an order into its columns, without the time, the side and the
// reason.
func (m *model) orderTexts(o engine.Order) []string {
	state, average, slip := orderState(o), "", ""
	if o.WrongMode || m.leftOpen(o) {
		state = "IN " + strings.ToUpper(string(o.Mode)) // where the trader did not want it, or does not look now
	}
	if o.AveragePrice.IsPositive() {
		average = price(o.Instrument, o.AveragePrice)
	}
	if o.Slippage.Valid {
		slip = plus(o.Slippage.Decimal) + o.Instrument.FormatPrice(o.Slippage.Decimal)
	}
	return []string{"", "", o.Quantity.String(), " " + label(o.Instrument, m.snap.Setup) + " ", purposeWords[o.Purpose] + " ", state + " ", average, slip, latency(o.Latency), ""}
}

func (m *model) orderRule(b border, style lipgloss.Style, width int) string {
	return rule(b, style, b.l, b.r, width, m.theme.titles("LAST ORDERS", m.orderColumns(width-2))...)
}

// orderLines lists the orders of this session, the newest on top. The reason for
// an order that did not work is below it.
func (m *model) orderLines(width, height int) []string {
	t, s := m.theme, m.snap
	if len(s.Orders) == 0 {
		return []string{t.dim.Render(" no order in this session")}
	}
	columns := m.orderColumns(width)
	beside := columns[len(columns)-1].width >= reasonWidth
	var lines []string
	for i := len(s.Orders) - 1; i >= 0 && len(lines) < height; i-- {
		o := s.Orders[i]
		style := m.orderStyle(o)
		if o.WrongMode {
			style = t.alarm
		}
		reason, n := "", m.orderTexts(o)
		below, belowStyle := orderNote(o), t.warn
		if o.Limit.IsPositive() && o.Reason == "" {
			belowStyle = t.dim // it is no problem
		}
		if beside {
			reason = "  " + below
		}
		lines = append(lines, tableRow(columns, []cell{
			{" " + o.PressedAt.Format("15:04:05"), t.dim},
			{string(o.Side), t.side(o.Side).Bold(true)},
			{n[2], t.plain},
			{n[3], t.plain},
			{n[4], t.dim},
			{n[5], style},
			{n[6], t.plain},
			{n[7], t.dim},
			{n[8], t.dim},
			{reason, belowStyle},
		}))
		if below != "" && !beside && len(lines) < height && (o.Reason != "" || o.State != engine.OrderFilled) {
			lines = append(lines, strings.Repeat(" ", 10)+belowStyle.Render(left(below, width-10)))
		}
	}
	return lines
}

// orderNote is what the table has no column for: the limit, and why an order did not work.
func orderNote(o engine.Order) string {
	var parts []string
	if o.Limit.IsPositive() {
		parts = append(parts, "limit "+price(o.Instrument, o.Limit))
	}
	if o.Reason != "" {
		parts = append(parts, flat(o.Reason))
	}
	return strings.Join(parts, "; ")
}

// orderState is the state of an order in few letters. Of a limit entry that was cancelled it
// says how much filled, with a question mark as long as that can be more.
func orderState(o engine.Order) string {
	if o.State != engine.OrderCancelled || !o.Limit.IsPositive() {
		return stateWords[o.State]
	}
	text := "CANCELLED ?"
	if o.Filled.Valid {
		if text = "NOT FILLED"; o.Filled.Decimal.IsPositive() {
			text = o.Filled.Decimal.String() + " FILLED"
		}
		if o.MayGrow {
			text += " ?"
		}
	}
	return text
}

func (m *model) orderStyle(o engine.Order) lipgloss.Style {
	t := m.theme
	switch o.State {
	case engine.OrderFilled:
		return t.bold
	case engine.OrderRejected, engine.OrderNotSent, engine.OrderNotPlaced, engine.OrderPartial, engine.OrderCancelled:
		return t.warn
	case engine.OrderUnknown, engine.OrderQueued:
		return t.alarm
	}
	return t.plain
}

// ---------------------------------------------------------------------------
// Messages
// ---------------------------------------------------------------------------

// messageLines shows what needs attention first, then the newest messages.
func (m *model) messageLines(width, height int) []string {
	t, s := m.theme, m.snap
	var lines []string
	add := func(style lipgloss.Style, text string) {
		if len(lines) < height {
			lines = append(lines, style.Render(left(text, width)))
		}
	}
	for i, a := range s.Alarms {
		if i == max(height-1, 1)-1 && len(s.Alarms) > i+1 {
			add(t.alarm, fmt.Sprintf(" ALARM  %s (and %d more)", flat(a.Title), len(s.Alarms)-i-1))
			break
		}
		add(t.alarm, " ALARM  "+flat(a.Title+". "+a.Text))
	}
	if m.gate.pasting() && m.now.Sub(m.gate.pasteSince) > pasteLimit {
		add(t.warn, " A paste has not ended. Paste again, or wait a second and press Esc. F6 still closes all.")
	}
	if m.refused.count > 0 {
		add(t.warn, " "+m.refused.String())
	}
	if m.local != "" && m.now.Sub(m.localAt) < localFor {
		add(t.warn, " "+m.local)
	}
	for i := len(s.Messages) - 1; i >= 0; i-- {
		message := s.Messages[i]
		style := t.plain
		if message.Warning {
			style = t.warn
		}
		add(style, " "+message.At.Format("15:04:05")+"  "+flat(message.Text))
	}
	return lines
}

// ---------------------------------------------------------------------------
// Alarms, questions, and a window that is too small
// ---------------------------------------------------------------------------

// alarmPage covers the screen until the trader has read the alarm. The keys that
// close positions work all the time.
func (m *model) alarmPage(a engine.Alarm, height int) []string {
	t, s := m.theme, m.snap
	width := m.width
	inner := width - 2
	side := t.frameAlarm.Render(thick.v)

	text := []string{"", t.alarm.Render(center("ALARM", inner)), t.alarm.Render(center(flat(a.Title), inner)), ""}
	for _, line := range wrap(a.Text, inner-8, 6) {
		text = append(text, "    "+t.bold.Render(line))
	}
	text = append(text, "", "    "+t.dim.Render("since "+a.Since.Format("15:04:05")+", "+since(a.Since, m.now)+" ago"))
	var news []string
	for _, line := range wrap(m.news(), inner-2, 2) {
		news = append(news, side+left(" "+t.warn.Render(line), inner)+side)
	}
	var others []string
	for _, other := range s.Alarms {
		if idOf(other) != idOf(a) {
			others = append(others, "also: "+flat(other.Title))
		}
	}
	// The selected position stays in view, because x closes it. Below this come an empty
	// line, two lines of positions and three of the frame.
	if room := height - len(text) - len(news) - 6; len(others) > room {
		others = append(others[:room-1], fmt.Sprintf("and %d more alarms", len(others)-room+1))
	}
	for _, other := range others {
		text = append(text, "    "+t.warn.Render(other))
	}
	text = append(text, "")

	books := max(height-2-len(text)-1-len(news), 2)
	rows := []string{rule(thick, t.frameAlarm, thick.tl, thick.tr, width)}
	for _, line := range text {
		rows = append(rows, side+left(line, inner)+side)
	}
	rows = append(rows, m.positionRule(thick, t.frameAlarm, width))
	for _, line := range pad(m.positionLines(inner, books), books) {
		rows = append(rows, side+left(line, inner)+side)
	}
	keys := caption(2, strings.Join(append(m.exitKeys(), "Enter I have read this"), "   "), t.key)
	rows = append(rows[:height-1-len(news)], news...)
	return append(rows, rule(thick, t.frameAlarm, thick.bl, thick.br, width, keys))
}

// exitKeys names the keys that close something now, for the pages without the others.
func (m *model) exitKeys() (keys []string) {
	s := m.snap
	if s.HeldBy != nil {
		return []string{"q quit"} // this terminal closes nothing
	}
	if p, ok := s.Position(s.Selected); ok && p.Mode == s.Mode {
		keys = append(keys, "x close selected")
	}
	if len(s.Positions) > 1 {
		keys = append(keys, "Tab next")
	}
	return append(keys, "F6 close all")
}

// pad adds empty lines up to a height.
func pad(lines []string, height int) []string {
	for len(lines) < height {
		lines = append(lines, "")
	}
	return lines
}

func (m *model) questionBox(q engine.Question, width int) []string {
	t := m.theme
	width = min(width, 68)
	inner := width - 4
	lines := []string{t.modeRow(q.Mode), ""} // the same contract can be open in both modes
	for _, line := range wrap(q.Text, inner, 8) {
		lines = append(lines, left(line, inner))
	}
	lines = append(lines, "")
	keys, esc := "Arrows choose   Enter answer", ""
	for i, c := range q.Choices {
		if i == m.choice {
			lines = append(lines, t.pick.Render(left(" > "+flat(c.Label), inner)))
		} else {
			lines = append(lines, left("   "+flat(c.Label), inner))
		}
		if c.Answer == q.Esc {
			esc = strings.ToLower(c.Label)
		}
	}
	lines = append(lines, "")
	if m.snap.Activation.On {
		lines = append(lines, t.warn.Render(left("The arrow keys do not trade while this is open.", inner)))
	}
	if esc != "" || m.snap.Activation.On {
		keys += "   " + m.escHint(esc)
	}
	return m.window(m.frameFor(q.Mode), q.Title, lines, width, keys)
}

// stopsNow says in one line whether the stops work.
func (m *model) stopsNow() string {
	t, s := m.theme, m.snap
	set, idle := 0, 0
	for _, p := range s.Positions {
		switch p.Stop.State {
		case engine.StopNone:
			continue
		case engine.StopNoPrice, engine.StopAsking, engine.StopFrozen:
			idle++
		}
		set++
	}
	for _, a := range s.Alarms {
		if a.Kind != engine.AlarmStateNotSaved {
			idle++ // it can be about a stop that is not in the list
		}
	}
	switch {
	case m.stale():
		return t.alarm.Render("The engine does not answer. Stops may not run.")
	case s.HolderEnded:
		return t.alarm.Render("No stop runs. The terminal that ran them has ended.")
	case s.HeldBy != nil:
		return "No stop runs here. This window only watches " + holderName(s) + "."
	case idle > 0:
		return t.alarm.Render("Not every stop works. Scalping is off.")
	case set == 0:
		return "No stop is set. Scalping is off."
	}
	return "Stops keep running. Scalping is off."
}

// holderName names the other terminal, which may not have said who it is.
func holderName(s *engine.Snapshot) string {
	if s.HeldBy == nil || s.HeldBy.PID == 0 {
		return "another terminal"
	}
	return fmt.Sprintf("process %d", s.HeldBy.PID)
}

// smallPage is all there is in a window that is too small to trade in.
func (m *model) smallPage() []string {
	t, s := m.theme, m.snap
	mode := strings.ToUpper(string(s.Mode))
	if s.Mode == trade.ModeUnknown {
		mode = "mode not known"
	}
	if s.Switch.Running {
		mode = "SWITCHING"
	}
	keys := m.exitKeys()
	if s.HeldBy == nil {
		keys = append(keys, "q quit")
	}
	text := []string{
		t.bold.Render("This window is too small."),
		fmt.Sprintf("It is %d by %d and must be at least %d by %d.", m.width, m.height, minWidth, minHeight),
		m.stopsNow(),
		mode + ": " + m.openHere() + m.day(),
		strings.Join(keys, "   "),
	}
	selected := ""
	if p, ok := s.Position(s.Selected); ok {
		selected = "Selected: " + quantity(p.Quantity) + " " + label(p.Instrument, s.Setup) + "  " + profit(p, 14)
		text = append(text, selected)
		stop := ""
		if p.Stop.StopPrice.IsPositive() {
			stop = "stop " + price(p.Instrument, p.Stop.StopPrice) + "  "
		}
		text = append(text, m.detailStyle(p).Render("  "+stop+m.stopText(p)))
	}
	if news := m.news(); news != "" {
		text = append([]string{t.warn.Render(flat(news))}, text...)
	}
	for _, a := range s.Alarms {
		text = append([]string{t.alarm.Render("ALARM " + flat(a.Title))}, text...)
	}
	rows := make([]string, 0, m.height)
	for i := 0; i < m.height; i++ {
		line := ""
		if i < len(text) {
			line = text[i]
		}
		rows = append(rows, left(line, m.width))
	}
	if selected != "" && len(text) > m.height && m.height > 1 {
		rows[m.height-1] = left(selected, m.width) // x closes it, so it is never cut off
	}
	return rows
}
