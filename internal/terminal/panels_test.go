package terminal

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/indicator"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// stage is one panel with a frame and a host, as a trader uses it.
type stage struct {
	t     *testing.T
	panel Panel
	host  *fakeHost
}

func newStage(t *testing.T, id PanelID, f Frame) *stage {
	t.Helper()
	for _, spec := range Specs() {
		if spec.ID == id {
			return &stage{t: t, panel: spec.New(), host: newFakeHost(f)}
		}
	}
	t.Fatalf("there is no panel %q", id)
	return nil
}

func (s *stage) draw() string { return ansi.Strip(s.panel.View(s.host.frame)) }

// press runs the action of a key and returns why it cannot be done, or "".
func (s *stage) press(key string) string {
	s.t.Helper()
	s.panel.View(s.host.frame)
	for _, a := range s.panel.Actions() {
		if slices.Contains(a.Keys, key) {
			if a.Ready != nil {
				if ok, why := a.Ready(s.host.frame); !ok {
					return why
				}
			}
			a.Run(s.host, s.host.frame)
			return ""
		}
	}
	s.t.Fatalf("no action has the key %q", key)
	return ""
}

func (s *stage) last() string {
	if len(s.host.calls) == 0 {
		return ""
	}
	return s.host.calls[len(s.host.calls)-1]
}

func (s *stage) has(texts ...string) {
	s.t.Helper()
	screen := s.draw()
	for _, text := range texts {
		if !strings.Contains(screen, text) {
			s.t.Errorf("the pane does not show %q:\n%s", text, screen)
		}
	}
}

func (s *stage) hasNot(texts ...string) {
	s.t.Helper()
	screen := s.draw()
	for _, text := range texts {
		if strings.Contains(screen, text) {
			s.t.Errorf("the pane shows %q:\n%s", text, screen)
		}
	}
}

func selectedRow(screen string) string {
	for _, line := range strings.Split(screen, "\n") {
		if strings.HasPrefix(line, "> ") {
			return strings.Fields(line)[1]
		}
	}
	return ""
}

func TestWatchlist(t *testing.T) {
	s := newStage(t, PanelWatchlist, sampleFrame(60, 12, false))
	s.has("ABC", "1,500.00", "+1.35", "1,20,000", "NIFTY", "24,512.35", "BTCUSDFUT", "95,000.0", "1m")
	names := func() (list []string) {
		for _, ref := range s.host.frame.Prefs.Watchlists[s.host.frame.Prefs.Watchlist].Symbols {
			list = append(list, ref.Symbol)
		}
		return list
	}

	s.press("down")
	if got := selectedRow(s.draw()); got != "NIFTY" {
		t.Errorf("down selects %q", got)
	}
	s.press("shift+up")
	if got := names(); got[0] != "NIFTY" || selectedRow(s.draw()) != "NIFTY" {
		t.Errorf("moved up: %v, selected %q", got, selectedRow(s.draw()))
	}
	s.press("enter")
	if s.last() != "select {Exchange:NSE_INDEX Symbol:NIFTY}" {
		t.Errorf("enter: %s", s.last())
	}
	s.press("x")
	if got := names(); len(got) != 2 || slices.Contains(got, "NIFTY") {
		t.Errorf("removed: %v", got)
	}
	if got := selectedRow(s.draw()); got != "ABC" {
		t.Errorf("after a row was removed %q is selected", got)
	}

	s.press("+")
	s.host.found(s.host, desk.SearchResult{Ref: sampleIndex})
	if got := names(); len(got) != 3 || got[2] != "NIFTY" || selectedRow(s.draw()) != "NIFTY" {
		t.Errorf("added: %v, selected %q", got, selectedRow(s.draw()))
	}
	s.press("+")
	s.host.found(s.host, desk.SearchResult{Ref: sampleIndex})
	if !strings.Contains(s.last(), "already") {
		t.Errorf("added twice: %s", s.last())
	}
}

