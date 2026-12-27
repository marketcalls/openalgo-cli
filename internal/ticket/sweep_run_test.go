package ticket

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

func TestCancelAllSendsOneRequestForEachOrder(t *testing.T) {
	for _, mode := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		t.Run(string(mode), func(t *testing.T) {
			onBench(t, options{mode: mode}, func(b *bench) {
				ids := b.rest(5)
				id := b.readyAll()
				order := b.listed()
				if err := b.tickets.Confirm(id); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if r := b.report(id); r.State != Sending || r.Line != "cancel all 5 open orders" || len(r.Lines) != 5 || len(b.tickets.Snapshot().Reports) != 1 {
					t.Errorf("at first the report is %+v", r)
				}
				if !b.tickets.Snapshot().Waiting() {
					t.Error("nothing is waited for")
				}
				r := b.over(id, 20*time.Second)
				if r.State != Accepted || r.Text != "All 5 are cancelled." || r.Mode != mode {
					t.Errorf("at the end it is %+v", r)
				}
				if got := b.cancels(); !slices.Equal(got, order) || !slices.Equal(sorted(got), sorted(ids)) {
					t.Errorf("cancelled were %v, want %v", got, order)
				}
				var last time.Time
				for _, request := range b.server.Requests("/cancelorder") {
					if gap := request.At.Sub(last); gap < cancelGap {
						t.Errorf("a request came %s after the one before", gap)
					}
					last = request.At
				}
				b.requests("/cancelallorder", 0)
				if len(b.tickets.Snapshot().Reports) != 1 || len(b.journal.list()) != 0 {
					t.Errorf("reports %+v, journal %+v", b.tickets.Snapshot().Reports, b.journal.list())
				}
				b.wait(LookFor)
				b.requests("/cancelorder", 5)
			})
		})
	}
}

// The order book decides what became of an order, whatever the answer was.
func TestCancelAllGoesByTheOrderBook(t *testing.T) {
	for name, tt := range map[string]struct {
		setUp func(b *bench, ids []string) // directly before Enter
		end   SweepEnd
		text  string
		state ReportState
		sent  int // of two orders
	}{
		"it works": {func(*bench, []string) {}, SweepCancelled, "", Accepted, 2},
		"it takes a while": {func(b *bench, _ []string) {
			b.server.Behave(func(h *fakeoa.Behavior) { h.CancelDelay = 4 * time.Second })
		}, SweepCancelled, "", Accepted, 2},
		"the cancel is ignored": {func(b *bench, _ []string) {
			b.server.Behave(func(h *fakeoa.Behavior) { h.IgnoreCancels = true })
		}, SweepStillOpen, "OpenAlgo accepted the cancel, and it may still arrive. Look at the order", NotSent, 2},
		"it fills after the cancel": {func(b *bench, ids []string) {
			b.server.Behave(func(h *fakeoa.Behavior) { h.CancelDelay = 4 * time.Second })
			time.AfterFunc(2*time.Second, func() {
				for _, id := range ids {
					b.fills(id)
				}
			})
		}, SweepFilled, "", NotSent, 2},
		"the reply is lost": {func(b *bench, _ []string) {
			b.server.Inject("/cancelorder", fakeoa.LostReply(), fakeoa.LostReply())
		}, SweepCancelled, "", Accepted, 2},
		"the request is lost": {func(b *bench, _ []string) {
			b.server.Inject("/cancelorder", fakeoa.LostRequest(), fakeoa.LostRequest())
		}, SweepStillOpen, "it is not known whether the cancel arrived", NotSent, 2},
		"it is refused": {func(b *bench, _ []string) {
			b.server.Inject("/cancelorder", fakeoa.RateLimited(), fakeoa.RateLimited())
		}, SweepStillOpen, "Rate limit exceeded", NotSent, 2},
		"the order book cannot be read any more": {func(b *bench, _ []string) {
			b.server.Refuse("/orderbook", 500, "no")
		}, SweepUnknown, "the order book could not be read", Unknown, 2},
		"the order book cannot be read since the answer": {func(b *bench, _ []string) {
			b.server.Behave(func(h *fakeoa.Behavior) { h.IgnoreCancels = true })
			b.server.Inject("/cancelorder", fakeoa.Slow(6*time.Second), fakeoa.Slow(6*time.Second))
			time.AfterFunc(5*time.Second, func() { b.server.Refuse("/orderbook", 500, "no") })
		}, SweepUnknown, "the order book could not be read", Unknown, 2},
		"the order book cannot be read some time after the answer": {func(b *bench, _ []string) {
			b.server.Behave(func(h *fakeoa.Behavior) { h.CancelDelay = 3 * time.Second })
			time.AfterFunc(2*time.Second, func() { b.server.Refuse("/orderbook", 500, "no") })
		}, SweepUnknown, "the order book could not be read again after the cancel", Unknown, 2},
		"the order book is empty from now on": {func(b *bench, _ []string) {
			b.server.Behave(func(h *fakeoa.Behavior) { h.Shapes.BlankOrders = true })
		}, SweepUnknown, "the order book does not list it any more", Unknown, 2},
		"it was filled before its turn": {func(b *bench, ids []string) {
			for _, id := range ids {
				b.fills(id)
			}
		}, SweepFilled, "", NotSent, 1},
	} {
		t.Run(name, func(t *testing.T) {
			onBench(t, options{}, func(b *bench) {
				ids := b.rest(2)
				id := b.readyAll()
				tt.setUp(b, ids)
				if err := b.tickets.Confirm(id); err != nil {
					t.Fatal(err)
				}
				r := b.over(id, 75*time.Second)
				if r.State != tt.state {
					t.Errorf("the state is %d, want %d: %+v", r.State, tt.state, r)
				}
				for _, l := range r.Lines {
					if l.End != tt.end || !strings.Contains(l.Reason, tt.text) || (tt.text == "") != (l.Reason == "") {
						t.Errorf("got %+v", l)
					}
				}
				b.requests("/cancelorder", tt.sent)
				b.wait(LookFor)
				b.requests("/cancelorder", tt.sent)
				if r.State == Accepted && slices.ContainsFunc(ids, b.working) {
					t.Error("an order still works")
				}
			})
		})
	}
}

