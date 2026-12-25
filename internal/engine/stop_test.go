package engine

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/shopspring/decimal"
)

func offset(text string) market.Offset {
	o, err := market.ParseOffset(text)
	if err != nil {
		panic(err)
	}
	return o
}

func protection(stop, target, trail string) market.Protection {
	return market.Protection{Stop: offset(stop), Target: offset(target), Trail: offset(trail)}
}

// testdata/trailing.json was made by testdata/trailing.py from the server's own
// services/risk/position.py in its continuous mode.
func TestTrailingMatchesTheServer(t *testing.T) {
	raw, err := os.ReadFile("testdata/trailing.json")
	if err != nil {
		t.Fatal(err)
	}
	var walks []struct {
		Long                       bool
		Entry, Stop, Target, Trail string
		Steps                      []string
	}
	if err := json.Unmarshal(raw, &walks); err != nil {
		t.Fatal(err)
	}
	names := map[hit]string{hitNothing: "-", hitStop: "sl", hitTarget: "target"}
	prices, hits := 0, map[hit]int{}
	for i, walk := range walks {
		entry := dec(walk.Entry)
		s := store.Stop{
			Long: walk.Long, StopPrice: optional(walk.Stop), TargetPrice: optional(walk.Target),
			TrailPoints: optional(walk.Trail),
		}
		for n, step := range walk.Steps {
			want := strings.Fields(step)
			var got hit
			s, got = judge(s, entry, dec(want[0]))
			if !s.StopPrice.Equal(optional(want[1])) || !s.Best.Equal(optional(want[2])) || names[got] != want[3] {
				t.Fatalf("walk %d (long %v, entry %s, trail %s) price %d, %s: stop %s best %s hit %q, the server says %s",
					i, walk.Long, walk.Entry, walk.Trail, n+1, want[0], s.StopPrice, s.Best, names[got], step)
			}
			prices++
			hits[got]++
		}
	}
	if prices < 2000 || hits[hitStop] < 50 || hits[hitTarget] < 5 {
		t.Errorf("the reference walks are too few: %d prices, %v", prices, hits)
	}
}

func TestLevelsFromEntry(t *testing.T) {
	tests := []struct {
		name                          string
		long                          bool
		p                             market.Protection
		entry, stop, target, distance string
	}{
		{"long in points", true, protection("10", "20", "5"), "100", "90", "120", "5"},
		{"short in points", false, protection("10", "20", "5"), "100", "110", "80", "5"},
		{"long in percent", true, protection("5%", "10%", "2%"), "200", "190", "220", "4"},
		{"nothing set means nothing exists", true, market.Protection{}, "100", "0", "0", "0"},
		{"target without a stop leaves no stop at entry", true, protection("", "20", ""), "100", "0", "120", "0"},
		{"a stop further away than the price cannot be reached", true, protection("10", "", ""), "8", "0", "0", "0"},
		{"a target below zero cannot be reached", false, protection("", "20", ""), "8", "0", "0", "0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := levels(tt.long, tt.p, dec(tt.entry))
			if !got.StopPrice.Equal(dec(tt.stop)) || !got.TargetPrice.Equal(dec(tt.target)) || !got.TrailPoints.Equal(dec(tt.distance)) {
				t.Errorf("stop %s target %s trail %s, want %s %s %s", got.StopPrice, got.TargetPrice, got.TrailPoints, tt.stop, tt.target, tt.distance)
			}
			if !got.Best.Equal(dec(tt.entry)) || got.Long != tt.long || got.Protection != tt.p {
				t.Errorf("the rest of the stop is wrong: %+v", got)
			}
		})
	}
}

func TestAddingToAPositionNeverLoosensItsStop(t *testing.T) {
	tests := []struct {
		name          string
		long          bool
		first, second string // the average entry before and after adding
		trailed       string // a stop the trail has moved to, or ""
		want          string
	}{
		{"long, added higher: tighter", true, "100", "105", "", "95"},
		{"long, added lower: stays", true, "100", "95", "", "90"},
		{"long, trailed beyond the new level: stays", true, "100", "105", "98", "98"},
		{"short, added lower: tighter", false, "100", "95", "", "105"},
		{"short, added higher: stays", false, "100", "105", "", "110"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := levels(tt.long, protection("10", "20", ""), dec(tt.first))
			if tt.trailed != "" {
				s.StopPrice = dec(tt.trailed)
			}
			got := added(s, dec(tt.second))
			if !got.StopPrice.Equal(dec(tt.want)) {
				t.Errorf("stop %s, want %s", got.StopPrice, tt.want)
			}
			if target := levels(tt.long, protection("", "20", ""), dec(tt.second)).TargetPrice; !got.TargetPrice.Equal(target) {
				t.Errorf("target %s, want it from the new average: %s", got.TargetPrice, target)
			}
		})
	}
}

func TestStopWinsWhenBothAreReached(t *testing.T) {
	s := store.Stop{Long: true, StopPrice: dec("100"), TargetPrice: dec("90"), Best: dec("95")}
	if _, got := judge(s, dec("95"), dec("95")); got != hitStop {
		t.Errorf("hit %v, want the stop", got)
	}
}

func TestAStopNeverMovesAway(t *testing.T) {
	s := levels(true, protection("10", "", "5"), dec("100"))
	last := s.StopPrice
	for _, price := range []string{"103", "110", "106", "108", "120", "116"} {
		s, _ = judge(s, dec("100"), dec(price))
		if s.StopPrice.LessThan(last) {
			t.Fatalf("at %s the stop moved away, from %s to %s", price, last, s.StopPrice)
		}
		last = s.StopPrice
	}
	if !last.Equal(decimal.NewFromInt(115)) {
		t.Errorf("stop %s, want 115", last)
	}
}
