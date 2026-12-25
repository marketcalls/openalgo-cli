package e2e

import (
	"slices"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

var (
	everywhere = []kase{option, sandbox, stock, perpetual, coin}
	contracts  = []kase{option, sandbox, stock, perpetual} // everything with a position book
	live       = []kase{option, stock, perpetual}
)

// times returns the size of a number of presses.
func (k kase) times(n int64) string { return dec(k.size).Mul(decimal.NewFromInt(n)).String() }

// ---------------------------------------------------------------------------
// Entries and exits
// ---------------------------------------------------------------------------

func TestEntriesTappedFast(t *testing.T) {
	play(t, everywhere, func(r *rig) {
		r.on()
		for range 4 {
			r.buy()
			r.wait(0.12)
		}
		r.wait(4)
		r.wantHeld(r.kase.times(4))
		r.wantStop(engine.StopWorking)
		r.buy() // above the limit of four presses
		r.wait(2)
		r.wantSent(4, 0)
		r.wantMessage("limit")
		r.close()
		r.wait(6)
		r.wantHeld("0")
		r.wantNoAlarm()
	})
}

// A slow server: only the presses whose turn comes in time are sent, and the
// others are reported.
func TestEntriesTappedFastAtASlowServer(t *testing.T) {
	play(t, contracts, func(r *rig) {
		r.on()
		r.server.Inject("/placeorder", fakeoa.Slow(600*time.Millisecond), fakeoa.Slow(600*time.Millisecond))
		for range 3 {
			r.buy()
			r.wait(0.05)
		}
		r.wait(5)
		if n := r.sent("/placeorder"); n != 2 {
			r.fail("%d orders were sent, want 2", n)
		}
		r.wantMessage("press again")
		r.wantHeld(r.kase.times(2))
	})
}

func TestEntryAndExitAtOnce(t *testing.T) {
	play(t, everywhere, func(r *rig) {
		r.on()
		r.server.Inject("/placeorder", fakeoa.Slow(400*time.Millisecond)) // filled long before the reply
		r.buy()
		r.wait(0.1)
		r.close()
		r.wait(10)
		r.wantHeld("0")
		r.wantNoAlarm()
	})
}

func TestExitWhileAnEntryIsInFlight(t *testing.T) {
	play(t, everywhere, func(r *rig) {
		r.open()
		r.server.Plan(fakeoa.Plan{Delay: 1200 * time.Millisecond}) // the second entry fills late
		r.buy()
		r.wait(0.4)
		r.close()
		r.wait(15)
		r.wantHeld("0")
		r.wantNoAlarm()
	})
}

func TestExitCancelsAnEntryThatNeverFills(t *testing.T) {
	play(t, everywhere, func(r *rig) {
		r.open()
		r.server.Plan(fakeoa.NeverFilled())
		r.buy()
		r.wait(0.4)
		r.close()
		r.wait(15)
		r.wantHeld("0")
		r.wantNoAlarm()
	})
}

func TestStopTargetAndTrail(t *testing.T) {
	for name, test := range map[string]struct {
		stop, target, trail string
		moves               []string
		fires               string
	}{
		"stop":   {"5%", "", "", []string{"0.97", "0.96"}, "stop"},
		"target": {"5%", "8%", "", []string{"1.04", "1.05"}, "target"},
		// Up by a tenth, and back by six hundredths: above the entry, but below the
		// stop that followed.
		"trail": {"5%", "", "4%", []string{"1.1", "0.94"}, "stop"},
	} {
		t.Run(name, func(t *testing.T) {
			play(t, everywhere, func(r *rig) {
				r.open()
				r.protect(test.stop, test.target, test.trail)
				r.move(test.moves[0])
				r.wait(2)
				r.wantHeld(r.kase.size)
				r.move(test.moves[1])
				r.wait(8)
				r.wantHeld("0")
				r.wantMessage(test.fires)
				r.wantNoAlarm()
			})
		})
	}
}

func TestStopOfAShortPosition(t *testing.T) {
	play(t, contracts, func(r *rig) {
		r.on()
		r.sell()
		r.wait(3)
		r.wantHeld("-" + r.kase.size)
		r.move("1.12")
		r.wait(8)
		r.wantHeld("0")
	})
}

func TestHalfAndThenTheStop(t *testing.T) {
	double := []kase{twoLots, {fakeoa.Call, trade.ModeSandbox, 2, "130", "100"}, stock, perpetual, coin}
	play(t, double, func(r *rig) {
		r.open()
		r.half()
		r.wait(0.3)
		r.move("0.85") // while the half is still being worked into the position
		r.wait(12)
		r.wantHeld("0")
		r.wantNoAlarm()
	})
}

func TestReverse(t *testing.T) {
	play(t, contracts, func(r *rig) {
		r.open()
		r.reverse()
		r.wait(8)
		r.wantHeld("-" + r.kase.size)
		if s := r.wantStop(engine.StopWorking); !s.StopPrice.GreaterThan(r.server.Price(r.kase.ref).Last) {
			r.fail("the stop of the short position is at %s", s.StopPrice)
		}
		r.wantSent(2, 1)
	})
}

// sellElsewhere closes the position with another program.
func (r *rig) sellElsewhere() {
	product := market.ProductNRML
	if r.kase == stock {
		product = market.ProductMIS
	}
	r.server.TradeElsewhere(r.kase.mode, r.kase.ref, product, trade.Sell, r.kase.size)
}

// The position was closed by another program a moment before the close of a
// reverse gets there. It finds nothing, and then nothing may be opened.
func TestReverseOfAPositionThatIsAlreadyClosed(t *testing.T) {
	for name, behavior := range map[string]fakeoa.Behavior{
		"plain":                 {},
		"flat is an error":      {FlatIsError: true},
		"flat rows are missing": {HideFlatRows: true},
	} {
		t.Run(name, func(t *testing.T) {
			play(t, contracts, func(r *rig) {
				r.open()
				r.server.Behave(func(b *fakeoa.Behavior) { *b = behavior })
				r.server.Inject("/placesmartorder", fakeoa.Late(100*time.Millisecond))
				r.reverse()
				r.wait(0.05)
				r.sellElsewhere()
				r.wait(25)
				if behavior.HideFlatRows {
					// A row that is missing proves nothing, so the trader is asked.
					r.answer(engine.AskNotReported, engine.AnswerYes)
					r.wait(1)
				}
				r.wantHeld("0")
				r.wantSent(1, r.sent("/placesmartorder")) // the entry was not sent
			})
		})
	}
}

// The same with a position book that is late: the server sells what the other
// program has sold already. Nobody can prevent that, so there is an alarm, and x
// closes what the server then shows.
func TestCloseCrossedByAnotherProgram(t *testing.T) {
	play(t, live, func(r *rig) {
		r.open()
		r.server.Behave(func(b *fakeoa.Behavior) { b.BookDelay = 1500 * time.Millisecond })
		r.reverse()
		r.sellElsewhere()
		r.wait(8)
		r.wantAlarm(engine.AlarmPositionLate)
		if held := r.held(r.kase.mode); !held.IsNegative() {
			r.fail("the account holds %s", held)
		}
		r.close()
		r.wait(12)
		r.wantHeld("0")
		r.wantNoAlarm()
	})
}

func TestEntryThatFillsInPart(t *testing.T) {
	cases := []kase{twoLots, {fakeoa.Call, trade.ModeSandbox, 2, "130", "100"}, stock, perpetual, coin}
	parts := map[string]string{"130": "65", "10": "4", "2": "1", "0.001": "0.0004"}
	play(t, cases, func(r *rig) {
		part := parts[r.kase.size]
		r.on()
		r.server.Plan(fakeoa.PartlyFilled(part))
		r.buy()
		r.wait(3)
		if s, _ := r.position(); s.Stop.State != engine.StopWorking && s.Stop.State != engine.StopProvisional {
			r.fail("the part that filled has no stop: %+v", s.Stop)
		}
		if held := r.held(r.kase.mode); r.kase != coin && !held.Equal(dec(part)) {
			r.fail("the account holds %s, want %s", held, part)
		}
		r.move("0.85") // the stop closes what there is, and the rest must not fill
		r.wait(15)
		r.wantHeld("0")
		r.wantNoAlarm()
	})
}

// ---------------------------------------------------------------------------
// Replies that never come, or say nothing
// ---------------------------------------------------------------------------

var lost = map[string]fakeoa.Fault{
	"500 after placing it":    fakeoa.ErrorAfter(),
	"500 without placing it":  fakeoa.ErrorBefore(),
	"the broker is silent":    fakeoa.Unanswered(),
	"no reply":                fakeoa.LostReply(),
	"the request is lost":     fakeoa.LostRequest(),
	"no order id":             {NoOrderID: true},
	"the reply takes 9 s":     fakeoa.Slow(9 * time.Second),
	"the request takes 2 s":   fakeoa.Late(2 * time.Second),
	"the request is refused":  fakeoa.RateLimited(),
	"the reply takes 34 s":    fakeoa.Slow(34 * time.Second),
	"an answer without sense": {Status: 200, Body: "<html>"},
}

func TestLostReplyToAnEntry(t *testing.T) {
	for name, fault := range lost {
		t.Run(name, func(t *testing.T) {
			play(t, everywhere, func(r *rig) {
				r.on()
				r.server.Inject("/placeorder", fault)
				r.buy()
				r.wait(14)
				held := r.held(r.kase.mode)
				if want := !fault.Ignore; want != held.IsPositive() {
					r.fail("the account holds %s", held)
				}
				if held.IsPositive() {
					r.wantHeld(r.kase.size)
					r.wantStop(engine.StopWorking)
				}
				if n := r.sent("/placeorder"); n != 1 {
					r.fail("the entry was sent %d times", n)
				}
				r.move("0.8")
				r.wait(12)
				r.wantHeld("0")
			})
		})
	}
}

func TestLostReplyToAnExit(t *testing.T) {
	for name, fault := range lost {
		t.Run(name, func(t *testing.T) {
			play(t, contracts, func(r *rig) {
				r.open()
				r.server.Inject("/placesmartorder", fault)
				r.move("0.85")
				r.wait(4)
				if fault.Delay > 3*time.Second && r.held(r.kase.mode).IsPositive() {
					r.fail("not closed")
				}
				r.wait(40)
				r.wantHeld("0")
				r.wantNoAlarm()
			})
		})
	}
}

// A coin is sold with a plain order, which is never sent again when its outcome
// is not known.
func TestLostReplyToASale(t *testing.T) {
	for name, fault := range lost {
		t.Run(name, func(t *testing.T) {
			play(t, []kase{coin}, func(r *rig) {
				r.open()
				r.server.Inject("/placeorder", fault)
				r.move("0.85")
				r.wait(45)
				switch {
				case fault.Ignore && fault.Status != 429:
					r.wantAlarm(engine.AlarmExitUnknown)
					r.wantSent(2, 0)
				default:
					r.wantHeld("0")
					r.wantNoAlarm()
				}
			})
		})
	}
}

// ---------------------------------------------------------------------------
// The position book
// ---------------------------------------------------------------------------

func TestLatePositionBook(t *testing.T) {
	for name, delay := range map[string]time.Duration{"a little": 700 * time.Millisecond, "two seconds": 2 * time.Second, "very late": 7 * time.Second} {
		t.Run(name, func(t *testing.T) {
			play(t, live, func(r *rig) {
				r.server.Behave(func(b *fakeoa.Behavior) { b.BookDelay = delay })
				r.on()
				r.buy()
				r.wait(12)
				r.wantHeld(r.kase.size)
				r.wantStop(engine.StopWorking)
				r.close()
				r.wait(1)
				r.close()
				r.wait(25)
				r.wantHeld("0")
				r.wantNoAlarm()
				if n := r.sent("/placeorder"); n != 1 {
					r.fail("%d entries", n)
				}
			})
		})
	}
}

// The server says that there are no positions, without an error. The stop must
// stay, and it must still work when the server finds the position again.
func TestEmptyPositionBook(t *testing.T) {
	play(t, contracts, func(r *rig) {
		r.open()
		r.server.Behave(func(b *fakeoa.Behavior) { b.EmptyBook = true })
		r.wait(8)
		r.wantStop(engine.StopWorking)
		r.wait(5)
		r.wantAlarm(engine.AlarmNotReported)
		r.answer(engine.AskNotReported, engine.AnswerNo)
		r.move("0.85") // the server finds nothing to close
		r.wait(10)
		r.wantHeld(r.kase.size)
		r.wantAlarm(engine.AlarmExitFailed)
		r.server.Behave(func(b *fakeoa.Behavior) { b.EmptyBook = false })
		r.wait(15)
		r.wantHeld("0")
		r.wantNoAlarm()
	})
}

// ---------------------------------------------------------------------------
// Approval, and the two modes
// ---------------------------------------------------------------------------

func TestEntryThatWaitsForApproval(t *testing.T) {
	play(t, contracts, func(r *rig) {
		r.on()
		r.server.SetSemiAuto(true)
		r.buy()
		r.wait(3)
		r.wantOff(engine.OffQueued)
		r.wantHeld("0")
		r.wantSent(1, 0)
		// Somebody approves it much later. It is recognized and protected.
		r.wait(20)
		if !r.server.Approve(r.server.Pending()[0].ID) {
			r.fail("not approved")
		}
		r.calm()
		r.wait(8)
		r.wantHeld(r.kase.size)
		r.wantStop(engine.StopWorking)
	})
}

func TestExitThatWaitsForApproval(t *testing.T) {
	play(t, contracts, func(r *rig) {
		r.open()
		r.server.SetSemiAuto(true)
		r.move("0.85")
		r.wait(2)
		r.wantAlarm(engine.AlarmExitQueued)
		r.wantOff(engine.OffQueued)
		r.close()
		r.wait(20)
		r.wantSent(1, 1) // never another one beside it
		if !r.server.Approve(r.server.Pending()[0].ID) {
			r.fail("not approved")
		}
		r.wait(8)
		r.wantHeld("0")
		r.wantNoAlarm()
	})
}

func other(mode trade.Mode) trade.Mode {
	if mode == trade.ModeLive {
		return trade.ModeSandbox
	}
	return trade.ModeLive
}

func TestModeChangesWhileAPositionIsOpen(t *testing.T) {
	play(t, contracts, func(r *rig) {
		r.open()
		r.server.SetMode(other(r.kase.mode))
		r.wait(6)
		r.wantOff(engine.OffModeChanged)
		r.wantAlarm(engine.AlarmModeChanged)
		sent := r.sent("/placesmartorder")
		r.move("0.85") // past the stop, which is frozen
		r.wait(6)
		if r.sent("/placesmartorder") != sent {
			r.fail("the exit was sent to the other mode")
		}
		r.server.SetMode(r.kase.mode)
		r.wait(8)
		r.wantHeld("0")
		r.wantNoAlarm()
	})
}

// The mode changes in the moment between the press and the order.
func TestEntryThatLandsInTheOtherMode(t *testing.T) {
	play(t, []kase{option, sandbox, stock}, func(r *rig) {
		r.on()
		r.server.Inject("/placeorder", fakeoa.Late(200*time.Millisecond))
		r.buy()
		r.wait(0.1)
		there := other(r.kase.mode)
		r.server.SetMode(there)
		r.wait(5)
		r.wantOff(engine.OffWrongMode)
		r.wantAlarm(engine.AlarmWrongMode)
		if held := r.held(there); !held.Equal(dec(r.kase.size)) {
			r.fail("%s holds %s", there, held)
		}
		r.wait(8)
		r.wantStop(engine.StopWorking)
		r.move("0.85")
		r.wait(8)
		if held := r.held(there); !held.IsZero() {
			r.fail("%s still holds %s", there, held)
		}
	})
}

func TestModeChangesDuringAnExit(t *testing.T) {
	for name, fault := range map[string]fakeoa.Fault{
		"after it was taken":  fakeoa.Slow(500 * time.Millisecond),
		"before it was taken": fakeoa.Late(500 * time.Millisecond),
	} {
		t.Run(name, func(t *testing.T) {
			play(t, contracts, func(r *rig) {
				r.open()
				r.server.Inject("/placesmartorder", fault)
				r.move("0.85")
				r.wait(0.2)
				r.server.SetMode(other(r.kase.mode))
				r.wait(12)
				if held := r.held(other(r.kase.mode)); !held.IsZero() {
					r.fail("the exit opened %s in the other mode", held)
				}
				r.server.SetMode(r.kase.mode)
				r.wait(15)
				r.wantHeld("0")
				r.wantNoAlarm()
			})
		})
	}
}

// ---------------------------------------------------------------------------
// The feed and the server
// ---------------------------------------------------------------------------

func TestFeedIsLost(t *testing.T) {
	for name, feed := range map[string]fakeoa.Feed{
		"the broker's feed is down": {BrokerDown: true},
		"the key is refused":        {RefuseKey: true},
		"it says nothing":           {Silent: true},
	} {
		t.Run(name, func(t *testing.T) {
			play(t, everywhere, func(r *rig) {
				r.open()
				r.server.Behave(func(b *fakeoa.Behavior) { b.Feed = feed })
				r.server.DropFeed(1012)
				r.wait(3)
				r.wantOff(engine.OffFeedLost)
				r.wait(5)
				r.move("0.85") // only a REST quote can tell
				r.wait(12)
				r.wantHeld("0")
			})
		})
	}
}

func TestFeedComesBack(t *testing.T) {
	play(t, contracts, func(r *rig) {
		r.open()
		r.server.DropFeed(0)
		r.wait(6)
		r.wantOff(engine.OffFeedLost)
		r.on()
		r.buy()
		r.wait(3)
		r.wantHeld(r.kase.times(2))
	})
}

func TestServerIsLost(t *testing.T) {
	play(t, contracts, func(r *rig) {
		r.open()
		r.server.Behave(func(b *fakeoa.Behavior) { b.Unreachable = true })
		r.server.DropFeed(0)
		r.wait(20)
		if r.engine.Snapshot().Activation.On {
			r.fail("scalping is still on")
		}
		r.wantAlarm(engine.AlarmNoPrice)
		r.move("0.85")
		r.wait(10)
		r.wantHeld(r.kase.size) // nothing can be done
		r.server.Behave(func(b *fakeoa.Behavior) { b.Unreachable = false })
		r.wait(20)
		r.wantHeld("0")
		r.wantNoAlarm()
	})
}

// ---------------------------------------------------------------------------
// The program ends, and starts again
// ---------------------------------------------------------------------------

func TestCrashWithAnEntryInFlight(t *testing.T) {
	for name, fault := range map[string]fakeoa.Fault{
		"taken":      fakeoa.Slow(5 * time.Second),
		"on its way": fakeoa.Late(2 * time.Second),
		"lost":       fakeoa.LostRequest(),
	} {
		t.Run(name, func(t *testing.T) {
			play(t, everywhere, func(r *rig) {
				r.on()
				r.server.Inject("/placeorder", fault)
				r.buy()
				r.wait(0.3)
				r.crash()
				r.wait(5)
				r.boot()
				r.wait(12)
				if fault.Ignore {
					r.wantHeld("0")
				} else {
					r.wantHeld(r.kase.size)
					r.wantStop(engine.StopWorking)
					r.move("0.85")
					r.wait(10)
					r.wantHeld("0")
				}
				bought := 0
				for _, o := range r.server.Orders(r.kase.mode) {
					if o.Side == trade.Buy {
						bought++
					}
				}
				if bought > 1 {
					r.fail("the entry was sent again")
				}
			})
		})
	}
}

func TestCrashWithAnExitInFlight(t *testing.T) {
	for name, fault := range map[string]fakeoa.Fault{"taken": fakeoa.Slow(5 * time.Second), "lost": fakeoa.LostRequest()} {
		t.Run(name, func(t *testing.T) {
			play(t, contracts, func(r *rig) {
				r.open()
				r.server.Inject("/placesmartorder", fault)
				r.move("0.85")
				r.wait(0.3)
				r.crash()
				r.wait(5)
				r.boot()
				if fault.Ignore {
					r.answer(engine.AskPastStop, engine.AnswerClose)
				}
				r.wait(40)
				r.wantHeld("0")
				r.wantNoAlarm()
			})
		})
	}
}

// The price goes through the stop while the program does not run.
func TestStopPassedWhileClosed(t *testing.T) {
	play(t, everywhere, func(r *rig) {
		r.open()
		r.stop()
		r.move("0.85")
		r.wait(30)
		r.boot()
		r.wantAlarm(engine.AlarmPastStop)
		r.wantHeld(r.kase.size) // it asks first
		r.answer(engine.AskPastStop, engine.AnswerClose)
		r.wait(8)
		r.wantHeld("0")
	})
}

// The position is closed and bought again at another price by another program
// while this one does not run. Its stop belongs to the old one.
func TestPositionBoughtAgainWhileClosed(t *testing.T) {
	play(t, []kase{option, twoLots, sandbox, stock, perpetual}, func(r *rig) {
		r.open()
		old := r.wantStop(engine.StopWorking).StopPrice
		r.stop()
		product := r.server.Orders(r.kase.mode)[0].Product
		r.server.TradeElsewhere(r.kase.mode, r.kase.ref, product, trade.Sell, r.kase.size)
		r.move("0.96")
		r.server.TradeElsewhere(r.kase.mode, r.kase.ref, product, trade.Buy, r.kase.size)
		r.wait(30)
		r.boot()
		r.answer(engine.AskSamePosition, engine.AnswerNew)
		r.wait(2)
		r.wantHeld(r.kase.size)
		if p, _ := r.position(); !p.Stop.StopPrice.LessThan(old) || !p.Here.IsZero() || !p.Entry.Equal(r.server.Position(r.kase.mode, r.kase.ref, product).Average) {
			r.fail("the position is %+v, want its stop below %s", p, old)
		}
		r.move("0.8")
		r.wait(8)
		r.wantHeld("0")
		r.wantNoAlarm()
	})
}

// leaveStop quits and leaves a stop order at the broker.
func (r *rig) leaveStop() trade.Order {
	r.t.Helper()
	r.send(engine.Quit{})
	r.answer(engine.AskQuit, engine.AnswerBrokerStop)
	r.until("the program to end", func() bool {
		select {
		case <-r.engine.Done():
			return true
		default:
			return false
		}
	})
	r.stop()
	orders := r.server.Orders(r.kase.mode)
	stop := orders[len(orders)-1]
	if stop.PriceType != trade.PriceStopMarket || stop.StatusText != "trigger pending" || !stop.Quantity.Equal(dec(r.kase.size)) {
		r.fail("the stop at the broker is %+v", stop)
	}
	return stop.Order
}

func (r *rig) status(id string) string {
	for _, o := range r.server.Orders(r.kase.mode) {
		if o.ID == id {
			return o.StatusText
		}
	}
	return "missing"
}

func TestStopLeftAtTheBroker(t *testing.T) {
	for name, then := range map[string]func(r *rig, stop trade.Order){
		"it fires while closed": func(r *rig, _ trade.Order) {
			r.move("0.85")
			r.wait(5)
			r.boot()
			r.wait(8)
		},
		"it fires after reopening": func(r *rig, _ trade.Order) {
			r.boot()
			r.wantStop(engine.StopAtBroker)
			r.move("0.85")
			r.wait(12)
			if n := r.sent("/placesmartorder"); n != 0 {
				r.fail("both stops acted")
			}
		},
		"closed by hand after reopening": func(r *rig, stop trade.Order) {
			r.boot()
			r.close()
			r.wait(10)
			if s := r.status(stop.ID); s != "cancelled" {
				r.fail("the stop at the broker is %s", s)
			}
		},
		"taken over": func(r *rig, stop trade.Order) {
			r.boot()
			r.protect("5%", "", "")
			r.wait(6)
			r.wantStop(engine.StopWorking)
			if s := r.status(stop.ID); s != "cancelled" {
				r.fail("the stop at the broker is %s", s)
			}
			r.move("0.94")
			r.wait(8)
		},
		"the position is closed elsewhere": func(r *rig, stop trade.Order) {
			r.boot()
			product := r.key().Product
			if product == "" {
				product = market.ProductNRML
			}
			r.server.TradeElsewhere(r.kase.mode, r.kase.ref, product, trade.Sell, r.kase.size)
			r.wait(12)
			if s := r.status(stop.ID); s != "cancelled" {
				r.fail("the stop at the broker is %s, and can open a position", s)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			play(t, contracts, func(r *rig) {
				r.open()
				then(r, r.leaveStop())
				r.wantHeld("0")
				r.wantNoAlarm()
			})
		})
	}
}

// Quitting can also close the position, or leave it alone.
func TestQuitWithAPosition(t *testing.T) {
	for _, answer := range []engine.Answer{engine.AnswerClose, engine.AnswerLeave} {
		t.Run(string(answer), func(t *testing.T) {
			play(t, everywhere, func(r *rig) {
				r.open()
				r.send(engine.Quit{})
				r.answer(engine.AskQuit, answer)
				<-r.engine.Done()
				r.set(false)
				if answer == engine.AnswerClose {
					r.wantHeld("0")
				} else {
					r.wantHeld(r.kase.size)
				}
			})
		})
	}
}

// Two windows: the second one only watches.
func TestSecondWindowNeverTrades(t *testing.T) {
	play(t, []kase{option}, func(r *rig) {
		r.open()
		first, end, wire := r.engine, r.end, r.line
		r.boot() // with the same state files
		second, endSecond := r.engine, r.end
		if second.Snapshot().HeldBy == nil {
			r.fail("the second window does not know of the first")
		}
		r.send(engine.TurnOn{Setup: second.Snapshot().Setup.Number})
		r.send(engine.ClosePosition{Key: r.key(), PressedAt: time.Now()})
		r.wait(2)
		r.wantSent(1, 0)
		endSecond()
		r.engine, r.end, r.line = first, end, wire
		r.move("0.85")
		r.wait(6)
		r.wantHeld("0")
		r.wantSent(1, 1)
	})
}

// Bad prices must not fire anything.
func TestBadPrice(t *testing.T) {
	play(t, everywhere, func(r *rig) {
		r.open()
		last := r.server.Price(r.kase.ref).Last
		for _, bad := range []fakeoa.Price{{}, {Last: last.Shift(-2), Bid: last.Shift(-2), Ask: last.Shift(-2)}, {Last: last.Neg()}} {
			r.server.SendPrice(r.kase.ref, bad)
			r.wait(2)
		}
		r.wantHeld(r.kase.size)
		r.wantStop(engine.StopWorking)
	})
}

// Some brokers send quotes without bid and ask, and order books without the last
// price. Both must arrive live: the stop runs on one, the trader reads the other.
func TestQuotesAndOrderBookThatComeApart(t *testing.T) {
	play(t, everywhere, func(r *rig) {
		r.server.Behave(func(b *fakeoa.Behavior) { b.Feed.Apart = true })
		stop := make(chan struct{})
		defer close(stop)
		go r.every(250*time.Millisecond, stop, func() { // the rest of the screen
			for _, ref := range []market.Ref{fakeoa.Call, fakeoa.Put, fakeoa.Index} {
				r.server.SetPrice(ref, r.server.Price(ref))
			}
		})
		r.open()
		r.protect("5%", "", "")
		r.wait(15)
		s := r.engine.Snapshot()
		i := slices.IndexFunc(s.Setup.Panels, func(p engine.Panel) bool { return p.Instrument.Ref == r.kase.ref })
		if i < 0 {
			r.t.Fatal("the contract is not on screen")
		}
		if p := s.Setup.Panels[i].Price; p.Stale || p.Source != engine.PriceStream || !p.Last.IsPositive() || !p.Bid.IsPositive() || !p.Ask.IsPositive() {
			r.t.Errorf("got the price %+v", p)
		}
		// An order book that only repeats itself proves nothing, so quotes are read.
		onBook := market.Lookup(r.kase.ref.Exchange).StopPrice == market.StopOnBook
		if s.Feed.FromQuotes && !onBook {
			r.t.Error("prices are read one by one, although they arrive live")
		}
		r.move("0.97")
		r.wait(2)
		r.wantHeld(r.kase.size)
		r.move("0.96")
		r.wait(8)
		r.wantHeld("0")
		r.wantNoAlarm()
	})
}
