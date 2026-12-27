package ticket

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// A request is written down before it leaves, and taken out once its outcome is
// certain.
func TestJournalHasEveryOpenRequest(t *testing.T) {
	for name, tt := range map[string]struct {
		fault fakeoa.Fault
		later int // how many entries stay
	}{
		"a good answer":     {fakeoa.Slow(time.Second), 0},
		"it is refused":     {fakeoa.RateLimited(), 0},
		"the reply is lost": {fakeoa.LostReply(), 1},
		"it is lost":        {fakeoa.LostRequest(), 1},
	} {
		t.Run(name, func(t *testing.T) {
			var journal *memoryJournal
			var onTheWay []Entry
			look := func(server trade.Tickets) trade.Tickets {
				return watched{server, func() { onTheWay = journal.list() }}
			}
			journal = &memoryJournal{}
			onBench(t, options{journal: journal, wrap: look}, func(b *bench) {
				b.server.Inject("/placeorder", tt.fault)
				b.send(market130())
				b.wait(LookFor + 5*time.Second)
				if len(onTheWay) != 1 || onTheWay[0].Line != "BUY 130 "+contract.Name()+" at market" || onTheWay[0].Mode != trade.ModeLive ||
					len(onTheWay[0].Orders) != 1 || onTheWay[0].Orders[0].Ref != contract {
					t.Errorf("when it left, the journal had %+v", onTheWay)
				}
				if got := journal.list(); len(got) != tt.later {
					t.Errorf("later it has %+v", got)
				}
			})
		})
	}
}

// watched calls a function at the moment an order is sent.
type watched struct {
	trade.Tickets
	sending func()
}

func (w watched) Place(ctx context.Context, order trade.NewOrder) trade.SentResult {
	w.sending()
	return w.Tickets.Place(ctx, order)
}

// breaks makes every write fail from now on, or work again.
func (j *memoryJournal) breaks(err error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.fail = err
}

// takes makes every write from now on last so long.
func (j *memoryJournal) takes(slow time.Duration) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.slow = slow
}

func TestJournalThatCannotBeWritten(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.server.Plan(fakeoa.NeverFilled())
		b.expect(b.send(Place{buying()}), Accepted, time.Second)
		b.wait(time.Second)
		row := b.desk.Snapshot().Orders.Rows[0]
		b.journal.breaks(errors.New("disk full"))
		r := b.expect(b.send(market130()), NotSent, 0)
		if r.Text != "Not placed: it could not be written down on this computer first: disk full." {
			t.Errorf("got %q", r.Text)
		}
		if got := b.tickets.Snapshot().JournalProblem; got != "disk full" {
			t.Errorf("the problem is %q", got)
		}
		b.requests("/placeorder", 1)
		// A cancel makes no order that could be forgotten.
		b.expect(b.send(Cancel{row}), Accepted, time.Second)
		b.requests("/cancelorder", 1)
		b.journal.breaks(nil)
		b.send(Place{buying(on(stock, market.ProductMIS, "1"), atMarket)})
		b.wait(time.Second)
		if got := b.tickets.Snapshot().JournalProblem; got != "" {
			t.Errorf("the problem stays: %q", got)
		}
		b.requests("/placeorder", 2)
		if got := b.journal.list(); len(got) != 0 {
			t.Errorf("the journal has %+v", got)
		}
	})
}

