package engine

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// tradedElsewhere is an order that another program places and that fills at once. It
// is in the order book like ours, but nobody pushes it to this program.
func (s *simServer) tradedElsewhere(ref market.Ref, side trade.Side, quantity float64) {
	s.orderCount++
	size := decimal.NewFromFloat(quantity)
	product := s.b.core.setup.product
	id := fmt.Sprintf("%s%d", s.mode, s.orderCount)
	account := s.account()
	account.orders = append(account.orders, &simOrder{mode: s.mode, meant: s.mode, sentAt: s.b.now, exit: true, Order: trade.Order{
		ID: id, Ref: ref, Product: product, Side: side, Quantity: size, Status: trade.OrderComplete,
		Filled: decimal.NewNullDecimal(size), AveragePrice: s.prices[ref].last,
	}})
	s.elsewhere(ref, side.Signed(size).InexactFloat64())
}

// Another program buys and sells as much as is held here. Later the stop fires and its
// close is lost on the way. The old order of the other program looks just like it, but
// the close has to be sent again, whether scalping is on or not.
func TestLostCloseBesideAnOldOrder(t *testing.T) {
	for name, off := range map[string]bool{"scalping on": false, "scalping off": true} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.open()
			if off {
				b.off()
			}
			b.wait(40)
			b.server.tradedElsewhere(call, trade.Buy, 65)
			b.server.tradedElsewhere(call, trade.Sell, 65)
			b.wait(40)
			b.wantHeld(call, 65)
			b.server.next = []fate{{unknown: true, notPlaced: true}}
			b.price(call, "85")
			b.wait(20)
			b.wantHeld(call, 0)
			b.wantNothingBroken()
		})
	}
}

// When the order book could not be read for long, or the computer slept, nobody knows
// which orders are old. A row that only looks like the close is not taken for it: the
// trader is told, and x closes what is left.
func TestLostCloseAfterOrdersNobodySaw(t *testing.T) {
	for name, miss := range map[string]func(b *bench, trades func()){
		"the order book was blank from the start": func(b *bench, trades func()) {
			b.kill()
			b.server.blankBook = true
			b.boot()
			b.wait(5)
			trades()
			b.wait(20)
		},
		"the order book was not readable": func(b *bench, trades func()) {
			b.server.noOrders = true
			b.wait(20)
			trades()
			b.wait(40)
		},
		"the order book was blank": func(b *bench, trades func()) {
			b.server.blankBook = true
			b.wait(20)
			trades()
			b.wait(60)
		},
		"the computer slept": func(b *bench, trades func()) {
			b.after(time.Minute, trades)
			b.server.noOrders = true // so that the first read after it is too late
			b.sleep(120)
			b.wait(3)
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.open()
			b.off()
			b.wait(5)
			miss(b, func() {
				b.server.tradedElsewhere(call, trade.Buy, 65)
				b.server.tradedElsewhere(call, trade.Sell, 65)
			})
			b.server.next = []fate{{unknown: true, notPlaced: true}}
			b.price(call, "85")
			b.wait(0.5)
			b.server.noOrders, b.server.blankBook = false, false
			b.wait(12)
			b.wantAlarm(AlarmExitUnknown)
			b.wantHeld(call, 65)
			b.close(call)
			b.wait(5)
			b.wantHeld(call, 0)
			b.wantNothingBroken()
		})
	}
}

// At some brokers the order book is blank while there are no orders at all. That must
// not keep scalping off, and an order that got lost is still given up in the end.
func TestABlankOrderBook(t *testing.T) {
	b := newBench(t, with(func(b *bench) { b.server.blankBook = true }))
	b.turnOn()
	b.next(fate{unknown: true, notPlaced: true})
	b.buy()
	b.wait(130)
	b.wantMessage("was not placed")
	b.buy()
	b.wait(2)
	b.wantHeld(call, 65)
	b.wantStop(call, StopWorking, "90")
	b.close(call)
	b.wait(3)
	b.wantHeld(call, 0)
	b.wantNothingBroken()
}

