package desk

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

const (
	// goneReads and goneAfter say when something open is believed to be gone although
	// nothing says that it ended: so many good answers without it, over at least this
	// time. Some brokers answer a read that failed with an empty book.
	goneReads = 3
	goneAfter = 10 * time.Second
	// maxRuns and maxEvents are how much is read of the selected strategy.
	maxRuns   = 20
	maxEvents = 100
)

// account is what the server says about itself and about the account.
type account struct {
	server        Server
	heardAt       time.Time // when any reply last came
	probeFailedAt time.Time
	instead       string // what came the last time that no reply did
	refusals      int    // of the key, in a row
	// mode is the one the books below belong to. It stays while Server.Mode is not
	// known.
	mode trade.Mode

	positions Positions // Rows, Totals and NotAdded are worked out for each snapshot
	held      []held
	orders    Orders
	trades    Trades
	holdings  Holdings
	funds     Funds
	gtts      GTTs

	topics   seen[Topic]
	keys     map[string]uint64 // the numbers that name rows on screen
	absent   map[string]absence
	filled   map[string]decimal.Decimal // by order id
	moved    map[market.Ref]movement    // what was filled since the position was last seen to change
	unit     map[market.Ref]bool        // a point is worth one for each unit: see learnWorth
	first    map[string]trade.Position  // the report that later ones of a position are held against
	selected int64                      // the strategy that runs and events are of

	strategies Strategies
	listed     []trade.Strategy // as the server sent them
	runModes   map[int64]trade.RunMode
}

// held is one row of the position book.
type held struct {
	trade.Position
	key     string
	problem string
}

func (h held) open() bool { return !h.Quantity.Valid || !h.Quantity.Decimal.IsZero() }

// movement is what orders filled lately.
type movement struct {
	quantity decimal.Decimal // below zero when more was sold
	at       time.Time
}

// absence is how long something open has been missing.
type absence struct {
	since time.Time
	reads int
}

func newAccount() account {
	return account{
		topics: seen[Topic]{}, keys: map[string]uint64{}, absent: map[string]absence{},
		filled: map[string]decimal.Decimal{}, moved: map[market.Ref]movement{}, unit: map[market.Ref]bool{}, first: map[string]trade.Position{}, runModes: map[int64]trade.RunMode{},
	}
}

// changeAccount forgets the books of the other mode and reads those of this one.
func (c *core) changeAccount(mode trade.Mode) {
	c.mode = mode
	c.positions, c.held, c.orders, c.trades = Positions{}, nil, Orders{}, Trades{}
	c.holdings, c.funds, c.gtts = Holdings{}, Funds{}, GTTs{}
	c.absent, c.filled, c.moved = map[string]absence{}, map[string]decimal.Decimal{}, map[market.Ref]movement{}
	for _, j := range c.jobs.books() {
		c.drop(j) // the answer on its way is about the other account
	}
	c.soon(c.jobs.positions)
}

// keyOf returns the number of a row. The same name always has the same one.
func (c *core) keyOf(name string) uint64 {
	if _, there := c.keys[name]; !there {
		c.keys[name] = uint64(len(c.keys)) + 1
	}
	return c.keys[name]
}

func orderKey(id string) string { return "order " + id }

func gttKey(id string) string { return "standing order " + id }

// gone counts one more good answer without something that was open, and reports
// whether it is now believed not to exist any more.
func (c *core) gone(name string) bool {
	a := c.absent[name]
	if a.reads == 0 {
		a.since = c.now
	}
	a.reads++
	if a.reads >= goneReads && c.now.Sub(a.since) >= goneAfter {
		delete(c.absent, name)
		return true
	}
	c.absent[name] = a
	return false
}

// emptied reports whether a book that had rows and now has none is not believed
// yet.
func (c *core) emptied(book string, before, now int) bool {
	if before > 0 && now == 0 {
		return !c.gone(book)
	}
	delete(c.absent, book)
	return false
}

