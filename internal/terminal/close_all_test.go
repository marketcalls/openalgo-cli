package terminal

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

func heldOf(ref market.Ref, product market.Product, quantity string) trade.Position {
	return trade.Position{Ref: ref, Product: product, Quantity: null(quantity), AveragePrice: dec("90")}
}

// openPositions are a short one, one on a stock, and a long one that has a stop.
func openPositions() []ticket.SweepPosition {
	return []ticket.SweepPosition{
		{Position: heldOf(sampleCall, market.ProductNRML, "-65")},
		{Position: heldOf(sampleStock, market.ProductMIS, "40")},
		{Position: heldOf(samplePut, market.ProductNRML, "130"), Orders: restingOrders()[2:]},
	}
}

// staying is one that is left as it is.
func staying(why string) ticket.SweepPosition {
	return ticket.SweepPosition{Position: heldOf(market.Ref{Exchange: "MCX", Symbol: "GOLDM05FEB27FUT"}, market.ProductNRML, "100"), Stays: why}
}

// ranCloses is the report of a close all. Its positions end as lines say.
func ranCloses(state ticket.ReportState, text string, lines ...ticket.SweepLine) ticket.Report {
	r := ticket.Report{
		ID: 8, Line: fmt.Sprintf("close all %d positions", len(lines)), Mode: trade.ModeLive, State: state, Text: text, Lines: lines,
		Result: trade.OrderResult{SentAt: sampleTime.Add(-time.Minute)},
	}
	var all ticket.CloseAll
	for _, l := range lines {
		all.Positions = append(all.Positions, ticket.SweepPosition{Position: l.Position})
	}
	r.Request = all
	return r
}

func closing(at int, end ticket.SweepEnd, stop bool, reason string, private bool) ticket.SweepLine {
	return ticket.SweepLine{Position: openPositions()[at].Position, End: end, Stop: stop, Reason: reason, Private: private}
}

// closingNow is a close all of 3 positions that is at the second one.
func closingNow() ticket.Report {
	return ranCloses(ticket.Sending, "1 closed. Now at 2 of 3.",
		closing(0, ticket.SweepClosed, false, "", false), closing(1, ticket.SweepSending, false, "", false), closing(2, ticket.SweepWaiting, false, "", false))
}

// leftBare is one whose last position has lost its stop.
func leftBare() ticket.Report {
	return ranCloses(ticket.Partly, "1 IS OPEN WITHOUT ITS STOP: NIFTY29DEC2624500PE. 2 closed.",
		closing(0, ticket.SweepClosed, false, "", false), closing(1, ticket.SweepClosed, false, "", false),
		closing(2, ticket.SweepBare, true, "the broker rejected its close: no margin for 130", true))
}

func TestTheKeyThatClosesAll(t *testing.T) {
	flat, open := desk.Position{Position: heldOf(sampleStock, market.ProductMIS, "0")}, desk.Position{Position: heldOf(sampleCall, market.ProductNRML, "-65")}
	unclear := desk.Position{Position: trade.Position{Ref: sampleCall, Product: market.ProductNRML}}
	for _, test := range []struct {
		name string
		rows []desk.Position
		read desk.Read
		why  string
	}{
		{"an open position", []desk.Position{flat, open}, desk.Read{At: sampleTime}, ""},
		{"a size that is not known", []desk.Position{unclear}, desk.Read{At: sampleTime}, ""},
		{"a book that is old", []desk.Position{open}, desk.Read{At: sampleTime, Problem: "no answer"}, ""},
		{"nothing open", []desk.Position{flat}, desk.Read{At: sampleTime}, "there is no open position"},
		{"no positions", nil, desk.Read{At: sampleTime}, "there is no open position"},
		{"no position book yet", nil, desk.Read{}, "the position book was not read yet"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := sampleFrame(118, 12, false)
			f.Desk.Positions = desk.Positions{Read: test.read, Mode: trade.ModeLive, Rows: test.rows}
			reviewed, tickets, why := newHand(t, panelOf(t, PanelPositions), f).requests("C")
			if why != test.why || len(tickets) != 0 {
				t.Errorf("C says %q and opens %v, want %q", why, tickets, test.why)
			}
			if test.why != "" {
				return
			}
			if len(reviewed) != 1 {
				t.Fatalf("C starts %d reviews", len(reviewed))
			}
			if all, ok := reviewed[0].(ticket.CloseAll); !ok || len(all.Positions) != 0 {
				t.Errorf("C starts the review of %+v: its list comes from the position book and not from this pane", reviewed[0])
			}
		})
	}
}

