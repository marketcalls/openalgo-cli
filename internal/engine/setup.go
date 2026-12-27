package engine

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

const (
	// chainStrikes is how many strikes to read on each side of the money. The
	// chain is read once, so it has to be wide enough for the day.
	chainStrikes = 40
	// slowChainStrikes is for markets where the server reads every quote of the
	// chain one by one.
	slowChainStrikes = 10
	ladderRows       = 15
	maxResults       = 50
	maxRecent        = 9
	maxLookups       = 3 // instrument reads at the same time
	setupLimit       = 45 * time.Second
	lookUpLimit      = 10 * time.Second
	detailsEvery     = 10 * time.Minute
)

// setup is what is open on screen.
type setup struct {
	number    uint64
	signature string // everything a key press depends on; number changes with it

	kind     SetupKind
	name     string
	exchange string
	expiry   market.Date
	product  market.Product
	lots     int
	loading  bool
	problem  string
	advice   string // what to do about the problem
	load     uint64 // the newest request to open something; older answers are ignored

	single   market.Ref
	expiries []market.Date
	chain    *chain
	strike   decimal.Decimal
	moved    bool // the trader chose the strike, so it does not follow the money
	right    market.Right
}

// chain is one option chain, read once. The strike at the money is worked out
// from live prices afterwards.
type chain struct {
	reference market.Ref
	strikes   market.Strikes
	rows      []trade.ChainRow
}

func (ch *chain) row(strike decimal.Decimal) trade.ChainRow {
	for _, row := range ch.rows {
		if row.Strike.Equal(strike) {
			return row
		}
	}
	return trade.ChainRow{Strike: strike}
}

// legRef returns the instrument of a leg, or an empty one when the contract does
// not exist.
func legRef(leg *trade.ChainLeg) market.Ref {
	if leg == nil {
		return market.Ref{}
	}
	return leg.Instrument.Ref
}

// panels returns the contracts on screen: the call and the put, or the one
// instrument. A contract that does not exist is empty.
func (s *setup) panels() []market.Ref {
	switch {
	case s.kind == SetupSingle:
		return []market.Ref{s.single}
	case s.kind == SetupOptions && s.chain != nil:
		row := s.chain.row(s.strike)
		return []market.Ref{legRef(row.Call), legRef(row.Put)}
	}
	return nil
}

// onScreen reports whether a contract can be traded with the arrow keys now.
func (s *setup) onScreen(ref market.Ref) bool {
	return ref.Symbol != "" && slices.Contains(s.panels(), ref)
}

// panelBlocked returns why no entry can be made in a contract on screen, or "".
func (c *core) panelBlocked(in market.Instrument) string {
	l := c.lookups[in.Ref]
	switch {
	case in.Symbol == "":
		return "there is no such contract"
	case c.setup.loading:
		return "the contracts are still being read"
	case c.setup.problem != "":
		return notOpenedYet
	case l == nil || !l.known && !l.failed:
		return "the details of the contract are still being read"
	}
	if err := in.Tradable(); err != nil {
		return err.Error()
	}
	if c.setup.product == "" {
		return noProduct
	}
	if c.mode == trade.ModeSandbox && !in.LotSize.IsInteger() {
		return market.ErrFractionInSandbox.Error()
	}
	if a := c.find(c.mode, market.NewKey(in.Ref, c.setup.product)); a != nil {
		if o := a.unexplained(); o != nil {
			return "it is not known what became of an earlier order" + because(o.reason)
		}
		if a.atBroker != nil {
			return "the broker holds its stop, press s to take it over"
		}
	}
	if c.stale(in.Ref) {
		return "there is no live price for it"
	}
	return ""
}

