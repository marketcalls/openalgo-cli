package desk

import (
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// begin tells the desk of a switch and waits until it shows it.
func (b *bench) begin(to trade.Mode) {
	b.Helper()
	b.Desk.(Switcher).BeginSwitch(to)
	if s := b.after(0); s.Server.Switching != to || s.Server.Mode != trade.ModeUnknown {
		b.Fatalf("the desk does not say that the mode is changing: %+v", s.Server)
	}
}

func (b *bench) end(outcome trade.SwitchOutcome) { b.Desk.(Switcher).EndSwitch(outcome) }

// While a switch runs no reply names the mode, and after it only the answer to a
// question that was asked later does.
func TestNoReplyNamesTheModeDuringASwitch(t *testing.T) {
	onDesk(t, nil, func(b *bench) {
		b.Watch(Needs{Closely: true, Topics: TopicOrders | TopicFunds})
		before := b.after(3 * time.Second).Server
		b.begin(trade.ModeSandbox)
		b.server.SetMode(trade.ModeSandbox)
		asked := b.asked("/analyzer")
		for range 300 {
			if s := b.after(100 * time.Millisecond).Server; s.Mode != trade.ModeUnknown || s.Switching != trade.ModeSandbox || s.Reach != Up {
				t.Fatalf("got %+v while the request is on its way", s)
			}
		}
		if n := b.asked("/analyzer") - asked; n != 0 {
			t.Errorf("the mode was asked for %d times before the reply", n)
		}
		b.end(trade.SwitchDone)
		s := b.after(time.Second).Server
		if s.Mode != trade.ModeSandbox || s.Switching != trade.ModeUnknown || s.ModeChanges < before.ModeChanges+2 {
			t.Errorf("got %+v after it, and %+v before", s, before)
		}
		if n := b.asked("/analyzer") - asked; n != 1 {
			t.Errorf("the mode was asked for %d times, want once", n)
		}
	})
}

// How often the server has to name its mode, by what is known about the request.
func TestEndOfASwitch(t *testing.T) {
	for _, tt := range []struct {
		name    string
		outcome trade.SwitchOutcome
		switched,
		twice bool
	}{
		{"done", trade.SwitchDone, true, false},
		{"done, and yet in the old mode", trade.SwitchDone, false, true},
		{"refused", trade.SwitchRefused, false, false},
		{"not sent", trade.SwitchNotSent, false, false},
		{"another change was running", trade.SwitchBusy, true, true},
		{"not certain, switched", trade.SwitchUnknown, true, true},
		{"not certain, not switched", trade.SwitchUnknown, false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			onDesk(t, nil, func(b *bench) {
				b.after(time.Second)
				b.begin(trade.ModeSandbox)
				want := trade.ModeLive
				if tt.switched {
					want = trade.ModeSandbox
					b.server.SetMode(want)
				}
				b.end(tt.outcome)
				s := b.after(time.Second).Server
				if tt.twice {
					if s.Mode != trade.ModeUnknown || s.Switching != trade.ModeSandbox {
						t.Fatalf("one answer was enough: %+v", s)
					}
					if s = b.after(SwitchApart - 1200*time.Millisecond).Server; s.Mode != trade.ModeUnknown {
						t.Fatalf("the two answers were too close: %+v", s)
					}
					s = b.after(time.Second).Server
				}
				if s.Mode != want || s.Switching != trade.ModeUnknown {
					t.Errorf("got %+v, want the mode %s", s, want)
				}
			})
		})
	}
}

// A server that switches between the two answers has to name the new mode twice.
func TestTheModeChangesBetweenTheAnswers(t *testing.T) {
	onDesk(t, nil, func(b *bench) {
		b.after(time.Second)
		b.begin(trade.ModeSandbox)
		b.end(trade.SwitchUnknown)
		b.after(3 * time.Second)
		b.server.SetMode(trade.ModeSandbox)
		if s := b.after(3 * time.Second).Server; s.Mode != trade.ModeUnknown || s.Switching == trade.ModeUnknown {
			t.Fatalf("two different answers were believed: %+v", s)
		}
		if s := b.after(5 * time.Second).Server; s.Mode != trade.ModeSandbox || s.Switching != trade.ModeUnknown {
			t.Errorf("got %+v", s)
		}
	})
}

