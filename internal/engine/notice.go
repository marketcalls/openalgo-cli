package engine

import (
	"fmt"
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

const (
	keptMessages = 30
	// strayShown is how long an order that landed in the wrong mode is announced
	// at least.
	strayShown = 10 * time.Second
)

// say adds a message for the trader, and warn one about something that was
// refused or went wrong.
func (c *core) say(format string, args ...any)  { c.message(false, fmt.Sprintf(format, args...)) }
func (c *core) warn(format string, args ...any) { c.message(true, fmt.Sprintf(format, args...)) }

func (c *core) message(warning bool, text string) {
	c.messages = append(c.messages, Message{At: c.now, Text: text, Warning: warning})
	if extra := len(c.messages) - keptMessages; extra > 0 {
		c.messages = slices.Delete(c.messages, 0, extra)
	}
	c.urgent = true
	if warning {
		c.log.Warn(text)
	} else {
		c.log.Info(text)
	}
}

// name is what a text for the trader calls an instrument: its symbol, and its
// exchange as well when the program knows the same symbol on another one.
func (c *core) name(ref market.Ref) string {
	other := func(r market.Ref) bool { return r.Symbol == ref.Symbol && r.Exchange != ref.Exchange }
	twice := slices.ContainsFunc(c.contracts, func(a *contract) bool { return other(a.ref()) })
	for r := range c.lookups {
		twice = twice || other(r)
	}
	if twice {
		return ref.Symbol + " (" + ref.Exchange + ")"
	}
	return ref.Symbol
}

func (c *core) logError(what string, err error) {
	if err != nil {
		c.log.Error(what, "error", err)
	}
}

// ---------------------------------------------------------------------------
// Alarms
// ---------------------------------------------------------------------------

// alarmOrder lists the kinds from the most serious to the least.
var alarmOrder = []AlarmKind{
	AlarmNobodyTrades, AlarmExitFailed, AlarmExitUnknown, AlarmExitQueued, AlarmNotCancelled, AlarmNoPrice, AlarmPastStop, AlarmNoStop,
	AlarmWrongMode, AlarmModeChanged, AlarmPositionLate, AlarmNotReported, AlarmFault, AlarmStateNotSaved,
	AlarmLossLimit,
}

type alarmID struct {
	kind AlarmKind
	key  market.Key
	mode trade.Mode
}

// alarms works out from the state what needs attention now. Nothing has to
// remember to take an alarm down: it is gone when its cause is.
func (c *core) alarms() []Alarm {
	var out []Alarm
	since := map[alarmID]time.Time{}
	raise := func(kind AlarmKind, mode trade.Mode, key market.Key, title, format string, args ...any) {
		id := alarmID{kind, key, mode}
		if _, ok := since[id]; ok {
			return
		}
		since[id] = c.now
		if at, ok := c.alarmSince[id]; ok {
			since[id] = at
		} else {
			c.log.Error("alarm: "+title, "symbol", c.name(key.Ref()))
		}
		out = append(out, Alarm{
			Kind: kind, Key: key, FullScreen: kind != AlarmStateNotSaved && kind != AlarmPositionLate && !c.leftKnowingly(kind, mode),
			Title: title, Text: fmt.Sprintf(format, args...), Since: since[id],
		})
	}

	for _, a := range c.contracts {
		c.contractAlarms(a, raise)
	}
	for _, o := range append(c.astray(), c.ghosts...) {
		// The wait for it was ended before the order book showed one like it, or it was meant
		// for the other mode and may have been placed in this one.
		waiting := o.phase != phaseEnded && c.now.Sub(o.sentAt) < unseenFor
		if o.limited() && o.alikeOpen && !o.denied && !waiting && !c.suspect && !c.watching() {
			raise(AlarmNotCancelled, c.mode, o.key, mayBeOpen, oneAlike,
				o.side, c.name(o.key.Ref()), reach(o), c.instrument(o.key.Ref()).FormatPrice(o.limit), c.find(c.mode, o.key).coverage())
		}
	}
	c.strays = slices.DeleteFunc(c.strays, func(o *order) bool {
		if o.phase != phaseEnded || c.mode != o.mode || c.suspect || c.now.Sub(o.endedAt) <= strayShown {
			return false
		}
		a := c.find(o.mode, o.key)
		return a == nil || !a.exposed() || a.stop != nil
	})
	for _, o := range c.strays {
		if o.strayStop() && o.phase != phaseEnded {
			raise(AlarmWrongMode, o.mode, o.key, "STOP ORDER PLACED IN THE OTHER MODE",
				"The stop order %s %s was placed in your %s account. It could open a position there. It is cancelled as soon as the server is in %s mode. If it does not come back to it, cancel it at your broker, and press q twice to quit.",
				o.side, c.name(o.key.Ref()), upper(o.mode), o.mode)
			continue
		}
		raise(AlarmWrongMode, o.mode, o.key, "ORDER PLACED IN THE OTHER MODE",
			"%s %s was placed in your %s account. It is a real order there. Its stop works only while the server is in %s mode.",
			o.side, c.name(o.key.Ref()), upper(o.mode), o.mode)
	}
	for _, mode := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		if err := c.damaged[mode]; err != nil {
			raise(AlarmStateNotSaved, mode, keyOfNothing, "STOPS ARE NOT SAVED",
				"%s mode: %s. Stops work while this window is open, but will not come back after a restart.", mode, err)
		}
	}
	if c.holderEnded {
		raise(AlarmNobodyTrades, "", keyOfNothing, "THE OTHER TERMINAL HAS ENDED",
			"The terminal that traded this account (process %d) does not run any more, so no stop runs here or there. This window only watches. Press q to close it and start openalgo scalp again: it takes the open positions and their stops over.", c.heldBy.PID)
	}
	if c.fault != "" {
		raise(AlarmFault, "", keyOfNothing, "PART OF THIS PROGRAM FAILED",
			"%s. Check your positions at your broker, and restart this program.", c.fault)
	}
	c.limitAlarm(raise)
	c.alarmSince = since
	slices.SortStableFunc(out, func(a, b Alarm) int {
		return slices.Index(alarmOrder, a.Kind) - slices.Index(alarmOrder, b.Kind)
	})
	return out
}