func TestReviewOfCloseAll(t *testing.T) {
	edited := func(edit func(p []ticket.SweepPosition)) ticket.CloseAll {
		all := openPositions()
		edit(all)
		return ticket.CloseAll{Positions: all}
	}
	for _, test := range []struct {
		name         string
		request      ticket.CloseAll
		edit         func(*ticket.Review)
		wants, lacks []string
	}{
		{"three", ticket.CloseAll{Positions: openPositions()}, nil, []string{
			"LIVE real orders with real money", "Close ALL 3 positions at the market?",
			"1 BUY ALL NIFTY29DEC2624500CE at the market. The position is -65 now. Last 101.50 NFO NRML",
			"2 SELL ALL ABC at the market. The position is +40 now. Last 1,500.00 NSE MIS",
			"3 SELL ALL NIFTY29DEC2624500PE at the market. The position is +130 now. Last 88.00 NFO NRML first cancel SELL 130, SL-M, trigger 75.00",
			"OpenAlgo reads each position itself and sends its opposite.",
			"enter close 3 positions, LIVE",
		}, []string{"Margin", "Charges", "stays as it is"}},
		{
			"one",
			ticket.CloseAll{Positions: openPositions()[:1]},
			nil,
			[]string{"Close the ONE open position at the market?", "enter close the position, LIVE"},
			[]string{"ALL 1"},
		},
		{"one stays", ticket.CloseAll{Positions: append(openPositions(), staying("the market is closed"))}, nil, []string{
			"Close 3 of 4 positions at the market?", "This one stays as it is: GOLDM05FEB27FUT MCX NRML +100 the market is closed", "enter close 3 positions, LIVE",
		}, []string{"Close ALL", "4 SELL"}},
		{"some stay", ticket.CloseAll{Positions: append(openPositions(), staying("the market is closed"), staying("it has a standing order"))}, nil, []string{
			"Close 3 of 5 positions at the market?", "These 2 stay as they are:", "the market is closed", "it has a standing order",
		}, nil},
		{"more than fit", ticket.CloseAll{Positions: openPositions(), More: 4}, nil, []string{"Close 3 of 7 positions at the market?"}, []string{"Close ALL"}},
		{"the first one stays now", edited(func(p []ticket.SweepPosition) { p[0].Stays, p[0].Changes = "an earlier order from here is not over", 1 }), nil, []string{
			"Close 2 of 3 positions at the market?", "1 SELL ALL ABC", "2 SELL ALL NIFTY29DEC2624500PE", "This one stays as it is: NIFTY29DEC2624500CE",
		}, []string{"3 SELL"}},
		{"one is closed in the meantime", edited(func(p []ticket.SweepPosition) { p[0].Closed, p[0].Quantity = true, null("0") }), nil, []string{
			"Close 2 of 3 positions at the market?", "NIFTY29DEC2624500CE it is closed already. Nothing is sent for it.", "1 SELL ALL ABC", "2 SELL ALL",
		}, []string{"ALL NIFTY29DEC2624500CE"}},
		{"only an order is left", edited(func(p []ticket.SweepPosition) { p[2].Closed, p[2].Quantity = true, null("0") }), nil, []string{
			"3 NIFTY29DEC2624500PE it is closed already. Only its orders are cancelled. NFO NRML cancel SELL 130, SL-M, trigger 75.00",
		}, []string{"first cancel"}},
		{"its orders", edited(func(p []ticket.SweepPosition) {
			gone, target := restingOrders()[2], restingOrders()[2]
			gone.Status, gone.Trigger = trade.OrderCancelled, dec("66")
			target.PriceType, target.Price, target.Trigger, target.Filled = trade.PriceLimit, dec("120"), dec("0"), null("65")
			limit := restingOrders()[2]
			limit.PriceType, limit.Price = trade.PriceStopLimit, dec("74")
			p[2].Orders = []trade.OrderRow{gone, target, limit}
		}), nil, []string{
			"first cancel SELL 130, LIMIT 120.00, filled so far 65 first cancel SELL 130, SL 74.00, trigger 75.00",
		}, []string{"66.00"}},
		{"before the books are there", ticket.CloseAll{}, func(r *ticket.Review) { r.State = ticket.Checking }, []string{
			"Close ALL open positions at the market?", "The order book and the position book are being read.", "The positions are still being checked",
		}, []string{"enter close"}},
		{"nothing is open", ticket.CloseAll{}, func(r *ticket.Review) {
			r.State, r.Problems = ticket.Blocked, []ticket.Problem{{Text: "OpenAlgo lists no open position"}}
		}, []string{"THIS CANNOT BE SENT", "OpenAlgo lists no open position"}, []string{"being read", "enter close"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, width := range []int{74, 60} {
				h := newHand(t, &reviewPanel{}, reviewing(width, 40, test.request, test.edit))
				wants(t, words(h.view()), test.wants...)
				lacks(t, words(h.view()), test.lacks...)
				if strings.Contains(h.view(), "…") {
					t.Errorf("something is cut at %d cells:\n%s", width, h.view())
				}
			}
		})
	}

	// The trader compares each one with its price, and the position book is read often.
	needs := (&reviewPanel{}).Needs(reviewing(74, 20, ticket.CloseAll{Positions: openPositions()}, nil))
	if len(needs.Prices) != 3 || len(needs.Details) != 3 || !needs.Closely {
		t.Errorf("it needs %+v", needs)
	}
}

func TestReviewOfCloseAllInPrivate(t *testing.T) {
	f := reviewing(74, 40, ticket.CloseAll{Positions: append(openPositions(), staying("the market is closed"))}, nil)
	f.Private = true
	h := newHand(t, &reviewPanel{}, f)
	wants(t, words(h.view()), "Close 3 of 4 positions at the market?", "1 CLOSE NIFTY29DEC2624500CE at the market, whatever its size is then.",
		"3 CLOSE NIFTY29DEC2624500PE", "first cancel", "the market is closed", "enter close 3 positions, LIVE")
	lacks(t, h.view(), "BUY", "65", "130", "+40", "+100", "7003")
}