// An order that the newest order book shows as ended needs no request.
func TestCancelAllSkipsWhatHasEnded(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.rest(4)
		id := b.readyAll()
		order := b.listed()
		b.server.Inject("/cancelorder", fakeoa.Slow(answerWait+time.Second))
		if err := b.tickets.Confirm(id); err != nil {
			t.Fatal(err)
		}
		b.fills(order[2])
		b.server.Expire(trade.ModeLive, order[3])
		r := b.over(id, 30*time.Second)
		if got := b.cancels(); !slices.Equal(got, order[:2]) {
			t.Errorf("cancelled were %v, want %v", got, order[:2])
		}
		if got := ends(r); got[order[2]] != SweepFilled || got[order[3]] != SweepCancelled && got[order[3]] != SweepBefore || r.State != Partly {
			t.Errorf("got %+v", r)
		}
		if !strings.Contains(r.Text, "1 FILLED before it was cancelled: ABC") {
			t.Errorf("got %q", r.Text)
		}
	})
}

// One cancel for an order is on its way already.
func TestCancelAllBesideACancelForOneOrder(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.rest(3)
		id := b.readyAll()
		order := b.listed()
		row, _ := orderNow(b.desk.Snapshot(), order[1])
		b.server.Inject("/cancelorder", fakeoa.Fault{}, fakeoa.Slow(5*time.Second))
		if err := b.tickets.Confirm(id); err != nil {
			t.Fatal(err)
		}
		single := b.tickets.Review(Cancel{row})
		b.wait(200 * time.Millisecond)
		b.tickets.(*engine).mu.Lock()
		b.tickets.(*engine).review.ChangedAt = time.Now().Add(-GuardTime)
		b.tickets.(*engine).mu.Unlock()
		if err := b.tickets.Confirm(single); err != nil {
			t.Fatal(err)
		}
		r := b.over(id, 30*time.Second)
		if r.State != Accepted {
			t.Errorf("got %+v", r)
		}
		if got := b.cancels(); len(got) != 3 || !slices.Equal(sorted(got), sorted(order)) {
			t.Errorf("cancelled were %v, want each of %v once", got, order)
		}
	})
}

