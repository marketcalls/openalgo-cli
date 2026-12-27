package engine

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// Orders that can be taken for one another, position books that can be read in
// two ways, and entries that turn up where nobody expected them. Most of these
// were found by TestRandomSessions first.

// wantMine checks what the program believes to have opened itself.
func (b *bench) wantMine(ref market.Ref, quantity float64) *contract {
	b.t.Helper()
	b.wantHeld(ref, quantity)
	a := b.contract(ref)
	want := decimal.NewFromFloat(quantity)
	if a == nil && want.IsZero() {
		return a
	}
	if a == nil || !a.here.Equal(want) || !a.held().Equal(want) {
		b.fail("the program believes to hold %+v, want %v", a, quantity)
	}
	return a
}

// giveUp ends the wait for an order with an unknown outcome.
func (b *bench) giveUp() {
	b.t.Helper()
	b.until("the question to end the wait", func() bool { _, asked := b.question(AskEndWait); return asked })
	b.answer(AskEndWait, AnswerYes)
	b.wait(0.1)
	if len(b.core.ghosts) != 1 {
		b.fail("the order was not given up")
	}
}

func TestReplyAfterTheOrderBookChangesNothing(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{reply: 6 * time.Second, noPush: true})
	b.buy()
	b.wait(4.5)
	if o := b.lastOrder(); o.State != OrderFilled || o.OrderID == "" {
		b.fail("the order was not found while its request was open: %+v", o)
	}
	b.wait(5)
	b.wantMine(call, 65)
	b.wantStop(call, StopWorking, "90")
	b.wantNoAlarm()
}

// The first order is given up and placed late. The second hangs, so the row of
// the first is taken for it, until the reply brings another id.
func TestLateReplyWithAnotherIDSortsOutTwoEqualOrders(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{unknown: true, placeAfter: 9 * time.Second, noPush: true}, fate{uplink: 8 * time.Second, noPush: true})
	b.buy()
	b.wait(5)
	b.giveUp()
	b.buy()
	b.until("the reply to the second", func() bool { return b.core.history[1].phase != phaseSending && b.server.orderCount == 2 })
	b.wait(0.1)
	for _, id := range []string{"live1", "live2"} {
		if b.core.byID[orderKey{trade.ModeLive, id}] == nil {
			b.fail("nobody knows order %s", id)
		}
	}
	if len(b.core.ghosts) != 0 {
		b.fail("an order is still given up")
	}
	b.wait(10)
	b.wantMine(call, 130)
	b.wantStop(call, StopWorking, "90")
}

func TestOrderThatWasGivenUpDoesNotTakeTheRowOfANewOne(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{unknown: true, notPlaced: true}, fate{reply: 2900 * time.Millisecond, noPush: true})
	b.buy()
	b.wait(5)
	b.giveUp()
	read := b.core.ordersReadAt
	b.until("the order book to be read again", func() bool { return b.core.ordersReadAt.After(read) })
	b.wait(3)
	b.buy() // the next read, in two seconds, comes before the reply
	b.wait(2.5)
	if len(b.core.ghosts) != 1 {
		b.fail("the first order was found, although it was never placed")
	}
	b.wait(10)
	b.wantMine(call, 65)
}

func TestOrdersOfTheLastSessionAreNotTakenForOneThatWasGivenUp(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{unknown: true, notPlaced: true})
	b.buy()
	b.wait(5)
	b.giveUp()
	b.buy()
	b.wait(3)
	b.kill()
	b.boot()
	b.wait(20)
	b.wantMine(call, 65)
	if len(b.core.ghosts) != 1 {
		b.fail("the first order was found, although it was never placed")
	}
}

// ---------------------------------------------------------------------------
// The other mode
// ---------------------------------------------------------------------------

// bothModesRead starts with both order books read, so that a new row in either
// can be recognized.
func bothModesRead(t *testing.T) *bench {
	b := newBench(t)
	b.server.mode = trade.ModeSandbox
	b.wait(20)
	b.server.mode = trade.ModeLive
	b.wait(20)
	b.turnOn()
	return b
}

func TestUnknownEntryIsAlsoLookedForInTheOtherMode(t *testing.T) {
	for name, f := range map[string]fate{
		"in the order book":         {unknown: true, wrongMode: true, noPush: true},
		"only in the position book": {unknown: true, wrongMode: true, noPush: true, unlisted: true},
	} {
		t.Run(name, func(t *testing.T) {
			b := bothModesRead(t)
			b.next(f)
			b.buy()
			b.wait(0.1)
			b.server.mode = trade.ModeSandbox
			b.wait(3)
			b.wantAlarm(AlarmWrongMode)
			if s := b.stop(call); s.State != StopProvisional && s.State != StopWorking {
				b.fail("the position has no stop: %+v", s)
			}
			b.wait(10)
			b.wantStop(call, StopWorking, "90")
			b.price(call, "85")
			b.wait(5)
			b.wantHeld(call, 0)
		})
	}
}

// The orders of the other mode had never been read, so an old row there looks just
// like the entry. The position tells.
func TestUnknownEntryInAModeThatWasNeverRead(t *testing.T) {
	for name, f := range map[string]fate{
		"at once":                      {wrongMode: true},
		"the server holds the request": {uplink: 40 * time.Second},
		"the book is late":             {wrongMode: true, bookLag: 25 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			sandbox := b.server.accounts[trade.ModeSandbox]
			sandbox.orders = append(sandbox.orders, &simOrder{mode: trade.ModeSandbox, meant: trade.ModeSandbox, Order: trade.Order{
				ID: "old", Ref: call, Product: market.ProductNRML, Side: trade.Buy, Quantity: dec("65"), Status: trade.OrderCancelled,
			}})
			b.turnOn()
			f.unknown, f.noPush = true, true
			b.next(f)
			b.buy()
			b.wait(0.1)
			b.server.mode = trade.ModeSandbox
			b.wait((f.uplink + f.bookLag).Seconds() + 8)
			b.wantMine(call, 65)
			b.wantStop(call, StopWorking, "90")
			b.price(call, "89")
			b.wait(5)
			b.wantHeld(call, 0)
		})
	}
}

// Half of a position that reaches the account of the other mode opens one there.
func TestHalfThatReachedTheOtherModeGetsAStop(t *testing.T) {
	b := bothModesRead(t)
	b.lots(2)
	b.buy()
	b.wait(3)
	b.next(fate{unknown: true, wrongMode: true, noPush: true})
	b.half(call)
	b.until("the half to be sent", func() bool { return len(b.server.requests) == 2 })
	b.server.mode = trade.ModeSandbox
	b.wait(8)
	b.wantAlarm(AlarmWrongMode)
	b.wantHeld(call, -65)
	b.wantStop(call, StopWorking, "110")
	b.price(call, "115")
	b.wait(5)
	b.wantHeld(call, 0)
}

// A close was given up, and its row can also be that of an order meant for the
// other mode. That order must not leave its own mode for it: it opens a position
// there later.
func TestStrayDoesNotTakeTheRowOfACloseThatWasGivenUp(t *testing.T) {
	b := bothModesRead(t)
	b.next(fate{unknown: true, placeAfter: 60 * time.Second, noPush: true})
	b.sell()
	b.wait(0.1)
	b.server.mode = trade.ModeSandbox
	b.wait(8)
	b.turnOn()
	b.buy()
	b.wait(3)
	b.next(fate{unknown: true, noPush: true}, fate{unknown: true, notPlaced: true})
	b.close(call)
	b.until("the close has filled", func() bool { return b.server.account().held(call).IsZero() })
	b.server.elsewhere(call, 65) // so nothing seems to have changed
	b.wait(4)
	b.close(call)
	b.wait(10)
	b.wantNoMessage("placed in sandbox mode")
	b.server.mode = trade.ModeLive
	b.wait(60)
	b.wantHeld(call, -65)
	b.wantStop(call, StopWorking, "110")
}

// The same when only the position shows that the close has worked.
func TestStrayIsNotTakenForACloseThatWasGivenUp(t *testing.T) {
	b := bothModesRead(t)
	b.next(fate{unknown: true, placeAfter: 60 * time.Second, noPush: true})
	b.sell()
	b.wait(0.1)
	b.server.mode = trade.ModeSandbox
	b.wait(8)
	b.turnOn()
	b.buy()
	b.wait(3)
	b.next(fate{unknown: true, noPush: true, unlisted: true, bookLag: 12 * time.Second})
	b.close(call)
	b.wait(4)
	account := b.server.account()
	account.cached, account.cacheAt = nil, b.now.Add(20*time.Second) // so the next close finds nothing
	b.close(call)
	b.wait(15)
	b.wantMine(call, 0)
	b.wantNoMessage("placed in sandbox mode")
	b.server.mode = trade.ModeLive
	b.wait(50)
	b.wantHeld(call, -65)
	b.wantStop(call, StopWorking, "110")
}

