package engine

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

const (
	brokerEvery = time.Minute
	brokerRetry = 3 * time.Second
	brokerLimit = 10 * time.Second
	holderEvery = time.Second
	holderLimit = 5 * time.Second
)

// core holds the whole state and makes every decision. It is used by one
// goroutine at a time, starts none, reads no clock and does no I/O after start:
// it is told the time before each step, and what it wants done is left in out.
// That makes every rule testable without a server and without waiting.
type core struct {
	gw   trade.Gateway
	disk store.Store
	log  *slog.Logger
	cfg  Config

	now  time.Time
	wall time.Time // the time of the last step without the monotonic clock
	out  effects

	broker       string
	brokerAskAt  time.Time
	askingBroker bool

	mode       trade.Mode
	modeAt     time.Time // when a reply last showed the mode
	modeSince  time.Time // replies to requests older than this are about the other mode
	modeSentAt time.Time
	modeAskAt  time.Time
	askingMode bool
	suspect    bool // the server may have changed its mode, so nothing is sent
	suspectAt  time.Time
	switches   switches
	heldBy     *store.Holder // the terminal that trades, when this one only watches
	// holderEnded is true when that terminal does not run any more.
	holderEnded     bool
	lookingAtHolder bool
	lookedAtHolder  time.Time

	on          bool
	off         OffReason
	offText     string
	changedAt   time.Time
	turning     *turning
	quitting    bool
	quitAgain   bool
	quitDecided map[market.Key]bool
	finished    bool // the trader has quit and everything is decided
	ending      bool // the program is told to end: nothing is sent any more
	fault       string

	contracts   []*contract
	history     []*order
	byID        map[orderKey]*order
	early       []stream.OrderUpdate
	ghosts      []*order // orders that were given up
	strays      []*order // orders that landed in the other mode
	known       map[trade.Mode]map[string]market.Ref
	ordersKnown map[trade.Mode]bool // the order book of a mode has been read, so known has all of it
	runID       string
	orderCount  int

	pricing       []*order
	readingTrades bool
	readingOrders bool
	ordersReadAt  time.Time
	orderBookAt   time.Time
	ordersReplyAt time.Time                // the newest good answer, blank or not, since the computer slept
	orderSeenAt   map[trade.Mode]time.Time // when it was last known that a mode has an order

	book             trade.PositionBook // the newest good one
	readingPositions bool
	readSentAt       time.Time
	readAfter        time.Time
	goodReadAt       time.Time
	readFailures     int
	modeFailure      trade.Failure // why the mode could not be read the last time
	readFailure      trade.Failure // the same for the positions
	day              []Money
	dayPartial       bool

	days       map[trade.Mode]*tally
	raising    *raising // nil when the trader does not wait to raise the limit
	raiseCount uint64

	damaged map[trade.Mode]error
	saveAt  map[trade.Mode]time.Time

	feed          Feed
	rejected      map[market.Ref]string
	prices        map[market.Ref]*prices
	fromQuotes    bool
	readingQuotes bool
	quotesAt      time.Time
	quotesFailed  time.Time // when they last could not be read, or zero
	readingDepth  bool
	depthOf       market.Ref // the contract it was read for last
	depthAt       time.Time  // when it may be read again
	subscribed    []stream.Subscription
	subscribedAt  time.Time

	sessions       []market.Session
	readingTimings bool
	timingsAt      time.Time
	timingsFor     market.Date
	emptyTimings   int         // how often in a row that day had no hours at all
	timingsOf      []string    // the exchanges the newest reading looked for
	hoursFor       market.Date // the day of the newest reading that worked
	hoursOf        []string    // and the exchanges it looked for

	setup       setup
	standard    market.Protection
	entryCap    market.Offset // of limit entries; entries are market orders when it is not set
	capUnread   bool          // it may have been set, but what was saved could not be read
	maxLots     int
	recent      []store.Choice
	chains      map[string]*chain
	lookups     map[market.Ref]*lookup
	found       SearchState
	searchCount uint64
	chart       charting

	selected       market.Key
	alarmSince     map[alarmID]time.Time
	questions      []Question
	questionCount  uint64
	elsewherePress time.Time
	messages       []Message
	urgent         bool // show the state at once
	dirty          bool // show it when it is time to
}