// listedNothing is the Problem of a book that is shown as it was before an empty
// answer. Its age stays that of the answer it is from.
const listedNothing = "the server listed nothing this time"

// ---------------------------------------------------------------------------
// Positions
// ---------------------------------------------------------------------------

func (c *core) readPositions() {
	j := c.jobs.positions
	if !c.due(j) {
		return
	}
	var book trade.PositionBook
	c.ask(j, func(ctx context.Context) error {
		book = c.cfg.Gateway.Positions(ctx)
		return book.Err
	}, func(time.Time, error) bool { return c.gotPositions(book) })
}

// positionsEvery returns when the position book is read next.
func (c *core) positionsEvery() time.Duration {
	switch {
	case c.server.Reach == Refused:
		return min(refusedFirst<<min(c.refusals-1, 8), refusedMost)
	case c.needs.Closely:
		return PositionsClose
	}
	return PositionsEvery
}

func (c *core) gotPositions(book trade.PositionBook) bool {
	if !c.belongs(trade.Book{Mode: book.Mode, SentAt: book.SentAt, At: book.At, Err: book.Err}) {
		return false
	}
	before := map[string]held{}
	for _, h := range c.held {
		before[h.key] = h
	}
	var open, flat []held
	names := map[string]int{}
	for _, row := range book.Rows {
		h := held{Position: row, key: fmt.Sprintf("position %s %s", row.Name(), row.Product)}
		if names[h.key]++; names[h.key] > 1 {
			h.key += fmt.Sprint(" ", names[h.key])
		}
		if old, there := before[h.key]; !there || !old.Quantity.Decimal.Equal(row.Quantity.Decimal) {
			delete(c.moved, row.Ref)
		}
		delete(before, h.key)
		delete(c.absent, h.key)
		c.learnWorth(h.key, row)
		if h.open() {
			open = append(open, h)
		} else {
			flat = append(flat, h)
		}
	}
	missing := 0
	for _, h := range c.held {
		if _, there := before[h.key]; !there || !h.open() || c.closed(h) || c.gone(h.key) {
			continue
		}
		missing++
		h.problem = "the server did not list it the last time"
		open = append(open, h)
	}
	c.held = append(open, flat...)
	c.positions.Mode = book.Mode
	if missing > 0 {
		c.positions.Problem = fmt.Sprintf("the server did not list %d of the open positions", missing)
	}
	return true
}

// closed reports whether orders have filled just now that end this position exactly.
func (c *core) closed(h held) bool {
	moved := c.moved[h.Ref]
	return h.Quantity.Valid && c.now.Sub(moved.at) <= goneAfter && h.Quantity.Decimal.Add(moved.quantity).IsZero()
}

// positionsNow puts live prices into the position book.
func (c *core) positionsNow() Positions {
	out := c.positions
	sums := map[string]*Total{}
	for _, h := range c.held {
		// The exchange says the kind and the currency, also while the details are not known.
		p := Position{Position: h.Position, Key: c.keyOf(h.key), Problem: h.problem, Instrument: market.NewInstrument(market.Row{Exchange: h.Exchange, Symbol: h.Symbol})}
		if in, known := c.library.instruments[h.Ref]; known {
			p.Instrument = in.WithReportedMultiplier(h.Multiplier)
		}
		p.Profit, p.Live = c.profit(h, p.Instrument)
		out.Rows = append(out.Rows, p)

		currency := p.Instrument.Currency
		if currency == "" {
			if h.open() || !h.PnL.Decimal.IsZero() {
				out.NotAdded++
			}
			continue
		}
		if sums[currency] == nil {
			sums[currency] = &Total{Currency: currency, Complete: true}
		}
		sum := sums[currency]
		sum.Amount = sum.Amount.Add(p.Profit.Decimal)
		sum.Complete = sum.Complete && p.Profit.Valid
	}
	for _, sum := range sums {
		out.Totals = append(out.Totals, *sum)
	}
	slices.SortFunc(out.Totals, func(a, b Total) int { return cmp.Compare(a.Currency, b.Currency) })
	return out
}

