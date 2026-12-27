package ticket

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// words is how the texts call what a request does.
type words struct {
	done   string // "It was placed"
	before string // what to do before asking for it again
}

func wordsFor(request Request) words {
	const look = "Look at the order book of your broker before you send it again."
	switch request.(type) {
	case Modify, ModifyGTT:
		return words{"changed", "Look at the order at your broker before you change it again."}
	case Cancel, CancelGTT:
		return words{"cancelled", "Look at the order at your broker before you cancel it again."}
	case Close:
		return words{"placed", "Look at the position at your broker before you close it again."}
	case StartStrategy:
		return words{"started", "Look at the strategy in OpenAlgo and at your orders before you start it again."}
	case StopStrategy:
		return words{"stopped", "Look at the strategy in OpenAlgo and at your positions before you stop it again."}
	}
	return words{"placed", look}
}

// because adds the reason of the server to a sentence, without its full stop.
func because(message string) string {
	if message = strings.TrimRight(strings.TrimSpace(message), "."); message == "" {
		return ""
	}
	return ": " + message
}

// tell writes the outcome of a request in words, from what is known now.
func (r *sentRequest) tell(s *desk.Snapshot) {
	text := ""
	switch {
	case r.unwritten:
		return // its text was written at the start
	case r.sweep != nil:
		return // see sweep.sum
	case r.cut:
		text = "The program ended before this was over. What came after that was not sent. Look at your orders and positions: a stop may be gone."
	case len(r.orders) == 0:
		text = r.tellChange()
	case len(r.orders) == 1:
		text = r.tellOrder(r.orders[0], s)
	default:
		text = r.tellGroup()
	}
	switch elsewhere := r.Mode != trade.ModeUnknown && r.Mode != s.Server.Mode; {
	case elsewhere && r.Left == 1:
		text += " 1 order on this contract was still open in " + strings.ToUpper(string(r.Mode)) + " when it was last read, and can open a new position there."
	case elsewhere && r.Left > 1:
		text += fmt.Sprintf(" %d orders on this contract were still open in %s when they were last read, and can open a new position there.", r.Left, strings.ToUpper(string(r.Mode)))
	case r.Left == 1:
		text += " 1 order on this contract is still open and can open a new position."
	case r.Left > 1:
		text += fmt.Sprintf(" %d orders on this contract are still open and can open a new position.", r.Left)
	}
	if r.old {
		text = "Sent before this program was started, on " + r.Result.SentAt.Local().Format("2 Jan at 15:04:05") + ". " + text
	}
	r.Astray = ""
	if r.astray && slices.ContainsFunc(r.orders, func(o *sentOrder) bool { return o.state == Looking || o.state == Unknown }) {
		r.Astray = tellAstray(OtherMode(r.Mode), len(r.orders))
		text = r.Astray + " " + text // first, since a line of the screen is short
	}
	r.Text = text
	for i := range min(len(r.Legs), len(r.orders)) {
		if o := r.orders[i]; r.Legs[i].Outcome != trade.OutcomeNotSent {
			r.Legs[i].Message = tellLeg(o)
		}
	}
}

// tellAstray is for orders without a certain outcome that the other account may have.
func tellAstray(other trade.Mode, orders int) string {
	what := "It may be an order in "
	switch real := other == trade.ModeLive; {
	case real && orders > 1:
		what = "These may be real orders in "
	case real:
		what = "It may be a real order in "
	case orders > 1:
		what = "These may be orders in "
	}
	return what + strings.ToUpper(string(other)) + ": the server was in that mode at some time after this was sent. Look there too."
}

func tellLeg(o *sentOrder) string {
	switch o.state {
	case Refused:
		return "rejected by the broker" + because(o.row.Reason)
	case Found:
		return "an order that looks like it is in the order book"
	case NotFound:
		return "most probably not placed" + because(o.message)
	case Looking:
		return "being looked for" + because(o.message)
	case Unknown:
		return "not known whether it was placed" + because(o.message)
	}
	return o.message
}

// tellCommon has the sentences that are the same for every kind of request. message
// is the reason of the server.
func (r *sentRequest) tellCommon(state ReportState, message string) string {
	w := wordsFor(r.Request)
	switch state {
	case Sending:
		return "It is on its way. There is no answer yet."
	case Queued:
		text := "Not placed. " + textQueued
		if _, closes := r.Request.(Close); closes {
			text += " The position is still open."
		}
		return text
	case NotSent:
		return "Not " + w.done + because(message) + "."
	case Looking:
		return "It is not known whether it was " + w.done + because(message) + ". This is being looked up now."
	case NotFound:
		return "Most probably not " + w.done + because(message) + "."
	case Unknown:
		return "It is not known whether it was " + w.done + because(message) + ". " + w.before
	case NothingToClose:
		return "OpenAlgo shows no open position in it now."
	}
	return ""
}

func otherMode(asked, got trade.Mode) string {
	return fmt.Sprintf("in %s mode, not in %s mode", strings.ToUpper(string(got)), strings.ToUpper(string(asked)))
}