func TestCancelAllWhenOpenAlgoRefuses(t *testing.T) {
	t.Run("everything", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			b.rest(6)
			id := b.readyAll()
			order := b.listed()
			b.server.SetSemiAuto(true)
			if err := b.tickets.Confirm(id); err != nil {
				t.Fatal(err)
			}
			r := b.over(id, 30*time.Second)
			if got := b.cancels(); !slices.Equal(got, order[:3]) {
				t.Errorf("cancelled were %v", got)
			}
			if r.State != NotSent {
				t.Errorf("got %+v", r)
			}
			for i, l := range r.Lines {
				want := SweepStillOpen
				if i >= 3 {
					want = SweepNotSent
				}
				if l.End != want || !strings.Contains(l.Reason, "Semi-Auto") || !l.Private {
					t.Errorf("line %d: %+v", i+1, l)
				}
			}
			for i, request := range b.server.Requests("/cancelorder")[1:] {
				if gap := request.At.Sub(b.server.Requests("/cancelorder")[i].At); gap < slowGap {
					t.Errorf("a request came %s after a refused one", gap)
				}
			}
		})
	})
	t.Run("one of them", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			b.rest(4)
			id := b.readyAll()
			order := b.listed()
			b.server.Inject("/cancelorder", fakeoa.Fault{}, fakeoa.RateLimited())
			if err := b.tickets.Confirm(id); err != nil {
				t.Fatal(err)
			}
			r := b.over(id, 30*time.Second)
			if got := b.cancels(); !slices.Equal(got, order) {
				t.Errorf("cancelled were %v, want each once: %v", got, order)
			}
			if r.State != Partly || lineOf(t, r, order[1]).End != SweepStillOpen || r.Text != "1 STILL OPEN: ABC. 3 cancelled." {
				t.Errorf("got %+v", r)
			}
			requests := b.server.Requests("/cancelorder")
			for i, least := range []time.Duration{cancelGap, slowGap, slowGap} {
				if gap := requests[i+1].At.Sub(requests[i].At); gap < least {
					t.Errorf("request %d came %s after the one before", i+2, gap)
				}
			}
		})
	})
}

func TestCancelAllWhenTheModeChanges(t *testing.T) {
	t.Run("between two requests", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			b.rest(6)
			id := b.readyAll()
			b.server.Inject("/cancelorder", fakeoa.Fault{}, fakeoa.Slow(2*time.Second))
			if err := b.tickets.Confirm(id); err != nil {
				t.Fatal(err)
			}
			b.wait(time.Second)
			b.server.SetMode(trade.ModeSandbox)
			r := b.over(id, 60*time.Second)
			sent := len(b.cancels())
			if sent > 3 {
				t.Errorf("%d requests left", sent)
			}
			for i, l := range r.Lines {
				if i >= sent && (l.End != SweepNotSent || l.Reason != "OpenAlgo changed its mode" || l.Private) {
					t.Errorf("line %d: %+v", i+1, l)
				}
			}
			for _, request := range b.server.Requests("/cancelorder") {
				if request.Mode != trade.ModeLive {
					t.Errorf("a cancel arrived in %s mode", request.Mode)
				}
			}
		})
	})
	t.Run("while one is on its way", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			ids := b.rest(3)
			b.server.SetMode(trade.ModeSandbox)
			b.rest(3) // the same numbers may be there too
			b.server.SetMode(trade.ModeLive)
			b.wait(2 * time.Second)
			id := b.readyAll()
			b.server.Inject("/cancelorder", fakeoa.Fault{Hold: 300 * time.Millisecond, Status: 200, Body: `{"status":"success","mode":"analyze","orderid":"` + b.listed()[0] + `"}`, Ignore: true})
			if err := b.tickets.Confirm(id); err != nil {
				t.Fatal(err)
			}
			r := b.over(id, 60*time.Second)
			if r.State != WrongMode || r.Lines[0].End != SweepWrongMode || r.Result.Mode != trade.ModeSandbox || !strings.Contains(r.Text, "SANDBOX") {
				t.Errorf("got %+v", r)
			}
			if r.Lines[2].End != SweepNotSent || len(b.cancels()) != 1 {
				t.Errorf("%d requests for %v, and %+v", len(b.cancels()), ids, r)
			}
		})
	})
}

