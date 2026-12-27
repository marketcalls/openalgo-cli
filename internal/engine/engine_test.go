package engine

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// These tests run the real goroutines on the clock of a synctest bubble. What
// the engine decides is tested without them, in the other files.

// fakeServer is a gateway that fills every order at once at 100.
type fakeServer struct {
	trade.Gateway // panics for what is not needed here

	mu     sync.Mutex
	held   decimal.Decimal
	orders []trade.Order
	takes  time.Duration                            // how long an order request takes
	during func(method string, ctx context.Context) // called in every request
}

// change makes requests from now on take this long and call this function.
func (s *fakeServer) change(takes time.Duration, during func(string, context.Context)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.takes, s.during = takes, during
}

func (s *fakeServer) call(ctx context.Context, method string) (takes time.Duration) {
	s.mu.Lock()
	takes, during := s.takes, s.during
	s.mu.Unlock()
	if during != nil {
		during(method, ctx)
	}
	return takes
}

func (s *fakeServer) placed() []trade.Order {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.orders)
}

func (s *fakeServer) fill(ref market.Ref, side trade.Side, quantity decimal.Decimal, sent time.Time) trade.OrderResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	if quantity.IsZero() {
		return trade.OrderResult{Outcome: trade.OutcomeNothingToClose, Mode: trade.ModeLive, SentAt: sent, EndedAt: time.Now()}
	}
	id := "order" + strconv.Itoa(len(s.orders)+1)
	s.orders = append(s.orders, trade.Order{
		ID: id, Ref: ref, Product: market.ProductMIS, Side: side, Quantity: quantity,
		Filled: decimal.NewNullDecimal(quantity), AveragePrice: dec("100"), Status: trade.OrderComplete,
	})
	s.held = s.held.Add(side.Signed(quantity))
	return trade.OrderResult{Outcome: trade.OutcomeAccepted, OrderID: id, Mode: trade.ModeLive, SentAt: sent, EndedAt: time.Now()}
}

func (s *fakeServer) PlaceMarket(ctx context.Context, order trade.MarketOrder) trade.OrderResult {
	sent := time.Now()
	time.Sleep(s.call(ctx, "PlaceMarket"))
	return s.fill(order.Ref, order.Side, order.Quantity, sent)
}

func (s *fakeServer) PlaceLimit(ctx context.Context, order trade.LimitOrder) trade.OrderResult {
	sent := time.Now()
	time.Sleep(s.call(ctx, "PlaceLimit"))
	return s.fill(order.Ref, order.Side, order.Quantity, sent)
}

func (s *fakeServer) CloseFull(ctx context.Context, order trade.FullClose) trade.OrderResult {
	sent := time.Now()
	time.Sleep(s.call(ctx, "CloseFull"))
	s.mu.Lock()
	held := s.held
	s.mu.Unlock()
	return s.fill(order.Ref, trade.ClosingSide(held), held.Abs(), sent)
}

func (s *fakeServer) Mode(ctx context.Context) (trade.Mode, error) {
	s.call(ctx, "Mode")
	return trade.ModeLive, nil
}
func (s *fakeServer) Broker(context.Context) (string, error) { return "broker1", nil }

