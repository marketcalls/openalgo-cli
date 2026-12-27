package terminal

import (
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/alert"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// quiet takes away what makes the terminal ask before it leaves for the scalper.
func quiet(f *Frame) { f.Alerts.Alerts, f.Tickets.Reports = nil, nil }

// left is how the terminal was left for the scalper, or nil while it is there.
func (r *rig) left() *Leaving {
	r.t.Helper()
	left := r.m.left.Load()
	if (left != nil) != r.quit {
		r.t.Fatalf("left for the scalper: %v, and the screen has ended: %v", left != nil, r.quit)
	}
	return left
}

// back opens the terminal again after the scalper, which was ended with a key.
func (r *rig) back(key string) {
	r.t.Helper()
	left := r.left()
	if left == nil {
		r.t.Fatalf("the terminal was not left:\n%s", r.screen())
	}
	r.m.close()
	r.launch(r.m.width, r.m.height, Config{Kept: left.Kept, LastKey: key}, Specs())
}

func TestTheScalperGetsTheSelection(t *testing.T) {
	expiry := market.Date{Year: 2026, Month: time.December, Day: 29}
	chain := market.Ref{Exchange: "NFO", Symbol: "NIFTY"}
	options := func(f *Frame) { quiet(f); withChain(f) }
	for _, test := range []struct {
		name   string
		change func(*Frame)
		keys   []string
		symbol market.Ref
		expiry market.Date
	}{
		{"the row of the watchlist", quiet, nil, sampleStock, market.Date{}},
		{"another row", quiet, []string{"down", "down"}, sampleCoin, market.Date{}},
		{"an index, which the command has to refuse", quiet, []string{"down"}, sampleIndex, market.Date{}},
		{"the symbol of the panes", quiet, []string{"tab"}, sampleStock, market.Date{}},
		{"a call", options, []string{"2"}, sampleCall, market.Date{}},
		{"a put", options, []string{"2", "right"}, samplePut, market.Date{}},
		{"the chart beside the chain", options, []string{"2", "tab"}, chain, expiry},
		{"a chain that is not read yet", func(f *Frame) {
			quiet(f)
			f.Desk.Chain, f.Prefs.Chain.Expiry = nil, expiry.AddDays(7)
		}, []string{"2"}, chain, expiry.AddDays(7)},
		{"a position", quiet, []string{"3"}, sampleCall, market.Date{}},
		{"nothing", func(f *Frame) {
			quiet(f)
			f.Prefs.Symbol, f.Prefs.Watchlists[0].Symbols = market.Ref{}, nil
		}, nil, market.Ref{}, market.Date{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			inRig(t, 120, 40, test.change, func(r *rig) {
				r.tap(test.keys...)
				r.tap("K")
				left := r.left()
				if left == nil {
					t.Fatalf("K does not open the scalper:\n%s", r.screen())
				}
				if !left.Scalper || left.Symbol != test.symbol || left.Expiry != test.expiry || left.Key != "K" {
					t.Errorf("left for %v %v with the key %q, want %v %v", left.Symbol, left.Expiry, left.Key, test.symbol, test.expiry)
				}
			})
		})
	}
}

// The trader has the table in view and not the symbol of the panes, so that must not
// open instead of a row that has gone.
func TestTheScalperGetsNoRowThatHasGone(t *testing.T) {
	inRig(t, 120, 40, func(f *Frame) {
		quiet(f)
		other := f.Desk.Positions.Rows[0]
		other.Ref = samplePut
		f.Desk.Positions.Rows = append(f.Desk.Positions.Rows, other)
	}, func(r *rig) {
		r.tap("3", "down")
		account := *r.host.frame.Desk
		account.Positions.Rows = account.Positions.Rows[:1]
		r.host.frame.Desk = &account
		r.wait(time.Second)
		r.tap("K")
		if left := r.left(); left == nil || left.Symbol != (market.Ref{}) {
			t.Errorf("left with %+v", left)
		}
	})
}

func TestTheScalperAsksFirst(t *testing.T) {
	alerts := func(f *Frame) { f.Tickets.Reports = nil }
	unknown := func(f *Frame) { quiet(f); f.Tickets.Reports = []ticket.Report{unsure(ticket.Unknown)} }
	for _, test := range []struct {
		name   string
		change func(*Frame)
		says   []string
	}{
		{"an alert", alerts, []string{"1 price alert is on.", "It does not ring"}},
		{"two alerts", func(f *Frame) { busy(f); f.Tickets.Reports = nil }, []string{"2 price alerts are on.", "They do not ring"}},
		{"an order without an outcome", unknown, []string{"It is not known what became of", "BUY 130 " + sampleCall.Symbol, "goes on with that"}},
		{"one that is not written down", func(f *Frame) { unknown(f); f.Tickets.JournalProblem = "no space left" }, []string{"could not be", "look it up"}},
		{"a message of an alert", func(f *Frame) {
			quiet(f)
			f.Alerts.Alerts = []alert.Alert{{ID: "9", Ref: sampleStock, State: alert.Rang, Seen: true, Deliveries: []alert.Delivery{
				{Channel: trade.Telegram, Problem: "no such user"}, {Channel: trade.Slack},
			}}}
		}, []string{"The message of an alert is on its way.", "may not arrive"}},
		{"hidden figures", func(f *Frame) { quiet(f); f.Prefs.Private = true }, []string{"The scalper cannot hide them", "profits"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			inRig(t, 120, 40, test.change, func(r *rig) {
				r.tap("K")
				if r.open() != dialogScalper || r.left() != nil {
					t.Fatalf("no question:\n%s", r.screen())
				}
				r.has(append(test.says, "enter open the scalper")...)
				r.tap("K", "y", "space")
				if r.left() != nil {
					t.Fatal("another key than enter opens it")
				}
				r.tap("esc")
				if r.open() != "" || r.left() != nil {
					t.Fatalf("esc does not close the question:\n%s", r.screen())
				}
				r.wait(longSilence) // or else K could still be held down
				r.tap("K", "enter")
				if left := r.left(); left == nil || left.Key != "enter" {
					t.Errorf("enter leaves with %+v", left)
				}
			})
		})
	}
}

// unsure is a report about an order whose outcome is not certain.
func unsure(state ticket.ReportState) ticket.Report {
	return ticket.Report{
		ID: 9, Request: ticket.Place{Order: trade.NewOrder{Ref: sampleCall}}, Line: "BUY 130 " + sampleCall.Symbol, Mode: trade.ModeLive, State: state,
		Result: trade.OrderResult{SentAt: sampleTime},
	}
}

// An enter that was meant for the command menu, or that is held down, is no answer.
func TestTheScalperIsNotOpenedByAHeldEnter(t *testing.T) {
	inRig(t, 120, 40, nil, func(r *rig) {
		r.tap(":")
		r.enter("keyboard scalper")
		r.has("1 command ", "Keyboard scalper for the selected symbol")
		r.hasNot("1 commands")
		for range 60 { // held for three seconds
			r.send(keyMsg("enter"))
			r.wait(50 * time.Millisecond)
		}
		if r.open() != dialogScalper || r.left() != nil {
			t.Fatalf("a held enter opens %q, left with %v", r.open(), r.left())
		}
		r.wait(longSilence)
		r.send(keyMsg("enter")) // the end of a line of pasted text
		r.send(keyMsg("x"))
		r.wait(longSilence)
		if r.left() != nil {
			t.Fatal("an enter in the middle of other keys opens the scalper")
		}
		r.tap("enter")
		if r.left() == nil {
			t.Error("a new enter does not open the scalper")
		}
	})
}

func TestTheScalperWaits(t *testing.T) {
	for name, test := range map[string]struct {
		change func(*ticket.Snapshot)
		why    string
	}{
		"for an order": {func(s *ticket.Snapshot) { s.Reports = []ticket.Report{unsure(ticket.Sending)} }, "order is on its way"},
		"for a cancel all": {func(s *ticket.Snapshot) {
			running := halfway()
			running.State = ticket.Looking // its answers are here, and the order book is being read
			s.Reports = []ticket.Report{running}
		}, "cancel all is still running"},
		"for the mode": {func(s *ticket.Snapshot) {
			s.Switch = &ticket.ModeSwitch{State: ticket.SwitchAsking, From: trade.ModeLive, To: trade.ModeSandbox}
		}, "changing its mode"},
	} {
		t.Run(name, func(t *testing.T) {
			inRig(t, 120, 40, quiet, func(r *rig) {
				r.tickets(test.change)
				r.tap("K")
				if r.open() != "" || r.left() != nil {
					t.Fatal("the scalper opens")
				}
				if !strings.Contains(r.said(), test.why) {
					t.Errorf("the key says %q", r.said())
				}
				r.tickets(func(s *ticket.Snapshot) { s.Reports, s.Switch = nil, nil })
				r.wait(longSilence)
				r.tap("K")
				if r.left() == nil {
					t.Errorf("K does not open the scalper after that:\n%s", r.screen())
				}
			})
			// The same must hold for the question, which can be open for a while.
			inRig(t, 120, 40, func(f *Frame) { f.Tickets.Reports = nil }, func(r *rig) {
				r.tap("K")
				r.tickets(test.change)
				r.tap("enter")
				if r.open() != dialogScalper || r.left() != nil {
					t.Errorf("the question opens the scalper:\n%s", r.screen())
				}
				r.has(test.why)
			})
		})
	}
}

// tickets changes what the tickets say, and gives the screen a moment to show it.
func (r *rig) tickets(change func(*ticket.Snapshot)) {
	next := *r.host.frame.Tickets
	change(&next)
	r.host.frame.Tickets = &next
	r.wait(time.Second)
}

func TestTheScalperKeyIsTextInAField(t *testing.T) {
	inRig(t, 120, 40, quiet, func(r *rig) {
		r.tap("/", "K")
		if r.left() != nil {
			t.Fatal("K opens the scalper from the search")
		}
		r.has("> K")
		r.tap("esc", "b", "K")
		if r.left() != nil || r.open() != PanelTicket {
			t.Errorf("K leaves the form for an order, %q is open", r.open())
		}
	})
}

// What was typed ahead is for nobody.
func TestNothingCountsAfterLeaving(t *testing.T) {
	inRig(t, 120, 40, quiet, func(r *rig) {
		r.tap("K")
		was := *r.left()
		for _, name := range []string{"b", "enter", "down", "K", "M", "2"} {
			r.send(keyMsg(name))
		}
		r.send(tea.PasteMsg{Content: "text"})
		r.send(tea.MouseClickMsg{X: 60, Y: 1, Button: tea.MouseLeft})
		r.wait(3 * time.Second)
		if r.open() != "" || r.m.workspace != 0 || *r.left() != was {
			t.Errorf("%q is open in workspace %d, left with %+v", r.open(), r.m.workspace, r.left())
		}
	})
}

func TestTheTerminalComesBack(t *testing.T) {
	inRig(t, 200, 60, func(f *Frame) {
		busy(f)
		withChain(f)
		f.Alerts.Alerts = nil
	}, func(r *rig) {
		r.legs()
		r.tap("3", "tab", "h")
		r.wait(longSilence)
		at, focus, reports := r.m.workspace, r.m.focused(), r.m.panels[PanelReports]
		r.tap("K", "enter")
		if r.left() == nil {
			t.Fatalf("not left:\n%s", r.screen())
		}
		// Another window has changed the settings meanwhile.
		r.host.frame.Prefs.Workspace, r.host.frame.Prefs.Symbol, r.host.frame.Prefs.Private = 1, sampleCoin, false
		// The next tickets know only the order that nobody knows the outcome of.
		r.host.frame.Tickets = &ticket.Snapshot{Reports: []ticket.Report{unsure(ticket.Looking)}}
		r.back("q")
		if r.m.workspace != at || r.m.focused() != focus {
			t.Errorf("it comes back to %d %s, want %d %s", r.m.workspace, r.m.focused(), at, focus)
		}
		if got := r.host.frame.Prefs; got.Symbol != sampleStock || !got.Private {
			t.Errorf("it comes back with %v, private %v", got.Symbol, got.Private)
		}
		r.wait(2 * time.Second)
		if n := len(r.m.panels[PanelBasket].(*basketPanel).legs); n != 2 {
			t.Errorf("the basket has %d legs, want 2", n)
		}
		if r.m.panels[PanelReports] == reports {
			t.Error("the pane with the reports has kept the numbers of the old ones")
		}
		// The order that waits for an approval would be forgotten otherwise.
		texts := r.noticeTexts()
		if !slices.ContainsFunc(texts, func(s string) bool { return strings.HasPrefix(s, "Earlier: ") && strings.Contains(s, "approv") }) {
			t.Errorf("nothing about the order that waits for approval: %q", texts)
		}
		if n := len(slices.DeleteFunc(texts, func(s string) bool { return !strings.HasPrefix(s, "Earlier: ") })); n != 1 {
			t.Errorf("%d notices about earlier orders, want 1: %q", n, texts)
		}
		for _, text := range texts {
			if strings.Contains(text, "40 ABC") {
				t.Errorf("a figure in %q while they are hidden", text)
			}
		}
	})
}

func (r *rig) noticeTexts() (texts []string) {
	for _, n := range r.m.notices(r.m.drawn()) {
		texts = append(texts, n.text)
	}
	return texts
}

// What was put away stays so, and what was not comes again, however often the trader goes
// back and forth.
func TestNoticesStayUntilTheyArePutAway(t *testing.T) {
	inRig(t, 120, 40, func(f *Frame) {
		quiet(f)
		f.Tickets.Reports = []ticket.Report{unsure(ticket.Queued)}
	}, func(r *rig) {
		r.tap("K")
		r.host.frame.Tickets = &ticket.Snapshot{}
		for range 3 {
			r.back("q")
			r.wait(3 * time.Second)
			if texts := r.noticeTexts(); len(texts) != 1 || !strings.HasPrefix(texts[0], "Earlier: ") || strings.Count(texts[0], "Earlier") != 1 {
				t.Fatalf("the notices are %q", texts)
			}
			r.tap("K")
		}
		r.back("q")
		r.wait(3 * time.Second)
		r.tap("esc", "K")
		r.back("q")
		r.wait(3 * time.Second)
		if texts := r.noticeTexts(); len(texts) != 0 {
			t.Errorf("after esc the notices are %q", texts)
		}
	})
}

// A change of the mode without a certain answer can still happen, so the warning about it
// outlives a visit to the scalper. Any other end of one is over.
func TestAnUncertainSwitchIsKept(t *testing.T) {
	const live, sandbox = trade.ModeLive, trade.ModeSandbox
	for _, test := range []struct {
		name string
		last ticket.ModeSwitch
		now  trade.Mode
		keys []string
		want bool
	}{
		{"it may still come", ticket.ModeSwitch{Outcome: trade.SwitchUnknown, Mode: sandbox}, sandbox, nil, true},
		{"the trader has put it away", ticket.ModeSwitch{Outcome: trade.SwitchUnknown, Mode: sandbox}, sandbox, []string{"esc"}, false},
		{"it has come after all", ticket.ModeSwitch{Outcome: trade.SwitchUnknown, Mode: sandbox}, live, nil, false},
		{"it had worked", ticket.ModeSwitch{Outcome: trade.SwitchUnknown, Mode: live}, live, nil, false},
		{"it was refused", ticket.ModeSwitch{Outcome: trade.SwitchRefused, Mode: sandbox}, sandbox, nil, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			inRig(t, 120, 40, func(f *Frame) {
				quiet(f)
				server := *f.Desk
				server.Server.Mode = test.now
				f.Desk = &server
				last := test.last
				last.ID, last.From, last.To, last.State, last.Text = 9, sandbox, live, ticket.SwitchEnded, "how it went"
				f.Tickets.Switch = &last
			}, func(r *rig) {
				r.wait(3 * time.Second)
				r.tap(append(test.keys, "K")...)
				r.host.frame.Tickets = &ticket.Snapshot{}
				for range 2 { // it is there again after each visit
					r.back("q")
					r.wait(3 * time.Second)
					texts := r.noticeTexts()
					got := len(texts) == 1 && strings.Contains(texts[0], "asked to switch to LIVE") && strings.Contains(texts[0], "Look at the mode")
					if got != test.want || !test.want && len(texts) != 0 {
						t.Fatalf("the notices are %q", texts)
					}
					r.tap("K")
				}
			})
		})
	}
}