// Without answers the run waits, and does not pile up requests.
func TestCancelAllWithoutAnswers(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.rest(6)
		id := b.readyAll()
		for range 6 {
			b.server.Inject("/cancelorder", fakeoa.Fault{Hold: 20 * time.Second, Ignore: true, Drop: true})
		}
		if err := b.tickets.Confirm(id); err != nil {
			t.Fatal(err)
		}
		b.wait(2 * time.Second)
		b.requests("/cancelorder", 1)
		b.wait(answerWait)
		b.requests("/cancelorder", 2)
		b.wait(10 * time.Second)
		b.requests("/cancelorder", maxUnanswered)
		b.over(id, 3*time.Minute)
		requests := b.server.Requests("/cancelorder")
		for i := range requests {
			if i >= maxUnanswered && requests[i].At.Sub(requests[i-maxUnanswered].At) < 20*time.Second {
				t.Errorf("request %d left while %d others had no answer", i+1, maxUnanswered)
			}
		}
	})
}

func TestCancelAllDoesNotGoOnForEver(t *testing.T) {
	t.Run("by the clock", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			b.rest(4)
			id := b.readyAll()
			b.server.Inject("/cancelorder", fakeoa.Slow(2*time.Second))
			if err := b.tickets.Confirm(id); err != nil {
				t.Fatal(err)
			}
			b.wait(time.Second)
			// As after the computer has slept: the clock on the wall has gone on.
			e := b.tickets.(*engine)
			e.mu.Lock()
			e.sent[len(e.sent)-1].Result.SentAt = time.Now().Round(0).Add(-sweepFor - time.Second)
			e.mu.Unlock()
			r := b.over(id, 30*time.Second)
			b.requests("/cancelorder", 1)
			if r.Lines[0].End != SweepCancelled || r.Lines[1].End != SweepNotSent || !strings.Contains(r.Lines[1].Reason, "it took too long") {
				t.Errorf("got %+v", r)
			}
		})
	})
	t.Run("when nothing is heard of the mode", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			b.rest(3)
			id := b.readyAll()
			old := time.Now().Add(-ModeTime + 300*time.Millisecond)
			b.desk.show(func(s *desk.Snapshot) { s.Server.ModeAt = old })
			if err := b.tickets.Confirm(id); err != nil {
				t.Fatal(err)
			}
			r := b.over(id, 30*time.Second)
			sent := len(b.cancels())
			if last := r.Lines[2]; sent == 3 || last.End != SweepNotSent || last.Reason != "OpenAlgo does not answer" {
				t.Errorf("%d requests, and %+v", sent, r)
			}
		})
	})
	t.Run("a mode that comes back in time", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			b.rest(3)
			id := b.readyAll()
			began := time.Now()
			b.desk.show(func(s *desk.Snapshot) {
				if time.Since(began) < ModeTime-time.Second {
					s.Server.ModeAt = began.Add(-ModeTime + 100*time.Millisecond)
				}
			})
			if err := b.tickets.Confirm(id); err != nil {
				t.Fatal(err)
			}
			if r := b.over(id, 30*time.Second); r.State != Accepted {
				t.Errorf("got %+v", r)
			}
			b.requests("/cancelorder", 3)
		})
	})
}

// A cancel places nothing, so no disk keeps it back. One that does not answer is waited for
// once, and not again before each order.
func TestCancelAllWithoutTheJournal(t *testing.T) {
	for name, tt := range map[string]struct {
		fail error
		slow time.Duration
		most time.Duration // from Enter to the last request
	}{
		"a full disk": {fail: errors.New("disk full"), most: time.Second},
		"a slow disk": {slow: 1500 * time.Millisecond, most: 2500 * time.Millisecond},
		"a dead disk": {slow: 5 * time.Minute, most: 2500 * time.Millisecond},
	} {
		t.Run(name, func(t *testing.T) {
			onBench(t, options{}, func(b *bench) {
				b.rest(4)
				id := b.readyAll()
				b.journal.breaks(tt.fail)
				b.journal.takes(tt.slow)
				at := time.Now()
				if err := b.tickets.Confirm(id); err != nil {
					t.Fatal(err)
				}
				if r := b.over(id, 30*time.Second); r.State != Accepted {
					t.Errorf("got %+v", r)
				}
				b.requests("/cancelorder", 4)
				if took := b.server.Requests("/cancelorder")[3].At.Sub(at); took > tt.most {
					t.Errorf("the last cancel left %s after Enter", took)
				}
			})
		})
	}
}

