package engine

import (
	"fmt"
	"slices"
	"testing"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// checkCount checks after every step of every test that the count of the day holds just what
// is open here: nothing is forgotten, and nothing counted twice.
func (b *bench) checkCount() {
	for mode, t := range b.core.days {
		if b.core.watching() {
			return
		}
		for _, a := range b.core.contracts {
			if r := t.row(a.key); a.mode == mode && (r == nil && !a.here.IsZero() || r != nil && !r.net.Equal(a.here)) {
				b.breaks("%s of %s is open here in %s, and the count has %+v", a.here, a.key.Symbol, mode, r)
			}
		}
		for _, r := range t.rows {
			for _, k := range r.bookings {
				if k.order != nil {
					b.counted[k.order.orderID] = k.quantity
				}
			}
			if b.core.find(mode, r.key) == nil && !r.net.IsZero() {
				b.breaks("the count still has %s of %s in %s", r.net, r.key.Symbol, mode)
			}
		}
	}
}

// checkResults compares the count with the trades of the simulated broker. What the program
// calls exact has to be. A trade that is not in the count, or only a part of it, is one the
// program knows nothing of or that also closed what was opened elsewhere: nothing can be
// compared then. It returns how many contracts it compared, and how many had to be exact.
func (b *bench) checkResults() (compared, exact int) {
	for mode, t := range b.core.days {
		for _, r := range t.rows {
			quantity, cash, whole := decimal.Zero, decimal.Zero, true
			var trades []string
			for _, o := range b.server.accounts[mode].orders {
				sum := decimal.Zero
				for _, trade := range o.trades {
					if o.Ref == r.ref() {
						signed := trade.Side.Signed(trade.Quantity)
						sum, cash = sum.Add(signed), cash.Sub(signed.Mul(trade.Price))
						trades = append(trades, fmt.Sprintf("%s %s at %s", o.ID, signed, trade.Price))
					}
				}
				quantity = quantity.Add(sum)
				whole = whole && sum.Equal(b.counted[o.ID])
			}
			got, rough, known := r.paid()
			if !quantity.Equal(r.net) || !known || !whole {
				continue
			}
			compared++
			if rough {
				continue
			}
			exact++
			if got.Sub(cash).Abs().GreaterThan(cash.Abs().Mul(dec("0.000001")).Add(dec("0.000001"))) {
				b.breaks("%s in %s has paid %s by the count %v and %s at the broker %q", r.key.Symbol, mode, got, b.counted, cash, trades)
			}
		}
	}
	return compared, exact
}

// lost returns the loss of the day in rupees, with a ~ when it is approximate and a ? when
// it is not known.
func (b *bench) lost() string {
	b.core.now = b.now
	sum := b.core.reckon(b.core.days[b.core.mode], "INR")
	text := sum.loss.Round(2).String()
	if sum.rough {
		text = "~" + text
	}
	if sum.missing {
		text = "?"
	}
	return text
}

func (b *bench) wantLost(want string) {
	b.t.Helper()
	if got := b.lost(); got != want {
		b.fail("the loss of the day is %s, want %s", got, want)
	}
	b.wantNothingBroken()
}

// limited sets a loss limit in rupees.
func (b *bench) limited(amount string) {
	b.t.Helper()
	b.send(SetLimit{Mode: b.core.mode, Amount: dec(amount), Currency: "INR"})
	if !b.core.limited(b.core.mode) || !b.core.days[b.core.mode].limit.amount.Equal(dec(amount)) {
		b.fail("the loss limit is not %s", amount)
	}
}

func TestLossOfTheDay(t *testing.T) {
	b := newBench(t)
	b.wantLost("0")
	b.open()
	b.wantLost("0") // 65 bought at 100
	b.price(call, "98")
	b.wait(1)
	b.wantLost("130")
	b.price(call, "110")
	b.wait(1)
	b.wantLost("-650")
	b.price(call, "98")
	b.close(call)
	b.wait(3)
	b.wantHeld(call, 0)
	b.price(call, "110")
	b.wantLost("130")
	b.price(put, "80")
	b.press(put, trade.Sell)
	b.wait(3)
	b.price(put, "82") // a short position loses now
	b.wait(1)
	b.wantLost("260")
	b.price(put, "79")
	b.wait(1)
	b.wantLost("65")
}

// The average of a close comes from an order update, else from the trade book, else from the
// status call, and else the price at that moment stands in for it.
func TestPriceOfAClose(t *testing.T) {
	for _, test := range []struct {
		name    string
		fate    fate
		quote   string // the last price when the close is known to have filled
		limited bool
		change  func(b *bench)
		want    string
	}{
		{name: "pushed", want: "130"},
		{name: "only in the trade book, with a limit", fate: fate{noPush: true}, limited: true, want: "130"},
		{
			name: "only from the status call, with a limit", fate: fate{noPush: true}, limited: true, want: "~130",
			change: func(b *bench) { b.server.badTrades = true },
		},
		{name: "only from the status call, without a limit", fate: fate{noPush: true}, want: "~130"},
		{name: "never", fate: fate{noPrice: true}, limited: true, want: "~130"},
		{name: "never, and the price has moved", fate: fate{noPrice: true, noPush: true}, limited: true, quote: "95", want: "~325"},
	} {
		t.Run(test.name, func(t *testing.T) {
			b := newBench(t)
			b.open()
			if test.limited {
				b.limited("5000")
			}
			if test.change != nil {
				test.change(b)
			}
			asked := b.calls["trade book"]
			b.price(call, "98")
			b.next(test.fate)
			b.close(call)
			if test.quote != "" {
				b.wait(0.1) // it has filled by now, and nobody has said so yet
				b.price(call, test.quote)
			}
			b.wait(12)
			b.wantHeld(call, 0)
			b.wantLost(test.want)
			if !test.limited && b.calls["trade book"] != asked {
				b.fail("the trade book was read for a close, although there is no limit")
			}
		})
	}
}

// A contract is forgotten a second after its close. The price of the close still counts when
// it comes after that, from an order update as well as from the trade book.
func TestPriceOfACloseThatComesLate(t *testing.T) {
	for name, before := range map[string]string{"an order update": "~325", "the trade book": "~0"} { // the status call has it roughly
		t.Run(name, func(t *testing.T) {
			pushed := name == "an order update"
			b := newBench(t)
			b.open()
			b.limited("5000")
			b.next(fate{noPush: true, noPrice: pushed, fillsAt: secs(0.01)})
			b.server.lateTrades = secs(2.2)
			b.close(call)
			b.until("the close has filled", func() bool { return b.server.account().held(call).IsZero() })
			b.price(call, "95") // so the price at the end of the close is wrong by 5 points
			b.until("the contract is forgotten", func() bool { return b.contract(call) == nil })
			b.wantLost(before)
			b.wait(0.5)
			if pushed {
				o := b.server.account().orders[1]
				update := stream.OrderUpdate{Order: o.Order, Mode: o.mode, ReceivedAt: b.now}
				b.step(func() { b.core.update(update) })
			}
			b.wait(3)
			b.wantLost("0")
		})
	}
}

// A close sells everything, also what was opened elsewhere. Only ours counts.
func TestLossBesideAPositionFromElsewhere(t *testing.T) {
	b := newBench(t)
	b.open()
	b.server.elsewhere(call, 130)
	b.wait(3)
	b.price(call, "98")
	b.close(call)
	b.wait(4)
	b.wantHeld(call, 0)
	b.wantLost("130")
}

// A position that is closed elsewhere counts at the price when that is seen.
func TestLossOfAPositionClosedElsewhere(t *testing.T) {
	b := newBench(t)
	b.open()
	b.price(call, "98")
	b.server.elsewhere(call, -65)
	b.wait(5)
	b.price(call, "120")
	b.wait(2)
	b.wantLost("~130")
}

// A position book that is empty for a moment changes nothing, whatever the price does
// meanwhile.
func TestLossWhenThePositionComesBack(t *testing.T) {
	b := newBench(t)
	b.open()
	quantity := b.server.account().held(call)
	b.server.account().changes[0].quantity = decimal.Zero
	b.wait(4)
	b.price(call, "98")
	b.wait(1)
	b.wantLost("~0") // gone at 100
	b.server.account().changes[0].quantity = quantity
	b.price(call, "99")
	b.wait(4)
	b.wantLost("65")
}

// The position book can show what a stop at the broker did before its order says so.
func TestLossOfAStopAtTheBroker(t *testing.T) {
	b := newBench(t)
	b.open()
	b.send(Quit{})
	b.wait(1)
	b.answer(AskQuit, AnswerBrokerStop)
	b.wait(6)
	b.kill()
	b.boot()
	b.wait(4)
	b.server.triggers = true
	b.price(call, "89")
	b.wait(12)
	b.wantHeld(call, 0)
	if row := b.core.days[trade.ModeLive].rows[0]; !row.net.IsZero() || !b.core.reckon(b.core.days[trade.ModeLive], "INR").loss.Round(0).Equal(dec("715")) {
		b.fail("the count has %s and the loss is %s", row.net, b.lost()) // 100 to 89
	}
}

// The program ends after a fill, before the position book has shown it or at any other
// moment. After the next start it counts once.
func TestLossAfterARestart(t *testing.T) {
	for wait := 0.02; wait < 3; wait += 0.07 {
		t.Run(fmt.Sprintf("after %.2f s", wait), func(t *testing.T) {
			b := newBench(t)
			b.turnOn()
			b.next(fate{bookLag: secs(1.5)})
			b.buy()
			b.wait(wait)
			b.kill()
			b.wait(2)
			b.boot()
			b.wait(14)
			if b.server.account().held(call).IsZero() {
				return // it had not left
			}
			b.price(call, "98")
			b.wait(1)
			if got := b.lost(); got != "130" && got != "~130" {
				b.fail("the loss is %s", got)
			}
			b.close(call)
			b.wait(0.4)
			b.kill()
			b.boot()
			b.wait(14)
			b.wantHeld(call, 0)
			if got := b.lost(); got != "130" && got != "~130" {
				b.fail("the loss is %s", got)
			}
		})
	}
}

// A position that an older version of this program has saved counts from the price now.
func TestLossOfAPositionThatWasNotCounted(t *testing.T) {
	b := newBench(t)
	b.open()
	b.kill()
	state, _ := b.disk.Load(trade.ModeLive)
	state.Day = nil
	if err := b.disk.Save(state); err != nil {
		t.Fatal(err)
	}
	b.server.setPrice(call, dec("97"))
	b.boot()
	b.wait(6)
	b.wantLost("~0")
	b.price(call, "95")
	b.wait(1)
	b.wantLost("~130")
}

// Amounts in two currencies are never added, and what cannot be told in money is named.
func TestLossInOneCurrency(t *testing.T) {
	b := newBench(t)
	b.open()
	day := b.core.days[trade.ModeLive]
	row := func(symbol, exchange, currency, value, cash string) {
		day.rows = append(day.rows, &tallyRow{key: market.Key{Symbol: symbol, Exchange: exchange}, currency: currency, value: dec(value), cash: dec(cash)})
	}
	row("BTCUSDFUT", "CRYPTO", "USD", "0.001", "-9000000")
	row("GOLD05FEB27FUT", "MCX", "INR", "0", "-700")
	row("BANKNIFTY29DEC2652000PE", "NFO", "INR", "1", "-500")
	b.core.now = b.now
	sum := b.core.reckon(day, "INR")
	if !sum.loss.Equal(dec("500")) {
		t.Errorf("the loss is %s", sum.loss)
	}
	var names []string
	for _, ref := range sum.others {
		names = append(names, ref.Symbol)
	}
	if !slices.Equal(names, []string{"BTCUSDFUT", "GOLD05FEB27FUT"}) {
		t.Errorf("not counted: %v", names)
	}
}

// The server says what a point of a perpetual is worth only with the position. The loss
// counts backwards then.
func TestLossOfAPerpetual(t *testing.T) {
	b := newBench(t, withStart(Start{Symbol: "BTCUSDFUT", Exchange: "CRYPTO", Protection: ptr(protection("5%", "", ""))}))
	b.turnOn()
	b.press(perp, trade.Buy)
	b.wait(4)
	b.price(perp, "59000")
	b.wait(1)
	day := b.core.days[trade.ModeLive]
	check := func(loss string, others int) {
		t.Helper()
		b.core.now = b.now
		if sum := b.core.reckon(day, "USD"); !sum.loss.Equal(dec(loss)) || len(sum.others) != others {
			b.fail("the loss is %s and not counted is %v, want %s and %d", sum.loss, sum.others, loss, others)
		}
	}
	check("0", 0) // it can still come
	b.wait(8)
	check("0", 1)
	b.server.pointValue = dec("0.001")
	b.wait(3)
	held := b.server.account().held(perp)
	check(held.Mul(dec("1000.1")).Mul(dec("0.001")).String(), 0) // the bid, where its stop looks
}

// Prices read from the order book are rounded to two decimals. In a contract with a smaller
// tick they are useless, also for the loss: the quote at the fill counts then.
func TestLossWithASmallTick(t *testing.T) {
	for name, push := range map[string]bool{"with order updates": true, "without them": false} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t, with(func(b *bench) {
				b.server.setPrice(tiny, dec("0.1249"))
				b.server.rounds, b.server.pointValue = true, dec("1")
				b.server.fates = func(string) fate { return fate{noPush: !push} }
				b.cfg.Start = Start{Symbol: tiny.Symbol, Exchange: tiny.Exchange, Lots: 10, Protection: ptr(protection("20%", "", ""))}
			}))
			b.wait(1)
			b.send(SetLimit{Mode: trade.ModeLive, Amount: dec("0.05"), Currency: b.limit().Currency})
			b.turnOn()
			b.press(tiny, trade.Buy)
			b.wait(3)
			b.price(tiny, "0.1152")
			b.wait(12)
			b.wantLimit(LimitLocked)
			b.close(tiny)
			b.wait(5)
			if loss := b.limit().Loss; loss.Decimal.LessThan(dec("0.09")) || loss.Decimal.GreaterThan(dec("0.11")) {
				b.fail("the loss is %s", loss.Decimal)
			}
			b.wantNothingBroken()
		})
	}
}

