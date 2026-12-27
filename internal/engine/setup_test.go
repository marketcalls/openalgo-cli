package engine

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

func (b *bench) setup() Setup { return b.snapshot().Setup }

func (b *bench) wantPanels(want ...market.Ref) {
	b.t.Helper()
	var got []market.Ref
	for _, p := range b.setup().Panels {
		got = append(got, p.Instrument.Ref)
	}
	if !slices.Equal(got, want) {
		b.fail("on screen are %v, want %v", got, want)
	}
}

func TestAnUnderlyingOpensItsNearestOptionsAtTheMoney(t *testing.T) {
	b := newBench(t)
	s := b.setup()
	if s.Kind != SetupOptions || s.Name != "NIFTY" || s.Exchange != "NFO" || s.Expiry != expiry || s.Product != market.ProductNRML || s.Lots != 1 {
		b.fail("the setup is %+v", s)
	}
	b.wantPanels(call, put)
	for _, p := range s.Panels {
		if !p.Quantity.Equal(dec("65")) || p.Blocked != "" || !p.Price.Last.IsPositive() || len(p.Bids) == 0 {
			b.fail("the panel is %+v", p)
		}
		if !p.Instrument.FreezeQty.Equal(dec("1755")) {
			b.fail("the chain has no freeze quantity, and it was not read: %+v", p.Instrument)
		}
	}
	if b.calls["option chain"] != 1 {
		b.fail("the chain was read %d times", b.calls["option chain"])
	}
}

func TestAnExactSymbolOpensAsASingleInstrument(t *testing.T) {
	b := newBench(t)
	b.send(Choose{Symbol: " sbin ", Exchange: "nse"})
	if s := b.setup(); !s.Loading {
		b.fail("the setup is %+v", s)
	}
	b.wait(1)
	s := b.setup()
	if s.Kind != SetupSingle || s.Name != "SBIN" || s.Product != market.ProductMIS || s.Loading {
		b.fail("the setup is %+v", s)
	}
	b.wantPanels(stock)
	if b.snapshot().Ladder != nil {
		b.fail("a single instrument has a ladder")
	}
}

func TestASymbolThatDoesNotExistLeavesTheScreenAsItWas(t *testing.T) {
	b := newBench(t)
	for name, test := range map[string]struct {
		choose Choose
		down   bool
		want   string
	}{
		"unknown":   {Choose{Symbol: "NOSUCH", Exchange: "NFO"}, false, "NFO has no symbol NOSUCH, and no options on it"},
		"no answer": {Choose{Symbol: "SBIN", Exchange: "NSE"}, true, "the server does not answer"},
		"empty":     {Choose{Exchange: "NSE"}, false, "choose a symbol and its exchange"},
	} {
		b.server.down = test.down
		b.send(test.choose)
		b.wait(1)
		if s := b.setup(); s.Problem != test.want || s.Loading || s.Name != "NIFTY" {
			b.fail("%s: the setup is %+v", name, s)
		}
		b.server.down = false
	}
	b.wantPanels(call, put)
}

func TestOnlyTheNewestChoiceCounts(t *testing.T) {
	b := newBench(t)
	delay := 400 * time.Millisecond
	b.server.delay = func() time.Duration { delay -= 90 * time.Millisecond; return max(delay, 20*time.Millisecond) }
	b.send(Choose{Symbol: "SBIN", Exchange: "NSE"}) // its answer comes last
	b.send(Choose{Symbol: "BTCUSDFUT", Exchange: "CRYPTO"})
	b.wait(2)
	b.wantPanels(perp)
}

