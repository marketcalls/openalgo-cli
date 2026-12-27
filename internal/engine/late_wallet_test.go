package engine

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// limitCoins opens a coin with a cap of 2% and ten lots, of which the trader has had 0.5
// before.
func limitCoins(t *testing.T) *bench {
	t.Helper()
	standard := protection("10%", "", "")
	b := newBench(t, withStart(Start{Symbol: coin.Symbol, Exchange: coin.Exchange, Product: market.ProductNRML, Protection: &standard, Lots: 10}))
	b.server.wallet[coin] = dec("0.5")
	b.wait(2)
	b.limits("2%")
	b.turnOn()
	b.wait(3)
	return b
}

// wantOwnCoins checks that the coins the trader had before are all there, and that none is
// shown that nobody bought.
func (b *bench) wantOwnCoins() {
	b.t.Helper()
	held := b.server.account().held(coin)
	if held.IsNegative() {
		b.fail("%s of the coins from before were sold: %q", held.Neg(), b.server.requests)
	}
	if p, _ := b.snapshot().Position(b.key(coin)); !p.Quantity.Equal(held) {
		b.fail("%s are shown, and %s were bought here", p.Quantity, held)
	}
	b.wantNothingBroken()
}

// A part of a limit entry fills, nothing says how much, and the coins are sold again. While
// the wallet does not show the sale yet, it holds what the entry has bought, which looks
// like more of it.
func TestASaleThatTheWalletShowsLate(t *testing.T) {
	for _, late := range []float64{1.5, 3, 4, 8, 20} {
		for _, way := range []string{"x", "x twice", "x, and the price falls"} {
			t.Run(fmt.Sprintf("%v s late, %s", late, way), func(t *testing.T) {
				for wait := 9.0; wait < 13; wait += 0.5 {
					b := limitCoins(t)
					b.next(fate{parts: []float64{0.5}, noFilled: true, noPush: true, zeroFilled: true, noPrice: true})
					b.press(coin, trade.Buy)
					b.wait(wait)
					b.wantOwnCoins()
					b.server.lateWallet = secs(late)
					b.close(coin)
					b.wait(10)
					switch way {
					case "x twice":
						b.wantOwnCoins()
						b.close(coin)
					case "x, and the price falls":
						b.price(coin, "3500000")
					}
					b.wait(late + 25)
					b.wantOwnCoins()
				}
			})
		}
	}
}

// Coins of the entry that show up after a sale are found all the same, once the wallet has
// shown the sale.
func TestLateCoinsAfterASale(t *testing.T) {
	b := limitCoins(t)
	b.next(fate{parts: []float64{0.3}, noFilled: true, noPush: true, zeroFilled: true, noPrice: true, ending: 20 * time.Second})
	b.press(coin, trade.Buy)
	b.wait(1)
	orders := b.server.account().orders
	entry := orders[len(orders)-1]
	entry.Status = trade.OrderCancelled // the broker says so, and one more part has yet to arrive
	b.wait(8)
	b.close(coin)
	b.wait(6)
	b.wantOwnCoins()
	entry.Status = trade.OrderOpen
	b.server.trade(entry, dec("0.0002"), dec("5000001"))
	entry.Status = trade.OrderCancelled
	b.wait(4)
	b.wantOwnCoins()
	b.wantMine(coin, 0.0002)
	if s := b.stop(coin); s.State != StopWorking && s.State != StopProvisional {
		b.fail("the stop is %+v", s)
	}
}

// When the entry buys as much as was sold at the same moment, the wallet stays what it was.
// Nothing here can tell that from a wallet that is late, so the trader is told.
func TestCoinsBoughtWhileTheSaleIsNotShown(t *testing.T) {
	b := limitCoins(t)
	b.next(fate{parts: []float64{0.5}, noFilled: true, noPush: true, zeroFilled: true, noPrice: true})
	b.press(coin, trade.Buy)
	b.wait(9)
	b.server.lateWallet = 2 * time.Minute
	b.close(coin)
	b.wait(40)
	b.wantOwnCoins()
	b.wantNoMessage("the wallet does not show your last sale")
	b.wait(20)
	b.wantOwnCoins()
	b.wantTold(1, "the wallet does not show your last sale")
}