func TestHaltSendsNothingMore(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.rest(5)
		id := b.readyAll()
		order := b.listed()
		b.server.Inject("/cancelorder", fakeoa.Fault{}, fakeoa.Slow(2*time.Second))
		if err := b.tickets.Confirm(id); err != nil {
			t.Fatal(err)
		}
		b.wait(time.Second)
		b.tickets.Halt(id + 100) // another number does nothing
		b.tickets.Halt(id)
		b.tickets.Halt(id)
		r := b.over(id, 30*time.Second)
		if got := b.cancels(); !slices.Equal(got, order[:2]) {
			t.Errorf("cancelled were %v", got)
		}
		if r.State != Partly || r.Text != "3 not sent: stopped by you. 2 cancelled." {
			t.Errorf("got %+v", r)
		}
		for i, l := range r.Lines {
			if want := []SweepEnd{SweepCancelled, SweepCancelled, SweepNotSent, SweepNotSent, SweepNotSent}[i]; l.End != want || l.Private {
				t.Errorf("line %d: %+v", i+1, l)
			}
		}
		b.tickets.Halt(id)
		b.wait(time.Minute)
		b.requests("/cancelorder", 2)
	})
}

// The text at the end of the program comes from the last snapshot, so it has to be true
// although nothing goes round any more.
func TestTheEndOfTheProgramStopsACancelAll(t *testing.T) {
	for name, tt := range map[string]struct {
		fault   fakeoa.Fault
		ignore  bool
		least   time.Duration
		most    time.Duration
		state   ReportState
		begun   SweepEnd
		journal int
	}{
		"the answer comes":            {fakeoa.Slow(2 * time.Second), false, time.Second, 8 * time.Second, Partly, SweepCancelled, 0},
		"no answer":                   {fakeoa.Fault{Hold: 20 * time.Second, Ignore: true, Drop: true}, false, 15 * time.Second, 30 * time.Second, NotSent, SweepStillOpen, 1},
		"the order does not end soon": {fakeoa.Slow(2 * time.Second), true, 4 * time.Second, 10 * time.Second, NotSent, SweepStillOpen, 0},
	} {
		t.Run(name, func(t *testing.T) {
			onBench(t, options{}, func(b *bench) {
				b.rest(5)
				id := b.readyAll()
				b.server.Behave(func(h *fakeoa.Behavior) { h.IgnoreCancels = tt.ignore })
				b.server.Inject("/cancelorder", tt.fault)
				if err := b.tickets.Confirm(id); err != nil {
					t.Fatal(err)
				}
				b.wait(time.Second)
				if got := b.journal.list(); len(got) != 2 || !got[0].Sweep || !strings.HasPrefix(got[0].Line, "cancel all 5 open orders: ") || !strings.HasSuffix(got[0].Line, " done, then at ABC on NSE") || got[1].Sweep {
					t.Errorf("in the middle the journal has %+v", got)
				}
				began := time.Now()
				b.stop()
				if took := time.Since(began); took < tt.least || took > tt.most {
					t.Errorf("the end took %s", took)
				}
				b.requests("/cancelorder", 1)
				r := b.report(id)
				if r.State != tt.state || r.Lines[0].End != tt.begun {
					t.Errorf("got %+v", r)
				}
				for _, l := range r.Lines[1:] {
					if l.End != SweepNotSent || l.Reason != "the program ended" {
						t.Errorf("got %+v", l)
					}
				}
				if !strings.Contains(r.Text, "4 not sent: the program ended.") {
					t.Errorf("got %q", r.Text)
				}
				if got := b.journal.list(); len(got) != tt.journal {
					t.Errorf("at the end the journal has %+v", got)
				}
			})
		})
	}
}

