package terminal

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// This file draws a cancel all: its review, and what became of each order of it.

// openIn counts the orders of a list that a cancel can still leave for.
func openIn(all ticket.CancelAll) (n int) {
	for _, o := range all.Orders {
		if !o.Status.Ended() {
			n++
		}
	}
	return n
}

// cancelAllQuestion has the number in it, so that nobody takes it for the question about
// one order.
func cancelAllQuestion(all ticket.CancelAll) string {
	switch n := openIn(all); {
	case all.More > 0:
		return fmt.Sprintf("Cancel %d of %d open orders?", n, n+all.More)
	case n == 0:
		return "Cancel ALL open orders?"
	case n == 1:
		return "Cancel the ONE open order?"
	default:
		return fmt.Sprintf("Cancel ALL %d open orders?", n)
	}
}

// cancelAllDoes says what Enter does.
func cancelAllDoes(all ticket.CancelAll) string {
	if n := openIn(all); n != 1 {
		return fmt.Sprintf("cancel %d orders", n)
	}
	return "cancel the order"
}

// reviewCancelAll lists the orders. Every one of them has to be on screen before Enter
// works.
func reviewCancelAll(f Frame, all ticket.CancelAll) (lines []reviewLine) {
	for i, o := range all.Orders {
		number := fmt.Sprintf("%2d ", i+1)
		indent := strings.Repeat(" ", len(number)) + reviewIndent
		write := func(d decimal.Decimal) string { return sheetQuantity(o.Ref, d) }
		lines = append(lines, reviewLine{text: number + reviewSide(f, o.Side) + " " + f.Theme.Bold.Render(sheetHeld(f, o.Quantity, write)+"  "+Flat(o.Symbol))})
		if o.Status.Ended() {
			lines = append(lines, reviewText(f, indent, "it has ended: "+ordersStatus(o)+". Nothing is sent for it.", &f.Theme.Dim)...)
		} else {
			lines = append(lines,
				reviewLine{text: indent + f.Theme.Bold.Render(reviewPriced(sheetInstrument(f, o.Ref), o.PriceType, o.Price, o.Trigger))},
				reviewLine{text: indent + Flat(o.Exchange) + "   " + reviewProduct(o.Product) + "   filled so far " + f.Held(o.Filled, write)})
		}
		lines[len(lines)-1].mark = fmt.Sprintf("order %d", i)
	}
	return lines
}

// reviewWhy is a reason not to send, in words that fit many orders too.
func reviewWhy(request ticket.Request, err error) string {
	if _, all := request.(ticket.CancelAll); all {
		switch {
		case errors.Is(err, ticket.ErrNotReady):
			return "the orders are still being checked"
		case errors.Is(err, ticket.ErrBlocked):
			return "nothing can be sent"
		case errors.Is(err, ticket.ErrTooEarly):
			return "read the list first, then press Enter"
		}
	}
	return err.Error()
}

// runStates are the words for the states of a report about many orders.
var runStates = map[ticket.ReportState]reportState{
	ticket.Sending:   {"WORKING", ticket.LevelNote, "One order is cancelled after the other."},
	ticket.Looking:   {"CHECKING", ticket.LevelNote, "The order book is being read."},
	ticket.Accepted:  {"DONE", ticket.LevelNote, "None of them is open any more."},
	ticket.Partly:    {"PARTLY DONE", ticket.LevelWarning, "The lines below say which."},
	ticket.NotSent:   {"NOT DONE", ticket.LevelWarning, "Look at the orders."},
	ticket.Unknown:   {"UNKNOWN", ticket.LevelMustAccept, "Look at the order book of your broker."},
	ticket.WrongMode: {"WRONG MODE", ticket.LevelMustAccept, "It reached the other mode."},
}

// runEnd is how one order of a cancel all is told.
type runEnd struct {
	word  string
	level ticket.Level
	alone bool // the trader has to look the order up, so it has a line of its own
	few   bool // its number says enough
}

var runEnds = map[ticket.SweepEnd]runEnd{
	ticket.SweepWaiting:   {word: "not begun", few: true},
	ticket.SweepSending:   {word: "cancelling, no answer yet"},
	ticket.SweepChecking:  {word: "looked up in the order book"},
	ticket.SweepCancelled: {word: "cancelled", few: true},
	ticket.SweepBefore:    {word: "had ended before", few: true},
	ticket.SweepFilled:    {word: "FILLED before it was cancelled", level: ticket.LevelWarning},
	ticket.SweepNotSent:   {word: "not sent", level: ticket.LevelWarning},
	ticket.SweepStillOpen: {word: "STILL OPEN", level: ticket.LevelWarning, alone: true},
	ticket.SweepUnknown:   {word: "UNKNOWN", level: ticket.LevelMustAccept, alone: true},
	ticket.SweepWrongMode: {word: "WRONG MODE", level: ticket.LevelMustAccept, alone: true},
}

