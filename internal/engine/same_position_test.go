package engine

import (
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// away are the times in which nobody here can see that a position is closed and
// opened again.
var away = map[string]func(b *bench, meanwhile func()){
	"not running": func(b *bench, meanwhile func()) {
		b.kill()
		meanwhile()
		b.wait(10)
		b.boot()
	},
	"asleep": func(b *bench, meanwhile func()) {
		meanwhile()
		b.sleep(60)
	},
	"in the other mode": func(b *bench, meanwhile func()) {
		b.server.switchElsewhere()
		b.wait(6)
		b.server.mode = b.server.other()
		meanwhile()
		b.server.mode = b.server.other()
		b.wait(6)
		b.server.switchElsewhere()
		b.wait(3)
	},
}

// The stop of a position that is gone must not go to the next one without a
// word. Until the trader has answered it still protects.
func TestAStopAsksWhenThePositionWasBoughtAgain(t *testing.T) {
	for name, leave := range away {
		for _, answer := range []Answer{AnswerKeep, AnswerNew} {
			t.Run(name+", "+string(answer), func(t *testing.T) {
				b := newBench(t)
				b.open()
				leave(b, func() { b.server.boughtAgain(call, "97") })
				b.wait(4)
				q, ok := b.question(AskSamePosition)
				if !ok || q.Enter != "" || !strings.Contains(q.Text, "100") || !strings.Contains(q.Text, "97") {
					b.fail("question %+v, want one with both prices that a stray Enter does not answer", q)
				}
				b.wantStop(call, StopWorking, "90")
				b.answer(AskSamePosition, answer)
				b.wait(3)
				p, _ := b.snapshot().Position(b.key(call))
				entry, stop, here := "100", "90", "65"
				if answer == AnswerNew {
					entry, stop, here = "97", "87", "0" // it was opened elsewhere
				}
				b.wantStop(call, StopWorking, stop)
				if !p.Entry.Equal(dec(entry)) || !p.Here.Equal(dec(here)) {
					b.fail("entry %s, %s opened here, want %s and %s", p.Entry, p.Here, entry, here)
				}
				// It is asked once, and the answer is not forgotten.
				b.kill()
				b.boot()
				b.wait(4)
				if q, asked := b.question(AskSamePosition); asked {
					b.fail("asked again: %+v", q)
				}
				b.wantStop(call, StopWorking, stop)
				b.price(call, stop)
				b.wait(3)
				b.wantHeld(call, 0)
			})
		}
	}
}

// Bought again below the old stop, the new position has passed nothing. Only when
// it is the old one does the question about a passed stop make sense.
func TestAPositionBoughtAgainBelowTheOldStop(t *testing.T) {
	for _, answer := range []Answer{AnswerKeep, AnswerNew} {
		t.Run(string(answer), func(t *testing.T) {
			b := newBench(t)
			b.open()
			b.kill()
			b.server.boughtAgain(call, "85")
			b.boot()
			b.wait(4)
			b.wantHeld(call, 65)
			b.wantAlarm(AlarmPastStop)
			if q, asked := b.question(AskPastStop); asked {
				b.fail("asked before it is known whose stop it is: %+v", q)
			}
			b.answer(AskSamePosition, answer)
			b.wait(2)
			if answer == AnswerKeep {
				b.wantAlarm(AlarmPastStop)
				b.answer(AskPastStop, AnswerClose)
				b.wait(3)
				b.wantHeld(call, 0)
				return
			}
			b.wantNoAlarm()
			b.wantStop(call, StopWorking, "75")
			b.wantHeld(call, 65)
		})
	}
}

// The levels for the new position can be passed as well. Then the trader decides,
// as always when nobody watched.
func TestAPositionBoughtAgainThatIsPastItsNewStop(t *testing.T) {
	b := newBench(t)
	b.open()
	b.kill()
	b.server.boughtAgain(call, "98")
	b.server.setPrice(call, dec("80"))
	b.boot()
	b.wait(4)
	b.answer(AskSamePosition, AnswerNew)
	b.wait(2)
	b.wantHeld(call, 65)
	b.wantAlarm(AlarmPastStop)
	b.answer(AskPastStop, AnswerClose)
	b.wait(3)
	b.wantHeld(call, 0)
}

// An unanswered question is asked again after the next start.
func TestTheQuestionAboutTheSamePositionIsNotForgotten(t *testing.T) {
	b := newBench(t)
	b.open()
	b.kill()
	b.server.boughtAgain(call, "97")
	for range 3 {
		b.boot()
		b.wait(8)
		if _, asked := b.question(AskSamePosition); !asked {
			b.fail("not asked")
		}
		b.kill()
	}
}

// The old stop works until the question is answered, and the question ends with
// the position.
func TestTheOldStopWorksUntilTheAnswer(t *testing.T) {
	b := newBench(t)
	b.open()
	b.kill()
	b.server.boughtAgain(call, "97")
	b.boot()
	b.wait(4)
	b.price(call, "89")
	b.wait(3)
	b.wantHeld(call, 0)
	if q, asked := b.question(AskSamePosition); asked {
		b.fail("still asked: %+v", q)
	}
}

// Half of the position is closed before the answer. It is still not known whose
// stop the rest has.
func TestTheQuestionStaysWhenAPartIsClosed(t *testing.T) {
	b := newBench(t)
	b.open()
	b.buy()
	b.wait(3)
	b.kill()
	b.server.boughtAgain(call, "97")
	b.boot()
	b.wait(4)
	if _, asked := b.question(AskSamePosition); !asked {
		b.fail("not asked")
	}
	b.next(fate{fillsAt: 3 * time.Second})
	b.half(call)
	b.wait(7)
	b.wantHeld(call, 65)
	b.answer(AskSamePosition, AnswerNew)
	b.wait(1)
	b.wantStop(call, StopWorking, "87")
}

func TestNoQuestionAboutTheSamePosition(t *testing.T) {
	for name, run := range map[string]func(b *bench){
		"nothing happened": func(b *bench) { away["not running"](b, func() {}) },
		"rounded in another way": func(b *bench) {
			away["not running"](b, func() { b.server.averages = map[market.Ref]decimal.Decimal{call: dec("100.01")} })
		},
		"the server names no price": func(b *bench) {
			away["not running"](b, func() { b.server.averages = map[market.Ref]decimal.Decimal{call: decimal.Zero} })
		},
		"more was bought here after the start": func(b *bench) {
			away["not running"](b, func() {})
			b.wait(3)
			b.price(call, "96")
			b.turnOn()
			b.buy()
			b.server.averages = map[market.Ref]decimal.Decimal{call: dec("98")}
		},
		"it was bought just before a crash": func(b *bench) {
			b.price(call, "96")
			b.next(fate{reply: 5 * time.Second, noPush: true})
			b.buy()
			b.server.averages = map[market.Ref]decimal.Decimal{call: dec("98")}
			b.wait(0.1)
			away["not running"](b, func() {})
		},
		"the book was late with the price": func(b *bench) {
			b.server.averages = map[market.Ref]decimal.Decimal{call: dec("99")}
			b.wait(4)
			away["not running"](b, func() {})
		},
		"it was closed and nothing bought": func(b *bench) {
			away["not running"](b, func() { b.server.elsewhere(call, -65) })
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.open()
			run(b)
			b.wait(8)
			if q, asked := b.question(AskSamePosition); asked {
				b.fail("asked: %+v", q)
			}
			b.wantNothingBroken()
		})
	}
}

// The average price of a wallet balance says nothing about a coin bought here.
func TestNoQuestionAboutACoin(t *testing.T) {
	b := newBench(t, withStart(Start{Symbol: "BTCINR", Exchange: "CRYPTO", Lots: 3, Protection: ptr(protection("5%", "", ""))}), with(func(b *bench) {
		b.server.wallet[coin] = dec("1")
	}))
	b.turnOn()
	b.press(coin, trade.Buy)
	b.wait(3)
	b.kill()
	b.server.averages = map[market.Ref]decimal.Decimal{coin: dec("4500000")}
	b.boot()
	b.wait(5)
	if q, asked := b.question(AskSamePosition); asked {
		b.fail("asked: %+v", q)
	}
}
