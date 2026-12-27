package engine

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// newLossBench is a bench with a wide stop, so that a position can lose the whole limit
// before the stop closes it.
func newLossBench(t *testing.T, options ...benchOption) *bench {
	b := newBench(t, options...)
	b.send(SetProtection{Protection: protection("60", "", "")})
	return b
}

// hold buys one lot of the call at 100.
func (b *bench) hold() {
	b.t.Helper()
	b.turnOn()
	b.buy()
	b.wait(2)
	b.wantNothingBroken()
}

func (b *bench) limit() Limit { b.t.Helper(); return b.snapshot().Limit }

func (b *bench) wantLimit(want LimitState) {
	b.t.Helper()
	if got := b.limit(); got.State != want {
		b.fail("the state of the loss limit is %d, want %d: %+v", got.State, want, got)
	}
	b.wantNothingBroken()
}

// lockedOut opens a position, lets it lose the limit of 500 and returns when the entries of
// the day are over. The position stays.
func (b *bench) lockedOut() {
	b.t.Helper()
	b.hold()
	b.limited("500")
	b.price(call, "91")
	b.wait(10.5)
	b.wantLimit(LimitLocked)
}

// Closed trades that lose the limit end the day at once, and a price that recovers changes
// nothing about it.
func TestLossLimitReachedByClosedTrades(t *testing.T) {
	b := newLossBench(t)
	b.hold()
	b.limited("500")
	b.price(call, "92")
	b.close(call)
	b.until("the entries are locked", func() bool { return b.limit().State == LimitLocked })
	b.wantOff(OffLossLimit)
	b.wantMessage("the loss limit of the day is reached: no entry is sent until 25 Dec 00:00")
	b.wantHeld(call, 0)
	b.wait(2)
	b.wantNoAlarm()
	b.price(call, "200")
	b.wait(2)
	sent := len(b.server.requests)
	b.send(TurnOn{Setup: b.core.setup.number})
	b.wait(1)
	b.wantOff(OffLossLimit)
	b.wantMessage("loss limit reached, locked to 25 Dec 00:00")
	b.buy()
	b.wait(2)
	if len(b.server.requests) != sent {
		b.fail("something was sent: %v", b.server.requests[sent:])
	}
}

// The loss of an open position has to stay at the limit for ten seconds. No entry is sent
// from the first moment.
func TestLossLimitReachedByAnOpenPosition(t *testing.T) {
	b := newLossBench(t)
	b.hold()
	b.limited("500")
	b.price(call, "92")
	b.wantLimit(LimitChecking)
	sent := len(b.server.requests)
	b.press(put, trade.Buy)
	b.wait(1)
	b.wantMessage("the loss limit of the day may be reached, checking")
	b.wait(8.9)
	if b.wantLimit(LimitChecking); !b.core.on {
		b.fail("scalping is off after 9.9 seconds")
	}
	b.wait(0.2)
	b.wantLimit(LimitLocked)
	b.wantOff(OffLossLimit)
	b.wantHeld(call, 65) // it closes nothing
	if len(b.server.requests) != sent {
		b.fail("something was sent: %v", b.server.requests[sent:])
	}
	b.wantAlarm(AlarmLossLimit)
	alarm := b.snapshot().Alarms[0]
	for _, part := range []string{"+65 ", "is still open", "until 25 Dec 00:00"} {
		if !strings.Contains(alarm.Text, part) {
			t.Errorf("%q is missing in %q", part, alarm.Text)
		}
	}
	b.close(call)
	b.wait(3)
	b.wantNoAlarm()
	if got := b.limit().Loss.Decimal; !got.Equal(dec("520")) {
		b.fail("the loss is %s", got)
	}
}

