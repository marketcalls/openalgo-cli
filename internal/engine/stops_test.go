package engine

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

func (b *bench) wantStop(ref market.Ref, state StopState, price string) {
	b.t.Helper()
	if s := b.stop(ref); s.State != state || !s.StopPrice.Equal(optional(price)) {
		b.fail("the stop is %+v, want state %d at %s", s, state, price)
	}
}

func (b *bench) protect(ref market.Ref, p market.Protection) {
	b.send(SetProtection{Key: b.key(ref), Protection: p})
}

func TestStopAndTargetFire(t *testing.T) {
	for _, test := range []struct{ name, price, sent string }{
		{"stop", "90", "stop CLOSE"},
		{"target", "120", "target CLOSE"},
	} {
		t.Run(test.name, func(t *testing.T) {
			b := newBench(t)
			b.open()
			b.price(call, test.price)
			b.wait(3)
			b.wantSent("entry BUY 65", test.sent)
			b.wantHeld(call, 0)
		})
	}
}

func TestStopOfAShortPosition(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.press(put, trade.Sell)
	b.wait(3)
	b.wantStop(put, StopWorking, "110")
	b.price(put, "109.95")
	b.wait(1)
	b.wantHeld(put, -65)
	b.price(put, "110")
	b.wait(3)
	b.wantHeld(put, 0)
}

func TestStopIsCheckedOnEveryPrice(t *testing.T) {
	b := newBench(t)
	b.open()
	b.price(call, "89.9") // for one tick only, between two snapshots
	b.price(call, "100")
	b.wait(3)
	b.wantSent("entry BUY 65", "stop CLOSE")
}

func TestStopStaysAfterTurningOff(t *testing.T) {
	b := newBench(t)
	b.open()
	b.send(TurnOff{Reason: OffByTrader})
	b.price(call, "80")
	b.wait(3)
	b.wantHeld(call, 0)
}

func TestProvisionalStopIsWorkedOutAgainFromTheFill(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{fillsAt: time.Second})
	b.buy()
	b.wait(0.3)
	if a := b.contract(call); a.stop == nil || !a.stop.Provisional || !a.stop.StopPrice.Equal(dec("90")) {
		b.fail("there is no provisional stop: %+v", a.stop)
	}
	b.price(call, "104")
	b.wait(3)
	b.wantStop(call, StopWorking, "94")
}

func TestPercentAreOfTheEntryPrice(t *testing.T) {
	b := newBench(t)
	b.send(SetProtection{Protection: protection("5%", "50%", "")})
	b.turnOn()
	b.server.setPrice(call, dec("200"))
	b.wait(1)
	b.buy()
	b.wait(3)
	b.wantStop(call, StopWorking, "190")
	if s := b.stop(call); !s.Target.Equal(dec("300")) {
		b.fail("the target is %s", s.Target)
	}
	if saved := b.disk.settings.Protection; saved.Stop.String() != "5%" || saved.Target.String() != "50%" {
		b.fail("the choice was not saved")
	}
}

func TestTrailFollowsAndNeverGoesBack(t *testing.T) {
	b := newBench(t)
	b.send(SetProtection{Protection: protection("10", "", "5")})
	b.turnOn()
	b.buy()
	b.wait(3)
	b.wantStop(call, StopWorking, "90")
	b.price(call, "112")
	b.wantStop(call, StopWorking, "107")
	if !b.stop(call).Trailing {
		b.fail("the trail is not shown as following")
	}
	b.price(call, "108")
	b.wantStop(call, StopWorking, "107")
	b.price(call, "107")
	b.wait(3)
	b.wantHeld(call, 0)
}

func TestWithoutAStopNothingFires(t *testing.T) {
	b := newBench(t)
	b.send(SetProtection{})
	b.turnOn()
	b.buy()
	b.wait(3)
	b.price(call, "60")
	b.price(call, "31")
	b.wait(3)
	b.wantHeld(call, 65)
	b.wantStop(call, StopNone, "")
	b.wantNoAlarm()
}

func TestAddingNeverMovesTheStopAway(t *testing.T) {
	b := newBench(t)
	b.open()
	b.server.setPrice(call, dec("94"))
	b.wait(0.5)
	b.buy() // the average falls to 97, whose stop would be 87
	b.wait(3)
	b.wantStop(call, StopWorking, "90")
	b.server.setPrice(call, dec("112"))
	b.wait(0.5)
	b.buy() // the average rises to 102
	b.wait(3)
	b.wantStop(call, StopWorking, "92")
}

func TestStopCanBeChanged(t *testing.T) {
	b := newBench(t)
	b.open()
	b.protect(call, protection("5", "", ""))
	b.wantStop(call, StopWorking, "95")
	b.price(call, "97")
	b.protect(call, protection("2", "", "")) // 98 has been passed already
	b.wait(1)
	b.wantStop(call, StopWorking, "95")
	b.wantMessage("already past that level")
	b.protect(call, protection("250", "20", "")) // more than the price, such as another number typed by mistake
	b.wait(1)
	b.wantStop(call, StopWorking, "95")
	b.wantMessage("could never be reached")
	b.protect(call, market.Protection{})
	b.wantStop(call, StopNone, "")
	b.wantHeld(call, 65)
}

// ---------------------------------------------------------------------------
// Prices
// ---------------------------------------------------------------------------

func TestTickWithoutALastPriceNeverFires(t *testing.T) {
	b := newBench(t)
	b.open()
	b.core.price(b.now, stream.Tick{Ref: call, Bid: dec("99"), Ask: dec("101"), ReceivedAt: b.now})
	b.core.price(b.now, stream.Tick{Ref: call, ReceivedAt: b.now})
	b.act()
	b.wait(2)
	b.wantHeld(call, 65)
}

func TestPriceThatJumpsIsHeldBack(t *testing.T) {
	b := newBench(t)
	b.ticking = false
	b.open()
	b.price(call, "1") // nonsense, for one tick
	b.price(call, "100")
	b.wait(3)
	b.wantHeld(call, 65)
	b.price(call, "40") // and a real crash, confirmed by a quote
	b.wait(0.3)
	b.wantHeld(call, 0)
}

