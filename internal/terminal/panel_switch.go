package terminal

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

func init() {
	Register(Spec{ID: PanelSwitch, Title: "Mode of the server", New: func() Panel { return &switchPanel{} }, Overlay: true, Width: 74, Height: 20})
}

// switchPanel asks before the server is switched between live and sandbox, and shows
// how that went. It is about the one mode it was opened in: after any change of the mode
// it has ended, and never turns into the question about the way back.
type switchPanel struct {
	from    trade.Mode // the mode it was opened in
	changes uint64     // and desk.Server.ModeChanges then
	yes     bool       // y was pressed, which only the way to live needs
	sent    uint64     // the ticket.ModeSwitch it shows, once there is one
	nothing bool       // and that one has certainly changed nothing

	top  int
	last int // the largest top at the newest drawing
	read int // how many lines of the text were on screen
}

// switchStage is what the window is about now.
type switchStage uint8

const (
	switchAsks    switchStage = iota // a key switches the server
	switchRefuses                    // it cannot be switched now
	switchOver                       // the mode is not the one it was opened in any more
	switchRuns                       // the server was asked
	switchHasRun                     // and has named its mode
)

// begin prepares the window for a new question. A switch that still runs is shown
// instead of one.
func (p *switchPanel) begin(f Frame) {
	*p = switchPanel{from: f.Desk.Server.Mode, changes: f.Desk.Server.ModeChanges}
	if s := f.Tickets.Switch; s.Running() {
		p.sent, p.from = s.ID, s.From
	}
}

func (p *switchPanel) to() trade.Mode { return ticket.OtherMode(p.from) }

func (p *switchPanel) stage(f Frame) (stage switchStage, why string) {
	if p.sent != 0 {
		switch s := f.Tickets.Switch; {
		case s == nil || s.ID != p.sent || s.State == ticket.SwitchEnded && s.Text == "":
			return switchOver, ""
		case s.Running():
			return switchRuns, ""
		}
		return switchHasRun, ""
	}
	if f.Desk.Server.ModeChanges != p.changes || f.Desk.Server.Mode != p.from {
		return switchOver, ""
	}
	if err := f.Tickets.SwitchRefused(f.Desk.Server, f.Now); err != nil {
		return switchRefuses, err.Error()
	}
	return switchAsks, ""
}

// Needs asks for what stays open in the mode that is left.
func (p *switchPanel) Needs(Frame) desk.Needs {
	return desk.Needs{Closely: true, Topics: desk.TopicOrders | desk.TopicGTTs}
}

// Actions has two that need one deliberate press, as sending an order does. The shell
// sees to that for an action with Sends.
func (p *switchPanel) Actions() []Action {
	scroll := func(name, what, key string, by func(f Frame) int) Action {
		return Action{ID: "switch." + name, Name: what, Keys: []string{key}, Run: func(_ Host, f Frame) { p.scroll(by(f)) }}
	}
	page := func(f Frame) int { return max(f.Height-6, 1) }
	return []Action{
		{
			ID: "switch.confirm", Name: "Switch the server to the other mode", Keys: []string{enterKey}, Sends: true,
			Ready: p.ready, Run: p.confirm,
		},
		{
			ID: "switch.accept", Name: "Yes, trade with real money", Keys: []string{"y"}, Sends: true,
			Ready: p.asksForYes, Run: func(Host, Frame) { p.yes = true },
		},
		scroll("up", "Scroll up", "up", func(Frame) int { return -1 }),
		scroll("down", "Scroll down", "down", func(Frame) int { return 1 }),
		scroll("page-up", "Scroll up one page", "pgup", func(f Frame) int { return -page(f) }),
		scroll("page-down", "Scroll down one page", "pgdown", page),
	}
}

func (p *switchPanel) scroll(by int) { p.top = min(max(p.top+by, 0), p.last) }

const (
	switchNothing = "there is nothing to switch any more, close this window"
	switchUnread  = "scroll down first and read the rest"
)

// asksForYes says whether y does something now.
func (p *switchPanel) asksForYes(f Frame) (ok bool, why string) {
	switch stage, why := p.stage(f); {
	case stage == switchRefuses:
		return false, why
	case stage != switchAsks:
		return false, switchNothing
	case p.to() != trade.ModeLive:
		return false, "y is only for the switch to live, enter switches to sandbox"
	case p.unread(f):
		return false, switchUnread
	case p.yes:
		return false, "you have said yes, enter switches"
	}
	return true, ""
}

