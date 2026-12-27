package ticket

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"unsafe"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// closes lists the contracts of the full closes that reached OpenAlgo, in their order.
func (b *bench) closes() []string {
	var list []string
	for _, r := range b.server.Requests("/placesmartorder") {
		list = append(list, fmt.Sprint(r.Body["exchange"], " ", r.Body["symbol"]))
	}
	return list
}

// line is what became of one position.
func (b *bench) line(r Report, ref market.Ref) SweepLine {
	b.Helper()
	for _, l := range r.Lines {
		if l.Position.Ref == ref {
			return l
		}
	}
	b.Fatalf("%s has no line: %+v", ref.Symbol, r.Lines)
	return SweepLine{}
}

// holds is what is really held of a contract.
func (b *bench) holds(ref market.Ref, product market.Product, want string) {
	b.Helper()
	if got := b.server.Position(b.server.Mode(), ref, product).Quantity; !got.Equal(d(want)) {
		b.Errorf("held are %s of %s, want %s", got, ref.Symbol, want)
	}
}

// told is a line without the row of its position, for the text of a failure.
func told(l SweepLine) string {
	return fmt.Sprintf("%s: end %d, stop %t, %q", l.Position.Symbol, l.End, l.Stop, l.Reason)
}

func (b *bench) confirm(id uint64) {
	b.Helper()
	if err := b.tickets.Confirm(id); err != nil {
		b.Fatalf("Confirm: %v", err)
	}
	synctest.Wait()
}

func TestCloseAllClosesOneAfterTheOther(t *testing.T) {
	for _, mode := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		t.Run(string(mode), func(t *testing.T) {
			onTwoExchanges(t, options{mode: mode}, func(b *bench) {
				b.hold(longCall, longShare, longTwin, shortPut)
				stop := b.leave(callStop)
				id := b.closeAll()
				if r := b.report(id); r.State != Sending || r.Line != "close all 4 positions" || len(r.Lines) != 4 || len(b.tickets.Snapshot().Reports) != 1 || !b.tickets.Snapshot().Waiting() {
					t.Errorf("at first the report is %+v", r)
				}
				r := b.over(id, 30*time.Second)
				if r.State != Accepted || r.Text != "All 4 are closed." || r.Mode != mode {
					t.Errorf("at the end it is %+v", r)
				}
				if got, want := b.closes(), namesFor(put, stock, twin, contract); !slices.Equal(got, want) {
					t.Errorf("closed were %v, want %v", got, want)
				}
				if got := b.cancels(); !slices.Equal(got, stop) {
					t.Errorf("cancelled were %v, want %v", got, stop)
				}
				requests := b.server.Requests("/placesmartorder")
				for i := range len(requests) - 1 {
					if gap := requests[i+1].At.Sub(requests[i].At); gap < closeGap {
						t.Errorf("a close came %s after the one before", gap)
					}
				}
				if !requests[3].At.After(b.server.Requests("/cancelorder")[0].Handled) {
					t.Error("the position was closed before its stop was cancelled")
				}
				if left := b.server.Positions(mode); len(left) != 0 {
					t.Errorf("held are still %+v", left)
				}
				b.requests("/closeposition", 0)
				b.requests("/cancelallorder", 0)
				b.requests("/placeorder", 1) // the stop
				if len(b.tickets.Snapshot().Reports) != 1 || len(b.journal.list()) != 0 {
					t.Errorf("reports %+v, journal %+v", b.tickets.Snapshot().Reports, b.journal.list())
				}
				b.wait(LookFor)
				b.requests("/placesmartorder", 4)
			})
		})
	}
}

// OpenAlgo works out a full close from a position book that can be old, so it must not be
// sent before the fill of a stop shows there.
func TestCloseAllWhenItsOwnOrderFills(t *testing.T) {
	for _, behind := range []time.Duration{0, time.Second, 5 * time.Second, 15 * time.Second} {
		for name, tt := range map[string]struct {
			part  string
			after time.Duration // after Enter; the cancel works after 4 seconds
			hides bool
		}{
			"all, before its cancel":  {"", 0, false},
			"all, after its cancel":   {"", 2 * time.Second, false},
			"part, before its cancel": {"65", 0, false},
			"part, after its cancel":  {"65", 2 * time.Second, false},
			// Only the trade book says it then.
			"part, and the order book is silent":        {"65", 0, true},
			"part, after its cancel, which is not told": {"65", 2 * time.Second, true},
		} {
			t.Run(fmt.Sprintf("%s, a book that is %s old", name, behind), func(t *testing.T) {
				onBench(t, options{}, func(b *bench) {
					b.hold(longCall)
					stop := b.leave(callStop)[0]
					b.wait(behind)
					b.server.Behave(func(h *fakeoa.Behavior) {
						h.BookDelay, h.HideFilled = behind, tt.hides
						if tt.after > 0 {
							h.CancelDelay = 4 * time.Second
						}
					})
					id := b.readyToClose()
					fill := func() {
						if tt.part == "" {
							b.fills(stop)
						} else {
							b.server.FillPart(trade.ModeLive, stop, tt.part)
						}
						b.server.CacheBook()
					}
					if tt.after > 0 {
						time.AfterFunc(tt.after, fill)
						b.confirm(id)
					} else {
						fill()
						b.confirm(id)
					}
					r := b.over(id, 45*time.Second)
					l := b.line(r, contract)
					switch {
					case behind > endFor && tt.part == "":
						b.holds(contract, market.ProductNRML, "0")
						if l.End != SweepUnknown || !strings.Contains(l.Reason, "the position book does not show it") || len(b.closes()) != 0 {
							t.Errorf("got %+v and %v", l, b.closes())
						}
					case behind > endFor:
						b.holds(contract, market.ProductNRML, "65")
						if l.End != SweepUnknown || !l.Stop || len(b.closes()) != 0 {
							t.Errorf("got %+v and %v", l, b.closes())
						}
					case tt.part == "":
						b.holds(contract, market.ProductNRML, "0")
						if l.End != SweepBefore || l.Reason != "its own order closed it" || r.State != Accepted || len(b.closes()) != 0 {
							t.Errorf("got %+v and %v", r, b.closes())
						}
					default:
						b.holds(contract, market.ProductNRML, "0")
						if l.End != SweepClosed || r.State != Accepted || len(b.closes()) != 1 {
							t.Errorf("got %+v and %v", r, b.closes())
						}
					}
				})
			})
		}
	}
}

// Many brokers do not say what an order that was cancelled has traded. The trade book does, and
// without it the position book has to say the same twice.
func TestCloseAllWhenAFillIsNotTold(t *testing.T) {
	const quick = settleTime + 500*time.Millisecond
	for name, tt := range map[string]struct {
		before, during string        // what the stop trades before the review and after Enter
		late           time.Duration // the position book
		setUp          func(b *bench)
		end            SweepEnd
		reason         string
		left           string
		from, to       time.Duration // between the last cancel and the close
	}{
		"nothing":                      {end: SweepClosed, left: "0", from: settleTime, to: quick},
		"a part long before":           {before: "65", end: SweepClosed, left: "0", from: settleTime, to: quick},
		"a part now":                   {during: "65", late: 3 * time.Second, end: SweepClosed, left: "0", from: 3 * time.Second, to: 6 * time.Second},
		"a part before and a part now": {before: "30", during: "35", late: 3 * time.Second, end: SweepClosed, left: "0", from: 3 * time.Second, to: 6 * time.Second},
		"nothing, without a trade book": {
			setUp: func(b *bench) { b.server.Refuse("/tradebook", 500, "no") },
			end:   SweepClosed, left: "0", from: 2 * settleTime, to: 2*settleTime + time.Second,
		},
		"a part now, without a trade book": {
			during: "65", late: 1800 * time.Millisecond, setUp: func(b *bench) { b.server.Refuse("/tradebook", 500, "no") },
			end: SweepClosed, left: "0", from: 2 * settleTime, to: 5 * time.Second,
		},
		// The trade book of the list is missing, so nobody knows that this part is an old one.
		"a part long before, and no trade book for the list": {
			before: "65", setUp: func(b *bench) { b.server.Inject("/tradebook", fakeoa.ErrorBefore()) },
			end: SweepClosed, left: "0", from: 2 * settleTime, to: 2*settleTime + time.Second,
		},
		"nothing, and the trade book fails once": {
			setUp: func(b *bench) { b.server.Inject("/tradebook", fakeoa.Fault{}, fakeoa.ErrorBefore()) },
			end:   SweepClosed, left: "0", from: settleTime, to: quick,
		},
		// Nothing shows this fill in time. The close is too large then, and nobody calls it closed.
		"a part now, and nothing shows it": {
			during: "65", late: 5 * time.Second, setUp: func(b *bench) { b.server.Refuse("/tradebook", 500, "no") },
			end: SweepBare, reason: "its close was filled, and the position book shows -65", left: "-65", from: 2 * settleTime, to: 5 * time.Second,
		},
		// An empty book is what many brokers answer when they could not read it.
		"nothing, and the trade book is empty": {setUp: func(b *bench) {
			b.server.Inject("/tradebook", slices.Repeat([]fakeoa.Fault{{Status: 200, Body: `{"status":"success","mode":"live","data":[]}`}}, 20)...)
		}, end: SweepClosed, left: "0", from: 2 * settleTime, to: 2*settleTime + time.Second},
		"nothing, and the trade book is slow": {setUp: func(b *bench) {
			b.server.Inject("/tradebook", slices.Repeat([]fakeoa.Fault{fakeoa.Slow(20 * time.Second)}, 20)...)
		}, end: SweepClosed, left: "0", from: 2 * settleTime, to: 2*settleTime + answerWait},
	} {
		t.Run(name, func(t *testing.T) {
			onBench(t, options{}, func(b *bench) {
				b.hold(longCall)
				stop := b.leave(callStop)[0]
				if tt.before != "" {
					b.server.FillPart(trade.ModeLive, stop, tt.before)
				}
				b.server.Behave(func(h *fakeoa.Behavior) { h.BookDelay, h.HideFilled = tt.late, true })
				if tt.setUp != nil {
					tt.setUp(b)
				}
				b.wait(tt.late + time.Second)
				id := b.readyToClose()
				if tt.during != "" {
					b.server.FillPart(trade.ModeLive, stop, tt.during)
				}
				b.confirm(id)
				r := b.over(id, time.Minute)
				if l := b.line(r, contract); l.End != tt.end || l.Reason != tt.reason {
					t.Error(told(l))
				}
				b.holds(contract, market.ProductNRML, tt.left)
				if sent := b.server.Requests("/placesmartorder"); len(sent) != 1 {
					t.Errorf("%d closes", len(sent))
				} else if took := sent[0].At.Sub(b.server.Requests("/cancelorder")[0].At); took < tt.from || took > tt.to {
					t.Errorf("the close left after %s", took)
				}
			})
		})
	}
	// The trade book is only asked for when it can say something.
	onBench(t, options{}, func(b *bench) {
		b.hold(longCall)
		b.leave(callStop)
		b.over(b.closeAll(), time.Minute)
		b.requests("/tradebook", 0)
	})
}

// What the position book says is not always the newest, and not always the truth.
func TestCloseAllReadsThePositionBookWithCare(t *testing.T) {
	// OpenAlgo has kept its position book from a moment before the fill showed.
	t.Run("the book that OpenAlgo has kept", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			b.hold(longCall)
			stop := b.leave(callStop)[0]
			b.server.Behave(func(h *fakeoa.Behavior) { h.BookDelay = 4 * time.Second })
			b.wait(5 * time.Second)
			id := b.readyToClose()
			b.server.FillPart(trade.ModeLive, stop, "65")
			filled := time.Now()
			b.confirm(id)
			time.AfterFunc(3900*time.Millisecond, b.server.CacheBook)
			if l := b.line(b.over(id, time.Minute), contract); l.End != SweepClosed {
				t.Errorf("got %+v", l)
			}
			b.holds(contract, market.ProductNRML, "0")
			if at := b.server.Requests("/placesmartorder")[0].At.Sub(filled); at < 4*time.Second+settleTime {
				t.Errorf("the close left %s after the fill", at)
			}
		})
	})
	// It has the first part of the fills for some seconds, and then all of them.
	t.Run("a part of the fills", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			b.hold(longCall)
			stop := b.leave(callStop)[0]
			b.server.Behave(func(h *fakeoa.Behavior) { h.BookDelay = 6 * time.Second })
			b.wait(7 * time.Second)
			id := b.readyToClose()
			b.server.FillPart(trade.ModeLive, stop, "1")
			b.wait(3500 * time.Millisecond)
			b.server.FillPart(trade.ModeLive, stop, "64")
			b.confirm(id)
			if l := b.line(b.over(id, time.Minute), contract); l.End != SweepClosed {
				t.Errorf("got %+v", l)
			}
			b.holds(contract, market.ProductNRML, "0")
		})
	})
	// An empty answer in between says nothing, also when it comes more than once.
	t.Run("empty answers", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			b.hold(longCall, longShare)
			stop := b.leave(callStop)[0]
			b.server.Behave(func(h *fakeoa.Behavior) { h.BookDelay = 6 * time.Second })
			b.wait(7 * time.Second)
			id := b.readyToClose()
			b.server.FillPart(trade.ModeLive, stop, "65")
			b.confirm(id)
			b.server.Inject("/positionbook", slices.Repeat([]fakeoa.Fault{{Status: 200, Body: `{"status":"success","mode":"live","data":[]}`}}, 14)...)
			if l := b.line(b.over(id, time.Minute), contract); l.End != SweepClosed {
				t.Errorf("got %+v", l)
			}
			b.holds(contract, market.ProductNRML, "0")
		})
	})
	// Only this one was held, and the broker leaves flat rows out. The order book and two
	// empty position books agree.
	t.Run("nothing is left at all", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			b.hold(longCall)
			stop := b.leave(callStop)[0]
			b.server.Behave(func(h *fakeoa.Behavior) { h.HideFlatRows = true })
			id := b.readyToClose()
			b.fills(stop)
			b.confirm(id)
			if l := b.line(b.over(id, time.Minute), contract); l.End != SweepBefore || l.Reason != "its own order closed it" {
				t.Errorf("got %+v", l)
			}
			b.requests("/placesmartorder", 0)
		})
	})
}

