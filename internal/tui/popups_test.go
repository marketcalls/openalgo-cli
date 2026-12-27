package tui

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/market"
)

const backspace = "\x7f"

// typed sends each letter as a press of its own.
func typed(text string) (steps []any) {
	for _, r := range text {
		steps = append(steps, string(r), 60*ms)
	}
	return steps
}

func results(text string, list ...engine.SearchResult) func(*session) {
	return func(s *session) {
		s.fake.change(func(s *engine.Snapshot) { s.Search.Text, s.Search.Results = text, list })
	}
}

func TestWindows(t *testing.T) {
	const pause = 500 * ms
	gold := engine.SearchResult{Symbol: "GOLD", Exchange: "MCX", Options: true, Match: market.MatchExact}
	goldOther := engine.SearchResult{Symbol: "GOLD", Exchange: "OTHER", Match: market.MatchExact}
	goldM := engine.SearchResult{Symbol: "GOLDM", Exchange: "MCX", Options: true, Match: market.MatchOther}
	goldFuture := engine.SearchResult{Symbol: "GOLD05FEB27FUT", Exchange: "MCX", Match: market.MatchContract}
	closed := func(s *session) {
		s.fake.change(func(s *engine.Snapshot) { s.Positions, s.Selected = nil, market.Key{} })
	}
	callProtect := "protect NIFTY29DEC2624500CE "

	tests := []struct {
		name  string
		snap  engine.Snapshot
		steps []any
		want  []string
		shows string // on screen at the end
	}{
		{"stops, saved", optionsScene(), join("s", pause, enter, pause), []string{callProtect + "SL 10 TGT 20 TRAIL 10"}, ""},
		{"stops, changed", optionsScene(), join("s", pause, times(2, backspace, 50*ms), typed("7.5"), down, 50*ms, times(2, backspace, 50*ms), typed("15%"), enter, pause), []string{callProtect + "SL 7.5 TGT 15% TRAIL 10"}, ""},
		{"stops, typed over", optionsScene(), join("s", pause, typed("5"), down, 50*ms, typed("30"), up, 50*ms, typed("%"), enter, pause), []string{callProtect + "SL 5% TGT 30 TRAIL 10"}, ""},
		{"stops, corrected and typed on", optionsScene(), join("s", pause, backspace, 50*ms, typed("2"), enter, pause), []string{callProtect + "SL 12 TGT 20 TRAIL 10"}, ""},
		{"stops, off", optionsScene(), join("s", pause, times(3, backspace, 50*ms), up, 50*ms, times(3, backspace, 50*ms), enter, pause), []string{callProtect + "SL  TGT 20 TRAIL "}, ""},
		{"stops, pasted", optionsScene(), join("s", pause, pasteOn+" 12.5\n"+pasteOff, pause, down, 50*ms, pasteOn+"15 %"+pasteOff, pause, enter, pause), []string{callProtect + "SL 12.5 TGT 15% TRAIL 10"}, ""},
		{"stops, a long number typed", optionsScene(), join("s", pause, typed("12345.678901"), pause), nil, "no room for a number that long"},
		{"stops, for new entries", optionsScene(), join("s", pause, tab, pause, backspace, 50*ms, enter, pause), []string{"protect  SL 1 TGT 20 TRAIL 10"}, ""},
		{"stops, not a number", optionsScene(), join("s", pause, typed(".."), enter, pause), nil, "STOP, TARGET AND TRAIL"},
		{"stops, not possible", optionsScene(), join("s", pause, times(2, backspace, 50*ms), typed("150%"), enter, pause), nil, "STOP, TARGET AND TRAIL"},
		{"stops, the position is gone", optionsScene(), join("s", pause, closed, pause, enter, pause), nil, "this position is closed"},
		{"stops, cancelled", offScene(), join("s", pause, typed("9"), esc, pause), nil, ""},

		{"search", offScene(), join("/", pause, typed("gold"), pause, results("GOLD", gold, goldM), pause, enter, pause), []string{"search GOLD", "open MCX:GOLD"}, ""},
		{"search, only longer names", offScene(), join("/", pause, typed("gold"), pause, results("GOLD", goldM, goldFuture), pause, enter, pause), []string{"search GOLD"}, "OPEN A SYMBOL"},
		{"search, the same name twice", offScene(), join("/", pause, typed("gold"), pause, results("GOLD", gold, goldOther), pause, enter, pause), []string{"search GOLD"}, "OPEN A SYMBOL"},
		{"search, selected", offScene(), join("/", pause, typed("gold"), pause, results("GOLD", gold, goldM), pause, down, 50*ms, down, 50*ms, enter, pause), []string{"search GOLD", "open MCX:GOLDM"}, ""},
		{"search, old results", offScene(), join("/", pause, typed("gold"), pause, results("GOL", gold), pause, enter, pause), []string{"search GOLD"}, "Searching"},
		{"search, corrected", offScene(), join("/", pause, typed("gx"), backspace, 50*ms, typed("old"), pause), []string{"search GOLD"}, "Searching"},
		{"search, pasted", offScene(), join("/", pause, pasteOn+" gold\n"+pasteOff, pause), []string{"search GOLD"}, "> GOLD"},
		{"search, one letter", offScene(), join("/", pause, typed("g"), pause), nil, "at least two letters"},
		{"search, recent", offScene(), join("/", pause, enter, 50*ms, down, 50*ms, down, 50*ms, enter, pause), []string{"open NSE:RELIANCE"}, ""},

		{"help", offScene(), join("?", pause, down, 50*ms, up, 50*ms), nil, "turn keyboard scalping on"},
		{"help, closed", offScene(), join("?", pause, "?", pause), nil, ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := start(t, test.snap, typical)
				s.do(test.steps...)
				if got := s.did(); !slices.Equal(got, test.want) {
					t.Errorf("did %q, want %q", got, test.want)
				}
				page := s.page()
				if !strings.Contains(page, test.shows) || test.shows == "" && s.model.popup != nil {
					t.Errorf("shows, want %q:\n%s", test.shows, page)
				}
			})
		})
	}
}