// setupBlocked returns why nothing on screen can be traded, or "".
func (c *core) setupBlocked() string {
	switch {
	case c.setup.kind == SetupNone:
		return "nothing is open, search for a symbol first"
	case c.setup.loading:
		return "the contracts are still being read"
	case c.setup.problem != "":
		return notOpenedYet
	}
	why := "there is no contract to trade"
	for _, ref := range c.setup.panels() {
		in := c.instrument(ref)
		if ref.Symbol == "" {
			continue
		}
		if err := in.Tradable(); err != nil {
			why = err.Error()
			continue
		}
		if c.setup.product == "" {
			return noProduct
		}
		return ""
	}
	return why
}

const (
	noProduct = "no product is chosen, press p"
	// notOpenedYet keeps the arrow keys off what was open before: the trader asked
	// for something else, which can have the same name on another exchange.
	notOpenedYet = "what you chose was not opened, choose again"
)

// renumber gives the setup a new number when anything a key press depends on has
// changed.
func (c *core) renumber() {
	s := &c.setup
	parts := []string{c.broker, string(c.mode), string(s.product), fmt.Sprint(s.kind, s.lots, s.loading), c.entryCap.String()}
	for _, ref := range s.panels() {
		parts = append(parts, ref.Name(), c.instrument(ref).LotSize.String())
	}
	if signature := strings.Join(parts, "|"); signature != s.signature {
		s.signature = signature
		s.number++
		c.urgent = true
	}
}

// ---------------------------------------------------------------------------
// Opening something
// ---------------------------------------------------------------------------

// choose opens a symbol, or the options of an underlying.
func (c *core) choose(symbol, exchange string, expiry market.Date, product market.Product) {
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	exchange = strings.ToUpper(strings.TrimSpace(exchange))
	c.setup.load++
	if symbol == "" || exchange == "" {
		c.setup.problem, c.setup.advice = "choose a symbol and its exchange", otherSymbol
		return
	}
	load, ref := c.setup.load, market.Ref{Exchange: exchange, Symbol: symbol}
	c.setup.loading, c.setup.problem = true, ""
	c.read("open symbol", setupLimit, func(ctx context.Context) func() {
		in, err := c.gw.Instrument(ctx, ref)
		if err == nil {
			return func() { c.opened(load, in, product) }
		}
		if trade.FailureOf(err) != trade.FailureNotFound {
			return func() { c.notRead(load, err) }
		}
		expiries, err := c.gw.Expiries(ctx, ref, market.KindOption)
		if err != nil {
			return func() { c.notRead(load, err) }
		}
		return func() { c.gotExpiries(load, ref, expiries, expiry, product) }
	}, func() { c.notOpened(load, "part of the program failed") })
}

func (c *core) notOpened(load uint64, why string) {
	if load != c.setup.load {
		return
	}
	c.setup.loading, c.setup.problem, c.setup.advice = false, why, otherSymbol
	c.warn("not opened: %s", why)
}

// notRead is notOpened for a request that failed, which need not be the symbol's
// fault.
func (c *core) notRead(load uint64, err error) {
	c.notOpened(load, whyNot(err))
	if load == c.setup.load {
		c.setup.advice = adviceFor(err)
	}
}

// opened shows a single instrument.
func (c *core) opened(load uint64, in market.Instrument, product market.Product) {
	if load != c.setup.load {
		return
	}
	c.lookedUp(in.Ref, in, nil)
	c.changeTo(SetupSingle, in.Symbol, in.Exchange)
	c.setup.loading, c.setup.problem = false, ""
	c.setup.name, c.setup.exchange, c.setup.expiry = in.Symbol, in.Exchange, in.Expiry
	c.setup.single, c.setup.chain, c.setup.expiries = in.Ref, nil, nil
	c.setup.product = c.productFor(in.Exchange, product)
	c.rememberChoice(store.Choice{Ref: in.Ref, Product: c.setup.product})
}