func TestUnknownEntryThatClosedAPositionOfTheOtherMode(t *testing.T) {
	for name, noRows := range map[string]bool{"shown as flat": false, "not reported any more": true} {
		t.Run(name, func(t *testing.T) { closedByAStray(t, noRows) })
	}
}

func closedByAStray(t *testing.T, noRows bool) {
	b := bothModesRead(t)
	b.server.noFlatRows = noRows
	b.server.mode = trade.ModeSandbox
	b.wait(20)
	b.turnOn()
	b.buy()
	b.wait(3)
	b.server.mode = trade.ModeLive
	b.wait(20)
	b.turnOn()
	b.next(fate{unknown: true, wrongMode: true, noPush: true})
	b.sell()
	b.wait(0.1)
	b.server.mode = trade.ModeSandbox
	b.wait(8)
	if noRows {
		// None of our closes has completed, so a missing row proves nothing.
		if a := b.contract(call); a.stop == nil {
			b.fail("the stop was dropped without asking")
		}
		b.wait(5)
		b.wantAlarm(AlarmNotReported)
		b.answer(AskNotReported, AnswerYes)
		b.wait(1)
	}
	b.wantMine(call, 0)
	if a := b.contract(call); a != nil && a.stop != nil {
		b.fail("a stop is left without a position: %+v", a.stop)
	}
}

// A close with an unknown outcome reached the other mode, and closed the position
// there. That book is late, so a close sent at once would open a new position.
func TestCloseWaitsAfterACloseOfTheOtherMode(t *testing.T) {
	b := newBench(t, withMode(trade.ModeSandbox))
	b.open()
	b.server.mode = trade.ModeLive
	b.wait(20)
	b.open()
	b.next(fate{unknown: true, wrongMode: true, noPush: true, bookLag: 3 * time.Second})
	b.close(call)
	b.wait(0.1)
	b.server.mode = trade.ModeSandbox
	b.until("the mode to change", func() bool { return b.core.mode == trade.ModeSandbox })
	b.close(call)
	b.wait(10)
	b.wantHeldIn(trade.ModeSandbox, call, 0)
	b.wantNothingBroken()
	b.server.mode = trade.ModeLive
	b.wait(10)
	b.wantHeld(call, 0) // it goes on closing here
}

// A single reply from the other mode turns scalping off at once and stops
// everything until a newer answer confirms the mode.
func TestSuspicionOfAnotherModeStopsEverything(t *testing.T) {
	b := newBench(t)
	b.open()
	b.step(func() {
		b.core.askMode() // this request is older than the suspicion
		b.now = b.now.Add(time.Millisecond)
		b.core.now = b.now
		b.core.suspectMode(trade.ModeSandbox)
	})
	b.wantOff(OffModeChanged)
	b.step(func() { b.core.gotMode(trade.ModeLive, nil) })
	if !b.core.suspect {
		b.fail("an old answer was believed")
	}
	b.wait(2)
	if b.core.suspect {
		b.fail("the new answer was not believed")
	}
	b.price(call, "89")
	b.wait(4)
	b.wantHeld(call, 0)
}

func TestStopWorksAgainWhenTheModeComesBack(t *testing.T) {
	b := newBench(t)
	b.open()
	b.server.mode = trade.ModeSandbox
	b.wait(20)
	b.price(call, "85") // passes the stop while it is frozen
	b.wait(3)
	b.wantHeldIn(trade.ModeLive, call, 65)
	b.price(call, "95")
	b.server.mode = trade.ModeLive
	b.wait(5)
	b.wantStop(call, StopWorking, "90")
	b.price(call, "89")
	b.wait(5)
	b.wantHeld(call, 0)
}

func (b *bench) wantHeldIn(mode trade.Mode, ref market.Ref, quantity float64) {
	b.t.Helper()
	if held := b.server.accounts[mode].held(ref); !held.Equal(decimal.NewFromFloat(quantity)) {
		b.fail("the %s account holds %s, want %v", mode, held, quantity)
	}
}

// ---------------------------------------------------------------------------
// Orders only the position shows
// ---------------------------------------------------------------------------

func TestOrderFoundInThePositionGetsItsIDLater(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{unknown: true, noPush: true, unlisted: true})
	b.buy()
	b.wait(12)
	b.wantMine(call, 65)
	b.server.account().orders[0].fate.unlisted = false
	b.buy()
	b.wait(35) // the order book is read again
	b.wantMine(call, 130)
	if o := b.core.byID[orderKey{trade.ModeLive, "live1"}]; o == nil || o != b.core.history[0] {
		b.fail("order live1 belongs to %+v", o)
	}
}

// A close is sent again after five seconds without a sign of it, and then the
// first one works after all. Its row must not be counted a second time.
func TestCloseThatWorkedLateIsNotCountedTwice(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(
		fate{unknown: true, placeAfter: 7 * time.Second, noPush: true},
		fate{unknown: true, notPlaced: true},
	)
	b.close(call)
	b.wait(20)
	b.wantMine(call, 0)
	b.wantNoAlarm()
	b.buy()
	b.wait(20)
	b.wantMine(call, 65)
	b.wantStop(call, StopWorking, "90")
}

// A close with an unknown outcome and an entry that strayed here fill at the same
// moment. The book shows the first and not yet the second, so the close seems to
// have done nothing. What appears later is still ours.
func TestTwoOrdersThatExplainTheSameChange(t *testing.T) {
	b := bothModesRead(t)
	b.sell()
	b.wait(3)
	b.server.mode = trade.ModeSandbox
	b.wait(20)
	b.turnOn()
	b.next(fate{uplink: 6 * time.Second, noPush: true, bookLag: 8 * time.Second})
	b.buy()
	b.server.mode = trade.ModeLive
	b.wait(5)
	b.server.noOrders = true
	b.next(fate{unknown: true, noPush: true, fillsAt: 700 * time.Millisecond})
	b.close(call)
	b.wait(6)
	if a := b.contract(call); a != nil && a.exposed() {
		b.fail("the position is %+v", a)
	}
	b.wait(8)
	b.wantMine(call, 65)
	b.wantStop(call, StopWorking, "90")
}

// The first close is given up. The second is answered with an id that means
// nothing, and only the position shows that it worked. Its row in the order book
// is not that of the first.
func TestCloseWithAJunkIDIsNotTakenForAnEarlierOne(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{unknown: true, notPlaced: true}, fate{junkID: "0", noPush: true})
	b.close(call)
	b.until("the second close", func() bool { return b.closesSent() == 2 })
	b.server.noOrders = true // so that only the position shows it
	b.wait(14)
	b.wantMine(call, 0)
	b.server.noOrders = false
	b.next(fate{unknown: true, noPush: true, bookLag: 3 * time.Second})
	b.buy()
	b.wait(10)
	b.wantMine(call, 65)
	b.wantStop(call, StopWorking, "90")
}

// A cancelled order that does not say what it filled has filled in part, and the
// position book shows that late.
func TestCancelledOrderIsJudgedByItsTrades(t *testing.T) {
	b := newBench(t, withStart(Start{Symbol: "NIFTY", Exchange: "NFO", Lots: 2, Protection: ptr(protection("10", "", ""))}))
	b.turnOn()
	b.next(fate{parts: []float64{0.5}, noFilled: true, noPrice: true, bookLag: 6 * time.Second})
	b.buy()
	b.wait(0.5)
	o := b.server.account().orders[0]
	o.Status = trade.OrderCancelled
	b.server.push(o)
	b.wait(1.5)
	o.fate.noPrice = false // now the trade book lists it
	b.wait(3)
	b.wantMine(call, 65)
	b.wantStop(call, StopWorking, "90")
	b.wait(10)
	b.wantMine(call, 65)
}

// The position is known to be there: its row was there before with quantity 0,
// and still shows that. The book is late, and the position is not closed.
func TestFlatBookAfterAnEntryIsLateAndNotTheTruth(t *testing.T) {
	for name, restart := range map[string]bool{"at work": false, "after a restart": true} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.open()
			b.close(call)
			b.wait(4)
			b.next(fate{bookLag: 5 * time.Second})
			b.buy()
			b.wait(0.5)
			if restart {
				b.kill()
				b.boot()
			}
			for range 8 {
				b.wait(0.5)
				if a := b.contract(call); a == nil || a.stop == nil || !a.held().Equal(dec("65")) {
					b.fail("the late book was believed: %+v", a)
				}
			}
			b.wait(5)
			b.wantMine(call, 65)
			b.wantStop(call, StopWorking, "90")
			b.wantNoAlarm()
		})
	}
}

