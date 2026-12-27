package ticket

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// fakeDesk reads the server in memory once a second, as the real desk does with what is on
// screen. It loses the mode as that one does. A test can change what it shows.
type fakeDesk struct {
	server *trade.Client
	mu     sync.Mutex
	now    *desk.Snapshot
	change func(*desk.Snapshot) // done to every snapshot
	topics []desk.Topic
	blind  bool       // the order book, the standing orders and the strategies are not read
	mode   trade.Mode // the last one that was known
	told   time.Time  // when the server last told one
}

func (f *fakeDesk) Run(ctx context.Context) error {
	var parts sync.WaitGroup
	defer parts.Wait()
	every := func(pause time.Duration, do func()) {
		parts.Go(func() {
			for ctx.Err() == nil {
				do()
				select {
				case <-ctx.Done():
				case <-time.After(pause):
				}
			}
		})
	}
	every(time.Second, func() { f.readMode(ctx) })
	every(time.Second, func() { f.readBooks(ctx) }) // a slow one does not hold up the mode
	every(250*time.Millisecond, f.loseMode)
	return nil
}

func (f *fakeDesk) read(ctx context.Context) {
	f.readMode(ctx)
	f.readBooks(ctx)
}

// update changes the snapshot.
func (f *fakeDesk) update(change func(next *desk.Snapshot)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	next := *f.now
	next.Seq++
	next.At = time.Now()
	change(&next)
	if f.change != nil {
		f.change(&next)
	}
	f.now = &next
}

// loseMode forgets the mode when nothing has told it for some seconds, as the real desk does.
func (f *fakeDesk) loseMode() {
	f.mu.Lock()
	keep := f.now.Server.Mode == trade.ModeUnknown || time.Since(f.told) < desk.UnreachableAfter
	f.mu.Unlock()
	if keep {
		return
	}
	f.update(func(next *desk.Snapshot) {
		next.Server.Mode = trade.ModeUnknown
		next.Server.ModeChanges++
	})
}

// readMode reads the position book, which tells the mode. When that fails or takes its time
// the mode is asked for by itself, as the real desk does.
func (f *fakeDesk) readMode(ctx context.Context) {
	limited, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	probe := time.AfterFunc(2*time.Second, func() { f.probeMode(ctx) })
	positions := f.server.Positions(limited)
	if inTime := probe.Stop(); positions.Err != nil && inTime {
		f.probeMode(ctx)
	}
	if positions.Err != nil {
		return
	}
	f.tell(positions.Mode, positions.SentAt)
	f.update(func(next *desk.Snapshot) {
		next.Positions = desk.Positions{Read: desk.Read{At: positions.At, SentAt: positions.SentAt}, Mode: positions.Mode}
		for _, row := range positions.Rows {
			next.Positions.Rows = append(next.Positions.Rows, desk.Position{Position: row, Instrument: next.Instruments[row.Ref]})
		}
	})
}

func (f *fakeDesk) probeMode(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	sent := time.Now()
	if mode, err := f.server.Mode(ctx); err == nil {
		f.tell(mode, sent)
	}
}

// tell takes in the mode from a reply to a request that was sent at a moment.
func (f *fakeDesk) tell(mode trade.Mode, sent time.Time) {
	f.update(func(next *desk.Snapshot) {
		if sent.Before(f.told) {
			return
		}
		if next.Server.Mode != mode {
			next.Server.Mode = mode
			next.Server.ModeChanges++
			if f.mode != mode {
				next.Orders, next.GTTs = desk.Orders{}, desk.GTTs{}
			}
			f.mode = mode
		}
		f.told, next.Server.ModeAt, next.Server.Reach = sent, sent, desk.Up
	})
}

