package engine

import (
	"container/heap"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// The instruments of the simulated server.
var (
	nifty  = market.Ref{Exchange: "NSE_INDEX", Symbol: "NIFTY"}
	call   = market.Ref{Exchange: "NFO", Symbol: "NIFTY29DEC2624500CE"}
	put    = market.Ref{Exchange: "NFO", Symbol: "NIFTY29DEC2624500PE"}
	stock  = market.Ref{Exchange: "NSE", Symbol: "SBIN"}
	perp   = market.Ref{Exchange: "CRYPTO", Symbol: "BTCUSDFUT"}
	coin   = market.Ref{Exchange: "CRYPTO", Symbol: "BTCINR"}
	tiny   = market.Ref{Exchange: "CRYPTO", Symbol: "PEPEUSDFUT"}
	noLot  = market.Ref{Exchange: "NSE", Symbol: "NOLOT"}
	secs   = func(n float64) time.Duration { return time.Duration(n * float64(time.Second)) }
	expiry = func() market.Date { d, _ := market.ParseExpiry("29DEC26"); return d }()
)

func instruments() map[market.Ref]market.Instrument {
	list := map[market.Ref]market.Instrument{}
	add := func(ref market.Ref, typ, lot, tick, freeze string) {
		list[ref] = market.NewInstrument(market.Row{
			Symbol: ref.Symbol, Exchange: ref.Exchange, Type: typ,
			LotSize: optional(lot), TickSize: optional(tick), FreezeQty: optional(freeze),
		})
	}
	for strike := 24000; strike <= 25000; strike += 50 {
		for _, right := range []string{"CE", "PE"} {
			add(market.Ref{Exchange: "NFO", Symbol: fmt.Sprintf("NIFTY29DEC26%d%s", strike, right)}, right, "65", "0.05", "1755")
		}
	}
	add(nifty, "INDEX", "", "0.05", "")
	add(stock, "EQ", "1", "0.05", "")
	add(noLot, "EQ", "", "0.05", "")
	add(perp, "PERPFUT", "0.001", "0.1", "")
	add(coin, "SPOT", "0.0001", "1", "")
	add(tiny, "PERPFUT", "1", "0.0000001", "")
	return list
}

// ---------------------------------------------------------------------------
// The clock
// ---------------------------------------------------------------------------

type event struct {
	at     time.Time
	number int
	run    func()
}

type eventHeap []event

func (h eventHeap) Len() int { return len(h) }
func (h eventHeap) Less(i, j int) bool {
	return h[i].at.Before(h[j].at) || h[i].at.Equal(h[j].at) && h[i].number < h[j].number
}
func (h eventHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *eventHeap) Push(x any)   { *h = append(*h, x.(event)) }
func (h *eventHeap) Pop() any {
	old := *h
	last := old[len(old)-1]
	*h = old[:len(old)-1]
	return last
}

// bench runs a core against a simulated server, broker and disk on a clock of
// its own. Everything happens in one goroutine, in an order that depends only on
// the inputs, so a whole session takes milliseconds and can be repeated.
type bench struct {
	t      testing.TB
	core   *core
	server *simServer
	disk   *simDisk
	now    time.Time
	events eventHeap
	count  int
	run    int // which start of the program this is; answers for an earlier one are lost

	cfg       Config
	presses   []*pressed
	broken    []string                   // rules that were broken
	counted   map[string]decimal.Decimal // what the count of the day has of every order
	log       []string
	calls     map[string]int // how often each kind of request was made
	ticking   bool
	refused   bool // the live connection does not come up
	asleep    bool
	dead      bool // the program does not run
	saveTakes time.Duration
	written   map[*save]time.Time // when each write to disk is over
	diskFree  time.Time           // when the last of them is
	missed    []func()            // what arrived during a sleep
	gaveUp    map[*order]bool     // limit entries the program has gone on without
}

// pressed is an entry the trader asked for. It allows one order.
type pressed struct {
	at       time.Time
	ref      market.Ref
	side     trade.Side
	quantity decimal.Decimal
	reverse  bool
	used     bool
	cap      market.Offset // of limit entries, when it was pressed
}

var ist = market.Lookup("NFO").Location

type benchOption func(*bench)

func withStart(start Start) benchOption    { return func(b *bench) { b.cfg.Start = start } }
func withMode(mode trade.Mode) benchOption { return func(b *bench) { b.server.mode = mode } }
func with(change func(*bench)) benchOption { return change }

// newBench returns a program that has started, with the call and the put of
// NIFTY 24500 on screen, a live price for both, and scalping off.
func newBench(t testing.TB, options ...benchOption) *bench {
	b := &bench{t: t, now: time.Date(2026, 12, 24, 10, 0, 0, 0, ist), ticking: true, saveTakes: 5 * time.Millisecond, written: map[*save]time.Time{}, calls: map[string]int{}, gaveUp: map[*order]bool{}, counted: map[string]decimal.Decimal{}}
	b.disk = newSimDisk()
	b.server = newSimServer(b)
	standard := protection("10", "20", "")
	b.cfg = Config{
		Gateway: b.server, Store: b.disk, MaxLots: DefaultMaxLots, HideChart: true, coinLimits: true,
		Log:   slog.New(slog.NewTextHandler((*benchLog)(b), &slog.HandlerOptions{Level: slog.LevelInfo})),
		Start: Start{Symbol: "NIFTY", Exchange: "NFO", Product: market.ProductNRML, Protection: &standard},
	}
	for _, option := range options {
		option(b)
	}
	b.boot()
	b.wait(2)
	return b
}

func (b *bench) note(format string, args ...any) {
	b.log = append(b.log, b.now.Format("05.000 ")+fmt.Sprintf(format, args...))
}

type benchLog bench

func (b *benchLog) Write(line []byte) (int, error) {
	b.log = append(b.log, b.now.Format("05.000 ")+strings.TrimSpace(string(line)))
	if text := string(line); b.server.fee.IsPositive() && (strings.Contains(text, "too little to sell") || strings.Contains(text, "is closed")) {
		// What the fee left of the last step cannot be sold.
		account := b.server.accounts[trade.ModeLive]
		if rest := account.held(coin); rest.LessThan(b.server.list[coin].LotSize.Mul(decimal.NewFromInt(2))) {
			account.left = account.left.Add(rest)
		}
	}
	return len(line), nil
}

// boot starts the program, as after a restart when it ran before.
func (b *bench) boot() {
	b.run, b.dead = b.run+1, false
	b.core = newCore(b.cfg, b.now)
	b.server.subscribed = nil
	b.step(b.core.start)
	if !b.refused {
		b.step(func() { b.core.connection(stream.State{Status: stream.Connected, At: b.now}) })
	}
	run := b.run
	var beat, ticks func()
	beat = func() {
		if run == b.run {
			if !b.asleep {
				b.step(func() {})
			}
			b.after(50*time.Millisecond, beat)
		}
	}
	ticks = func() {
		if run == b.run {
			if b.ticking && !b.asleep {
				b.tickAll()
			}
			b.after(200*time.Millisecond, ticks)
		}
	}
	b.after(50*time.Millisecond, beat)
	b.after(20*time.Millisecond, ticks)
}

// kill ends the program without a warning; boot starts it again.
func (b *bench) kill() {
	for mode, account := range b.server.accounts {
		for _, o := range account.orders {
			// What is saved does not say in which mode to look for it.
			o.lost = o.lost || o.mode != o.meant && b.core.byID[orderKey{mode, o.ID}] == nil || b.unsaved(o) ||
				b.disk.broken != nil || b.core.damaged[mode] != nil
		}
	}
	b.run, b.dead = b.run+1, true
}

// unsaved reports whether the disk was too slow or too broken to note an exit.
// After a restart nobody knows of it.
func (b *bench) unsaved(o *simOrder) bool {
	state, _ := b.disk.Load(o.meant)
	return o.exit && (!o.Status.Ended() || state.SavedAt.Before(o.sentAt)) && !slices.ContainsFunc(state.Orders, func(saved store.Order) bool {
		return saved.Ref == o.Ref && saved.Side == o.Side && saved.Purpose != givenUp && (saved.OrderID == "" || saved.OrderID == o.ID)
	})
}

func (b *bench) after(d time.Duration, run func()) {
	b.count++
	heap.Push(&b.events, event{b.now.Add(d), b.count, run})
}

// wait lets a number of seconds pass.
func (b *bench) wait(seconds float64) {
	end := b.now.Add(secs(seconds))
	for len(b.events) > 0 && !b.events[0].at.After(end) {
		next := heap.Pop(&b.events).(event)
		b.now = next.at
		next.run()
	}
	b.now = end
}

// until lets time pass until something is true, and fails after 60 seconds.
func (b *bench) until(what string, ok func() bool) {
	b.t.Helper()
	for range 6000 {
		if ok() {
			return
		}
		b.wait(0.01)
	}
	b.fail("never happened: %s", what)
}

func (b *bench) fail(format string, args ...any) {
	b.t.Helper()
	b.t.Fatalf("%s\n%s", fmt.Sprintf(format, args...), strings.Join(b.log, "\n"))
}

// step lets the core work and carries out what it wants done.
func (b *bench) step(run func()) {
	if b.dead {
		return
	}
	if b.asleep {
		b.missed = append(b.missed, run)
		return
	}
	b.core.step(b.now, "a test", run)
	b.checkCount()
	b.act()
	for _, o := range b.core.ghosts {
		if o.limited() {
			b.gaveUp[o] = true
		}
	}
}

func (b *bench) act() {
	out := b.core.out
	b.core.out = effects{}
	run := b.run
	for _, s := range out.saves {
		b.diskFree = later(b.now.Add(b.saveTakes), b.diskFree) // one after the other
		b.written[s] = b.diskFree
		b.after(b.diskFree.Sub(b.now), func() {
			s.finish(s.run())
			if run == b.run {
				b.step(func() { s.done(s.err) })
			}
		})
	}
	for _, j := range out.jobs {
		if why := b.core.limitWhy(); j.unsaved != nil && why != "" {
			b.breaks("an entry is sent although %s", why)
		}
		b.launch(j)
	}
	if out.subscribe {
		b.server.subscribed = out.subscriptions
	}
	if b.core.fault != "" {
		b.breaks("panic: %s", b.core.fault)
		b.core.fault = ""
	}
}

func (b *bench) breaks(format string, args ...any) {
	text := b.now.Format("05.000 ") + fmt.Sprintf(format, args...)
	b.broken = append(b.broken, text)
	b.log = append(b.log, "BROKEN "+text)
}

// launch carries a request to the server and the answer back.
func (b *bench) launch(j job) {
	b.calls[j.name]++
	fate := b.server.fateOf(j)
	fate.unread = !b.core.ordersKnown[otherMode(b.core.mode)]
	run := b.run
	start := func() {
		sent := b.now
		b.after(fate.uplink, func() {
			if run != b.run && fate.uplink > time.Second {
				return // the program ended before the request had left
			}
			b.server.request, b.server.fate, b.server.sentAt = j.name, fate, sent
			apply := j.run(context.Background())
			b.after(fate.reply, func() {
				if run == b.run {
					b.step(apply)
				}
			})
		})
	}
	if j.after == nil {
		start()
		return
	}
	patience := exitSave
	if j.unsaved != nil {
		patience = entrySave
	}
	takes := b.written[j.after].Sub(b.now)
	var saved func()
	saved = func() {
		if run != b.run {
			return
		}
		if b.asleep {
			b.after(60*time.Millisecond, saved) // nothing runs now
			return
		}
		err := j.after.err
		if takes > patience {
			err = fmt.Errorf("the disk did not answer in time")
		}
		if err == nil && j.unsaved != nil && b.now.Sub(j.decided) > entrySave {
			err = fmt.Errorf("that took too long, press again")
		}
		if err != nil && j.unsaved != nil {
			b.step(func() { j.unsaved(err) })
			return
		}
		start()
	}
	b.after(min(takes, patience), saved)
}

// ---------------------------------------------------------------------------
// What the trader does and sees
// ---------------------------------------------------------------------------

func (b *bench) send(command Command) {
	b.note("key %+v", command)
	b.step(func() { b.core.handle(command) })
}

func (b *bench) snapshot() *Snapshot {
	b.core.now = b.now
	return b.core.snapshot()
}

// turnOn turns scalping on and fails when that does not work.
func (b *bench) turnOn() {
	b.t.Helper()
	b.send(TurnOn{Setup: b.core.setup.number})
	b.wait(0.5)
	if !b.core.on {
		b.fail("scalping did not turn on: %s", b.core.blocked())
	}
}

// press presses an arrow key for a contract on screen.
func (b *bench) press(ref market.Ref, side trade.Side) {
	quantity, _ := b.core.instrument(ref).Quantity(b.core.setup.lots)
	b.presses = append(b.presses, &pressed{at: b.now, ref: ref, side: side, quantity: quantity, cap: b.core.entryCap})
	b.send(PressEntry{
		Setup: b.core.setup.number, Contract: ref, Side: side,
		ShownPrice: b.server.prices[ref].last, PressedAt: b.now,
	})
}

func (b *bench) buy()  { b.press(call, trade.Buy) }
func (b *bench) sell() { b.press(call, trade.Sell) }

func (b *bench) key(ref market.Ref) market.Key { return market.NewKey(ref, b.core.setup.product) }

func (b *bench) close(ref market.Ref) { b.send(ClosePosition{Key: b.key(ref), PressedAt: b.now}) }
func (b *bench) half(ref market.Ref)  { b.send(HalvePosition{Key: b.key(ref), PressedAt: b.now}) }
func (b *bench) reverse(ref market.Ref) {
	b.presses = append(b.presses, &pressed{at: b.now, ref: ref, reverse: true, cap: b.core.entryCap})
	b.send(ReversePosition{Key: b.key(ref), PressedAt: b.now, ShownPrice: b.server.prices[ref].last})
}

// open turns scalping on and buys one lot of the call, filled at 100.
func (b *bench) open() {
	b.t.Helper()
	b.turnOn()
	b.buy()
	b.wait(3)
	b.wantHeld(call, 65)
	if s := b.stop(call); s.State != StopWorking || !s.StopPrice.Equal(dec("90")) {
		b.fail("the stop is %+v, want it working at 90", s)
	}
}

// limits makes entries limit orders with this cap, which only works with scalping off.
func (b *bench) limits(text string) {
	b.t.Helper()
	limit, err := market.ParseOffset(text)
	if err != nil {
		b.t.Fatal(err)
	}
	b.send(SetEntryCap{Cap: limit})
	b.wait(0.1)
	if got := b.core.entryCap; got.String() != limit.String() {
		b.fail("the cap is %q, want %q", got, limit)
	}
}

// openLimit turns scalping on with a cap of 2% and presses to buy two lots. The ask is
// 100.05, so the limit is 102.05.
func (b *bench) openLimit(fates ...fate) {
	b.t.Helper()
	b.limits("2%")
	b.send(ChangeLots{By: 1})
	b.turnOn()
	b.server.next = fates
	b.buy()
}

func (b *bench) contract(ref market.Ref) *contract { return b.core.find(b.server.mode, b.key(ref)) }

func (b *bench) stop(ref market.Ref) Stop {
	p, _ := b.snapshot().Position(b.key(ref))
	return p.Stop
}

func (b *bench) hasAlarm(kind AlarmKind) bool {
	return slices.ContainsFunc(b.snapshot().Alarms, func(a Alarm) bool { return a.Kind == kind })
}

func (b *bench) wantAlarm(kind AlarmKind) {
	b.t.Helper()
	if !b.hasAlarm(kind) {
		b.fail("no alarm %q, only %+v", kind, b.snapshot().Alarms)
	}
}

func (b *bench) wantNoAlarm() {
	b.t.Helper()
	if alarms := b.snapshot().Alarms; len(alarms) > 0 {
		b.fail("unexpected alarms: %+v", alarms)
	}
}

func (b *bench) question(kind QuestionKind) (Question, bool) {
	for _, q := range b.core.questions {
		if q.Kind == kind {
			return q, true
		}
	}
	return Question{}, false
}

func (b *bench) answer(kind QuestionKind, answer Answer) {
	b.t.Helper()
	q, ok := b.question(kind)
	if !ok {
		b.fail("no question %q, only %+v", kind, b.core.questions)
	}
	b.send(Reply{Question: q.ID, Answer: answer})
}

// wantHeld checks the true position at the broker.
func (b *bench) wantHeld(ref market.Ref, quantity float64) {
	b.t.Helper()
	if held := b.server.account().held(ref); !held.Equal(decimal.NewFromFloat(quantity)) {
		b.fail("the account holds %s of %s, want %v", held, ref.Symbol, quantity)
	}
	b.wantNothingBroken()
}

func (b *bench) wantNothingBroken() {
	b.t.Helper()
	if len(b.broken) > 0 {
		b.fail("broken: %s", strings.Join(b.broken, "; "))
	}
}

// wantSent checks the order requests that reached the server, such as
// "entry BUY 65" or "close CLOSE".
func (b *bench) wantSent(want ...string) {
	b.t.Helper()
	if !slices.Equal(b.server.requests, want) {
		b.fail("sent %q, want %q", b.server.requests, want)
	}
	b.wantNothingBroken()
}

// wantMessage checks that something was said to the trader.
func (b *bench) wantMessage(part string) {
	b.t.Helper()
	for _, line := range b.log {
		if strings.Contains(line, part) {
			return
		}
	}
	b.fail("nobody said %q", part)
}

func (b *bench) wantNoMessage(part string) {
	b.t.Helper()
	for _, line := range b.log {
		if strings.Contains(line, part) {
			b.fail("said %q", line)
		}
	}
}

func (b *bench) wantOff(reason OffReason) {
	b.t.Helper()
	s := b.snapshot()
	if s.Activation.On || s.Activation.Off != reason || s.Activation.OffText == "" {
		b.fail("activation is %+v, want off because of %q", s.Activation, reason)
	}
}

// ---------------------------------------------------------------------------
// Prices
// ---------------------------------------------------------------------------

type simPrice struct{ last, bid, ask decimal.Decimal }

// price sets the price of an instrument and sends it at once.
func (b *bench) price(ref market.Ref, last string) {
	b.server.setPrice(ref, dec(last))
	b.tick(ref)
}

func (b *bench) tick(ref market.Ref) {
	for _, s := range b.server.subscribed {
		if s.Ref != ref || b.server.feedDown || b.server.silent[ref] {
			continue
		}
		p := b.server.prices[ref]
		levels := []stream.Level{s.Level}
		if s.Level == stream.ModeDepth {
			// The live connection asks for the quotes as well, and many servers send
			// each price at both levels.
			levels = []stream.Level{stream.ModeQuote, stream.ModeDepth}
		}
		for _, level := range levels {
			t := stream.Tick{Ref: ref, Level: level, Last: p.last, ReceivedAt: b.now}
			if level != stream.ModeLTP && !b.server.noBook[ref] {
				t.Bid, t.Ask = p.bid, p.ask
			}
			if level == stream.ModeDepth && !b.server.noBook[ref] {
				t.Bids, t.Asks = []trade.Level{}, []trade.Level{}
				if p.bid.IsPositive() {
					t.Bids = append(t.Bids, trade.Level{Price: p.bid, Quantity: dec("100")})
				}
				if p.ask.IsPositive() {
					t.Asks = append(t.Asks, trade.Level{Price: p.ask, Quantity: dec("100")})
				}
			}
			b.core.price(b.now, t)
			b.act()
		}
	}
}

func (b *bench) tickAll() {
	for _, s := range slices.Clone(b.server.subscribed) {
		b.tick(s.Ref)
	}
}

// book sets the last price and both sides of the order book apart, and sends them. A
// side can be "", which means that nobody is there.
func (b *bench) book(ref market.Ref, last, bid, ask string) {
	side := func(text string) decimal.Decimal {
		if text == "" {
			return decimal.Zero
		}
		return dec(text)
	}
	b.server.setBook(ref, simPrice{last: dec(last), bid: side(bid), ask: side(ask)})
	b.tick(ref)
}

// ---------------------------------------------------------------------------
// The server and the broker
// ---------------------------------------------------------------------------

// fate is what happens to one request. The zero value of a field is the normal
// case.
type fate struct {
	uplink time.Duration // until the server works on it
	reply  time.Duration // from then until the answer

	unknown    bool          // the answer says nothing; the order is placed all the same
	notPlaced  bool          // together with unknown: it is not
	placeAfter time.Duration // together with unknown: it is placed this long after the answer
	notSent    bool
	queued     bool
	wrongMode  bool   // placed in the other mode
	unread     bool   // the program had not read the orders of the other mode by then
	junkID     string // the answer has this id instead of the real one

	reject   bool
	reason   string
	fillsAt  time.Duration // how long after being placed it fills; 0 means 40 ms
	parts    []float64     // shares that fill, one after the other; nil means all of it at once
	bookLag  time.Duration // from a fill until the position book shows it; 0 means 80 ms
	noPush   bool          // no order updates
	early    bool          // the update arrives before the answer
	noFilled bool          // the status and the update do not say how much filled
	noPrice  bool          // nobody says the price
	unlisted bool          // status calls and the order book do not show it
	stuck    bool          // it cannot be cancelled
	ending   time.Duration // how much longer than usual a cancel takes
	// zeroFilled: once it is cancelled, the server says that nothing filled, whatever did.
	// Many brokers do, but the sandbox never.
	zeroFilled bool
	// hides: from the first fill on, the position book and the trade book are empty for
	// this long, without an error.
	hides time.Duration

	trigger decimal.Decimal // of a stop order
	limit   decimal.Decimal // of a limit order
}

type simOrder struct {
	trade.Order
	fate   fate
	mode   trade.Mode
	meant  trade.Mode // the mode the program wanted it in
	exit   bool       // it closes something at once
	stop   bool       // it is a stop at the broker
	sentAt time.Time
	run    int // which start of the program sent it
	// crossed: it was a full close, and the server used an old book for it although
	// the program could not see that.
	crossed bool
	// waiting is what of a limit order would fill at once if the price allowed it.
	waiting decimal.Decimal
	lost    bool // nothing can tell the program of this order, or that it reached the wrong mode
	trades  []trade.Trade
	traded  []time.Time // when each of them was made
}

// lost reports whether the account holds something from a lost order.
func (a *simAccount) lost(ref market.Ref) bool {
	return slices.ContainsFunc(a.orders, func(o *simOrder) bool { return o.Ref == ref && o.lost })
}

// closing reports whether an order that closes something is still working.
func (a *simAccount) closing(ref market.Ref) bool {
	return slices.ContainsFunc(a.orders, func(o *simOrder) bool { return o.Ref == ref && o.exit && !o.Status.Ended() })
}

// placed reports whether the newest order in an instrument is one that closes
// something.
func (a *simAccount) placed(ref market.Ref) bool {
	for _, o := range slices.Backward(a.orders) {
		if o.Ref == ref {
			return o.exit
		}
	}
	return false
}

type change struct {
	key      market.Key
	quantity decimal.Decimal
	visible  time.Time
	stray    bool            // from an entry the program could not know of
	banked   time.Time       // when the wallet shows it, for a coin
	fee      decimal.Decimal // what the broker kept of a coin that was bought
}

// simAccount is the ledger of one mode.
type simAccount struct {
	orders  []*simOrder
	changes []change
	cached  map[market.Key]decimal.Decimal // the position book the smart order uses
	cacheAt time.Time
	left    decimal.Decimal // coins that stay, because after the fee they are less than one step
}

func (s *simAccount) held(ref market.Ref) decimal.Decimal {
	total := decimal.Zero
	if ref == coin {
		total = s.left.Neg()
	}
	for _, c := range s.changes {
		if c.key.Ref() == ref {
			total = total.Add(c.quantity)
		}
	}
	return total
}

func (s *simAccount) book(now time.Time) map[market.Key]decimal.Decimal {
	book := map[market.Key]decimal.Decimal{}
	for _, c := range s.changes {
		if !c.visible.After(now) {
			book[c.key] = book[c.key].Add(c.quantity)
		}
	}
	return book
}

type simServer struct {
	b          *bench
	mode       trade.Mode
	broker     string
	accounts   map[trade.Mode]*simAccount
	list       map[market.Ref]market.Instrument
	chains     map[market.Ref]simChain // the options on something else than NIFTY
	prices     map[market.Ref]simPrice
	subscribed []stream.Subscription
	wallet     map[market.Ref]decimal.Decimal
	orderCount int

	// The request being worked on.
	request string
	fate    fate
	sentAt  time.Time

	switches   simSwitches            // what the trader does to the mode
	next       []fate                 // for the next orders
	fates      func(kind string) fate // when next is empty
	delay      func() time.Duration   // of one way of a request
	slowOrders time.Duration          // more for the answer with the order book
	slowBook   time.Duration          // more for the answer with the position book
	requests   []string               // the orders that were sent
	cancels    int                    // cancel requests
	down       bool                   // nothing answers
	refuses    bool                   // the key is wrong, or the broker login has ended
	emptyBook  bool                   // the position book is empty without an error
	noFlatRows bool                   // a closed position disappears from the book
	rounds     bool                   // the order book and the trade book round prices to two decimals, as a real server does
	badBook    bool                   // position reads fail
	badTrades  bool                   // trade book reads fail
	hidden     time.Time              // until then the position book and the trade book are empty
	noOrders   bool                   // order book reads fail
	asAverage  bool                   // the order book names the average price as the limit once a part has filled
	blankBook  bool                   // the order book is one row without a word, whatever there is
	oddMode    trade.Mode             // what the mode call says, when set
	noQuotes   bool                   // quotes fail
	noLookup   bool                   // instruments cannot be looked up
	feedDown   bool                   // no ticks
	history    func(trade.HistoryRequest) ([]market.Candle, error)
	intervals  string                    // the codes of the chart intervals
	silent     map[market.Ref]bool       // no ticks for these
	quotes     map[market.Ref][]simQuote // the prices of the last seconds
	lateWallet time.Duration             // how much later the wallet shows what was bought or sold
	pointValue decimal.Decimal           // what the position book says a point of a perpetual is worth
	fee        decimal.Decimal           // the share of every coin bought that the broker keeps
	lateTrades time.Duration             // how much later the trade book lists a trade
	slowTrades time.Duration             // more for the answer with the trade book
	slowCancel time.Duration             // more for the answer to a cancel
	slowDepth  time.Duration             // more for the answer with the order book of one contract
	noDepth    bool                      // the order book cannot be read by request
	noBook     map[market.Ref]bool       // no bids and asks for these
	reference  market.Ref                // what the options are about
	onFill     func(o *simOrder, was, is decimal.Decimal)
	closedNow  bool                           // the exchange is closed
	closedOn   func(market.Date) bool         // days without any hours, such as a holiday
	noHours    func(market.Date) bool         // days whose hours cannot be read
	hoursOf    []string                       // the exchanges with hours
	hoursAsked []market.Date                  // the days whose hours were asked for
	triggers   bool                           // stop orders at the broker fire by themselves
	averages   map[market.Ref]decimal.Decimal // what the position book says instead of the price of our fills
}

// simChain is what the server knows of the options on one underlying.
type simChain struct {
	reference market.Ref
	expiries  []market.Date
	legs      []market.Ref
}

func newSimServer(b *bench) *simServer {
	s := &simServer{
		b: b, mode: trade.ModeLive, broker: "broker1", list: instruments(),
		accounts: map[trade.Mode]*simAccount{trade.ModeLive: {}, trade.ModeSandbox: {}},
		prices:   map[market.Ref]simPrice{}, wallet: map[market.Ref]decimal.Decimal{},
		silent: map[market.Ref]bool{}, quotes: map[market.Ref][]simQuote{}, noBook: map[market.Ref]bool{}, intervals: "1m 5m D", reference: nifty,
		hoursOf: []string{"NSE", "NFO", "NSE_INDEX"},
		delay:   func() time.Duration { return 20 * time.Millisecond },
	}
	s.fates = func(string) fate { return fate{} }
	s.onFill = s.checkFill
	for ref := range s.list {
		s.setPrice(ref, dec("100"))
	}
	s.setPrice(nifty, dec("24510"))
	s.setPrice(perp, dec("60000"))
	s.setPrice(coin, dec("5000000"))
	s.setPrice(tiny, dec("0.0000123"))
	return s
}

// simQuote is a price and when it began to be the current one.
type simQuote struct {
	at time.Time
	simPrice
}

func (s *simServer) setPrice(ref market.Ref, last decimal.Decimal) {
	tick := s.list[ref].TickSize
	s.setBook(ref, simPrice{last: last, bid: last.Sub(tick), ask: last.Add(tick)})
}

func (s *simServer) setBook(ref market.Ref, price simPrice) {
	last := price.last
	s.prices[ref] = price
	kept := s.quotes[ref]
	for len(kept) > 1 && s.b.now.Sub(kept[1].at) > time.Minute {
		kept = kept[1:]
	}
	s.quotes[ref] = append(kept, simQuote{s.b.now, price})
	s.match(ref)
	if !s.triggers {
		return
	}
	for _, account := range []*simAccount{s.accounts[trade.ModeLive], s.accounts[trade.ModeSandbox]} {
		for _, o := range account.orders {
			trigger := o.fate.trigger
			if o.Ref == ref && !trigger.IsZero() && !o.Status.Ended() && !o.Side.Signed(last.Sub(trigger)).IsNegative() {
				o.fate.trigger = decimal.Zero
				s.b.after(o.fate.fillsAt, func() { s.fill(o, o.Quantity) })
			}
		}
	}
}

// match fills the limit orders that the price has come to.
func (s *simServer) match(ref market.Ref) {
	for _, account := range []*simAccount{s.accounts[trade.ModeLive], s.accounts[trade.ModeSandbox]} {
		for _, o := range slices.Clone(account.orders) {
			if o.Ref == ref && o.waiting.IsPositive() && !o.Status.Ended() && s.allowed(o) {
				quantity := decimal.Min(o.waiting, o.Quantity.Sub(o.Filled.Decimal))
				o.waiting = decimal.Zero
				if quantity.IsPositive() {
					s.fill(o, quantity)
				}
			}
		}
	}
}

// allowed reports whether a limit order can trade now. The sandbox goes by the last
// price, an exchange by the other side of the book.
func (s *simServer) allowed(o *simOrder) bool {
	price := s.fillPrice(o)
	return price.IsPositive() && !o.Side.Signed(price.Sub(o.fate.limit)).IsPositive()
}

func (s *simServer) fillPrice(o *simOrder) decimal.Decimal {
	p := s.prices[o.Ref]
	switch {
	case o.fate.limit.IsZero(), o.mode == trade.ModeSandbox:
		return p.last
	case o.Side == trade.Buy:
		return p.ask
	}
	return p.bid
}

// resting returns a limit order of this account that an order on the other side would
// trade with first, because it is the best price there, or nil.
func (s *simServer) resting(o *simOrder) *simOrder {
	if o.mode == trade.ModeSandbox {
		return nil // orders do not meet there
	}
	for _, other := range s.accounts[o.mode].orders {
		best := s.prices[o.Ref].bid
		if other.Side == trade.Sell {
			best = s.prices[o.Ref].ask
		}
		if other.Ref == o.Ref && other.Side != o.Side && other.fate.limit.IsPositive() && !other.Status.Ended() &&
			(best.IsZero() || !other.Side.Signed(other.fate.limit.Sub(best)).IsNegative()) {
			return other
		}
	}
	return nil
}

func (s *simServer) account() *simAccount { return s.accounts[s.mode] }

func isOrder(kind string) bool {
	switch store.Purpose(kind) {
	case store.PurposeEntry, store.PurposeReentry:
		return true
	}
	return isExit(kind)
}

func isExit(kind string) bool {
	switch store.Purpose(kind) {
	case store.PurposeClose, store.PurposeStop, store.PurposeTarget, store.PurposeHalf, store.PurposePiece, store.PurposeReverse:
		return true
	}
	return kind == "broker stop"
}

func (s *simServer) fateOf(j job) fate {
	f := s.switchFate(j)
	if isOrder(j.name) || isExit(j.name) {
		if len(s.next) > 0 {
			f, s.next = s.next[0], s.next[1:]
		} else {
			f = s.fates(j.name)
		}
	}
	if f.uplink == 0 {
		f.uplink = s.delay()
	}
	if f.reply == 0 {
		f.reply = s.delay()
	}
	if j.name == "order book" {
		f.reply += s.slowOrders
	}
	if j.name == "positions" {
		f.reply += s.slowBook
	}
	if j.name == "trade book" {
		f.reply += s.slowTrades
	}
	if j.name == "cancel" {
		f.reply += s.slowCancel
	}
	if j.name == "depth" {
		f.reply += s.slowDepth
	}
	return f
}

func (s *simServer) other() trade.Mode {
	if s.mode == trade.ModeLive {
		return trade.ModeSandbox
	}
	return trade.ModeLive
}

func unreachable() error {
	return &trade.ReadError{Failure: trade.FailureUnreachable, Message: "the server does not answer"}
}

// refused is how the server answers a wrong key and an ended broker login alike.
func refused() error {
	return &trade.ReadError{Failure: trade.FailureRefused, Message: "Invalid openalgo apikey"}
}

func (s *simServer) Mode(context.Context) (trade.Mode, error) {
	switch {
	case s.refuses:
		return trade.ModeUnknown, refused()
	case s.down:
		return trade.ModeUnknown, unreachable()
	case s.oddMode != "":
		return s.oddMode, nil
	}
	return s.mode, nil
}

func (s *simServer) Broker(context.Context) (string, error) {
	if s.down {
		return "", unreachable()
	}
	return s.broker, nil
}

func (s *simServer) Positions(context.Context) trade.PositionBook {
	at := s.b.now.Add(s.fate.reply)
	if s.refuses {
		return trade.PositionBook{Err: refused(), SentAt: s.sentAt}
	}
	if s.down || s.badBook {
		return trade.PositionBook{Err: unreachable(), SentAt: s.sentAt}
	}
	book := trade.PositionBook{Mode: s.mode, SentAt: s.sentAt, At: at}
	if s.booksEmpty() {
		return book
	}
	held := s.account().book(s.b.now)
	keys := make([]market.Key, 0, len(held))
	for key := range held {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b market.Key) int {
		return strings.Compare(a.Symbol+string(a.Product), b.Symbol+string(b.Product))
	})
	for _, key := range keys {
		quantity := held[key]
		if s.list[key.Ref()].Kind == market.KindSpot || quantity.IsZero() && s.noFlatRows {
			continue
		}
		row := trade.Position{Ref: key.Ref(), Product: key.Product, Quantity: decimal.NewNullDecimal(quantity)}
		if row.Product == "" {
			row.Product = market.ProductNRML
		}
		if !quantity.IsZero() {
			row.AveragePrice = s.average(key).Round(2)
		}
		if key.Ref() == perp || key.Ref() == tiny {
			row.Multiplier = s.pointValue
		}
		book.Rows = append(book.Rows, row)
	}
	for ref, amount := range s.wallet {
		if ref == coin {
			for _, c := range s.account().changes {
				if c.key.Ref() == ref && !c.banked.After(s.b.now) {
					amount = amount.Add(c.quantity).Sub(c.fee)
				}
			}
		}
		average, ok := s.averages[ref]
		if !ok {
			average = dec("4000000")
		}
		book.Rows = append(book.Rows, trade.Position{
			Ref: ref, Product: market.ProductNRML, Quantity: decimal.NewNullDecimal(amount), AveragePrice: average,
		})
	}
	return book
}