func TestStalePriceIsReadByRESTAndRunsStops(t *testing.T) {
	b := newBench(t)
	b.open()
	b.server.silent[call] = true
	b.wait(4)
	if b.snapshot().Feed.FromQuotes {
		b.fail("quotes are used too early")
	}
	b.wait(3)
	s := b.snapshot()
	if p, _ := s.Position(b.key(call)); !s.Feed.FromQuotes || p.Price.Source != PriceQuote {
		b.fail("quotes are not used: %+v", s.Feed)
	}
	b.wait(30)
	b.wantNoAlarm()
	b.server.setPrice(call, dec("88"))
	b.wait(4)
	b.wantHeld(call, 0)
}

func TestNoPriceAtAllRaisesTheAlarm(t *testing.T) {
	b := newBench(t)
	b.open()
	b.server.silent[call] = true
	b.server.noQuotes = true
	b.wait(9)
	b.wantNoAlarm()
	b.wait(2)
	b.wantAlarm(AlarmNoPrice)
	if s := b.stop(call); s.State != StopNoPrice {
		b.fail("the stop looks as if it worked: %+v", s)
	}
	b.server.noQuotes = false
	b.wait(2)
	b.wantNoAlarm()
	b.wantStop(call, StopWorking, "90")
}

func TestNoAlarmWhileTheMarketIsClosed(t *testing.T) {
	b := newBench(t)
	b.open()
	b.server.closedNow = true
	b.core.timingsAt = b.now
	b.wait(1)
	b.server.silent[call] = true
	b.server.noQuotes = true
	b.wait(60)
	b.wantNoAlarm()
}

// carried returns a program that was started again days later, with a position from
// Thursday that has a stop, and with a server that has no price for anything.
func carried(t *testing.T, days int, change func(*simServer)) *bench {
	b := newBench(t)
	b.open()
	b.kill()
	b.wait(60)
	b.now = b.now.AddDate(0, 0, days)
	b.ticking, b.server.noQuotes = false, true
	change(b.server)
	b.calls, b.server.hoursAsked = map[string]int{}, nil
	b.boot()
	return b
}

// On Sunday the server lists no hours for today and yesterday, and after a holiday for
// even more days. That says closed and not unknown.
func TestNoAlarmOnTheLastDayOfAWeekend(t *testing.T) {
	const friday, sunday = 1, 3
	for name, test := range map[string]struct{ days, lastOpen int }{
		"a weekend":                 {sunday, 25},
		"a long weekend":            {sunday, 24},
		"the holidays of ten days":  {10, 24},
		"a holiday during the week": {friday, 24},
	} {
		t.Run(name, func(t *testing.T) {
			b := carried(t, test.days, func(s *simServer) {
				s.closedOn = func(date market.Date) bool { return date.Month != 12 || date.Day > test.lastOpen }
			})
			b.wait(600)
			b.wantNoAlarm()
			if s := b.snapshot(); s.Setup.Market != market.MarketClosed || s.Feed.FromQuotes || len(s.Positions) != 1 {
				b.fail("the market is %v and the feed %+v, with positions %+v", s.Setup.Market, s.Feed, s.Positions)
			}
			if n := b.calls["quotes"]; n > 5 {
				b.fail("%d requests for quotes of a closed market", n)
			}
			if n := len(b.server.hoursAsked); n > 80 {
				b.fail("%d requests for the hours", n)
			}
		})
	}
}

func TestUnknownHoursStillRaiseTheAlarm(t *testing.T) {
	today := market.Date{Year: 2026, Month: 12, Day: 28}
	for name, change := range map[string]func(*simServer){
		"the server has no hours for the exchange": func(s *simServer) { s.hoursOf = []string{"NSE"} },
		"those of today cannot be read":            func(s *simServer) { s.noHours = func(date market.Date) bool { return date == today } },
		"those of a day before cannot be read": func(s *simServer) {
			s.closedOn = func(date market.Date) bool { return date.Day > 25 }
			s.noHours = func(date market.Date) bool { return date.Day == 26 }
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := carried(t, 4, change)
			b.wait(20)
			b.wantAlarm(AlarmNoPrice)
		})
	}
}

// The server also answers with no hours at all when it fails to read its calendar. After a
// weekend that looks like one more holiday, so it is asked again soon.
func TestOneEmptyListIsNoHoliday(t *testing.T) {
	asked := 0
	b := carried(t, 4, func(s *simServer) {
		s.closedOn = func(date market.Date) bool {
			if date.Day == 28 {
				asked++
			}
			return date.Day == 26 || date.Day == 27 || date.Day == 28 && asked == 1
		}
	})
	b.wait(60)
	b.wantAlarm(AlarmNoPrice)
}

// The entry never left, so the next one must not wait for news of it.
func TestAnEntryDroppedAfterASleepIsNotUnknown(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.saveTakes = 300 * time.Millisecond
	b.buy()
	b.sleep(30)
	b.wait(3)
	b.wantSent()
	b.wantMessage("took too long, press again")
	b.saveTakes = 5 * time.Millisecond
	b.turnOn()
	b.buy()
	b.wait(3)
	b.wantSent("entry BUY 65")
	b.wantHeld(call, 65)
}

// Yesterday's hours do not say that an exchange is closed today.
func TestHoursOfYesterdayAreNotThoseOfToday(t *testing.T) {
	b := newBench(t, with(func(b *bench) { b.now = time.Date(2026, 12, 24, 23, 59, 30, 0, ist) }))
	b.open()
	b.server.noHours = func(date market.Date) bool { return date.Day == 25 }
	b.ticking, b.server.noQuotes = false, true
	b.wait(20)
	b.wantNoAlarm()
	b.wait(20)
	b.wantAlarm(AlarmNoPrice)
}

