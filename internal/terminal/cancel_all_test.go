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

// restingOrders are an entry that was filled in part, one on a stock, and the stop of a
// position.
func restingOrders() []trade.OrderRow {
	entry := orderRow("7001", "11:29:10", sampleCall, trade.Buy, trade.OrderOpen)
	entry.Filled = null("65")
	share := orderRow("7002", "11:20:00", sampleStock, trade.Buy, trade.OrderOpen)
	share.Product, share.Quantity, share.Price, share.Filled = market.ProductCNC, dec("40"), dec("1490"), null("0")
	stop := orderRow("7003", "11:10:00", samplePut, trade.Sell, trade.OrderOpen)
	stop.PriceType, stop.Price, stop.Trigger, stop.Filled = trade.PriceStopMarket, dec("0"), dec("75"), null("0")
	return []trade.OrderRow{entry, share, stop}
}

// manyOrders are more than one screen of a review can show.
func manyOrders(n int) (rows []trade.OrderRow) {
	for i := range n {
		ref := market.Ref{Exchange: "NFO", Symbol: fmt.Sprintf("NIFTY29DEC26%dCE", 20000+50*i)}
		rows = append(rows, orderRow(fmt.Sprint(8000+i), "11:29:10", ref, trade.Sell, trade.OrderOpen))
	}
	return rows
}

// ranAll is the report of a cancel all. Its orders end as lines say.
func ranAll(state ticket.ReportState, text string, lines ...ticket.SweepLine) ticket.Report {
	r := ticket.Report{
		ID: 8, Line: fmt.Sprintf("cancel all %d open orders", len(lines)), Mode: trade.ModeLive, State: state, Text: text, Lines: lines,
		Result: trade.OrderResult{SentAt: sampleTime.Add(-time.Minute)},
	}
	var all ticket.CancelAll
	for _, l := range lines {
		all.Orders = append(all.Orders, l.Order)
	}
	r.Request = all
	return r
}

func ended(o trade.OrderRow, end ticket.SweepEnd, reason string, private bool) ticket.SweepLine {
	return ticket.SweepLine{Order: o, End: end, Reason: reason, Private: private}
}

// halfway is a cancel all of 5 orders that is at the third one.
func halfway() ticket.Report {
	rows := append(restingOrders(), manyOrders(2)...)
	return ranAll(ticket.Sending, "2 cancelled. Now at 3 of 5.",
		ended(rows[0], ticket.SweepCancelled, "65 of 130 was filled before", true), ended(rows[1], ticket.SweepCancelled, "", false),
		ended(rows[2], ticket.SweepSending, "", false), ended(rows[3], ticket.SweepWaiting, "", false), ended(rows[4], ticket.SweepWaiting, "", false))
}

// inPart is one that needs the trader.
func inPart() ticket.Report {
	rows := append(restingOrders(), manyOrders(4)...)
	r := ranAll(ticket.Partly, "1 STILL OPEN: NIFTY29DEC2624500PE. 1 FILLED before it was cancelled: NIFTY29DEC2620000CE. 2 not sent: stopped by you. 3 cancelled. 1 of them was filled in part before.",
		ended(rows[0], ticket.SweepCancelled, "65 of 130 was filled before", true), ended(rows[1], ticket.SweepCancelled, "", false),
		ended(rows[2], ticket.SweepStillOpen, "the market is busy at 130", true), ended(rows[3], ticket.SweepFilled, "", false),
		ended(rows[4], ticket.SweepNotSent, "stopped by you", false), ended(rows[5], ticket.SweepNotSent, "stopped by you", false),
		ended(rows[6], ticket.SweepCancelled, "", false))
	return r
}

// words are the words of a drawing with one space between them, so that no test depends on
// where a line is broken.
func words(text string) string { return strings.Join(strings.Fields(text), " ") }