// After a crash nothing is continued by itself, and the trader is told.
func TestACancelAllThatTheLastProgramDidNotFinish(t *testing.T) {
	left := []Entry{
		{Mode: trade.ModeLive, SentAt: time.Now().Add(-time.Minute), Line: "cancel all 5 open orders: 2 done, then at ABC on NSE", Sweep: true},
		{Mode: trade.ModeLive, SentAt: time.Now().Add(-time.Minute), Line: "cancel order 7, BUY 1 ABC"},
	}
	onBench(t, options{journal: &memoryJournal{entries: left}}, func(b *bench) {
		b.rest(2)
		b.wait(LookFor)
		reports := b.tickets.Snapshot().Reports
		if len(reports) != 2 {
			t.Fatalf("got %+v", reports)
		}
		r := reports[0] // before the cancel that was sent for it: a stop may be gone
		if r.State != Unknown || r.Line != left[0].Line || r.Lines != nil ||
			!strings.Contains(r.Text, "The program ended before this was over. What came after that was not sent. Look at your orders and positions: a stop may be gone.") {
			t.Errorf("got %+v", r)
		}
		b.requests("/cancelorder", 0)
		if got := b.journal.list(); len(got) != 2 || !slices.ContainsFunc(got, func(e Entry) bool { return e.Sweep && e.Line == left[0].Line }) {
			t.Errorf("the journal has %+v", got)
		}
		b.sendAll() // it does not keep the next one back
		b.tickets.Dismiss(r.ID)
		b.wait(20 * time.Second)
		if got := b.journal.list(); len(got) != 1 || got[0].Sweep {
			t.Errorf("after it was dismissed the journal has %+v", got)
		}
	})
}

func TestReportsOfACancelAll(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.rest(3)
		id := b.readyAll()
		b.server.Inject("/cancelorder", fakeoa.LostRequest())
		if err := b.tickets.Confirm(id); err != nil {
			t.Fatal(err)
		}
		b.wait(500 * time.Millisecond)
		b.tickets.Dismiss(id)
		b.report(id) // it cannot be dismissed while it runs
		r := b.over(id, time.Minute)
		if r.State != Partly || r.Lines[0].End != SweepStillOpen {
			t.Errorf("got %+v", r)
		}
		if got := b.journal.list(); len(got) != 1 || got[0].Sweep || !strings.HasPrefix(got[0].Line, "cancel order "+r.Lines[0].Order.ID) {
			t.Errorf("the journal has %+v", got)
		}
		b.tickets.(*engine).hold(func() {
			if left := b.tickets.(*engine).sent; len(left) != 2 || left[0].State != Unknown {
				t.Errorf("%d requests are kept, the first in the state %d", len(left), left[0].State)
			}
		})
		for range KeepReports - 1 {
			b.send(Place{buying(on(stock, market.ProductMIS, "1"), atMarket)})
		}
		if got := len(b.tickets.Snapshot().Reports); got != KeepReports {
			t.Errorf("%d reports", got)
		}
		b.report(id)
		b.tickets.Dismiss(id)
		b.wait(time.Second)
		if got := b.tickets.Snapshot().Reports; len(got) != KeepReports-1 || slices.ContainsFunc(got, func(r Report) bool { return r.Lines != nil }) {
			t.Errorf("%d reports", len(got))
		}
		if e := b.tickets.(*engine); slices.ContainsFunc(e.sent, func(r *sentRequest) bool { return r.parent != nil }) || len(b.journal.list()) != 0 {
			t.Errorf("something of it is left: %+v", b.journal.list())
		}
	})
}

func TestTheModeIsNotChangedDuringACancelAll(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.rest(2)
		id := b.readyAll()
		b.server.Behave(func(h *fakeoa.Behavior) { h.CancelDelay = 5 * time.Second })
		if err := b.tickets.Confirm(id); err != nil {
			t.Fatal(err)
		}
		for !b.report(id).State.Ended() {
			if err := b.tickets.Snapshot().SwitchRefused(b.desk.Snapshot().Server, time.Now()); !errors.Is(err, ErrSwitchSending) {
				t.Fatalf("in the state %d: %v", b.report(id).State, err)
			}
			b.wait(500 * time.Millisecond)
		}
		if err := b.tickets.Snapshot().SwitchRefused(b.desk.Snapshot().Server, time.Now()); err != nil {
			t.Error(err)
		}
	})
}