func TestDaysWhoseHoursAreRead(t *testing.T) {
	abroad := market.Ref{Exchange: "ABROAD", Symbol: "ABC"}
	for name, test := range map[string]struct {
		start Start
		want  []int // days of December
	}{
		"an ordinary day": {Start{Symbol: "NIFTY", Exchange: "NFO"}, []int{24, 23}},
		// Where that exchange is, the next day can have begun, with a session that is open now.
		"an exchange whose zone is not known": {Start{Symbol: abroad.Symbol, Exchange: abroad.Exchange}, []int{25, 24, 23}},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t, withStart(test.start), with(func(b *bench) {
				b.server.list[abroad] = market.NewInstrument(market.Row{Symbol: abroad.Symbol, Exchange: abroad.Exchange, LotSize: dec("1")})
				b.server.hoursOf = append(b.server.hoursOf, abroad.Exchange)
			}))
			b.wait(1800)
			var days []int
			for _, date := range b.server.hoursAsked {
				days = append(days, date.Day)
			}
			if !slices.Equal(days, test.want) {
				b.fail("read the hours of %v, want %v", days, test.want)
			}
		})
	}
}

// crypto opens a perpetual, whose last price can be a mark price.
func crypto(t *testing.T) *bench {
	b := newBench(t, withStart(Start{Symbol: "BTCUSDFUT", Exchange: "CRYPTO", Protection: ptr(protection("100", "", ""))}))
	b.turnOn()
	b.press(perp, trade.Buy)
	b.wait(3)
	b.wantHeld(perp, 0.001)
	return b
}

func TestCryptoStopUsesTheBook(t *testing.T) {
	b := crypto(t)
	b.server.prices[perp] = simPrice{last: dec("59000"), bid: dec("59999"), ask: dec("60001")}
	b.wait(2)
	b.wantHeld(perp, 0.001) // the mark price alone fires nothing
	b.server.prices[perp] = simPrice{last: dec("60000"), bid: dec("59899"), ask: dec("60001")}
	b.wait(3)
	b.wantHeld(perp, 0)
}

func TestCryptoStopUsesTheLastPriceOnlyWhenThereIsNoBook(t *testing.T) {
	b := crypto(t)
	b.server.noBook[perp] = true
	b.wait(4)
	if s := b.stop(perp); s.Note != "" {
		b.fail("it left the book too early: %+v", s)
	}
	b.wait(5)
	if s := b.stop(perp); s.State != StopWorking || !strings.Contains(s.Note, "last price") {
		b.fail("it does not say that it uses the last price: %+v", s)
	}
	b.price(perp, "59850")
	b.wait(3)
	b.wantHeld(perp, 0)
}

func TestCryptoBookThatNeverChangesIsCheckedByREST(t *testing.T) {
	b := crypto(t)
	frozen := b.server.prices[perp]
	b.server.silent[perp] = true
	b.server.setPrice(perp, dec("59000")) // the feed repeats the old book, REST knows better
	for range 45 {
		b.core.price(b.now, stream.Tick{Ref: perp, Last: frozen.last, Bid: frozen.bid, Ask: frozen.ask, ReceivedAt: b.now})
		b.act()
		b.wait(0.2)
	}
	b.wantHeld(perp, 0)
}

func TestTinyTicksUseThePriceOfTheUpdateOrTheQuote(t *testing.T) {
	for _, pushed := range []bool{true, false} {
		b := newBench(t, withStart(Start{Symbol: "PEPEUSDFUT", Exchange: "CRYPTO", Protection: ptr(protection("5%", "", ""))}))
		b.turnOn()
		b.next(fate{noPush: !pushed})
		b.press(tiny, trade.Buy)
		b.wait(8)
		p, _ := b.snapshot().Position(b.key(tiny))
		entry := dec("0.0000123")
		if !pushed {
			entry = dec("0.0000124") // the ask
		}
		if !p.Entry.Equal(entry) || p.Approximate == pushed || p.Stop.State != StopWorking {
			b.fail("pushed %t: the position is %+v", pushed, p)
		}
	}
}

func TestFractionsAreRefusedInSandboxMode(t *testing.T) {
	b := newBench(t, withStart(Start{Symbol: "BTCUSDFUT", Exchange: "CRYPTO"}), withMode(trade.ModeSandbox))
	b.turnOn()
	b.press(perp, trade.Buy)
	b.wait(2)
	b.wantSent()
	b.wantMessage("sandbox mode only trades whole quantities")
}

// ---------------------------------------------------------------------------
// Off-switches
// ---------------------------------------------------------------------------

func TestScalpingTurnsItselfOff(t *testing.T) {
	tests := []struct {
		name   string
		reason OffReason
		cause  func(b *bench)
	}{
		{"the mode changes", OffModeChanged, func(b *bench) { b.server.mode = trade.ModeSandbox }},
		{"the feed is lost", OffFeedLost, func(b *bench) {
			b.step(func() { b.core.connection(stream.State{Status: stream.Connecting, Message: "connection reset"}) })
		}},
		{"the server is lost", OffServerLost, func(b *bench) { b.server.down = true }},
		{"the terminal loses focus", OffFocusLost, func(b *bench) { b.send(TurnOff{Reason: OffFocusLost}) }},
		{"a held key was measured otherwise", OffHeldKey, func(b *bench) { b.send(TurnOff{Reason: OffHeldKey}) }},
		{"the trader presses Esc", OffByTrader, func(b *bench) { b.send(TurnOff{Reason: OffByTrader}) }},
		{"an order waits for approval", OffQueued, func(b *bench) { b.next(fate{queued: true}); b.press(put, trade.Buy) }},
		{"an order lands in the wrong mode", OffWrongMode, func(b *bench) { b.next(fate{wrongMode: true}); b.press(put, trade.Buy) }},
		{"another kind of symbol opens", OffSymbolChanged, func(b *bench) { b.send(Choose{Symbol: "SBIN", Exchange: "NSE"}) }},
		{"the trader quits", OffQuitting, func(b *bench) { b.send(Quit{}) }},
		{"the computer slept", OffFeedLost, func(b *bench) { b.sleep(20) }},
		{"part of the program fails", OffFault, func(b *bench) {
			b.core.step(b.now, "a test", func() { panic("a test") })
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			b := newBench(t)
			b.open()
			test.cause(b)
			b.until("scalping is off", func() bool { return !b.core.on })
			b.wantOff(test.reason)
			requests := len(b.server.requests)
			b.buy()
			b.wait(0.5)
			if entriesSent(b) > requests {
				b.fail("an entry was sent")
			}
			if a := b.core.find(trade.ModeLive, market.NewKey(call, market.ProductNRML)); a == nil || a.stop == nil {
				b.fail("the stop is gone")
			}
		})
	}
}