// changeTo turns scalping off when the keys get another meaning: up and down trade
// the call with options, and the instrument itself without. With another symbol the
// same lots and the same stop distance are another amount of money, so the trader
// sees them again before the first order.
func (c *core) changeTo(kind SetupKind, name, exchange string) {
	if c.setup.kind != SetupNone && (c.setup.kind != kind || c.setup.name != name || c.setup.exchange != exchange) {
		c.turnOff(OffSymbolChanged, "the arrow keys now trade "+name+" on "+exchange)
	}
	c.setup.kind = kind
}

// productFor returns the product to use on an exchange: the one asked for or
// used now when it exists there, and otherwise the usual one.
func (c *core) productFor(exchange string, asked market.Product) market.Product {
	ex := market.Lookup(exchange)
	for _, product := range []market.Product{asked, c.setup.product} {
		if ex.Known && product != "" && slices.Contains(ex.Products, product) || !ex.Known && product != "" && product == asked {
			return product
		}
	}
	return ex.DefaultProduct()
}

func (c *core) gotExpiries(load uint64, underlying market.Ref, expiries []market.Date, asked market.Date, product market.Product) {
	if load != c.setup.load {
		return
	}
	today := market.DateOf(c.now, market.Lookup(underlying.Exchange).Location)
	expiries = slices.DeleteFunc(slices.Clone(expiries), func(d market.Date) bool { return d.Before(today) })
	if len(expiries) == 0 {
		c.notOpened(load, fmt.Sprintf("%s has no symbol %s, and no options on it", underlying.Exchange, underlying.Symbol))
		return
	}
	expiry := expiries[0]
	if slices.Contains(expiries, asked) {
		expiry = asked
	} else if !asked.IsZero() {
		c.warn("there is no expiry %s for %s on %s, using %s", asked.Compact(), underlying.Symbol, underlying.Exchange, expiry.Compact())
	}
	c.loadChain(load, underlying, expiries, expiry, product)
}

// loadChain reads one option chain, or takes the one read before.
func (c *core) loadChain(load uint64, underlying market.Ref, expiries []market.Date, expiry market.Date, product market.Product) {
	key := underlying.Name() + " " + expiry.Compact()
	if ch := c.chains[key]; ch != nil {
		c.gotChain(load, underlying, expiries, expiry, product, ch, decimal.Zero)
		return
	}
	c.setup.loading = true
	request := trade.ChainRequest{Underlying: underlying.Symbol, Exchange: underlying.Exchange, Expiry: expiry, Strikes: chainStrikes}
	if market.Lookup(underlying.Exchange).Kind == market.ExchangeCrypto {
		request.Strikes = slowChainStrikes
	}
	c.read("option chain", setupLimit, func(ctx context.Context) func() {
		reply, err := c.gw.OptionChain(ctx, request)
		if err == nil && len(reply.Rows) == 0 {
			err = fmt.Errorf("the server returned no strikes for %s on %s", underlying.Symbol, underlying.Exchange)
		}
		if trade.FailureOf(err) == trade.FailureNotFound && len(expiries) > 1 {
			return func() { c.skipExpiry(load, underlying, expiries, expiry, product) }
		}
		if err != nil {
			return func() { c.notRead(load, err) }
		}
		strikes := make([]decimal.Decimal, len(reply.Rows))
		for i, row := range reply.Rows {
			strikes[i] = row.Strike
		}
		ch := &chain{reference: reply.Reference, strikes: market.NewStrikes(strikes), rows: reply.Rows}
		return func() {
			c.chains[key] = ch
			c.gotChain(load, underlying, expiries, expiry, product, ch, reply.ReferencePrice)
		}
	}, func() { c.notOpened(load, "part of the program failed") })
}

// skipExpiry goes on without a date that has no options after all. For some
// exchanges the server also lists the dates on which only futures expire.
func (c *core) skipExpiry(load uint64, underlying market.Ref, expiries []market.Date, expiry market.Date, product market.Product) {
	if load != c.setup.load {
		return
	}
	index := slices.Index(expiries, expiry)
	rest := slices.Delete(slices.Clone(expiries), index, index+1)
	next := rest[index%len(rest)]
	c.warn("%s has no options on %s for %s, using %s", underlying.Exchange, underlying.Symbol, expiry.Compact(), next.Compact())
	c.loadChain(load, underlying, rest, next, product)
}