// An entry hangs at the server. Another program buys and sells as much meanwhile, and
// its buy looks just like ours. Until the request is answered the entry can still be
// placed, so it counts against the limit, and when it is placed it is followed too.
func TestHangingEntryBesideAnEqualOrder(t *testing.T) {
	b := newBench(t, with(func(b *bench) { b.cfg.MaxLots = 7 }))
	b.send(ChangeLots{By: 2})
	b.turnOn()
	b.next(fate{uplink: 25 * time.Second})
	b.buy() // 195
	b.wait(2)
	b.server.tradedElsewhere(call, trade.Buy, 195)
	b.wait(4)
	b.server.tradedElsewhere(call, trade.Sell, 195)
	b.wait(8)
	b.wantMine(call, 0)
	b.buy() // 195 more, which makes 390 with the one on its way
	b.wait(2)
	b.wantHeld(call, 195)
	b.buy() // this one would make 585
	b.wait(2)
	b.wantHeld(call, 195)
	b.wantMessage("not sent")
	b.wait(20)
	b.wantHeld(call, 390)
	b.wantMine(call, 390)
	b.wantStop(call, StopWorking, "90")
	b.wantNothingBroken()
	b.price(call, "85")
	b.wait(5)
	b.wantHeld(call, 0)
}

// Nobody has seen the orders from before this entry, and the order book has one that
// looks like it. The trader is asked, and must not be told that there is no sign of it.
func TestQuestionAboutAnOrderThatLooksAlike(t *testing.T) {
	b := newBench(t, with(func(b *bench) { b.server.blankBook = true }))
	b.turnOn()
	b.next(fate{unknown: true, notPlaced: true})
	b.buy()
	b.until("the question", func() bool { _, asked := b.question(AskEndWait); return asked })
	b.server.tradedElsewhere(call, trade.Buy, 65)
	b.server.tradedElsewhere(call, trade.Sell, 65)
	b.server.blankBook = false
	b.wait(12)
	q, asked := b.question(AskEndWait)
	if !asked || !strings.Contains(q.Text, "Look at your broker first") || strings.Contains(q.Text, "No sign") || q.Enter != "" {
		b.fail("the question is %+v", q)
	}
	b.answer(AskEndWait, AnswerYes)
	b.wait(1)
	b.buy()
	b.wait(2)
	b.wantHeld(call, 65)
}

// An entry whose answer is lost has to be found in the order book. When that was not
// read for long, or not since the computer slept, an old order could be taken for it, so
// no entry is sent. Closing goes on.
func TestNoEntryWhileTheOrderBookIsNotRead(t *testing.T) {
	const why = "the order book could not be read"
	for name, miss := range map[string]func(*bench){
		"for long": func(b *bench) { b.server.noOrders = true; b.wait(75) },
		"since the computer slept": func(b *bench) {
			b.server.noOrders = true
			b.sleep(30)
			b.wait(3)
			b.turnOn()
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.open()
			miss(b)
			b.buy()
			b.wait(2)
			b.wantHeld(call, 65)
			b.wantMessage(why)
			b.server.noOrders = false
			b.wait(7)
			b.buy()
			b.wait(2)
			b.wantHeld(call, 130)
			b.server.noOrders = true
			b.wait(75)
			b.close(call)
			b.wait(2)
			b.wantHeld(call, 0)
		})
	}
}

// One read that fails is no reason to refuse entries.
func TestOrderBookFailsOnce(t *testing.T) {
	b := newBench(t)
	b.open()
	b.server.noOrders = true
	b.wait(32)
	b.server.noOrders = false
	for range 6 {
		b.wait(5)
		if why := b.core.unsafe(b.contract(call)); why != "" {
			b.fail("no entry: %s", why)
		}
	}
}