// One entry has filled. Nobody says what a second one did before it was
// cancelled. The book is empty for a while, which proves nothing.
func TestEmptyBookDoesNotExplainAnOrder(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{}, fate{parts: []float64{}, noFilled: true, noPrice: true})
	b.buy()
	b.wait(0.2)
	b.buy()
	b.wait(0.2)
	o := b.server.account().orders[1]
	o.Status = trade.OrderCancelled
	b.server.push(o)
	b.wait(0.2)
	b.server.emptyBook = true
	b.wait(5)
	if a := b.contract(call); a == nil || a.stop == nil || !a.held().Equal(dec("65")) {
		b.fail("the empty book was believed: %+v", a)
	}
	b.server.emptyBook = false
	b.wait(12)
	b.wantMine(call, 65)
	b.wantStop(call, StopWorking, "90")
}

// After a close the book is empty for a moment, which looks like the end of the
// position, and then shows it again as it was before.
func TestOldBookAfterACloseIsNotANewPosition(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{bookLag: 8 * time.Second})
	b.close(call)
	b.wait(0.3)
	b.server.emptyBook = true
	b.wait(1)
	b.server.emptyBook = false
	for range 12 {
		b.wait(0.5)
		if a := b.contract(call); a != nil && a.exposed() {
			b.fail("the old book was believed: %+v", a)
		}
	}
	b.close(call)
	b.wait(10)
	b.wantMine(call, 0)
	b.wantNoAlarm()
}

// A position that somebody opens again right after a close looks like the old one.
// It is not touched while the book can still be old, but the trader is told.
func TestPositionThatLooksOldRaisesAnAlarm(t *testing.T) {
	b := newBench(t)
	b.open()
	b.server.noFlatRows = true
	b.close(call)
	b.wait(3)
	b.server.elsewhere(call, 65)
	b.wait(4)
	b.wantNoAlarm()
	b.wait(2.5)
	b.wantAlarm(AlarmPositionLate)
	b.wait(4)
	b.wantHeld(call, 65)
	b.wantAlarm(AlarmNoStop)
	b.wantSent("entry BUY 65", "close CLOSE")
}

// The same in a mode whose position had not been read before the entry landed
// there.
func TestFlatBookAfterAStrayEntryIsLate(t *testing.T) {
	b := bothModesRead(t)
	key := b.key(call)
	b.server.accounts[trade.ModeSandbox].changes = []change{{key: key, quantity: dec("65")}, {key: key, quantity: dec("-65")}}
	b.next(fate{wrongMode: true, bookLag: 6 * time.Second})
	b.buy()
	b.wait(0.1)
	b.server.mode = trade.ModeSandbox
	for range 10 {
		b.wait(0.5)
		if a := b.core.find(trade.ModeSandbox, key); a == nil || a.stop == nil {
			b.fail("the late book was believed: %+v", a)
		}
	}
	b.wait(5)
	b.wantMine(call, 65)
	b.wantStop(call, StopWorking, "90")
}

func TestChangeElsewhereWhileAnEntryIsLookedFor(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{unknown: true, notPlaced: true})
	b.buy()
	b.wait(1)
	b.server.elsewhere(call, 195)
	b.wait(5)
	if o := b.lastOrder(); o.State != OrderUnknown {
		b.fail("the change was taken for the entry: %+v", o)
	}
	a := b.contract(call)
	if !a.held().Equal(dec("260")) || !a.here.Equal(dec("65")) {
		b.fail("held %s, of which %s opened here", a.held(), a.here)
	}
	b.price(call, "85")
	b.wait(5)
	b.wantHeld(call, 0)
}

func TestAnswerThatAPositionIsClosedKeepsFollowingAnEntry(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{fillsAt: 14 * time.Second, stuck: true})
	b.buy()
	b.server.elsewhere(call, -65)
	b.server.noFlatRows = true
	b.wait(12)
	b.answer(AskNotReported, AnswerYes)
	b.wait(0.1)
	if a := b.contract(call); len(a.flying()) != 1 {
		b.fail("the entry is forgotten: %+v", a)
	}
	b.wait(8) // it could not be cancelled, and fills
	b.wantMine(call, 65)
	b.wantStop(call, StopWorking, "90")
}

// ---------------------------------------------------------------------------
// Closing
// ---------------------------------------------------------------------------

// The server decides the side of a full close. Here the position was turned
// elsewhere just before.
func TestFullCloseTakesTheSideFromTheServer(t *testing.T) {
	b := newBench(t)
	b.open()
	b.server.elsewhere(call, -130)
	b.close(call)
	b.wait(10)
	b.wantMine(call, 0)
	if o := b.lastOrder(); o.Side != trade.Buy || o.State != OrderFilled {
		b.fail("the close is %+v", o)
	}
}

// A press against a position reads it again first. When it is gone by then the
// order would open one.
func TestPressThatWasToCloseNeverOpens(t *testing.T) {
	b := newBench(t)
	b.open()
	b.server.elsewhere(call, -65)
	b.sell()
	b.wait(5)
	b.wantSent("entry BUY 65")
	b.wantHeld(call, 0)
	b.wantMessage("the position changed")
}

func TestPositionLimitCountsWhatTheServerShows(t *testing.T) {
	b := newBench(t, with(func(b *bench) { b.cfg.MaxLots = 2 }))
	b.open()
	b.server.elsewhere(call, 65)
	b.wait(3)
	b.buy()
	b.wait(3)
	b.wantSent("entry BUY 65")
	b.wantMessage("limit")
}

// The position book shows more than our orders explain, and one of them is still
// at work. The larger size counts until that is sorted out.
func TestPositionLimitCountsWhatIsNotExplainedYet(t *testing.T) {
	b := newBench(t, with(func(b *bench) { b.cfg.MaxLots = 3 }))
	b.open()
	b.next(resting())
	b.buy()
	b.wait(0.5)
	b.server.elsewhere(call, 130)
	b.until("the book to show it", func() bool { return b.contract(call).seen.Decimal.Equal(dec("195")) })
	b.buy()
	b.wait(2)
	b.wantSent("entry BUY 65", "entry BUY 65")
}

// unreadOrders starts again with a position while the order book cannot be read.
func unreadOrders(t *testing.T) *bench {
	b := newBench(t)
	b.open()
	b.kill()
	b.server.noOrders = true
	b.boot()
	b.wait(0.2)
	b.close(call)
	return b
}

func TestCloseWaitsForTheFirstOrderBook(t *testing.T) {
	b := unreadOrders(t)
	b.wait(1.5)
	if n := b.closesSent(); n != 0 {
		b.fail("the close did not wait")
	}
	b.wait(1.5)
	if n := b.closesSent(); n != 1 {
		b.fail("the close went out %d times", n)
	}
	b.wait(3)
	b.wantMine(call, 0)
}

// The order book was never read before the close, so a row that could be the
// close may be older. The close is not sent again beside it, unless the trader
// says so.
func TestCloseThatMayBeInTheOrderBookIsNotSentAgain(t *testing.T) {
	b := unreadOrders(t)
	b.next(fate{unknown: true, noPush: true, bookLag: 25 * time.Second})
	b.wait(3)
	b.server.noOrders = false
	b.wait(20)
	if n := b.closesSent(); n != 1 {
		b.fail("the close went out %d times", n)
	}
	b.wantAlarm(AlarmExitUnknown)
	b.wait(15)
	b.wantMine(call, 0)
	b.wantNoAlarm()
}

// The order book never shows a half that filled; only the position does. The close
// after it has the same quantity, gets no answer and waits in the order book. Its
// row must not be taken for the half, or the close would be sent again.
func TestWaitingCloseIsNotTakenForAnOrderThatHasFilled(t *testing.T) {
	b := newBench(t)
	b.open()
	b.buy()
	b.wait(3)
	b.next(fate{unknown: true, unlisted: true, noPush: true}, fate{notSent: true},
		fate{unknown: true, placeAfter: 900 * time.Millisecond, fillsAt: 5 * time.Second, noPush: true})
	b.half(call)
	b.wait(0.5)
	b.close(call)
	b.until("the alarm", func() bool { return b.hasAlarm(AlarmExitUnknown) })
	b.close(call) // do not wait for the half any longer
	b.wait(20)
	// The third close replaces the second, which was cancelled because it waited.
	b.wantSent("entry BUY 65", "entry BUY 65", "half SELL 65", "close CLOSE", "close CLOSE", "close CLOSE")
	b.wantMine(call, 0)
}

