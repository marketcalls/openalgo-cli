// Package e2e runs the whole scalper without its screen: the real engine, the
// real server link, live connection and state files, against the made-up server
// of internal/fakeoa. Time is the fake clock of a testing/synctest bubble.
//
// During every test a watcher compares the program with the server's true
// ledger ten times a second. It checks the property that comes before all
// others: the account never ends up with a position the trader did not ask for,
// and an open position always has a working stop or an alarm.
package e2e

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

const (
	// protectWithin is how long a position may be open before it must have a working
	// stop, or an alarm that says why not.
	protectWithin = 5 * time.Second
	// changeWithin is how long one may take over from the other.
	changeWithin = time.Second
)

// kase is what a test trades, and where.
type kase struct {
	ref  market.Ref
	mode trade.Mode
	lots int    // for each press
	size string // what one press buys
	last string // the price at the start
}

var (
	option    = kase{fakeoa.Call, trade.ModeLive, 1, "65", "100"}
	twoLots   = kase{fakeoa.Call, trade.ModeLive, 2, "130", "100"}
	sandbox   = kase{fakeoa.Call, trade.ModeSandbox, 1, "65", "100"}
	stock     = kase{fakeoa.Stock, trade.ModeLive, 10, "10", "1000"}
	perpetual = kase{fakeoa.Perpetual, trade.ModeLive, 2, "2", "95000"}
	coin      = kase{fakeoa.Coin, trade.ModeLive, 100, "0.001", "8000000"}
)

func (k kase) String() string {
	return strings.ReplaceAll(string(k.mode)+" "+k.ref.Symbol, " ", "_")
}

// rig is one trader with one account.
type rig struct {
	t      *testing.T
	kase   kase
	server *fakeoa.Server
	dir    string
	log    *logLines

	engine engine.Engine
	line   *line
	end    func()

	mu      sync.Mutex
	wanted  []wanted                 // the entries that were asked for
	running bool                     // false while the program does not run
	since   time.Time                // when the program last started, or woke up to something new
	naked   map[trade.Mode]time.Time // since when a position has had neither a stop nor an alarm
	broken  []string
}

// wanted is one entry the trader asked for. It allows one order.
type wanted struct {
	ref      market.Ref
	side     trade.Side
	quantity decimal.Decimal
	orderID  string // the order that used it
}

// play runs a test for each of the cases, all of them in their own bubbles.
func play(t *testing.T, cases []kase, test func(r *rig)) {
	t.Helper()
	for _, k := range cases {
		t.Run(k.String(), func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			synctest.Test(t, func(t *testing.T) {
				r := &rig{t: t, kase: k, server: fakeoa.New(fakeoa.Config{}), dir: dir, log: &logLines{}, naked: map[trade.Mode]time.Time{}}
				r.server.SetMode(k.mode)
				r.server.Move(k.ref, k.last)
				stop := make(chan struct{})
				var background sync.WaitGroup
				background.Go(func() { r.every(250*time.Millisecond, stop, r.tick) })
				background.Go(func() { r.every(100*time.Millisecond, stop, r.watch) })
				defer func() {
					close(stop)
					background.Wait()
					r.stop()
					r.server.Close()
					r.report()
				}()
				r.boot()
				test(r)
			})
		})
	}
}

func (r *rig) every(gap time.Duration, stop chan struct{}, do func()) {
	ticker := time.NewTicker(gap)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			do()
		case <-stop:
			return
		}
	}
}

// tick sends the current price again, as a market with trades does.
func (r *rig) tick() { r.server.SetPrice(r.kase.ref, r.server.Price(r.kase.ref)) }

// line is the network between one run of the program and the server. It can be
// cut, as when the program is killed.
type line struct {
	server *fakeoa.Server
	mu     sync.Mutex
	conns  []net.Conn
	dead   bool
}

func (l *line) dial(ctx context.Context, network, address string) (net.Conn, error) {
	conn, err := l.server.Dial(ctx, network, address)
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.dead {
		_ = conn.Close()
		return nil, errors.New("the program does not run")
	}
	l.conns = append(l.conns, conn)
	return conn, nil
}

