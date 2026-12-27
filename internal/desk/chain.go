package desk

import (
	"context"
	"slices"
	"strings"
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
	// expiryRest is how long an expiry must stay the same before it is read, when the trader
	// turns through several of them. The server finishes every read that has begun, and a
	// close can wait behind them.
	expiryRest = 500 * time.Millisecond
	// chainWideAgain is when more than chainNear are tried again after that has failed.
	chainWideAgain = 5 * time.Minute
	// searchMost is how many instruments the server sends for one search.
	searchMost = 500
	// strikesSoon is when a list of strikes that is empty, or lacks a contract that the
	// chain has, is read again.
	strikesSoon = time.Minute
)

// chainState is the option chain on screen.
type chainState struct {
	Chain
	wantedAt time.Time
	expiries map[market.Ref]*expiryList
	read     []ChainRow                  // of the last good answer; Rows can have more
	legs     map[market.Ref]trade.Greeks // every contract of read
	far      map[market.Ref]bool         // those of Rows that only the list has
	strikes  market.Strikes              // of Rows
	tried    bool                        // the first read of this expiry has ended, well or not
	names    map[chainKey]*strikeList

	asking int       // how many strikes on each side the newest request asks for
	rests  time.Time // no other number is read before
	wideAt time.Time // no more than chainNear are read before

	turned  time.Time // when the trader chose this expiry
	settles time.Time // it is not read before
}

func newChainState() chainState {
	return chainState{expiries: map[market.Ref]*expiryList{}, names: map[chainKey]*strikeList{}}
}

// chainKey is one expiry of the options of one underlying.
type chainKey struct {
	underlying market.Ref
	expiry     market.Date
}

// strikeList is every contract of an expiry that the server lists.
type strikeList struct {
	contracts []market.Instrument
	cut       bool // the server may have more
	lacks     bool // the chain has one that is not in it
	readAt    time.Time
	sentAt    time.Time
}

// list returns the one of the chain on screen, or nil.
func (s *chainState) list() *strikeList {
	return s.names[chainKey{s.Need.Underlying, s.Expiry}]
}

// strikes is how many to read on each side of the money in the end. It is never 0, which
// would ask the server for all of them.
func (n ChainNeed) strikes() int {
	if n.All {
		return chainWide
	}
	return min(max(n.Strikes, 1), chainWide)
}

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

// leg reports whether this is a contract of the chain on screen.
func (s *chainState) leg(ref market.Ref) bool {
	_, read := s.legs[ref]
	return read || s.far[ref]
}

// has reports whether the chain shows the price of this instrument.
func (s *chainState) has(ref market.Ref) bool { return s.leg(ref) || ref == s.Reference }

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
		if need.Underlying == last.Underlying && c.now.Sub(c.chain.turned) < expiryRest {
			c.chain.settles = c.now.Add(expiryRest)
		}
		c.chain.turned = c.now
	case need.strikes() != last.strikes(), need.All != last.All && need.strikes() != c.chain.Width:
		c.otherWidth()
		c.layRows()
	case need.All != last.All:
		c.layRows()
	}
}