// average is the average price of the newest fills that make up a position.
func (s *simServer) average(key market.Key) decimal.Decimal {
	if average, ok := s.averages[key.Ref()]; ok {
		return average
	}
	for _, o := range slices.Backward(s.account().orders) {
		if market.NewKey(o.Ref, o.Product) == key && !o.exit && o.AveragePrice.IsPositive() {
			return o.AveragePrice
		}
	}
	return s.prices[key.Ref()].last
}

func (s *simServer) row(o *simOrder) trade.Order {
	row := o.Order
	if o.fate.noFilled {
		row.Filled = decimal.NullDecimal{}
	}
	if o.fate.noPrice || o.fate.limit.IsPositive() && o.Status != trade.OrderComplete {
		row.AveragePrice = decimal.Zero // the server only has it for a complete order
	}
	row.Limit = o.fate.limit.Round(2)
	if s.rounds {
		row.AveragePrice = row.AveragePrice.Round(2)
	}
	if s.asAverage && o.AveragePrice.IsPositive() {
		row.Limit = o.AveragePrice.Round(2)
	}
	if o.fate.zeroFilled && o.Status == trade.OrderCancelled && o.mode == trade.ModeLive {
		row.Filled = zeroFill
	}
	return row
}

func (s *simServer) OrderStatus(_ context.Context, id string) trade.OrderRead {
	if s.down {
		return trade.OrderRead{Err: unreachable()}
	}
	read := trade.OrderRead{Mode: s.mode, At: s.b.now, Reading: trade.NotReported}
	for _, o := range s.account().orders {
		if o.ID == id && !o.fate.unlisted {
			read.Reading, read.Order = trade.Reported, s.row(o)
		}
	}
	return read
}