func (f *fakeDesk) readBooks(ctx context.Context) {
	f.mu.Lock()
	blind := f.blind
	f.mu.Unlock()
	if blind {
		return
	}
	orders, standing := f.server.OrderRows(ctx), f.server.GTTs(ctx)
	strategies, listed := f.server.Strategies(ctx)
	f.update(func(next *desk.Snapshot) {
		if orders.Err == nil && (f.mode == trade.ModeUnknown || orders.Mode == f.mode) {
			next.Orders = desk.Orders{Read: desk.Read{At: orders.At, SentAt: orders.SentAt}, Mode: orders.Mode, Rows: orders.Rows}
		}
		if standing.Err == nil && (f.mode == trade.ModeUnknown || standing.Mode == f.mode) {
			next.GTTs = desk.GTTs{Read: desk.Read{At: standing.At, SentAt: standing.SentAt}, Mode: standing.Mode, Rows: standing.Rows}
		}
		if listed == nil {
			next.Strategies = desk.Strategies{Read: desk.Read{At: time.Now(), SentAt: time.Now()}, Rows: strategies}
		}
	})
}

func (f *fakeDesk) Snapshot() *desk.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

// show changes what the desk shows from now on.
func (f *fakeDesk) show(change func(*desk.Snapshot)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.change = change
	next := *f.now
	next.Seq++
	change(&next)
	f.now = &next
}

func (f *fakeDesk) Listen() (<-chan struct{}, func()) { return nil, func() {} }
func (f *fakeDesk) Watch(desk.Needs)                  {}
func (f *fakeDesk) Search(string)                     {}
func (f *fakeDesk) Refresh(topics desk.Topic) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.topics = append(f.topics, topics)
}

// memoryJournal is a journal that a test can look into and break.
type memoryJournal struct {
	mu      sync.Mutex
	entries []Entry
	writes  int
	fail    error
	damaged error
	slow    time.Duration // of every write
}

func (j *memoryJournal) Load() ([]Entry, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.entries, j.damaged
}

func (j *memoryJournal) Save(entries []Entry) error {
	j.mu.Lock()
	slow := j.slow
	j.mu.Unlock()
	time.Sleep(slow)
	j.mu.Lock()
	defer j.mu.Unlock()
	j.writes++
	if j.fail != nil {
		return j.fail
	}
	j.entries = slices.Clone(entries)
	return nil
}

func (j *memoryJournal) list() []Entry {
	j.mu.Lock()
	defer j.mu.Unlock()
	return slices.Clone(j.entries)
}

// bench is a ticket window with a server in memory, inside a synctest bubble.
type bench struct {
	*testing.T
	server  *fakeoa.Server
	desk    *fakeDesk
	journal *memoryJournal
	tickets Tickets
	stop    func() // ends the window and waits for it
}

type options struct {
	mode     trade.Mode
	held     bool
	journal  *memoryJournal
	wrap     func(trade.Tickets) trade.Tickets
	idle     bool // Run is not called
	noOrders bool // the desk does not read the order book

	others    map[trade.Mode][]string // what the scalper has sent
	contracts []fakeoa.Contract       // what the server knows, or nil for the usual ones
}

func onBench(t *testing.T, o options, test func(b *bench)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		b := &bench{T: t, server: fakeoa.New(fakeoa.Config{Contracts: o.contracts})}
		if o.mode != "" {
			b.server.SetMode(o.mode)
		}
		b.server.AddStrategy(trade.Strategy{ID: 1, Name: "one", LiveAllowed: true, Underlying: "NIFTY", Exchange: "NFO"})
		defer b.server.Close()
		b.open(o)
		defer func() { b.stop() }()
		test(b)
	})
}

