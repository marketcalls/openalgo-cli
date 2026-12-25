package terminal

import (
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// What is left on screen when a switch has ended.

// openedMeanwhile are the forms and reviews that can be opened while the window of the
// switch is closed. shows is what they show of the mode that is left, and none of it may
// be in a frame under the other name.
var openedMeanwhile = []struct {
	name  string
	open  func(l *live)
	shows func(mode trade.Mode) []string
}{
	{
		"the close of a position",
		func(l *live) { l.tap("3", "c") },
		func(mode trade.Mode) []string {
			return []string{"Close this whole position?", "The position is " + heldIn[mode], heldIn[mode]}
		},
	},
	{
		"the change of an order",
		func(l *live) {
			l.tap("4")
			l.wait(2 * time.Second)
			l.tap("m")
		},
		func(trade.Mode) []string { return []string{"Change an order", "1500.00"} },
	},
	{
		"a new order",
		func(l *live) { l.tap("1", "b") },
		func(trade.Mode) []string { return []string{"New BUY order"} },
	},
	{
		"a new order and its review",
		func(l *live) { l.tap("1", "b", "enter") },
		func(trade.Mode) []string { return []string{"Send this order?"} },
	},
}

var heldIn = map[trade.Mode]string{trade.ModeLive: "+130", trade.ModeSandbox: "+195"}

// openOrder leaves one order in the book of a mode, which is not filled.
func (l *live) openOrder() {
	l.t.Helper()
	l.server.Behave(func(b *fakeoa.Behavior) { b.Plan = fakeoa.NeverFilled() })
	l.tap("b", "enter")
	l.wait(3 * time.Second)
	l.has("Send this order?")
	l.tap("enter")
	l.wait(12 * time.Second)
	l.sent("/placeorder")
	if l.open() != "" {
		l.t.Fatalf("the order was not sent:\n%s", l.screen())
	}
}

// noneOf fails on any frame that names a mode and shows one of the texts.
func (l *live) noneOf(named trade.Mode, texts []string) (frames *int) {
	frames = new(int)
	l.frame = func(page string) {
		first, _, _ := strings.Cut(page, "\n")
		if !strings.Contains(first, block(named)) {
			return
		}
		*frames++
		for _, text := range texts {
			if strings.Contains(page, text) {
				l.t.Fatalf("a frame under %s shows %q of the other mode:\n%s", named, text, page)
			}
		}
	}
	return frames
}

// A form or a review that was opened while the server was switching is about the
// account that is left, so it is gone in the first frame under the new name.
func TestWhatIsOpenedDuringASwitchEndsWithIt(t *testing.T) {
	for _, from := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		for _, tt := range openedMeanwhile {
			t.Run(tt.name+", from "+string(from), func(t *testing.T) {
				onServerIn(t, from, 120, 40, func(l *live) {
					to := ticket.OtherMode(from)
					l.openOrder()
					l.server.Inject(fakeoa.TogglePath, fakeoa.Slow(20*time.Second))
					l.flip()
					l.tap("esc")
					tt.open(l)
					l.first(" SWITCHING ")
					l.has(tt.shows(from)...)
					frames := l.noneOf(to, tt.shows(from))
					l.wait(25 * time.Second)
					l.first(block(to))
					l.frame = nil
					if l.open() != "" || *frames < 10 {
						t.Errorf("open is %q after %d frames:\n%s", l.open(), *frames, l.screen())
					}
					if review := l.m.cfg.Tickets.Snapshot().Review; review != nil {
						t.Errorf("the review goes on: %+v", review)
					}
					if !strings.Contains(l.said(), ticket.ModeSentence(to)) {
						t.Errorf("the notice is %q", l.said())
					}
					l.sent("/placeorder")
					l.asked(1)
				})
			})
		}
	}
}

// The same when the server switches long after an answer that was not certain: until
// then the program works in the old mode as usual.
func TestWhatIsOpenEndsWithALateSwitch(t *testing.T) {
	for _, tt := range openedMeanwhile {
		t.Run(tt.name, func(t *testing.T) {
			onServerIn(t, trade.ModeSandbox, 120, 40, func(l *live) {
				l.openOrder()
				l.server.Inject(fakeoa.TogglePath, fakeoa.Late(70*time.Second))
				l.flip()
				l.wait(50 * time.Second)
				l.first(" SANDBOX ")
				l.tap("esc")
				tt.open(l)
				l.wait(time.Second)
				l.has(tt.shows(trade.ModeSandbox)...)
				frames := l.noneOf(trade.ModeLive, tt.shows(trade.ModeSandbox))
				l.wait(25 * time.Second)
				l.first(" LIVE ")
				l.frame = nil
				if l.open() != "" || *frames < 10 {
					t.Errorf("open is %q after %d frames:\n%s", l.open(), *frames, l.screen())
				}
				if !strings.Contains(l.said(), "The server has switched late. The server is now LIVE. Orders are real.") {
					t.Errorf("the notice is %q", l.said())
				}
				// What is opened from now on stays.
				l.tap("1", "b")
				l.wait(3 * time.Second)
				if l.open() != PanelTicket {
					t.Errorf("a form of the new mode is closed too, open is %q", l.open())
				}
				l.sent("/placeorder")
				l.asked(1)
			})
		})
	}
}