// As long as an order may still work, the position is not closed, and the others are.
func TestCloseAllKeepsWhatCannotBeCancelled(t *testing.T) {
	for name, tt := range map[string]struct {
		setUp  func(b *bench)
		reason string
		end    SweepEnd
		works  bool
	}{
		"the cancel is refused": {func(b *bench) { b.server.Inject("/cancelorder", fakeoa.RateLimited()) }, "Rate limit exceeded", SweepKept, true},
		"the cancel is refused and the order book is silent": {func(b *bench) {
			b.server.Inject("/cancelorder", fakeoa.RateLimited())
			b.server.Refuse("/orderbook", 500, "no")
		}, "slow down your requests. No order book has shown its order since, so it was not closed. Look at both", SweepUnknown, true},
		"the cancel is ignored": {func(b *bench) {
			b.server.Behave(func(h *fakeoa.Behavior) { h.IgnoreCancels = true })
		}, "OpenAlgo accepted the cancel of its order, and it may still arrive. Look at the order", SweepKept, true},
		// Its stop was seen a moment ago, so nothing is closed. But nobody knows any more
		// whether it still works.
		"the cancel is ignored and the order book is empty at the end": {func(b *bench) {
			b.server.Behave(func(h *fakeoa.Behavior) { h.IgnoreCancels = true })
			time.AfterFunc(8*time.Second, func() { b.server.Behave(func(h *fakeoa.Behavior) { h.Shapes.BlankOrders = true }) })
		}, "OpenAlgo accepted the cancel of its order, and it may still arrive. Look at the order", SweepUnknown, true},
		"the request is lost": {
			func(b *bench) { b.server.Inject("/cancelorder", fakeoa.LostRequest()) },
			"it is not known whether the cancel of its order arrives, and it may still do so. Look at the order", SweepKept, true,
		},
		"nothing is known at all": {func(b *bench) {
			b.server.Inject("/cancelorder", fakeoa.LostReply())
			b.server.Refuse("/orderbook", 500, "no")
		}, "it is not known whether its order was cancelled, so it was not closed. Look at both", SweepUnknown, false},
	} {
		t.Run(name, func(t *testing.T) {
			onBench(t, options{}, func(b *bench) {
				b.hold(longCall, longShare)
				stop := b.leave(callStop)[0]
				id := b.readyToClose()
				b.server.Inject("/placesmartorder", fakeoa.Fault{})
				tt.setUp(b)
				b.confirm(id)
				r := b.over(id, time.Minute)
				if l := b.line(r, contract); l.End != tt.end || !strings.Contains(l.Reason, tt.reason) || !l.Stop {
					t.Error(told(l))
				}
				if got := b.closes(); !slices.Equal(got, namesFor(stock)) {
					t.Errorf("closed were %v", got)
				}
				if b.working(stop) != tt.works {
					t.Errorf("the stop works: %t", !tt.works)
				}
				b.holds(contract, market.ProductNRML, "130")
				b.wait(LookFor)
				b.requests("/cancelorder", 1)
				b.requests("/placesmartorder", 1)
			})
		})
	}
}

// With two orders, the second one stays when the first cannot be cancelled.
func TestCloseAllStopsAtTheFirstRefusedCancel(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.hold(longCall)
		ids := b.leave(callStop, callGoal)
		id := b.readyToClose()
		b.server.Inject("/cancelorder", fakeoa.RateLimited())
		b.confirm(id)
		r := b.over(id, time.Minute)
		if l := b.line(r, contract); l.End != SweepKept || !l.Stop || r.State != NotSent {
			t.Errorf("got %+v", r)
		}
		if got := b.cancels(); !slices.Equal(got, ids[1:]) || !b.working(ids[0]) || !b.working(ids[1]) {
			t.Errorf("cancelled were %v of %v", got, ids)
		}
		b.requests("/placesmartorder", 0)
	})
	// The goal is gone by then, and the stop is not.
	onBench(t, options{}, func(b *bench) {
		b.hold(longCall)
		ids := b.leave(callStop, callGoal)
		id := b.readyToClose()
		b.server.Inject("/cancelorder", fakeoa.Fault{}, fakeoa.RateLimited())
		b.confirm(id)
		r := b.over(id, time.Minute)
		if l := b.line(r, contract); l.End != SweepKept || !l.Stop || !b.working(ids[0]) || b.working(ids[1]) {
			t.Errorf("got %+v", r)
		}
		b.requests("/placesmartorder", 0)
	})
}

// A part of the stop fills between the list and Enter. The list shows it, and the run still
// counts from the first books: OpenAlgo can have an older position than the list.
func TestCloseAllWhenAStopFillsDuringTheReview(t *testing.T) {
	for _, late := range []time.Duration{0, 4 * time.Second} {
		t.Run(fmt.Sprintf("a book that is %s old", late), func(t *testing.T) {
			onBench(t, options{}, func(b *bench) {
				b.hold(longCall)
				stop := b.leave(callStop)[0]
				b.server.Behave(func(h *fakeoa.Behavior) { h.BookDelay = late })
				b.wait(late + time.Second)
				id := b.readyToClose()
				b.server.FillPart(trade.ModeLive, stop, "65")
				b.wait(2500 * time.Millisecond)
				held := "65"
				if late > 0 {
					held = "130"
				}
				if row := b.row(contract); !row.Quantity.Decimal.Equal(d(held)) || !row.Orders[0].Filled.Decimal.Equal(d("65")) {
					t.Fatalf("the list shows %s, and %s filled", row.Quantity.Decimal, row.Orders[0].Filled.Decimal)
				}
				b.confirm(id)
				r := b.over(id, time.Minute)
				if l := b.line(r, contract); l.End != SweepClosed {
					t.Error(told(l))
				}
				b.holds(contract, market.ProductNRML, "0")
				if sent := b.server.Requests("/placesmartorder"); len(sent) != 1 || sent[0].At.Sub(b.server.Requests("/cancelorder")[0].At) > 5*time.Second {
					t.Errorf("%d closes, or a late one", len(sent))
				}
			})
		})
	}
}

// The stop is only touched when the order before it is known to have ended.
func TestCloseAllCancelsTheStopLast(t *testing.T) {
	const arrive = "and it may still arrive. Look at the order"
	for name, tt := range map[string]struct {
		setUp   func(b *bench)
		reason  string
		cancels int
	}{
		"the cancel of the target is lost": {
			func(b *bench) { b.server.Inject("/cancelorder", fakeoa.LostRequest()) },
			"it is not known whether the cancel of its order arrives, and it may still do so. Look at the order", 1,
		},
		"the cancel of the target is ignored": {func(b *bench) {
			b.server.Behave(func(h *fakeoa.Behavior) { h.IgnoreCancels = true })
		}, "OpenAlgo accepted the cancel of its order, " + arrive, 1},
		"the cancel of the target takes long": {func(b *bench) {
			b.server.Behave(func(h *fakeoa.Behavior) { h.CancelDelay = 15 * time.Second })
		}, "OpenAlgo accepted the cancel of its order, " + arrive, 1},
		"the order book cannot be read": {
			func(b *bench) { b.server.Refuse("/orderbook", 500, "no") },
			"no order book has shown whether the cancel of its order worked. Look at the order", 1,
		},
		"nothing is known at all": {func(b *bench) {
			b.server.Inject("/cancelorder", fakeoa.LostReply())
			b.server.Refuse("/orderbook", 500, "no")
		}, "no order book has shown whether the cancel of its order worked. Look at the order", 1},
	} {
		t.Run(name, func(t *testing.T) {
			onBench(t, options{}, func(b *bench) {
				b.hold(longCall)
				ids := b.leave(callStop, callGoal)
				id := b.readyToClose()
				tt.setUp(b)
				b.confirm(id)
				r := b.over(id, time.Minute)
				if l := b.line(r, contract); l.End != SweepKept || !l.Stop || l.Reason != tt.reason {
					t.Error(told(l))
				}
				if got := b.cancels(); !slices.Equal(got, ids[1:]) || !b.working(ids[0]) {
					t.Errorf("cancelled were %v of %v", got, ids)
				}
				b.requests("/placesmartorder", 0)
			})
		})
	}
	// Each one after the end of the one before, whichever was placed first.
	for _, orders := range [][]trade.NewOrder{{callStop, callGoal}, {callGoal, callStop}} {
		onBench(t, options{}, func(b *bench) {
			b.hold(longCall)
			ids := b.leave(orders...)
			if orders[0].PriceType == trade.PriceStopMarket {
				slices.Reverse(ids) // the target first
			}
			id := b.readyToClose()
			b.server.Behave(func(h *fakeoa.Behavior) { h.CancelDelay = 3 * time.Second })
			b.confirm(id)
			r := b.over(id, time.Minute)
			if l := b.line(r, contract); l.End != SweepClosed {
				t.Error(told(l))
			}
			if got := b.cancels(); !slices.Equal(got, ids) {
				t.Errorf("cancelled were %v, want %v", got, ids)
			}
			if sent := b.server.Requests("/cancelorder"); sent[1].At.Sub(sent[0].At) < 3*time.Second {
				t.Error("the stop was cancelled before the target was gone")
			}
		})
	}
	// With two stops, one that is most probably gone is no reason to leave the position with
	// half of its stops.
	onBench(t, options{}, func(b *bench) {
		b.hold(longCall)
		half := func(o *trade.NewOrder) { o.Quantity = d("65") }
		first, second := callStop, callStop
		half(&first)
		half(&second)
		b.leave(first, second)
		id := b.readyToClose()
		b.server.Refuse("/orderbook", 500, "no")
		b.confirm(id)
		r := b.over(id, time.Minute)
		if l := b.line(r, contract); l.End != SweepLook {
			t.Error(told(l))
		}
		b.requests("/cancelorder", 2)
		b.holds(contract, market.ProductNRML, "0")
	})
}

// The trader has confirmed the close, and its stop is gone, so books that cannot be read do
// not keep it back.
func TestCloseAllGoesOnBlind(t *testing.T) {
	for name, tt := range map[string]struct {
		setUp func(b *bench)
		end   SweepEnd
		text  string
	}{
		"the order book cannot be read": {func(b *bench) { b.server.Refuse("/orderbook", 500, "no") }, SweepLook, "it could not be seen whether its order has ended: look at it"},
		"no book can be read": {func(b *bench) {
			b.server.Refuse("/orderbook", 500, "no")
			b.server.Refuse("/positionbook", 500, "no")
		}, SweepUnknown, "its close was accepted, and the books do not show what became of it. Look at the position"},
		"the order book answers very late": {func(b *bench) {
			b.server.Inject("/orderbook", slices.Repeat([]fakeoa.Fault{{Hold: 6 * time.Second, Ignore: true, Drop: true}}, 20)...)
		}, SweepLook, "it could not be seen whether its order has ended: look at it"},
		"the order book is empty": {func(b *bench) {
			b.server.Behave(func(h *fakeoa.Behavior) { h.Shapes.BlankOrders = true })
		}, SweepLook, "it could not be seen whether its order has ended: look at it"},
		"the order book comes back after the close": {func(b *bench) {
			b.server.Behave(func(h *fakeoa.Behavior) { h.Shapes.BlankOrders = true })
			time.AfterFunc(12*time.Second, func() { b.server.Behave(func(h *fakeoa.Behavior) { h.Shapes.BlankOrders = false }) })
		}, SweepClosed, ""},
		"the position book is empty": {func(b *bench) {
			row := fakeoa.Fault{Status: 200, Body: `{"status":"success","mode":"live","data":[]}`}
			b.server.Inject("/positionbook", slices.Repeat([]fakeoa.Fault{row}, 10)...)
		}, SweepClosed, ""},
	} {
		t.Run(name, func(t *testing.T) {
			onBench(t, options{}, func(b *bench) {
				b.hold(longCall)
				b.leave(callStop)
				id := b.readyToClose()
				b.server.Inject("/cancelorder", fakeoa.Fault{Delay: 100 * time.Millisecond})
				tt.setUp(b)
				b.confirm(id)
				r := b.over(id, time.Minute)
				b.holds(contract, market.ProductNRML, "0")
				if got := b.closes(); len(got) != 1 {
					t.Fatalf("closed were %v: %+v", got, r)
				}
				if took := b.server.Requests("/placesmartorder")[0].At.Sub(b.server.Requests("/cancelorder")[0].At); took > endFor+time.Second {
					t.Errorf("it was without its stop for %s", took)
				}
				if l := b.line(r, contract); l.End != tt.end || !strings.Contains(l.Reason, tt.text) {
					t.Error(told(l))
				}
			})
		})
	}
}

// cancelsAndFails waits until the cancel of the first order was answered, and then nothing of
// OpenAlgo can be reached for some time.
func (b *bench) cancelsAndFails(outage time.Duration) {
	b.Helper()
	b.cancelsAnd(20*time.Millisecond, outage, func(h *fakeoa.Behavior, on bool) { h.Unreachable = on })
}

// cancelsTakeTime lets a cancel work a moment after it was accepted. Otherwise the first order
// book, which is asked for in the same instant, shows its end or not by the order of two
// goroutines, and the close leaves sooner in one of the two.
func (b *bench) cancelsTakeTime() {
	b.server.Behave(func(h *fakeoa.Behavior) { h.CancelDelay = 50 * time.Millisecond })
}

// cancelsAnd waits for the first cancel and a moment longer, and then something is wrong with
// OpenAlgo for some time.
func (b *bench) cancelsAnd(moment, outage time.Duration, wrong func(h *fakeoa.Behavior, on bool)) {
	b.Helper()
	for range 100 {
		if len(b.cancels()) > 0 {
			break
		}
		b.wait(10 * time.Millisecond)
	}
	b.wait(moment)
	b.server.Behave(func(h *fakeoa.Behavior) { wrong(h, true) })
	b.wait(outage)
	b.server.Behave(func(h *fakeoa.Behavior) { wrong(h, false) })
}

// OpenAlgo takes requests and answers none, such as behind a proxy or after the computer got
// another address. One read that hangs must not use up the time that the position has.
func TestCloseAllWhenOpenAlgoHangs(t *testing.T) {
	for _, outage := range []time.Duration{3 * time.Second, 7 * time.Second, 9 * time.Second, 11500 * time.Millisecond, 13 * time.Second, 15 * time.Second, 20 * time.Second} {
		t.Run(fmt.Sprint(outage), func(t *testing.T) {
			onBench(t, options{}, func(b *bench) {
				b.hold(longCall)
				b.leave(callStop)
				b.server.Behave(func(h *fakeoa.Behavior) { h.CancelDelay = 500 * time.Millisecond })
				id := b.readyToClose()
				b.confirm(id)
				b.cancelsAnd(20*time.Millisecond, outage, func(h *fakeoa.Behavior, on bool) { h.Hangs = on })
				back := time.Now()
				r := b.over(id, time.Minute)
				if l := b.line(r, contract); l.End != SweepClosed {
					t.Error(told(l))
				}
				b.holds(contract, market.ProductNRML, "0")
				if sent := b.server.Requests("/placesmartorder"); len(sent) != 1 {
					t.Errorf("%d closes", len(sent))
				} else if took := sent[0].At.Sub(back); took > 7*time.Second {
					t.Errorf("the close left %s after OpenAlgo was back", took)
				}
			})
		})
	}
}

