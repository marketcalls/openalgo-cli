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
)

// Two exchanges list options on the same commodity with the same contract
// symbols, at other prices, in other sizes and with other expiries. A stock has
// the name of another commodity.
var (
	goldDay    = market.Date{Year: 2027, Month: time.January, Day: 29}
	goldNext   = goldDay.AddDays(28) // on the first exchange only
	goldEarly  = goldDay.AddDays(-28)
	goldM      = market.Ref{Exchange: "MCX", Symbol: "GOLD"}
	goldN      = market.Ref{Exchange: "NCO", Symbol: "GOLD"}
	futureM    = market.Ref{Exchange: "MCX", Symbol: "GOLD05FEB27FUT"}
	futureN    = market.Ref{Exchange: "NCO", Symbol: "GOLD05FEB27FUT"}
	silverName = market.Ref{Exchange: "NSE", Symbol: "SILVER"}
)

func goldOption(exchange string, expiry market.Date, strike int, right string) market.Ref {
	return market.Ref{Exchange: exchange, Symbol: fmt.Sprintf("GOLD%s%d%s", expiry.Compact(), strike, right)}
}

// sameNames lists both. The price of the future on the second one is given: with
// 161600 the strike at the money is another one, and with 125600 the same.
func sameNames(second string) benchOption {
	return with(func(b *bench) {
		s := b.server
		s.chains = map[market.Ref]simChain{}
		add := func(ref market.Ref, typ, lot, price string) {
			s.list[ref] = market.NewInstrument(market.Row{Symbol: ref.Symbol, Exchange: ref.Exchange, Type: typ, LotSize: dec(lot), TickSize: dec("0.5")})
			s.setPrice(ref, dec(price))
		}
		for _, side := range []struct {
			name, future   market.Ref
			lot, at, price string
			expiries       []market.Date
		}{
			{goldM, futureM, "100", "125650", "1000", []market.Date{goldDay, goldNext}},
			{goldN, futureN, "10", second, "3000", []market.Date{goldEarly, goldDay}},
		} {
			chain := simChain{reference: side.future, expiries: side.expiries}
			add(side.future, "FUT", side.lot, side.at)
			for _, expiry := range side.expiries {
				for strike := 120000; strike <= 165000; strike += 500 {
					for _, right := range []string{"CE", "PE"} {
						ref := goldOption(side.name.Exchange, expiry, strike, right)
						add(ref, right, side.lot, side.price)
						chain.legs = append(chain.legs, ref)
					}
				}
			}
			s.chains[side.name] = chain
		}
		add(silverName, "EQ", "1", "90")
	})
}

func (b *bench) openGold(name market.Ref, expiry market.Date) {
	b.t.Helper()
	b.send(Choose{Symbol: name.Symbol, Exchange: name.Exchange, Expiry: expiry})
	b.wait(2)
	if s := b.setup(); s.Name != name.Symbol || s.Exchange != name.Exchange || s.Expiry != expiry || s.Problem != "" {
		b.fail("the setup is %+v", s)
	}
}

