package engine

import (
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

const (
	// staleAfter is how long a price is good for.
	staleAfter = 5 * time.Second
	// noPriceAfter is when stops are reported as not working: the live price has
	// been stale for as long again, so REST quotes did not help either.
	noPriceAfter = 2 * staleAfter
	// bookGoneAfter is how long a side of the order book may be missing before a
	// stop falls back to the last price. REST quotes have been tried by then.
	bookGoneAfter = staleAfter + 2*time.Second
	// holdJumpFor is the longest time a price that jumped is held back.
	holdJumpFor = time.Second
)

// byREST stands for the level of a price from a REST quote.
const byREST stream.Level = "REST"

var two = decimal.NewFromInt(2)

// field is one price of an instrument, such as the bid. It holds back a price
// more than 50% from the last accepted one until something confirms it.
type field struct {
	value  decimal.Decimal // the last accepted price; zero before the first
	held   decimal.Decimal // a price that jumped, waiting to be confirmed
	heldAt time.Time
	heldBy stream.Level // the level it came at, or byREST

	at    time.Time // when a price was last accepted
	alive time.Time // when it last changed or was read by REST: a feed can repeat an old price
	asked time.Time // when the REST request for this price was sent, zero for one of the live connection
	since time.Time // since when prices have arrived without a pause

	fed   time.Time // when the live connection last delivered a price
	moved time.Time // when it last delivered a different one
}

// accept takes the price in. proven means it is known to be current.
func (f *field) accept(price decimal.Decimal, now time.Time, proven bool) {
	if f.at.IsZero() || now.Sub(f.at) > staleAfter {
		f.since = now
	}
	if proven || !price.Equal(f.value) {
		f.alive = now
	}
	f.value, f.held, f.at, f.asked = price, decimal.Zero, now, time.Time{}
}

// streamed takes a price from the live connection and reports whether it was
// accepted.
func (f *field) streamed(price decimal.Decimal, level stream.Level, now time.Time) bool {
	before := f.value
	accepted := f.offer(price, level, now)
	if accepted {
		f.fed = now
		if !price.Equal(before) {
			f.moved = now
		}
	}
	return accepted
}

// quoted takes a price from a REST quote, which can also confirm or refute one
// that is held back. The request for it was sent at asked.
func (f *field) quoted(price decimal.Decimal, asked, now time.Time) bool {
	if price.IsPositive() && f.held.IsPositive() && price.Sub(f.held).Abs().LessThanOrEqual(f.held.Shift(-1)) {
		f.value = f.held
	}
	if !f.offer(price, byREST, now) {
		return false
	}
	f.asked = asked
	return true
}

func (f *field) offer(price decimal.Decimal, level stream.Level, now time.Time) bool {
	if !price.IsPositive() {
		return false
	}
	jumped := f.value.IsPositive() && price.Sub(f.value).Abs().Mul(two).GreaterThan(f.value)
	again := f.held.IsPositive() && f.held.GreaterThan(f.value) == price.GreaterThan(f.value)
	switch {
	case jumped && !again:
		f.held, f.heldAt, f.heldBy = price, now, level
		return false
	case jumped && level != f.heldBy && level != byREST && f.heldBy != byREST:
		// Many servers send one price at both levels that are subscribed, so this can
		// be the same one, which proves nothing.
		return false
	}
	f.accept(price, now, level == byREST)
	return true
}

// expire accepts a price that has been held back long enough, and reports
// whether it did.
func (f *field) expire(now time.Time) bool {
	if f.held.IsZero() || now.Sub(f.heldAt) < holdJumpFor {
		return false
	}
	f.accept(f.held, now, false)
	return true
}

// prices is everything known about the price of one instrument.
type prices struct {
	last, bid, ask field
	bids, asks     []trade.Level
	source         PriceSource
	// from is when this program began to watch, or the end of a gap: from then on
	// a missing price counts as missing.
	from time.Time
	// noBid and noAsk are true while a stop has to use the last price because
	// that side of the book is not delivered.
	noBid, noAsk bool
}

func newPrices(now time.Time) *prices { return &prices{from: now} }

// stream takes in one frame and reports whether any price in it was accepted.
func (p *prices) stream(t stream.Tick, now time.Time) bool {
	if t.Bids != nil || t.Asks != nil {
		p.bids, p.asks = t.Bids, t.Asks
	}
	last := p.last.streamed(t.Last, t.Level, now)
	bid := p.bid.streamed(t.Bid, t.Level, now)
	ask := p.ask.streamed(t.Ask, t.Level, now)
	if last || bid || ask {
		p.source = PriceStream
	}
	return last || bid || ask
}

// quote takes in a REST quote that was asked for then, and reports whether any price in it
// was accepted.
func (p *prices) quote(q trade.Quote, asked, now time.Time) bool {
	last := p.last.quoted(q.Last, asked, now)
	bid := p.bid.quoted(q.Bid, asked, now)
	ask := p.ask.quoted(q.Ask, asked, now)
	if last || bid || ask {
		p.source = PriceQuote
	}
	return last || bid || ask
}

// holding reports whether a price that jumped waits to be confirmed, for which a
// quote is worth reading. The bid and ask count only where stops run on the book:
// those of a cheap option jump all the time.
func (p *prices) holding(onBook bool) bool {
	return p.last.held.IsPositive() || onBook && (p.bid.held.IsPositive() || p.ask.held.IsPositive())
}

// expire releases prices that were held back long enough.
func (p *prices) expire(now time.Time) bool {
	last, bid, ask := p.last.expire(now), p.bid.expire(now), p.ask.expire(now)
	return last || bid || ask
}

// settle decides whether a stop on the book has to use the last price. It takes
// a long absence to leave the book and a steady return to go back, so that the
// two never alternate from tick to tick.
func (p *prices) settle(now time.Time) {
	lastWorks := now.Sub(p.last.at) <= staleAfter
	for _, side := range []struct {
		f    *field
		gone *bool
	}{{&p.bid, &p.noBid}, {&p.ask, &p.noAsk}} {
		here := !side.f.at.IsZero() && now.Sub(side.f.at) <= staleAfter
		switch {
		case !*side.gone:
			*side.gone = !here && lastWorks && now.Sub(later(side.f.at, p.from)) > bookGoneAfter
		case here && now.Sub(side.f.since) >= staleAfter:
			*side.gone = false
		}
	}
}

// restart forgets how fresh everything is, after a time in which this program
// did not see what happened.
func (p *prices) restart(now time.Time) {
	p.from = now
	for _, f := range []*field{&p.last, &p.bid, &p.ask} {
		*f = field{value: f.value}
	}
}

// deciding returns the field that decides about a stop, and whether that is the
// last price only because the book is not delivered.
func (p *prices) deciding(rule market.StopPrice, long bool) (f *field, fallback bool) {
	switch {
	case rule != market.StopOnBook:
		return &p.last, false
	case long && !p.noBid:
		return &p.bid, false
	case !long && !p.noAsk:
		return &p.ask, false
	}
	return &p.last, true
}

// forStop returns the price that decides about a stop: the best bid or ask where
// the last price can be a mark price, and the last price everywhere else. It is
// zero when there has been none.
func (p *prices) forStop(rule market.StopPrice, long bool) (price decimal.Decimal, fallback bool) {
	f, fallback := p.deciding(rule, long)
	if f.at.IsZero() {
		return decimal.Zero, fallback
	}
	return f.value, fallback
}

// freshAt returns when the price that decides about a stop was last known to be
// current. An order book that only repeats itself proves nothing.
func (p *prices) freshAt(rule market.StopPrice, long bool) time.Time {
	f, _ := p.deciding(rule, long)
	if rule == market.StopOnBook {
		return f.alive
	}
	return f.at
}

// silentSince returns since when the live connection has not shown that the price
// that decides about a stop is current. Quotes are read once that is too long ago.
func (p *prices) silentSince(rule market.StopPrice, long bool) time.Time {
	f, _ := p.deciding(rule, long)
	if rule == market.StopOnBook {
		return later(f.moved, p.from)
	}
	return later(f.fed, p.from)
}

// fedAt returns when the live connection last delivered any price.
func (p *prices) fedAt() time.Time { return later(p.last.fed, later(p.bid.fed, p.ask.fed)) }

// at returns when any price last arrived.
func (p *prices) at() time.Time { return later(p.last.at, later(p.bid.at, p.ask.at)) }

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