// ready says whether enter switches now. ticket.Tickets checks everything again but
// what was on screen, which only this panel knows.
func (p *switchPanel) ready(f Frame) (ok bool, why string) {
	switch stage, why := p.stage(f); {
	case stage == switchRefuses:
		return false, why
	case stage != switchAsks:
		return false, switchNothing
	case p.unread(f):
		return false, switchUnread
	case p.to() == trade.ModeLive && !p.yes:
		return false, "press y first, orders are real in live mode"
	}
	return true, ""
}

func (p *switchPanel) confirm(h Host, _ Frame) {
	id, err := h.Tickets().Switch(p.to(), p.changes)
	if err != nil {
		h.Say(ticket.LevelWarning, sentence(err.Error()))
		return
	}
	p.sent, p.top, p.read = id, 0, 0
	h.Say(ticket.LevelNote, "") // the notice about the switch takes the line
}

func (p *switchPanel) unread(f Frame) bool { return p.read < len(p.body(f)) }

// View draws the modes and what the keys do in fixed places, and the text between
// them. That part scrolls when there is no room for all of it.
func (p *switchPanel) View(f Frame) string {
	if stage, _ := p.stage(f); stage != switchAsks {
		p.yes = false
	}
	if s := f.Tickets.Switch; s != nil && s.ID == p.sent && !s.Running() {
		p.nothing = s.Outcome == trade.SwitchRefused || s.Outcome == trade.SwitchBusy || s.Outcome == trade.SwitchNotSent
	}
	head := []string{p.band(f)}
	if f.Height >= 8 {
		head = append(head, "", f.Theme.Bold.Render(p.question(f)), "")
	}
	body := p.body(f)
	room := max(f.Height-len(head)-1, 0)
	p.last = max(len(body)-room, 0)
	p.scroll(0)
	lines := head
	for i := range room {
		line := ""
		if at := p.top + i; at < len(body) {
			line = body[at]
		}
		lines = append(lines, line)
	}
	if p.top <= p.read {
		p.read = max(p.read, min(p.top+room, len(body)))
	}
	return Block(append(lines, p.foot(f)), f.Width, f.Height)
}

// band is the first line: the mode now, and the one after it, in the blocks of the
// first line of the screen.
func (p *switchPanel) band(f Frame) string {
	now := f.Theme.Server(f.Desk.Server) + " now"
	switch stage, _ := p.stage(f); stage {
	case switchAsks, switchRefuses:
		if p.to() != trade.ModeUnknown {
			return now + "     ->     " + f.Theme.Mode(p.to()) + " after the switch"
		}
	case switchRuns:
		if s := f.Tickets.Switch; f.Desk.Server.Switching != trade.ModeUnknown {
			return f.Theme.Server(f.Desk.Server) + " from " + reviewModeName(s.From) + " to " + reviewModeName(s.To)
		}
	}
	return now
}

func (p *switchPanel) question(f Frame) string {
	switch stage, _ := p.stage(f); stage {
	case switchAsks:
		return "Switch the server to " + reviewModeName(p.to()) + "?"
	case switchRefuses:
		return "The mode cannot be switched now."
	case switchRuns:
		return "The server is switching. Nothing is sent meanwhile."
	case switchHasRun:
		return "The switch is over."
	}
	if p.asked() {
		return "The server was asked for " + reviewModeName(p.to()) + " from here."
	}
	return "This question has ended. Nothing was switched from here."
}

// asked reports whether the server may have switched because of this window. That stays
// true when nothing is known about it any more.
func (p *switchPanel) asked() bool { return p.sent != 0 && !p.nothing }

// foot says what the keys do now.
func (p *switchPanel) foot(f Frame) string {
	key := func(name, what string) string { return f.Theme.Key.Render(name) + " " + what }
	more := ""
	if p.top < p.last {
		more = f.Theme.Warn.Render(fmt.Sprintf("%d more lines: down", p.last-p.top))
	}
	stage, _ := p.stage(f)
	if stage != switchAsks {
		return Between("", more, f.Width) // the border says that esc closes it
	}
	back := "     " + key("esc", "go back")
	if ok, _ := p.asksForYes(f); ok {
		return Between(key("y", "yes, trade with real money")+back, more, f.Width)
	}
	ok, why := p.ready(f)
	switch {
	case !ok:
		return Between(f.Theme.Warn.Render(sentence(why))+back, more, f.Width)
	case p.to() == trade.ModeLive:
		return Between(key(enterKey, "switch to LIVE, orders are then real")+back, more, f.Width)
	}
	return Between(key(enterKey, "switch to SANDBOX")+back, more, f.Width)
}

