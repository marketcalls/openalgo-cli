package terminal

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/chart"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/indicator"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/shopspring/decimal"
)

func init() {
	Register(Spec{ID: PanelChart, Title: "Chart", New: newChartPanel(PanelChart, "Find a symbol with / to see its chart.", func(f Frame) market.Ref { return f.Symbol })})
}

// chartPanel draws one instrument. Interval, volume and indicators are shared by all
// chart panes, and the candle the trader stepped to is not.
type chartPanel struct {
	id   PanelID
	none string // what an empty pane says
	ref  func(f Frame) market.Ref

	shown   desk.ChartKey // what cursor belongs to
	cursor  time.Time     // the candle stepped to, or zero to follow the newest
	zoom    int
	studies chart.Studies
}

// newChartPanel returns the constructor of a pane that charts what ref names. While
// that is nothing it shows a text.
func newChartPanel(id PanelID, none string, ref func(f Frame) market.Ref) func() Panel {
	return func() Panel { return &chartPanel{id: id, none: none, ref: ref} }
}

// key names the chart on screen, and forgets the cursor when that is another one.
func (p *chartPanel) key(f Frame) desk.ChartKey {
	key := desk.ChartKey{Ref: p.ref(f), Interval: f.Prefs.Chart.Interval}
	if key != p.shown {
		p.shown, p.cursor = key, time.Time{}
	}
	return key
}

func (p *chartPanel) View(f Frame) string {
	key := p.key(f)
	if key.Ref == (market.Ref{}) {
		return sheetNote(f, p.none)
	}
	c := f.Desk.Charts[key]
	if len(c.Series.Candles) == 0 {
		if !chartHasInterval(f) {
			return sheetNote(f, "This server has no interval "+key.Interval+". Choose another with i.")
		}
		return sheetNote(f, sentence(f.Nothing(c.Read, "There is no price history for this symbol.")))
	}
	in, exchange, last := sheetInstrument(f, key.Ref), market.Lookup(key.Exchange), f.Desk.Prices[key.Ref]
	return Block(strings.Split(chart.DrawView(chart.View{
		Options: chart.Options{
			Width: f.Width, Height: f.Height, Location: exchange.Location,
			FormatPrice: func(price decimal.Decimal) string { return formatPrice(in, price) },
			Last:        last.Last, Styles: f.Theme.Chart, ASCII: f.ASCII,
		},
		Old: last.Stale, Series: c.Series, Cursor: p.cursor, Zoom: p.zoom, Volume: f.Prefs.Chart.Volume,
		FormatVolume: func(volume decimal.Decimal) string { return exchange.FormatNumber(volume, 0) },
		ShowZone:     !chartSameZone(f.Now, exchange),
		Indicators:   p.studies.Update(c.Series, f.Prefs.Chart.Indicators), IndicatorStyles: f.Theme.Indicators, CursorStyle: f.Theme.Pick,
	}), "\n"), f.Width, f.Height)
}

// chartSameZone reports whether the clock of an exchange shows the same as the one
// of this computer.
func chartSameZone(now time.Time, exchange market.Exchange) bool {
	_, here := now.Zone()
	_, there := now.In(exchange.Location).Zone()
	return exchange.ZoneKnown && here == there
}

// chartHasInterval reports whether the server has the interval that is set. While its
// list is not known, it is believed.
func chartHasInterval(f Frame) bool {
	return len(f.Desk.Intervals.List) == 0 || chartInterval(f) >= 0
}

// chartInterval is where the interval stands in the list of the server, or -1.
func chartInterval(f Frame) int {
	return slices.IndexFunc(f.Desk.Intervals.List, func(i market.Interval) bool { return i.Code == f.Prefs.Chart.Interval })
}