// A basket that was sent must not be sent again by mistake. The tickets number their
// reports from one again after the scalper, and none of those is mixed up with an old one.
func TestTheBasketAfterTheScalper(t *testing.T) {
	report := func(id uint64, state ticket.ReportState) func(*ticket.Snapshot) {
		r := unsure(state)
		r.ID, r.Request = id, ticket.PlaceBasket{}
		return func(s *ticket.Snapshot) { s.Reports = []ticket.Report{r} }
	}
	for _, test := range []struct {
		name string
		was  func(p *basketPanel)
		now  func(*ticket.Snapshot)
	}{
		{"it was sent before", func(p *basketPanel) { p.sent = 3 }, report(3, ticket.NotSent)},
		{"it is sent now", func(p *basketPanel) { p.before = 5 }, report(1, ticket.Accepted)},
	} {
		t.Run(test.name, func(t *testing.T) {
			inRig(t, 120, 40, quiet, func(r *rig) {
				r.legs()
				test.was(r.m.panels[PanelBasket].(*basketPanel))
				r.tap("K")
				r.back("q")
				r.wait(3 * time.Second)
				r.tickets(test.now)
				got := r.m.panels[PanelBasket].(*basketPanel)
				got.Follow(r.m.base())
				if got.sent == 0 || len(got.legs) != 2 {
					t.Errorf("the basket has %d legs, sent as %d", len(got.legs), got.sent)
				}
			})
		})
	}
}

