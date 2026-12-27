package engine

import (
	"fmt"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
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