// A market order that waits for a disk would trade at a price that nobody has seen, and
// perhaps a second time.
func TestNoOrderLeavesLongAfterConfirm(t *testing.T) {
	for _, slow := range []time.Duration{1100 * time.Millisecond, 5 * time.Second, time.Minute} {
		t.Run(fmt.Sprintf("a write takes %s", slow), func(t *testing.T) {
			onBench(t, options{journal: &memoryJournal{slow: slow}}, func(b *bench) {
				id := b.send(market130())
				if r := b.report(id); r.State != Sending {
					t.Errorf("got %+v", r)
				}
				r := b.expect(id, NotSent, 1100*time.Millisecond)
				if !strings.Contains(r.Text, "the disk did not answer within a second") {
					t.Errorf("got %q", r.Text)
				}
				b.wait(3 * slow)
				if r := b.report(id); r.State != NotSent {
					t.Errorf("later it is %+v", r)
				}
				b.requests("/placeorder", 0)
				b.journal.mu.Lock()
				defer b.journal.mu.Unlock()
				if len(b.journal.entries) != 0 || b.journal.writes != 2 {
					t.Errorf("after %d writes the journal has %+v", b.journal.writes, b.journal.entries)
				}
			})
		})
	}
	t.Run("a write that is only slow", func(t *testing.T) {
		onBench(t, options{journal: &memoryJournal{slow: 900 * time.Millisecond}}, func(b *bench) {
			b.expect(b.send(market130()), Accepted, time.Second)
			b.requests("/placeorder", 1)
		})
	})
	t.Run("a computer that slept", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			e, changes := b.tickets.(*engine), b.desk.Snapshot().Server.ModeChanges
			look := func(ago time.Duration) string {
				return e.lastLook(&sentRequest{Report: Report{Request: market130(), Result: trade.OrderResult{SentAt: time.Now().Add(-ago)}}, changes: changes})
			}
			if got := look(leaveTime); got != "" {
				t.Errorf("got %q", got)
			}
			if got := look(leaveTime + time.Second); !strings.Contains(got, "review it again") {
				t.Errorf("got %q", got)
			}
		})
	})
	t.Run("a position that does not come", func(t *testing.T) {
		server := &slowPositions{}
		onBench(t, options{wrap: func(t trade.Tickets) trade.Tickets { server.Tickets = t; return server }}, func(b *bench) {
			split, _ := ClosePieces(b.ownTooMuch(), b.desk.Snapshot().Instruments[contract])
			id := b.ready(split)
			server.hang.Store(true)
			if err := b.tickets.Confirm(id); err != nil {
				t.Fatal(err)
			}
			if r := b.expect(id, NotSent, leaveTime+100*time.Millisecond); !strings.Contains(r.Text, "could not be read") {
				t.Errorf("got %q", r.Text)
			}
			b.requests("/splitorder", 0)
		})
	})
}

// A position that nobody can close is worse than a request that is forgotten, so a full, a
// read-only and a slow disk hold back no close.
func TestACloseNeedsNoDisk(t *testing.T) {
	for name, journal := range map[string]func() *memoryJournal{
		"a full disk": func() *memoryJournal { return &memoryJournal{fail: errors.New("disk full")} },
		"a slow disk": func() *memoryJournal { return &memoryJournal{slow: 1500 * time.Millisecond} },
		"a dead disk": func() *memoryJournal { return &memoryJournal{slow: time.Minute} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Run("a close", func(t *testing.T) {
				onBench(t, options{journal: journal()}, func(b *bench) {
					id := b.send(Close{b.own(contract, market.ProductNRML, trade.Buy, "130")})
					b.expect(id, Accepted, 1600*time.Millisecond)
					b.wait(3 * time.Second)
					b.requests("/placesmartorder", 1)
					if held := b.server.Position(trade.ModeLive, contract, market.ProductNRML).Quantity; !held.IsZero() {
						t.Errorf("%s are still held", held)
					}
				})
			})
			t.Run("a close in pieces", func(t *testing.T) {
				onBench(t, options{journal: journal()}, func(b *bench) {
					split, _ := ClosePieces(b.ownTooMuch(), b.desk.Snapshot().Instruments[contract])
					b.expect(b.send(split), Accepted, 1600*time.Millisecond)
					b.requests("/splitorder", 1)
				})
			})
		})
	}
	for name, tt := range map[string]struct {
		r    sentRequest
		want bool
	}{
		"a stop of a run":  {sentRequest{Report: Report{Request: StopStrategy{}}}, true},
		"a cancel":         {sentRequest{Report: Report{Request: Cancel{}}}, true},
		"pieces that open": {sentRequest{Report: Report{Request: PlaceSplit{}}}, false},
		"an order":         {sentRequest{Report: Report{Request: Place{}}}, false},
		"a change":         {sentRequest{Report: Report{Request: Modify{}}}, false},
		"a standing order": {sentRequest{Report: Report{Request: PlaceGTT{}}}, false},
		"a start of a run": {sentRequest{Report: Report{Request: StartStrategy{}}}, false},
	} {
		if got := endsRisk(&tt.r); got != tt.want {
			t.Errorf("%s: got %t", name, got)
		}
	}
}

