package terminal

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/alert"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// fakeHost is a Host for tests of panels. It writes down every call, such as
// "ticket {Order:...}", and does nothing else but keep the preferences. Dialogs
// keep their then function, so that a test can answer them.
type fakeHost struct {
	frame Frame
	calls []string

	found    func(Host, desk.SearchResult)
	prompted func(Host, string) error
	chosen   func(Host, int)
	answered func(Host)
}

func newFakeHost(f Frame) *fakeHost { return &fakeHost{frame: f} }

func (h *fakeHost) note(what string, details ...any) {
	call := what
	for _, d := range details {
		call += fmt.Sprintf(" %+v", d)
	}
	h.calls = append(h.calls, call)
}

func (h *fakeHost) Desk() desk.Desk         { return fakeDesk{h} }
func (h *fakeHost) Tickets() ticket.Tickets { return fakeTickets{h} }
func (h *fakeHost) Alerts() alert.Alerts    { return fakeAlerts{h} }
func (h *fakeHost) Prefs() prefs.Store      { return fakePrefs{h} }

func (h *fakeHost) Select(ref market.Ref)               { h.note("select", ref) }
func (h *fakeHost) Ticket(request ticket.Request)       { h.note("ticket", request) }
func (h *fakeHost) Review(request ticket.Request)       { h.note("review", request) }
func (h *fakeHost) AddLeg(request ticket.Request)       { h.note("leg", request) }
func (h *fakeHost) Show(id PanelID)                     { h.note("show", id) }
func (h *fakeHost) Open(id PanelID)                     { h.note("open", id) }
func (h *fakeHost) Close()                              { h.note("close") }
func (h *fakeHost) Say(level ticket.Level, text string) { h.note("say", level, text) }

func (h *fakeHost) SayPrivate(level ticket.Level, text string) {
	h.note("say-private", level, text)
}

func (h *fakeHost) Find(title string, what FindWhat, then func(Host, desk.SearchResult)) {
	h.note("find", title, what)
	h.found = then
}

func (h *fakeHost) Prompt(title, value string, then func(Host, string) error) {
	h.note("prompt", title, value)
	h.prompted = then
}

func (h *fakeHost) Choose(title string, choices []string, selected int, then func(Host, int)) {
	h.note("choose", title, choices, selected)
	h.chosen = then
}

func (h *fakeHost) Ask(question string, then func(Host)) {
	h.note("ask", question)
	h.answered = then
}

var _ Host = (*fakeHost)(nil)

type fakeDesk struct{ h *fakeHost }

func (d fakeDesk) Run(context.Context) error         { return nil }
func (d fakeDesk) Snapshot() *desk.Snapshot          { return d.h.frame.Desk }
func (d fakeDesk) Listen() (<-chan struct{}, func()) { return nil, func() {} }
func (d fakeDesk) Watch(needs desk.Needs)            { d.h.note("watch", needs) }
func (d fakeDesk) Refresh(topics desk.Topic)         { d.h.note("refresh", topics) }
func (d fakeDesk) Search(text string)                { d.h.note("search", text) }

type fakeTickets struct{ h *fakeHost }

func (t fakeTickets) Run(context.Context) error             { return nil }
func (t fakeTickets) Snapshot() *ticket.Snapshot            { return t.h.frame.Tickets }
func (t fakeTickets) Listen() (<-chan struct{}, func())     { return nil, func() {} }
func (t fakeTickets) Check(ticket.Request) []ticket.Problem { return nil }
func (t fakeTickets) Review(r ticket.Request) uint64        { t.h.note("tickets.review", r); return 1 }
func (t fakeTickets) Accept(id uint64, kind ticket.WarningKind) {
	t.h.note("tickets.accept", id, kind)
}
func (t fakeTickets) Confirm(id uint64) error { t.h.note(confirmCall, id); return nil }
func (t fakeTickets) Drop(id uint64)          { t.h.note("tickets.drop", id) }
func (t fakeTickets) Dismiss(id uint64)       { t.h.note("tickets.dismiss", id) }
func (t fakeTickets) Halt(id uint64)          { t.h.note("tickets.halt", id) }

