package engine

import (
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

func (b *bench) position(key market.Key) Position {
	b.t.Helper()
	p, ok := b.snapshot().Position(key)
	if !ok {
		b.fail("there is no position %v", key)
	}
	return p
}

func TestProfitOfAPosition(t *testing.T) {
	b := newBench(t)
	b.open()
	b.price(call, "103")
	p := b.position(b.key(call))
	if !p.Entry.Equal(dec("100")) || p.Approximate || !p.Confirmed || !p.Quantity.Equal(dec("65")) || !p.Here.Equal(dec("65")) {
		b.fail("the position is %+v", p)
	}
	if !p.PnL.Points.Decimal.Equal(dec("3")) || !p.PnL.Money.Decimal.Equal(dec("195")) || p.PnL.Currency != "INR" {
		b.fail("the profit is %+v", p.PnL)
	}
	b.close(call)
	b.wait(4)
	b.sell()
	b.wait(3)
	b.price(call, "105")
	if p := b.position(b.key(call)).PnL; !p.Points.Decimal.Equal(dec("-2")) || !p.Money.Decimal.Equal(dec("-130")) {
		b.fail("the profit of the short position is %+v", p)
	}
}

// Without a multiplier the money cannot be worked out, only the points.
func TestProfitWithoutAMultiplierIsInPoints(t *testing.T) {
	b := newBench(t, withStart(Start{Symbol: perp.Symbol, Exchange: perp.Exchange}))
	b.turnOn()
	b.press(perp, trade.Buy)
	b.wait(4)
	b.price(perp, "60100")
	if p := b.position(b.key(perp)); !p.PnL.Points.Decimal.Equal(dec("100")) || p.PnL.Money.Valid {
		b.fail("the profit is %+v of %+v", p.PnL, p.Instrument)
	}
}

func TestPositionsOpenedHereComeFirst(t *testing.T) {
	b := newBench(t)
	b.server.elsewhere(put, 65)
	b.wait(3)
	b.open()
	b.press(put, trade.Buy) // the position there is not all ours
	b.wait(3)
	b.server.elsewhere(stock, 10)
	b.wait(3)
	s := b.snapshot()
	if len(s.Positions) != 3 {
		b.fail("there are %d positions", len(s.Positions))
	}
	for i, want := range []struct {
		symbol         string
		quantity, here string
	}{{put.Symbol, "130", "65"}, {call.Symbol, "65", "65"}, {stock.Symbol, "10", "0"}} {
		p := s.Positions[i]
		if p.Key.Symbol != want.symbol || !p.Quantity.Equal(dec(want.quantity)) || !p.Here.Equal(dec(want.here)) {
			b.fail("position %d is %+v, want %+v", i+1, p, want)
		}
	}
}

func TestTabGoesThroughThePositions(t *testing.T) {
	b := newBench(t)
	b.open()
	b.press(put, trade.Buy)
	b.wait(3)
	first := b.snapshot().Selected
	if first != b.key(put) {
		b.fail("%v is selected, want the last one traded", first)
	}
	b.send(NextPosition{})
	if s := b.snapshot().Selected; s != b.key(call) {
		b.fail("%v is selected", s)
	}
	b.send(NextPosition{})
	if s := b.snapshot().Selected; s != first {
		b.fail("%v is selected", s)
	}
	b.close(put)
	b.wait(4)
	if s := b.snapshot().Selected; s != b.key(call) {
		b.fail("%v is selected after the other is closed", s)
	}
}

func TestPositionThatIsNotReadIsNotConfirmed(t *testing.T) {
	b := newBench(t)
	b.open()
	b.server.badBook = true
	b.wait(3)
	if p := b.position(b.key(call)); p.Confirmed || !p.Quantity.Equal(dec("65")) {
		b.fail("the position is %+v", p)
	}
}

func TestProfitOfTheDayIsNeverAddedAcrossCurrencies(t *testing.T) {
	amount := func(s string) decimal.NullDecimal { return decimal.NewNullDecimal(dec(s)) }
	row := func(ref market.Ref, pnl decimal.NullDecimal) trade.Position {
		return trade.Position{Ref: ref, Product: market.ProductNRML, Quantity: decimal.NewNullDecimal(decimal.Zero), PnL: pnl}
	}
	for name, test := range map[string]struct {
		rows    []trade.Position
		want    []Money
		partial bool
	}{
		"none":             {nil, nil, false},
		"one currency":     {[]trade.Position{row(call, amount("10")), row(stock, amount("-4"))}, []Money{{"INR", dec("6")}}, false},
		"unknown currency": {[]trade.Position{row(call, amount("10")), row(perp, amount("5"))}, []Money{{"INR", dec("10")}}, true},
		"unknown amount":   {[]trade.Position{row(call, amount("10")), row(put, decimal.NullDecimal{})}, []Money{{"INR", dec("10")}}, true},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.core.addDay(test.rows)
			s := b.snapshot()
			if len(s.Day) != len(test.want) || s.DayPartial != test.partial {
				b.fail("the day is %+v (partial %v), want %+v", s.Day, s.DayPartial, test.want)
			}
			for i, m := range test.want {
				if s.Day[i].Currency != m.Currency || !s.Day[i].Amount.Equal(m.Amount) {
					b.fail("the day is %+v, want %+v", s.Day, test.want)
				}
			}
		})
	}
}