func (s *simServer) OrderBook(context.Context) trade.OrderBook {
	if s.down || s.noOrders {
		return trade.OrderBook{Err: unreachable()}
	}
	book := trade.OrderBook{Mode: s.mode, At: s.b.now, Blank: s.blankBook}
	if s.blankBook {
		return book
	}
	for _, o := range s.account().orders {
		if !o.fate.unlisted {
			book.Orders = append(book.Orders, s.row(o))
		}
	}
	return book
}

func (s *simServer) booksEmpty() bool { return s.emptyBook || s.b.now.Before(s.hidden) }

func (s *simServer) TradeBook(context.Context) trade.TradeBook {
	if s.down || s.badTrades {
		return trade.TradeBook{Err: unreachable()}
	}
	book := trade.TradeBook{Mode: s.mode, At: s.b.now}
	if s.b.now.Before(s.hidden) {
		return book
	}
	for _, o := range s.account().orders {
		if o.fate.noPrice || o.fate.unlisted {
			continue
		}
		for i, t := range o.trades {
			made := o.traded[i]
			if !o.fate.limit.IsPositive() {
				made = o.traded[len(o.traded)-1] // those of a market order are listed together
			}
			if s.rounds {
				t.Price = t.Price.Round(2)
			}
			if !made.Add(s.lateTrades).After(s.b.now) {
				book.Trades = append(book.Trades, t)
			}
		}
	}
	return book
}

