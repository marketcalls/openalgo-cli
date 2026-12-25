package terminal

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// inMode turns an account into the one of a mode, which the server has just named.
func inMode(mode trade.Mode) func(f *Frame) {
	return func(f *Frame) {
		busy(f)
		d := f.Desk
		d.Server.Mode, d.Server.ModeAt, d.Server.ModeChanges = mode, sampleTime, 4
		d.Positions.Mode, d.Orders.Mode, d.GTTs.Mode, d.Trades.Mode = mode, mode, mode, mode
		d.Orders.Read = desk.Read{At: sampleTime}
	}
}

// switchFrame is a frame for the window alone, as it is while it can be answered.
func switchFrame(mode trade.Mode, change func(f *Frame)) Frame {
	f := sampleFrame(74, 20, false)
	inMode(mode)(&f)
	if change != nil {
		change(&f)
	}
	return f
}

// Every sentence of the design is in the window, whatever the direction.
func TestSwitchWindow(t *testing.T) {
	everybody := "This is for the whole server: every strategy, webhook and script and every other window that uses it."
	keep := "A strategy that is already running keeps the mode it was started with."
	for _, tt := range []struct {
		name   string
		mode   trade.Mode
		change func(f *Frame)
		has    []string
		hasNot []string
	}{
		{"to sandbox", trade.ModeLive, nil, []string{
			" LIVE  now     ->      SANDBOX  after the switch", "Switch the server to SANDBOX?", everybody, keep,
			"New orders of every program are then simulated.", "What is open stays at the broker and is not watched here.",
			"Open in LIVE:  positions 1, open orders 2, standing orders 2", "enter switch to SANDBOX",
		}, []string{"y yes", "real money"}},
		{"to live", trade.ModeSandbox, nil, []string{
			" SANDBOX  now     ->      LIVE  after the switch", "Switch the server to LIVE?", everybody, keep,
			"New orders of every program are then real, with real money.",
			"What is open stays in the sandbox. While the server is live, its open orders do not fill and its positions are not squared off.",
			"Open in SANDBOX:  positions 1, open orders 2, standing orders 2", "y yes, trade with real money",
		}, []string{"enter"}},
		{"orders without a certain outcome", trade.ModeLive, nil, []string{
			"It is not certain what became of LIVE SELL 65 NIFTY29DEC2624500CE at the market. This stays in the mode it was sent in.",
			"Waiting for approval in OpenAlgo: BUY 40 ABC at 1,490.00. What is approved later is placed in the mode of that moment.",
		}, nil},
		{"many of them", trade.ModeLive, func(f *Frame) {
			f.Tickets.Reports = nil
			for i := range 7 {
				f.Tickets.Reports = append(f.Tickets.Reports, ticket.Report{ID: uint64(i), Line: "order " + string(rune('A'+i)), Mode: trade.ModeSandbox, State: ticket.Unknown})
			}
		}, []string{"what became of SANDBOX order A; SANDBOX order B; SANDBOX order C; 4 more."}, []string{"order D"}},
		{"none of them", trade.ModeLive, func(f *Frame) { f.Tickets.Reports = nil }, nil, []string{"not certain", "approval"}},
		{"nothing is open", trade.ModeLive, func(f *Frame) {
			f.Desk.Positions.Rows[0].Quantity = null("0")
			f.Desk.Orders.Rows, f.Desk.GTTs.Rows = f.Desk.Orders.Rows[2:], nil
		}, []string{"positions 0, open orders 0, standing orders 0"}, nil},
		{"an order whose cancellation is not confirmed", trade.ModeLive, func(f *Frame) {
			f.Desk.Orders.Rows[0].Status, f.Desk.Orders.Rows[0].StatusText = trade.ParseOrderStatus("cancel pending"), "cancel pending"
		}, []string{"open orders 2,"}, nil},
		{"a position of an unknown size", trade.ModeLive, func(f *Frame) { f.Desk.Positions.Rows[0].Quantity.Valid = false }, []string{"positions 1,"}, nil},
		{"figures that were not read", trade.ModeLive, func(f *Frame) {
			f.Desk.Positions.Read, f.Desk.Orders.Read, f.Desk.GTTs.Read = desk.Read{}, desk.Read{Problem: "no"}, desk.Read{Unsupported: true}
		}, []string{"positions not known, open orders not known, standing orders not available here"}, nil},
		{"figures that are old", trade.ModeLive, func(f *Frame) {
			old := desk.Read{At: sampleTime.Add(-time.Minute)}
			f.Desk.Positions.Read, f.Desk.Orders.Read, f.Desk.GTTs.Read = old, old, old
		}, []string{"positions not known, open orders not known, standing orders not known"}, nil},
		{"figures of the other mode", trade.ModeLive, func(f *Frame) { f.Desk.Orders.Mode, f.Desk.GTTs.Mode = trade.ModeSandbox, trade.ModeUnknown }, []string{
			"positions 1, open orders not known, standing orders not known",
		}, nil},
		{"figures whose last read failed", trade.ModeLive, func(f *Frame) { f.Desk.Orders.Problem = "no" }, []string{"open orders not known"}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := switchFrame(tt.mode, tt.change)
			p := &switchPanel{}
			p.begin(f)
			got := strings.Join(strings.Fields(ansi.Strip(p.View(f))), " ")
			for _, text := range tt.has {
				if !strings.Contains(got, strings.Join(strings.Fields(text), " ")) {
					t.Errorf("the window does not say %q:\n%s", text, p.View(f))
				}
			}
			for _, text := range tt.hasNot {
				if strings.Contains(got, text) {
					t.Errorf("the window says %q:\n%s", text, p.View(f))
				}
			}
		})
	}
}

