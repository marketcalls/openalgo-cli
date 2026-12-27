package desk

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/chart"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

const (
	// maxHeld is how many held contracts are always subscribed, so that the profit of
	// all positions is live and not only that of the rows on screen.
	maxHeld = 100
	// depthEvery is for the totals of an order book whose levels are live.
	depthEvery = 10 * time.Second
	// chainSettle is how long the rows of a chain must stand still before those that are
	// new on screen are subscribed, and chainSettleMost how long that is put off at most
	// while they keep moving.
	chainSettle     = 250 * time.Millisecond
	chainSettleMost = time.Second
)

// tape is what is known about prices.
type tape struct {
	feed     Feed
	rejected map[market.Ref]string
	tickAt   time.Time // when any price last arrived
	works    bool      // the connection can be believed

	subs   seen[stream.Subscription]
	refs   map[market.Ref]bool // those with a subscription
	prices map[market.Ref]*price
	depths map[market.Ref]*depth

	// passing are the contracts of the chain that came on screen and are not subscribed
	// yet. passingAt is when the first of them came, and newestAt when the last one did.
	passing             map[market.Ref]bool
	passingAt, newestAt time.Time
}

// price is one instrument.
type price struct {
	Price             // Stale and Problem are worked out for each snapshot
	bookAt  time.Time // when Bid and Ask arrived
	since   time.Time // when it was subscribed; see unconfirmed
	dayAt   time.Time // when the prices of the day were asked for
	askedAt time.Time // when a quote was last asked for
	misses  int       // quotes in a row that had nothing for it
}

// heardAt is when the newest of what is shown arrived: the last price, or the bid and the
// ask of a contract that has none.
func (p *price) heardAt() time.Time {
	if p.Last.IsPositive() {
		return p.At
	}
	return p.bookAt
}

// depth is one order book.
type depth struct {
	Depth
	askedAt time.Time
}

func newTape() tape {
	return tape{
		subs: seen[stream.Subscription]{}, refs: map[market.Ref]bool{},
		prices: map[market.Ref]*price{}, depths: map[market.Ref]*depth{},
	}
}

// keepWatched subscribes what is on screen or held, and lets go of what has not
// been for a while.
func (c *core) keepWatched() {
	for topic := TopicOrders; topic <= TopicStrategies; topic <<= 1 {
		if c.needs.Topics.Has(topic) {
			c.topics.want(c.now, topic)
		}
	}
	c.topics.tidy(c.now)

	changed := c.subs.want(c.now, c.settled()...)
	want := func(ref market.Ref) {
		if ref.Symbol != "" {
			changed = c.subs.want(c.now, stream.Subscription{Ref: ref, Level: stream.ModeQuote}) || changed
		}
	}
	for _, ref := range c.heldRefs() {
		want(ref)
	}
	if c.needs.Chain != nil {
		want(c.chain.Reference)
	}
	if changed = c.subs.tidy(c.now) || changed; changed {
		c.subscribe()
	}
	c.works = c.feedWorks()
}

// settled returns what to subscribe for the needs of now. Contracts of the chain that are
// new on screen wait until the rows stand still: while the trader scrolls, most of them
// have gone again before their price could be here. Never one that the next key can trade,
// nor one with an alert, a chart, an order book or a position.
func (c *core) settled() []stream.Subscription {
	held := c.heldRefs()
	hurried := func(ref market.Ref) bool {
		return slices.Contains(c.needs.Details, ref) || slices.Contains(c.needs.Alerts, ref) || slices.Contains(c.needs.Depth, ref) ||
			slices.Contains(held, ref) || slices.ContainsFunc(c.needs.Charts, func(key ChartKey) bool { return key.Ref == ref })
	}
	var now, waiting []stream.Subscription
	for _, sub := range c.needs.Subscriptions() {
		if c.chain.leg(sub.Ref) && !c.refs[sub.Ref] && !hurried(sub.Ref) {
			waiting = append(waiting, sub)
		} else {
			now = append(now, sub)
		}
	}
	if len(c.passing) == 0 {
		c.passingAt = c.now
	}
	passing := make(map[market.Ref]bool, len(waiting))
	for _, sub := range waiting {
		if passing[sub.Ref] = true; !c.passing[sub.Ref] {
			c.newestAt = c.now
		}
	}
	c.passing = passing // those that have gone are forgotten
	if c.now.Sub(c.newestAt) < chainSettle && c.now.Sub(c.passingAt) < chainSettleMost {
		return now
	}
	c.passing = nil
	return append(now, waiting...)
}