// The connection is refused at any moment between the cancel and the close, also at the one in
// which the close leaves. Nothing has reached OpenAlgo then, so the close leaves again.
func TestCloseAllWhenTheCloseIsRefusedAConnection(t *testing.T) {
	const ms = time.Millisecond
	for _, outage := range []time.Duration{2 * time.Second, 9 * time.Second} {
		for moment := time.Duration(0); moment <= 900*ms; moment += 50 * ms {
			onBench(t, options{}, func(b *bench) {
				b.hold(longCall)
				b.leave(callStop)
				id := b.readyToClose()
				b.server.Inject("/cancelorder", fakeoa.Slow(200*ms))
				b.server.Inject("/placesmartorder", fakeoa.Slow(200*ms))
				b.server.Inject("/orderbook", slices.Repeat([]fakeoa.Fault{fakeoa.Slow(300 * ms)}, 60)...)
				b.confirm(id)
				b.cancelsAnd(moment, outage, func(h *fakeoa.Behavior, on bool) { h.Unreachable = on })
				r := b.over(id, time.Minute)
				b.holds(contract, market.ProductNRML, "0")
				if l := b.line(r, contract); l.End != SweepClosed && l.End != SweepUnknown { // the answer to the close can be lost
					t.Errorf("away for %s after %s: %s", outage, moment, told(l))
				}
				b.requests("/placesmartorder", 1)
			})
		}
	}
	// It does not come back in time: the close is given up, and the alarm names the position.
	onBench(t, options{}, func(b *bench) {
		b.hold(longCall)
		b.leave(callStop)
		id := b.readyToClose()
		b.server.Inject("/cancelorder", fakeoa.Slow(200*ms))
		b.server.Inject("/orderbook", slices.Repeat([]fakeoa.Fault{fakeoa.Slow(300 * ms)}, 60)...)
		b.confirm(id)
		b.cancelsAnd(400*ms, 2*time.Minute, func(h *fakeoa.Behavior, on bool) { h.Unreachable = on })
		r := b.over(id, time.Minute)
		if l := b.line(r, contract); l.End != SweepBare && l.End != SweepUnknown || !l.Stop {
			t.Error(told(l))
		}
		if took := r.Result.EndedAt.Sub(b.server.Requests("/cancelorder")[0].At); took > lineFor+2*endFor {
			t.Errorf("it took %s to give up", took)
		}
		b.wait(LookFor)
		b.requests("/placesmartorder", 0)
	})
}

// The computer sleeps, or its clock is set, while a close gets no connection. Whichever clock
// says that more time has passed is right: an hour later the close must not leave any more.
func TestABareCloseDoesNotLeaveAfterASleep(t *testing.T) {
	now := time.Now()
	for name, tt := range map[string]struct {
		until  time.Time
		leaves bool
	}{
		"in time":                        {now.Add(20 * time.Second), true},
		"too late":                       {now.Add(-time.Second), false},
		"the computer slept for an hour": {setClock(t, now.Add(20*time.Second), -time.Hour), false},
		"the clock was set back":         {setClock(t, now.Add(20*time.Second), time.Hour), true},
		"set back, and too late":         {setClock(t, now.Add(-time.Second), time.Hour), false},
	} {
		t.Run(name, func(t *testing.T) {
			window := &fakeDesk{now: &desk.Snapshot{Server: desk.Server{Reach: desk.Up, Mode: trade.ModeLive, ModeAt: now.Round(0)}}}
			e := &engine{cfg: Config{Desk: window}}
			r := &sentRequest{Report: Report{Request: Close{}, Mode: trade.ModeLive}, parent: &sentRequest{}, bare: true, until: tt.until}
			if why := e.lastLook(r); (why == "") != tt.leaves {
				t.Errorf("got %q", why)
			}
			if again := time.Until(tt.until) > sweepEvery && left(now, tt.until) > sweepEvery; again != tt.leaves {
				t.Errorf("another attempt is %t", again)
			}
		})
	}
}

// While a cancel takes its time the order book is read about once a second, and not without a
// pause. A server answers only so many requests, and the orders need them.
func TestCloseAllReadsTheBooksOnceASecond(t *testing.T) {
	onBench(t, options{noOrders: true}, func(b *bench) {
		b.hold(longCall)
		b.leave(callStop)
		b.server.Behave(func(h *fakeoa.Behavior) { h.CancelDelay = 8 * time.Second })
		id := b.readyToClose()
		before := len(b.server.Requests("/orderbook"))
		b.confirm(id)
		b.wait(7 * time.Second)
		if n := len(b.server.Requests("/orderbook")) - before; n < 4 || n > 9 {
			t.Errorf("%d reads in 7 seconds", n)
		}
		b.over(id, time.Minute)
		b.holds(contract, market.ProductNRML, "0")
	})
}

// While the close gets no connection the position is open without its stop. The trader has to
// know that at once, and not when the attempts are over.
func TestCloseAllTellsOfTheStopWhileTheCloseGetsNoConnection(t *testing.T) {
	const ms = time.Millisecond
	onBench(t, options{}, func(b *bench) {
		b.hold(longCall)
		b.leave(callStop)
		id := b.readyToClose()
		b.server.Inject("/orderbook", slices.Repeat([]fakeoa.Fault{fakeoa.Slow(300 * ms)}, 60)...)
		b.cancelsTakeTime()
		b.confirm(id)
		var gone time.Time // since when OpenAlgo is away
		alarm := func() bool {
			r := b.report(id)
			l := b.line(r, contract)
			return l.End == SweepSending && l.Stop && strings.Contains(l.Reason, "OpenAlgo takes no connection") &&
				strings.Contains(r.Text, "1 IS OPEN WITHOUT ITS STOP: "+contract.Symbol+". OpenAlgo takes no connection, so the close is tried again.") && r.State == Sending
		}
		for range 100 {
			if len(b.cancels()) > 0 {
				break
			}
			b.wait(10 * ms)
		}
		b.wait(400 * ms)
		b.server.Behave(func(h *fakeoa.Behavior) { h.Unreachable = true })
		gone = time.Now()
		for !alarm() && time.Since(gone) < 20*time.Second {
			b.wait(100 * ms)
		}
		if took := time.Since(gone); took > 3*time.Second {
			t.Fatalf("no word about the stop after %s: %+v", took, b.report(id))
		}
		b.wait(4 * time.Second)
		b.server.Behave(func(h *fakeoa.Behavior) { h.Unreachable = false })
		r := b.over(id, time.Minute)
		if l := b.line(r, contract); l.End != SweepClosed || l.Stop || strings.Contains(r.Text, "WITHOUT") {
			t.Errorf("%s: %q", told(l), r.Text)
		}
		b.requests("/placesmartorder", 1)
	})
}

// lostCloses gives no close a connection until some moment, and says when the others came.
type lostCloses struct {
	trade.Tickets
	mu       sync.Mutex
	until    time.Time
	tries    []time.Time
	attempts map[string]int
}

func (l *lostCloses) ClosePosition(ctx context.Context, o trade.FullClose) trade.SentResult {
	l.mu.Lock()
	now := time.Now()
	l.tries = append(l.tries, now)
	l.attempts[o.Symbol]++
	lost := now.Before(l.until)
	l.mu.Unlock()
	if lost {
		return trade.SentResult{OrderResult: trade.OrderResult{Outcome: trade.OutcomeNotSent, Message: "no connection", SentAt: now, EndedAt: now}, Unreached: true}
	}
	return l.Tickets.ClosePosition(ctx, o)
}

// Closes get no connection and everything else does. No other position gives up its stop until
// that is over, and the attempts keep the time between two closes.
func TestCloseAllGivesUpNoStopWhileACloseGetsNoConnection(t *testing.T) {
	server := &lostCloses{attempts: map[string]int{}}
	onTwoExchanges(t, options{wrap: func(t trade.Tickets) trade.Tickets { server.Tickets = t; return server }}, func(b *bench) {
		b.hold(longCall, shortPut, longShare)
		b.leave(callStop, putStop)
		id := b.readyToClose()
		server.mu.Lock()
		server.until = time.Now().Add(12 * time.Second)
		server.mu.Unlock()
		b.confirm(id)
		b.wait(11 * time.Second)
		if n := len(b.cancels()); n != 1 {
			t.Errorf("%d stops are cancelled while no close gets through", n)
		}
		r := b.over(id, 2*time.Minute)
		for _, l := range r.Lines {
			if l.End != SweepClosed && l.Position.Ref != stock {
				t.Error(told(l))
			}
		}
		server.mu.Lock()
		defer server.mu.Unlock()
		for i := 1; i < len(server.tries); i++ {
			if gap := server.tries[i].Sub(server.tries[i-1]); gap < closeGap {
				t.Errorf("attempt %d came %s after the one before", i+1, gap)
			}
		}
	})
}

// The close leaves again after an outage, and its answer is slow or gets lost. From then on
// nobody knows whether the position is still open. The report must not say that it is, since a
// trader who then closes it by hand opens a new one, and it must not be quiet about it either.
func TestCloseAllSaysThatTheCloseHasLeftAgain(t *testing.T) {
	const ms = time.Millisecond
	for name, tt := range map[string]struct {
		fault fakeoa.Fault
		held  string        // while there is no answer
		alarm time.Duration // how long the report speaks of it at least
		ends  []SweepEnd
	}{
		"a slow answer":  {fakeoa.Slow(25 * time.Second), "0", 24 * time.Second, []SweepEnd{SweepClosed}},
		"a lost answer":  {fakeoa.LostReply(), "0", 0, []SweepEnd{SweepClosed, SweepUnknown}},
		"a lost request": {fakeoa.LostRequest(), "130", 9 * time.Second, []SweepEnd{SweepBare, SweepUnknown}},
	} {
		t.Run(name, func(t *testing.T) {
			onBench(t, options{}, func(b *bench) {
				b.hold(longCall)
				b.leave(callStop)
				id := b.readyToClose()
				b.server.Inject("/placesmartorder", tt.fault)
				b.server.Inject("/orderbook", slices.Repeat([]fakeoa.Fault{fakeoa.Slow(300 * ms)}, 60)...)
				b.cancelsTakeTime()
				b.confirm(id)
				b.cancelsAnd(400*ms, 3*time.Second, func(h *fakeoa.Behavior, on bool) { h.Unreachable = on })
				var left time.Time // when the close reached OpenAlgo
				var spoke time.Duration
				for end := time.Now().Add(time.Minute); ; b.wait(100 * ms) {
					r := b.report(id)
					if r.State.Ended() {
						break
					}
					if time.Now().After(end) {
						t.Fatalf("it is not over: %+v", r)
					}
					if left.IsZero() {
						if len(b.server.Requests("/placesmartorder")) > 0 {
							left = time.Now()
						}
						continue
					}
					since, l := time.Since(left), b.line(r, contract)
					if since < answerSoon+sweepEvery {
						continue
					}
					if strings.Contains(r.Text, "IS OPEN") || strings.Contains(r.Text, "takes no connection") {
						t.Fatalf("%s after the close has arrived: %q", since, r.Text)
					}
					switch unanswered := l.End == SweepUnanswered; {
					case unanswered:
						spoke = since
						if !l.Stop || r.State != Sending || !strings.HasPrefix(r.Text, "1 MAY BE OPEN WITHOUT ITS STOP: "+contract.Symbol+". There is no answer to the close yet.") {
							t.Fatalf("%s: %q", told(l), r.Text)
						}
						b.holds(contract, market.ProductNRML, tt.held)
					case since < tt.alarm:
						t.Fatalf("no word about the stop after %s: %s, %q", since, told(l), r.Text)
					}
				}
				if spoke < tt.alarm {
					t.Errorf("it was told for %s, want %s", spoke, tt.alarm)
				}
				if l := b.line(b.report(id), contract); !slices.Contains(tt.ends, l.End) {
					t.Error(told(l))
				}
				b.requests("/placesmartorder", 1)
			})
		})
	}
}

// One close got no connection and then a slow answer. The next position waits for it a few
// seconds, as for any other close, and not until the answer is there.
func TestCloseAllGoesOnBesideACloseThatHasLeftAgain(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.hold(longCall, shortPut)
		b.leave(callStop, putStop)
		id := b.readyToClose()
		b.server.Inject("/placesmartorder", fakeoa.Slow(25*time.Second))
		b.server.Inject("/orderbook", slices.Repeat([]fakeoa.Fault{fakeoa.Slow(300 * time.Millisecond)}, 60)...)
		b.cancelsTakeTime()
		b.confirm(id)
		b.cancelsAnd(400*time.Millisecond, time.Second, func(h *fakeoa.Behavior, on bool) { h.Unreachable = on })
		b.over(id, 2*time.Minute)
		first, next := b.server.Requests("/placesmartorder")[0].At, b.server.Requests("/cancelorder")[1].At
		if wait := next.Sub(first); wait < probeWait || wait > 9*time.Second {
			t.Errorf("the next stop was cancelled %s after the first close", wait)
		}
		b.holds(contract, market.ProductNRML, "0")
		b.holds(put, market.ProductNRML, "0")
		b.requests("/placesmartorder", 2)
	})
}

// A part of the stop fills during the review, and the books are slow. The first order book that
// arrives is from before the cancel and shows only the fill. The next one shows the end of the
// stop, and the position is closed then.
func TestCloseAllWaitsForASlowBookAfterAFill(t *testing.T) {
	for name, books := range map[string][]string{
		"the order book":    {"/orderbook"},
		"the position book": {"/positionbook"},
		"all books":         {"/orderbook", "/positionbook", "/tradebook"},
	} {
		for slow := 5 * time.Second; slow <= 9500*time.Millisecond; slow += 500 * time.Millisecond {
			for lead := time.Duration(0); lead <= 3*time.Second; lead += 600 * time.Millisecond {
				onBench(t, options{}, func(b *bench) {
					b.hold(longCall)
					stop := b.leave(callStop)[0]
					id := b.readyToClose()
					b.server.FillPart(trade.ModeLive, stop, "65")
					for _, book := range books {
						b.server.Inject(book, slices.Repeat([]fakeoa.Fault{fakeoa.Slow(slow)}, 60)...)
					}
					b.wait(lead)
					b.confirm(id)
					r := b.over(id, 2*time.Minute)
					held, l := b.server.Position(b.server.Mode(), contract, market.ProductNRML).Quantity, b.line(r, contract)
					if !held.IsZero() && (l.End != SweepKept || !l.Stop || !b.working(stop)) {
						t.Errorf("%s takes %s, for %s: %s are left, %s", name, slow, lead, held, told(l))
					}
				})
			}
		}
	}
}

// A request that got no connection leaves again only as the close of a position that has lost
// its orders. Everything else that the trader confirmed is not sent when it cannot leave now.
func TestOnlyABareCloseLeavesAgain(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.hold(longCall)
		id := b.readyToClose()
		b.server.Behave(func(h *fakeoa.Behavior) { h.Unreachable = true })
		b.confirm(id)
		b.wait(2 * time.Second)
		b.server.Behave(func(h *fakeoa.Behavior) { h.Unreachable = false })
		r := b.over(id, time.Minute)
		b.requests("/placesmartorder", 0)
		if l := b.line(r, contract); l.End == SweepClosed || l.Stop {
			t.Error(told(l))
		}
		b.holds(contract, market.ProductNRML, "130")
	})
}

// The last order book still shows the stop, and its accepted cancel arrives after it. Nobody knows
// what became of the close, so the stop may be gone too, and the report has to say so.
func TestCloseAllWarnsOfACancelOnItsWay(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.hold(longCall)
		stop := b.leave(callStop)[0]
		id := b.readyToClose()
		b.server.Behave(func(h *fakeoa.Behavior) { h.Shapes.BlankOrders, h.CancelDelay = true, 40*time.Second })
		b.server.Inject("/placesmartorder", fakeoa.LostRequest())
		b.confirm(id)
		time.AfterFunc(10500*time.Millisecond, func() { b.server.Behave(func(h *fakeoa.Behavior) { h.Shapes.BlankOrders = false }) })
		r := b.over(id, time.Minute)
		if o := b.server.Orders(trade.ModeLive)[1]; o.ID != stop || o.Status.Ended() {
			t.Fatalf("the stop is %+v", o)
		}
		if l := b.line(r, contract); l.End != SweepUnknown && l.End != SweepStillOpen || l.End == SweepUnknown && !l.Stop {
			t.Error(told(l))
		}
	})
}