func TestScalpingStaysOnForTheSameKindOfSymbol(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.send(NextExpiry{})
	b.wait(1)
	if !b.core.on {
		b.fail("another expiry turned scalping off")
	}
}

func TestScalpingCannotBeTurnedOnTooEarly(t *testing.T) {
	tests := []struct {
		name  string
		cause func(b *bench)
	}{
		{"the server does not answer", func(b *bench) { b.server.down = true }},
		{"the position was never read", func(b *bench) { b.server.badBook = true }},
		{"the order book was never read", func(b *bench) { b.server.noOrders = true }},
		{"the state cannot be read", func(b *bench) { b.disk.damaged[trade.ModeLive] = &store.DamagedError{Path: "live.json"} }},
		{"there is no price feed", func(b *bench) { b.refused = true }},
		{"another terminal trades", func(b *bench) { b.disk.holder = &store.Holder{PID: 7} }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			b := newBench(t, test.cause)
			if s := b.snapshot(); s.Activation.Blocked == "" {
				b.fail("nothing blocks it")
			}
			b.send(TurnOn{Setup: b.core.setup.number})
			b.wait(2)
			if b.core.on {
				b.fail("scalping is on")
			}
		})
	}
}

func TestTurningOnReadsTheModeOnceMore(t *testing.T) {
	b := newBench(t)
	b.server.oddMode = trade.ModeSandbox // the server has just changed
	b.send(TurnOn{Setup: b.core.setup.number})
	b.wait(0.5)
	if b.core.on {
		b.fail("scalping is on although the mode is not the one on screen")
	}
}

func TestTurningOnIsForTheSetupOnScreen(t *testing.T) {
	b := newBench(t)
	b.send(TurnOn{Setup: b.core.setup.number - 1})
	b.wait(1)
	if b.core.on {
		b.fail("scalping is on for another setup")
	}
}

func TestStrikeNeverMovesByItselfWhileScalpingIsOn(t *testing.T) {
	b := newBench(t)
	b.price(nifty, "24620")
	b.wait(0.5)
	if s := b.snapshot().Ladder; !s.Strike.Equal(dec("24600")) {
		b.fail("the strike did not follow the money while scalping is off: %s", s.Strike)
	}
	b.turnOn()
	b.price(nifty, "24720")
	b.wait(1)
	if s := b.snapshot().Ladder; !s.Strike.Equal(dec("24600")) || s.FromMoney != -2 || !s.FromMoneyKnown {
		b.fail("the ladder is %s, %d from the money", s.Strike, s.FromMoney)
	}
}

func TestContractJustTradedIsSelected(t *testing.T) {
	b := newBench(t)
	b.open()
	b.press(put, trade.Buy)
	b.wait(2)
	if s := b.snapshot(); s.Selected != b.key(put) {
		b.fail("selected is %+v", s.Selected)
	}
	b.send(NextPosition{})
	if s := b.snapshot(); s.Selected != b.key(call) {
		b.fail("selected is %+v", s.Selected)
	}
}

// ---------------------------------------------------------------------------
// Saving, restarting, sleeping
// ---------------------------------------------------------------------------

func (b *bench) state(mode trade.Mode) store.State {
	state, err := b.disk.Load(mode)
	if err != nil {
		b.fail("load: %v", err)
	}
	return state
}

func (b *bench) sleep(seconds float64) {
	b.asleep = true
	b.wait(seconds)
	b.asleep = false
	missed := b.missed
	b.missed = nil
	for _, answer := range missed {
		b.step(answer)
	}
}

func TestOrderIsSavedBeforeItIsSent(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.saveTakes = 100 * time.Millisecond
	b.buy()
	b.wait(0.09)
	b.wantSent()
	b.wait(0.05)
	orders := b.state(trade.ModeLive).Orders
	if len(orders) != 1 || orders[0].OrderID != "" || orders[0].Purpose != store.PurposeEntry || !orders[0].Held.Valid {
		b.fail("saved orders are %+v", orders)
	}
	b.wait(3)
	state := b.state(trade.ModeLive)
	if len(state.Orders) != 0 || len(state.Positions) != 1 || state.Positions[0].Stop == nil || !state.Positions[0].Here.Equal(dec("65")) {
		b.fail("the saved state is %+v", state)
	}
}

func TestEntryIsNotSentWhenItCannotBeSaved(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.disk.broken = store.ErrReadOnly
	b.buy()
	b.wait(2)
	b.wantSent()
	b.wantAlarm(AlarmStateNotSaved)
	b.buy()
	b.wantMessage("the saved state cannot be read or written")
	b.wait(1)
	b.wantSent()
	b.disk.broken = nil
	b.wait(3)
	b.wantNoAlarm()
}

func TestExitIsSentEvenWhenItCannotBeSaved(t *testing.T) {
	b := newBench(t)
	b.open()
	b.disk.broken = store.ErrReadOnly
	b.close(call)
	b.wait(3)
	b.wantHeld(call, 0)
}