// What a cancelled limit entry turns out to have filled counts from its fill price, and not
// from the price at which it was noticed.
func TestLossOfAPartThatAppearsLate(t *testing.T) {
	for name, noPrice := range map[string]bool{"the trade book names the price": false, "only the position book does": true} {
		t.Run(name, func(t *testing.T) {
			b := newLossBench(t)
			b.server.noFlatRows, b.server.lateTrades = true, secs(15)
			b.limits("2%")
			b.send(ChangeLots{By: 1})
			b.turnOn()
			b.limited("400")
			b.next(fate{parts: []float64{0.5}, bookLag: secs(15), noFilled: true, zeroFilled: true, noPush: true, noPrice: noPrice})
			b.buy()
			b.wait(8)
			b.wantTold(1, "as far as the books show")
			b.price(call, "93")
			b.until("it is there and the loss is counted", func() bool { return b.limit().State == LimitChecking })
			b.wantHeld(call, 65)
			b.wait(12)
			b.wantLimit(LimitLocked)
			if loss := b.limit().Loss.Decimal; !loss.Equal(dec("458.25")) {
				b.fail("the loss is %s, and the entry %s", loss, b.contract(call).entry)
			}
		})
	}
}

// The same for a coin, whose fill only the wallet shows.
func TestLossOfCoinsThatAppearLate(t *testing.T) {
	b := newBench(t, withStart(Start{Symbol: coin.Symbol, Exchange: coin.Exchange, Product: market.ProductNRML, Lots: 10, Protection: ptr(protection("40%", "", ""))}))
	b.server.wallet[coin] = dec("1")
	b.limits("2%")
	b.turnOn()
	b.wait(4)
	b.limited("100")
	b.server.lateWallet, b.server.lateTrades = secs(20), secs(20)
	b.next(fate{parts: []float64{0.5}, noFilled: true, zeroFilled: true, noPush: true})
	b.press(coin, trade.Buy)
	b.wait(3)
	b.price(coin, "4600000")
	b.wait(45)
	b.wantLimit(LimitLocked)
	if loss := b.limit().Loss.Decimal; loss.LessThan(dec("199")) || loss.GreaterThan(dec("201")) {
		b.fail("the loss is %s", loss)
	}
}

