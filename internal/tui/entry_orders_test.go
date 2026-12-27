package tui

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

const entryTitle = "ENTRY ORDERS"

// The window for the kind of the entries: when it opens, what goes into the field, and
// what is saved.
func TestEntryOrdersWindow(t *testing.T) {
	const pause = 500 * ms
	limited := withCap(offScene(), "2%")
	for _, test := range []struct {
		name  string
		snap  engine.Snapshot
		steps []any
		want  []string
		shows string // on screen at the end; when empty no window is open
	}{
		{"opened and left", offScene(), join("n", pause, esc, pause), nil, ""},
		{"opens with MARKET", offScene(), join("n", pause), nil, "> MARKET"},
		{"opens with the cap", limited, join("n", pause), nil, "> LIMIT   at most [2%"},
		{"no cap to begin with", offScene(), join("n", pause, down, pause), nil, "at most [_ "},
		{"a cap that is typed", offScene(), join("n", pause, typed("2%"), enter, pause), []string{"entries with a cap of 2%"}, ""},
		{"typed over the old one", limited, join("n", pause, typed("0.5%"), enter, pause), []string{"entries with a cap of 0.5%"}, ""},
		{"back to MARKET", limited, join("n", pause, up, pause, enter, pause), []string{"entries at the market"}, ""},
		{"saved as it is", limited, join("n", pause, enter, pause), []string{"entries with a cap of 2%"}, ""},
		{"pasted", offScene(), join("n", pause, pasteOn+" 1.5 %\n"+pasteOff, pause, enter, pause), []string{"entries with a cap of 1.5%"}, ""},
		{"corrected", limited, join("n", pause, backspace, 50*ms, backspace, 50*ms, typed("3%"), enter, pause), []string{"entries with a cap of 3%"}, ""},

		{"LIMIT without a cap", offScene(), join("n", pause, down, pause, enter, pause), nil, "type a cap first, such as 2%"},
		{"an emptied cap", limited, join("n", pause, backspace, 50*ms, backspace, 50*ms, enter, pause), nil, "type a cap first, such as 2%"},
		{"points", offScene(), join("n", pause, typed("1.5"), enter, pause), nil, "the cap is a percentage and ends in %"},
		{"too much", offScene(), join("n", pause, typed("20.1%"), enter, pause), nil, "the cap must be from 0.1% to 20%"},
		{"too little", offScene(), join("n", pause, typed("0.05%"), enter, pause), nil, "the cap must be from 0.1% to 20%"},
		{"zero", offScene(), join("n", pause, typed("0%"), enter, pause), nil, entryTitle},
		{"no number", offScene(), join("n", pause, typed("1..5%"), enter, pause), nil, entryTitle},
		{"letters", limited, join("n", pause, typed("abc"), pause), nil, "at most [2%"},
		{"eleven characters", offScene(), join("n", pause, typed("12345678901"), pause), nil, "no room for a number that long"},
		{"a paste that is no number", limited, join("n", pause, pasteOn+"two"+pasteOff, pause, enter, pause), []string{"entries with a cap of 2%"}, ""},
		{"an early Enter", offScene(), join("n", 50*ms, enter, pause), nil, entryTitle},

		{"while scalping is on", optionsScene(), join("n", pause), nil, ""},
		{"with Caps Lock", offScene(), join("N", pause), nil, ""},
		{"in the search box", offScene(), join("/", pause, typed("nif"), pause), []string{"search NIF"}, "> NIF"},
		{"held", offScene(), join(times(20, "n", 33*ms), pause), nil, entryTitle},
		{"for a coin", withCap(edited(coinScene(), func(s *engine.Snapshot) { s.Activation = engine.Activation{} }), "2%"), join("n", pause), nil, "not possible in a coin yet, use MARKET"},

		{"x closes meanwhile", withPosition(limited), join("n", pause, "x", pause), []string{"close NIFTY29DEC2624500CE"}, entryTitle},
		{"F6 closes meanwhile", withPosition(limited), join("n", pause, f6, pause), []string{"close all"}, entryTitle},

		{"from the turn-on window", offScene(), join("a", pause, "n", pause), nil, entryTitle},
		{"and back with Esc", offScene(), join("a", pause, "n", pause, esc, pause), nil, "TURN ON KEYBOARD SCALPING?"},
		{"and back with Enter", limited, join("a", pause, "n", pause, enter, 2*time.Second), []string{"entries with a cap of 2%"}, "TURN ON KEYBOARD SCALPING?"},
		{"and then on", limited, join("a", pause, "n", pause, enter, 2*time.Second, enter, pause), []string{"entries with a cap of 2%", "on 41"}, ""},
		{"a held Enter saves and stays", limited, join("a", pause, "n", pause, times(40, enter, 33*ms), pause), []string{"entries with a cap of 2%"}, "TURN ON KEYBOARD SCALPING?"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := start(t, test.snap, typical)
				s.do(test.steps...)
				if got := s.did(); !slices.Equal(got, test.want) {
					t.Errorf("did %q, want %q", got, test.want)
				}
				if page := s.page(); !strings.Contains(page, test.shows) || test.shows == "" && s.model.popup != nil {
					t.Errorf("shows, want %q:\n%s", test.shows, page)
				}
			})
		})
	}
}