func TestTheKeyThatCancelsAll(t *testing.T) {
	done := orderRow("1", "11:29:10", sampleCall, trade.Buy, trade.OrderComplete)
	open := orderRow("2", "11:29:10", sampleCall, trade.Buy, trade.OrderOpen)
	leaving := open
	leaving.Status = trade.ParseOrderStatus("cancel pending")
	for _, test := range []struct {
		name string
		rows []trade.OrderRow
		read desk.Read
		why  string
	}{
		{"open orders", []trade.OrderRow{done, open}, desk.Read{At: sampleTime}, ""},
		{"one that is only being cancelled", []trade.OrderRow{leaving}, desk.Read{At: sampleTime}, ""},
		{"a book that is old", []trade.OrderRow{open}, desk.Read{At: sampleTime, Problem: "no answer"}, ""},
		{"nothing open", []trade.OrderRow{done}, desk.Read{At: sampleTime}, "there are no open orders"},
		{"no orders", nil, desk.Read{At: sampleTime}, "there are no open orders"},
		{"no order book yet", nil, desk.Read{}, "the order book was not read yet"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := sampleFrame(118, 12, false)
			f.Desk.Orders = desk.Orders{Read: test.read, Mode: trade.ModeLive, Rows: test.rows}
			h := newHand(t, &ordersPanel{}, f)
			reviewed, tickets, why := h.requests("X")
			if why != test.why || len(tickets) != 0 {
				t.Errorf("X says %q and opens %v, want %q", why, tickets, test.why)
			}
			if test.why != "" {
				return
			}
			if len(reviewed) != 1 {
				t.Fatalf("X starts %d reviews", len(reviewed))
			}
			if all, ok := reviewed[0].(ticket.CancelAll); !ok || len(all.Orders) != 0 {
				t.Errorf("X starts the review of %+v: its list comes from the order book and not from this pane", reviewed[0])
			}
		})
	}
}

// The keys below a pane are for what is done every day.
func TestCancelAllIsNotOfferedBelowThePane(t *testing.T) {
	for id, key := range map[PanelID]string{PanelOrders: "X", PanelPositions: "C", PanelReports: "x"} {
		for _, a := range panelOf(t, id).Actions() {
			if slices.Contains(a.Keys, key) && a.Short != "" {
				t.Errorf("%s: %s is offered as %q", id, key, a.Short)
			}
		}
	}
}

func TestReviewOfCancelAll(t *testing.T) {
	rows := restingOrders()
	gone := slices.Clone(rows)
	gone[1].Status = trade.OrderComplete
	for _, test := range []struct {
		name         string
		request      ticket.CancelAll
		edit         func(*ticket.Review)
		wants, lacks []string
	}{
		{"three", ticket.CancelAll{Orders: rows}, nil, []string{
			"LIVE real orders with real money", "Cancel ALL 3 open orders?",
			"1 BUY 130 NIFTY29DEC2624500CE LIMIT at 99.50 NFO NRML filled so far 65",
			"2 BUY 40 ABC LIMIT at 1,490.00 NSE CNC filled so far 0",
			"3 SELL 130 NIFTY29DEC2624500PE SL-M, at the trigger 75.00 it becomes a MARKET order NFO NRML",
			"enter cancel 3 orders, LIVE",
		}, []string{"Margin", "Charges", "now 101.50"}},
		{"one", ticket.CancelAll{Orders: rows[:1]}, nil, []string{"Cancel the ONE open order?", "enter cancel the order, LIVE"}, []string{"ALL"}},
		{"more than fit", ticket.CancelAll{Orders: rows, More: 13}, nil, []string{"Cancel 3 of 16 open orders?", "enter cancel 3 orders, LIVE"}, []string{"ALL"}},
		{"one has ended", ticket.CancelAll{Orders: gone}, nil, []string{
			"Cancel ALL 2 open orders?", "2 BUY 40 ABC it has ended: complete. Nothing is sent for it.", "3 SELL", "enter cancel 2 orders, LIVE",
		}, []string{"1,490.00"}},
		{"before the book is there", ticket.CancelAll{}, func(r *ticket.Review) { r.State = ticket.Checking }, []string{
			"Cancel ALL open orders?", "The order book is being read.",
		}, []string{"enter cancel", "the order is still"}},
		{"nothing is open", ticket.CancelAll{}, func(r *ticket.Review) {
			r.State, r.Problems = ticket.Blocked, []ticket.Problem{{Text: "there is no open order"}}
		}, []string{"THIS CANNOT BE SENT", "there is no open order"}, []string{"being read", "enter cancel"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, width := range []int{74, 60} {
				h := newHand(t, &reviewPanel{}, reviewing(width, 30, test.request, test.edit))
				wants(t, words(h.view()), test.wants...)
				lacks(t, words(h.view()), test.lacks...)
				if strings.Contains(h.view(), "…") {
					t.Errorf("something is cut at %d cells:\n%s", width, h.view())
				}
			}
		})
	}
}