func TestWatchlistSorts(t *testing.T) {
	s := newStage(t, PanelWatchlist, sampleFrame(60, 12, false))
	coin := s.host.frame.Desk.Prices[sampleCoin]
	coin.Close, coin.Volume = dec("50000"), null("7")
	s.host.frame.Desk.Prices[sampleCoin] = coin
	order := func() (list []string) {
		for _, line := range strings.Split(s.draw(), "\n")[1:4] {
			list = append(list, strings.Fields(strings.TrimPrefix(line, ">"))[0])
		}
		return list
	}
	for _, want := range [][]string{{"ABC", "NIFTY", "BTCUSDFUT"}, {"ABC", "BTCUSDFUT", "NIFTY"}, {"BTCUSDFUT", "ABC", "NIFTY"}, {"ABC", "NIFTY", "BTCUSDFUT"}} {
		if got := order(); !slices.Equal(got, want) {
			t.Errorf("sorted by %q: %v, want %v", s.host.frame.Prefs.Watchlists[0].Sort, got, want)
		}
		if why := s.press("shift+down"); s.host.frame.Prefs.Watchlists[0].Sort != prefs.SortOwn && why == "" {
			t.Error("a row was moved in a list that is sorted")
		} else if why == "" {
			s.press("shift+up")
		}
		s.press("o")
	}
}

func TestWatchlists(t *testing.T) {
	s := newStage(t, PanelWatchlist, sampleFrame(60, 12, false))
	if why := s.press("X"); why == "" {
		t.Error("the last list can be removed")
	}
	s.press("n")
	if err := s.host.prompted(s.host, ""); err == nil {
		t.Error("a list without a name was taken")
	}
	if err := s.host.prompted(s.host, "Banks"); err != nil {
		t.Fatal(err)
	}
	if got := s.panel.(Captioned).Caption(s.host.frame); !strings.Contains(got, "Banks") || !strings.Contains(got, "2 of 2") {
		t.Errorf("the title says %q", got)
	}
	s.has("empty")
	if why := s.press("x"); why == "" {
		t.Error("nothing was removed without a word")
	}
	s.press("]")
	if s.host.frame.Prefs.Watchlist != 0 {
		t.Error("] does not go round")
	}
	s.press("[")
	s.press("e")
	if err := s.host.prompted(s.host, "Metals"); err != nil || s.host.frame.Prefs.Watchlists[1].Name != "Metals" {
		t.Errorf("rename: %v, %v", err, s.host.frame.Prefs.Watchlists)
	}
	s.press("X")
	if len(s.host.frame.Prefs.Watchlists) != 2 {
		t.Error("a list was removed without a question")
	}
	s.host.answered(s.host)
	if len(s.host.frame.Prefs.Watchlists) != 1 {
		t.Error("the list is still there")
	}
}

// Only the rows on screen may cost a subscription, unless the order depends on all.
func TestWatchlistNeeds(t *testing.T) {
	s := newStage(t, PanelWatchlist, sampleFrame(60, 12, false))
	list := &s.host.frame.Prefs.Watchlists[0]
	for i := range 90 {
		list.Symbols = append(list.Symbols, market.Ref{Exchange: "NSE", Symbol: "S" + decimal.NewFromInt(int64(i)).String()})
	}
	s.draw()
	needs := s.panel.Needs(s.host.frame)
	if n := len(needs.Prices); n < 11 || n > 20 {
		t.Errorf("%d prices for 11 rows", n)
	}
	list.Sort = prefs.SortChange
	s.draw()
	if n := len(s.panel.Needs(s.host.frame).Prices); n != 93 {
		t.Errorf("%d prices for a list of 93 that is sorted by them", n)
	}
	// Details go before the chart and the quotes, so a long list must not ask for all.
	s.press("down")
	s.draw()
	if got := s.panel.Needs(s.host.frame).Details; len(got) != 1 || got[0] != s.panel.(Selector).Selected(s.host.frame) {
		t.Errorf("the details of %v are urgent, want only those of the selected row", got)
	}
}

