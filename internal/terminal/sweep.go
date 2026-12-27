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
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// This file draws a cancel all and a close all: the review, and what became of each order
// or position.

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

// closable counts the positions of a list that something is sent for, and all that are open.
func closable(all ticket.CloseAll) (sent, of int) {
	for _, p := range all.Positions {
		if p.Sent() {
			sent++
		}
	}
	return sent, len(all.Positions) + all.More
}

// closeAllQuestion has the number in it, like cancelAllQuestion.
func closeAllQuestion(all ticket.CloseAll) string {
	switch n, of := closable(all); {
	case of == 0:
		return "Close ALL open positions at the market?"
	case n < of:
		return fmt.Sprintf("Close %d of %d positions at the market?", n, of)
	case n == 1:
		return "Close the ONE open position at the market?"
	default:
		return fmt.Sprintf("Close ALL %d positions at the market?", n)
	}
}

// closeAllDoes says what Enter does.
func closeAllDoes(all ticket.CloseAll) string {
	if n, _ := closable(all); n != 1 {
		return fmt.Sprintf("close %d positions", n)
	}
	return "close the position"
}

// reviewCloseAll lists the positions that are closed, each with the orders that are cancelled
// before, and then those that stay. A position that has turned around, or has moved from one
// list to the other, has to be on screen again before Enter works.
func reviewCloseAll(f Frame, all ticket.CloseAll) (lines []reviewLine) {
	var stay []reviewLine
	number, staying, closes := 0, 0, false
	for i, p := range all.Positions {
		drawn := &lines
		switch {
		case p.Stays != "":
			drawn = &stay
			staying++
			about := []string{f.Theme.Bold.Render(Flat(p.Symbol)), Flat(p.Exchange), reviewProduct(p.Product), f.Held(p.Quantity, func(q decimal.Decimal) string { return reviewSigned(p.Ref, q) })}
			stay = append(stay, reviewLine{text: "   " + strings.Join(about, "   ")})
			stay = append(stay, reviewText(f, "   "+reviewIndent, p.Stays, &f.Theme.Warn)...)
		case !p.Sent():
			lines = append(lines, reviewLine{text: "   " + f.Theme.Bold.Render(Flat(p.Symbol))})
			lines = append(lines, reviewText(f, "   "+reviewIndent, "it is closed already. Nothing is sent for it.", &f.Theme.Dim)...)
		default:
			number++
			closes = closes || !p.Closed
			lines = append(lines, reviewOneClose(f, p, fmt.Sprintf("%2d ", number))...)
		}
		(*drawn)[len(*drawn)-1].mark = fmt.Sprintf("position %d, changed %d times", i, p.Changes)
	}
	if closes {
		lines = append(lines, reviewText(f, "", "OpenAlgo reads each position itself and sends its opposite.", &f.Theme.Dim)...)
	}
	if staying > 0 {
		head := "This one stays as it is:"
		if staying > 1 {
			head = fmt.Sprintf("These %d stay as they are:", staying)
		}
		lines = append(append(lines, reviewLine{}, reviewLine{text: f.Theme.Warn.Render(head)}), stay...)
	}
	return lines
}

// reviewOneClose is one position of a close all.
func reviewOneClose(f Frame, p ticket.SweepPosition, number string) []reviewLine {
	indent := strings.Repeat(" ", len(number)) + reviewIndent
	head, action, before := "", "it is closed already. Only its orders are cancelled.", "cancel "
	if !p.Closed {
		side := trade.Side("")
		if head, action, before = f.Theme.Bold.Render("CLOSE")+"  ", "at the market, whatever its size is then.", "first cancel "; p.Quantity.Valid && !f.Private {
			side = trade.ClosingSide(p.Quantity.Decimal)
			head = reviewSide(f, side) + " " + f.Theme.Bold.Render("ALL") + "  "
			action = "at the market. The position is " + reviewSigned(p.Ref, p.Quantity.Decimal) + " now."
		}
		price := f.Desk.Prices[p.Ref]
		action += " Last " + Price(sheetInstrument(f, p.Ref), price.Last)
		if price.Stale {
			action += ", from " + Age(f.Now.Sub(price.At)) + " ago"
		}
	}
	lines := append([]reviewLine{{text: number + head + f.Theme.Bold.Render(Flat(p.Symbol))}}, reviewText(f, indent, action, &f.Theme.Bold)...)
	lines = append(lines, reviewLine{text: indent + Flat(p.Exchange) + "   " + reviewProduct(p.Product)})
	for _, o := range p.Orders {
		if !o.Status.Ended() {
			lines = append(lines, reviewText(f, indent, before+shortOrder(f, o), &f.Theme.Plain)...)
		}
	}
	return lines
}

