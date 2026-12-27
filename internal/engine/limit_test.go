package engine

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// These tests are about entries that are limit orders. In all of them the ask is 100.05 and
// the bid 99.95 at the press, so with a cap of 2% a buy may pay 102.05 and a sell may get
// 98 at least.

const limitBuy = "entry BUY 130 limit 102.05"

// openAtBroker counts the limit orders that can still fill.
func (b *bench) openAtBroker() int {
	count := 0
	for _, account := range b.server.accounts {
		for _, o := range account.orders {
			if o.fate.limit.IsPositive() && !o.Status.Ended() {
				count++
			}
		}
	}
	return count
}

// wantFlat checks that nothing is held, protected or open any more.
func (b *bench) wantFlat() {
	b.t.Helper()
	b.wantHeld(call, 0)
	if a := b.contract(call); a != nil && (a.stop != nil || a.exposed() || len(a.orders) > 0) {
		low, high := a.span()
		b.fail("there is still something: from %s to %s, held %s, base %s, seen %v, orders %d, settling %v, closeAfter %v, exit %+v, stop %+v",
			low, high, a.held(), a.base, a.seen, len(a.orders), a.settling, a.closeAfter, a.exit, a.stop)
	}
	if n := b.openAtBroker(); n > 0 {
		b.fail("%d limit orders are still open", n)
	}
	b.wantNoAlarm()
}

func TestLimitEntryThatFillsAtOnce(t *testing.T) {
	b := newBench(t)
	b.openLimit()
	b.wait(4)
	b.wantSent(limitBuy)
	b.wantHeld(call, 130)
	if b.server.cancels != 0 {
		b.fail("%d cancels were sent for an order that had filled", b.server.cancels)
	}
	if s := b.stop(call); s.State != StopWorking || !s.StopPrice.Equal(dec("90.05")) {
		b.fail("the stop is %+v, want it 10 below the fill at 100.05", s)
	}
	if o := b.lastOrder(); o.State != OrderFilled || !o.Limit.Equal(dec("102.05")) {
		b.fail("the order is %+v", o)
	}
	b.wantNoAlarm()
}

func TestLimitEntryThatDoesNotFill(t *testing.T) {
	b := newBench(t)
	b.openLimit(fate{parts: []float64{}})
	b.wait(1.9)
	if b.server.cancels != 0 {
		b.fail("it was cancelled too early")
	}
	b.wait(0.4)
	if b.server.cancels != 1 {
		b.fail("%d cancels were sent", b.server.cancels)
	}
	b.wait(4)
	if b.server.cancels != 1 {
		b.fail("%d cancels were sent", b.server.cancels)
	}
	b.wantFlat()
	b.wantMessage("BUY " + call.Symbol + ": nothing filled up to 102.05")
	b.wantNoMessage("outside this terminal")
	if o := b.lastOrder(); o.State != OrderCancelled || !o.Filled.Valid || !o.Filled.Decimal.IsZero() {
		b.fail("the order is %+v", o)
	}
	b.buy()
	b.wait(3)
	b.wantSent(limitBuy, limitBuy)
	b.wantHeld(call, 130)
}

// A part of the order fills. The stop covers just that part, because the server works out
// what a full close has to sell.
func TestLimitEntryThatFillsInPart(t *testing.T) {
	b := newBench(t)
	b.openLimit(fate{parts: []float64{0.5}})
	b.wait(5)
	b.wantHeld(call, 65)
	b.wantMessage("BUY " + call.Symbol + ": 65 of 130 filled, the rest was cancelled")
	if o := b.lastOrder(); o.State != OrderCancelled || !o.Filled.Decimal.Equal(dec("65")) {
		b.fail("the order is %+v", o)
	}
	if s := b.stop(call); s.State != StopWorking || !s.StopPrice.Equal(dec("90.05")) {
		b.fail("the stop is %+v", s)
	}
	b.price(call, "90")
	b.wait(4)
	b.wantSent(limitBuy, "stop CLOSE")
	b.wantFlat()
}

// It is left alone for half a second after the reply, so that somebody can see whether it
// has filled. When there is no reply for long, the order book names it.
func TestLimitEntryWithASlowReply(t *testing.T) {
	for _, test := range []struct{ reply, early, late float64 }{{2.5, 2.9, 3.2}, {20, 3.4, 5}} {
		b := newBench(t)
		b.openLimit(fate{parts: []float64{}, reply: secs(test.reply)})
		b.wait(test.early)
		if b.server.cancels != 0 {
			b.fail("a reply after %v s: it was cancelled too early", test.reply)
		}
		b.wait(test.late - test.early)
		if b.server.cancels != 1 {
			b.fail("a reply after %v s: %d cancels were sent", test.reply, b.server.cancels)
		}
		b.wait(20)
		b.wantFlat()
	}
}

func TestLimitEntryThatFillsWhileItIsCancelled(t *testing.T) {
	b := newBench(t)
	b.openLimit(fate{parts: []float64{}, ending: 300 * time.Millisecond})
	b.until("the cancel", func() bool { return b.server.cancels == 1 })
	o := b.server.account().orders[0]
	b.server.fill(o, o.Quantity)
	b.wait(4)
	b.wantHeld(call, 130)
	if o := b.lastOrder(); o.State != OrderFilled {
		b.fail("the order is %+v", o)
	}
	if s := b.stop(call); s.State != StopWorking {
		b.fail("the stop is %+v", s)
	}
	b.wantNoAlarm()
	b.wantNoMessage("cancelled")
}

func TestPartThatFillsAfterTheCancelWasAccepted(t *testing.T) {
	b := newBench(t)
	b.openLimit(fate{parts: []float64{}, ending: 500 * time.Millisecond})
	b.until("the answer to the cancel", func() bool { return b.contract(call).orders[0].answered })
	b.server.fill(b.server.account().orders[0], dec("65"))
	b.wait(5)
	b.wantHeld(call, 65)
	if s := b.stop(call); s.State != StopWorking {
		b.fail("the stop is %+v", s)
	}
	b.wantMessage("65 of 130 filled")
	b.wantNoAlarm()
}

func TestLimitEntryThatCannotBeCancelled(t *testing.T) {
	b := newBench(t)
	b.openLimit(fate{parts: []float64{}, stuck: true})
	b.wait(6.5)
	b.wantNoAlarm()
	b.wait(1)
	b.wantAlarm(AlarmNotCancelled)
	alarm := b.snapshot().Alarms[0]
	if alarm.Title != "A LIMIT ORDER COULD NOT BE CANCELLED" || !strings.Contains(alarm.Text, "can still fill up to 102.05") ||
		!strings.Contains(alarm.Text, "A stop here covers what fills") {
		b.fail("the alarm is %+v", alarm)
	}
	if n := b.server.cancels; n < 3 || n > 4 {
		b.fail("%d cancels in 5 seconds", n)
	}
	o := b.server.account().orders[0]
	b.server.fill(o, o.Quantity)
	b.wait(4)
	b.wantNoAlarm()
	b.wantHeld(call, 130)
	if s := b.stop(call); s.State != StopWorking {
		b.fail("the stop is %+v", s)
	}
}

func TestLimitEntryWithoutAStopThatCannotBeCancelled(t *testing.T) {
	b := newBench(t)
	b.send(SetProtection{})
	b.openLimit(fate{parts: []float64{}, stuck: true})
	b.wait(8)
	b.wantAlarm(AlarmNotCancelled)
	if text := b.snapshot().Alarms[0].Text; !strings.Contains(text, "What fills has NO stop") {
		b.fail("the alarm says %q", text)
	}
}

func TestLimitEntryWithAnUnknownOutcome(t *testing.T) {
	for name, test := range map[string]struct {
		parts   []float64
		held    float64
		cancels int
	}{
		"it rests":      {[]float64{}, 0, 1},
		"it had filled": {nil, 130, 0},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.openLimit(fate{parts: test.parts, unknown: true, noPush: true})
			b.wait(8)
			b.wantSent(limitBuy)
			b.wantHeld(call, test.held)
			if b.server.cancels != test.cancels {
				b.fail("%d cancels were sent, want %d", b.server.cancels, test.cancels)
			}
			if b.openAtBroker() > 0 {
				b.fail("the order is still open")
			}
			b.wantNoAlarm()
		})
	}
}

// While nobody can look for it, an entry whose answer was lost can rest at the broker and
// fill at any moment. An alarm has to say so, as it does while the server is in the other
// mode.
func TestUnknownLimitEntryThatNobodyCanLookFor(t *testing.T) {
	for name, set := range map[string]func(*simServer, bool){
		"nothing answers":                 func(s *simServer, on bool) { s.down = on },
		"the order book cannot be read":   func(s *simServer, on bool) { s.noOrders = on },
		"the order book is blank instead": func(s *simServer, on bool) { s.blankBook = on },
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.openLimit(fate{parts: []float64{}, unknown: true, noPush: true, placeAfter: 2 * time.Second})
			b.wait(1)
			set(b.server, true)
			b.wait(20)
			b.wantAlarm(AlarmNotCancelled)
			said := ""
			for _, alarm := range b.snapshot().Alarms {
				if alarm.Kind == AlarmNotCancelled {
					said = alarm.Text
				}
			}
			for _, part := range []string{"no telling whether the BUY order", "up to 102.05", "at your broker"} {
				if !strings.Contains(said, part) {
					b.fail("the alarm does not say %q: %s", part, said)
				}
			}
			set(b.server, false)
			b.wait(12)
			if b.openAtBroker() > 0 {
				b.fail("the order is still open")
			}
			b.wantNoAlarm()
			b.wantSent(limitBuy)
		})
	}
}