// open starts a window. The desk has read everything when it returns.
func (b *bench) open(o options) {
	client := trade.New(trade.Config{BaseURL: b.server.BaseURL(), APIKey: fakeoa.Key, Strategy: "test", Dial: b.server.Dial})
	start := book()
	b.desk = &fakeDesk{server: client, blind: o.noOrders, now: &desk.Snapshot{Prices: start.Prices, Instruments: start.Instruments, Markets: start.Markets}}
	b.journal = o.journal
	if b.journal == nil {
		b.journal = &memoryJournal{}
	}
	cfg := Config{Server: client, Records: client, Desk: b.desk, Pace: desk.NewPacer(), Journal: b.journal, Others: o.others}
	if o.wrap != nil {
		cfg.Server = o.wrap(client)
	}
	if o.held {
		cfg.HeldBy = &store.Holder{PID: 7}
	}
	b.tickets = New(cfg)
	ctx, cancel := context.WithCancel(b.Context())
	var parts sync.WaitGroup
	parts.Go(func() { _ = b.desk.Run(ctx) })
	ticketCtx, stopTickets := context.WithCancel(b.Context())
	if !o.idle {
		parts.Go(func() {
			if err := b.tickets.Run(ticketCtx); err != nil {
				b.Errorf("Run: %v", err)
			}
		})
	}
	b.stop = func() {
		stopTickets()
		cancel()
		parts.Wait()
	}
	synctest.Wait()
}

func (b *bench) wait(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

func (b *bench) review() *Review { return b.tickets.Snapshot().Review }

func (b *bench) kinds() []WarningKind {
	var kinds []WarningKind
	if r := b.review(); r != nil {
		for _, w := range r.Warnings {
			kinds = append(kinds, w.Kind)
		}
	}
	return kinds
}

// ready opens a review and waits until it can be confirmed.
func (b *bench) ready(request Request) uint64 {
	b.Helper()
	id := b.tickets.Review(request)
	for range 200 {
		b.wait(100 * time.Millisecond)
		r := b.review()
		if r == nil || r.ID != id {
			b.Fatalf("the review is gone: %+v", r)
		}
		if r.State == Blocked {
			b.Fatalf("blocked: %+v", r.Problems)
		}
		if r.State == Ready && time.Since(r.ChangedAt) >= GuardTime {
			for _, w := range r.Warnings {
				if w.Level == LevelMustAccept {
					b.tickets.Accept(id, w.Kind)
				}
			}
			return id
		}
	}
	b.Fatalf("the review is not ready: %+v", b.review())
	return 0
}

// send reviews and confirms a request.
func (b *bench) send(request Request) uint64 {
	b.Helper()
	id := b.ready(request)
	if err := b.tickets.Confirm(id); err != nil {
		b.Fatalf("Confirm: %v", err)
	}
	synctest.Wait()
	return id
}

func (b *bench) report(id uint64) Report {
	b.Helper()
	for _, r := range b.tickets.Snapshot().Reports {
		if r.ID == id {
			return r
		}
	}
	b.Fatalf("there is no report %d", id)
	return Report{}
}

// expect waits until a report has a state, and fails when that takes longer than a
// time.
func (b *bench) expect(id uint64, want ReportState, within time.Duration) Report {
	b.Helper()
	for until := time.Now().Add(within); ; b.wait(100 * time.Millisecond) {
		r := b.report(id)
		if r.State == want {
			return r
		}
		if !time.Now().Before(until) {
			b.Fatalf("the report has the state %d, want %d: %+v", r.State, want, r)
		}
	}
}

func (b *bench) requests(path string, want int) {
	b.Helper()
	if got := len(b.server.Requests(path)); got != want {
		b.Errorf("%d requests to %s, want %d", got, path, want)
	}
}

// own opens a position for the trader, as if by another program.
func (b *bench) own(ref market.Ref, product market.Product, side trade.Side, quantity string) trade.Position {
	b.Helper()
	b.server.TradeElsewhere(b.desk.Snapshot().Server.Mode, ref, product, side, quantity)
	return b.position(ref, product)
}

// position returns the row as the desk shows it a moment later.
func (b *bench) position(ref market.Ref, product market.Product) trade.Position {
	b.Helper()
	b.wait(2 * time.Second)
	row, there := position(b.desk.Snapshot(), market.NewKey(ref, product))
	if !there {
		b.Fatalf("there is no position in %s", ref.Symbol)
	}
	return row
}

func market130() Place { return Place{buying(atMarket)} }

// Confirm must refuse everything that is not a deliberate, complete and current
// answer to what is on screen.
func TestConfirmRefuses(t *testing.T) {
	for name, tt := range map[string]struct {
		options options
		request Request
		before  func(b *bench, id uint64)
		want    error
	}{
		"another review": {request: market130(), before: func(b *bench, _ uint64) { b.tickets.Review(market130()) }, want: ErrGone},
		"a dropped one":  {request: market130(), before: func(b *bench, id uint64) { b.tickets.Drop(id) }, want: ErrGone},
		"one that is already sent": {request: market130(), before: func(b *bench, id uint64) {
			if err := b.tickets.Confirm(id); err != nil {
				b.Fatal(err)
			}
		}, want: ErrGone},
		"while the window is held": {options: options{held: true}, request: market130(), want: ErrHeld},
		"a blocked one":            {request: Place{buying(func(o *trade.NewOrder) { o.Quantity = d("7") })}, want: ErrBlocked},
		"a warning not accepted":   {request: StartStrategy{trade.Strategy{ID: 1, Name: "one"}, trade.RunLive}, want: ErrNotAccepted},
		"after a mode change": {request: market130(), before: func(b *bench, _ uint64) {
			b.server.SetMode(trade.ModeSandbox)
			b.wait(time.Second)
		}, want: ErrModeChanged},
		"after a mode change and back": {request: market130(), before: func(b *bench, _ uint64) {
			b.server.SetMode(trade.ModeSandbox)
			b.wait(time.Second)
			b.server.SetMode(trade.ModeLive)
			b.wait(time.Second)
		}, want: ErrModeChanged},
		"when the mode is old news": {request: market130(), before: func(b *bench, _ uint64) {
			b.server.Refuse("/positionbook", 500, "no")
			b.server.Refuse("/analyzer", 500, "no")
			b.wait(ModeTime + 500*time.Millisecond)
		}, want: ErrModeUnknown},
		"when the mode is not known": {request: market130(), before: func(b *bench, _ uint64) {
			b.desk.show(func(s *desk.Snapshot) { s.Server.Mode = trade.ModeUnknown; s.Server.ModeChanges++ })
		}, want: ErrModeUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			onBench(t, tt.options, func(b *bench) {
				id := b.tickets.Review(tt.request)
				b.wait(5 * time.Second)
				sent := 0
				if tt.before != nil {
					tt.before(b, id)
				}
				synctest.Wait()
				sent = len(b.server.Requests("/placeorder"))
				if err := b.tickets.Confirm(id); !errors.Is(err, tt.want) {
					t.Errorf("Confirm: %v, want %v", err, tt.want)
				}
				b.wait(time.Second)
				b.requests("/placeorder", sent)
				b.requests("/strategy/start", 0)
			})
		})
	}
}