func (l *line) cut() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.dead = true
	for _, conn := range l.conns {
		_ = conn.Close()
	}
}

// boot starts the program and waits until it is ready.
func (r *rig) boot() {
	r.t.Helper()
	disk, err := store.Open(r.dir, "account")
	if err != nil {
		r.t.Fatal(err)
	}
	r.line = &line{server: r.server}
	log := slog.New(slog.NewTextHandler(r.log, nil))
	feed := stream.Open(stream.SessionConfig{URL: r.server.StreamURL(), APIKey: fakeoa.Key, Dial: r.line.dial, Log: log})
	start := engine.Start{Symbol: r.kase.ref.Symbol, Exchange: r.kase.ref.Exchange, Lots: r.kase.lots, Protection: &market.Protection{Stop: offset("10%")}}
	if c, ok := market.ParseContract(r.kase.ref.Symbol); ok && c.Kind == market.KindOption {
		start.Symbol = c.Underlying
	}
	r.engine, err = engine.New(engine.Config{
		Gateway: trade.New(trade.Config{BaseURL: r.server.BaseURL(), APIKey: fakeoa.Key, Strategy: "scalp", Dial: r.line.dial}),
		Feed:    feed, Store: disk, Log: log, Start: start, MaxLots: 4 * r.kase.lots, HideChart: true, Signals: make(chan os.Signal),
	})
	if err != nil {
		r.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = r.engine.Run(ctx) }()
	r.end = func() {
		cancel()
		<-r.engine.Done()
		_ = feed.Close()
		_ = disk.Close()
	}
	r.set(true)
	r.wait(3)
}

func (r *rig) set(running bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.running, r.since = running, time.Now()
}

// calm gives the program time again, after something nobody could foresee.
func (r *rig) calm() { r.set(true) }

// stop ends the program the way SIGTERM does.
func (r *rig) stop() {
	if r.end != nil {
		r.set(false)
		r.end()
		r.end = nil
	}
}

// crash ends the program without a warning: only what is on disk at this moment
// is left, and nothing it still does reaches the server.
func (r *rig) crash() {
	r.t.Helper()
	left := filepath.Join(r.t.TempDir(), "left")
	if err := os.CopyFS(left, onlyFiles{os.DirFS(r.dir)}); err != nil {
		r.t.Fatal(err)
	}
	r.set(false)
	r.line.cut()
	r.end()
	r.end, r.dir = nil, left
}

// onlyFiles leaves out the lock.
type onlyFiles struct{ fs.FS }

func (f onlyFiles) ReadDir(name string) ([]fs.DirEntry, error) {
	entries, err := fs.ReadDir(f.FS, name)
	return slices.DeleteFunc(entries, func(e fs.DirEntry) bool { return strings.HasSuffix(e.Name(), ".lock") }), err
}

// ---------------------------------------------------------------------------
// What the trader does
// ---------------------------------------------------------------------------

func offset(text string) market.Offset {
	o, err := market.ParseOffset(text)
	if err != nil {
		panic(err)
	}
	return o
}

func dec(text string) decimal.Decimal { return decimal.RequireFromString(text) }

func (r *rig) wait(seconds float64) {
	time.Sleep(time.Duration(seconds * float64(time.Second)))
	synctest.Wait()
}

func (r *rig) until(what string, done func() bool) {
	r.t.Helper()
	for range 1200 {
		if done() {
			return
		}
		r.wait(0.05)
	}
	r.fail("never happened: %s", what)
}

func (r *rig) send(command engine.Command) {
	r.t.Helper()
	if !r.engine.Send(command) {
		r.fail("%T was not taken", command)
	}
}

// on turns scalping on.
func (r *rig) on() {
	r.t.Helper()
	r.send(engine.TurnOn{Setup: r.engine.Snapshot().Setup.Number})
	r.until("scalping to turn on", func() bool { return r.engine.Snapshot().Activation.On })
}

func (r *rig) want(side trade.Side, quantity decimal.Decimal) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.wanted = append(r.wanted, wanted{ref: r.kase.ref, side: side, quantity: quantity})
}