// The program does not stop looking by itself for an entry while the order book has a
// row that can be the one: that may be a position without a stop.
func TestAnEntryThatMayBeInTheBookIsNotGivenUp(t *testing.T) {
	b := newBench(t, with(func(b *bench) { b.server.blankBook = true }))
	b.turnOn()
	b.next(fate{unknown: true, notPlaced: true})
	b.buy()
	b.server.tradedElsewhere(call, trade.Buy, 65)
	b.server.tradedElsewhere(call, trade.Sell, 65)
	b.server.blankBook = false
	b.wait(150)
	if _, asked := b.question(AskEndWait); !asked {
		b.fail("nobody asks about the entry any more")
	}
	b.wantNoMessage("was not placed")
}

// After a quiet time without scalping the order book is read again as soon as it is
// turned on, so the first press goes out.
func TestFirstPressAfterAQuietTime(t *testing.T) {
	b := newBench(t)
	b.wait(290)
	b.server.delay = func() time.Duration { return 250 * time.Millisecond } // a slow one
	b.send(TurnOn{Setup: b.core.setup.number})
	b.until("scalping is on", func() bool { return b.core.on })
	b.wait(0.05)
	b.buy()
	b.wait(2)
	b.wantHeld(call, 65)
}

// The answer of a slow order book can come after scalping was turned on. A press waits for
// it, as it does for the order before it, and not longer.
func TestFirstPressWaitsForTheOrderBook(t *testing.T) {
	b := newBench(t)
	b.wait(290)
	turnOn := func() {
		b.send(TurnOn{Setup: b.core.setup.number})
		b.until("scalping is on", func() bool { return b.core.on })
	}
	b.server.slowOrders = 3 * time.Second
	turnOn()
	b.buy()
	b.wait(1)
	b.wantMessage("not sent: the order book could not be read in time")
	b.off()
	b.wait(290)
	b.server.slowOrders = 500 * time.Millisecond
	turnOn()
	b.wantHeld(call, 0)
	b.buy()
	b.buy()
	b.wait(2)
	b.wantHeld(call, 130)
	b.wantNothingBroken()
}

// Some brokers send a blank order book when they could not read it. A close whose answer
// was lost waits there. It must not be sent again because the book does not show it: the
// second one would open a position.
func TestBlankOrderBookWhileACloseWaits(t *testing.T) {
	for _, blankFor := range []float64{0, 4000} { // seconds before the close
		b := newBench(t)
		b.open()
		b.server.blankBook = true
		b.wait(blankFor)
		b.next(fate{unknown: true, fillsAt: 12 * time.Second, noPush: true})
		b.close(call)
		b.wait(20)
		b.wantHeld(call, 0)
		if n := b.closesSent(); n != 1 {
			b.fail("%d closes were sent", n)
		}
		b.wantNothingBroken()
	}
}

// There was an order a moment ago, so a blank order book is one that could not be read.
// It shows nothing about an entry without an answer, and does not say which orders are
// old before a new one. After an hour it can be the empty book of a new day.
func TestBlankOrderBookAfterAnOrder(t *testing.T) {
	t.Run("an entry without an answer", func(t *testing.T) {
		b := newBench(t, withStart(Start{Symbol: coin.Symbol, Exchange: coin.Exchange, Protection: ptr(protection("5%", "", ""))}))
		b.turnOn()
		b.press(coin, trade.Buy)
		b.wait(35)
		b.server.blankBook = true
		b.next(fate{unknown: true, placeAfter: 9 * time.Second, noPush: true})
		b.press(coin, trade.Buy)
		b.wait(8)
		if q, asked := b.question(AskEndWait); asked {
			b.fail("asked %q", q.Text)
		}
		b.wait(12)
		b.server.blankBook = false
		b.wait(7)
		b.wantMessage("was placed after all")
		if a := b.contract(coin); a.stop == nil {
			b.fail("no stop")
		}
		b.wantNothingBroken()
	})
	t.Run("a new entry", func(t *testing.T) {
		b := newBench(t)
		b.open()
		b.wait(35)
		b.server.blankBook = true
		b.wait(75)
		b.buy()
		b.wait(2)
		b.wantHeld(call, 65)
		b.wantMessage("the order book could not be read")
		b.wait(3600)
		b.buy()
		b.wait(2)
		b.wantHeld(call, 130)
	})
}