// While the server cannot say its mode, the switch does not end.
func TestSwitchWithoutAnAnswerAboutTheMode(t *testing.T) {
	onDesk(t, nil, func(b *bench) {
		b.after(time.Second)
		b.begin(trade.ModeSandbox)
		b.server.SetMode(trade.ModeSandbox)
		b.wire.setCut(true)
		b.end(trade.SwitchDone)
		for range 60 {
			if s := b.after(time.Second).Server; s.Mode != trade.ModeUnknown || s.Switching == trade.ModeUnknown {
				t.Fatalf("got %+v without an answer", s)
			}
		}
		if s := b.Snapshot().Server; s.Reach != Down {
			t.Errorf("got %+v after a minute without the server", s)
		}
		b.wire.setCut(false)
		if s := b.after(10 * time.Second).Server; s.Mode != trade.ModeSandbox || s.Switching != trade.ModeUnknown || s.Reach != Up {
			t.Errorf("got %+v when the server was back", s)
		}
	})
}

// An error of the status call proves nothing either.
func TestSwitchWithErrorsAboutTheMode(t *testing.T) {
	onDesk(t, nil, func(b *bench) {
		b.after(time.Second)
		b.begin(trade.ModeSandbox)
		b.server.SetMode(trade.ModeSandbox)
		b.server.Inject("/analyzer", fakeoa.Fault{Ignore: true, Status: http.StatusInternalServerError, Body: `{"status":"error","message":"no"}`})
		b.server.Inject("/analyzer", fakeoa.Fault{Ignore: true, Status: http.StatusOK, Body: `{"status":"success","data":{}}`})
		b.end(trade.SwitchDone)
		if s := b.after(time.Second).Server; s.Mode != trade.ModeUnknown || s.Switching == trade.ModeUnknown {
			t.Fatalf("got %+v after an error", s)
		}
		if s := b.after(8 * time.Second).Server; s.Mode != trade.ModeSandbox || s.Switching != trade.ModeUnknown {
			t.Errorf("got %+v", s)
		}
	})
}

// A wrong key is sent only as often as the position book does it.
func TestSwitchWithARefusedKey(t *testing.T) {
	onDesk(t, nil, func(b *bench) {
		b.after(time.Second)
		b.begin(trade.ModeSandbox)
		for range 4 {
			b.server.Inject("/positionbook", fakeoa.WrongKey())
			b.server.Inject("/analyzer", fakeoa.WrongKey())
		}
		b.end(trade.SwitchRefused)
		b.after(time.Second)
		if n := b.during(time.Minute, "/analyzer"); n > 1 {
			t.Errorf("the refused key was sent %d times to ask for the mode", n)
		}
		if s := b.Snapshot().Server; s.Mode != trade.ModeUnknown || s.Switching == trade.ModeUnknown || s.Reach != Refused {
			t.Errorf("got %+v", s)
		}
		if s := b.after(20 * time.Minute).Server; s.Mode != trade.ModeLive || s.Switching != trade.ModeUnknown || s.Reach != Up {
			t.Errorf("got %+v when the key was good again", s)
		}
	})
}

