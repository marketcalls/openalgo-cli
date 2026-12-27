package desk

import (
	"cmp"
	"slices"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/stream"
)

// Needs is what is on screen. Each panel returns its own, and Merge makes one of
// them. Naming something costs a subscription or a request, so a table names only
// the rows it shows, plus a few beside them.
type Needs struct {
	// Prices wants last, bid and ask of these, in Snapshot.Prices.
	Prices []market.Ref
	// Alerts are the instruments that a waiting alert needs. Merge adds them to
	// Prices, before all others. When prices must be asked for instead of streamed,
	// they come right after what a ticket is about and what is held.
	Alerts []market.Ref
	// Depth wants the order book of these, in Snapshot.Depth. At most MaxDepth.
	Depth []market.Ref
	// Charts wants these, in Snapshot.Charts. At most MaxCharts.
	Charts []ChartKey
	// Chain wants one option chain. The prices of its contracts are only live for
	// those also named in Prices.
	Chain *ChainNeed
	// Details wants the exact instrument, with its freeze quantity, in
	// Snapshot.Instruments. Each is read once a day, the first one first, and before
	// anything that is only shown: name here what the next key can trade, and no whole
	// list. Everything named in Prices is read too, but later.
	Details []market.Ref
	Topics  Topic
	// Strategy wants the runs and events of one strategy, or 0 for none.
	Strategy int64
	// Closely reads the position book every second instead of every three, and keeps big
	// reads of the option chain away. Set it while a ticket is open or an order has no
	// answer yet.
	Closely bool
}

// The most of each that Merge lets through. The first ones win.
const (
	MaxDepth  = 2
	MaxCharts = 4
	// MaxPrices is far below what the server can subscribe, and more than any
	// screen can show.
	MaxPrices = 400
)

// ChartKey names one chart. It is comparable.
type ChartKey struct {
	market.Ref
	// Interval is the server's code, such as "5m" or "D".
	Interval string
}

// ChainNeed names one option chain. It is comparable.
type ChainNeed struct {
	// Underlying holds the exchange of the options and the bare name, such as NFO
	// and NIFTY. It is what SearchResult.Ref holds when Options is true.
	Underlying market.Ref
	// Expiry is the one wanted. Zero, or one that has passed, is the nearest.
	Expiry market.Date
	// Strikes is how many to read on each side of the money, from 1 to 50.
	Strikes int
	// All wants every strike that the expiry has. Those far from the money have no Greeks.
	// Strikes is then not used.
	All bool
}

// Merge makes one list from those of all panels on screen: without doubles, in a
// fixed order, and within the limits. When two want different chains or
// strategies, the first one wins; pass the focused panel first. The details keep the
// order of the panels, so that those of an open ticket are read first. The result is
// the same whenever the same panels want the same things, so it can be compared with
// Equal.
func Merge(needs ...Needs) Needs {
	var all Needs
	for _, n := range needs {
		all.Prices = append(all.Prices, n.Prices...)
		all.Alerts = append(all.Alerts, n.Alerts...)
		all.Depth = append(all.Depth, n.Depth...)
		all.Charts = append(all.Charts, n.Charts...)
		all.Details = append(all.Details, n.Details...)
		all.Topics |= n.Topics
		all.Closely = all.Closely || n.Closely
		if all.Chain == nil {
			all.Chain = n.Chain
		}
		if all.Strategy == 0 {
			all.Strategy = n.Strategy
		}
	}
	all.Prices = limited(slices.Concat(all.Alerts, all.Prices), MaxPrices, compareRefs)
	all.Alerts = limited(all.Alerts, MaxPrices, compareRefs)
	all.Depth = limited(all.Depth, MaxDepth, compareRefs)
	all.Details = limited(all.Details, MaxPrices, nil)
	all.Charts = limited(all.Charts, MaxCharts, compareCharts)
	return all
}

// limited keeps the first of each value, at most limit of them, and sorts them unless
// compare is nil.
func limited[T comparable](values []T, limit int, compare func(a, b T) int) []T {
	seen := make(map[T]bool, len(values))
	var kept []T
	for _, v := range values {
		if !seen[v] && len(kept) < limit {
			seen[v] = true
			kept = append(kept, v)
		}
	}
	if compare != nil {
		slices.SortFunc(kept, compare)
	}
	return kept
}

func compareRefs(a, b market.Ref) int {
	return cmp.Or(cmp.Compare(a.Exchange, b.Exchange), cmp.Compare(a.Symbol, b.Symbol))
}

func compareCharts(a, b ChartKey) int {
	return cmp.Or(compareRefs(a.Ref, b.Ref), cmp.Compare(a.Interval, b.Interval))
}

// Equal reports whether two merged lists want the same.
func (n Needs) Equal(other Needs) bool {
	sameChain := n.Chain == other.Chain || n.Chain != nil && other.Chain != nil && *n.Chain == *other.Chain
	return sameChain && n.Topics == other.Topics && n.Strategy == other.Strategy && n.Closely == other.Closely &&
		slices.Equal(n.Prices, other.Prices) && slices.Equal(n.Alerts, other.Alerts) && slices.Equal(n.Depth, other.Depth) &&
		slices.Equal(n.Charts, other.Charts) && slices.Equal(n.Details, other.Details)
}

// Subscriptions is what the price connection must carry for these needs: the
// order book for Depth, quotes for everything else.
func (n Needs) Subscriptions() []stream.Subscription {
	var wanted []stream.Subscription
	for _, ref := range n.Depth {
		wanted = append(wanted, stream.Subscription{Ref: ref, Level: stream.ModeDepth})
	}
	for _, ref := range n.Prices {
		wanted = append(wanted, stream.Subscription{Ref: ref, Level: stream.ModeQuote})
	}
	for _, key := range n.Charts {
		wanted = append(wanted, stream.Subscription{Ref: key.Ref, Level: stream.ModeQuote})
	}
	return wanted
}