// effects is what the core wants done. The engine does it after each step.
type effects struct {
	jobs          []job
	saves         []*save
	subscribe     bool
	subscriptions []stream.Subscription
}

// job is a call to the server. run is called on another goroutine and returns
// what to do with the answer, which is again the core's own work.
type job struct {
	name string
	run  func(ctx context.Context) func()
	// failed is called instead when run panicked.
	failed func()

	// limit is how long a read may take. An order has none: ending it does not
	// undo it.
	limit time.Duration
	order bool
	// last means that it may leave while the program ends. That is so only for the cancel
	// of a limit entry, which would stay open and fill with nobody to protect it.
	last bool
	// after is a write to disk the job has to wait for, or nil. When it fails,
	// unsaved is called instead of run, or the job runs anyway without one.
	after   *save
	unsaved func(error)
	// decided is when the core wanted it, by the wall clock. It is set for an entry.
	decided time.Time
}

// save is one write to disk. They are made in order.
type save struct {
	mode trade.Mode // set for a state, where only the newest has to be written
	run  func() error
	done func(error)

	written chan struct{} // closed when it is over
	err     error         // set by then
}

func newSave(mode trade.Mode, run func() error, done func(error)) *save {
	return &save{mode: mode, run: run, done: done, written: make(chan struct{})}
}

func (s *save) finish(err error) {
	s.err = err
	close(s.written)
}

// do asks for an order request.
func (c *core) do(j job) { c.out.jobs = append(c.out.jobs, j) }

// read asks for a call that changes nothing at the server.
func (c *core) read(name string, limit time.Duration, run func(context.Context) func(), failed func()) {
	c.out.jobs = append(c.out.jobs, job{name: name, limit: limit, run: run, failed: failed})
}

func newCore(cfg Config, now time.Time) *core {
	c := &core{
		gw: cfg.Gateway, disk: cfg.Store, log: cfg.Log, cfg: cfg,
		now: now, runID: now.UTC().Format("20060102T150405.000"),
		off: OffAtStart, offText: "press a to turn it on", changedAt: now,
		quitDecided: map[market.Key]bool{},
		byID:        map[orderKey]*order{},
		known:       map[trade.Mode]map[string]market.Ref{},
		ordersKnown: map[trade.Mode]bool{}, orderSeenAt: map[trade.Mode]time.Time{},
		damaged: map[trade.Mode]error{},
		saveAt:  map[trade.Mode]time.Time{},
		days:    map[trade.Mode]*tally{trade.ModeLive: {}, trade.ModeSandbox: {}},
		prices:  map[market.Ref]*prices{},
		chains:  map[string]*chain{},
		lookups: map[market.Ref]*lookup{},
		maxLots: cfg.MaxLots,
	}
	c.setup.lots = 1
	c.setup.right = market.Call
	c.chart.core = c
	return c
}

// start reads what is on disk and opens what the trader asked for.
func (c *core) start() {
	c.heldBy = c.disk.HeldBy()
	settings, start := c.disk.Settings(), c.cfg.Start
	c.standard, c.recent = settings.Protection, slices.Clone(settings.Recent)
	if start.Protection != nil {
		c.standard = *start.Protection
	}
	lots := settings.Lots
	if start.Lots > 0 {
		lots = start.Lots
	}
	c.setup.lots = min(max(lots, 1), c.maxLots)
	if c.entryCap, c.capUnread = settings.EntryCap, settings.CapUnread; c.capUnread {
		c.warn("entries are MARKET orders: the saved cap could not be read")
	}
	c.chart.on = !c.cfg.HideChart
	c.chart.interval.Code = settings.Interval

	if c.watching() {
		c.warn("%s", c.watchingText())
	} else {
		c.restore(trade.ModeLive)
		c.restore(trade.ModeSandbox)
	}
	switch last := settings.Last; {
	case start.Symbol != "":
		c.choose(start.Symbol, start.Exchange, start.Expiry, start.Product)
	case last.Symbol != "":
		expiry, product := last.Expiry, last.Product
		if !start.Expiry.IsZero() {
			expiry = start.Expiry
		}
		if start.Product != "" {
			product = start.Product
		}
		c.choose(last.Symbol, last.Exchange, expiry, product)
	}
}