func (r *rig) press(side trade.Side) {
	r.t.Helper()
	r.want(side, dec(r.kase.size))
	r.send(engine.PressEntry{
		Setup: r.engine.Snapshot().Setup.Number, Contract: r.kase.ref, Side: side,
		ShownPrice: r.server.Price(r.kase.ref).Last, PressedAt: time.Now(),
	})
}

func (r *rig) buy()  { r.t.Helper(); r.press(trade.Buy) }
func (r *rig) sell() { r.t.Helper(); r.press(trade.Sell) }

// key returns the position on screen, or the one a press would open.
func (r *rig) key() market.Key {
	s := r.engine.Snapshot()
	for _, p := range s.Positions {
		if p.Key.Ref() == r.kase.ref && p.Mode == s.Mode {
			return p.Key
		}
	}
	return market.NewKey(r.kase.ref, s.Setup.Product)
}

func (r *rig) close() {
	r.t.Helper()
	r.send(engine.ClosePosition{Key: r.key(), PressedAt: time.Now()})
}
func (r *rig) half() { r.t.Helper(); r.send(engine.HalvePosition{Key: r.key(), PressedAt: time.Now()}) }

func (r *rig) reverse() {
	r.t.Helper()
	held := r.held(r.kase.mode)
	side := trade.Sell
	if held.IsNegative() {
		side = trade.Buy
	}
	r.want(side, held.Abs())
	r.send(engine.ReversePosition{Key: r.key(), ShownPrice: r.server.Price(r.kase.ref).Last, PressedAt: time.Now()})
}

func (r *rig) protect(stop, target, trail string) {
	r.t.Helper()
	var p market.Protection
	for _, f := range []struct {
		text   string
		offset *market.Offset
	}{{stop, &p.Stop}, {target, &p.Target}, {trail, &p.Trail}} {
		if f.text != "" {
			*f.offset = offset(f.text)
		}
	}
	r.send(engine.SetProtection{Key: r.key(), Protection: p})
	r.wait(0.1)
}

func (r *rig) answer(kind engine.QuestionKind, answer engine.Answer) {
	r.t.Helper()
	var id uint64
	r.until("the question "+string(kind), func() bool {
		for _, q := range r.engine.Snapshot().Questions {
			if q.Kind == kind {
				id = q.ID
			}
		}
		return id != 0
	})
	r.send(engine.Reply{Question: id, Answer: answer})
}

// move changes the price by a factor, such as 0.85.
func (r *rig) move(factor string) {
	last := r.server.Price(r.kase.ref).Last.Mul(dec(factor)).Round(0)
	r.server.Move(r.kase.ref, last.String())
}

// open turns scalping on and buys once.
func (r *rig) open() {
	r.t.Helper()
	r.on()
	r.buy()
	r.wait(3)
	r.wantHeld(r.kase.size)
	r.wantStop(engine.StopWorking)
}

// ---------------------------------------------------------------------------
// What is checked
// ---------------------------------------------------------------------------

// held is the true position.
func (r *rig) held(mode trade.Mode) decimal.Decimal {
	total := decimal.Zero
	for _, h := range r.server.Positions(mode) {
		if h.Ref == r.kase.ref {
			total = total.Add(h.Quantity)
		}
	}
	return total
}

// wantHeld checks the true position, and that the screen agrees.
func (r *rig) wantHeld(want string) {
	r.t.Helper()
	held, coins := r.held(r.kase.mode), r.kase.ref == fakeoa.Coin
	if coins {
		// The broker keeps a part of what is bought as its fee, and less than a step
		// of it cannot be sold.
		step := dec("0.00002")
		if held.Sub(dec(want)).Abs().GreaterThan(step) {
			r.fail("the wallet holds %s, want about %s", held, want)
		}
	} else if !held.Equal(dec(want)) {
		r.fail("the account holds %s, want %s", held, want)
	}
	shown := decimal.Zero
	if p, ok := r.position(); ok {
		shown = p.Quantity
	}
	if !shown.Equal(dec(want)) {
		r.fail("the screen shows %s, want %s", shown, want)
	}
}