// A long list is read before anything is sent, and one that has changed is read again.
func TestReviewOfCloseAllIsReadToItsEnd(t *testing.T) {
	many := func() (all []ticket.SweepPosition) {
		for i := range ticket.MaxCloses {
			ref := market.Ref{Exchange: "NFO", Symbol: fmt.Sprintf("NIFTY29DEC26%dCE", 20000+50*i)}
			all = append(all, ticket.SweepPosition{Position: heldOf(ref, market.ProductNRML, "130"), Orders: manyOrders(i + 1)[i:]})
		}
		return append(all[:20], append([]ticket.SweepPosition{staying("the market is closed")}, all[20:]...)...)
	}
	h := newHand(t, &reviewPanel{}, reviewing(74, 20, ticket.CloseAll{Positions: many()}, nil))
	read := func() (seen map[string]bool, pages int) {
		t.Helper()
		seen = map[string]bool{}
		for ; pages < 60; pages++ {
			for _, p := range many() {
				if strings.Contains(h.view(), p.Symbol) {
					seen[p.Symbol] = true
				}
			}
			if ok, why := h.panel.(*reviewPanel).ready(h.f); ok {
				break
			} else if !strings.Contains(why, "scroll down") {
				t.Fatalf("it says %q", why)
			}
			h.keys("pgdown")
		}
		return seen, pages
	}
	if seen, pages := read(); len(seen) != ticket.MaxCloses+1 || pages < 5 || pages > 15 {
		t.Errorf("Enter works after %d of %d positions, on page %d", len(seen), ticket.MaxCloses+1, pages)
	}
	turned := many()
	turned[2].Quantity, turned[2].Changes = null("-130"), 1
	h.f.Tickets.Review.Request = ticket.CloseAll{Positions: turned}
	h.view()
	if ok, _ := h.panel.(*reviewPanel).ready(h.f); ok {
		t.Error("Enter works although a position has turned around and nobody has seen that")
	}
	for range 60 {
		h.keys("pgup")
	}
	wants(t, words(h.view()), "3 BUY ALL NIFTY29DEC2620100CE")
	if ok, why := h.panel.(*reviewPanel).ready(h.f); !ok {
		t.Errorf("Enter does not work after it was seen: %q", why)
	}
}

// c and Enter closes one, many times a day. With the shift key or caps lock that must not
// close everything.
func TestCloseAllIsNotSentByHabit(t *testing.T) {
	for name, key := range map[string]tea.KeyPressMsg{
		"a plain terminal": keyMsg("C"), "caps lock": {Code: 'c', Text: "C", Mod: tea.ModCapsLock}, "shift": {Code: 'c', ShiftedCode: 'C', Text: "C", Mod: tea.ModShift},
	} {
		t.Run(name, func(t *testing.T) {
			inRig(t, 120, 40, func(f *Frame) {
				busy(f)
				f.Tickets.Reports = nil
			}, func(r *rig) {
				r.do(func() { r.m.Show(PanelPositions) })
				r.wait(longSilence)
				r.send(key)
				if r.open() != PanelReview || r.called("tickets.review {Positions:[] More:0}") != 1 {
					t.Fatalf("open %q, calls %q", r.open(), r.host.calls)
				}
				r.tickets(func(s *ticket.Snapshot) {
					s.Review = &ticket.Review{ID: 1, Request: ticket.CloseAll{Positions: openPositions()[:2]}, Mode: trade.ModeLive, State: ticket.Ready, ChangedAt: time.Now()}
				})
				r.wait(300 * time.Millisecond)
				if r.tap("enter"); r.called(confirmCall) != 0 {
					t.Error("Enter sends although the list was hardly on screen")
				}
				r.has("Read the list first")
				r.wait(longSilence)
				if r.tap("enter"); r.called(confirmCall) != 1 {
					t.Errorf("Enter sends %d after the list was read:\n%s", r.called(confirmCall), r.screen())
				}
			})
		})
	}
}