// An order book that stands still is confirmed by a read each time it gets too old. The
// moment before that read is no reason to begin the ten seconds again.
func TestLossLimitWithABookThatStandsStill(t *testing.T) {
	standard := protection("40%", "", "")
	b := newBench(t, withStart(Start{Symbol: coin.Symbol, Exchange: coin.Exchange, Product: market.ProductNRML, Protection: &standard, Lots: 10}))
	b.turnOn()
	b.press(coin, trade.Buy)
	b.wait(8)
	b.limited("100")
	b.price(coin, "4850000") // 0.001 of it have lost 150
	b.wait(9)
	b.wantLimit(LimitChecking)
	b.wait(2)
	b.wantLimit(LimitLocked)
}

// What happens to a loss that is not certain: no lock, and no entry either.
func TestLossLimitThatIsNotCertain(t *testing.T) {
	for name, run := range map[string]func(b *bench){
		"one wrong price": func(b *bench) {
			b.price(call, "91")
			b.wait(0.5)
			b.price(call, "99")
		},
		"it recovers after nine seconds, and again": func(b *bench) {
			for range 3 {
				b.price(call, "91")
				b.wait(9)
				b.price(call, "99")
				b.wait(1)
			}
		},
		"the feed stops while the loss is over it": func(b *bench) {
			b.price(call, "91")
			b.wait(1)
			b.server.silent[call], b.server.noQuotes = true, true
			b.wait(40)
			b.press(put, trade.Buy)
			b.wait(1)
			b.wantMessage("the loss limit of the day may be reached, checking")
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newLossBench(t)
			b.hold()
			b.limited("500")
			sent := len(b.server.requests)
			run(b)
			b.wait(12)
			if b.limit().State == LimitLocked || len(b.server.requests) != sent {
				b.fail("the limit is %+v and sent was %v", b.limit(), b.server.requests[sent:])
			}
			b.wantNothingBroken()
		})
	}
}

// Everything that protects or closes a position works while the entries are locked.
func TestLossLimitBlocksNoExit(t *testing.T) {
	for name, test := range map[string]struct {
		run  func(b *bench)
		held float64
	}{
		"x":         {run: func(b *bench) { b.close(call) }},
		"close all": {run: func(b *bench) { b.send(CloseAll{PressedAt: b.now}) }},
		"r":         {run: func(b *bench) { b.reverse(call); b.wait(1); b.wantMessage("will be closed but not reversed") }},
		"the stop":  {run: func(b *bench) { b.price(call, "39") }},
		"another stop": {run: func(b *bench) {
			b.send(SetProtection{Key: b.key(call), Protection: protection("12", "", "")})
			b.price(call, "87")
		}},
		"the target": {run: func(b *bench) {
			b.send(SetProtection{Key: b.key(call), Protection: protection("60", "2", "")})
			b.price(call, "103")
		}},
		"cancel all":     {run: func(b *bench) { b.send(CancelAll{PressedAt: b.now}) }, held: 65},
		"a broker stop ": {run: func(b *bench) { b.send(Quit{}); b.wait(1); b.answer(AskQuit, AnswerBrokerStop) }, held: 65},
	} {
		t.Run(name, func(t *testing.T) {
			b := newLossBench(t)
			b.lockedOut()
			test.run(b)
			b.wait(5)
			b.wantHeld(call, test.held)
			b.wantNothingBroken()
			if strings.Contains(name, "broker") && !strings.HasPrefix(b.server.requests[len(b.server.requests)-1], "broker stop") {
				b.fail("no stop was placed: %v", b.server.requests)
			}
		})
	}
	t.Run("h", func(t *testing.T) {
		b := newLossBench(t, with(func(b *bench) { b.cfg.Start.Lots = 2 }))
		b.hold()
		b.limited("500")
		b.price(call, "91")
		b.wait(10.5)
		b.wantLimit(LimitLocked)
		b.half(call)
		b.wait(3)
		b.wantHeld(call, 65)
		b.wantNothingBroken()
	})
}

