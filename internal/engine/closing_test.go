package engine

import (
	"cmp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

func (b *bench) closesSent() int {
	n := 0
	for _, r := range b.server.requests {
		if strings.HasSuffix(r, "CLOSE") {
			n++
		}
	}
	return n
}

// lateBook opens a position and closes it with an order whose effect the position
// book shows much later.
func lateBook(t *testing.T, lag time.Duration) *bench {
	b := newBench(t)
	b.open()
	b.next(fate{bookLag: lag})
	b.close(call)
	return b
}

func TestLateBookIsNotAnOpenPosition(t *testing.T) {
	b := lateBook(t, 3*time.Second)
	b.wait(2.5)
	b.close(call) // and the trader presses again
	b.wait(4)
	b.wantSent("entry BUY 65", "close CLOSE")
	b.wantHeld(call, 0)
	b.wantNoAlarm()
}

func TestLateBookRaisesTheAlarmAndTheTraderDecides(t *testing.T) {
	b := lateBook(t, 30*time.Second)
	b.wait(4)
	b.wantNoAlarm()
	b.wait(2)
	b.wantAlarm(AlarmPositionLate)
	b.wantSent("entry BUY 65", "close CLOSE")
	b.wait(30)
	b.wantSent("entry BUY 65", "close CLOSE")
	b.wantNoAlarm()
}

// When the book is not late but the fill was a lie, the trader can close what the
// server shows.
func TestTraderCanCloseWhatTheServerShows(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{parts: []float64{}})
	b.close(call)
	b.wait(0.2)
	o := b.server.account().orders[1]
	o.Status, o.Filled = trade.OrderComplete, decimal.NewNullDecimal(o.Quantity) // but nothing was traded
	b.wait(6)
	b.wantAlarm(AlarmPositionLate)
	b.close(call)
	b.wait(4)
	b.wantSent("entry BUY 65", "close CLOSE", "close CLOSE")
	b.wantHeld(call, 0)
}

// The trader presses x during the alarm, and right after that the book catches up.
// The server can still work with the old one for a second.
func TestTraderTrustsABookThatHasJustChanged(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.lots(2)
	b.buy()
	b.wait(3)
	b.next(fate{bookLag: 8 * time.Second})
	b.half(call)
	account, key := b.server.account(), b.key(call)
	soon := func() time.Time { return b.now.Add(30 * time.Millisecond) }
	b.until("the book is about to catch up", func() bool { return account.book(soon())[key].Equal(dec("65")) })
	b.wantAlarm(AlarmPositionLate)
	account.cached, account.cacheAt = map[market.Key]decimal.Decimal{key: dec("130")}, b.now
	b.close(call)
	b.wait(5)
	b.wantSent("entry BUY 130", "half SELL 65", "close CLOSE")
	b.wantHeld(call, 0)
}

func TestExpectedSizeAfterAHalf(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.lots(5)
	b.buy()
	b.wait(3)
	b.next(fate{bookLag: 2 * time.Second})
	b.half(call)
	b.wait(0.5)
	b.close(call) // the book still shows 325
	b.wait(1)
	b.wantSent("entry BUY 325", "half SELL 130")
	b.wait(4)
	b.wantSent("entry BUY 325", "half SELL 130", "close CLOSE")
	b.wantHeld(call, 0)
}

func TestTwoEqualReadsReplaceAFillNobodyReported(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.lots(4)
	b.buy()
	b.wait(3)
	b.next(fate{parts: []float64{0.5}, noFilled: true}) // 65 of 130, then it hangs
	b.half(call)
	b.wait(3.3) // now it is being cancelled
	b.close(call)
	b.wait(0.8)
	b.wantSent("entry BUY 260", "half SELL 130")
	b.wait(5)
	b.wantSent("entry BUY 260", "half SELL 130", "close CLOSE")
	b.wantHeld(call, 0)
	b.wantNoAlarm()
}

func TestFlatAfterOurOwnClose(t *testing.T) {
	for _, name := range []string{"the row shows 0", "the row disappears"} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.server.noFlatRows = name != "the row shows 0"
			b.open()
			b.close(call)
			b.wait(1.5)
			b.wantHeld(call, 0)
			if a := b.contract(call); a != nil && a.stop != nil {
				b.fail("the stop is still there")
			}
			b.wantNoAlarm()
		})
	}
}

func TestFlatIsBelievedAfterTwoReads(t *testing.T) {
	b := newBench(t)
	b.open()
	b.server.elsewhere(call, -65)
	b.until("a flat read", func() bool { return b.contract(call).seen.Decimal.IsZero() })
	if b.contract(call).stop == nil {
		b.fail("one flat read dropped the stop")
	}
	b.wait(4)
	if a := b.contract(call); a != nil && a.stop != nil {
		b.fail("the stop is still there")
	}
	b.wantMessage("closed outside this terminal")
	b.wantSent("entry BUY 65")
}