// In the very snapshot that has the new mode, nothing of the other account is left, and
// everything on screen is read again at once.
func TestBooksAfterASwitch(t *testing.T) {
	onDesk(t, nil, func(b *bench) {
		b.hold(fakeoa.Call, "130")
		b.Watch(Needs{Closely: true, Topics: TopicOrders | TopicTrades | TopicFunds | TopicHoldings | TopicGTTs})
		if s := b.after(5 * time.Second); len(s.Positions.Rows) != 1 || len(s.Orders.Rows) != 1 || len(s.Trades.Rows) != 1 {
			t.Fatalf("the books are not there: %+v", s.Positions)
		}
		changed, stop := b.Listen()
		defer stop()
		b.begin(trade.ModeSandbox)
		b.server.SetMode(trade.ModeSandbox)
		b.end(trade.SwitchDone)
		for named := false; !named; {
			<-changed
			s := b.Snapshot()
			if named = s.Server.Mode == trade.ModeSandbox; !named {
				continue
			}
			// The funds can be there again by now, but only those of the new account.
			oldFunds := s.Funds.Funds.Available.Valid && s.Funds.Funds.Mode != trade.ModeSandbox
			if len(s.Positions.Rows)+len(s.Positions.Totals)+len(s.Orders.Rows)+len(s.Trades.Rows)+len(s.GTTs.Rows) != 0 || oldFunds {
				t.Errorf("figures of the other account are left: %+v, %+v, %+v, %+v", s.Positions, s.Orders, s.Trades, s.Funds)
			}
		}
		s := b.after(1500 * time.Millisecond)
		if s.Positions.Mode != trade.ModeSandbox || s.Orders.Mode != trade.ModeSandbox || s.Trades.Mode != trade.ModeSandbox || !s.Funds.Funds.Available.Valid || s.GTTs.At.IsZero() {
			t.Errorf("not everything was read again: %+v, %+v, %+v", s.Positions, s.Orders, s.Funds)
		}
		if len(s.Positions.Rows)+len(s.Orders.Rows) != 0 {
			t.Errorf("the sandbox account has rows: %+v", s.Positions)
		}
	})
}

// What happened while the mode was not certain is shown as soon as it is, also when the
// server has stayed where it was. No order update was believed in that time.
func TestBooksAfterARefusedSwitch(t *testing.T) {
	onDesk(t, nil, func(b *bench) {
		b.Watch(Needs{Topics: TopicOrders | TopicTrades})
		b.after(5 * time.Second)
		b.begin(trade.ModeSandbox)
		b.after(OrdersEvery - time.Second) // the last regular read before the end is not believed
		b.hold(fakeoa.Call, "130")
		b.after(2 * time.Second)
		b.end(trade.SwitchRefused)
		s := b.after(time.Second)
		if s.Server.Mode != trade.ModeLive || len(s.Positions.Rows) != 1 || len(s.Orders.Rows) != 1 || len(s.Trades.Rows) != 1 {
			t.Errorf("a second after the end it shows %+v, %+v, %+v in %+v", s.Positions, s.Orders, s.Trades, s.Server)
		}
	})
}

// A book that was asked for before the switch and arrives after it is not believed.
func TestALateBookAfterASwitch(t *testing.T) {
	onDesk(t, nil, func(b *bench) {
		b.hold(fakeoa.Call, "130")
		b.after(2 * time.Second)
		b.server.Inject("/positionbook", fakeoa.Slow(4*time.Second))
		b.after(3 * time.Second) // the slow one is on its way
		b.begin(trade.ModeSandbox)
		b.server.SetMode(trade.ModeSandbox)
		b.end(trade.SwitchDone)
		for range 60 {
			s := b.after(100 * time.Millisecond)
			if s.Server.Mode == trade.ModeLive || s.Server.Mode == trade.ModeSandbox && len(s.Positions.Rows) != 0 {
				t.Fatalf("a late answer was believed: %+v, %+v", s.Server, s.Positions)
			}
		}
		if s := b.Snapshot(); s.Positions.Mode != trade.ModeSandbox {
			t.Errorf("got %+v", s.Positions)
		}
	})
}

// The end of a switch that never began changes nothing.
func TestEndWithoutABegin(t *testing.T) {
	onDesk(t, nil, func(b *bench) {
		before := b.after(time.Second).Server
		b.end(trade.SwitchDone)
		s := b.after(time.Second).Server
		if s.Mode != before.Mode || s.ModeChanges != before.ModeChanges || b.asked("/analyzer") != 0 {
			t.Errorf("got %+v, and before %+v", s, before)
		}
	})
}

