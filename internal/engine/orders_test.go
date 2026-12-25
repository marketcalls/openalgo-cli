package engine

import (
	"slices"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// resting is an order that is accepted and never fills by itself.
func resting() fate { return fate{parts: []float64{}} }

func (b *bench) next(fates ...fate) { b.server.next = append(b.server.next, fates...) }

func (b *bench) lots(n int) { b.send(ChangeLots{By: n - b.core.setup.lots}) }

func (b *bench) lastOrder() Order {
	orders := b.snapshot().Orders
	if len(orders) == 0 {
		b.fail("there is no order")
	}
	return orders[len(orders)-1]
}

func TestOneKeyPressSendsOneOrder(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.buy()
	b.wait(5)
	b.wantSent("entry BUY 65")
	o := b.lastOrder()
	if o.State != OrderFilled || !o.AveragePrice.Equal(dec("100")) || o.Latency < 20*time.Millisecond || o.Latency > 200*time.Millisecond {
		b.fail("the order is %+v", o)
	}
}

func TestSlippageIsMeasuredFromTheScreen(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.buy()
	b.server.setPrice(call, dec("101.5"))
	b.wait(3)
	if o := b.lastOrder(); !o.Slippage.Valid || !o.Slippage.Decimal.Equal(dec("1.5")) {
		b.fail("slippage is %+v, want 1.5", o.Slippage)
	}
}

func TestEntryIsRefusedWhileScalpingIsOff(t *testing.T) {
	b := newBench(t)
	b.buy()
	b.wait(1)
	b.wantSent()
	b.wantMessage("scalping is off")
}

func TestEntryIsForWhatWasOnScreen(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	old := b.core.setup.number
	b.send(ChangeLots{By: 1})
	b.send(PressEntry{Setup: old, Contract: call, Side: trade.Buy, PressedAt: b.now})
	b.send(PressEntry{Setup: b.core.setup.number, Contract: stock, Side: trade.Buy, PressedAt: b.now})
	b.wait(1)
	b.wantSent()
	b.wantMessage("the screen had just changed")
	b.wantMessage("not on screen")
}

func TestPositionLimitCountsEntriesInFlight(t *testing.T) {
	b := newBench(t, with(func(b *bench) { b.cfg.MaxLots = 3 }))
	b.turnOn()
	b.lots(2)
	b.next(fate{fillsAt: 2 * time.Second})
	b.buy()
	b.wait(0.3)
	b.buy() // would make 4 lots, although nothing has filled yet
	b.wait(0.5)
	b.wantSent("entry BUY 130")
	b.wantMessage("the position would be too large")
	b.lots(1)
	b.buy()
	b.wait(4)
	b.wantSent("entry BUY 130", "entry BUY 65")
	b.wantHeld(call, 195)
}

func TestPositionLimitIsOneFreezeQuantity(t *testing.T) {
	b := newBench(t, with(func(b *bench) { b.cfg.MaxLots = 100 }))
	b.turnOn()
	b.lots(27) // 1755, the freeze quantity
	b.buy()
	b.wait(3)
	b.lots(1)
	b.buy()
	b.wait(1)
	b.wantHeld(call, 1755)
	b.wantMessage("the limit is 1755")
}

func TestNothingIsSentWithoutALotSize(t *testing.T) {
	b := newBench(t, withStart(Start{Symbol: "NOLOT", Exchange: "NSE"}))
	b.send(TurnOn{Setup: b.core.setup.number})
	b.wait(1)
	if b.core.on || b.snapshot().Setup.Panels[0].Blocked == "" {
		b.fail("a contract without a lot size can be traded")
	}
	b.wantMessage("does not report a lot size")
}

func TestSecondPressWaitsUntilTheFirstIsAccepted(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{reply: 400 * time.Millisecond, fillsAt: 2 * time.Second})
	b.buy()
	b.wait(0.1)
	b.buy()
	b.wait(0.1)
	b.wantSent("entry BUY 65")
	if o := b.lastOrder(); o.State != OrderWaiting {
		b.fail("the second press is shown as %q", o.State)
	}
	b.wait(0.4)
	b.wantSent("entry BUY 65", "entry BUY 65")
	b.wait(4)
	b.wantHeld(call, 130)
}

