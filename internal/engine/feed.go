package engine

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

const (
	quoteEvery      = time.Second
	quoteSoon       = 200 * time.Millisecond
	quoteLimit      = 4 * time.Second
	depthOld        = 3 * time.Second // the live connection may just have nothing new to say
	depthEvery      = time.Second     // for all contracts together
	depthRetry      = 5 * time.Second
	depthAfter      = 10 * time.Second // how long quotes that could not be read come first
	depthLimit      = 4 * time.Second
	timingsEvery    = time.Hour
	timingsAgain    = 10 * time.Minute // while an exchange in use is closed all day
	timingsRetry    = 30 * time.Second
	timingsTries    = 5 // readings of a day without any hours until it counts as closed for now
	timingsLimit    = 15 * time.Second
	timingsBack     = 10 // days, which is more than the longest holidays
	subscribeEvery  = 250 * time.Millisecond
	forgetPriceless = time.Minute
)

// priceOf returns the prices of an instrument and starts to watch it when it was
// not watched yet.
func (c *core) priceOf(ref market.Ref) *prices {
	p := c.prices[ref]
	if p == nil {
		p = newPrices(c.now)
		c.prices[ref] = p
	}
	return p
}

// tick takes in one price frame. Every frame reaches the stops, before anything
// is thinned out for the screen.
func (c *core) tick(t stream.Tick) {
	p := c.prices[t.Ref]
	if p == nil {
		return // not wanted any more
	}
	at := t.ReceivedAt
	if at.IsZero() || at.After(c.now) {
		at = c.now
	}
	// A frame that waited here since before a sleep is not a current price. How old it
	// is shows on the wall clock, since the other one stands still during a sleep.
	// Whether it is from before the gap shows on the other one, since the wall clock
	// can be set back, and every price would then be from before.
	if age := c.now.Round(0).Sub(at.Round(0)); age > staleAfter || at.Before(p.from) {
		return
	}
	if p.stream(t, at) {
		c.priced(t.Ref)
	}
	c.chart.tick(t, p, at)
}

// priced checks everything that depends on the price of an instrument.
func (c *core) priced(ref market.Ref) {
	for _, a := range c.contracts {
		if a.ref() == ref {
			c.judge(a)
		}
	}
}

// watchPrices releases prices that were held back, and decides which prices to
// read by REST.
func (c *core) watchPrices() {
	for ref, p := range c.prices {
		if p.expire(c.now) {
			c.priced(ref)
		}
		p.settle(c.now)
	}
	c.readQuotes()
}

// marketOf returns whether an exchange is open now.
func (c *core) marketOf(exchange string) market.MarketState {
	return market.StateAt(c.sessions, exchange, c.now)
}

// stale reports whether there is no usable price for an instrument while its
// market is open, or may be.
func (c *core) stale(ref market.Ref) bool {
	p := c.prices[ref]
	if p == nil || p.at().IsZero() {
		return true
	}
	return c.marketOf(ref.Exchange) != market.MarketClosed && c.now.Sub(p.at()) > staleAfter
}

// quotable lists the instruments whose live price cannot be relied on now: those
// with a position or on screen that have gone stale, and any whose price jumped
// and has to be confirmed.
func (c *core) quotable() (refs []market.Ref, silent, held bool) {
	add := func(ref market.Ref, since time.Time) {
		quiet := c.marketOf(ref.Exchange) != market.MarketClosed && c.now.Sub(since) > staleAfter
		jumped := c.priceOf(ref).holding(c.onBook(ref))
		silent, held = silent || quiet, held || jumped
		if (quiet || jumped) && !slices.Contains(refs, ref) {
			refs = append(refs, ref)
		}
	}
	for _, a := range c.contracts {
		if a.mode != c.mode || !a.exposed() || a.here.IsZero() && a.stop == nil && len(a.orders) == 0 && a.key != c.selected {
			continue
		}
		rule := market.Lookup(a.key.Exchange).StopPrice
		add(a.ref(), c.priceOf(a.ref()).silentSince(rule, a.long()))
	}
	watched := c.setup.panels()
	if c.setup.kind == SetupOptions {
		watched = append(watched, c.setup.chain.reference)
	}
	for _, ref := range watched {
		if ref.Symbol != "" {
			p := c.priceOf(ref)
			since := later(p.fedAt(), p.from)
			if p.at().IsZero() {
				since = p.from.Add(time.Second - staleAfter) // the first price is worth asking for
			}
			add(ref, since)
		}
	}
	return refs, silent, held
}

// readQuotes reads the prices the live connection does not deliver once a second,
// and one that jumped at once, since a stop may wait for it.
func (c *core) readQuotes() {
	refs, silent, held := c.quotable()
	c.fromQuotes = silent
	every := quoteEvery
	if held {
		every = quoteSoon
	}
	if c.readingQuotes || len(refs) == 0 || c.now.Sub(c.quotesAt) < every {
		return
	}
	c.readingQuotes, c.quotesAt = true, c.now
	sent := c.now
	c.read("quotes", quoteLimit, func(ctx context.Context) func() {
		found, err := c.gw.Quotes(ctx, refs)
		return func() { c.gotQuotes(found, sent, err) }
	}, func() { c.gotQuotes(nil, sent, nil) })
}