func (c *core) gotChain(load uint64, underlying market.Ref, expiries []market.Date, expiry market.Date, product market.Product, ch *chain, price decimal.Decimal) {
	if load != c.setup.load {
		return
	}
	c.changeTo(SetupOptions, underlying.Symbol, underlying.Exchange)
	s := &c.setup
	s.loading, s.problem = false, ""
	s.name, s.exchange, s.expiry, s.expiries, s.chain = underlying.Symbol, underlying.Exchange, expiry, expiries, ch
	s.single, s.moved = market.Ref{}, false
	s.product = c.productFor(underlying.Exchange, product)
	if live := c.priceOf(ch.reference).last.value; live.IsPositive() {
		price = live
	}
	strike, ok := ch.strikes.AtTheMoney(price)
	if !ok {
		strike = ch.strikes[len(ch.strikes)/2]
	}
	s.strike = strike
	for _, row := range ch.rows {
		for _, leg := range []*trade.ChainLeg{row.Call, row.Put} {
			if leg != nil && c.lookups[leg.Instrument.Ref] == nil {
				c.lookups[leg.Instrument.Ref] = &lookup{in: leg.Instrument}
			}
		}
	}
	c.rememberChoice(store.Choice{Ref: underlying, Options: true, Expiry: expiry, Product: s.product})
}

// rememberChoice adds to the list on disk and not only to the one here: another terminal
// may have opened something meanwhile.
func (c *core) rememberChoice(choice store.Choice) {
	c.recent = withChoice(c.recent, choice)
	c.remember(func(s *store.Settings) { s.Last, s.Recent = choice, withChoice(s.Recent, choice) })
}

// withChoice returns a list with a choice at its beginning, and only there.
func withChoice(list []store.Choice, choice store.Choice) []store.Choice {
	others := slices.DeleteFunc(slices.Clone(list), func(old store.Choice) bool {
		return old.Ref == choice.Ref && old.Options == choice.Options
	})
	return append([]store.Choice{choice}, others[:min(len(others), maxRecent-1)]...)
}

// followMoney moves the strike with the underlying, but never while scalping is
// on or being turned on, and never away from a strike the trader chose.
func (c *core) followMoney() {
	s := &c.setup
	if s.kind != SetupOptions || s.moved || c.on || c.turning != nil {
		return
	}
	if strike, ok := s.chain.strikes.AtTheMoney(c.priceOf(s.chain.reference).last.value); ok {
		s.strike = strike
	}
}

// moveStrike takes in the [ and ] keys.
func (c *core) moveStrike(steps int) {
	s := &c.setup
	if s.kind != SetupOptions {
		c.warn("there are no strikes to choose from")
		return
	}
	strike, moved := s.chain.strikes.Step(s.strike, steps)
	if !moved {
		c.warn("there are no more strikes that way")
		return
	}
	s.strike, s.moved = strike, true
}

func (c *core) changeLots(by int) {
	lots := min(max(c.setup.lots+by, 1), c.maxLots)
	if lots == c.setup.lots {
		c.warn("lots stay at %d, the limit is %d", lots, c.maxLots)
		return
	}
	c.setup.lots = lots
	c.remember(func(s *store.Settings) { s.Lots = lots })
}

func (c *core) nextProduct() {
	if c.setup.kind == SetupNone {
		return
	}
	c.setup.product = market.Lookup(c.setup.exchange).NextProduct(c.setup.product)
	if len(c.recent) > 0 {
		choice := c.recent[0]
		choice.Product = c.setup.product
		c.rememberChoice(choice)
	}
}