func (s *fakeServer) Positions(ctx context.Context) trade.PositionBook {
	sent := time.Now()
	s.call(ctx, "Positions")
	if ctx.Err() != nil {
		return trade.PositionBook{Err: unreachable()}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return trade.PositionBook{Mode: trade.ModeLive, SentAt: sent, At: time.Now(), Rows: []trade.Position{
		{Ref: stock, Product: market.ProductMIS, Quantity: decimal.NewNullDecimal(s.held), AveragePrice: dec("100")},
	}}
}

func (s *fakeServer) OrderStatus(_ context.Context, id string) trade.OrderRead {
	for _, o := range s.placed() {
		if o.ID == id {
			return trade.OrderRead{Reading: trade.Reported, Mode: trade.ModeLive, Order: o, At: time.Now()}
		}
	}
	return trade.OrderRead{Reading: trade.NotReported, Mode: trade.ModeLive, At: time.Now()}
}

func (s *fakeServer) OrderBook(context.Context) trade.OrderBook {
	return trade.OrderBook{Mode: trade.ModeLive, At: time.Now(), Orders: s.placed()}
}

func (s *fakeServer) TradeBook(context.Context) trade.TradeBook {
	book := trade.TradeBook{Mode: trade.ModeLive, At: time.Now()}
	for _, o := range s.placed() {
		book.Trades = append(book.Trades, trade.Trade{OrderID: o.ID, Ref: o.Ref, Product: o.Product, Side: o.Side, Quantity: o.Quantity, Price: o.AveragePrice})
	}
	return book
}

func (s *fakeServer) Quotes(context.Context, []market.Ref) (map[market.Ref]trade.Quote, error) {
	return nil, unreachable()
}

func (s *fakeServer) Instrument(context.Context, market.Ref) (market.Instrument, error) {
	return instruments()[stock], nil
}

func (s *fakeServer) Timings(context.Context, market.Date) ([]market.Session, error) {
	return nil, unreachable()
}

// fakeFeed is a live connection the test sends prices into.
type fakeFeed struct {
	ticks  chan stream.Tick
	orders chan stream.OrderUpdate
	states chan stream.State
}

func (f *fakeFeed) SetSubscriptions([]stream.Subscription) {}
func (f *fakeFeed) Ticks() <-chan stream.Tick              { return f.ticks }
func (f *fakeFeed) Orders() <-chan stream.OrderUpdate      { return f.orders }
func (f *fakeFeed) States() <-chan stream.State            { return f.states }
func (f *fakeFeed) Close() error                           { return nil }
func (f *fakeFeed) price(last string) {
	f.ticks <- stream.Tick{Ref: stock, Level: stream.ModeDepth, Last: dec(last), Bid: dec(last), Ask: dec(last), ReceivedAt: time.Now()}
}

// fakeDisk is a store that can be slow. Only the engine's writer uses it.
type fakeDisk struct {
	*simDisk
	takes atomic.Int64 // nanoseconds
}

func (d *fakeDisk) Save(state store.State) error {
	time.Sleep(time.Duration(d.takes.Load()))
	return d.simDisk.Save(state)
}

// running is an engine at work in a synctest bubble.
type running struct {
	t *testing.T
	Engine
	server  *fakeServer
	feed    *fakeFeed
	disk    *fakeDisk
	signals chan os.Signal
	cancel  context.CancelFunc
	ended   chan error
	stop    chan struct{} // ends the prices
}

// run starts an engine with one stock open, and ends it after the test.
func run(t *testing.T, test func(r *running)) {
	synctest.Test(t, func(t *testing.T) {
		r := &running{
			t: t, server: &fakeServer{takes: 20 * time.Millisecond}, disk: &fakeDisk{simDisk: newSimDisk()},
			feed:    &fakeFeed{ticks: make(chan stream.Tick, 4096), orders: make(chan stream.OrderUpdate, 16), states: make(chan stream.State, 16)},
			signals: make(chan os.Signal, 1), ended: make(chan error, 1), stop: make(chan struct{}),
		}
		r.disk.takes.Store(int64(5 * time.Millisecond))
		standard := protection("10", "", "")
		e, err := New(Config{
			Gateway: r.server, Feed: r.feed, Store: r.disk, HideChart: true, Signals: r.signals,
			Start: Start{Symbol: stock.Symbol, Exchange: stock.Exchange, Product: market.ProductMIS, Protection: &standard},
		})
		if err != nil {
			t.Fatal(err)
		}
		r.Engine = e
		ctx, cancel := context.WithCancel(t.Context())
		r.cancel = cancel
		go func() { r.ended <- e.Run(ctx) }()
		r.feed.states <- stream.State{Status: stream.Connected, At: time.Now()}
		go func() {
			for {
				select {
				case <-r.stop:
					return
				case <-time.After(200 * time.Millisecond):
					r.feed.price("100")
				}
			}
		}()
		defer func() {
			cancel()
			<-e.Done()
			close(r.stop)
			time.Sleep(24 * time.Hour) // until every request that hangs has ended
		}()
		time.Sleep(2 * time.Second)
		test(r)
	})
}

func (r *running) send(command Command) {
	r.t.Helper()
	if !r.Send(command) {
		r.t.Fatalf("%T was not taken", command)
	}
	synctest.Wait()
}

func (r *running) buy() {
	r.send(PressEntry{Setup: r.Snapshot().Setup.Number, Contract: stock, Side: trade.Buy, ShownPrice: dec("100"), PressedAt: time.Now()})
}

func (r *running) key() market.Key { return market.NewKey(stock, market.ProductMIS) }

// open turns scalping on and buys one.
func (r *running) open() {
	r.t.Helper()
	r.turnOn()
	r.buy()
	time.Sleep(2 * time.Second)
	if p, ok := r.Snapshot().Position(r.key()); !ok || p.Stop.State != StopWorking || !p.Stop.StopPrice.Equal(dec("90")) {
		r.t.Fatalf("the position is %+v", p)
	}
}

func (r *running) turnOn() {
	r.t.Helper()
	r.send(TurnOn{Setup: r.Snapshot().Setup.Number})
	time.Sleep(time.Second)
	if a := r.Snapshot().Activation; !a.On {
		r.t.Fatalf("scalping is off: %+v", a)
	}
}

func (r *running) saved() store.State {
	r.t.Helper()
	state, err := r.disk.Load(trade.ModeLive)
	if err != nil {
		r.t.Fatal(err)
	}
	return state
}

// hasEnded waits for the end of Run and returns how long that took.
func (r *running) hasEnded() time.Duration {
	r.t.Helper()
	begun := time.Now()
	select {
	case <-r.Done():
	case <-time.After(time.Minute):
		r.t.Fatal("the engine did not end")
	}
	if err := <-r.ended; err != nil {
		r.t.Fatal(err)
	}
	if r.Send(TurnOff{}) {
		r.t.Error("a command was taken after the end")
	}
	return time.Since(begun)
}

func TestEngineRunsAStop(t *testing.T) {
	run(t, func(r *running) {
		r.open()
		r.feed.price("89")
		time.Sleep(3 * time.Second)
		if orders := r.server.placed(); len(orders) != 2 || orders[1].Side != trade.Sell {
			t.Errorf("the orders are %+v", orders)
		}
		if s := r.Snapshot(); len(s.Positions) != 0 || len(s.Alarms) != 0 {
			t.Errorf("there are positions %+v and alarms %+v", s.Positions, s.Alarms)
		}
	})
}

func TestSnapshotsKeepComingAndNotTooMany(t *testing.T) {
	run(t, func(r *running) {
		seen, last := 0, time.Now()
		for range 5000 { // for five seconds
			r.feed.ticks <- stream.Tick{Ref: stock, Level: stream.ModeDepth, Last: dec("100"), Bid: dec("100"), Ask: dec("100"), ReceivedAt: time.Now()}
			time.Sleep(time.Millisecond)
			select {
			case <-r.Changed():
				seen++
				last = time.Now()
			default:
			}
			if time.Since(last) > time.Second {
				t.Fatal("no snapshot for a second")
			}
		}
		if seen > 130 { // 20 a second, and one for each read that changes something
			t.Errorf("%d snapshots in five seconds", seen)
		}
		if age := time.Since(r.Snapshot().At); age > time.Second {
			t.Errorf("the snapshot is %v old", age)
		}
	})
}

func TestSendNeverWaitsAndKeepsRoomForExits(t *testing.T) {
	e, err := New(Config{Gateway: &fakeServer{}, Feed: &fakeFeed{}, Store: newSimDisk()})
	if err != nil {
		t.Fatal(err)
	}
	for i := range maxCommands {
		if !e.Send(PressEntry{}) {
			t.Fatalf("command %d was not taken", i+1)
		}
	}
	if e.Send(PressEntry{}) || e.Send(MoveStrike{}) {
		t.Error("a full queue took another command")
	}
	for _, command := range []Command{ClosePosition{}, HalvePosition{}, CloseAll{}, CancelAll{}, TurnOff{}, Reply{}, Quit{}} {
		if !e.Send(command) {
			t.Errorf("a full queue did not take %T", command)
		}
	}
	for range moreCommands - 7 {
		e.Send(ClosePosition{})
	}
	if e.Send(ClosePosition{}) {
		t.Error("the queue has no limit")
	}
	if e.Send(nil) {
		t.Error("nil was taken")
	}
}

func TestSignalSavesAndEnds(t *testing.T) {
	for name, end := range map[string]func(*running){
		"signal":                 func(r *running) { r.signals <- syscall.SIGHUP },
		"cancelled from outside": func(r *running) { r.cancel() },
	} {
		t.Run(name, func(t *testing.T) {
			run(t, func(r *running) {
				r.open()
				end(r)
				if took := r.hasEnded(); took > 100*time.Millisecond {
					t.Errorf("it took %v", took)
				}
				state := r.saved()
				if len(state.Positions) != 1 || state.Positions[0].Stop == nil || !state.Positions[0].Here.Equal(dec("1")) {
					t.Errorf("saved is %+v", state)
				}
				if len(r.server.placed()) != 1 {
					t.Error("an order was sent at the end")
				}
			})
		})
	}
}

func TestQuitEndsTheEngine(t *testing.T) {
	run(t, func(r *running) {
		r.open()
		r.send(Quit{})
		questions := r.Snapshot().Questions
		if len(questions) != 1 || questions[0].Kind != AskQuit {
			t.Fatalf("the questions are %+v", questions)
		}
		r.send(Reply{Question: questions[0].ID, Answer: AnswerClose})
		r.hasEnded()
		if orders := r.server.placed(); len(orders) != 2 {
			t.Errorf("the orders are %+v", orders)
		}
		if state := r.saved(); len(state.Positions) != 0 {
			t.Errorf("saved is %+v", state)
		}
	})
}

// An order that is open at the end is waited for, so that its id is saved, but
// not for long. Its request is never cut off.
func TestTheEndWaitsAMomentForOpenOrders(t *testing.T) {
	for name, test := range map[string]struct {
		takes, min, max time.Duration
		id              string
	}{
		"answered":     {time.Second, time.Second, 1100 * time.Millisecond, "order1"},
		"not answered": {20 * time.Second, lastWait, lastWait + 100*time.Millisecond, ""},
	} {
		t.Run(name, func(t *testing.T) {
			run(t, func(r *running) {
				requests := make(chan context.Context, 1)
				r.server.change(test.takes, func(method string, ctx context.Context) {
					if method == "PlaceMarket" {
						requests <- ctx
					}
				})
				r.turnOn()
				r.buy()
				r.signals <- syscall.SIGTERM
				if took := r.hasEnded(); took < test.min || took > test.max {
					t.Errorf("it took %v", took)
				}
				if state := r.saved(); len(state.Orders) != 1 || state.Orders[0].OrderID != test.id {
					t.Errorf("saved are %+v", state.Orders)
				}
				r.cancel()
				if order := <-requests; order.Err() != nil {
					t.Error("the order request was cut off")
				}
			})
		})
	}
}

// The answer to an order can still wait to be taken in when its request is over. What
// follows from it, such as a cancel, needs its time as well.
func TestTheEndTakesAnswersInBeforeItCountsOpenOrders(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := &engine{
			cfg: Config{Log: slog.New(slog.DiscardHandler)}, results: newQueue[result](), saves: newQueue[*save](), changed: make(chan struct{}, 1),
		}
		e.core = newCore(Config{Gateway: &fakeServer{}, Store: newSimDisk(), Log: e.cfg.Log}, time.Now())
		var finished []string
		follow := func(name string, next func()) job {
			done := func() {
				finished = append(finished, name)
				if next != nil {
					next()
				}
			}
			return job{name: name, order: true, last: true, failed: done, run: func(context.Context) func() {
				time.Sleep(300 * time.Millisecond)
				return done
			}}
		}
		// An answer that has arrived, with nothing open any more.
		e.results.put(result{name: "an order", apply: func() {
			e.core.do(follow("the cancel", func() { e.core.do(follow("the next", nil)) }))
		}}, 0)
		begun := time.Now()
		e.finish(t.Context())
		if want := []string{"the cancel", "the next"}; !slices.Equal(finished, want) {
			t.Errorf("finished %q, want %q", finished, want)
		}
		if took := time.Since(begun); took != 600*time.Millisecond {
			t.Errorf("it took %v", took)
		}
		time.Sleep(time.Minute)
	})
}