func (t fakeTickets) Switch(to trade.Mode, changes uint64) (uint64, error) {
	t.h.note(switchCall, to, changes)
	return 1, nil
}

const (
	confirmCall = "tickets.confirm"
	switchCall  = "tickets.switch"
)

type fakeAlerts struct{ h *fakeHost }

func (a fakeAlerts) Run(context.Context) error                    { return nil }
func (a fakeAlerts) Snapshot() *alert.Snapshot                    { return a.h.frame.Alerts }
func (a fakeAlerts) Listen() (<-chan struct{}, func())            { return nil, func() {} }
func (a fakeAlerts) Add(d alert.Draft) (string, error)            { a.h.note("alerts.add", d); return "new", nil }
func (a fakeAlerts) Remove(id string)                             { a.h.note("alerts.remove", id) }
func (a fakeAlerts) Dismiss(id string)                            { a.h.note("alerts.dismiss", id) }
func (a fakeAlerts) DismissAll()                                  { a.h.note("alerts.dismiss-all") }
func (a fakeAlerts) Test(channel trade.Channel)                   { a.h.note("alerts.test", channel) }
func (a fakeAlerts) Price(market.Ref, decimal.Decimal, time.Time) {}
func (a fakeAlerts) Rearm(id string, last decimal.Decimal) error {
	a.h.note("alerts.rearm", id, last)
	return nil
}

type fakePrefs struct{ h *fakeHost }

func (p fakePrefs) Get() prefs.Prefs { return p.h.frame.Prefs }
func (p fakePrefs) Problem() string  { return "" }
func (p fakePrefs) Close() error     { return nil }
func (p fakePrefs) Update(change func(*prefs.Prefs) error) error {
	next := p.h.frame.Prefs.Clone()
	if err := change(&next); err != nil {
		return err
	}
	p.h.frame.Prefs = next
	return nil
}

// Every action must survive a session with data and one without, and only the one
// marked with Sends may confirm.
func TestEveryActionRuns(t *testing.T) {
	for _, spec := range Specs() {
		for _, empty := range []bool{false, true} {
			f := sampleFrame(100, 30, false)
			if empty {
				f = Frame{Width: 100, Height: 30, Now: f.Now, Theme: f.Theme, Desk: &desk.Snapshot{}, Tickets: &ticket.Snapshot{}, Alerts: &alert.Snapshot{}, Prefs: prefs.Default()}
			}
			host, panel := newFakeHost(f), spec.New()
			for _, action := range panel.Actions() {
				panel.View(f)
				if action.Ready != nil {
					if ok, why := action.Ready(f); !ok {
						if why == "" {
							t.Errorf("%s does not say why it cannot be done", action.ID)
						}
						continue
					}
				}
				host.calls = nil
				action.Run(host, f)
				for _, call := range host.calls {
					if strings.HasPrefix(call, confirmCall) && !action.Sends {
						t.Errorf("%s sends an order without being marked for it", action.ID)
					}
					if strings.HasPrefix(call, switchCall) && (!action.Sends || spec.ID != PanelSwitch) {
						t.Errorf("%s switches the mode of the server", action.ID)
					}
				}
			}
		}
	}
}

func TestFakeHost(t *testing.T) {
	host := newFakeHost(sampleFrame(80, 24, false))
	_ = host.Prefs().Update(func(p *prefs.Prefs) error { p.List().Remove(sampleStock); return nil })
	if kept := host.Prefs().Get(); len(kept.List().Symbols) != 2 {
		t.Errorf("the change of the preferences is lost: %v", kept.List().Symbols)
	}
	host.Ask("sure?", func(h Host) { h.Select(sampleCoin) })
	host.answered(host)
	if len(host.calls) != 2 || host.calls[0] != "ask sure?" {
		t.Errorf("calls: %q", host.calls)
	}
}