// While the limit may be reached, r gets the trader out and not in again.
func TestReverseClosesWhileTheLossLimitIsChecked(t *testing.T) {
	b := newLossBench(t)
	b.hold()
	b.limited("500")
	b.price(call, "91")
	b.wait(1)
	b.wantLimit(LimitChecking)
	b.reverse(call)
	b.wait(4)
	b.wantHeld(call, 0)
	b.wantSent("entry BUY 65", "close CLOSE")
	b.wantMessage("will be closed but not reversed: the loss limit of the day may be reached, checking")
}

// A reverse whose close is on its way when the limit is reached closes and does not enter.
func TestReverseThatLosesTheLimit(t *testing.T) {
	b := newLossBench(t)
	b.hold()
	b.limited("500")
	b.next(fate{fillsAt: secs(2)})
	b.reverse(call)
	b.wait(0.5)
	b.price(call, "91")
	b.wait(8)
	b.wantHeld(call, 0)
	b.wantSent("entry BUY 65", "reverse CLOSE")
	b.wantOff(OffLossLimit)
}

// An entry that has left when the entries are locked is followed and gets its stop.
func TestEntryOnItsWayWhenTheLimitIsReached(t *testing.T) {
	b := newLossBench(t)
	b.hold()
	b.limited("500")
	b.price(call, "92.5") // 487.50
	b.wait(1)
	b.next(fate{fillsAt: secs(12)})
	b.press(put, trade.Buy)
	b.wait(0.5)
	b.price(call, "92")
	b.wait(11)
	b.wantLimit(LimitLocked)
	b.wait(4)
	b.wantHeld(put, 65)
	if stop := b.stop(put); stop.State != StopWorking {
		b.fail("the stop of the late entry is %+v", stop)
	}
}

// Most of the limit is said once a day.
func TestMostOfTheLossLimitIsSaidOnce(t *testing.T) {
	b := newLossBench(t)
	b.hold()
	b.limited("500")
	b.price(call, "93.5") // 422.50 of 500
	b.wait(0.5)
	b.wantNoMessage("80%")
	b.wait(1)
	b.wantMessage("80% of the loss limit of the day is used")
	b.wantLimit(LimitNear)
	b.price(call, "99")
	b.wait(2)
	b.wantLimit(LimitCounting)
	b.price(call, "93.5")
	b.wait(2)
	count := 0
	for _, m := range b.snapshot().Messages {
		if strings.Contains(m.Text, "80%") {
			count++
		}
	}
	if count != 1 {
		b.fail("it was said %d times", count)
	}
}

// A limit that cannot be counted protects nobody, so no entry is sent in any contract. A
// short gap changes nothing.
func TestLossLimitWithoutAPrice(t *testing.T) {
	b := newLossBench(t)
	b.hold()
	b.limited("5000")
	b.server.silent[call], b.server.noQuotes = true, true
	b.wait(20)
	b.wantLimit(LimitNotWorking)
	b.press(put, trade.Buy)
	b.wait(2)
	b.wantHeld(put, 65)
	b.wait(16)
	b.press(put, trade.Buy)
	b.wait(2)
	b.wantHeld(put, 65)
	b.wantMessage("there is no price for")
	b.wantMessage("so the loss limit does not work")
	b.send(TurnOff{Reason: OffByTrader})
	b.send(TurnOn{Setup: b.core.setup.number})
	b.wait(1)
	b.wantOff(OffByTrader)
	b.close(call) // this works
	b.wait(3)
	b.wantHeld(call, 0)
	b.server.silent[call], b.server.noQuotes = false, false
	b.wait(3)
	b.turnOn()
}

// ---------------------------------------------------------------------------
// The day
// ---------------------------------------------------------------------------

// The lock ends with the trading day of the exchange and not before. Scalping stays off, and
// the amount stays.
func TestLossLimitOfTheNextDay(t *testing.T) {
	b := newLossBench(t)
	b.lockedOut()
	b.close(call)
	b.wait(3)
	b.kill()
	b.now = time.Date(2026, 12, 24, 23, 59, 40, 0, ist)
	b.boot()
	b.wait(15)
	b.wantLimit(LimitLocked)
	b.wait(10)
	b.wantLimit(LimitCounting)
	b.wantMessage("a new day: the loss limit counts from zero again")
	if limit := b.limit(); !limit.Amount.Equal(dec("500")) || !limit.Loss.Decimal.IsZero() || b.core.on {
		b.fail("the limit is %+v and scalping is %v", limit, b.core.on)
	}
	b.price(call, "91")
	b.turnOn()
}