// coarsest is the step to which the server rounds the prices of a position. With a
// finer tick its last price is not the real one, and nothing can be counted from it.
var coarsest = decimal.New(1, -2)

// learnWorth finds out what a point is worth where the exchange does not say it. When
// the server's profit is exactly the move from the average price times the quantity, a
// point is worth one for each unit. A contract that was traded before carries what was
// made then in its profit: there the change between two reports of the same position has
// to fit in the same way.
func (c *core) learnWorth(key string, row trade.Position) {
	if c.unit[row.Ref] {
		return
	}
	if !row.Quantity.Valid || row.Quantity.Decimal.IsZero() || !row.PnL.Valid || !row.AveragePrice.IsPositive() || !row.LastPrice.IsPositive() {
		delete(c.first, key)
		return
	}
	fits, far := oneForEach(row, row.AveragePrice, decimal.Zero)
	first, there := c.first[key]
	if there && first.Quantity.Decimal.Equal(row.Quantity.Decimal) && first.AveragePrice.Equal(row.AveragePrice) {
		if !fits {
			fits, far = oneForEach(row, first.LastPrice, first.PnL.Decimal)
		}
	} else {
		there = false
	}
	if fits {
		c.unit[row.Ref] = true
		delete(c.first, key)
	} else if !there || far {
		c.first[key] = row // the one before says nothing about this one
	}
}

// oneForEach reports whether the profit of a row changed by one for each point and unit
// since the price was from. Prices are rounded, so the move has to be far larger than
// that can explain.
func oneForEach(row trade.Position, from, profit decimal.Decimal) (fits, far bool) {
	move := row.LastPrice.Sub(from).Mul(row.Quantity.Decimal)
	doubt := row.Quantity.Decimal.Abs().Add(decimal.NewFromInt(1)).Mul(coarsest)
	far = move.Abs().GreaterThan(doubt.Mul(decimal.NewFromInt(20)))
	return far && move.Sub(row.PnL.Decimal.Sub(profit)).Abs().LessThanOrEqual(doubt), far
}

// profit moves the server's figure on to the live price.
func (c *core) profit(h held, in market.Instrument) (profit decimal.NullDecimal, live bool) {
	switch {
	case h.Quantity.Valid && h.Quantity.Decimal.IsZero():
		return h.PnL, h.PnL.Valid // nothing moves it any more
	case !h.PnL.Valid || !h.AveragePrice.IsPositive():
		return decimal.NullDecimal{}, false
	case !h.LastPrice.IsPositive():
		if h.PnL.Decimal.IsZero() || fromNothing(h, in) {
			return decimal.NullDecimal{}, false
		}
		return h.PnL, false // some brokers send it without the price that it is from
	case !h.Quantity.Valid || h.problem != "" || in.TickSize.LessThan(coarsest):
		return h.PnL, false
	}
	price := c.prices[h.Ref]
	if price == nil || !price.Last.IsPositive() || c.stale(h.Ref, price.At) {
		return h.PnL, false
	}
	if !in.Multiplier.IsPositive() && c.unit[h.Ref] {
		in.Multiplier = decimal.NewFromInt(1)
	}
	moved, known := in.Money(price.Last.Sub(h.LastPrice), h.Quantity.Decimal)
	if !known {
		return h.PnL, false
	}
	return decimal.NewNullDecimal(h.PnL.Decimal.Add(moved)), true
}

// fromNothing reports whether a profit is only what it would be if the price were zero:
// then somebody worked it out from a price that is missing. The average in it is
// rounded, so the price can come out a little beside zero.
func fromNothing(h held, in market.Instrument) bool {
	for _, multiplier := range []decimal.Decimal{in.Multiplier, h.Multiplier, decimal.NewFromInt(1)} {
		if size := h.Quantity.Decimal.Mul(multiplier); !size.IsZero() && h.AveragePrice.Add(h.PnL.Decimal.Div(size)).Abs().LessThanOrEqual(coarsest) {
			return true
		}
	}
	return !h.Quantity.Valid
}

