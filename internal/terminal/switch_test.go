package terminal

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// change edits what the shell sees of the program, as a new snapshot does.
func (r *rig) change(edit func(d *desk.Snapshot, t *ticket.Snapshot)) {
	d, t := *r.host.frame.Desk, *r.host.frame.Tickets
	edit(&d, &t)
	r.host.frame.Desk, r.host.frame.Tickets = &d, &t
	r.send(changedMsg{})
}

// turn has the server change its mode, whoever did it.
func (r *rig) turn(mode trade.Mode) {
	r.change(func(d *desk.Snapshot, _ *ticket.Snapshot) {
		d.Server.Mode = mode
		d.Server.ModeChanges++
	})
}

// The mode is switched by one deliberate press on a window that was read, and by
// nothing else. To live it takes y before, under the same rules.
func TestWhatSwitchesTheMode(t *testing.T) {
	tests := []struct {
		name string
		do   func(r *rig, key string) // key is the one that counts in this window
		done bool
		says string
	}{
		{"one press", func(r *rig, key string) { r.wait(time.Second); r.send(keyMsg(key)) }, true, ""},
		{"nothing", func(*rig, string) {}, false, ""},
		{"a press as soon as it opens", func(r *rig, key string) { r.wait(100 * time.Millisecond); r.send(keyMsg(key)) }, false, "just opened"},
		{"two presses side by side", func(r *rig, key string) {
			r.wait(time.Second)
			r.send(keyMsg(key))
			r.send(keyMsg(key))
		}, false, "Ignored"},
		{"a held key", func(r *rig, key string) {
			for range 40 {
				r.send(keyMsg(key))
				r.wait(33 * time.Millisecond)
			}
		}, false, "held"},
		{"a held key that the terminal reports", func(r *rig, key string) {
			r.m.gate.reports = true
			for range 40 {
				msg := keyMsg(key)
				msg.IsRepeat = true
				r.send(msg)
				r.wait(33 * time.Millisecond)
			}
		}, false, "held"},
		{"a paste", func(r *rig, _ string) {
			r.wait(time.Second)
			r.send(tea.PasteStartMsg{})
			r.send(tea.PasteMsg{Content: "y\ry\r"})
			r.send(tea.PasteEndMsg{})
		}, false, "pasted"},
		{"a paste that comes as keys", func(r *rig, _ string) {
			r.wait(time.Second)
			for _, k := range []string{"y", "enter", "y", "enter", "x", "enter"} {
				r.send(keyMsg(k))
				time.Sleep(time.Millisecond)
			}
		}, false, "Ignored"},
		{"another key right after it", func(r *rig, key string) {
			r.wait(time.Second)
			r.send(keyMsg(key))
			r.wait(10 * time.Millisecond)
			r.send(keyMsg("x"))
		}, false, "together"},
		{"a click right after it", func(r *rig, key string) {
			r.wait(time.Second)
			r.send(keyMsg(key))
			r.send(tea.MouseClickMsg{X: 60, Y: 20, Button: tea.MouseLeft})
		}, false, "together"},
		{"a window that has just changed", func(r *rig, key string) {
			r.wait(time.Second)
			r.change(func(d *desk.Snapshot, _ *ticket.Snapshot) { d.Orders.Rows = d.Orders.Rows[1:] })
			r.wait(100 * time.Millisecond)
			r.send(keyMsg(key))
		}, false, "just opened"},
		{"a window that changes under the press", func(r *rig, key string) {
			r.wait(time.Second)
			r.send(keyMsg(key))
			r.wait(10 * time.Millisecond)
			r.change(func(d *desk.Snapshot, _ *ticket.Snapshot) { d.Orders.Rows = d.Orders.Rows[1:] })
		}, false, "changed"},
		{"a mode that changes under the press", func(r *rig, key string) {
			r.wait(time.Second)
			r.send(keyMsg(key))
			r.wait(10 * time.Millisecond)
			r.turn(ticket.OtherMode(r.host.frame.Desk.Server.Mode))
		}, false, "changed"},
		{"an order that leaves under the press", func(r *rig, key string) {
			r.wait(time.Second)
			r.send(keyMsg(key))
			r.wait(10 * time.Millisecond)
			r.change(func(_ *desk.Snapshot, s *ticket.Snapshot) {
				s.Reports = append([]ticket.Report{{ID: 77, State: ticket.Sending}}, s.Reports...)
			})
		}, false, "changed"},
		{"a press while the program was blocked", func(r *rig, key string) {
			r.wait(time.Second)
			time.Sleep(time.Second)
			r.send(keyMsg(key))
		}, false, "delayed"},
		{"the rest of a broken sequence", func(r *rig, key string) {
			r.wait(time.Second)
			r.send(keyMsg("alt+["))
			r.send(keyMsg(key))
		}, false, "Ignored"},
		{"a window that is too small", func(r *rig, key string) {
			r.wait(time.Second)
			r.send(tea.WindowSizeMsg{Width: 40, Height: 10})
			r.wait(time.Second)
			r.send(keyMsg(key))
		}, false, ""},
		{"clicks everywhere", func(r *rig, _ string) {
			r.wait(time.Second)
			for y := 0; y < 40; y += 2 {
				for x := 0; x < 120; x += 7 {
					r.send(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
				}
			}
		}, false, ""},
		{"M again and again", func(r *rig, _ string) { r.wait(time.Second); r.tap("M", "f8", "M", "M", "f8") }, false, ""},
		{"every other key", func(r *rig, _ string) {
			r.wait(time.Second)
			r.tap("s", "b", "space", "ctrl+p", ":", "tab", "up", "down", "f2", "f2", "1", "c", "S", "X")
		}, false, ""},
		{"esc", func(r *rig, _ string) { r.wait(time.Second); r.tap("esc", "enter", "y", "enter") }, false, ""},
	}
	for _, mode := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		for _, stage := range []string{"y", "enter"} {
			if mode == trade.ModeLive && stage == "y" {
				continue // only the way to live has it
			}
			for _, tt := range tests {
				t.Run(fmt.Sprintf("%s, %s from %s", tt.name, stage, mode), func(t *testing.T) {
					inRig(t, 120, 40, inMode(mode), func(r *rig) {
						r.tap("M")
						if mode == trade.ModeSandbox && stage == "enter" {
							r.wait(time.Second)
							r.tap("y")
						}
						if r.open() != PanelSwitch || r.called(switchCall) != 0 {
							t.Fatalf("open %q, calls %q", r.open(), r.host.calls)
						}
						p := r.m.panels[PanelSwitch].(*switchPanel)
						yes := p.yes
						r.m.layers[0].since, r.m.layers[0].seenAt = r.m.now, r.m.now // as if it had opened now
						tt.do(r, stage)
						r.wait(300 * time.Millisecond)
						want := 0
						if stage == "enter" && tt.done {
							want = 1
						}
						if n := r.called(switchCall); n != want {
							t.Errorf("the mode was switched %d times, want %d\n%s", n, want, r.screen())
						}
						if stage == "y" && (p.yes != tt.done || yes) {
							t.Errorf("yes is %t, want %t\n%s", p.yes, tt.done, r.screen())
						}
						if want == 1 && r.called(fmt.Sprintf("%s %s 4", switchCall, ticket.OtherMode(mode))) != 1 {
							t.Errorf("it asked for something else: %q", r.host.calls)
						}
						if r.called(confirmCall) != 0 {
							t.Error("an order was sent")
						}
						if tt.says != "" && !strings.Contains(r.said(), tt.says) {
							t.Errorf("it says %q and not why", r.said())
						}
					})
				})
			}
		}
	}
}