// A click must not hit another row after the list has scrolled.
func TestWatchlistClick(t *testing.T) {
	s := newStage(t, PanelWatchlist, sampleFrame(60, 12, false))
	s.draw()
	s.panel.(Pointer).Click(s.host, s.host.frame, 5, 2)
	if got := selectedRow(s.draw()); got != "NIFTY" {
		t.Errorf("a click on the second row selects %q", got)
	}
	s.panel.(Pointer).Click(s.host, s.host.frame, 5, 9)
	s.panel.(Pointer).Click(s.host, s.host.frame, 5, 0)
	if got := selectedRow(s.draw()); got != "NIFTY" {
		t.Errorf("a click beside the rows selects %q", got)
	}
}

func TestChart(t *testing.T) {
	f := sampleFrame(90, 30, false)
	f.Now = f.Now.In(time.FixedZone("AAA", 3600))
	s := newStage(t, PanelChart, f)
	caption := func() string { return s.panel.(Captioned).Caption(s.host.frame) }
	if got := caption(); !strings.Contains(got, "NSE:ABC") || !strings.Contains(got, "5m") {
		t.Errorf("the title says %q", got)
	}
	s.has("SMA 20", "RSI 14", "LTP", "IST")
	newest := strings.Split(s.draw(), "\n")[0]
	s.press("left")
	if got := strings.Split(s.draw(), "\n")[0]; got == newest {
		t.Error("left does not step back")
	}
	s.press("right")
	if got := strings.Split(s.draw(), "\n")[0]; got != newest {
		t.Error("right does not come back to the newest candle")
	}
	s.press("home")
	s.press("end")
	if got := strings.Split(s.draw(), "\n")[0]; got != newest {
		t.Error("end does not follow the newest candle again")
	}

	s.press("i")
	if got := s.host.frame.Prefs.Chart.Interval; got != "15m" {
		t.Errorf("the next interval is %q", got)
	}
	s.press("i")
	s.press("I")
	if got := s.host.frame.Prefs.Chart.Interval; got != "15m" {
		t.Errorf("i and I end at %q", got)
	}
	s.press("v")
	if s.host.frame.Prefs.Chart.Volume {
		t.Error("the volume is still shown")
	}
	needs := s.panel.Needs(s.host.frame)
	if len(needs.Charts) != 1 || needs.Charts[0] != (desk.ChartKey{Ref: sampleStock, Interval: "15m"}) {
		t.Errorf("needs %+v", needs)
	}
	s.host.frame.Symbol = market.Ref{}
	s.has("/")
	if needs := s.panel.Needs(s.host.frame); len(needs.Charts) != 0 {
		t.Errorf("a chart of nothing is asked for: %+v", needs)
	}
}

// The last candle of a day stands still between two reads, while the price beside it
// moves.
func TestDailyChartSaysHowOldItIs(t *testing.T) {
	f := sampleFrame(90, 30, false)
	s := newStage(t, PanelChart, f)
	caption := func() string { return s.panel.(Captioned).Caption(s.host.frame) }
	if got := caption(); strings.Contains(got, "not live") {
		t.Errorf("a chart that takes live prices says %q", got)
	}
	key := desk.ChartKey{Ref: sampleStock, Interval: "D"}
	s.host.frame.Prefs.Chart.Interval = key.Interval
	if got := caption(); got != "NSE:ABC  D" {
		t.Errorf("before its history is there it says %q", got)
	}
	days := f.Desk.Charts[desk.ChartKey{Ref: sampleStock, Interval: "5m"}]
	days.Series.Interval, days.At = market.Interval{Code: "D"}, sampleTime.Add(-4*time.Minute)
	f.Desk.Charts[key] = days
	if got := caption(); got != "NSE:ABC  D  not live, read 4m ago" {
		t.Errorf("the title says %q", got)
	}
}

