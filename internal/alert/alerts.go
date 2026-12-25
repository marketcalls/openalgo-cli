package alert

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/savefile"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

const (
	// tickEvery is how often Run looks after everything that no price causes, and
	// also how long a change may wait before it is saved.
	tickEvery = 500 * time.Millisecond
	// lookEvery is how often Run looks whether another window wrote the file.
	lookEvery = 2 * time.Second
	// retryAfter is the pause after the file could not be written.
	retryAfter = 5 * time.Second
	// quietAfter is how long there may be no price of any instrument before the next
	// one counts as a new beginning: the connection was gone, or the computer slept.
	quietAfter = 5 * time.Second
	// confirmAfter is how long the first price of an instrument waits for another one
	// that could correct it.
	confirmAfter = 2 * time.Second
	// marketTime is how long an exchange that is not known yet counts as closed.
	marketTime = 10 * time.Second
)

// Why a message was not sent.
const (
	problemFull   = "not sent: too many messages are waiting"
	problemClosed = "not sent: the terminal was closed first"
	problemCut    = "the terminal was closed before the answer came; it may still arrive"
	problemMuted  = "not sent from this window: another one holds the account"
	problemUser   = "telegram needs your OpenAlgo user name, which is not set yet"
	problemPanic  = "not sent: this program failed"
)

// price is what is known about the price of one instrument.
type price struct {
	last decimal.Decimal
	at   time.Time
	// run is alerts.run at that time. first is true while last is the first price of
	// its run and nothing has confirmed it, and began is when that price came.
	run    int
	first  bool
	began  time.Time
	alerts []*Alert
}

// stands reports whether the first price of a run has waited long enough for another
// one that could correct it.
func (p *price) stands(now time.Time) bool { return now.Sub(p.began) >= confirmAfter }

// exchange is whether prices of an exchange can be new.
type exchange struct {
	closed bool
	since  time.Time // when closed last changed
}

// job is one message on its way.
type job struct {
	id   string // of the alert, or "" for a test
	ring int    // Alert.Rings at that time
	text string
}

type alerts struct {
	cfg  Config
	wake map[trade.Channel]chan struct{}

	snapshot atomic.Pointer[Snapshot]

	mu     sync.Mutex
	list   []*Alert // the newest first
	prices map[market.Ref]*price
	// run counts the times that prices began to arrive, and heard is when the newest
	// one of any instrument did.
	run       int
	heard     time.Time
	exchanges map[string]exchange
	// queues has the messages of each channel. The first one may be on its way.
	queues    map[trade.Channel][]job
	tests     map[trade.Channel]Delivery
	listeners map[chan struct{}]bool

	// saved is the list as this window last saved or read it, and changed is true
	// when there may be something to save.
	saved   []Alert
	changed bool
	retryAt time.Time
	seen    savefile.Stamp
	// reading and writing are the two halves of Snapshot.Problem.
	reading, writing string
	// leave is true when the file must not be written.
	leave bool
}