// Enter before y does nothing on the way to live, and its line is not even there.
func TestToLiveNeedsYes(t *testing.T) {
	inRig(t, 120, 40, inMode(trade.ModeSandbox), func(r *rig) {
		r.tap("f8")
		r.has("Switch the server to LIVE?", "y yes, trade with real money")
		r.hasNot("enter switch")
		r.wait(time.Second)
		if r.tap("enter", "enter"); r.called(switchCall) != 0 || !strings.Contains(r.said(), "Press y first") {
			t.Fatalf("enter alone: %q, %q", r.host.calls, r.said())
		}
		r.tap("y")
		r.has("enter switch to LIVE, orders are then real")
		r.hasNot("y yes")
		if r.called(switchCall) != 0 {
			t.Fatal("y alone switches")
		}
		// The yes is only for this window.
		r.tap("esc", "M")
		r.has("y yes, trade with real money")
		r.wait(time.Second)
		if r.tap("enter"); r.called(switchCall) != 0 {
			t.Fatal("a yes of before still counts")
		}
		if r.tap("y"); r.called(switchCall) != 0 {
			t.Fatal("y alone switches")
		}
		if r.tap("enter"); r.called(switchCall+" live 4") != 1 {
			t.Errorf("calls %q\n%s", r.host.calls, r.screen())
		}
	})
}

