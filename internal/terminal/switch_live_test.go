package terminal

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// The switch in the whole program, against a server in memory.

// flip answers the window of the switch with its keys, one deliberate press each.
func (l *live) flip() {
	l.t.Helper()
	if l.open() != PanelSwitch {
		l.tap("M")
	}
	l.wait(time.Second)
	if strings.Contains(l.screen(), "Switch the server to LIVE?") {
		l.tap("y")
		l.wait(time.Second)
	}
	l.has("enter switch to")
	l.tap("enter")
}

// asked checks how often the server was asked for another mode.
func (l *live) asked(want int) {
	l.t.Helper()
	if n := len(l.server.Requests(fakeoa.TogglePath)); n != want {
		l.t.Errorf("the server was asked for a mode %d times, want %d", n, want)
	}
}

func block(mode trade.Mode) string { return " " + strings.ToUpper(string(mode)) + " " }

// first checks the mode in the first line.
func (l *live) first(want string) {
	l.t.Helper()
	line := l.line(0)
	for _, word := range []string{" LIVE ", " SANDBOX ", " SWITCHING ", " MODE UNKNOWN "} {
		if strings.Contains(line, word) != (word == want) {
			l.t.Errorf("the first line should say%sand is %q", want, line)
			return
		}
	}
}

// start in a mode, with other money in each account.
func onServerIn(t *testing.T, mode trade.Mode, width, height int, test func(l *live)) {
	t.Helper()
	onServer(t, width, height, func(l *live) {
		l.server.SetFunds(trade.ModeSandbox, map[string]string{"availablecash": "777000", "collateral": "0", "m2munrealized": "0", "m2mrealized": "0", "utiliseddebits": "0"})
		l.server.TradeElsewhere(trade.ModeSandbox, fakeoa.Put, market.ProductNRML, trade.Buy, "195")
		l.server.SetMode(mode)
		l.wait(3 * time.Second)
		l.first(block(mode))
		test(l)
	})
}

// Every row of the table of replies, seen by the trader: what the first line says while
// it is not certain, for how long nothing can be sent, and what is said in the end.
func TestSwitchOnScreen(t *testing.T) {
	inject := func(fault fakeoa.Fault) func(l *live) {
		return func(l *live) { l.server.Inject(fakeoa.TogglePath, fault) }
	}
	const uncertain = "There was no certain answer"
	for _, tt := range []struct {
		name     string
		prepare  func(l *live)
		switched bool
		least    time.Duration
		closes   bool // the window
		says     []string
	}{
		{"success", func(*live) {}, true, 0, true, nil},
		{"a slow success", inject(fakeoa.Slow(25 * time.Second)), true, 25 * time.Second, true, nil},
		{"approval needed", func(l *live) { l.server.SetSemiAuto(true) }, false, 0, false, []string{"changed nothing", "Semi-Auto mode is on. Switch it yourself from the top bar in OpenAlgo."}},
		{"wrong key", inject(fakeoa.WrongKey()), false, 0, false, []string{"changed nothing", "the API key is wrong, or the broker login has ended"}},
		{"another change", inject(fakeoa.SwitchBusy(30 * time.Second)), false, 35 * time.Second, false, []string{"Another change was running", "still in progress"}},
		{"not readable", inject(fakeoa.SwitchUnreadable()), false, 0, false, []string{"changed nothing", "could not read"}},
		{"too many requests", inject(fakeoa.RateLimited()), false, 0, false, []string{"changed nothing", "Rate limit exceeded."}},
		{"HTTP 500 and yet switched", inject(fakeoa.SwitchFailed()), true, 5 * time.Second, false, []string{uncertain}},
		{"the reply is lost", inject(fakeoa.LostReply()), true, 5 * time.Second, false, []string{uncertain}},
		{"the request is lost", inject(fakeoa.LostRequest()), false, 5 * time.Second, false, []string{uncertain, "it may still switch to"}},
		{"no answer in time", inject(fakeoa.Slow(3 * time.Minute)), true, 45 * time.Second, false, []string{uncertain}},
	} {
		for _, from := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
			t.Run(tt.name+", from "+string(from), func(t *testing.T) {
				onServerIn(t, from, 120, 40, func(l *live) {
					tt.prepare(l)
					want := from
					if tt.switched {
						want = ticket.OtherMode(from)
					}
					// A frame that names the wrong mode is the worst that can happen.
					l.frame = func(page string) {
						first, _, _ := strings.Cut(page, "\n")
						if n := len(l.server.Requests(fakeoa.TogglePath)); n > 0 && strings.Contains(first, block(ticket.OtherMode(want))) {
							t.Fatalf("a frame names the wrong mode:\n%s", page)
						}
					}
					began := time.Now()
					l.flip()
					if tt.least > 0 {
						l.first(" SWITCHING ")
						l.has("Nothing is sent meanwhile.")
						l.tap("esc", "b", "enter") // the window can be closed, and a form be opened
						l.wait(time.Second)
						l.has("the server is changing its mode, so nothing can be sent")
						if l.tap("enter", "enter", "esc", "esc", "M"); l.open() != PanelSwitch {
							t.Fatalf("open %q", l.open())
						}
						l.has("Nothing is sent meanwhile.")
						l.hasNot("enter switch", "y yes")
						l.tap("y", "enter")
					}
					for strings.Contains(l.line(0), " SWITCHING ") {
						if l.wait(100 * time.Millisecond); time.Since(began) > 2*time.Minute {
							t.Fatal("it never ends")
						}
					}
					if took := time.Since(began); took < tt.least {
						t.Errorf("it was over after %s, want at least %s", took, tt.least)
					}
					l.wait(200 * time.Millisecond)
					l.first(block(want))
					l.sent()
					l.asked(1)
					if (l.open() == "") != tt.closes {
						t.Errorf("open is %q:\n%s", l.open(), l.screen())
					}
					says := append([]string{strings.TrimSuffix(ticket.ModeSentence(want), " Orders are real.")}, tt.says...)
					flat := l.said()
					if l.open() == PanelSwitch { // its text without the panes around it
						body := l.m.panels[PanelSwitch].(*switchPanel).body(l.m.inLayer(l.m.drawn(), l.m.top()))
						flat = strings.Join(strings.Fields(ansi.Strip(strings.Join(body, " "))), " ")
					}
					for _, text := range says {
						if text = strings.TrimSuffix(text, " Orders are simulated."); !strings.Contains(flat, text) {
							t.Errorf("it does not say %q:\n%s", text, l.screen())
						}
					}
					if tt.closes && !strings.Contains(l.said(), ticket.ModeSentence(want)) {
						t.Errorf("the notice is %q", l.said())
					}
					l.frame = nil
				})
			})
		}
	}
}