func TestConfirmWaitsForTheGuardTime(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		held := b.own(contract, market.ProductNRML, trade.Buy, "130")
		id := b.tickets.Review(Close{held})
		if r := b.review(); r.State != Ready {
			t.Fatalf("a close is not ready at once: %+v", r)
		}
		for _, after := range []time.Duration{0, GuardTime - time.Millisecond} {
			b.wait(after)
			if err := b.tickets.Confirm(id); !errors.Is(err, ErrTooEarly) {
				t.Fatalf("after %s: %v", after, err)
			}
		}
		b.wait(time.Millisecond)
		if err := b.tickets.Confirm(id); err != nil {
			t.Fatal(err)
		}
	})
}

// A warning that appears under the finger of the trader starts the time again.
func TestANewWarningStartsTheGuardAgain(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		id := b.ready(market130())
		b.desk.show(func(s *desk.Snapshot) { s.Markets = map[string]market.MarketState{"NFO": market.MarketClosed} })
		if err := b.tickets.Confirm(id); !errors.Is(err, ErrTooEarly) {
			t.Fatalf("Confirm: %v", err)
		}
		b.wait(GuardTime)
		if got := b.kinds(); !slices.Contains(got, WarnClosed) {
			t.Errorf("warnings: %v", got)
		}
		if err := b.tickets.Confirm(id); err != nil {
			t.Errorf("Confirm: %v", err)
		}
	})
}