func TestReportOfCloseAll(t *testing.T) {
	all := func(end ticket.SweepEnd, stop bool, reason string) (lines []ticket.SweepLine) {
		for i := range openPositions() {
			lines = append(lines, closing(i, end, stop, reason, false))
		}
		return lines
	}
	var bare []ticket.SweepLine
	for i := range ticket.MaxCloses {
		held := heldOf(market.Ref{Exchange: "NFO", Symbol: fmt.Sprintf("NIFTY29DEC26%dCE", 20000+50*i)}, market.ProductNRML, "130")
		bare = append(bare, ticket.SweepLine{Position: held, End: ticket.SweepBare, Stop: true, Reason: "stopped by you"})
	}
	for _, test := range []struct {
		name         string
		report       ticket.Report
		wants, lacks []string
	}{
		{"while it sends", closingNow(), []string{
			"LIVE close all 3 positions WORKING 1 closed. Now at 2 of 3. Press x to send nothing more of it.",
			"2 ABC NSE MIS closing, no answer yet", "3 not begun", "1 closed",
		}, []string{"cancelling", "SENDING"}},
		{
			"while its orders are cancelled", ranCloses(ticket.Sending, "Now at 1 of 1.", closing(2, ticket.SweepSending, false, "its orders are cancelled first", false)),
			[]string{"1 NIFTY29DEC2624500PE NFO NRML closing, no answer yet: its orders are cancelled first."},
			nil,
		},
		{
			"while the books are read", ranCloses(ticket.Looking, "1 being checked.", closing(0, ticket.SweepChecking, false, "", false)),
			[]string{"CHECKING", "1 NIFTY29DEC2624500CE NFO NRML looked up in the books"},
			[]string{"UNKNOWN", "Press x"},
		},
		{
			"done", ranCloses(ticket.Accepted, "All 3 are closed.", all(ticket.SweepClosed, false, "")...),
			[]string{"DONE All 3 are closed."},
			[]string{"1-3", "ACCEPTED"},
		},
		{"without its stop", leftBare(), []string{
			"PARTLY DONE 1 IS OPEN WITHOUT ITS STOP: NIFTY29DEC2624500PE. 2 closed.",
			"3 NIFTY29DEC2624500PE NFO NRML OPEN WITHOUT ITS STOP: the broker rejected its close: no margin for 130. Press 3 to see the position.",
			"1, 2 closed",
		}, []string{"Press x", "PLACED"}},
		{
			"without its other orders", ranCloses(ticket.NotSent, "1 IS STILL OPEN, and its orders were cancelled: ABC.", closing(1, ticket.SweepBare, false, "stopped by you", false)),
			[]string{"1 ABC NSE MIS STILL OPEN, and its orders were cancelled: stopped by you. Press 3 to see the position."},
			[]string{"STOP"},
		},
		{
			"it may be without its stop", ranCloses(ticket.Unknown, "1 MAY BE OPEN WITHOUT ITS STOP: NIFTY29DEC2624500PE.", closing(2, ticket.SweepUnknown, true, "the books do not show it", false)),
			[]string{"1 NIFTY29DEC2624500PE NFO NRML UNKNOWN, it may be open without its stop: the books do not show it. Press 3 to see the position."},
			nil,
		},
		{
			"unknown", ranCloses(ticket.Unknown, "1 UNKNOWN: ABC.", closing(1, ticket.SweepUnknown, false, "the books do not show it", false)),
			[]string{"1 ABC NSE MIS UNKNOWN: the books do not show it."},
			[]string{"STOP", "stop"},
		},
		{
			"it kept its stop", ranCloses(ticket.NotSent, "1 not closed: NIFTY29DEC2624500PE.", closing(2, ticket.SweepKept, true, "its order could not be cancelled", false)),
			[]string{"NOT DONE", "1 NIFTY29DEC2624500PE NFO NRML not closed, and it kept its stop: its order could not be cancelled."},
			nil,
		},
		{
			"it was not closed", ranCloses(ticket.NotSent, "1 not closed: NIFTY29DEC2624500PE.", closing(2, ticket.SweepKept, false, "its order could not be cancelled", false)),
			[]string{"1 NIFTY29DEC2624500PE NFO NRML not closed: its order could not be cancelled."},
			[]string{"kept"},
		},
		{"the rest of the ends", ranCloses(ticket.Partly, "1 STILL OPEN: NIFTY29DEC2624500CE.",
			closing(0, ticket.SweepStillOpen, false, "the broker rejected its close", true), closing(1, ticket.SweepQueued, false, "", false),
			closing(2, ticket.SweepLook, false, "1 order on it is still open and can open a new position", false), closing(0, ticket.SweepBefore, false, "", false),
			closing(1, ticket.SweepNotSent, false, "stopped by you", false)), []string{
			"1 NIFTY29DEC2624500CE NFO NRML STILL OPEN: the broker rejected its close.",
			"2 ABC NSE MIS not closed, it waits for approval in OpenAlgo.",
			"3 NIFTY29DEC2624500PE NFO NRML closed: 1 order on it is still open and can open a new position.",
			"5 ABC NSE MIS not sent: stopped by you.", "4 was closed before",
		}, []string{"PLACED"}},
		{
			"in the other mode", ranCloses(ticket.WrongMode, "1 answered in SANDBOX mode, not in LIVE mode: ABC.", closing(1, ticket.SweepWrongMode, false, "its close was placed in SANDBOX mode", false)),
			[]string{"WRONG MODE", "1 ABC NSE MIS WRONG MODE: its close was placed in SANDBOX mode."},
			nil,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, width := range []int{116, 76, 40} {
				f := sampleFrame(width, 40, false)
				f.Tickets.Reports = []ticket.Report{test.report}
				h := newHand(t, &reportsPanel{}, f)
				wants(t, words(h.view()), test.wants...)
				lacks(t, words(h.view()), test.lacks...)
			}
		})
	}

	// Every one of them is named, however many they are.
	f := sampleFrame(116, 80, false)
	f.Tickets.Reports = []ticket.Report{ranCloses(ticket.NotSent, "", bare...)}
	h := newHand(t, &reportsPanel{}, f)
	for i, l := range bare {
		wants(t, words(h.view()), fmt.Sprintf("%d %s NFO NRML OPEN WITHOUT ITS STOP", i+1, l.Position.Symbol))
	}

	f = sampleFrame(116, 40, false)
	f.Private, f.Tickets.Reports = true, []ticket.Report{leftBare()}
	h = newHand(t, &reportsPanel{}, f)
	wants(t, words(h.view()), "1 IS OPEN WITHOUT ITS STOP: NIFTY29DEC2624500PE.", "3 NIFTY29DEC2624500PE NFO NRML OPEN WITHOUT ITS STOP", "1, 2 closed")
	lacks(t, h.view(), "margin", "130", "65")
}

// A position without its stop is told first, as an alarm.
func TestReportOfCloseAllIsLoud(t *testing.T) {
	mixed := leftBare()
	mixed.Lines[0] = closing(0, ticket.SweepUnknown, false, "the books do not show it", false)
	f := sampleFrame(116, 40, false)
	theme := themed(ThemeStandard, true, true)
	f.Theme, f.Tickets.Reports = &theme, []ticket.Report{mixed}
	h := newHand(t, &reportsPanel{}, f)
	alarm := strings.Split(f.Theme.Alarm.Render("x"), "x")[0]
	var loud []string
	for line := range strings.SplitSeq(h.panel.View(h.drawing()), "\n") {
		if strings.Contains(line, alarm) {
			loud = append(loud, words(ansi.Strip(line)))
		}
	}
	if len(loud) != 4 || !strings.HasPrefix(loud[0], "PARTLY DONE") || !strings.HasPrefix(loud[1], "3 NIFTY29DEC2624500PE") || !strings.HasPrefix(loud[3], "1 NIFTY29DEC2624500CE") {
		t.Errorf("these are alarms: %q\n%s", loud, h.view())
	}
}