// A yes does not outlive an interruption: whoever comes back to the window reads it
// again.
func TestYesEndsWithAnInterruption(t *testing.T) {
	inRig(t, 120, 40, inMode(trade.ModeSandbox), func(r *rig) {
		r.tap("M")
		r.wait(time.Second)
		r.tap("y")
		r.has("enter switch to LIVE")
		before := r.host.frame.Tickets.Reports
		r.change(func(_ *desk.Snapshot, s *ticket.Snapshot) {
			s.Reports = append([]ticket.Report{{ID: 77, State: ticket.Sending, Line: "x"}}, before...)
		})
		r.has("on its way, wait for its answer")
		r.change(func(_ *desk.Snapshot, s *ticket.Snapshot) { s.Reports = before })
		r.wait(time.Second)
		r.has("y yes, trade with real money")
		if r.tap("enter"); r.called(switchCall) != 0 {
			t.Error("the yes of before still counts")
		}
	})
}

// After any change of the mode the window has ended. It never asks the opposite.
func TestTheModeChangesWhileTheWindowIsOpen(t *testing.T) {
	for _, from := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		other := ticket.OtherMode(from)
		for name, turns := range map[string][]trade.Mode{
			"to the other": {other}, "there and back": {other, from}, "to unknown": {trade.ModeUnknown}, "to unknown and back": {trade.ModeUnknown, from},
		} {
			t.Run(fmt.Sprintf("from %s %s", from, name), func(t *testing.T) {
				inRig(t, 120, 40, inMode(from), func(r *rig) {
					r.tap("M")
					r.wait(time.Second)
					if from == trade.ModeSandbox {
						r.tap("y")
					}
					for _, mode := range turns {
						r.turn(mode)
						r.wait(500 * time.Millisecond)
					}
					now := turns[len(turns)-1]
					r.has("This question has ended. Nothing was switched from here.", ticket.ModeSentence(now), "The mode has changed while this window was open.")
					r.hasNot("Switch the server to", "enter switch", "y yes")
					if r.tap("y", "enter", "y", "enter"); r.called(switchCall) != 0 {
						t.Errorf("it was switched all the same: %q", r.host.calls)
					}
				})
			})
		}
	}
	// One that was opened without a mode ends as well when it is known again.
	inRig(t, 120, 40, inMode(trade.ModeUnknown), func(r *rig) {
		r.tap("M")
		r.has("The mode cannot be switched now.")
		r.turn(trade.ModeSandbox)
		r.wait(time.Second)
		r.has("The mode is known again.", "The server is now in SANDBOX. Orders are simulated.")
		if r.tap("y", "enter"); r.called(switchCall) != 0 {
			t.Error("it was switched")
		}
	})
}

// The menu names where it goes, and only opens the window.
func TestSwitchFromTheMenu(t *testing.T) {
	for mode, name := range map[trade.Mode]string{
		trade.ModeLive: "Switch to sandbox", trade.ModeSandbox: "Switch to live", trade.ModeUnknown: "Switch between live and sandbox",
	} {
		inRig(t, 120, 40, inMode(mode), func(r *rig) {
			r.tap(":")
			r.enter(name)
			r.has(name)
			for range 40 { // held, from the menu into the window
				r.send(keyMsg("enter"))
				r.wait(33 * time.Millisecond)
			}
			if r.open() != PanelSwitch || r.called(switchCall) != 0 {
				t.Errorf("%s: open %q, calls %q", mode, r.open(), r.host.calls)
			}
		})
	}
	// A menu from before a change of the mode must not lead to the way back.
	inRig(t, 120, 40, inMode(trade.ModeLive), func(r *rig) {
		r.tap(":")
		r.enter("Switch to sandbox")
		r.turn(trade.ModeSandbox)
		r.tap("enter")
		if r.open() != "" || !strings.Contains(r.said(), "The server is now in SANDBOX.") {
			t.Errorf("open %q, and it says %q", r.open(), r.said())
		}
	})
}