func TestMissingPositionKeepsItsStopAndAsks(t *testing.T) {
	b := newBench(t)
	b.open()
	b.server.emptyBook = true
	b.wait(9)
	if _, asked := b.question(AskNotReported); asked {
		b.fail("asked too early")
	}
	b.wait(3)
	b.wantAlarm(AlarmNotReported)
	q, _ := b.question(AskNotReported)
	if q.Enter != "" {
		b.fail("a stray Enter can drop the stop")
	}
	b.answer(AskNotReported, AnswerNo)
	b.wait(30)
	if _, asked := b.question(AskNotReported); asked || b.contract(call).stop == nil {
		b.fail("the answer was not respected")
	}
	b.server.emptyBook = false
	b.wait(2)
	b.wantNoAlarm()
	b.price(call, "88")
	b.wait(3)
	b.wantHeld(call, 0)
}

func TestTraderDropsTheStopOfAMissingPosition(t *testing.T) {
	b := newBench(t)
	b.open()
	b.server.emptyBook = true
	b.wait(12)
	b.answer(AskNotReported, AnswerYes)
	b.wait(1)
	b.wantNoAlarm()
	b.price(call, "50")
	b.wait(3)
	b.wantSent("entry BUY 65")
}

func TestNothingToCloseWhileThePositionReadsOpen(t *testing.T) {
	b := newBench(t)
	b.open()
	server := b.server.account()
	server.cached, server.cacheAt = nil, b.now // the server uses a book from before the entry
	b.close(call)
	b.wait(1)
	b.wantSent("entry BUY 65", "close CLOSE")
	b.wait(0.5)
	b.wantSent("entry BUY 65", "close CLOSE", "close CLOSE")
	b.wait(6)
	b.wantHeld(call, 0)
	b.wantNoAlarm()
}

func TestThreeTimesNothingToCloseRaisesTheAlarm(t *testing.T) {
	b := newBench(t)
	b.open()
	server := b.server.account()
	server.cached, server.cacheAt = nil, b.now.Add(20*time.Second)
	b.close(call)
	b.wait(5)
	b.wantAlarm(AlarmExitFailed)
	if n := b.closesSent(); n != 3 {
		b.fail("%d closes were sent, want 3", n)
	}
	b.wait(30)
	b.wantHeld(call, 0)
	b.wantNoAlarm()
}

func TestCloseWaitsAfterAPlainReducingOrder(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.lots(4)
	b.buy()
	b.wait(3)
	b.half(call)
	b.until("the half is filled", func() bool { return b.server.account().held(call).Equal(dec("130")) })
	b.close(call)
	b.wait(0.9)
	b.wantSent("entry BUY 260", "half SELL 130")
	if p, _ := b.snapshot().Position(b.key(call)); p.Busy == "" {
		b.fail("the wait is not shown")
	}
	b.wait(2)
	b.wantSent("entry BUY 260", "half SELL 130", "close CLOSE")
	b.wantHeld(call, 0)
}

// ---------------------------------------------------------------------------
// When an exit does not work
// ---------------------------------------------------------------------------

func TestCloseThatWasNotSentIsTriedAgain(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{notSent: true})
	b.close(call)
	b.wait(0.4)
	b.wantSent("entry BUY 65", "close CLOSE")
	b.wait(0.4)
	b.wantSent("entry BUY 65", "close CLOSE", "close CLOSE")
	b.wait(3)
	b.wantHeld(call, 0)
}

func TestRejectedCloseIsTriedAgain(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{reject: true, reason: "not enough margin"})
	b.close(call)
	b.wait(2.8)
	b.wantSent("entry BUY 65", "close CLOSE")
	b.wait(1)
	b.wantSent("entry BUY 65", "close CLOSE", "close CLOSE")
	b.wait(3)
	b.wantHeld(call, 0)
	b.wantMessage("not enough margin")
}

func TestThreeFailuresRaiseTheAlarmAndItGoesOnTrying(t *testing.T) {
	b := newBench(t)
	b.open()
	for range 5 {
		b.next(fate{reject: true})
	}
	b.close(call)
	b.wait(8)
	b.wantAlarm(AlarmExitFailed)
	if n := b.closesSent(); n != 3 {
		b.fail("%d closes, want 3", n)
	}
	b.wait(9)
	if n := b.closesSent(); n != 4 {
		b.fail("%d closes, want one more after 10 seconds", n)
	}
	b.wantAlarm(AlarmExitFailed)
	b.wait(25)
	b.wantHeld(call, 0)
	b.wantNoAlarm()
}

func TestCloseThatDoesNotFillIsCancelledAndSentAgain(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{parts: []float64{0}})
	b.server.next[0].parts = []float64{}
	b.close(call)
	b.wait(2.9)
	b.wantSent("entry BUY 65", "close CLOSE")
	if b.server.cancels != 0 {
		b.fail("cancelled too early")
	}
	b.wait(4)
	b.wantSent("entry BUY 65", "close CLOSE", "close CLOSE")
	b.wantHeld(call, 0)
}

func TestCloseThatFilledInPartIsFinished(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.lots(4)
	b.buy()
	b.wait(3)
	b.next(fate{parts: []float64{0.25}})
	b.close(call)
	b.wait(9)
	b.wantSent("entry BUY 260", "close CLOSE", "close CLOSE")
	b.wantHeld(call, 0)
}

func TestCancelThatIsNotConfirmedStopsEverything(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{parts: []float64{}, stuck: true})
	b.close(call)
	b.wait(9)
	b.wantAlarm(AlarmNotCancelled)
	b.close(call)
	b.price(call, "50")
	b.wait(20)
	b.wantSent("entry BUY 65", "close CLOSE")
	b.wantAlarm(AlarmNotCancelled)
}