// A request that never left is called so, and the mode is asked for when the server is
// back.
func TestSwitchWithoutAServer(t *testing.T) {
	onServerIn(t, trade.ModeLive, 120, 40, func(l *live) {
		l.tap("M")
		l.wait(time.Second)
		l.wire.setCut(true)
		l.tap("enter")
		l.wait(time.Second)
		l.first(" SWITCHING ")
		l.wait(time.Minute)
		l.first(" SWITCHING ")
		l.wire.setCut(false)
		l.wait(10 * time.Second)
		l.first(" LIVE ")
		l.has("did not leave this computer and", "changed nothing.")
		l.asked(0)
	})
}

// The server switches only after the program has given up: the screen names the old mode
// with a warning, and then the new one.
func TestTheServerSwitchesLate(t *testing.T) {
	onServerIn(t, trade.ModeSandbox, 120, 40, func(l *live) {
		l.server.Inject(fakeoa.TogglePath, fakeoa.Late(70*time.Second))
		l.flip()
		l.wait(50 * time.Second)
		l.first(" SANDBOX ")
		l.has("so it may still switch to LIVE")
		l.tap("esc")
		if !strings.Contains(l.said(), "There was no certain answer, so it may still") {
			t.Errorf("the notice is %q", l.said())
		}
		l.tap("b", "enter") // a review in sandbox mode
		l.wait(2 * time.Second)
		l.has("sandbox mode, no real order is sent")
		l.wait(25 * time.Second)
		l.first(" LIVE ")
		if l.open() != "" {
			t.Errorf("the review of before is still open: %q", l.open())
		}
		l.tap("enter")
		l.wait(saidFor)
		if !strings.Contains(l.said(), "The server has switched late. The server is now LIVE. Orders are real.") {
			t.Errorf("the notice is %q", l.said())
		}
		l.sent()
		l.asked(1)
	})
}

// Somebody else changes the mode while the window asks.
func TestSomebodyElseSwitches(t *testing.T) {
	for _, from := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		onServerIn(t, from, 120, 40, func(l *live) {
			l.tap("M")
			l.wait(time.Second)
			if from == trade.ModeSandbox {
				l.tap("y")
				l.wait(time.Second)
			}
			l.server.SetMode(ticket.OtherMode(from))
			l.wait(3 * time.Second)
			l.first(block(ticket.OtherMode(from)))
			l.has("This question has ended.", "The mode has changed while this window was open.")
			l.tap("y", "enter", "y", "enter")
			l.wait(3 * time.Second)
			l.first(block(ticket.OtherMode(from)))
			l.asked(0)
		})
	}
}