func TestNoticesOfCloseAll(t *testing.T) {
	inRig(t, 200, 40, func(f *Frame) {
		quiet(f)
		f.Tickets.Reports = []ticket.Report{closingNow()}
	}, func(r *rig) {
		want := func(level ticket.Level, text string) {
			t.Helper()
			list := r.m.notices(r.m.drawn())
			if len(list) == 0 || list[0].text != text || list[0].level != level {
				t.Errorf("the notices are %+v, want %q", list, text)
			}
		}
		run := func(reports ...ticket.Report) {
			r.tickets(func(s *ticket.Snapshot) { s.Reports = reports })
		}
		want(ticket.LevelNote, "WORKING  LIVE close all 3 positions: 1 closed. Now at 2 of 3. Press 4 to see it.")
		// What counts is not cut off in a small window, and nothing comes before it.
		alarm := "LIVE 1 IS OPEN WITHOUT ITS STOP: NIFTY29DEC2624500PE. 2 closed. PARTLY DONE  close all 3 positions. Press 4 to see it."
		run(unsure(ticket.Unknown), leftBare())
		want(ticket.LevelMustAccept, alarm)
		r.wait(time.Minute)
		want(ticket.LevelMustAccept, alarm)
		if list := r.m.notices(r.m.drawn()); len(list) != 2 {
			t.Errorf("the notices are %+v", list)
		}
		r.tap("esc")
		if list := r.m.notices(r.m.drawn()); len(list) != 1 || strings.Contains(list[0].text, "STOP") {
			t.Errorf("after esc the notices are %+v", list)
		}
		maybe := ranCloses(ticket.Unknown, "1 MAY BE OPEN WITHOUT ITS STOP: NIFTY29DEC2624500PE.", closing(2, ticket.SweepUnknown, true, "", false))
		maybe.ID = 9
		run(maybe)
		want(ticket.LevelMustAccept, "LIVE 1 MAY BE OPEN WITHOUT ITS STOP: NIFTY29DEC2624500PE. UNKNOWN  close all 1 positions. Press 4 to see it.")
		done := ranCloses(ticket.Accepted, "It is closed.", closing(0, ticket.SweepClosed, false, "", false))
		done.ID = 10
		run(done)
		want(ticket.LevelNote, "DONE  LIVE close all 1 positions: It is closed.")
		r.wait(goodNewsFor)
		if list := r.m.notices(r.m.drawn()); len(list) != 0 {
			t.Errorf("good news stay: %+v", list)
		}
	})
	// Putting away that it is working does not put away an alarm that comes while it goes on.
	inRig(t, 200, 40, func(f *Frame) {
		quiet(f)
		f.Tickets.Reports = []ticket.Report{closingNow()}
	}, func(r *rig) {
		loud := func(text string) {
			t.Helper()
			if list := r.m.notices(r.m.drawn()); len(list) != 1 || list[0].level != ticket.LevelMustAccept || !strings.HasPrefix(list[0].text, text) {
				t.Errorf("the notices are %+v, want %q", list, text)
			}
			r.tap("esc")
			if list := r.m.notices(r.m.drawn()); len(list) != 0 {
				t.Errorf("after esc the notices are %+v", list)
			}
		}
		r.tap("esc")
		one := closingNow()
		one.Lines[0], one.Text = closing(0, ticket.SweepBare, true, "", false), "1 IS OPEN WITHOUT ITS STOP: NIFTY29DEC2624500CE. Now at 2 of 3."
		r.tickets(func(s *ticket.Snapshot) { s.Reports = []ticket.Report{one} })
		loud("LIVE 1 IS OPEN WITHOUT ITS STOP")
		two := one
		two.Lines, two.Text = slices.Clone(one.Lines), "2 ARE OPEN WITHOUT THEIR STOPS: NIFTY29DEC2624500CE, ABC. Now at 3 of 3."
		two.Lines[1] = closing(1, ticket.SweepBare, true, "", false)
		r.tickets(func(s *ticket.Snapshot) { s.Reports = []ticket.Report{two} })
		loud("LIVE 2 ARE OPEN WITHOUT THEIR STOPS")
	})
	// The first position lost its stop and was closed after all. When the next one loses its stop
	// too, one is without a stop again, and that is another one.
	inRig(t, 200, 40, func(f *Frame) {
		quiet(f)
		f.Tickets.Reports = []ticket.Report{closingNow()}
	}, func(r *rig) {
		r.tap("esc")
		for i, step := range []struct {
			ends []ticket.SweepEnd
			stop int // which one has lost it
			loud bool
		}{
			{[]ticket.SweepEnd{ticket.SweepSending, ticket.SweepWaiting}, 0, true},
			{[]ticket.SweepEnd{ticket.SweepUnanswered, ticket.SweepWaiting}, 0, false}, // put away already
			{[]ticket.SweepEnd{ticket.SweepClosed, ticket.SweepSending}, -1, false},
			{[]ticket.SweepEnd{ticket.SweepClosed, ticket.SweepUnanswered}, 1, true},
		} {
			now := closingNow()
			for n, end := range step.ends {
				now.Lines[n] = closing(n, end, n == step.stop, "", false)
			}
			r.tickets(func(s *ticket.Snapshot) { s.Reports = []ticket.Report{now} })
			list := r.m.notices(r.m.drawn())
			if loud := len(list) == 1 && list[0].level == ticket.LevelMustAccept; loud != step.loud {
				t.Errorf("step %d: the notices are %+v", i+1, list)
			}
			r.tap("esc")
		}
	})
	inRig(t, 80, 24, func(f *Frame) {
		quiet(f)
		f.Tickets.Reports = []ticket.Report{leftBare()}
	}, func(r *rig) { r.has("LIVE 1 IS OPEN WITHOUT ITS STOP: NIFTY29DEC2624500PE") })
}

func TestLeavingDuringCloseAll(t *testing.T) {
	inRig(t, 120, 40, func(f *Frame) {
		quiet(f)
		f.Tickets.Reports = []ticket.Report{closingNow()}
	}, func(r *rig) {
		if r.tap("q"); r.quit || r.open() != dialogAsk {
			t.Fatal("it quits without a word about the positions")
		}
		r.has("Close all is still running: 1 of 3 positions is done, and 1", "will not be closed. Quit now?")
		r.tickets(func(s *ticket.Snapshot) { s.Reports = []ticket.Report{leftBare()} })
		r.has("Close all is over now.", "Quit now?")
		r.tickets(func(s *ticket.Snapshot) { s.Reports = []ticket.Report{closingNow()} })
		if r.tap("esc", "K"); r.left() != nil || !strings.Contains(r.said(), "close all is still running") {
			t.Errorf("K says %q", r.said())
		}
	})
}