// A q that is held down has ended the scalper, and must not end the terminal too.
func TestTheKeyThatEndedTheScalper(t *testing.T) {
	inRig(t, 120, 40, quiet, func(r *rig) {
		r.tap("K")
		r.back("q")
		for range 100 {
			r.send(keyMsg("q"))
			r.wait(30 * time.Millisecond)
		}
		if r.quit {
			t.Fatal("a held q ends the terminal")
		}
		r.wait(longSilence)
		r.tap("q")
		if !r.quit {
			t.Error("a new q does not end the terminal")
		}
	})
	inRig(t, 120, 40, quiet, func(r *rig) {
		r.tap("K")
		r.back("q")
		r.send(keyMsg("ctrl+c"))
		r.wait(100 * time.Millisecond)
		if !r.quit {
			t.Error("ctrl+c has to work at once")
		}
	})
}

func TestStartNotices(t *testing.T) {
	const words, hidden = "NO STOP RUNS for ABC, 65 still open", "NO STOP RUNS for ABC"
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(sampleTime))
		r := newRig(t, 120, 40, quiet, Specs())
		r.launch(120, 40, Config{Notices: []Notice{
			{Level: ticket.LevelNote, Text: "only a note"}, {Level: ticket.LevelMustAccept, Text: words, Hidden: hidden},
		}}, Specs())
		if texts := r.noticeTexts(); !slices.Equal(texts, []string{words, "only a note"}) {
			t.Errorf("the notices are %q", texts)
		}
		r.tap("h")
		if texts := r.noticeTexts(); !slices.Equal(texts, []string{hidden, "only a note"}) {
			t.Errorf("with the figures hidden the notices are %q", texts)
		}
	})
}