func TestUnknownCloseRaisesTheAlarmAndIsSentAgain(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{unknown: true, notPlaced: true})
	b.close(call)
	b.wait(2.5)
	b.wantNoAlarm()
	b.wait(1)
	b.wantAlarm(AlarmExitUnknown)
	b.wantSent("entry BUY 65", "close CLOSE")
	b.wait(5)
	b.wantSent("entry BUY 65", "close CLOSE", "close CLOSE")
	b.wantHeld(call, 0)
	b.wantNoAlarm()
}

func TestUnknownCloseThatWorkedIsNotSentAgain(t *testing.T) {
	for _, unlisted := range []bool{false, true} {
		b := newBench(t)
		b.open()
		b.next(fate{unknown: true, unlisted: unlisted, noPush: true, fillsAt: 2 * time.Second})
		b.close(call)
		b.wait(15)
		b.wantSent("entry BUY 65", "close CLOSE")
		b.wantHeld(call, 0)
		b.wantNoAlarm()
	}
}

func TestUnknownCloseIsSentAgainAtMostThreeTimes(t *testing.T) {
	b := newBench(t)
	b.open()
	for range 10 {
		b.next(fate{unknown: true, notPlaced: true})
	}
	b.close(call)
	b.wait(90)
	if n := b.closesSent(); n != 4 {
		b.fail("%d closes were sent, want 1 and 3 more", n)
	}
	b.wantAlarm(AlarmExitUnknown)
	b.server.next = nil
	b.close(call) // the trader presses x again during the alarm
	b.wait(4)
	b.wantHeld(call, 0)
	b.wantNoAlarm()
}

func TestSecondPressDuringAnUnknownCloseLooksFirst(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{unknown: true, noPush: true}) // it did work
	b.server.noOrders = true
	b.close(call)
	b.wait(0.3)
	b.server.badBook = true
	b.wait(4)
	b.server.badBook, b.server.noOrders = false, false
	b.close(call)
	b.wait(5)
	b.wantSent("entry BUY 65", "close CLOSE")
	b.wantHeld(call, 0)
}

func TestUnknownHalfIsNeverSentAgain(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.lots(4)
	b.buy()
	b.wait(3)
	b.next(fate{unknown: true, notPlaced: true})
	b.half(call)
	b.wait(60)
	b.wantSent("entry BUY 260", "half SELL 130")
	b.wantAlarm(AlarmExitUnknown)
}

func TestQueuedCloseIsNeverSentAgain(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{queued: true})
	b.close(call)
	b.wait(0.2)
	b.wantAlarm(AlarmExitQueued)
	b.wantOff(OffQueued)
	b.close(call)
	b.price(call, "50")
	b.wait(30)
	b.wantSent("entry BUY 65", "close CLOSE")
	b.wantAlarm(AlarmExitQueued)
}

func TestCloseInTheWrongModeIsFrozen(t *testing.T) {
	b := newBench(t)
	b.open()
	b.server.accounts[trade.ModeSandbox].changes = []change{{key: b.key(call), quantity: dec("65"), visible: b.now}}
	b.server.mode = trade.ModeSandbox // and nobody has noticed yet
	b.close(call)
	b.wait(10)
	if b.core.on {
		b.fail("scalping is still on")
	}
	b.wantAlarm(AlarmModeChanged)
	b.wantSent("entry BUY 65", "close CLOSE")
	b.server.mode = trade.ModeLive
	b.wait(10)
	b.wantHeld(call, 0)
	if n := b.closesSent(); n != 2 {
		b.fail("%d closes, want the first one again in the right mode", n)
	}
}

func TestPositionThatIsTooLargeIsClosedInPieces(t *testing.T) {
	b := newBench(t)
	b.server.elsewhere(call, 3900) // more than two freeze quantities of 1755
	b.wait(4)
	b.next(fate{reject: true, reason: "quantity above the limit"})
	b.close(call)
	b.answer(AskCloseElsewhere, AnswerYes)
	b.wait(25)
	b.wantSent("close CLOSE", "piece SELL 1755", "piece SELL 1755", "close CLOSE")
	b.wantHeld(call, 0)
	b.wantNoAlarm()
}

func TestUnknownPieceIsNeverSentAgain(t *testing.T) {
	b := newBench(t)
	b.server.elsewhere(call, 3900)
	b.wait(4)
	b.next(fate{reject: true, reason: "quantity above the limit"}, fate{unknown: true, notPlaced: true})
	b.close(call)
	b.answer(AskCloseElsewhere, AnswerYes)
	b.wait(4)
	if _, asked := b.question(AskEndWait); asked {
		b.fail("asked too early: another piece could go out beside the first")
	}
	b.wait(60)
	b.wantSent("close CLOSE", "piece SELL 1755")
	b.wantAlarm(AlarmExitUnknown)
	b.answer(AskEndWait, AnswerYes) // the trader knows that it was not placed
	b.wait(10)
	b.wantHeld(call, 0)
}