// Nothing else remembers a position without its stop, so the terminal takes it along to the
// scalper and back.
func TestCloseAllIsRememberedAfterTheScalper(t *testing.T) {
	inRig(t, 200, 40, func(f *Frame) {
		quiet(f)
		f.Tickets.Reports = []ticket.Report{leftBare()}
	}, func(r *rig) {
		r.tap("K", "enter")
		if r.left() == nil {
			t.Fatalf("not left:\n%s", r.screen())
		}
		r.host.frame.Tickets = &ticket.Snapshot{}
		r.back("q")
		r.wait(2 * time.Second)
		if list := r.m.notices(r.m.drawn()); len(list) != 1 || list[0].level != ticket.LevelMustAccept || !strings.HasPrefix(list[0].text, "Earlier: LIVE 1 IS OPEN WITHOUT ITS STOP") {
			t.Errorf("the notices are %+v", list)
		}
	})
}

// Neither the review nor the report has a figure of the account while they are hidden.
func TestCloseAllInPrivate(t *testing.T) {
	order := orderRow("secret-order", "11:29:10", sampleCall, trade.Sell, trade.OrderOpen)
	order.Quantity, order.Filled, order.StatusText, order.Reason = secretAmount, secretNull, "secret status", "secret reason"
	held := trade.Position{Ref: sampleCall, Product: market.ProductNRML, Quantity: secretNull, AveragePrice: secretAmount, PnL: secretNull}
	line := func(end ticket.SweepEnd, reason string, private bool) ticket.SweepLine {
		return ticket.SweepLine{Position: held, End: end, Stop: true, Reason: reason, Private: private}
	}
	running := ranCloses(ticket.Sending, "secret text", line(ticket.SweepClosed, "", false), line(ticket.SweepSending, "", false), line(ticket.SweepWaiting, "", false))
	over := ranCloses(ticket.Partly, "secret text", line(ticket.SweepBare, "secret answer", true), line(ticket.SweepStillOpen, "secret answer", true), line(ticket.SweepUnknown, "", false))
	for _, report := range []ticket.Report{running, over} {
		inRig(t, 120, 40, func(f *Frame) {
			quiet(f)
			f.Prefs.Private = true
			f.Tickets.Reports = []ticket.Report{report}
			f.Tickets.Review.Request = ticket.CloseAll{Positions: []ticket.SweepPosition{{Position: held, Orders: []trade.OrderRow{order}}, {Position: held, Stays: "the market is closed"}}}
			f.Desk.Positions, f.Desk.Trades = desk.Positions{}, desk.Trades{}
		}, func(r *rig) {
			nothing := func(where string) {
				t.Helper()
				if shown := r.secretsShown(); len(shown) > 0 {
					t.Errorf("%s shows %q:\n%s", where, shown, r.screen())
				}
			}
			nothing("the notice")
			r.do(func() { r.m.Show(PanelReports) })
			r.wait(time.Second)
			r.has("close all 3 positions", sampleCall.Symbol)
			nothing("the report")
			r.do(func() { r.m.Review(ticket.CloseAll{}) })
			r.wait(time.Second)
			r.has("Close 1 of 2 positions at the market?", "the market is closed")
			nothing("the review")
			r.tap("esc", "q")
			nothing("the question")
		})
	}
}

func TestCloseAllGolden(t *testing.T) {
	review := func(name string, private bool) {
		goldens(t, name, PanelReview, func(_ Panel, f Frame) Frame {
			f.Private = private
			f.Tickets.Review = &ticket.Review{
				ID: 4, Mode: trade.ModeLive, State: ticket.Ready, ChangedAt: f.Now.Add(-time.Minute),
				Request: ticket.CloseAll{Positions: append(openPositions()[1:], staying("the market is closed"))},
				Warnings: []ticket.Warning{{Kind: ticket.WarnGap, Level: ticket.LevelWarning, Text: "1 position has open orders of its own. They are cancelled first, so for a few seconds it has no stop. " +
					"If its close then fails, it stays open without one."}},
			}
			if private {
				f = redacted(f)
			}
			return f
		})
	}
	review("review-close-all", false)
	review("review-close-all-private", true)
	reports := func(name string, private bool, r ticket.Report) {
		goldens(t, "reports-close-all-"+name, PanelReports, func(_ Panel, f Frame) Frame {
			f.Tickets.Reports, f.Private = []ticket.Report{r}, private
			if private {
				f = redacted(f)
			}
			return f
		})
	}
	reports("running", false, closingNow())
	reports("bare", false, leftBare())
	reports("private", true, leftBare())
	reports("done", false, ranCloses(ticket.Accepted, "All 2 are closed.", closing(0, ticket.SweepClosed, false, "", false), closing(1, ticket.SweepClosed, false, "", false)))
}

// closeAll opens the review of the live account, reads it and presses Enter.
func (l *live) closeAll(question string) {
	l.t.Helper()
	l.closeAllWhile(question, func() {})
}

// closeAllWhile does something directly before Enter.
func (l *live) closeAllWhile(question string, before func()) {
	l.t.Helper()
	l.do(func() { l.m.Show(PanelPositions) })
	l.wait(longSilence)
	l.tap("C")
	l.wait(3 * time.Second)
	l.has(question)
	for range 6 {
		l.tap("pgdown")
	}
	if n := len(l.server.Requests("/placesmartorder")) + len(l.server.Requests("/cancelorder")); n != 0 {
		l.t.Fatalf("%d requests before Enter", n)
	}
	l.wait(longSilence)
	before()
	l.send(keyMsg("enter"))
}