// shortOrder is an open order in one line.
func shortOrder(f Frame, o trade.OrderRow) string {
	in := sheetInstrument(f, o.Ref)
	write := func(d decimal.Decimal) string { return sheetQuantity(o.Ref, d) }
	text := string(o.Side) + " " + sheetHeld(f, o.Quantity, write) + ", " + string(o.PriceType)
	if o.PriceType == trade.PriceLimit || o.PriceType == trade.PriceStopLimit {
		text += " " + sheetPrice(in, o.Price)
	}
	if o.PriceType == trade.PriceStopMarket || o.PriceType == trade.PriceStopLimit {
		text += ", trigger " + sheetPrice(in, o.Trigger)
	}
	if o.Filled.Valid && o.Filled.Decimal.IsPositive() {
		text += ", filled so far " + f.Held(o.Filled, write)
	}
	return text
}

// reviewWhy is a reason not to send, in words that fit many orders or positions too.
func reviewWhy(request ticket.Request, err error) string {
	_, closes := request.(ticket.CloseAll)
	if _, cancels := request.(ticket.CancelAll); cancels || closes {
		switch {
		case errors.Is(err, ticket.ErrNotReady) && closes:
			return "the positions are still being checked"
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

// runName is what a cancel all or a close all is called.
func runName(r ticket.Report) string {
	if r.Closes() {
		return "close all"
	}
	return "cancel all"
}

// withoutStop reports whether a position is open without its stop, or may be.
func withoutStop(l ticket.SweepLine) bool {
	return l.Stop && slices.Contains([]ticket.SweepEnd{ticket.SweepBare, ticket.SweepUnknown, ticket.SweepSending, ticket.SweepUnanswered}, l.End)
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

// closeMeans is what these states mean for a close all.
var closeMeans = map[ticket.ReportState]string{
	ticket.Sending: "One position is closed after the other.",
	ticket.Looking: "The books are being read.",
	ticket.NotSent: "Look at your positions.",
	ticket.Unknown: "Look at your positions and orders at your broker.",
}

// runEnd is how one order of a cancel all or one position of a close all is told.
type runEnd struct {
	word  string
	level ticket.Level
	alone bool // the trader has to look it up, so it has a line of its own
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

// closeEnds has the ends that only a position has, and those with other words for one.
var closeEnds = map[ticket.SweepEnd]runEnd{
	ticket.SweepSending:    {word: "closing, no answer yet"},
	ticket.SweepChecking:   {word: "looked up in the books"},
	ticket.SweepBefore:     {word: "was closed before", few: true},
	ticket.SweepStillOpen:  {word: "STILL OPEN", level: ticket.LevelWarning, alone: true},
	ticket.SweepClosed:     {word: "closed", few: true},
	ticket.SweepLook:       {word: "closed", level: ticket.LevelWarning, alone: true},
	ticket.SweepKept:       {word: "not closed", level: ticket.LevelWarning, alone: true},
	ticket.SweepBare:       {word: "STILL OPEN, and its orders were cancelled", level: ticket.LevelMustAccept, alone: true},
	ticket.SweepUnanswered: {word: "MAY BE OPEN WITHOUT ITS STOP", level: ticket.LevelMustAccept, alone: true},
	ticket.SweepQueued:     {word: "not closed, it waits for approval in OpenAlgo", level: ticket.LevelWarning, alone: true},
}

// runFirst is the order in which the ends are told: first what needs the trader, and last
// what went well.
var runFirst = []ticket.SweepEnd{
	ticket.SweepBare, ticket.SweepWrongMode, ticket.SweepUnknown, ticket.SweepStillOpen, ticket.SweepQueued, ticket.SweepKept, ticket.SweepLook,
	ticket.SweepFilled, ticket.SweepNotSent,
	ticket.SweepUnanswered, ticket.SweepSending, ticket.SweepChecking, ticket.SweepWaiting, ticket.SweepCancelled, ticket.SweepClosed, ticket.SweepBefore,
}

// runNamed is how many orders are named at most in one place.
const runNamed = 8

func toldAs(l ticket.SweepLine, closes bool) runEnd {
	end := runEnds[l.End]
	if other, there := closeEnds[l.End]; there && closes {
		end = other
	}
	switch {
	case l.End == ticket.SweepCancelled && l.Reason != "": // a part of it was filled
		end.level, end.few = ticket.LevelWarning, false
	case l.End == ticket.SweepBefore && l.Reason != "":
		end.few = false
	case l.End == ticket.SweepBare && l.Stop:
		end.word = "OPEN WITHOUT ITS STOP"
	case l.End == ticket.SweepSending && l.Stop:
		end = runEnd{word: "OPEN WITHOUT ITS STOP", level: ticket.LevelMustAccept, alone: true}
	case l.End == ticket.SweepUnknown && l.Stop:
		end.word += ", it may be open without its stop"
	case l.End == ticket.SweepKept && l.Stop:
		end.word += ", and it kept its stop"
	}
	return end
}

// reportsRun says what became of the orders of a cancel all or the positions of a close all.
// Those with the same end share a line. The numbers are those of the review.
func reportsRun(f Frame, r ticket.Report, width int) (drawn []string) {
	all, closes, named := r.Lines, r.Closes(), runNamed
	if closes {
		named = len(all) // a position that is still open is always named
	}
	about := func(i int) (ref market.Ref, product market.Product) {
		if closes {
			return all[i].Position.Ref, all[i].Position.Product
		}
		return all[i].Order.Ref, all[i].Order.Product
	}
	toldAs := func(l ticket.SweepLine) runEnd { return toldAs(l, closes) }
	order := make([]int, len(all))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int {
		loud := func(i int) int { return int(min(toldAs(all[i]).level, ticket.LevelWarning)) }
		bare := func(i int) int {
			if withoutStop(all[i]) {
				return 1
			}
			return 0
		}
		return cmp.Or(loud(b)-loud(a), bare(b)-bare(a), slices.Index(runFirst, all[a].End)-slices.Index(runFirst, all[b].End))
	})
	var groups [][]int
	alone := 0 // how many groups at the beginning are one that has to be looked up
	for _, i := range order {
		l := all[i]
		if toldAs(l).alone && alone < named {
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
	if len(groups) == 1 && (all[0].End == ticket.SweepCancelled || all[0].End == ticket.SweepClosed) && toldAs(all[0]).few {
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
			ref, product := about(group[0])
			text = strings.Join([]string{strconv.Itoa(group[0] + 1), Flat(ref.Symbol), Flat(ref.Exchange), Flat(string(product)), end.word}, "  ")
		default:
			var names []string
			for _, i := range group[:min(len(group), runNamed)] {
				ref, _ := about(i)
				names = append(names, strconv.Itoa(i+1)+" "+Flat(ref.Symbol))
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
		if l.End == ticket.SweepBare || withoutStop(l) {
			text += " Press " + workspaceKey(PanelPositions) + " to see the position."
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

// runQuestion says what quitting does to a cancel all or a close all that is not over, or "".
func runQuestion(s *ticket.Snapshot) string {
	at := slices.IndexFunc(s.Reports, ticket.Report.Running)
	if at < 0 {
		return ""
	}
	name, what, is, sent := "Cancel all", "orders", "are", "sent"
	if s.Reports[at].Closes() {
		name, what, sent = "Close all", "positions", "closed"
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
		rest = fmt.Sprintf("%d will not be %s", waiting, sent)
	}
	if done == 1 {
		is = "is"
	}
	return fmt.Sprintf("%s is still running: %d of %d %s %s done, and %s.", name, done, len(lines), what, is, rest)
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