func TestTrailIsSavedOnceASecond(t *testing.T) {
	b := newBench(t)
	b.send(SetProtection{Protection: protection("10", "", "5")})
	b.turnOn()
	b.buy()
	b.wait(3)
	before := b.disk.saves
	for i := range 200 {
		b.price(call, dec("110").Add(dec("0.05").Mul(decimal.NewFromInt(int64(i)))).String())
		b.wait(0.01)
	}
	b.wait(1.1)
	if n := b.disk.saves - before; n < 2 || n > 4 {
		b.fail("%d saves in 3 seconds of trailing", n)
	}
	saved := b.state(trade.ModeLive).Positions[0].Stop
	if !saved.StopPrice.Equal(b.stop(call).StopPrice) {
		b.fail("saved %s, now %s", saved.StopPrice, b.stop(call).StopPrice)
	}
}

func TestStopIsRestored(t *testing.T) {
	b := newBench(t)
	b.open()
	b.kill()
	b.wait(60)
	b.boot()
	b.wait(3)
	b.wantStop(call, StopWorking, "90")
	b.wantMessage("its stop works again")
	b.price(call, "89")
	b.wait(3)
	b.wantHeld(call, 0)
}

func TestStopIsNotLostByAFailedRead(t *testing.T) {
	b := newBench(t)
	b.open()
	b.kill()
	b.server.badBook = true
	b.boot()
	b.wait(30)
	b.wantAlarm(AlarmNoPrice)
	b.server.badBook = false
	b.wait(3)
	b.wantStop(call, StopWorking, "90")
	b.wantNoAlarm()
}

func TestRestoredStopIsDroppedWhenThePositionIsFlat(t *testing.T) {
	b := newBench(t)
	b.open()
	b.kill()
	b.server.elsewhere(call, -65)
	b.boot()
	b.wait(4)
	if a := b.contract(call); a != nil && a.stop != nil {
		b.fail("the stop is still there")
	}
	b.wantMessage("its stop is dropped")
	if n := len(b.state(trade.ModeLive).Positions); n != 0 {
		b.fail("%d positions are still saved", n)
	}
}

func TestStopPassedWhileTheProgramWasNotRunningAsks(t *testing.T) {
	for _, answer := range []Answer{AnswerClose, AnswerKeep} {
		t.Run(string(answer), func(t *testing.T) {
			b := newBench(t)
			b.open()
			b.kill()
			b.server.setPrice(call, dec("80"))
			b.wait(10)
			b.boot()
			b.wait(3)
			b.wantSent("entry BUY 65")
			b.wantAlarm(AlarmPastStop)
			b.wantNoMessage("works again")
			if q, _ := b.question(AskPastStop); q.Enter != "" {
				b.fail("a stray Enter closes the position")
			}
			b.answer(AskPastStop, answer)
			b.wait(3)
			b.wantNoAlarm()
			if answer == AnswerClose {
				b.wantHeld(call, 0)
				return
			}
			b.wantHeld(call, 65)
			b.wantStop(call, StopWorking, "70")
		})
	}
}

func TestSavedOrderIsFollowedFirst(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{unknown: true, placeAfter: 6 * time.Second, noPush: true})
	b.buy()
	b.wait(0.5)
	b.kill()
	b.boot()
	b.wait(2)
	b.turnOn()
	b.buy()
	b.wait(1)
	b.wantSent("entry BUY 65")
	b.wantMessage("not known what became of an earlier order")
	b.wait(8)
	b.wantStop(call, StopWorking, "90")
	b.buy()
	b.wait(3)
	b.wantHeld(call, 130)
}

func TestOrderSentJustBeforeACrashIsFound(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{reply: 5 * time.Second, noPush: true})
	b.buy()
	b.wait(0.1)
	b.kill()
	b.wait(1)
	b.boot()
	b.wait(6)
	p, _ := b.snapshot().Position(b.key(call))
	if !p.Here.Equal(dec("65")) || p.Stop.State != StopWorking {
		b.fail("the position is %+v", p)
	}
}

func TestCloseSentJustBeforeACrashIsNotSentTwice(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{reply: 5 * time.Second, fillsAt: 3 * time.Second})
	b.close(call)
	b.wait(0.1)
	b.kill()
	b.boot()
	b.wait(1)
	b.close(call)
	b.wait(8)
	b.wantSent("entry BUY 65", "close CLOSE")
	b.wantHeld(call, 0)
	b.wantNoAlarm()
}

func TestStopsOfTheOtherModeAreKeptAndListed(t *testing.T) {
	b := newBench(t)
	b.open()
	b.kill()
	b.server.mode = trade.ModeSandbox
	b.boot()
	b.wait(3)
	b.wantAlarm(AlarmModeChanged)
	s := b.snapshot()
	index := slices.IndexFunc(s.Positions, func(p Position) bool { return p.Mode == trade.ModeLive })
	if index < 0 || s.Positions[index].Stop.State != StopFrozen {
		b.fail("the frozen stop is not listed: %+v", s.Positions)
	}
	b.price(call, "50")
	b.wait(5)
	b.wantSent("entry BUY 65")
	if n := len(b.state(trade.ModeLive).Positions); n != 1 {
		b.fail("the saved stop is gone")
	}
}

func TestDamagedStateIsNeverOverwritten(t *testing.T) {
	b := newBench(t, with(func(b *bench) { b.disk.damaged[trade.ModeLive] = &store.DamagedError{Path: "live.json"} }))
	b.wait(10)
	b.wantAlarm(AlarmStateNotSaved)
	if b.disk.states[trade.ModeLive] != "" {
		b.fail("the damaged file was replaced")
	}
}

func TestSecondWindowOnlyWatches(t *testing.T) {
	b := newBench(t, with(func(b *bench) {
		b.disk.holder = &store.Holder{PID: 4242}
		b.disk.states[trade.ModeLive] = `{"mode":"live"}`
	}))
	b.server.elsewhere(call, 65)
	b.wait(4)
	b.buy()
	b.close(call)
	b.send(CloseAll{PressedAt: b.now})
	b.send(CancelAll{PressedAt: b.now})
	b.wait(3)
	b.wantSent()
	s := b.snapshot()
	if s.HeldBy == nil || !strings.Contains(s.Activation.Blocked, "4242") || len(s.Positions) != 1 {
		b.fail("the snapshot is %+v", s)
	}
	if b.disk.saves != 0 {
		b.fail("it wrote the state of the other terminal")
	}
}