// The program runs on into the next day: the reason why scalping is off is not one of today.
func TestLossLimitOverMidnight(t *testing.T) {
	b := newLossBench(t)
	b.now = time.Date(2026, 12, 24, 23, 58, 0, 0, ist)
	b.wait(30)
	b.lockedOut()
	b.close(call)
	b.wait(120)
	b.wantLimit(LimitCounting)
	if off := b.snapshot().Activation; off.Blocked != "" || off.OffText != "the loss limit was reached the day before" {
		b.fail("scalping is off: %+v", off)
	}
}

// Without the market hours nobody knows whether a session goes on after midnight. The day
// ends two minutes later then.
func TestLossLimitWhenTheHoursAreNotKnown(t *testing.T) {
	b := newLossBench(t)
	b.lockedOut()
	b.close(call)
	b.wait(3)
	b.server.noHours = func(market.Date) bool { return true }
	b.kill()
	b.now = time.Date(2026, 12, 25, 0, 30, 0, 0, ist)
	b.boot()
	b.wait(100)
	b.wantLimit(LimitLocked)
	b.wait(25)
	b.wantLimit(LimitCounting)
}

// A position held overnight counts from the last price of the day before.
func TestLossOfAPositionHeldOvernight(t *testing.T) {
	b := newLossBench(t)
	b.kill()
	b.now = time.Date(2026, 12, 24, 23, 59, 30, 0, ist)
	b.boot()
	b.wait(5)
	b.send(SetProtection{Protection: protection("60", "", "")})
	b.hold()
	b.limited("5000")
	b.price(call, "95")
	b.wait(2)
	b.wantLost("325")
	b.until("the next day", func() bool { return b.core.days[trade.ModeLive].date.Day == 25 })
	b.wantLost("0")
	b.price(call, "93")
	b.wait(1)
	b.wantLost("130")
	b.close(call)
	b.wait(3)
	b.wantLost("130")
}

// A clock that is set back must not end a lock.
func TestLossLimitWhenTheClockIsSetBack(t *testing.T) {
	b := newLossBench(t)
	b.lockedOut()
	b.close(call)
	b.wait(3)
	b.kill()
	b.now = b.now.Add(-24 * time.Hour)
	b.boot()
	b.wait(10)
	b.wantLimit(LimitLocked)
	b.wait(clockWait.Seconds() + 5)
	b.wantLimit(LimitLocked)
	if date := b.core.days[trade.ModeLive].date; date.String() != "2026-12-23" {
		b.fail("the day is still %s", date)
	}
	b.now = b.now.Add(24 * time.Hour)
	b.wait(150)
	b.wantLimit(LimitCounting)
}

// ---------------------------------------------------------------------------
// Setting it
// ---------------------------------------------------------------------------

func TestSetLossLimit(t *testing.T) {
	b := newLossBench(t)
	set := func(cmd SetLimit) { cmd.Mode = trade.ModeLive; b.send(cmd) }
	if limit := b.limit(); limit.State != LimitOff || limit.Unset != "" || limit.Currency != "INR" {
		b.fail("before it is set: %+v", limit)
	}
	set(SetLimit{Amount: dec("0"), Currency: "INR"})
	b.wantMessage("type an amount above zero")
	set(SetLimit{Amount: dec("5000"), Currency: "USD"})
	b.wantMessage("the screen had just changed")
	b.wantLimit(LimitOff)
	b.hold()
	b.limited("5000") // with scalping on
	b.limited("4000")
	b.wantMessage("the loss limit is lower now")
	set(SetLimit{Amount: dec("4001"), Currency: "INR"})
	b.wantMessage("it can only be raised with scalping off and after a wait")
	b.price(call, "95")
	b.wait(1)
	set(SetLimit{Amount: dec("300"), Currency: "INR"})
	b.wantMessage("you have lost that much today already")
	if got := b.limit().Amount; !got.Equal(dec("4000")) || !b.core.on {
		b.fail("the limit is %s and scalping is %v", got, b.core.on)
	}
	set(SetLimit{Amount: dec("300"), Currency: "INR", LockNow: true})
	b.wantLimit(LimitLocked)
	b.wantOff(OffLossLimit)
}