func TestChartIndicators(t *testing.T) {
	s := newStage(t, PanelChart, sampleFrame(90, 30, false))
	list := func() (names []string) {
		for _, spec := range s.host.frame.Prefs.Chart.Indicators {
			names = append(names, spec.String())
		}
		return names
	}
	add := func(kind int, settings string) error {
		s.press("n")
		s.host.chosen(s.host, kind)
		return s.host.prompted(s.host, settings)
	}
	for _, wrong := range []struct {
		kind     int
		settings string
	}{{0, "20"}, {0, "x"}, {0, "0"}, {0, "1,2"}, {2, "20"}, {4, "26,12,9"}, {4, "12,26"}} {
		if err := add(wrong.kind, wrong.settings); err == nil {
			t.Errorf("%v with %q was taken: %v", indicator.Kinds()[wrong.kind], wrong.settings, list())
		}
	}
	if err := add(2, "20, 2.5"); err != nil {
		t.Error(err)
	}
	if err := add(4, "12,26,9"); err != nil {
		t.Error(err)
	}
	if got := strings.Join(list(), " "); got != "SMA 20 RSI 14 BB 20,2.5 MACD 12,26,9" {
		t.Errorf("the indicators are %s", got)
	}
	if why := s.press("n"); why == "" {
		t.Error("a fifth indicator can be added")
	}
	s.press("x")
	s.host.chosen(s.host, 1)
	if got := strings.Join(list(), " "); got != "SMA 20 BB 20,2.5 MACD 12,26,9" {
		t.Errorf("after removing one: %s", got)
	}
}

func TestDepth(t *testing.T) {
	s := newStage(t, PanelDepth, sampleFrame(66, 14, false))
	s.has("1,499.95", "1,500.05", "200", "120", "5,000", "6,100", "0.10", "1,20,000")
	if needs := s.panel.Needs(s.host.frame); !slices.Equal(needs.Depth, []market.Ref{sampleStock}) {
		t.Errorf("needs %+v", needs)
	}
	lines := strings.Split(s.draw(), "\n")
	row := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "1,500.05") })
	s.panel.(Pointer).Click(s.host, s.host.frame, strings.Index(lines[row], "1,500.05"), row)
	if got := s.last(); !strings.Contains(got, "Side:BUY") || !strings.Contains(got, "PriceType:LIMIT") || !strings.Contains(got, "Price:1500.05") || !strings.HasPrefix(got, "ticket ") {
		t.Errorf("a click on the ask: %s", got)
	}
	s.panel.(Pointer).Click(s.host, s.host.frame, strings.Index(lines[row], "1,499.95"), row)
	if got := s.last(); !strings.Contains(got, "Side:SELL") || !strings.Contains(got, "Price:1499.95") {
		t.Errorf("a click on the bid: %s", got)
	}
	calls := len(s.host.calls)
	s.panel.(Pointer).Click(s.host, s.host.frame, 3, 0)
	s.panel.(Pointer).Click(s.host, s.host.frame, 60, row+1) // there is no second ask
	if len(s.host.calls) != calls {
		t.Errorf("a click beside a price: %v", s.host.calls[calls:])
	}
	s.host.frame.Symbol = sampleIndex
	s.has("no order book")
	if needs := s.panel.Needs(s.host.frame); len(needs.Depth) != 0 {
		t.Errorf("the depth of an index is asked for: %+v", needs)
	}
}

// In a low pane the first five levels come before the figures below them, and in a high one
// everything is there.
func TestDepthInALowPane(t *testing.T) {
	for height, want := range map[int]struct {
		levels int
		below  []string
	}{
		4:  {3, nil},
		6:  {5, nil},
		8:  {5, []string{"spread", "close before"}},
		9:  {5, []string{"spread", "close before", "volume"}},
		10: {5, []string{"spread", "close before", "volume"}},
		12: {7, []string{"spread", "close before", "volume"}},
	} {
		f := sampleFrame(66, height, false)
		depth := f.Desk.Depth[sampleStock]
		depth.Bids, depth.Asks = nil, nil
		for i := range int64(7) {
			depth.Bids = append(depth.Bids, trade.Level{Price: decimal.NewFromInt(1000 - i), Quantity: decimal.NewFromInt(1)})
			depth.Asks = append(depth.Asks, trade.Level{Price: decimal.NewFromInt(1001 + i), Quantity: decimal.NewFromInt(1)})
		}
		snapshot := *f.Desk
		snapshot.Depth = map[market.Ref]desk.Depth{sampleStock: depth}
		f.Desk = &snapshot
		s := newStage(t, PanelDepth, f)
		page := s.draw()
		if got := strings.Count(page, " | ") - 1; got != want.levels {
			t.Errorf("%d rows: %d levels, want %d:\n%s", height, got, want.levels, page)
		}
		for _, figure := range want.below {
			if !strings.Contains(page, figure) {
				t.Errorf("%d rows: %q is missing:\n%s", height, figure, page)
			}
		}
	}
}