// The terminal that trades has ended or was killed. What is left on screen must not
// look as if somebody still minded the stops.
func TestSecondWindowSaysWhenTheFirstHasEnded(t *testing.T) {
	b := newBench(t, with(func(b *bench) { b.disk.holder = &store.Holder{PID: 4242} }))
	b.server.elsewhere(call, 65)
	b.wait(4)
	b.wantNoAlarm()
	b.disk.holder = nil
	b.wait(2)
	b.wantAlarm(AlarmNobodyTrades)
	s := b.snapshot()
	if s.HeldBy == nil || !s.HolderEnded || !strings.Contains(s.Activation.Blocked, "has ended") {
		b.fail("the snapshot is %+v", s)
	}
	b.buy()
	b.close(call)
	b.wait(2)
	b.wantSent()

	b.disk.holder = &store.Holder{PID: 4343} // someone started it again
	b.wait(2)
	b.wantNoAlarm()
	if s := b.snapshot(); s.HeldBy == nil || s.HeldBy.PID != 4343 || s.HolderEnded {
		b.fail("the snapshot is %+v", s)
	}
}

func TestSleepReadsEverythingAgainAndAsks(t *testing.T) {
	b := newBench(t)
	b.open()
	b.asleep = true
	b.wait(60)
	b.server.setPrice(call, dec("70"))
	b.asleep = false
	b.wait(3)
	b.wantOff(OffFeedLost)
	b.wantMessage("asleep")
	b.wantSent("entry BUY 65")
	b.answer(AskPastStop, AnswerClose)
	b.wait(3)
	b.wantHeld(call, 0)
}

func TestSleepWithoutHarmGoesOn(t *testing.T) {
	b := newBench(t)
	b.open()
	b.sleep(60)
	b.wait(3)
	b.wantStop(call, StopWorking, "90")
	b.wantMessage("its stop works again")
	b.wantNoAlarm()
	b.price(call, "89")
	b.wait(3)
	b.wantHeld(call, 0)
}

func TestRequestOpenDuringASleepIsUnknown(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{reply: 3 * time.Second, notSent: true})
	b.buy()
	b.wait(0.5)
	b.sleep(30)
	b.wait(0.2)
	if o := b.lastOrder(); o.State != OrderUnknown {
		b.fail("the order is %+v", o)
	}
}

// ---------------------------------------------------------------------------
// Quitting
// ---------------------------------------------------------------------------

func TestQuitWithoutAPosition(t *testing.T) {
	b := newBench(t)
	b.send(Quit{})
	if !b.core.finished {
		b.fail("it does not end")
	}
}

func TestQuitAsksForEachProtectedPosition(t *testing.T) {
	b := newBench(t)
	b.open()
	b.press(put, trade.Buy)
	b.wait(3)
	b.send(Quit{})
	b.wait(1)
	if b.core.finished || len(b.core.questions) != 2 {
		b.fail("finished %t with %d questions", b.core.finished, len(b.core.questions))
	}
	b.answer(AskQuit, AnswerClose)
	b.wait(3)
	if b.core.finished {
		b.fail("it ended before the second answer")
	}
	b.wantHeld(call, 0)
	b.answer(AskQuit, AnswerLeave)
	b.wait(0.1)
	if !b.core.finished {
		b.fail("it does not end")
	}
	b.wantHeld(put, 65)
	if n := len(b.state(trade.ModeLive).Positions); n != 1 {
		b.fail("the stop is not saved")
	}
}

func TestQuitCanBeTakenBack(t *testing.T) {
	b := newBench(t)
	b.open()
	b.send(Quit{})
	b.answer(AskQuit, AnswerStay)
	b.wait(2)
	if b.core.finished || b.core.quitting {
		b.fail("it still wants to end")
	}
	b.turnOn()
	b.price(call, "89")
	b.wait(3)
	b.wantHeld(call, 0)
}

// leftAtBroker opens a position and quits with a stop order at the broker.
func leftAtBroker(t *testing.T) *bench {
	b := newBench(t)
	b.open()
	b.send(Quit{})
	b.answer(AskQuit, AnswerBrokerStop)
	b.until("the program ends", func() bool { return b.core.finished })
	b.wantSent("entry BUY 65", "broker stop SELL 65 trigger 90")
	saved := b.state(trade.ModeLive).Positions[0].Stop.Broker
	if saved == nil || saved.OrderID == "" {
		b.fail("the stop order is not saved")
	}
	b.kill()
	return b
}

func TestQuitLeavesAStopAtTheBroker(t *testing.T) { leftAtBroker(t) }

func TestStopLimitWhenTheBrokerRefusesTheStop(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{reject: true, reason: "not allowed"})
	b.send(Quit{})
	b.answer(AskQuit, AnswerBrokerStop)
	b.until("the program ends", func() bool { return b.core.finished })
	b.wantSent("entry BUY 65", "broker stop SELL 65 trigger 90", "broker stop SELL 65 trigger 90 limit 85.5")
}

func TestQuitGoesOnAskingWhenNoStopCanBeLeft(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(fate{reject: true}, fate{reject: true})
	b.send(Quit{})
	b.answer(AskQuit, AnswerBrokerStop)
	b.wait(10)
	if _, asked := b.question(AskQuit); b.core.finished || !asked {
		b.fail("finished %t, asked %t", b.core.finished, asked)
	}
	b.wantStop(call, StopWorking, "90")
	b.price(call, "85")
	b.wait(3)
	b.wantHeld(call, 0)
}

func TestStopHeldByTheBrokerIsTheOnlyStop(t *testing.T) {
	b := leftAtBroker(t)
	b.boot()
	b.wait(3)
	b.wantStop(call, StopAtBroker, "90")
	b.wantNoAlarm()
	sent := len(b.server.requests)
	b.price(call, "85")
	b.wait(5)
	if len(b.server.requests) != sent {
		b.fail("both stops acted: %q", b.server.requests)
	}
}

