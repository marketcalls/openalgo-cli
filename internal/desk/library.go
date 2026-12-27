package desk

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

const (
	// searchAfter is how long the trader has to stop typing.
	searchAfter = 250 * time.Millisecond
	shortest    = 2  // characters of a search
	maxResults  = 50 // with options, and as many without

	detailRetry   = 5 * time.Second
	detailRetries = time.Minute     // the longest between two tries
	unknownRetry  = 5 * time.Minute // for one that the server does not know
	// loadingRetry comes first, loadingTries times. While the server loads a new list of
	// contracts, for up to a minute, it does not know those that it knew before.
	loadingRetry = 30 * time.Second
	loadingTries = 3
	// listLoads is how long after a login to the broker the server surely has its new
	// list. listBefore is how long before the market opens it has it on any other day.
	listLoads  = 2 * time.Minute
	listBefore = 15 * time.Minute

	hoursEvery = time.Hour
	hoursRetry = 30 * time.Second
	// hoursBack is how many days back the hours are read when they are missing on the
	// days around now. It is longer than any exchange stays closed for its holidays.
	hoursBack = 14
)

// library is what is known about instruments and exchanges.
type library struct {
	instruments map[market.Ref]market.Instrument
	unknown     map[market.Ref]string
	details     map[market.Ref]*detail
	sessions    []market.Session // of the days around today
	days        map[market.Date]*hours
	intervals   Intervals
	search      search
	optionless  map[market.Ref]bool // turned out to have no options
}

// detail is when the details of an instrument were and will be read.
type detail struct {
	day      market.Date // of the last good answer, where it is traded
	sentAt   time.Time   // when that was asked for
	missing  int         // times in a row that the server did not know it
	next     time.Time
	failures int
	job      *job // that has it on its way, or nil
}

// hours is what the server said about one date.
type hours struct {
	sessions []market.Session
	known    bool // it has said something
	next     time.Time
}

// search is the text that is looked for.
type search struct {
	Search
	at time.Time // when the trader has stopped typing
}

func newSearch(text string, at time.Time) search {
	return search{Search: Search{Text: text, Busy: utf8.RuneCountInString(text) >= shortest}, at: at}
}

func newLibrary() library {
	return library{
		instruments: map[market.Ref]market.Instrument{}, unknown: map[market.Ref]string{}, details: map[market.Ref]*detail{},
		days: map[market.Date]*hours{}, optionless: map[market.Ref]bool{},
	}
}

// ---------------------------------------------------------------------------
// Details
// ---------------------------------------------------------------------------

// listedAt returns since when the server has the list of contracts it has now, as far as
// can be told. The lot size or the tick of a contract can be another one in a new list,
// and nothing in the API says when that is there. But the server gets it after the trader
// has logged in to the broker, and at the latest before the market opens.
func (c *core) listedAt(exchange string) (at time.Time) {
	if open := market.LastOpen(c.library.sessions, exchange, c.now.Add(listBefore)); !open.IsZero() && !market.Lookup(exchange).AlwaysOpen {
		at = open.Add(-listBefore)
	}
	if loaded := c.loginAt.Add(listLoads); !c.loginAt.IsZero() && !loaded.After(c.now) {
		at = latest(at, loaded)
	}
	return at
}

// readDetails reads the exact details of what a ticket needs, of what is held, and
// of what is only listed, each at its own pace. They are read once a day, and again when
// the server has a new list. What was known stays until the answer is there.
func (c *core) readDetails() {
	c.readDetail(c.jobs.details, c.needs.Details)
	c.readDetail(c.jobs.heldDetails, c.heldRefs())
	c.readDetail(c.jobs.listDetails, c.needs.Prices)
}