// The same when the order book has an open order like it that can be of another program: it
// is not cancelled on a guess, so the trader has to know of it. Seed 63486 of the random
// sessions found this.
func TestUnknownLimitEntryThatLooksLikeAnotherOrder(t *testing.T) {
	b := newBench(t)
	b.server.blankBook = true // so nobody knows which orders were there before
	b.wait(45)
	b.openLimit(fate{parts: []float64{}, unknown: true, noPush: true})
	b.wait(2)
	b.server.blankBook = false
	b.wait(12)
	b.wantAlarm(AlarmNotCancelled)
	if said := b.snapshot().Alarms[0].Text; !strings.Contains(said, "like it") || !strings.Contains(said, "up to 102.05") {
		b.fail("the alarm says %q", said)
	}
	if b.server.cancels != 0 {
		b.fail("%d cancels were sent", b.server.cancels)
	}
	b.server.account().orders[0].Status = trade.OrderCancelled // by the trader, at the broker
	b.wait(35)
	b.wantNoAlarm()
	b.wantSent(limitBuy)
}

// The trader ends the wait before the order book shows such a row, so he cannot know of it.
// When the question has named it, he has said that it is not his. Seed 507441 of the random
// sessions found this.
func TestLimitEntryThatWasGivenUpLooksLikeAnOpenOrder(t *testing.T) {
	for name, told := range map[string]bool{"not told": false, "told": true} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.server.blankBook = true // so nobody knows which orders were there before
			b.wait(45)
			b.openLimit(fate{parts: []float64{}, unknown: true, noPush: true, placeAfter: 5 * time.Second})
			if told {
				b.server.blankBook = false
				b.until("the row is seen", func() bool { return b.core.history[0].unsure })
			}
			b.giveUp()
			b.server.blankBook = false
			b.wait(12)
			if b.hasAlarm(AlarmNotCancelled) == told {
				b.fail("told %v, and the alarms are %+v", told, b.snapshot().Alarms)
			}
			b.server.account().orders[0].Status = trade.OrderCancelled // by the trader, at the broker
			b.wait(8)
			b.wantNoAlarm()
			b.wantSent(limitBuy)
		})
	}
}

// The alarm about a cancel that did not work stays when nobody finds the order any more.
// Seed 64744 of the random switches found this.
func TestLimitEntryNotCancelledThatIsNotFoundAnyMore(t *testing.T) {
	b := newBench(t)
	b.openLimit(fate{parts: []float64{}, noPush: true})
	b.until("it is accepted", func() bool { return len(b.core.history) == 1 && b.core.history[0].phase == phaseAccepted })
	b.server.down = true
	o := b.core.history[0]
	b.until("its cancel is late", func() bool { return b.hasAlarm(AlarmNotCancelled) })
	b.until("it is not found", func() bool {
		if !b.hasAlarm(AlarmNotCancelled) {
			b.fail("the alarm went away while the order is open")
		}
		return o.phase == phaseUnknown
	})
	for range 100 {
		b.wait(0.2)
		if !b.hasAlarm(AlarmNotCancelled) {
			b.fail("the alarm went away while the order is open")
		}
	}
}

// The next start knows the order, but cannot reach the server to cancel it. It can be from
// an earlier day, so nothing is said as soon as the server answers and does not know it.
// Seed 112302 of the random switches found this.
func TestRestartWithALimitEntryThatNobodyCanLookFor(t *testing.T) {
	for name, open := range map[string]bool{"open": true, "from an earlier day": false} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.openLimit(fate{parts: []float64{}, noPush: true})
			b.until("it is accepted", func() bool { return len(b.core.history) == 1 && b.core.history[0].phase == phaseAccepted })
			b.wait(0.2)
			b.kill()
			if !open {
				b.server.account().orders = nil
			}
			b.boot()
			b.until("the mode is known", func() bool { return b.core.mode == trade.ModeLive && len(b.core.history) == 1 })
			b.server.down = true
			b.wait(11)
			b.wantAlarm(AlarmNotCancelled)
			b.server.down = false
			b.wait(12)
			if b.hasAlarm(AlarmNotCancelled) {
				b.fail("the alarm stays")
			}
			if open && b.server.account().orders[0].Status != trade.OrderCancelled {
				b.fail("the order is still open")
			}
			b.wantSent(limitBuy)
		})
	}
}

// Two entries with a lost answer, and the trader says of the first that it was never placed.
// It fills after all. The server names the average price in the place of its limit, so its
// row is taken for the second one, and the next press is sent although that one is still on its way. All three
// were wanted, and the stop covers them. Seeds 208020 and 214248 of the random sessions
// found this.
func TestLostLimitEntryThatLooksLikeTheOneBefore(t *testing.T) {
	b := newBench(t)
	b.server.asAverage = true
	b.limits("2%")
	b.turnOn()
	b.next(fate{unknown: true, placeAfter: 6 * time.Second, noPush: true})
	b.buy()
	b.giveUp()
	b.price(call, "99")
	b.wait(0.5)
	b.next(fate{unknown: true, placeAfter: 7 * time.Second, noPush: true})
	b.buy()
	first := func() *simOrder { return b.server.account().orders[0] }
	b.until("the first one is found", func() bool {
		return len(b.server.account().orders) == 1 && b.core.byID[orderKey{first().mode, first().ID}] != nil
	})
	if o := b.core.byID[orderKey{first().mode, first().ID}]; o.limit.Equal(first().fate.limit) {
		b.fail("the two can be told apart, so the check of the bench can be strict")
	}
	b.next(fate{parts: []float64{}, noPush: true})
	b.buy()
	b.until("all three are placed", func() bool { return len(b.server.account().orders) == 3 })
	b.wait(20) // the fill of the last one counts twice until the position book has settled it
	b.wantMine(call, 130)
	if s := b.stop(call); s.State != StopWorking {
		b.fail("the stop is %+v", s)
	}
	b.wantNoAlarm()
}

// The answer takes long, and the order book cannot be read or is blank meanwhile. Seed
// 300540 of the random switches found this.
func TestLimitEntryThatIsNotAnsweredForLong(t *testing.T) {
	for name, set := range map[string]func(*simServer, bool){
		"order book cannot be read": func(s *simServer, on bool) { s.noOrders = on },
		"order book blank":          func(s *simServer, on bool) { s.blankBook = on },
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.openLimit(fate{parts: []float64{}, unknown: true, reply: 35 * time.Second, noPush: true})
			set(b.server, true)
			b.wait(8)
			b.wantNoAlarm()
			b.wait(4)
			b.wantAlarm(AlarmNotCancelled)
			b.wait(20)
			b.wantAlarm(AlarmNotCancelled)
			set(b.server, false)
			b.wait(5)
			b.wantNoAlarm()
			if status := b.server.account().orders[0].Status; status != trade.OrderCancelled {
				b.fail("the order is %v at the broker", status)
			}
			b.wantSent(limitBuy)
		})
	}
}

// The position grew by just as much for another reason, so the entry whose answer was lost
// counts as filled. The server places it only then, and it rests. Seed 602838 of the random
// sessions found this.
func TestLostLimitEntryThatWasTakenForFilled(t *testing.T) {
	b := newBench(t)
	b.openLimit(fate{parts: []float64{}, unknown: true, noPush: true, placeAfter: 15 * time.Second})
	b.wait(1)
	b.server.elsewhere(call, 130)
	b.until("it counts as filled", func() bool { return b.core.history[0].final == OrderFilled })
	if len(b.server.account().orders) != 0 {
		b.fail("it was placed already")
	}
	b.until("it is placed", func() bool { return len(b.server.account().orders) == 1 })
	b.wait(8)
	if status := b.server.account().orders[0].Status; status != trade.OrderCancelled {
		b.fail("the order is %v at the broker", status)
	}
	b.wait(10)
	b.wantSent(limitBuy)
	b.wantHeld(call, 130)
	if p, _ := b.snapshot().Position(b.key(call)); !p.Quantity.Equal(dec("130")) || p.Stop.State != StopWorking {
		b.fail("the position is %+v", p)
	}
}

// After a restart it has to be looked up first whether this is a coin, which decides how its
// row in the position book is read. A cancel does not wait for that. Seed 608816 of the
// random sessions found this.
func TestRestartWithALimitEntryInAnUnknownInstrument(t *testing.T) {
	b := newBench(t, withStart(Start{Symbol: perp.Symbol, Exchange: perp.Exchange, Lots: 1, Protection: ptr(protection("5%", "", ""))}))
	b.limits("2%")
	b.turnOn()
	b.next(fate{parts: []float64{}, noPush: true})
	b.press(perp, trade.Buy)
	b.until("it is accepted", func() bool { return len(b.core.history) == 1 && b.core.history[0].phase == phaseAccepted })
	b.wait(0.2)
	b.kill()
	b.server.noLookup = true
	b.boot()
	b.wait(3)
	if a := b.contract(perp); a == nil || !pending(a.in) {
		b.fail("the instrument is known: %+v", a)
	}
	if status := b.server.account().orders[0].Status; status != trade.OrderCancelled {
		b.fail("the order is %v at the broker, %d cancels were sent", status, b.server.cancels)
	}
	b.server.noLookup = false
	b.wait(70)
	b.wantHeld(perp, 0)
	b.wantNoAlarm()
}

// The request hangs, and the order of another program is taken for the entry. That position
// is closed and forgotten before the reply brings the id of the own order, which then has to
// be followed like any other. Seed 810735 of the random sessions found this.
func TestLateReplyAfterThePositionWasForgotten(t *testing.T) {
	for name, limit := range map[string]bool{"market": false, "limit": true} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			if limit {
				b.limits("2%")
			}
			b.turnOn()
			b.send(ChangeLots{By: 1})
			slow := fate{uplink: 25 * time.Second, noPush: true}
			if limit {
				slow.parts = []float64{}
			}
			b.next(slow)
			b.buy()
			b.wait(0.5)
			b.server.tradedElsewhere(call, trade.Buy, 130)
			b.until("the other order is taken for it", func() bool { return b.core.history[0].guessed })
			b.wait(2)
			b.close(call)
			b.until("nothing is held", func() bool { return b.contract(call) == nil })
			b.until("the reply", func() bool { return !b.core.history[0].open })
			b.wait(9)
			if limit {
				b.wantHeld(call, 0)
				if n := b.openAtBroker(); n > 0 {
					b.fail("%d limit orders are still open", n)
				}
				return
			}
			b.wantHeld(call, 130)
			b.wantStop(call, StopWorking, "90")
		})
	}
}

