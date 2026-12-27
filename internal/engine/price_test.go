package engine

import (
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

func dec(text string) decimal.Decimal { return decimal.RequireFromString(text) }

// optional reads a decimal where "-" and "" mean not set.
func optional(text string) decimal.Decimal {
	if text == "-" || text == "" {
		return decimal.Zero
	}
	return dec(text)
}

func TestGateHoldsBackAJump(t *testing.T) {
	type step struct {
		after  time.Duration // since the step before
		price  string        // "" only lets time pass
		quote  bool          // the price is a REST quote
		accept string        // the accepted price after the step
		level  stream.Level
	}
	const quotes, book = stream.ModeQuote, stream.ModeDepth
	tests := []struct {
		name  string
		steps []step
	}{
		{"the first price is accepted", []step{{0, "100", false, "100", book}}},
		{"half away is not a jump", []step{{0, "100", false, "100", book}, {0, "50", false, "50", book}, {0, "75", false, "75", book}}},
		{"a jump is held", []step{{0, "100", false, "100", book}, {0, "49.9", false, "100", book}, {0, "101", false, "101", book}, {2 * time.Second, "", false, "101", book}}},
		{"the next price on the same side confirms it", []step{{0, "100", false, "100", book}, {0, "40", false, "100", book}, {0, "30", false, "30", book}}},
		{"a jump the other way does not confirm it", []step{{0, "100", false, "100", book}, {0, "40", false, "100", book}, {0, "200", false, "100", book}, {0, "210", false, "210", book}}},
		{"one second without a price near the old one confirms it", []step{{0, "100", false, "100", book}, {0, "40", false, "100", book}, {900 * time.Millisecond, "", false, "100", book}, {100 * time.Millisecond, "", false, "40", book}}},
		{"a quote within ten percent confirms it", []step{{0, "100", false, "100", book}, {0, "40", false, "100", book}, {0, "43", true, "43", book}}},
		{"a quote near the old price refutes it", []step{{0, "100", false, "100", book}, {0, "40", false, "100", book}, {0, "98", true, "98", book}, {2 * time.Second, "", false, "98", book}}},
		{"the same price at another level does not confirm it", []step{{0, "100", false, "100", quotes}, {0, "1", false, "100", quotes}, {0, "1", false, "100", book}, {0, "100", false, "100", quotes}, {2 * time.Second, "", false, "100", book}}},
		{"nor does it make it wait longer", []step{{0, "100", false, "100", book}, {0, "40", false, "100", quotes}, {900 * time.Millisecond, "40", false, "100", book}, {100 * time.Millisecond, "", false, "40", book}}},
		{"the next price at the same level still confirms it", []step{{0, "100", false, "100", quotes}, {0, "40", false, "100", quotes}, {0, "40", false, "100", book}, {0, "39", false, "39", quotes}}},
		{"zero and below are never prices", []step{{0, "100", false, "100", book}, {0, "0", false, "100", book}, {0, "-5", false, "100", book}, {2 * time.Second, "", false, "100", book}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
			var f field
			for i, s := range tt.steps {
				now = now.Add(s.after)
				switch {
				case s.price == "":
					f.expire(now)
				case s.quote:
					f.quoted(dec(s.price), now, now)
				default:
					f.streamed(dec(s.price), s.level, now)
				}
				if !f.value.Equal(dec(s.accept)) {
					t.Fatalf("step %d: accepted price is %s, want %s", i+1, f.value, s.accept)
				}
			}
		})
	}
}

func TestStopPriceComesFromTheRightSide(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	tick := stream.Tick{Last: dec("100"), Bid: dec("99"), Ask: dec("101"), ReceivedAt: now}
	tests := []struct {
		rule market.StopPrice
		long bool
		want string
	}{
		{market.StopOnLast, true, "100"},
		{market.StopPriceUnknown, false, "100"},
		{market.StopOnBook, true, "99"},
		{market.StopOnBook, false, "101"},
	}
	for _, tt := range tests {
		p := newPrices(now)
		p.stream(tick, now)
		got, _ := p.forStop(tt.rule, tt.long)
		if !got.Equal(dec(tt.want)) {
			t.Errorf("rule %v long %v: price %s, want %s", tt.rule, tt.long, got, tt.want)
		}
	}
}

// The last price on some feeds is a mark price, so a stop must not jump to it
// because one frame came without a bid.
func TestStopDoesNotSwitchBetweenBidAndLast(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	p := newPrices(now)
	p.stream(stream.Tick{Last: dec("100"), Bid: dec("90")}, now)
	onLast := func() bool { _, last := p.forStop(market.StopOnBook, true); return last }

	for range 4 {
		now = now.Add(time.Second)
		p.stream(stream.Tick{Last: dec("100")}, now)
		p.settle(now)
		if onLast() {
			t.Fatal("a frame without a bid switched the stop to the last price")
		}
	}
	for range 5 {
		now = now.Add(time.Second)
		p.stream(stream.Tick{Last: dec("100")}, now)
		p.settle(now)
	}
	if !onLast() {
		t.Fatal("no bid for a long time: the last price is all there is")
	}
	now = now.Add(time.Second)
	p.stream(stream.Tick{Last: dec("100"), Bid: dec("90")}, now)
	p.settle(now)
	if !onLast() {
		t.Fatal("one bid must not switch the stop back")
	}
	for i := range 6 {
		now = now.Add(time.Second)
		p.stream(stream.Tick{Last: dec("100"), Bid: dec("90").Add(decimal.NewFromInt(int64(i % 2)))}, now)
		p.settle(now)
	}
	if onLast() {
		t.Fatal("steady bids must bring the stop back to the bid")
	}
}

// A feed can repeat an old order book with a new time, so only a change or a
// REST quote proves that the bid is alive.
func TestARepeatedBidIsNotFresh(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	p := newPrices(now)
	p.stream(stream.Tick{Last: dec("100"), Bid: dec("99")}, now)
	start := now
	for range 6 {
		now = now.Add(time.Second)
		p.stream(stream.Tick{Last: dec("100"), Bid: dec("99")}, now)
	}
	if got := p.freshAt(market.StopOnBook, true); !got.Equal(start) {
		t.Errorf("the bid counts as fresh since %v, want %v", got, start)
	}
	if got := p.freshAt(market.StopOnLast, true); !got.Equal(now) {
		t.Errorf("the last price counts as fresh since %v, want %v", got, now)
	}
	p.quote(trade.Quote{Last: dec("100"), Bid: dec("99"), At: now}, now, now)
	if got := p.freshAt(market.StopOnBook, true); !got.Equal(now) {
		t.Errorf("after a quote the bid is fresh since %v, want %v", got, now)
	}
}

// The last order update is lost, and the one before it was about a part of the order. Its
// average is not that of the whole order: the trade book has that.
func TestAverageOfAPartOfAnOrder(t *testing.T) {
	for name, limit := range map[string]string{"an entry": "", "an entry and its close with a loss limit": "50000", "nobody says how much had filled": ""} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.send(ChangeLots{By: 1})
			b.send(SetProtection{Protection: protection("60", "", "")})
			if limit != "" {
				b.limited(limit)
			}
			trades := func(run func(), second string) {
				b.next(fate{parts: []float64{0.5, 0.5}, fillsAt: time.Second, noPush: true})
				run()
				b.wait(1.2) // half of it has filled
				o := b.server.account().orders[len(b.server.account().orders)-1]
				half := stream.OrderUpdate{Order: o.Order, Mode: o.mode, ReceivedAt: b.now}
				if strings.HasPrefix(name, "nobody") {
					half.Filled = decimal.NullDecimal{}
				}
				b.step(func() { b.core.update(half) })
				b.price(call, second)
				b.wait(4)
			}
			b.turnOn()
			trades(b.buy, "104") // 65 at 100 and 65 at 104
			b.wantHeld(call, 130)
			if p := b.position(b.key(call)); !p.Entry.Equal(dec("102")) || p.Approximate {
				b.fail("the entry price is %s, approximate %v", p.Entry, p.Approximate)
			}
			if limit == "" {
				return
			}
			trades(func() { b.close(call) }, "100") // 65 at 104 and 65 at 100
			b.wantHeld(call, 0)
			b.wantLost("0")
		})
	}
}
