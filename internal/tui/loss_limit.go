package tui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// This file is the loss limit of the day on screen: the cell in the rule of the messages,
// and the window that sets, raises and removes it. The rules are in
// docs/specs/2026-12-27-loss-limit-design.md. The engine keeps them; here it is only asked
// and shown.

const (
	amountRoom = 12 // characters

	// raiseAnswer is how long the engine has to begin the wait for a higher limit. It says
	// why not in a message.
	raiseAnswer = 2 * time.Second

	whyWaits = "nothing has changed yet, wait until the time is over"
)

// lossWindow sets, lowers, raises and removes the limit.
type lossWindow struct {
	mode     trade.Mode // the window is about this mode and this currency as long as it is open
	currency string
	over     string // why the window has ended, or ""

	amount string // what is in the field
	typed  bool   // else the first key replaces it
	yes    bool   // y was pressed for what asks says
	asked  askFor
	// news counts what appeared to be read before Enter counts. A question that goes away,
	// as "4" becomes 4000, is not among it: that would refuse the Enter after the last digit.
	news int
	// raising is true once the wait for a higher limit was asked for, at raisedAt, and waits
	// once the engine has begun it.
	raising, waits bool
	raisedAt       time.Time

	problem string // what is wrong, or ""
	back    popup  // the window it was opened from, or nil
}

// askFor is what y has to be pressed for first.
type askFor uint8

const (
	askNothing askFor = iota
	askRemove
	askLock // this much is lost already
)

func (m *model) openLossLimit(back popup) {
	l := m.snap.Limit
	w := &lossWindow{mode: m.snap.Mode, currency: l.Currency, back: back}
	if l.State != engine.LimitOff {
		w.amount = l.Amount.String()
	}
	if l.Raising != nil {
		m.send(engine.DropRaise{}) // the wait of a window that is gone
	}
	m.popup = w
	w.follow(m.snap)
}

// close goes back to the window it was opened from. A wait that goes on ends.
func (w *lossWindow) close(m *model) {
	if w.raising {
		m.send(engine.DropRaise{})
	}
	m.popup = w.back
}

func (w *lossWindow) name(m *model) string {
	return fmt.Sprint("loss limit ", w.mode, w.over, w.news, w.raising, w.ready(m), m.snap.Limit.Unset)
}

// ready reports whether the wait for a higher limit is over.
func (w *lossWindow) ready(m *model) bool {
	r := m.snap.Limit.Raising
	return w.raising && r != nil && !m.now.Before(r.ReadyAt)
}

// follow brings the window up to date with a new snapshot.
func (w *lossWindow) follow(s *engine.Snapshot) {
	switch {
	case w.over != "":
		return
	case s.Mode != w.mode:
		w.over, w.raising = "The mode of the server is another one now, so this has ended. Each mode has its own limit.", false
		return
	case s.Limit.Currency != w.currency:
		w.over, w.raising = "Another symbol is open now, so this has ended.", false
		return
	}
	switch {
	case !w.raising:
	case s.Limit.Raising != nil:
		w.waits = true
	case w.waits:
		w.raising, w.waits, w.typed = false, false, false
		w.problem = "The wait has ended before the limit was raised. Enter starts it again."
	case s.At.Sub(w.raisedAt) > raiseAnswer:
		w.raising, w.typed = false, false
		w.problem = "The limit cannot be raised now. The last message says why."
	}
	if asks := w.asks(s); asks != w.asked {
		if w.asked, w.yes = asks, false; asks != askNothing {
			w.news++
		}
	}
}

// parsed returns the amount in the field, and false when it is none.
func (w *lossWindow) parsed() (decimal.Decimal, bool) {
	amount, err := decimal.NewFromString(w.amount)
	return amount, err == nil && isAmount(w.amount) && amount.IsPositive()
}

// isAmount reports whether text can be part of an amount.
func isAmount(text string) bool { return text != "" && strings.Trim(text, "0123456789.") == "" }

func (w *lossWindow) asks(s *engine.Snapshot) askFor {
	l := s.Limit
	amount, ok := w.parsed()
	switch {
	case w.raising || l.Unset != "":
	case w.amount == "" && l.State != engine.LimitOff && w.typed:
		return askRemove
	case ok && !w.raises(l, amount) && l.State != engine.LimitLocked && l.Loss.Valid && l.Loss.Decimal.GreaterThanOrEqual(amount):
		return askLock
	}
	return askNothing
}