func (c *core) readDetail(j *job, refs []market.Ref) {
	if !c.due(j) {
		return
	}
	for _, ref := range refs {
		today := market.DateOf(c.now, market.Lookup(ref.Exchange).Location)
		d := c.library.details[ref]
		if d == nil {
			d = &detail{}
			c.library.details[ref] = d
		}
		switch {
		case d.day == today && !d.sentAt.Before(c.listedAt(ref.Exchange)), c.now.Before(d.next):
			continue
		case j.lane == LaneIdle && c.chain.has(ref):
			continue // a chain has hundreds, and says enough to list them
		case d.job != nil && d.job.lane <= j.lane:
			continue
		case d.job != nil:
			c.drop(d.job) // it is urgent now
		}
		d.job = j
		var in market.Instrument
		var failure error
		c.ask(j, func(ctx context.Context) error {
			in, failure = c.cfg.Gateway.Instrument(ctx, ref)
			if trade.FailureOf(failure) == trade.FailureNotFound {
				return nil // an answer like any other
			}
			return failure
		}, func(sent time.Time, err error) bool {
			d.job = nil
			switch {
			case err != nil:
				d.next = c.now.Add(min(detailRetry<<min(d.failures, 8), detailRetries))
				d.failures++
			case failure != nil:
				d.missing++
				d.next = c.now.Add(unknownRetry)
				if d.missing <= loadingTries {
					d.next = c.now.Add(loadingRetry)
					if _, known := c.library.instruments[ref]; known {
						break
					}
				}
				c.library.instruments = without(c.library.instruments, ref)
				c.library.unknown = maps.Clone(c.library.unknown)
				c.library.unknown[ref] = failure.Error()
			default:
				c.library.instruments = maps.Clone(c.library.instruments)
				c.library.instruments[ref] = in
				c.library.unknown = without(c.library.unknown, ref)
				d.day, d.sentAt, d.failures, d.missing = today, sent, 0, 0
			}
			return err == nil
		})
		return
	}
}

// without returns the map as it is when the key is not there, or else a copy.
func without[V any](m map[market.Ref]V, ref market.Ref) map[market.Ref]V {
	if _, there := m[ref]; there {
		m = maps.Clone(m)
		delete(m, ref)
	}
	return m
}

// ---------------------------------------------------------------------------
// Market hours and chart intervals
// ---------------------------------------------------------------------------

// readHours reads the sessions of yesterday, today and tomorrow, since a session
// can go on over midnight and the server's date is not known.
//
// The server leaves out an exchange on its holidays, and also one that it has no hours
// for. So on a long weekend the days before tell which of the two it is.
func (c *core) readHours() {
	today := market.DateOf(c.now, time.UTC)
	maps.DeleteFunc(c.library.days, func(date market.Date, _ *hours) bool { return date.Before(today.AddDays(-hoursBack)) })
	known := true
	for _, day := range []int{0, -1, 1} {
		known = c.readHoursOf(c.jobs.hours, today.AddDays(day)) && known
	}
	for day := -2; known && day >= -hoursBack && c.hoursMissing(); day-- {
		if date := today.AddDays(day); c.library.days[date] == nil || !c.library.days[date].known { // the past does not change
			c.readHoursOf(c.jobs.pastHours, date)
		}
	}
}

// hoursMissing reports whether the hours of an exchange on screen are not known.
func (c *core) hoursMissing() bool {
	for ref := range c.refs {
		if c.marketOf(ref.Exchange) == market.MarketUnknown {
			return true
		}
	}
	return false
}

// readHoursOf reads those of one date when it is time to, and reports whether the server
// has said something about it before.
func (c *core) readHoursOf(j *job, date market.Date) (known bool) {
	h := c.library.days[date]
	if h == nil {
		h = &hours{}
		c.library.days[date] = h
	}
	if c.now.Before(h.next) || !c.due(j) {
		return h.known
	}
	var sessions []market.Session
	c.ask(j, func(ctx context.Context) (err error) {
		sessions, err = c.cfg.Gateway.Timings(ctx, date)
		return err
	}, func(_ time.Time, err error) bool {
		if err != nil {
			h.next = c.now.Add(hoursRetry)
			return false
		}
		h.sessions, h.known, h.next = sessions, true, c.now.Add(hoursEvery)
		c.library.sessions = nil
		for _, known := range c.library.days {
			c.library.sessions = append(c.library.sessions, known.sessions...)
		}
		return true
	})
	return h.known
}

