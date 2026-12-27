package desk

import (
	"context"
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

const (
	noOptions = "there are no options here"
	// sentNoPrices is the Problem of a chain without a single price, as some brokers
	// send it when their prices cannot be read. Its age stays that of the last one
	// with prices.
	sentNoPrices = "the server sent no prices"
	// expiriesEvery is how often the list of expiries is read again.
	expiriesEvery = time.Hour
	// chainNear is how many strikes on each side of the money the first read of an expiry
	// asks for, so that these are there soon, and chainWide the most that is ever asked for.
	// The server quotes every contract of a chain at the broker, in a queue that the
	// position book and orders can share: a whole chain could hold up a close for minutes.
	chainNear = 10
	chainWide = 50
	// chainRest is how long the number of strikes must stay the same before it is read.
	chainRest = time.Second
	// chainWideAgain is when more than chainNear are tried again after that has failed.
	chainWideAgain = 5 * time.Minute
)

// chainState is the option chain on screen.
type chainState struct {
	Chain
	wantedAt time.Time
	legs     map[market.Ref]trade.Greeks // every contract of Rows
	expiries map[market.Ref]*expiryList

	asking int       // how many strikes on each side the newest request asks for
	rests  time.Time // no other number is read before
	wideAt time.Time // no more than chainNear are read before
}

func newChainState() chainState { return chainState{expiries: map[market.Ref]*expiryList{}} }

// strikes is how many to read on each side of the money in the end.
func (n ChainNeed) strikes() int { return min(max(n.Strikes, 1), chainWide) }

// asks is how many the next read asks for: at first, and while more of them cannot be read,
// only those near the money.
func (c *core) asks() int {
	strikes := c.chain.Need.strikes()
	if c.chain.Width == 0 || c.now.Before(c.chain.wideAt) {
		return min(chainNear, strikes)
	}
	return strikes
}

// expiryList is what is known about the options of one underlying.
type expiryList struct {
	dates  []market.Date
	readAt time.Time // of the last good answer
}

// has reports whether the chain shows the price of this instrument.
func (s *chainState) has(ref market.Ref) bool {
	_, leg := s.legs[ref]
	return leg || ref == s.Reference
}

// keepChain follows what is wanted.
func (c *core) keepChain() {
	need := c.needs.Chain
	if need == nil {
		if c.chain.Need != (ChainNeed{}) && c.now.Sub(c.chain.wantedAt) >= linger {
			c.showChain(ChainNeed{})
		}
		return
	}
	c.chain.wantedAt = c.now
	if *need != c.chain.Need {
		c.showChain(*need)
	}
	c.chooseExpiry()
}

// showChain changes to another chain. With only another number of strikes it is
// still the same one, and stays on screen until the answer is here.
func (c *core) showChain(need ChainNeed) {
	last := c.chain.Need
	c.chain.Need = need
	if need.Underlying != last.Underlying {
		c.drop(c.jobs.expiries)
	}
	switch {
	case need.Underlying != last.Underlying || need.Expiry != last.Expiry:
		c.clearChain()
	case need.strikes() != last.strikes():
		c.otherWidth()
	}
}

// otherWidth reads another number of strikes, once the trader has stopped changing it.
func (c *core) otherWidth() {
	c.chain.rests, c.chain.wideAt = c.now.Add(chainRest), time.Time{}
	j, asks := c.jobs.chain, c.asks()
	if j.trip != nil && c.chain.asking == asks {
		return
	}
	c.drop(j) // the next one is due now
	if asks == c.chain.Width {
		j.next = j.sent.Add(ChainEvery) // this number is on screen already
	}
}

// clearChain begins anew for another expiry. What is on its way is about the last one.
func (c *core) clearChain() {
	c.drop(c.jobs.chain)
	c.chain.Chain = Chain{Need: c.chain.Need}
	c.chain.legs, c.chain.rests, c.chain.wideAt = nil, time.Time{}, time.Time{}
	c.subscribe() // forgets the prices of its contracts
}

// chooseExpiry shows the wanted expiry, or the nearest when there is none or it has
// passed.
func (c *core) chooseExpiry() {
	list := c.chain.expiries[c.chain.Need.Underlying]
	if list == nil || list.readAt.IsZero() {
		return
	}
	today := market.DateOf(c.now, market.Lookup(c.chain.Need.Underlying.Exchange).Location)
	ahead := list.dates
	for len(ahead) > 0 && ahead[0].Before(today) {
		ahead = ahead[1:]
	}
	var expiry market.Date
	switch {
	case slices.Contains(ahead, c.chain.Need.Expiry):
		expiry = c.chain.Need.Expiry
	case len(ahead) > 0:
		expiry = ahead[0]
	}
	if expiry != c.chain.Expiry {
		c.clearChain()
	}
	c.chain.Expiry, c.chain.Expiries = expiry, ahead
	if expiry.IsZero() {
		c.chain.Problem = noOptions
	}
}

func (c *core) readChain() {
	if c.needs.Chain == nil {
		return
	}
	need := c.chain.Need
	list := c.chain.expiries[need.Underlying]
	if (list == nil || c.now.Sub(list.readAt) >= expiriesEvery) && c.due(c.jobs.expiries) {
		c.readExpiries(need.Underlying)
	}
	j, asks := c.jobs.chain, c.asks()
	switch {
	case c.chain.Expiry.IsZero(), !c.due(j):
		return
	case c.chain.Width != 0 && c.now.Before(c.chain.rests):
		return // the trader still changes the number
	case asks > chainNear && c.needs.Closely:
		return // an order goes first; what was read stays, with its age
	}
	c.chain.asking = asks
	request := trade.ChainRequest{Underlying: need.Underlying.Symbol, Exchange: need.Underlying.Exchange, Expiry: c.chain.Expiry, Strikes: asks}
	var chain trade.GreekChain
	c.ask(j, func(ctx context.Context) (err error) {
		chain, err = c.cfg.Records.GreekChain(ctx, request)
		return err
	}, func(sent time.Time, err error) bool {
		if err != nil {
			if asks > chainNear && c.chain.Width <= chainNear {
				// The figures at the money must not grow old because of those far away.
				c.chain.wideAt, j.light = c.now.Add(chainWideAgain), true
			}
			return false
		}
		c.gotChain(chain, sent)
		c.chain.Width = asks
		if len(chain.Rows) == 0 {
			c.chain.Width = 0
		}
		j.again = c.chain.Width != 0 && c.asks() != asks // the rest does not wait for the next round
		return true
	})
}

func (c *core) readExpiries(underlying market.Ref) {
	var dates []market.Date
	c.ask(c.jobs.expiries, func(ctx context.Context) (err error) {
		dates, err = c.cfg.Gateway.Expiries(ctx, underlying, market.KindOption)
		if trade.FailureOf(err) == trade.FailureNotFound {
			return nil
		}
		return err
	}, func(_ time.Time, err error) bool {
		if err != nil {
			if c.chain.At.IsZero() {
				c.chain.Problem = problemOf(err)
			}
			return false
		}
		if c.chain.At.IsZero() {
			c.chain.Problem = ""
		}
		c.chain.expiries[underlying] = &expiryList{dates: dates, readAt: c.now}
		if len(dates) == 0 {
			c.library.withoutOptions(underlying)
		}
		c.chooseExpiry()
		return true
	})
}

// gotChain takes in a reply. The strikes and contracts are good in every one.
func (c *core) gotChain(got trade.GreekChain, sent time.Time) {
	priced := slices.ContainsFunc(got.Rows, func(row trade.ChainRow) bool {
		return row.Call != nil && row.Call.Last.IsPositive() || row.Put != nil && row.Put.Last.IsPositive()
	})
	last := c.chain.legs
	c.chain.legs = map[market.Ref]trade.Greeks{}
	leg := func(in *trade.ChainLeg) *ChainLeg {
		if in == nil {
			return nil
		}
		ref := in.Instrument.Ref
		greeks := got.Greeks[ref]
		if priced {
			c.offer(ref, Price{Last: in.Last, Bid: in.Bid, Ask: in.Ask, Volume: greeks.Volume, OpenInterest: greeks.OpenInterest}, sent)
		} else {
			greeks = last[ref]
		}
		c.chain.legs[ref] = greeks
		return &ChainLeg{Instrument: in.Instrument, Greeks: greeks}
	}
	rows := make([]ChainRow, len(got.Rows))
	for i, row := range got.Rows {
		rows[i] = ChainRow{Strike: row.Strike, Call: leg(row.Call), Put: leg(row.Put)}
	}
	c.chain.Rows, c.chain.Underlying, c.chain.Reference = rows, got.Underlying, got.Reference
	if got.Reference.Symbol != "" {
		c.offer(got.Reference, Price{Last: got.ReferencePrice}, sent)
	}
	if !priced && len(rows) > 0 {
		c.chain.Problem = sentNoPrices
	}
	c.subscribe()
}

// offer takes in the price that came with a chain, unless there is a newer one.
func (c *core) offer(ref market.Ref, from Price, sent time.Time) {
	p := c.prices[ref]
	if p == nil {
		p = &price{}
		c.prices[ref] = p
	}
	if from.OpenInterest.Valid {
		p.OpenInterest = from.OpenInterest
	}
	if (from.Bid.IsPositive() || from.Ask.IsPositive()) && p.bookAt.Before(sent) {
		p.Bid, p.Ask, p.bookAt = from.Bid, from.Ask, sent
	}
	if !from.Last.IsPositive() || !p.At.Before(sent) {
		return
	}
	p.Last, p.Source, p.At = from.Last, SourceQuote, sent
	if from.Volume.Valid {
		p.Volume = from.Volume
	}
}

func (c *core) chainNow() *Chain {
	if c.needs.Chain == nil {
		return nil
	}
	shown := c.chain.Chain
	shown.Busy = shown.At.IsZero() && shown.Problem == "" && (c.jobs.expiries.trip != nil || c.jobs.chain.trip != nil)
	strikes := make([]decimal.Decimal, len(shown.Rows))
	for i, row := range shown.Rows {
		strikes[i] = row.Strike
	}
	if reference := c.prices[shown.Reference]; reference != nil {
		shown.AtTheMoney, _ = market.NewStrikes(strikes).AtTheMoney(reference.Last)
	}
	return &shown
}