// An entry that was given up is placed while a close is looked for. A full close
// can have any quantity, so the row of the entry fits it as well. When it is taken
// for the close, the real one comes as a surprise.
func TestEntryThatWasGivenUpIsNotTakenForAClose(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{unknown: true, placeAfter: 9 * time.Second, fillsAt: 3 * time.Second, noPush: true})
	b.buy()
	b.wait(5)
	b.giveUp()
	b.sell()
	b.sell()
	b.wait(3)
	b.wantHeld(call, -130)
	b.next(fate{unknown: true, placeAfter: 1500 * time.Millisecond, noPush: true})
	b.close(call)
	b.wait(20)
	b.wantMine(call, 0)
	b.wantSent("entry BUY 65", "entry SELL 65", "entry SELL 65", "close CLOSE")
	b.wantMessage("BUY 65 NIFTY29DEC2624500CE cancelled") // a close cancels waiting entries
	b.wantNoAlarm()
}

// The entry that was given up was never placed, so the row is that of the close.
// Whichever of the two gets it, the position is closed and nothing more is sent.
func TestCloseWithTheQuantityOfAnEntryThatWasGivenUp(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{unknown: true, notPlaced: true})
	b.buy()
	b.wait(5)
	b.giveUp()
	b.sell()
	b.wait(3)
	b.wantHeld(call, -65)
	b.next(fate{unknown: true, noPush: true})
	b.close(call)
	b.wait(30)
	b.wantMine(call, 0)
	b.wantSent("entry BUY 65", "entry SELL 65", "close CLOSE")
	b.wantNoAlarm()
}

// The same while the close waits at the exchange. Its row can belong to either of
// the two, so nobody can say that the close was not placed, and it is not sent
// again.
func TestCloseThatWaitsBesideAnEntryThatWasGivenUp(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{unknown: true, notPlaced: true})
	b.buy()
	b.wait(5)
	b.giveUp()
	b.sell()
	b.wait(3)
	b.next(fate{unknown: true, fillsAt: 12 * time.Second, noPush: true})
	b.close(call)
	b.wait(8)
	b.wantAlarm(AlarmExitUnknown)
	b.wait(22)
	b.wantMine(call, 0)
	b.wantSent("entry BUY 65", "entry SELL 65", "close CLOSE")
	b.wantNoAlarm()
}

// An entry that was given up fills just before a sale, and is found after it. The
// book shows the purchase long before the sale. Nothing more is sent before it
// shows both: a close would sell what is not there.
func TestLateBookWithOrdersOnBothSidesIsNotClosed(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{unknown: true, placeAfter: 9200 * time.Millisecond, bookLag: time.Second, noPush: true})
	b.buy()
	b.wait(5)
	b.giveUp()
	b.until("the lost entry has filled", func() bool { return !b.server.account().held(call).IsZero() })
	b.next(fate{bookLag: 10 * time.Second}, fate{unknown: true, notPlaced: true})
	b.sell()
	b.until("the lost entry is found", func() bool {
		return slices.ContainsFunc(b.core.messages, func(m Message) bool { return strings.Contains(m.Text, "was placed after all") })
	})
	b.buy()
	b.wait(2)
	b.price(call, "85")
	b.wait(12)
	b.wantMine(call, 0)
	b.wantSent("entry BUY 65", "entry SELL 65")
	b.wantMessage("BUY NIFTY29DEC2624500CE not sent: it waited too long")
}

// An entry fills just after it was given up, and the trader goes the other way. For
// a while the server shows only the first one, so a close would add to the second.
func TestCloseWaitsWhileAnOrderThatWasGivenUpCanShow(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{unknown: true, placeAfter: 6 * time.Second, bookLag: 2 * time.Second, noPush: true})
	b.buy()
	b.wait(5)
	b.giveUp()
	b.until("the lost entry has filled", func() bool { return !b.server.account().held(call).IsZero() })
	b.next(fate{bookLag: 8 * time.Second})
	b.sell()
	b.until("the server shows the lost entry", func() bool { return b.server.account().book(b.now)[b.key(call)].IsPositive() })
	b.close(call)
	b.wait(20)
	b.wantMine(call, 0)
	b.wantSent("entry BUY 65", "entry SELL 65")
}

// ---------------------------------------------------------------------------
// Coins
// ---------------------------------------------------------------------------

func coins(t *testing.T) *bench {
	b := newBench(t, withStart(Start{Symbol: coin.Symbol, Exchange: coin.Exchange, Lots: 4}))
	b.server.wallet[coin] = dec("1")
	b.wait(6)
	b.turnOn()
	return b
}

// Nobody says how much of a cancelled order for a coin was filled, not even the
// trades. Then the wallet does.
func TestCoinFillIsReadFromTheWallet(t *testing.T) {
	b := coins(t)
	b.next(fate{parts: []float64{0.5}, noFilled: true, noPrice: true})
	b.press(coin, trade.Buy)
	b.wait(0.5)
	b.server.account().orders[0].Status = trade.OrderCancelled
	b.wait(15)
	b.wantMine(coin, 0.0002)
	b.close(coin)
	b.wait(5)
	b.wantSent("entry BUY 0.0004", "close SELL 0.0002")
	b.wantMine(coin, 0)
}

// An order of the last session is found, and a sale follows. Nobody says what the
// sale filled. The wallet tells, but only when it is certain that the first order
// was in it before the sale.
func TestCoinSaleAfterAnOrderOfTheLastSession(t *testing.T) {
	b := coins(t)
	b.next(fate{noPush: true})
	b.press(coin, trade.Buy)
	b.wait(0.06)
	b.kill()
	b.boot()
	b.next(fate{parts: []float64{}, noFilled: true, noPrice: true})
	b.close(coin)
	b.wantMessage("the server has not said yet whether it is live")
	b.until("the mode is known", func() bool { return b.core.mode == trade.ModeLive })
	b.close(coin)
	b.until("the sale", func() bool { return len(b.server.account().orders) == 2 })
	b.wait(0.3)
	b.server.account().orders[1].Status = trade.OrderCancelled // nothing was sold
	b.wait(25)
	b.wantMine(coin, 0)
}

func TestCoinFillIsNotGuessedFromAVanishedWallet(t *testing.T) {
	b := coins(t)
	b.press(coin, trade.Buy)
	b.wait(5)
	b.next(fate{parts: []float64{}, noFilled: true, noPrice: true})
	b.close(coin)
	b.until("the sale to be sent", func() bool { return len(b.server.requests) == 2 })
	b.wait(0.1)
	b.server.account().orders[1].Status = trade.OrderCancelled // nothing was sold
	delete(b.server.wallet, coin)                              // and the wallet is not listed
	b.wait(10)
	if n := len(b.server.requests); n != 2 {
		b.fail("sold again without knowing: %q", b.server.requests)
	}
	if a := b.contract(coin); !a.exposed() {
		b.fail("the coins are believed to be sold")
	}
	b.server.wallet[coin] = dec("1")
	b.wait(15)
	b.wantMine(coin, 0)
}

// The wallet is not listed when an order is sent. It is not empty then: the coins
// that come back with it were not bought by that order.
func TestCoinPurchaseWhileTheWalletIsNotListed(t *testing.T) {
	for name, seen := range map[string]bool{"it was listed before": true, "it was never listed": false} {
		t.Run(name, func(t *testing.T) {
			b := coins(t)
			b.server.wallet[coin] = decimal.Zero
			if !seen {
				delete(b.server.wallet, coin)
			}
			b.press(coin, trade.Buy)
			b.wait(5)
			delete(b.server.wallet, coin)
			b.wait(2)
			b.next(fate{parts: []float64{}, noFilled: true, noPrice: true})
			b.press(coin, trade.Buy)
			b.wait(0.1)
			b.server.account().orders[1].Status = trade.OrderCancelled // nothing was bought
			b.server.wallet[coin] = decimal.Zero
			b.wait(15)
			b.wantMine(coin, 0.0004)
			b.wantNoAlarm()
		})
	}
}

// Part of an entry had filled before a restart, and nobody knows what the wallet
// was before it. The sale waits until the entry has ended.
func TestCoinSaleWaitsForAnEntryOfTheLastSession(t *testing.T) {
	b := coins(t)
	b.next(fate{parts: []float64{0.5}, noPush: true})
	b.press(coin, trade.Buy)
	b.wait(1)
	b.kill()
	b.boot()
	b.wait(8)
	b.next(fate{parts: []float64{}, noFilled: true, noPrice: true})
	b.close(coin)
	b.until("the sale", func() bool { return len(b.server.account().orders) == 2 })
	b.wait(0.3)
	b.server.account().orders[1].Status = trade.OrderCancelled // nothing was sold
	b.wait(25)
	b.wantMine(coin, 0)
	b.wantNoAlarm()
}