func (p *chartPanel) Caption(f Frame) string {
	key := p.key(f)
	if key.Ref == (market.Ref{}) {
		return ""
	}
	text := key.Name() + "  " + key.Interval
	switch c := f.Desk.Charts[key]; {
	case !p.cursor.IsZero():
		text += "  stepped back, end goes on"
	case c.Problem != "":
		text += "  " + f.Fresh(c.Read)
	case !c.At.IsZero() && !c.Series.Interval.Intraday(): // the desk puts no live price into it
		text += "  not live, read " + f.Fresh(c.Read)
	}
	if last := f.Desk.Prices[key.Ref]; last.Last.IsPositive() {
		if age := f.ageOf(key.Ref, last.At, last.Stale); age != "" {
			text += "  price " + age
		}
	}
	return text
}

func (p *chartPanel) Needs(f Frame) desk.Needs {
	key := p.key(f)
	if key.Ref == (market.Ref{}) || !chartHasInterval(f) {
		return desk.Needs{}
	}
	return desk.Needs{Charts: []desk.ChartKey{key}, Prices: []market.Ref{key.Ref}, Details: []market.Ref{key.Ref}}
}

func (p *chartPanel) Selected(f Frame) market.Ref { return p.ref(f) }
func (*chartPanel) HasRows(Frame) bool            { return false }

func (p *chartPanel) step(f Frame, by int) {
	p.cursor = f.Desk.Charts[p.key(f)].Series.Step(p.cursor, by)
}

// Click has nothing to select.
func (p *chartPanel) Click(Host, Frame, int, int) {}

// Wheel steps through the candles.
func (p *chartPanel) Wheel(_ Host, f Frame, lines int) { p.step(f, lines) }

func (p *chartPanel) Actions() []Action {
	id := func(name string) string { return string(p.id) + "." + name }
	step := func(name, what, key string, by int) Action {
		return Action{ID: id(name), Name: what, Keys: []string{key}, Run: func(_ Host, f Frame) { p.step(f, by) }}
	}
	hasIntervals := func(f Frame) (bool, string) {
		return len(f.Desk.Intervals.List) > 0, "the server has not listed its intervals yet"
	}
	interval := func(by int) func(Host, Frame) {
		return func(h Host, f Frame) {
			list := f.Desk.Intervals.List
			at := chartInterval(f)
			if at < 0 && by < 0 {
				at = 0
			}
			chartSetInterval(h, list[(at+by+len(list))%len(list)].Code)
		}
	}
	zoom := func(by int) func(Host, Frame) {
		return func(Host, Frame) { p.zoom = min(max(p.zoom+by, chart.MinZoom), chart.MaxZoom) }
	}
	return []Action{
		{ID: id("interval-next"), Name: "Go to the next longer interval", Short: "interval", Keys: []string{"i"}, Ready: hasIntervals, Run: interval(1)},
		{ID: id("interval-previous"), Name: "Go to the next shorter interval", Keys: []string{"I"}, Ready: hasIntervals, Run: interval(-1)},
		{ID: id("interval"), Name: "Choose the interval", Ready: hasIntervals, Run: func(h Host, f Frame) {
			var codes []string
			for _, i := range f.Desk.Intervals.List {
				codes = append(codes, i.Code)
			}
			h.Choose("Interval", codes, max(chartInterval(f), 0), func(h Host, i int) { chartSetInterval(h, codes[i]) })
		}},
		{
			ID: id("indicator-add"), Name: "Add an indicator", Short: "indicator", Keys: []string{"n"},
			Ready: func(f Frame) (bool, string) {
				return len(f.Prefs.Chart.Indicators) < prefs.MaxIndicators, fmt.Sprintf("a chart shows at most %d indicators, x removes one", prefs.MaxIndicators)
			},
			Run: chartAddIndicator,
		},
		{
			ID: id("indicator-remove"), Name: "Remove an indicator", Keys: []string{"x"},
			Ready: func(f Frame) (bool, string) { return len(f.Prefs.Chart.Indicators) > 0, "there is no indicator" },
			Run:   chartRemoveIndicator,
		},
		{ID: id("volume"), Name: "Show or hide the volume", Short: "volume", Keys: []string{"v"}, Run: func(h Host, _ Frame) {
			_ = h.Prefs().Update(func(p *prefs.Prefs) error { p.Chart.Volume = !p.Chart.Volume; return nil })
		}},
		step("back", "Step one candle back", "left", -1),
		step("forward", "Step one candle forward", "right", 1),
		step("back-more", "Step twenty candles back", "pgup", -20),
		step("forward-more", "Step twenty candles forward", "pgdown", 20),
		step("oldest", "Go to the oldest candle", "home", -sheetAll),
		{ID: id("newest"), Name: "Follow the newest candle", Keys: []string{"end"}, Run: func(Host, Frame) { p.cursor = time.Time{} }},
		{ID: id("zoom-in"), Name: "Draw the candles further apart", Keys: []string{"+", "="}, Run: zoom(1)},
		{ID: id("zoom-out"), Name: "Draw the candles closer together", Keys: []string{"-"}, Run: zoom(-1)},
	}
}