func TestDiskThatHangsDoesNotHoldUpTheEnd(t *testing.T) {
	run(t, func(r *running) {
		r.disk.takes.Store(int64(time.Hour))
		r.signals <- syscall.SIGTERM
		if took := r.hasEnded(); took > lastWait+100*time.Millisecond {
			t.Errorf("it took %v", took)
		}
	})
}

func TestSlowDisk(t *testing.T) {
	run(t, func(r *running) {
		r.open()
		time.Sleep(time.Second)
		r.disk.takes.Store(int64(2 * time.Second))
		r.buy()
		time.Sleep(time.Second)
		if n := len(r.server.placed()); n != 1 {
			t.Errorf("an entry was sent before it was saved: %d orders", n)
		}
		r.send(ClosePosition{Key: r.key(), PressedAt: time.Now()})
		time.Sleep(exitSave + 200*time.Millisecond)
		if n := len(r.server.placed()); n != 2 {
			t.Errorf("the close waited for the disk: %d orders", n)
		}
	})
}

// An entry that could not be saved in time is over: it does not leave when the disk
// answers after all.
func TestDiskThatAnswersLateSendsNoEntry(t *testing.T) {
	for _, takes := range []time.Duration{time.Second, 5 * time.Second, time.Minute} {
		run(t, func(r *running) {
			r.turnOn()
			r.disk.takes.Store(int64(takes))
			r.buy()
			time.Sleep(entrySave + 100*time.Millisecond)
			if s := r.Snapshot(); len(s.Orders) != 1 || s.Orders[0].State != OrderNotSent || !strings.Contains(s.Orders[0].Reason, "disk") {
				t.Errorf("a disk that takes %v: the orders are %+v", takes, s.Orders)
			}
			time.Sleep(5 * takes)
			if n := len(r.server.placed()); n != 0 {
				t.Errorf("a disk that takes %v: %d orders were sent", takes, n)
			}
		})
	}
}