func (s *simServer) result(outcome trade.Outcome, message string) trade.OrderResult {
	r := trade.OrderResult{Outcome: outcome, Message: message, Mode: s.mode, SentAt: s.sentAt, EndedAt: s.b.now.Add(s.fate.reply)}
	if outcome == trade.OutcomeUnknown {
		r.Mode = trade.ModeUnknown
	}
	return r
}

// take works on one order request. quantity is called when the order is placed.
func (s *simServer) take(name string, ref market.Ref, product market.Product, side trade.Side, mode trade.Mode, quantity func(*simAccount) (trade.Side, decimal.Decimal)) trade.OrderResult {
	s.requests = append(s.requests, s.request+" "+name)
	f, kind := s.fate, s.request
	s.b.note("request %s %s %s in %s, fate %+v", kind, name, ref.Symbol, s.mode, f)
	switch {
	case s.down:
		return s.result(trade.OutcomeNotSent, "the server does not answer")
	case f.notSent:
		return s.result(trade.OutcomeNotSent, "refused by the server")
	case s.mode == trade.ModeSandbox && s.list[ref].LotSize.LessThan(decimal.NewFromInt(1)):
		return s.result(trade.OutcomeNotSent, "sandbox mode only trades whole quantities")
	case f.queued:
		return s.result(trade.OutcomeQueued, "")
	case f.unknown && f.notPlaced:
		return s.result(trade.OutcomeUnknown, f.reason)
	}
	placedIn, run, sent := s.mode, s.b.run, s.sentAt
	if f.wrongMode {
		placedIn = s.other()
	}
	place := func() (id string, ok bool) {
		account := s.accounts[placedIn]
		side, size := quantity(account)
		if size.IsZero() {
			return "", false
		}
		s.orderCount++
		id = fmt.Sprintf("%s%d", placedIn, s.orderCount)
		o := &simOrder{fate: f, mode: placedIn, meant: mode, exit: isExit(kind) && kind != "broker stop", stop: kind == "broker stop", Order: trade.Order{
			ID: id, Ref: ref, Product: product, Side: side, Quantity: size,
			Status: trade.OrderOpen, Filled: decimal.NewNullDecimal(decimal.Zero),
		}, sentAt: sent, run: run}
		switch {
		case o.stop:
			o.PriceType = trade.PriceStopMarket
		case f.limit.IsPositive():
			o.PriceType = trade.PriceLimit
			if placedIn == mode && !s.gaveUp(o) && !s.mixedUp(o) && slices.ContainsFunc(account.orders, func(other *simOrder) bool {
				return other.Ref == ref && other.mode == other.meant && !other.lost && other.fate.limit.IsPositive() && !other.Status.Ended() && !s.gaveUp(other)
			}) {
				s.b.breaks("the limit entry %s went out beside another one that is open", id)
			}
		default:
			o.PriceType = trade.PriceMarket
		}
		o.lost = placedIn != mode && f.unknown && (f.unread || f.unlisted || run != s.b.run)
		if a := s.b.core.find(mode, market.NewKey(ref, product)); a != nil && name == "CLOSE" && !size.Equal(account.held(ref).Abs()) {
			// The program took a close for lost that did work, for example because the
			// trader pressed x again, and the book shows only now what was before it.
			again := slices.ContainsFunc(s.b.core.ghosts, func(g *order) bool { return g.full() && g.mode == mode && g.key == a.key })
			o.crossed = again || s.b.now.Before(a.pastUntil) && len(a.past) > 0
		}
		// A stop at the broker that nobody can find fires as well as ours. All the
		// program can do is to say so.
		o.lost = o.lost || run != s.b.run && s.b.unsaved(o) || o.stop && f.unlisted
		s.checkMode(o)
		account.orders = append(account.orders, o)
		s.live(o)
		return id, true
	}
	if f.unknown && f.placeAfter > 0 {
		s.b.after(f.reply+f.placeAfter, func() { place() })
		return s.result(trade.OutcomeUnknown, f.reason)
	}
	id, ok := place()
	switch {
	case f.unknown:
		return s.result(trade.OutcomeUnknown, f.reason)
	case !ok:
		return s.result(trade.OutcomeNothingToClose, "nothing to close")
	}
	if f.junkID != "" {
		id = f.junkID
	}
	r := s.result(trade.OutcomeAccepted, "")
	r.OrderID, r.Mode = id, placedIn
	if placedIn != mode {
		r.Outcome = trade.OutcomeWrongMode
	}
	return r
}