// slowPositions never gets an answer about the positions once it hangs.
type slowPositions struct {
	trade.Tickets
	hang atomic.Bool
}

func (s *slowPositions) Positions(ctx context.Context) trade.PositionBook {
	if s.hang.Load() {
		<-ctx.Done()
	}
	return s.Tickets.Positions(ctx)
}

func TestTheNextStartLooksAgain(t *testing.T) {
	entry := func(change func(*Entry)) Entry {
		e := entries()[0]
		e.Orders[0].Quantity, e.Seen, e.Blind = d("130"), nil, false
		e.SentAt = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC).Add(-time.Minute) // a minute before the clock of synctest
		if change != nil {
			change(&e)
		}
		return e
	}
	for name, tt := range map[string]struct {
		entry Entry
		there bool // the order was placed
		want  ReportState
		quick bool // without a search
	}{
		"it is there":     {entry: entry(nil), there: true, want: Found},
		"it is not there": {entry: entry(nil), want: Unknown},
		"the other mode":  {entry: entry(func(e *Entry) { e.Mode = trade.ModeSandbox }), there: true, want: Unknown, quick: true},
		"from yesterday":  {entry: entry(func(e *Entry) { e.SentAt = e.SentAt.Add(-12 * time.Hour) }), there: true, want: Unknown, quick: true},
		"nothing to find": {entry: entry(func(e *Entry) { e.Orders = nil }), there: true, want: Unknown, quick: true},
		"seen before":     {entry: entry(func(e *Entry) { e.Seen = []string{"900010100000001"} }), there: true, want: Unknown},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := &bench{T: t, server: fakeoa.New(fakeoa.Config{})}
				defer b.server.Close()
				other := trade.New(trade.Config{BaseURL: b.server.BaseURL(), APIKey: fakeoa.Key, Strategy: "other", Dial: b.server.Dial})
				if tt.there {
					order := buying(atMarket)
					order.Mode = trade.ModeLive
					other.Place(b.Context(), order)
				}
				b.open(options{journal: &memoryJournal{entries: []Entry{tt.entry}}})
				defer func() { b.stop() }()
				b.wait(time.Second)
				reports := b.tickets.Snapshot().Reports
				if len(reports) != 1 || reports[0].Line != tt.entry.Line || reports[0].Request != nil {
					t.Fatalf("got %+v", reports)
				}
				if tt.quick && reports[0].State != tt.want {
					t.Errorf("got the state %d at once", reports[0].State)
				}
				r := b.expect(reports[0].ID, tt.want, LookFor+time.Second)
				if !strings.Contains(r.Text, "before") {
					t.Errorf("the text does not say that it is an old one: %q", r.Text)
				}
				if got := b.journal.list(); len(got) != 1 {
					t.Errorf("the journal has %+v", got)
				}
				b.tickets.Dismiss(r.ID)
				b.wait(time.Second)
				if got := b.journal.list(); len(got) != 0 || len(b.tickets.Snapshot().Reports) != 0 {
					t.Errorf("after dismissing, the journal has %+v", got)
				}
				b.requests("/placeorder", boolInt(tt.there))
			})
		})
	}
}

// A close of the last start keeps the contract, as one of this start does.
func TestAnOldCloseKeepsTheContract(t *testing.T) {
	old := Entry{Mode: trade.ModeLive, SentAt: time.Date(1999, 12, 31, 23, 0, 0, 0, time.UTC), Line: "close X", Orders: []Sought{
		{Ref: contract, Side: trade.Sell, Product: market.ProductNRML},
	}}
	onBench(t, options{journal: &memoryJournal{entries: []Entry{old}}}, func(b *bench) {
		held := b.own(contract, market.ProductNRML, trade.Buy, "130")
		b.tickets.Review(Close{held})
		if r := b.review(); r.State != Blocked {
			t.Errorf("got %+v", r)
		}
	})
}

func TestADamagedJournalIsReported(t *testing.T) {
	onBench(t, options{journal: &memoryJournal{damaged: errors.New("it is kept as X")}}, func(b *bench) {
		reports := b.tickets.Snapshot().Reports
		if len(reports) != 1 || reports[0].State != Unknown || !strings.Contains(reports[0].Text, "it is kept as X") {
			t.Errorf("got %+v", reports)
		}
	})
}