// An order that another program may have placed is never cancelled on a guess.
const (
	mayBeOpen = "A LIMIT ORDER MAY BE OPEN AT YOUR BROKER"
	oneAlike  = "There is no telling whether the %s order of %s was placed. The order book has an open one like it, which can be of another program, so it is not cancelled from here. If it is yours, it can fill %s %s. %s Look at your broker and cancel it there."
)

// coverage says what happens to what a limit entry still fills.
func (a *contract) coverage() string {
	if a != nil && (a.stop != nil || a.want != nil) {
		return "A stop here covers what fills."
	}
	return "What fills has NO stop."
}

type raiser func(kind AlarmKind, mode trade.Mode, key market.Key, title, format string, args ...any)

func (c *core) contractAlarms(a *contract, raise raiser) {
	name := c.name(a.ref())
	guarded := a.guarded()
	switch {
	case c.watching():
		return
	case a.mode != c.mode || c.suspect:
		// Right after a start nothing was read yet, and there may be no position.
		starting := c.mode == trade.ModeUnknown && !a.exposed() && c.now.Sub(c.priceOf(a.ref()).from) < noPriceAfter
		if guarded && !starting || a.exit != nil {
			raise(AlarmModeChanged, a.mode, a.key, "STOPS ARE FROZEN",
				"%s belongs to %s mode. Its stop does nothing until the server is back in that mode.", name, a.mode)
		}
		if c.suspect || c.mode == trade.ModeUnknown || a.mode != trade.ModeLive {
			return
		}
		for _, o := range a.flying() {
			if o.limited() && (o.phase == phaseAccepted || o.phase == phaseUnknown) {
				raise(AlarmNotCancelled, a.mode, a.key, notCancelled,
					"The %s order%s of %s belongs to LIVE mode and can still fill there %s %s. It cannot be cancelled from here now. Cancel it at your broker.",
					o.side, named(o), name, reach(o), a.in.FormatPrice(o.limit))
			}
		}
		return
	}

	x, covers := a.exit, a.coverage()
	for _, o := range a.flying() {
		switch {
		case o.phase == phaseQueued && o.reduces():
			raise(AlarmExitQueued, a.mode, a.key, "YOUR EXIT IS WAITING FOR APPROVAL",
				"Your exit of %s is waiting for approval in OpenAlgo; this terminal cannot protect you in this mode.", name)
		case c.unanswered(o):
			hint := "Choose it with Tab and press x to close again, and check it at your broker."
			if a.spot() || !o.full() {
				hint = "It is not sent again. Check it at your broker."
			}
			raise(AlarmExitUnknown, a.mode, a.key, "NO ANSWER TO YOUR EXIT",
				"There is no telling whether the order to close %s was placed. %s", name, hint)
		case o.limited() && (o.phase == phaseSending || o.phase == phaseUnknown) && (o.cancelled.IsZero() || o.restored && !o.found):
			// It is cancelled when it is found. As long as nobody can look, it can rest there. A
			// blank order book does not count: it can be one that could not be read. One with an
			// id is asked for by its id too, and can be from an earlier day.
			since, looked := o.sentAt, c.orderBookAt
			switch {
			case o.orderID != "":
				since, looked = o.acceptedAt, c.ordersReplyAt
			case o.restored:
				since = o.repliedAt // when this program started
			}
			switch {
			case c.now.Sub(later(since, looked)) >= unseenFor:
				raise(AlarmNotCancelled, a.mode, a.key, mayBeOpen,
					"There is no telling whether the %s order%s of %s is open there: the order book does not say. If it is, it can fill %s %s. %s It is cancelled when it is found. Look for it at your broker and cancel it there.",
					o.side, named(o), name, reach(o), a.in.FormatPrice(o.limit), covers)
			case o.alikeOpen && c.now.Sub(since) >= unseenFor:
				raise(AlarmNotCancelled, a.mode, a.key, mayBeOpen, oneAlike, o.side, name, reach(o), a.in.FormatPrice(o.limit), covers)
			}
		case o.limited():
			// One of the last session can be from an earlier day, which the server does not know.
			if !o.cancelled.IsZero() && c.now.Sub(o.cancelled) >= cancelWithin && (o.found || !o.restored) {
				raise(AlarmNotCancelled, a.mode, a.key, notCancelled,
					"The %s order%s of %s can still fill %s %s. It is cancelled again every 2 seconds. %s Cancel it at your broker.",
					o.side, named(o), name, reach(o), a.in.FormatPrice(o.limit), covers)
			}
		case !o.cancelled.IsZero() && c.now.Sub(o.cancelled) >= cancelWithin && (o.reduces() || x != nil):
			raise(AlarmNotCancelled, a.mode, a.key, "AN ORDER COULD NOT BE CANCELLED",
				"The %s order %s in %s may still fill. Nothing more is sent until it has ended. Cancel it at your broker.", o.side, o.orderID, name)
		}
	}
	if b := a.atBroker; b != nil && b.releasing && c.now.Sub(b.since) >= cancelWithin {
		raise(AlarmNotCancelled, a.mode, a.key, "THE BROKER'S STOP COULD NOT BE CANCELLED",
			"The stop order %s of %s may still fire, so nothing else is sent. Cancel it at your broker.", b.stop.OrderID, name)
	}
	if a.doubted != nil {
		raise(AlarmNotCancelled, a.mode, a.key, "A STOP ORDER MAY BE AT YOUR BROKER",
			"There is no telling whether your broker took the stop order of %s. Look for it there and cancel it: it could fire as well as the stop of this terminal, and open a new position.", name)
	}
	if b := a.atBroker; b != nil && b.resting && b.unseen >= missingReads {
		raise(AlarmNotReported, a.mode, a.key, "THE BROKER'S STOP IS MISSING",
			"The server does not list the stop order %s of %s any more. Check it at your broker, or choose it with Tab and press s to set a new stop here.", b.stop.OrderID, name)
	}
	if x != nil && !a.exitQueued() && (x.failures >= exitTries || x.nothing >= exitTries || c.now.Sub(x.started) >= exitTooLong) {
		raise(AlarmExitFailed, a.mode, a.key, "THE POSITION IS NOT CLOSED",
			"%s: %s. Close it at your broker if you must be out now.", name, c.exitProblem(a, x))
	}
	if a.unclaimed && a.stop == nil && a.want == nil && x == nil && !a.held().IsZero() {
		raise(AlarmNoStop, a.mode, a.key, "A POSITION HAS NO STOP",
			"%s of %s is open, and one of your last orders here may have opened it. Nothing protects it. Choose it with Tab, then press s to set a stop or x to close it.", a.held(), name)
	}
	if !a.puzzled.IsZero() && c.now.Sub(a.puzzled) >= bookLate {
		raise(AlarmNoStop, a.mode, a.key, "COINS MAY HAVE NO STOP",
			"The wallet has more of %s than your orders here explain. A limit order that was cancelled may have bought it, or an order that was not found. Nothing protects it. Look at your broker, and sell it there if you do not want it.", name)
	}
	if a.late(c.now) && (a.stop != nil || x != nil || !a.here.IsZero() || !a.seen.Decimal.IsZero()) {
		raise(AlarmPositionLate, a.mode, a.key, "THE POSITION IS NOT UP TO DATE",
			"The server does not show the last order in %s yet, so nothing is sent for it. Check it at your broker. Choose it with Tab and press x to close what the server shows.", name)
	}
	if a.disputed(c.now) {
		raise(AlarmPositionLate, a.mode, a.key, "THE POSITION IS NOT UP TO DATE",
			"The server shows %s of %s, and your last orders say %s. It may be behind. If it still shows this in a few seconds, it is believed. Check it at your broker.",
			a.same.size, name, a.base)
	}
	if c.unreported(a) {
		raise(AlarmNotReported, a.mode, a.key, "A POSITION IS MISSING",
			"The server has stopped reporting %s. Its stop stays until you decide.", name)
	}
	if !guarded || x != nil || a.stop.Broker != nil {
		return
	}
	rule := market.Lookup(a.key.Exchange).StopPrice
	p := c.priceOf(a.ref())
	blind := c.marketOf(a.key.Exchange) != market.MarketClosed && c.now.Sub(later(p.freshAt(rule, a.stop.Long), p.from)) >= noPriceAfter
	switch {
	case a.passed != hitNothing:
		raise(AlarmPastStop, a.mode, a.key, "A STOP WAS PASSED",
			"%s went past its level while this program was not watching. Its stop waits for your answer.", name)
	case blind:
		raise(AlarmNoPrice, a.mode, a.key, "STOPS ARE NOT WORKING",
			"There is no price for %s, so its stop cannot work.", name)
	case c.serverLost() && c.readFailure == trade.FailureRefused:
		raise(AlarmNoPrice, a.mode, a.key, "STOPS ARE NOT WORKING",
			"The stop of %s could not close it: %s. "+logIn, name, keyRefused)
	case c.serverLost():
		raise(AlarmNoPrice, a.mode, a.key, "STOPS ARE NOT WORKING",
			"The server does not answer, so the stop of %s could not close it.", name)
	case !a.hold.IsZero() && c.now.Sub(a.hold) >= bookLate:
		raise(AlarmNoPrice, a.mode, a.key, "STOPS ARE NOT WORKING",
			"The positions cannot be read, so the stop of %s waits.", name)
	}
}