// Nothing of one exchange stays when the other is opened under the same name.
func TestTheSameNameOnAnotherExchangeIsAnotherChain(t *testing.T) {
	b := newBench(t, sameNames("161600"))
	want := func(exchange, strike, future, lot, price string) {
		t.Helper()
		var at int
		_, _ = fmt.Sscan(strike, &at)
		b.wantPanels(goldOption(exchange, goldDay, at, "CE"), goldOption(exchange, goldDay, at, "PE"))
		s := b.snapshot()
		for _, p := range s.Setup.Panels {
			if !p.Quantity.Equal(dec(lot)) || !p.Price.Last.Equal(dec(price)) || p.Blocked != "" {
				b.fail("%s: the panel is %+v", exchange, p)
			}
		}
		if ref := s.Ladder.Reference.Ref; ref.Exchange != exchange || !s.Ladder.ReferencePrice.Last.Equal(dec(future)) {
			b.fail("%s: the reference is %v at %s", exchange, ref, s.Ladder.ReferencePrice.Last)
		}
		for _, sub := range b.server.subscribed {
			if strings.HasPrefix(sub.Symbol, "GOLD") && sub.Exchange != exchange {
				b.fail("%s: still subscribed to %s", exchange, sub.Name())
			}
		}
	}
	b.openGold(goldM, goldDay)
	want("MCX", "125500", "125650", "100", "1000")
	b.openGold(goldN, goldDay)
	want("NCO", "161500", "161600", "10", "3000")
	b.openGold(goldM, goldDay) // from what was read before
	want("MCX", "125500", "125650", "100", "1000")

	if b.send(NextExpiry{}); b.core.setup.loading {
		b.wait(1)
	}
	if s := b.setup(); s.Expiry != goldNext || s.Exchange != "MCX" {
		b.fail("the next expiry is %+v", s)
	}
	b.openGold(goldN, goldEarly)
	b.send(NextExpiry{})
	b.wait(1)
	if s := b.setup(); s.Expiry != goldDay || s.Exchange != "NCO" {
		b.fail("the next expiry is %+v", s)
	}
}

// An answer for the first exchange that comes after the second was chosen is
// ignored, whichever read it belongs to.
func TestALateChainOfTheOtherExchangeIsIgnored(t *testing.T) {
	for wait := 0.0; wait < 1.6; wait += 0.1 {
		b := newBench(t, sameNames("161600"))
		b.server.delay = func() time.Duration { return 250 * time.Millisecond }
		b.send(Choose{Symbol: "GOLD", Exchange: "MCX", Expiry: goldDay})
		b.wait(wait)
		b.server.delay = func() time.Duration { return 20 * time.Millisecond }
		b.send(Choose{Symbol: "GOLD", Exchange: "NCO", Expiry: goldDay})
		b.wait(3)
		b.wantPanels(goldOption("NCO", goldDay, 161500, "CE"), goldOption("NCO", goldDay, 161500, "PE"))
	}
}

func TestAStockWithTheNameOfACommodity(t *testing.T) {
	b := newBench(t, sameNames("161600"))
	b.send(Choose{Symbol: "SILVER", Exchange: "NSE"})
	b.wait(1)
	b.wantPanels(silverName)
	b.send(Choose{Symbol: "SILVER", Exchange: "MCX"})
	b.wait(1)
	if s := b.setup(); s.Problem == "" || s.Exchange != "NSE" {
		b.fail("the setup is %+v", s)
	}
}

// both opens a position in the same contract on both exchanges, with the same
// product: 100 on the first at 1000 and 10 on the second at 3000.
func (b *bench) both() (first, second market.Ref) {
	b.t.Helper()
	first, second = goldOption("MCX", goldDay, 125500, "CE"), goldOption("NCO", goldDay, 125500, "CE")
	b.openGold(goldM, goldDay)
	b.turnOn()
	b.press(first, trade.Buy)
	b.wait(3)
	b.openGold(goldN, goldDay)
	b.turnOn()
	b.press(second, trade.Buy)
	b.wait(3)
	b.wantHeld(first, 100)
	b.wantHeld(second, 10)
	return first, second
}