// heldRefs returns the contracts of the open positions.
func (c *core) heldRefs() []market.Ref {
	var refs []market.Ref
	for _, h := range c.held {
		if h.open() && len(refs) < maxHeld {
			refs = append(refs, h.Ref)
		}
	}
	return refs
}

func (c *core) subscribe() {
	before := c.refs
	c.refs = map[market.Ref]bool{}
	books := map[market.Ref]bool{}
	for sub := range c.subs {
		c.refs[sub.Ref] = true
		if c.prices[sub.Ref] == nil {
			c.prices[sub.Ref] = &price{}
		}
		if !before[sub.Ref] {
			c.prices[sub.Ref].since = c.now
		}
		if sub.Level == stream.ModeDepth {
			books[sub.Ref] = true
			if c.depths[sub.Ref] == nil {
				c.depths[sub.Ref] = &depth{}
			}
		}
	}
	maps.DeleteFunc(c.prices, func(ref market.Ref, _ *price) bool { return !c.refs[ref] && !c.chain.has(ref) })
	maps.DeleteFunc(c.depths, func(ref market.Ref, _ *depth) bool { return !books[ref] })
	c.cfg.Feed.SetSubscriptions(slices.Collect(maps.Keys(c.subs)))
	c.dirty = true
}

// marketOf returns whether an exchange is open now.
func (c *core) marketOf(exchange string) market.MarketState {
	return market.StateAt(c.library.sessions, exchange, c.now)
}

// marketStates returns those of every exchange on screen that are known.
func (c *core) marketStates() map[string]market.MarketState {
	states := map[string]market.MarketState{}
	for ref := range c.prices {
		if _, there := states[ref.Exchange]; there {
			continue
		}
		if state := c.marketOf(ref.Exchange); state != market.MarketUnknown {
			states[ref.Exchange] = state
		}
	}
	return states
}

// feedWorks reports whether live prices can be believed to arrive. A connection
// that carries nothing at all while a market is open does not, whatever it says. One
// quiet instrument means nothing: it has not traded.
func (c *core) feedWorks() bool {
	if c.feed.Status != stream.Connected {
		return false
	}
	if c.now.Sub(latest(c.tickAt, c.feed.Since)) <= StaleAfter {
		return true
	}
	for ref := range c.refs {
		if c.marketOf(ref.Exchange) != market.MarketClosed {
			return false
		}
	}
	return true
}

// carried reports whether the price connection works and has this instrument.
func (c *core) carried(ref market.Ref) bool {
	_, rejected := c.rejected[ref]
	return c.works && c.refs[ref] && !rejected
}

// stale reports whether a price from this moment may be out of date.
func (c *core) stale(ref market.Ref, at time.Time) bool {
	return c.now.Sub(at) > StaleAfter && c.marketOf(ref.Exchange) != market.MarketClosed && !c.carried(ref)
}

// unconfirmed reports whether a price is from before its instrument was subscribed, and
// neither a tick nor a quote has said since that it still holds. The prices of a chain are
// kept while their rows are off the screen: one that comes back can be minutes old.
func (c *core) unconfirmed(ref market.Ref, p *price) bool {
	at := p.heardAt()
	return c.refs[ref] && at.Before(p.since) && c.now.Sub(at) > StaleAfter && c.marketOf(ref.Exchange) != market.MarketClosed
}

// old reports whether a price must not be shown or used as a live one.
func (c *core) old(ref market.Ref, p *price) bool {
	return c.stale(ref, p.heardAt()) || c.unconfirmed(ref, p)
}

// wantedNow reports whether an instrument is on screen or held at this moment, and does
// not only linger. keepWatched has run in the same step.
func (c *core) wantedNow(ref market.Ref) bool {
	return c.subs[stream.Subscription{Ref: ref, Level: stream.ModeQuote}].Equal(c.now) || c.subs[stream.Subscription{Ref: ref, Level: stream.ModeDepth}].Equal(c.now)
}

// tick takes in one frame of the price connection.
func (c *core) tick(t stream.Tick) {
	at := t.ReceivedAt.Round(0)
	if at.IsZero() || at.After(c.now) {
		at = c.now
	}
	c.tickAt = at
	p := c.prices[t.Ref]
	if p == nil || c.now.Sub(at) > StaleAfter {
		return // not wanted any more, or it waited here while the computer slept
	}
	if t.Bid.IsPositive() || t.Ask.IsPositive() {
		p.Bid, p.Ask, p.bookAt = t.Bid, t.Ask, at
	}
	if t.Volume.Valid {
		p.Volume = t.Volume
	}
	if d := c.depths[t.Ref]; d != nil && len(t.Bids)+len(t.Asks) > 0 {
		d.Bids, d.Asks, d.Source, d.At, d.Problem = t.Bids, t.Asks, SourceLive, at, ""
	}
	if t.Last.IsPositive() {
		p.Last, p.Source, p.At = t.Last, SourceLive, at
		c.widen(t.Ref, p)
		c.tellPrice(t.Ref, t.Last, at)
		c.chartTick(t, at)
	}
	c.dirty = true
}