// ---------------------------------------------------------------------------
// The other books
// ---------------------------------------------------------------------------

func (c *core) readBooks() {
	if c.server.Mode == trade.ModeUnknown && !c.jobs.positions.failed {
		return // what is read now would be read again once the mode is known
	}
	records, jobs := c.cfg.Records, c.jobs
	readBook(c, jobs.orders, records.OrderRows, func(b trade.OrderRows) error { return b.Err }, c.gotOrders)
	readBook(c, jobs.trades, records.TradeRows, func(b trade.TradeRows) error { return b.Err }, c.gotTrades)
	readBook(c, jobs.holdings, records.Holdings, func(b trade.HoldingBook) error { return b.Err }, c.gotHoldings)
	readBook(c, jobs.funds, records.Funds, func(f trade.Funds) error { return f.Err }, c.gotFunds)
	readBook(c, jobs.gtts, records.GTTs, func(b trade.GTTBook) error { return b.Err }, c.gotGTTs)
}

// readBook reads a book that is on screen, or that somebody asked to be refreshed.
func readBook[T any](c *core, j *job, read func(context.Context) T, failed func(T) error, use func(T) bool) {
	if !c.wanted(j) || j.read.Unsupported || !c.due(j) {
		return
	}
	var book T
	c.ask(j, func(ctx context.Context) error {
		book = read(ctx)
		return failed(book)
	}, func(time.Time, error) bool { return use(book) })
}

// wanted reports whether a book is on screen or has to be refreshed once.
func (c *core) wanted(j *job) bool { return c.topics.has(j.topic) || j.once }

func (c *core) gotOrders(book trade.OrderRows) bool {
	if !c.belongs(book.Book) {
		return false
	}
	c.orders.Mode = book.Mode
	if c.emptied("orders", len(c.orders.Rows), len(book.Rows)) {
		c.orders.Problem = listedNothing
		return true
	}
	if len(book.Rows) == 0 {
		c.setOrders(nil)
		return true
	}
	first := c.orders.At.IsZero()
	rows := make([]trade.OrderRow, 0, len(book.Rows))
	listed := map[string]bool{}
	for _, row := range book.Rows {
		listed[row.ID] = true
		delete(c.absent, orderKey(row.ID))
		if i := c.orderAt(row.ID); i >= 0 {
			row.Order = newer(c.orders.Rows[i].Order, row.Order)
		}
		row.Reason = cmp.Or(row.Reason, c.orders.Reasons[row.ID])
		c.countFill(row.Order, first)
		rows = append(rows, row)
	}
	missing := 0
	for _, old := range c.orders.Rows {
		if !listed[old.ID] && !old.Status.Ended() && !c.gone(orderKey(old.ID)) {
			missing++
			rows = slices.Insert(rows, 0, old)
		}
	}
	if missing > 0 {
		c.orders.Problem = fmt.Sprintf("the server did not list %d of the open orders", missing)
	}
	c.setOrders(rows)
	return true
}

func (c *core) setOrders(rows []trade.OrderRow) {
	c.orders.Rows, c.orders.Keys = rows, make([]uint64, len(rows))
	for i, row := range rows {
		c.orders.Keys[i] = c.keyOf(orderKey(row.ID))
	}
}

func (c *core) orderAt(id string) int {
	return slices.IndexFunc(c.orders.Rows, func(row trade.OrderRow) bool { return row.ID == id })
}

// newer returns what is known about an order after one more report about it. The
// reports can arrive in any order: one that has ended never opens again, and what
// was filled stays filled.
func newer(known, report trade.Order) trade.Order {
	if known.Status.Ended() && !report.Status.Ended() {
		return known
	}
	if known.Filled.Valid && (!report.Filled.Valid || report.Filled.Decimal.LessThan(known.Filled.Decimal)) {
		report.Filled = known.Filled
	}
	if !report.AveragePrice.IsPositive() {
		report.AveragePrice = known.AveragePrice
	}
	report.Reason = cmp.Or(report.Reason, known.Reason)
	return report
}