// Two entries in a row: the first fills nothing, the second a part, and only the trades say
// so, late. The wallet must not give the coins of the second to the first as well.
func TestTwoEntriesInACoinWithLateTrades(t *testing.T) {
	for _, kind := range []string{"limit", "market"} {
		for _, times := range [][2]float64{{0, 0}, {1.5, 0}, {0, 2}, {0, 3}, {0, 3.5}, {0, 4}, {0, 5}, {0, 8}} {
			t.Run(fmt.Sprintf("%s, answer after %v s, listed after %v s", kind, times[0], times[1]), func(t *testing.T) {
				for gap := 1.0; gap < 5; gap += 0.2 {
					b := limitCoins(t)
					if kind == "market" {
						b.send(TurnOff{Reason: OffByTrader})
						b.limits("")
						b.turnOn()
					}
					b.server.slowTrades, b.server.lateTrades = secs(times[0]), secs(times[1])
					b.next(fate{parts: []float64{}, noFilled: true}, fate{parts: []float64{0.5}, noFilled: true})
					b.press(coin, trade.Buy)
					b.wait(min(gap, 2))
					if kind == "market" && gap > 2 {
						b.send(CancelAll{PressedAt: b.now})
					}
					b.wait(max(gap-2, 0))
					b.press(coin, trade.Buy)
					b.wait(2)
					if kind == "market" {
						b.send(CancelAll{PressedAt: b.now})
					}
					b.wait(12)
					b.wantOwnCoins()
					b.close(coin)
					b.wait(10)
					b.wantOwnCoins()
				}
			})
		}
	}
}

// Two limit entries, and a wallet that shows everything late: what it shows after the second
// one has ended can still be of the first. Nobody lists a trade.
func TestTwoEntriesInACoinWithALateWallet(t *testing.T) {
	part := func(share float64, told bool) fate {
		f := fate{parts: []float64{share}, noPrice: true, noFilled: !told, zeroFilled: !told}
		if share == 0 {
			f.parts = []float64{}
		}
		return f
	}
	for name, fates := range map[string][2]fate{
		"all, nothing":              {part(1, true), part(0, false)},
		"all, a part":               {part(1, true), part(0.5, false)},
		"a part, nothing":           {part(0.5, false), part(0, false)},
		"nothing, a part":           {part(0, false), part(0.5, false)},
		"a part, a part":            {part(0.5, false), part(0.3, false)},
		"most of it, most of it":    {part(0.9, false), part(0.8, false)},
		"a part known, most of it":  {part(0.5, true), part(0.9, false)},
		"most of it, a part known":  {part(0.9, false), part(0.5, true)},
		"nothing at all, all known": {part(0, false), part(1, true)},
	} {
		for _, late := range []float64{0.5, 1.5, 3, 4.5} {
			t.Run(fmt.Sprintf("%s, %v s late", name, late), func(t *testing.T) {
				for gap := 0.8; gap < 9; gap += 0.6 {
					b := limitCoins(t)
					b.server.lateWallet = secs(late)
					next := fates[:]
					b.server.fates = func(kind string) (f fate) {
						if isOrder(kind) && !isExit(kind) && len(next) > 0 {
							f, next = next[0], next[1:]
						}
						return f
					}
					b.press(coin, trade.Buy)
					b.wait(gap)
					b.press(coin, trade.Buy)
					b.wait(20)
					b.wantOwnCoins()
					b.close(coin)
					b.wait(20)
					b.close(coin)
					b.wait(15)
					b.wantOwnCoins()
					b.wantHeld(coin, 0)
				}
			})
		}
	}
}

// Nobody says what the first entry filled, which is nothing. The second one is bought and
// sold at once, and the wallet shows the purchase before the sale. That is not what the
// first one bought. Seeds 3 and 417 of the random sessions with coins found this.
func TestSaleAfterAnEntryThatNobodyNames(t *testing.T) {
	for name, market := range map[string]bool{"limit": false, "market": true} {
		for _, late := range []float64{0, 1.5, 2.5, 3.5, 4.5} {
			t.Run(fmt.Sprintf("%s, %v s late", name, late), func(t *testing.T) {
				for gap := 0.6; gap < 6; gap += 0.6 {
					b := limitCoins(t)
					if market {
						b.send(TurnOff{Reason: OffByTrader})
						b.limits("")
						b.turnOn()
					}
					b.server.lateWallet = secs(late)
					b.next(fate{parts: []float64{}, noFilled: true, zeroFilled: true, noPrice: true})
					b.press(coin, trade.Buy)
					b.wait(1)
					b.send(CancelAll{PressedAt: b.now})
					b.wait(1.2)
					b.press(coin, trade.Buy)
					b.wait(gap)
					b.close(coin)
					b.wait(20)
					b.wantOwnCoins()
					b.wantHeld(coin, 0)
				}
			})
		}
	}
}