// The stop has filled while no order book could be read, and the close that left without one
// rests at the broker. It can open a position, and nothing is held that could be "still open".
func TestCloseAllNamesACloseThatRestsOnNothing(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.hold(longCall)
		stop := b.leave(callStop)[0]
		b.server.Behave(func(h *fakeoa.Behavior) { h.BookDelay = 3 * time.Second })
		b.wait(4 * time.Second)
		id := b.readyToClose()
		b.server.Behave(func(h *fakeoa.Behavior) { h.Shapes.BlankOrders, h.CancelDelay = true, 15*time.Second })
		b.confirm(id)
		time.AfterFunc(8*time.Second, func() { b.fills(stop) })
		b.server.Plan(fakeoa.NeverFilled())
		time.AfterFunc(11*time.Second, func() { b.server.Behave(func(h *fakeoa.Behavior) { h.Shapes.BlankOrders = false }) })
		r := b.over(id, time.Minute)
		if l := b.line(r, contract); l.End != SweepLook || l.Reason != "the order that was to close it is still open and can open a new position" {
			t.Error(told(l))
		}
		b.holds(contract, market.ProductNRML, "0")
	})
}

// OpenAlgo is out of reach for some seconds when the stop is gone. Nobody knows its mode for a
// while then, and that is no reason to leave the position open.
func TestCloseAllAfterAnOutage(t *testing.T) {
	for _, outage := range []time.Duration{3 * time.Second, 5 * time.Second, 6 * time.Second, 7 * time.Second, 8 * time.Second, 9 * time.Second, 10 * time.Second, 12 * time.Second, 20 * time.Second} {
		t.Run(fmt.Sprint(outage), func(t *testing.T) {
			onTwoExchanges(t, options{}, func(b *bench) {
				b.hold(longCall, longTwin)
				b.leave(callStop, buying(selling, on(twin, market.ProductMIS, "10"), priced(trade.PriceStopMarket, "0", "1400")))
				b.server.Behave(func(h *fakeoa.Behavior) { h.CancelDelay = 500 * time.Millisecond })
				b.confirm(b.readyToClose())
				b.cancelsAndFails(outage)
				r := b.over(b.tickets.Snapshot().Reports[0].ID, time.Minute)
				if l := b.line(r, contract); l.End != SweepClosed {
					t.Error(told(l))
				}
				b.holds(contract, market.ProductNRML, "0")
				// The next one has not begun, and keeps its stop.
				if l := b.line(r, twin); outage > desk.UnreachableAfter && (l.End != SweepNotSent || !strings.Contains(l.Reason, "whether OpenAlgo is in live or sandbox mode")) {
					t.Error(told(l))
				}
			})
		})
	}
}

func TestCloseAllWhenAnOutageHidesTheMode(t *testing.T) {
	for name, tt := range map[string]struct {
		outage time.Duration
		mode   trade.Mode
		reason string
	}{
		"it comes back in the other mode": {8 * time.Second, trade.ModeSandbox, "OpenAlgo changed its mode, so nothing was sent"},
		"it does not come back in time":   {50 * time.Second, trade.ModeLive, "it is not known whether OpenAlgo is in live or sandbox mode, so nothing was sent"},
	} {
		t.Run(name, func(t *testing.T) {
			onBench(t, options{}, func(b *bench) {
				b.hold(longCall)
				b.leave(callStop)
				id := b.readyToClose()
				b.server.Behave(func(h *fakeoa.Behavior) { h.CancelDelay = 500 * time.Millisecond })
				b.confirm(id)
				time.AfterFunc(tt.outage/2, func() { b.server.SetMode(tt.mode) })
				b.cancelsAndFails(tt.outage)
				r := b.over(id, time.Minute)
				if l := b.line(r, contract); l.End != SweepUnknown || !l.Stop || !strings.HasPrefix(l.Reason, tt.reason) {
					t.Error(told(l))
				}
				b.wait(LookFor)
				b.requests("/placesmartorder", 0)
			})
		})
	}
}

// OpenAlgo is out of reach before anything is known about the cancel, or with a part of the
// position closed. What the books say after the outage still counts.
func TestCloseAllWaitsForTheBooksAfterAnOutage(t *testing.T) {
	half := func(o trade.NewOrder) trade.NewOrder {
		o.Quantity = d("65")
		return o
	}
	for name, tt := range map[string]struct {
		orders []trade.NewOrder
		setUp  func(b *bench, ids []string)
	}{
		"the answer to the cancel is lost": {[]trade.NewOrder{callStop}, func(b *bench, _ []string) {
			b.server.Inject("/cancelorder", fakeoa.LostReply())
		}},
		"the target was filled": {[]trade.NewOrder{half(callStop), half(callGoal)}, func(b *bench, ids []string) {
			b.server.FillPart(trade.ModeLive, ids[1], "65")
			b.wait(1500 * time.Millisecond)
		}},
		"a part of the stop was filled": {[]trade.NewOrder{callStop}, func(b *bench, ids []string) {
			b.server.FillPart(trade.ModeLive, ids[0], "65")
		}},
	} {
		for _, outage := range []time.Duration{9 * time.Second, 12 * time.Second, 20 * time.Second} {
			t.Run(fmt.Sprintf("%s, %s", name, outage), func(t *testing.T) {
				onBench(t, options{}, func(b *bench) {
					b.hold(longCall)
					ids := b.leave(tt.orders...)
					id := b.readyToClose()
					tt.setUp(b, ids)
					b.server.Behave(func(h *fakeoa.Behavior) { h.CancelDelay = 500 * time.Millisecond })
					b.confirm(id)
					b.cancelsAndFails(outage)
					r := b.over(id, time.Minute)
					if l := b.line(r, contract); l.End != SweepClosed {
						t.Error(told(l))
					}
					b.holds(contract, market.ProductNRML, "0")
					b.requests("/placesmartorder", 1)
				})
			})
		}
	}
}

// An order update tells the end of the stop while no request gets through. The close waits until
// one does, and not only for the five seconds that any request has.
func TestCloseAllKnowsTheEndOfAStopDuringAnOutage(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.hold(longCall)
		b.leave(callStop)
		id := b.readyToClose()
		b.server.Behave(func(h *fakeoa.Behavior) { h.CancelDelay = 500 * time.Millisecond })
		b.confirm(id)
		time.AfterFunc(8*time.Second, func() {
			b.desk.show(func(s *desk.Snapshot) {
				s.Orders.Rows = slices.Clone(s.Orders.Rows)
				for i := range s.Orders.Rows {
					if !s.Orders.Rows[i].Status.Ended() {
						s.Orders.Rows[i].Status = trade.OrderCancelled
					}
				}
			})
		})
		b.cancelsAndFails(18 * time.Second)
		if r := b.report(id); r.State != Sending {
			t.Errorf("it did not wait: %+v", r)
		}
		if l := b.line(b.over(id, time.Minute), contract); l.End != SweepClosed {
			t.Error(told(l))
		}
		b.holds(contract, market.ProductNRML, "0")
	})
}

// The cancel is accepted and has done nothing, which shows only after the outage.
func TestCloseAllLooksAgainAfterAnOutage(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.hold(longCall)
		stop := b.leave(callStop)[0]
		id := b.readyToClose()
		b.server.Behave(func(h *fakeoa.Behavior) { h.IgnoreCancels = true })
		b.confirm(id)
		b.cancelsAndFails(12 * time.Second)
		r := b.over(id, time.Minute)
		if l := b.line(r, contract); l.End != SweepKept || !l.Stop || !b.working(stop) {
			t.Error(told(l))
		}
		b.requests("/placesmartorder", 0)
	})
}

// The first order book after the answer still shows the stop, and then none can be read. That
// look is no proof that the stop is there ten seconds later.
func TestCloseAllWhenTheStopWasSeenOnce(t *testing.T) {
	for name, silent := range map[string]func(b *bench){
		"the order book cannot be read": func(b *bench) { b.server.Refuse("/orderbook", 500, "no") },
		"the order book is empty":       func(b *bench) { b.server.Behave(func(h *fakeoa.Behavior) { h.Shapes.BlankOrders = true }) },
	} {
		t.Run(name, func(t *testing.T) {
			onBench(t, options{}, func(b *bench) {
				b.hold(longCall)
				b.leave(callStop)
				id := b.readyToClose()
				b.server.Behave(func(h *fakeoa.Behavior) { h.CancelDelay = 500 * time.Millisecond })
				b.confirm(id)
				b.wait(400 * time.Millisecond)
				silent(b)
				r := b.over(id, time.Minute)
				if l := b.line(r, contract); l.End != SweepLook || l.Reason != "it could not be seen whether its order has ended: look at it" {
					t.Error(told(l))
				}
				b.holds(contract, market.ProductNRML, "0")
			})
		})
	}
	// The same when the cancel itself has no answer. Nothing is closed then, and nobody says
	// that the stop is still there.
	onBench(t, options{}, func(b *bench) {
		b.hold(longCall)
		b.leave(callStop)
		id := b.readyToClose()
		b.server.Behave(func(h *fakeoa.Behavior) { h.CancelDelay = 1500 * time.Millisecond })
		b.server.Inject("/cancelorder", fakeoa.LostReply())
		b.confirm(id)
		b.wait(1200 * time.Millisecond)
		b.server.Refuse("/orderbook", 500, "no")
		r := b.over(id, time.Minute)
		if l := b.line(r, contract); l.End != SweepUnknown || !l.Stop || !strings.HasPrefix(r.Text, "1 MAY BE OPEN WITHOUT ITS STOP: ") {
			t.Errorf("%s in %q", told(l), r.Text)
		}
		b.requests("/placesmartorder", 0)
	})
}

// A line is left because its stop was seen a moment ago, and it has gone since.
func TestCloseAllLooksOnceMoreAtTheEnd(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.hold(longCall)
		b.leave(callStop)
		id := b.readyToClose()
		b.server.Behave(func(h *fakeoa.Behavior) { h.CancelDelay = 7 * time.Second })
		b.confirm(id)
		b.wait(6500 * time.Millisecond)
		b.server.Refuse("/orderbook", 500, "no")
		b.wait(5 * time.Second)
		if r := b.report(id); r.State != Looking {
			t.Errorf("it is over already: %+v", r)
		}
		b.server.Refuse("/orderbook", 0, "")
		r := b.over(id, time.Minute)
		if l := b.line(r, contract); l.End != SweepBare || !l.Stop {
			t.Error(told(l))
		}
	})
}

// A line is left because its stop still works, and the cancel arrives while others are closed.
func TestCloseAllLooksOnceMoreAtAStopThatStayed(t *testing.T) {
	onTwoExchanges(t, options{}, func(b *bench) {
		b.hold(longCall, longShare)
		b.leave(callStop, shareStop)
		id := b.readyToClose()
		b.server.Inject("/cancelorder", fakeoa.LostReply(), fakeoa.Slow(time.Second))
		b.server.Behave(func(h *fakeoa.Behavior) { h.CancelDelay = 10200 * time.Millisecond })
		b.confirm(id)
		b.wait(2 * time.Second)
		b.server.Behave(func(h *fakeoa.Behavior) { h.CancelDelay = 0 })
		r := b.over(id, time.Minute)
		if l := b.line(r, contract); l.End != SweepBare || !l.Stop || !strings.HasPrefix(r.Text, "1 IS OPEN WITHOUT ITS STOP: ") {
			t.Errorf("%s in %q", told(l), r.Text)
		}
		b.holds(contract, market.ProductNRML, "130")
		b.holds(stock, market.ProductMIS, "0")
	})
}

// Its stop was filled after all, and only the position book says what is held then.
func TestCloseAllWhenAStopFillsAfterABlindClose(t *testing.T) {
	for name, tt := range map[string]struct {
		after  time.Duration
		held   string
		end    SweepEnd
		reason string
	}{
		"before the close": {5 * time.Second, "0", SweepBefore, "its own order closed it"},
		"after the close":  {10800 * time.Millisecond, "-130", SweepStillOpen, "its close was filled, and the position book shows -130"},
		// Its close is refused then.
		"before a close that is refused": {5 * time.Second, "0", SweepBefore, "its own order closed it"},
	} {
		t.Run(name, func(t *testing.T) {
			onBench(t, options{}, func(b *bench) {
				b.hold(longCall)
				stop := b.leave(callStop)[0]
				id := b.readyToClose()
				b.server.Behave(func(h *fakeoa.Behavior) { h.Shapes.BlankOrders, h.IgnoreCancels = true, true })
				if strings.Contains(name, "refused") {
					b.server.Inject("/placesmartorder", fakeoa.RateLimited())
				}
				b.confirm(id)
				time.AfterFunc(tt.after, func() { b.fills(stop) })
				time.AfterFunc(11*time.Second, func() { b.server.Behave(func(h *fakeoa.Behavior) { h.Shapes.BlankOrders = false }) })
				r := b.over(id, time.Minute)
				b.holds(contract, market.ProductNRML, tt.held)
				if l := b.line(r, contract); l.End != tt.end || l.Reason != tt.reason {
					t.Error(told(l))
				}
			})
		})
	}
}

// A position book from before the fill of the stop shows no position, and it is not the truth.
func TestCloseAllCountsWhatItsOrdersTraded(t *testing.T) {
	for _, after := range []time.Duration{11 * time.Second, 12500 * time.Millisecond} { // the close leaves after 10
		onBench(t, options{}, func(b *bench) {
			b.hold(longCall)
			stop := b.leave(callStop)[0]
			b.server.Behave(func(h *fakeoa.Behavior) { h.BookDelay = 3 * time.Second })
			b.wait(4 * time.Second)
			id := b.readyToClose()
			b.server.Behave(func(h *fakeoa.Behavior) { h.Shapes.BlankOrders, h.IgnoreCancels = true, true })
			b.confirm(id)
			time.AfterFunc(after, func() { b.fills(stop) })
			time.AfterFunc(11500*time.Millisecond, func() { b.server.Behave(func(h *fakeoa.Behavior) { h.Shapes.BlankOrders = false }) })
			r := b.over(id, time.Minute)
			b.holds(contract, market.ProductNRML, "-130")
			if l := b.line(r, contract); l.End != SweepStillOpen || l.Reason != "its close was filled, and the position book shows -130" {
				t.Errorf("a fill after %s: %s", after, told(l))
			}
		})
	}
	// The book does not get there in time.
	onBench(t, options{}, func(b *bench) {
		b.hold(longCall)
		stop := b.leave(callStop)[0]
		b.server.Behave(func(h *fakeoa.Behavior) { h.BookDelay = 20 * time.Second })
		b.wait(21 * time.Second)
		id := b.readyToClose()
		b.server.Behave(func(h *fakeoa.Behavior) { h.Shapes.BlankOrders, h.IgnoreCancels = true, true })
		b.confirm(id)
		time.AfterFunc(11*time.Second, func() {
			b.fills(stop)
			b.server.Behave(func(h *fakeoa.Behavior) { h.Shapes.BlankOrders = false })
		})
		r := b.over(id, time.Minute)
		if l := b.line(r, contract); l.End != SweepUnknown || l.Reason != "one of its orders was filled at about the same time as its close. Look at the position" {
			t.Error(told(l))
		}
	})
}