// M is a letter while a text is typed, and f8 is there for that.
func TestSwitchWhileTyping(t *testing.T) {
	inRig(t, 120, 40, inMode(trade.ModeLive), func(r *rig) {
		r.tap("/")
		if r.enter("M"); r.open() != dialogFind {
			t.Fatalf("M in a text opens %q", r.open())
		}
		if r.tap("f8"); r.open() != PanelSwitch {
			t.Errorf("f8 opens %q", r.open())
		}
		if r.tap("esc"); r.open() != dialogFind {
			t.Errorf("esc goes back to %q", r.open())
		}
	})
	inRig(t, 60, 20, inMode(trade.ModeLive), func(r *rig) {
		if r.tap("f8"); r.open() != "" {
			t.Errorf("in a window that is too small it opens %q", r.open())
		}
	})
}

// The form and the review are about the mode that is left. Only a switch ends them.
func TestSwitchEndsTheTicketAndTheReview(t *testing.T) {
	inRig(t, 120, 40, inMode(trade.ModeLive), func(r *rig) {
		r.legs()
		r.do(func() { r.m.Ticket(sampleOrder()) })
		r.do(func() { r.m.Review(sampleOrder()) })
		r.wait(time.Second)
		r.tap("M")
		if r.tap("esc"); r.open() != PanelReview || len(r.m.layers) != 2 {
			t.Fatalf("esc in the window leaves %d layers and %q on top", len(r.m.layers), r.open())
		}
		r.tap("M")
		r.wait(time.Second)
		r.tap("enter")
		if r.called(switchCall) != 1 || r.called(confirmCall) != 0 || len(r.m.layers) != 1 || r.open() != PanelSwitch {
			t.Errorf("%d layers, %q on top, calls %q", len(r.m.layers), r.open(), r.host.calls)
		}
		if legs := r.m.panels[PanelBasket].(*basketPanel).legs; len(legs) != 2 {
			t.Errorf("the basket has %d legs left", len(legs))
		}
	})
}

// Whatever a panel does by itself, it cannot switch.
func TestPanelsCannotSwitch(t *testing.T) {
	inRig(t, 120, 40, inMode(trade.ModeLive), func(r *rig) {
		try := func(where string) {
			t.Helper()
			if _, err := r.m.Tickets().Switch(trade.ModeSandbox, 4); err == nil || r.called(switchCall) != 0 {
				t.Errorf("%s: %v, %q", where, err, r.host.calls)
			}
		}
		try("nothing is open")
		r.m.openSwitch(trade.ModeUnknown)
		try("no key was pressed")
		p := r.m.panels[PanelSwitch].(*switchPanel)
		r.m.run(PanelSwitch, p.Actions()[0], r.m.inLayer(r.m.base(), r.m.top()))
		if r.called(switchCall) != 0 {
			t.Error("the action switches without its key")
		}
		r.m.Review(sampleOrder())
		r.m.sending = true
		try("the key was for the review")
		r.m.Close()
		r.m.sending = true
		if err := r.m.Tickets().Confirm(3); err == nil || r.called(confirmCall) != 0 {
			t.Errorf("an order was confirmed in the window of the switch: %v", err)
		}
		r.m.sending = false
	})
}

// While the server switches, the screen says so in every size and names no mode.
func TestSwitchingIsInView(t *testing.T) {
	switching := func(f *Frame) {
		inMode(trade.ModeUnknown)(f)
		f.Desk.Server.Switching = trade.ModeSandbox
		f.Desk.Server.Broker = "a name that is far longer than any other"
	}
	for _, size := range [][2]int{{40, 10}, {80, 24}, {120, 40}, {200, 60}} {
		inRig(t, size[0], size[1], switching, func(r *rig) {
			for _, open := range []func(){func() {}, r.m.openHelp, r.m.openMenu, func() { r.m.Ticket(sampleOrder()) }} {
				r.do(open)
				if first := r.line(0); !strings.Contains(first, " SWITCHING ") || strings.Contains(first, "LIVE") || strings.Contains(first, "SANDBOX") || strings.Contains(first, "UNKNOWN") {
					t.Errorf("%v: the first line is %q", size, first)
				}
			}
			if size[0] >= MinWidth && strings.Count(r.screen(), " SWITCHING ") < 2 {
				t.Errorf("the form does not say it:\n%s", r.screen())
			}
		})
	}
}