// onComputer is onDesk with a clock that the test can set.
func onComputer(t *testing.T, test func(b *bench, c *computer)) {
	t.Helper()
	var c *computer
	onDesk(t, func(_ *fakeoa.Server, cfg *Config) {
		c = &computer{Client: cfg.Gateway.(*trade.Client), started: time.Now()}
		cfg.Gateway, cfg.Records, cfg.clock = c, c, c.clock
	}, func(b *bench) { test(b, c) })
}

// When the clock is set back, everything is read again. The change of the mode goes on:
// it is still said, and the server is asked now and not after the hour that comes twice.
func TestTheClockIsSetBackDuringASwitch(t *testing.T) {
	still := func(b *bench, when string) {
		b.Helper()
		if s := b.after(200 * time.Millisecond).Server; s.Mode != trade.ModeUnknown || s.Switching != trade.ModeSandbox {
			b.Errorf("%s it says %+v", when, s)
		}
	}
	t.Run("before the reply", func(t *testing.T) {
		onComputer(t, func(b *bench, c *computer) {
			b.after(2 * time.Second)
			b.begin(trade.ModeSandbox)
			c.set(time.Hour)
			still(b, "after the hour was set back")
			b.server.SetMode(trade.ModeSandbox)
			still(b, "before the reply")
			b.end(trade.SwitchDone)
			if s := b.after(time.Second).Server; s.Mode != trade.ModeSandbox || s.Switching != trade.ModeUnknown {
				t.Errorf("a second after the reply it says %+v", s)
			}
		})
	})
	t.Run("while the mode is asked for", func(t *testing.T) {
		onComputer(t, func(b *bench, c *computer) {
			b.after(2 * time.Second)
			b.begin(trade.ModeSandbox)
			b.server.SetMode(trade.ModeSandbox)
			b.server.Inject("/analyzer", fakeoa.Slow(3*time.Second))
			b.end(trade.SwitchDone)
			still(b, "while it waits for the answer")
			c.set(time.Hour)
			if s := b.after(time.Second).Server; s.Mode != trade.ModeSandbox || s.Switching != trade.ModeUnknown {
				t.Errorf("a second after the hour was set back it says %+v", s)
			}
		})
	})
	t.Run("between two answers", func(t *testing.T) {
		onComputer(t, func(b *bench, c *computer) {
			b.after(2 * time.Second)
			b.begin(trade.ModeSandbox)
			b.server.SetMode(trade.ModeSandbox)
			b.end(trade.SwitchUnknown)
			b.after(4 * time.Second)
			c.set(time.Hour)
			still(b, "after the hour was set back")
			b.after(SwitchApart - 1200*time.Millisecond)
			still(b, "less than five seconds later")
			if s := b.after(2 * time.Second).Server; s.Mode != trade.ModeSandbox || s.Switching != trade.ModeUnknown {
				t.Errorf("after two answers it says %+v", s)
			}
		})
	})
}

// The pause between two answers is a real one, whatever the clock of the computer says.
func TestTheClockIsSetForwardBetweenTheAnswers(t *testing.T) {
	onComputer(t, func(b *bench, c *computer) {
		b.after(2 * time.Second)
		b.begin(trade.ModeSandbox)
		b.end(trade.SwitchUnknown)
		b.after(time.Second)
		c.set(-time.Hour)
		if s := b.after(SwitchApart - 1200*time.Millisecond).Server; s.Mode != trade.ModeUnknown || s.Switching != trade.ModeSandbox {
			t.Fatalf("two answers that were less than five seconds apart were believed: %+v", s)
		}
		if s := b.after(time.Second).Server; s.Mode != trade.ModeLive || s.Switching != trade.ModeUnknown {
			t.Errorf("after the second answer it says %+v", s)
		}
	})
}