// A sale has filled, and the wallet shows nothing for the rest and is then not
// listed any more. That does not mean that nothing is left.
func TestVanishedWalletDoesNotEndAClose(t *testing.T) {
	for name, sold := range map[string]bool{"the wallet comes back": false, "the trader sold them elsewhere": true} {
		t.Run(name, func(t *testing.T) {
			b := coins(t)
			b.press(coin, trade.Buy)
			b.wait(5)
			b.server.wallet[coin] = dec("-0.0002") // it shows half of the coins
			b.wait(2)
			b.close(coin)
			b.until("half of them are sold", func() bool { return b.server.account().held(coin).Equal(dec("0.0002")) })
			b.wait(2)
			delete(b.server.wallet, coin)
			b.wait(12)
			b.wantAlarm(AlarmNotReported)
			if a := b.contract(coin); !a.exposed() {
				b.fail("the coins are believed to be sold")
			}
			if sold {
				b.answer(AskNotReported, AnswerYes)
				b.wait(1)
				b.wantNoAlarm()
				return
			}
			b.server.wallet[coin] = dec("1")
			b.wait(12)
			b.wantSent("entry BUY 0.0004", "close SELL 0.0002", "close SELL 0.0002")
			b.wantMine(coin, 0)
			b.wantNoAlarm()
		})
	}
}

// A wallet that is not listed says nothing about a purchase either. Otherwise the
// coins of a close would be taken for coins that were bought.
func TestCoinPurchaseIsNotGuessedFromAVanishedWallet(t *testing.T) {
	b := coins(t)
	b.press(coin, trade.Buy)
	b.wait(5)
	delete(b.server.wallet, coin)
	b.wait(2)
	b.press(coin, trade.Buy)
	b.wait(0.05)
	b.next(fate{parts: []float64{}, noFilled: true, noPrice: true})
	b.press(coin, trade.Buy)
	b.wait(0.1)
	b.server.account().orders[2].Status = trade.OrderCancelled // nothing was bought
	b.close(coin)
	b.wait(30)
	b.wantSent("entry BUY 0.0004", "entry BUY 0.0004", "entry BUY 0.0004", "close SELL 0.0008")
	b.server.wallet[coin] = dec("1")
	b.wait(10)
	b.wantMine(coin, 0)
	b.wantNoAlarm()
}

// ---------------------------------------------------------------------------
// Pure functions
// ---------------------------------------------------------------------------

func booked(base string, fills ...string) *contract {
	a := &contract{key: market.NewKey(call, market.ProductNRML), base: dec(base), baseKnown: true}
	for _, fill := range fills {
		quantity, side, purpose := dec(fill), trade.Buy, store.PurposeEntry
		if quantity.IsNegative() {
			side, purpose = trade.Sell, store.PurposeHalf
		}
		o := &order{side: side, purpose: purpose, quantity: quantity.Abs(), filled: decimal.NewNullDecimal(quantity.Abs()), phase: phaseEnded, final: OrderFilled}
		a.booked, a.fills = append(a.booked, o), a.fills.Add(quantity)
	}
	return a
}

func TestSizesAnOldBookCanStillShow(t *testing.T) {
	for name, test := range map[string]struct {
		base     string
		fills    []string
		size     string
		reported bool
		want     []string
	}{
		"nothing traded":                   {"65", nil, "65", true, nil},
		"one entry in the book":            {"0", []string{"65"}, "65", true, nil},
		"bought and sold":                  {"0", []string{"65", "-65"}, "0", true, []string{"65", "-65"}},
		"half, and bought again":           {"130", []string{"-65", "65"}, "130", true, []string{"65", "195"}},
		"two entries, not all in the book": {"0", []string{"65", "130"}, "65", true, []string{"130", "195"}},
		"not reported at all":              {"65", []string{"-65"}, "0", false, []string{"65"}},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			for _, size := range booked(test.base, test.fills...).between(dec(test.size), test.reported) {
				if s := size.String(); !slices.Contains(got, s) {
					got = append(got, s)
				}
			}
			slices.Sort(got)
			slices.Sort(test.want)
			if !slices.Equal(got, test.want) {
				t.Errorf("got %v, want %v", got, test.want)
			}
		})
	}
}

func TestFewestOrdersExplainAChange(t *testing.T) {
	orders := []*order{
		{id: "a", side: trade.Buy, quantity: dec("65")},
		{id: "b", side: trade.Buy, quantity: dec("130")},
		{id: "c", side: trade.Buy, quantity: dec("195")},
		{id: "d", side: trade.Sell, quantity: dec("65")},
	}
	for change, want := range map[string][]string{
		"65": {"a"}, "195": {"c"}, "260": {"a", "c"}, "390": {"a", "b", "c"}, "-65": {"d"}, "100": nil, "455": nil,
	} {
		var got []string
		for _, o := range explain(dec(change), orders) {
			got = append(got, o.id)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s is explained by %v, want %v", change, got, want)
		}
	}
}

func TestSubsets(t *testing.T) {
	var got []string
	for _, set := range subsets(0b101) {
		got = append(got, strconv.FormatInt(int64(set), 2))
	}
	slices.Sort(got)
	if want := []string{"0", "1", "100", "101"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// The stop at the broker is cancelled, and nobody knows whether the close that
// follows was placed. The row of the stop looks just like it.
func TestBrokerStopIsNotTakenForTheClose(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{noPush: true}, fate{unknown: true, noPush: true})
	b.send(Quit{})
	b.answer(AskQuit, AnswerBrokerStop)
	b.until("the stop is placed", func() bool { return len(b.server.account().orders) == 2 })
	b.close(call)
	b.wait(6)
	b.wantSent("entry BUY 65", "broker stop SELL 65 trigger 90", "close CLOSE")
	b.wantMine(call, 0)
}

// The stop at the broker was replaced long ago, and the program ends before the
// close is answered.
func TestBrokerStopIsNotTakenForTheCloseAfterARestart(t *testing.T) {
	for name, leave := range map[string]func(b *bench){
		"a stop of this session": func(b *bench) {
			b.open()
			b.next(fate{noPush: true})
			b.send(Quit{})
			b.answer(AskQuit, AnswerBrokerStop)
			b.until("the stop is placed", func() bool { return len(b.server.account().orders) == 2 })
		},
		"a stop of an earlier session": func(b *bench) {
			leaveAtBroker(b)
			b.kill()
			b.server.noOrders = true
			b.boot()
			b.wait(3)
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			leave(b)
			b.protect(call, protection("10", "", ""))
			b.wait(60)
			b.next(fate{reply: 10 * time.Second, noPush: true, fillsAt: 300 * time.Millisecond})
			b.close(call)
			b.until("the close is placed", func() bool { return len(b.server.account().orders) == 3 })
			b.kill()
			b.server.noOrders = false
			b.boot()
			b.wait(10)
			b.wantSent("entry BUY 65", "broker stop SELL 65 trigger 90", "close CLOSE")
			b.wantMine(call, 0)
			b.wantNoAlarm()
			// When the orders were not read before the close, no row can be told to be
			// it. The position shows that it has worked.
			if o := b.core.history[0]; (o.orderID != "live3" || o.final != OrderFilled) && (o.orderID != "" || !o.blind) {
				b.fail("the close is %+v", *o)
			}
		})
	}
}

// An entry is given up. The stop at the broker of a later position looks like it.
func TestBrokerStopIsNotTakenForALostEntry(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{unknown: true, notPlaced: true})
	b.buy()
	b.wait(125)
	b.tick(call)
	b.sell()
	b.wait(3)
	b.wantHeld(call, -65)
	b.send(Quit{})
	b.answer(AskQuit, AnswerBrokerStop)
	b.until("the program ends", func() bool { return b.core.finished })
	b.kill()
	b.boot()
	b.wait(10)
	b.wantStop(call, StopAtBroker, "110")
	b.wantMine(call, -65)
	b.close(call)
	b.wait(8)
	b.wantMine(call, 0)
	b.wantSent("entry BUY 65", "entry SELL 65", "broker stop BUY 65 trigger 110", "close CLOSE")
	if len(b.core.ghosts) != 1 {
		b.fail("the stop was taken for the entry")
	}
	row := trade.Order{ID: "live9", Ref: call, Side: trade.Buy, Quantity: dec("65")}
	for kind, want := range map[trade.PriceType]bool{"": true, trade.PriceLimit: true, trade.PriceStopLimit: false, trade.PriceStopMarket: false} {
		row.PriceType = kind
		if got := b.core.matches(b.core.ghosts[0], trade.ModeLive, row); got != want {
			b.fail("an order of type %q can be the entry: %t", kind, got)
		}
	}
}