// The request hangs, and the order of another program is taken for the entry. Until the
// reply comes the own order can still be placed, so no other limit entry goes out beside
// it. Seed 910355 of the random sessions found this.
func TestLimitEntryWhileTheRequestBeforeItHangs(t *testing.T) {
	b := newBench(t)
	b.openLimit(fate{uplink: 25 * time.Second, noPush: true, parts: []float64{}})
	b.wait(0.5)
	b.server.tradedElsewhere(call, trade.Buy, 130)
	b.until("the other order is taken for it", func() bool { return b.core.history[0].guessed })
	b.wait(2)
	b.close(call)
	b.until("nothing is held", func() bool { return b.contract(call) == nil })
	b.buy()
	b.wait(4)
	b.wantMessage("the answer to the limit order before it has not come yet")
	if n := len(b.core.history); n != 2 {
		b.fail("%d orders were sent, want the entry and the close", n)
	}
	b.until("the reply", func() bool { return !b.core.history[0].open })
	b.wait(9)
	b.wantHeld(call, 0)
	b.buy()
	b.wait(1)
	b.wantHeld(call, 130)
}

// A market order of live mode was lost. A limit order for sandbox mode reaches live mode,
// because the server has changed, and its row shows up before its answer. A row with a
// limit is that of the limit order. Seed 1005422 of the random sessions found this.
func TestStrayLimitEntryBesideALostMarketOrder(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{unknown: true, notPlaced: true})
	b.buy()
	b.wait(5)
	b.server.mode = trade.ModeSandbox
	b.wait(8)
	b.limits("2%")
	b.turnOn()
	b.next(fate{wrongMode: true, reply: 4 * time.Second, parts: []float64{}, noPush: true})
	b.buy()
	b.wait(0.2)
	b.server.mode = trade.ModeLive
	b.wait(12)
	orders := b.server.account().orders
	if len(orders) != 1 || orders[0].Status != trade.OrderCancelled {
		b.fail("the orders in live mode are %+v", orders)
	}
	if o := b.core.history[0]; o.orderID != "" {
		b.fail("the market order has the id %s", o.orderID)
	}
}

func TestLimitEntryWithOddAnswers(t *testing.T) {
	for name, f := range map[string]fate{
		"an id that means nothing": {parts: []float64{0.5}, junkID: "x"},
		"the update comes first":   {parts: []float64{0.5}, early: true, reply: 300 * time.Millisecond},
		"no updates":               {parts: []float64{0.5}, noPush: true},
		"no price":                 {parts: []float64{0.5}, noPrice: true},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.openLimit(f)
			b.wait(20)
			b.wantSent(limitBuy)
			b.wantHeld(call, 65)
			if b.openAtBroker() > 0 {
				b.fail("the order is still open")
			}
			if s := b.stop(call); s.State != StopWorking {
				b.fail("the stop is %+v", s)
			}
			b.wantNoAlarm()
		})
	}
}

func TestLimitEntryInTheWrongMode(t *testing.T) {
	b := newBench(t, withMode(trade.ModeSandbox))
	b.openLimit(fate{parts: []float64{}, wrongMode: true})
	b.wait(0.2)
	b.server.mode = trade.ModeLive
	b.wait(6)
	b.wantOff(OffWrongMode)
	if b.server.cancels == 0 || b.openAtBroker() > 0 {
		b.fail("%d cancels, %d orders are open", b.server.cancels, b.openAtBroker())
	}
}

func TestUpdatesTwiceAndInReverseOrder(t *testing.T) {
	b := newBench(t)
	b.openLimit(fate{parts: []float64{0.5}, noPush: true})
	b.wait(1)
	o := b.server.account().orders[0]
	partly := b.server.row(o)
	b.until("the end", func() bool { return o.Status.Ended() })
	ended := b.server.row(o)
	for _, row := range []trade.Order{ended, partly, ended, partly} {
		b.step(func() { b.core.update(streamed(row, b.now)) })
	}
	b.wait(4)
	b.wantHeld(call, 65)
	b.wantNoAlarm()
	if p, _ := b.snapshot().Position(b.key(call)); !p.Quantity.Equal(dec("65")) || !p.Here.Equal(dec("65")) {
		b.fail("the position is %+v", p)
	}
}

// Without a cap everything stays as it was.
func TestEntriesAreMarketOrdersUntilACapIsSet(t *testing.T) {
	b := newBench(t)
	if s := b.snapshot(); s.EntryCap.IsSet() || !s.Setup.Panels[0].BuyLimit.IsZero() {
		b.fail("the cap is %q, the limit %s", s.EntryCap, s.Setup.Panels[0].BuyLimit)
	}
	b.open()
	b.wantSent("entry BUY 65")
	b.close(call)
	b.wait(3)
	b.send(TurnOff{Reason: OffByTrader})
	b.limits("2%")
	b.send(SetEntryCap{})
	b.turnOn()
	b.buy()
	b.wait(2)
	b.wantSent("entry BUY 65", "close CLOSE", "entry BUY 65")
}

func TestTheCapIsSavedAndShown(t *testing.T) {
	b := newBench(t)
	b.limits("2%")
	b.wantMessage("entries are limit orders now, at most 2% beyond the best price")
	s := b.snapshot()
	if p := s.Setup.Panels[0]; s.EntryCap.String() != "2%" || !p.BuyLimit.Equal(dec("102.05")) || !p.SellLimit.Equal(dec("98")) {
		b.fail("the cap is %q, the limits are %s and %s", s.EntryCap, p.BuyLimit, p.SellLimit)
	}
	b.kill()
	b.boot()
	b.wait(2)
	if got := b.snapshot().EntryCap.String(); got != "2%" {
		b.fail("after a restart the cap is %q", got)
	}
	b.send(SetEntryCap{})
	b.wantMessage("entries are market orders now")
	for _, bad := range []market.Offset{mustOffset(t, "5"), mustOffset(t, "21%"), mustOffset(t, "0.05%"), {Value: dec("-1"), Percent: true}} {
		b.send(SetEntryCap{Cap: bad})
		if got := b.core.entryCap; got.IsSet() {
			b.fail("%q was taken", bad)
		}
	}
	b.wantMessage("not changed: the cap must be from 0.1% to 20%")
}

func TestACapThatCannotBeRead(t *testing.T) {
	b := newBench(t, with(func(b *bench) { b.disk.settings = store.Settings{Lots: 2, CapUnread: true} }))
	b.wantMessage("entries are MARKET orders: the saved cap could not be read")
	if s := b.snapshot(); s.EntryCap.IsSet() || !s.EntryCapUnread || s.Setup.Lots != 2 {
		b.fail("the cap is %q, unread %v, lots %d", s.EntryCap, s.EntryCapUnread, s.Setup.Lots)
	}
	b.kill() // the start before has saved other settings, and nobody has chosen yet
	b.boot()
	b.wait(2)
	b.wantTold(2, "the saved cap could not be read")
	b.send(SetEntryCap{})
	b.wait(0.1)
	if b.snapshot().EntryCapUnread || b.disk.settings.CapUnread {
		b.fail("the trader has chosen, and it still says that the cap could not be read")
	}
}

// The kind of the entries is part of what the trader has confirmed.
func TestTheCapCannotChangeWhileScalpingIsOn(t *testing.T) {
	b := newBench(t)
	b.send(TurnOn{Setup: b.core.setup.number})
	b.send(SetEntryCap{Cap: mustOffset(t, "2%")})
	b.wait(0.5)
	b.send(SetEntryCap{Cap: mustOffset(t, "2%")})
	if b.core.entryCap.IsSet() || !b.core.on {
		b.fail("the cap is %q, scalping is on: %v", b.core.entryCap, b.core.on)
	}
	b.wantMessage("scalping is on, press Esc first to change the entry orders")

	b = newBench(t)
	shown := b.core.setup.number
	b.limits("2%")
	b.send(TurnOn{Setup: shown})
	b.wait(1)
	if b.core.on {
		b.fail("scalping turned on although the window had shown market orders")
	}
	b.wantMessage("the screen had just changed")
}

func TestNoLimitWithoutAFreshPrice(t *testing.T) {
	for name, test := range map[string]struct {
		prepare func(*bench)
		press   func(*bench)
		why     string // "" when it is sent
	}{
		"no ask": {func(b *bench) {
			b.server.noDepth = true
			b.book(call, "100", "99.95", "")
			b.wait(5.1)
		}, (*bench).buy, "there is no fresh ask, so no limit can be worked out"},
		"a sell needs the bid only": {func(b *bench) {
			b.server.noDepth = true
			b.book(call, "100", "99.95", "")
			b.wait(5.1)
		}, (*bench).sell, ""},
		"no bid": {func(b *bench) {
			b.server.noDepth = true
			b.book(call, "100", "", "100.05")
			b.wait(5.1)
		}, (*bench).sell, "there is no fresh bid, so no limit can be worked out"},
		"a price that jumped": {func(b *bench) {
			b.server.noQuotes = true
			b.book(call, "100", "99.95", "180")
		}, (*bench).buy, "the ask has just jumped, so no limit can be worked out yet"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.limits("2%")
			b.turnOn()
			test.prepare(b)
			b.server.requests = nil
			test.press(b)
			b.wait(1)
			if test.why == "" {
				if len(b.server.requests) != 1 {
					b.fail("sent %q", b.server.requests)
				}
				return
			}
			b.wantSent()
			b.wantMessage("not sent: " + test.why)
		})
	}
}

// Where stops run on the order book, a book that only repeats itself proves nothing.
func TestNoLimitFromAFrozenBook(t *testing.T) {
	b := newBench(t, withStart(Start{Symbol: perp.Symbol, Exchange: perp.Exchange, Product: market.ProductNRML}))
	b.limits("2%")
	b.server.noDepth, b.server.noQuotes = true, true
	b.turnOn()
	b.wait(6)
	b.press(perp, trade.Buy)
	b.wait(1)
	b.wantSent()
	b.wantMessage("there is no fresh ask")
	b.price(perp, "60010")
	b.press(perp, trade.Buy)
	b.wait(1)
	b.wantSent("entry BUY 0.001 limit 61210.3")
}