const notCancelled = "A LIMIT ORDER COULD NOT BE CANCELLED"

// named returns the id of an order for a text, or nothing while it has none.
func named(o *order) string {
	if o.orderID == "" {
		return ""
	}
	return " " + o.orderID
}

// reach says on which side of its limit an order fills.
func reach(o *order) string {
	if o.side == trade.Sell {
		return "down to"
	}
	return "up to"
}

// exitProblem says in words what holds a close up.
func (c *core) exitProblem(a *contract, x *exit) string {
	flying := a.flying()
	switch {
	case slices.ContainsFunc(flying, (*order).inherited):
		return "an order of the last session is looked for first"
	case x.nothing >= exitTries:
		return "the server finds nothing to close, but the position is reported open"
	case x.why != "":
		return x.why
	case a.reduced:
		return "the server does not show the last close yet"
	case a.unexplained() != nil:
		return "it is not known what became of an earlier order"
	case !a.missing.IsZero():
		return "the server does not report the position"
	case c.overstated(a, a.held()):
		return "the server still shows the position from before the last orders"
	}
	return "it is still open"
}

// unreported reports whether a position with something to lose has been missing
// from the book for too long. A row with quantity 0 counts as missing while an
// entry has filled that the book has never shown. The wallet of a coin matters
// only when the coin cannot be sold without it.
func (c *core) unreported(a *contract) bool {
	switch {
	case a.stop == nil && a.here.IsZero():
		return false
	case a.baseKnown && !a.filled && a.here.IsZero() && a.held().IsZero():
		return false // the stop is for an entry that has not filled yet
	case a.spot():
		return a.exit != nil && len(a.flying()) == 0 && !a.missing.IsZero() && c.now.Sub(later(a.missing, a.touched)) >= notReportedFor
	}
	// It can have been missing for long before the order that opened it.
	missing := !a.missing.IsZero() && c.now.Sub(later(a.missing, a.opened)) >= notReportedFor
	behind := a.behind() && !a.settling.IsZero() && c.now.Sub(a.settling) >= notReportedFor
	return missing && !a.closed || behind
}