// After a restart the order book has not been read yet, although a stop at the
// broker is known. An old order of the contract must not be taken for the close.
func TestOldOrderIsNotTakenForTheCloseAfterARestart(t *testing.T) {
	b := leftAtBroker(t)
	account := b.server.account()
	account.orders = slices.Insert(account.orders, 0, &simOrder{mode: trade.ModeLive, meant: trade.ModeLive, Order: trade.Order{
		ID: "old", Ref: call, Product: market.ProductNRML, Side: trade.Sell, Quantity: dec("130"), Status: trade.OrderCancelled,
	}})
	b.server.noOrders = true
	b.boot()
	b.wait(0.5)
	b.next(fate{unknown: true, placeAfter: 1200 * time.Millisecond, noPush: true})
	b.close(call)
	b.wait(0.7)
	b.server.noOrders = false
	b.wait(10)
	b.wantMine(call, 0)
	if n := b.closesSent(); n != 1 {
		b.fail("the close went out %d times", n)
	}
	if o := b.core.byID[orderKey{trade.ModeLive, "old"}]; o != nil {
		b.fail("the old order was taken for %+v", *o)
	}
}

// The close went out before the orders had been read, and the program ends. The
// next session must not take an old order for it either.
func TestCloseSentBeforeTheOrdersWereReadIsRememberedAsSuch(t *testing.T) {
	b := newBench(t)
	b.open()
	account := b.server.account()
	account.orders = slices.Insert(account.orders, 0, &simOrder{mode: trade.ModeLive, meant: trade.ModeLive, Order: trade.Order{
		ID: "old", Ref: call, Product: market.ProductNRML, Side: trade.Sell, Quantity: dec("65"), Filled: decimal.NewNullDecimal(dec("65")),
		Status: trade.OrderComplete,
	}})
	b.kill()
	b.server.noOrders = true
	b.boot()
	b.wait(2)
	b.next(fate{unknown: true, notPlaced: true})
	b.close(call)
	b.until("the close", func() bool { return b.closesSent() == 1 })
	b.wait(0.2)
	b.kill()
	b.server.noOrders = false
	b.boot()
	b.wait(10)
	if o := b.core.byID[orderKey{trade.ModeLive, "old"}]; o != nil {
		b.fail("the old order was taken for %+v", *o)
	}
	b.wantMine(call, 65)
	b.close(call)
	b.wait(5)
	b.close(call)
	b.wait(5)
	b.wantMine(call, 0)
}

// The last session closed its position well before it ended, and the server listed nothing
// then. What it did a minute ago is remembered, but that is no reason to refuse the first
// press: the first book shows that nothing is open. Seeds 40960, 41437 and 42984 of the
// random sessions found this.
func TestFirstPressAfterARestartWithNothingOpen(t *testing.T) {
	b := newBench(t)
	b.open()
	b.close(call)
	b.wait(0.05)
	b.server.emptyBook = true
	b.wait(6)
	b.wantFlat()
	b.kill()
	b.server.emptyBook = false
	b.wait(10)
	b.boot()
	b.until("scalping can be turned on", func() bool { return b.core.blocked() == "" })
	b.turnOn()
	b.buy()
	b.wait(1)
	b.wantSent("entry BUY 65", "close CLOSE", "entry BUY 65")
	b.wantStop(call, StopWorking, "90")
}

// A position is closed, the program is started again at once, and the server
// still shows it. Nothing may be built on that.
func TestOldBookAfterARestartIsNotANewPosition(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{bookLag: 8 * time.Second})
	b.close(call)
	b.wait(0.3)
	b.server.emptyBook = true
	b.wait(1)
	b.kill()
	b.server.emptyBook = false
	b.boot()
	b.wait(2.5)
	b.turnOn()
	b.buy()
	b.wait(1)
	b.wantMessage("the position is not known yet")
	b.price(call, "85")
	b.wait(12)
	b.wantMine(call, 0)
	b.wantSent("entry BUY 65", "close CLOSE")
	b.wantNoAlarm()
}

// A stop is set while an entry is on its way, and the entry never gets there. The
// next entry must not inherit that stop: it can be on the wrong side, or far away.
func TestStopOfAnEntryThatNeverArrivedIsForgotten(t *testing.T) {
	refused := fate{uplink: 2 * time.Second, notSent: true}
	for name, test := range map[string]struct {
		first trade.Side
		fate  fate
		price string
		stop  string
	}{
		"the other side":            {trade.Sell, refused, "100", "90"},
		"the same side, far away":   {trade.Buy, refused, "150", "140"},
		"it was given up, not sent": {trade.Sell, fate{unknown: true, notPlaced: true}, "100", "90"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.turnOn()
			b.next(test.fate)
			b.press(call, test.first)
			b.wait(0.5)
			b.protect(call, protection("20", "", ""))
			if a := b.contract(call); a.stop == nil {
				b.fail("no stop was set")
			}
			if test.fate.unknown {
				b.giveUp()
			}
			b.wait(3)
			b.price(call, test.price)
			b.wait(1.5)             // a price that far away is held back for a second
			b.server.badBook = true // the position book cannot put it right
			b.buy()
			b.wait(3)
			b.wantHeld(call, 65)
			b.wantStop(call, StopWorking, test.stop)
			if a := b.contract(call); !a.stop.Long {
				b.fail("the stop is for the other side")
			}
		})
	}
}

// A sale that was given up was placed after all, while a purchase fills. No order
// book ever shows it, only the position does. It gets its stop at once.
func TestGivenUpOrderIsRecognizedWhileTheBookCatchesUp(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.lots(2)
	b.next(fate{unknown: true, placeAfter: 9 * time.Second, unlisted: true, noPush: true})
	b.sell()
	at := b.now
	b.wait(4)
	b.giveUp()
	b.lots(1)
	b.wait(at.Add(9 * time.Second).Sub(b.now).Seconds())
	b.buy()
	b.wait(5)
	b.wantMine(call, -65)
	b.wantStop(call, StopWorking, "110")
	b.wantNoAlarm()
}

// The same change of the position can be a purchase the book does not show yet.
func TestLateBookIsNotTakenForAGivenUpOrder(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{unknown: true, notPlaced: true})
	b.sell()
	b.wait(4)
	b.giveUp()
	b.next(fate{}, fate{bookLag: 4 * time.Second})
	b.buy()
	b.wait(0.2)
	b.buy()
	b.wait(3.5)
	b.wantMine(call, 130)
	b.wait(6)
	b.wantMine(call, 130)
	if len(b.core.ghosts) != 1 {
		b.fail("the sale was found, although it was never placed")
	}
}

// Nobody knows whether the broker took the stop order. A second kind of stop order
// beside it could turn the position when both fire, so none is sent.
func TestNoSecondStopBesideOneThatMayBeAtTheBroker(t *testing.T) {
	for name, appears := range map[string]bool{"never seen": false, "listed later": true} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.open()
			b.next(fate{unknown: true, unlisted: true, noPush: true})
			b.send(Quit{})
			b.answer(AskQuit, AnswerBrokerStop)
			b.wait(15)
			b.wantSent("entry BUY 65", "broker stop SELL 65 trigger 90")
			b.wantAlarm(AlarmNotCancelled)
			b.wantStop(call, StopWorking, "90")
			if _, asked := b.question(AskQuit); b.core.finished || !asked {
				b.fail("finished %t, asked %t", b.core.finished, asked)
			}
			if appears {
				b.server.account().orders[1].fate.unlisted = false
				b.until("the program ends", func() bool { return b.core.finished })
				if b.contract(call).atBroker == nil || b.hasAlarm(AlarmNotCancelled) {
					b.fail("the stop at the broker was not recognized")
				}
				return
			}
			b.wait(ghostFor.Seconds())
			b.wantNoAlarm()
		})
	}
}

// It is found when the position is closed already, and would open a new one.
func TestStopThatAppearsAfterTheCloseIsCancelled(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{unknown: true, unlisted: true, noPush: true})
	b.send(Quit{})
	b.answer(AskQuit, AnswerBrokerStop)
	b.wait(15)
	b.answer(AskQuit, AnswerStay)
	b.close(call)
	b.wait(4)
	b.wantHeld(call, 0)
	stop := b.server.account().orders[1]
	stop.fate.unlisted = false
	b.wait(15)
	if stop.Status != trade.OrderCancelled {
		b.fail("the stop at the broker is %v and can open a position", stop.Status)
	}
	b.wantNoAlarm()
}

// The program ends in the moment in which it leaves a stop at the broker.
func TestStopSentJustBeforeACrashIsCancelled(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{reply: 5 * time.Second, noPush: true})
	b.send(Quit{})
	b.answer(AskQuit, AnswerBrokerStop)
	b.until("the stop is placed", func() bool { return len(b.server.account().orders) == 2 })
	b.kill()
	b.boot()
	b.wait(15)
	if o := b.server.account().orders[1]; o.Status != trade.OrderCancelled {
		b.fail("the stop at the broker is %v, and ours works as well", o.Status)
	}
	b.wantStop(call, StopWorking, "90")
	b.price(call, "89")
	b.wait(5)
	b.wantHeld(call, 0)
}