// A limit needs a currency and a value for every point, and one terminal keeps it.
func TestLossLimitThatCannotBeSet(t *testing.T) {
	for name, test := range map[string]struct {
		change func(b *bench)
		want   string
	}{
		"a contract with an unknown value of a point": {want: "cannot be counted in money", change: func(b *bench) {
			b.server.list[futureM] = market.NewInstrument(market.Row{Symbol: futureM.Symbol, Exchange: futureM.Exchange, Type: "FUT", LotSize: optional("1"), TickSize: optional("1")})
			b.server.setPrice(futureM, dec("125600"))
			b.send(Choose{Symbol: futureM.Symbol, Exchange: futureM.Exchange})
			b.wait(3)
		}},
		"the mode is not known":        {want: "live or in sandbox mode", change: func(b *bench) { b.core.mode = trade.ModeUnknown }},
		"the state cannot be written":  {want: "the saved state cannot be read or written", change: func(b *bench) { b.core.damaged[trade.ModeLive] = errors.New("no") }},
		"another terminal trades here": {want: "the other terminal keeps the loss limit", change: func(b *bench) { b.core.heldBy = &store.Holder{} }},
	} {
		t.Run(name, func(t *testing.T) {
			b := newLossBench(t)
			test.change(b)
			b.core.now = b.now
			if got := b.core.limitUnset(); !strings.Contains(got, test.want) {
				t.Errorf("the reason is %q, want %q", got, test.want)
			}
		})
	}
}

// Raising takes scalping to be off, a minute, and the same amount again.
func TestRaiseLossLimit(t *testing.T) {
	b := newLossBench(t)
	raise := func(amount string, wait uint64) {
		b.send(RaiseLimit{Mode: trade.ModeLive, Amount: dec(amount), Wait: wait})
	}
	refused := func(why string) {
		t.Helper()
		b.wantMessage(why)
		if !b.limit().Amount.Equal(dec("500")) {
			b.fail("the limit was raised")
		}
	}
	b.hold()
	b.limited("500")
	raise("600", 0)
	refused("scalping is on, press Esc first to raise it")
	b.price(call, "91")
	b.wait(10.5)
	b.wantLimit(LimitLocked)
	raise("585", 0) // 585 is lost
	refused("you have lost that much today already")
	raise("400", 0)
	refused("the amount is not above 500")
	raise("700", 7)
	refused("the wait to raise it has started again")

	raise("700", 0)
	wait := b.limit().Raising
	if wait == nil || !wait.To.Equal(dec("700")) || wait.ReadyAt.Sub(b.now) != time.Minute {
		b.fail("the wait is %+v", wait)
	}
	b.wait(59.5)
	raise("700", wait.Number)
	refused("the wait is not over")
	b.wait(1)
	raise("800", wait.Number)
	refused("the wait to raise it has started again")
	if b.limit().Raising != nil {
		b.fail("the wait goes on")
	}

	raise("700", 0)
	b.wait(61)
	raise("700", b.limit().Raising.Number)
	b.wantMessage("you raised the loss limit of the day")
	if limit := b.limit(); limit.State != LimitNear || !limit.Amount.Equal(dec("700")) || b.core.on {
		b.fail("after the raise: %+v, scalping is %v", limit, b.core.on)
	}
	b.wait(1)
	b.kill()
	b.boot()
	b.wait(5)
	b.wantLimit(LimitNear)
	b.turnOn()
}