func TestLadderShowsTheStrikesAroundTheMoney(t *testing.T) {
	b := newBench(t)
	b.price(ref("NIFTY29DEC2624450CE"), "142.5")
	l := b.snapshot().Ladder
	if len(l.Rows) != ladderRows || l.Reference.Symbol != "NIFTY" || !l.ReferencePrice.Last.Equal(dec("24510")) || len(l.Expiries) != 2 || l.Right != market.Call {
		b.fail("the ladder is %+v", l)
	}
	middle := l.Rows[len(l.Rows)/2]
	if !middle.Strike.Equal(dec("24500")) || !middle.AtMoney || !middle.Selected {
		b.fail("the middle is %+v", middle)
	}
	if row := l.Rows[len(l.Rows)/2-1]; !row.Strike.Equal(dec("24450")) || row.AtMoney || row.Selected || !row.Call.Equal(dec("142.5")) {
		b.fail("the row below is %+v", row)
	}
}

func TestSnapshotNeverChanges(t *testing.T) {
	b := newBench(t)
	b.open()
	before := b.snapshot()
	price, orders, bid := before.Positions[0].Price.Last, len(before.Orders), before.Setup.Panels[0].Bids[0].Price
	b.price(call, "105")
	b.buy()
	b.wait(3)
	if !before.Positions[0].Price.Last.Equal(price) || len(before.Orders) != orders || !before.Setup.Panels[0].Bids[0].Price.Equal(bid) {
		b.fail("an old snapshot has changed")
	}
}

func TestOnlyTheLatestOrdersAndMessagesAreShown(t *testing.T) {
	b := newBench(t)
	b.turnOn()
	for range keptOrders + 5 {
		b.core.history = append(b.core.history, &order{key: b.key(call), phase: phaseEnded, final: OrderFilled, sentAt: b.now})
	}
	b.buy()
	b.wait(1)
	s := b.snapshot()
	if len(s.Orders) != keptOrders || s.Orders[keptOrders-1].Latency <= 0 || s.Orders[keptOrders-1].Latency > time.Second {
		b.fail("%d orders, the last is %+v", len(s.Orders), s.Orders[len(s.Orders)-1])
	}
	for range 500 {
		b.send(Report{Text: "too fast or held: 3 presses ignored"})
	}
	if n := len(b.snapshot().Messages); n > 200 {
		b.fail("%d messages are kept", n)
	}
}