// The answer to an entry is lost and no order book can be read for a while, or no trade book
// ever. The average in the position book is the price of the order then, on the screen and in
// the count.
func TestLossWithThePriceOfThePositionBook(t *testing.T) {
	t.Run("the order was not found", func(t *testing.T) {
		b := newLossBench(t)
		b.turnOn()
		b.limited("400")
		b.server.noOrders = true
		b.next(fate{unknown: true, noPush: true, fillsAt: secs(0.01)})
		b.buy()
		b.wait(1)
		b.price(call, "93")
		b.wait(12)
		b.server.noOrders = false
		b.wait(20)
		b.wantLimit(LimitLocked)
		if loss := b.limit().Loss.Decimal; !loss.Equal(dec("455")) {
			b.fail("the loss is %s, and the entry %s", loss, b.contract(call).entry)
		}
	})
	t.Run("no trades", func(t *testing.T) {
		b := newLossBench(t)
		b.limits("2%")
		b.send(ChangeLots{By: 1})
		b.turnOn()
		b.limited("400")
		b.server.badTrades = true
		b.next(fate{parts: []float64{0.5}, noPush: true})
		b.buy()
		b.wait(1)
		b.price(call, "93")
		b.wait(20)
		b.wantLimit(LimitLocked)
		if loss := b.limit().Loss.Decimal; !loss.Equal(dec("458.25")) {
			b.fail("the loss is %s, and the entry %s", loss, b.contract(call).entry)
		}
	})
}