func TestPositions(t *testing.T) {
	f := sampleFrame(110, 14, false)
	coin := market.Instrument{Ref: market.Ref{Exchange: "CRYPTO", Symbol: "XYZ"}, Kind: market.KindSpot, TickSize: dec("0.00001")}
	flat := market.Ref{Exchange: "NSE", Symbol: "DONE"}
	f.Desk.Positions.Rows = append(f.Desk.Positions.Rows,
		desk.Position{Position: trade.Position{Ref: coin.Ref, Product: "CNC", Quantity: null("12.5")}, Instrument: coin},
		desk.Position{Position: trade.Position{Ref: sampleCoin, Product: "NRML", Quantity: null("-5"), AveragePrice: dec("95010"), LastPrice: dec("95000"), PnL: null("-12")}, Instrument: market.Instrument{Ref: sampleCoin}, Profit: null("-12")},
		desk.Position{Position: trade.Position{Ref: flat, Product: "MIS", Quantity: null("0"), PnL: null("55")}, Instrument: market.Instrument{Ref: flat, Currency: "INR"}, Profit: null("55")},
	)
	f.Desk.Positions.Totals = []desk.Total{{Currency: "INR", Amount: dec("1234567.5")}, {Amount: dec("-12"), Complete: true}}
	f.Desk.Positions.NotAdded, f.Desk.Positions.Rows[1].Problem = 1, "the server has stopped to list it"
	s := newStage(t, PanelPositions, f)
	s.has("XYZ: the server has stopped", "in what currency: 1 position", "P&L is not known: 1 position")
	s.has("NIFTY29DEC2624500CE", "+7,531.75", "101.50", "+12,34,567.50 INR", "XYZ", "+12.5", "-5", "DONE", "-12.00*", "currency")

	if why := s.press("c"); why != "" {
		t.Fatal(why)
	}
	if got := s.last(); !strings.HasPrefix(got, "review ") || !strings.Contains(got, "Symbol:NIFTY29DEC2624500CE") {
		t.Errorf("c: %s", got)
	}
	s.press("end")
	if why := s.press("c"); why == "" {
		t.Error("a position that is closed can be closed again")
	}
	s.press("enter")
	if s.last() != "select {Exchange:NSE Symbol:DONE}" {
		t.Errorf("enter: %s", s.last())
	}
	if got := s.panel.(Selector).Selected(s.host.frame); got != flat {
		t.Errorf("Selected = %v", got)
	}

	// The profit of a coin that was bought elsewhere is not known.
	for _, line := range strings.Split(s.draw(), "\n") {
		if strings.Contains(line, "XYZ") && strings.Contains(line, "0.00") {
			t.Errorf("an unknown price or profit is written as 0: %s", line)
		}
	}
}

// With the switch on, the row is found again by its name although its figures are
// not on screen.
func TestPositionsWhilePrivate(t *testing.T) {
	f := sampleFrame(110, 14, false)
	f.Desk.Positions.Rows[0].Quantity = null("1300")
	s := newStage(t, PanelPositions, redacted(f))
	s.has("NIFTY29DEC2624500CE", Masked)
	s.hasNot("7,531", "1,300")
	s.host.frame = f // what the shell passes to act on
	f.Private = true
	other := desk.Position{Position: trade.Position{Ref: sampleStock, Product: "MIS", Quantity: null("3")}, Instrument: market.Instrument{Ref: sampleStock}}
	f.Desk.Positions.Rows = append([]desk.Position{other}, f.Desk.Positions.Rows...)
	for _, a := range s.panel.Actions() {
		if slices.Contains(a.Keys, "c") {
			a.Run(s.host, s.host.frame)
		}
	}
	if got := s.last(); !strings.Contains(got, "Symbol:NIFTY29DEC2624500CE") || !strings.Contains(got, "Decimal:1300 ") {
		t.Errorf("c closes %s", got)
	}
}