// OpenAlgo works out a close from a position book that can be old, so a close that has filled
// does not say what is left. Only a position book from after it does.
func TestCloseAllChecksThePositionBook(t *testing.T) {
	const unread = "its close was filled, and no position book has shown it since. Look at the position"
	elsewhere := func(side trade.Side, quantity string) func(b *bench) {
		return func(b *bench) {
			b.server.TradeElsewhere(trade.ModeLive, contract, market.ProductNRML, side, quantity)
		}
	}
	for name, tt := range map[string]struct {
		late   time.Duration  // the position book, also for OpenAlgo itself
		stop   bool           // it has one
		before func(b *bench) // directly before Enter
		after  func(b *bench) // when the close has filled
		end    SweepEnd
		reason string
		text   string // of the report, how it begins
		left   string
	}{
		"it is closed":                        {end: SweepClosed, text: "It is closed.", left: "0"},
		"the book is late":                    {late: 6 * time.Second, end: SweepClosed, text: "It is closed.", left: "0"},
		"the book does not list it any more":  {before: func(b *bench) { b.server.Behave(func(h *fakeoa.Behavior) { h.HideFlatRows = true }) }, end: SweepClosed, text: "It is closed.", left: "0"},
		"the book is far too late":            {late: 20 * time.Second, end: SweepUnknown, reason: "its close was filled, and the position book still shows 130. Look at the position", text: "1 UNKNOWN: ", left: "0"},
		"the book is far too late for a stop": {late: 20 * time.Second, stop: true, end: SweepUnknown, reason: "its close was filled, and the position book still shows 130. Look at the position", text: "1 MAY BE OPEN WITHOUT ITS STOP: ", left: "0"},
		"another program bought more": {
			late: 2 * time.Second, before: elsewhere(trade.Buy, "65"), end: SweepUnknown,
			reason: "its close was filled, and the position book still shows 65. Look at the position", text: "1 UNKNOWN: ", left: "65",
		},
		"another program bought much more": {
			late: 2 * time.Second, stop: true, before: elsewhere(trade.Buy, "195"), end: SweepBare,
			reason: "its close was filled, and the position book shows 195", text: "1 IS OPEN WITHOUT ITS STOP: ", left: "195",
		},
		"another program closed a part": {
			late: 2 * time.Second, before: elsewhere(trade.Sell, "65"), end: SweepStillOpen,
			reason: "its close was filled, and the position book shows -65", text: "1 STILL OPEN: ", left: "-65",
		},
		// It is empty for a second, and that is not the truth.
		"another program bought more, and the book is empty at first": {before: func(b *bench) {
			b.server.CacheBook() // OpenAlgo still knows the old size
			elsewhere(trade.Buy, "65")(b)
		}, after: func(b *bench) {
			b.server.Behave(func(h *fakeoa.Behavior) { h.EmptyBook = true })
			time.AfterFunc(1900*time.Millisecond, func() { b.server.Behave(func(h *fakeoa.Behavior) { h.EmptyBook = false }) })
		}, end: SweepUnknown, reason: "its close was filled, and the position book still shows 65. Look at the position", text: "1 UNKNOWN: ", left: "65"},
		// It was more than before the close, so an empty book does not say that it is gone.
		"another program bought much more, and the book is empty after that": {stop: true, before: func(b *bench) {
			b.server.CacheBook()
			elsewhere(trade.Buy, "195")(b)
		}, after: func(b *bench) {
			time.AfterFunc(2*time.Second, func() { b.server.Behave(func(h *fakeoa.Behavior) { h.EmptyBook = true }) })
		}, end: SweepUnknown, reason: "its close was filled, and the position book still shows 195. Look at the position", text: "1 MAY BE OPEN WITHOUT ITS STOP: ", left: "195"},
		"another program bought more, and the book is empty now and then": {before: func(b *bench) {
			b.server.CacheBook()
			elsewhere(trade.Buy, "65")(b)
		}, after: func(b *bench) {
			for _, at := range []time.Duration{2500 * time.Millisecond, 5 * time.Second} {
				time.AfterFunc(at, func() { b.server.Behave(func(h *fakeoa.Behavior) { h.EmptyBook = true }) })
				time.AfterFunc(at+2200*time.Millisecond, func() { b.server.Behave(func(h *fakeoa.Behavior) { h.EmptyBook = false }) })
			}
		}, end: SweepUnknown, reason: "its close was filled, and the position book still shows 65. Look at the position", text: "1 UNKNOWN: ", left: "65"},
		"the book cannot be read": {after: func(b *bench) { b.server.Refuse("/positionbook", 500, "no") }, end: SweepUnknown, reason: unread, text: "1 UNKNOWN: ", left: "0"},
	} {
		t.Run(name, func(t *testing.T) {
			onBench(t, options{}, func(b *bench) {
				b.hold(longCall)
				if tt.stop {
					b.leave(callStop)
				}
				b.server.Behave(func(h *fakeoa.Behavior) { h.BookDelay = tt.late })
				b.wait(tt.late + time.Second)
				id := b.readyToClose()
				if tt.before != nil {
					tt.before(b)
				}
				b.confirm(id)
				for range 100 {
					if len(b.closes()) > 0 {
						break
					}
					b.wait(10 * time.Millisecond)
				}
				if tt.after != nil {
					tt.after(b)
				}
				b.wait(500 * time.Millisecond)
				if l := b.line(b.report(id), contract); l.End != SweepChecking {
					t.Errorf("nobody can know it yet: %s", told(l))
				}
				r := b.over(id, time.Minute)
				l := b.line(r, contract)
				if l.End == SweepBare && strings.HasSuffix(name, "the book is empty after that") { // it was read twice before
					tt.end, tt.reason, tt.text = SweepBare, "its close was filled, and the position book shows 195", "1 IS OPEN WITHOUT ITS STOP: "
				}
				if l.End != tt.end || l.Reason != tt.reason || !strings.HasPrefix(r.Text, tt.text) || (r.State == Accepted) != (tt.end == SweepClosed) {
					t.Errorf("%s in %q, state %d", told(l), r.Text, r.State)
				}
				if l.Private != strings.Contains(l.Reason, "shows") {
					t.Errorf("a size is private: %s", told(l))
				}
				b.holds(contract, market.ProductNRML, tt.left)
				b.requests("/placesmartorder", 1)
				// The book can still show it later. Nothing that happens then makes it worse.
				if tt.left != "0" {
					elsewhere(trade.Buy, "650")(b)
				}
				b.tickets.Review(CancelAll{}) // it reads the position book again and again
				b.wait(20 * time.Second)
				later := b.line(b.report(id), contract)
				if tt.left == "0" && tt.after == nil && later.End != SweepClosed || tt.left != "0" && later != l {
					t.Errorf("after some time: %s", told(later))
				}
			})
		})
	}
}

// An empty position book is not the truth as long as another position of the list is open.
func TestCloseAllDoesNotBelieveAnEmptyBookBesideAnOpenPosition(t *testing.T) {
	soldHolding := buying(selling, on(stock, market.ProductCNC, "5"))
	for name, tt := range map[string]struct {
		hold    []trade.NewOrder
		unknown bool
	}{
		"another one was not closed":       {[]trade.NewOrder{longShare, longCall}, true},
		"another one was not to be closed": {[]trade.NewOrder{longShare, soldHolding}, true},
		"there is no other one":            {[]trade.NewOrder{longShare}, false},
	} {
		t.Run(name, func(t *testing.T) {
			onTwoExchanges(t, options{}, func(b *bench) {
				b.hold(tt.hold...)
				if slices.Contains(tt.hold, longCall) {
					b.leave(callStop)
				}
				id := b.readyToClose()
				b.server.Inject("/cancelorder", fakeoa.LostRequest()) // the call stays
				b.confirm(id)
				b.wait(200 * time.Millisecond)
				b.server.Behave(func(h *fakeoa.Behavior) { h.EmptyBook = true })
				l := b.line(b.over(id, time.Minute), stock)
				if want := "its close was filled, and no position book has shown it since. Look at the position"; tt.unknown && (l.End != SweepUnknown || l.Reason != want) || !tt.unknown && l.End != SweepClosed {
					t.Error(told(l))
				}
			})
		})
	}
}

// With two stops, the position has not kept its stop when one of them is gone, or may be.
func TestCloseAllWithTwoStops(t *testing.T) {
	half := callStop
	half.Quantity = d("65")
	for name, tt := range map[string]struct {
		setUp  func(b *bench)
		end    SweepEnd
		stop   bool
		reason string
		text   string
	}{
		"the second cancel is refused": {
			func(b *bench) { b.server.Inject("/cancelorder", fakeoa.Fault{}, fakeoa.RateLimited()) },
			SweepKept, false, "only a part of its stops is left: ", "1 not closed: ",
		},
		"nobody knows about the first": {func(b *bench) {
			b.server.Inject("/cancelorder", fakeoa.LostReply())
			b.server.Refuse("/orderbook", 500, "no")
		}, SweepUnknown, true, "no order book has shown whether the cancel of its order worked. Look at the order", "1 MAY BE OPEN WITHOUT ITS STOP: "},
		"the first is refused": {func(b *bench) { b.server.Inject("/cancelorder", fakeoa.RateLimited()) }, SweepKept, true, "", "1 not closed: "},
	} {
		t.Run(name, func(t *testing.T) {
			onBench(t, options{}, func(b *bench) {
				b.hold(longCall)
				b.leave(half, half)
				id := b.readyToClose()
				tt.setUp(b)
				b.confirm(id)
				r := b.over(id, time.Minute)
				if l := b.line(r, contract); l.End != tt.end || l.Stop != tt.stop || !strings.HasPrefix(l.Reason, tt.reason) || !strings.HasPrefix(r.Text, tt.text) {
					t.Errorf("%s in %q", told(l), r.Text)
				}
				b.requests("/placesmartorder", 0)
			})
		})
	}
}

// The check costs no time between two positions.
func TestCloseAllDoesNotWaitForTheCheck(t *testing.T) {
	onTwoExchanges(t, options{}, func(b *bench) {
		b.hold(longCall, longShare, longTwin)
		b.leave(callStop, shareStop)
		b.server.Behave(func(h *fakeoa.Behavior) { h.BookDelay = 7 * time.Second })
		b.wait(8 * time.Second)
		id := b.readyToClose()
		b.confirm(id)
		b.wait(4 * time.Second)
		if got := b.closes(); len(got) != 3 {
			t.Errorf("closed were %v after 4 seconds", got)
		}
		if r := b.report(id); r.State != Looking || r.Lines[0].End != SweepChecking {
			t.Errorf("got %+v", r)
		}
		if r := b.over(id, time.Minute); r.Text != "All 3 are closed." {
			t.Errorf("got %q", r.Text)
		}
	})
}

// No book of the old mode can be read any more, so nobody knows whether the stop is gone.
func TestCloseAllDoesNotSayMoreThanItKnows(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.hold(longCall)
		b.leave(callStop)
		id := b.readyToClose()
		b.server.Behave(func(h *fakeoa.Behavior) { h.CancelDelay, h.Shapes.BlankOrders = 15*time.Second, true })
		b.confirm(id)
		b.wait(500 * time.Millisecond)
		b.server.SetMode(trade.ModeSandbox)
		r := b.over(id, time.Minute)
		if l := b.line(r, contract); l.End != SweepUnknown || !l.Stop || !strings.HasPrefix(l.Reason, "OpenAlgo changed its mode") {
			t.Errorf("got %+v", l)
		}
		if r.Text != "1 MAY BE OPEN WITHOUT ITS STOP: "+contract.Symbol+"." || r.State != Unknown {
			t.Errorf("got %q in the state %d", r.Text, r.State)
		}
		b.requests("/placesmartorder", 0)
	})
}

// The closing order is seen as open once, and fills when no order book can be read any more.
func TestCloseAllDoesNotSayFromAnOldBookThatACloseIsOpen(t *testing.T) {
	for name, silent := range map[string]func(b *bench){
		"it cannot be read": func(b *bench) { b.server.Refuse("/orderbook", 500, "no") },
		"it is empty":       func(b *bench) { b.server.Behave(func(h *fakeoa.Behavior) { h.Shapes.BlankOrders = true }) },
		"it is read":        nil,
	} {
		t.Run(name, func(t *testing.T) {
			onBench(t, options{}, func(b *bench) {
				b.hold(longCall)
				b.leave(callStop)
				id := b.readyToClose()
				plan := fakeoa.Plan{Delay: 3 * time.Second}
				if silent == nil {
					plan = fakeoa.NeverFilled()
				}
				b.server.Plan(plan)
				b.confirm(id)
				b.wait(2500 * time.Millisecond)
				end, reason := SweepBare, "its close was accepted, and has not filled yet. Look at the order"
				if silent != nil {
					silent(b)
					end, reason = SweepUnknown, "its close was accepted, and the last order books do not show whether it has filled. Look at the order"
				}
				r := b.over(id, time.Minute)
				if l := b.line(r, contract); l.End != end || !l.Stop || l.Reason != reason {
					t.Error(told(l))
				}
			})
		})
	}
}

// OpenAlgo finds nothing when the broker answers it with an empty book too. That is not a
// closed position.
func TestCloseAllWhenOpenAlgoFindsNothing(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.hold(longCall)
		b.leave(callStop)
		id := b.readyToClose()
		b.server.Behave(func(h *fakeoa.Behavior) { h.EmptyBook = true })
		b.confirm(id)
		r := b.over(id, time.Minute)
		b.holds(contract, market.ProductNRML, "130")
		if l := b.line(r, contract); l.End != SweepUnknown || !l.Stop || l.Reason != "OpenAlgo found nothing to close. Look at your broker" || r.State != Unknown {
			t.Errorf("got %+v", r)
		}
		b.requests("/placesmartorder", 1)
	})
	for _, isError := range []bool{false, true} {
		onBench(t, options{}, func(b *bench) {
			b.hold(longCall, longShare)
			b.leave(callStop)
			b.server.Behave(func(h *fakeoa.Behavior) { h.FlatIsError = isError })
			id := b.readyToClose()
			b.confirm(id)
			// Another program is faster.
			b.server.TradeElsewhere(trade.ModeLive, contract, market.ProductNRML, trade.Sell, "130")
			r := b.over(id, time.Minute)
			b.holds(contract, market.ProductNRML, "0")
			if l := b.line(r, contract); l.End != SweepBefore || r.State != Accepted || r.Text != "1 closed. 1 was closed before." {
				t.Errorf("got %+v", r)
			}
			if len(b.cancels()) != 1 {
				t.Error("its stop is left, which can open a new position")
			}
		})
	}
}