// The wait starts again when something else happens in between.
func TestRaiseLossLimitAgain(t *testing.T) {
	for name, run := range map[string]func(b *bench){
		"scalping was turned on": func(b *bench) { b.turnOn(); b.send(TurnOff{Reason: OffByTrader}) },
		"the window was closed":  func(b *bench) { b.send(DropRaise{}) },
		"the computer slept":     func(b *bench) { b.sleep(70) },
		"another mode in between": func(b *bench) {
			b.server.switchElsewhere()
			b.wait(12)
			b.server.switchElsewhere()
			b.wait(12)
		},
		"another start": func(b *bench) { b.kill(); b.boot() },
	} {
		t.Run(name, func(t *testing.T) {
			b := newLossBench(t)
			b.limited("500")
			b.wait(1)
			b.send(RaiseLimit{Mode: trade.ModeLive, Amount: dec("700")})
			number := b.limit().Raising.Number
			run(b)
			b.wait(65)
			b.send(RaiseLimit{Mode: trade.ModeLive, Amount: dec("700"), Wait: number})
			if limit := b.limit(); !limit.Amount.Equal(dec("500")) {
				b.fail("the limit is %+v", limit)
			}
		})
	}
}

// With a loss that is not known nobody can say whether the new amount is lost already.
func TestRaiseLossLimitWithoutAPrice(t *testing.T) {
	b := newLossBench(t)
	b.hold()
	b.limited("500")
	b.send(TurnOff{Reason: OffByTrader})
	b.send(RaiseLimit{Mode: trade.ModeLive, Amount: dec("700")})
	number := b.limit().Raising.Number
	b.server.silent[call], b.server.noQuotes = true, true
	b.wait(61)
	b.send(RaiseLimit{Mode: trade.ModeLive, Amount: dec("700"), Wait: number})
	b.wantMessage("the loss of the day is not known at the moment")
	if got := b.limit().Amount; !got.Equal(dec("500")) {
		b.fail("the limit is %s", got)
	}
}

func TestRemoveLossLimit(t *testing.T) {
	b := newLossBench(t)
	b.limited("500")
	b.send(RemoveLimit{Mode: trade.ModeLive})
	b.wantLimit(LimitOff) // nothing was traded yet
	b.wantMessage("there is no loss limit any more")

	b.limited("500")
	b.hold()
	b.send(RemoveLimit{Mode: trade.ModeLive})
	b.wantMessage("the loss limit ends when the next day begins")
	if limit := b.limit(); limit.State != LimitCounting || !limit.Ends {
		b.fail("the limit is %+v", limit)
	}
	b.limited("500") // the same amount again takes that back
	if b.limit().Ends {
		b.fail("it still ends")
	}
	b.send(RemoveLimit{Mode: trade.ModeLive})
	b.close(call)
	b.wait(3)
	b.kill()
	b.now = b.now.Add(24 * time.Hour)
	b.boot()
	b.wait(130)
	b.wantLimit(LimitOff)
}

// ---------------------------------------------------------------------------
// Keeping it
// ---------------------------------------------------------------------------

// A lock holds after a restart and in the other mode only there.
func TestLossLimitOfEachMode(t *testing.T) {
	b := newLossBench(t)
	b.lockedOut()
	b.kill()
	b.boot()
	b.wait(4)
	b.wantLimit(LimitLocked)
	b.wantAlarm(AlarmLossLimit)
	b.send(TurnOn{Setup: b.core.setup.number})
	b.wait(1)
	b.wantMessage("loss limit reached, locked to")
	b.server.switchElsewhere()
	b.wait(15)
	b.wantLimit(LimitOff)
	if b.hasAlarm(AlarmLossLimit) {
		b.fail("the alarm of the other mode is shown")
	}
	b.turnOn()
	b.server.switchElsewhere()
	b.wait(15)
	b.wantLimit(LimitLocked)
}