// Nothing but the position shows that the piece was sold. When the trader presses x again,
// another one of that size would sell more than there is. Seed 507862 of the random
// sessions found this.
func TestUnknownPieceThatThePositionShows(t *testing.T) {
	b := newBench(t)
	b.server.elsewhere(call, 2600)
	b.wait(4)
	b.next(fate{reject: true, reason: "quantity above the limit"}, fate{unknown: true, unlisted: true, noPush: true})
	b.close(call)
	b.answer(AskCloseElsewhere, AnswerYes)
	b.wait(10)
	b.wantHeld(call, 845)
	b.wantAlarm(AlarmExitUnknown)
	b.close(call)
	b.wait(10)
	b.wantSent("close CLOSE", "piece SELL 1755", "close CLOSE")
	b.wantHeld(call, 0)
	b.wantNoAlarm()
}

// The server works out a full close itself, so after half of the position was sold without a
// word it cannot sell too much. When x is pressed again the close leaves after one look,
// and does not wait until the half counts as sold.
func TestCloseAfterAHalfThatOnlyThePositionShows(t *testing.T) {
	for _, lag := range []time.Duration{50 * time.Millisecond, time.Second} {
		for _, again := range []float64{3, 5} {
			b := newBench(t)
			b.send(ChangeLots{By: 1})
			b.turnOn()
			b.buy()
			b.wait(5)
			b.next(fate{unknown: true, unlisted: true, noPush: true, bookLag: lag})
			b.half(call)
			b.wait(0.4)
			b.close(call)
			b.wait(again)
			b.close(call)
			b.wait(1.2)
			b.wantSent("entry BUY 130", "half SELL 65", "close CLOSE")
			b.wait(5)
			b.wantHeld(call, 0)
			b.wantNoAlarm()
		}
	}
}

func TestSmallRejectedPositionIsNotCutIntoPieces(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{reject: true, reason: "quantity above the limit"})
	b.close(call)
	b.wait(6)
	b.wantSent("entry BUY 65", "close CLOSE", "close CLOSE")
}

// ---------------------------------------------------------------------------
// Other exits
// ---------------------------------------------------------------------------

func TestHalfIsRoundedDownAndSizedFromAFreshRead(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.lots(5)
	b.buy()
	b.wait(3)
	b.server.elsewhere(call, 130) // seven lots now
	b.half(call)
	b.wait(3)
	b.wantSent("entry BUY 325", "half SELL 195")
	b.wantHeld(call, 260)
}

func TestOneLotCannotBeHalved(t *testing.T) {
	b := newBench(t)
	b.open()
	b.half(call)
	b.wait(2)
	b.wantSent("entry BUY 65")
	b.wantMessage("one lot cannot be halved")
}

func TestReverseIsTwoOrders(t *testing.T) {
	b := newBench(t)
	b.open()
	b.reverse(call)
	b.wait(4)
	b.wantSent("entry BUY 65", "reverse CLOSE", "reentry SELL 65")
	b.wantHeld(call, -65)
	if s := b.stop(call); s.State != StopWorking || !s.StopPrice.Equal(dec("110")) {
		b.fail("the new position has the stop %+v", s)
	}
}

func TestReverseStopsAfterACloseThatDidNotWork(t *testing.T) {
	tests := []struct {
		name string
		fate fate
	}{
		{"nothing to close", fate{}},
		{"rejected", fate{reject: true}},
		{"unknown", fate{unknown: true}},
		{"slow", fate{fillsAt: 3500 * time.Millisecond, stuck: true}},
		{"not sent", fate{notSent: true}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			b := newBench(t)
			b.open()
			if test.name == "nothing to close" {
				b.server.account().cached, b.server.account().cacheAt = nil, b.now
			}
			b.next(test.fate)
			b.reverse(call)
			b.wait(12)
			for _, r := range b.server.requests {
				if strings.HasPrefix(r, "reentry") {
					b.fail("it was reversed all the same: %q", b.server.requests)
				}
			}
			b.wantMessage("not reversed")
			b.wantHeld(call, 0)
		})
	}
}

func TestReverseIsRefusedWhileScalpingIsOff(t *testing.T) {
	b := newBench(t)
	b.open()
	b.send(TurnOff{Reason: OffByTrader})
	b.reverse(call)
	b.wait(2)
	b.wantSent("entry BUY 65")
	b.wantMessage("scalping is off")
}

func TestReverseIsRefusedWhenTheEntryCouldNotFollow(t *testing.T) {
	for name, test := range map[string]struct {
		cause func(b *bench)
		want  string
	}{
		"no live price": {func(b *bench) {
			b.server.silent[call], b.server.noQuotes = true, true
			b.wait(6)
		}, "there is no live price for it"},
		"nothing can be saved": {func(b *bench) {
			b.disk.broken = store.ErrReadOnly
			b.send(ChangeLots{By: 1})
			b.step(func() { b.core.save(trade.ModeLive) })
			b.wait(0.5)
		}, "the saved state cannot be read or written"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.open()
			test.cause(b)
			b.reverse(call)
			b.wait(3)
			b.wantSent("entry BUY 65")
			b.wantMessage(test.want)
		})
	}
}

func TestReverseOfAPositionFromElsewhereIsRefused(t *testing.T) {
	b := newBench(t)
	b.server.elsewhere(call, 65)
	b.wait(3)
	b.turnOn()
	b.reverse(call)
	b.wait(3)
	b.wantSent()
	b.wantMessage("opened elsewhere")
}