// Nobody says what a sale filled, and the wallet shows it late. Until then it is not sold
// again.
func TestSaleThatNobodyNamesWithALateWallet(t *testing.T) {
	for _, late := range []float64{0, 1.5, 3, 4.5} {
		for _, share := range []float64{1, 0.5, 0} {
			b := limitCoins(t)
			b.press(coin, trade.Buy)
			b.wait(8)
			b.server.lateWallet = secs(late)
			parts := []float64{share, 1 - share}
			if share == 0 {
				parts = []float64{}
			}
			b.next(fate{parts: parts[:min(1, len(parts))], noFilled: true, noPrice: true, noPush: true})
			b.close(coin)
			b.wait(0.4)
			for _, o := range b.server.account().orders[1:] {
				o.Status = trade.OrderCancelled
			}
			b.wait(30)
			b.wantOwnCoins()
			b.wantHeld(coin, 0)
		}
	}
}

// A sale of the last session is found long after it has filled. The wallet has shown it by
// then, so it does not explain why the wallet has less now than it would have with it: the
// coins from before would be sold for coins of a later entry that bought none.
func TestSaleOfTheLastSessionThatIsFoundLate(t *testing.T) {
	for blind := 3.0; blind < 16; blind++ {
		t.Run(fmt.Sprintf("the books come back after %v s", blind), func(t *testing.T) {
			b := limitCoins(t)
			b.press(coin, trade.Buy)
			b.wait(8)
			b.server.noOrders, b.server.badTrades = true, true
			b.next(fate{unknown: true, noPush: true})
			b.half(coin)
			b.wait(0.3)
			b.kill()
			b.boot()
			b.wait(blind)
			b.server.emptyBook = true // the newest read that shows the coins is from before the sale is found
			b.wait(2)
			b.server.noOrders, b.server.badTrades = false, false
			b.close(coin)
			b.until("the rest is sold", func() bool { return b.server.account().held(coin).IsZero() })
			b.server.emptyBook = false
			b.until("it is closed", func() bool { return b.contract(coin) == nil || b.contract(coin).here.IsZero() })
			b.turnOn()
			b.next(fate{parts: []float64{}, noPush: true, zeroFilled: true})
			b.press(coin, trade.Buy)
			b.wait(15)
			b.wantOwnCoins()
		})
	}
}

// An order that was given up is placed long after that, and its coins are sold only once. By
// then the wallet has less than before that order, because the coins of another entry were
// sold in between, and still these coins are not those of a cancelled limit entry: the order
// is found and names them itself.
func TestOrderThatIsPlacedLateAfterASale(t *testing.T) {
	for _, after := range []float64{8, 12, 20} {
		for _, gap := range []float64{0.5, 3, 6} {
			t.Run(fmt.Sprintf("placed after %v s, closed %v s later", after, gap), func(t *testing.T) {
				b := limitCoins(t)
				b.lots(5)
				b.next(
					fate{parts: []float64{}, noPush: true, zeroFilled: true, noFilled: true},
					fate{},
					fate{unknown: true, placeAfter: secs(after), parts: []float64{0.3, 0.3, 0.4}, noPush: true},
				)
				b.press(coin, trade.Buy)
				b.wait(10)
				b.press(coin, trade.Buy)
				b.wait(1.5)
				b.press(coin, trade.Buy)
				b.wait(1.5)
				b.giveUp()
				b.close(coin)
				b.until("the late order has coins", func() bool { return b.server.account().held(coin).IsPositive() && len(b.server.account().orders) == 4 })
				b.wait(gap)
				b.close(coin)
				b.wait(20)
				b.wantOwnCoins()
			})
		}
	}
}