// The row is flat by the time of the close. The side of the close is still the one that takes
// away from what was held, since an order without an answer is looked for by it.
func TestCloseAllKeepsTheSideOfAClose(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.hold(shortPut)
		b.leave(putStop)
		id := b.readyToClose()
		b.server.Behave(func(h *fakeoa.Behavior) { h.CancelDelay = 3 * time.Second })
		b.confirm(id)
		b.server.TradeElsewhere(trade.ModeLive, put, market.ProductNRML, trade.Buy, "65")
		b.over(id, time.Minute)
		if got := b.server.Requests("/placesmartorder"); len(got) != 1 || got[0].Body["action"] != "BUY" {
			t.Errorf("got %+v", got)
		}
	})
}

// Once a close is refused, no more stops are given up on that exchange and product.
func TestCloseAllWhenTheMarketTakesNoClose(t *testing.T) {
	for name, tt := range map[string]struct {
		setUp  func(b *bench)
		reason string
	}{
		"by the answer": {func(b *bench) {
			b.server.Inject("/placesmartorder", fakeoa.Fault{Status: 400, Body: `{"status":"error","message":"not after 15:15"}`, Ignore: true})
		}, "not after 15:15"},
		"by the order book":  {func(b *bench) { b.server.Plan(fakeoa.Plan{Delay: 2 * time.Second, Reject: "not after 15:15"}) }, "the broker rejected its close"},
		"by an error answer": {func(b *bench) { b.server.Inject("/placesmartorder", refusedBy("not after 15:15", false)) }, "its close was most probably not placed: not after 15:15"},
	} {
		t.Run(name, func(t *testing.T) {
			onBench(t, options{}, func(b *bench) {
				b.hold(shortPut, longShare, longCall)
				ids := b.leave(putStop, callStop)
				id := b.readyToClose()
				tt.setUp(b)
				b.confirm(id)
				r := b.over(id, time.Minute)
				if l := b.line(r, put); l.End != SweepBare || !l.Stop || !strings.Contains(l.Reason, tt.reason) {
					t.Errorf("the put: %+v", l)
				}
				if l := b.line(r, stock); l.End != SweepClosed {
					t.Errorf("the share: %+v", l)
				}
				if l := b.line(r, contract); l.End != SweepKept || !l.Stop || l.Reason != "the close of "+put.Symbol+" was refused on the same exchange and product" {
					t.Errorf("the call: %+v", l)
				}
				if got := b.cancels(); !slices.Equal(got, ids[:1]) || !b.working(ids[1]) {
					t.Errorf("cancelled were %v of %v", got, ids)
				}
				if !strings.HasPrefix(r.Text, "1 IS OPEN WITHOUT ITS STOP: "+put.Symbol+".") || r.State != Partly {
					t.Errorf("got %q in the state %d", r.Text, r.State)
				}
				b.holds(put, market.ProductNRML, "-65")
				b.holds(contract, market.ProductNRML, "130")
				b.wait(LookFor)
				b.requests("/placesmartorder", 2)
			})
		})
	}
}

// An unknown close is never sent again, and holds back only its own contract.
func TestCloseAllWithAnUnknownClose(t *testing.T) {
	for name, tt := range map[string]struct {
		fault fakeoa.Fault
		held  string
	}{
		"the reply is lost":   {fakeoa.LostReply(), "0"},
		"the request is lost": {fakeoa.LostRequest(), "40"},
	} {
		t.Run(name, func(t *testing.T) {
			onTwoExchanges(t, options{}, func(b *bench) {
				b.hold(longShare, longTwin)
				id := b.readyToClose()
				b.server.Inject("/placesmartorder", tt.fault)
				b.confirm(id)
				r := b.over(id, time.Minute)
				if l := b.line(r, stock); l.End != SweepUnknown || l.Reason == "" || r.State != Unknown || !strings.HasPrefix(r.Text, "1 UNKNOWN: ABC") {
					t.Errorf("got %+v", r)
				}
				if l := b.line(r, twin); l.End != SweepClosed {
					t.Errorf("got %+v", l)
				}
				b.holds(stock, market.ProductMIS, tt.held)
				if len(b.journal.list()) == 0 {
					t.Error("the journal has forgotten it")
				}
				b.tickets.Review(Close{held(stock, market.ProductMIS, "40")})
				b.wait(time.Second)
				if now := b.review(); now.State != Blocked || tt.held != "0" && !strings.Contains(now.Problems[0].Text, "an earlier request") {
					t.Errorf("c is %+v", now)
				}
				b.wait(LookFor)
				b.requests("/placesmartorder", 2)
			})
		})
	}
}

// What has changed since Enter counts, and not the review.
func TestCloseAllLooksAgainBeforeEveryLine(t *testing.T) {
	for name, tt := range map[string]struct {
		change  func(b *bench)
		end     SweepEnd
		reason  string
		held    string
		cancels int
		closes  int
	}{
		"an order was added": {func(b *bench) { b.leave(callGoal) }, SweepKept, "an order was added to it since", "130", 0, 1},
		"it is larger": {func(b *bench) {
			b.server.TradeElsewhere(trade.ModeLive, contract, market.ProductNRML, trade.Buy, "65")
		}, SweepClosed, "", "0", 1, 2},
		"it has turned around": {func(b *bench) {
			b.server.TradeElsewhere(trade.ModeLive, contract, market.ProductNRML, trade.Sell, "195")
		}, SweepClosed, "", "0", 1, 2},
		"it was closed elsewhere": {func(b *bench) {
			b.server.TradeElsewhere(trade.ModeLive, contract, market.ProductNRML, trade.Sell, "130")
		}, SweepBefore, "", "0", 1, 2},
		"the market has closed": {func(b *bench) {
			b.desk.show(func(s *desk.Snapshot) { s.Markets = map[string]market.MarketState{"NFO": market.MarketClosed} })
		}, SweepKept, "the market is closed", "130", 0, 1},
	} {
		t.Run(name, func(t *testing.T) {
			onBench(t, options{}, func(b *bench) {
				b.hold(longShare, longCall)
				b.leave(callStop)
				id := b.readyToClose()
				b.server.Inject("/placesmartorder", fakeoa.Slow(5*time.Second))
				b.confirm(id)
				tt.change(b)
				r := b.over(id, time.Minute)
				if l := b.line(r, contract); l.End != tt.end || l.Reason != tt.reason {
					t.Errorf("got %+v", l)
				}
				b.holds(contract, market.ProductNRML, tt.held)
				b.requests("/cancelorder", tt.cancels)
				b.requests("/placesmartorder", tt.closes)
			})
		})
	}
	// Without orders of its own there is nothing to cancel, and nothing is sent.
	onTwoExchanges(t, options{}, func(b *bench) {
		b.hold(longShare, longTwin)
		id := b.readyToClose()
		b.server.Inject("/placesmartorder", fakeoa.Slow(5*time.Second))
		b.confirm(id)
		b.server.TradeElsewhere(trade.ModeLive, twin, market.ProductMIS, trade.Sell, "10")
		r := b.over(id, time.Minute)
		if l := b.line(r, twin); l.End != SweepBefore || r.State != Accepted {
			t.Errorf("got %+v", r)
		}
		b.requests("/placesmartorder", 1)
	})
}

// One close of the trader for a contract that has not begun yet goes first, and one for the
// contract at hand has to wait.
func TestCloseAllBesideACloseForOnePosition(t *testing.T) {
	onTwoExchanges(t, options{}, func(b *bench) {
		b.hold(longShare, longTwin, longCall)
		b.leave(callStop)
		id := b.readyToClose()
		b.server.Inject("/placesmartorder", fakeoa.Slow(2500*time.Millisecond))
		b.server.Behave(func(h *fakeoa.Behavior) { h.CancelDelay = 4 * time.Second })
		b.confirm(id)
		b.wait(200 * time.Millisecond)
		b.send(Close{held(twin, market.ProductMIS, "10")})
		for !b.report(id).State.Ended() && len(b.cancels()) == 0 {
			b.wait(100 * time.Millisecond)
		}
		b.tickets.Review(Close{held(contract, market.ProductNRML, "130")})
		b.wait(500 * time.Millisecond)
		if r := b.review(); r.State != Blocked || r.Problems[0].Text != "close all is working on this contract" {
			t.Errorf("got %+v", r)
		}
		r := b.over(id, time.Minute)
		if len(b.server.Positions(trade.ModeLive)) != 0 || len(b.closes()) != 3 {
			t.Errorf("held are %+v after %v: %+v", b.server.Positions(trade.ModeLive), b.closes(), r)
		}
	})
}

func TestCloseAllWhenOpenAlgoRefuses(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.hold(shortPut, longShare)
		b.hold(buying(on(contract, market.ProductMIS, "65")))
		id := b.readyToClose()
		b.server.Inject("/placesmartorder", fakeoa.RateLimited())
		b.confirm(id)
		r := b.over(id, time.Minute)
		if l := b.line(r, put); l.End != SweepStillOpen || l.Stop || !strings.Contains(l.Reason, "Rate limit") || !l.Private || r.State != Partly {
			t.Errorf("got %+v", r)
		}
		requests := b.server.Requests("/placesmartorder")
		if len(requests) != 3 {
			t.Fatalf("closed were %v", b.closes())
		}
		for i := range 2 {
			if gap := requests[i+1].At.Sub(requests[i].At); gap < slowGap {
				t.Errorf("a close came %s after the one before", gap)
			}
		}
	})
}

func TestCloseAllWithApprovals(t *testing.T) {
	t.Run("live", func(t *testing.T) {
		onTwoExchanges(t, options{}, func(b *bench) {
			b.hold(shortPut, longShare, longTwin)
			stop := b.leave(putStop)[0]
			id := b.readyToClose()
			b.server.SetSemiAuto(true)
			b.confirm(id)
			r := b.over(id, time.Minute)
			if l := b.line(r, put); l.End != SweepKept || !l.Stop || !b.working(stop) {
				t.Errorf("the put: %+v", l)
			}
			if l := b.line(r, stock); l.End != SweepQueued {
				t.Errorf("the share: %+v", l)
			}
			if l := b.line(r, twin); l.End != SweepNotSent || l.Reason != "the close of ABC waits for approval in OpenAlgo, so expect the same for these" {
				t.Errorf("the other share: %+v", l)
			}
			b.requests("/placesmartorder", 1)
			if r.State != Queued {
				t.Errorf("got %+v", r)
			}
		})
	})
	t.Run("sandbox", func(t *testing.T) {
		onBench(t, options{mode: trade.ModeSandbox}, func(b *bench) {
			b.hold(longCall)
			b.leave(callStop)
			id := b.readyToClose()
			b.server.SetSemiAuto(true)
			b.confirm(id)
			r := b.over(id, time.Minute)
			if l := b.line(r, contract); l.End != SweepBare || !l.Stop || !strings.HasPrefix(l.Reason, "its close waits for approval in OpenAlgo") {
				t.Errorf("got %+v", l)
			}
			if !strings.HasPrefix(r.Text, "1 IS OPEN WITHOUT ITS STOP: "+contract.Symbol) || r.State != NotSent {
				t.Errorf("got %q in the state %d", r.Text, r.State)
			}
		})
	})
}

func TestCloseAllWhenTheModeChanges(t *testing.T) {
	t.Run("between two lines", func(t *testing.T) {
		onTwoExchanges(t, options{}, func(b *bench) {
			b.hold(shortPut, longShare, longTwin)
			id := b.readyToClose()
			b.server.Inject("/placesmartorder", fakeoa.Slow(2*time.Second))
			b.confirm(id)
			b.server.SetMode(trade.ModeSandbox)
			r := b.over(id, time.Minute)
			for _, l := range r.Lines[1:] {
				if l.End != SweepNotSent || l.Reason != "OpenAlgo changed its mode" {
					t.Errorf("got %+v", l)
				}
			}
			b.requests("/placesmartorder", 1)
		})
	})
	t.Run("on the way", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			b.hold(shortPut, longShare)
			id := b.readyToClose()
			b.server.Inject("/placesmartorder", fakeoa.Fault{Hold: 300 * time.Millisecond, Status: 200, Body: `{"status":"success","mode":"analyze","orderid":"77"}`, Ignore: true})
			b.confirm(id)
			r := b.over(id, time.Minute)
			if r.Text != "1 answered in SANDBOX mode, not in LIVE mode: "+put.Symbol+". 1 not sent: OpenAlgo changed its mode." {
				t.Errorf("got %q", r.Text)
			}
			if r.State != WrongMode || b.line(r, put).End != SweepWrongMode || r.Result.Mode != trade.ModeSandbox || b.line(r, stock).End != SweepNotSent {
				t.Errorf("got %+v", r)
			}
			b.requests("/placesmartorder", 1)
		})
	})
}

// At most three requests are without an answer, and a stop is not given up when its close
// would have to wait.
func TestCloseAllWithoutAnswers(t *testing.T) {
	onTwoExchanges(t, options{}, func(b *bench) {
		b.hold(shortPut, longShare, longTwin, longCall)
		b.hold(buying(on(contract, market.ProductMIS, "65")), buying(on(put, market.ProductMIS, "65")))
		b.leave(callStop)
		id := b.readyToClose()
		for range 6 {
			b.server.Inject("/placesmartorder", fakeoa.Fault{Hold: 20 * time.Second, Ignore: true, Drop: true})
		}
		b.confirm(id)
		b.wait(15 * time.Second)
		b.requests("/placesmartorder", maxUnanswered)
		b.requests("/cancelorder", 0)
		b.over(id, 3*time.Minute)
		requests := b.server.Requests("/placesmartorder")
		for i := range requests {
			if i >= maxUnanswered && requests[i].At.Sub(requests[i-maxUnanswered].At) < 20*time.Second {
				t.Errorf("request %d left while %d others had no answer", i+1, maxUnanswered)
			}
		}
	})
	// A position with a stop needs room for two.
	onTwoExchanges(t, options{}, func(b *bench) {
		b.hold(longShare, longTwin, longCall)
		b.leave(callStop)
		id := b.readyToClose()
		for range maxUnanswered - 1 {
			b.server.Inject("/placesmartorder", fakeoa.Fault{Hold: 20 * time.Second, Ignore: true, Drop: true})
		}
		b.confirm(id)
		b.wait(15 * time.Second)
		b.requests("/placesmartorder", maxUnanswered-1)
		b.requests("/cancelorder", 0)
		b.over(id, 3*time.Minute)
		b.holds(contract, market.ProductNRML, "0")
	})
}

