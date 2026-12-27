package terminal

import (
	"slices"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

func init() {
	Register(Spec{ID: PanelReports, Title: "Sent from here", New: func() Panel { return &reportsPanel{} }})
}

// reportsPanel says what became of every request that was sent from this window.
type reportsPanel struct {
	cursor sheetCursor
	top    int
}

func (*reportsPanel) Needs(Frame) desk.Needs { return desk.Needs{} }

func reportsKeys(f Frame) []string {
	keys := make([]string, len(f.Tickets.Reports))
	for i, r := range f.Tickets.Reports {
		keys[i] = strconv.FormatUint(r.ID, 10)
	}
	return keys
}

func (p *reportsPanel) picked(f Frame) (ticket.Report, bool) {
	if at := slices.Index(reportsKeys(f), p.cursor.key); at >= 0 {
		return f.Tickets.Reports[at], true
	}
	return ticket.Report{}, false
}

func (p *reportsPanel) Actions() []Action {
	dismiss := Action{
		ID: "reports.dismiss", Name: "Dismiss the report", Short: "dismiss", Keys: []string{"d"},
		Ready: func(f Frame) (bool, string) {
			r, ok := p.picked(f)
			switch {
			case !ok:
				return false, "choose a report first"
			case !r.State.Ended():
				return false, "its outcome is not known yet"
			}
			return true, ""
		},
		Run: func(h Host, f Frame) {
			if r, ok := p.picked(f); ok {
				h.Tickets().Dismiss(r.ID)
			}
		},
	}
	halt := Action{
		ID: "reports.halt", Name: "Send nothing more of a cancel all or close all", Keys: []string{"x"},
		Ready: func(f Frame) (bool, string) {
			r, ok := p.picked(f)
			switch {
			case !ok:
				return false, "choose a report first"
			case !r.Waits():
				return false, "nothing of it is still to be sent"
			}
			return true, ""
		},
		Run: func(h Host, f Frame) {
			if r, ok := p.picked(f); ok {
				h.Tickets().Halt(r.ID)
			}
		},
	}
	return append([]Action{dismiss, halt}, sheetActions(PanelReports, p.move)...)
}

func (p *reportsPanel) move(f Frame, by int) { p.cursor.move(reportsKeys(f), by) }

// reportsLine is one line of the drawing and the report it belongs to.
type reportsLine struct {
	text  string
	index int
}

func (p *reportsPanel) Click(_ Host, f Frame, _, y int) {
	if lines := p.lines(f); p.top+y < len(lines) {
		if at := lines[p.top+y].index; at >= 0 {
			p.cursor.key = reportsKeys(f)[at]
		}
	}
}

func (p *reportsPanel) Wheel(_ Host, f Frame, lines int) { p.move(f, lines) }

func (p *reportsPanel) View(f Frame) string {
	if len(f.Tickets.Reports) == 0 && f.Tickets.JournalProblem == "" {
		return sheetNote(f, "Nothing was sent since this terminal opened.")
	}
	picked := p.cursor.pin(reportsKeys(f))
	lines := p.lines(f)
	first := slices.IndexFunc(lines, func(l reportsLine) bool { return l.index == picked })
	if picked >= 0 && first >= 0 {
		last := first
		for last+1 < len(lines) && lines[last+1].index == picked {
			last++
		}
		p.top = min(max(p.top, last-f.Height+1), first)
	}
	p.top = max(min(p.top, len(lines)-f.Height), 0)
	var drawn []string
	for _, line := range lines[p.top:] {
		drawn = append(drawn, line.text)
	}
	return Block(drawn, f.Width, f.Height)
}

func (p *reportsPanel) lines(f Frame) []reportsLine {
	var lines []reportsLine
	if problem := f.Tickets.JournalProblem; problem != "" {
		text := "New orders are not sent now, only cancels and closes, and one without an answer would be forgotten if this program ended: " + Flat(problem)
		for _, line := range sheetWrap(text, f.Width) {
			lines = append(lines, reportsLine{f.Theme.Warn.Render(line), -1})
		}
	}
	picked := slices.Index(reportsKeys(f), p.cursor.key)
	for i, r := range f.Tickets.Reports {
		mark, style := "  ", f.Theme.Bold
		if i == picked {
			mark, style = "> ", f.Theme.Bold.Inherit(*sheetGround(f))
		}
		head := []string{reviewModeName(ticket.ModeOf(r.Request, r.Mode)), Flat(r.Line)}
		if at := r.Result.SentAt; !at.IsZero() {
			head = slices.Insert(head, 0, at.In(f.Now.Location()).Format("15:04:05"))
		}
		for _, line := range sheetWrap(strings.Join(head, "  "), f.Width-len(mark)) {
			lines = append(lines, reportsLine{style.Render(Left(mark+line, f.Width)), i})
			mark = "  "
		}
		for _, line := range reportsOutcome(f, r) {
			lines = append(lines, reportsLine{line, i})
		}
	}
	return lines
}

// reportState is the word for a state, how much it matters, and what it means for when the
// report has no sentence of its own.
type reportState struct {
	word  string
	level ticket.Level
	means string
}

var reportsStates = map[ticket.ReportState]reportState{
	ticket.Sending:        {"SENDING", ticket.LevelNote, "There is no answer yet."},
	ticket.Accepted:       {"ACCEPTED", ticket.LevelNote, "The order book says what follows."},
	ticket.Queued:         {"NOT PLACED", ticket.LevelWarning, "It waits for approval in OpenAlgo and will run in the mode OpenAlgo is in when it is approved, LIVE included."},
	ticket.NotSent:        {"NOT PLACED", ticket.LevelWarning, "Nothing was sent to the broker."},
	ticket.WrongMode:      {"WRONG MODE", ticket.LevelMustAccept, "It was placed in the other mode."},
	ticket.Looking:        {"UNKNOWN", ticket.LevelWarning, "The order book is being searched for it."},
	ticket.Found:          {"UNKNOWN", ticket.LevelWarning, "An order that looks like this one is in the order book."},
	ticket.NotFound:       {"NOT FOUND", ticket.LevelWarning, "It was most probably not placed."},
	ticket.Unknown:        {"UNKNOWN", ticket.LevelMustAccept, "Look at the order book of your broker before you send it again."},
	ticket.NothingToClose: {"NOTHING TO CLOSE", ticket.LevelNote, "There was no position."},
	ticket.Refused:        {"REFUSED", ticket.LevelWarning, "It was refused by the broker. What it was to close is still open."},
	ticket.Partly:         {"PARTLY PLACED", ticket.LevelMustAccept, "Some of its orders were not placed. The lines below say which."},
}

func stateOf(r ticket.Report) reportState {
	if r.Lines == nil {
		return reportsStates[r.State]
	}
	state := runStates[r.State]
	if means := closeMeans[r.State]; r.Closes() && means != "" {
		state.means = means
	}
	if slices.ContainsFunc(r.Lines, withoutStop) {
		state.level = ticket.LevelMustAccept
	}
	return state
}

// reportsOutcome says what became of one request.
func reportsOutcome(f Frame, r ticket.Report) []string {
	state := stateOf(r)
	style := map[ticket.Level]lipgloss.Style{ticket.LevelNote: f.Theme.Plain, ticket.LevelWarning: f.Theme.Warn, ticket.LevelMustAccept: f.Theme.Alarm}[state.level]
	text := Flat(r.Text)
	if text == "" || text == desk.Hidden {
		text = state.means
	}
	if id := Flat(r.Result.OrderID); id != "" && !strings.Contains(text, id) {
		text += " Order " + id + "."
	}
	if len(r.Found) > 0 {
		text += " Looks like this one: " + Flat(strings.Join(r.Found, ", ")) + "."
	}
	if len(r.Orders) == 1 && len(r.Legs) == 0 {
		text += reportsBook(f, r.Orders[0])
	}
	if _, rest, ok := strings.Cut(text, ". "); ok && strings.EqualFold(text[:len(text)-len(rest)], state.word+". ") {
		text = rest // the word is there already
	}
	if r.Waits() {
		text += " Press x to send nothing more of it."
	}
	const indent = "    "
	var lines []string
	for _, line := range sheetWrap(state.word+"  "+text, f.Width-len(indent)) {
		lines = append(lines, indent+style.Render(line))
	}
	for _, line := range reportsRun(f, r, f.Width-len(indent)) {
		lines = append(lines, indent+line)
	}
	for i, leg := range r.Legs {
		words := []string{strconv.Itoa(i + 1), Flat(leg.Symbol)}
		if leg.Quantity.IsPositive() {
			words = append(words, sheetQuantity(leg.Ref, leg.Quantity))
		}
		legStyle, outcome := f.Theme.Warn, reportsLegs[leg.Outcome]
		if leg.Outcome == trade.OutcomeAccepted {
			legStyle = f.Theme.Plain
			if i < len(r.Orders) { // the server took it, and then the broker did not
				switch status := r.Orders[i].Row.Status; status {
				case trade.OrderRejected, trade.OrderCancelled:
					legStyle, outcome = f.Theme.Warn, strings.ToUpper(ordersStatus(trade.OrderRow{Order: trade.Order{Status: status}}))
				}
			}
		}
		words = append(words, outcome, Flat(leg.OrderID), Flat(leg.Message))
		if i < len(r.Orders) {
			words = append(words, strings.TrimSpace(reportsBook(f, r.Orders[i])))
		}
		words = slices.DeleteFunc(words, func(s string) bool { return s == "" })
		for _, line := range sheetWrap(strings.Join(words, "  "), f.Width-len(indent)) {
			lines = append(lines, indent+legStyle.Render(line))
		}
	}
	return lines
}

// reportsBook says what the order book has of an order that was sent.
func reportsBook(f Frame, order ticket.Followed) string {
	row := order.Row
	if row.ID == "" {
		return ""
	}
	text := " In the order book: " + ordersStatus(row)
	if row.Filled.Valid && row.Filled.Decimal.IsPositive() {
		text += ", " + f.Held(row.Filled, func(d decimal.Decimal) string { return sheetQuantity(row.Ref, d) }) + " filled"
	}
	if row.Reason != "" {
		text += ", " + Flat(row.Reason)
	}
	return text + "."
}

// reportsLegs are the outcomes a leg can have.
var reportsLegs = map[trade.Outcome]string{
	trade.OutcomeUnknown: "UNKNOWN", trade.OutcomeAccepted: "accepted", trade.OutcomeNotSent: "NOT PLACED",
}