// Confirm is called from several places at once: only one of them sends.
func TestOneConfirmationSendsOneRequest(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		id := b.ready(market130())
		var calls sync.WaitGroup
		var mu sync.Mutex
		good := 0
		for range 20 {
			calls.Go(func() {
				if b.tickets.Confirm(id) == nil {
					mu.Lock()
					good++
					mu.Unlock()
				}
			})
		}
		calls.Wait()
		b.wait(time.Second)
		if good != 1 {
			t.Errorf("%d confirmations worked", good)
		}
		b.requests("/placeorder", 1)
	})
}

func TestConfirmNeedsRun(t *testing.T) {
	onBench(t, options{idle: true}, func(b *bench) {
		id := b.tickets.Review(Cancel{resting()})
		b.wait(time.Second)
		if err := b.tickets.Confirm(id); err == nil {
			t.Error("a request was taken that nobody sends")
		}
	})
	onBench(t, options{}, func(b *bench) {
		id := b.ready(market130())
		b.stop()
		if err := b.tickets.Confirm(id); err == nil {
			t.Error("a request was taken after the end")
		}
		b.requests("/placeorder", 0)
	})
}

// What was reviewed is what is sent, whatever the caller does with its slices.
func TestReviewCopiesTheRequest(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		legs := []trade.NewOrder{buying(atMarket), buying(on(put, market.ProductNRML, "65"), atMarket)}
		id := b.ready(PlaceBasket{legs})
		legs[0].Quantity = d("1300")
		if err := b.tickets.Confirm(id); err != nil {
			t.Fatal(err)
		}
		b.wait(time.Second)
		if got := b.server.Orders(trade.ModeLive); len(got) != 2 || !got[0].Quantity.Equal(d("130")) {
			t.Errorf("sent %+v", got)
		}
	})
}

func TestReviewStates(t *testing.T) {
	t.Run("the mode is filled in", func(t *testing.T) {
		onBench(t, options{mode: trade.ModeSandbox}, func(b *bench) {
			b.ready(market130())
			if r := b.review(); r.Mode != trade.ModeSandbox || r.Request.(Place).Order.Mode != trade.ModeSandbox {
				t.Errorf("got %+v", r)
			}
		})
	})
	t.Run("a cancel is ready at once", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			b.server.Plan(fakeoa.NeverFilled())
			b.send(Place{buying(atMarket)})
			b.wait(time.Second)
			b.tickets.Review(Cancel{b.desk.Snapshot().Orders.Rows[0]})
			if r := b.review(); r.State != Ready {
				t.Errorf("got %+v", r)
			}
		})
	})
	t.Run("details that never come", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			b.tickets.Review(Place{buying(on(fresh, market.ProductNRML, "65"))})
			b.wait(DetailsTime - time.Second)
			if r := b.review(); r.State != Checking {
				t.Errorf("got %+v", r)
			}
			b.wait(2 * time.Second)
			if r := b.review(); r.State != Blocked || len(r.Problems) != 1 {
				t.Errorf("got %+v", r)
			}
		})
	})
	t.Run("details that come late", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			b.tickets.Review(Place{buying(on(fresh, market.ProductNRML, "65"))})
			b.wait(time.Second)
			b.desk.show(func(s *desk.Snapshot) {
				s.Instruments = map[market.Ref]market.Instrument{fresh: instrument(fresh, "CE", "65", "0.05", "1800")}
			})
			b.wait(time.Second)
			if r := b.review(); r.State != Ready {
				t.Errorf("got %+v", r)
			}
		})
	})
	t.Run("the mode is not known", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			b.desk.show(func(s *desk.Snapshot) { s.Server.Mode = trade.ModeUnknown })
			b.tickets.Review(market130())
			if r := b.review(); r.State != Blocked || r.Problems[0].Text != ErrModeUnknown.Error() {
				t.Errorf("got %+v", r)
			}
		})
	})
	t.Run("held by another window", func(t *testing.T) {
		onBench(t, options{held: true}, func(b *bench) {
			b.tickets.Review(market130())
			if r := b.review(); r.State != Blocked || r.Problems[0].Text != ErrHeld.Error() || b.tickets.Snapshot().HeldBy.PID != 7 {
				t.Errorf("got %+v", r)
			}
		})
	})
	t.Run("blocked for good", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			b.server.SetMode(trade.ModeSandbox)
			b.wait(time.Second)
			b.tickets.Review(market130())
			b.server.SetMode(trade.ModeLive)
			b.wait(time.Second)
			b.server.SetMode(trade.ModeSandbox)
			b.wait(5 * time.Second)
			if r := b.review(); r.State != Blocked || r.Problems[0].Text != ErrModeChanged.Error() {
				t.Errorf("got %+v", r)
			}
		})
	})
}