func TestPressThatWaitedTooLongIsDropped(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{reply: 2 * time.Second})
	b.buy()
	b.wait(0.1)
	b.buy()
	b.wait(5)
	b.wantSent("entry BUY 65")
	b.wantMessage("waited too long")
}

// A press that was held up on its way here is for a price from long ago.
func TestPressThatArrivesTooLateIsDropped(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.send(PressEntry{Setup: b.core.setup.number, Contract: call, Side: trade.Buy, PressedAt: b.now.Add(-time.Second)})
	b.wait(1)
	b.wantSent()
	b.wantMessage("waited too long")
}

// The outcome of the first order becomes unknown while the second press waits.
func TestWaitingPressIsRefusedWhenTheOrderBeforeItIsUnknown(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{unknown: true, reply: 300 * time.Millisecond, noPush: true})
	b.buy()
	b.wait(0.1)
	b.buy()
	b.wait(1)
	b.wantSent("entry BUY 65")
	b.wantMessage("not known what became of an earlier order")
}

func TestEntryIsRefusedWhileThePositionIsBeingClosed(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{fillsAt: time.Second})
	b.close(call)
	b.buy()
	b.wait(4)
	b.wantSent("entry BUY 65", "close CLOSE")
	b.wantMessage("the position is being closed")
}

func TestPressAgainstThePositionSellsAtMostWhatIsHeld(t *testing.T) {
	b := newBench(t)
	b.open()
	b.lots(3)
	b.sell()
	b.wait(4)
	b.wantSent("entry BUY 65", "close CLOSE") // the call that cannot open a position
	b.wantHeld(call, 0)
	b.wantMessage("Only r changes direction")
}

func TestPressAgainstThePositionSellsAPart(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.lots(3)
	b.buy()
	b.wait(3)
	b.lots(1)
	b.sell()
	b.wait(3)
	b.wantSent("entry BUY 195", "half SELL 65")
	b.wantHeld(call, 130)
	b.wantMessage("SELL 65 of the 195 held")
	if s := b.stop(call); s.State != StopWorking {
		b.fail("the rest has no stop: %+v", s)
	}
}

func TestOrderAgainstAnEntryInFlightWaitsOrIsRefused(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{fillsAt: 5 * time.Second})
	b.buy()
	b.wait(0.3)
	b.sell()
	b.half(call)
	b.reverse(call)
	b.wait(2)
	b.wantSent("entry BUY 65")
	for _, what := range []string{"SELL", "half", "reverse"} {
		b.wantMessage(what + " " + call.Symbol + " not sent")
	}
}

func TestPressThatIsNotSentIsAlwaysReported(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.server.silent[call] = true
	b.server.noQuotes = true
	b.wait(6)
	b.buy()
	b.wait(1)
	b.wantSent()
	b.wantMessage("there is no live price")
}

func TestCloseDiscardsWaitingPresses(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{reply: 600 * time.Millisecond})
	b.buy()
	b.wait(0.05)
	b.buy()
	b.close(call)
	b.wait(6)
	b.wantMessage("1 waiting press dropped")
	b.wantHeld(call, 0)
	if n := entriesSent(b); n != 2 {
		b.fail("%d entries were sent, want 2", n)
	}
}

func TestFiredStopDiscardsWaitingPresses(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{reply: 600 * time.Millisecond, fillsAt: 10 * time.Second})
	b.buy()
	b.wait(0.05)
	b.buy()
	b.price(call, "89")
	b.wait(0.2)
	b.wantMessage("1 waiting press dropped")
	b.wait(8)
	b.wantHeld(call, 0)
	if n := entriesSent(b); n != 2 {
		b.fail("%d entries were sent, want 2", n)
	}
}

func TestTurningOffDiscardsWaitingPresses(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{reply: 600 * time.Millisecond})
	b.buy()
	b.wait(0.05)
	b.buy()
	b.send(TurnOff{Reason: OffByTrader})
	b.wait(3)
	b.wantSent("entry BUY 65")
	b.wantMessage("1 waiting press dropped")
	b.wantOff(OffByTrader)
	b.wantHeld(call, 65)
	if s := b.stop(call); s.State != StopWorking {
		b.fail("turning off touched the stop: %+v", s)
	}
}

func entriesSent(b *bench) int {
	n := 0
	for _, r := range b.server.requests {
		if r[:5] == "entry" {
			n++
		}
	}
	return n
}