// A switch that changed nothing ends no form, and is not taken for a later change by
// somebody else: the review then says why it cannot be sent.
func TestASwitchThatChangedNothingEndsNothing(t *testing.T) {
	onServerIn(t, trade.ModeLive, 120, 40, func(l *live) {
		l.server.Inject(fakeoa.TogglePath, fakeoa.SwitchBusy(10*time.Second))
		l.flip()
		l.tap("esc", "b")
		l.first(" SWITCHING ")
		l.wait(20 * time.Second)
		l.first(" LIVE ")
		if l.open() != PanelTicket {
			t.Fatalf("open is %q", l.open())
		}
		l.tap("enter")
		l.wait(3 * time.Second)
		l.has("Send this order?", "enter send, LIVE")
		l.server.SetMode(trade.ModeSandbox)
		l.wait(3 * time.Second)
		l.first(" SANDBOX ")
		l.has("THIS CANNOT BE SENT", "OpenAlgo changed its mode, so nothing was sent")
		l.sent()
	})
}

// A key that arrives when a window has just closed by itself was for that window. Esc
// has nothing left to do then, and must not put away the notice about the new mode.
func TestAKeyForAWindowThatHasJustClosed(t *testing.T) {
	const notice = "The server is now in SANDBOX. Orders are simulated."
	ended := func(r *rig) { // without a message, as when a key is the next one to arrive
		d, s := *r.host.frame.Desk, *r.host.frame.Tickets
		d.Server.Mode, d.Server.ModeChanges, d.Server.ModeAt = trade.ModeSandbox, 6, r.m.now
		s.Switch = &ticket.ModeSwitch{
			ID: 1, From: trade.ModeLive, To: trade.ModeSandbox, State: ticket.SwitchEnded, Outcome: trade.SwitchDone, Mode: trade.ModeSandbox, Text: notice,
		}
		r.host.frame.Desk, r.host.frame.Tickets = &d, &s
	}
	begin := func(r *rig) {
		r.change(func(_ *desk.Snapshot, s *ticket.Snapshot) { s.Reports = nil })
		r.tap("M")
		r.wait(time.Second)
		r.tap("enter") // the fake gives the switch the number 1
		if r.open() != PanelSwitch || r.called(switchCall) != 1 {
			r.t.Fatalf("open %q, calls %q", r.open(), r.host.calls)
		}
	}
	for _, late := range []time.Duration{0, 100 * time.Millisecond} {
		inRig(t, 120, 40, inMode(trade.ModeLive), func(r *rig) {
			begin(r)
			ended(r)
			if late > 0 {
				r.send(changedMsg{})
				r.wait(late)
			}
			r.send(keyMsg("esc"))
			if r.open() != "" || !strings.Contains(r.said(), notice) {
				t.Errorf("esc after %s: open is %q, and the notice is %q", late, r.open(), r.said())
			}
			r.wait(time.Second)
			if r.tap("esc"); strings.Contains(r.said(), notice) {
				t.Errorf("a later esc does not dismiss it: %q", r.said())
			}
		})
	}
	// The digits of a price must not open other pages.
	inRig(t, 120, 40, inMode(trade.ModeLive), func(r *rig) {
		begin(r)
		r.tap("esc")
		r.do(func() { r.m.Ticket(sampleOrder()) })
		r.wait(time.Second)
		ended(r)
		r.send(keyMsg("4"))
		if r.open() != "" || r.m.workspace != 0 || !strings.Contains(r.said(), "just closed") {
			t.Errorf("open is %q on page %d, and it says %q", r.open(), r.m.workspace+1, r.said())
		}
		r.wait(time.Second)
		if r.tap("4"); r.m.workspace != 3 {
			t.Error("a later key does nothing")
		}
	})
	// Another window on top was not closed, so its keys go on.
	inRig(t, 120, 40, inMode(trade.ModeLive), func(r *rig) {
		begin(r)
		r.m.openHelp()
		r.wait(time.Second)
		ended(r)
		if r.send(keyMsg("esc")); r.open() != "" || len(r.m.layers) != 0 {
			t.Errorf("esc does not close the help, open is %q", r.open())
		}
	})
}