// step does one piece of work at a moment, and then everything that has become
// due.
func (c *core) step(now time.Time, what string, run func()) {
	c.now = now
	c.safely("the clock", c.watchClock)
	c.safely(what, run)
	c.work()
}

// price takes in one price frame. Only what depends on it is looked at, because
// there can be thousands a second.
func (c *core) price(now time.Time, t stream.Tick) {
	c.now = now
	c.safely("the clock", c.watchClock)
	c.safely("a price of "+t.Symbol, func() { c.tick(t) })
	c.dirty = true
}

// work does everything that is due. It is called after every event but a price,
// and twenty times a second.
func (c *core) work() {
	for _, a := range slices.Clone(c.contracts) {
		if pending(a.in) {
			c.safely("the orders in "+a.key.Symbol, func() { c.callBack(a) })
			continue // it is not known yet how to read its row in the position book
		}
		c.safely("the position in "+a.key.Symbol, func() {
			c.tend(a)
			c.tendBroker(a)
			c.pursue(a)
			c.turns(a)
			c.judge(a)
		})
	}
	for _, part := range []struct {
		name string
		run  func()
	}{
		{"prices", c.watchPrices},
		{"the bid and the ask", c.readDepth},
		{"the server check", c.watchServer},
		{"the other terminal", c.watchHolder},
		{"the position book", c.readPositions},
		{"the order book", c.readOrders},
		{"the trade book", c.readTrades},
		{"the trading day", c.turnDays},
		{"the loss of the day", c.level},
		{"the loss limit", c.watchLimit},
		{"the strike", c.followMoney},
		{"the setup", c.renumber},
		{"instruments", c.readInstruments},
		{"market hours", c.readTimings},
		{"subscriptions", c.subscribe},
		{"the chart", c.chart.work},
		{"the selection", c.reviewSelection},
		{"questions", c.reviewQuestions},
		{"saving", c.saveDue},
	} {
		c.safely(part.name, part.run)
	}
	c.contracts = slices.DeleteFunc(c.contracts, func(a *contract) bool {
		return a.mode == c.mode && a.idle(c.now) && !slices.ContainsFunc(c.ghosts, func(o *order) bool { return o.key == a.key })
	})
}

// safely runs a part of the work. When it panics, the rest goes on: the stop of
// one position must not depend on another part of the program.
func (c *core) safely(what string, run func()) {
	defer func() {
		if problem := recover(); problem != nil {
			c.broke(what, problem)
		}
	}()
	run()
}

// broke records that a part of the program failed, and turns scalping off.
func (c *core) broke(what string, problem any) {
	c.log.Error("part of the program failed", "in", what, "problem", fmt.Sprint(problem), "stack", string(debug.Stack()))
	c.fault, c.urgent, c.turning = "It was working on "+what, true, nil
	if c.on {
		c.on, c.off, c.changedAt = false, OffFault, c.now
		c.offText = "part of the program failed"
	}
}

// watchServer asks for the mode while it is not certain, and for the name of the
// broker.
func (c *core) watchServer() {
	if (c.mode == trade.ModeUnknown || c.suspect || c.now.Sub(c.modeAt) > modeAging) && !c.now.Before(c.modeAskAt) {
		c.askMode()
	}
	if c.askingBroker || c.now.Before(c.brokerAskAt) {
		return
	}
	c.askingBroker = true
	c.read("broker", brokerLimit, func(ctx context.Context) func() {
		name, err := c.gw.Broker(ctx)
		return func() { c.gotBroker(name, err) }
	}, func() { c.gotBroker("", nil) })
}