func TestStopTurnsWithThePositionWhileAnEntryIsStillWorking(t *testing.T) {
	// A sale was given up and is placed after all, while a purchase has filled only
	// in part. Once the book shows both, the stop belongs to the short position.
	b := newBench(t, withStart(Start{Symbol: "NIFTY", Exchange: "NFO", Lots: 4, Protection: ptr(protection("10", "", ""))}))
	b.turnOn()
	b.next(
		fate{unknown: true, placeAfter: 4 * time.Second, fillsAt: 3 * time.Second, noPush: true},
		fate{parts: []float64{0.5}, noPush: true},
	)
	b.sell()
	b.wait(3.2)
	b.answer(AskEndWait, AnswerYes)
	b.wait(0.1)
	b.buy()
	b.until("the sale to be followed", func() bool { return b.contract(call).here.Equal(dec("-260")) })
	b.until("the book to show it", func() bool { return b.contract(call).settling.IsZero() })
	if a := b.contract(call); a.stop == nil || a.stop.Long || !a.held().Equal(dec("-130")) {
		b.fail("the position is %s and its stop %+v", a.held(), a.stop)
	}
}

// The server changed its mode in the moment a stop order was sent, so the order
// rests in the other mode, where it would open a position.
func TestBrokerStopInTheWrongModeIsCancelledThere(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{wrongMode: true})
	b.send(Quit{})
	b.answer(AskQuit, AnswerBrokerStop)
	b.wait(1)
	b.wantAlarm(AlarmWrongMode)
	b.server.mode = trade.ModeSandbox
	b.wait(8)
	orders := b.server.accounts[trade.ModeSandbox].orders
	if len(orders) != 1 || orders[0].Status != trade.OrderCancelled {
		b.fail("the stop order in the other mode is %+v", orders[0].Order)
	}
}

// The same, but it fires before it could be cancelled. What it has opened is a
// position like any other, with a stop.
func TestBrokerStopInTheWrongModeThatFires(t *testing.T) {
	b := newBench(t)
	b.open()
	b.server.triggers = true
	b.next(fate{wrongMode: true, stuck: true})
	b.send(Quit{})
	b.answer(AskQuit, AnswerBrokerStop)
	b.wait(1)
	b.answer(AskQuit, AnswerStay)
	b.server.mode = trade.ModeSandbox
	b.wait(2)
	b.price(call, "85")
	b.wait(5)
	b.wantHeld(call, -65)
	b.wantStop(call, StopWorking, "95")
	b.wantAlarm(AlarmWrongMode)
}

// cancelledInPart cancels an entry of which a half has filled. The order does not
// say so, the trades cannot be read, and the position has left the book.
func cancelledInPart(t *testing.T) *bench {
	b := newBench(t, withStart(Start{Symbol: "NIFTY", Exchange: "NFO", Lots: 2, Protection: ptr(protection("10", "", ""))}))
	b.turnOn()
	b.server.badTrades = true
	b.next(fate{parts: []float64{0.5}, noPush: true, noFilled: true})
	b.buy()
	b.until("the book to show it", func() bool { return b.contract(call).seen.Decimal.Equal(dec("65")) })
	b.server.emptyBook = true
	b.send(CancelAll{})
	b.wait(1)
	if a := b.contract(call); len(a.orders) != 1 || a.orders[0].phase != phaseEnded || a.orders[0].filled.Valid {
		b.fail("the entry is %+v", a.orders)
	}
	return b
}

func TestPositionThatVanishesAfterACancelledEntryKeepsItsStop(t *testing.T) {
	b := cancelledInPart(t)
	b.wait(14)
	b.wantAlarm(AlarmNotReported)
	b.server.emptyBook, b.server.badTrades = false, false
	b.wait(10)
	b.wantHeld(call, 65)
	b.wantStop(call, StopWorking, "90")
	b.wantNoAlarm()
	b.price(call, "85")
	b.wait(4)
	b.wantHeld(call, 0)
}

// A stop set while the entry is still on its way protects nothing yet, so nothing
// is missing.
func TestEntryOnItsWayIsNotAMissingPosition(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{uplink: 15 * time.Second})
	b.buy()
	b.wait(1)
	b.send(SetProtection{Key: b.key(call), Protection: protection("5", "", "")})
	b.wait(13)
	if _, asked := b.question(AskNotReported); asked || b.hasAlarm(AlarmNotReported) {
		b.fail("nothing is held, but the position is called missing")
	}
	b.wait(5)
	b.wantMine(call, 65)
	b.wantStop(call, StopWorking, "95")
}

// The trader says that it is closed. The trades of the entry are read later, and
// must not bring it back.
func TestLateTradesDoNotReopenADroppedPosition(t *testing.T) {
	b := cancelledInPart(t)
	b.wait(14)
	account := b.server.account()
	account.changes = nil // somebody has closed it
	b.answer(AskNotReported, AnswerYes)
	b.server.badTrades = false
	b.wait(8)
	if p, listed := b.snapshot().Position(b.key(call)); listed {
		b.fail("the position is back: %+v", p)
	}
}

// flatAgain opens and closes a position, so that orders of this terminal were at
// work in the contract a moment ago.
func flatAgain(t *testing.T) *bench {
	b := newBench(t)
	b.open()
	b.close(call)
	b.wait(4)
	b.wantHeld(call, 0)
	return b
}

// When orders cross while the server is late, a position can appear that nothing
// explains, although one of our own orders may have opened it. It is not
// touched, but the trader must know that nothing protects it.
func TestPositionThatMayBeOursRaisesAnAlarm(t *testing.T) {
	b := flatAgain(t)
	b.server.elsewhere(call, 130)
	b.wait(4)
	b.wantAlarm(AlarmNoStop)
	b.wantSent("entry BUY 65", "close CLOSE")
	b.send(SetProtection{Key: b.key(call), Protection: protection("10", "", "")})
	b.wait(1)
	b.wantStop(call, StopWorking, "90")
	b.wantNoAlarm()
}

// The same when the position has changed sides, which also costs it its stop.
func TestPositionThatTurnedAndMayBeOursRaisesAnAlarm(t *testing.T) {
	for name, c := range map[string]struct {
		wait  float64
		alarm bool
	}{"right after an order": {0, true}, "much later": {70, false}} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.open()
			b.wait(c.wait)
			b.server.elsewhere(call, -130)
			b.wait(4)
			b.wantMessage("has changed sides outside this terminal: its stop is dropped")
			if b.hasAlarm(AlarmNoStop) != c.alarm {
				b.fail("the alarms are %v", b.core.alarms())
			}
		})
	}
}

// The alarm covers the screen and offers x, so a question behind it would go
// unnoticed.
func TestCloseOfAPositionThatMayBeOursAsksNothing(t *testing.T) {
	b := flatAgain(t)
	b.server.elsewhere(call, 130)
	b.wait(4)
	b.wantAlarm(AlarmNoStop)
	b.close(call)
	b.wait(4)
	b.wantHeld(call, 0)
	b.wantNoAlarm()
}

func TestAlarmForAPositionWithoutAStopEnds(t *testing.T) {
	for name, end := range map[string]func(b *bench){
		"with the position":         func(b *bench) { b.server.elsewhere(call, -130) },
		"when no stop is asked for": func(b *bench) { b.send(SetProtection{Key: b.key(call)}) },
	} {
		t.Run(name, func(t *testing.T) {
			b := flatAgain(t)
			b.server.elsewhere(call, 130)
			b.wait(4)
			b.wantAlarm(AlarmNoStop)
			end(b)
			b.wait(4)
			b.wantNoAlarm()
		})
	}
}

func TestPositionFromElsewhereRaisesNoAlarm(t *testing.T) {
	b := flatAgain(t)
	b.wait(70) // nothing of ours can be on its way any more
	b.server.elsewhere(call, 130)
	b.wait(4)
	b.wantNoAlarm()
}

// Nobody ever learned what became of an order, so it may have opened what
// appears much later.
func TestPositionAfterALostOrderRaisesAnAlarm(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{unknown: true, notPlaced: true})
	b.buy()
	b.wait(20)
	b.answer(AskEndWait, AnswerYes)
	b.wait(90)
	b.server.elsewhere(call, 130)
	b.wait(4)
	b.wantAlarm(AlarmNoStop)
}