func (w *lossWindow) raises(l engine.Limit, amount decimal.Decimal) bool {
	return l.State != engine.LimitOff && amount.GreaterThan(l.Amount)
}

func (w *lossWindow) press(m *model, key, text string, repeat bool) (tea.Cmd, bool) {
	if w.over != "" || m.snap.Limit.Unset != "" {
		return nil, false // there is nothing to change
	}
	if w.raising {
		if key == keyEnter && !repeat && m.confirmed() {
			w.raise(m)
		}
		return nil, key == keyEnter || isAmount(text)
	}
	switch {
	case key == keyEnter:
		if !repeat && m.confirmed() {
			w.save(m)
		}
	case key == keyYes && w.asked != askNothing:
		if !m.held(key, repeat) && !w.yes {
			w.yes = true
			w.news++
		}
	case key == keyBack || key == "ctrl+h":
		w.take(erase(w.amount), "")
	case key == keyPaste:
		w.take(w.paste(text))
	case isAmount(text):
		w.take(typeInto(w.amount, w.typed, text, amountRoom))
	case text != "" && key != "q":
		w.problem = "digits only, such as 5000"
	default:
		return nil, false
	}
	w.follow(m.snap)
	return nil, true
}

func (w *lossWindow) take(value, problem string) {
	if w.problem = problem; problem == "" {
		w.amount, w.typed, w.yes = value, true, false
	}
}

// paste takes the whole text or nothing: a part of a number is another number.
func (w *lossWindow) paste(text string) (after, problem string) {
	value := *w
	if value.amount += strings.TrimSpace(text); !w.typed {
		value.amount = strings.TrimSpace(text)
	}
	_, ok := value.parsed()
	switch {
	case !ok || strings.TrimSpace(text) == "":
		return "", "nothing was pasted: only a number above zero goes here, such as 5000."
	case len(value.amount) > amountRoom:
		return "", "nothing was pasted: " + noRoom
	}
	return value.amount, ""
}

// save sends what is in the field.
func (w *lossWindow) save(m *model) {
	l := m.snap.Limit
	amount, ok := w.parsed()
	var command engine.Command = engine.SetLimit{Mode: w.mode, Amount: amount, Currency: w.currency, LockNow: w.asked == askLock}
	switch {
	case w.asked != askNothing && !w.yes:
		m.refuse(whyYesFirst, keyEnter, 1)
		return
	case w.asked == askRemove:
		command = engine.RemoveLimit{Mode: w.mode}
	case w.amount == "":
		w.problem = "type an amount first, such as 5000"
		return
	case !ok:
		w.typed, w.problem = false, "the amount must be a number above zero, such as 5000"
		return
	case w.raises(l, amount):
		w.beginRaise(m, amount)
		return
	}
	if m.send(command) {
		m.popup = w.back
	}
}

func (w *lossWindow) beginRaise(m *model, amount decimal.Decimal) {
	l := m.snap.Limit
	switch {
	case m.on():
		w.problem = "It can only be raised with scalping off: press Esc first."
	case !l.Loss.Valid || l.NoPrice != "":
		w.problem = "It cannot be raised now, because the loss of the day is not known: there is no price for " + orUnknown(l.NoPrice) + "."
	case !amount.GreaterThan(l.Loss.Decimal):
		w.problem = "You have lost that much today already."
	default:
		w.problem, w.waits = "", false
		w.raising, w.raisedAt = m.send(engine.RaiseLimit{Mode: w.mode, Amount: amount}), m.now
	}
}

func (w *lossWindow) raise(m *model) {
	r := m.snap.Limit.Raising
	if r == nil || !w.ready(m) {
		m.refuse(whyWaits, keyEnter, 1)
		return
	}
	if m.send(engine.RaiseLimit{Mode: w.mode, Amount: r.To, Wait: r.Number}) {
		m.popup = w.back
	}
}