// gaveUp reports whether the program has looked for this order and gone on without it, which
// it does after two minutes or when the trader says so. A server can place it after that.
func (s *simServer) gaveUp(o *simOrder) bool {
	for g := range s.b.gaveUp {
		if g.mode == o.mode && g.key.Ref() == o.Ref && g.side == o.Side && g.quantity.Equal(o.Quantity) && g.limit.Equal(o.fate.limit) {
			return true
		}
	}
	return false
}

// mixedUp reports whether the program believes to have found this order already, because
// one like it that it had given up has filled. When the server names the average price in
// the place of the limit, nothing tells the two apart.
func (s *simServer) mixedUp(o *simOrder) bool {
	return s.asAverage && slices.ContainsFunc(s.b.core.history, func(own *order) bool {
		if own.mode != o.mode || own.key.Ref() != o.Ref || own.side != o.Side || !own.quantity.Equal(o.Quantity) || !own.limit.Equal(o.fate.limit) {
			return false
		}
		return slices.ContainsFunc(s.accounts[o.mode].orders, func(other *simOrder) bool {
			return own.found && other.ID == own.orderID && other.Status == trade.OrderComplete && !other.fate.limit.Equal(own.limit) && s.gaveUp(other)
		})
	})
}

// live lets an order fill, rest or be rejected.
func (s *simServer) live(o *simOrder) {
	after := o.fate.fillsAt
	if after == 0 {
		after = 40 * time.Millisecond
	}
	if o.fate.reject {
		s.b.after(after, func() {
			if o.Status.Ended() {
				return
			}
			o.Status, o.Reason = trade.OrderRejected, o.fate.reason
			s.push(o)
		})
		return
	}
	parts := o.fate.parts
	if parts == nil || o.fate.limit.IsPositive() && o.mode == trade.ModeSandbox {
		parts = []float64{1}
	}
	lot := s.list[o.Ref].LotSize
	done := decimal.Zero
	for i, share := range parts {
		quantity := s.list[o.Ref].WholeLots(o.Quantity.Mul(decimal.NewFromFloat(share)))
		if quantity.LessThan(lot) {
			quantity = lot
		}
		quantity = decimal.Min(quantity, o.Quantity.Sub(done))
		done = done.Add(quantity)
		if quantity.IsPositive() {
			s.b.after(after*time.Duration(i+1), func() {
				if o.fate.limit.IsPositive() {
					o.waiting = o.waiting.Add(quantity)
					s.match(o.Ref)
					return
				}
				s.fill(o, quantity)
			})
		}
	}
}