// Turning scalping off gives up the entry of a reverse, also when scalping is
// turned on again before the close has filled.
func TestReverseEndsWhenScalpingIsTurnedOff(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{fillsAt: 2 * time.Second})
	b.reverse(call)
	b.wait(0.5)
	b.send(TurnOff{Reason: OffByTrader})
	b.turnOn()
	b.wait(5)
	b.wantSent("entry BUY 65", "reverse CLOSE")
	b.wantHeld(call, 0)
}

func TestReentryIsNeverSentAgain(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{}, fate{unknown: true, notPlaced: true})
	b.reverse(call)
	b.wait(40)
	b.wantSent("entry BUY 65", "reverse CLOSE", "reentry SELL 65")
	b.wantHeld(call, 0)
}

func TestCloseAllClosesWhatWasOpenedHere(t *testing.T) {
	b := newBench(t)
	b.server.elsewhere(put, -65)
	b.server.elsewhere(stock, 10)
	b.open()
	b.press(put, trade.Sell)
	b.wait(3)
	b.send(CloseAll{PressedAt: b.now})
	b.wait(4)
	b.wantHeld(call, 0)
	b.wantHeld(put, 0) // what was opened elsewhere in the same contract goes with it
	b.wantHeld(stock, 10)
}

func TestCancelAllDropsWaitingPresses(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{reply: 500 * time.Millisecond, fillsAt: 5 * time.Second})
	b.buy()
	b.wait(0.1)
	b.buy()
	b.send(CancelAll{PressedAt: b.now})
	b.wait(2)
	b.wantSent("entry BUY 65")
	b.wantMessage("1 waiting press dropped")
}

func TestCancelAllCancelsOurOrdersOneByOne(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	theirs := &simOrder{Order: trade.Order{ID: "theirs", Ref: call, Side: trade.Buy, Quantity: dec("65"), Status: trade.OrderOpen}}
	b.server.account().orders = append(b.server.account().orders, theirs)
	b.next(resting(), resting())
	b.buy()
	b.press(put, trade.Buy)
	b.wait(0.5)
	b.send(CancelAll{PressedAt: b.now})
	b.wait(3)
	if b.server.cancels != 2 || theirs.Status != trade.OrderOpen {
		b.fail("%d cancels, theirs is %v", b.server.cancels, theirs.Status)
	}
	for _, o := range b.snapshot().Orders {
		if o.State != OrderCancelled {
			b.fail("an order is still %q", o.State)
		}
	}
	b.wantHeld(call, 0)
	b.wantNoAlarm()
}

// A broker can say that a cancellation is pending. The order is still open then, and
// what it fills gets its stop.
func TestOrderWithAPendingCancellationCanStillFill(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{fillsAt: 4 * time.Second, stuck: true})
	b.buy()
	b.wait(0.5)
	b.send(CancelAll{PressedAt: b.now})
	b.wait(0.5)
	o := b.server.account().orders[0]
	o.Status = trade.ParseOrderStatus("cancel pending")
	b.server.push(o)
	b.wait(1)
	if got := b.snapshot().Orders[0].State; b.server.cancels == 0 || got != OrderWorking {
		b.fail("after %d cancels the order is %q", b.server.cancels, got)
	}
	b.wait(5)
	if got := b.snapshot().Orders[0].State; got != OrderFilled {
		b.fail("the order is %q", got)
	}
	b.wantHeld(call, 65)
	b.wantStop(call, StopWorking, "90")
}

func TestPositionFromElsewhereAsksBeforeItIsClosed(t *testing.T) {
	b := newBench(t)
	b.server.elsewhere(call, 130)
	b.wait(4)
	p, ok := b.snapshot().Position(b.key(call))
	if !ok || !p.Here.IsZero() || !p.Quantity.Equal(dec("130")) || p.Stop.State != StopNone {
		b.fail("the position is %+v", p)
	}
	b.close(call)
	b.wait(2)
	b.wantSent()
	b.answer(AskCloseElsewhere, AnswerNo)
	b.wait(1)
	b.wantSent()
	b.close(call)
	b.answer(AskCloseElsewhere, AnswerYes)
	b.wait(3)
	b.wantSent("close CLOSE")
	b.wantHeld(call, 0)
}

func TestStopCoversWhatWasOpenedElsewhereAndSaysSo(t *testing.T) {
	b := newBench(t)
	b.server.elsewhere(call, 130)
	b.wait(4)
	b.open2(195)
	b.wantMessage("also holds 130 from elsewhere")
	b.price(call, "89")
	b.wait(4)
	b.wantHeld(call, 0)
}

// open2 adds one lot to what is there and checks the size.
func (b *bench) open2(want float64) {
	b.t.Helper()
	b.turnOn()
	b.buy()
	b.wait(3)
	b.wantHeld(call, want)
	if s := b.stop(call); s.State != StopWorking {
		b.fail("the stop is %+v", s)
	}
}

// ---------------------------------------------------------------------------
// Coins bought outright
// ---------------------------------------------------------------------------

// buyCoins buys three steps of a coin in a wallet that already holds some.
func buyCoins(t *testing.T, wallet string) *bench {
	b := newBench(t, withStart(Start{Symbol: "BTCINR", Exchange: "CRYPTO", Lots: 3}), with(func(b *bench) {
		b.server.wallet[coin] = dec(wallet)
	}))
	b.turnOn()
	b.press(coin, trade.Buy)
	b.wait(3)
	b.wantSent("entry BUY 0.0003")
	return b
}