// The wallet has more coins than the orders here explain, and two orders can have bought
// them: a cancelled limit entry and one that was given up. The program does not guess which,
// so they get no stop here, and an alarm says so until it is known.
func TestCoinsThatTwoOrdersCanHaveBought(t *testing.T) {
	for _, late := range []bool{false, true} {
		b := limitCoins(t)
		b.lots(5)
		f := fate{unknown: true, notPlaced: true}
		if late {
			f = fate{unknown: true, placeAfter: 25 * time.Second, noPush: true}
		}
		b.next(fate{parts: []float64{}, noPush: true, zeroFilled: true, noFilled: true}, f)
		b.press(coin, trade.Buy)
		b.wait(10)
		entry := b.server.account().orders[len(b.server.account().orders)-1]
		b.press(coin, trade.Buy)
		b.giveUp()
		if !late {
			entry.Status = trade.OrderOpen
			b.server.trade(entry, dec("0.0002"), dec("5000001"))
			entry.Status = trade.OrderCancelled
			b.wait(3)
			b.wantNoAlarm()
			b.wait(5)
			b.wantAlarm(AlarmNoStop)
			b.wait(400) // nothing is looked for any more, and still nobody has said what bought them
			b.wantAlarm(AlarmNoStop)
			if p, _ := b.snapshot().Position(b.key(coin)); !p.Quantity.IsZero() {
				b.fail("%s are shown", p.Quantity)
			}
			b.server.wallet[coin] = dec("0.4998") // sold at the broker
			b.wait(3)
			b.wantNoAlarm()
		} else {
			b.wait(40) // the order that was given up is found, and has its stop
			b.wantNoAlarm()
			b.wantOwnCoins()
			b.wantMine(coin, 0.0005)
		}
		b.wantNothingBroken()
	}
}

// Entries that never left change nothing in the wallet, so a trader who goes on pressing does
// not keep the coins of the entry before from getting their stop.
func TestLateCoinsWhileEntriesAreNotSent(t *testing.T) {
	b := limitCoins(t)
	b.lots(5)
	b.next(fate{parts: []float64{}, noPush: true, zeroFilled: true, noFilled: true})
	b.press(coin, trade.Buy)
	b.wait(10)
	entry := b.server.account().orders[len(b.server.account().orders)-1]
	entry.Status = trade.OrderOpen
	b.server.trade(entry, dec("0.0002"), dec("5000001"))
	entry.Status = trade.OrderCancelled
	for range 5 {
		b.next(fate{notSent: true})
		b.press(coin, trade.Buy)
		b.wait(2)
	}
	b.wantMine(coin, 0.0002)
	if s := b.stop(coin); s.State != StopWorking && s.State != StopProvisional {
		b.fail("the stop is %+v", s)
	}
	b.wantNothingBroken()
}

// An order of the last session was given up, and what the wallet held before it is not known.
// As long as the wallet has nothing that the orders do not explain, there is no alarm.
func TestNoAlarmWithoutCoinsThatNobodyExplains(t *testing.T) {
	b := limitCoins(t)
	b.lots(5)
	b.next(fate{unknown: true, notPlaced: true})
	b.press(coin, trade.Buy)
	b.giveUp()
	b.wait(1)
	b.kill()
	b.boot()
	b.wait(3)
	if len(b.core.ghosts) != 1 || b.core.ghosts[0].wallet.Valid {
		b.fail("the order is not known any more, or the wallet before it is")
	}
	b.turnOn()
	b.next(fate{parts: []float64{}, noPush: true, zeroFilled: true, noFilled: true})
	b.press(coin, trade.Buy)
	for range 30 {
		b.wait(1)
		if b.hasAlarm(AlarmNoStop) {
			b.fail("an alarm about coins that are not there")
		}
	}
	b.wantNothingBroken()
}

// Coins are bought and sold while the server does not list the wallet, and then it does. That
// first reading has the sale in it already, so the sale does not explain it a second time: the
// coins from before would be sold for those of a limit entry that bought none.
func TestSaleBeforeTheWalletIsListed(t *testing.T) {
	for wait := 0.0; wait < 2; wait += 0.1 {
		b := limitCoins(t)
		b.server.emptyBook = true
		b.kill()
		b.boot()
		b.wait(4)
		b.turnOn()
		b.press(coin, trade.Buy)
		b.wait(8)
		b.close(coin)
		b.until("the coins are sold", func() bool { return b.server.account().held(coin).IsZero() })
		b.wait(0.1)
		b.server.emptyBook = false
		b.until("the wallet is read", func() bool { return b.core.wallet(b.contract(coin)).Decimal.IsPositive() })
		b.wait(wait)
		b.next(fate{parts: []float64{}, noPush: true, zeroFilled: true, noFilled: true})
		b.press(coin, trade.Buy)
		b.wait(3)
		b.close(coin)
		b.wait(20)
		b.wantOwnCoins()
	}
}