// What is said about a switch, and for how long.
func TestSwitchNotices(t *testing.T) {
	set := func(s ticket.ModeSwitch) func(*desk.Snapshot, *ticket.Snapshot) {
		return func(_ *desk.Snapshot, t *ticket.Snapshot) { s.ID, t.Switch = 9, &s }
	}
	inRig(t, 200, 60, inMode(trade.ModeSandbox), func(r *rig) {
		r.change(func(_ *desk.Snapshot, s *ticket.Snapshot) { s.Reports = nil })
		r.change(set(ticket.ModeSwitch{To: trade.ModeLive, Text: "asked for LIVE"}))
		if !strings.Contains(r.said(), "asked for LIVE") {
			t.Errorf("while it runs it says %q", r.said())
		}
		r.change(set(ticket.ModeSwitch{To: trade.ModeLive, State: ticket.SwitchEnded, Outcome: trade.SwitchRefused, Mode: trade.ModeSandbox, Text: "It was refused.", Message: "not now"}))
		if !strings.Contains(r.said(), "It was refused. The reason: Not now.") {
			t.Errorf("after a refusal it says %q", r.said())
		}
		r.host.frame.Prefs.Private = true
		r.change(func(*desk.Snapshot, *ticket.Snapshot) {})
		if !strings.Contains(r.said(), "It was refused.") {
			t.Errorf("with hidden figures it says %q", r.said())
		}
		r.host.frame.Prefs.Private = false
		r.wait(time.Minute)
		r.change(set(ticket.ModeSwitch{To: trade.ModeLive, State: ticket.SwitchEnded, Outcome: trade.SwitchDone, Mode: trade.ModeLive, Text: ticket.ModeSentence(trade.ModeLive)}))
		r.wait(time.Minute)
		if !strings.Contains(r.said(), "The server is now LIVE. Orders are real.") {
			t.Errorf("a minute after the switch it says %q", r.said())
		}
		if r.tap("esc"); strings.Contains(r.said(), "LIVE") {
			t.Errorf("esc leaves %q", r.said())
		}
		r.change(set(ticket.ModeSwitch{To: trade.ModeLive, State: ticket.SwitchEnded, Text: ""}))
		if strings.Contains(r.said(), "reason") {
			t.Errorf("without a text it says %q", r.said())
		}
	})
}

// A reason in the words of the server is hidden with the figures, in the window too.
func TestTheReasonOfTheServerIsPrivate(t *testing.T) {
	hide := func(f *Frame) {
		inMode(trade.ModeLive)(f)
		f.Prefs.Private = true
	}
	inRig(t, 120, 40, hide, func(r *rig) {
		r.tap("M")
		r.m.panels[PanelSwitch].(*switchPanel).sent = 9
		r.change(func(_ *desk.Snapshot, s *ticket.Snapshot) {
			s.Reports = nil
			s.Switch = &ticket.ModeSwitch{ID: 9, From: trade.ModeLive, To: trade.ModeSandbox, State: ticket.SwitchEnded, Outcome: trade.SwitchRefused, Mode: trade.ModeLive, Text: "It was refused.", Message: "secret user"}
		})
		r.has("It was refused.", "The reason: Hidden while private figures are off.")
		r.hasNot("secret user")
	})
}