func upper(mode trade.Mode) string {
	if mode == trade.ModeLive {
		return "LIVE"
	}
	return "SANDBOX"
}

// ---------------------------------------------------------------------------
// Questions
// ---------------------------------------------------------------------------

// ask puts a question to the trader, unless it is already there.
func (c *core) ask(q Question) {
	for _, old := range c.questions {
		if old.Kind == q.Kind && old.Key == q.Key {
			return
		}
	}
	c.questionCount++
	q.ID, q.Mode, q.AskedAt = c.questionCount, c.mode, c.now
	c.questions = append(c.questions, q)
	c.urgent = true
}

func (c *core) askPastStop(a *contract) {
	level, name := a.stop.StopPrice, "stop"
	if a.passed == hitTarget {
		level, name = a.stop.TargetPrice, "target"
	}
	c.ask(Question{
		Kind: AskPastStop, Key: a.key, Title: c.name(a.ref()) + " is past its " + name,
		Text: fmt.Sprintf("The price is %s and the %s is %s. It got there while this program was not watching. Close the position now?",
			a.in.FormatPrice(c.reference(a, a.stop.Long)), name, a.in.FormatPrice(level)),
		Choices: []Choice{{AnswerClose, "close it now"}, {AnswerKeep, "keep it, the stop works from now on"}},
	})
}