func (c *core) readIntervals() {
	if !c.due(c.jobs.intervals) {
		return
	}
	var list []market.Interval
	c.ask(c.jobs.intervals, func(ctx context.Context) (err error) {
		list, err = c.cfg.Gateway.Intervals(ctx)
		return err
	}, func(_ time.Time, err error) bool {
		if err == nil {
			c.library.intervals.List = list
		}
		return err == nil
	})
}

// ---------------------------------------------------------------------------
// Search
// ---------------------------------------------------------------------------

// find begins a new search. The results of the last one go at once, so that none of
// them can be chosen for the new text.
func (c *core) find(text string) {
	text = strings.TrimSpace(text)
	s := &c.library.search
	if text == s.Text && (s.Busy || s.Problem == "") {
		return
	}
	c.drop(c.jobs.find)
	*s = newSearch(text, c.now.Add(searchAfter))
	c.urgent = true
}

func (c *core) readSearch() {
	s := &c.library.search
	if !s.Busy || c.now.Before(s.at) || !c.due(c.jobs.find) {
		return
	}
	text := s.Text
	var found []market.Instrument
	c.ask(c.jobs.find, func(ctx context.Context) (err error) {
		found, err = c.cfg.Gateway.Search(ctx, text, "")
		if trade.FailureOf(err) == trade.FailureNotFound {
			return nil
		}
		return err
	}, func(_ time.Time, err error) bool {
		s.Busy = false
		if err != nil {
			s.Problem = problemOf(err)
			return false
		}
		s.Results = c.library.rank(text, found)
		return true
	})
}

// searchNow says why a search does not end while the server cannot be asked.
func (c *core) searchNow() Search {
	shown := c.library.search.Search
	if shown.Busy && (c.server.Reach == Down || c.server.Reach == Refused) {
		shown.Busy, shown.Problem = false, c.server.Message
	}
	return shown
}

// rank puts the best results first: this very symbol, its options, its contracts, the
// options of names that have the text in them, and the rest in the order of the
// server. Last come the options of the contracts found.
func (l *library) rank(text string, found []market.Instrument) []SearchResult {
	ranks := make([][]SearchResult, 6)
	listed := map[market.Ref]bool{}
	for _, in := range found {
		result := SearchResult{Ref: in.Ref, Instrument: in, Match: in.Match(text)}
		switch result.Match {
		case market.MatchExact:
			ranks[0] = append(ranks[0], result)
		case market.MatchContract:
			ranks[2] = append(ranks[2], result)
		default:
			ranks[4] = append(ranks[4], result)
		}
		// Only a row of the same exchange says where the options are listed.
		options := market.Ref{Exchange: in.Exchange, Symbol: in.Underlying}
		if in.Kind != market.KindFuture && in.Kind != market.KindOption || in.Underlying == "" || listed[options] || l.optionless[options] {
			continue
		}
		listed[options] = true
		chain := SearchResult{Ref: options, Options: true, Match: market.MatchOther}
		switch {
		case strings.EqualFold(in.Underlying, text):
			chain.Match = market.MatchContract
			ranks[1] = append(ranks[1], chain)
		case strings.Contains(in.Underlying, strings.ToUpper(strings.TrimSpace(text))):
			ranks[3] = append(ranks[3], chain)
		default:
			ranks[5] = append(ranks[5], chain)
		}
	}
	// Each kind is limited by itself: a window that is about one of them leaves out the
	// other, and must not end up with nothing.
	chains, others := 0, 0
	return slices.DeleteFunc(slices.Concat(ranks...), func(r SearchResult) bool {
		count := &others
		if r.Options {
			count = &chains
		}
		*count++
		return *count > maxResults
	})
}

// withoutOptions takes an underlying that has no options off the results.
func (l *library) withoutOptions(underlying market.Ref) {
	l.optionless[underlying] = true
	var kept []SearchResult
	for _, result := range l.search.Results {
		if !result.Options || result.Ref != underlying {
			kept = append(kept, result)
		}
	}
	l.search.Results = kept
}