// The timers stand still while the computer sleeps or the program is stopped. The disk
// can then seem to have answered in time when the press is long ago.
func TestEntryDoesNotLeaveAfterASleep(t *testing.T) {
	for name, test := range map[string]struct {
		ago   time.Duration
		entry bool
		sent  bool
	}{
		"an entry":              {0, true, true},
		"an entry after a stop": {time.Hour, true, false},
		"a close after a stop":  {time.Hour, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			e := &engine{cfg: Config{Log: slog.New(slog.DiscardHandler)}, results: newQueue[result]()}
			written := newSave(trade.ModeLive, nil, nil)
			written.finish(nil)
			var sent bool
			var why error
			j := job{name: "a test", order: true, after: written, run: func(context.Context) func() { sent = true; return func() {} }}
			if test.entry {
				j.decided, j.unsaved = time.Now().Round(0).Add(-test.ago), func(err error) { why = err }
			}
			e.work(t.Context(), j)
			for _, r := range e.results.take() {
				r.apply()
			}
			if sent != test.sent || (why == nil) != test.sent {
				t.Errorf("sent: %t, want %t; it says %v", sent, test.sent, why)
			}
		})
	}
}

// Only the newest of several waiting states is written, and everybody who waits
// for an older one goes on.
func TestWaitingStatesAreWrittenOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := &engine{results: newQueue[result](), saves: newQueue[*save]()}
		var written []string
		add := func(mode trade.Mode, name string) *save {
			s := newSave(mode, func() error {
				time.Sleep(time.Second)
				written = append(written, name)
				return errors.New(name)
			}, func(error) {})
			e.saves.put(s, 0)
			return s
		}
		go e.writeSaves()
		add(trade.ModeLive, "live 1")
		synctest.Wait()
		older := add(trade.ModeLive, "live 2")
		add(trade.ModeSandbox, "sandbox")
		add(trade.ModeUnknown, "settings 1")
		add(trade.ModeUnknown, "settings 2")
		add(trade.ModeLive, "live 3")
		e.saves.close()
		time.Sleep(time.Minute)
		synctest.Wait()
		if want := []string{"live 1", "sandbox", "settings 1", "settings 2", "live 3"}; !slices.Equal(written, want) {
			t.Errorf("written are %q, want %q", written, want)
		}
		<-older.written
		if older.err == nil || older.err.Error() != "live 3" {
			t.Errorf("the older one says %v", older.err)
		}
	})
}