// When it is refused the window says why and offers no key.
func TestSwitchWindowRefuses(t *testing.T) {
	for _, tt := range []struct {
		name   string
		mode   trade.Mode
		change func(f *Frame)
		why    string
	}{
		{"the mode is not known", trade.ModeUnknown, nil, "It is not known which mode the server is in."},
		{"the mode is old", trade.ModeLive, func(f *Frame) { f.Desk.Server.ModeAt = f.Now.Add(-ticket.ModeTime - time.Millisecond) }, "The server has not named its mode for some seconds."},
		{"the clock was set back", trade.ModeSandbox, func(f *Frame) { f.Desk.Server.ModeAt = f.Now.Add(time.Hour) }, "The server has not named its mode for some seconds."},
		{"an order is on its way", trade.ModeLive, func(f *Frame) { f.Tickets.Reports[0].State = ticket.Sending }, "An order, a change or a cancel is on its way, wait for its answer."},
		{"another terminal trades", trade.ModeSandbox, func(f *Frame) { f.Tickets.HeldBy = &store.Holder{PID: 7} }, "Another window on this computer trades this account."},
		{"a switch is running", trade.ModeUnknown, func(f *Frame) { f.Desk.Server.Switching = trade.ModeSandbox }, "The server is changing its mode, so nothing can be sent."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := switchFrame(tt.mode, tt.change)
			p := &switchPanel{}
			p.begin(f)
			shown := ansi.Strip(p.View(f))
			if !strings.Contains(shown, tt.why) || !strings.Contains(shown, "The mode cannot be switched now.") {
				t.Errorf("it does not say why:\n%s", shown)
			}
			for _, key := range []string{"enter", "y yes"} {
				if strings.Contains(shown, key) {
					t.Errorf("it offers %s:\n%s", key, shown)
				}
			}
			for _, action := range p.Actions()[:2] {
				if ok, why := action.Ready(f); ok || why == "" {
					t.Errorf("%s: ready %t, %q", action.ID, ok, why)
				}
			}
		})
	}
}

// While the figures are hidden the sentences stay, and the numbers and the names of the
// orders do not.
func TestSwitchWindowInPrivate(t *testing.T) {
	for _, mode := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		full := switchFrame(mode, func(f *Frame) { f.Tickets.Reports[1].Line = "SELL secret at 7531" })
		f := redacted(full)
		p := &switchPanel{}
		p.begin(full)
		shown := ansi.Strip(p.View(f))
		for _, text := range []string{"What is open stays", "positions ***, open orders ***, standing orders ***", "It is not certain what became of LIVE NFO:NIFTY29DEC2624500CE."} {
			if !strings.Contains(shown, text) {
				t.Errorf("%s: it does not say %q:\n%s", mode, text, shown)
			}
		}
		for _, secret := range []string{"secret", "7531", "SELL", "BUY", "1,490"} {
			if strings.Contains(shown, secret) {
				t.Errorf("%s: it shows %q:\n%s", mode, secret, shown)
			}
		}
	}
}