// The heavy reads of a wide chain stay away while cancels leave, and nobody compares the
// orders that go with a price.
func TestReviewOfCancelAllNeedsNoPrices(t *testing.T) {
	f := reviewing(74, 20, ticket.CancelAll{Orders: restingOrders()}, nil)
	needs := (&reviewPanel{}).Needs(f)
	if len(needs.Prices) != 0 || len(needs.Details) != 3 || !needs.Closely {
		t.Errorf("it needs %+v", needs)
	}
}

func TestReviewOfCancelAllInPrivate(t *testing.T) {
	f := reviewing(74, 30, ticket.CancelAll{Orders: restingOrders()}, nil)
	f.Private = true
	h := newHand(t, &reviewPanel{}, f)
	wants(t, words(h.view()), "Cancel ALL 3 open orders?", "NIFTY29DEC2624500CE", "ABC", "SELL", "enter cancel 3 orders, LIVE")
	lacks(t, h.view(), "130", "40", "65", "7001")
}

// A long list is read before anything is sent.
func TestReviewOfCancelAllIsReadToItsEnd(t *testing.T) {
	h := newHand(t, &reviewPanel{}, reviewing(74, 20, ticket.CancelAll{Orders: manyOrders(50)}, nil))
	seen, pages := map[int]bool{}, 0
	for ; pages < 60; pages++ {
		for i := range 50 {
			if strings.Contains(h.view(), fmt.Sprintf("NIFTY29DEC26%dCE", 20000+50*i)) {
				seen[i] = true
			}
		}
		if why := h.press("enter"); why == "" {
			break
		} else if !strings.Contains(why, "scroll down") {
			t.Fatalf("enter: %q", why)
		}
		h.keys("pgdown")
	}
	if len(seen) != 50 {
		t.Errorf("Enter works after %d of 50 orders", len(seen))
	}
	if pages < 5 || pages > 15 {
		t.Errorf("it takes %d pages", pages)
	}
	if calls := h.called(); !slices.Contains(calls, confirmCall+" 3") {
		t.Errorf("enter calls %q", calls)
	}
}