// An arrow against a position gets out of it. That is never refused for want of a limit.
func TestArrowAgainstAPositionNeedsNoLimit(t *testing.T) {
	b := newBench(t)
	b.openLimit()
	b.wait(4)
	b.server.noDepth = true
	b.book(call, "100", "", "100.05")
	b.wait(5.5)
	b.sell()
	b.wait(4)
	b.wantSent(limitBuy, "close CLOSE")
	b.wantFlat()
}

// An arrow against what is open goes to the market, whatever the entries are, and so does
// one against what a limit entry may have filled. The screen has to say so.
func TestThePanelSaysWhichArrowCloses(t *testing.T) {
	var b *bench
	want := func(when string, buy, sell bool) {
		t.Helper()
		if p := b.snapshot().Setup.Panels[0]; p.BuyCloses != buy || p.SellCloses != sell {
			b.fail("%s: buy closes %v, sell closes %v", when, p.BuyCloses, p.SellCloses)
		}
		if p := b.snapshot().Setup.Panels[1]; p.BuyCloses || p.SellCloses {
			b.fail("%s: an arrow of the put closes", when)
		}
	}
	b = newBench(t)
	b.limits("2%")
	want("nothing is open", false, false)
	b.turnOn()
	b.buy()
	b.wait(4)
	b.wantHeld(call, 65)
	want("65 are held", false, true)
	b.close(call)
	b.wait(4)
	want("it is closed", false, false)
	b.sell()
	b.wait(4)
	b.wantHeld(call, -65)
	want("65 are sold", true, false)

	b = newBench(t)
	b.openLimit(fate{parts: []float64{}})
	b.wait(1)
	b.wantHeld(call, 0)
	want("a limit entry is open", false, true)
	b.wait(6)
	want("it has filled nothing", false, false)
}

func TestTheLimitIsThatOfThePress(t *testing.T) {
	b := newBench(t)
	b.saveTakes = 300 * time.Millisecond
	b.openLimit(fate{parts: []float64{}})
	b.price(call, "104")
	b.wait(1)
	b.wantSent(limitBuy)
}

func TestLimitEntryThatIsTooLarge(t *testing.T) {
	b := newBench(t)
	b.limits("2%")
	b.send(ChangeLots{By: 19})
	b.turnOn()
	b.buy()
	b.wait(3)
	b.wantSent("entry BUY 1300 limit 102.05")
	b.buy()
	b.wait(1)
	b.wantSent("entry BUY 1300 limit 102.05")
	b.wantMessage("not sent: ")
}

// The same arrow waits for the end of the order before it, but not for long.
func TestTheSameArrowWhileALimitEntryIsOpen(t *testing.T) {
	b := newBench(t)
	b.openLimit(fate{parts: []float64{}}, fate{})
	b.wait(0.5)
	b.buy()
	b.wait(1)
	b.wantSent(limitBuy)
	b.wantMessage("BUY " + call.Symbol + " not sent: the limit order before it is still open")
	b.wait(0.3)
	b.price(call, "101") // the next one gets its own limit
	b.buy()
	b.wait(4)
	b.wantSent(limitBuy, "entry BUY 130 limit 103.05")
	b.wantHeld(call, 130)
}

// The call and the put can each have one.
func TestLimitEntriesInTwoContracts(t *testing.T) {
	b := newBench(t)
	b.openLimit(fate{parts: []float64{}}, fate{})
	b.press(put, trade.Buy)
	b.wait(1)
	b.wantSent(limitBuy, limitBuy)
	b.wantHeld(put, 130)
}

func mustOffset(t *testing.T, text string) market.Offset {
	t.Helper()
	offset, err := market.ParseOffset(text)
	if err != nil {
		t.Fatal(err)
	}
	return offset
}

func streamed(row trade.Order, at time.Time) stream.OrderUpdate {
	return stream.OrderUpdate{Order: row, Mode: trade.ModeLive, ReceivedAt: at}
}

// ---------------------------------------------------------------------------
// How much filled
// ---------------------------------------------------------------------------

// watch lets time pass and checks all the while that what is held has a stop.
func (b *bench) watch(seconds float64) {
	b.t.Helper()
	for end := b.now.Add(secs(seconds)); b.now.Before(end); {
		b.wait(0.05)
		if held := b.server.account().held(call); held.IsZero() || b.server.account().closing(call) {
			continue
		}
		if a := b.contract(call); a == nil || a.stop == nil && a.exit == nil && !a.reduced {
			b.fail("%s are held and nothing protects them", b.server.account().held(call))
		}
	}
}

// many brokers report a cancelled order without a word about the part that has filled, or
// with 0. silent is such an order: nobody says how much filled before the books do.
var silent = fate{parts: []float64{0.5}, noPush: true, noFilled: true, zeroFilled: true}

func (b *bench) wantTold(times int, text string) {
	b.t.Helper()
	count := 0
	for _, line := range b.log {
		if strings.Contains(line, text) {
			count++
		}
	}
	if count != times {
		b.fail("%q was said %d times, want %d", text, count, times)
	}
}

func TestCancelledEntryThatReportsZero(t *testing.T) {
	for name, test := range map[string]struct {
		fate    fate
		prepare func(*bench)
		within  float64
	}{
		"the trade book knows":            {silent, func(*bench) {}, 3},
		"a part was reported before":      {fate{parts: []float64{0.5}, zeroFilled: true}, func(*bench) {}, 3},
		"only the position book knows":    {silent, func(b *bench) { b.server.badTrades = true }, 14},
		"the trade book is empty":         {fate{parts: []float64{0.5}, noPush: true, noFilled: true, zeroFilled: true, noPrice: true}, func(*bench) {}, 6},
		"the position book is late":       {fate{parts: []float64{0.5}, noPush: true, noFilled: true, zeroFilled: true, bookLag: 6 * time.Second}, func(*bench) {}, 3},
		"nothing filled, updates say 65":  {fate{parts: []float64{0.5}, noFilled: true, zeroFilled: true}, func(*bench) {}, 3},
		"the status does not mention any": {fate{parts: []float64{0.5}, noPush: true, noFilled: true}, func(*bench) {}, 3},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			test.prepare(b)
			b.openLimit(test.fate)
			b.watch(2 + test.within)
			b.wantHeld(call, 65)
			b.wantTold(1, ": 65 of 130 filled, the rest was cancelled")
			b.wantNoMessage("nothing filled")
			if o := b.lastOrder(); !o.Filled.Valid || !o.Filled.Decimal.Equal(dec("65")) {
				b.fail("the order is %+v", o)
			}
			b.watch(12)
			if p, _ := b.snapshot().Position(b.key(call)); !p.Here.Equal(dec("65")) || p.Stop.State != StopWorking {
				b.fail("the position is %+v", p)
			}
			b.wantNoAlarm()
		})
	}
}

func TestCancelledEntryWithBothBooksMissing(t *testing.T) {
	b := newBench(t)
	b.openLimit(silent)
	b.wait(1)
	b.server.badTrades, b.server.badBook = true, true
	b.watch(12)
	if len(b.snapshot().Alarms) == 0 {
		b.fail("nothing says that the position cannot be read")
	}
	b.server.badTrades, b.server.badBook = false, false
	b.watch(8)
	b.wantTold(1, ": 65 of 130 filled")
	b.wantNoAlarm()
}

// The sandbox knows what an order filled: all of it or nothing.
func TestCancelledEntryInTheSandbox(t *testing.T) {
	b := newBench(t, withMode(trade.ModeSandbox))
	b.price(call, "100")
	b.limits("0.1%")
	b.turnOn()
	b.book(call, "101", "99.95", "100.05") // the last price decides there
	b.buy()
	b.until("the cancel", func() bool { return b.server.cancels == 1 })
	b.wait(0.4)
	b.wantTold(1, "BUY "+call.Symbol+": nothing filled up to 100.15, the order was cancelled")
	b.wait(3)
	b.wantFlat()
}

// Some brokers answer a failed read with an empty book, so "nothing filled" can be wrong.
// The stop is kept for a minute, and a position that appears gets it back.
func TestPartThatNoBookShowedAtFirst(t *testing.T) {
	for name, late := range map[string]time.Duration{"after 8 s": 8 * time.Second, "after 45 s": 45 * time.Second} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.server.noFlatRows = true
			b.openLimit(fate{parts: []float64{0.5}, noPush: true, noFilled: true, zeroFilled: true, noPrice: true, bookLag: late})
			b.wait(7)
			b.wantTold(1, "nothing filled up to 102.05 as far as the books show")
			b.wait(late.Seconds())
			b.wantTold(1, "the limit order that was cancelled has filled after all, its stop is back")
			p, _ := b.snapshot().Position(b.key(call))
			if !p.Quantity.Equal(dec("65")) || !p.Here.Equal(dec("65")) || p.Stop.State != StopWorking || !p.Stop.StopPrice.Equal(dec("90.05")) {
				b.fail("the position is %+v", p)
			}
			b.wantNoAlarm()
			b.price(call, "90")
			b.wait(4)
			b.wantSent(limitBuy, "stop CLOSE")
			b.wantFlat()
		})
	}
}

// The minute stands still while the computer sleeps, because nobody read the books. A
// position is there at once afterwards. Seed 421285 of the random sessions found this.
func TestPartThatAppearsAfterASleep(t *testing.T) {
	b := newBench(t)
	b.server.noFlatRows = true
	b.openLimit(fate{parts: []float64{0.5}, noPush: true, noFilled: true, zeroFilled: true, noPrice: true, bookLag: 30 * time.Second})
	b.wait(8)
	b.wantTold(1, "nothing filled up to 102.05 as far as the books show")
	b.sleep(600)
	b.wait(5)
	b.wantMine(call, 65)
	b.wantStop(call, StopWorking, "90.05")
	b.wantNoAlarm()
	b.wantSent(limitBuy)
}