// watchHolder looks whether the terminal that trades this account still runs, while
// this one only watches. Its lock goes away with it, however it ends.
func (c *core) watchHolder() {
	if !c.watching() || c.lookingAtHolder || c.now.Sub(c.lookedAtHolder) < holderEvery {
		return
	}
	c.lookingAtHolder, c.lookedAtHolder = true, c.now
	c.read("the lock of the account", holderLimit, func(context.Context) func() {
		holder := c.disk.LookAgain()
		return func() {
			c.lookingAtHolder = false
			if c.holderEnded = holder == nil; !c.holderEnded {
				c.heldBy = holder
			}
		}
	}, func() { c.lookingAtHolder = false })
}

func (c *core) gotBroker(name string, err error) {
	c.askingBroker, c.brokerAskAt = false, c.now.Add(brokerEvery)
	if name == "" {
		c.logError("broker not read", err)
		c.brokerAskAt = c.now.Add(brokerRetry)
		return
	}
	if c.broker != "" && c.broker != name {
		c.turnOff(OffServerLost, "the server is now connected to "+name)
	}
	c.broker = name
}

// handle takes in one command of the trader.
func (c *core) handle(command Command) {
	if c.heldBySwitch(command) {
		return
	}
	switch cmd := command.(type) {
	case SwitchMode:
		c.switchTo(cmd)
	case TurnOn:
		c.turnOn(cmd)
	case TurnOff:
		text := "turned off by you"
		switch cmd.Reason {
		case OffFocusLost:
			text = "this window is no longer in front"
		case OffHeldKey:
			text = "a held key repeats in another way than was measured"
		}
		c.turnOff(cmd.Reason, text)
	case PressEntry:
		c.pressEntry(cmd)
	case ClosePosition:
		c.closePosition(cmd)
	case HalvePosition:
		c.halvePosition(cmd)
	case ReversePosition:
		c.reversePosition(cmd)
	case CloseAll:
		c.closeAll(cmd)
	case CancelAll:
		c.cancelWorking()
	case NextPosition:
		c.nextPosition()
	case MoveStrike:
		c.moveStrike(cmd.Steps)
	case ChooseRight:
		c.setup.right = cmd.Right
	case ChangeLots:
		c.changeLots(cmd.By)
	case SetProtection:
		c.setProtection(cmd)
	case SetEntryCap:
		c.setEntryCap(cmd.Cap)
	case SetLimit:
		c.setLimit(cmd)
	case RaiseLimit:
		c.raiseLimit(cmd)
	case DropRaise:
		c.dropRaise()
	case RemoveLimit:
		c.removeLimit()
	case Choose:
		c.choose(cmd.Symbol, cmd.Exchange, cmd.Expiry, "")
	case Search:
		c.search(cmd.Text)
	case NextExpiry:
		c.nextExpiry()
	case NextProduct:
		c.nextProduct()
	case NextInterval:
		c.chart.nextInterval()
	case ShowChart:
		c.chart.show(cmd.On)
	case Reply:
		c.reply(cmd)
	case Report:
		c.warn("%s", cmd.Text)
	case Quit:
		c.quit()
	}
}

// end is called when the program is told to stop and cannot ask anything. The
// state is saved and positions stay as they are.
func (c *core) end(why string) {
	c.log.Info("ending", "why", why)
	c.turnOff(OffQuitting, "the program is ending")
	for _, a := range c.contracts {
		for _, o := range a.flying() {
			if o.limited() {
				c.cancel(o) // also while the mode is in doubt, since there is no later
			}
		}
	}
	c.ending = true
	c.saveAll()
}

func (c *core) saveAll() {
	c.save(trade.ModeLive)
	c.save(trade.ModeSandbox)
}

// remember changes the saved settings.
func (c *core) remember(change func(*store.Settings)) {
	c.out.saves = append(c.out.saves, newSave("", func() error { return c.disk.UpdateSettings(change) }, func(err error) {
		c.logError("settings not saved", err)
	}))
}
