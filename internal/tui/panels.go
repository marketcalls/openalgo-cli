package tui

import (
	"fmt"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/marketcalls/openalgo-cli/internal/chart"
	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// The names of the keys that trade each panel, and the side of each.
type pair struct {
	key  string
	side trade.Side
}

var (
	firstPairs  = [2]pair{{"Up", trade.Buy}, {"Down", trade.Sell}}
	secondPairs = [2]pair{{"Right", trade.Buy}, {"Left", trade.Sell}}
)

// panels draws what can be traded: the call, the strikes and the put, or one
// instrument with its order book. It returns the titles for the line above, the
// lines, and the joints for the line below.
func (m *model) panels(b border, style lipgloss.Style, inner, height int) (titles []mark, lines []string, joints []mark) {
	t, s := m.theme, m.snap
	setup := s.Setup
	switch {
	case setup.Problem != "":
		return []mark{caption(2, setupLabel(setup), t.bold)}, notice(t.warn, sentence(setup.Problem)+" "+sentence(setup.Advice), inner, height), nil
	case setup.Loading:
		return []mark{caption(2, setupLabel(setup), t.bold)}, notice(t.dim, "Reading the contracts from the server...", inner, height), nil
	case setup.Kind == engine.SetupNone && s.Mode == trade.ModeUnknown:
		return []mark{caption(2, "STARTING", t.bold)}, notice(t.dim, "Reading the account from the server...", inner, height), nil
	case setup.Kind == engine.SetupNone || len(setup.Panels) == 0:
		return []mark{caption(2, "NO SYMBOL", t.bold)}, notice(t.dim, "Nothing is open. Press / to find a symbol.", inner, height), nil
	}

	side := style.Render(b.v)
	if setup.Kind == engine.SetupSingle {
		a := inner * 2 / 5
		rest := inner - a - 1
		p := setup.Panels[0]
		one, book := m.panel(p, firstPairs, a, height), depth(t, p, rest, height)
		for i := range height {
			lines = append(lines, one[i]+side+book[i])
		}
		titles = []mark{
			caption(2, label(p.Instrument, setup), t.bold),
			{a + 1, b.t, style},
		}
		size, at := depthColumns(p, rest)
		end := a + 1
		for i, title := range []string{"BUYERS", "BID", "ASK", "SELLERS"} {
			end += []int{size, at, at, size}[i]
			titles = append(titles, caption(end-len(title)-1, title, t.dim))
		}
		return titles, lines, []mark{{a + 1, b.b, style}}
	}

	a := (inner - 2) * 24 / 76
	middle := inner - 2 - 2*a
	call, put := setup.Panels[0], setup.Panels[len(setup.Panels)-1]
	left, right := m.panel(call, firstPairs, a, height), m.panel(put, secondPairs, a, height)
	ladder := m.ladder(middle, height)
	for i := range height {
		lines = append(lines, left[i]+side+ladder[i]+side+right[i])
	}
	joint1, joint2 := a+1, a+middle+2
	callTitle, putTitle := "CALL", "PUT"
	if s.Ladder != nil {
		callTitle += " " + s.Ladder.Strike.String()
		putTitle += " " + s.Ladder.Strike.String()
		switch s.Ladder.Right {
		case market.Call:
			callTitle += " (chart)"
		case market.Put:
			putTitle += " (chart)"
		}
	}
	return []mark{
		caption(2, callTitle, t.bold),
		{joint1, b.t, style},
		caption(joint1+2, "STRIKES", t.bold), caption(joint1+12, m.fromMoney(), t.dim),
		{joint2, b.t, style},
		caption(joint2+2, putTitle, t.bold),
	}, lines, []mark{{joint1, b.b, style}, {joint2, b.b, style}}
}

// notice fills an area with one text in its middle.
func notice(style lipgloss.Style, text string, width, height int) []string {
	lines := make([]string, height)
	text2 := wrap(text, width-4, height)
	for i, line := range text2 {
		lines[(height-len(text2))/2+i] = style.Render(center(line, width))
	}
	return lines
}

// panel draws one contract: its prices, and what the two keys do.
func (m *model) panel(p engine.Panel, keys [2]pair, width, height int) []string {
	t := m.theme
	lines := make([]string, height)
	if p.Instrument.Symbol == "" {
		copy(lines, notice(t.dim, "no such contract", width, height))
		for i := range lines {
			lines[i] = left(lines[i], width)
		}
		return lines
	}

	digits := priceWidth(p.Instrument, p.Price.Last, p.Price.Bid, p.Price.Ask)
	line := func(name string, value decimal.Decimal, style lipgloss.Style) string {
		return " " + t.dim.Render(left(name, 5)) + style.Render(right(price(p.Instrument, value), digits))
	}
	lines[0] = line("last", p.Price.Last, t.bold) + " " + m.freshness(p.Price)
	lines[1] = line("bid", p.Price.Bid, t.plain)
	lines[2] = line("ask", p.Price.Ask, t.plain)

	last := min(height-2, 4)
	switch {
	case p.Blocked != "":
		for i, text := range wrap(p.Blocked, width-2, 2) {
			lines[last+i] = " " + t.warn.Render(text)
		}
	default:
		for i, k := range keys {
			lines[last+i] = m.keyLine(k, p, width)
		}
	}
	for i := range lines {
		lines[i] = left(lines[i], width)
	}
	return lines
}

// keyLine says what a key does now: Up BUY 130 while keys are orders, or how far a limit
// order can fill, and nothing that looks live otherwise. A price is never cut.
func (m *model) keyLine(k pair, p engine.Panel, width int) string {
	t := m.theme
	if !m.snap.Activation.On || m.stale() {
		return " " + t.dim.Render(left(k.key, 6)+strings.ToLower(string(k.side))+" (off)")
	}
	text, size, style := string(k.side), "", t.side(k.side).Bold(true)
	if p.Quantity.IsPositive() {
		size = p.Quantity.String()
	}
	key := " " + t.key.Render(left(k.key, 6))
	if !m.snap.EntryCap.IsSet() {
		if size != "" {
			text = left(text, 5) + size
		}
		return key + style.Render(text)
	}
	words, usable := limitWords(p, k.side)
	if !usable {
		return key + t.warn.Render(left(text, 5)+words)
	}
	text = left(text, 5) + words
	if with := left(string(k.side), 5) + size + " " + words; size != "" && width >= sizeFrom && 7+len(with) <= width {
		text = with
	}
	if 7+len(text) > width {
		text = left(string(k.side), 5) + "LIMIT"
	}
	return key + style.Render(text)
}

// sizeFrom is how wide a panel must be to name the quantity beside the limit.
const sizeFrom = 30

// freshness says when a price is old or comes from a slower source.
func (m *model) freshness(p engine.Price) string {
	switch {
	case p.Stale && p.At.IsZero():
		return m.theme.warn.Render("none")
	case p.Stale:
		return m.theme.warn.Render("old " + age(m.snap.At.Sub(p.At)))
	case p.Source == engine.PriceQuote:
		return m.theme.warn.Render("slow")
	}
	return ""
}

// ladder draws the strikes around the chosen one, which has an arrow on both
// sides. The strike at the money has a star.
func (m *model) ladder(width, height int) []string {
	t, l := m.theme, m.snap.Ladder
	lines := make([]string, height)
	for i := range lines {
		lines[i] = strings.Repeat(" ", width)
	}
	if l == nil {
		return lines
	}
	strikes, chosen := 0, 0
	for i, r := range l.Rows {
		strikes = max(strikes, len(r.Strike.String()))
		if r.Selected {
			chosen = i
		}
	}
	first := max(min(chosen-height/2, len(l.Rows)-height), 0)
	space := width - 3 - strikes // two arrows and the star
	calls := space / 2
	puts := space - calls
	for i := range height {
		if first+i >= len(l.Rows) {
			break
		}
		r := l.Rows[first+i]
		star, start, end := " ", " ", " "
		style := t.plain
		if r.AtMoney {
			star = "*"
		}
		if r.Selected {
			start, end, style = ">", "<", t.pick
		}
		call, put := setupPrice(m.snap.Setup, 0, r.Call), setupPrice(m.snap.Setup, 1, r.Put)
		line := start + right(call, calls-1) + right(star, 2) + right(r.Strike.String(), strikes) + right(put, puts) + end
		lines[i] = style.Render(left(line, width))
	}
	return lines
}

// setupPrice writes a price the way the contract of that panel does.
func setupPrice(s engine.Setup, panel int, p decimal.Decimal) string {
	if panel >= len(s.Panels) {
		return price(market.Instrument{}, p)
	}
	return price(s.Panels[panel].Instrument, p)
}

func (m *model) fromMoney() string {
	l := m.snap.Ladder
	switch {
	case l == nil || !l.FromMoneyKnown:
		return ""
	case l.FromMoney == 0:
		return "at the money"
	case l.FromMoney > 0:
		return fmt.Sprintf("%d above ATM", l.FromMoney)
	}
	return fmt.Sprintf("%d below ATM", -l.FromMoney)
}

// depth draws the order book of one instrument: buyers on the left, sellers on
// the right, the best prices on top.
func depth(t theme, p engine.Panel, width, height int) []string {
	lines := make([]string, height)
	if len(p.Bids) == 0 && len(p.Asks) == 0 {
		copy(lines, notice(t.dim, "the order book is not known", width, height))
		for i := range lines {
			lines[i] = left(lines[i], width)
		}
		return lines
	}
	size, at := depthColumns(p, width)
	level := func(levels []trade.Level, i int) (at, size string) {
		if i >= len(levels) {
			return "", ""
		}
		return price(p.Instrument, levels[i].Price), levels[i].Quantity.String()
	}
	for i := range height {
		bid, buyers := level(p.Bids, i)
		ask, sellers := level(p.Asks, i)
		lines[i] = left(t.dim.Render(right(buyers, size-1))+t.gain.Render(right(bid, at))+
			t.loss.Render(right(ask, at))+t.dim.Render(right(sellers, size)), width)
	}
	return lines
}

// depthColumns returns how wide the quantities and the prices of an order book
// are. The first column ends one cell early, so that nothing touches the frame.
func depthColumns(p engine.Panel, width int) (size, at int) {
	var prices []decimal.Decimal
	for _, level := range slices.Concat(p.Bids, p.Asks) {
		prices = append(prices, level.Price)
	}
	at = max(width/4, priceWidth(p.Instrument, prices...)+1)
	return (width - 2*at) / 2, at
}

// priceWidth returns the room for prices of an instrument. It is the same for all
// but the longest, so that nothing moves when a price changes.
func priceWidth(in market.Instrument, prices ...decimal.Decimal) int {
	width := 10
	for _, p := range prices {
		width = widest(width, price(in, p))
	}
	return width
}

// panelLines is what can be traded in two lines, for when the chart has the screen: the
// call above the put, or one instrument above its keys.
func (m *model) panelLines(width int) []string {
	t, setup := m.theme, m.snap.Setup
	if len(setup.Panels) == 1 {
		p := setup.Panels[0]
		keys := m.keyLine(firstPairs[0], p, width/2) + "  " + m.keyLine(firstPairs[1], p, width/2)
		if p.Blocked != "" {
			keys = " " + t.warn.Render("blocked: "+flat(p.Blocked))
		}
		return []string{m.priceLine(p, width), keys}
	}
	keys, room := m.shortKeys(width)
	var lines []string
	for i, p := range setup.Panels {
		text := m.priceLine(p, width-room)
		if p.Blocked != "" {
			lines = append(lines, text+"  "+t.warn.Render("blocked: "+flat(p.Blocked)))
			continue
		}
		lines = append(lines, left(text+keys[i], width))
	}
	return lines
}

// shortKeys is what the keys of each panel do, for the lines with the prices, and the room
// that takes. How far a limit order can fill is there when nothing else has to give way.
// That it is one is in the second line of the screen.
func (m *model) shortKeys(width int) (keys []string, room int) {
	t, s := m.theme, m.snap
	least := len("  Right BUY  Left SELL")
	if !s.Activation.On {
		return make([]string, len(s.Setup.Panels)), least
	}
	prices := 0
	for _, p := range s.Setup.Panels {
		prices = max(prices, lipgloss.Width(m.priceLine(p, 2*width)))
	}
	for _, whole := range []bool{true, false} {
		keys, room = nil, least
		for i, p := range s.Setup.Panels {
			pairs, text := firstPairs, ""
			if i > 0 {
				pairs = secondPairs
			}
			for _, k := range pairs {
				words, style := string(k.side), t.side(k.side).Bold(true)
				if s.EntryCap.IsSet() {
					limit, usable := limitWords(p, k.side)
					switch {
					case !usable:
						words, style = limit, t.warn
					case whole:
						words += " " + limit
					}
				}
				text += "  " + t.key.Render(k.key) + " " + style.Render(words)
			}
			keys, room = append(keys, text), max(room, lipgloss.Width(text))
		}
		if prices+room <= width {
			break
		}
	}
	return keys, room
}

// priceLine is the name and the prices of a contract in at most width cells. The numbers
// are always whole, and the name gets what they leave. It is as wide for the call as for
// the put, so that the prices are below each other.
func (m *model) priceLine(p engine.Panel, width int) string {
	t, setup := m.theme, m.snap.Setup
	last, bid, ask := price(p.Instrument, p.Price.Last), price(p.Instrument, p.Price.Bid), price(p.Instrument, p.Price.Ask)
	digits := widest(10, " "+last, " "+bid, " "+ask)
	name := 17
	for _, other := range setup.Panels {
		name = widest(name, label(other.Instrument, setup))
	}
	name = min(name, width-len("   bid  ask")-3*digits)
	return " " + t.bold.Render(left(label(p.Instrument, setup), name)+right(last, digits)) +
		t.dim.Render("  bid") + right(bid, digits) + t.dim.Render("  ask") + right(ask, digits)
}

// ---------------------------------------------------------------------------
// The chart
// ---------------------------------------------------------------------------

func (m *model) chartRule(b border, style lipgloss.Style, first, last string, width int, joints ...mark) string {
	title := "CHART"
	marks := joints
	if c := m.snap.Chart; c != nil {
		title += " " + label(c.Instrument, m.snap.Setup) + " " + c.Interval.Code
		marks = append([]mark{caption(width-16, "t interval", m.theme.dim)}, joints...)
	}
	return rule(b, style, first, last, width, append([]mark{caption(2, title, m.theme.bold)}, marks...)...)
}

// chartLines draws the candles with the entry, stop and target of the position
// in the same instrument.
func (m *model) chartLines(width, height int) []string {
	c := m.snap.Chart
	if c == nil {
		lines := notice(m.theme.dim, "Reading the price history...", width, height)
		for i := range lines {
			lines[i] = left(lines[i], width)
		}
		return lines
	}
	location := market.Lookup(c.Instrument.Exchange).Location
	_, there := m.now.In(location).Zone()
	_, here := m.now.Local().Zone() // the messages and orders have the time of this computer
	options := chart.Options{
		Width: width, Height: height,
		Location:    location,
		ShowZone:    there != here,
		FormatPrice: c.Instrument.FormatPrice,
		Styles:      m.theme.chart,
		ASCII:       m.ascii,
	}
	for _, p := range m.snap.Setup.Panels {
		if p.Instrument.Ref == c.Instrument.Ref {
			options.Last = p.Price.Last
		}
	}
	for _, p := range m.snap.Positions {
		if p.Key.Ref() != c.Instrument.Ref || p.Mode != m.snap.Mode {
			continue
		}
		for _, l := range []chart.Line{{Kind: chart.LineEntry, Price: p.Entry}, {Kind: chart.LineStop, Price: p.Stop.StopPrice}, {Kind: chart.LineTarget, Price: p.Stop.Target}} {
			if l.Price.IsPositive() {
				options.Lines = append(options.Lines, l)
			}
		}
	}
	series := c.Series
	series.Notice, series.Interval.Code = flat(series.Notice), flat(series.Interval.Code)
	return strings.Split(chart.Draw(series, options), "\n")
}