func TestNothingPrivateBeforeTheScalper(t *testing.T) {
	inRig(t, 120, 40, func(f *Frame) { f.Prefs.Private = true }, func(r *rig) {
		r.tap("K")
		r.has("1 price alert is on.", "It is not known what became of")
		if shown := r.secretsShown(); r.open() != dialogScalper || len(shown) > 0 {
			t.Errorf("%q shows %q:\n%s", r.open(), shown, r.screen())
		}
	})
}

// What waits for changes must end with the screen, or each visit to the scalper leaves
// something behind.
func TestNothingWaitsAfterTheScreen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := sampleFrame(120, 40, false)
		host := newFakeHost(f)
		m, err := newShell(Config{Desk: host.Desk(), Tickets: host.Tickets(), Alerts: host.Alerts(), Prefs: host.Prefs(), Done: make(chan struct{})}, Specs(), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		ended := make(chan struct{}, 2)
		for _, wait := range []tea.Cmd{m.waitForChange, m.waitForDone} {
			go func() { wait(); ended <- struct{}{} }()
		}
		synctest.Wait()
		m.close()
		synctest.Wait()
		if len(ended) != 2 {
			t.Errorf("%d of 2 have ended", len(ended))
		}
	})
}

// The line below the chain keeps the price whole at every width.
func TestThePriceBelowTheChain(t *testing.T) {
	for _, greeks := range []bool{false, true} {
		for _, stale := range []bool{false, true} {
			for width := 34; width <= 120; width++ {
				f := sampleFrame(width, 30, false)
				withChain(&f)
				future := market.Ref{Exchange: "MCX", Symbol: "CRUDEOIL19JAN27FUT"}
				f.Prefs.Chain.Greeks = greeks
				f.Desk.Chain.Reference = future
				f.Desk.Instruments[future] = market.NewInstrument(market.Row{Symbol: future.Symbol, Exchange: future.Exchange, Type: "FUT", LotSize: dec("100"), TickSize: dec("1")})
				f.Desk.Prices[future] = desk.Price{Last: dec("7123"), Source: desk.SourceLive, At: f.Now.Add(-7 * time.Second), Stale: stale}
				f.Desk.Chain.At = f.Now.Add(-7 * time.Second)
				line := ansi.Strip(chainMoney(f, *f.Desk.Chain, nil))
				want := []string{"CRUDEOIL19JAN27FUT 7,123"}
				if stale && width >= 48 {
					want = append(want, "from 7s ago")
				}
				if width >= 60 {
					want = append(want, "* ", "OI ")
				}
				wants(t, line, want...)
				if strings.Contains(line, "...") || len([]rune(line)) != width {
					t.Errorf("at %d the line is %q", width, line)
				}
			}
		}
	}
}