// What the trader does all day is x and Enter. With the shift key or caps lock that must
// not cancel everything.
func TestCancelAllIsNotSentByHabit(t *testing.T) {
	start := func(f *Frame) {
		busy(f)
		f.Tickets.Reports = nil
	}
	reviewed := func(r *rig) {
		t.Helper()
		if r.open() != PanelReview || r.called("tickets.review {Orders:[] More:0}") != 1 {
			t.Fatalf("open %q, calls %q", r.open(), r.host.calls)
		}
		r.tickets(func(s *ticket.Snapshot) {
			s.Review = &ticket.Review{ID: 1, Request: ticket.CancelAll{Orders: restingOrders()}, Mode: trade.ModeLive, State: ticket.Ready, ChangedAt: time.Now()}
		})
		r.wait(300 * time.Millisecond)
	}
	capsLock := tea.KeyPressMsg{Code: 'x', Text: "X", Mod: tea.ModCapsLock}
	shift := tea.KeyPressMsg{Code: 'x', ShiftedCode: 'X', Text: "X", Mod: tea.ModShift}
	for name, key := range map[string]tea.KeyPressMsg{"a plain terminal": keyMsg("X"), "caps lock": capsLock, "shift": shift} {
		t.Run(name, func(t *testing.T) {
			inRig(t, 120, 40, start, func(r *rig) {
				r.do(func() { r.m.Show(PanelOrders) })
				r.wait(longSilence)
				r.send(key)
				reviewed(r) // it is 1.3 seconds old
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
	inRig(t, 120, 40, start, func(r *rig) {
		r.do(func() { r.m.Show(PanelOrders) })
		r.wait(longSilence)
		r.tap("X")
		reviewed(r)
		for range 100 { // Enter is held down from before the 1.5 seconds until long after
			r.send(tea.KeyPressMsg{Code: tea.KeyEnter})
			r.wait(40 * time.Millisecond)
		}
		if r.called(confirmCall) != 0 {
			t.Error("a key that is held down sends")
		}
		r.wait(longSilence)
		r.send(tea.PasteStartMsg{})
		r.send(tea.PasteMsg{Content: "\r\n\r"})
		r.send(tea.PasteEndMsg{})
		if r.wait(time.Second); r.called(confirmCall) != 0 {
			t.Error("a pasted text sends")
		}
	})
}

func TestReportOfCancelAll(t *testing.T) {
	rows := manyOrders(12)
	twelve := func(end ticket.SweepEnd, reason string) (lines []ticket.SweepLine) {
		for _, o := range rows {
			lines = append(lines, ended(o, end, reason, false))
		}
		return lines
	}
	for _, test := range []struct {
		name         string
		report       ticket.Report
		wants, lacks []string
	}{
		{"while it sends", halfway(), []string{
			"LIVE cancel all 5 open orders WORKING 2 cancelled. Now at 3 of 5. Press x to send nothing more of it.",
			"3 NIFTY29DEC2624500PE NFO NRML cancelling, no answer yet",
			"4, 5 not begun", "1 NIFTY29DEC2624500CE NFO NRML cancelled: 65 of 130 was filled before", "2 cancelled",
		}, []string{"SENDING"}},
		{
			"while the order book is read", ranAll(ticket.Looking, "1 cancelled. 1 being checked in the order book.",
				ended(rows[0], ticket.SweepCancelled, "", false), ended(rows[1], ticket.SweepChecking, "", false)),
			[]string{"CHECKING 1 cancelled.", "2 NIFTY29DEC2620050CE NFO NRML looked up in the order book"},
			[]string{"Press x", "UNKNOWN"},
		},
		{
			"done", ranAll(ticket.Accepted, "All 12 are cancelled.", twelve(ticket.SweepCancelled, "")...),
			[]string{"DONE All 12 are cancelled."},
			[]string{"ACCEPTED", "Press x", "1-12"},
		},
		{"done in part", inPart(), []string{
			"PARTLY DONE 1 STILL OPEN: NIFTY29DEC2624500PE.",
			"3 NIFTY29DEC2624500PE NFO NRML STILL OPEN: the market is busy at 130. Order 7003.",
			"4 NIFTY29DEC2620000CE NFO NRML FILLED before it was cancelled",
			"5 NIFTY29DEC2620050CE, 6 NIFTY29DEC2620100CE not sent: stopped by you",
			"2, 7 cancelled",
		}, []string{"PARTLY PLACED", "Press x"}},
		{"nothing done", ranAll(ticket.NotSent, "12 not sent: Orders need an approval.", twelve(ticket.SweepNotSent, "Orders need an approval")...), []string{
			"NOT DONE 12 not sent", "8 NIFTY29DEC2620350CE and 4 more not sent: Orders need an approval",
		}, []string{"NOT PLACED", "20400CE"}},
		{"unknown", ranAll(ticket.Unknown, "1 UNKNOWN: NIFTY29DEC2620000CE.", ended(rows[0], ticket.SweepUnknown, "the order book could not be read. Look at the order book of your broker", false)), []string{
			"UNKNOWN 1 UNKNOWN: NIFTY29DEC2620000CE.", "1 NIFTY29DEC2620000CE NFO NRML UNKNOWN: the order book could not be read. Look at the order book of your broker. Order 8000.",
		}, []string{"failed"}},
		{
			"most went well", ranAll(ticket.Partly, "1 not sent: stopped by you. 12 cancelled.", append(twelve(ticket.SweepCancelled, ""), ended(rows[0], ticket.SweepNotSent, "stopped by you", false))...),
			[]string{"13 NIFTY29DEC2620000CE NFO NRML not sent: stopped by you.", "1-12 cancelled"},
			nil,
		},
		{"in the other mode", ranAll(ticket.WrongMode, "1 cancelled in SANDBOX: NIFTY29DEC2620000CE.", ended(rows[0], ticket.SweepWrongMode, "the cancel was taken in SANDBOX", false)), []string{
			"WRONG MODE 1 cancelled in SANDBOX", "1 NIFTY29DEC2620000CE NFO NRML WRONG MODE: the cancel was taken in SANDBOX",
		}, []string{"placed"}},
		{"one had ended before", ranAll(ticket.Accepted, "1 cancelled. 1 had ended before.", ended(rows[0], ticket.SweepCancelled, "", false), ended(rows[1], ticket.SweepBefore, "", false)), []string{
			"DONE 1 cancelled. 1 had ended before.", "1 cancelled 2 had ended before",
		}, nil},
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

	f := sampleFrame(116, 40, false)
	f.Private, f.Tickets.Reports = true, []ticket.Report{inPart()}
	h := newHand(t, &reportsPanel{}, f)
	wants(t, words(h.view()), "PARTLY DONE 1 STILL OPEN: NIFTY29DEC2624500PE.", "3 NIFTY29DEC2624500PE NFO NRML STILL OPEN", "2, 7 cancelled")
	lacks(t, h.view(), "busy", "130", "65", "7003")
}

// What needs the trader comes before what went well, and looks so.
func TestReportOfCancelAllIsLoud(t *testing.T) {
	f := sampleFrame(116, 40, false)
	theme := themed(ThemeStandard, true, true)
	f.Theme, f.Tickets.Reports = &theme, []ticket.Report{inPart()}
	h := newHand(t, &reportsPanel{}, f)
	warn := strings.Split(f.Theme.Warn.Render("x"), "x")[0]
	last := false
	for _, line := range strings.Split(h.panel.View(h.drawing()), "\n") {
		text := words(ansi.Strip(line))
		if loud := strings.Contains(line, warn); loud != (strings.Contains(text, "STILL OPEN") || strings.Contains(text, "FILLED") || strings.Contains(text, "not sent") ||
			strings.Contains(text, "was filled") || strings.Contains(text, "filled in part")) && text != "" && !strings.Contains(text, "cancel all") {
			t.Errorf("loud %t: %q", loud, text)
		}
		if text == "2, 7 cancelled" {
			last = true
		} else if last && text != "" {
			t.Errorf("%q comes after what went well", text)
		}
	}
	if !last {
		t.Errorf("what went well is not told:\n%s", h.view())
	}
}

func TestTheKeyThatStopsTheRest(t *testing.T) {
	other := ticket.Report{ID: 3, Request: ticket.Place{Order: trade.NewOrder{Ref: sampleCall}}, Line: "BUY 1", Mode: trade.ModeLive, State: ticket.Sending}
	stopped := inPart()
	for _, test := range []struct {
		name    string
		reports []ticket.Report
		why     string
	}{
		{"while it sends", []ticket.Report{halfway(), other}, ""},
		{"when it is over", []ticket.Report{stopped, halfway()}, "nothing of it is still to be sent"},
		{"on another request", []ticket.Report{other, halfway()}, "nothing of it is still to be sent"},
		{"on nothing", nil, "choose a report first"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := sampleFrame(100, 30, false)
			f.Tickets.Reports = test.reports
			h := newHand(t, &reportsPanel{}, f)
			why := h.press("x")
			calls := h.called()
			if why != test.why {
				t.Errorf("x says %q, want %q", why, test.why)
			}
			if want := []string{"tickets.halt 8"}; test.why == "" && !slices.Equal(calls, want) || test.why != "" && len(calls) != 0 {
				t.Errorf("x calls %q", calls)
			}
		})
	}
	f := sampleFrame(100, 30, false)
	f.Tickets.Reports = []ticket.Report{halfway()}
	if why := newHand(t, &reportsPanel{}, f).press("d"); why == "" {
		t.Error("a cancel all that is running is dismissed")
	}
}

// There is one notice for all of it, which changes in place.
func TestNoticesOfCancelAll(t *testing.T) {
	next := halfway()
	next.Text = "3 cancelled. Now at 4 of 5."
	inRig(t, 200, 40, func(f *Frame) {
		quiet(f)
		f.Tickets.Reports = []ticket.Report{halfway()}
	}, func(r *rig) {
		want := func(level ticket.Level, text string) {
			t.Helper()
			list := r.m.notices(r.m.drawn())
			if len(list) != 1 || list[0].text != text || list[0].level != level {
				t.Errorf("the notices are %+v, want %q", list, text)
			}
		}
		run := func(report ticket.Report) {
			r.tickets(func(s *ticket.Snapshot) { s.Reports = []ticket.Report{report} })
		}
		want(ticket.LevelNote, "WORKING  LIVE cancel all 5 open orders: 2 cancelled. Now at 3 of 5. Press 4 to see it.")
		run(next)
		want(ticket.LevelNote, "WORKING  LIVE cancel all 5 open orders: 3 cancelled. Now at 4 of 5. Press 4 to see it.")
		run(inPart())
		want(ticket.LevelWarning, "PARTLY DONE  LIVE cancel all 7 open orders: "+inPart().Text+" Press 4 to see it.")
		r.wait(time.Minute)
		want(ticket.LevelWarning, "PARTLY DONE  LIVE cancel all 7 open orders: "+inPart().Text+" Press 4 to see it.")
		done := ranAll(ticket.Accepted, "All 2 are cancelled.", ended(restingOrders()[0], ticket.SweepCancelled, "", false), ended(restingOrders()[1], ticket.SweepCancelled, "", false))
		done.ID = 9
		run(done)
		want(ticket.LevelNote, "DONE  LIVE cancel all 2 open orders: All 2 are cancelled.")
		r.wait(goodNewsFor)
		if list := r.m.notices(r.m.drawn()); len(list) != 0 {
			t.Errorf("good news stay: %+v", list)
		}

		r.host.frame.Prefs.Private = true
		run(inPart())
		if text := strings.Join(r.noticeTexts(), "\n"); !strings.Contains(text, "PARTLY DONE  LIVE cancel all 7 open orders: 1 STILL OPEN: NIFTY29DEC2624500PE.") || strings.Contains(text, "busy") {
			t.Errorf("in private it says %q", text)
		}
	})
}

func TestLeavingDuringCancelAll(t *testing.T) {
	inRig(t, 120, 40, func(f *Frame) {
		quiet(f)
		f.Tickets.Reports = []ticket.Report{halfway()}
	}, func(r *rig) {
		if r.tap("q"); r.quit || r.open() != dialogAsk {
			t.Fatal("it quits without a word about the orders")
		}
		r.has("Cancel all is still running: 2 of 5 orders are done, and 2", "will not be sent. Quit now?")
		r.hasNot("not known yet")
		checking := halfway()
		checking.State = ticket.Looking
		checking.Lines = checking.Lines[:3]
		r.tickets(func(s *ticket.Snapshot) { s.Reports = []ticket.Report{checking} })
		r.has("Cancel all is still running: 2 of 3 orders are done, and the", "last answers are on their way. Quit now?")
		r.tickets(func(s *ticket.Snapshot) { s.Reports = []ticket.Report{inPart()} })
		r.has("Cancel all is over now.", "Quit now?")
		if r.tap("y"); !r.quit {
			t.Error("y does not quit")
		}
	})
	inRig(t, 120, 40, func(f *Frame) {
		quiet(f)
		f.Tickets.Reports = []ticket.Report{unsure(ticket.Looking), halfway()}
	}, func(r *rig) {
		r.tap("q")
		r.has("Cancel all is still running: 2 of 5 orders are done", "what became of:", "130 NIFTY29DEC2624500CE in LIVE. This")
		r.hasNot("cancel all 5 open")
	})
}

// Nothing else remembers how one ended, so the terminal takes it along to the scalper and
// back. Its pane does not have it any more then.
func TestCancelAllIsRememberedAfterTheScalper(t *testing.T) {
	unknown := ranAll(ticket.Unknown, "1 UNKNOWN: NIFTY29DEC2624500PE.", ended(restingOrders()[2], ticket.SweepUnknown, "the order book could not be read", false))
	for name, report := range map[string]ticket.Report{"in part": inPart(), "unknown": unknown} {
		t.Run(name, func(t *testing.T) {
			inRig(t, 200, 40, func(f *Frame) {
				quiet(f)
				f.Tickets.Reports = []ticket.Report{report}
			}, func(r *rig) {
				r.tap("K", "enter")
				if r.left() == nil {
					t.Fatalf("not left:\n%s", r.screen())
				}
				r.host.frame.Tickets = &ticket.Snapshot{}
				r.back("q")
				r.wait(2 * time.Second)
				texts := r.noticeTexts()
				if len(texts) != 1 || !strings.HasPrefix(texts[0], "Earlier: ") || !strings.Contains(texts[0], "cancel all") || strings.Contains(texts[0], "Press 4") {
					t.Errorf("the notices are %q", texts)
				}
			})
		})
	}
}

// Neither the review nor the report has a figure of the account while they are hidden.
func TestCancelAllInPrivate(t *testing.T) {
	order := orderRow("secret-order", "11:29:10", sampleCall, trade.Buy, trade.OrderOpen)
	order.Quantity, order.Filled, order.StatusText, order.Reason = secretAmount, secretNull, "secret status", "secret reason"
	gone := order
	gone.Status = trade.OrderComplete
	running := ranAll(ticket.Sending, "secret text", ended(order, ticket.SweepCancelled, "secret part", true), ended(order, ticket.SweepSending, "", false), ended(order, ticket.SweepWaiting, "", false))
	over := ranAll(ticket.Partly, "secret text", ended(order, ticket.SweepStillOpen, "secret answer", true), ended(order, ticket.SweepNotSent, "secret answer", true), ended(gone, ticket.SweepFilled, "", false))
	for _, report := range []ticket.Report{running, over} {
		inRig(t, 120, 40, func(f *Frame) {
			quiet(f)
			f.Prefs.Private = true
			f.Tickets.Reports = []ticket.Report{report}
			f.Tickets.Review.Request = ticket.CancelAll{Orders: []trade.OrderRow{order, gone}}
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
			r.has("cancel all 3 open orders", sampleCall.Symbol)
			nothing("the report")
			r.do(func() { r.m.Review(ticket.CancelAll{}) })
			r.wait(time.Second)
			r.has("Cancel the ONE open order?", "it has ended: complete.")
			nothing("the review")
			r.tap("esc", "q")
			nothing("the question")
		})
	}
}

func TestCancelAllGolden(t *testing.T) {
	goldens(t, "review-cancel-all", PanelReview, func(_ Panel, f Frame) Frame {
		f.Tickets.Review = &ticket.Review{ID: 4, Request: ticket.CancelAll{Orders: restingOrders()}, Mode: trade.ModeLive, State: ticket.Ready, ChangedAt: f.Now.Add(-time.Minute), Warnings: []ticket.Warning{
			{Kind: ticket.WarnStopsGo, Level: ticket.LevelMustAccept, Text: "Order 3 is the stop of an open position: NIFTY29DEC2624500PE. That position has no stop then.", Accepted: true},
			{Kind: ticket.WarnStanding, Level: ticket.LevelNote, Text: "2 standing orders stay."},
		}}
		return f
	})
	reports := func(name string, private bool, list ...ticket.Report) {
		goldens(t, "reports-"+name, PanelReports, func(_ Panel, f Frame) Frame {
			f.Tickets.Reports, f.Private = list, private
			if private {
				f = redacted(f)
			}
			return f
		})
	}
	reports("cancel-all-running", false, halfway())
	reports("cancel-all-partly", false, inPart())
	reports("cancel-all-private", true, inPart())
	reports("cancel-all-done", false, ranAll(ticket.Accepted, "All 2 are cancelled.", ended(restingOrders()[0], ticket.SweepCancelled, "", false), ended(restingOrders()[1], ticket.SweepCancelled, "", false)))
}

// resting places orders from another program that rest at the broker: some for a share each,
// and then the stop of the position that the account has.
func (l *live) resting(shares int) {
	l.t.Helper()
	other := trade.New(trade.Config{BaseURL: l.server.BaseURL(), APIKey: fakeoa.Key, Strategy: "other", Dial: l.server.Dial})
	order := trade.NewOrder{Ref: fakeoa.Stock, Product: market.ProductCNC, Side: trade.Buy, PriceType: trade.PriceLimit, Quantity: dec("1"), Price: dec("1490"), Mode: trade.ModeLive}
	stop := trade.NewOrder{Ref: fakeoa.Call, Product: market.ProductNRML, Side: trade.Sell, PriceType: trade.PriceStopMarket, Quantity: dec("130"), Trigger: dec("80"), Mode: trade.ModeLive}
	for _, o := range append(slices.Repeat([]trade.NewOrder{order}, shares), stop) {
		l.server.Plan(fakeoa.NeverFilled())
		if sent := other.Place(l.t.Context(), o); sent.Outcome != trade.OutcomeAccepted {
			l.t.Fatalf("not placed: %+v", sent)
		}
	}
	l.wait(6 * time.Second)
}

// cancelled counts the orders of the account that were cancelled, and those still open.
func (l *live) cancelled() (cancelled, open int) {
	for _, o := range l.server.Orders(trade.ModeLive) {
		switch {
		case o.Status == trade.OrderCancelled:
			cancelled++
		case !o.Status.Ended():
			open++
		}
	}
	return cancelled, open
}

// The whole way, from the key to the report, on a server.
func TestCancelAllOnAServer(t *testing.T) {
	onServer(t, 120, 40, func(l *live) {
		l.resting(3)
		l.tap("4", "X")
		l.has("Cancel ALL 4 open orders?")
		l.wait(3 * time.Second)
		if l.tap("enter"); l.open() != PanelReview {
			t.Fatal("it is sent although the position loses its stop and nobody accepted that")
		}
		for range 4 {
			l.tap("pgdown")
		}
		l.has("is the stop of an open position", "press y to accept")
		l.tap("y")
		if cancelled, _ := l.cancelled(); cancelled != 0 || len(l.server.Requests("/cancelorder")) != 0 {
			t.Fatal("something was cancelled before Enter")
		}
		l.confirm("enter cancel 4 orders")
		l.wait(5 * time.Second)
		if cancelled, open := l.cancelled(); cancelled != 4 || open != 0 {
			t.Errorf("%d are cancelled and %d open", cancelled, open)
		}
		if one, all := len(l.server.Requests("/cancelorder")), len(l.server.Requests("/cancelallorder")); one != 4 || all != 0 {
			t.Errorf("%d requests to cancel one and %d to cancel all", one, all)
		}
		if said := l.said(); !strings.Contains(said, "DONE  LIVE cancel all 4 open orders: All 4 are cancelled.") {
			t.Errorf("at the end it says %q", said)
		}
		l.has("LIVE  cancel all 4 open orders", "DONE  All 4 are cancelled.")
		l.held(fakeoa.Call, market.ProductNRML, "130")
	})
}

// x stops the rest, and nothing that has left is told as not sent.
func TestStoppingCancelAllOnAServer(t *testing.T) {
	onServer(t, 120, 40, func(l *live) {
		l.resting(9)
		l.tap("4", "X")
		l.wait(3 * time.Second)
		for range 8 {
			l.tap("pgdown")
		}
		l.tap("y")
		l.wait(longSilence)
		l.server.Behave(func(b *fakeoa.Behavior) { b.CancelDelay = 500 * time.Millisecond })
		for range 10 {
			l.server.Inject("/cancelorder", fakeoa.Fault{Delay: time.Second})
		}
		l.send(keyMsg("enter"))
		l.wait(2500 * time.Millisecond)
		l.has("WORKING", "Press x to", "send nothing more of it.")
		if l.tap("K"); l.left() != nil || !strings.Contains(l.said(), "cancel all") {
			t.Errorf("the scalper opens meanwhile: %q", l.said())
		}
		if l.tap("M"); l.open() == PanelSwitch {
			l.has("on its way")
			l.tap("esc")
		}
		l.do(func() { l.m.Show(PanelReports) })
		l.tap("home", "x")
		sent := len(l.server.Requests("/cancelorder"))
		l.wait(15 * time.Second)
		if n := len(l.server.Requests("/cancelorder")); n > sent+1 || n >= 10 || n == 0 {
			t.Errorf("%d were sent when x was pressed and %d at the end", sent, n)
		}
		cancelled, open := l.cancelled()
		if cancelled+open != 10 || open == 0 || cancelled != len(l.server.Requests("/cancelorder")) {
			t.Errorf("%d are cancelled and %d open", cancelled, open)
		}
		l.has("PARTLY DONE", fmt.Sprintf("%d not sent: stopped by you.", open), fmt.Sprintf("%d cancelled.", cancelled))
		if why := l.said(); !strings.Contains(why, "PARTLY DONE") {
			t.Errorf("it says %q", why)
		}
	})
}

// Quitting sends nothing more, and waits for what has left. The next start knows nothing
// that would go on.
func TestQuittingDuringCancelAllOnAServer(t *testing.T) {
	onServer(t, 120, 40, func(l *live) {
		l.resting(9)
		l.tap("4", "X")
		l.wait(3 * time.Second)
		for range 8 {
			l.tap("pgdown")
		}
		l.tap("y")
		l.wait(longSilence)
		for range 10 {
			l.server.Inject("/cancelorder", fakeoa.Fault{Delay: time.Second})
		}
		l.send(keyMsg("enter"))
		l.wait(2 * time.Second)
		l.tap("q")
		l.has("Cancel all is still running", "Quit now?")
		if l.tap("y"); !l.quit {
			t.Fatal("y does not quit")
		}
		tickets := l.m.cfg.Tickets
		l.stop()
		sent := len(l.server.Requests("/cancelorder"))
		cancelled, open := l.cancelled()
		if sent == 0 || cancelled != sent || open != 10-sent {
			t.Errorf("%d were sent, %d are cancelled and %d are open", sent, cancelled, open)
		}
		r := tickets.Snapshot().Reports[0]
		if r.State != ticket.Partly || r.Text != fmt.Sprintf("%d not sent: the program ended. %d cancelled.", open, cancelled) {
			t.Errorf("the last word about it is %q", r.Text)
		}
		l.start(120, 40)
		l.wait(time.Minute)
		if n := len(l.server.Requests("/cancelorder")); n != sent {
			t.Errorf("the next start has cancelled %d more", n-sent)
		}
		if n := len(l.m.cfg.Tickets.Snapshot().Reports); n != 0 {
			t.Errorf("the next start has %d reports about what was certain", n)
		}
	})
}