func (r *sentRequest) tellOrder(o *sentOrder, s *desk.Snapshot) string {
	switch o.state {
	case WrongMode:
		return fmt.Sprintf("Placed %s, as order %s. OpenAlgo changed its mode on the way.", otherMode(r.Mode, r.Result.Mode), cmp.Or(o.id, "without a number"))
	case Found:
		text := "It is not certain, but an order that looks like it is there now. Another program may have placed that one."
		if r.blind {
			text = "It is not certain, but an order that looks like it is there. It may be an older one: the order book could not be read before."
		}
		return text
	case Accepted, Refused:
		return tellPlaced(o, s)
	}
	return r.tellCommon(o.state, o.message)
}

func tellPlaced(o *sentOrder, s *desk.Snapshot) string {
	if o.standing {
		return "The standing order " + o.id + " was accepted. It waits for its trigger."
	}
	price := ""
	if o.row.AveragePrice.IsPositive() {
		price = " at " + inWords(s, o.Ref, o.row.AveragePrice)
	}
	part := ""
	if o.row.Filled.Valid && o.row.Filled.Decimal.IsPositive() {
		part = fmt.Sprintf(", with %s of %s filled", o.row.Filled.Decimal, o.row.Quantity)
	}
	still := ""
	if o.full {
		still = " The position is still open."
		if part != "" {
			still = " The rest of the position is still open."
		}
	}
	switch o.row.Status {
	case trade.OrderComplete:
		if o.full {
			return fmt.Sprintf("Order %s has closed the position%s.", o.id, price)
		}
		return fmt.Sprintf("Order %s is filled%s.", o.id, price)
	case trade.OrderRejected:
		return fmt.Sprintf("The broker rejected order %s%s%s.%s", o.id, part, because(o.row.Reason), still)
	case trade.OrderCancelled:
		return fmt.Sprintf("Order %s was cancelled%s.%s", o.id, part, still)
	}
	if o.row.ID == "" {
		return "Order " + o.id + " was accepted."
	}
	return fmt.Sprintf("Order %s is open%s.", o.id, part)
}

// tellGroup counts what became of the orders. The legs say it one by one.
func (r *sentRequest) tellGroup() string {
	first := r.orders[0].state
	same := true
	counts := map[ReportState]int{}
	for _, o := range r.orders {
		counts[o.state]++
		same = same && o.state == first
	}
	if same && first != Accepted && first != Refused && first != Found && first != WrongMode {
		return r.tellCommon(first, r.Result.Message)
	}
	var parts []string
	for _, state := range []struct {
		state ReportState
		text  string
	}{
		{Accepted, "accepted"},
		{WrongMode, "placed " + otherMode(r.Mode, r.Result.Mode)},
		{Refused, "rejected by the broker"},
		{NotSent, "not placed"},
		{NotFound, "most probably not placed"},
		{Found, "not certain, but one that looks like it is there"},
		{Looking, "being looked for"},
		{Unknown, "not known, so look at the order book of your broker"},
	} {
		if n := counts[state.state]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, state.text))
		}
	}
	return fmt.Sprintf("Of %d orders: %s.", len(r.orders), strings.Join(parts, ", "))
}

// tellChange is for a request that makes no order: a change, a cancel or a strategy.
func (r *sentRequest) tellChange() string {
	failed := ""
	if len(r.run.Failed) > 0 {
		failed = " These did not work: " + strings.Join(r.run.Failed, "; ") + "."
	}
	if r.looked != "" {
		return r.looked + failed
	}
	switch request := r.Request.(type) {
	case StartStrategy:
		switch r.State {
		case Accepted:
			return fmt.Sprintf("Run %d has started, a %s run.%s", r.run.RunID, r.run.RunMode, failed)
		case WrongMode:
			return fmt.Sprintf("Run %d was started as a %s run, not as a %s run.%s", r.run.RunID, r.run.RunMode, request.Mode, failed)
		case Found:
			return "It is not certain, but the strategy runs now. It may have been started in another place."
		}
	case StopStrategy:
		switch {
		case r.run.Outcome == trade.OutcomeAccepted && r.run.RunID != request.Run.ID:
			return fmt.Sprintf("Another run was stopped: run %d, not run %d. Look at both in OpenAlgo.%s", r.run.RunID, request.Run.ID, failed)
		case r.State == Accepted && r.run.Stopping:
			return fmt.Sprintf("Run %d is being stopped. Some of its exits are still open.%s", r.run.RunID, failed)
		case r.State == Accepted:
			return fmt.Sprintf("Run %d is stopped.%s", r.run.RunID, failed)
		}
	default:
		switch r.State {
		case WrongMode:
			return "It was " + wordsFor(request).done + " " + otherMode(r.Mode, r.Result.Mode) + ". OpenAlgo changed its mode on the way."
		case Accepted:
			return "OpenAlgo accepted it. The order book says whether it worked."
		}
	}
	return r.tellCommon(r.State, r.Result.Message) + failed
}

// timeOfDay is for telling when something was sent, on the clock of the trader.
func timeOfDay(t time.Time) string { return t.Local().Format(time.TimeOnly) }