// Two reads of the order book can be under way, and the older one can come last.
func TestAnOldOrderBookComesLast(t *testing.T) {
	onBench(t, options{idle: true}, func(b *bench) {
		e := b.tickets.(*engine)
		now := time.Now()
		read := func(ago time.Duration, status trade.OrderStatus) trade.OrderRows {
			row := resting()
			row.Status = status
			return trade.OrderRows{Book: trade.Book{Mode: trade.ModeLive, SentAt: now.Add(-ago), At: now}, Rows: []trade.OrderRow{row}}
		}
		line := &sweepLine{row: resting(), begun: true, request: &sentRequest{Report: Report{State: Accepted}}}
		s := &sweep{lines: []*sweepLine{line}}
		s.parent = &sentRequest{Report: Report{ID: 1, Mode: trade.ModeLive, Request: CancelAll{}}, sweep: s}
		e.sent = []*sentRequest{s.parent}
		e.sawOrders(read(2*time.Second, trade.OrderOpen))
		if !line.stillOpen(time.Now()) {
			t.Error("the order is not seen as open")
		}
		e.sawOrders(read(time.Second, trade.OrderCancelled))
		e.sawOrders(read(3*time.Second, trade.OrderOpen))
		e.sawOrders(read(0, trade.OrderOpen)) // a broker that takes it back
		if line.row.Status != trade.OrderCancelled {
			t.Errorf("got %+v", line)
		}
		e.sawOrders(read(4*time.Second, trade.OrderOpen))
		if got := e.booksOf.orders.SentAt; !got.Equal(now) {
			t.Errorf("the order book is from %s before the newest", now.Sub(got))
		}
	})
}

// brokenCancel fails in the middle of every cancel.
type brokenCancel struct{ trade.Tickets }

func (brokenCancel) Cancel(context.Context, trade.CancelOrder) trade.OrderResult { panic("boom") }

func TestAFaultDuringACancelAll(t *testing.T) {
	t.Run("while it sends", func(t *testing.T) {
		onBench(t, options{wrap: func(t trade.Tickets) trade.Tickets { return brokenCancel{t} }}, func(b *bench) {
			b.rest(2)
			r := b.over(b.sendAll(), time.Minute)
			for _, l := range r.Lines {
				if l.End != SweepStillOpen || !strings.Contains(l.Reason, "it is not known whether the cancel arrived") {
					t.Errorf("got %+v", l)
				}
			}
		})
	})
	t.Run("in the run itself", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			e := b.tickets.(*engine)
			s := &sweep{news: make(chan struct{}, 1), lines: []*sweepLine{{row: resting()}, {row: partly()}}} // it has no life
			s.parent = &sentRequest{Report: Report{ID: 99, Mode: trade.ModeLive, Line: "all", Request: CancelAll{}}, sweep: s}
			s.sum(false)
			e.hold(func() { e.sent = append(e.sent, s.parent) })
			e.runSweep(s)
			r := b.report(99)
			if r.State != NotSent || r.Text != "2 not sent: this program failed." || e.sweeping() {
				t.Errorf("got %+v", r)
			}
			b.requests("/cancelorder", 0)
		})
	})
}

// Whatever happens, every order gets at most one request, none outside the review gets
// one, and what is said to be done is done.
func TestSweepRandom(t *testing.T) {
	for seed := range uint64(150) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) { randomSweep(t, seed) })
	}
}