// withPosition is a scene with the position of the first one.
func withPosition(s engine.Snapshot) engine.Snapshot {
	from := optionsScene()
	s.Positions, s.Selected = slices.Clone(from.Positions), from.Selected
	s.Positions[0].Mode = s.Mode
	return s
}

func TestWhyEntryOrdersStayClosed(t *testing.T) {
	for name, test := range map[string]struct {
		snap engine.Snapshot
		key  string
		want string
	}{
		"on":        {optionsScene(), "n", "scalping is on, press Esc first to change the entry orders: n ignored"},
		"Caps Lock": {offScene(), "N", "keys are lower-case, is Caps Lock on?: N ignored"},
	} {
		synctest.Test(t, func(t *testing.T) {
			s := start(t, test.snap, typical)
			s.do(test.key, time.Second)
			if said := s.fake.reports(); !slices.Contains(said, test.want) {
				t.Errorf("%s: said %q", name, said)
			}
		})
	}
}

// Prices that move are no reason to press Enter again. Another cap is another setup.
func TestTurnOnWithLimitOrders(t *testing.T) {
	const pause = 500 * ms
	prices := func(s *session) {
		s.fake.change(func(s *engine.Snapshot) {
			s.Setup.Panels = slices.Clone(s.Setup.Panels)
			s.Setup.Panels[0].Price, s.Setup.Panels[0].BuyLimit = livePrice("115", "114.95", "115.05"), dec("117.35")
		})
	}
	other := func(s *session) {
		s.fake.change(func(s *engine.Snapshot) { *s = withCap(*s, "5%"); s.Setup.Number++ })
	}
	for name, test := range map[string]struct {
		change func(*session)
		want   []string
	}{"prices move": {prices, []string{"on 41"}}, "another cap": {other, nil}} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := start(t, withCap(offScene(), "2%"), typical)
				s.do("a", pause, test.change, 100*ms, enter, pause)
				if got := s.did(); !slices.Equal(got, test.want) {
					t.Errorf("did %q, want %q", got, test.want)
				}
			})
		})
	}
}

// Whatever else is on the second line, it says which kind the entries are, unless no entry
// key works at all.
func TestTheKindOfTheEntriesIsAlwaysInView(t *testing.T) {
	long := strings.Repeat("a long reason ", 12)
	for _, s := range scenes() {
		if s.snap.HeldBy != nil || s.name == "stale" || s.name == "leave" {
			continue
		}
		for text, want := range map[string]string{"": " MARKET ", "2%": " LIMIT 2% ", "19.875%": " LIMIT 19.875% "} {
			for _, off := range []string{"", long} {
				for _, at := range []size{{80, 24}, {80, 40}, {120, 40}, {200, 60}} {
					snap := s
					snap.snap.EntryCap = market.Offset{}
					if text != "" {
						snap.snap = withCap(snap.snap, text)
					}
					if off != "" && !snap.snap.Activation.On {
						snap.snap.Activation.OffText, snap.snap.Activation.Blocked = off, ""
					}
					if line := flow(snap.draw(at, true, false)[1:2]); !strings.Contains(line+" ", want) {
						t.Errorf("%s at %v: no %q in %q", s.name, at, want, line)
					}
				}
			}
		}
	}
}