// The window closes by itself only when the server is where it was sent.
func TestTheWindowAfterTheSwitch(t *testing.T) {
	for _, tt := range []struct {
		name   string
		s      ticket.ModeSwitch
		closes bool
	}{
		{"done", ticket.ModeSwitch{State: ticket.SwitchEnded, Outcome: trade.SwitchDone, Mode: trade.ModeSandbox, Text: "x"}, true},
		{"done, but in the old mode", ticket.ModeSwitch{State: ticket.SwitchEnded, Outcome: trade.SwitchDone, Mode: trade.ModeLive, Text: "x"}, false},
		{"not certain", ticket.ModeSwitch{State: ticket.SwitchEnded, Outcome: trade.SwitchUnknown, Mode: trade.ModeSandbox, Text: "x"}, false},
		{"refused", ticket.ModeSwitch{State: ticket.SwitchEnded, Outcome: trade.SwitchRefused, Mode: trade.ModeLive, Text: "x"}, false},
		{"not sent", ticket.ModeSwitch{State: ticket.SwitchEnded, Outcome: trade.SwitchNotSent, Mode: trade.ModeLive, Text: "x"}, false},
		{"answered", ticket.ModeSwitch{State: ticket.SwitchChecking, Outcome: trade.SwitchDone, Text: "x"}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			inRig(t, 120, 40, inMode(trade.ModeLive), func(r *rig) {
				r.tap("M")
				r.wait(time.Second)
				r.tap("enter") // the fake gives it the number 1
				tt.s.ID, tt.s.From, tt.s.To = 1, trade.ModeLive, trade.ModeSandbox
				r.m.openHelp() // the window may not be on top
				r.change(func(_ *desk.Snapshot, s *ticket.Snapshot) { s.Switch = &tt.s })
				r.tap("esc")
				if closed := r.open() == ""; closed != tt.closes {
					t.Errorf("closed is %t:\n%s", closed, r.screen())
				}
				if r.tap("enter", "y", "enter"); r.called(switchCall) != 1 {
					t.Errorf("it was switched again: %q", r.host.calls)
				}
			})
		})
	}
}

func TestLeavingDuringASwitch(t *testing.T) {
	running := func(f *Frame) {
		inMode(trade.ModeUnknown)(f)
		f.Tickets.Reports = nil
		f.Tickets.Switch = &ticket.ModeSwitch{ID: 9, From: trade.ModeSandbox, To: trade.ModeLive, Text: "x"}
	}
	inRig(t, 120, 40, running, func(r *rig) {
		if r.tap("q"); r.quit || r.open() != dialogAsk {
			t.Fatal("it quits without a word about the switch")
		}
		r.has("asked for LIVE")
		if r.tap("y"); !r.quit {
			t.Error("y does not quit")
		}
	})
	inRig(t, 120, 40, running, func(r *rig) {
		if r.tap("ctrl+c", "ctrl+c"); !r.quit {
			t.Error("a second ctrl+c does not quit")
		}
	})
}

// The whole screen with the window on it, in every size.
func TestSwitchScreens(t *testing.T) {
	for _, size := range windows {
		for _, mode := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
			inRig(t, size[0], size[1], inMode(mode), func(r *rig) {
				r.m.openSwitch(trade.ModeUnknown)
				r.m.now, r.m.dirty = sampleTime, true
				r.m.View()
				golden(t, fmt.Sprintf("screen-switch-from-%s-%dx%d", mode, size[0], size[1]), ansi.Strip(r.m.page))
			})
		}
	}
}

// Where the terminal does not say whether a key is held, the screen says when the same
// key counts again, and what it says is true.
func TestTheSameKeyAgainInTheSwitch(t *testing.T) {
	inRig(t, 120, 40, inMode(trade.ModeLive), func(r *rig) {
		r.tap("M")
		r.wait(time.Second)
		r.change(func(d *desk.Snapshot, _ *ticket.Snapshot) { d.Orders.Rows = d.Orders.Rows[1:] })
		r.wait(100 * time.Millisecond)
		r.tap("enter")
		if !strings.Contains(r.said(), "read it and press again after two seconds") {
			t.Errorf("it says %q", r.said())
		}
		r.wait(time.Second)
		if r.tap("enter"); r.called(switchCall) != 0 || !strings.Contains(r.said(), "leave it alone for two seconds") {
			t.Errorf("calls %q, and it says %q", r.host.calls, r.said())
		}
		r.wait(2 * time.Second)
		if r.tap("enter"); r.called(switchCall+" sandbox 4") != 1 {
			t.Errorf("two seconds later: %q, %q", r.host.calls, r.said())
		}
	})
	// A terminal that tells a repeat from a press needs no pause.
	inRig(t, 120, 40, inMode(trade.ModeLive), func(r *rig) {
		r.m.gate.reports = true
		r.tap("M")
		r.wait(time.Second)
		r.change(func(d *desk.Snapshot, _ *ticket.Snapshot) { d.Orders.Rows = d.Orders.Rows[1:] })
		r.wait(100 * time.Millisecond)
		if r.send(keyMsg("enter")); !strings.Contains(r.said(), "read it and press again") || strings.Contains(r.said(), "seconds") {
			t.Errorf("it says %q", r.said())
		}
	})
}

