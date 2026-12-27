package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// entryOrders chooses the kind of the entries: market orders, or limit orders with a cap.
// It opens only while scalping is off.
type entryOrders struct {
	limit bool   // the row with the cursor
	cap   string // what is in the field
	// typed is false as long as the field has the value it came with. The first key then
	// replaces it.
	typed   bool
	problem string // what is wrong, or ""
	back    popup  // the window it was opened from, or nil
}

const (
	unreadCap = "Entries are MARKET orders: the saved cap could not be read"

	// These stand in the turn-on window when the entries are limit orders.
	limitNote   = "The arrow keys send limit orders at once, with no further question. What has not filled after 2 seconds is cancelled. Closing and stops go at the market. Esc turns them off."
	sandboxNote = " The sandbox goes by the last price: all at the limit or none."
)

func newEntryOrders(s *engine.Snapshot, back popup) *entryOrders {
	f := &entryOrders{limit: s.EntryCap.IsSet(), cap: s.EntryCap.String(), back: back}
	if s.EntryCapUnread {
		f.problem = unreadCap + "."
	}
	return f
}

func (*entryOrders) name(*model) string { return "entry orders" }

func (f *entryOrders) press(m *model, key, text string, repeat bool) (tea.Cmd, bool) {
	switch key {
	case keyUp, keyDown:
		f.limit, f.typed, f.problem = key == keyDown, false, ""
	case keyLeft, keyRight, keyTab:
	case keyBack, keyBackH:
		f.limit, f.typed, f.cap, f.problem = true, true, erase(f.cap), ""
	case keyEnter:
		if !repeat && m.confirmed() {
			f.save(m)
		}
	case keyPaste:
		f.limit = true
		f.take(pasteInto(f.cap, f.typed, text, "such as 2%"))
	default:
		if !isOffset(text) {
			return nil, false
		}
		f.limit = true
		f.take(typeInto(f.cap, f.typed, text, fieldRoom))
	}
	return nil, true
}

func (f *entryOrders) take(value, problem string) {
	if f.problem = problem; problem == "" {
		f.cap, f.typed = value, true
	}
}

// chosen returns the choice in the window, or what is wrong with it. There is no cap to
// fall back on: LIMIT without one is refused.
func (f *entryOrders) chosen() (limit market.Offset, problem string) {
	if !f.limit {
		return market.Offset{}, ""
	}
	limit, err := market.ParseOffset(f.cap)
	switch {
	case f.cap == "":
		return limit, "type a cap first, such as 2%"
	case err == nil && limit.IsSet() && !limit.Percent:
		return limit, "the cap is a percentage and ends in %, such as 2%"
	case err == nil:
		err = limit.ValidateCap()
	}
	if err != nil {
		return limit, err.Error()
	}
	return limit, ""
}

func (f *entryOrders) save(m *model) {
	limit, problem := f.chosen()
	if problem != "" {
		f.typed, f.problem = false, problem
		return
	}
	if m.send(engine.SetEntryCap{Cap: limit}) {
		m.popup = f.back
	}
}

func (f *entryOrders) view(m *model, width, _ int) []string {
	t, s := m.theme, m.snap
	width = min(width, 64)
	inner := width - 4

	row := func(chosen bool, text string) string {
		if chosen {
			return left(t.key.Render("> ")+text, inner)
		}
		return left("  "+text, inner)
	}
	lines := []string{
		"", row(!f.limit, "MARKET  "+t.dim.Render("fills at once, at whatever price there is")),
		row(f.limit, "LIMIT   "+t.dim.Render("at most ")+t.offsetBox(f.cap, f.limit, f.typed)+t.dim.Render(" worse than the best price")), "",
	}
	for i, p := range s.Setup.Panels {
		name := "Now"
		if len(s.Setup.Panels) > 1 {
			name = []string{"Call now", "Put now"}[min(i, 1)]
		}
		lines = append(lines, t.dim.Render(left(name, 10))+left(f.now(p), inner-10))
	}
	lines = append(lines, "")
	text, style := "What has not filled after 2 seconds is cancelled, so you can get a part or nothing. "+
		"The cap counts from the ask for a buy and the bid for a sell: it does not limit the spread itself. "+
		"x, h, F6, stops and targets stay market orders.", t.plain
	if f.problem != "" {
		text, style = f.problem, t.warn
	}
	const room = 4
	for _, line := range pad(wrap(text, inner, room), room) {
		lines = append(lines, style.Render(left(line, inner)))
	}
	return m.window(t.frameOff, "ENTRY ORDERS", lines, width, "Enter save   "+m.escHint("cancel"))
}

// now says what an entry would cost with the choice in the window. It is worked out from the
// price on screen; the price at the key press counts.
func (f *entryOrders) now(p engine.Panel) string {
	if p.Instrument.Symbol == "" {
		return "no such contract"
	}
	if f.limit && p.NoLimits {
		return "not possible in a coin yet, use MARKET"
	}
	if !f.limit {
		return "ask " + price(p.Instrument, p.Price.Ask) + ", bid " + price(p.Instrument, p.Price.Bid)
	}
	chosen, problem := f.chosen()
	if problem != "" {
		return unknown
	}
	var words []string
	for _, side := range []trade.Side{trade.Buy, trade.Sell} {
		best, verb, missing := p.Price.Ask, "buy up to ", "buy: no fresh ask"
		if side == trade.Sell {
			best, verb, missing = p.Price.Bid, "sell down to ", "sell: no fresh bid"
		}
		limit, err := p.Instrument.LimitFrom(best, chosen, side == trade.Buy)
		if err != nil || !best.IsPositive() || p.Price.Stale {
			words = append(words, missing)
			continue
		}
		words = append(words, verb+price(p.Instrument, limit))
	}
	return strings.Join(words, ", ")
}

// entryKind names the kind of the entries: MARKET, or LIMIT and its cap. It is empty before
// the engine has read what was saved.
func entryKind(s *engine.Snapshot) string {
	switch {
	case s.At.IsZero():
		return ""
	case s.EntryCap.IsSet():
		return "LIMIT " + s.EntryCap.String()
	}
	return "MARKET"
}

// limitWords says how far an entry can fill, such as "max 114.60" for a buy, or that none
// would be sent: nobody offers a price, the one on screen is old or has just jumped, or it is
// a coin. A closing arrow is a market order.
func limitWords(p engine.Panel, side trade.Side) (words string, usable bool) {
	closes, limit, best, bound, missing := p.BuyCloses, p.BuyLimit, p.Price.Ask, "max ", "no ask"
	if side == trade.Sell {
		closes, limit, best, bound, missing = p.SellCloses, p.SellLimit, p.Price.Bid, "min ", "no bid"
	}
	switch {
	case closes:
		return "MARKET", true
	case p.NoLimits:
		return "not for coins", false
	case !limit.IsPositive() && best.IsPositive():
		return "not now", false
	case !limit.IsPositive():
		return missing, false
	}
	return bound + price(p.Instrument, limit), true
}