func TestCloseGoesOutAtOnceBesideAnEntryAndAgainForWhatFillsLater(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{fillsAt: 1500 * time.Millisecond, stuck: true})
	b.buy()
	b.wait(0.3)
	b.close(call)
	b.wait(0.2)
	b.wantSent("entry BUY 65", "entry BUY 65", "close CLOSE")
	if a := b.contract(call); a.stop == nil {
		b.fail("the stop is gone while an entry can still fill")
	}
	b.until("flat again", func() bool { return len(b.server.requests) == 4 && b.server.account().held(call).IsZero() })
	b.wait(3)
	b.wantSent("entry BUY 65", "entry BUY 65", "close CLOSE", "close CLOSE")
	b.wantHeld(call, 0)
}

func TestCloseCancelsAnEntryThatHasNotFilled(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(resting())
	b.buy()
	b.wait(0.3)
	b.close(call)
	b.wait(4)
	b.wantSent("entry BUY 65", "entry BUY 65", "close CLOSE")
	b.wantHeld(call, 0)
	if o := b.snapshot().Orders[1]; o.State != OrderCancelled {
		b.fail("the entry is still %q", o.State)
	}
	b.wantNoAlarm()
}

func TestCloseWaitsForAnotherReducingOrder(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.lots(4)
	b.buy()
	b.wait(3)
	b.next(resting())
	b.half(call)
	b.wait(0.6)
	b.close(call)
	b.wait(0.3)
	b.wantSent("entry BUY 260", "half SELL 130")
	b.wait(8)
	b.wantSent("entry BUY 260", "half SELL 130", "close CLOSE")
	b.wantHeld(call, 0)
	if b.server.cancels == 0 {
		b.fail("the half was never cancelled")
	}
}

func TestFlatReadingKeepsTheStopWhileAnEntryIsInFlight(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{fillsAt: 100 * time.Millisecond, bookLag: 4 * time.Second, noPush: true, noFilled: true, noPrice: true})
	b.buy()
	b.wait(3.5) // the position book still says nothing, or 0
	if a := b.contract(call); a == nil || a.stop == nil {
		b.fail("the stop is gone although the entry has filled")
	}
	b.price(call, "80")
	b.wait(8)
	b.wantHeld(call, 0)
}

func TestOnlyOneCloseIsInFlight(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{reply: 2 * time.Second, fillsAt: 2 * time.Second})
	b.close(call)
	for range 10 {
		b.close(call)
		b.send(CloseAll{PressedAt: b.now})
		b.wait(0.1)
	}
	b.price(call, "50")
	b.wait(5)
	b.wantSent("entry BUY 65", "close CLOSE")
	b.wantHeld(call, 0)
}

// ---------------------------------------------------------------------------
// Fills
// ---------------------------------------------------------------------------

func TestAcceptedIsNotFilled(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(resting())
	b.buy()
	b.wait(2)
	if o := b.lastOrder(); o.State != OrderWorking || o.Filled.Valid && !o.Filled.Decimal.IsZero() {
		b.fail("the order is shown as %+v", o)
	}
}

func TestFillsAreFoundByPollingWhenNothingIsPushed(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{noPush: true})
	b.buy()
	b.wait(1)
	if o := b.lastOrder(); o.State != OrderFilled || !o.AveragePrice.Equal(dec("100")) {
		b.fail("the order is %+v", o)
	}
	b.wait(2)
	if p, _ := b.snapshot().Position(b.key(call)); p.Approximate || !p.Entry.Equal(dec("100")) {
		b.fail("the entry price is %+v", p)
	}
}

func TestUpdateBeforeTheReplyIsHeld(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{reply: 700 * time.Millisecond, fillsAt: 10 * time.Millisecond, early: true})
	b.buy()
	b.wait(0.75)
	if o := b.lastOrder(); o.State != OrderFilled {
		b.fail("the update that came before the reply was lost: %+v", o)
	}
}

func TestUpdatesAreMatchedByIDAndMode(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(resting())
	b.buy()
	b.wait(0.5)
	id := b.lastOrder().OrderID
	update := stream.OrderUpdate{Mode: trade.ModeSandbox, ReceivedAt: b.now, Order: trade.Order{ID: id, Ref: call, Status: trade.OrderComplete}}
	b.step(func() { b.core.update(update) })
	if o := b.lastOrder(); o.State != OrderWorking {
		b.fail("an update of the other mode was believed: %+v", o)
	}
}