func TestPartThatAppearsBesideAPosition(t *testing.T) {
	b := newBench(t)
	b.openLimit(fate{}, fate{parts: []float64{0.5}, noPush: true, noFilled: true, zeroFilled: true, noPrice: true, bookLag: 20 * time.Second})
	b.wait(4)
	b.buy()
	b.wait(16)
	b.wantTold(1, "as far as the books show")
	b.wait(8)
	b.wantTold(1, "has filled after all, the stop covers it too")
	if p, _ := b.snapshot().Position(b.key(call)); !p.Quantity.Equal(dec("195")) || !p.Here.Equal(dec("195")) || p.Stop.State != StopWorking {
		b.fail("the position is %+v", p)
	}
}

// After a minute a position is one from somewhere else.
func TestPositionLongAfterAnEntryThatDidNotFill(t *testing.T) {
	b := newBench(t)
	b.openLimit(fate{parts: []float64{}, noFilled: true, zeroFilled: true, noPush: true})
	b.wait(75)
	b.server.elsewhere(call, 65)
	b.wait(5)
	if p, _ := b.snapshot().Position(b.key(call)); !p.Here.IsZero() || p.Stop.State != StopNone {
		b.fail("the position is %+v", p)
	}
}

// The status of a cancelled order has no price, so until a trade does the entry price is
// only an approximation, and so is the stop.
func TestPriceOfAPartIsApproximateUntilATradeSaysIt(t *testing.T) {
	b := newBench(t)
	b.server.badTrades = true
	b.openLimit(fate{parts: []float64{0.5}, noPush: true})
	b.wait(2.7)
	p, _ := b.snapshot().Position(b.key(call))
	if !p.Quantity.Equal(dec("65")) || !p.Approximate || p.Stop.State != StopProvisional {
		b.fail("before the trade book was read the position is %+v", p)
	}
	b.server.badTrades = false
	b.wait(3)
	p, _ = b.snapshot().Position(b.key(call))
	if p.Approximate || !p.Entry.Equal(dec("100.05")) || p.Stop.State != StopWorking {
		b.fail("after it the position is %+v", p)
	}
}

// A coin takes no limit entry, and no market order in its place. The reason is on the screen
// before a press, and what is open can be closed as ever.
func TestNoLimitEntryInACoin(t *testing.T) {
	b := newBench(t, withStart(Start{Symbol: coin.Symbol, Exchange: coin.Exchange, Lots: 4}), with(func(b *bench) { b.cfg.coinLimits = false }))
	b.server.wallet[coin] = dec("1")
	b.wait(6)
	if b.snapshot().Setup.Panels[0].NoLimits != true {
		b.fail("the panel does not say that a coin takes no limits")
	}
	b.turnOn()
	b.press(coin, trade.Buy)
	b.wait(3)
	bought := b.server.account().held(coin)
	if !bought.IsPositive() {
		b.fail("a market order is refused as well")
	}
	b.send(TurnOff{})
	b.wait(0.2)
	b.limits("2%")
	b.turnOn()
	if p := b.snapshot().Setup.Panels[0]; !p.BuyLimit.IsZero() || !p.SellLimit.IsZero() || !p.SellCloses || p.BuyCloses {
		b.fail("the panel is %+v", p)
	}
	orders := len(b.server.account().orders)
	b.press(coin, trade.Buy)
	b.wait(3)
	b.wantTold(1, "limit entries are not possible in a coin yet")
	if n := len(b.server.account().orders); n != orders {
		b.fail("%d orders more were sent", n-orders)
	}
	b.close(coin)
	b.wait(5)
	if held := b.server.account().held(coin); !held.IsZero() {
		b.fail("%s are left", held)
	}
	b.wantNothingBroken()
}

func TestCancelledEntryInACoin(t *testing.T) {
	for name, late := range map[string]time.Duration{"the wallet is current": 0, "the wallet is late": 15 * time.Second} {
		t.Run(name, func(t *testing.T) {
			standard := protection("10%", "", "")
			b := newBench(t, withStart(Start{Symbol: coin.Symbol, Exchange: coin.Exchange, Product: market.ProductNRML, Protection: &standard}))
			b.server.wallet[coin] = dec("0.5")
			b.wait(3)
			b.limits("2%")
			b.send(ChangeLots{By: 1})
			b.turnOn()
			b.server.next = []fate{{parts: []float64{0.5}, noPush: true, noFilled: true, zeroFilled: true, noPrice: true}}
			b.server.lateWallet = late
			b.press(coin, trade.Buy)
			b.wait(12)
			if late > 0 {
				b.wantTold(1, "as far as the books show")
				b.wait(late.Seconds())
			}
			p, _ := b.snapshot().Position(b.key(coin))
			if !p.Here.Equal(dec("0.0001")) || p.Stop.StopPrice.IsZero() {
				b.fail("the stop is %+v", p.Stop)
			}
			b.close(coin)
			b.wait(5)
			if held := b.server.account().held(coin); !held.IsZero() {
				b.fail("%s are left", held)
			}
			b.wantNothingBroken()
		})
	}
}

// ---------------------------------------------------------------------------
// Exits and other keys while a limit entry is open
// ---------------------------------------------------------------------------

func (b *bench) closeAll() { b.send(CloseAll{PressedAt: b.now}) }

// partlyOpen buys two lots with a limit, of which one has filled. The rest is open, and
// its price is the best there is.
func (b *bench) partlyOpen(change func(*fate)) {
	b.t.Helper()
	f := fate{parts: []float64{0.5}}
	if change != nil {
		change(&f)
	}
	b.openLimit(f)
	b.wait(1)
	b.wantHeld(call, 65)
	if b.openAtBroker() != 1 {
		b.fail("the rest is not open")
	}
}

// What is left of the entry would trade with the close, and the position would stay. So
// its cancel leaves first, and the close when that has an answer.
func TestAClosePastTheRestOfALimitEntry(t *testing.T) {
	exits := map[string]struct {
		do   func(*bench)
		sent string
	}{
		"x":      {func(b *bench) { b.close(call) }, "close CLOSE"},
		"F6":     {(*bench).closeAll, "close CLOSE"},
		"stop":   {func(b *bench) { b.book(call, "90", "89.95", "102.10") }, "stop CLOSE"},
		"target": {func(b *bench) { b.book(call, "121", "120.95", "121.05") }, "target CLOSE"},
	}
	for name, exit := range exits {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.partlyOpen(nil)
			b.server.slowCancel = 100 * time.Millisecond
			exit.do(b)
			b.wait(0.1)
			if b.server.cancels != 1 {
				b.fail("%d cancels were sent at once", b.server.cancels)
			}
			b.wantSent(limitBuy)
			b.wait(0.15)
			b.wantSent(limitBuy, exit.sent)
			b.wait(5)
			b.wantSent(limitBuy, exit.sent)
			b.wantFlat()
			b.wantNoMessage("trades with our own")
		})
	}
}

// The close waits half a second for that answer, and never for the end of the entry.
func TestACloseDoesNotWaitLongForTheCancel(t *testing.T) {
	b := newBench(t)
	b.partlyOpen(func(f *fate) { f.stuck = true })
	b.server.slowCancel = time.Minute
	b.close(call)
	b.wait(0.5)
	b.wantSent(limitBuy)
	b.wait(0.1)
	b.wantSent(limitBuy, "close CLOSE")

	b = newBench(t)
	b.partlyOpen(func(f *fate) { f.stuck = true })
	b.close(call)
	b.wait(0.1)
	b.wantSent(limitBuy, "close CLOSE") // the cancel was answered, although the entry is still open
}

// Without an order number nothing can be cancelled, so the close goes at once.
func TestACloseBeforeALimitEntryHasAnID(t *testing.T) {
	b := newBench(t)
	b.openLimit(fate{}, fate{parts: []float64{}, reply: 2 * time.Second})
	b.wait(4)
	b.buy()
	b.wait(0.2)
	b.close(call)
	b.wait(0.1)
	b.wantSent(limitBuy, limitBuy, "close CLOSE")
	b.wait(6)
	b.wantHeld(call, 0)
	b.wait(10) // a flat book can be one from between two fills, so it is not believed at once
	b.wantFlat()
}

// What fills after the close is closed as well, also when the close itself has made it
// fill: the entry was still the best price although its cancel had an answer.
func TestAFillAfterTheClose(t *testing.T) {
	t.Run("the price comes back", func(t *testing.T) {
		b := newBench(t)
		b.partlyOpen(func(f *fate) { f.stuck = true })
		b.server.fill(b.server.account().orders[0], dec("65")) // nobody knows it yet
		b.close(call)
		b.wait(4)
		b.wantHeld(call, 0)
		b.wait(10)
		b.wantFlat()
	})
	t.Run("it trades with the close", func(t *testing.T) {
		b := newBench(t)
		b.partlyOpen(func(f *fate) { f.ending = 2 * time.Second })
		b.book(call, "100", "99.95", "102.10")
		b.close(call)
		b.wait(1)
		b.wantHeld(call, 65)
		b.wait(5)
		b.wantHeld(call, 0)
		b.wait(10)
		b.wantSent(limitBuy, "close CLOSE", "close CLOSE")
		b.wantFlat()
	})
}

func TestCloseWithNothingFilled(t *testing.T) {
	for name, exit := range map[string]func(*bench){"x": func(b *bench) { b.close(call) }, "F6": (*bench).closeAll} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.openLimit(fate{parts: []float64{}})
			b.wait(1)
			exit(b)
			b.wait(0.1)
			if b.server.cancels != 1 {
				b.fail("%d cancels were sent", b.server.cancels)
			}
			b.wait(6)
			b.wantSent(limitBuy)
			b.wantFlat()
			b.wantMessage("nothing had filled, so there was nothing to close")
			b.wantNoMessage(call.Symbol + " is closed")
			if len(b.core.questions) > 0 {
				b.fail("asked %+v", b.core.questions)
			}
		})
	}
}