func TestExpiry(t *testing.T) {
	next := expiry.AddDays(7)
	b := newBench(t, withStart(Start{Symbol: "NIFTY", Exchange: "NFO", Expiry: next}))
	if s := b.setup(); s.Expiry != next {
		b.fail("the expiry is %v", s.Expiry)
	}
	number := b.setup().Number
	b.send(NextExpiry{})
	b.wait(1)
	b.send(NextExpiry{})
	b.wait(1)
	b.send(NextExpiry{})
	b.wait(1)
	if s := b.setup(); s.Expiry != expiry || s.Number == number {
		b.fail("the setup is %+v", s)
	}
	if n := b.calls["option chain"]; n != 2 {
		b.fail("two chains were read %d times", n)
	}
	b.send(Choose{Symbol: "NIFTY", Exchange: "NFO", Expiry: expiry.AddDays(3)})
	b.wait(1)
	b.wantMessage("there is no expiry")
	if s := b.setup(); s.Expiry != expiry {
		b.fail("the expiry is %v", s.Expiry)
	}
}

func TestExpiredOptionsAreNotOffered(t *testing.T) {
	b := newBench(t, with(func(b *bench) { b.now = b.now.AddDate(0, 0, 6) }))
	if s := b.setup(); s.Expiry != expiry.AddDays(7) {
		b.fail("the expiry is %v", s.Expiry)
	}
}

func TestStrikeFollowsTheMoneyUntilTheTraderMovesIt(t *testing.T) {
	b := newBench(t)
	b.price(nifty, "24610")
	b.wait(0.2)
	b.wantPanels(ref("NIFTY29DEC2624600CE"), ref("NIFTY29DEC2624600PE"))
	b.send(MoveStrike{Steps: 2})
	b.wait(0.1)
	b.wantPanels(ref("NIFTY29DEC2624700CE"), ref("NIFTY29DEC2624700PE"))
	b.price(nifty, "24410")
	b.wait(1)
	b.wantPanels(ref("NIFTY29DEC2624700CE"), ref("NIFTY29DEC2624700PE"))
	l := b.snapshot().Ladder
	if !l.FromMoneyKnown || l.FromMoney != 6 {
		b.fail("the strike is %d from the money (%v)", l.FromMoney, l.FromMoneyKnown)
	}
	b.send(MoveStrike{Steps: 100})
	b.send(MoveStrike{Steps: 1})
	b.wantMessage("no more strikes that way")
	b.send(Choose{Symbol: "SBIN", Exchange: "NSE"})
	b.wait(1)
	b.send(MoveStrike{Steps: 1})
	b.wantMessage("no strikes to choose from")
}

// The server names the instrument that decides what is at the money. It need not have
// the name or the exchange of the options.
func TestReferenceThatIsNotNamedLikeItsOptions(t *testing.T) {
	index := market.Ref{Exchange: "BSE_INDEX", Symbol: "SNSX50"}
	b := newBench(t, with(func(b *bench) {
		b.server.reference = index
		b.server.setPrice(index, dec("24310"))
	}))
	b.wantPanels(ref("NIFTY29DEC2624300CE"), ref("NIFTY29DEC2624300PE"))
	if l := b.snapshot().Ladder; l.Reference.Ref != index || !l.ReferencePrice.Last.Equal(dec("24310")) || !l.FromMoneyKnown {
		b.fail("the ladder is %+v", l)
	}
	b.price(index, "24410")
	b.wait(0.2)
	b.wantPanels(ref("NIFTY29DEC2624400CE"), ref("NIFTY29DEC2624400PE"))
}

func ref(symbol string) market.Ref { return market.Ref{Exchange: "NFO", Symbol: symbol} }

func TestLotsStayWithinTheLimit(t *testing.T) {
	b := newBench(t, with(func(b *bench) { b.cfg.MaxLots = 3 }))
	for _, step := range []struct{ by, want int }{{1, 2}, {5, 3}, {1, 3}, {-2, 1}, {-1, 1}} {
		b.send(ChangeLots{By: step.by})
		if s := b.setup(); s.Lots != step.want || !s.Panels[0].Quantity.Equal(dec("65").Mul(decimal.NewFromInt(int64(step.want)))) {
			b.fail("after %+d there are %d lots, want %d", step.by, s.Lots, step.want)
		}
	}
	b.wantMessage("lots stay at 3, the limit is 3")
}