func TestPositionsInTheSameSymbolOnTwoExchanges(t *testing.T) {
	check := func(b *bench, first, second market.Ref) {
		b.t.Helper()
		if s := b.stop(first); s.State != StopWorking || !s.StopPrice.Equal(dec("990")) {
			b.fail("the stop on the first is %+v", s)
		}
		if s := b.stop(second); s.State != StopWorking || !s.StopPrice.Equal(dec("2990")) {
			b.fail("the stop on the second is %+v", s)
		}
	}
	for name, test := range map[string]struct {
		do             func(b *bench, first, second market.Ref)
		first, second  float64
		closes         int
		stillProtected bool
	}{
		"the price of the first reaches its stop":  {func(b *bench, first, _ market.Ref) { b.price(first, "980") }, 0, 10, 1, true},
		"the price of the second reaches its stop": {func(b *bench, _, second market.Ref) { b.price(second, "2980") }, 100, 0, 1, true},
		"x on the first":                    {func(b *bench, first, _ market.Ref) { b.close(first) }, 0, 10, 1, true},
		"x on the second":                   {func(b *bench, _, second market.Ref) { b.close(second) }, 100, 0, 1, true},
		"r on the first":                    {func(b *bench, first, _ market.Ref) { b.reverse(first) }, -100, 10, 2, false},
		"r on the second":                   {func(b *bench, _, second market.Ref) { b.reverse(second) }, 100, -10, 2, false},
		"F6":                                {func(b *bench, _, _ market.Ref) { b.send(CloseAll{PressedAt: b.now}) }, 0, 0, 2, false},
		"another program closes the first":  {func(b *bench, first, _ market.Ref) { b.server.elsewhere(first, -100) }, 0, 10, 0, true},
		"another program closes the second": {func(b *bench, _, second market.Ref) { b.server.elsewhere(second, -10) }, 100, 0, 0, true},
	} {
		for _, restart := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, restart %v", name, restart), func(t *testing.T) {
				b := newBench(t, sameNames("125600"))
				first, second := b.both()
				check(b, first, second)
				if restart {
					b.kill()
					b.wait(1)
					b.boot()
					b.wait(5)
					check(b, first, second)
				}
				if restart && strings.HasPrefix(name, "r ") {
					b.turnOn()
				}
				sent := len(b.server.requests)
				test.do(b, first, second)
				b.wait(8)
				b.wantHeld(first, test.first)
				b.wantHeld(second, test.second)
				if n := len(b.server.requests) - sent; n != test.closes {
					b.fail("%d orders were sent, want %d", n, test.closes)
				}
				if left := b.snapshot().Positions; test.stillProtected && (len(left) != 1 || left[0].Stop.State != StopWorking) {
					b.fail("what is left is %+v", left)
				}
			})
		}
	}
}

// The mode is switched while both are held, and back.
func TestPositionsOnTwoExchangesSurviveAChangeOfMode(t *testing.T) {
	b := newBench(t, sameNames("125600"))
	first, second := b.both()
	b.server.mode = trade.ModeSandbox
	b.wait(10)
	b.price(first, "980") // frozen
	b.wait(3)
	b.server.mode = trade.ModeLive
	b.price(first, "1000")
	b.wait(10)
	b.wantHeld(first, 100)
	b.wantHeld(second, 10)
	b.price(second, "2980")
	b.wait(8)
	b.wantHeld(first, 100)
	b.wantHeld(second, 0)
}

// The recent symbols keep the two apart.
func TestRecentSymbolsOnTwoExchanges(t *testing.T) {
	b := newBench(t, sameNames("161600"))
	b.openGold(goldM, goldNext)
	b.openGold(goldN, goldEarly)
	recent := b.snapshot().Search.Recent
	want := []store.Choice{
		{Ref: goldN, Options: true, Expiry: goldEarly, Product: market.ProductNRML},
		{Ref: goldM, Options: true, Expiry: goldNext, Product: market.ProductNRML},
	}
	if len(recent) < 2 || !slices.Equal(recent[:2], want) {
		b.fail("recent are %+v", recent)
	}
}

func TestSearchFindsBothExchanges(t *testing.T) {
	b := newBench(t, sameNames("161600"))
	b.send(Search{Text: "gold"})
	b.wait(1)
	var found []market.Ref
	for _, r := range b.snapshot().Search.Results {
		if r.Options {
			found = append(found, market.Ref{Exchange: r.Exchange, Symbol: r.Symbol})
		}
	}
	slices.SortFunc(found, func(a, b market.Ref) int { return strings.Compare(a.Name(), b.Name()) })
	if !slices.Equal(found, []market.Ref{goldM, goldN}) {
		b.fail("found are %v", found)
	}
}