func TestBrokerStopIsCancelledBeforeAClose(t *testing.T) {
	b := leftAtBroker(t)
	b.boot()
	b.wait(3)
	b.close(call)
	b.wait(4)
	b.wantHeld(call, 0)
	if o := b.server.account().orders[1]; o.Status != trade.OrderCancelled {
		b.fail("the stop at the broker is %v", o.Status)
	}
	b.wantNoAlarm()
}

func TestBrokerStopThatCannotBeCancelledStopsEverything(t *testing.T) {
	b := leftAtBroker(t)
	b.server.account().orders[1].fate.stuck = true
	b.boot()
	b.wait(3)
	sent := len(b.server.requests)
	b.close(call)
	b.wait(20)
	b.wantAlarm(AlarmNotCancelled)
	if len(b.server.requests) != sent {
		b.fail("it was closed beside the broker's stop: %q", b.server.requests)
	}
}

func TestNewStopReplacesTheBrokerStop(t *testing.T) {
	b := leftAtBroker(t)
	b.boot()
	b.wait(3)
	b.protect(call, protection("5", "", ""))
	b.wait(4)
	b.wantStop(call, StopWorking, "95")
	b.price(call, "94")
	b.wait(3)
	b.wantHeld(call, 0)
}

func TestBrokerStopIsCancelledWhenThePositionIsFlat(t *testing.T) {
	b := leftAtBroker(t)
	b.server.elsewhere(call, -65)
	b.boot()
	b.wait(8)
	if o := b.server.account().orders[1]; o.Status != trade.OrderCancelled {
		b.fail("the stop at the broker is %v and can open a position", o.Status)
	}
	b.wantNoAlarm()
}

// A stop at the broker for a position that has changed would leave a part open,
// or open a position on the other side.
func TestBrokerStopIsCancelledWhenThePositionHasChanged(t *testing.T) {
	for name, test := range map[string]struct {
		elsewhere, held, after float64
		stop                   StopState
	}{
		"smaller": {-30, 35, 0, StopWorking},
		"larger":  {65, 130, 0, StopWorking},
		"turned":  {-130, -65, -65, StopNone},
	} {
		t.Run(name, func(t *testing.T) {
			b := leftAtBroker(t)
			b.server.elsewhere(call, test.elsewhere)
			b.boot()
			b.wait(8)
			if o := b.server.account().orders[1]; o.Status != trade.OrderCancelled {
				b.fail("the stop at the broker is %v", o.Status)
			}
			b.wantHeld(call, test.held)
			if s := b.stop(call); s.State != test.stop {
				b.fail("the stop is %+v, want %v", s, test.stop)
			}
			b.price(call, "85")
			b.wait(5)
			b.wantHeld(call, test.after)
		})
	}
}

func TestBrokerStopThatFiredWhileClosed(t *testing.T) {
	b := leftAtBroker(t)
	b.server.fill(b.server.account().orders[1], dec("65"))
	b.wait(10)
	b.boot()
	b.wait(8)
	b.wantHeld(call, 0)
	if a := b.contract(call); a != nil && (a.stop != nil || a.exposed()) {
		b.fail("the position is still there: %+v", a)
	}
	b.wantNoAlarm()
}

func TestBrokerStopThatEndedMakesOursWorkAgain(t *testing.T) {
	b := leftAtBroker(t)
	b.server.account().orders[1].Status = trade.OrderCancelled // the trading day is over
	b.wait(60)
	b.boot()
	b.wait(8)
	b.wantStop(call, StopWorking, "90")
	b.price(call, "89")
	b.wait(3)
	b.wantHeld(call, 0)
}

// The broker's stop fills in part, and then hangs: it is cancelled and ours
// closes the rest.
func TestBrokerStopThatFilledInPartIsTakenOver(t *testing.T) {
	b := leftAtBroker(t)
	b.boot()
	b.wait(3)
	b.server.setPrice(call, dec("89"))
	b.server.fill(b.server.account().orders[1], dec("30"))
	b.wait(8)
	b.wantHeld(call, 0)
	b.wantSent("entry BUY 65", "broker stop SELL 65 trigger 90", "stop CLOSE")
	b.wantNoAlarm()
}

// The broker's stop has closed everything, and the server does not list closed
// positions. That is a completed close of ours, so nothing has to be asked.
func TestBrokerStopThatFiredClosesThePositionForGood(t *testing.T) {
	b := leftAtBroker(t)
	b.server.noFlatRows = true
	b.boot()
	b.wait(3)
	b.server.fill(b.server.account().orders[1], dec("65"))
	b.wait(14)
	b.wantNoAlarm()
	if a := b.contract(call); a != nil && (a.stop != nil || a.exposed()) {
		b.fail("the position is still there: %+v", a)
	}
}

func TestBrokerStopIsCancelledBeforeAHalfAndAReverse(t *testing.T) {
	t.Run("half", func(t *testing.T) {
		b := newBench(t, withStart(Start{Symbol: "NIFTY", Exchange: "NFO", Lots: 2, Protection: ptr(protection("10", "", ""))}))
		leaveAtBroker(b)
		b.half(call)
		b.wait(5)
		b.wantSent("entry BUY 130", "broker stop SELL 130 trigger 90", "half SELL 65")
		b.wantHeld(call, 65)
		b.wantStop(call, StopWorking, "90")
	})
	t.Run("reverse", func(t *testing.T) {
		b := newBench(t)
		leaveAtBroker(b)
		b.turnOn()
		b.reverse(call)
		b.wait(6)
		b.wantHeld(call, -65)
		b.wantStop(call, StopWorking, "110")
	})
	t.Run("not cancelled", func(t *testing.T) {
		b := newBench(t, withStart(Start{Symbol: "NIFTY", Exchange: "NFO", Lots: 2, Protection: ptr(protection("10", "", ""))}))
		leaveAtBroker(b)
		b.server.account().orders[1].fate.stuck = true
		b.half(call)
		b.wait(6)
		b.wantMessage("half " + call.Symbol + " not sent: the stop at the broker took too long to cancel")
		b.wantAlarm(AlarmNotCancelled)
	})
}