// fill trades a quantity of an order at the price there is. What meets a limit order of
// this account trades with that one first: both fill, and the position stays what it was.
func (s *simServer) fill(o *simOrder, quantity decimal.Decimal) {
	if other := s.resting(o); other != nil && !o.Status.Ended() {
		met := decimal.Min(quantity, other.Quantity.Sub(other.Filled.Decimal))
		s.b.note("the %s order %s trades with our own %s", o.Side, o.ID, other.ID)
		s.trade(other, met, other.fate.limit)
		s.trade(o, met, other.fate.limit)
		quantity = quantity.Sub(met)
	}
	if quantity.IsPositive() {
		price := s.fillPrice(o)
		if o.mode == trade.ModeSandbox && o.fate.limit.IsPositive() {
			price = o.fate.limit // it looks at the last price, and fills at the limit itself
		}
		s.trade(o, quantity, price)
	}
}

func (s *simServer) trade(o *simOrder, quantity, price decimal.Decimal) {
	if o.Status.Ended() {
		return
	}
	if limit := o.fate.limit; limit.IsPositive() && o.Side.Signed(price.Sub(limit)).IsPositive() {
		s.b.breaks("the %s order %s filled at %s, beyond its limit %s", o.Side, o.ID, price, limit)
	}
	if o.fate.hides > 0 && o.Filled.Decimal.IsZero() {
		s.hidden = s.b.now.Add(o.fate.hides)
	}
	account := s.accounts[o.mode]
	was := account.held(o.Ref)
	lag := o.fate.bookLag
	if lag == 0 {
		lag = 80 * time.Millisecond
	}
	visible := s.b.now.Add(lag)
	for _, earlier := range account.changes {
		if earlier.key.Ref() == o.Ref && earlier.visible.After(visible) {
			visible = earlier.visible // a book never shows a later fill before an earlier one
		}
	}
	filled := change{
		key: market.NewKey(o.Ref, o.Product), quantity: o.Side.Signed(quantity), visible: visible,
		stray: !o.exit && (o.fate.unknown || o.fate.uplink > hangsFor), banked: s.b.now.Add(s.lateWallet),
	}
	if o.Ref == coin && o.Side == trade.Buy {
		filled.fee = quantity.Mul(s.fee)
	}
	account.changes = append(account.changes, filled)
	o.trades = append(o.trades, trade.Trade{OrderID: o.ID, Ref: o.Ref, Product: o.Product, Side: o.Side, Quantity: quantity, Price: price})
	o.traded = append(o.traded, s.b.now)
	value := o.AveragePrice.Mul(o.Filled.Decimal).Add(price.Mul(quantity))
	o.Filled.Decimal = o.Filled.Decimal.Add(quantity)
	if !o.exit {
		delete(s.averages, o.Ref)
	}
	o.AveragePrice = value.Div(o.Filled.Decimal)
	if o.Filled.Decimal.Equal(o.Quantity) {
		o.Status = trade.OrderComplete
	}
	s.b.note("fill %s %s %s of %s in %s, seen after %s", o.ID, o.Side, quantity, o.Symbol, o.mode, lag)
	s.onFill(o, was, account.held(o.Ref))
	s.push(o)
}