func TestEndedOrderNeverGoesBackToWorking(t *testing.T) {
	b := newBench(t)
	b.open()
	o := b.lastOrder()
	for _, status := range []trade.OrderStatus{trade.OrderWorking, trade.OrderOpen, trade.OrderCancelled} {
		b.step(func() {
			b.core.update(stream.OrderUpdate{Mode: trade.ModeLive, ReceivedAt: b.now, Order: trade.Order{ID: o.OrderID, Ref: call, Status: status}})
		})
	}
	b.wait(2)
	if o := b.lastOrder(); o.State != OrderFilled {
		b.fail("the order went back to %q", o.State)
	}
	b.wantHeld(call, 65)
	b.wantNoAlarm()
}

func TestCancelledOrderMayHaveFilledInPart(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.lots(2)
	b.next(fate{parts: []float64{0.5}, noFilled: true})
	b.buy()
	b.wait(0.5)
	b.send(CancelAll{PressedAt: b.now})
	b.wait(5)
	b.wantHeld(call, 65)
	p, ok := b.snapshot().Position(b.key(call))
	if !ok || !p.Quantity.Equal(dec("65")) || !p.Here.Equal(dec("65")) || p.Stop.State != StopWorking {
		b.fail("the part that filled is %+v", p)
	}
	b.price(call, "89")
	b.wait(4)
	b.wantHeld(call, 0)
}

func TestRejectedEntryLeavesNothingBehind(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{reject: true, reason: "not enough margin"})
	b.buy()
	b.wait(3)
	if o := b.lastOrder(); o.State != OrderRejected || o.Reason != "not enough margin" {
		b.fail("the order is %+v", o)
	}
	b.wantMessage("not enough margin")
	b.buy() // and the next one works
	b.wait(3)
	b.wantHeld(call, 65)
	b.wantNoAlarm()
}

func TestEntryPriceCanComeAfterTheFill(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{noPrice: true})
	b.price(call, "100")
	b.buy()
	b.wait(0.3)
	o := b.server.account().orders[0]
	update := stream.OrderUpdate{Order: o.Order, Mode: trade.ModeLive, ReceivedAt: b.now}
	update.AveragePrice = dec("101")
	b.step(func() { b.core.update(update) })
	b.wantStop(call, StopWorking, "91")
}

func TestEntryPriceComesFromTheTradesWhenNoUpdateHasIt(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.lots(2)
	b.next(fate{noPush: true, parts: []float64{0.5, 0.5}, fillsAt: 200 * time.Millisecond})
	b.buy()
	b.wait(0.3) // the first half fills at 100
	b.server.setPrice(call, dec("102"))
	b.wait(4)
	if p, _ := b.snapshot().Position(b.key(call)); !p.Entry.Equal(dec("101")) || p.Approximate {
		b.fail("the entry price is %s, want the average 101", p.Entry)
	}
}

func TestEntryPriceComesFromThePositionAsALastResort(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{noPrice: true})
	b.buy()
	b.wait(0.4)
	if s := b.stop(call); s.State != StopProvisional || !s.StopPrice.Equal(dec("90")) {
		b.fail("the stop is %+v, want a provisional one", s)
	}
	b.wait(12)
	if p, _ := b.snapshot().Position(b.key(call)); !p.Entry.Equal(dec("100")) || p.Stop.State != StopWorking {
		b.fail("the position is %+v", p)
	}
}

// ---------------------------------------------------------------------------
// Unknown outcomes
// ---------------------------------------------------------------------------

func TestUnknownEntryIsNeverSentAgainAndIsFound(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{unknown: true, noPush: true, fillsAt: 1500 * time.Millisecond})
	b.server.noOrders = true
	b.buy()
	b.wait(0.2)
	b.server.noOrders = false
	if o := b.lastOrder(); o.State != OrderUnknown {
		b.fail("the order is %+v", o)
	}
	b.buy()
	b.wantMessage("not known what became of an earlier order")
	b.wait(5)
	b.wantSent("entry BUY 65")
	if o := b.lastOrder(); o.State != OrderFilled {
		b.fail("the order was not found: %+v", o)
	}
	if s := b.stop(call); s.State != StopWorking {
		b.fail("the position has no stop: %+v", s)
	}
	b.buy() // entries are allowed again
	b.wait(3)
	b.wantHeld(call, 130)
}