// body is the text between the question and the keys.
func (p *switchPanel) body(f Frame) (lines []string) {
	add := func(sign, text string, style *lipgloss.Style) {
		for _, line := range reviewText(f, sign, text, style) {
			lines = append(lines, line.text)
		}
	}
	stage, why := p.stage(f)
	switch stage {
	case switchRefuses:
		add("! ", sentence(why), &f.Theme.Warn)
		return lines
	case switchOver:
		why := "The mode has changed while this window was open."
		if p.from == trade.ModeUnknown {
			why = "The mode is known again."
		}
		add("! ", why, &f.Theme.Warn)
		add("! ", ticket.ModeSentence(f.Desk.Server.Mode), &f.Theme.Warn)
		if p.asked() && f.Desk.Server.Mode == trade.ModeUnknown {
			add("! ", "It may be "+reviewModeName(p.to())+": look at the mode before every order.", &f.Theme.Warn)
		}
		if f.Desk.Server.Mode != trade.ModeUnknown {
			add("- ", "To switch it now, close this window and press M again.", &f.Theme.Plain)
		}
		return lines
	case switchRuns, switchHasRun:
		s := f.Tickets.Switch
		add("! ", s.Text, &f.Theme.Warn)
		if s.Message != "" {
			add("- ", "The reason: "+sentence(s.Message), &f.Theme.Plain)
		}
		if stage == switchRuns {
			add("- ", "This can take 40 seconds and more. You can close this window: the switch goes on, and the first line says SWITCHING until it is over.", &f.Theme.Plain)
		}
		return lines
	}

	add("- ", "This is for the whole server: every strategy, webhook and script and every other window that uses it.", &f.Theme.Plain)
	if p.to() == trade.ModeLive {
		style := &f.Theme.Alarm
		if p.yes {
			style = &f.Theme.Warn
		}
		add("! ", "New orders of every program are then real, with real money.", style)
		add("- ", "What is open stays in the sandbox. While the server is live, its open orders do not fill and its positions are not squared off.", &f.Theme.Plain)
	} else {
		add("- ", "New orders of every program are then simulated. None reaches the broker.", &f.Theme.Plain)
		add("- ", "What is open stays at the broker and is not watched here.", &f.Theme.Plain)
	}
	add("  ", "Open in "+reviewModeName(p.from)+":  "+switchLeft(f), &f.Theme.Bold)
	add("- ", "A strategy that is already running keeps the mode it was started with.", &f.Theme.Plain)
	unknown, queued := f.Tickets.Uncertain()
	if len(unknown) > 0 {
		add("! ", "It is not certain what became of "+switchNames(unknown, true)+". This stays in the mode it was sent in.", &f.Theme.Warn)
	}
	if len(queued) > 0 {
		add("! ", "Waiting for approval in OpenAlgo: "+switchNames(queued, false)+". What is approved later is placed in the mode of that moment.", &f.Theme.Warn)
	}
	return lines
}

// switchNamed is how many requests are named. The pane of all of them has the rest.
const switchNamed = 3

func switchNames(reports []ticket.Report, modes bool) string {
	var names []string
	for _, r := range reports[:min(len(reports), switchNamed)] {
		name := Flat(r.Line)
		if modes {
			name = strings.ToUpper(modeWord(ticket.ModeOf(r.Request, r.Mode))) + name
		}
		names = append(names, name)
	}
	if more := len(reports) - switchNamed; more > 0 {
		names = append(names, strconv.Itoa(more)+" more")
	}
	return strings.Join(names, "; ")
}

// switchLeft counts what stays open in the mode that is left. What was not read lately
// is not known, and is called so.
func switchLeft(f Frame) string {
	server := f.Desk.Server
	count := func(read desk.Read, mode trade.Mode, every time.Duration, open int) string {
		switch {
		case read.Unsupported:
			return "not available here"
		case read.At.IsZero() || mode != server.Mode || read.Problem != "" || f.Now.Sub(read.At) > 2*every+ticket.ModeTime:
			return "not known"
		case f.Private:
			return Masked
		}
		return strconv.Itoa(open)
	}
	positions, orders, standing := 0, 0, 0
	for _, row := range f.Desk.Positions.Rows {
		if !row.Quantity.Valid || !row.Quantity.Decimal.IsZero() {
			positions++
		}
	}
	for _, row := range f.Desk.Orders.Rows {
		if !row.Status.Ended() {
			orders++
		}
	}
	for _, row := range f.Desk.GTTs.Rows {
		if row.Active {
			standing++
		}
	}
	p, o, g := f.Desk.Positions, f.Desk.Orders, f.Desk.GTTs
	return "positions " + count(p.Read, p.Mode, desk.PositionsEvery, positions) +
		", open orders " + count(o.Read, o.Mode, desk.OrdersEvery, orders) +
		", standing orders " + count(g.Read, g.Mode, desk.GTTsEvery, standing)
}