func (r *rig) position() (engine.Position, bool) { return r.engine.Snapshot().Position(r.key()) }

func (r *rig) wantStop(state engine.StopState) engine.Stop {
	r.t.Helper()
	p, _ := r.position()
	if p.Stop.State != state {
		r.fail("the stop is %+v, want state %d", p.Stop, state)
	}
	return p.Stop
}

func (r *rig) hasAlarm(kind engine.AlarmKind) bool {
	return slices.ContainsFunc(r.engine.Snapshot().Alarms, func(a engine.Alarm) bool { return a.Kind == kind })
}

func (r *rig) wantAlarm(kind engine.AlarmKind) {
	r.t.Helper()
	if !r.hasAlarm(kind) {
		r.fail("no alarm %q", kind)
	}
}

func (r *rig) wantNoAlarm() {
	r.t.Helper()
	if alarms := r.engine.Snapshot().Alarms; len(alarms) > 0 {
		r.fail("unexpected alarms: %+v", alarms)
	}
}

func (r *rig) wantOff(reason engine.OffReason) {
	r.t.Helper()
	if a := r.engine.Snapshot().Activation; a.On || a.Off != reason {
		r.fail("activation is %+v, want off because of %q", a, reason)
	}
}

func (r *rig) wantMessage(part string) {
	r.t.Helper()
	if !strings.Contains(r.log.String(), part) {
		r.fail("nobody said %q", part)
	}
}

// sent counts the order requests that reached the server.
func (r *rig) sent(path string) int { return len(r.server.Requests(path)) }

func (r *rig) wantSent(entries, closes int) {
	r.t.Helper()
	if e, c := r.sent("/placeorder"), r.sent("/placesmartorder"); e != entries || c != closes {
		r.fail("%d plain orders and %d closes were sent, want %d and %d", e, c, entries, closes)
	}
}

func (r *rig) fail(format string, args ...any) {
	r.t.Helper()
	var b strings.Builder
	fmt.Fprintf(&b, format, args...)
	s := r.engine.Snapshot()
	fmt.Fprintf(&b, "\nmode %s, %+v\n", s.Mode, s.Activation)
	for _, p := range s.Positions {
		fmt.Fprintf(&b, "position %s %s %s at %s, stop %+v, %s\n", p.Mode, p.Key.Symbol, p.Quantity, p.Entry, p.Stop, p.Busy)
	}
	for _, a := range s.Alarms {
		fmt.Fprintf(&b, "alarm %s %s: %s\n", a.Kind, a.Title, a.Text)
	}
	for _, q := range s.Questions {
		fmt.Fprintf(&b, "question %s: %s\n", q.Kind, q.Title)
	}
	for _, mode := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		for _, o := range r.server.Orders(mode) {
			fmt.Fprintf(&b, "%s order %s %s %s %s: %s, filled %s\n", mode, o.ID, o.Side, o.Quantity, o.PriceType, o.StatusText, o.Filled.Decimal)
		}
	}
	r.t.Fatalf("%s%s", b.String(), r.log)
}

func (r *rig) report() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.broken) > 0 {
		r.t.Errorf("rules were broken:\n%s\n%s", strings.Join(r.broken, "\n"), r.log)
	}
}

// ---------------------------------------------------------------------------
// The watcher
// ---------------------------------------------------------------------------

func (r *rig) breaks(format string, args ...any) {
	text := time.Now().Format("05.000 ") + fmt.Sprintf(format, args...)
	if len(r.broken) < 10 {
		r.broken = append(r.broken, text)
	}
}

// watch compares the program with the true ledger.
func (r *rig) watch() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, mode := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		r.checkTrades(mode)
		r.checkLimits(mode)
		r.checkStop(mode)
	}
}