// checkFill checks the property that comes before all others: no fill opens or
// enlarges a position unless the trader asked for it.
func (s *simServer) checkFill(o *simOrder, was, is decimal.Decimal) {
	if !o.exit && !o.stop || !is.Abs().GreaterThan(was.Abs()) && !is.Mul(was).IsNegative() && !was.IsZero() {
		return
	}
	// Nothing on this side can prevent it when an order reached the wrong mode, when
	// the server worked from an old book that looked right, or when an entry nobody
	// knew of did the same at that moment.
	account := s.accounts[o.mode]
	strayed := slices.ContainsFunc(account.orders, func(other *simOrder) bool {
		return other.Ref == o.Ref && (other.lost || other.mode != other.meant)
	})
	unseen := slices.ContainsFunc(account.changes, func(c change) bool {
		return c.stray && c.key.Ref() == o.Ref && c.visible.After(o.sentAt.Add(-readOpen))
	})
	if !strayed && !unseen && !o.crossed {
		s.b.breaks("the %s order %s turned %s of %s into %s", o.Side, o.ID, was, o.Symbol, is)
	}
}

// push sends an order update.
func (s *simServer) push(o *simOrder) {
	if o.fate.noPush {
		return
	}
	update := stream.OrderUpdate{Order: s.row(o), Mode: o.mode}
	if o.fate.noFilled {
		update.Filled = decimal.NewNullDecimal(decimal.Zero)
	}
	if !o.fate.noPrice {
		update.AveragePrice = o.AveragePrice
	}
	delay := 60 * time.Millisecond
	if o.fate.early {
		delay = 0
	}
	run := s.b.run
	s.b.after(delay, func() {
		if run == s.b.run && !s.feedDown && !s.b.asleep {
			update.ReceivedAt = s.b.now
			s.b.step(func() { s.b.core.update(update) })
		}
	})
}

func (s *simServer) PlaceMarket(_ context.Context, order trade.MarketOrder) trade.OrderResult {
	if !s.down && !s.fate.notSent {
		s.checkEntry(order, decimal.Zero)
	}
	return s.take(fmt.Sprintf("%s %s", order.Side, order.Quantity), order.Ref, order.Product, order.Side, order.Mode,
		func(*simAccount) (trade.Side, decimal.Decimal) { return order.Side, order.Quantity })
}

func (s *simServer) PlaceLimit(_ context.Context, order trade.LimitOrder) trade.OrderResult {
	if isExit(s.request) {
		s.b.breaks("the %s order of %s is a limit order", s.request, order.Symbol)
	}
	if !s.down && !s.fate.notSent {
		s.checkEntry(trade.MarketOrder{Ref: order.Ref, Side: order.Side, Quantity: order.Quantity}, order.Limit)
	}
	s.fate.limit = order.Limit
	return s.take(fmt.Sprintf("%s %s limit %s", order.Side, order.Quantity, order.Limit), order.Ref, order.Product, order.Side, order.Mode,
		func(*simAccount) (trade.Side, decimal.Decimal) { return order.Side, order.Quantity })
}

// checkEntry uses up the key press that asked for this entry. A limit must be worked out
// from a best price there was at the press, or for a reverse when its close began.
func (s *simServer) checkEntry(order trade.MarketOrder, limit decimal.Decimal) {
	if isExit(s.request) {
		return
	}
	again := s.request == string(store.PurposeReentry)
	var other *pressed
	for _, p := range s.b.presses {
		if p.used || p.ref != order.Ref || p.reverse != again || !again && (p.side != order.Side || !p.quantity.Equal(order.Quantity)) ||
			!again && s.sentAt.Sub(p.at) > pressWait+entrySave {
			continue
		}
		until := p.at
		if again {
			until = s.sentAt
		}
		if p.cap.IsSet() == limit.IsPositive() && (limit.IsZero() || s.withinCap(order, limit, p, until)) {
			p.used = true
			return
		}
		other = p
	}
	if other != nil {
		other.used = true
		s.b.breaks("the limit %s of the %s order of %s does not follow from a cap of %q", limit, order.Side, order.Symbol, other.cap)
		return
	}
	s.b.breaks("nobody asked for the %s %s %s of %s", s.request, order.Side, order.Quantity, order.Symbol)
}

func (s *simServer) withinCap(order trade.MarketOrder, limit decimal.Decimal, p *pressed, until time.Time) bool {
	quotes := s.quotes[order.Ref]
	for i, q := range quotes {
		over := i+1 < len(quotes) && p.at.Sub(quotes[i+1].at) > staleAfter+time.Second
		if q.at.After(until) || over {
			continue
		}
		best := q.ask
		if order.Side == trade.Sell {
			best = q.bid
		}
		if want, err := s.list[order.Ref].LimitFrom(best, p.cap, order.Side == trade.Buy); err == nil && want.Equal(limit) {
			return true
		}
	}
	return false
}

func (s *simServer) CloseFull(_ context.Context, order trade.FullClose) trade.OrderResult {
	return s.take("CLOSE", order.Ref, order.Product, order.Side, order.Mode, func(account *simAccount) (trade.Side, decimal.Decimal) {
		// The server may use a position book that is up to a second old.
		if account.cacheAt.IsZero() || s.b.now.Sub(account.cacheAt) > time.Second {
			account.cached, account.cacheAt = account.book(s.b.now), s.b.now
		}
		held := account.cached[market.NewKey(order.Ref, order.Product)]
		if s.booksEmpty() {
			held = decimal.Zero
		}
		return trade.ClosingSide(held), held.Abs()
	})
}

func (s *simServer) PlaceStop(_ context.Context, order trade.StopOrder) trade.OrderResult {
	s.fate.parts, s.fate.trigger = []float64{}, order.Trigger // it waits
	name := fmt.Sprintf("%s %s trigger %s", order.Side, order.Quantity, order.Trigger)
	if !order.Limit.IsZero() {
		name += " limit " + order.Limit.String()
	}
	return s.take(name, order.Ref, order.Product, order.Side, order.Mode,
		func(*simAccount) (trade.Side, decimal.Decimal) { return order.Side, order.Quantity })
}

func (s *simServer) Cancel(_ context.Context, order trade.CancelOrder) trade.OrderResult {
	s.cancels++
	if s.down {
		return s.result(trade.OutcomeNotSent, "the server does not answer")
	}
	for _, o := range s.account().orders {
		if o.ID == order.OrderID && !o.fate.stuck {
			s.b.after(30*time.Millisecond+o.fate.ending, func() {
				if !o.Status.Ended() {
					o.Status = trade.OrderCancelled
					s.push(o)
				}
			})
		}
	}
	return s.result(trade.OutcomeAccepted, "")
}

func (s *simServer) quote(ref market.Ref) trade.Quote {
	p := s.prices[ref]
	q := trade.Quote{Ref: ref, Last: p.last, At: s.b.now}
	if !s.noBook[ref] {
		q.Bid, q.Ask = p.bid, p.ask
	}
	return q
}

func (s *simServer) Quote(_ context.Context, ref market.Ref) (trade.Quote, error) {
	if s.down || s.noQuotes {
		return trade.Quote{}, unreachable()
	}
	return s.quote(ref), nil
}

func (s *simServer) Quotes(_ context.Context, refs []market.Ref) (map[market.Ref]trade.Quote, error) {
	if s.down || s.noQuotes {
		return nil, unreachable()
	}
	out := map[market.Ref]trade.Quote{}
	for _, ref := range refs {
		out[ref] = s.quote(ref)
	}
	return out, nil
}