// A pasted value that does not go in leaves the field as it was. An empty field would
// turn the stop off with the next Enter.
func TestPasteThatDoesNotFitKeepsTheStop(t *testing.T) {
	const pause = 500 * ms
	for name, pasted := range map[string]string{
		"too long": "12.3456789012", "much too long": strings.Repeat("9", 5000), "in groups": "1,234.50", "with a comma": "12,50", "words": "SL 15",
		"digits of another script": "\u0967\u0968", "a minus": "\u22125", "a currency": "\u20b9", "blanks": "  \t ", "zero": "0", "two cells": "12\t34", "two lines": "12\r\n34",
	} {
		for field, moves := range []int{0, 1, 2} {
			t.Run(fmt.Sprint(name, ", field ", field+1), func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					s := start(t, optionsScene(), typical)
					s.do(join("s", pause, times(moves, down, 50*ms), pasteOn+pasted+pasteOff, pause)...)
					if page := s.page(); !strings.Contains(page, "nothing was pasted") {
						t.Errorf("does not say why:\n%s", page)
					}
					s.do(enter, pause)
					if got, want := s.did(), []string{"protect NIFTY29DEC2624500CE SL 10 TGT 20 TRAIL 10"}; !slices.Equal(got, want) {
						t.Errorf("did %q, want %q", got, want)
					}
				})
			})
		}
	}
}

// TestSearchIsOffered opens the search by itself when nothing is open, once.
func TestSearchIsOffered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		snap := offScene()
		snap.Setup, snap.Ladder, snap.Chart = engine.Setup{Loading: true}, nil, nil
		s := start(t, snap, typical)
		s.fake.change(func(*engine.Snapshot) {})
		s.do(100 * ms)
		if s.model.popup != nil {
			t.Fatal("opened while the last symbol was still loading")
		}
		for i, want := range []bool{true, false} {
			s.fake.change(func(s *engine.Snapshot) { s.Setup.Loading = false })
			s.do(100 * ms)
			if _, open := s.model.popup.(*searchBox); open != want {
				t.Fatalf("time %d: open is %v", i, open)
			}
			s.do(esc, 500*ms)
		}
	})
}

// TestChartSwitch checks that the engine reads no history for a hidden chart.
func TestChartSwitch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := start(t, optionsScene(), typical)
		s.do("c", time.Second, "c", time.Second)
		var got []bool
		for _, c := range s.fake.sent {
			if c, ok := c.(engine.ShowChart); ok {
				got = append(got, c.On)
			}
		}
		if !slices.Equal(got, []bool{false, true}) {
			t.Errorf("sent %v", got)
		}
	})
}

func TestOpenInBrowser(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := start(t, optionsScene(), typical)
		s.do("o", time.Second)
		if !slices.Equal(s.opened, []string{"NFO:NIFTY29DEC2624500CE"}) {
			t.Errorf("opened %q", s.opened)
		}
		s.do(join(times(30, "o", 33*ms), 3*time.Second)...) // held
		if len(s.opened) != 1 {
			t.Errorf("a held key opened %d", len(s.opened))
		}
		before := len(s.fake.reports())
		s.model.openChart = func(market.Ref) error { return errors.New("no browser") }
		s.do("o", time.Second)
		if said := s.fake.reports()[before:]; len(said) != 1 || !strings.Contains(said[0], "no browser") {
			t.Errorf("said %q", said)
		}
	})
}

// TestPasteWithoutAnEnd checks that the trader learns why keys do nothing, and
// how to go on.
func TestPasteWithoutAnEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := start(t, optionsScene(), typical)
		s.do(pasteOn, 2*time.Second)
		if page := s.page(); !strings.Contains(page, "A paste has not ended") {
			t.Errorf("shows:\n%s", page)
		}
		s.do(f6, 100*ms, pasteOn+pasteOff, 100*ms, up, time.Second)
		if got := s.did(); !slices.Equal(got, []string{"close all", buyCall}) {
			t.Errorf("did %q", got)
		}
	})
}