// The scalper has to know which orders are of the terminal, also when their reports are
// gone. One that was only found can be anybody's.
func TestThePlacedOrdersStayKnown(t *testing.T) {
	lost := entries()[0]
	lost.SentAt, lost.Seen, lost.Blind = time.Date(1999, 12, 31, 23, 59, 0, 0, time.UTC), nil, false
	onBench(t, options{journal: &memoryJournal{entries: []Entry{lost}}}, func(b *bench) {
		other := trade.New(trade.Config{BaseURL: b.server.BaseURL(), APIKey: fakeoa.Key, Strategy: "other", Dial: b.server.Dial})
		order := buying(atMarket)
		order.Mode = trade.ModeLive
		other.Place(b.Context(), order)
		b.expect(1, Found, LookFor)
		if got := b.tickets.Snapshot().Placed; len(got) != 0 {
			t.Errorf("one that was found counts as placed from here: %v", got)
		}
		id := b.send(Place{buying(on(stock, market.ProductMIS, "1"), atMarket)})
		number := b.expect(id, Accepted, 10*time.Second).Result.OrderID
		b.wait(10 * time.Second)
		b.tickets.Dismiss(id)
		b.wait(10 * time.Second)
		if got := b.tickets.Snapshot(); len(got.Reports) != 1 || !reflect.DeepEqual(got.Placed, map[trade.Mode][]string{trade.ModeLive: {number}}) {
			t.Errorf("%d reports are left, and placed were %v, want %q", len(got.Reports), got.Placed, number)
		}
	})
}

// The scalper has bought the same as a request that is looked for. Its order is not the
// answer, now and after the next start.
func TestOrdersOfTheScalperAreNotFound(t *testing.T) {
	lost := entries()[0]
	lost.SentAt, lost.Seen, lost.Blind = time.Date(1999, 12, 31, 23, 59, 0, 0, time.UTC), nil, false
	for name, tt := range map[string]struct {
		others map[trade.Mode][]string
		want   ReportState
	}{
		"its order":              {map[trade.Mode][]string{trade.ModeLive: {"900010100000001"}}, Unknown},
		"an order of the others": {nil, Found},
		"the other mode":         {map[trade.Mode][]string{trade.ModeSandbox: {"900010100000001"}}, Found},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := &bench{T: t, server: fakeoa.New(fakeoa.Config{})}
				defer b.server.Close()
				scalper := trade.New(trade.Config{BaseURL: b.server.BaseURL(), APIKey: fakeoa.Key, Strategy: "scalper", Dial: b.server.Dial})
				order := buying(atMarket)
				order.Mode = trade.ModeLive
				scalper.Place(b.Context(), order)
				journal := &memoryJournal{entries: []Entry{lost}}
				for start, others := range []map[trade.Mode][]string{tt.others, nil} {
					b.open(options{journal: journal, others: others})
					b.wait(time.Second)
					if r := b.expect(1, tt.want, LookFor+time.Second); start == 0 && tt.want == Unknown && len(r.Found) > 0 {
						t.Errorf("start %d has found %q", start, r.Found)
					}
					b.wait(time.Second)
					b.stop()
				}
			})
		})
	}
}

// The window that does not hold the account leaves the journal to the other.
func TestAHeldWindowDoesNotTouchTheJournal(t *testing.T) {
	journal := &memoryJournal{entries: entries()}
	onBench(t, options{held: true, journal: journal}, func(b *bench) {
		b.wait(time.Minute)
		if got := b.tickets.Snapshot().Reports; len(got) != 0 || journal.writes != 0 {
			t.Errorf("reports %+v, %d writes", got, journal.writes)
		}
	})
}

// When the window closes, a request on its way gets its answer and is written down.
func TestTheEndWaitsForTheAnswer(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.server.Inject("/placeorder", fakeoa.Slow(20*time.Second), fakeoa.LostRequest())
		slow := b.send(market130())
		lost := b.send(Place{buying(on(stock, market.ProductMIS, "1"), atMarket)})
		began := time.Now()
		b.stop()
		if took := time.Since(began); took < 15*time.Second || took > 25*time.Second {
			t.Errorf("the end took %s", took)
		}
		if r := b.report(slow); r.State != Accepted {
			t.Errorf("got %+v", r)
		}
		if r := b.report(lost); r.State.Ended() {
			t.Errorf("nobody looks for it any more, and still: %+v", r)
		}
		if got := b.journal.list(); len(got) != 1 || !strings.Contains(got[0].Line, "ABC") {
			t.Errorf("the journal has %+v", got)
		}
	})
}

