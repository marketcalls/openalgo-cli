package e2e

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// Two exchanges list the same contract symbol at another price and in another
// size. A position on one must never get the price, the stop or the close of the
// other, also after a crash.
func TestTheSameSymbolOnTwoExchanges(t *testing.T) {
	first := kase{fakeoa.GoldCall, trade.ModeLive, 1, "100", "1000"}
	second := kase{fakeoa.OtherGoldCall, trade.ModeLive, 1, "10", "36000"}
	for name, falls := range map[string]kase{"the first falls": first, "the second falls": second} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			synctest.Test(t, func(t *testing.T) {
				r := &rig{t: t, kase: first, server: fakeoa.New(fakeoa.Config{Contracts: fakeoa.SameNames()}), dir: dir, log: &logLines{}, naked: map[trade.Mode]time.Time{}}
				stop, stopped := make(chan struct{}), make(chan struct{})
				go func() {
					defer close(stopped)
					r.every(250*time.Millisecond, stop, func() {
						for _, k := range []kase{first, second} {
							r.server.SetPrice(k.ref, r.server.Price(k.ref))
						}
					})
				}()
				defer func() {
					close(stop)
					<-stopped
					r.stop()
					r.server.Close()
				}()

				open := func(k kase, strike string) {
					t.Helper()
					r.kase = k
					expiry := market.Date{Year: 2027, Month: time.January, Day: 29}
					r.send(engine.Choose{Symbol: "GOLD", Exchange: k.ref.Exchange, Expiry: expiry})
					r.wait(2)
					s := r.engine.Snapshot()
					if s.Setup.Exchange != k.ref.Exchange || s.Ladder == nil || !s.Ladder.Strike.Equal(dec(strike)) {
						r.fail("the setup is %+v", s.Setup)
					}
				}
				both := func() {
					t.Helper()
					for _, k := range []kase{first, second} {
						r.kase = k
						r.wantHeld(k.size)
						entry, distance := dec(k.last), dec(k.last).Div(dec("10"))
						if s := r.wantStop(engine.StopWorking); s.StopPrice.Sub(entry.Sub(distance)).Abs().GreaterThan(dec("2")) {
							r.fail("the stop of %s is %+v", k.ref.Name(), s)
						}
					}
				}

				r.boot()
				open(first, "125500")
				r.on()
				r.buy()
				r.wait(3)
				open(second, "161500")
				r.on()
				r.send(engine.MoveStrike{Steps: -3})
				r.wait(1)
				r.buy()
				r.wait(3)
				both()
				r.crash()
				r.boot()
				r.wait(3)
				both()

				r.kase = falls
				r.move("0.85")
				r.wait(8)
				for _, k := range []kase{first, second} {
					r.kase = k
					if k == falls {
						r.wantHeld("0")
					} else {
						r.wantHeld(k.size)
						r.wantStop(engine.StopWorking)
					}
				}
				r.wantSent(2, 1)
				r.wantNoAlarm()
			})
		})
	}
}