func TestReviewCost(t *testing.T) {
	t.Run("known", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			b.ready(market130())
			c := b.review().Cost
			if c.Busy || !c.Margin.Required.Valid || !c.Charges.Total.Valid || !c.Available.Decimal.Equal(d("100000")) || len(c.Value) != 1 || c.Value[0].Currency != "INR" {
				t.Errorf("got %+v", c)
			}
			if len(b.kinds()) != 0 {
				t.Errorf("warnings: %v", b.kinds())
			}
		})
	})
	t.Run("asked for once", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			b.ready(market130())
			b.wait(time.Minute)
			b.requests("/margin", 1)
			b.requests("/charges", 1)
		})
	})
	t.Run("the pieces of a split", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			b.server.SetFunds(trade.ModeLive, map[string]string{"availablecash": "10000000"})
			b.ready(PlaceSplit{buying(func(o *trade.NewOrder) { o.Quantity = d("3575") }), d("1755")})
			b.requests("/charges", 2) // one of 1755, which counts twice, and the rest
			one, rest := 0, 0
			for _, r := range b.server.Requests("/charges") {
				switch r.Body["quantity"] {
				default:
					t.Errorf("asked for %v", r.Body["quantity"])
				case jsonNumber("1755"):
					one++
				case jsonNumber("65"):
					rest++
				}
			}
			if one != 1 || rest != 1 {
				t.Errorf("asked %d and %d times", one, rest)
			}
			b.requests("/margin", 1)
		})
	})
	t.Run("a large basket", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			var legs []trade.NewOrder
			for i := range MaxCharged + 1 {
				ref := market.Ref{Exchange: "NFO", Symbol: "NIFTY29DEC26" + []string{"24000", "24050", "24100", "24150", "24200", "24250"}[i] + "PE"}
				legs = append(legs, buying(on(ref, market.ProductNRML, "65")))
			}
			b.desk.show(func(s *desk.Snapshot) {
				s.Instruments = map[market.Ref]market.Instrument{}
				for _, leg := range legs {
					s.Instruments[leg.Ref] = instrument(leg.Ref, "PE", "65", "0.05", "1800")
				}
			})
			b.ready(PlaceBasket{legs})
			c := b.review().Cost
			if c.Charges.Total.Valid || c.ChargesProblem == "" || !c.Margin.Required.Valid {
				t.Errorf("got %+v", c)
			}
			b.requests("/charges", 0)
		})
	})
	t.Run("a broker without margins", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			b.server.Refuse("/margin", 501, "Margin is not supported for this broker")
			began := time.Now()
			b.ready(market130())
			if waited := time.Since(began); waited >= CostTime {
				t.Errorf("it waited %s for a cost that failed", waited)
			}
			if c := b.review().Cost; c.MarginProblem == "" || !c.Charges.Total.Valid || !slices.Contains(b.kinds(), WarnCostUnknown) {
				t.Errorf("got %+v, %v", c, b.kinds())
			}
		})
	})
	t.Run("a slow one", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			b.server.Inject("/margin", fakeoa.Slow(6*time.Second))
			id := b.tickets.Review(market130())
			b.wait(CostTime - 100*time.Millisecond)
			if r := b.review(); r.State != Checking || !r.Cost.Busy {
				t.Errorf("got %+v", r)
			}
			b.wait(200 * time.Millisecond)
			if r := b.review(); r.State != Ready || !r.Cost.Busy || !slices.Contains(b.kinds(), WarnCostUnknown) {
				t.Errorf("got %+v", r)
			}
			b.wait(5 * time.Second)
			if r := b.review(); !r.Cost.Margin.Required.Valid || r.Cost.Busy || slices.Contains(b.kinds(), WarnCostUnknown) {
				t.Errorf("the late answer is not there: %+v", r)
			}
			if err := b.tickets.Confirm(id); err != nil {
				t.Error(err)
			}
		})
	})
	t.Run("without a price", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			b.desk.show(func(s *desk.Snapshot) { s.Prices = nil })
			b.ready(market130())
			if c := b.review().Cost; c.Busy || c.ChargesProblem == "" || len(c.Value) > 0 {
				t.Errorf("got %+v", c)
			}
			b.requests("/charges", 0)
		})
	})
	t.Run("of a close", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			id := b.tickets.Review(Close{b.own(contract, market.ProductNRML, trade.Buy, "130")})
			b.wait(time.Second)
			if c := b.review().Cost; !c.Charges.Total.Valid || len(c.Value) != 1 || c.Margin.Required.Valid || c.Busy {
				t.Errorf("got %+v", c)
			}
			b.requests("/margin", 0)
			b.tickets.Drop(id)
			if b.review() != nil {
				t.Error("the review is still there")
			}
		})
	})
	t.Run("a coin of which a part is bought", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			b.ready(Place{buying(on(coin, market.ProductNRML, "0.00123"), atMarket)})
			if c := b.review().Cost; c.MarginProblem == "" {
				t.Errorf("got %+v", c)
			}
			b.requests("/margin", 0)
		})
	})
}