func (c *core) askSamePosition(a *contract) {
	was, is := a.in.FormatPrice(a.before), a.in.FormatPrice(a.average)
	c.ask(Question{
		Kind: AskSamePosition, Key: a.key, Title: "Is " + c.name(a.ref()) + " still the same position?",
		Text: fmt.Sprintf("Its average price was %s and is now %s. It changed while this program was not watching. "+
			"The position may have been closed and opened again, or your broker works the price out anew each day.", was, is),
		Choices: []Choice{
			{AnswerKeep, "the same: keep stop and target as they are"},
			{AnswerNew, "a new one: set stop and target again, from " + is},
		},
	})
}

// answerSamePosition keeps the stop, or works it out again for a position that
// was opened elsewhere at the average price the server names.
func (c *core) answerSamePosition(a *contract, answer Answer) {
	a.before = decimal.Zero
	if answer == AnswerNew {
		long, entry := a.stop.Long, c.bookAverage(a)
		next := levels(long, a.stop.Protection, entry)
		a.setLeg(a.held(), entry)
		a.entry, a.approx, a.anchor = entry, false, entry
		a.here, a.ours = decimal.Zero, decimal.Zero
		a.stop, a.verify, a.passed = &next, true, hitNothing // the price may be past the new levels too
		c.say("%s: a new position from %s, stop %s, target %s", c.name(a.ref()), a.in.FormatPrice(entry), level(a, next.StopPrice), level(a, next.TargetPrice))
	}
	c.save(a.mode)
	c.judge(a)
}

func (c *core) askCloseElsewhere(a *contract, pressedAt time.Time) {
	c.elsewherePress = pressedAt
	c.ask(Question{
		Kind: AskCloseElsewhere, Key: a.key, Title: "Close " + c.name(a.ref()) + "?",
		Text:    fmt.Sprintf("The position of %s was not opened in this terminal.", a.held()),
		Choices: []Choice{{AnswerYes, "close it"}, {AnswerNo, "leave it"}}, Enter: AnswerYes, Esc: AnswerNo,
	})
}

func (c *core) askCancelBrokerStop(a *contract) {
	c.ask(Question{
		Kind: AskCancelBrokerStop, Key: a.key, Title: "Cancel the stop at the broker?",
		Text: fmt.Sprintf("Order %s is the only stop of %s. When it is cancelled, the stop of this terminal takes over.",
			a.atBroker.stop.OrderID, c.name(a.ref())),
		Choices: []Choice{{AnswerYes, "cancel it"}, {AnswerNo, "leave it"}}, Enter: AnswerYes, Esc: AnswerNo,
	})
}