// What the arrows do now: how far they can fill, or why nothing would be sent. An arrow
// that closes is a market order in any case, and no price is ever cut.
func TestLimitsInThePanels(t *testing.T) {
	with := func(cap string, edit func(*engine.Panel)) engine.Snapshot {
		s := withCap(flatScene(), cap)
		if edit != nil {
			edit(&s.Setup.Panels[0])
		}
		return s
	}
	huge := func(p *engine.Panel) {
		p.BuyLimit, p.SellLimit = dec("123456789012.35"), dec("123456789012.30")
	}
	old := func(p *engine.Panel) { p.BuyLimit, p.SellLimit = decimal.Decimal{}, decimal.Decimal{} }
	none := func(p *engine.Panel) {
		old(p)
		p.Price.Ask, p.Price.Bid = decimal.Decimal{}, decimal.Decimal{}
	}
	for name, test := range map[string]struct {
		snap engine.Snapshot
		at   size
		want []string
	}{
		"narrow":             {with("2%", nil), size{80, 24}, []string{"Up BUY max 114.60 ", "Down SELL min 110.10 ", "Right BUY max 100.60 ", "Left SELL min 96.60 "}},
		"wide":               {with("2%", nil), size{120, 40}, []string{"Up BUY 130 max 114.60 ", "Down SELL 130 min 110.10 "}},
		"nobody there":       {with("2%", none), size{80, 24}, []string{"Up BUY no ask ", "Down SELL no bid "}},
		"old prices":         {with("2%", old), size{80, 24}, []string{"Up BUY not now ", "Down SELL not now "}},
		"no room":            {with("2%", huge), size{80, 24}, []string{"Up BUY LIMIT ", "Down SELL LIMIT "}},
		"a long one":         {withCap(optionsScene(), "2%"), size{80, 24}, []string{"Up BUY max 114.60 ", "Down SELL MARKET "}},
		"a short one":        {withCap(singleScene(), "2%"), size{80, 24}, []string{"Up BUY 100 MARKET ", "Down SELL 100 min 1,258.85 "}},
		"a coin":             {withCap(coinScene(), "2%"), size{80, 24}, []string{"Up BUY not for coins ", "Down SELL 0.0125 MARKET "}},
		"chart, a coin":      {withCap(coinScene(), "2%"), size{140, 30}, []string{"Up BUY not for coins Down SELL 0.0125 MARKET"}},
		"market orders":      {optionsScene(), size{80, 24}, []string{"Up BUY 130 ", "Down SELL 130 "}},
		"off":                {withCap(offScene(), "2%"), size{80, 24}, []string{"Up buy (off) ", "Down sell (off) "}},
		"chart":              {with("2%", nil), size{80, 25}, []string{"Up BUY Down SELL", "Right BUY Left SELL"}},
		"chart, wide":        {with("2%", nil), size{140, 30}, []string{"Up BUY max 114.60 Down SELL min 110.10", "Right BUY max 100.60 Left SELL min 96.60"}},
		"chart, nobody":      {with("2%", none), size{80, 25}, []string{"Up no ask Down no bid", "Right BUY Left SELL"}},
		"chart, a long one":  {withCap(optionsScene(), "2%"), size{140, 30}, []string{"Up BUY max 114.60 Down SELL MARKET"}},
		"chart, one, market": {singleScene(), size{80, 25}, []string{"Up BUY 100 Down SELL 100"}},
	} {
		page := shown(test.snap, test.at, func(m *model) { m.fullChart = strings.HasPrefix(name, "chart") })
		for _, want := range test.want {
			if !strings.Contains(page, want) {
				t.Errorf("%s: no %q in %s", name, want, page)
			}
		}
	}
}

// The text of the turn-on window is whole at the smallest size, also with the warning and
// in sandbox mode, where one more sentence says how it fills.
func TestTheTurnOnTextIsWhole(t *testing.T) {
	const market, limited, sandbox = "The arrow keys buy and sell at the market at once", "The arrow keys send limit orders at once", "The sandbox goes by the last price: all at the limit or none."
	live := func(s engine.Snapshot) engine.Snapshot { s.Mode = trade.ModeLive; return s }
	unread := edited(offScene(), func(s *engine.Snapshot) { s.EntryCapUnread = true })
	for name, test := range map[string]struct {
		snap engine.Snapshot
		want []string
		not  string
	}{
		"market, live":      {live(offScene()), []string{market, "Entries MARKET, n changes it", "Esc turns them off."}, "limit order"},
		"market, sandbox":   {offScene(), []string{market, "Entries MARKET, n changes it"}, "all at the limit"},
		"limit, live":       {live(withCap(offScene(), "2%")), []string{limited, "LIMIT, at most 2% beyond the best price", "Esc turns them off."}, "The sandbox"},
		"limit, sandbox":    {withCap(offScene(), "19.875%"), []string{limited, "LIMIT, at most 19.875% beyond the best price", sandbox}, "at the market at once"},
		"unread":            {unread, []string{market, "Entries are MARKET orders: the saved cap could not be read"}, "limit order"},
		"unread, a refusal": {unread, []string{"Enter turn on", "could not be read"}, "limit order"},
		"unread, not now":   {edited(unread, func(s *engine.Snapshot) { s.Activation.Blocked = "the broker is logged out" }), []string{"could not be read", "Not now: the broker is logged out"}, "limit order"},
		"limit, a refusal":  {withCap(offScene(), "19.875%"), []string{limited, sandbox}, "at the market at once"},
	} {
		page := inTheWindow(scene{"", test.snap, func(m *model) {
			m.popup = &turnOn{}
			if strings.HasSuffix(name, "refusal") {
				m.refuse(whyHeldEnter, keyEnter, 1)
			}
		}}.draw(size{80, 24}, true, false))
		for _, want := range append(test.want, "Esc c") {
			if !strings.Contains(page, want) {
				t.Errorf("%s: no %q in %s", name, want, page)
			}
		}
		if test.not != "" && strings.Contains(page, test.not) || strings.Contains(page, "…") {
			t.Errorf("%s: it says too much, or something is cut: %s", name, page)
		}
	}
}