// A clock that is corrected by less than a second is no reason to read everything again.
// What left before the switch then looks newer than the answer after it, and names the
// mode of before.
func TestALateAnswerAfterACorrectedClock(t *testing.T) {
	for _, path := range []string{"/positionbook", "/orderbook"} {
		t.Run(path, func(t *testing.T) {
			onComputer(t, func(b *bench, c *computer) {
				b.Watch(Needs{Closely: true, Topics: TopicOrders})
				b.after(5 * time.Second)
				b.server.Inject(path, fakeoa.Slow(3*time.Second))
				for before := b.asked(path); b.asked(path) == before; {
					b.after(50 * time.Millisecond)
				}
				c.set(900 * time.Millisecond)
				b.begin(trade.ModeSandbox)
				b.server.SetMode(trade.ModeSandbox)
				b.end(trade.SwitchDone)
				if s := b.after(500 * time.Millisecond).Server; s.Mode != trade.ModeSandbox {
					t.Errorf("after the switch it says %+v", s)
				}
				for range 60 {
					if s := b.after(100 * time.Millisecond).Server; s.Mode != trade.ModeSandbox {
						t.Errorf("an answer from before the switch was believed: %+v", s)
						break
					}
				}
			})
		})
	}
}

// The same when somebody else has changed the mode, and the order book names the new one
// while the position book is still on its way.
func TestALateAnswerAfterACorrectedClockWithoutASwitch(t *testing.T) {
	onComputer(t, func(b *bench, c *computer) {
		b.Watch(Needs{Topics: TopicOrders})
		before := b.after(5 * time.Second).Server
		next := func(path string) {
			for before := b.asked(path); b.asked(path) == before; {
				b.after(20 * time.Millisecond)
			}
		}
		next("/positionbook")
		b.after(900 * time.Millisecond)
		b.server.Inject("/positionbook", fakeoa.Slow(time.Second))
		b.Refresh(TopicPositions)
		next("/positionbook")
		c.set(900 * time.Millisecond)
		b.server.SetMode(trade.ModeSandbox)
		b.Refresh(TopicOrders) // as after an order
		next("/orderbook")
		if s := b.after(3 * time.Second).Server; s.Mode != trade.ModeSandbox || s.ModeChanges != before.ModeChanges+1 {
			b.Fatalf("an answer from before the change was believed: %+v, and before %+v", s, before)
		}
	})
}

// A mode runs out after as many real seconds as ever when the clock is corrected by
// less than a second, and the snapshot says how old it really is.
func TestAModeRunsOutWhenTheClockIsCorrected(t *testing.T) {
	for _, back := range []time.Duration{0, 300 * time.Millisecond, 900 * time.Millisecond} {
		t.Run(back.String(), func(t *testing.T) {
			onComputer(t, func(b *bench, c *computer) {
				b.Watch(Needs{Closely: true, Topics: TopicOrders})
				last := b.after(5 * time.Second).Server.ModeAt
				for _, path := range []string{"/positionbook", "/orderbook", "/analyzer", "/ping", "/multiquotes", "/instrument", "/market/timings", "/intervals", "/funds"} {
					b.server.Inject(path, slices.Repeat([]fakeoa.Fault{fakeoa.Slow(time.Minute)}, 200)...)
				}
				b.after(time.Second)
				c.set(back)
				const beat = 300 * time.Millisecond
				for range 80 {
					server, age := b.after(100*time.Millisecond).Server, time.Since(last)
					if server.Mode != trade.ModeUnknown && age > UnreachableAfter+beat {
						b.Fatalf("the mode is %v old and still said: %+v", age, server)
					}
					if said := c.shown(time.Now()).Sub(server.ModeAt); said < age-beat {
						b.Fatalf("the mode is %v old, and by the snapshot %v", age, said)
					}
				}
			})
		})
	}
}

// The position book names the mode when the program starts. Nothing else asks for it
// meanwhile: that would only send a wrong key once more.
func TestTheStartDoesNotAskForTheMode(t *testing.T) {
	onDesk(t, func(s *fakeoa.Server, _ *Config) { s.Inject("/positionbook", fakeoa.Slow(time.Second)) }, func(b *bench) {
		if n := b.during(900*time.Millisecond, "/analyzer"); n != 0 {
			t.Errorf("the mode was asked for %d times beside the position book", n)
		}
		if s := b.after(time.Second).Server; s.Mode != trade.ModeLive || b.asked("/analyzer") != 0 {
			t.Errorf("after its answer: %+v", s)
		}
	})
}