// Open returns the alerts saved in a file. A file that cannot be read is moved
// aside, and Snapshot.Problem says where; the terminal then starts without alerts.
func Open(cfg Config) Alerts {
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	a := &alerts{
		cfg: cfg, wake: map[trade.Channel]chan struct{}{}, prices: map[market.Ref]*price{}, exchanges: map[string]exchange{},
		queues: map[trade.Channel][]job{}, tests: map[trade.Channel]Delivery{}, listeners: map[chan struct{}]bool{},
	}
	for _, channel := range trade.Channels() {
		a.wake[channel] = make(chan struct{}, 1)
	}
	a.snapshot.Store(&Snapshot{Since: time.Now(), Muted: !cfg.Deliver})

	_ = os.MkdirAll(filepath.Dir(cfg.File), 0o700) // saving says when this failed
	a.seen = savefile.Look(cfg.File)
	data, err := savefile.Read(cfg.File)
	if !errors.Is(err, fs.ErrNotExist) {
		lost := 0
		if err == nil {
			a.saved, lost, err = decode(data)
		}
		a.reading, a.leave = a.judge(lost, err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.replace(a.saved)
	if cfg.Deliver { // no other window is sending these
		for _, alert := range a.list {
			a.unsent(alert, problemCut)
		}
	}
	a.publish()
	return a
}

// judge says what is wrong with a file that was read, and keeps it under another
// name if so. leave is true when the file must not be written.
func (a *alerts) judge(lost int, err error) (problem string, leave bool) {
	name := filepath.Base(a.cfg.File)
	switch {
	case errors.Is(err, errNewer):
		return name + " was written by a newer version of this program. Changes made here are not saved.", true
	case err != nil:
		problem = fmt.Sprintf("%s could not be read (%s), so there are no alerts from before.", name, savefile.Reason(err))
	case lost > 0:
		problem = fmt.Sprintf("%d of the alerts in %s could not be read.", lost, name)
	default:
		return "", false
	}
	problem, kept := savefile.SetAside(a.cfg.File, problem, err != nil)
	return problem, !kept
}

func (a *alerts) Snapshot() *Snapshot { return a.snapshot.Load() }

func (a *alerts) Listen() (changed <-chan struct{}, stop func()) {
	listener := make(chan struct{}, 1)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.listeners[listener] = true
	return listener, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		delete(a.listeners, listener)
	}
}

// publish makes a new snapshot. The lock is held.
func (a *alerts) publish() {
	before := a.snapshot.Load()
	next := *before
	next.Seq++
	next.Alerts, next.Tests = a.values(), maps.Clone(a.tests)
	next.Problem = strings.TrimSpace(a.reading + " " + a.writing)
	a.snapshot.Store(&next)
	for listener := range a.listeners {
		select {
		case listener <- struct{}{}:
		default:
		}
	}
}

// values copies the list. What is behind the slices of an alert never changes. The
// lock is held.
func (a *alerts) values() []Alert {
	list := make([]Alert, 0, len(a.list))
	for _, alert := range a.list {
		list = append(list, *alert)
	}
	return list
}

// replace puts another list in place. The lock is held.
func (a *alerts) replace(list []Alert) {
	silent := map[string]bool{}
	for _, alert := range a.list {
		silent[alert.ID] = alert.Silent
	}
	a.list = nil
	for _, p := range a.prices {
		p.alerts = nil
	}
	for _, alert := range list {
		alert.Silent = silent[alert.ID]
		a.list = append(a.list, &alert)
		p := a.price(alert.Ref)
		p.alerts = append(p.alerts, &alert)
	}
}

// price returns what is known about an instrument. The lock is held.
func (a *alerts) price(ref market.Ref) *price {
	p, there := a.prices[ref]
	if !there {
		p = &price{}
		a.prices[ref] = p
	}
	return p
}

// find returns the alert with this id, or nil. The lock is held.
func (a *alerts) find(id string) *Alert {
	if i := slices.IndexFunc(a.list, func(alert *Alert) bool { return alert.ID == id }); i >= 0 {
		return a.list[i]
	}
	return nil
}

// touch says that there is something to save and to show. The lock is held.
func (a *alerts) touch() {
	a.changed = true
	a.publish()
}

func (a *alerts) Price(ref market.Ref, last decimal.Decimal, at time.Time) {
	if !last.IsPositive() {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	// Without Round(0) this would use the clock that stands still while the computer
	// sleeps.
	now := time.Now().Round(0)
	at = at.Round(0)
	if now.Sub(at) > desk.StaleAfter {
		return
	}
	if at.Sub(a.heard) > quietAfter || a.heard.Sub(now) > quietAfter { // or the clock was set back
		a.run++
		a.heard = at
	}
	p := a.price(ref)
	if p.run == a.run && at.Before(p.at) {
		return
	}
	if at.After(a.heard) {
		a.heard = at
	}
	same := p.last.Equal(last)
	if p.run != a.run {
		p.first, p.began = true, at
	} else if !same {
		p.first = false // the same price is no news: many servers send each one twice
	}
	p.last, p.at, p.run = last, at, a.run
	if len(p.alerts) == 0 || p.first || same && a.closed(ref.Exchange) {
		return
	}
	a.evaluate(p)
}

// closed reports whether an exchange is closed, as far as is known. The lock is
// held.
func (a *alerts) closed(code string) bool {
	if a.cfg.Market == nil {
		return false
	}
	e, asked := a.exchanges[code]
	return !asked || e.closed
}

// evaluate gives a live price to the alerts of its instrument. The lock is held.
func (a *alerts) evaluate(p *price) {
	news := false
	for _, alert := range p.alerts {
		state, heading := alert.State, alert.Heading
		if alert.take(p.last) {
			alert.RangAt = saved(p.at)
			a.queue(alert)
			news = true
		}
		news = news || alert.State != state || alert.Heading != heading
	}
	if news {
		a.touch()
	}
}

func (a *alerts) Add(draft Draft) (string, error) {
	alert, err := draft.alert()
	if err != nil {
		return "", err
	}
	now := time.Now()
	alert.ID, alert.CreatedAt = strings.ToLower(rand.Text()[:12]), saved(now)

	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.list) >= MaxAlerts {
		return "", ErrTooMany
	}
	if p := a.price(alert.Ref); p.last.IsPositive() && (!p.first || p.stands(now)) && now.Sub(p.at) <= SilentAfter {
		if after := alert; after.take(p.last) {
			return "", ErrReached
		}
		alert.rest(p.last)
	}
	a.replace(slices.Insert(a.values(), 0, alert))
	a.touch()
	return alert.ID, nil
}

func (a *alerts) Remove(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.find(id) != nil {
		a.replace(slices.DeleteFunc(a.values(), func(alert Alert) bool { return alert.ID == id }))
		a.touch()
	}
}

func (a *alerts) Rearm(id string, last decimal.Decimal) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	alert := a.find(id)
	if alert == nil {
		return ErrGone
	}
	if alert.State != Rang {
		return nil // it waits already
	}
	next := *alert
	next.State, next.Heading, next.Seen, next.Deliveries = Waiting, "", false, nil
	next.RangAt, next.RangPrice = time.Time{}, decimal.Zero
	if last.IsPositive() {
		if next.Percent.IsPositive() {
			next.Base = last
			if err := next.settle(); err != nil {
				return err
			}
		} else if next.Direction != Crosses {
			direction, known := DirectionFrom(last, next.Level)
			if !known {
				return ErrReached
			}
			next.Direction = direction
		}
		next.rest(last)
	}
	*alert = next
	a.touch()
	return nil
}