// Between the cancel and the moment somebody says how much has filled, there can be a
// position from here. It is closed without a question.
func TestCloseBeforeItIsKnownWhatFilled(t *testing.T) {
	for name, exit := range map[string]func(*bench){"x": func(b *bench) { b.close(call) }, "F6": (*bench).closeAll} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.server.badTrades = true
			b.openLimit(fate{parts: []float64{0.5}, noPush: true, noFilled: true, zeroFilled: true, bookLag: 4 * time.Second})
			b.until("the end of the order", func() bool {
				a := b.contract(call)
				return len(a.orders) == 1 && a.orders[0].phase == phaseEnded
			})
			exit(b)
			if len(b.core.questions) > 0 {
				b.fail("asked %+v", b.core.questions)
			}
			b.wait(20)
			b.wantFlat()
		})
	}
}

func TestStopWhileALimitEntryIsOpen(t *testing.T) {
	const cancelling = "the price reached the stop while the limit order was open: cancelling it and closing what it filled"
	t.Run("nothing has filled", func(t *testing.T) {
		b := newBench(t)
		b.openLimit(fate{parts: []float64{}})
		b.wait(0.5)
		b.book(call, "89", "88.95", "102.10")
		b.wait(5)
		b.wantSent(limitBuy)
		b.wantMessage(cancelling)
		b.wantMessage("nothing had filled, so there was nothing to close")
		b.wantFlat()
	})
	t.Run("a fill arrives after it", func(t *testing.T) {
		b := newBench(t)
		b.openLimit(fate{parts: []float64{}, ending: 220 * time.Millisecond})
		b.wait(0.5)
		b.book(call, "89", "88.95", "102.10")
		b.wait(0.2)
		b.server.trade(b.server.account().orders[0], dec("65"), dec("102.05"))
		b.wait(6)
		b.wantMessage(cancelling)
		b.wantSent(limitBuy, "stop CLOSE")
		b.wantFlat()
	})
}

func TestHalfAndTheOppositeArrowWaitForTheLimitEntry(t *testing.T) {
	for name, press := range map[string]func(*bench){"half": func(b *bench) { b.half(call) }, "the other arrow": (*bench).sell} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.limits("2%")
			b.send(ChangeLots{By: 3})
			b.turnOn()
			b.server.next = []fate{{parts: []float64{0.5}, ending: 700 * time.Millisecond}}
			b.buy() // four lots, of which two fill
			b.wait(0.5)
			b.wantHeld(call, 130)
			press(b)
			b.wait(0.3)
			b.wantSent("entry BUY 260 limit 102.05")
			if b.server.cancels != 1 {
				b.fail("%d cancels were sent", b.server.cancels)
			}
			b.wait(5)
			if name == "half" {
				b.wantSent("entry BUY 260 limit 102.05", "half SELL 65")
				b.wantHeld(call, 65)
			} else {
				b.wantSent("entry BUY 260 limit 102.05", "close CLOSE")
				b.wantHeld(call, 0)
			}
			b.wantNoAlarm()
		})
	}
}

// The other arrow never opens the other side, whatever it finds.
func TestTheOppositeArrowWithNothingFilled(t *testing.T) {
	for _, press := range []func(*bench){(*bench).sell, func(b *bench) { b.half(call) }, func(b *bench) { b.reverse(call) }} {
		b := newBench(t)
		b.openLimit(fate{parts: []float64{}})
		b.wait(0.5)
		press(b)
		b.wait(5)
		b.wantSent(limitBuy)
		b.wantFlat()
		b.wantMessage("not sent: there is no position")
	}
}

func TestAPressThatWaitsForACancelThatHangs(t *testing.T) {
	b := newBench(t)
	b.partlyOpen(func(f *fate) { f.stuck = true })
	b.half(call)
	b.wait(4.5)
	b.wantNoMessage("not sent")
	b.wait(1)
	b.wantMessage("half " + call.Symbol + " not sent: the limit order before it took too long to cancel")
	b.wantSent(limitBuy)
}

func TestReverseWithALimit(t *testing.T) {
	open := func(t *testing.T, fates ...fate) *bench {
		b := newBench(t)
		b.openLimit(append([]fate{{}, {}}, fates...)...)
		b.wait(4)
		return b
	}
	t.Run("filled", func(t *testing.T) {
		b := open(t)
		b.reverse(call)
		b.wait(5)
		b.wantSent(limitBuy, "reverse CLOSE", "reentry SELL 130 limit 98")
		b.wantHeld(call, -130)
		if s := b.stop(call); s.State != StopWorking || !s.StopPrice.Equal(dec("109.95")) {
			b.fail("the stop is %+v", s)
		}
	})
	t.Run("no bid", func(t *testing.T) {
		b := open(t)
		b.server.noDepth = true
		b.book(call, "100", "", "100.05")
		b.wait(5.5)
		b.reverse(call)
		b.wait(3)
		b.wantSent(limitBuy)
		b.wantHeld(call, 130)
		b.wantMessage("reverse " + call.Symbol + " not sent: there is no fresh bid, so no limit can be worked out. Press x to close it")
	})
	t.Run("the entry does not fill", func(t *testing.T) {
		b := open(t, fate{parts: []float64{}})
		b.reverse(call)
		b.wait(8)
		b.wantFlat()
		b.wantMessage(call.Symbol + " is closed, but not reversed: nothing filled down to 98.00")
	})
	t.Run("a part fills", func(t *testing.T) {
		b := open(t, fate{parts: []float64{0.5}})
		b.reverse(call)
		b.wait(8)
		b.wantHeld(call, -65)
		if s := b.stop(call); s.State != StopWorking {
			b.fail("the stop is %+v", s)
		}
	})
	t.Run("while the entry is open", func(t *testing.T) {
		b := newBench(t)
		b.openLimit(fate{parts: []float64{0.5}, ending: 2500 * time.Millisecond}, fate{}, fate{})
		b.wait(0.3)
		b.reverse(call)
		b.wait(8)
		b.wantHeld(call, -65)
		b.wantSent(limitBuy, "reverse CLOSE", "reentry SELL 65 limit 98")
	})
}

func TestCancelAllWithALimitEntry(t *testing.T) {
	t.Run("a part has filled", func(t *testing.T) {
		b := newBench(t)
		b.partlyOpen(nil)
		b.send(CancelAll{})
		b.wait(0.1)
		if b.server.cancels != 1 {
			b.fail("%d cancels were sent", b.server.cancels)
		}
		b.wait(4)
		b.wantSent(limitBuy)
		b.wantHeld(call, 65)
		if s := b.stop(call); s.State != StopWorking {
			b.fail("the stop is %+v", s)
		}
	})
	t.Run("it has no id yet", func(t *testing.T) {
		b := newBench(t)
		b.openLimit(fate{parts: []float64{}, reply: time.Second})
		b.wait(0.2)
		b.send(CancelAll{})
		b.wait(1)
		if b.server.cancels != 1 {
			b.fail("%d cancels were sent when the id was there", b.server.cancels)
		}
		b.wantMessage("it is cancelled as soon as it has one")
		b.wait(4)
		b.wantFlat()
	})
}

// A position too large for one order is closed in pieces of a fixed size, and only after
// the entry has ended.
func TestPiecesWaitForTheEndOfALimitEntry(t *testing.T) {
	b := newBench(t)
	b.openLimit(fate{parts: []float64{}, ending: 5 * time.Second}, fate{reject: true})
	b.wait(0.3)
	b.server.elsewhere(call, 3510)
	b.wait(3)
	b.close(call)
	b.wait(3.5)
	b.wantSent(limitBuy, "close CLOSE")
	b.wait(12)
	b.wantSent(limitBuy, "close CLOSE", "piece SELL 1755", "close CLOSE")
	b.wantFlat()
}

func TestTooLargeWhileTheLastFillIsNotKnown(t *testing.T) {
	b := newBench(t)
	b.server.badTrades = true
	b.limits("2%")
	b.send(ChangeLots{By: 11})
	b.turnOn()
	b.server.next = []fate{{parts: []float64{}, noPush: true, noFilled: true, zeroFilled: true}}
	b.buy()
	b.until("the end of the order", func() bool { return b.contract(call).orders[0].phase == phaseEnded })
	b.buy()
	b.wait(0.1)
	b.wantSent("entry BUY 780 limit 102.05")
	b.wantMessage("the last order may have filled, wait until that is known")
}

// ---------------------------------------------------------------------------
// Turning off, ending and starting again
// ---------------------------------------------------------------------------

func TestTurningOffCallsALimitEntryOff(t *testing.T) {
	for name, off := range map[string]func(*bench){
		"Esc":             func(b *bench) { b.send(TurnOff{Reason: OffByTrader}) },
		"another window":  func(b *bench) { b.send(TurnOff{Reason: OffFocusLost}) },
		"the feed":        func(b *bench) { b.step(func() { b.core.connection(stream.State{Status: stream.Connecting}) }) },
		"another symbol":  func(b *bench) { b.send(Choose{Symbol: stock.Symbol, Exchange: stock.Exchange}) },
		"Esc, a, Enter":   func(b *bench) { b.send(TurnOff{Reason: OffByTrader}); b.send(TurnOn{Setup: b.core.setup.number}) },
		"the program end": func(b *bench) { b.send(Quit{}) },
	} {
		for _, reply := range []time.Duration{0, time.Second} {
			b := newBench(t)
			b.openLimit(fate{parts: []float64{}, reply: reply})
			b.wait(0.2)
			off(b)
			b.wait(0.1)
			if reply > 0 {
				b.wait(1)
			}
			if b.server.cancels != 1 {
				b.fail("%s, reply after %v: %d cancels were sent", name, reply, b.server.cancels)
			}
			b.wait(3)
			b.wantSent(limitBuy)
			if b.openAtBroker() > 0 {
				b.fail("%s: the order is still open", name)
			}
		}
	}
}

func TestSleepCallsALimitEntryOff(t *testing.T) {
	b := newBench(t)
	b.openLimit(fate{parts: []float64{}})
	b.wait(0.3)
	b.asleep = true
	b.wait(60)
	b.asleep = false
	b.wait(0.5)
	if b.server.cancels != 1 {
		b.fail("%d cancels were sent after the sleep", b.server.cancels)
	}
	b.wait(5)
	b.wantFlat()
}