// countFill remembers what an order filled since the last report about it. The
// first read of the book is only where counting starts.
func (c *core) countFill(o trade.Order, first bool) {
	filled := o.Filled.Decimal
	if o.Status == trade.OrderComplete && !o.Filled.Valid {
		filled = o.Quantity
	}
	more := filled.Sub(c.filled[o.ID])
	if !more.IsPositive() {
		return
	}
	c.filled[o.ID] = filled
	if !first {
		moved := c.moved[o.Ref]
		if c.now.Sub(moved.at) > goneAfter {
			moved.quantity = decimal.Zero
		}
		c.moved[o.Ref] = movement{moved.quantity.Add(o.Side.Signed(more)), c.now}
	}
}

// orderUpdate takes in a pushed change of an order. It never tells the mode: an
// update can be about either.
func (c *core) orderUpdate(u stream.OrderUpdate) {
	if u.Mode == trade.ModeUnknown || u.Mode != c.server.Mode || u.ID == "" {
		return
	}
	if u.Reason != "" {
		reasons := maps.Clone(c.orders.Reasons)
		if reasons == nil {
			reasons = map[string]string{}
		}
		reasons[u.ID] = u.Reason
		c.orders.Reasons = reasons
	}
	i := c.orderAt(u.ID)
	if i < 0 || u.Mode != c.orders.Mode {
		c.countFill(u.Order, false)
		c.refresh(TopicPositions)
		if c.topics.has(TopicOrders) {
			c.refresh(TopicOrders)
		}
		c.work()
		return
	}
	known := c.orders.Rows[i].Order
	report := newer(known, u.Order)
	report.Product = cmp.Or(report.Product, known.Product)
	report.Side = cmp.Or(report.Side, known.Side)
	report.PriceType = cmp.Or(report.PriceType, known.PriceType)
	if !report.Quantity.IsPositive() {
		report.Quantity = known.Quantity
	}
	if !report.Trigger.IsPositive() {
		report.Trigger = known.Trigger
	}
	report.Ref = known.Ref
	c.countFill(report, false)
	rows := slices.Clone(c.orders.Rows)
	rows[i].Order = report
	c.setOrders(rows)
	c.urgent = true
	if report.Status == known.Status && report.Filled.Decimal.Equal(known.Filled.Decimal) {
		return
	}
	for _, topic := range []Topic{TopicTrades, TopicFunds} {
		if c.topics.has(topic) {
			c.refresh(topic)
		}
	}
	c.refresh(TopicPositions)
	c.work()
}

func (c *core) gotTrades(book trade.TradeRows) bool {
	if !c.belongs(book.Book) {
		return false
	}
	c.trades.Mode = book.Mode
	if c.emptied("trades", len(c.trades.Rows), len(book.Rows)) {
		c.trades.Problem = listedNothing
		return true
	}
	c.trades.Rows = book.Rows
	return true
}

func (c *core) gotHoldings(book trade.HoldingBook) bool {
	if !c.belongs(book.Book) {
		return false
	}
	if c.emptied("holdings", len(c.holdings.Book.Rows), len(book.Rows)) {
		c.holdings.Problem = listedNothing
		return true
	}
	c.holdings.Book = book
	return true
}

func (c *core) gotFunds(funds trade.Funds) bool {
	if !c.belongs(funds.Book) {
		return false
	}
	c.funds.Funds = funds
	return true
}

func (c *core) gotGTTs(book trade.GTTBook) bool {
	if !c.belongs(book.Book) {
		c.gtts.Unsupported = book.Unsupported
		return false
	}
	c.gtts.Mode = book.Mode
	rows := slices.Clone(book.Rows)
	listed := map[string]bool{}
	for _, row := range rows {
		listed[row.ID] = true
		delete(c.absent, gttKey(row.ID))
	}
	missing := 0
	for _, old := range c.gtts.Rows {
		if old.Active && !listed[old.ID] && !c.gone(gttKey(old.ID)) {
			missing++
			rows = slices.Insert(rows, 0, old)
		}
	}
	if missing > 0 {
		c.gtts.Problem = fmt.Sprintf("the server did not list %d of the waiting orders", missing)
	}
	c.gtts.Rows, c.gtts.Keys = rows, make([]uint64, len(rows))
	for i, row := range rows {
		c.gtts.Keys[i] = c.keyOf(gttKey(row.ID))
	}
	return true
}