func (a *alerts) Dismiss(id string) { a.dismiss(func(alert *Alert) bool { return alert.ID == id }) }

func (a *alerts) DismissAll() { a.dismiss(func(*Alert) bool { return true }) }

func (a *alerts) dismiss(which func(*Alert) bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	news := false
	for _, alert := range a.list {
		if !alert.RangAt.IsZero() && !alert.Seen && which(alert) {
			alert.Seen, news = true, true
		}
	}
	if news {
		a.touch()
	}
}

// Run implements Alerts.
func (a *alerts) Run(ctx context.Context) error {
	var senders sync.WaitGroup
	for _, channel := range trade.Channels() {
		senders.Go(func() { a.deliver(ctx, channel) })
	}
	ticker := time.NewTicker(tickEvery)
	defer ticker.Stop()
	for looked := time.Now(); ; {
		a.protect("looking after the alerts", func() {
			a.askMarkets()
			a.tick()
			look := time.Since(looked) >= lookEvery
			if look {
				looked = time.Now()
			}
			if err := a.sync(look); err != nil {
				a.cfg.Log.Warn("alerts not saved", "error", err)
			}
		})
		select {
		case <-ticker.C:
		case <-ctx.Done():
			senders.Wait()
			a.stop()
			err := a.sync(true)
			a.mu.Lock()
			defer a.mu.Unlock()
			if a.leave && a.changed {
				return errors.New(a.reading)
			}
			return err
		}
	}
}

// protect keeps a panic from ending the program: other parts of it may be waiting
// for the answer to an order.
func (a *alerts) protect(doing string, do func()) {
	defer func() {
		if r := recover(); r != nil {
			a.cfg.Log.Error("panic while "+doing, "panic", r)
		}
	}()
	do()
}