// An order update that leaves the exchange out says less than what is known. It
// must not make an old order look new: an order with an unknown outcome would be
// taken for it.
func TestAnUpdateWithoutAnExchangeDoesNotHideAnOldOrder(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	b.server.tradedElsewhere(call, trade.Buy, 65)
	b.server.tradedElsewhere(call, trade.Sell, 65)
	b.wait(40) // the order book was read
	old := b.server.account().orders[0].Order
	old.Exchange = ""
	b.step(func() { b.core.update(stream.OrderUpdate{Order: old, Mode: trade.ModeLive, ReceivedAt: b.now}) })
	b.server.next = []fate{{unknown: true, notPlaced: true}}
	b.buy()
	b.wait(10)
	for _, o := range b.snapshot().Orders {
		if o.State == OrderFilled {
			b.fail("the order of another program was taken for ours: %+v", o)
		}
	}
	b.wantHeld(call, 0)
}

// The other exchange could not be opened, so the first is still there. The
// trader who asked for the other one must not trade it by accident.
func TestAFailedOpenDoesNotLeaveTheOldExchangeUnderTheKeys(t *testing.T) {
	b := newBench(t, sameNames("161600"))
	b.openGold(goldM, goldDay)
	b.turnOn()
	b.server.down = true
	b.send(Choose{Symbol: "GOLD", Exchange: "NCO"})
	b.wait(1)
	b.server.down = false
	b.wait(3)
	b.press(goldOption("MCX", goldDay, 125500, "CE"), trade.Buy)
	b.wait(3)
	b.wantSent()
	b.openGold(goldN, goldDay)
	b.turnOn()
	b.press(goldOption("NCO", goldDay, 161500, "CE"), trade.Buy)
	b.wait(3)
	b.wantSent("entry BUY 10")
}

// For some exchanges the server lists the dates of the futures among those of
// the options. Such a date has no chain, and the next one is used.
func TestADateWithoutOptionsIsSkipped(t *testing.T) {
	early, late := goldEarly.AddDays(7), goldDay.AddDays(7)
	b := newBench(t, sameNames("161600"), with(func(b *bench) {
		chain := b.server.chains[goldN]
		chain.expiries = []market.Date{early.AddDays(-1), goldEarly.AddDays(14), goldDay, late}
		b.server.chains[goldN] = chain
	}))
	b.send(Choose{Symbol: "GOLD", Exchange: "NCO"})
	b.wait(2)
	if s := b.setup(); s.Expiry != goldDay || s.Exchange != "NCO" || s.Problem != "" {
		b.fail("the setup is %+v", s)
	}
	b.wantMessage("no options on GOLD")
	b.send(NextExpiry{}) // the last date has none either, so this is the only one
	b.wait(2)
	if s := b.setup(); s.Expiry != goldDay || s.Problem != "" || s.Loading {
		b.fail("the setup is %+v", s)
	}
}

// The chart has the candles of the exchange on screen, also when those of the other
// one arrive later.
func TestChartOfTheSameSymbolOnTheOtherExchange(t *testing.T) {
	b := charted(t, sameNames("125600"))
	first, second := goldOption("MCX", goldDay, 125500, "CE"), goldOption("NCO", goldDay, 125500, "CE")
	b.openGold(goldM, goldDay)
	b.openGold(goldN, goldDay)
	b.server.delay = func() time.Duration {
		if b.setup().Exchange == first.Exchange {
			return time.Second // the candles of the first come when the second is open
		}
		return 20 * time.Millisecond
	}
	b.send(Choose{Symbol: "GOLD", Exchange: "MCX", Expiry: goldDay}) // both chains are known now
	b.wait(0.2)
	b.send(Choose{Symbol: "GOLD", Exchange: "NCO", Expiry: goldDay})
	for range 40 {
		b.wait(0.1)
		ch := b.snapshot().Chart
		if ch == nil || ch.Instrument.Ref != second {
			continue
		}
		for _, candle := range ch.Series.Candles {
			if !candle.Close.Equal(dec("3000")) {
				b.fail("the chart of %s has %s", ch.Instrument.Name(), candle.Close)
			}
		}
	}
	if ch := b.snapshot().Chart; ch.Instrument.Ref != second || len(ch.Series.Candles) == 0 {
		b.fail("the chart is %+v", ch)
	}
}