func randomSweep(t *testing.T, seed uint64) {
	r := rand.New(rand.NewPCG(seed, 3))
	chance := func(percent int) bool { return r.IntN(100) < percent }
	mode := trade.ModeLive
	if chance(20) {
		mode = trade.ModeSandbox
	}
	onBench(t, options{mode: mode}, func(b *bench) {
		if chance(50) {
			b.own(contract, market.ProductNRML, trade.Buy, "130")
		}
		var orders []trade.NewOrder
		for range 1 + r.IntN(9) {
			o := buying(on(stock, market.ProductMIS, "10"), priced(trade.PriceLimit, "1490", "0"))
			if chance(30) {
				o = stopFor("130")
			}
			orders = append(orders, o)
		}
		b.leave(orders...)
		blank := chance(5)
		b.server.Behave(func(h *fakeoa.Behavior) {
			h.IgnoreCancels = chance(10)
			h.CancelDelay = []time.Duration{0, 0, time.Second, 4 * time.Second, 15 * time.Second}[r.IntN(5)]
			h.HideFilled = chance(30)
			h.Shapes.BlankOrders = blank
		})
		var faults []fakeoa.Fault
		for range 12 {
			faults = append(faults, []fakeoa.Fault{
				{},
				{},
				{},
				{},
				fakeoa.LostReply(), fakeoa.LostRequest(), fakeoa.ErrorAfter(), fakeoa.ErrorBefore(), fakeoa.RateLimited(),
				fakeoa.Slow(5 * time.Second), fakeoa.Late(6 * time.Second), fakeoa.Unanswered(),
			}[r.IntN(12)])
		}
		id := b.tickets.Review(CancelAll{})
		b.wait(CostTime + SweepGuardTime + 200*time.Millisecond)
		if blank && mode == trade.ModeLive {
			if len(b.listed()) != 0 {
				t.Errorf("an empty book has %v", b.listed())
			}
			return
		}
		for _, w := range b.review().Warnings {
			b.tickets.Accept(id, w.Kind)
		}
		listed := b.listed()
		b.server.Inject("/cancelorder", faults...)
		if err := b.tickets.Confirm(id); err != nil {
			t.Fatalf("Confirm: %v", err)
		}
		// What else happens meanwhile.
		quit, quitAt := chance(20), time.Duration(r.IntN(6000))*time.Millisecond
		switched := false
		for step := range 40 {
			b.wait(250 * time.Millisecond)
			switch r.IntN(14) {
			case 0:
				b.fills(listed[r.IntN(len(listed))])
			case 1:
				b.server.Expire(mode, listed[r.IntN(len(listed))])
			case 2:
				b.server.FillPart(mode, listed[r.IntN(len(listed))], "5")
			case 3:
				b.rest(1)
			case 4:
				b.server.Inject("/orderbook", emptyOrders(b.server.Mode()))
			case 5:
				b.server.Inject("/orderbook", fakeoa.ErrorBefore())
			case 6:
				if chance(20) {
					b.tickets.Halt(id)
				}
			case 7:
				if chance(20) {
					b.server.SetMode(OtherMode(b.server.Mode()))
					switched = true
				}
			}
			if quit && time.Duration(step)*250*time.Millisecond > quitAt {
				b.stop()
				break
			}
		}
		if quit {
			b.stop()
		}
		got := b.over(id, 4*time.Minute)

		seen := map[string]int{}
		for _, order := range b.cancels() {
			if seen[order]++; seen[order] > 1 {
				t.Errorf("order %s got %d requests", order, seen[order])
			}
			if !slices.Contains(listed, order) {
				t.Errorf("order %s was not in the review", order)
			}
		}
		b.requests("/cancelallorder", 0)
		truth := map[string]trade.Order{}
		for _, o := range b.server.Orders(mode) {
			truth[o.ID] = o.Order
		}
		good := true
		for _, l := range got.Lines {
			now := truth[l.Order.ID]
			good = good && l.End.Good()
			switch l.End {
			case SweepCancelled, SweepBefore:
				if now.Status != trade.OrderCancelled && now.Status != trade.OrderRejected {
					t.Errorf("order %s is %s, and the report says %+v", now.ID, now.StatusText, l)
				}
			case SweepFilled:
				if now.Status != trade.OrderComplete {
					t.Errorf("order %s is %s, and the report says %+v", now.ID, now.StatusText, l)
				}
			case SweepNotSent:
				if seen[now.ID] > 0 && l.Reason == "" {
					t.Errorf("a cancel left, and the report says %+v", l)
				}
			case SweepStillOpen, SweepUnknown:
				if l.Reason == "" {
					t.Errorf("there is no reason: %+v", l)
				}
			case SweepWrongMode:
				if !switched {
					t.Errorf("got %+v", l)
				}
			default:
				t.Errorf("the run is over, and the line is not: %+v", l)
			}
		}
		if good != (got.State == Accepted) {
			t.Errorf("the state is %d for %+v", got.State, got.Lines)
		}
		if got := b.journal.list(); slices.ContainsFunc(got, func(e Entry) bool { return e.Sweep }) {
			t.Errorf("the journal still has the run: %+v", got)
		}
	})
}