// widen moves the high and the low of the day with a live price. They are read only every
// few minutes, and a trader who waits for a new high must not see an old one. One that
// is not known stays so.
func (c *core) widen(ref market.Ref, p *price) {
	if c.marketOf(ref.Exchange) == market.MarketClosed || p.dayAt.Before(c.openedAt(ref.Exchange)) {
		return // these are the prices of the session before
	}
	if p.High.IsPositive() {
		p.High = decimal.Max(p.High, p.Last)
	}
	if p.Low.IsPositive() {
		p.Low = decimal.Min(p.Low, p.Last)
	}
}

// openedAt returns when the last session of an exchange began, or zero when that is not
// known.
func (c *core) openedAt(exchange string) time.Time {
	return market.LastOpen(c.library.sessions, exchange, c.now)
}

func (c *core) tellPrice(ref market.Ref, last decimal.Decimal, at time.Time) {
	if c.cfg.OnPrice != nil {
		c.cfg.OnPrice(ref, last, at)
	}
}

// chartTick draws a live price into the charts of its instrument.
func (c *core) chartTick(t stream.Tick, at time.Time) {
	if c.marketOf(t.Exchange) == market.MarketClosed {
		return // it would start a candle that never existed
	}
	// The server's clock decides the candle, unless it is wrong.
	const clocksDiffer = 2 * time.Minute
	if off := t.ServerTime.Sub(at); !t.ServerTime.IsZero() && off.Abs() <= clocksDiffer {
		at = t.ServerTime
	}
	for key, g := range c.graphs {
		if key.Ref == t.Ref && g.builder != nil {
			g.builder.Tick(chart.Tick{At: at, Price: t.Last, DayVolume: t.Volume})
			g.moved = true
		}
	}
}

// pricesNow returns every price there is something to say about.
func (c *core) pricesNow() map[market.Ref]Price {
	out := make(map[market.Ref]Price, len(c.prices))
	for ref, p := range c.prices {
		shown := p.Price
		if p.At.Sub(p.bookAt) > StaleAfter {
			shown.Bid, shown.Ask = decimal.Zero, decimal.Zero // the last price moved on without them
		}
		shown.At = p.heardAt()
		shown.Stale = !shown.At.IsZero() && c.old(ref, p)
		shown.Problem = c.priceProblem(ref, p)
		if shown.Last.IsPositive() || shown.Bid.IsPositive() || shown.Ask.IsPositive() || shown.Close.IsPositive() || shown.Problem != "" {
			out[ref] = shown
		}
	}
	return out
}

// priceProblem is why there is no live price.
func (c *core) priceProblem(ref market.Ref, p *price) string {
	reason, rejected := c.rejected[ref]
	switch {
	case !c.refs[ref]:
		return "" // nobody asked for a live one
	case rejected:
		return "no live price: " + cmp.Or(reason, "the server cannot subscribe it")
	case c.feed.Status != stream.Connected && c.feed.Message != "":
		return "no live prices: " + c.feed.Message
	case !c.works:
		return "no live prices arrive"
	case !p.Last.IsPositive() && p.misses > 0:
		return "the server has no price for it"
	}
	return ""
}

func (c *core) depthNow() map[market.Ref]Depth {
	out := make(map[market.Ref]Depth, len(c.depths))
	for ref, d := range c.depths {
		shown := d.Depth
		shown.Stale = !d.At.IsZero() && c.stale(ref, d.At)
		out[ref] = shown
	}
	return out
}

// ---------------------------------------------------------------------------
// Quotes and depth by request
// ---------------------------------------------------------------------------

// quoteAfter is how long after the last quote of an instrument the next is due.
func (c *core) quoteAfter(ref market.Ref, p *price) time.Duration {
	quiet := QuietEvery
	if slices.Contains(c.needs.Details, ref) {
		quiet = QuietDetails
	}
	switch {
	case p.misses > 0:
		return min(QuotesEvery<<min(p.misses, 10), QuietEvery) // the server may never have one
	case c.marketOf(ref.Exchange) != market.MarketClosed && !c.carried(ref):
		return QuotesEvery
	case c.unconfirmed(ref, p) && p.dayAt.Before(p.since):
		return QuotesEvery // once there was a quote, asking on would tell nothing new
	case p.dayAt.IsZero(), p.dayAt.Before(c.openedAt(ref.Exchange)):
		return QuotesEvery // what is known of the day is about the one before
	case c.marketOf(ref.Exchange) != market.MarketClosed && c.now.Sub(p.At) >= quiet:
		return quiet
	}
	return FullQuotesEvery
}