// Another program buys and sells while the position is closed, so the server
// closes more than there was. The book shows that in two steps, and nothing at
// all in between.
func TestCloseThatTurnedThePositionIsNotTakenForFlat(t *testing.T) {
	b := newBench(t)
	b.open()
	b.server.elsewhere(call, 65)
	b.close(call)
	b.wait(0.03)
	b.server.elsewhere(call, -65)
	account := b.server.account()
	account.orders[1].crossed = true // nothing on this side can prevent it
	b.wait(0.05)
	b.wantHeld(call, -65)
	for i, c := range account.changes {
		if c.quantity.Equal(dec("-130")) {
			account.changes[i].quantity, account.changes[i].visible = dec("-65"), b.now.Add(time.Second)
			c.quantity, c.visible = dec("-65"), b.now.Add(4*time.Second)
			account.changes = append(account.changes, c)
		}
	}
	b.wait(3)
	if p, listed := b.snapshot().Position(b.key(call)); !listed || p.Busy == "" {
		b.fail("the position is %+v", p)
	}
	b.wait(5)
	b.wantSent("entry BUY 65", "close CLOSE", "close CLOSE") // the trader wanted to be out
	b.wantHeld(call, 0)
	b.wantNoAlarm()
}

func TestAlarmForAPositionWithoutAStopSurvivesARestart(t *testing.T) {
	b := flatAgain(t)
	b.server.elsewhere(call, 130)
	b.wait(4)
	b.wantAlarm(AlarmNoStop)
	b.kill()
	b.wait(5)
	b.boot()
	b.wait(4)
	b.wantAlarm(AlarmNoStop)
	b.server.elsewhere(call, -130)
	b.wait(8)
	b.wantNoAlarm()
}

func TestCloseWaitsWhenAnEntryExplainsAMissingPosition(t *testing.T) {
	for name, pressed := range map[string]bool{"answered": false, "x and then answered": true} {
		t.Run(name, func(t *testing.T) { closeAfterAMissingPosition(t, pressed) })
	}
}

// A buy nobody can find is given up, and is placed all the same. A sale closes it, but
// looks like a position of its own, which the book does not show. When the buy turns up,
// the book is still at what the buy opened: closing that would sell again and leave a
// position the trader never asked for.
func closeAfterAMissingPosition(t *testing.T, pressed bool) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{unknown: true, placeAfter: 12 * time.Second, bookLag: 11 * time.Second})
	b.buy()
	b.giveUp()
	b.server.noOrders = true
	b.until("the lost buy to fill", func() bool { return !b.server.account().held(call).IsZero() })
	b.next(fate{bookLag: 20 * time.Second})
	b.sell()
	b.until("the question about the position", func() bool { _, asked := b.question(AskNotReported); return asked })
	if pressed {
		b.close(call) // nothing can be sent for a position the book does not show
		b.wait(0.2)
	}
	b.answer(AskNotReported, AnswerYes)
	b.until("the lost buy to turn up", func() bool { return len(b.core.ghosts) == 0 })
	b.send(CloseAll{PressedAt: b.now})
	b.wait(30)
	b.wantHeld(call, 0)
	b.wantNothingBroken()
	b.wantSent("entry BUY 65", "entry SELL 65")
}

func TestCloseDoesNotWaitForAnEntrySentAfterThePositionWent(t *testing.T) {
	// A position is closed elsewhere. The next entry is given up and placed all the same.
	// It cannot have made the first position go, so its own stop must not wait.
	b := newBench(t)
	b.open()
	b.server.elsewhere(call, -65)
	b.wait(4)
	b.turnOn()
	b.next(fate{unknown: true, placeAfter: 6 * time.Second})
	b.sell()
	b.giveUp()
	b.until("the short position", func() bool { return b.stop(call).State == StopWorking })
	b.wait(2)
	b.price(call, "115")
	b.wait(2)
	b.wantHeld(call, 0)
}

func TestCloseDoesNotWaitForAnEntryOnTheSideOfThePositionThatWent(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{unknown: true, placeAfter: 12 * time.Second})
	b.buy()
	b.giveUp()
	b.buy()
	b.wait(2)
	b.server.elsewhere(call, -65)
	b.until("the lost buy to turn up", func() bool { return len(b.core.ghosts) == 0 })
	b.until("its stop", func() bool { return b.stop(call).State == StopWorking })
	b.wait(2)
	b.price(call, "85")
	b.wait(2)
	b.wantHeld(call, 0)
}

func TestHalfIsNotSentOnASlowAnswerWhenAnOrderCanStillCome(t *testing.T) {
	// A sale is given up, and closes the position just after h was pressed. The position
	// book answers slowly and still shows it: half of nothing would open the other side.
	b := newBench(t, withStart(Start{Symbol: "NIFTY", Exchange: "NFO", Lots: 2}))
	b.turnOn()
	began := b.now
	b.next(fate{unknown: true, noPush: true, placeAfter: 12 * time.Second})
	b.sell()
	b.giveUp()
	b.buy()
	b.until("just before the sale", func() bool { return b.now.Sub(began) >= 12*time.Second })
	b.server.slowBook = 1300 * time.Millisecond
	b.half(call)
	b.wait(15)
	b.wantSent("entry SELL 130", "entry BUY 130")
	b.wantHeld(call, 0)
	b.wantNothingBroken()
}

// The program ends while it still doubts what the server shows. The next start cannot know
// that its own order may have opened this, unless that was saved. Found by the random
// test, seed 22090 with switches.
func TestPositionInDoubtAtTheEndRaisesAnAlarmAfterARestart(t *testing.T) {
	for name, wait := range map[string]struct{ before, down float64 }{
		"at once": {0.2, 5}, "after a second": {1, 5}, "after three seconds": {3, 5},
		"while the alarm shows": {6.5, 5}, "believed": {8, 5}, "a long time down": {7.5, 600},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.open()
			b.server.noFlatRows = true
			b.close(call)
			b.wait(3)
			b.server.elsewhere(call, 65)
			b.wait(wait.before)
			b.kill()
			b.wait(wait.down)
			b.boot()
			b.wait(4)
			b.wantHeld(call, 65)
			b.wantAlarm(AlarmNoStop)
		})
	}
}

// A position from elsewhere is no concern of an order that ended long before.
func TestPositionFromElsewhereAfterARestartRaisesNoAlarm(t *testing.T) {
	b := flatAgain(t)
	b.kill()
	b.server.elsewhere(call, 65)
	b.wait(600)
	b.boot()
	b.wait(10)
	b.wantHeld(call, 65)
	b.wantNoAlarm()
	b = flatAgain(t)
	b.kill()
	b.wait(5)
	b.boot()
	b.wait(100)
	b.wantNoAlarm()
	b.server.elsewhere(call, 65)
	b.wait(10)
	b.wantNoAlarm()
}

// The program ends after an entry was accepted and before there was a price to work out its
// stop from. It is not known at the next start that a stop is owed, so the order says so.
// Seed 74345 of the random sessions found this.
func TestRestartBeforeAnEntryHasItsStop(t *testing.T) {
	for _, test := range []struct {
		name, cap, stop string // without a stop nothing fills
		fate            fate
	}{
		{"market", "", "90", fate{fillsAt: 2 * time.Second}},
		{"limit", "2%", "90.05", fate{fillsAt: 2 * time.Second}},
		{"limit, nothing filled", "2%", "", fate{parts: []float64{}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			b := newBench(t)
			if test.cap != "" {
				b.limits(test.cap)
			}
			b.turnOn()
			test.fate.reply, test.fate.noPush = time.Second, true
			b.next(test.fate)
			b.buy()
			b.server.silent[call], b.server.noQuotes = true, true
			delete(b.core.prices, call)
			b.until("it is accepted", func() bool { return len(b.core.history) == 1 && b.core.history[0].phase == phaseAccepted })
			if a := b.contract(call); a.stop != nil || a.want == nil {
				b.fail("there was a price: stop %+v", a.stop)
			}
			b.wait(0.2)
			b.kill()
			b.server.silent[call], b.server.noQuotes = false, false
			b.wait(4)
			b.boot()
			b.wait(6)
			b.wantNoAlarm()
			if test.stop != "" {
				b.wantMine(call, 65)
				b.wantStop(call, StopWorking, test.stop)
				return
			}
			b.wait(70)
			b.wantHeld(call, 0)
			if a := b.contract(call); a != nil && (a.stop != nil || a.want != nil || a.verify) {
				b.fail("it still has a stop: %+v", *a)
			}
		})
	}
}

// Such a stop works like any other of an entry, also when the price has passed it by then.
func TestRestartBeforeAnEntryHasItsStopAndThePricePassedIt(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{reply: time.Second, noPush: true})
	b.buy()
	b.server.silent[call], b.server.noQuotes = true, true
	delete(b.core.prices, call)
	b.until("it is accepted", func() bool { return len(b.core.history) == 1 && b.core.history[0].phase == phaseAccepted })
	b.wait(0.2)
	b.kill()
	b.server.silent[call], b.server.noQuotes = false, false
	b.server.setPrice(call, dec("80"))
	b.wait(4)
	b.boot()
	b.wait(6)
	b.wantSent("entry BUY 65", "stop CLOSE")
	b.wantHeld(call, 0)
	b.wantNoAlarm()
}