// broken fails in the middle of a request.
type broken struct{ trade.Tickets }

func (broken) Place(context.Context, trade.NewOrder) trade.SentResult { panic("boom") }

func (broken) Margin(context.Context, []trade.NewOrder) (trade.Margin, error) { panic("boom") }

func TestAFaultInTheProgramIsUnknown(t *testing.T) {
	onBench(t, options{wrap: func(t trade.Tickets) trade.Tickets { return broken{t} }}, func(b *bench) {
		id := b.send(market130())
		if r := b.report(id); r.State != Looking {
			t.Fatalf("got %+v", r)
		}
		b.expect(id, Unknown, LookFor+time.Second)
		b.expect(b.send(Close{b.own(contract, market.ProductNRML, trade.Buy, "130")}), Accepted, time.Second)
	})
}

func TestReportsAreKept(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.server.Inject("/placeorder", fakeoa.LostRequest())
		lost := b.send(Place{buying(on(put, market.ProductNRML, "65"), atMarket)})
		b.expect(lost, Unknown, LookFor+time.Second)
		for range KeepReports + 5 {
			b.send(Place{buying(on(stock, market.ProductMIS, "1"), atMarket)})
		}
		reports := b.tickets.Snapshot().Reports
		if len(reports) != KeepReports || reports[len(reports)-1].ID != lost || reports[0].ID < reports[1].ID {
			t.Errorf("%d reports, the first is %d and the last is %d", len(reports), reports[0].ID, reports[len(reports)-1].ID)
		}
	})
}

func TestTheDeskIsAskedToReadAfterAnOrder(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		for _, tt := range []struct {
			request Request
			want    desk.Topic
		}{
			{market130(), desk.TopicOrders | desk.TopicPositions},
			{PlaceGTT{standing()}, desk.TopicGTTs},
			{StartStrategy{trade.Strategy{ID: 1, Name: "one"}, trade.RunSandbox}, desk.TopicStrategies},
		} {
			b.desk.mu.Lock()
			b.desk.topics = nil
			b.desk.mu.Unlock()
			b.send(tt.request)
			b.desk.mu.Lock()
			var got desk.Topic
			for _, topic := range b.desk.topics {
				got |= topic
			}
			b.desk.mu.Unlock()
			if !got.Has(tt.want) {
				t.Errorf("%T: asked for %b", tt.request, got)
			}
		}
	})
}

func TestListen(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		changed, stop := b.tickets.Listen()
		b.tickets.Review(market130())
		select {
		case <-changed:
		case <-time.After(time.Second):
			t.Fatal("nobody was told about the review")
		}
		b.wait(10 * time.Second)
		for len(changed) > 0 {
			<-changed
		}
		seq := b.tickets.Snapshot().Seq
		b.wait(time.Minute)
		if len(changed) > 0 || b.tickets.Snapshot().Seq != seq {
			t.Error("there are new snapshots although nothing changes")
		}
		stop()
		b.tickets.Drop(b.review().ID)
		if len(changed) > 0 {
			t.Error("a listener that left was told")
		}
	})
}

// A snapshot that was handed out never changes.
func TestSnapshotsDoNotChange(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		var all []*Snapshot
		var written []string
		keep := func() {
			s := b.tickets.Snapshot()
			all, written = append(all, s), append(written, fmt.Sprintf("%+v %+v", s, s.Review))
		}
		b.server.Plan(fakeoa.Plan{Delay: 3 * time.Second, Reject: "no"})
		id := b.tickets.Review(PlaceBasket{[]trade.NewOrder{buying(atMarket), buying(on(put, market.ProductNRML, "65"), atMarket)}})
		for range 30 {
			keep()
			b.wait(200 * time.Millisecond)
			_ = b.tickets.Confirm(id)
		}
		for i, s := range all {
			if got := fmt.Sprintf("%+v %+v", s, s.Review); got != written[i] {
				t.Fatalf("snapshot %d changed\nfrom %s\nto   %s", i, written[i], got)
			}
		}
	})
}

