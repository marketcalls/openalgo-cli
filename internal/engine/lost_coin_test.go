package engine

import (
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// loseCoinOrder buys a coin for 5000000 while the order book is still blank, so that
// nobody knows which orders exist, and the answer does not come or says nothing.
func loseCoinOrder(t *testing.T, lost fate, before func(b *bench)) *bench {
	b := newBench(t, withStart(Start{Symbol: "BTCINR", Exchange: "CRYPTO", Lots: 3, Protection: ptr(protection("5%", "", ""))}), with(func(b *bench) {
		b.server.wallet[coin] = dec("1")
		b.server.blankBook = true
		before(b)
	}))
	b.turnOn()
	b.next(lost)
	b.press(coin, trade.Buy)
	b.wait(2)
	b.server.blankBook = false
	return b
}

// boughtElsewhere puts an old order of another program into the order book, just
// like the one that will be bought.
func boughtElsewhere(b *bench, price string) {
	account := b.server.account()
	o := &simOrder{Order: trade.Order{
		ID: "old1", Ref: coin, Product: market.ProductNRML, Side: trade.Buy, Quantity: dec("0.0003"),
		Status: trade.OrderComplete, PriceType: trade.PriceMarket, AveragePrice: dec(price),
	}}
	o.Filled.Decimal, o.Filled.Valid, o.mode, o.meant = o.Quantity, true, b.server.mode, b.server.mode
	account.orders = append(account.orders, o)
}

// Nothing but the wallet can show that such an order was placed. When it does, the
// coins get their stop.
func TestALostCoinOrderIsFoundByTheWallet(t *testing.T) {
	for name, lost := range map[string]fate{
		"the answer says nothing": {unknown: true, noPush: true},
		"the answer is lost":      {unknown: true, noPush: true, reply: 35 * time.Second},
	} {
		for old, before := range map[string]func(b *bench){
			"alone":                      func(*bench) {},
			"beside one like it":         func(b *bench) { boughtElsewhere(b, "4100000") },
			"beside one like it, dearer": func(b *bench) { boughtElsewhere(b, "6100000") },
		} {
			t.Run(name+", "+old, func(t *testing.T) {
				b := loseCoinOrder(t, lost, before)
				b.wait(15)
				b.wantStop(coin, StopWorking, "4750000")
				b.wait(30) // and the late answer changes nothing
				b.wantStop(coin, StopWorking, "4750000")
				b.price(coin, "4700000")
				b.wait(5)
				b.wantHeld(coin, 0)
				b.wantNoAlarm()
			})
		}
	}
}

// Without a change of the wallet the order in the book is somebody else's.
func TestALostCoinOrderIsNotTakenForAnOldOne(t *testing.T) {
	b := loseCoinOrder(t, fate{unknown: true, notPlaced: true}, func(b *bench) { boughtElsewhere(b, "4100000") })
	b.wait(15)
	if p, ok := b.snapshot().Position(b.key(coin)); ok && !p.Here.IsZero() {
		b.fail("an old order was taken for ours: %+v", p)
	}
	b.answer(AskEndWait, AnswerYes)
	b.wait(2)
	b.press(coin, trade.Buy)
	b.wait(3)
	b.wantStop(coin, StopWorking, "4750000")
}
