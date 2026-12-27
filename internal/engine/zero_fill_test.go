package engine

import (
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// Some brokers say of a cancelled order that nothing has filled, whatever has. A position
// shows up in the position book all the same. A coin does not: its row is the wallet, and
// nobody else would ever say that these coins were bought here. All of these are market
// orders, found by the random test (seeds 20641, 21724, 22626 and 23093).

// cancelledAsZero lets a market entry of 0.0004 rest with this part of it filled, and
// cancels it.
func cancelledAsZero(t *testing.T, f fate) *bench {
	b := coins(t)
	b.send(SetProtection{Protection: protection("10%", "", "")})
	b.next(f)
	b.press(coin, trade.Buy)
	b.wait(1)
	b.send(CancelAll{PressedAt: b.now})
	return b
}

func TestCoinsOfACancelledEntryThatReportsZero(t *testing.T) {
	for name, f := range map[string]fate{
		"a part was reported before":  {parts: []float64{0.5}, early: true}, // the update with the 0 comes first
		"only the status reported it": {parts: []float64{0.5}, noPush: true},
	} {
		t.Run(name, func(t *testing.T) {
			f.zeroFilled = true
			b := cancelledAsZero(t, f)
			b.wait(5)
			b.wantHeld(coin, 0.0002)
			b.wantMine(coin, 0.0002)
			if s := b.stop(coin); s.State != StopWorking && s.State != StopProvisional {
				b.fail("the stop is %+v", s)
			}
			b.close(coin)
			b.wait(5)
			b.wantHeld(coin, 0)
			b.wantMine(coin, 0)
		})
	}
}

// Nobody had said yet that a part has filled when the broker says 0.
func TestCoinsBoughtAtTheMomentOfTheCancel(t *testing.T) {
	b := cancelledAsZero(t, fate{parts: []float64{}, zeroFilled: true, noPush: true, ending: 700 * time.Millisecond})
	b.wait(0.6)
	orders := b.server.account().orders
	b.server.fill(orders[len(orders)-1], dec("0.0001"))
	b.wait(6)
	b.wantHeld(coin, 0.0001)
	b.wantMine(coin, 0.0001)
	b.close(coin)
	b.wait(5)
	b.wantHeld(coin, 0)
}

// The same for a sale: what is known to be sold must not be sold again, because the wallet
// also holds coins that were not bought here.
func TestCoinsOfACancelledSaleThatReportsZero(t *testing.T) {
	b := coins(t)
	b.press(coin, trade.Buy)
	b.wait(3)
	b.next(fate{parts: []float64{0.5}, zeroFilled: true, early: true})
	b.close(coin)
	b.wait(15)
	b.wantHeld(coin, 0)
	b.wantMine(coin, 0)
	b.wantNoAlarm()
}
