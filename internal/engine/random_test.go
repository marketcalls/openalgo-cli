package engine

import (
	"fmt"
	"math/rand/v2"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// TestRandomSessions plays random sessions with random keys, prices and faults,
// and checks after every fill and ten times a second that
//
//   - no exit ever opened, enlarged or turned a position,
//   - every entry belongs to one key press of the same contract, side and size,
//   - the position stayed within the limit,
//   - no entry was sent once the loss limit of the day was or might be reached (a third of
//     the sessions set one, and lower, raise and remove it),
//   - what the count of the day has open is what is open here, and a result that it calls
//     exact is that of the broker's trades,
//   - no limit entry filled beyond its limit, and none was open for long without an
//     alarm (a third of the sessions send limit entries),
//   - every open position had a working stop or an alarm, and
//   - once the faults are over and the price runs through the stops, the account
//     is flat or an alarm says why not.
//
// The truth comes from the simulated broker's own ledger. A failure prints the
// seed. Run more sessions, or one again, with
//
//	ENGINE_SESSIONS=100000 ENGINE_SEED=1 go test -run TestRandomSessions
//
// ENGINE_LIMITS=1 makes every session send limit entries, ENGINE_LOSS=1 every one set a
// loss limit, and ENGINE_COINS=1 every one trade a coin.
func TestRandomSessions(t *testing.T) { randomSessions(t, false) }

func randomSessions(t *testing.T, switching bool) {
	sessions, seed := setting(t, "ENGINE_SESSIONS", 300), setting(t, "ENGINE_SEED", 1)
	if testing.Short() {
		sessions = min(sessions, 50)
	}
	var next, failures, alarmed, entries, exits, stops atomic.Int64
	var limited, unfilled, parts, hidden atomic.Int64
	var counted, exact, limits, locked, raised atomic.Int64
	var workers sync.WaitGroup
	for range runtime.GOMAXPROCS(0) {
		workers.Go(func() {
			for failures.Load() < 5 {
				number := next.Add(1) - 1
				if number >= int64(sessions) {
					return
				}
				p := newPlayer(t, uint64(seed)+uint64(number))
				p.switching = switching
				p.play()
				if problems := p.finish(); len(problems) > 0 {
					failures.Add(1)
					t.Errorf("ENGINE_SEED=%d ENGINE_SESSIONS=1: %s", p.seed, strings.Join(problems, "\n"))
					if sessions == 1 {
						t.Log("\n" + strings.Join(p.b.log, "\n"))
					}
				}
				for _, r := range p.b.server.requests {
					switch {
					case strings.HasPrefix(r, "entry"):
						entries.Add(1)
					case strings.HasPrefix(r, "broker stop"):
						stops.Add(1)
					default:
						exits.Add(1)
					}
				}
				for _, account := range p.b.server.accounts {
					for _, o := range account.orders {
						if !o.fate.limit.IsPositive() {
							continue
						}
						limited.Add(1)
						switch filled := o.Filled.Decimal; {
						case filled.IsZero():
							unfilled.Add(1)
						case !filled.Equal(o.Quantity):
							parts.Add(1)
						}
						if o.fate.hides > 0 && !o.Filled.Decimal.IsZero() {
							hidden.Add(1)
						}
					}
				}
				if p.alarmed {
					alarmed.Add(1)
				}
				counted.Add(int64(p.counted))
				exact.Add(int64(p.exact))
				limits.Add(int64(p.losses.set))
				locked.Add(int64(p.losses.locked))
				raised.Add(int64(p.losses.raised))
				switchCounts.add(p.b.server.switches.ends)
			}
		})
	}
	workers.Wait()
	if switching {
		switchCounts.log(t)
	}
	played := min(next.Load(), int64(sessions))
	t.Logf("%d sessions from seed %d with %d entries, %d exits and %d stops at the broker; %d ended with an alarm",
		played, seed, entries.Load(), exits.Load(), stops.Load(), alarmed.Load())
	t.Logf("%d limit entries: %d filled in part, %d not at all, %d with both books empty after the fill",
		limited.Load(), parts.Load(), unfilled.Load(), hidden.Load())
	t.Logf("%d results of the day compared with the trades of the broker, %d of them exact", counted.Load(), exact.Load())
	t.Logf("a loss limit was set %d times, raised %d times and reached %d times", limits.Load(), raised.Load(), locked.Load())
}

func setting(t *testing.T, name string, normal int) int {
	text := os.Getenv(name)
	if text == "" {
		return normal
	}
	value, err := strconv.Atoi(text)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return value
}

// player is a trader with a random hand on a random day.
type player struct {
	b    *bench
	seed uint64
	r    *rand.Rand
	refs []market.Ref

	faulty  bool
	blind   bool            // the position book can be empty; then orders or trades always tell what filled
	gaveUp  map[*order]bool // orders the program once took for not placed
	alarmed bool
	open    map[string]time.Time // since when a position has been visible in the book
	naked   map[string]time.Time // since when it has had neither stop nor alarm

	counted, exact int // results of the day that were compared, and those that had to be exact

	capped bool                    // entries are limit orders
	limits map[*simOrder]openLimit // the limit entries that are open and could be cancelled

	losing bool // the trader has a loss limit
	losses struct {
		set, raised, locked int
		was                 bool // it was reached a moment ago
	}

	switching bool // the trader changes the mode of the server now and then
	modes     modeWatch
}

// openLimit says since when a limit entry is open at the broker, and since when the program
// knows its order number.
type openLimit struct{ open, known time.Time }

func newPlayer(t *testing.T, seed uint64) *player {
	p := &player{
		seed: seed, r: rand.New(rand.NewPCG(seed, 7)), faulty: true, blind: seed%4 != 0, gaveUp: map[*order]bool{},
		open: map[string]time.Time{}, naked: map[string]time.Time{},
		capped: seed/12%3 == 1 || os.Getenv("ENGINE_LIMITS") != "", limits: map[*simOrder]openLimit{},
		losing: seed/5%3 == 1 || os.Getenv("ENGINE_LOSS") != "",
	}
	start := Start{Symbol: "NIFTY", Exchange: "NFO", Product: market.ProductNRML}
	p.refs = []market.Ref{call, put}
	kind := p.r.IntN(10)
	if os.Getenv("ENGINE_COINS") != "" {
		kind = 2
	}
	switch kind {
	case 0:
		start = Start{Symbol: "SBIN", Exchange: "NSE", Product: market.ProductMIS}
		p.refs = []market.Ref{stock}
	case 1:
		start = Start{Symbol: "BTCUSDFUT", Exchange: "CRYPTO"}
		p.refs = []market.Ref{perp}
	case 2:
		start = Start{Symbol: "BTCINR", Exchange: "CRYPTO"}
		p.refs = []market.Ref{coin}
	}
	start.Protection = ptr(p.protection())
	start.Lots = 1 + p.r.IntN(3)
	fee, more := p.refs[0] == coin && seed/2%3 == 0, 0
	if fee {
		start.Lots, more = 8+p.r.IntN(5), 30
	}
	p.b = newBench(t, withStart(start), with(func(b *bench) {
		b.cfg.MaxLots = 3 + p.r.IntN(8) + more
		if fee {
			b.server.fee = dec("0.001")
		}
		if p.refs[0] == coin && seed/6%3 == 0 {
			b.server.lateWallet = p.between(0, 4)
		}
		if p.refs[0] == coin && seed/18%3 == 0 {
			b.server.lateTrades = p.between(0, 4)
		}
		b.server.noFlatRows, b.server.triggers = p.chance(20), true
		// Two coin orders that look the same cannot be told apart then, and no position
		// book ever settles which one filled.
		b.server.asAverage = p.refs[0] != coin && seed/36%4 == 0
		b.server.wallet[coin] = decimal.NewFromInt(int64(p.r.IntN(2)))
		b.server.pointValue = dec("0.001")
	}))
	p.b.server.delay = func() time.Duration {
		if p.faulty && p.chance(3) {
			return p.between(0.2, 4)
		}
		return p.between(0.003, 0.12)
	}
	p.b.server.fates = p.fate
	if p.capped {
		p.b.server.fates = p.limitFate
		p.setCap()
	}
	return p
}

func (p *player) chance(percent float64) bool { return p.r.Float64()*100 < percent }

func (p *player) between(from, to float64) time.Duration { return secs(from + p.r.Float64()*(to-from)) }

func (p *player) protection() market.Protection {
	out := protection(strconv.Itoa(3+p.r.IntN(15))+"%", "", "")
	if p.chance(60) {
		out.Target = offset(strconv.Itoa(5+p.r.IntN(40)) + "%")
	}
	if p.chance(50) {
		out.Trail = offset(strconv.Itoa(2+p.r.IntN(12)) + "%")
	}
	return out
}

// fate decides what happens to an order.
func (p *player) fate(kind string) fate {
	f := fate{fillsAt: p.between(0.005, 0.3), bookLag: p.between(0.005, 0.6), noPush: p.chance(40)}
	if !p.faulty {
		return f
	}
	exit := isExit(kind)
	if exit {
		// A server that places a close later than the program waits for it can close
		// twice. Nothing on this side can prevent that, so it is never that slow.
		f.uplink = p.between(0.003, 0.12)
	}
	f.early, f.noFilled, f.noPrice = p.chance(20), p.chance(15), p.chance(15)
	f.stuck = p.chance(3)
	if p.chance(8) {
		f.bookLag = p.between(0.6, 9)
	}
	if p.refs[0] == coin && p.seed%2 == 0 {
		// When an order says nothing about its fill, only the wallet can. Then the
		// wallet must not be late as well.
		f.bookLag = p.between(0.005, 0.6)
	} else if p.refs[0] == coin {
		f.noFilled = false
	}
	if p.blind && f.noFilled {
		f.noPrice = false
	} else if f.noFilled && f.noPrice {
		// Neither the order nor its trades say what has filled, so the position book
		// has to.
		f.bookLag = p.between(0.005, 0.6)
	}
	if p.chance(8) {
		f.fillsAt = p.between(0.3, 7)
	}
	switch p.r.IntN(24) {
	case 0:
		f.reject, f.reason = true, "rejected by the broker"
	case 1:
		f.notSent = true
	case 2:
		f.unknown, f.notPlaced = true, true
	case 3:
		f.unknown = true
		// Of a coin nothing else would ever show that the order was placed.
		f.unlisted = p.refs[0] != coin && p.chance(20)
		if exit && f.unlisted {
			// Else nothing shows that it was placed.
			f.fillsAt, f.bookLag = p.between(0.005, 2.5), p.between(0.005, 0.6)
		}
	case 4:
		f.unknown, f.placeAfter = true, p.between(0.1, 12)
		if exit {
			f.reply, f.placeAfter = p.between(0.003, 0.12), p.between(0.1, 2.5)
		}
	case 5: // the answer is lost, and the request ends after 35 seconds
		f.unknown, f.reply = true, 35*time.Second
	case 6: // the server holds the request
		f.uplink = p.between(1, 30)
		if exit {
			f.uplink = p.between(0.5, 2.5)
		}
	case 7:
		f.parts = []float64{0.3, 0.3, 0.4}
	case 8:
		f.parts = []float64{0.5}
	case 9:
		f.parts = []float64{}
	case 10:
		if p.chance(30) {
			f.queued = true
		}
	case 11:
		if p.chance(30) {
			f.junkID = "0"
		}
	}
	return f
}

// limitFate makes of the fate of an entry one of a limit order: more parts, cancels that
// fail or take long, and brokers that say nothing about what a cancelled order filled.
func (p *player) limitFate(kind string) fate {
	f := p.fate(kind)
	if isExit(kind) || !isOrder(kind) || !p.faulty {
		return f
	}
	switch p.r.IntN(6) {
	case 0:
		f.parts = []float64{}
	case 1:
		f.parts = []float64{0.5}
	case 2:
		f.parts, f.fillsAt = []float64{0.3, 0.3, 0.4}, p.between(0.1, 3)
	}
	f.stuck = p.chance(5)
	if p.chance(15) {
		f.ending = p.between(0.1, 6)
	}
	f.zeroFilled = p.chance(40)
	if (f.zeroFilled || f.noFilled) && f.noPrice {
		// Neither the order nor its trades say what has filled.
		f.noPrice = !p.blind && p.refs[0] != coin
		f.bookLag = p.between(0.005, 0.6)
	}
	if p.refs[0] != coin && p.chance(6) {
		f.hides = p.between(1, 10)
		f.zeroFilled, f.noPush = true, true
	}
	return f
}

// setCap chooses how far beyond the best price an entry may go.
func (p *player) setCap() {
	limit := market.Offset{}
	if p.chance(90) {
		limit = offset([]string{"0.1%", "0.5%", "1%", "2%", "5%", "20%"}[p.r.IntN(6)])
	}
	p.b.send(SetEntryCap{Cap: limit})
}

// play runs the session itself.
func (p *player) play() {
	b := p.b
	p.watch()
	p.turnOn()
	for range 30 + p.r.IntN(60) {
		p.act()
		b.wait(p.between(0.02, 1.8).Seconds())
		if len(b.broken) > 0 {
			return
		}
	}
}

func (p *player) turnOn() {
	p.b.send(TurnOn{Setup: p.b.core.setup.number})
	p.b.wait(p.between(0.1, 0.5).Seconds())
}

func (p *player) act() {
	b, ref := p.b, p.refs[p.r.IntN(len(p.refs))]
	if b.core.finished {
		p.restart()
	}
	if p.capped && !b.core.on && p.chance(10) {
		p.setCap()
	}
	if !b.core.on && p.chance(40) {
		p.turnOn()
	}
	p.answer(false)
	if p.losing {
		p.limitLoss(ref)
	}
	if p.switching && p.chance(12) {
		p.switchMode()
		return
	}
	switch n := p.r.IntN(100); {
	case n < 28:
		side := trade.Buy
		if p.chance(35) {
			side = trade.Sell
		}
		for range 1 + p.r.IntN(3) {
			b.press(ref, side)
			b.wait(p.between(0.01, 0.3).Seconds())
		}
	case n < 40:
		if p.mayExit(ref) {
			b.close(ref)
		}
	case n < 46:
		if p.mayExit(ref) {
			b.half(ref)
		}
	case n < 52:
		if p.mayExit(ref) {
			b.reverse(ref)
		}
	case n < 54:
		if p.mayExit(p.refs...) {
			b.send(CloseAll{PressedAt: b.now})
		}
	case n < 56:
		b.send(CancelAll{PressedAt: b.now})
	case n < 58:
		b.send(TurnOff{Reason: OffByTrader})
	case n < 60:
		b.send(ChangeLots{By: 1 - 2*p.r.IntN(2)})
	case n < 63:
		b.protect(ref, p.protection())
	case n < 80:
		p.move(ref, p.r.Float64()*0.16-0.08)
	case n < 84:
		p.move(ref, p.r.Float64()*0.5-0.25)
	default:
		p.fault()
	}
}

// limitLoss sets, lowers, raises or removes the loss limit now and then. The amounts are
// about what the positions here win and lose.
func (p *player) limitLoss(ref market.Ref) {
	b := p.b
	limit := b.snapshot().Limit
	if limit.State == LimitLocked && !p.losses.was {
		p.losses.locked++
	}
	p.losses.was = limit.State == LimitLocked
	if limit.Unset != "" {
		return
	}
	in := b.core.instrument(ref)
	value, _ := in.PointValue()
	size := b.server.prices[ref].last.Mul(decimal.Max(value, dec("0.001"))).Mul(in.LotSize).Mul(decimal.NewFromInt(int64(b.core.setup.lots)))
	amount := size.Mul(decimal.NewFromFloat(0.005 + p.r.Float64()*0.4)).Add(decimal.Max(limit.Loss.Decimal, decimal.Zero))
	switch raising := limit.Raising; {
	case raising != nil:
		if !b.now.Before(raising.ReadyAt) || p.chance(3) {
			b.send(RaiseLimit{Mode: b.core.mode, Amount: raising.To, Wait: raising.Number})
			if b.snapshot().Limit.Amount.Equal(raising.To) {
				p.losses.raised++
			}
		} else if p.chance(3) {
			b.send(DropRaise{})
		}
	case limit.State == LimitLocked && p.chance(60):
		b.send(RaiseLimit{Mode: b.core.mode, Amount: limit.Amount.Add(amount)})
		if p.chance(70) {
			b.wait(61)
		}
	case limit.State == LimitOff && p.chance(50), p.chance(3):
		b.send(SetLimit{Mode: b.core.mode, Amount: amount, Currency: limit.Currency, LockNow: p.chance(30)})
		p.losses.set++
	case p.chance(1):
		b.send(RemoveLimit{Mode: b.core.mode})
	}
}

// mayExit reports whether the trader dares to close. When the program says that
// the position is not up to date, a careful trader looks at the broker first.
func (p *player) mayExit(refs ...market.Ref) bool {
	for _, a := range p.b.snapshot().Alarms {
		if a.Kind != AlarmPositionLate && a.Kind != AlarmExitUnknown {
			continue
		}
		for _, ref := range refs {
			book := p.b.server.account().book(p.b.now)[a.Key]
			if a.Key.Ref() == ref && (!book.Equal(p.b.server.account().held(ref)) || p.b.server.account().closing(ref)) {
				return false
			}
		}
	}
	return true
}

func (p *player) move(ref market.Ref, by float64) {
	price := p.b.server.prices[ref].last
	price = price.Mul(decimal.NewFromFloat(1 + by))
	tick := p.b.server.list[ref].TickSize
	price = decimal.Max(price.Div(tick).Round(0).Mul(tick), tick.Mul(decimal.NewFromInt(3)))
	p.b.server.setPrice(ref, price)
	p.b.tick(ref)
}

// fault breaks something for a while.
func (p *player) fault() {
	b, s := p.b, p.b.server
	during := func(from, to float64, begin, end func()) {
		begin()
		b.after(p.between(from, to), end)
	}
	switch p.r.IntN(14) {
	case 0:
		during(0.1, 15, func() { s.down = true }, func() { s.down = false })
	case 1:
		during(0.1, 12, func() { s.badBook = true }, func() { s.badBook = false })
	case 2:
		if !p.blind {
			return
		}
		during(0.1, 14, func() { s.emptyBook = true }, func() { s.emptyBook = false })
	case 3:
		if p.seed%3 == 0 {
			during(0.1, 20, func() { s.blankBook = true }, func() { s.blankBook = false })
			return
		}
		during(0.1, 20, func() { s.noOrders = true }, func() { s.noOrders = false })
	case 4:
		during(0.1, 12, s.switchElsewhere, s.switchElsewhere)
	case 5:
		during(0.1, 15, func() {
			s.feedDown = true
			b.step(func() { b.core.connection(stream.State{Status: stream.Connecting}) })
		}, func() {
			s.feedDown = false
			b.step(func() { b.core.connection(stream.State{Status: stream.Connected}) })
		})
	case 6:
		ref := p.refs[p.r.IntN(len(p.refs))]
		during(0.1, 25, func() { s.silent[ref] = true }, func() { s.silent[ref] = false })
	case 7:
		during(0.1, 15, func() { s.noQuotes = true }, func() { s.noQuotes = false })
	case 8:
		during(0.1, 8, func() { b.disk.broken = fmt.Errorf("the disk is full") }, func() { b.disk.broken = nil })
	case 9:
		during(0.1, 8, func() { b.saveTakes = p.between(0.05, 2) }, func() { b.saveTakes = 5 * time.Millisecond })
	case 10:
		p.forget()
		p.buyAgain()
		b.sleep(p.between(1, 60).Seconds())
	case 11:
		p.restart()
	case 12: // a bad price
		ref := p.refs[p.r.IntN(len(p.refs))]
		good := s.prices[ref]
		s.setPrice(ref, good.last.Shift(-1))
		b.tick(ref)
		s.setBook(ref, good)
		b.tick(ref)
	case 13:
		if p.refs[0] == coin && p.seed%2 == 0 {
			return
		}
		b.send(Quit{})
		for range 10 {
			b.wait(p.between(0.05, 0.5).Seconds())
			p.answer(false)
		}
	}
}

// restart ends the program without a warning, and starts it again later.
func (p *player) restart() {
	b := p.b
	if p.refs[0] == coin && (b.disk.broken != nil || len(b.core.damaged) > 0 || b.saveTakes > exitSave || p.seed%2 == 0) {
		return // what was bought of a coin is known only from what was saved
	}
	b.kill()
	p.buyAgain()
	b.wait(p.between(0, 20).Seconds())
	p.forget()
	b.boot()
	b.wait(p.between(0.1, 3).Seconds())
}

// buyAgain lets another program close a position and open it again, at times,
// while nobody here watches.
func (p *player) buyAgain() {
	s := p.b.server
	for _, ref := range p.refs {
		if held := s.account().held(ref); ref != coin && !held.IsZero() && p.chance(30) {
			s.boughtAgain(ref, s.prices[ref].last.String())
		}
	}
}

// answer replies to what the program asks. A wise trader looks at the broker
// before saying that a position is gone.
func (p *player) answer(wise bool) {
	b := p.b
	for _, q := range slices.Clone(b.core.questions) {
		if !wise && p.chance(60) {
			continue
		}
		answer := q.Choices[p.r.IntN(len(q.Choices))].Answer
		switch {
		case q.Kind == AskNotReported:
			answer = AnswerNo
			if b.server.accounts[b.core.mode].held(q.Key.Ref()).IsZero() {
				answer = AnswerYes
			}
		case q.Kind == AskEndWait && answer == AnswerYes && (b.server.account().placed(q.Key.Ref()) || strings.Contains(q.Text, "has an order like")):
			continue
		case wise && q.Kind == AskPastStop:
			answer = AnswerClose
		case wise && q.Kind == AskEndWait:
			continue
		case wise && q.Kind == AskQuit:
			answer = AnswerStay
		}
		if a := b.core.find(b.core.mode, q.Key); a != nil && q.Kind == AskNotReported && answer == AnswerYes {
			for _, o := range a.flying() {
				if !o.reduces() {
					p.gaveUp[o] = true // it can be found again before the next check
				}
			}
		}
		b.send(Reply{Question: q.ID, Answer: answer})
		p.noteGivenUp() // one can be found again before the next check
	}
}

// forget starts the clocks of the protection check again: the program cannot
// protect anything while it does not run.
func (p *player) forget() { clear(p.open); clear(p.naked); clear(p.limits) }

// watch checks ten times a second that every open position is protected.
func (p *player) watch() {
	p.check()
	p.b.after(100*time.Millisecond, p.watch)
}

const (
	seenAfter  = 3 * time.Second  // a position must be protected this long after the book shows it
	nakedAfter = 8 * time.Second  // for causes that raise an alarm only after a while
	openAfter  = 8 * time.Second  // a limit entry must have ended this long after its number is known
	againAfter = 12 * time.Second // the same for one of the last session, which can be from an earlier day
	foundAfter = 40 * time.Second // and this long after it was placed when the answer was lost
)

func (p *player) check() {
	b := p.b
	p.checkModes()
	for _, q := range b.core.questions {
		if q.Mode != b.core.mode {
			b.breaks("a question about %s in %s is on screen in %s mode", q.Key.Symbol, q.Mode, b.core.mode)
		}
	}
	if b.asleep || b.dead || b.core.mode != b.server.mode || b.core.suspect || b.core.ending {
		p.forget()
		return
	}
	account := b.server.account()
	p.checkLimits(account)
	book := account.book(b.now)
	for _, ref := range p.refs {
		held := account.held(ref)
		p.checkSize(ref, held)
		name := string(b.server.mode) + ref.Symbol
		blind := b.server.booksEmpty() || b.server.down || b.server.badBook || (b.server.noOrders || b.server.blankBook) && ref == coin
		if held.IsZero() || book[b.key(ref)].IsZero() || blind || account.lost(ref) {
			delete(p.open, name)
			delete(p.naked, name)
			continue
		}
		if _, ok := p.open[name]; !ok {
			p.open[name] = b.now
		}
		if b.now.Sub(p.open[name]) < seenAfter {
			continue
		}
		problem := p.problem(ref, held)
		if problem == "" {
			delete(p.naked, name)
			continue
		}
		if _, ok := p.naked[name]; !ok {
			p.naked[name] = b.now
		}
		if b.now.Sub(p.naked[name]) > nakedAfter {
			b.breaks("%s of %s in %s has %s and no alarm", held, ref.Symbol, b.server.mode, problem)
			p.forget()
		}
	}
}

// checkLimits checks that no limit entry is open for long unless an alarm says so.
func (p *player) checkLimits(account *simAccount) {
	b := p.b
	for _, o := range account.orders {
		never := o.fate.unknown && o.fate.unlisted // nothing can tell the program that it is there
		if !o.fate.limit.IsPositive() || o.Status.Ended() || o.lost || never {
			delete(p.limits, o)
			continue
		}
		since := p.limits[o]
		if since.open.IsZero() {
			since.open = b.now
		}
		if since.known.IsZero() && b.core.byID[orderKey{o.mode, o.ID}] != nil {
			since.known = b.now
		}
		p.limits[o] = since
		within := openAfter
		if o.run != b.run {
			within = againAfter
		}
		if b.now.Sub(since.open) <= foundAfter && (since.known.IsZero() || b.now.Sub(since.known) <= within) {
			continue
		}
		b.core.now = b.now
		if !slices.ContainsFunc(b.core.alarms(), func(a Alarm) bool { return a.Key.Ref() == o.Ref || a.Kind == AlarmFault }) {
			b.breaks("the limit order %s of %s is open for %v and no alarm says so", o.ID, o.Ref.Symbol, b.now.Sub(since.open))
			p.forget()
			return
		}
	}
}

// problem says what is wrong with the protection of a position, or "".
func (p *player) problem(ref market.Ref, held decimal.Decimal) string {
	b := p.b
	b.core.now = b.now
	a := b.contract(ref)
	if slices.ContainsFunc(b.core.alarms(), func(alarm Alarm) bool { return alarm.Key == b.key(ref) || alarm.Kind == AlarmFault }) {
		return ""
	}
	switch {
	case a == nil:
		return "no record"
	case a.stop == nil && a.exit != nil:
		return "" // being closed; it raises an alarm when that takes too long
	case a.stop == nil:
		return "no stop"
	case a.stop.Long != held.IsPositive():
		return "a stop for the other side"
	case b.core.stopSnapshot(a).State == StopNoPrice:
		return "a stop that does not work"
	}
	return ""
}

// noteGivenUp remembers the orders the program takes for not placed just now.
func (p *player) noteGivenUp() {
	for _, o := range p.b.core.history {
		if o.final == OrderNotPlaced || o.final == OrderUnknown && !o.reduces() {
			p.gaveUp[o] = true
		}
	}
}

// checkSize checks the limit. Orders the trader gave up on, and those that came
// in the wrong mode, can be on top of it. So can a limit entry whose fill both books hid
// for a while: once they have shown nothing it does not count any more, or every entry that
// does not fill would use up the limit for a minute.
func (p *player) checkSize(ref market.Ref, held decimal.Decimal) {
	limit := p.b.core.instrument(ref).PositionLimit(p.b.cfg.MaxLots)
	p.noteGivenUp()
	for o := range p.gaveUp {
		if o.key.Ref() == ref {
			limit = limit.Add(o.held.Abs()).Add(o.quantity)
		}
	}
	for _, o := range p.b.server.account().orders {
		if o.Ref == ref && (o.mode != o.meant || o.fate.limit.IsPositive() && o.fate.hides > 0) {
			limit = limit.Add(o.Quantity)
		}
	}
	if held.Abs().GreaterThan(limit) && p.b.run == 1 {
		p.b.breaks("%s of %s is above the limit of %s", held, ref.Symbol, limit)
	}
}

// finish ends the faults, lets the price run through every stop in both modes,
// and returns what is wrong then.
func (p *player) finish() []string {
	b, s := p.b, p.b.server
	if len(b.broken) > 0 {
		return b.broken
	}
	b.wait(45) // the faults that are still on end by themselves
	p.endSwitches()
	p.faulty = false
	s.down, s.badBook, s.emptyBook, s.noOrders, s.blankBook, s.noQuotes, s.feedDown = false, false, false, false, false, false, false
	clear(s.silent)
	b.disk.broken, b.saveTakes = nil, 5*time.Millisecond
	for _, account := range s.accounts {
		for _, o := range account.orders {
			o.fate.stuck = false
		}
	}
	b.step(func() { b.core.connection(stream.State{Status: stream.Connected}) })
	if b.core.finished {
		p.restart()
	}

	var problems []string
	for range 2 {
		s.switchElsewhere()
		b.wait(5)
		for range 150 {
			p.answer(true)
			calm := true
			for _, ref := range p.refs {
				if held := s.account().held(ref); !held.IsZero() {
					calm = false
					p.move(ref, 0.05*float64(-held.Sign())) // against the position
				}
			}
			b.wait(1)
			if calm {
				break
			}
		}
		b.wait(16)
		problems = append(problems, p.ending()...)
	}
	p.counted, p.exact = b.checkResults()
	return append(b.broken, problems...)
}

// ending checks one mode after everything has had time to settle.
func (p *player) ending() (problems []string) {
	b := p.b
	alarms := b.snapshot().Alarms
	p.alarmed = p.alarmed || len(alarms) > 0
	for _, ref := range p.refs {
		held := b.server.account().held(ref)
		if b.server.account().lost(ref) {
			continue
		}
		about := func(a Alarm) bool { return a.Key.Ref() == ref }
		position, listed := b.snapshot().Position(b.key(ref))
		switch {
		case slices.ContainsFunc(alarms, about):
		case !held.IsZero():
			problems = append(problems, fmt.Sprintf("%s of %s in %s is left without an alarm", held, ref.Symbol, b.server.mode))
		case listed && position.Mode == b.server.mode:
			problems = append(problems, fmt.Sprintf("%s is flat in %s but shown as %s", ref.Symbol, b.server.mode, position.Quantity))
		}
	}
	return problems
}