func TestWalletBalanceIsNotAPosition(t *testing.T) {
	b := newBench(t, withStart(Start{Symbol: "BTCINR", Exchange: "CRYPTO"}), with(func(b *bench) {
		b.server.wallet[coin] = dec("2")
	}))
	b.wait(3)
	if n := len(b.snapshot().Positions); n != 0 {
		b.fail("the wallet is listed as a position: %+v", b.snapshot().Positions)
	}
	b.close(coin)
	b.wait(2)
	b.wantSent()
}

func TestCoinSellsWhatWasBoughtHere(t *testing.T) {
	b := buyCoins(t, "2")
	p, ok := b.snapshot().Position(b.key(coin))
	if !ok || !p.Quantity.Equal(dec("0.0003")) {
		b.fail("the position is %+v", p)
	}
	b.close(coin)
	b.wait(4)
	b.wantSent("entry BUY 0.0003", "close SELL 0.0003")
	b.wantHeld(coin, 0)
	b.wantNoAlarm()
}

func TestCoinNeverSellsMoreThanTheWalletShows(t *testing.T) {
	b := buyCoins(t, "0")
	b.server.wallet[coin] = dec("-0.00005") // the fee was taken out of the coins
	b.wait(4)
	b.close(coin)
	b.wait(4)
	b.wantSent("entry BUY 0.0003", "close SELL 0.0002")
}

func TestCoinCannotBeReversedOrSoldShort(t *testing.T) {
	b := buyCoins(t, "0")
	b.send(ReversePosition{Key: b.key(coin), PressedAt: b.now})
	b.wait(1)
	b.wantMessage("cannot be reversed")
	b.close(coin)
	b.wait(4)
	b.press(coin, trade.Sell)
	b.wait(1)
	b.wantSent("entry BUY 0.0003", "close SELL 0.0003")
	b.wantMessage("nothing was bought here")
}

func TestUnknownCoinSaleIsNeverSentAgain(t *testing.T) {
	b := buyCoins(t, "0")
	b.next(fate{unknown: true, notPlaced: true})
	b.close(coin)
	b.wait(60)
	b.close(coin)
	b.wait(10)
	b.wantSent("entry BUY 0.0003", "close SELL 0.0003")
	b.wantAlarm(AlarmExitUnknown)
}

func TestCoinStopSellsTheCoins(t *testing.T) {
	b := newBench(t, withStart(Start{Symbol: "BTCINR", Exchange: "CRYPTO", Lots: 4, Protection: ptr(protection("5%", "", ""))}))
	b.turnOn()
	b.press(coin, trade.Buy)
	b.wait(3)
	b.half(coin)
	b.wait(3)
	b.price(coin, "4700000")
	b.wait(4)
	b.wantSent("entry BUY 0.0004", "half SELL 0.0002", "stop SELL 0.0002")
	b.wantHeld(coin, 0)
}

func ptr[T any](value T) *T { return &value }

func TestStopComesBackWithThePosition(t *testing.T) {
	b := newBench(t)
	b.open()
	b.server.elsewhere(call, -65) // for a moment the server answers with an old book
	b.wait(4)
	if a := b.contract(call); a.stop != nil {
		b.fail("the stop is still there")
	}
	b.server.elsewhere(call, 65)
	b.wait(3)
	b.wantStop(call, StopWorking, "90")
	b.wantMessage("its stop is back")
	b.price(call, "89")
	b.wait(3)
	b.wantHeld(call, 0)
}

func TestCloseIsKnownWhileAnEntryHangs(t *testing.T) {
	// The server holds an entry for a long time. Meanwhile the position is closed,
	// and the book shows it: nothing is late, and the entry is still followed.
	b := newBench(t)
	b.open()
	b.wait(2)
	b.next(fate{uplink: 20 * time.Second})
	b.buy()
	b.close(call)
	b.wait(8)
	b.wantHeld(call, 0)
	if b.hasAlarm(AlarmPositionLate) {
		b.fail("the book is not late")
	}
	b.close(call) // must not forget the entry
	b.wait(20)
	b.wantHeld(call, 0)
	b.wantNothingBroken()
}

func TestRefusedCloseCanBeForgotten(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{queued: true})
	b.price(call, "85")
	b.wait(2)
	b.wantAlarm(AlarmExitQueued)
	b.answer(AskEndWait, AnswerYes) // it was refused in OpenAlgo
	b.wait(2)
	if b.hasAlarm(AlarmExitQueued) {
		b.fail("the alarm is still up")
	}
	b.wantAlarm(AlarmPastStop) // the stop asks, it does not send another by itself
	b.wantSent("entry BUY 65", "stop CLOSE")
	b.answer(AskPastStop, AnswerClose)
	b.wait(4)
	b.wantHeld(call, 0)
}