func (c *core) askEndWait(a *contract, o *order) {
	q := Question{Kind: AskEndWait, Key: a.key, Title: "An order has an unknown outcome", Esc: AnswerNo}
	switch {
	case o.phase == phaseQueued:
		q.Title = "An order waits for approval"
		q.Text = fmt.Sprintf("The %s order of %s waits for approval in OpenAlgo and can still be placed. Was it refused there?", o.side, c.name(a.ref()))
		q.Choices = []Choice{{AnswerYes, "it was refused, forget it"}, {AnswerNo, "keep waiting"}}
	case o.unsure:
		q.Text = fmt.Sprintf("The order book has an order like the %s order of %s, but it can be one of another program. Look at your broker first. Was yours never placed?",
			o.side, c.name(a.ref()))
		q.Choices = []Choice{{AnswerYes, "it was never placed, go on"}, {AnswerNo, "keep looking"}}
	case o.reduces():
		q.Text = fmt.Sprintf("No sign of the %s order of %s so far%s. Look at your broker first: closing twice can open a new position. Was it never placed?",
			o.side, c.name(a.ref()), because(o.reason))
		q.Choices = []Choice{{AnswerYes, "it was never placed, go on"}, {AnswerNo, "keep looking"}}
	default:
		q.Text = fmt.Sprintf("No sign of the %s order of %s so far%s. Stop looking and allow orders again?", o.side, c.name(a.ref()), because(o.reason))
		q.Choices, q.Enter = []Choice{{AnswerYes, "allow orders again"}, {AnswerNo, "keep looking"}}, AnswerYes
	}
	c.ask(q)
}

// lookedAlike notes whether the order book has a row that can be this order or another
// one. The question about the order says so, so it is asked again when that changes.
func (c *core) lookedAlike(o *order, unsure bool) {
	if o.unsure == unsure {
		return
	}
	o.unsure, o.asked = unsure, false
	c.questions = slices.DeleteFunc(c.questions, func(q Question) bool {
		return q.Kind == AskEndWait && q.Key == o.key && q.Mode == o.mode
	})
}

func (c *core) askNotReported(a *contract) {
	c.ask(Question{
		Kind: AskNotReported, Key: a.key, Title: c.name(a.ref()) + " is not reported any more",
		Text: "The server has not reported this position for 10 seconds. It may be closed, or the server may not be able to read it. Drop its stop?",
		Choices: []Choice{
			{AnswerNo, "keep the stop and keep looking"}, {AnswerYes, "the position is closed, drop the stop"},
		},
	})
}

// waitable returns an order the trader may stop waiting for: both the order book
// and the position have been read since, and showed no sign of it.
func (c *core) waitable(a *contract) *order {
	for _, o := range a.flying() {
		switch {
		case o.phase == phaseQueued:
			return o
		case o.full() || o.open || o.phase != phaseUnknown || !c.unchanged(a, o):
		case o.reduces() && (o.looks < 3 || c.now.Sub(o.repliedAt) < notFoundFor):
			// Another sale could go out right after the answer.
		case o.looks > 0:
			return o
		}
	}
	return nil
}

// withdrawQuestions takes every question back. They are about the positions of a mode
// the server has left, or may have left. What still matters is asked again.
func (c *core) withdrawQuestions() {
	c.questions = nil
	for _, a := range c.contracts {
		for _, o := range a.orders {
			o.asked = false
		}
	}
}

// reviewQuestions asks what has to be asked and withdraws what no longer
// matters.
func (c *core) reviewQuestions() {
	if c.suspect && len(c.questions) > 0 {
		c.withdrawQuestions()
	}
	for _, a := range c.contracts {
		if a.mode != c.mode || c.suspect || c.watching() {
			continue
		}
		if o := c.waitable(a); o != nil && !o.asked {
			o.asked = true
			c.askEndWait(a, o)
		}
		if c.unreported(a) && !a.keep {
			c.askNotReported(a)
		}
		if c.replaced(a) {
			c.askSamePosition(a)
		}
	}
	c.reviewQuit()
	c.questions = slices.DeleteFunc(c.questions, func(q Question) bool {
		a := c.find(q.Mode, q.Key)
		if a == nil {
			return true
		}
		switch q.Kind {
		case AskPastStop:
			return a.stop == nil || !a.verify || a.passed == hitNothing || a.exit != nil || c.replaced(a)
		case AskSamePosition:
			return !c.replaced(a)
		case AskNotReported:
			return !c.unreported(a) || a.keep
		case AskCloseElsewhere:
			return a.held().IsZero() || a.exit != nil
		case AskCancelBrokerStop:
			return a.atBroker == nil || a.atBroker.releasing
		case AskEndWait:
			return c.waitable(a) == nil
		case AskQuit:
			return !c.quitting || !c.needsAnswer(a)
		}
		return false
	})
}