func TestCloseAllDoesNotGoOnForEver(t *testing.T) {
	sleeps := func(b *bench, ago time.Duration) {
		e := b.tickets.(*engine)
		e.hold(func() {
			for _, r := range e.sent {
				r.Result.SentAt = r.Result.SentAt.Round(0).Add(-ago)
				if r.sweep != nil {
					for _, c := range r.sweep.closes {
						c.beganAt = c.beganAt.Round(0).Add(-ago)
					}
				}
			}
		})
	}
	t.Run("between two lines", func(t *testing.T) {
		onTwoExchanges(t, options{}, func(b *bench) {
			b.hold(longShare, longTwin)
			id := b.readyToClose()
			b.server.Inject("/placesmartorder", fakeoa.Slow(2*time.Second))
			b.confirm(id)
			b.wait(time.Second)
			sleeps(b, sweepFor+time.Second)
			r := b.over(id, time.Minute)
			if l := b.line(r, twin); l.End != SweepNotSent || l.Reason != "it took too long, and the prices may be somewhere else by now" || b.line(r, stock).End != SweepClosed {
				t.Errorf("got %+v", r)
			}
			b.requests("/placesmartorder", 1)
		})
	})
	t.Run("directly before a close", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			b.hold(longShare, longCall)
			b.leave(callStop)
			id := b.readyToClose()
			b.confirm(id)
			for len(b.cancels()) == 0 {
				b.wait(10 * time.Millisecond)
			}
			b.requests("/placesmartorder", 1) // the second one waits for the time between two
			sleeps(b, time.Hour)
			r := b.over(id, time.Minute)
			b.requests("/placesmartorder", 1)
			if l := b.line(r, contract); l.End != SweepBare || !l.Stop || !strings.Contains(l.Reason, "it took too long") {
				t.Errorf("got %+v", l)
			}
		})
	})
	// The stop is cancelled when the computer goes to sleep. An hour later the market is
	// somewhere else, so the trader decides.
	t.Run("in the middle of one", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			b.hold(longCall)
			b.leave(callStop)
			id := b.readyToClose()
			b.server.Behave(func(h *fakeoa.Behavior) { h.CancelDelay = 4 * time.Second })
			b.confirm(id)
			b.wait(2 * time.Second)
			sleeps(b, time.Hour)
			b.wait(3 * time.Second)
			r := b.over(id, time.Minute)
			b.requests("/placesmartorder", 0)
			if l := b.line(r, contract); l.End != SweepBare && l.End != SweepKept || !strings.Contains(l.Reason, "it took too long") && !strings.Contains(l.Reason, "it may still arrive") {
				t.Errorf("got %+v", l)
			}
		})
	})
}

// setClock returns a time with both clocks, as time.Now gives them, after the one on the wall was
// set forward or back. Nothing in the package time makes such a value, so its first word is
// changed, which holds the seconds of the wall clock from the 31st bit on.
func setClock(t *testing.T, at time.Time, by time.Duration) time.Time {
	t.Helper()
	moved := at
	*(*uint64)(unsafe.Pointer(&moved)) += uint64(int64(by/time.Second)) << 30
	if moved.Sub(at) != 0 || moved.Round(0).Sub(at.Round(0)) != by {
		t.Fatalf("this version of Go keeps its times in another way: %v and %v", at, moved)
	}
	return moved
}

// The clock of the computer is set while a stop is being cancelled and no book can be read, or
// it goes on while the computer sleeps. Whichever clock says that more time has passed is
// right. The times in the other tests have no clock that only runs, so this one asks directly.
func TestCloseAllWhenTheClockIsSet(t *testing.T) {
	for name, tt := range map[string]struct {
		passed time.Duration
		set    time.Duration // the clock on the wall since then
		want   verdict
		why    string
	}{
		"back, a moment later":       {time.Second, -time.Hour, waitForOrders, ""},
		"back, ten seconds later":    {endFor, -time.Hour, closeIt, ""},
		"back, after a long time":    {lineFor + time.Second, -time.Hour, leaveIt, "it took too long, and the market may be somewhere else by now"},
		"the computer slept":         {time.Second, time.Hour, leaveIt, "it took too long, and the market may be somewhere else by now"},
		"forward, by a few seconds":  {time.Second, 5 * time.Second, waitForOrders, ""},
		"not at all, and it is time": {endFor, 0, closeIt, ""},
	} {
		t.Run(name, func(t *testing.T) {
			now := time.Now()
			sent := setClock(t, now.Add(-tt.passed), -tt.set)
			stop := &sweepLine{row: trade.OrderRow{Order: trade.Order{ID: "1", PriceType: trade.PriceStopMarket, Status: trade.OrderOpen, Quantity: d("130")}}}
			stop.request = &sentRequest{Report: Report{State: Accepted, Result: trade.OrderResult{SentAt: sent}}, search: search{since: sent}}
			c := &closeLine{begun: true, beganAt: sent, orders: []*sweepLine{stop}}
			if what, _, _ := c.next(now); what != tt.want || c.why != tt.why {
				t.Errorf("got %d because %q, want %d", what, c.why, tt.want)
			}
		})
	}
}

// A close can open nothing, so no disk keeps it back.
func TestCloseAllWithoutTheJournal(t *testing.T) {
	for name, tt := range map[string]struct {
		fail error
		slow time.Duration
	}{
		"a full disk": {fail: errors.New("disk full")},
		"a dead disk": {slow: 5 * time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			onBench(t, options{}, func(b *bench) {
				b.hold(shortPut, longCall, longShare)
				b.leave(callStop)
				id := b.readyToClose()
				b.journal.breaks(tt.fail)
				b.journal.takes(tt.slow)
				b.confirm(id)
				if r := b.over(id, time.Minute); r.State != Accepted || len(b.server.Positions(trade.ModeLive)) != 0 {
					t.Errorf("got %+v", r)
				}
			})
		})
	}
}

func TestHaltFinishesThePositionAtHand(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.hold(shortPut, longCall)
		ids := b.leave(putStop, callStop)
		b.server.Behave(func(h *fakeoa.Behavior) { h.CancelDelay = 3 * time.Second })
		id := b.closeAll()
		b.wait(time.Second)
		b.requests("/placesmartorder", 0)
		b.tickets.Halt(id)
		r := b.over(id, time.Minute)
		if b.line(r, put).End != SweepClosed || r.Text != "1 not sent: stopped by you. 1 closed." || r.State != Partly || !b.working(ids[1]) {
			t.Errorf("got %+v", r)
		}
		b.wait(time.Minute)
		b.requests("/placesmartorder", 1)
		b.requests("/cancelorder", 1)
	})
}

// The program is left with a stop gone: the position is still closed, and when that does not
// work the text at the end says so.
func TestTheEndOfTheProgramDuringACloseAll(t *testing.T) {
	for name, tt := range map[string]struct {
		setUp func(b *bench)
		end   SweepEnd
		state ReportState
		text  string
		held  string
		left  int // in the journal
	}{
		"it is closed": {func(*bench) {}, SweepClosed, Partly, "1 not sent: the program ended. 1 closed.", "0", 0},
		"its close may be refused": {
			func(b *bench) { b.server.Inject("/placesmartorder", refusedBy("no", false)) },
			SweepUnknown, Unknown, "1 MAY BE OPEN WITHOUT ITS STOP: " + put.Symbol + ". 1 not sent: the program ended.", "-65", 1,
		},
		"its close is refused": {func(b *bench) { b.server.Inject("/placesmartorder", fakeoa.RateLimited()) }, SweepBare, NotSent, "1 IS OPEN WITHOUT ITS STOP: " + put.Symbol + ". 1 not sent: the program ended.", "-65", 0},
	} {
		t.Run(name, func(t *testing.T) {
			onBench(t, options{}, func(b *bench) {
				b.hold(shortPut, longCall)
				b.leave(putStop, callStop)
				b.server.Behave(func(h *fakeoa.Behavior) { h.CancelDelay = 3 * time.Second })
				tt.setUp(b)
				id := b.closeAll()
				b.wait(time.Second)
				if got := b.journal.list(); len(got) == 0 || !got[0].Sweep || got[0].Line != "close all 2 positions: 0 done, then at "+put.Symbol+" on NFO" {
					t.Errorf("in the middle the journal has %+v", got)
				}
				b.stop()
				r := b.report(id)
				if l := b.line(r, put); l.End != tt.end || r.State != tt.state || r.Text != tt.text {
					t.Errorf("got %+v", r)
				}
				b.holds(put, market.ProductNRML, tt.held)
				b.requests("/placesmartorder", 1)
				b.requests("/cancelorder", 1)
				if got := b.journal.list(); len(got) != tt.left {
					t.Errorf("at the end the journal has %+v", got)
				}
			})
		})
	}
}

// An order that opens a new position when it fills is named after the close.
func TestCloseAllNamesTheOrdersThatAreLeft(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.hold(longCall)
		b.leave(callStop)
		id := b.readyToClose()
		b.server.Behave(func(h *fakeoa.Behavior) { h.CancelDelay = 3 * time.Second })
		b.confirm(id)
		b.wait(time.Second)
		b.leave(callGoal) // from another program
		r := b.over(id, time.Minute)
		if l := b.line(r, contract); l.End != SweepLook || l.Reason != "1 order on it is still open and can open a new position" || r.State != Partly {
			t.Errorf("got %+v", r)
		}
	})
}

// An order update tells that the close has filled, and the position book that nothing is left. The
// run is not over before an order book from after that has shown whether an order is left.
func TestCloseAllWaitsForTheOrdersThatAreLeft(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.hold(longCall)
		b.leave(callStop)
		id := b.readyToClose()
		b.server.Behave(func(h *fakeoa.Behavior) { h.CancelDelay = 3 * time.Second })
		b.confirm(id)
		b.wait(time.Second)
		b.leave(callGoal) // from another program
		b.server.Plan(fakeoa.Plan{Delay: 500 * time.Millisecond})
		for len(b.closes()) == 0 {
			b.wait(10 * time.Millisecond)
		}
		b.wait(100 * time.Millisecond) // the order book has shown it as open
		b.server.Behave(func(h *fakeoa.Behavior) { h.Shapes.BlankOrders = true })
		b.wait(500 * time.Millisecond)
		all := b.server.Orders(trade.ModeLive)
		b.desk.show(func(s *desk.Snapshot) {
			s.Orders.Rows = slices.Clone(s.Orders.Rows)
			for i, o := range s.Orders.Rows {
				if o.ID == all[len(all)-1].ID {
					s.Orders.Rows[i].Status, s.Orders.Rows[i].Filled = trade.OrderComplete, decimal.NewNullDecimal(o.Quantity)
				}
			}
		})
		b.wait(4 * time.Second)
		b.server.Behave(func(h *fakeoa.Behavior) { h.Shapes.BlankOrders = false })
		r := b.over(id, time.Minute)
		if l := b.line(r, contract); l.End != SweepLook || l.Reason != "1 order on it is still open and can open a new position" {
			t.Error(told(l))
		}
	})
}

// A part of the target has traded, and nothing shows whether the stop has ended. A full close
// from an old position book could turn the position around.
func TestCloseAllDoesNotGoOnBlindAfterAFill(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.hold(longCall)
		goal := b.leave(callGoal, callStop)[0]
		id := b.readyToClose()
		b.server.FillPart(trade.ModeLive, goal, "65")
		b.confirm(id)
		for n := range 2 { // the cancel of the target works, and that of the stop is not seen
			for len(b.cancels()) <= n {
				b.wait(10 * time.Millisecond)
			}
			b.server.Behave(func(h *fakeoa.Behavior) { h.IgnoreCancels, h.Shapes.BlankOrders = true, n == 1 })
		}
		r := b.over(id, time.Minute)
		if l := b.line(r, contract); l.End != SweepUnknown || !l.Stop || l.Reason != "one of its orders was filled, and it could not be seen whether another has ended. Look at both" {
			t.Error(told(l))
		}
		b.requests("/placesmartorder", 0)
	})
}

// Another program has traded too, so the fills do not say what is left. A zero that is there
// once can be a moment between two of its trades.
func TestCloseAllDoesNotBelieveAZeroThatIsThereOnce(t *testing.T) {
	line := func() *closeLine {
		held := longCall
		position := trade.Position{Ref: held.Ref, Product: held.Product, Quantity: decimal.NewNullDecimal(d("130"))}
		filled := trade.OrderRow{Order: trade.Order{ID: "1", Ref: held.Ref, Product: held.Product, Side: trade.Sell, Quantity: d("195"), Filled: decimal.NewNullDecimal(d("195")), Status: trade.OrderComplete}}
		r := &sentRequest{Report: Report{Request: Close{position}, State: Accepted}, orders: []*sentOrder{{row: filled, state: Accepted}}}
		r.orders[0].Side = trade.Sell
		return &closeLine{position: position, size: position.Quantity, begun: true, request: r}
	}
	at := time.Now()
	c := line()
	c.sawRest(decimal.Zero, true, at, false)
	if c.flat {
		t.Error("one zero is enough")
	}
	c.sawRest(decimal.Zero, true, at.Add(settleTime-time.Millisecond), false)
	if c.flat {
		t.Error("two zeros at almost the same time are enough")
	}
	if c.sawRest(decimal.Zero, true, at.Add(settleTime), false); !c.flat {
		t.Error("two zeros apart are not enough")
	}
	c = line()
	c.sawRest(decimal.Zero, true, at, false)
	c.sawRest(d("260"), true, at.Add(time.Second), false)
	if c.sawRest(decimal.Zero, true, at.Add(2*time.Second), false); c.flat {
		t.Error("a size between two zeros does not count")
	}
}

func TestReportsOfACloseAll(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.hold(shortPut, longShare)
		id := b.readyToClose()
		b.server.Plan(fakeoa.NeverFilled())
		b.confirm(id)
		b.wait(500 * time.Millisecond)
		b.tickets.Dismiss(id)
		b.report(id) // it cannot be dismissed while it runs
		r := b.over(id, time.Minute)
		if l := b.line(r, put); l.End != SweepStillOpen || l.Reason != "its close was accepted, and has not filled yet. Look at the order" || r.State != Partly {
			t.Errorf("got %+v", r)
		}
		if reports := b.tickets.Snapshot().Reports; len(reports) != 1 {
			t.Errorf("%d reports", len(reports))
		}
		// Later its close fills, and the line follows.
		b.server.Finish(trade.ModeLive, b.server.Orders(trade.ModeLive)[len(b.server.Orders(trade.ModeLive))-2].ID)
		b.wait(5 * time.Second)
		if r = b.report(id); b.line(r, put).End != SweepClosed || r.State != Accepted {
			t.Errorf("after it has filled: %+v", r)
		}
		b.tickets.Dismiss(id)
		b.wait(time.Second)
		e := b.tickets.(*engine)
		e.hold(func() {
			if len(e.sent) != 0 || len(b.tickets.Snapshot().Reports) != 0 {
				t.Errorf("something of it is left: %+v", e.sent)
			}
		})
	})
}

// A dismissed report must not open the way for a second close of the same position.
func TestADismissedCloseAllStillKeepsACloseBack(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.hold(longShare)
		b.server.Behave(func(h *fakeoa.Behavior) { h.BookDelay = 20 * time.Second })
		b.wait(21 * time.Second)
		id := b.closeAll()
		if r := b.over(id, time.Minute); r.State != Unknown {
			t.Fatalf("got %+v", r)
		}
		b.tickets.Dismiss(id)
		b.tickets.Review(Close{held(stock, market.ProductMIS, "40")})
		b.wait(500 * time.Millisecond)
		if r := b.review(); r.State != Checking {
			t.Errorf("another close can be sent: %+v", r)
		}
	})
}

func TestTheModeIsNotChangedDuringACloseAll(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.hold(longCall)
		b.leave(callStop)
		b.server.Behave(func(h *fakeoa.Behavior) { h.CancelDelay = 5 * time.Second })
		id := b.closeAll()
		for !b.report(id).State.Ended() {
			if err := b.tickets.Snapshot().SwitchRefused(b.desk.Snapshot().Server, time.Now()); !errors.Is(err, ErrSwitchSending) {
				t.Fatalf("in the state %d: %v", b.report(id).State, err)
			}
			b.wait(500 * time.Millisecond)
		}
	})
}