// A command about one mode does nothing in the other.
func TestLossLimitForTheOtherMode(t *testing.T) {
	b := newLossBench(t)
	b.limited("500")
	b.send(SetLimit{Mode: trade.ModeSandbox, Amount: dec("100"), Currency: "INR"})
	b.send(RemoveLimit{Mode: trade.ModeSandbox})
	b.send(RaiseLimit{Mode: trade.ModeSandbox, Amount: dec("900")})
	if limit := b.limit(); !limit.Amount.Equal(dec("500")) || limit.Raising != nil || b.core.limited(trade.ModeSandbox) {
		b.fail("the limit is %+v", limit)
	}
}

// A disk that refuses does not end a lock.
func TestLossLimitWhenTheDiskRefuses(t *testing.T) {
	b := newLossBench(t)
	b.hold()
	b.limited("500")
	b.disk.broken = errors.New("the disk is full")
	b.price(call, "91")
	b.wait(12)
	b.wantLimit(LimitLocked)
	b.wantOff(OffLossLimit)
}

// A count that breaks must not reach the order it is about. With a limit no entry is sent
// any more, because nobody knows the loss.
func TestLossThatCannotBeCounted(t *testing.T) {
	b := newLossBench(t)
	b.hold()
	b.limited("5000")
	b.core.days[trade.ModeLive].rows = append(b.core.days[trade.ModeLive].rows, nil)
	b.core.step(b.now, "a test", func() {})
	b.core.out, b.core.fault = effects{}, ""
	b.dead = true
	if t := b.core.days[trade.ModeLive]; !t.failed || !strings.Contains(b.core.limitWhy(), "could not be counted") {
		b.fail("it goes on: %q", b.core.limitWhy())
	}
	b.wantOff(OffFault)
}

// Without a limit the program asks the server for just what it asked before.
func TestNoLossLimitNoRequests(t *testing.T) {
	calls := func(limit bool) map[string]int {
		b := newLossBench(t)
		if limit {
			b.limited("50000")
		}
		b.hold()
		b.next(fate{noPush: true})
		b.close(call)
		b.wait(5)
		b.wantNothingBroken()
		return b.calls
	}
	without, with := calls(false), calls(true)
	if without["trade book"] != 0 && without["trade book"] >= with["trade book"] {
		t.Errorf("trade book reads: %d without a limit and %d with one", without["trade book"], with["trade book"])
	}
	for name, count := range without {
		if name != "trade book" && with[name] != count {
			t.Errorf("%s: %d without a limit and %d with one", name, count, with[name])
		}
	}
}

// The feed that ends takes the prices with it. When it is back, only new prices count.
func TestLossLimitWhenTheFeedReturns(t *testing.T) {
	b := newLossBench(t)
	b.hold()
	b.limited("500")
	b.price(call, "91")
	b.wait(2)
	b.server.feedDown, b.server.noQuotes = true, true
	b.step(func() { b.core.connection(stream.State{Status: stream.Connecting}) })
	b.wait(20)
	b.wantLimit(LimitChecking)
	b.server.setPrice(call, dec("99"))
	b.server.feedDown, b.server.noQuotes = false, false
	b.step(func() { b.core.connection(stream.State{Status: stream.Connected}) })
	b.wait(12)
	b.wantLimit(LimitCounting)
}

// Keys that only make the position smaller still count when they wait for the position book
// at the moment of the lock. What would open something does not.
func TestLossLimitKeepsThePressesThatReduce(t *testing.T) {
	for name, test := range map[string]struct {
		press func(*bench)
		left  float64
	}{
		"half":           {func(b *bench) { b.half(call) }, 65},
		"opposite arrow": {func(b *bench) { b.press(call, trade.Sell) }, 0},
		"reverse":        {func(b *bench) { b.reverse(call) }, 0},
		"same arrow":     {func(b *bench) { b.press(call, trade.Buy) }, 130},
	} {
		t.Run(name, func(t *testing.T) {
			for before := 0.0; before < 1.5; before += 0.1 {
				b := newLossBench(t, with(func(b *bench) { b.cfg.Start.Lots = 2 }))
				b.hold()
				b.limited("500")
				b.server.slowBook = secs(0.5)
				b.price(call, "91")
				b.wait(10.05 - before)
				if b.limit().State == LimitLocked {
					continue
				}
				test.press(b)
				b.wait(8)
				b.wantLimit(LimitLocked)
				b.wantHeld(call, test.left)
			}
		})
	}
}