func (c *core) nextExpiry() {
	s := &c.setup
	index := slices.Index(s.expiries, s.expiry)
	if index < 0 || len(s.expiries) < 2 {
		c.warn("there is no other expiry")
		return
	}
	if s.loading {
		c.warn("the contracts are still being read")
		return
	}
	s.load++
	next := s.expiries[(index+1)%len(s.expiries)]
	c.loadChain(s.load, market.Ref{Exchange: s.exchange, Symbol: s.name}, s.expiries, next, s.product)
}

// ---------------------------------------------------------------------------
// Instrument details
// ---------------------------------------------------------------------------

// lookup is what is known about one instrument. An option chain already gives the
// lot size, but only the details have the freeze quantity.
type lookup struct {
	in      market.Instrument
	known   bool // the details have been read
	failed  bool // they could not be read, so what is not known stays unknown
	reading bool
	readAt  time.Time // when the server last said something about it
	next    time.Time
	wanted  bool
}

// lookUp asks for the details of an instrument.
func (c *core) lookUp(ref market.Ref) {
	if ref.Symbol == "" {
		return
	}
	l := c.lookups[ref]
	if l == nil {
		l = &lookup{in: market.NewInstrument(market.Row{Symbol: ref.Symbol, Exchange: ref.Exchange})}
		c.lookups[ref] = l
	}
	l.wanted = l.wanted || !l.known
}