func TestProductsOfTheExchange(t *testing.T) {
	b := newBench(t)
	number := b.setup().Number
	b.send(NextProduct{})
	if s := b.setup(); s.Product != market.ProductMIS || s.Number == number {
		b.fail("the setup is %+v", s)
	}
	b.send(Choose{Symbol: "SBIN", Exchange: "NSE"})
	b.wait(1)
	if s := b.setup(); s.Product != market.ProductMIS { // it exists there too
		b.fail("the product is %v", s.Product)
	}
	b.send(NextProduct{})
	if s := b.setup(); s.Product != market.ProductCNC {
		b.fail("the product is %v", s.Product)
	}
	b.send(Choose{Symbol: "NIFTY", Exchange: "NFO"})
	b.wait(1)
	if s := b.setup(); s.Product != market.ProductNRML { // CNC does not exist there
		b.fail("the product is %v", s.Product)
	}
}

// What was used last is there after a restart, also what the command line did
// not mention.
func TestTheLastSetupComesBack(t *testing.T) {
	b := newBench(t)
	b.send(Choose{Symbol: "SBIN", Exchange: "NSE"})
	b.wait(1)
	b.send(NextProduct{})
	b.send(ChangeLots{By: 4})
	b.send(SetProtection{Protection: protection("3", "", "1")})
	b.wait(1)
	b.kill()
	b.cfg.Start = Start{}
	b.boot()
	b.wait(2)
	b.wantPanels(stock)
	if s := b.setup(); s.Product != market.ProductCNC || s.Lots != 5 {
		b.fail("the setup is %+v", s)
	}
	if p := b.snapshot().Standard; p.Stop.String() != "3" || p.Target.IsSet() || p.Trail.String() != "1" {
		b.fail("the protection is %+v", p)
	}
	recent := b.snapshot().Search.Recent
	want := []store.Choice{
		{Ref: stock, Product: market.ProductCNC},
		{Ref: market.Ref{Exchange: "NFO", Symbol: "NIFTY"}, Options: true, Expiry: expiry, Product: market.ProductNRML},
	}
	if !slices.Equal(recent, want) {
		b.fail("recent are %+v, want %+v", recent, want)
	}
}

// What another terminal on this account opened meanwhile stays on the list.
func TestRecentSymbolsOfTwoTerminals(t *testing.T) {
	b := newBench(t)
	b.wait(1)
	other := store.Choice{Ref: perp, Product: market.ProductNRML}
	b.disk.settings.Recent = append([]store.Choice{other}, b.disk.settings.Recent...)
	b.send(Choose{Symbol: stock.Symbol, Exchange: stock.Exchange})
	b.wait(1)
	recent := b.disk.settings.Recent
	if len(recent) != 3 || recent[0].Ref != stock || recent[1] != other || b.disk.settings.Last.Ref != stock {
		b.fail("the saved list is %+v", recent)
	}
}

func TestNothingIsOpenAtTheFirstStart(t *testing.T) {
	b := newBench(t, withStart(Start{}))
	s := b.snapshot()
	if s.Setup.Kind != SetupNone || s.Activation.Blocked != "nothing is open, search for a symbol first" {
		b.fail("the setup is %+v, %+v", s.Setup, s.Activation)
	}
	b.send(TurnOn{Setup: s.Setup.Number})
	b.wait(1)
	b.wantOff(OffAtStart)
}