// The question about the position waits until it is known how large that is.
func TestQuitWithALimitEntryOpen(t *testing.T) {
	b := newBench(t)
	b.partlyOpen(func(f *fate) { f.noPush, f.noFilled, f.zeroFilled, f.bookLag = true, true, true, 3*time.Second })
	b.server.badTrades = true
	b.send(Quit{})
	b.wantMessage("a limit order is being cancelled. Press q again to leave now")
	for range 100 {
		b.wait(0.1)
		if q, ok := b.question(AskQuit); ok {
			if !strings.Contains(q.Title, "65") {
				b.fail("the question is %+v", q)
			}
			break
		}
		if b.core.finished {
			b.fail("it ended without a question")
		}
	}
	b.answer(AskQuit, AnswerLeave)
	b.wait(0.1)
	if !b.core.finished {
		b.fail("it did not end")
	}
}

func TestQuitWithNothingFilled(t *testing.T) {
	b := newBench(t)
	b.openLimit(fate{parts: []float64{}})
	b.wait(0.5)
	b.send(Quit{})
	b.until("the end", func() bool { return b.core.finished })
	if len(b.core.questions) > 0 || b.openAtBroker() > 0 {
		b.fail("it asked %+v, %d orders are open", b.core.questions, b.openAtBroker())
	}
}

func TestQuitAgainLeavesALimitEntry(t *testing.T) {
	b := newBench(t)
	b.openLimit(fate{parts: []float64{}, stuck: true})
	b.wait(0.5)
	b.send(Quit{})
	b.wait(3)
	if b.core.finished || len(b.core.questions) > 0 {
		b.fail("finished %v, questions %+v", b.core.finished, b.core.questions)
	}
	b.send(Quit{})
	b.wait(0.1)
	if !b.core.finished || len(b.core.questions) > 0 {
		b.fail("finished %v, questions %+v", b.core.finished, b.core.questions)
	}
	if o := b.lastOrder(); o.State != OrderWorking || o.OrderID == "" || !o.Limit.Equal(dec("102.05")) {
		b.fail("the order left behind is %+v", o)
	}
}

// What has filled already loses its stop, so about that there is always a question.
func TestQuitAgainAsksAboutThePartThatFilled(t *testing.T) {
	b := newBench(t)
	b.partlyOpen(func(f *fate) { f.stuck = true })
	b.send(Quit{})
	b.wait(1)
	if len(b.core.questions) > 0 {
		b.fail("asked too early: %+v", b.core.questions)
	}
	b.send(Quit{})
	b.wait(0.1)
	if q, ok := b.question(AskQuit); !ok || b.core.finished || !strings.Contains(q.Title, " 65?") {
		b.fail("finished %v, questions %+v", b.core.finished, b.core.questions)
	}
	b.answer(AskQuit, AnswerLeave)
	b.wait(0.1)
	if !b.core.finished {
		b.fail("it did not end")
	}
}

// Whatever ends the program, one cancel still leaves, and nothing else does.
func TestTheEndCancelsALimitEntry(t *testing.T) {
	for _, reply := range []time.Duration{0, time.Second} {
		b := newBench(t)
		b.openLimit(fate{parts: []float64{}, reply: reply})
		b.wait(0.2)
		b.step(func() { b.core.end("a signal") })
		b.wait(2)
		if b.server.cancels != 1 || b.openAtBroker() > 0 {
			b.fail("a reply after %v: %d cancels, %d orders are open", reply, b.server.cancels, b.openAtBroker())
		}
		b.wantSent(limitBuy)
	}
}

func TestRestartWithALimitEntry(t *testing.T) {
	for name, test := range map[string]struct {
		fate fate
		wait float64
		sent int
		held float64
	}{
		"before it was sent":  {fate{parts: []float64{}}, 0.002, 0, 0},
		"before the reply":    {fate{parts: []float64{}, reply: time.Second}, 0.5, 1, 0},
		"after the reply":     {fate{parts: []float64{}}, 0.5, 1, 0},
		"after a part filled": {fate{parts: []float64{0.5}}, 0.5, 1, 65},
		"nobody says it":      {fate{parts: []float64{0.5}, noPush: true, noFilled: true, zeroFilled: true}, 0.5, 1, 65},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.openLimit(test.fate)
			b.wait(test.wait)
			b.kill()
			b.wait(5)
			if n := b.openAtBroker(); n != test.sent {
				b.fail("%d orders are open after the crash, want %d", n, test.sent)
			}
			b.boot()
			b.wait(1.5)
			if b.openAtBroker() > 0 {
				b.fail("the order is still open")
			}
			b.wait(6)
			b.wantHeld(call, test.held)
			if len(b.server.requests) != test.sent {
				b.fail("sent %q", b.server.requests)
			}
			if s := b.stop(call); test.held > 0 && s.State != StopWorking {
				b.fail("the stop is %+v", s)
			}
			b.wantNoMessage("outside this terminal") // nobody closed what was never open
			b.wantNoAlarm()
		})
	}
}

func TestEntriesWaitForTheLimitOrderOfTheLastSession(t *testing.T) {
	b := newBench(t)
	b.openLimit(fate{parts: []float64{}, stuck: true})
	b.wait(0.5)
	b.kill()
	b.boot()
	b.wait(1)
	b.turnOn()
	b.buy()
	b.wait(1)
	b.wantSent(limitBuy)
	b.wantMessage("not sent: it is not known what became of an earlier order")
	b.wait(4.5)
	b.wantAlarm(AlarmNotCancelled)
}

// The day after, the server does not know it any more.
func TestRestartWithALimitEntryOfAnEarlierDay(t *testing.T) {
	b := newBench(t)
	b.openLimit(fate{parts: []float64{}, unlisted: true})
	b.wait(0.5)
	b.kill()
	b.server.account().orders[0].Status = trade.OrderCancelled
	b.wait(24 * 3600)
	b.boot()
	for range 40 {
		b.wait(1)
		if b.hasAlarm(AlarmNotCancelled) {
			b.fail("an alarm about an order that nobody has seen")
		}
	}
}

func TestRestartInTheOtherModeWithALimitEntry(t *testing.T) {
	t.Run("live", func(t *testing.T) {
		b := newBench(t)
		b.openLimit(fate{parts: []float64{}})
		b.wait(0.5)
		b.kill()
		b.server.mode = trade.ModeSandbox
		b.boot()
		b.wait(1)
		b.wantAlarm(AlarmNotCancelled)
		if text := b.snapshot().Alarms[0].Text; !strings.Contains(text, "belongs to LIVE mode and can still fill there up to 102.05") {
			b.fail("the alarm says %q", text)
		}
		if b.server.cancels != 0 {
			b.fail("a cancel went to the wrong mode")
		}
		b.server.mode = trade.ModeLive
		b.wait(10)
		b.wantFlat()
	})
	t.Run("sandbox", func(t *testing.T) {
		b := newBench(t, withMode(trade.ModeSandbox))
		b.limits("0.1%")
		b.turnOn()
		b.book(call, "101", "99.95", "100.05")
		b.buy()
		b.wait(0.5)
		b.kill()
		b.server.mode = trade.ModeLive
		b.boot()
		b.wait(1)
		if b.hasAlarm(AlarmNotCancelled) {
			b.fail("an alarm about an order in the sandbox")
		}
		b.wantMessage("its limit order in the sandbox is cancelled when the server is back in SANDBOX mode")
	})
}

// The server goes to live mode just as a limit entry leaves, and its answer takes long. The
// live orders had not been read before, so nothing proves that the open one is ours. The
// trader is told, and not that it is in the sandbox. Found by the random test, seed 2003466
// with limit entries in every session.
func TestALimitEntryThatMayBeOpenInTheOtherMode(t *testing.T) {
	for name, answers := range map[string]bool{"the answer comes": true, "no answer comes": false} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t, withMode(trade.ModeSandbox))
			b.limits("2%")
			b.turnOn()
			b.next(fate{unknown: !answers, wrongMode: true, parts: []float64{}, reply: 35 * time.Second, noPush: true})
			b.buy()
			b.wait(0.05)
			b.server.mode = trade.ModeLive
			b.wait(15)
			b.wantAlarm(AlarmNotCancelled)
			if text := b.snapshot().Alarms[0].Text; !strings.Contains(text, "The order book has an open one like it") {
				b.fail("the alarm says %q", text)
			}
			b.wantMessage("the server has not answered yet about its limit order, which can be in either mode")
			b.wantNoMessage("limit order in the sandbox")
			if b.server.cancels != 0 {
				b.fail("an order was cancelled on a guess")
			}
			b.wait(25)
			if status := b.server.accounts[trade.ModeLive].orders[0].Status; status.Ended() != answers {
				b.fail("the order is %v", status)
			}
			if b.hasAlarm(AlarmNotCancelled) == answers {
				b.fail("the alarm: %v", b.snapshot().Alarms)
			}
		})
	}
}

// A close was given up, and then a limit entry lands in the other mode and rests. A close can
// have any quantity, but it is a market order: it does not hide that the open order with the
// limit of the entry is the entry, which is cancelled. Found by the random test, seed 607281
// with switches, limit entries and a loss limit in every session.
func TestACloseThatWasGivenUpDoesNotHideALimitEntry(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.press(call, trade.Sell)
	b.wait(8)
	b.next(fate{unknown: true, notPlaced: true})
	b.close(call)
	b.until("the close is given up", func() bool { return len(b.core.ghosts) == 1 })
	b.server.mode = trade.ModeSandbox
	b.wait(8)
	b.limits("2%")
	b.turnOn()
	b.next(fate{unknown: true, wrongMode: true, parts: []float64{}, reply: 35 * time.Second, noPush: true})
	b.buy()
	b.wait(0.05)
	b.server.mode = trade.ModeLive
	b.wait(25)
	orders := b.server.accounts[trade.ModeLive].orders
	entry := orders[slices.IndexFunc(orders, func(o *simOrder) bool { return o.fate.limit.IsPositive() })]
	if !entry.Status.Ended() && !b.hasAlarm(AlarmNotCancelled) {
		b.fail("the limit order is %v and no alarm says so, only %+v", entry.Status, b.snapshot().Alarms)
	}
}