// reply takes in the trader's answer.
func (c *core) reply(cmd Reply) {
	index := slices.IndexFunc(c.questions, func(q Question) bool { return q.ID == cmd.Question })
	if index < 0 {
		return
	}
	q := c.questions[index]
	if !slices.ContainsFunc(q.Choices, func(choice Choice) bool { return choice.Answer == cmd.Answer }) {
		return
	}
	c.questions = slices.Delete(c.questions, index, index+1)
	a := c.find(q.Mode, q.Key)
	if a == nil || q.Mode != c.mode || c.suspect {
		return
	}
	switch q.Kind {
	case AskPastStop:
		c.answerPastStop(a, cmd.Answer)
	case AskSamePosition:
		if c.replaced(a) {
			c.answerSamePosition(a, cmd.Answer)
		}
	case AskNotReported:
		if cmd.Answer == AnswerYes {
			c.say("%s: the stop is dropped", c.name(a.ref()))
			c.drop(a)
		} else {
			a.keep = true
		}
	case AskCloseElsewhere:
		if cmd.Answer == AnswerYes {
			c.startExit(a, store.PurposeClose, c.elsewherePress, decimal.Zero)
		}
	case AskCancelBrokerStop:
		if cmd.Answer == AnswerYes {
			c.releaseBroker(a)
		}
	case AskEndWait:
		if o := c.waitable(a); o != nil && cmd.Answer == AnswerYes {
			if a.exitQueued() && a.exit != nil {
				// Another close would wait for approval as well, so the trader decides
				// what happens now. The stop asks before it closes.
				a.exit, a.verify = nil, a.stop != nil
			}
			c.giveUp(a, o)
		}
	case AskQuit:
		c.answerQuit(a, cmd.Answer)
	}
}

func (c *core) answerPastStop(a *contract, answer Answer) {
	if answer == AnswerClose {
		purpose := store.PurposeStop
		if a.passed == hitTarget {
			purpose = store.PurposeTarget
		}
		a.verify, a.passed = false, hitNothing
		c.startExit(a, purpose, c.now, c.reference(a, a.stop.Long))
		return
	}
	// The level that was passed would be reached again at once, so it moves to its
	// distance from the current price. Everything else stays.
	price, stop, p := c.reference(a, a.stop.Long), *a.stop, a.stop.Protection
	if a.passed == hitTarget {
		stop.TargetPrice = ahead(stop.Long, price, p.Target.Points(price))
	} else {
		distance := p.Stop
		if !distance.IsSet() {
			distance = p.Trail
		}
		stop.StopPrice = ahead(stop.Long, price, distance.Points(price).Neg())
		stop.Best, a.anchor = price, price
	}
	a.stop, a.verify, a.passed = &stop, false, hitNothing
	c.say("%s keeps running, stop %s, target %s", c.name(a.ref()), level(a, stop.StopPrice), level(a, stop.TargetPrice))
	c.save(a.mode)
}

func level(a *contract, price decimal.Decimal) string {
	if price.IsZero() {
		return "none"
	}
	return a.in.FormatPrice(price)
}

// drop forgets a position because the trader says that it is closed. An entry that
// is still working could open it again, so it is cancelled and followed. The answer says
// nothing about a limit entry nobody has found yet: it can rest at the broker, so it is
// looked for as before.
func (c *core) drop(a *contract) {
	var past []decimal.Decimal
	if a.closing() != nil {
		past = a.between(decimal.Zero, false) // the close may have worked, and the book may be late
	}
	c.callOff(a)
	for _, o := range a.flying() {
		c.cancel(o)
		if o.limited() || o.phase == phaseAccepted && !o.reduces() {
			continue
		}
		if o.phase != phaseAccepted {
			c.ghosts = append(c.ghosts, o)
		}
		c.finish(a, o, OrderUnknown, zeroFill)
	}
	a.reduced = false
	c.settleAround(a, decimal.Zero, c.now)
	a.past, a.pastUntil = past, c.now.Add(notReportedFor)
}