func TestReadThatHangsIsCutOff(t *testing.T) {
	run(t, func(r *running) {
		r.open()
		var hung atomic.Bool
		r.server.change(0, func(method string, ctx context.Context) {
			if method == "Positions" && hung.CompareAndSwap(false, true) {
				<-ctx.Done()
			}
		})
		time.Sleep(readLimit + 3*time.Second)
		if !hung.Load() {
			t.Fatal("the position book was not read")
		}
		if p, _ := r.Snapshot().Position(r.key()); !p.Confirmed || time.Since(p.ReadAt) > 2*time.Second {
			t.Errorf("the position is %+v", p)
		}
	})
}

func TestPartThatFailsDoesNotStopTheRest(t *testing.T) {
	t.Run("a read", func(t *testing.T) {
		run(t, func(r *running) {
			r.open()
			var failures atomic.Int64
			r.server.change(0, func(method string, _ context.Context) {
				if method == "Positions" && failures.Add(1) <= 3 {
					panic("a fault")
				}
			})
			time.Sleep(5 * time.Second)
			r.feed.price("89")
			time.Sleep(3 * time.Second)
			if n := len(r.server.placed()); failures.Load() <= 3 || n != 2 {
				t.Errorf("after %d reads there are %d orders", failures.Load(), n)
			}
		})
	})
	t.Run("an order", func(t *testing.T) {
		run(t, func(r *running) {
			r.turnOn()
			r.server.change(0, func(method string, _ context.Context) {
				if method == "PlaceMarket" {
					panic("a fault")
				}
			})
			r.buy()
			time.Sleep(time.Second)
			s := r.Snapshot()
			if s.Activation.Off != OffFault || len(s.Orders) != 1 || s.Orders[0].State != OrderUnknown {
				t.Errorf("activation %+v, orders %+v", s.Activation, s.Orders)
			}
			if !slices.ContainsFunc(s.Alarms, func(a Alarm) bool { return a.Kind == AlarmFault }) {
				t.Errorf("the alarms are %+v", s.Alarms)
			}
		})
	})
	t.Run("the core", func(t *testing.T) {
		run(t, func(r *running) {
			r.open()
			r.Engine.(*engine).results.put(result{name: "a test", apply: func() { panic("a fault") }}, 0)
			synctest.Wait()
			s := r.Snapshot()
			if s.Activation.Off != OffFault || !slices.ContainsFunc(s.Alarms, func(a Alarm) bool { return a.Kind == AlarmFault }) {
				t.Errorf("activation %+v, alarms %+v", s.Activation, s.Alarms)
			}
			r.feed.price("89")
			time.Sleep(3 * time.Second)
			if n := len(r.server.placed()); n != 2 {
				t.Errorf("the stop does not work any more: %d orders", n)
			}
		})
	})
}