// With the privacy switch on, nothing of the account may be left in what the screen
// gets, and kind, level and order of the warnings must stay.
func TestRedactedWarnings(t *testing.T) {
	s := &Snapshot{Review: &Review{
		State: Blocked, Request: Close{held(contract, market.ProductNRML, secret)},
		Cost:     Cost{Value: []Value{{Currency: "INR", Sell: private}}, Charges: trade.Charges{Total: privateNull, Brokerage: privateNull}},
		Problems: []Problem{{Text: secret, Private: true, Hidden: "an earlier order"}, {Text: "plain"}},
		Warnings: []Warning{
			{Kind: WarnUnknownBefore, Level: LevelMustAccept, Text: secret, Private: true, Hidden: "an earlier one", Accepted: true},
			{Kind: WarnFunds, Level: LevelWarning, Text: secret, Private: true},
			{Kind: WarnClosed, Level: LevelWarning, Text: "closed"},
		},
	}, Reports: []Report{{
		State: Accepted, Request: market130(),
		Orders: []Followed{{State: Accepted, Row: trade.OrderRow{Price: d("90"), Order: trade.Order{ID: secret, Ref: contract, Quantity: private, Filled: privateNull, AveragePrice: private, Reason: secret, StatusText: secret}}}},
	}}}
	got := s.Redacted()
	if text := fmt.Sprintf("%+v %+v", *got, *got.Review); strings.Contains(text, secret) {
		t.Errorf("something private is left: %s", text)
	}
	want := []Warning{
		{Kind: WarnUnknownBefore, Level: LevelMustAccept, Text: "an earlier one", Private: true, Hidden: "an earlier one", Accepted: true},
		{Kind: WarnFunds, Level: LevelWarning, Text: desk.Hidden, Private: true},
		{Kind: WarnClosed, Level: LevelWarning, Text: "closed"},
	}
	if !reflect.DeepEqual(got.Review.Warnings, want) {
		t.Errorf("got %+v", got.Review.Warnings)
	}
	if p := got.Review.Problems; p[0].Text != "an earlier order" || p[1].Text != "plain" {
		t.Errorf("got %+v", p)
	}
	if o := got.Reports[0].Orders; len(o) != 1 || o[0].State != Accepted || o[0].Row.Ref != contract {
		t.Errorf("got %+v", o)
	}
	if s.Review.Problems[0].Text != secret || s.Reports[0].Orders[0].Row.ID != secret {
		t.Error("Redacted changed the snapshot it was called on")
	}
}

// The mode is looked at once more after the journal was written.
func TestAModeChangeBeforeItLeavesCancelsIt(t *testing.T) {
	onBench(t, options{journal: &memoryJournal{slow: 900 * time.Millisecond}}, func(b *bench) {
		id := b.ready(market130())
		if err := b.tickets.Confirm(id); err != nil {
			t.Fatal(err)
		}
		b.server.SetMode(trade.ModeSandbox)
		b.desk.read(b.Context())
		if r := b.expect(id, NotSent, time.Second); !strings.Contains(r.Text, "mode") {
			t.Errorf("got %q", r.Text)
		}
		b.requests("/placeorder", 0)
	})
}

func TestTheEndWritesWhatCouldNotBeWritten(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.server.Inject("/placeorder", fakeoa.Slow(time.Second))
		id := b.send(market130())
		b.journal.breaks(errors.New("disk full"))
		b.expect(id, Accepted, 2*time.Second)
		b.wait(time.Second)
		if got := b.journal.list(); len(got) != 1 {
			t.Errorf("before the end the journal has %+v", got)
		}
		b.journal.breaks(nil)
		b.stop()
		if got := b.journal.list(); len(got) != 0 {
			t.Errorf("the journal has %+v", got)
		}
	})
}

// The reads for a review that is still open do not hold up the end.
func TestTheEndDoesNotWaitForReads(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.server.Inject("/margin", fakeoa.Slow(20*time.Second))
		b.tickets.Review(market130())
		b.wait(time.Second)
		began := time.Now()
		b.stop()
		if took := time.Since(began); took > time.Second {
			t.Errorf("the end took %s", took)
		}
	})
}