// quotable returns the instruments to ask a quote for, the most important first:
// what a ticket is about, what is held, what an alert waits for, and then the one
// that has waited longest. What has left the screen is not asked for.
func (c *core) quotable() []market.Ref {
	held := c.heldRefs()
	rank := func(ref market.Ref) int {
		switch {
		case slices.Contains(c.needs.Details, ref):
			return 0
		case slices.Contains(held, ref):
			return 1
		case slices.Contains(c.needs.Alerts, ref):
			return 2
		}
		return 3
	}
	var due []market.Ref
	for ref := range c.refs {
		if p := c.prices[ref]; c.wantedNow(ref) && c.now.Sub(p.askedAt) >= c.quoteAfter(ref, p) {
			due = append(due, ref)
		}
	}
	slices.SortFunc(due, func(a, b market.Ref) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), c.prices[a].askedAt.Compare(c.prices[b].askedAt), compareRefs(a, b))
	})
	return due[:min(len(due), trade.MaxQuotes)]
}

func (c *core) readQuotes() {
	j := c.jobs.quotes
	if j.trip != nil {
		return
	}
	refs := c.quotable()
	if len(refs) == 0 {
		return
	}
	// One that was not asked for since it came on screen does not wait for the next round.
	if slices.ContainsFunc(refs, func(ref market.Ref) bool { return c.prices[ref].askedAt.Before(c.prices[ref].since) }) {
		j.next = latest(j.sent.Add(refreshGap), time.Time{})
	}
	if !c.due(j) {
		return
	}
	for _, ref := range refs {
		c.prices[ref].askedAt = c.now
	}
	var found map[market.Ref]trade.FullQuote
	c.ask(j, func(ctx context.Context) (err error) {
		found, err = c.cfg.Records.FullQuotes(ctx, refs)
		return err
	}, func(sent time.Time, err error) bool {
		if err != nil {
			return false
		}
		for _, ref := range refs {
			c.gotQuote(ref, found, sent)
		}
		return true
	})
}

func (c *core) gotQuote(ref market.Ref, found map[market.Ref]trade.FullQuote, sent time.Time) {
	p := c.prices[ref]
	if p == nil {
		return
	}
	q, there := found[ref]
	if !there {
		p.misses++
		return
	}
	at := c.now
	if sent.Before(p.since) {
		at = sent // it says nothing about the time since the row came back on screen
	}
	p.misses, p.dayAt = 0, sent
	p.Open, p.High, p.Low, p.Close = q.Open, q.High, q.Low, q.Close
	if q.OpenInterest.Valid && p.InterestAt.Before(sent) {
		p.OpenInterest, p.InterestAt = q.OpenInterest, sent
	}
	if (q.Bid.IsPositive() || q.Ask.IsPositive()) && p.bookAt.Before(sent) {
		p.Bid, p.Ask, p.bookAt = q.Bid, q.Ask, at
	}
	if !q.Last.IsPositive() || p.Source == SourceLive && p.At.After(sent) {
		c.widen(ref, p)
		return // the live price is newer
	}
	p.Last, p.Source, p.At = q.Last, SourceQuote, at
	if q.Volume.Valid {
		p.Volume = q.Volume
	}
	c.tellPrice(ref, q.Last, at)
}

// readDepth reads the order books that the price connection does not carry, and
// the totals of the others.
func (c *core) readDepth() {
	j := c.jobs.depth
	if !c.due(j) {
		return
	}
	for ref, d := range c.depths {
		every := QuotesEvery
		if d.Source == SourceLive && !c.stale(ref, d.At) || !d.At.IsZero() && c.marketOf(ref.Exchange) == market.MarketClosed {
			every = depthEvery
		}
		if c.now.Sub(d.askedAt) < every {
			continue
		}
		d.askedAt = c.now
		j.read = &d.Read
		var book trade.FullDepth
		c.ask(j, func(ctx context.Context) (err error) {
			book, err = c.cfg.Records.FullDepth(ctx, ref)
			return err
		}, func(sent time.Time, err error) bool {
			if err != nil {
				return false
			}
			d.TotalBids, d.TotalAsks = book.TotalBids, book.TotalAsks
			if d.Source != SourceLive || d.At.Before(sent) {
				d.Bids, d.Asks, d.Source = book.Bids, book.Asks, SourceQuote
			}
			return true
		})
		return
	}
}