// The whole way, from the key to the report, on a server.
func TestCloseAllOnAServer(t *testing.T) {
	onServer(t, 120, 40, func(l *live) {
		l.server.TradeElsewhere(trade.ModeLive, fakeoa.Put, market.ProductNRML, trade.Sell, "65")
		l.resting(0)
		l.closeAll("Close ALL 2 positions at the market?")
		l.wait(30 * time.Second)
		l.held(fakeoa.Call, market.ProductNRML, "0")
		l.held(fakeoa.Put, market.ProductNRML, "0")
		if cancelled, open := l.cancelled(); cancelled != 1 || open != 0 {
			t.Errorf("%d orders are cancelled and %d open", cancelled, open)
		}
		if closes := l.server.Requests("/placesmartorder"); len(closes) != 2 || closes[0].Body["symbol"] != fakeoa.Put.Symbol || closes[1].Body["symbol"] != fakeoa.Call.Symbol {
			t.Errorf("the closes are %+v", closes)
		}
		l.do(func() { l.m.Show(PanelReports) })
		l.wait(time.Second)
		l.has("LIVE  close all 2 positions", "DONE  All 2 are closed.")
	})
}

// OpenAlgo is out of reach right after it has taken the cancel of the stop. The desk does not
// know its mode after some seconds, and the position is closed all the same.
func TestCloseAllDuringAnOutageOnAServer(t *testing.T) {
	for i := range 14 {
		outage := []time.Duration{3 * time.Second, 5 * time.Second, 7 * time.Second, 9 * time.Second, 12 * time.Second, 15 * time.Second, 20 * time.Second}[i/2]
		wrong, name := func(b *fakeoa.Behavior, on bool) { b.Unreachable = on }, "no connection"
		if i%2 == 1 {
			wrong, name = func(b *fakeoa.Behavior, on bool) { b.Hangs = on }, "no answer"
		}
		t.Run(fmt.Sprintf("%s for %s", name, outage), func(t *testing.T) {
			onServer(t, 120, 40, func(l *live) {
				l.resting(0)
				l.server.Behave(func(b *fakeoa.Behavior) { b.CancelDelay = 500 * time.Millisecond })
				l.closeAll("Close the ONE open position at the market?")
				for range 100 {
					if len(l.server.Requests("/cancelorder")) > 0 {
						break
					}
					l.wait(20 * time.Millisecond)
				}
				l.server.Behave(func(b *fakeoa.Behavior) { wrong(b, true) })
				l.wait(outage)
				l.server.Behave(func(b *fakeoa.Behavior) { wrong(b, false) })
				back := time.Now()
				l.wait(time.Minute)
				if closes := l.server.Requests("/placesmartorder"); len(closes) == 1 && closes[0].At.Sub(back) > 8*time.Second {
					t.Errorf("the close left %s after OpenAlgo was back", closes[0].At.Sub(back))
				}
				l.held(fakeoa.Call, market.ProductNRML, "0")
				if cancels, closes := len(l.server.Requests("/cancelorder")), len(l.server.Requests("/placesmartorder")); cancels != 1 || closes != 1 {
					t.Errorf("%d cancels and %d closes", cancels, closes)
				}
			})
		})
	}
}

// A part of the stop has filled, and the position book takes longer than one look at it waits.
// Nothing but that book says what is left, so its late answer has to count.
func TestCloseAllWithASlowPositionBookOnAServer(t *testing.T) {
	for _, takes := range []time.Duration{3 * time.Second, 5500 * time.Millisecond, 6 * time.Second, 7 * time.Second, 8 * time.Second} {
		t.Run(fmt.Sprint(takes), func(t *testing.T) {
			onServer(t, 120, 40, func(l *live) {
				l.resting(0)
				l.closeAllWhile("Close the ONE open position at the market?", func() {
					orders := l.server.Orders(trade.ModeLive)
					l.server.FillPart(trade.ModeLive, orders[len(orders)-1].ID, "65")
					l.server.Inject("/positionbook", slices.Repeat([]fakeoa.Fault{fakeoa.Slow(takes)}, 200)...)
				})
				l.wait(40 * time.Second)
				l.held(fakeoa.Call, market.ProductNRML, "0")
				if closes := len(l.server.Requests("/placesmartorder")); closes != 1 {
					t.Errorf("%d closes", closes)
				}
			})
		})
	}
}

// OpenAlgo starts again in the other mode while the close gets no connection. That close was
// for a position of the first mode and must never reach the other account.
func TestCloseAllDoesNotCloseInTheOtherModeAfterAnOutage(t *testing.T) {
	for _, outage := range []time.Duration{time.Second, 2 * time.Second, 3 * time.Second, 5 * time.Second} {
		for moment := time.Duration(0); moment < time.Second; moment += 100 * time.Millisecond {
			t.Run(fmt.Sprintf("%s after %s", outage, moment), func(t *testing.T) {
				onServer(t, 120, 40, func(l *live) {
					l.resting(0)
					l.server.Inject("/cancelorder", fakeoa.Slow(200*time.Millisecond))
					l.closeAllWhile("Close the ONE open position at the market?", func() {
						l.server.Inject("/orderbook", slices.Repeat([]fakeoa.Fault{fakeoa.Slow(300 * time.Millisecond)}, 60)...)
					})
					for range 200 {
						if len(l.server.Requests("/cancelorder")) > 0 {
							break
						}
						l.wait(10 * time.Millisecond)
					}
					l.wait(moment)
					l.server.Behave(func(b *fakeoa.Behavior) { b.Unreachable = true })
					l.wait(outage / 2)
					l.server.SetMode(trade.ModeSandbox)
					l.server.TradeElsewhere(trade.ModeSandbox, fakeoa.Call, market.ProductNRML, trade.Buy, "130")
					l.wait(outage / 2)
					l.server.Behave(func(b *fakeoa.Behavior) { b.Unreachable = false })
					l.wait(time.Minute)
					if got := l.server.Position(trade.ModeSandbox, fakeoa.Call, market.ProductNRML).Quantity; !got.Equal(dec("130")) {
						t.Errorf("the other account holds %s", got)
					}
				})
			})
		}
	}
}