func (w *lossWindow) view(m *model, width, _ int) []string {
	t, s, l := m.theme, m.snap, m.snap.Limit
	width = min(width, 66)
	inner := width - 4
	const title = "LOSS LIMIT OF THE DAY"
	lines := []string{""}
	say := func(style lipgloss.Style, text string, room int) {
		for _, line := range wrap(text, inner, room) {
			lines = append(lines, style.Render(left(line, inner)))
		}
	}
	switch {
	case w.over != "":
		say(t.warn, w.over, 4)
		return m.window(t.frameOff, title, append(lines, ""), width, m.escHint("close"))
	case l.Unset != "":
		say(t.warn, "No limit can be set or changed now: "+l.Unset+".", 4)
		return m.window(t.frameOff, title, append(lines, ""), width, m.escHint("close"))
	case w.raising:
		return w.raiseView(m, width)
	}

	row := func(label, value string) {
		lines = append(lines, t.dim.Render(left(label, 13))+left(value, inner-13))
	}
	mode, other := t.live.Render(" LIVE "), "sandbox has its own"
	if s.Mode == trade.ModeSandbox {
		mode, other = t.sandbox.Render(" SANDBOX "), "live has its own"
	}
	row("Mode", mode+"  "+t.dim.Render(other))
	row("Limit now", t.limitNow(l))
	row("Today", lostText(l))
	for _, a := range s.Day {
		if a.Currency == l.Currency {
			row("Server says", plus(a.Amount)+amountText(l, a.Amount)+" "+flat(l.Currency)+" for the whole account, not counted")
		}
	}
	lines = append(lines, "",
		left(t.key.Render("> ")+left("Amount", 11)+t.numberBox(w.amount, true, w.typed, amountRoom)+" "+flat(l.Currency), inner), "")

	const room = 6
	from := len(lines)
	switch {
	case w.problem != "":
		say(t.warn, sentence(w.problem), room)
	case w.asked == askRemove && l.Traded:
		say(t.warn, "This removes the limit when the next day begins, on "+limitEnds(l)+". Until then it stays. "+w.next(), room)
	case w.asked == askRemove:
		say(t.warn, "This removes the limit. "+w.next(), room)
	case w.asked == askLock:
		say(t.warn, "You have lost that much today already. This turns scalping off at once, and no entry is sent until "+limitEnds(l)+". "+w.next(), room)
	default:
		at := "at the last traded price"
		if market.Lookup(l.Clock).StopPrice == market.StopOnBook {
			at = "at the bid or ask"
		}
		say(t.plain, "When the loss reaches it, scalping turns off and no entry is sent until "+limitEnds(l)+". Closing, stops and F6 go on working. It closes NOTHING by itself: the loss can become larger.", 3)
		say(t.dim, "Counted: what this scalper bought and sold, an open position "+at+". Not counted: charges, and what was traded anywhere else.", 3)
	}
	lines = append(lines[:from], pad(lines[from:], room)...)
	if names := notCounted(l); names != "" {
		lines = append(lines, t.warn.Render(left("Not counted here: "+names, inner)))
	}
	if s.Activation.On {
		lines = append(lines, t.warn.Render(left("The arrow keys do not trade while this is open.", inner)))
	}
	keys := "Enter set   "
	switch {
	case w.asked != askNothing:
		keys = "y, then Enter   "
	case w.amount == "":
		keys = ""
	}
	return m.window(t.frameOff, title, lines, width, keys+m.escHint("close"))
}

// next says which key is missing when the trader is asked for y first.
func (w *lossWindow) next() string {
	if w.yes {
		return "Press Enter to do it."
	}
	return "Press y, then Enter."
}

func (w *lossWindow) raiseView(m *model, width int) []string {
	t, l := m.theme, m.snap.Limit
	inner := width - 4
	amount, _ := w.parsed()
	lines := []string{""}
	for _, line := range wrap(fmt.Sprintf("From %s to %s %s, in %s. Today: %s. You set the limit to stop yourself on a day like this.",
		amountText(l, l.Amount), amountText(l, amount), flat(l.Currency), modeName(w.mode), lostText(l)), inner, 4) {
		lines = append(lines, left(line, inner))
	}
	text, keys := "Enter raises it now. Scalping stays off until you turn it on.", "Enter raise   "
	if !w.ready(m) {
		wait := time.Minute
		if l.Raising != nil {
			wait = l.Raising.ReadyAt.Sub(m.now)
		}
		text, keys = fmt.Sprintf("Wait %d seconds. Nothing has changed yet.", int((wait+time.Second-1)/time.Second)), ""
	}
	lines = append(lines, "", t.warn.Render(left(text, inner)), "")
	return m.window(t.warn, "RAISE THE LOSS LIMIT?", lines, width, keys+m.escHint("keep "+amountText(l, l.Amount)))
}

// ---------------------------------------------------------------------------
// The words for it
// ---------------------------------------------------------------------------