// readInstruments reads the details that are wanted, those on screen first.
func (c *core) readInstruments() {
	if c.setup.kind == SetupOptions {
		for steps := range 3 {
			for _, strike := range []int{steps, -steps} {
				at := c.setup.strike
				if strike != 0 {
					at, _ = c.setup.chain.strikes.Step(at, strike)
				}
				row := c.setup.chain.row(at)
				c.lookUp(legRef(row.Call))
				c.lookUp(legRef(row.Put))
			}
		}
	}
	c.readAgain()
	reading := 0
	var wanted []market.Ref
	for ref, l := range c.lookups {
		if l.reading {
			reading++
		} else if l.wanted && !c.now.Before(l.next) && (!l.known || !c.inFlight(ref)) {
			wanted = append(wanted, ref)
		}
	}
	onScreen := c.setup.panels()
	slices.SortFunc(wanted, func(a, b market.Ref) int {
		if first := slices.Contains(onScreen, a); first != slices.Contains(onScreen, b) {
			if first {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Name(), b.Name())
	})
	for _, ref := range wanted[:min(len(wanted), max(maxLookups-reading, 0))] {
		c.lookups[ref].reading = true
		c.read("instrument", lookUpLimit, func(ctx context.Context) func() {
			in, err := c.gw.Instrument(ctx, ref)
			return func() { c.lookedUp(ref, in, err) }
		}, func() { c.lookedUp(ref, market.Instrument{}, fmt.Errorf("part of the program failed")) })
	}
}

// readAgain asks once more for the details of what is on screen or held. The server
// loads a new list of contracts on every trading day, does not say when, and this
// program can have been running since the day before.
func (c *core) readAgain() {
	refs := c.setup.panels()
	for _, a := range c.contracts {
		refs = append(refs, a.ref())
	}
	for _, ref := range refs {
		// The wall clock goes on during a sleep, and can be set back.
		if l := c.lookups[ref]; l != nil && l.known && c.now.Round(0).Sub(l.readAt.Round(0)).Abs() >= detailsEvery {
			l.wanted = true
		}
	}
}

// inFlight reports whether an order in an instrument is on its way or about to be. Its
// details stay as they are until then.
func (c *core) inFlight(ref market.Ref) bool {
	return slices.ContainsFunc(c.contracts, func(a *contract) bool {
		return a.ref() == ref && (len(a.orders) > 0 || len(a.waiting) > 0 || a.exit != nil || a.atBroker != nil)
	})
}

// renewed returns the details to use after they were read again. While the server loads
// its list a part of them can be missing, and those known before are better.
func (c *core) renewed(was, is market.Instrument) market.Instrument {
	missing := func(was, is decimal.Decimal) bool { return was.IsPositive() && !is.IsPositive() }
	if missing(was.LotSize, is.LotSize) || missing(was.TickSize, is.TickSize) || missing(was.FreezeQty, is.FreezeQty) {
		return was
	}
	if !is.LotSize.Equal(was.LotSize) {
		text := fmt.Sprintf("a lot of %s is now %s, it was %s", c.name(is.Ref), is.LotSize, was.LotSize)
		if c.setup.onScreen(is.Ref) && (c.on || c.turning != nil) {
			c.turnOff(OffLotChanged, text) // the trader agreed to another quantity
		} else {
			c.warn("%s", text)
		}
	}
	return is
}

func (c *core) lookedUp(ref market.Ref, in market.Instrument, err error) {
	l := c.lookups[ref]
	if l == nil {
		l = &lookup{}
		c.lookups[ref] = l
	}
	l.reading = false
	switch {
	case err == nil && l.known && c.inFlight(ref):
		l.next = c.now.Add(againSlowly) // it was sent meanwhile
	case err == nil:
		if l.known {
			in = c.renewed(l.in, in)
		}
		l.in, l.known, l.failed, l.wanted, l.readAt = in, true, false, false, c.now
	case trade.FailureOf(err) == trade.FailureNotFound:
		l.failed, l.wanted, l.readAt = true, false, c.now
	default:
		l.failed, l.next = true, c.now.Add(againSlowly)
	}
	for _, a := range c.contracts {
		if a.ref() != ref {
			continue
		}
		if l.known {
			unsure := pending(a.in)
			a.in = l.in.WithReportedMultiplier(a.in.Multiplier)
			if unsure && a.spot() {
				// The row is a wallet balance. Only what was bought here counts.
				a.baseKnown, a.settling = true, time.Time{}
				if len(a.orders) == 0 {
					c.settle(a, a.point(), c.now)
				}
			}
		}
	}
}

// pending reports whether it is not known yet if this is a coin, whose row in the
// position book is a wallet balance and not a position.
func pending(in market.Instrument) bool {
	return in.Kind == market.KindUnknown && market.Lookup(in.Exchange).ProductIgnored
}

// ---------------------------------------------------------------------------
// Search
// ---------------------------------------------------------------------------

func (c *core) search(text string) {
	text = strings.TrimSpace(text)
	c.found = SearchState{Text: text}
	c.searchCount++
	if text == "" {
		return
	}
	number := c.searchCount
	c.found.Busy = true
	c.read("search", 10*time.Second, func(ctx context.Context) func() {
		found, err := c.gw.Search(ctx, text, "")
		return func() { c.gotSearch(number, text, found, err) }
	}, func() { c.gotSearch(number, text, nil, fmt.Errorf("part of the program failed")) })
}

func (c *core) gotSearch(number uint64, text string, found []market.Instrument, err error) {
	if number != c.searchCount {
		return
	}
	c.found.Busy = false
	if err != nil {
		c.found.Problem = whyNot(err)
		return
	}
	var results []SearchResult
	underlyings := map[market.Ref]bool{}
	for _, in := range found {
		match := in.Match(text)
		if match == market.MatchNone {
			continue
		}
		name := market.Ref{Exchange: in.Exchange, Symbol: in.Underlying}
		if in.Kind == market.KindOption && match == market.MatchContract && !underlyings[name] {
			underlyings[name] = true
			results = append(results, SearchResult{Symbol: in.Underlying, Exchange: in.Exchange, Options: true, Match: market.MatchExact})
		}
		results = append(results, SearchResult{Symbol: in.Symbol, Exchange: in.Exchange, Instrument: in, Match: match})
	}
	slices.SortStableFunc(results, func(a, b SearchResult) int { return int(b.Match) - int(a.Match) })
	c.found.Results = results[:min(len(results), maxResults)]
}