// otherWidth reads another number of strikes, once the trader has stopped changing it. The
// server finishes a read that is given up here, and a close can wait behind it. So one that
// has left goes on, and the newest number is read after it: never two at the same time.
func (c *core) otherWidth() {
	c.chain.rests, c.chain.wideAt = c.now.Add(chainRest), time.Time{}
	j, asks := c.jobs.chain, c.asks()
	if j.trip != nil && (c.chain.asking == asks || j.trip.sent.Load() != 0) {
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
	c.drop(c.jobs.strikes)
	last := c.chain
	c.chain = chainState{Chain: Chain{Need: last.Need}, wantedAt: last.wantedAt, expiries: last.expiries, names: last.names, turned: last.turned, settles: last.settles}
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
	c.readStrikes()
	j, asks := c.jobs.chain, c.asks()
	switch {
	case c.chain.Expiry.IsZero(), !c.due(j):
		return
	case asks > chainNear && c.jobs.strikes.trip != nil && c.jobs.strikes.trip.sent.Load() == 0:
		return // the list comes first, since it costs the broker nothing
	case c.now.Before(c.chain.settles):
		return // the trader still turns through the expiries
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
		first := !c.chain.tried
		c.chain.tried = true
		narrow := asks > chainNear && (c.chain.Width <= chainNear || c.chain.Listed > 0)
		// When the broker refuses the quotes of a big chain, the server still answers with
		// success, and every price is 0. With prices on screen that is a read that failed.
		if err != nil || narrow && !priced(chain) && !c.chain.At.IsZero() && c.chain.Problem == "" {
			switch {
			case c.asks() != asks:
				j.again = true // the trader wants another number by now
			case narrow:
				// The figures at the money must not grow old because of those far away.
				c.chain.wideAt, j.light = c.now.Add(chainWideAgain), true
			}
			if first {
				c.layRows() // the strikes are of use without the rest
			}
			return false
		}
		if newest := c.asks(); newest != asks && newest == c.chain.Width {
			return false // the trader has gone back to what is on screen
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

// keepBack stops a big read that still waits for its turn, because an order goes first.
// readChain asks for it again when that is over.
func (c *core) keepBack() {
	if j := c.jobs.chain; j.trip != nil && j.trip.sent.Load() == 0 && c.chain.asking > chainNear {
		c.drop(j)
	}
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

// priced reports whether a reply has a price at all.
func priced(got trade.GreekChain) bool {
	return slices.ContainsFunc(got.Rows, func(row trade.ChainRow) bool {
		return row.Call != nil && row.Call.Last.IsPositive() || row.Put != nil && row.Put.Last.IsPositive()
	})
}

// gotChain takes in a reply. The strikes and contracts are good in every one.
func (c *core) gotChain(got trade.GreekChain, sent time.Time) {
	priced := priced(got)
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
	c.chain.read, c.chain.Underlying, c.chain.Reference = rows, got.Underlying, got.Reference
	if got.Reference.Symbol != "" {
		c.offer(got.Reference, Price{Last: got.ReferencePrice}, sent)
	}
	if !priced && len(rows) > 0 {
		c.chain.Problem = sentNoPrices
	}
	c.layRows()
}

// readStrikes reads which strikes the expiry has, when all of them are wanted. The server
// knows that without the broker.
func (c *core) readStrikes() {
	s, j := &c.chain, c.jobs.strikes
	if !s.Need.All || s.Expiry.IsZero() || !s.tried || !c.due(j) {
		return
	}
	if list := s.list(); list != nil {
		age := c.now.Sub(list.readAt)
		// One that was cut is not whole the next time either.
		soon := (len(list.contracts) == 0 || list.lacks && !list.cut) && age >= strikesSoon
		if !soon && age < expiriesEvery && !list.sentAt.Before(c.listedAt(s.Need.Underlying.Exchange)) {
			return
		}
	}
	// No other word: the server looks for a second one anywhere in the name.
	underlying, expiry := s.Need.Underlying, s.Expiry
	text := underlying.Symbol + expiry.Compact()
	var found []market.Instrument
	c.ask(j, func(ctx context.Context) (err error) {
		found, err = c.cfg.Gateway.Search(ctx, text, underlying.Exchange)
		return err
	}, func(sent time.Time, err error) bool {
		if err != nil {
			return false
		}
		list := &strikeList{cut: maybeCut(found, text), readAt: c.now, sentAt: sent}
		for _, in := range found {
			// It also finds futures, and names that only contain this one.
			if in.Kind == market.KindOption && in.Underlying == underlying.Symbol && in.Expiry == expiry && in.Exchange == underlying.Exchange && in.Strike.IsPositive() {
				list.contracts = append(list.contracts, in)
			}
		}
		s.names[chainKey{underlying, expiry}] = list
		c.layRows()
		return true
	})
}

// maybeCut reports whether the server may have found more than it sent. It puts those that
// begin with the text first, so others after all of them say that these are complete. In a
// list without that order they say nothing.
func maybeCut(found []market.Instrument, text string) bool {
	if len(found) < searchMost {
		return false
	}
	begins := func(in market.Instrument) bool { return strings.HasPrefix(in.Symbol, text) }
	first := slices.IndexFunc(found, func(in market.Instrument) bool { return !begins(in) })
	return first <= 0 || slices.ContainsFunc(found[first:], begins)
}

// layRows puts together what is shown: the rows of the last read, and with all strikes also
// those that only the list has. It never changes the rows it made before, which snapshots
// hold.
func (c *core) layRows() {
	s := &c.chain
	s.Rows, s.far, s.Names, s.Listed, s.Incomplete = s.read, nil, Read{Busy: s.Names.Busy, Problem: s.Names.Problem}, 0, false
	if list := s.list(); s.Need.All && s.tried && list != nil {
		s.Names.At, s.Names.SentAt = list.readAt, list.sentAt
		c.addListed(list)
	}
	s.strikes = make(market.Strikes, len(s.Rows))
	for i, row := range s.Rows {
		s.strikes[i] = row.Strike
	}
	s.strikes = market.NewStrikes(s.strikes)
	c.subscribe() // forgets the prices of those that have gone
}

// addListed adds the contracts of the list to those of the last read.
func (c *core) addListed(list *strikeList) {
	s := &c.chain
	rows := map[string]*ChainRow{}
	at := func(strike decimal.Decimal) *ChainRow {
		key := strike.String()
		if rows[key] == nil {
			rows[key] = &ChainRow{Strike: strike}
		}
		return rows[key]
	}
	listed := make(map[market.Ref]bool, len(list.contracts))
	for _, in := range list.contracts {
		at(in.Strike)
		listed[in.Ref] = true
	}
	s.Listed, list.lacks = len(rows), false
	for ref := range s.legs {
		list.lacks = list.lacks || !listed[ref]
	}
	s.Incomplete = list.cut || list.lacks

	for _, row := range s.read {
		*at(row.Strike) = row
	}
	s.far = map[market.Ref]bool{}
	for _, in := range list.contracts {
		if _, read := s.legs[in.Ref]; read {
			continue
		}
		row := at(in.Strike)
		leg := &row.Call
		if in.Right == market.Put {
			leg = &row.Put
		}
		if *leg == nil {
			*leg, s.far[in.Ref] = &ChainLeg{Instrument: in, Far: true}, true
		}
	}
	s.Rows = make([]ChainRow, 0, len(rows))
	for _, row := range rows {
		s.Rows = append(s.Rows, *row)
	}
	slices.SortFunc(s.Rows, func(a, b ChainRow) int { return a.Strike.Cmp(b.Strike) })
}

// offer takes in the price that came with a chain, unless there is a newer one.
func (c *core) offer(ref market.Ref, from Price, sent time.Time) {
	p := c.prices[ref]
	if p == nil {
		p = &price{}
		c.prices[ref] = p
	}
	if from.OpenInterest.Valid && p.InterestAt.Before(sent) {
		p.OpenInterest, p.InterestAt = from.OpenInterest, sent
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
	if reference := c.prices[shown.Reference]; reference != nil {
		shown.AtTheMoney, _ = c.chain.strikes.AtTheMoney(reference.Last)
	}
	return &shown
}