func chartSetInterval(h Host, code string) {
	_ = h.Prefs().Update(func(p *prefs.Prefs) error { p.Chart.Interval = code; return nil })
}

var chartKinds = map[indicator.Kind]struct{ name, ask string }{
	indicator.SMA:       {"Simple moving average (SMA)", "Number of candles"},
	indicator.EMA:       {"Exponential moving average (EMA)", "Number of candles"},
	indicator.Bollinger: {"Bollinger bands", "Candles, width in standard deviations"},
	indicator.RSI:       {"Relative strength index (RSI)", "Number of candles"},
	indicator.MACD:      {"MACD", "Fast, slow, signal"},
}

func chartAddIndicator(h Host, _ Frame) {
	kinds := indicator.Kinds()
	names := make([]string, len(kinds))
	for i, kind := range kinds {
		names[i] = chartKinds[kind].name
	}
	h.Choose("Add an indicator", names, 0, func(h Host, i int) {
		kind := kinds[i]
		h.Prompt(chartKinds[kind].ask, chartSettings(indicator.Default(kind)), func(h Host, text string) error {
			spec, err := chartParse(kind, text)
			if err != nil {
				return err
			}
			return h.Prefs().Update(func(p *prefs.Prefs) error { //nolint:wrapcheck // the text is for the trader
				switch {
				case slices.Contains(p.Chart.Indicators, spec):
					return errors.New("it is there already")
				case len(p.Chart.Indicators) >= prefs.MaxIndicators:
					return errors.New("there are too many already")
				}
				p.Chart.Indicators = append(p.Chart.Indicators, spec)
				return nil
			})
		})
	})
}

func chartRemoveIndicator(h Host, f Frame) {
	specs := f.Prefs.Chart.Indicators
	names := make([]string, len(specs))
	for i, spec := range specs {
		names[i] = spec.String()
	}
	h.Choose("Remove an indicator", names, 0, func(h Host, i int) {
		_ = h.Prefs().Update(func(p *prefs.Prefs) error {
			p.Chart.Indicators = slices.DeleteFunc(slices.Clone(p.Chart.Indicators), func(s indicator.Spec) bool { return s == specs[i] })
			return nil
		})
	})
}

// chartSettings writes the numbers of an indicator as chartParse reads them.
func chartSettings(spec indicator.Spec) string {
	_, settings, _ := strings.Cut(spec.String(), " ")
	return settings
}

// chartParse reads the settings of an indicator, such as "20", "20,2" or "12,26,9".
func chartParse(kind indicator.Kind, text string) (indicator.Spec, error) {
	spec := indicator.Spec{Kind: kind}
	parts := strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ' ' })
	want := strings.Count(chartSettings(indicator.Default(kind)), ",") + 1
	if len(parts) != want {
		return spec, fmt.Errorf("give %d numbers, such as %s", want, chartSettings(indicator.Default(kind)))
	}
	lengths := []*int{&spec.Length, &spec.Slow, &spec.Signal}
	for i, part := range parts {
		var err error
		if kind == indicator.Bollinger && i == 1 {
			spec.Width, err = strconv.ParseFloat(part, 64)
		} else {
			*lengths[i], err = strconv.Atoi(part)
		}
		if err != nil {
			return spec, fmt.Errorf("%q is not a number that fits here", part)
		}
	}
	return spec, spec.Validate()
}