// An entry with a limit whose answer was lost is looked for in the order book. A market
// order there is another one, such as a close, so the entry goes on being looked for: it
// can still be open.
func TestALimitEntryIsNoMarketOrderInTheBook(t *testing.T) {
	b := newBench(t)
	b.openLimit(fate{unknown: true, notPlaced: true})
	b.wait(0.5)
	o := b.contract(call).orders[0]
	row := trade.Order{ID: "7", Ref: call, Product: market.ProductNRML, Side: trade.Buy, Quantity: dec("130"), Status: trade.OrderComplete}
	for kind, want := range map[trade.PriceType]bool{trade.PriceMarket: false, trade.PriceLimit: true, "": true, trade.PriceStopMarket: false} {
		row.PriceType = kind
		if got := b.core.matches(o, trade.ModeLive, row); got != want {
			t.Errorf("a %q order fits: %v, want %v", kind, got, want)
		}
	}
}

// Two entries with a lost answer, the first one given up. It is placed after all and rests.
// Its limit tells that it is not the second one, so it is cancelled as what it is, and the
// second one goes on being looked for. Found by the random test, seed 6003629 with switches.
func TestTheLimitTellsTwoLostEntriesApart(t *testing.T) {
	for name, second := range map[string]string{"price fell": "95", "price rose": "104"} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.limits("2%")
			b.turnOn()
			b.next(fate{parts: []float64{}, unknown: true, placeAfter: 6 * time.Second, noPush: true})
			b.buy()
			b.giveUp()
			b.price(call, second)
			b.wait(0.5)
			b.next(fate{parts: []float64{}, unknown: true, placeAfter: 8 * time.Second, noPush: true})
			b.buy()
			orders := func() []*simOrder { return b.server.account().orders }
			b.until("the first one is found", func() bool {
				return len(orders()) == 1 && b.core.byID[orderKey{trade.ModeLive, orders()[0].ID}] != nil
			})
			if o := b.core.byID[orderKey{trade.ModeLive, orders()[0].ID}]; !o.limit.Equal(orders()[0].fate.limit) {
				b.fail("the order with limit %s was taken for the one with %s", orders()[0].fate.limit, o.limit)
			}
			b.until("it is cancelled", func() bool { return orders()[0].Status == trade.OrderCancelled })
			b.buy()
			b.wait(12)
			if n := len(orders()); n != 2 || orders()[1].Status != trade.OrderCancelled {
				b.fail("%d orders, want two that are cancelled", n)
			}
			b.wantFlat()
			b.wantNoAlarm()
		})
	}
}

// What a row of the order book names as the price tells whether it can be an entry with a
// limit. Some brokers name the average price there once a part has filled, which is never
// worse than the limit.
func TestTheLimitInTheOrderBook(t *testing.T) {
	b := newBench(t)
	b.openLimit(fate{unknown: true, notPlaced: true}) // its limit is 102.05
	b.wait(0.5)
	o := b.contract(call).orders[0]
	untold, none := decimal.NullDecimal{}, decimal.NewNullDecimal(decimal.Zero)
	for _, tt := range []struct {
		price  string
		status trade.OrderStatus
		filled decimal.NullDecimal
		want   bool
	}{
		{"0", trade.OrderOpen, none, true},        // it is not named
		{"102.05", trade.OrderOpen, none, true},   //
		{"102.045", trade.OrderOpen, none, true},  // rounded
		{"102.1", trade.OrderOpen, none, false},   // a tick worse
		{"102.1", trade.OrderOpen, untold, false}, //
		{"110", trade.OrderComplete, untold, false},
		{"102", trade.OrderOpen, none, false},      // nothing has filled, so it is no average
		{"100", trade.OrderOpen, untold, true},     // it can be the average of a part
		{"100", trade.OrderComplete, untold, true}, //
		{"100", trade.OrderCancelled, none, true},  // some mean by 0 that they do not know
	} {
		row := trade.Order{
			ID: "7", Ref: call, Product: market.ProductNRML, Side: trade.Buy, Quantity: dec("130"), PriceType: trade.PriceLimit,
			Status: tt.status, Filled: tt.filled, Limit: dec(tt.price),
		}
		if got := b.core.matches(o, trade.ModeLive, row); got != tt.want {
			t.Errorf("a %v order at %s with %v filled fits: %v, want %v", tt.status, tt.price, tt.filled, got, tt.want)
		}
	}
}

// The trader says that a position is closed while a limit entry of the last session is
// still looked for. That says nothing about the order: it may rest at the broker, so the
// next press does not send another one beside it. Found by the random test, seed 21616.
func TestALimitEntryIsLookedForAfterThePositionWasGivenUp(t *testing.T) {
	b := newBench(t)
	b.openLimit(fate{parts: []float64{}, junkID: "0", noPush: true})
	b.wait(1)
	b.kill()
	b.boot()
	b.wait(2)
	b.turnOn()
	b.server.slowOrders = 700 * time.Millisecond
	b.until("the question about the position", func() bool { _, asked := b.question(AskNotReported); return asked })
	b.wait(0.1)
	b.answer(AskNotReported, AnswerYes)
	b.buy()
	b.wait(0.4)
	b.wantSent(limitBuy)
	b.wantMessage("not sent: it is not known what became of an earlier order")
	b.wait(8)
	b.wantFlat() // it was found and cancelled
	b.buy()
	b.wait(4)
	b.wantSent(limitBuy, limitBuy)
	b.wantStop(call, StopWorking, "90.05")
}

// Both books are late, so the program believes that nothing has filled. What appears after
// a restart is not from elsewhere: nothing protects it, and that must be said.
func TestRestartBeforeTheBooksShowWhatALimitEntryFilled(t *testing.T) {
	for name, down := range map[string]float64{"at once": 1, "a long time": 600} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.server.noFlatRows = true
			b.openLimit(fate{parts: []float64{0.5}, noPush: true, noFilled: true, zeroFilled: true, noPrice: true, bookLag: 15 * time.Second})
			b.wait(8)
			b.wantTold(1, "as far as the books show")
			b.kill()
			b.wait(down)
			b.boot()
			b.wait(20)
			b.wantHeld(call, 65)
			b.wantAlarm(AlarmNoStop)
		})
	}
}

// The end of the program names a limit entry that may have filled more than it knows.
func TestAnOrderSaysThatMoreMayHaveFilled(t *testing.T) {
	b := newBench(t)
	b.server.noFlatRows = true
	b.openLimit(fate{parts: []float64{0.5}, noPush: true, noFilled: true, zeroFilled: true, noPrice: true, bookLag: 100 * time.Second})
	b.wait(8)
	if o := b.snapshot().Orders[0]; o.State != OrderCancelled || !o.Filled.Valid || !o.MayGrow {
		b.fail("the order is %+v", o)
	}
	b.wait(60)
	if o := b.snapshot().Orders[0]; o.MayGrow {
		b.fail("after a minute the order is %+v", o)
	}
	b = newBench(t)
	b.openLimit(fate{parts: []float64{0.5}})
	b.wait(4)
	if o := b.snapshot().Orders[0]; o.State != OrderCancelled || !o.Filled.Decimal.Equal(dec("65")) || o.MayGrow {
		b.fail("the order is %+v", o)
	}
}

// The first entry was cancelled after a part had filled, and x sold that part. The second
// one was lost on its way and never placed. After a restart the sale is read first: it says
// nothing about the lost entry as long as nobody has said what the first one filled. Found
// by the random test, seed 3005329 with switches.
func TestRestartAfterACloseWithALostEntry(t *testing.T) {
	for _, ref := range []market.Ref{coin, call} {
		t.Run(ref.Symbol, func(t *testing.T) {
			b := newBench(t)
			if ref == coin {
				b = coins(t)
				b.send(TurnOff{Reason: OffByTrader})
				b.server.wallet[coin] = dec("0.5")
				b.send(SetProtection{Protection: protection("10%", "", "")})
			} else {
				b.send(ChangeLots{By: 1})
			}
			b.limits("2%")
			b.turnOn()
			b.next(fate{parts: []float64{0.5}, zeroFilled: true}, fate{unknown: true, notPlaced: true})
			b.press(ref, trade.Buy)
			b.wait(1.9)
			b.press(ref, trade.Buy)
			b.wait(0.5)
			b.close(ref)
			b.wait(3)
			b.wantHeld(ref, 0)
			b.kill()
			b.wait(1)
			b.boot()
			b.wait(8)
			if p, _ := b.snapshot().Position(b.key(ref)); !p.Here.IsZero() {
				b.fail("%s are shown, and nothing is held", p.Here)
			}
			b.close(ref)
			b.wait(130)
			b.wantHeld(ref, 0)
		})
	}
}

// A market entry and a limit entry are given up, and the limit entry is placed after all. An
// equal one, still on its way, is taken for it until the answer names another order. That
// answer is of a limit order, so the market entry does not take its place: nobody would
// cancel it. Found by the random test, seed 1102587 with limit entries and a loss limit.
func TestLateReplyIsOfALimitEntry(t *testing.T) {
	b := newBench(t)
	giveUp := func() {
		b.until("the question to end the wait", func() bool { _, asked := b.question(AskEndWait); return asked })
		b.answer(AskEndWait, AnswerYes)
		b.wait(0.1)
	}
	b.turnOn()
	b.next(fate{unknown: true, notPlaced: true})
	b.buy()
	giveUp()
	b.send(TurnOff{Reason: OffByTrader})
	b.limits("2%")
	b.turnOn()
	b.next(fate{unknown: true, placeAfter: 6 * time.Second, parts: []float64{}})
	b.buy()
	giveUp()
	b.next(fate{uplink: 8 * time.Second, parts: []float64{}, noPush: true})
	b.buy()
	b.until("both are at the broker", func() bool { return len(b.server.account().orders) == 2 })
	b.wait(6)
	for _, o := range b.server.account().orders {
		if !o.Status.Ended() {
			b.fail("the limit order %s is still %v", o.ID, o.Status)
		}
	}
	b.wantFlat()
	b.wantNothingBroken()
}