// The answer to a close is lost, and the order book that names it is slow. The price has
// fallen by then, but the close had filled before. That must not end the day.
func TestLossOfACloseThatIsNamedLater(t *testing.T) {
	for _, slow := range []float64{0, 2, 4} {
		b := newLossBench(t)
		b.hold()
		b.limited("400")
		b.server.slowOrders = secs(slow)
		b.next(fate{unknown: true, noPush: true, fillsAt: secs(0.01)})
		b.close(call)
		b.wait(0.2)
		b.price(call, "93")
		b.wait(1)
		if why := b.core.limitWhy(); b.limit().State == LimitChecking && why == "" {
			b.fail("an entry could leave while it is checked")
		}
		b.wait(24)
		b.wantLimit(LimitCounting)
		if loss := b.limit().Loss; !loss.Valid || !loss.Decimal.IsZero() {
			b.fail("the loss is %+v", loss)
		}
	}
}

// The average that a broker names is the price of the newest position, or it holds what
// earlier trades of the day made or lost as well. Taken for the price of an order, the second
// kind would count them twice: a loss would stay hidden, or a day end too early.
func TestLossWithAnAverageOfTheWholeDay(t *testing.T) {
	for _, test := range []struct{ sold, average, limit, loss string }{
		{"108", "108.05", "400", "461.5"}, // won 516.75 before, and 978.25 are lost now
		{"108", "100.1", "400", "461.5"},
		{"93", "93.05", "900", "461.5"}, // lost 458.25 before, and 3.25 now
		{"93", "100.1", "900", "461.5"},
	} {
		b := newLossBench(t)
		b.limits("2%")
		b.hold()
		b.limited(test.limit)
		b.price(call, test.sold)
		b.wait(1)
		b.close(call)
		b.wait(3)
		b.send(ChangeLots{By: 1})
		b.server.badTrades = true
		b.next(fate{parts: []float64{0.5}, noPush: true})
		b.buy()
		b.wait(0.5)
		b.server.averages = map[market.Ref]decimal.Decimal{call: dec(test.average)}
		b.wait(0.5)
		b.price(call, "93")
		b.wait(20)
		if loss := b.limit().Loss.Decimal; !loss.Equal(dec(test.loss)) || b.limit().State != map[string]LimitState{"400": LimitLocked, "900": LimitCounting}[test.limit] {
			b.fail("the loss is %s, want %s: %+v", loss, test.loss, b.limit())
		}
	}
}