// The other exchange is opened while an entry on the first is still on its way.
func TestAnEntryInFlightStaysOnItsExchange(t *testing.T) {
	b := newBench(t, sameNames("125600"))
	first, second := goldOption("MCX", goldDay, 125500, "CE"), goldOption("NCO", goldDay, 125500, "CE")
	b.openGold(goldN, goldDay)
	b.openGold(goldM, goldDay)
	b.turnOn()
	b.server.next = []fate{{fillsAt: 3 * time.Second, reply: time.Second}}
	b.press(first, trade.Buy)
	b.openGold(goldN, goldDay)
	b.turnOn()
	b.press(second, trade.Buy)
	b.wait(6)
	b.wantSent("entry BUY 100", "entry BUY 10")
	b.wantHeld(first, 100)
	b.wantHeld(second, 10)
	if p, _ := b.snapshot().Position(b.key(first)); !p.Entry.Equal(dec("1000")) || !p.Stop.StopPrice.Equal(dec("990")) {
		b.fail("the first is %+v", p)
	}
	if p, _ := b.snapshot().Position(b.key(second)); !p.Entry.Equal(dec("3000")) || !p.Stop.StopPrice.Equal(dec("2990")) {
		b.fail("the second is %+v", p)
	}
}

// F7 cancels what is working on both exchanges.
func TestCancelAllReachesBothExchanges(t *testing.T) {
	b := newBench(t, sameNames("125600"))
	first, second := goldOption("MCX", goldDay, 125500, "CE"), goldOption("NCO", goldDay, 125500, "CE")
	b.server.next = []fate{{parts: []float64{}}, {parts: []float64{}}}
	b.openGold(goldM, goldDay)
	b.turnOn()
	b.press(first, trade.Buy)
	b.wait(1)
	b.openGold(goldN, goldDay)
	b.turnOn()
	b.press(second, trade.Buy)
	b.wait(1)
	b.send(CancelAll{PressedAt: b.now})
	b.wait(5)
	for _, o := range b.server.account().orders {
		if o.Status != trade.OrderCancelled {
			t.Errorf("%s is %v", o.Name(), o.Status)
		}
	}
	b.wantSent("entry BUY 100", "entry BUY 10")
	b.wantHeld(first, 0)
	b.wantHeld(second, 0)
}

// Whatever is said about one of two contracts with the same symbol says which.
func TestTextsNameTheExchangeOfASymbolThatIsOnTwo(t *testing.T) {
	b := newBench(t, sameNames("125600"))
	first, second := b.both()
	from := len(b.core.messages)
	b.close(first)
	b.wait(5)
	b.server.fates = func(string) fate { return fate{reject: true, reason: "no margin"} }
	b.press(second, trade.Buy)
	b.wait(3)
	b.price(second, "2980")
	b.wait(8)
	for _, m := range b.core.messages[from:] {
		if strings.Contains(m.Text, second.Symbol) && !strings.Contains(m.Text, "MCX") && !strings.Contains(m.Text, "NCO") {
			t.Errorf("the message %q does not name the exchange", m.Text)
		}
	}
	alarms := b.snapshot().Alarms
	if len(alarms) == 0 {
		b.fail("there is no alarm")
	}
	for _, a := range alarms {
		if !strings.Contains(a.Text, "NCO") {
			t.Errorf("the alarm %q does not name the exchange", a.Text)
		}
	}

	b = newBench(t, sameNames("125600"))
	b.both()
	b.send(Quit{})
	b.wait(1)
	if len(b.core.questions) != 2 {
		b.fail("the questions are %+v", b.core.questions)
	}
	for _, q := range b.core.questions {
		if !strings.Contains(q.Title+q.Text, q.Key.Exchange) {
			t.Errorf("the question %q does not name the exchange", q.Title)
		}
	}
}