// A full window of reads must not hold up an order, and refused reads must not
// either.
func TestAnOrderNeverWaitsForReads(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		held := b.own(contract, market.ProductNRML, trade.Buy, "130")
		b.ready(Close{held})
		b.server.Refuse("/orderbook", 429, "Rate limit exceeded.")
		b.server.Refuse("/margin", 429, "Rate limit exceeded.")
		b.tickets.Review(market130())
		b.wait(3 * time.Second)
		id := b.tickets.Review(Close{b.position(contract, market.ProductNRML)})
		b.wait(GuardTime)
		if err := b.tickets.Confirm(id); err != nil {
			t.Fatalf("%v: %+v", err, b.review())
		}
		began := time.Now()
		synctest.Wait()
		if got := b.server.Requests("/placesmartorder"); len(got) != 1 || !got[0].At.Equal(began) {
			t.Errorf("the close did not leave at once: %+v", got)
		}
	})
}

// Every leg of a basket is warned about, not only the first.
func TestWarningsNameEveryLeg(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		far := func(o *trade.NewOrder) { o.Price = d("250") }
		b.tickets.Review(PlaceBasket{[]trade.NewOrder{buying(far), buying(far, on(put, market.ProductNRML, "65"))}})
		for _, w := range b.review().Warnings {
			if w.Kind != WarnFarPrice {
				continue
			}
			if !strings.Contains(w.Text, contract.Symbol) || !strings.Contains(w.Text, put.Symbol) {
				t.Errorf("got %q", w.Text)
			}
			return
		}
		t.Errorf("got %+v", b.review().Warnings)
	})
}

// What was accepted is the text. When it says something else, it has to be accepted
// again.
func TestAChangedTextHasToBeAcceptedAgain(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		held := b.own(coin, market.ProductCNC, trade.Buy, "0.5")
		b.desk.show(func(s *desk.Snapshot) { s.Instruments = nil })
		id := b.ready(Close{held})
		b.desk.show(func(s *desk.Snapshot) { s.Instruments = book().Instruments })
		b.wait(time.Second)
		if err := b.tickets.Confirm(id); !errors.Is(err, ErrNotAccepted) {
			t.Errorf("Confirm: %v, %+v", err, b.review())
		}
	})
}