// lossMarks is the cell in the rule of the messages, right of a title that takes this many
// columns. Without a limit there is none.
func (m *model) lossMarks(width, title int) []mark {
	l := m.snap.Limit
	text := limitText(l, false)
	if room := width - title - 8; lipgloss.Width(text) > room {
		text = strings.TrimRight(left(text, room), " ,")
	}
	if text == "" {
		return nil
	}
	t, style := m.theme, m.theme.dim
	switch l.State {
	case engine.LimitLocked:
		style = t.alarm
	case engine.LimitNear, engine.LimitChecking, engine.LimitNotWorking:
		style = t.warn
	default:
		if len(l.NotCounted) > 0 {
			style = t.warn
		}
	}
	return []mark{caption(width-lipgloss.Width(text)-4, text, style)}
}

// limitText says how far the limit is used. With hide no amount is in it, and every word
// stays.
func limitText(l engine.Limit, hide bool) string {
	text := "LOSS LIMIT "
	if hide {
		text += "set"
	} else {
		loss := unknown
		if l.Loss.Valid {
			loss = about(l) + amountText(l, decimal.Max(l.Loss.Decimal, decimal.Zero))
		}
		text += loss + " of " + amountText(l, l.Amount) + " " + flat(l.Currency)
	}
	switch l.State {
	case engine.LimitOff:
		return ""
	case engine.LimitLocked:
		text = "LOSS LIMIT REACHED, LOCKED to " + limitEnds(l)
	case engine.LimitNotWorking:
		if text = "LOSS LIMIT NOT WORKING"; l.NoPrice != "" {
			text += ", no price for " + flat(l.NoPrice)
		}
	case engine.LimitChecking:
		text += ", CHECKING"
	case engine.LimitNear:
		text += ", OVER 80% USED"
	}
	if names := notCounted(l); names != "" {
		text += ", " + names + " NOT COUNTED"
	}
	return text
}

// notCounted names what does not count, or how many there are.
func notCounted(l engine.Limit) string {
	switch len(l.NotCounted) {
	case 0:
		return ""
	case 1:
		return flat(l.NotCounted[0].Symbol)
	}
	return fmt.Sprint(len(l.NotCounted))
}

// limitEnds writes when the day is over.
func limitEnds(l engine.Limit) string { return engine.DayEnd(l.Until, l.Clock, time.Local) }

func about(l engine.Limit) string {
	if l.Approximate {
		return "~"
	}
	return ""
}

// amountText writes an amount of the limit. A loss is cut and not rounded, so that it never
// looks like the limit before it is there.
func amountText(l engine.Limit, amount decimal.Decimal) string {
	places := int32(0)
	if size := decimal.Max(l.Amount, amount.Abs()); size.LessThan(decimal.NewFromInt(100)) || !l.Amount.IsInteger() {
		places = 2
	}
	if amount.Equal(l.Amount) {
		places = max(places, -l.Amount.Exponent())
	}
	return market.Lookup(l.Clock).FormatNumber(amount.Truncate(places), places)
}

// lostText says what was lost or won here.
func lostText(l engine.Limit) string {
	switch {
	case !l.Loss.Valid && l.NoPrice != "":
		return "not known, no price for " + flat(l.NoPrice)
	case !l.Loss.Valid:
		return "not known"
	case l.Loss.Decimal.IsZero():
		return "nothing lost here"
	case l.Loss.Decimal.IsNegative():
		return "won " + about(l) + amountText(l, l.Loss.Decimal.Neg()) + " " + flat(l.Currency) + " here"
	}
	return "lost " + about(l) + amountText(l, l.Loss.Decimal) + " " + flat(l.Currency) + " here"
}

// limitNow is the limit in the window.
func (t theme) limitNow(l engine.Limit) string {
	if l.State == engine.LimitOff {
		return "none"
	}
	text := amountText(l, l.Amount) + " " + flat(l.Currency) + " a day"
	switch {
	case l.State == engine.LimitLocked:
		return text + ", " + t.warn.Render("reached, locked to "+limitEnds(l))
	case l.State == engine.LimitNotWorking:
		return text + ", " + t.warn.Render("does not work now")
	case l.Ends:
		return text + ", removed on " + limitEnds(l)
	}
	return text
}

// lossLabel is the limit in the window that turns scalping on.
func (t theme) lossLabel(l engine.Limit) string {
	if l.State == engine.LimitOff {
		return "none, l sets one"
	}
	text := amountText(l, l.Amount) + " " + flat(l.Currency) + " a day"
	switch {
	case len(l.NotCounted) > 0:
		return t.warn.Render(text + ", does NOT count " + notCounted(l))
	case !l.Loss.Valid:
		return text + ", used: not known"
	}
	return text + ", " + about(l) + amountText(l, decimal.Max(l.Loss.Decimal, decimal.Zero)) + " used"
}