// All of it has to be on screen before a key counts.
func TestSwitchWindowIsReadToTheEnd(t *testing.T) {
	f := switchFrame(trade.ModeLive, nil)
	f.Height = 12
	p := &switchPanel{}
	p.begin(f)
	enter := p.Actions()[0]
	for lines := 0; ; lines++ {
		shown := ansi.Strip(p.View(f))
		ok, why := enter.Ready(f)
		if ok {
			if lines < 3 || !strings.Contains(shown, "keep the mode they were started with") && !strings.Contains(shown, "of that moment") {
				t.Errorf("it is ready after %d lines:\n%s", lines, shown)
			}
			return
		}
		if !strings.Contains(why, "scroll down") || !strings.Contains(shown, "more lines: down") || strings.Contains(shown, "enter") {
			t.Fatalf("after %d lines it says %q:\n%s", lines, why, shown)
		}
		if lines > 30 {
			t.Fatal("the end is never reached")
		}
		p.scroll(1)
	}
}

// Pictures of what the window can be, with and without color.
func TestSwitchPictures(t *testing.T) {
	running := func(outcome trade.SwitchOutcome, state ticket.SwitchState, text, message string) func(f *Frame, p *switchPanel) {
		return func(f *Frame, p *switchPanel) {
			f.Tickets.Switch = &ticket.ModeSwitch{ID: 9, From: p.from, To: p.to(), State: state, Outcome: outcome, Mode: p.from, Text: text, Message: message}
			p.sent = 9
			if state != ticket.SwitchEnded {
				f.Desk.Server.Switching, f.Desk.Server.Mode = p.to(), trade.ModeUnknown
			}
		}
	}
	for _, tt := range []struct {
		name   string
		mode   trade.Mode
		change func(f *Frame, p *switchPanel)
	}{
		{"to-sandbox", trade.ModeLive, nil},
		{"to-live", trade.ModeSandbox, nil},
		{"to-live-yes", trade.ModeSandbox, func(_ *Frame, p *switchPanel) { p.yes = true }},
		{"refused", trade.ModeLive, func(f *Frame, _ *switchPanel) { f.Tickets.Reports[0].State = ticket.Sending }},
		{"running", trade.ModeLive, running(0, ticket.SwitchAsking, "The server was asked for SANDBOX and has not answered yet. Nothing can be sent until it has named its mode.", "")},
		{"approval", trade.ModeLive, running(trade.SwitchRefused, ticket.SwitchEnded, "The switch was refused and changed nothing. The server is now LIVE. Orders are real.",
			"Analyzer mode cannot be switched through the API while Semi-Auto mode is on. Switch it yourself from the top bar in OpenAlgo.")},
		{"over", trade.ModeLive, func(f *Frame, _ *switchPanel) {
			f.Desk.Server.Mode, f.Desk.Server.ModeChanges = trade.ModeSandbox, 5
		}},
	} {
		for _, colors := range []bool{false, true} {
			name := "switch-" + tt.name
			if colors {
				name += "-color"
			}
			t.Run(name, func(t *testing.T) {
				f := switchFrame(tt.mode, nil)
				theme := themed(ThemeStandard, true, colors)
				f.Theme = &theme
				p := &switchPanel{}
				p.begin(f)
				if tt.change != nil {
					tt.change(&f, p)
				}
				golden(t, name, p.View(f))
			})
		}
	}
}

// The window asks for the books it speaks of, and for the mode of now.
func TestSwitchNeeds(t *testing.T) {
	needs := (&switchPanel{}).Needs(switchFrame(trade.ModeLive, nil))
	if !needs.Closely || !needs.Topics.Has(desk.TopicOrders) || !needs.Topics.Has(desk.TopicGTTs) {
		t.Errorf("got %+v", needs)
	}
}