// A close was lost together with the program. Nothing shows it, and the position
// is still what it was, so it is sent again like any other lost close.
func TestCloseLostInACrashCanBeSentAgain(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{unknown: true, notPlaced: true})
	b.close(call)
	b.wait(0.1)
	b.kill()
	b.wait(3)
	b.boot()
	b.wait(1)
	b.close(call)
	b.wait(30)
	b.wantSent("entry BUY 65", "close CLOSE") // the server may still be working on it
	b.wait(10)
	b.wantSent("entry BUY 65", "close CLOSE", "close CLOSE")
	b.wantHeld(call, 0)
	b.wantNoAlarm()
}

// The same for the stop, which fires by itself when the price gets there after
// the start.
func TestStopFiresAfterACloseWasLostInACrash(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{unknown: true, notPlaced: true})
	b.close(call)
	b.wait(0.1)
	b.kill()
	b.wait(3)
	b.boot()
	b.wait(3)
	b.price(call, "85")
	b.wait(5)
	b.wantAlarm(AlarmExitUnknown)
	b.wait(35)
	b.wantHeld(call, 0)
	b.wantNoAlarm()
}

// Pressing x again does not wait for the search, as in a session that did not
// crash.
func TestPressAgainAfterACloseWasLostInACrash(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{unknown: true, notPlaced: true})
	b.close(call)
	b.wait(0.1)
	b.kill()
	b.wait(3)
	b.boot()
	b.wait(1.5)
	b.close(call)
	b.wait(0.2)
	b.close(call)
	b.wait(2.5)
	b.wantHeld(call, 0)
}

// An entry with an unknown outcome was lost in a crash. After the orders were
// read a few times the position can be closed, and what the entry may still open
// is closed as well.
func TestCloseWhileAnEntryOfTheLastSessionIsLookedFor(t *testing.T) {
	for name, f := range map[string]fate{
		"it never comes": {unknown: true, notPlaced: true},
		"it comes later": {unknown: true, placeAfter: 20 * time.Second, noPush: true},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.open()
			b.next(f)
			b.buy()
			b.wait(0.1)
			b.kill()
			b.wait(2)
			b.boot()
			b.wait(1)
			b.close(call)
			b.wait(8)
			b.wantHeld(call, 0)
			b.wait(150)
			b.wantHeld(call, 0)
			b.wantNoAlarm()
		})
	}
}

// After a start the server does not list the position yet, and a close that has filled
// is not in the first book that does. That old book is no reason to close again, which
// would open a position the other way.
func TestFirstBookIsFromBeforeTheClose(t *testing.T) {
	b := newBench(t)
	b.open()
	b.kill()
	b.server.emptyBook = true
	b.boot()
	b.wait(4)
	b.next(fate{unknown: true, noPush: true}) // finds nothing to close
	b.next(fate{bookLag: 2600 * time.Millisecond, noPush: true})
	b.close(call)
	b.wait(2)
	b.server.emptyBook = false
	b.wait(20)
	b.wantHeld(call, 0)
	b.wantNothingBroken()
}

// One order book shows a sale and the purchases it sold, all lost from sight. What was
// sold must not be explained by purchases that the same book lists: they would count
// twice, and a coin that is gone would be shown, with a stop.
func TestSaleAndPurchasesInOneBook(t *testing.T) {
	b := newBench(t, withStart(Start{Symbol: "BTCINR", Exchange: "CRYPTO", Lots: 2}))
	b.turnOn()
	b.next(fate{parts: []float64{0.5}, stuck: true, noPush: true}) // the rest stays open
	b.press(coin, trade.Buy)
	b.wait(0.5)
	b.press(coin, trade.Buy)
	b.wait(0.5)
	b.next(fate{unknown: true, reply: 35 * time.Second, noPush: true})
	b.close(coin)
	b.wait(4)
	held := b.server.account().held(coin)
	b.kill()
	state, _ := b.disk.Load(trade.ModeLive)
	for i := range state.Orders {
		state.Orders[i].OrderID = "" // it ended before the answers were saved
	}
	slices.SortFunc(state.Orders, func(x, y store.Order) int { // the sale first
		return cmp.Or(cmp.Compare(y.Side, x.Side), x.SentAt.Compare(y.SentAt))
	})
	_ = b.disk.Save(state)
	b.boot()
	b.wait(15)
	b.wantMine(coin, held.InexactFloat64())
}

// A close that only the position book explained still waits for its id when the next
// close of the contract appears in the order book. That one is still open, so it is not
// the first: taken for it, it would be looked for in vain and sent again, and the two
// together would open a position.
func TestOpenCloseIsNotTakenForTheOneBefore(t *testing.T) {
	b := newBench(t)
	b.open()
	b.server.noOrders = true // so that the first close is not given up as nameless
	b.next(fate{unknown: true, unlisted: true, noPush: true})
	b.close(call)
	b.wait(4)
	b.wantHeld(call, 0)
	b.press(call, trade.Buy)
	b.wait(3)
	b.wantHeld(call, 65)
	b.server.noOrders = false
	b.next(fate{unknown: true, placeAfter: time.Second, fillsAt: 9 * time.Second, noPush: true})
	b.close(call)
	b.wait(25)
	b.wantHeld(call, 0)
	b.wantNothingBroken()
}