// askMarkets finds out which exchanges with an alert are open.
func (a *alerts) askMarkets() {
	if a.cfg.Market == nil {
		return
	}
	now := time.Now()
	started := a.Snapshot().Since
	for _, alert := range a.Snapshot().Alerts {
		code := alert.Exchange
		state := a.cfg.Market(code)
		// The hours are read after the start, and until then the prices can be those
		// of the day before.
		closed := state == market.MarketClosed || state == market.MarketUnknown && now.Sub(started) < marketTime
		a.mu.Lock()
		if e, asked := a.exchanges[code]; !asked || e.closed != closed {
			a.exchanges[code] = exchange{closed, now}
		}
		a.mu.Unlock()
	}
}

// tick does what is due without a new price.
func (a *alerts) tick() {
	now := time.Now().Round(0)
	a.mu.Lock()
	defer a.mu.Unlock()
	news := false
	for _, alert := range a.values() {
		p := a.price(alert.Ref)
		age, closed := now.Sub(p.at), a.closed(alert.Exchange)
		if p.first && !closed && p.stands(now) && age <= SilentAfter {
			p.first = false // nothing has corrected it
			a.evaluate(p)
		}
		since := newest(now, p.at, alert.CreatedAt, a.snapshot.Load().Since, a.exchanges[alert.Exchange].since)
		current := a.find(alert.ID)
		silent := current.watches() && !closed && now.Sub(since) > SilentAfter
		if current.Silent != silent {
			current.Silent, news = silent, true
		}
	}
	if news {
		a.publish()
	}
}

// newest returns the newest of these times. One after now does not count: the clock
// was set back since.
func newest(now time.Time, times ...time.Time) time.Time {
	var newest time.Time
	for _, t := range times {
		if t.After(newest) && !t.After(now) {
			newest = t
		}
	}
	return newest
}

// sync writes what has changed here and takes over what has changed in the file.
// With look set it reads the file even if nothing has changed here.
func (a *alerts) sync(look bool) error {
	a.mu.Lock()
	if a.leave {
		defer a.mu.Unlock()
		return nil
	}
	mine, base, leave := a.values(), a.saved, false
	due := a.changed && !time.Now().Before(a.retryAt) || look && !savefile.Look(a.cfg.File).Same(a.seen)
	if due {
		a.changed = false
	}
	a.mu.Unlock()
	if !due {
		return nil
	}

	merged, reading := mine, ""
	seen := savefile.Look(a.cfg.File)
	err := savefile.Change(a.cfg.File, func(old []byte) ([]byte, error) {
		if old != nil {
			theirs, lost, err := decode(old)
			if lost > 0 {
				base = nil // one that is missing was not removed
			}
			if err == nil {
				merged = merge(base, mine, theirs)
			}
			if reading, leave = a.judge(lost, err); leave {
				return nil, errors.New(reading)
			}
		}
		data := encode(merged)
		if string(data) == string(old) {
			return nil, nil
		}
		return data, nil
	})

	a.mu.Lock()
	defer a.mu.Unlock()
	a.leave = leave
	a.reading = cmp.Or(reading, a.reading)
	before := a.writing
	a.writing = ""
	switch {
	case leave:
		a.changed = !sameList(mine, base)
		a.publish()
		return err
	case err != nil:
		a.writing = fmt.Sprintf("%s could not be saved: %s.", filepath.Base(a.cfg.File), savefile.Reason(err))
		a.changed, a.retryAt = true, time.Now().Add(retryAfter)
		if a.writing != before {
			a.publish()
		}
		return errors.New(a.writing)
	}
	// More may have changed here in the meantime.
	now := a.values()
	next := merge(mine, now, merged)
	a.saved, a.seen = merged, seen
	if sameList(next, now) {
		a.changed = a.changed || !sameList(next, merged)
		if reading != "" || before != "" {
			a.publish()
		}
		return nil
	}
	rings := map[string]int{}
	for _, alert := range now {
		rings[alert.ID] = alert.Rings
	}
	a.replace(next)
	for _, alert := range a.list {
		// It rang in the other window and not yet in this one, which sends for both.
		if alert.Rings > rings[alert.ID] && len(alert.Deliveries) == 0 {
			a.queue(alert)
		}
	}
	a.changed = a.changed || !sameList(a.values(), merged)
	a.publish()
	return nil
}