func TestAFaultDuringACloseAll(t *testing.T) {
	onBench(t, options{wrap: func(t trade.Tickets) trade.Tickets { return brokenCancel{t} }}, func(b *bench) {
		b.hold(longCall)
		b.leave(callStop)
		r := b.over(b.closeAll(), time.Minute)
		if l := b.line(r, contract); l.End != SweepKept || !l.Stop {
			t.Errorf("got %+v", r)
		}
		b.requests("/placesmartorder", 0)
	})
}

// Whatever happens, no position grows or turns around, nothing outside the review is touched,
// and a position that is left without its stop is named.
func TestCloseAllRandom(t *testing.T) {
	for seed := range uint64(200) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) { randomCloses(t, seed) })
	}
}

func randomCloses(t *testing.T, seed uint64) {
	r := rand.New(rand.NewPCG(seed, 11))
	chance := func(percent int) bool { return r.IntN(100) < percent }
	pick := func(delays ...time.Duration) time.Duration { return delays[r.IntN(len(delays))] }
	mode := trade.ModeLive
	if chance(20) {
		mode = trade.ModeSandbox
	}
	type held struct {
		ref     market.Ref
		product market.Product
		size    int64
		stop    string // a trigger that its stop has, which is never met by itself
		against string // the same for a short one
	}
	all := []held{
		{contract, market.ProductNRML, 130, "60", "190"},
		{put, market.ProductNRML, 130, "60", "190"},
		{contract, market.ProductMIS, 65, "60", "190"},
		{stock, market.ProductMIS, 40, "1400", "1600"},
		{twin, market.ProductMIS, 10, "1400", "1600"},
		{stock, market.ProductCNC, 5, "1400", "1600"},
	}
	r.Shuffle(len(all), func(i, j int) { all[i], all[j] = all[j], all[i] })
	all = all[:1+r.IntN(len(all))]
	onTwoExchanges(t, options{mode: mode}, func(b *bench) {
		var open, own []trade.NewOrder
		short := map[market.Key]bool{}
		for _, h := range all {
			side := trade.Buy
			if chance(40) && h.product != market.ProductCNC {
				side = trade.Sell
			}
			size := decimal.NewFromInt(h.size)
			open = append(open, buying(on(h.ref, h.product, size.String()), func(o *trade.NewOrder) { o.Side = side }))
			key := market.NewKey(h.ref, h.product)
			short[key] = side == trade.Sell
			if !chance(60) {
				continue
			}
			// One or two that take away from it, and together no more than all of it.
			parts := []decimal.Decimal{size}
			if h.size%2 == 0 && h.size != 130 && chance(40) || h.size == 130 && chance(40) {
				parts = []decimal.Decimal{size.Div(d("2")), size.Div(d("2"))}
			}
			trigger, goal := h.stop, h.against
			if side == trade.Sell {
				trigger, goal = goal, trigger
			}
			targets := chance(50)
			for i, part := range parts {
				o := buying(on(h.ref, h.product, part.String()), func(o *trade.NewOrder) { o.Side = side.Opposite() })
				switch {
				case i == 0:
					priced(trade.PriceStopMarket, "0", trigger)(&o)
				case targets:
					priced(trade.PriceLimit, goal, "0")(&o)
				default:
					priced(trade.PriceStopLimit, trigger, trigger)(&o)
				}
				own = append(own, o)
			}
		}
		b.hold(open...)
		ids := b.leave(own...)
		stranger := b.leave(buying(on(put, market.ProductMIS, "65"), priced(trade.PriceLimit, "1", "0")))
		hides, behind := chance(25), pick(0, 0, 0, time.Second, 3*time.Second, 6*time.Second, 20*time.Second)
		if chance(20) {
			b.server.Refuse("/tradebook", 500, "no")
		}
		b.server.Behave(func(h *fakeoa.Behavior) {
			h.IgnoreCancels = chance(8)
			h.CancelDelay = pick(0, 0, time.Second, 4*time.Second, 15*time.Second)
			h.HideFilled, h.BookDelay = hides, behind
			h.HideFlatRows, h.FlatIsError = chance(30), chance(30)
		})
		b.wait(behind + time.Second)
		id := b.tickets.Review(CloseAll{})
		b.wait(CostTime + SweepGuardTime + 200*time.Millisecond)
		if b.review().State != Ready {
			t.Fatalf("got %+v", b.review())
		}
		for _, w := range b.review().Warnings {
			b.tickets.Accept(id, w.Kind)
		}
		listed := map[market.Key]bool{}
		for _, p := range b.positions() {
			if p.Sent() {
				listed[keyOf(p.Position)] = true
			}
		}
		faults := func() (list []fakeoa.Fault) {
			for range 12 {
				list = append(list, []fakeoa.Fault{
					{},
					{},
					{},
					{},
					{},
					{},
					fakeoa.LostReply(), fakeoa.LostRequest(), fakeoa.ErrorAfter(), fakeoa.ErrorBefore(), fakeoa.RateLimited(),
					fakeoa.Slow(5 * time.Second), fakeoa.Late(6 * time.Second), fakeoa.Unanswered(),
				}[r.IntN(14)])
			}
			return list
		}
		b.server.Inject("/cancelorder", faults()...)
		b.server.Inject("/placesmartorder", faults()...)
		for range 6 {
			b.server.Plan([]fakeoa.Plan{{}, {}, {}, {Delay: 2 * time.Second}, {Reject: "no"}, {Delay: 3 * time.Second, Reject: "no"}, fakeoa.NeverFilled()}[r.IntN(7)])
		}
		b.confirm(id)
		quit, quitAt := chance(20), r.IntN(24)
		touched := map[market.Key]time.Time{} // traded by another program
		// The orders of a line that is over are not followed any more, so what happens to one
		// of them then is not in the report.
		moved := map[market.Key]bool{}
		one := func() string {
			n := r.IntN(len(ids))
			key := market.NewKey(own[n].Ref, own[n].Product)
			for _, l := range b.report(id).Lines {
				moved[key] = moved[key] || keyOf(l.Position) == key && l.End.Over()
			}
			return ids[n]
		}
		for step := range 60 {
			b.wait(250 * time.Millisecond)
			switch r.IntN(16) {
			case 0, 1:
				if len(ids) > 0 {
					b.fills(one())
				}
			case 2:
				if len(ids) > 0 {
					b.server.Expire(mode, one())
				}
			case 3:
				if len(ids) > 0 {
					if stop := one(); b.working(stop) {
						b.server.FillPart(mode, stop, "1")
					}
				}
			case 4:
				b.server.Inject("/orderbook", emptyOrders(b.server.Mode()))
			case 5:
				b.server.Inject("/orderbook", fakeoa.ErrorBefore(), fakeoa.ErrorBefore())
			case 6:
				b.server.Inject("/positionbook", fakeoa.ErrorBefore())
			case 7:
				b.server.Inject("/positionbook", fakeoa.Fault{Status: 200, Body: `{"status":"success","mode":"` + inAnswers(b.server.Mode()) + `","data":[]}`})
			case 8:
				if chance(10) {
					b.tickets.Halt(id)
				}
			case 9:
				if chance(8) {
					b.server.SetMode(OtherMode(b.server.Mode()))
				}
			case 10:
				if h := all[r.IntN(len(all))]; chance(15) && b.server.Mode() == mode {
					side := []trade.Side{trade.Buy, trade.Sell}[r.IntN(2)]
					b.server.TradeElsewhere(mode, h.ref, h.product, side, decimal.NewFromInt(h.size).String())
					touched[market.NewKey(h.ref, h.product)] = time.Now()
				}
			case 11:
				b.server.CacheBook()
			case 12:
				b.server.Inject("/tradebook", fakeoa.ErrorBefore())
			case 13:
				if chance(12) {
					hangs := chance(40)
					b.server.Behave(func(h *fakeoa.Behavior) { h.Unreachable, h.Hangs = !hangs, hangs })
					time.AfterFunc(pick(2*time.Second, 5*time.Second, 9*time.Second, 14*time.Second, 40*time.Second), func() {
						b.server.Behave(func(h *fakeoa.Behavior) { h.Unreachable, h.Hangs = false, false })
					})
				}
			}
			if quit && step == quitAt {
				b.stop()
				break
			}
		}
		if quit {
			b.stop()
		}
		got := b.over(id, 4*time.Minute)
		// Nothing leaves twice, and nothing that was not in the review.
		seen := map[string]int{}
		for _, order := range b.cancels() {
			if seen[order]++; seen[order] > 1 || !slices.Contains(ids, order) {
				t.Errorf("order %s got %d requests", order, seen[order])
			}
		}
		closedAt := map[market.Key]time.Time{}
		for _, request := range b.server.Requests("/placesmartorder") {
			key := market.NewKey(market.Ref{Exchange: fmt.Sprint(request.Body["exchange"]), Symbol: fmt.Sprint(request.Body["symbol"])}, market.Product(fmt.Sprint(request.Body["product"])))
			if seen[name(key)]++; seen[name(key)] > 1 || !listed[key] {
				t.Errorf("%v got %d closes", key, seen[name(key)])
			}
			closedAt[key] = request.Handled
		}
		truth := map[string]fakeoa.Order{}
		for _, o := range b.server.Orders(mode) {
			truth[o.ID] = o
		}
		if truth[stranger[0]].Status.Ended() {
			t.Error("an order on another contract was cancelled")
		}
		cancelled, refused := map[string]time.Time{}, map[string]bool{} // or it never got there
		for _, request := range b.server.Requests("/cancelorder") {
			cancelled[fmt.Sprint(request.Body["orderid"])] = request.At
			refused[fmt.Sprint(request.Body["orderid"])] = request.Handled.IsZero()
		}
		var lastBook time.Time // of the run, that said something about its account
		for _, request := range b.server.Requests("/orderbook") {
			if request.Mode == mode && !request.Handled.After(got.Result.EndedAt) {
				lastBook = later(lastBook, request.Handled)
			}
		}
		if len(got.Lines) != len(listed) {
			t.Errorf("%d lines for %d positions", len(got.Lines), len(listed))
		}
		for _, l := range got.Lines {
			key := keyOf(l.Position)
			now := b.server.Position(mode, l.Position.Ref, l.Position.Product).Quantity
			if !l.End.Over() {
				t.Errorf("the run is over, and the line is not: %+v", l)
			}
			if l.Reason == "" && !l.End.Good() && l.End != SweepQueued {
				t.Errorf("there is no reason: %+v", l)
			}
			// Whatever others did before the close, it is only called closed when nothing is held. A
			// book that is later than that cannot show it.
			if at := touched[key]; !at.IsZero() {
				if l.End == SweepClosed && !now.IsZero() && at.Before(closedAt[key]) && behind <= time.Second {
					t.Errorf("%v is not closed, %s is held: %s", key, now, told(l))
				}
				continue
			}
			var size decimal.Decimal
			for _, h := range all {
				if market.NewKey(h.ref, h.product) == key {
					size = decimal.NewFromInt(h.size)
				}
			}
			if short[key] {
				now = now.Neg()
			}
			if now.GreaterThan(size) {
				t.Errorf("%v has grown from %s to %s: %+v", key, size, now, l)
			}
			if now.IsNegative() && l.End != SweepLook && l.End != SweepUnknown && !strings.Contains(l.Reason, "the position book shows") {
				t.Errorf("%v has turned around from %s to %s: %+v", key, size, now, l)
			}
			if now.IsNegative() && !slices.ContainsFunc(ids, func(id string) bool { // an order that was still open after the close
				o := truth[id]
				return market.NewKey(o.Ref, o.Product) == key && o.Filled.Decimal.IsPositive() && l.End != SweepClosed
			}) {
				t.Errorf("a close has turned %v around from %s to %s: %+v", key, size, now, l)
			}
			if l.End.Good() && !now.IsZero() {
				t.Errorf("%v is not closed, %s is held: %+v", key, now, l)
			}
			// A close can still fill when the run has read its last order book.
			stillFills := strings.Contains(l.Reason, "has not filled yet") && slices.ContainsFunc(b.server.Orders(mode), func(o fakeoa.Order) bool {
				return market.NewKey(o.Ref, o.Product) == key && !o.PlacedAt.Before(closedAt[key]) && !o.EndedAt.Before(lastBook)
			})
			if (l.End == SweepStillOpen || l.End == SweepBare) && now.IsZero() && !moved[key] && !stillFills {
				t.Errorf("%v is not open, and the report says %+v", key, l)
			}
			// No stop is touched before every other order of its position has ended.
			for i, target := range ids {
				if o := truth[target]; own[i].PriceType == trade.PriceLimit && market.NewKey(o.Ref, o.Product) == key {
					for j, stop := range ids {
						if at := cancelled[stop]; market.NewKey(own[j].Ref, own[j].Product) == key && j != i && !at.IsZero() && (o.EndedAt.IsZero() || o.EndedAt.After(at)) {
							t.Errorf("%v: the stop was cancelled at %s, and the target ended at %s", key, at, o.EndedAt)
						}
					}
				}
			}
			stopGone, stopLeft, ended := false, false, time.Time{}
			var none time.Time // when the last of its stops ended, whoever or whatever did it
			for i, id := range ids {
				if market.NewKey(own[i].Ref, own[i].Product) != key || own[i].PriceType != trade.PriceStopMarket && own[i].PriceType != trade.PriceStopLimit {
					continue
				}
				stopLeft = stopLeft || !truth[id].Status.Ended()
				none = later(none, truth[id].EndedAt)
				if truth[id].Status == trade.OrderCancelled && seen[id] > 0 && !refused[id] { // or else somebody else did it
					stopGone, ended = true, later(ended, truth[id].EndedAt)
				}
			}
			if now.IsPositive() && stopGone && l.End == SweepKept && l.Stop && ended.Before(lastBook) {
				t.Errorf("%v has lost a stop, and the report says %s", key, told(l))
			}
			if now.IsPositive() && stopGone && !stopLeft && !moved[key] {
				// The last stop can be cancelled or filled when the run has read its last order book.
				after := l.End == SweepKept && !none.Before(lastBook)
				named := l.End == SweepBare || l.End == SweepUnknown || l.End == SweepWrongMode || after
				if !named || !strings.Contains(got.Text, l.Position.Symbol) {
					t.Errorf("%v is open without its stop, and the report says %s in %q", key, told(l), got.Text)
				}
				if l.Stop == (l.End == SweepKept || l.End == SweepStillOpen) && !after && l.End != SweepWrongMode {
					t.Errorf("%v has lost its stop, and the report says %s", key, told(l))
				}
			}
		}
		if got := b.journal.list(); slices.ContainsFunc(got, func(e Entry) bool { return e.Sweep }) {
			t.Errorf("the journal still has the run: %+v", got)
		}
	})
}

// inAnswers is how OpenAlgo writes a mode.
func inAnswers(mode trade.Mode) string {
	if mode == trade.ModeSandbox {
		return "analyze"
	}
	return "live"
}