func TestUnknownEntryThatOnlyThePositionShowsIsProtected(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{unknown: true, noPush: true, unlisted: true})
	b.buy()
	b.wait(2)
	if s := b.stop(call); s.State != StopProvisional && s.State != StopWorking {
		b.fail("the position has no stop: %+v", s)
	}
	b.wait(8)
	p, _ := b.snapshot().Position(b.key(call))
	if !p.Here.Equal(dec("65")) || p.Stop.State != StopWorking {
		b.fail("the position is %+v", p)
	}
	b.price(call, "85")
	b.wait(5)
	b.wantHeld(call, 0)
}

func TestUnknownEntryIsNotPlacedAfterALongLook(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{unknown: true, notPlaced: true, reason: "gateway timeout"})
	b.buy()
	b.wait(100)
	if o := b.lastOrder(); o.State != OrderUnknown {
		b.fail("given up too early: %+v", o)
	}
	b.wait(25)
	if o := b.lastOrder(); o.State != OrderNotPlaced || o.Reason != "gateway timeout" {
		b.fail("the order is %+v", o)
	}
	b.wantMessage("not placed: gateway timeout")
	b.buy()
	b.wait(3)
	b.wantHeld(call, 65)
}

func TestTraderCanEndTheWaitForAnUnknownEntry(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{unknown: true, notPlaced: true})
	b.buy()
	if _, asked := b.question(AskEndWait); asked {
		b.fail("asked before both books were read")
	}
	b.wait(4)
	b.answer(AskEndWait, AnswerYes)
	b.wait(0.1)
	b.buy()
	b.wait(3)
	b.wantHeld(call, 65)
}

func TestOrderThatWasGivenUpIsRecognizedLater(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{unknown: true, placeAfter: 8 * time.Second, noPush: true})
	b.buy()
	b.wait(4)
	b.answer(AskEndWait, AnswerYes)
	b.wait(14)
	b.wantHeld(call, 65)
	p, _ := b.snapshot().Position(b.key(call))
	if !p.Here.Equal(dec("65")) || p.Stop.State != StopWorking {
		b.fail("the late order was not recognized: %+v", p)
	}
}

func TestReplyWithAJunkOrderIDIsLookedFor(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{junkID: "0", noPush: true})
	b.buy()
	b.wait(20)
	if s := b.stop(call); s.State != StopWorking {
		b.fail("the position has no stop: %+v", s)
	}
	b.close(call)
	b.wait(5)
	b.wantHeld(call, 0)
}

func TestSimilarOrdersOfOthersAreNotTakenForOurs(t *testing.T) {
	b := newBench(t)
	b.server.request = "entry"
	other := &simOrder{Order: trade.Order{ID: "theirs", Ref: call, Product: market.ProductNRML, Side: trade.Buy, Quantity: dec("65"), Status: trade.OrderOpen}}
	b.server.account().orders = append(b.server.account().orders, other)
	b.turnOn()
	b.wait(35) // the order book has been read with it
	b.next(fate{unknown: true, notPlaced: true})
	b.buy()
	b.wait(10)
	if o := b.lastOrder(); o.State != OrderUnknown || o.OrderID != "" {
		b.fail("an order of somebody else was taken for ours: %+v", o)
	}
}

// ---------------------------------------------------------------------------
// Queued and wrong mode
// ---------------------------------------------------------------------------

func TestQueuedEntryTurnsScalpingOff(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{queued: true})
	b.buy()
	b.wait(1)
	b.wantOff(OffQueued)
	if o := b.lastOrder(); o.State != OrderQueued {
		b.fail("the order is %+v", o)
	}
}

