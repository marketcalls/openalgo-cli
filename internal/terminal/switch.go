package terminal

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// What the shell does for the switch between live and sandbox. The window is in
// panel_switch.go, and the request itself in package ticket.

// Server writes the block that says which mode the server is in: LIVE, SANDBOX,
// SWITCHING or MODE UNKNOWN. Use it for the mode of now, and Mode for any other.
func (t Theme) Server(server desk.Server) string {
	if server.Switching != trade.ModeUnknown {
		return t.Quiet.Render(" SWITCHING ")
	}
	return t.Mode(server.Mode)
}

// switchName is the name of the command in the menu, which says where it goes.
func switchName(mode trade.Mode) string {
	switch ticket.OtherMode(mode) {
	case trade.ModeLive:
		return "Switch to live"
	case trade.ModeSandbox:
		return "Switch to sandbox"
	}
	return "Switch between live and sandbox"
}

// openSwitch opens the window that asks. The key changes nothing by itself. to is the
// mode that the menu has named, or unknown for the key: a menu from before a change of
// the mode must not open the question about the way back.
func (m *shell) openSwitch(to trade.Mode) {
	f := m.base()
	if m.tooSmall() {
		m.refuse(whySmall)
		return
	}
	if to != trade.ModeUnknown && ticket.OtherMode(f.Desk.Server.Mode) != to {
		m.Say(ticket.LevelWarning, "The mode has changed meanwhile. "+ticket.ModeSentence(f.Desk.Server.Mode))
		return
	}
	m.overlay(PanelSwitch).panel.(*switchPanel).begin(f)
}

// tidySwitch closes the window once the server is where the trader wanted it. The
// notice then says so. Any other end stays on screen to be read.
func (m *shell) tidySwitch() {
	server, s := m.cfg.Desk.Snapshot().Server, m.cfg.Tickets.Snapshot().Switch
	m.endForms(server, s)
	if s == nil || s.Running() || s.Outcome != trade.SwitchDone || s.Mode != s.To {
		return
	}
	m.vanish(func(l *layer) bool {
		p, ok := l.panel.(*switchPanel)
		return ok && p.sent == s.ID
	})
}

// endForms closes the form and the review as soon as a switch of this program has
// brought the server into the other mode, also when it does so late. Those of before
// the switch have ended with its confirmation, so these were opened since, and they show
// the account that is left. It goes by the desk, whose word is the one on screen: the
// tickets follow it a moment later.
//
// They stay when the switch has changed nothing, and also when somebody else changes the
// mode: then only the review says why it cannot be sent any more.
func (m *shell) endForms(server desk.Server, s *ticket.ModeSwitch) {
	if s == nil || s.ID == m.arrived || server.Switching != trade.ModeUnknown || server.Mode != s.To {
		return
	}
	if !s.Running() && s.Mode == s.From && s.Outcome != trade.SwitchUnknown {
		return
	}
	m.arrived = s.ID
	m.vanish(func(l *layer) bool {
		if l.id == PanelReview {
			m.cfg.Tickets.Drop(l.review)
		}
		return l.id == PanelReview || l.id == PanelTicket
	})
}

// vanish closes windows that the trader has not closed. It takes note when that was the
// one with the keyboard.
func (m *shell) vanish(which func(l *layer) bool) {
	top := m.top()
	m.layers = slices.DeleteFunc(m.layers, func(l *layer) bool {
		gone := which(l)
		m.dirty = m.dirty || gone
		return gone
	})
	if m.top() != top {
		m.vanished = m.now
	}
}

// justVanished reports whether a key that arrives now was still meant for a window that
// has closed by itself.
func (m *shell) justVanished() bool { return m.now.Sub(m.vanished) < ticket.GuardTime }

var errNotPressedSwitch = errors.New("the mode is switched only by pressing its key in the window that asks")

// Switch works like Confirm: once, inside the Run of an action with Sends, and only
// for the window of the switch. The form and the review below that window are about the
// mode that is left, so they end.
func (g guardedTickets) Switch(to trade.Mode, changes uint64) (uint64, error) {
	l := g.shell.top()
	if !g.shell.sending || l == nil || l.id != PanelSwitch {
		return 0, errNotPressedSwitch
	}
	g.shell.sending = false
	id, err := g.Tickets.Switch(to, changes)
	if err == nil {
		g.shell.layers = slices.DeleteFunc(g.shell.layers, func(l *layer) bool { return l.id == PanelTicket || l.id == PanelReview })
	}
	return id, err //nolint:wrapcheck // its text is for the trader
}

// markOfLayer tells one state of a window that sends from the next. The review has a
// time for that. The window of the switch is read as a whole, so its mark is its text,
// as it was just drawn.
func markOfLayer(f Frame, l *layer, drawn []string) reviewMark {
	if l.id == PanelReview {
		return markOf(f.Tickets.Review)
	}
	return reviewMark{text: strings.Join(drawn, "\n")}
}

// markNow is the mark of what a window would show at this moment.
func (m *shell) markNow(l *layer) reviewMark {
	if l.id == PanelReview {
		return markOf(m.cfg.Tickets.Snapshot().Review)
	}
	f := m.drawn()
	lines, _, _ := m.drawPanel(m.inLayer(f, l), l.id, l.panel)
	return markOfLayer(f, l, lines)
}

// asksBeforeSending reports whether an overlay is one of the two that may have an
// action with Sends.
func asksBeforeSending(id PanelID) bool { return id == PanelReview || id == PanelSwitch }

// readName is how the reasons for an ignored press call such a window.
func readName(l *layer) string {
	if l.id == PanelReview {
		return "review"
	}
	return "window"
}

// switchNotice says how a switch is going or went, until it is put away.
func switchNotice(f Frame) notice {
	s := f.Tickets.Switch
	if s == nil {
		return notice{}
	}
	n := notice{id: fmt.Sprint("switch ", s.ID, " ", s.Text), level: ticket.LevelWarning, text: s.Text}
	if s.State == ticket.SwitchEnded && s.Outcome == trade.SwitchDone && s.Mode == trade.ModeSandbox && s.To == s.Mode {
		n.level = ticket.LevelNote
	}
	if s.Message != "" && s.Text != "" {
		n.text += " The reason: " + sentence(Flat(s.Message))
	}
	return n
}

// switchQuestion is what to ask before the program ends while the mode is changing, or
// "".
func switchQuestion(s *ticket.Snapshot) string {
	if !s.Switch.Running() {
		return ""
	}
	return "The server was asked for " + strings.ToUpper(string(s.Switch.To)) + " and has not named its mode since. The switch goes on without this program."
}