func (c *core) gotQuotes(found map[market.Ref]trade.Quote, sent time.Time, err error) {
	c.readingQuotes = false
	c.logError("quotes not read", err)
	if err != nil || found == nil {
		c.quotesFailed = c.now
	}
	for ref, quote := range found {
		p := c.prices[ref]
		if p == nil || p.from.After(sent) || p.source == PriceStream && p.at().After(sent) && !p.holding(false) && !c.onBook(ref) {
			continue // the live price is newer
		}
		if p.quote(quote, sent, c.now) {
			c.priced(ref)
		}
	}
}

// readDepth asks for the order book of a contract on screen when the live connection has
// said nothing for a while about the bid or the ask. A limit is worked out from these, many
// connections send nothing while nothing changes, and quotes often leave them out. Stops
// can need the quotes, so after a failure those come first.
func (c *core) readDepth() {
	if c.watching() || !c.entryCap.IsSet() || c.feed.Status != stream.Connected || c.readingDepth || c.now.Before(c.depthAt) ||
		!c.quotesFailed.IsZero() && c.now.Sub(c.quotesFailed) < depthAfter {
		return
	}
	var next market.Ref
	for _, ref := range c.setup.panels() {
		if ref.Symbol == "" || c.marketOf(ref.Exchange) == market.MarketClosed {
			continue
		}
		p := c.priceOf(ref)
		if c.now.Sub(c.currentAt(ref, &p.bid)) <= depthOld && c.now.Sub(c.currentAt(ref, &p.ask)) <= depthOld {
			continue
		}
		if next.Symbol == "" || next == c.depthOf {
			next = ref // not the one that was asked for last, when there is another
		}
	}
	if next.Symbol == "" {
		return
	}
	c.readingDepth, c.depthOf, c.depthAt = true, next, c.now.Add(depthEvery)
	sent := c.now
	c.read("depth", depthLimit, func(ctx context.Context) func() {
		depth, err := c.gw.Depth(ctx, next)
		return func() { c.gotDepth(next, depth, sent, err) }
	}, func() { c.gotDepth(next, trade.Depth{}, sent, context.Canceled) })
}

// gotDepth takes in both sides of an order book, unless the live connection has named a
// price since. A side with nobody there changes nothing: the old price ends by its age.
func (c *core) gotDepth(ref market.Ref, depth trade.Depth, sent time.Time, err error) {
	c.readingDepth = false
	if err != nil {
		c.logError("order book not read", err)
		c.depthAt = c.now.Add(depthRetry)
		return
	}
	p := c.prices[ref]
	if p == nil || p.from.After(sent) {
		return
	}
	changed := false
	for _, side := range []struct {
		f      *field
		levels []trade.Level
	}{{&p.bid, depth.Bids}, {&p.ask, depth.Asks}} {
		if len(side.levels) > 0 && !c.currentAt(ref, side.f).After(sent) {
			changed = side.f.quoted(side.levels[0].Price, sent, c.now) || changed
		}
	}
	if changed {
		p.bids, p.asks = depth.Bids, depth.Asks
		c.dirty = true
		c.priced(ref)
	}
}

// onBook reports whether stops of an instrument run on the order book.
func (c *core) onBook(ref market.Ref) bool {
	return market.Lookup(ref.Exchange).StopPrice == market.StopOnBook
}

// subscribe tells the live connection what is wanted: the order book for what can
// be traded, since the quotes of many brokers have no bid and ask, and the last
// price for the ladder.
func (c *core) subscribe() {
	if c.now.Sub(c.subscribedAt) < subscribeEvery {
		return
	}
	c.subscribedAt = c.now
	wanted := map[market.Ref]stream.Level{}
	want := func(ref market.Ref, level stream.Level) {
		if ref.Symbol != "" && (wanted[ref] == "" || rank(level) > rank(wanted[ref])) {
			wanted[ref] = level
		}
	}
	for _, a := range c.contracts {
		if a.exposed() || a.exit != nil || len(a.orders) > 0 {
			want(a.ref(), stream.ModeDepth)
		}
	}
	for _, ref := range c.setup.panels() {
		want(ref, stream.ModeDepth)
	}
	if s := &c.setup; s.kind == SetupOptions {
		want(s.chain.reference, stream.ModeLTP)
		for _, strike := range s.chain.strikes.Around(s.strike, ladderRows) {
			row := s.chain.row(strike)
			want(legRef(row.Call), stream.ModeLTP)
			want(legRef(row.Put), stream.ModeLTP)
		}
	}
	for ref := range wanted {
		c.priceOf(ref)
	}
	for ref, p := range c.prices {
		if wanted[ref] == "" && c.now.Sub(later(p.at(), p.from)) > forgetPriceless {
			delete(c.prices, ref)
		}
	}

	list := make([]stream.Subscription, 0, len(wanted))
	for ref, level := range wanted {
		list = append(list, stream.Subscription{Ref: ref, Level: level})
	}
	slices.SortFunc(list, func(a, b stream.Subscription) int { return cmp.Compare(a.Name(), b.Name()) })
	if !slices.Equal(list, c.subscribed) {
		c.subscribed = list
		c.out.subscriptions = slices.Clone(list)
		c.out.subscribe = true
	}
}