// The window from which the server was asked never says that nothing was switched from
// it, unless that is certain.
func TestTheWindowAfterALostReply(t *testing.T) {
	const nothing, asked = "Nothing was switched from here.", "The server was asked for LIVE from here."
	onServerIn(t, trade.ModeSandbox, 120, 40, func(l *live) {
		l.server.Inject(fakeoa.TogglePath, fakeoa.LostReply())
		l.flip()
		l.wait(10 * time.Second)
		l.first(" LIVE ")
		l.has("There was no certain answer, but the server names LIVE.")
		l.wire.setCut(true)
		l.wait(10 * time.Second)
		l.first(" MODE UNKNOWN ")
		l.has(asked, "It is not known which mode the server is in.", "It may be LIVE")
		l.hasNot(nothing, "The switch is over.")
		l.wire.setCut(false)
		l.wait(40 * time.Second)
		l.first(" LIVE ")
		l.has("There was no certain answer, but the server names LIVE.")
		l.server.SetMode(trade.ModeSandbox) // somebody else
		l.wait(3 * time.Second)
		l.first(" SANDBOX ")
		l.has(asked, "The server is now in SANDBOX. Orders are simulated.")
		l.hasNot(nothing, "It may be LIVE")
		l.asked(1)
	})
	// The same in a window that was closed and opened again while the switch ran.
	onServerIn(t, trade.ModeSandbox, 120, 40, func(l *live) {
		l.server.Inject(fakeoa.TogglePath, fakeoa.LostReply())
		l.flip()
		l.tap("esc", "M")
		l.first(" SWITCHING ")
		l.wait(10 * time.Second)
		l.first(" LIVE ")
		l.wire.setCut(true)
		l.wait(10 * time.Second)
		l.first(" MODE UNKNOWN ")
		l.has(asked, "It may be LIVE")
		l.hasNot(nothing)
	})
	// After a refusal it is certain, and stays so.
	onServerIn(t, trade.ModeSandbox, 120, 40, func(l *live) {
		l.server.Inject(fakeoa.TogglePath, fakeoa.RateLimited())
		l.flip()
		l.wait(3 * time.Second)
		l.has("The switch was refused and changed nothing.")
		l.wire.setCut(true)
		l.wait(10 * time.Second)
		l.first(" MODE UNKNOWN ")
		l.has(nothing, "It is not known which mode the server is in.")
		l.hasNot(asked, "It may be LIVE")
		l.wire.setCut(false)
		l.wait(40 * time.Second)
		l.server.SetMode(trade.ModeLive) // somebody else
		l.wait(3 * time.Second)
		l.first(" LIVE ")
		l.has(nothing, "The server is now LIVE. Orders are real.")
		l.hasNot(asked)
	})
}

// The desk can name the new mode after a message was dealt with and before the screen is
// drawn. The form is not in that drawing either.
func TestTheModeIsNamedJustBeforeADrawing(t *testing.T) {
	inRig(t, 120, 40, inMode(trade.ModeUnknown), func(r *rig) {
		switching := &ticket.ModeSwitch{ID: 9, From: trade.ModeSandbox, To: trade.ModeLive, Text: "x"}
		r.change(func(d *desk.Snapshot, s *ticket.Snapshot) { d.Server.Switching, s.Switch = trade.ModeLive, switching })
		r.do(func() { r.m.Ticket(sampleOrder()) })
		r.do(func() { r.m.Review(sampleOrder()) })
		r.wait(time.Second)
		if r.open() != PanelReview {
			t.Fatalf("open is %q", r.open())
		}
		r.m.handle(changedMsg{}, time.Now().UTC())
		d := *r.host.frame.Desk
		d.Server.Mode, d.Server.Switching, d.Server.ModeChanges = trade.ModeLive, trade.ModeUnknown, d.Server.ModeChanges+1
		r.host.frame.Desk = &d
		if first := r.line(0); !strings.Contains(first, " LIVE ") {
			t.Fatalf("the first line is %q", first)
		}
		r.hasNot("New BUY order", "Send this order?")
		if r.open() != "" || r.called("tickets.drop 1") != 1 {
			t.Errorf("open is %q, calls %q", r.open(), r.host.calls)
		}
	})
}