// The server does not list the wallet for a moment, and coins are sold just then. When it is
// back it has the sale in it, but it is not lower than what was read before, which was nothing.
// More that a cancelled limit entry has bought is found all the same, and coins from before are
// never taken for it. Found by the random test, seed 986046 with coins and a loss limit.
func TestCoinsSoldWhileTheWalletIsNotListed(t *testing.T) {
	for _, late := range []float64{0, 1.5, 4} {
		for _, away := range []float64{0.5, 3, 5, 7, 12} {
			for _, more := range []string{"0", "0.0002"} {
				t.Run(fmt.Sprintf("%v s late, back after %v s, %s more", late, away, more), func(t *testing.T) {
					b := limitCoins(t)
					b.next(fate{parts: []float64{0.3}, noFilled: true, noPush: true, zeroFilled: true, noPrice: true, ending: 20 * time.Second})
					b.press(coin, trade.Buy)
					b.wait(1)
					orders := b.server.account().orders
					entry := orders[len(orders)-1]
					entry.Status = trade.OrderCancelled // the broker says so, and one more part has yet to arrive
					b.wait(8)
					b.wantOwnCoins()
					b.server.lateWallet, b.server.emptyBook = secs(late), true
					b.wait(3)
					if more != "0" {
						entry.Status = trade.OrderOpen
						b.server.trade(entry, dec(more), dec("5000001"))
						entry.Status = trade.OrderCancelled
					}
					b.close(coin)
					b.wait(away)
					b.server.emptyBook = false
					b.wait(16)
					b.wantOwnCoins()
					if more != "0" {
						b.wantMine(coin, 0.0002)
						if s := b.stop(coin); s.State != StopWorking && s.State != StopProvisional {
							b.fail("the stop is %+v", s)
						}
						b.close(coin)
						b.wait(16)
					}
					b.wantOwnCoins()
					if held := b.server.account().held(coin); !held.IsZero() {
						b.fail("%s are still held", held)
					}
				})
			}
		}
	}
}

// A cancelled limit entry buys more, and the wallet cannot be compared with the orders: it
// never looked lower after a sale, and an order can be under way for the rest of the minute in
// which more of the entry is looked for. The trader is told, for as long as the coins are there.
// Found by the random test, seeds 1501312 and 1504278 with coins and a loss limit.
func TestAlarmForCoinsThatCouldNotBeLookedFor(t *testing.T) {
	entry := func(b *bench) func(size string) {
		b.next(fate{parts: []float64{0.3}, noFilled: true, noPush: true, zeroFilled: true, noPrice: true, ending: 20 * time.Second})
		b.press(coin, trade.Buy)
		b.wait(1)
		orders := b.server.account().orders
		o := orders[len(orders)-1]
		o.Status = trade.OrderCancelled // the broker says so, and one more part has yet to arrive
		b.wait(8)
		b.wantOwnCoins()
		return func(size string) {
			o.Status = trade.OrderOpen
			b.server.trade(o, dec(size), dec("5000001"))
			o.Status = trade.OrderCancelled
		}
	}
	for name, run := range map[string]func(b *bench, more func(size string)){
		"the sale is not seen": func(b *bench, more func(size string)) {
			more("0.0003")
			b.close(coin)
		},
		"and then an order is under way for the rest of the minute": func(b *bench, more func(size string)) {
			more("0.0003")
			b.close(coin)
			b.wait(7)
			b.next(fate{unknown: true, notPlaced: true})
			b.press(coin, trade.Buy)
			b.wait(65)
			b.answer(AskEndWait, AnswerYes)
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := limitCoins(t)
			run(b, entry(b))
			b.wait(8)
			held := b.server.account().held(coin)
			if held.IsZero() || !b.hasAlarm(AlarmNoStop) && b.stop(coin).State != StopWorking {
				b.fail("%s are held, without a stop or an alarm", held)
			}
			b.wait(90)
			if !b.hasAlarm(AlarmNoStop) && b.stop(coin).State != StopWorking {
				b.fail("the alarm has gone and %s are still there", held)
			}
			b.server.wallet[coin] = dec("0.5").Sub(held) // sold at the broker
			b.wait(10)
			b.wantNoAlarm()
		})
	}
}