// leaveAtBroker opens a position, leaves its stop at the broker, and starts again.
func leaveAtBroker(b *bench) {
	b.turnOn()
	b.buy()
	b.wait(3)
	b.send(Quit{})
	b.answer(AskQuit, AnswerBrokerStop)
	b.until("the program ends", func() bool { return b.core.finished })
	b.kill()
	b.boot()
	b.wait(3)
	b.wantStop(call, StopAtBroker, "90")
}

func TestEntryIsRefusedWhileTheBrokerHoldsTheStop(t *testing.T) {
	b := newBench(t)
	leaveAtBroker(b)
	b.turnOn()
	b.buy()
	b.wait(3)
	b.wantSent("entry BUY 65", "broker stop SELL 65 trigger 90")
	b.wantMessage("the broker holds its stop")
}

// A second q while a position is still being closed asks whether to leave it.
func TestQuitAgainWhileClosing(t *testing.T) {
	b := newBench(t)
	b.open()
	b.next(resting())
	b.close(call)
	b.server.account().orders[0].fate.stuck = true
	b.wait(0.3)
	b.server.account().orders[1].fate.stuck = true
	b.send(Quit{})
	b.wait(1)
	if _, asked := b.question(AskQuit); asked || b.core.finished {
		b.fail("it does not wait for the close")
	}
	b.send(Quit{})
	b.answer(AskQuit, AnswerLeave)
	b.wait(0.2)
	if !b.core.finished {
		b.fail("it does not end")
	}
}

func TestCancelAllAsksBeforeTheBrokerStop(t *testing.T) {
	b := leftAtBroker(t)
	b.boot()
	b.wait(3)
	b.send(CancelAll{PressedAt: b.now})
	b.wait(2)
	if b.server.cancels != 0 {
		b.fail("cancelled without asking")
	}
	q, _ := b.question(AskCancelBrokerStop)
	if !strings.Contains(q.Text, "live2") {
		b.fail("the question does not name the order: %+v", q)
	}
	b.answer(AskCancelBrokerStop, AnswerYes)
	b.wait(4)
	b.wantStop(call, StopWorking, "90")
}

func TestSecondEntryIsNotMissingAtOnce(t *testing.T) {
	// The server drops the rows of closed positions, so the contract has long been
	// missing from the book when it is bought again.
	for _, pause := range []float64{5, 11, 13, 20, 40, 90} {
		for name, first := range map[string]fate{"closed": {}, "refused": {reject: true}, "never placed": {unknown: true, notPlaced: true}} {
			t.Run(fmt.Sprint(name, " ", pause, " s before"), func(t *testing.T) {
				b := newBench(t, with(func(b *bench) { b.server.noFlatRows = true }))
				b.turnOn()
				b.next(first)
				b.buy()
				switch name {
				case "closed":
					b.wait(3)
					b.close(call)
				case "never placed":
					b.giveUp()
				}
				b.wait(pause)
				b.turnOn()
				b.next(fate{bookLag: 3 * time.Second})
				b.buy()
				for range 20 {
					b.wait(0.4)
					b.wantNoAlarm()
				}
				b.wantStop(call, StopWorking, "90")
				b.wantHeld(call, 65)
			})
		}
	}
}

func TestMissingPositionIsReportedWhileTheTraderAddsToIt(t *testing.T) {
	b := newBench(t)
	b.open()
	b.server.emptyBook = true
	for range 3 { // each time within the 10 seconds
		b.wait(4)
		b.buy()
	}
	b.wait(1)
	b.wantAlarm(AlarmNotReported)
}

// A key that is refused must not take the stop away from the broker.
func TestRefusedKeysLeaveTheStopAtTheBroker(t *testing.T) {
	elsewhere := func(t *testing.T) *bench {
		b := newBench(t)
		b.server.elsewhere(call, 130)
		b.wait(3)
		b.protect(call, protection("10", "", ""))
		b.wait(1)
		b.send(Quit{})
		b.answer(AskQuit, AnswerBrokerStop)
		b.until("the program ends", func() bool { return b.core.finished })
		b.kill()
		return b
	}
	for name, test := range map[string]struct {
		start func(*testing.T) *bench
		press func(*bench)
		why   string
	}{
		"h, opened elsewhere": {elsewhere, func(b *bench) { b.half(call) }, "opened elsewhere, press x to close it"},
		"r, opened elsewhere": {elsewhere, func(b *bench) { b.turnOn(); b.reverse(call) }, "opened elsewhere, press x to close it"},
		"h, one lot":          {leftAtBroker, func(b *bench) { b.half(call) }, "one lot cannot be halved"},
	} {
		t.Run(name, func(t *testing.T) {
			b := test.start(t)
			b.boot()
			b.wait(3)
			test.press(b)
			b.wait(4)
			b.wantMessage(test.why)
			b.wantStop(call, StopAtBroker, "90")
		})
	}
}

// There is no price yet when the entry is accepted, so its stop has to wait for one. Other
// distances cannot be worked out either then, and what waits has to stay. Seed 914413 of
// the random sessions found this.
func TestNewDistancesWhileTheStopWaitsForAPrice(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.next(fate{reply: time.Second, fillsAt: 3 * time.Second, noPush: true})
	b.buy()
	b.server.silent[call], b.server.noQuotes = true, true
	delete(b.core.prices, call)
	b.until("it is accepted", func() bool { return len(b.core.history) == 1 && b.core.history[0].phase == phaseAccepted })
	b.wait(0.2)
	b.send(SetProtection{Key: b.key(call), Protection: protection("5", "", "")})
	b.wantMessage("there is no price yet to work out a stop from")
	b.server.silent[call], b.server.noQuotes = false, false
	b.wait(8)
	b.wantMine(call, 65)
	b.wantStop(call, StopWorking, "90")
	b.wantNoAlarm()
}