// An entry that the trader calls never placed was placed, and so was the one before it.
// The close then finds nothing left to close and leaves a position the other way. No stop
// belongs to it, so the trader has to be told.
func TestCloseThatOpenedAPositionRaisesAnAlarm(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{unknown: true, placeAfter: 12 * time.Second, noPush: true})
	b.press(call, trade.Sell)
	b.giveUp()
	b.next(fate{unknown: true, unlisted: true, noPush: true})
	b.press(call, trade.Buy)
	b.wait(2)
	b.next(fate{junkID: "0", noPush: true})
	b.close(call)
	b.wait(12)
	b.kill()
	b.boot()
	b.until("the question to end the wait", func() bool { _, asked := b.question(AskEndWait); return asked })
	b.answer(AskEndWait, AnswerYes)
	b.wait(330)
	b.wantHeld(call, -65)
	a := b.contract(call)
	if a.stop != nil {
		b.fail("there is a stop: %+v", a.stop)
	}
	b.wantAlarm(AlarmNoStop)
}

func TestSaleOfAPartIsNotUndoneByTheEndOfItsEntry(t *testing.T) {
	// Half of a buy has filled when the coins are sold. That the rest of the buy was
	// cancelled is known only after the sale, and brings no coins that were not in it.
	b := newBench(t, withStart(Start{Symbol: "BTCINR", Exchange: "CRYPTO", Lots: 6}))
	b.turnOn()
	b.next(fate{parts: []float64{0.5}, ending: time.Second})
	b.press(coin, trade.Buy)
	b.wait(3)
	b.server.wallet[coin] = dec("-0.00005") // the fee was taken out of the coins
	b.wait(4)
	b.close(coin)
	b.wait(30)
	b.wantSent("entry BUY 0.0006", "close SELL 0.0002")
	b.wantNoAlarm()
	b.wantMessage("too little to sell")
	if p, ok := b.snapshot().Position(b.key(coin)); ok && !p.Quantity.IsZero() {
		b.fail("the position is %+v", p)
	}
}

func TestCoinsThatComeAfterASaleAreSoldToo(t *testing.T) {
	// The cancel of the buy is slow, and more of it fills after the first sale.
	b := newBench(t, withStart(Start{Symbol: "BTCINR", Exchange: "CRYPTO", Lots: 6}))
	b.turnOn()
	b.next(fate{parts: []float64{0.5, 0.5}, fillsAt: 3 * time.Second, ending: 5 * time.Second})
	b.press(coin, trade.Buy)
	b.wait(4)
	b.close(coin)
	b.wait(30)
	b.wantSent("entry BUY 0.0006", "close SELL 0.0003", "close SELL 0.0003")
	b.wantHeld(coin, 0)
	b.wantNoAlarm()
}

func TestCoinsThatComeDuringASaleAreSoldToo(t *testing.T) {
	// The rest of the buy fills while the first part is being sold, and the wallet shows
	// it late. What is left is not too little to sell.
	b := newBench(t, withStart(Start{Symbol: "BTCINR", Exchange: "CRYPTO", Lots: 6}))
	b.turnOn()
	slow := 1500 * time.Millisecond
	b.next(fate{parts: []float64{0.5, 0.5}, fillsAt: slow, ending: slow}, fate{fillsAt: slow})
	b.press(coin, trade.Buy)
	b.wait(2)
	b.close(coin)
	b.wait(1)
	b.server.wallet[coin] = dec("-0.0003")
	b.wait(1.5)
	b.wantNoAlarm() // the wallet may be a moment behind
	b.wait(7)
	b.wantAlarm(AlarmExitFailed)
	b.server.wallet[coin] = decimal.Zero
	b.wait(30)
	b.wantSent("entry BUY 0.0006", "close SELL 0.0003", "close SELL 0.0003")
	b.wantHeld(coin, 0)
	b.wantNoAlarm()
}

func TestRefusedSecondSaleIsNotTheEndOfAClose(t *testing.T) {
	// The first sale has filled, the second is refused, and then the wallet is late.
	b := newBench(t, withStart(Start{Symbol: "BTCINR", Exchange: "CRYPTO", Lots: 6}))
	b.turnOn()
	b.next(fate{parts: []float64{0.5, 0.5}, fillsAt: 3 * time.Second, ending: 5 * time.Second}, fate{}, fate{reject: true})
	b.press(coin, trade.Buy)
	b.wait(4)
	b.close(coin)
	b.until("the second sale", func() bool { return len(b.server.requests) == 3 })
	b.server.wallet[coin] = dec("-0.0003")
	b.wait(8)
	b.wantAlarm(AlarmExitFailed)
	b.server.wallet[coin] = decimal.Zero
	b.wait(30)
	b.wantHeld(coin, 0)
	b.wantNoAlarm()
}

func TestRefusedSaleOfTheRestEndsAClose(t *testing.T) {
	// The fee was taken out of the coins. The wallet still shows the first sale's coins,
	// so the rest is offered too, and refused.
	b := buyCoins(t, "0")
	b.next(fate{}, fate{reject: true})
	b.server.wallet[coin] = dec("-0.00005")
	b.wait(4)
	b.close(coin)
	b.until("the first sale", func() bool { return b.server.account().held(coin).Equal(dec("0.0001")) })
	b.server.wallet[coin] = decimal.Zero
	b.until("the second sale", func() bool { return len(b.server.requests) == 3 })
	b.server.wallet[coin] = dec("-0.00005")
	b.wait(8)
	b.wantMessage("too little to sell")
	b.wantNoAlarm()
}
