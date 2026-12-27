package desk

import (
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/shopspring/decimal"
)

var (
	refA = market.Ref{Exchange: "NSE", Symbol: "A"}
	refB = market.Ref{Exchange: "NSE", Symbol: "B"}
	refC = market.Ref{Exchange: "CRYPTO", Symbol: "C"}
)

func TestMerge(t *testing.T) {
	first := &ChainNeed{Underlying: market.Ref{Exchange: "NFO", Symbol: "ONE"}, Strikes: 10}
	second := &ChainNeed{Underlying: market.Ref{Exchange: "NFO", Symbol: "TWO"}, Strikes: 10}
	got := Merge(
		Needs{Prices: []market.Ref{refB, refA}, Topics: TopicFunds, Chain: first},
		Needs{
			Prices: []market.Ref{refA, refC}, Depth: []market.Ref{refA}, Topics: TopicOrders, Chain: second, Strategy: 7,
			Charts: []ChartKey{{refA, "5m"}, {refA, "1m"}, {refA, "5m"}}, Closely: true,
		},
	)
	want := Needs{
		Prices: []market.Ref{refC, refA, refB}, Depth: []market.Ref{refA}, Topics: TopicFunds | TopicOrders, Chain: first, Strategy: 7,
		Charts: []ChartKey{{refA, "1m"}, {refA, "5m"}}, Closely: true,
	}
	if !got.Equal(want) {
		t.Errorf("Merge = %+v, want %+v", got, want)
	}
	if !got.Topics.Has(TopicOrders) || got.Topics.Has(TopicOrders|TopicGTTs) {
		t.Errorf("Has is wrong for %b", got.Topics)
	}
}

// The ticket on top is the first panel, and its contract must not wait for a row of a
// list below it.
func TestMergeKeepsTheOrderOfDetails(t *testing.T) {
	got := Merge(Needs{Details: []market.Ref{refB}}, Needs{Details: []market.Ref{refC, refA, refB}}).Details
	if want := []market.Ref{refB, refC, refA}; !slices.Equal(got, want) {
		t.Errorf("the details are read in the order %v, want %v", got, want)
	}
}

func TestMergeKeepsTheFirstOnesWithinTheLimits(t *testing.T) {
	var many Needs
	for i := range MaxPrices + 10 {
		ref := market.Ref{Exchange: "NSE", Symbol: fmt.Sprintf("S%04d", i)}
		many.Prices, many.Depth = append(many.Prices, ref), append(many.Depth, ref)
		many.Charts = append(many.Charts, ChartKey{ref, "1m"})
	}
	got := Merge(Needs{Depth: []market.Ref{refA}}, many)
	if len(got.Prices) != MaxPrices || len(got.Charts) != MaxCharts || len(got.Depth) != MaxDepth {
		t.Errorf("got %d prices, %d charts, %d depth", len(got.Prices), len(got.Charts), len(got.Depth))
	}
	if got.Depth[0] != refA {
		t.Errorf("the first panel lost its depth: %v", got.Depth)
	}
	// An alert that waits is never crowded out, whoever asks first.
	if got = Merge(many, Needs{Alerts: []market.Ref{refC}}); len(got.Prices) != MaxPrices || !slices.Contains(got.Prices, refC) || !slices.Equal(got.Alerts, []market.Ref{refC}) {
		t.Errorf("the waiting alert is lost: %d prices, alerts %v", len(got.Prices), got.Alerts)
	}
}

func TestEqual(t *testing.T) {
	base := func() Needs {
		return Merge(Needs{Prices: []market.Ref{refA}, Chain: &ChainNeed{Strikes: 10}, Topics: TopicFunds})
	}
	if !base().Equal(base()) {
		t.Error("two equal needs are not Equal")
	}
	for name, change := range map[string]func(*Needs){
		"price": func(n *Needs) { n.Prices = nil }, "depth": func(n *Needs) { n.Depth = []market.Ref{refA} },
		"chart":  func(n *Needs) { n.Charts = []ChartKey{{refA, "1m"}} },
		"detail": func(n *Needs) { n.Details = []market.Ref{refA} },
		"chain":  func(n *Needs) { n.Chain.Strikes++ }, "no chain": func(n *Needs) { n.Chain = nil },
		"topic": func(n *Needs) { n.Topics = 0 }, "strategy": func(n *Needs) { n.Strategy = 1 },
		"closely": func(n *Needs) { n.Closely = true }, "alert": func(n *Needs) { n.Alerts = []market.Ref{refA} },
	} {
		changed := base()
		change(&changed)
		if base().Equal(changed) {
			t.Errorf("a different %s was not noticed", name)
		}
	}
	if fields := reflect.TypeFor[Needs]().NumField(); fields != 9 {
		t.Errorf("Needs has %d fields: teach Merge, Equal and this test about the new one", fields)
	}
}

func TestSubscriptions(t *testing.T) {
	needs := Needs{Prices: []market.Ref{refA, refB}, Depth: []market.Ref{refA}, Charts: []ChartKey{{refC, "1m"}}}
	want := []stream.Subscription{
		{Ref: refA, Level: stream.ModeDepth},
		{Ref: refA, Level: stream.ModeQuote},
		{Ref: refB, Level: stream.ModeQuote},
		{Ref: refC, Level: stream.ModeQuote},
	}
	if got := needs.Subscriptions(); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestChange(t *testing.T) {
	d := decimal.RequireFromString
	for _, test := range []struct {
		last, before    decimal.Decimal
		points, percent string
		ok              bool
	}{
		{d("1187.75"), d("1165.7"), "22.05", "1.89", true},
		{d("0.0040"), d("0.0050"), "-0.001", "-20", true},
		{d("10"), decimal.Zero, "0", "0", false},
		{decimal.Zero, d("10"), "0", "0", false},
	} {
		points, percent, ok := Price{Last: test.last, Close: test.before}.Change()
		if ok != test.ok || !points.Equal(d(test.points)) || !percent.Equal(d(test.percent)) {
			t.Errorf("%s from %s: %s, %s%%, %t", test.last, test.before, points, percent, ok)
		}
	}
}