// The count breaks while the limit is reached. What is saved keeps the limit and the lock, and
// no entry is possible.
func TestTheLockOutlivesABrokenCount(t *testing.T) {
	b := newLossBench(t)
	b.lockedOut()
	b.core.days[trade.ModeLive].rows = append(b.core.days[trade.ModeLive].rows, nil)
	var saved *store.Day
	b.core.step(b.now, "a test", func() { saved = b.core.savedDay(trade.ModeLive) })
	b.core.out, b.core.fault = effects{}, ""
	b.dead = true
	if saved == nil || saved.Limit == nil || saved.Limit.LockedAt.IsZero() || !saved.Limit.Amount.Equal(dec("500")) || saved.Date.String() != "2026-12-24" {
		b.fail("saved is %+v", saved)
	}
	if b.core.limitWhy() == "" {
		b.fail("an entry is possible")
	}
}

// The computer starts with a clock that is years behind, and puts it right a moment later. That
// is no new day.
func TestLossLimitWhenTheClockIsWrongForAMoment(t *testing.T) {
	for _, behind := range []time.Duration{24 * time.Hour, 5 * 365 * 24 * time.Hour} {
		b := newLossBench(t)
		b.lockedOut()
		b.close(call)
		b.wait(3)
		right := b.now
		b.kill()
		b.now = right.Add(-behind)
		b.diskFree = b.now
		b.boot()
		b.wait(5)
		b.wantLimit(LimitLocked)
		b.kill()
		b.now = right.Add(20 * time.Second)
		b.boot()
		b.wait(150)
		b.wantLimit(LimitLocked)
	}
}

// While it is checked whether the server has changed its mode, the limit stays on the screen.
func TestTheLimitIsShownWhileTheModeIsInDoubt(t *testing.T) {
	b := newLossBench(t)
	b.lockedOut()
	b.core.suspect = true
	if l := b.limit(); l.State != LimitLocked || !l.Amount.Equal(dec("500")) || l.Currency == "" {
		b.fail("the limit is %+v", l)
	}
}

// A press that waits at the moment of the lock may still close something. The day of the limit
// can end before its turn comes: scalping is off then all the same, so it opens nothing.
func TestAKeptPressOpensNothingOnTheNextDay(t *testing.T) {
	b := newLossBench(t)
	b.hold()
	b.limited("500")
	b.send(TurnOff{Reason: OffByTrader})
	b.contract(call).waiting = []*press{{kind: pressOrder, side: trade.Buy, quantity: dec("65"), at: b.now, kept: true}}
	b.wait(2)
	b.wantHeld(call, 65)
	b.wantMessage("scalping is off")
}

// Esc after the lock withdraws the presses that were kept.
func TestTurnOffDropsKeptPresses(t *testing.T) {
	b := newLossBench(t)
	b.hold()
	b.server.badBook = true
	b.half(call)
	b.press(call, trade.Sell)
	b.wait(0.1)
	b.core.turnOff(OffLossLimit, "the loss limit of the day is reached")
	if n := len(b.contract(call).waiting); n == 0 || !b.contract(call).waiting[0].kept {
		b.fail("%d presses are kept", n)
	}
	b.send(TurnOff{Reason: OffByTrader})
	b.server.badBook = false
	b.wait(5)
	b.wantHeld(call, 65)
	b.wantMessage("dropped, scalping was turned off")
}