// runFirst is the order in which the ends are told: first what needs the trader, and last
// what went well.
var runFirst = []ticket.SweepEnd{
	ticket.SweepWrongMode, ticket.SweepUnknown, ticket.SweepStillOpen, ticket.SweepFilled, ticket.SweepNotSent,
	ticket.SweepSending, ticket.SweepChecking, ticket.SweepWaiting, ticket.SweepCancelled, ticket.SweepBefore,
}

// runNamed is how many orders are named at most in one place.
const runNamed = 8

func toldAs(l ticket.SweepLine) runEnd {
	end := runEnds[l.End]
	if l.End == ticket.SweepCancelled && l.Reason != "" { // a part of it was filled
		end.level, end.few = ticket.LevelWarning, false
	}
	return end
}

// reportsRun says what became of the orders of a cancel all. Those with the same end share
// a line. The numbers are those of the review.
func reportsRun(f Frame, all []ticket.SweepLine, width int) (drawn []string) {
	order := make([]int, len(all))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int {
		loud := func(i int) int { return int(min(toldAs(all[i]).level, ticket.LevelWarning)) }
		return cmp.Or(loud(b)-loud(a), slices.Index(runFirst, all[a].End)-slices.Index(runFirst, all[b].End))
	})
	var groups [][]int
	alone := 0 // how many groups at the beginning are one order that has to be looked up
	for _, i := range order {
		l := all[i]
		if toldAs(l).alone && alone < runNamed {
			alone++
			groups = append(groups, []int{i})
			continue
		}
		same := func(group []int) bool { return all[group[0]].End == l.End && all[group[0]].Reason == l.Reason }
		if at := slices.IndexFunc(groups[alone:], same); at >= 0 {
			groups[alone+at] = append(groups[alone+at], i)
			continue
		}
		groups = append(groups, []int{i})
	}
	if len(groups) == 1 && all[0].End == ticket.SweepCancelled && toldAs(all[0]).few {
		return nil // the report has said so
	}
	for _, group := range groups {
		l := all[group[0]]
		end := toldAs(l)
		style := []lipgloss.Style{f.Theme.Plain, f.Theme.Warn, f.Theme.Alarm}[end.level]
		var text string
		switch {
		case end.few:
			text = runNumbers(group) + "  " + end.word
		case len(group) == 1:
			text = strings.Join([]string{strconv.Itoa(group[0] + 1), Flat(l.Order.Symbol), Flat(l.Order.Exchange), Flat(string(l.Order.Product)), end.word}, "  ")
		default:
			var names []string
			for _, i := range group[:min(len(group), runNamed)] {
				names = append(names, strconv.Itoa(i+1)+" "+Flat(all[i].Order.Symbol))
			}
			text = strings.Join(names, ", ")
			if more := len(group) - runNamed; more > 0 {
				text += fmt.Sprintf(" and %d more", more)
			}
			text += "  " + end.word
		}
		if l.Reason != "" {
			text += ": " + Flat(l.Reason)
		}
		if id := Flat(l.Order.ID); end.alone && len(group) == 1 && id != "" && id != desk.Hidden {
			text += ". Order " + id
		}
		if end.level > ticket.LevelNote || l.Reason != "" {
			text += "."
		}
		for _, line := range sheetWrap(text, width) {
			drawn = append(drawn, style.Render(line))
		}
	}
	return drawn
}

// runNumbers lists the numbers of some lines, such as "1-3, 7, 9".
func runNumbers(lines []int) string {
	var parts []string
	for at := 0; at < len(lines); {
		end := at
		for end+1 < len(lines) && lines[end+1] == lines[end]+1 {
			end++
		}
		if end-at < 2 { // two in a row are no range
			end = at
			parts = append(parts, strconv.Itoa(lines[at]+1))
		} else {
			parts = append(parts, fmt.Sprintf("%d-%d", lines[at]+1, lines[end]+1))
		}
		at = end + 1
	}
	return strings.Join(parts, ", ")
}

// runQuestion says what quitting does to a cancel all that is not over, or "".
func runQuestion(s *ticket.Snapshot) string {
	at := slices.IndexFunc(s.Reports, ticket.Report.Running)
	if at < 0 {
		return ""
	}
	lines := s.Reports[at].Lines
	done, waiting := 0, 0
	for _, l := range lines {
		switch {
		case l.End.Over():
			done++
		case l.End == ticket.SweepWaiting:
			waiting++
		}
	}
	rest := "the last answers are on their way"
	if waiting > 0 {
		rest = fmt.Sprintf("%d will not be sent", waiting)
	}
	return fmt.Sprintf("Cancel all is still running: %d of %d orders are done, and %s.", done, len(lines), rest)
}

// workspaceKey is the key of the workspace that has a pane, or "".
func workspaceKey(id PanelID) string {
	for _, w := range Workspaces() {
		if slices.Contains(w.Area.Panels(), id) {
			return w.Key
		}
	}
	return ""
}

// anyOpen reports whether an order can still trade.
func anyOpen(rows []trade.OrderRow) bool {
	return slices.ContainsFunc(rows, func(o trade.OrderRow) bool { return !o.Status.Ended() })
}