// While an order is on its way the mode is not switched, and right after it is.
func TestSwitchWaitsForAnOrder(t *testing.T) {
	onServerIn(t, trade.ModeLive, 120, 40, func(l *live) {
		l.server.Inject("/placeorder", fakeoa.Slow(10*time.Second))
		l.tap("b", "enter")
		l.confirm("Send this order?")
		l.tap("M")
		l.wait(time.Second)
		l.has("The mode cannot be switched now.", "on its way, wait for its answer")
		l.tap("enter", "y", "enter")
		l.asked(0)
		l.wait(8 * time.Second)
		l.has("Switch the server to SANDBOX?")
		l.asked(0)
		l.flip()
		l.wait(2 * time.Second)
		l.first(" SANDBOX ")
		l.asked(1)
		l.sent("/placeorder")
	})
}

// A review that waits ends with the switch and is never sent, and an unsent basket
// stays, to be reviewed again in the new mode.
func TestSwitchWhileAReviewWaits(t *testing.T) {
	onServerIn(t, trade.ModeLive, 200, 60, func(l *live) {
		l.chain()
		l.tap("5", "L", "right", "L")
		l.wait(2 * time.Second)
		l.tap("tab", "enter")
		l.wait(3 * time.Second)
		l.has("Send these 2 orders together?")
		l.flip()
		l.wait(3 * time.Second)
		l.first(" SANDBOX ")
		if l.open() != "" {
			t.Fatalf("open is %q:\n%s", l.open(), l.screen())
		}
		l.has("Basket  2 legs")
		l.sent()
		l.tap("enter")
		l.wait(3 * time.Second)
		l.has("Send these 2 orders together?", "enter send, SANDBOX")
		l.sent()
		l.tap("enter")
		l.wait(3 * time.Second)
		l.sent("/basketorder")
		if n := len(l.server.Orders(trade.ModeSandbox)); n != 3 { // with the one of the test
			t.Errorf("the sandbox has %d orders", n)
		}
		if n := len(l.server.Orders(trade.ModeLive)); n != 1 {
			t.Errorf("the broker has %d orders", n)
		}
	})
	onServerIn(t, trade.ModeLive, 120, 40, func(l *live) { // a form below the review
		l.tap("b", "enter")
		l.wait(3 * time.Second)
		l.has("Send this order?")
		l.flip()
		l.wait(2 * time.Second)
		l.first(" SANDBOX ")
		if l.open() != "" {
			t.Errorf("open is %q", l.open())
		}
		l.tap("enter", "enter")
		l.sent()
	})
}

// In no frame under the new name is there a figure of the account that was left.
func TestNoFigureOfTheOtherAccount(t *testing.T) {
	figures := map[trade.Mode][]string{
		trade.ModeLive:    {"NIFTY29DEC2624500CE  NRML", "+130", "9,00,000.00", "1,310.00", "+819.00"},
		trade.ModeSandbox: {"NIFTY29DEC2624500PE  NRML", "+195", "7,77,000.00", "+585.00"},
	}
	for _, from := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		for _, page := range []string{"3", "4", "6"} {
			t.Run(fmt.Sprintf("from %s on page %s", from, page), func(t *testing.T) {
				onServerIn(t, from, 200, 60, func(l *live) {
					to := ticket.OtherMode(from)
					l.server.Move(fakeoa.Call, "118.35")
					l.server.Move(fakeoa.Put, "91")
					l.tap(page)
					l.wait(12 * time.Second)
					if page == "3" {
						l.has(figures[from][0][:19], figures[from][1], figures[from][2])
					}
					// The answer to a question from before the switch comes after it.
					for _, path := range []string{"/positionbook", "/funds", "/orderbook", "/tradebook", "/holdings"} {
						l.server.Inject(path, fakeoa.Slow(3*time.Second))
					}
					named := 0
					l.frame = func(shown string) {
						first, rest, _ := strings.Cut(shown, "\n")
						if !strings.Contains(first, block(to)) {
							return
						}
						named++
						for _, figure := range figures[from] {
							if figure = strings.Split(figure, "  ")[0]; strings.Contains(first+rest, figure) {
								t.Fatalf("a frame under %s shows %s of %s:\n%s", to, figure, from, shown)
							}
						}
					}
					l.flip()
					l.wait(12 * time.Second)
					l.first(block(to))
					l.frame = nil
					if named < 100 {
						t.Errorf("only %d frames were looked at", named)
					}
					if page == "3" {
						l.has(figures[to][0][:19], figures[to][1], figures[to][2])
					}
				})
			})
		}
	}
}