// One more row fits above the text, also after a key that was refused: a later limit on the
// loss of a day needs one.
func TestTheTurnOnWindowHasARowToSpare(t *testing.T) {
	const height = 24
	m := newModel(Config{Engine: newFakeEngine(withCap(offScene(), "19.875%")), Timings: &fakeTimings{}, Log: slog.New(slog.DiscardHandler)})
	m.width, m.height, m.now = 80, height, m.snap.At
	m.refuse(whyHeldEnter, keyEnter, 1)
	if rows := len((&turnOn{}).view(m, 76, height-3)); rows > height-3 {
		t.Errorf("the window has %d rows", rows)
	}
}

// inTheWindow is the text of a window in front of a page with thin borders.
func inTheWindow(lines []string) string {
	var inside []string
	for _, line := range lines {
		if parts := strings.Split(ansi.Strip(line), "┃"); len(parts) == 3 {
			inside = append(inside, parts[1])
		} else if _, footer, ok := strings.Cut(ansi.Strip(line), "┗"); ok {
			inside = append(inside, footer)
		}
	}
	return flow(inside)
}

// LAST ORDERS says what became of a limit entry, and never less than is known.
func TestStatesOfALimitEntry(t *testing.T) {
	filled := func(text string) decimal.NullDecimal { return some(text) }
	for name, test := range map[string]struct {
		order engine.Order
		want  string
	}{
		"a part":                    {engine.Order{State: engine.OrderCancelled, Limit: dec("114.60"), Filled: filled("65")}, "65 FILLED"},
		"nothing":                   {engine.Order{State: engine.OrderCancelled, Limit: dec("114.60"), Filled: filled("0")}, "NOT FILLED"},
		"nobody knows":              {engine.Order{State: engine.OrderCancelled, Limit: dec("114.60")}, "CANCELLED ?"},
		"nothing, by the books":     {engine.Order{State: engine.OrderCancelled, Limit: dec("114.60"), Filled: filled("0"), MayGrow: true}, "NOT FILLED ?"},
		"a part, by the books":      {engine.Order{State: engine.OrderCancelled, Limit: dec("114.60"), Filled: filled("65"), MayGrow: true}, "65 FILLED ?"},
		"open":                      {engine.Order{State: engine.OrderWorking, Limit: dec("114.60")}, "working"},
		"all of it":                 {engine.Order{State: engine.OrderFilled, Limit: dec("114.60"), Filled: filled("130")}, "FILLED"},
		"a market order, cancelled": {engine.Order{State: engine.OrderCancelled}, "CANCELLED"},
	} {
		if got := orderState(test.order); got != test.want {
			t.Errorf("%s: %q, want %q", name, got, test.want)
		}
	}
	for text, order := range map[string]engine.Order{
		"":                        {Instrument: call24500},
		"no margin":               {Instrument: call24500, Reason: "no margin"},
		"limit 114.60":            {Instrument: call24500, Limit: dec("114.60")},
		"limit 114.60; no margin": {Instrument: call24500, Limit: dec("114.60"), Reason: "no margin"},
	} {
		if got := orderNote(order); got != text {
			t.Errorf("the note is %q, want %q", got, text)
		}
	}
	// Every width shows the state and the limit of an order that did not fill.
	for i, want := range []string{"65 FILLED", "NOT FILLED", "CANCELLED ?", "working"} {
		for _, at := range []size{{80, 24}, {80, 40}, {120, 40}, {200, 60}} {
			snap := limitScene()
			snap.Orders = snap.Orders[i : i+1]
			if page := shown(snap, at, nil); !strings.Contains(page, want) || !strings.Contains(page, "limit 114.60") {
				t.Errorf("%v: no %q with its limit in %s", at, want, page)
			}
		}
	}
}

// Before the engine has read the settings nobody knows the kind, so none is named.
func TestNoKindBeforeTheSettingsAreRead(t *testing.T) {
	page := shown(engine.Snapshot{}, size{80, 24}, func(m *model) { m.started = m.now })
	if line, _, _ := strings.Cut(page, "a = on"); strings.Contains(line, "MARKET") || strings.Contains(line, "LIMIT") {
		t.Error(fmt.Sprint("it names a kind: ", page))
	}
}