func rank(level stream.Level) int {
	return slices.Index([]stream.Level{stream.ModeLTP, stream.ModeQuote, stream.ModeDepth}, level)
}

// readTimings reads when the exchanges in use are open: today, yesterday for a session
// that crosses midnight, and further back until each of them had a session. The server
// leaves out an exchange that is closed all day and one it has no hours for. The last
// day of trading tells them apart, also at the end of a long weekend.
func (c *core) readTimings() {
	inUse := c.exchangesInUse()
	if c.readingTimings || len(inUse) == 0 {
		return
	}
	// It can be another day at each of them. Without its hours of today an open exchange
	// would look closed.
	var first, last market.Date
	missing := false
	for _, exchange := range inUse {
		ex := market.Lookup(exchange)
		today := market.DateOf(c.now, ex.Location)
		if first.IsZero() || today.Before(first) {
			first = today
		}
		if !ex.ZoneKnown {
			today = today.AddDays(1) // where it is, the next day can have begun
		}
		if last.Before(today) {
			last = today
		}
		missing = missing || !slices.Contains(c.timingsOf, exchange) && c.marketOf(exchange) == market.MarketUnknown
	}
	if c.now.Before(c.timingsAt) && last == c.timingsFor && !missing {
		return
	}
	c.readingTimings, c.timingsOf = true, inUse
	at := c.now
	c.read("market hours", timingsLimit, func(ctx context.Context) func() {
		var sessions []market.Session
		unlisted := func(exchange string) bool { return market.StateAt(sessions, exchange, at) == market.MarketUnknown }
		allDay, nothing := false, true
		for day := last; ; day = day.AddDays(-1) {
			before, err := c.gw.Timings(ctx, day)
			if err != nil {
				if !day.Before(first) {
					sessions = nil // the hours of other days say nothing about this one
				}
				return func() { c.gotTimings(last, sessions, false, false, err) }
			}
			sessions = append(before, sessions...)
			nothing = nothing && (day.Before(first) || len(before) == 0)
			missing := slices.ContainsFunc(inUse, unlisted)
			allDay = allDay || missing && day == first
			if day.Before(first) && (!missing || !first.AddDays(-timingsBack).Before(day)) {
				return func() { c.gotTimings(last, sessions, allDay, nothing, nil) }
			}
		}
	}, func() { c.gotTimings(last, nil, false, false, context.Canceled) })
}

// exchangesInUse lists the exchanges of every position and of what is on screen.
func (c *core) exchangesInUse() []string {
	var names []string
	add := func(exchange string) {
		if exchange != "" && !slices.Contains(names, exchange) {
			names = append(names, exchange)
		}
	}
	for _, a := range c.contracts {
		add(a.key.Exchange)
	}
	add(c.setup.exchange)
	for _, ref := range c.setup.panels() {
		add(ref.Exchange)
	}
	if c.setup.kind == SetupOptions {
		add(c.setup.chain.reference.Exchange)
	}
	for _, mode := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		if c.limited(mode) {
			add(c.days[mode].clock) // its hours say when the limit counts from zero
		}
	}
	return names
}

// gotTimings takes in the hours of a day and those before it. closed says that an
// exchange in use has none on that day, and nothing that no exchange at all has.
func (c *core) gotTimings(date market.Date, sessions []market.Session, closed, nothing bool, err error) {
	c.readingTimings = false
	known := c.timingsFor == date
	c.timingsFor = date
	if !known {
		c.emptyTimings = 0
	}
	switch {
	case err != nil:
		c.logError("market hours not read", err)
		c.timingsAt = c.now.Add(timingsRetry)
		if len(sessions) == 0 && known {
			return // those read before are of the same day
		}
	case closed && nothing && c.emptyTimings < timingsTries-1:
		// The server lists nothing either when it fails to read its calendar. An open
		// market must not be taken for a closed one for long, since that silences the alarm.
		c.emptyTimings++
		c.timingsAt = c.now.Add(timingsRetry)
	case closed:
		c.timingsAt = c.now.Add(timingsAgain)
	default:
		c.timingsAt = c.now.Add(timingsEvery)
	}
	if err == nil {
		c.hoursFor, c.hoursOf = date, c.timingsOf
	}
	c.sessions = sessions
}