// OpenAlgo goes away between the cancel and the close, and stays away for a while. The alarm is
// there from the first attempt on, and goes when the position is closed after all.
func TestTheAlarmWhileTheCloseGetsNoConnection(t *testing.T) {
	onServer(t, 80, 24, func(l *live) {
		l.resting(0)
		l.server.Inject("/cancelorder", fakeoa.Slow(200*time.Millisecond))
		l.closeAllWhile("Close the ONE open position at the market?", func() {
			l.server.Inject("/orderbook", slices.Repeat([]fakeoa.Fault{fakeoa.Slow(300 * time.Millisecond)}, 60)...)
		})
		for range 200 {
			if len(l.server.Requests("/cancelorder")) > 0 {
				break
			}
			l.wait(10 * time.Millisecond)
		}
		l.wait(400 * time.Millisecond)
		l.server.Behave(func(b *fakeoa.Behavior) { b.Unreachable = true })
		l.wait(3 * time.Second)
		l.has("LIVE 1 IS OPEN WITHOUT ITS STOP: " + fakeoa.Call.Symbol)
		l.do(func() { l.m.Show(PanelReports) })
		l.wait(time.Second)
		l.has("NFO  NRML  OPEN WITHOUT ITS STOP: OpenAlgo", "tried again every second")
		l.server.Behave(func(b *fakeoa.Behavior) { b.Unreachable = false })
		l.wait(20 * time.Second)
		l.held(fakeoa.Call, market.ProductNRML, "0")
		if strings.Contains(l.screen(), "WITHOUT ITS STOP") {
			t.Errorf("the alarm stays:\n%s", l.screen())
		}
	})
}

// The broker takes the cancel and refuses the close, and the trader cannot overlook it.
func TestAPositionWithoutItsStopOnAServer(t *testing.T) {
	onServer(t, 80, 24, func(l *live) {
		l.resting(0)
		l.server.Plan(fakeoa.Plan{Reject: "no margin"})
		l.closeAll("Close the ONE open position at the market?")
		l.wait(30 * time.Second)
		l.held(fakeoa.Call, market.ProductNRML, "130")
		l.has("LIVE 1 IS OPEN WITHOUT ITS STOP: " + fakeoa.Call.Symbol)
		l.do(func() { l.m.Show(PanelReports) })
		l.wait(time.Second)
		l.has("NFO  NRML  OPEN WITHOUT ITS STOP: the broker", "rejected its close: no margin. Press 3 to see the position.")
	})
}

// Quitting finishes the position that has begun, so that it is not left without its stop,
// and begins no other.
func TestQuittingDuringCloseAllOnAServer(t *testing.T) {
	onServer(t, 120, 40, func(l *live) {
		l.server.TradeElsewhere(trade.ModeLive, fakeoa.Stock, market.ProductMIS, trade.Buy, "5")
		l.resting(0)
		l.server.TradeElsewhere(trade.ModeLive, fakeoa.Put, market.ProductNRML, trade.Buy, "65")
		stop := trade.NewOrder{Ref: fakeoa.Stock, Product: market.ProductMIS, Side: trade.Sell, PriceType: trade.PriceStopMarket, Quantity: dec("5"), Trigger: dec("1400"), Mode: trade.ModeLive}
		l.server.Plan(fakeoa.NeverFilled())
		other := trade.New(trade.Config{BaseURL: l.server.BaseURL(), APIKey: fakeoa.Key, Strategy: "other", Dial: l.server.Dial})
		if sent := other.Place(l.t.Context(), stop); sent.Outcome != trade.OutcomeAccepted {
			t.Fatalf("not placed: %+v", sent)
		}
		l.wait(6 * time.Second)
		l.server.Behave(func(b *fakeoa.Behavior) { b.CancelDelay = 3 * time.Second })
		l.closeAll("Close ALL 3 positions at the market?")
		for range 100 { // until the stop of the second one is on its way out
			if len(l.server.Requests("/cancelorder")) > 0 {
				break
			}
			l.wait(100 * time.Millisecond)
		}
		l.tap("q")
		l.has("Close all is still running", "Quit now?")
		if l.tap("y"); !l.quit {
			t.Fatal("y does not quit")
		}
		tickets := l.m.cfg.Tickets
		l.stop()
		if cancels, closes := len(l.server.Requests("/cancelorder")), len(l.server.Requests("/placesmartorder")); cancels != 1 || closes != 2 {
			t.Errorf("%d cancels and %d closes were sent", cancels, closes)
		}
		r := tickets.Snapshot().Reports[0]
		if r.State != ticket.Partly || r.Text != "1 not sent: the program ended. 2 closed." {
			t.Errorf("the last word about it is %q", r.Text)
		}
		open := slices.DeleteFunc(l.server.Orders(trade.ModeLive), func(o fakeoa.Order) bool { return o.Status.Ended() })
		if len(open) != 1 {
			t.Errorf("the one that was not begun has lost its stop: %+v", open)
		}
		l.start(120, 40)
		l.wait(time.Minute)
		if cancels, closes := len(l.server.Requests("/cancelorder")), len(l.server.Requests("/placesmartorder")); cancels != 1 || closes != 2 {
			t.Errorf("the next start goes on: %d cancels and %d closes", cancels, closes)
		}
	})
}