// The trade book tells how much of a limit entry has filled, but its price is rounded to two
// decimals. In a contract with a smaller tick that would be a loss where there is none, and a
// stop in the wrong place.
func TestLimitEntryWithASmallTick(t *testing.T) {
	b := newBench(t, with(func(b *bench) {
		b.server.setPrice(tiny, dec("0.1149"))
		b.server.rounds, b.server.pointValue = true, dec("1")
		b.cfg.Start = Start{Symbol: tiny.Symbol, Exchange: tiny.Exchange, Lots: 10, Protection: ptr(protection("20%", "", ""))}
	}))
	b.wait(1)
	b.limits("2%")
	b.send(SetLimit{Mode: trade.ModeLive, Amount: dec("0.02"), Currency: b.limit().Currency})
	b.turnOn()
	b.next(fate{parts: []float64{0.5}, noFilled: true, zeroFilled: true, noPush: true})
	b.press(tiny, trade.Buy)
	b.wait(15)
	a := b.contract(tiny)
	if a == nil || a.here.IsZero() || !a.approx || a.entry.Sub(dec("0.115")).Abs().GreaterThan(dec("0.0002")) {
		b.fail("the entry is %+v", a)
	}
	b.wantLimit(LimitCounting)
	if loss := b.limit().Loss.Decimal; loss.GreaterThan(dec("0.002")) {
		b.fail("the loss is %s", loss)
	}
}

// The answer to a close is lost, and another program sells the same contract. Its row fits a
// close, which has no quantity of its own, but its price is not the one of the close.
func TestLossOfACloseBesideAnotherSale(t *testing.T) {
	for _, first := range []bool{true, false} {
		b := newLossBench(t)
		b.hold()
		b.limited("400")
		b.server.slowOrders = secs(2)
		b.next(fate{unknown: true, noPush: true, fillsAt: secs(0.01)})
		b.close(call)
		b.wait(0.2)
		account := b.server.account()
		foreign := &simOrder{Order: account.orders[len(account.orders)-1].Order, mode: b.server.mode, meant: b.server.mode, fate: fate{noPush: true}}
		foreign.ID, foreign.Quantity, foreign.Filled, foreign.AveragePrice = "foreign", dec("130"), decimal.NewNullDecimal(dec("130")), dec("120")
		if first {
			account.orders = slices.Insert(account.orders, 0, foreign)
		} else {
			account.orders = append(account.orders, foreign)
		}
		b.wait(25)
		b.wantLimit(LimitCounting)
		if loss := b.limit().Loss; !loss.Valid || !loss.Decimal.IsZero() {
			b.fail("the loss is %+v", loss)
		}
	}
}