func TestEntryInTheWrongModeIsFollowedAndProtectedThere(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{wrongMode: true})
	b.buy()
	b.wait(0.045) // the reply is just in
	b.wantOff(OffWrongMode)
	b.wantAlarm(AlarmWrongMode)
	a := b.core.find(trade.ModeSandbox, b.key(call))
	if a == nil || a.stop == nil || len(a.orders) != 1 {
		b.fail("the order is not followed in the mode it reached")
	}
	b.server.mode = trade.ModeSandbox // the server really is there now
	b.wait(4)
	if s := b.stop(call); s.State != StopWorking {
		b.fail("the stop is %+v", s)
	}
	b.price(call, "85")
	b.wait(5)
	b.wantHeld(call, 0)
	if !slices.Contains(b.server.requests, "stop CLOSE") {
		b.fail("the stop did not close it: %q", b.server.requests)
	}
	b.wait(12)
	b.wantNoAlarm()
}

func TestRepliesFromAnotherModeAreNotFlat(t *testing.T) {
	b := newBench(t)
	b.open()
	b.server.mode = trade.ModeSandbox // its position book is empty
	b.wait(20)
	a := b.core.find(trade.ModeLive, b.key(call))
	if a == nil || a.stop == nil {
		b.fail("the stop is gone")
	}
	b.wantOff(OffModeChanged)
	b.wantAlarm(AlarmModeChanged)
	b.price(call, "50")
	b.wait(5)
	b.wantSent("entry BUY 65") // nothing goes to the other side
	b.price(call, "95")
	b.server.mode = trade.ModeLive
	b.wait(4)
	b.wantNoAlarm()
	b.price(call, "89")
	b.wait(4)
	b.wantHeld(call, 0)
}

func TestExitInFlightIsFrozenWhenTheModeChanges(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{notSent: true}, fate{notSent: true})
	b.close(call)
	b.wait(0.1)
	b.server.mode = trade.ModeSandbox
	b.wait(10)
	sent := len(b.server.requests)
	b.wait(10)
	if len(b.server.requests) != sent {
		b.fail("the exit went on in the other mode")
	}
	b.wantAlarm(AlarmModeChanged)
	b.server.mode = trade.ModeLive
	b.wait(10)
	b.wantHeld(call, 0)
}

func TestGivenUpOrderIsRecognizedAfterARestart(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{unknown: true, placeAfter: 9 * time.Second, noPush: true})
	b.buy()
	b.wait(4)
	b.answer(AskEndWait, AnswerYes)
	b.wait(1)
	b.kill()
	b.wait(10)
	b.boot()
	b.wait(5)
	b.wantStop(call, StopWorking, "90")
	if p, _ := b.snapshot().Position(b.key(call)); !p.Here.Equal(dec("65")) {
		b.fail("the late order was not recognized: %+v", p)
	}
}

func TestLateReplyExplainsOnlyWhatIsMissing(t *testing.T) {
	// Two entries are followed: one is accepted but says nothing about its fill,
	// one is unknown and placed much later. A close shows that 65 more had filled
	// than known. That was the accepted one, so the unknown one is still awaited.
	b := newBench(t)
	b.turnOn()
	b.buy()
	b.wait(0.1)
	b.next(
		fate{fillsAt: 200 * time.Millisecond, noPush: true},
		fate{unknown: true, placeAfter: 11 * time.Second, noPush: true},
	)
	b.buy()
	b.wait(0.1)
	b.buy()
	b.wait(0.7)
	b.close(call)
	b.wait(20)
	b.wantHeld(call, 0) // the late one was closed too, or never left without a stop
	b.wantNothingBroken()
}

func TestCrossedEntriesKeepAStop(t *testing.T) {
	// A purchase that was given up appears after a sale went out: the account is
	// now long, and what our own orders opened is still protected.
	b := newBench(t, withStart(Start{Symbol: "NIFTY", Exchange: "NFO", Lots: 2, Protection: ptr(protection("10", "", ""))}))
	b.turnOn()
	b.next(fate{unknown: true, placeAfter: 9 * time.Second, noPush: true})
	b.buy()
	b.wait(4)
	b.answer(AskEndWait, AnswerYes)
	b.send(ChangeLots{By: -1})
	b.wait(0.1)
	b.sell()
	b.wait(3)
	b.wantHeld(call, -65)
	b.wait(12)
	b.wantHeld(call, 65)
	if a := b.contract(call); a.stop == nil || !a.stop.Long || !a.here.Equal(dec("65")) {
		b.fail("the long position has no stop: %+v", a)
	}
	b.wantStop(call, StopWorking, "90")
}