func TestRunWorksOnce(t *testing.T) {
	run(t, func(r *running) {
		if err := r.Run(t.Context()); err == nil {
			t.Error("Run worked twice")
		}
	})
}

func TestNewChecksTheConfiguration(t *testing.T) {
	bad := market.Protection{Stop: market.Offset{Value: dec("100"), Percent: true}}
	for name, test := range map[string]struct {
		change func(*Config)
		ok     bool
	}{
		"good":             {func(*Config) {}, true},
		"no gateway":       {func(c *Config) { c.Gateway = nil }, false},
		"no feed":          {func(c *Config) { c.Feed = nil }, false},
		"no store":         {func(c *Config) { c.Store = nil }, false},
		"limit below zero": {func(c *Config) { c.MaxLots = -1 }, false},
		"lots below zero":  {func(c *Config) { c.Start.Lots = -1 }, false},
		"too many lots":    {func(c *Config) { c.MaxLots, c.Start.Lots = 2, 3 }, false},
		"bad protection":   {func(c *Config) { c.Start.Protection = &bad }, false},
	} {
		cfg := Config{Gateway: &fakeServer{}, Feed: &fakeFeed{}, Store: newSimDisk()}
		test.change(&cfg)
		if _, err := New(cfg); (err == nil) != test.ok {
			t.Errorf("%s: the error is %v", name, err)
		}
	}
}
