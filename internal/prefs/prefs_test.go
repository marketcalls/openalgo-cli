package prefs

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/indicator"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

func ref(symbol string) market.Ref { return market.Ref{Exchange: "NSE", Symbol: symbol} }

func names(w Watchlist) string {
	var symbols []string
	for _, r := range w.Symbols {
		symbols = append(symbols, r.Symbol)
	}
	return strings.Join(symbols, "")
}

func TestWatchlistSymbols(t *testing.T) {
	var w Watchlist
	for _, symbol := range []string{"A", "B", "C", "D"} {
		if err := w.Add(ref(symbol)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Add(ref("B")); !errors.Is(err, ErrThere) {
		t.Errorf("adding twice: %v", err)
	}
	if err := w.Add(market.Ref{Exchange: "BSE", Symbol: "B"}); err != nil {
		t.Errorf("the same name on another exchange is another instrument: %v", err)
	}
	w.Remove(market.Ref{Exchange: "BSE", Symbol: "B"})
	for _, step := range []struct {
		symbol string
		by     int
		want   string
	}{
		{"A", 1, "BACD"}, {"D", -2, "BDAC"}, {"B", -1, "BDAC"}, {"C", 5, "BDAC"}, {"B", 9, "DACB"}, {"X", 1, "DACB"},
	} {
		if w.Move(ref(step.symbol), step.by); names(w) != step.want {
			t.Fatalf("moving %s by %d gave %s, want %s", step.symbol, step.by, names(w), step.want)
		}
	}
	w.Remove(ref("X"))
	w.Remove(ref("A"))
	if names(w) != "DCB" {
		t.Errorf("after removing A: %s", names(w))
	}
	for i := len(w.Symbols); i < MaxSymbols; i++ {
		if err := w.Add(ref(fmt.Sprint(i))); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Add(ref("one more")); !errors.Is(err, ErrFull) {
		t.Errorf("a full list took another: %v", err)
	}
}

func TestWatchlists(t *testing.T) {
	p := Default()
	if err := p.RemoveList(); !errors.Is(err, ErrLastList) {
		t.Errorf("the last list was removed: %v", err)
	}
	if err := p.AddList("  Options "); err != nil || p.Watchlist != 1 || p.List().Name != "Options" {
		t.Errorf("AddList: %v, %+v", err, p)
	}
	for _, name := range []string{"", "   ", "options", strings.Repeat("x", MaxName+1)} {
		if err := p.AddList(name); !errors.Is(err, ErrName) || len(p.Watchlists) != 2 || p.Watchlist != 1 {
			t.Errorf("a list called %q: %v, %+v", name, err, p.Watchlists)
		}
	}
	if err := p.Rename("OPTIONS"); err != nil {
		t.Errorf("changing only the letter case: %v", err)
	}
	if err := p.Rename("watchlist"); !errors.Is(err, ErrName) {
		t.Errorf("two lists have the same name: %v", err)
	}
	if err := p.RemoveList(); err != nil || p.Watchlist != 0 || len(p.Watchlists) != 1 {
		t.Errorf("RemoveList: %v, %+v", err, p)
	}
	for i := len(p.Watchlists); i < MaxWatchlists; i++ {
		if err := p.AddList(fmt.Sprint("list ", i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.AddList("one more"); !errors.Is(err, ErrManyLists) {
		t.Errorf("too many lists: %v", err)
	}
	p.Watchlist = 99
	if p.List() != &p.Watchlists[MaxWatchlists-1] {
		t.Error("an index that is too high was not corrected")
	}
	p.Watchlist = 99
	if err := p.RemoveList(); err != nil || len(p.Watchlists) != MaxWatchlists-1 || p.Watchlist != MaxWatchlists-2 {
		t.Errorf("removing with an index that is too high: %v, %d lists, %d shown", err, len(p.Watchlists), p.Watchlist)
	}
}

// Two exchanges can have the same names: a list keeps both, and an expiry that was chosen
// on one is not carried over to the other.
func TestTwoExchangesWithTheSameNames(t *testing.T) {
	p := Default()
	here, there := market.Ref{Exchange: "MCX", Symbol: "SILVER"}, market.Ref{Exchange: "NCO", Symbol: "SILVER"}
	for _, ref := range []market.Ref{here, there} {
		if err := p.List().Add(ref); err != nil {
			t.Fatal(err)
		}
	}
	p.List().Remove(here)
	if !slices.Contains(p.List().Symbols, there) || slices.Contains(p.List().Symbols, here) {
		t.Errorf("the list has %v", p.List().Symbols)
	}
	p.Chain.Show(here)
	p.Chain.Expiry = market.Date{Year: 2027, Month: time.January, Day: 29}
	p.Chain.Show(here)
	if p.Chain.Expiry.IsZero() {
		t.Error("the same underlying loses its expiry")
	}
	p.Chain.Show(there)
	if p.Chain.Underlying != there || !p.Chain.Expiry.IsZero() {
		t.Errorf("the chain is %+v", p.Chain)
	}
}

func TestSortGoesAround(t *testing.T) {
	s, seen := SortOwn, map[Sort]bool{}
	for range 4 {
		seen[s] = true
		s = s.Next()
	}
	if s != SortOwn || len(seen) != 4 {
		t.Errorf("after four presses: %q, saw %v", s, seen)
	}
	if got := Sort("removed").Next(); got != SortOwn {
		t.Errorf("a sort of another version leads to %q", got)
	}
}

func TestCloneSharesNothing(t *testing.T) {
	p := Default()
	p.Channels = []trade.Channel{trade.Slack}
	p.Chart.Indicators = []indicator.Spec{indicator.Default(indicator.SMA)}
	_ = p.List().Add(ref("A"))
	before := fmt.Sprintf("%+v", p)
	c := p.Clone()
	if !reflect.DeepEqual(c, p) {
		t.Fatal("the copy is different")
	}
	c.Channels[0], c.Chart.Indicators[0].Length = trade.Discord, 5
	c.Watchlists[0].Symbols[0], c.Watchlists[0].Name = ref("Z"), "other"
	if fmt.Sprintf("%+v", p) != before {
		t.Error("changing the copy changed the original")
	}
}
