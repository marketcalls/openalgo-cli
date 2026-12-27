package e2e

import (
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// Entries as limit orders, with every way in which brokers report what has filled.

var brokers = map[string]func(*fakeoa.Behavior){
	"that reports all":         func(*fakeoa.Behavior) {},
	"that reports 0":           func(b *fakeoa.Behavior) { b.ZeroFilled = true },
	"that leaves it out":       func(b *fakeoa.Behavior) { b.HideFilled = true },
	"without updates":          func(b *fakeoa.Behavior) { b.Updates.Off, b.ZeroFilled = true, true },
	"with a book that is late": func(b *fakeoa.Behavior) { b.Updates.Off, b.HideFilled, b.BookDelay = true, true, 4*time.Second },
}

func playLimits(t *testing.T, cases []kase, test func(r *rig)) {
	for name, behave := range brokers {
		t.Run("a broker "+name, func(t *testing.T) {
			play(t, cases, func(r *rig) {
				r.server.Behave(behave)
				r.limits("2%")
				test(r)
			})
		})
	}
}

// limits makes the entries limit orders and turns scalping on.
func (r *rig) limits(limit string) {
	r.t.Helper()
	r.send(engine.SetEntryCap{Cap: offset(limit)})
	r.wait(0.1)
	r.on()
}

func (r *rig) lastOrder() trade.Order {
	r.t.Helper()
	orders := r.server.Orders(r.kase.mode)
	if len(orders) == 0 {
		r.fail("there is no order")
	}
	return orders[len(orders)-1].Order
}

func TestLimitEntryThatFills(t *testing.T) {
	play(t, []kase{option, sandbox, stock, perpetual}, func(r *rig) {
		r.limits("2%")
		r.buy()
		r.wait(5)
		r.wantHeld(r.kase.size)
		r.wantStop(engine.StopWorking)
		if o := r.lastOrder(); o.PriceType != trade.PriceLimit || r.sent("/cancelorder") != 0 {
			r.fail("the order is %+v", o)
		}
		r.close()
		r.wait(12)
		r.wantHeld("0")
		r.wantNoAlarm()
	})
}

func TestNoLimitEntryInACoin(t *testing.T) {
	play(t, []kase{coin}, func(r *rig) {
		r.limits("2%")
		r.buy()
		r.wait(5)
		r.wantMessage("limit entries are not possible in a coin yet")
		if n := len(r.server.Orders(r.kase.mode)); n != 0 {
			r.fail("%d orders were sent", n)
		}
	})
}

func TestLimitEntryThatDoesNotFill(t *testing.T) {
	playLimits(t, []kase{twoLots, perpetual}, func(r *rig) {
		r.server.Plan(fakeoa.NeverFilled())
		r.buy()
		r.wait(1.5)
		if n := r.sent("/cancelorder"); n != 0 {
			r.fail("%d cancels were sent too early", n)
		}
		r.wait(8)
		if o := r.lastOrder(); o.Status != trade.OrderCancelled {
			r.fail("the order is %+v", o)
		}
		r.wantMessage("nothing filled")
		r.wantHeld("0")
		r.wantNoAlarm()
	})
}

func TestLimitEntryThatFillsInPart(t *testing.T) {
	playLimits(t, []kase{twoLots}, func(r *rig) {
		r.server.Plan(fakeoa.PartlyFilled("65"))
		r.buy()
		r.wait(9)
		r.wantHeld("65")
		if stop := r.wantStop(engine.StopWorking); !stop.StopPrice.Equal(dec("90.045")) {
			r.fail("the stop is %+v", stop)
		}
		r.wantMessage("65 of 130 filled, the rest was cancelled")
		r.wantNoAlarm()
		r.move("0.85")
		r.wait(8)
		r.wantHeld("0")
		r.wantSent(1, 1)
	})
}

func TestLimitEntryThatFillsWhileItIsCancelled(t *testing.T) {
	playLimits(t, []kase{twoLots}, func(r *rig) {
		r.server.Behave(func(b *fakeoa.Behavior) { b.CancelDelay = time.Second })
		r.server.Plan(fakeoa.PartlyFilled("65"))
		r.buy()
		r.wait(2.4)
		r.server.FillPart(r.kase.mode, r.lastOrder().ID, "65")
		r.wait(8)
		r.wantHeld("130")
		r.wantStop(engine.StopWorking)
		r.wantNoAlarm()
	})
}

func TestLimitEntryThatCannotBeCancelled(t *testing.T) {
	play(t, []kase{twoLots}, func(r *rig) {
		r.server.Behave(func(b *fakeoa.Behavior) { b.IgnoreCancels = true })
		r.limits("2%")
		r.server.Plan(fakeoa.PartlyFilled("65"))
		r.buy()
		r.wait(8)
		r.wantHeld("65")
		r.wantStop(engine.StopProvisional) // its price can still change
		r.wantAlarm(engine.AlarmNotCancelled)
		r.server.Expire(r.kase.mode, r.lastOrder().ID)
		r.wait(3)
		r.wantNoAlarm()
	})
}

// The rest of the entry is the best bid. A close that left first would trade with it.
func TestExitsPastTheRestOfALimitEntry(t *testing.T) {
	for name, exit := range map[string]func(r *rig){
		"x":  (*rig).close,
		"F6": func(r *rig) { r.send(engine.CloseAll{PressedAt: time.Now()}) },
		"stop": func(r *rig) {
			r.server.SetPrice(r.kase.ref, fakeoa.Price{Last: dec("85"), Bid: dec("84.95"), Ask: dec("103")})
		},
		"target": func(r *rig) { r.server.Move(r.kase.ref, "112") },
	} {
		t.Run(name, func(t *testing.T) {
			playLimits(t, []kase{twoLots}, func(r *rig) {
				r.server.Plan(fakeoa.PartlyFilled("65"))
				r.buy()
				r.wait(1)
				r.protect("10%", "10%", "")
				if held := r.held(r.kase.mode); !held.Equal(dec("65")) {
					r.fail("held is %s", held)
				}
				exit(r)
				r.wait(0.5)
				if held := r.held(r.kase.mode); !held.IsZero() && !strings.Contains(r.t.Name(), "late") {
					r.fail("after the exit %s are held", held)
				}
				if n := len(r.server.Trades(r.kase.mode)); n > 2 {
					r.fail("%d trades: the close has met the rest of the entry", n)
				}
				r.wait(14) // a server with a late book finds nothing to close at first
				r.wantHeld("0")
				r.wait(40) // and there it takes a while to be sure that it is closed
				r.wantHeld("0")
				if n := r.sent("/placeorder"); n != 1 {
					r.fail("%d plain orders were sent", n)
				}
				r.wantNoAlarm()
			})
		})
	}
}

func TestReverseWithLimitEntries(t *testing.T) {
	playLimits(t, []kase{option}, func(r *rig) {
		r.buy()
		r.wait(9)
		r.server.Plan(fakeoa.Plan{}, fakeoa.NeverFilled())
		r.reverse()
		r.wait(12)
		r.wantHeld("0")
		if strings.Contains(r.t.Name(), "late") {
			r.wantMessage("will be closed but not reversed: the close took longer than 3 seconds")
		} else {
			r.wantMessage("is closed, but not reversed: nothing filled")
		}
		r.wantNoAlarm()
	})
}

func TestCrashWithALimitEntryOpen(t *testing.T) {
	playLimits(t, []kase{twoLots}, func(r *rig) {
		r.server.Plan(fakeoa.PartlyFilled("65"))
		r.buy()
		r.wait(1)
		r.crash()
		r.wait(10)
		if o := r.lastOrder(); o.Status != trade.OrderOpen {
			r.fail("the order is %+v", o)
		}
		r.boot()
		r.wait(8)
		if o := r.lastOrder(); o.Status != trade.OrderCancelled {
			r.fail("the order is %+v", o)
		}
		r.wantHeld("65")
		r.wantStop(engine.StopWorking)
		r.wantSent(1, 0)
		r.wantNoAlarm()
	})
}

// SIGTERM and a closed window: one cancel still leaves.
func TestEndWithALimitEntryOpen(t *testing.T) {
	for name, slow := range map[string]time.Duration{"accepted": 0, "without an answer yet": time.Second} {
		t.Run(name, func(t *testing.T) {
			play(t, []kase{twoLots}, func(r *rig) {
				r.limits("2%")
				r.server.Plan(fakeoa.NeverFilled())
				if slow > 0 {
					r.server.Inject("/placeorder", fakeoa.Slow(slow))
				}
				r.buy()
				r.wait(0.3)
				begun := time.Now()
				r.stop()
				if took := time.Since(begun); took > 3*time.Second {
					r.t.Errorf("the end took %v", took)
				}
				if o := r.lastOrder(); o.Status != trade.OrderCancelled {
					r.t.Errorf("the order is %+v", o)
				}
				if n := r.sent("/cancelorder"); n != 1 {
					r.t.Errorf("%d cancels were sent", n)
				}
			})
		})
	}
}

// The sandbox goes by the last price, never by bid and ask.
func TestLimitEntryInTheSandbox(t *testing.T) {
	play(t, []kase{sandbox}, func(r *rig) {
		r.limits("2%")
		price := fakeoa.Price{Last: dec("105"), Bid: dec("99.95"), Ask: dec("100.05")}
		r.server.SetPrice(r.kase.ref, price)
		r.wait(1.2) // a jump is not believed at once
		r.buy()
		r.wait(4)
		r.wantHeld("0")
		if o := r.lastOrder(); o.Status != trade.OrderCancelled {
			r.fail("the order is %+v", o)
		}
		r.wantMessage("nothing filled up to 102.05, the order was cancelled")
		price.Last = dec("100")
		r.server.SetPrice(r.kase.ref, price)
		r.wait(1.2)
		r.buy()
		r.wait(4)
		r.wantHeld("65")
		r.wantStop(engine.StopWorking)
		if strings.Contains(r.log.String(), "as far as the books show") {
			r.fail("the 0 of the sandbox was doubted")
		}
	})
}