// The fee was taken in coins, so a sale leaves less than one step. A limit entry that was given
// up turns up meanwhile, and the broker does not cancel it. It is not forgotten with the rest
// of the position: the trader is told, and what it still buys is sold. Found by the random test, seed 1808004
// with coins and a loss limit.
func TestTooLittleToSellWhileALimitEntryIsOpen(t *testing.T) {
	standard := protection("10%", "", "")
	b := newBench(t, withStart(Start{Symbol: coin.Symbol, Exchange: coin.Exchange, Product: market.ProductNRML, Protection: &standard, Lots: 10}))
	b.server.wallet[coin], b.server.fee = decimal.Zero, dec("0.001")
	b.limits("2%")
	b.turnOn()
	b.press(coin, trade.Buy)
	b.wait(8)
	b.next(fate{unknown: true, placeAfter: 2 * time.Second, parts: []float64{}, stuck: true})
	b.press(coin, trade.Buy)
	b.giveUp()
	b.price(coin, "5200000") // above its limit, so that the sale does not meet it
	b.close(coin)
	b.wait(18)
	orders := b.server.account().orders
	entry := orders[slices.IndexFunc(orders, func(o *simOrder) bool { return o.fate.stuck })]
	if left := b.server.account().held(coin); entry.Status.Ended() || !left.LessThan(dec("0.0002")) {
		b.fail("the entry is %v, and %s are held", entry.Status, left)
	}
	if !b.hasAlarm(AlarmNotCancelled) {
		b.fail("the limit order is open and no alarm says so, only %+v", b.snapshot().Alarms)
	}
	b.server.trade(entry, dec("0.001"), dec("5000001"))
	b.wait(15)
	if held := b.server.account().held(coin); !held.LessThan(dec("0.0002")) && b.stop(coin).State != StopWorking {
		b.fail("%s are held without a stop", held)
	}
	b.wantNothingBroken()
}

// Two limit entries were cancelled. What the wallet held before the first one is not known,
// because the server did not list it then. The second one buys more afterwards, and from it
// the wallet tells that. Nobody can say for certain whose the coins are, but the trader is
// told. Found by the random test, seed 2001355 with limit entries and a loss limit.
func TestAlarmWhenTheOldestEntryCannotTell(t *testing.T) {
	b := limitCoins(t)
	b.server.emptyBook = true
	b.kill()
	b.boot()
	b.wait(4)
	b.turnOn()
	b.next(fate{parts: []float64{}, noPush: true, zeroFilled: true, noFilled: true})
	b.press(coin, trade.Buy)
	b.wait(1)
	b.server.emptyBook = false
	b.wait(7)
	b.next(fate{parts: []float64{0.3}, noFilled: true, noPush: true, zeroFilled: true, noPrice: true, ending: 20 * time.Second})
	b.press(coin, trade.Buy)
	b.wait(1)
	orders := b.server.account().orders
	entry := orders[len(orders)-1]
	entry.Status = trade.OrderCancelled // the broker says so, and one more part has yet to arrive
	b.wait(8)
	b.close(coin)
	b.wait(6)
	entry.Status = trade.OrderOpen
	b.server.trade(entry, dec("0.0002"), dec("5000001"))
	entry.Status = trade.OrderCancelled
	b.wait(9)
	if s := b.stop(coin); !b.hasAlarm(AlarmNoStop) && s.State != StopWorking && s.State != StopProvisional {
		b.fail("%s are held without a stop or an alarm", b.server.account().held(coin))
	}
	b.wantNothingBroken()
}

// An order of the last session buys coins, which are sold at once, and the wallet shows both
// late. What it held before that order is not known. A limit entry that buys nothing is not
// given those coins: a close would sell coins from before. Found by the random test, seed
// 2509653 with coins and a loss limit.
func TestCoinsOfTheLastSessionThatTheWalletShowsLate(t *testing.T) {
	for _, late := range []float64{0, 1.5, 3.5, 4.5} {
		for gap := 0.1; gap < 4; gap += 0.3 {
			b := limitCoins(t)
			b.server.lateWallet = secs(late)
			b.next(fate{unknown: true, placeAfter: 12 * time.Second})
			b.press(coin, trade.Buy)
			b.wait(1)
			b.kill()
			b.boot()
			b.wait(3)
			b.until("the order has filled", func() bool { return b.server.account().held(coin).IsPositive() })
			b.until("it is counted", func() bool { return b.contract(coin).here.IsPositive() })
			b.wait(gap)
			b.close(coin)
			b.until("the coins are sold", func() bool { return b.server.account().held(coin).IsZero() })
			b.wait(0.2)
			b.turnOn()
			b.next(fate{parts: []float64{}, unknown: true, noPush: true, zeroFilled: true, noFilled: true})
			b.press(coin, trade.Buy)
			b.wait(8)
			b.close(coin)
			b.wait(25)
			if held := b.server.account().held(coin); held.IsNegative() {
				b.fail("%v s late, sold after %v s: %s of the coins from before were sold: %q", late, gap, held.Neg(), b.server.requests)
			}
		}
	}
}