func TestHoldings(t *testing.T) {
	s := newStage(t, PanelHoldings, sampleFrame(80, 12, false))
	s.has("ABC", "7531.75", "1,500.00", "+7,531.75", "no currency")
	s.press("enter")
	if s.last() != "select {Exchange:NSE Symbol:ABC}" {
		t.Errorf("enter: %s", s.last())
	}
	s.host.frame.Desk.Holdings = desk.Holdings{Read: desk.Read{At: sampleTime}}
	s.has("no holdings")
	s.host.frame.Desk.Holdings = desk.Holdings{Read: desk.Read{Problem: "timeout"}}
	s.has("timeout")
	s.hasNot("no holdings")
}

// The server names no currency and no country for funds.
// The server names no currency. Only the trader's own instruments can say how the digits
// of an amount are grouped, and only when they agree.
func TestMoneyOfTheAccount(t *testing.T) {
	refs := func(exchanges ...string) (list []market.Ref) {
		for _, exchange := range exchanges {
			list = append(list, market.Ref{Exchange: exchange, Symbol: "ABC"})
		}
		return list
	}
	tests := []struct {
		name                           string
		positions, holdings, watchlist []market.Ref
		want                           string
	}{
		{"nothing to go by", nil, nil, nil, "215,300.50"},
		{"positions", refs("MCX", "NFO"), nil, nil, "2,15,300.50"},
		{"holdings", nil, refs("NSE"), nil, "2,15,300.50"},
		{"only a watchlist", nil, nil, refs("NSE", "MCX"), "2,15,300.50"},
		{"another market", refs("CRYPTO"), nil, refs("CRYPTO"), "215,300.50"},
		{"two ways", refs("NFO"), nil, refs("CRYPTO"), "215,300.50"},
		{"an exchange that is not known", refs("NFO", "ELSEWHERE"), nil, nil, "215,300.50"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := Frame{Desk: &desk.Snapshot{}, Prefs: prefs.Prefs{Watchlists: []prefs.Watchlist{{Symbols: tt.watchlist}}}}
			for _, ref := range tt.positions {
				f.Desk.Positions.Rows = append(f.Desk.Positions.Rows, desk.Position{Position: trade.Position{Ref: ref}})
			}
			for _, ref := range tt.holdings {
				f.Desk.Holdings.Book.Rows = append(f.Desk.Holdings.Book.Rows, trade.Holding{Ref: ref})
			}
			if got := f.Money(decimal.RequireFromString("215300.5")); got != tt.want {
				t.Errorf("got %s, want %s", got, tt.want)
			}
		})
	}
}

func TestFunds(t *testing.T) {
	s := newStage(t, PanelFunds, sampleFrame(46, 12, false))
	s.host.frame.Desk.Funds.Funds.Available = null("215300.5")
	s.host.frame.Desk.Funds.Funds.Collateral = decimal.NullDecimal{}
	s.has("Available", "215,300.50", "no currency") // the trader has instruments of several countries
	s.hasNot("2,15,300.50", "INR")
	for _, line := range strings.Split(s.draw(), "\n") {
		if strings.HasPrefix(line, "Collateral") && !strings.Contains(line, Unknown) {
			t.Errorf("a figure that was not sent: %q", line)
		}
	}
	if !s.panel.Needs(s.host.frame).Topics.Has(desk.TopicFunds) {
		t.Error("the funds are not asked for")
	}
}

// A price that nobody confirms any more does not look like the price of now.
func TestOldPrices(t *testing.T) {
	f := sampleFrame(90, 30, false)
	s := newStage(t, PanelChart, f)
	caption := func() string { return s.panel.(Captioned).Caption(f) }
	s.has("LTP 1,500.00")
	if strings.Contains(caption(), "ago") {
		t.Errorf("a new price has the title %q", caption())
	}
	old := f.Desk.Prices[sampleStock]
	old.Stale, old.At = true, sampleTime.Add(-90*time.Second)
	f.Desk.Prices[sampleStock] = old
	s.has("OLD 1,500.00")
	s.hasNot("LTP")
	if !strings.Contains(caption(), "price from 1m ago") {
		t.Errorf("an old price has the title %q", caption())
	}
}