// With the figures hidden nothing of the account is in any frame of a switch, and the
// sentences that matter are.
func TestSwitchWithHiddenFigures(t *testing.T) {
	for _, from := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		onServerIn(t, from, 120, 40, func(l *live) {
			l.tap("h", "3")
			l.wait(3 * time.Second)
			l.server.SetSemiAuto(true)
			l.frame = func(page string) {
				for _, figure := range []string{"+130", "+195", "900,000", "777,000", "Semi-Auto", "Rate limit", "apikey"} {
					if strings.Contains(page, figure) {
						t.Fatalf("a frame shows %s:\n%s", figure, page)
					}
				}
			}
			l.tap("M")
			l.wait(2 * time.Second)
			l.has("What is open stays", "positions ***, open orders ***, standing orders ***")
			l.flip()
			l.wait(2 * time.Second)
			l.first(block(from))
			l.has("changed nothing", "The reason: This account needs approval for orders", "top bar of OpenAlgo in the browser.")
			l.server.SetSemiAuto(false)
			l.server.Inject(fakeoa.TogglePath, fakeoa.RateLimited(), fakeoa.WrongKey())
			l.tap("esc")
			l.flip()
			l.wait(2 * time.Second)
			l.has("changed nothing", "The reason: Hidden while private figures are off.") // no text that this program knows
			l.tap("esc")
			l.flip()
			l.wait(2 * time.Second)
			l.has("changed nothing", "The reason: The API key is wrong, or the broker login has ended.")
			l.tap("esc")
			if !strings.Contains(l.said(), "The switch was refused and changed nothing.") {
				t.Errorf("the notice is %q", l.said())
			}
			l.flip()
			l.wait(3 * time.Second)
			l.first(block(ticket.OtherMode(from)))
			l.frame = nil
		})
	}
}

// Alerts and watchlists do not depend on the mode, and go on also in between.
func TestAlertsGoOnDuringASwitch(t *testing.T) {
	onServerIn(t, trade.ModeLive, 120, 40, func(l *live) {
		l.tap("a")
		l.enter("1550")
		l.tap("enter")
		l.server.Inject(fakeoa.TogglePath, fakeoa.Slow(20*time.Second))
		l.flip()
		l.first(" SWITCHING ")
		l.server.Move(fakeoa.Stock, "1555.55")
		l.wait(2 * time.Second)
		l.first(" SWITCHING ")
		if ringing := l.m.cfg.Alerts.Snapshot().Ringing(); len(ringing) != 1 {
			t.Errorf("%d alerts have rung", len(ringing))
		}
		l.tap("esc")
		l.has("1,555.55")
		l.wait(20 * time.Second)
		l.first(" SANDBOX ")
		l.has("1,555.55", "ABC")
	})
}

// Nothing but the trader ever switches: not the start, not time, not the end.
func TestTheProgramNeverSwitchesByItself(t *testing.T) {
	onServerIn(t, trade.ModeSandbox, 120, 40, func(l *live) {
		l.wait(2 * time.Minute)
		for i := range Workspaces() {
			l.tap(Workspaces()[i].Key)
			l.wait(5 * time.Second)
		}
		l.tap("M")
		l.wait(time.Minute)
		l.tap("esc", "f8", "esc")
		l.stop()
		l.start(120, 40)
		l.wait(time.Minute)
		l.first(" SANDBOX ")
		l.asked(0)
		if l.desk.Snapshot().Server.Reach != desk.Up {
			t.Error("the server is not there")
		}
	})
}

// There and back again, and every order goes where the screen says.
func TestThereAndBack(t *testing.T) {
	onServerIn(t, trade.ModeLive, 120, 40, func(l *live) {
		for i, mode := range []trade.Mode{trade.ModeSandbox, trade.ModeLive, trade.ModeSandbox} {
			l.flip()
			l.wait(3 * time.Second)
			l.first(block(mode))
			l.tap("1", "b", "enter")
			l.wait(4 * time.Second)
			l.has("Send this order?", "enter send,"+strings.TrimRight(block(mode), " "))
			before := len(l.server.Orders(mode))
			l.tap("enter")
			l.wait(3 * time.Second)
			if n := len(l.server.Orders(mode)); n != before+1 {
				t.Errorf("order %d is not in the %s book", i, mode)
			}
			l.first(block(mode))
		}
		l.asked(3)
	})
}