// Orders that were left open in the other mode are named with that mode. The panes show
// the account of now, so no key leads there, and their books are not read for it.
func TestOrdersLeftInTheOtherMode(t *testing.T) {
	left := func(n int, mode trade.Mode) func(f *Frame) {
		return func(f *Frame) {
			inMode(trade.ModeSandbox)(f)
			f.Alerts.Alerts = nil
			f.Tickets.Reports = []ticket.Report{{
				ID: 3, Request: ticket.Close{Position: trade.Position{Ref: sampleCall}}, Line: "close " + sampleCall.Symbol, Mode: mode, State: ticket.Accepted, Left: n,
			}}
		}
	}
	for n, want := range map[int]string{
		1: "1 order was still open on " + sampleCall.Name() + " in LIVE after the close, when it was last read. It can open a new position there.",
		2: "2 orders were still open on " + sampleCall.Name() + " in LIVE after the close, when they were last read. They can open a new position there.",
	} {
		inRig(t, 200, 40, left(n, trade.ModeLive), func(r *rig) {
			if r.wait(time.Second); !strings.Contains(r.said(), want) || strings.Contains(r.said(), "Press") {
				t.Errorf("it says %q, want %q", r.said(), want)
			}
			if r.m.needs.Topics.Has(desk.TopicGTTs) {
				t.Error("the standing orders of the other account are read for it")
			}
		})
	}
	inRig(t, 200, 40, left(2, trade.ModeSandbox), func(r *rig) {
		if r.wait(time.Second); !strings.Contains(r.said(), "2 orders are still open on "+sampleCall.Name()+" after the close. Press ") {
			t.Errorf("in the same mode it says %q", r.said())
		}
		if !r.m.needs.Topics.Has(desk.TopicGTTs) {
			t.Error("the standing orders are not read")
		}
	})
}

// The question before the end names all that is not known, and stays true while it is
// open.
func TestLeavingWithAnOrderDuringASwitch(t *testing.T) {
	inRig(t, 120, 40, func(f *Frame) {
		inMode(trade.ModeUnknown)(f)
		f.Desk.Server.Switching = trade.ModeLive
		f.Tickets.Reports = []ticket.Report{{ID: 5, Line: "BUY 65 XYZ", Mode: trade.ModeSandbox, State: ticket.Looking}}
		f.Tickets.Switch = &ticket.ModeSwitch{ID: 9, From: trade.ModeSandbox, To: trade.ModeLive, Text: "x"}
	}, func(r *rig) {
		r.tap("q")
		r.has("The server was asked for LIVE", "known yet what became of: BUY 65 XYZ", "Quit now?")
		r.change(func(d *desk.Snapshot, s *ticket.Snapshot) {
			d.Server.Mode, d.Server.Switching = trade.ModeLive, trade.ModeUnknown
			over := *s.Switch
			over.State, over.Outcome, over.Mode = ticket.SwitchEnded, trade.SwitchDone, trade.ModeLive
			s.Switch = &over
		})
		r.has("The switch is over. The server is now LIVE.", "BUY 65 XYZ", "Quit now?")
		r.hasNot("asked for LIVE")
		r.change(func(_ *desk.Snapshot, s *ticket.Snapshot) {
			s.Reports = []ticket.Report{{ID: 5, Line: "BUY 65 XYZ", Mode: trade.ModeSandbox, State: ticket.NotFound}}
		})
		r.has("The switch is over. The server is now LIVE.", "It is known now what became of every order.", "Quit now?")
		if r.tap("y"); !r.quit {
			t.Error("y does not quit")
		}
	})
}