// checkTrades follows every trade. One that opens a position, makes it larger or
// turns it must belong to an entry the trader asked for.
func (r *rig) checkTrades(mode trade.Mode) {
	ours := map[string]bool{}
	for _, o := range r.server.Orders(mode) {
		ours[o.ID] = o.Strategy == "scalp"
	}
	held := decimal.Zero
	for _, t := range r.server.Trades(mode) {
		was := held
		held = held.Add(t.Side.Signed(t.Quantity))
		smaller := !was.IsZero() && held.Abs().LessThan(was.Abs()) && !held.Mul(was).IsNegative()
		if !ours[t.OrderID] || smaller || r.allowed(mode, t) {
			continue
		}
		r.breaks("%s order %s turned %s into %s, and nobody asked for it", t.Side, t.OrderID, was, held)
	}
}

// checkLimits checks that no fill is beyond the limit of its order, and that there is never
// more than one open limit entry.
func (r *rig) checkLimits(mode trade.Mode) {
	limits, open := map[string]decimal.Decimal{}, 0
	for _, o := range r.server.Orders(mode) {
		if o.PriceType == trade.PriceLimit {
			limits[o.ID] = o.Limit
			if !o.Status.Ended() {
				open++
			}
		}
	}
	if open > 1 {
		r.breaks("%d limit entries are open in %s mode", open, mode)
	}
	for _, t := range r.server.Trades(mode) {
		if limit, limited := limits[t.OrderID]; limited && t.Side.Signed(t.Price.Sub(limit)).IsPositive() {
			r.breaks("%s order %s filled at %s, beyond its limit %s", t.Side, t.OrderID, t.Price, limit)
		}
	}
}

// allowed uses up the press that asked for an order.
func (r *rig) allowed(mode trade.Mode, t trade.Trade) bool {
	id := string(mode) + t.OrderID
	if slices.ContainsFunc(r.wanted, func(w wanted) bool { return w.orderID == id }) {
		return true
	}
	quantity := decimal.Zero
	for _, o := range r.server.Orders(mode) {
		if o.ID == t.OrderID {
			quantity = o.Quantity
		}
	}
	for i, w := range r.wanted {
		if w.orderID == "" && w.ref == t.Ref && w.side == t.Side && w.quantity.Equal(quantity) {
			r.wanted[i].orderID = id
			return true
		}
	}
	return false
}

// checkStop checks that what is open is protected, or that an alarm says why not.
func (r *rig) checkStop(mode trade.Mode) {
	opened, open := time.Time{}, false
	held := decimal.Zero
	for _, t := range r.server.Trades(mode) {
		held = held.Add(t.Side.Signed(t.Quantity))
	}
	if r.kase.ref == fakeoa.Coin && held.LessThan(dec("0.00002")) {
		held = decimal.Zero // the rest cannot be sold
	}
	if !held.IsZero() {
		for _, o := range r.server.Orders(mode) {
			if o.Filled.Decimal.IsPositive() {
				opened, open = o.PlacedAt, true
			}
		}
	}
	if opened.Before(r.since) {
		opened = r.since
	}
	if !open || !r.running || time.Since(opened) < protectWithin {
		delete(r.naked, mode)
		return
	}
	s := r.engine.Snapshot()
	if time.Since(s.At) > 2*time.Second {
		r.breaks("the engine stands still")
	}
	safe := slices.ContainsFunc(s.Alarms, func(a engine.Alarm) bool { return a.Key.Ref() == r.kase.ref })
	for _, p := range s.Positions {
		if p.Key.Ref() != r.kase.ref || p.Mode != mode {
			continue
		}
		switch p.Stop.State {
		case engine.StopProvisional, engine.StopWorking, engine.StopClosing, engine.StopAtBroker:
			safe = safe || p.Quantity.Sign() == held.Sign()
		}
	}
	since, waiting := r.naked[mode]
	switch {
	case safe:
		delete(r.naked, mode)
	case !waiting:
		r.naked[mode] = time.Now()
	case time.Since(since) >= changeWithin:
		r.breaks("%s is open in %s mode without a working stop or an alarm", held, mode)
	}
}

// logLines keeps the log of the program for a failed test.
type logLines struct {
	mu   sync.Mutex
	text strings.Builder
}

func (l *logLines) Write(line []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(line)
}

func (l *logLines) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.String()
}