func (s *simServer) Depth(_ context.Context, ref market.Ref) (trade.Depth, error) {
	if s.down || s.noDepth {
		return trade.Depth{}, unreachable()
	}
	p := s.prices[ref]
	depth := trade.Depth{Ref: ref, Last: p.last, At: s.b.now}
	if p.bid.IsPositive() {
		depth.Bids = []trade.Level{{Price: p.bid, Quantity: dec("100")}}
	}
	if p.ask.IsPositive() {
		depth.Asks = []trade.Level{{Price: p.ask, Quantity: dec("100")}}
	}
	return depth, nil
}

func (s *simServer) History(_ context.Context, request trade.HistoryRequest) ([]market.Candle, error) {
	if s.down {
		return nil, unreachable()
	}
	if s.history == nil {
		return nil, nil
	}
	return s.history(request)
}

func (s *simServer) Intervals(context.Context) ([]market.Interval, error) {
	var list []market.Interval
	for _, code := range strings.Fields(s.intervals) {
		interval, _ := market.ParseInterval(code)
		list = append(list, interval)
	}
	return list, nil
}

func (s *simServer) Expiries(_ context.Context, underlying market.Ref, _ market.Kind) ([]market.Date, error) {
	if s.down {
		return nil, unreachable()
	}
	if underlying.Symbol != "NIFTY" {
		return s.chains[underlying].expiries, nil
	}
	return []market.Date{expiry, expiry.AddDays(7)}, nil
}

func (s *simServer) OptionChain(_ context.Context, request trade.ChainRequest) (trade.OptionChain, error) {
	if s.down {
		return trade.OptionChain{}, unreachable()
	}
	if other, ok := s.chains[market.Ref{Exchange: request.Exchange, Symbol: request.Underlying}]; ok {
		return s.otherChain(request, other)
	}
	out := trade.OptionChain{Underlying: request.Underlying, Expiry: request.Expiry, Reference: s.reference, ReferencePrice: s.prices[s.reference].last}
	leg := func(strike int, right string) *trade.ChainLeg {
		in := s.list[market.Ref{Exchange: "NFO", Symbol: fmt.Sprintf("NIFTY29DEC26%d%s", strike, right)}]
		in.FreezeQty = decimal.Zero
		return &trade.ChainLeg{Instrument: in, Last: dec("100")}
	}
	for strike := 24000; strike <= 25000; strike += 50 {
		row := trade.ChainRow{Strike: decimal.NewFromInt(int64(strike)), Call: leg(strike, "CE"), Put: leg(strike, "PE")}
		out.Rows = append(out.Rows, row)
	}
	return out, nil
}

func (s *simServer) otherChain(request trade.ChainRequest, chain simChain) (trade.OptionChain, error) {
	out := trade.OptionChain{Underlying: request.Underlying, Expiry: request.Expiry, Reference: chain.reference, ReferencePrice: s.prices[chain.reference].last}
	rows := map[string]*trade.ChainRow{}
	for _, ref := range chain.legs {
		in := s.list[ref]
		if in.Expiry != request.Expiry {
			continue
		}
		row := rows[in.Strike.String()]
		if row == nil {
			row = &trade.ChainRow{Strike: in.Strike}
			rows[in.Strike.String()] = row
		}
		leg := &trade.ChainLeg{Instrument: in, Last: s.prices[ref].last}
		if in.Right == market.Call {
			row.Call = leg
		} else {
			row.Put = leg
		}
	}
	if len(rows) == 0 {
		return out, &trade.ReadError{Failure: trade.FailureNotFound, Message: "No strikes found"}
	}
	for _, row := range rows {
		out.Rows = append(out.Rows, *row)
	}
	slices.SortFunc(out.Rows, func(a, b trade.ChainRow) int { return a.Strike.Cmp(b.Strike) })
	return out, nil
}

func (s *simServer) Search(_ context.Context, text, _ string) ([]market.Instrument, error) {
	if s.refuses {
		return nil, refused()
	}
	if s.down {
		return nil, unreachable()
	}
	var out []market.Instrument
	for ref, in := range s.list {
		if strings.Contains(ref.Symbol, strings.ToUpper(text)) {
			out = append(out, in)
		}
	}
	slices.SortFunc(out, func(a, b market.Instrument) int { return strings.Compare(a.Symbol, b.Symbol) })
	return out, nil
}

func (s *simServer) Instrument(_ context.Context, ref market.Ref) (market.Instrument, error) {
	if s.refuses {
		return market.Instrument{}, refused()
	}
	if s.down || s.noLookup {
		return market.Instrument{}, unreachable()
	}
	in, ok := s.list[ref]
	if !ok {
		return in, &trade.ReadError{Failure: trade.FailureNotFound, Message: "there is no symbol " + ref.Name()}
	}
	return in, nil
}

func (s *simServer) Timings(_ context.Context, date market.Date) ([]market.Session, error) {
	s.hoursAsked = append(s.hoursAsked, date)
	if s.down || s.noHours != nil && s.noHours(date) {
		return nil, unreachable()
	}
	if s.closedOn != nil && s.closedOn(date) {
		return nil, nil
	}
	day := time.Date(date.Year, date.Month, date.Day, 0, 0, 0, 0, ist)
	hours := func(exchange string) market.Session {
		out := market.Session{Exchange: exchange, Open: day.Add(9*time.Hour + 15*time.Minute), Close: day.Add(15*time.Hour + 30*time.Minute)}
		if s.closedNow {
			out.Close = out.Open.Add(time.Minute)
		}
		return out
	}
	var list []market.Session
	for _, exchange := range s.hoursOf {
		list = append(list, hours(exchange))
	}
	return list, nil
}

// elsewhere changes the position from another program.
func (s *simServer) elsewhere(ref market.Ref, quantity float64) {
	account := s.account()
	account.changes = append(account.changes, change{key: market.NewKey(ref, s.b.core.setup.product), quantity: decimal.NewFromFloat(quantity), visible: s.b.now, banked: s.b.now})
	account.cacheAt = time.Time{}
}

// boughtAgain closes the whole position from another program and opens it again
// with the same size at another price, which is the price now.
func (s *simServer) boughtAgain(ref market.Ref, price string) {
	held := s.account().held(ref).InexactFloat64()
	s.elsewhere(ref, -held)
	s.elsewhere(ref, held)
	if s.averages == nil {
		s.averages = map[market.Ref]decimal.Decimal{}
	}
	s.averages[ref] = dec(price)
	s.setPrice(ref, dec(price))
}

// ---------------------------------------------------------------------------
// The disk
// ---------------------------------------------------------------------------

type simDisk struct {
	states   map[trade.Mode]string // as JSON, so that everything goes through the file format
	settings store.Settings
	holder   *store.Holder
	broken   error
	damaged  map[trade.Mode]error
	saves    int
}

func newSimDisk() *simDisk {
	return &simDisk{states: map[trade.Mode]string{}, damaged: map[trade.Mode]error{}}
}

func (d *simDisk) HeldBy() *store.Holder    { return d.holder }
func (d *simDisk) LookAgain() *store.Holder { return d.holder }

func (d *simDisk) Load(mode trade.Mode) (store.State, error) {
	state := store.State{Mode: mode}
	if err := d.damaged[mode]; err != nil {
		return state, err
	}
	if text := d.states[mode]; text != "" {
		if err := json.Unmarshal([]byte(text), &state); err != nil {
			panic(err)
		}
	}
	return state, nil
}

func (d *simDisk) Save(state store.State) error {
	if d.broken != nil {
		return d.broken
	}
	text, err := json.Marshal(state)
	if err != nil {
		return err
	}
	d.saves++
	d.states[state.Mode] = string(text)
	return nil
}

func (d *simDisk) Settings() store.Settings { return d.settings }

func (d *simDisk) UpdateSettings(change func(*store.Settings)) error {
	change(&d.settings)
	return nil
}
func (d *simDisk) KeyTiming(string) (store.KeyTiming, bool)    { return store.KeyTiming{}, false }
func (d *simDisk) SaveKeyTiming(string, store.KeyTiming) error { return nil }
func (d *simDisk) Close() error                                { return nil }