func TestWhyAContractCannotBeTraded(t *testing.T) {
	for name, test := range map[string]struct {
		choose Choose
		mode   trade.Mode
		want   string
	}{
		"an index":                  {Choose{Symbol: "NIFTY", Exchange: "NSE_INDEX"}, trade.ModeLive, "cannot be traded"},
		"no lot size":               {Choose{Symbol: "NOLOT", Exchange: "NSE"}, trade.ModeLive, "lot size"},
		"a fraction in the sandbox": {Choose{Symbol: "BTCUSDFUT", Exchange: "CRYPTO"}, trade.ModeSandbox, "sandbox"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t, withMode(test.mode))
			b.send(test.choose)
			b.wait(2)
			blocked := b.setup().Panels[0].Blocked
			if !strings.Contains(blocked, test.want) {
				b.fail("blocked because of %q, want something about %q", blocked, test.want)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Search
// ---------------------------------------------------------------------------

func TestSearchListsWhatMayBeChosenFirst(t *testing.T) {
	b := newBench(t)
	b.send(Search{Text: " nifty "})
	if s := b.snapshot().Search; !s.Busy || s.Text != "nifty" {
		b.fail("the search is %+v", s)
	}
	b.wait(1)
	s := b.snapshot().Search
	if s.Busy || len(s.Results) != 44 { // 42 contracts, the index, and the options as a whole
		b.fail("%d results, busy %v", len(s.Results), s.Busy)
	}
	options := 0
	for i, r := range s.Results {
		if i > 0 && r.Match > s.Results[i-1].Match {
			b.fail("the results are not in order: %+v", s.Results)
		}
		if r.Options {
			options++
			if r.Symbol != "NIFTY" || r.Exchange != "NFO" || r.Match != market.MatchExact {
				b.fail("the options are %+v", r)
			}
		}
	}
	if options != 1 {
		b.fail("the options on NIFTY are listed %d times", options)
	}
}

func TestOnlyTheNewestSearchCounts(t *testing.T) {
	b := newBench(t)
	b.server.delay = func() time.Duration { return 100 * time.Millisecond }
	b.send(Search{Text: "NIFTY"})
	b.server.delay = func() time.Duration { return 10 * time.Millisecond }
	b.send(Search{Text: "SBIN"})
	b.wait(1)
	if s := b.snapshot().Search; len(s.Results) != 1 || s.Results[0].Symbol != "SBIN" || s.Results[0].Match != market.MatchExact {
		b.fail("the search is %+v", s)
	}
	b.send(Search{Text: "  "})
	if s := b.snapshot().Search; s.Busy || len(s.Results) != 0 {
		b.fail("the search is %+v", s)
	}
	b.server.down = true
	b.send(Search{Text: "SBIN"})
	b.wait(1)
	if s := b.snapshot().Search; s.Problem == "" || s.Busy {
		b.fail("the search is %+v", s)
	}
}

// The server refuses a wrong key and an ended broker login with the same words. The
// trader must not be sent to look for a new key, or for another symbol.
func TestTheServerRefusesTheKey(t *testing.T) {
	b := newBench(t, with(func(b *bench) { b.server.refuses = true }))
	b.wait(3)
	s := b.snapshot()
	if !strings.Contains(s.Setup.Problem, "either the broker login has ended or the key is wrong") ||
		!strings.Contains(s.Setup.Advice, "Log in to the broker in OpenAlgo") || strings.Contains(s.Setup.Advice, "another symbol") {
		b.fail("the setup says %q and %q", s.Setup.Problem, s.Setup.Advice)
	}
	if s.Activation.Blocked != "broker logged out, or a wrong key" {
		b.fail("blocked by %q", s.Activation.Blocked)
	}
	b.send(Search{Text: "SBIN"})
	b.wait(1)
	if p := b.snapshot().Search.Problem; !strings.Contains(p, "either the broker login has ended") {
		b.fail("the search says %q", p)
	}
	for _, m := range b.core.messages {
		if strings.Contains(m.Text, "Invalid openalgo apikey") {
			b.fail("said %q", m.Text)
		}
	}
}

// The broker login ends while a position is open. The server does answer then.
func TestTheBrokerLoginEnds(t *testing.T) {
	b := newBench(t)
	b.open()
	b.server.refuses = true
	b.wait(15)
	b.wantOff(OffServerLost)
	b.wantAlarm(AlarmNoPrice)
	for _, a := range b.snapshot().Alarms {
		if a.Kind == AlarmNoPrice && !strings.Contains(a.Text, "either the broker login has ended or the key is wrong") {
			b.fail("the alarm says %q", a.Text)
		}
	}
}

func TestAdviceForWhatCannotBeOpened(t *testing.T) {
	for name, test := range map[string]struct {
		err             error
		problem, advice string
	}{
		"no such symbol": {fmt.Errorf("NFO has no symbol X"), "NFO has no symbol X", "Press / to open another symbol"},
		"no answer":      {unreachable(), "the server does not answer", "Look whether OpenAlgo runs"},
		"server error":   {&trade.ReadError{Failure: trade.FailureServer, Message: "OpenAlgo answered HTTP 500"}, "OpenAlgo answered HTTP 500", "Press / to try again"},
	} {
		if got := whyNot(test.err); got != test.problem {
			t.Errorf("%s: %q, want %q", name, got, test.problem)
		}
		if got := adviceFor(test.err); !strings.HasPrefix(got, test.advice) {
			t.Errorf("%s: %q, want %q", name, got, test.advice)
		}
	}
}

func TestAnotherSymbolTurnsScalpingOff(t *testing.T) {
	// The same lots of something else are another amount of money.
	nifty, sbin := Start{Symbol: "NIFTY", Exchange: "NFO"}, Start{Symbol: "SBIN", Exchange: "NSE"}
	bse := market.Ref{Exchange: "BSE", Symbol: "SBIN"}
	for name, test := range map[string]struct {
		from, to Start
		off      bool
	}{
		"options, then a share":        {nifty, sbin, true},
		"a share, then another":        {sbin, Start{Symbol: "NOLOT", Exchange: "NSE"}, true},
		"a share, then another market": {sbin, Start{Symbol: "SBIN", Exchange: "BSE"}, true},
		"a share, then a coin":         {sbin, Start{Symbol: "BTCINR", Exchange: "CRYPTO"}, true},
		"a share, then options":        {sbin, nifty, true},
		"the same options once more":   {nifty, nifty, false},
		"the same share once more":     {sbin, sbin, false},
		"a symbol that does not exist": {nifty, Start{Symbol: "NOSUCH", Exchange: "NSE"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t, withStart(test.from), with(func(b *bench) {
				b.server.list[bse] = market.NewInstrument(market.Row{Symbol: bse.Symbol, Exchange: bse.Exchange, Type: "EQ", LotSize: optional("1"), TickSize: optional("0.05")})
			}))
			b.wait(3)
			b.turnOn()
			b.send(Choose{Symbol: test.to.Symbol, Exchange: test.to.Exchange})
			b.wait(3)
			if test.off {
				b.wantOff(OffSymbolChanged)
				b.wantMessage("the arrow keys now trade " + test.to.Symbol + " on " + test.to.Exchange)
			} else if !b.snapshot().Activation.On {
				b.fail("scalping is off")
			}
			b.wantNothingBroken()
		})
	}
}

// newList is the list of contracts the server loads in the morning, with other details
// for the options.
func (s *simServer) newList(change func(*market.Instrument)) {
	for ref, in := range s.list {
		if in.Kind == market.KindOption {
			change(&in)
			s.list[ref] = in
		}
	}
}

func largerLots(in *market.Instrument) {
	in.LotSize, in.TickSize, in.FreezeQty = dec("75"), dec("0.1"), dec("1800")
}

func TestDetailsAreReadAgainFromTheNewList(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	number := b.setup().Number
	b.server.newList(largerLots)
	b.wait(660)
	if in := b.core.instrument(call); !in.LotSize.Equal(dec("75")) || !in.TickSize.Equal(dec("0.1")) || !in.FreezeQty.Equal(dec("1800")) {
		b.fail("the details are still %+v", in)
	}
	b.wantOff(OffLotChanged) // the trader agreed to another quantity
	b.wantMessage("a lot of NIFTY29DEC2624500CE is now 75, it was 65")
	b.send(PressEntry{Setup: number, Contract: call, Side: trade.Buy, ShownPrice: dec("100"), PressedAt: b.now})
	b.wait(1)
	b.wantSent()
	b.turnOn()
	b.buy()
	b.wait(3)
	b.wantSent("entry BUY 75")
}

func TestDetailsOfAPositionThatIsNotOnScreen(t *testing.T) {
	b := newBench(t)
	b.open()
	a := b.contract(call)
	b.send(Choose{Symbol: "SBIN", Exchange: "NSE"})
	b.wait(1)
	b.turnOn()
	b.server.newList(largerLots)
	b.wait(660)
	if !a.in.FreezeQty.Equal(dec("1800")) {
		b.fail("the details are still %+v", a.in)
	}
	b.wantMessage("a lot of NIFTY29DEC2624500CE is now 75, it was 65")
	if !a.held().Equal(dec("65")) || a.stop == nil || !a.stop.StopPrice.Equal(dec("90")) {
		b.fail("the position is %s with the stop %+v", a.held(), a.stop)
	}
	if !b.core.on {
		b.fail("scalping another symbol was turned off")
	}
}

func TestDetailsDoNotChangeUnderAnOrder(t *testing.T) {
	lot := func(b *bench, want string) {
		t.Helper()
		if in := b.core.instrument(call); !in.LotSize.Equal(dec(want)) || !b.contract(call).in.LotSize.Equal(dec(want)) {
			b.fail("a lot is %s here and %s in the position, want %s", in.LotSize, b.contract(call).in.LotSize, want)
		}
	}
	t.Run("one that was sent before", func(t *testing.T) {
		b := newBench(t)
		b.turnOn()
		b.wait(590)
		b.next(fate{fillsAt: 30 * time.Second})
		b.buy()
		b.server.newList(largerLots)
		b.wait(25)
		lot(b, "65")
		b.wait(30)
		lot(b, "75")
		b.wantHeld(call, 65)
	})
	t.Run("one that is sent while they are read", func(t *testing.T) {
		b := newBench(t)
		b.turnOn()
		b.wait(560)
		b.server.newList(largerLots)
		quick := b.server.delay
		b.server.delay = func() time.Duration { return 2 * time.Second } // there and back
		n := b.calls["instrument"]
		b.until("the details are read again", func() bool { return b.calls["instrument"] > n })
		b.server.delay = quick
		b.next(fate{fillsAt: 8 * time.Second})
		b.buy()
		b.wait(6)
		b.wantSent("entry BUY 65")
		lot(b, "65")
		b.wait(20)
		lot(b, "75")
	})
}

// While the server loads its list it can miss a contract, or a part of its details.
func TestKnownDetailsStayWhenTheyCannotBeRead(t *testing.T) {
	for name, change := range map[string]func(b *bench){
		"no answer":          func(b *bench) { b.server.down = true },
		"no such contract":   func(b *bench) { delete(b.server.list, call) },
		"no lot size":        func(b *bench) { b.server.newList(func(in *market.Instrument) { in.LotSize = decimal.Zero }) },
		"no tick size":       func(b *bench) { b.server.newList(func(in *market.Instrument) { in.TickSize = decimal.Zero }) },
		"no freeze quantity": func(b *bench) { b.server.newList(func(in *market.Instrument) { in.FreezeQty = decimal.Zero }) },
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.wait(590)
			was, n := b.core.instrument(call), b.calls["instrument"]
			change(b)
			b.wait(30)
			b.server.down = false
			if b.calls["instrument"] == n {
				b.fail("the details were not read again")
			}
			if in := b.core.instrument(call); !in.LotSize.Equal(was.LotSize) || !in.TickSize.Equal(was.TickSize) || !in.FreezeQty.Equal(was.FreezeQty) {
				b.fail("the details are %+v, want %+v", in, was)
			}
			b.wait(5)
			b.turnOn()
		})
	}
}