// ---------------------------------------------------------------------------
// Strategies
// ---------------------------------------------------------------------------

// readStrategies reads the list, the runs and events of the selected strategy, and
// where the last run of each of the others traded.
func (c *core) readStrategies() {
	if j := c.jobs.strategies; c.wanted(j) && c.due(j) {
		var rows []trade.Strategy
		c.ask(j, func(ctx context.Context) (err error) {
			rows, err = c.cfg.Records.Strategies(ctx)
			return err
		}, func(_ time.Time, err error) bool {
			if err != nil {
				return false
			}
			c.listed = rows
			c.tellResults()
			return true
		})
	}
	id := c.needs.Strategy
	if id != 0 && id != c.selected {
		c.selected = id
		c.strategies.Selected, c.strategies.Runs, c.strategies.Events, c.strategies.RunsRead = id, nil, nil, Read{}
		c.drop(c.jobs.runs)
		c.drop(c.jobs.events)
	}
	if id != 0 {
		c.readRuns(id, c.jobs.runs, func(runs []trade.StrategyRun) {
			if len(runs) > 0 && (len(c.strategies.Runs) == 0 || c.strategies.Runs[0].ID != runs[0].ID) {
				c.strategies.Events = nil // they were of an older run
				c.drop(c.jobs.events)
			}
			c.strategies.Runs = runs
		})
	}
	if id != 0 && len(c.strategies.Runs) > 0 {
		c.readEvents(id, c.strategies.Runs[0].ID)
	}
	if !c.topics.has(TopicStrategies) {
		return
	}
	for _, s := range c.listed {
		if _, known := c.runModes[s.LastRunID]; !known && s.LastRunID != 0 {
			c.readRuns(s.ID, c.jobs.lastModes, func([]trade.StrategyRun) {
				c.runModes[s.LastRunID] = "" // not asked again when it is not among them
			})
			return
		}
	}
}

func (c *core) readRuns(strategy int64, j *job, use func([]trade.StrategyRun)) {
	if !c.due(j) {
		return
	}
	var runs []trade.StrategyRun
	c.ask(j, func(ctx context.Context) (err error) {
		runs, err = c.cfg.Records.StrategyRuns(ctx, strategy, maxRuns)
		return err
	}, func(_ time.Time, err error) bool {
		if err != nil {
			return false
		}
		use(runs)
		for _, run := range runs {
			if run.Mode != "" {
				c.runModes[run.ID] = run.Mode
			}
		}
		c.tellResults()
		return true
	})
}

func (c *core) readEvents(strategy, run int64) {
	if !c.due(c.jobs.events) {
		return
	}
	var events []trade.StrategyEvent
	c.ask(c.jobs.events, func(ctx context.Context) (err error) {
		events, err = c.cfg.Records.StrategyEvents(ctx, strategy, run, maxEvents)
		return err
	}, func(_ time.Time, err error) bool {
		if err != nil {
			return false
		}
		c.strategies.Events = events
		return true
	})
}

// tellResults shows the last result only of strategies whose last run is known to
// have been live or not.
func (c *core) tellResults() {
	rows, modes := slices.Clone(c.listed), map[int64]trade.RunMode{}
	for i := range rows {
		if mode := c.runModes[rows[i].LastRunID]; mode != "" && rows[i].LastPnL.Valid {
			modes[rows[i].ID] = mode
		} else {
			rows[i].LastPnL = decimal.NullDecimal{}
		}
	}
	c.strategies.Rows, c.strategies.LastModes = rows, modes
}
