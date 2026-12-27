package terminal

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
)

func init() {
	Register(Spec{ID: PanelWatchlist, Title: "Watchlist", New: func() Panel { return &watchlistPanel{} }})
}

// watchlistPanel shows one of the watchlists of prefs with live prices.
type watchlistPanel struct {
	list   int // the watchlist that the cursor belongs to
	cursor sheetCursor
}

var watchlistColumns = []sheetColumn{
	{title: "SYMBOL", tail: true},
	{title: "LAST", right: true},
	{title: "CHG%", right: true},
	{title: "VOLUME", right: true, rank: 1},
	{title: "CHANGE", right: true, rank: 2},
	{title: "BID", right: true, rank: 4},
	{title: "ASK", right: true, rank: 4},
	{title: sheetExchange, rank: 3},
}

// watchlistShown is the watchlist on screen, without changing anything.
func watchlistShown(f Frame) prefs.Watchlist {
	settings := f.Prefs
	return *settings.List()
}

// refs lists the instruments in the order of the screen.
func (p *watchlistPanel) refs(f Frame) []market.Ref {
	if p.list != f.Prefs.Watchlist {
		p.list, p.cursor = f.Prefs.Watchlist, sheetCursor{}
	}
	list := watchlistShown(f)
	if list.Sort == prefs.SortOwn {
		return list.Symbols
	}
	refs := slices.Clone(list.Symbols)
	slices.SortStableFunc(refs, func(a, b market.Ref) int {
		x, y := f.Desk.Prices[a], f.Desk.Prices[b]
		switch list.Sort {
		case prefs.SortChange:
			_, xPercent, xKnown := x.Change()
			_, yPercent, yKnown := y.Change()
			return cmp.Or(watchlistKnownFirst(xKnown, yKnown), yPercent.Cmp(xPercent))
		case prefs.SortVolume:
			return cmp.Or(watchlistKnownFirst(x.Volume.Valid, y.Volume.Valid), y.Volume.Decimal.Cmp(x.Volume.Decimal))
		}
		return cmp.Compare(a.Symbol, b.Symbol)
	})
	return refs
}

func watchlistKnownFirst(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return -1
	}
	return 1
}

func watchlistKeys(refs []market.Ref) []string {
	keys := make([]string, len(refs))
	for i, ref := range refs {
		keys[i] = ref.Name()
	}
	return keys
}

func (p *watchlistPanel) View(f Frame) string {
	refs := p.refs(f)
	if len(refs) == 0 {
		return sheetNote(f, "This list is empty. Add a symbol with +, or the one you look at with w.")
	}
	return Block(sheetDraw(f, watchlistColumns, sheetRows{keys: watchlistKeys(refs), cells: func(i int) []sheetCell {
		return watchlistCells(f, refs[i])
	}}, &p.cursor, f.Height), f.Width, f.Height)
}

func watchlistCells(f Frame, ref market.Ref) []sheetCell {
	in, price := sheetInstrument(f, ref), f.Desk.Prices[ref]
	last := sheetCell{text: Price(in, price.Last)}
	if price.Stale {
		last = sheetCell{last.text + " " + Age(f.Now.Sub(price.At)), &f.Theme.Dim}
	}
	change, percent := sheetCell{text: Unknown}, sheetCell{text: Unknown}
	if points, part, ok := price.Change(); ok {
		sign := ""
		if points.IsPositive() {
			sign = "+"
		}
		style := f.Theme.Signed(points.Sign())
		change, percent = sheetCell{sign + formatPrice(in, points), &style}, sheetCell{sign + part.StringFixed(2), &style}
	}
	volume := Unknown
	if price.Volume.Valid {
		volume = market.Lookup(ref.Exchange).FormatNumber(price.Volume.Decimal, 0)
	}
	return []sheetCell{
		{text: Flat(ref.Symbol)},
		last, percent,
		{text: volume},
		change,
		{text: Price(in, price.Bid)},
		{text: Price(in, price.Ask)},
		{text: Flat(ref.Exchange), style: &f.Theme.Dim},
	}
}

func (p *watchlistPanel) Caption(f Frame) string {
	list := watchlistShown(f)
	text := ""
	if n := len(f.Prefs.Watchlists); n > 1 || list.Name != prefs.Default().Watchlists[0].Name {
		text = fmt.Sprintf("%s, %d of %d", Flat(list.Name), f.Prefs.Watchlist+1, n)
	}
	if list.Sort != prefs.SortOwn {
		text += ", by " + string(list.Sort)
	}
	return strings.TrimPrefix(text, ", ")
}

// Needs names the rows on screen and a few beside them. A list that is sorted by
// live figures needs all of its symbols. Only the selected row can be traded with the
// next key, so only its details go before other reads. The rest come later, because
// their prices are named.
func (p *watchlistPanel) Needs(f Frame) desk.Needs {
	refs := p.refs(f)
	const beside = 3
	from, to := max(p.cursor.top-beside, 0), min(p.cursor.top+f.Height-1+beside, len(refs))
	if from >= to {
		return desk.Needs{}
	}
	needs := desk.Needs{Prices: refs[from:to]}
	if selected := p.Selected(f); selected != (market.Ref{}) {
		needs.Details = []market.Ref{selected}
	}
	if sort := watchlistShown(f).Sort; sort == prefs.SortChange || sort == prefs.SortVolume {
		needs.Prices = refs
	}
	return needs
}

func (p *watchlistPanel) Selected(f Frame) market.Ref {
	refs := p.refs(f)
	if at := p.cursor.pin(watchlistKeys(refs)); at >= 0 {
		return refs[at]
	}
	return market.Ref{}
}

func (p *watchlistPanel) HasRows(f Frame) bool { return len(p.refs(f)) > 0 }

func (p *watchlistPanel) move(f Frame, by int) { p.cursor.move(watchlistKeys(p.refs(f)), by) }

func (p *watchlistPanel) Click(_ Host, f Frame, _, y int) {
	if key, ok := p.cursor.hit(watchlistKeys(p.refs(f)), y); ok {
		p.cursor.key = key
	}
}

func (p *watchlistPanel) Wheel(_ Host, f Frame, lines int) { p.move(f, lines) }

func (p *watchlistPanel) Actions() []Action {
	hasRow := func(f Frame) (bool, string) { return p.Selected(f) != (market.Ref{}), "choose a row first" }
	canMove := func(f Frame) (bool, string) {
		if watchlistShown(f).Sort != prefs.SortOwn {
			return false, "the list is sorted, o goes back to your own order"
		}
		return hasRow(f)
	}
	shift := func(by int) func(Host, Frame) {
		return func(h Host, f Frame) {
			ref := p.Selected(f)
			_ = h.Prefs().Update(func(p *prefs.Prefs) error { p.List().Move(ref, by); return nil })
		}
	}
	other := func(by int) func(Host, Frame) {
		return func(h Host, _ Frame) {
			_ = h.Prefs().Update(func(p *prefs.Prefs) error {
				p.Watchlist = (p.Watchlist + by + len(p.Watchlists)) % len(p.Watchlists)
				return nil
			})
		}
	}
	return append(sheetActions(PanelWatchlist, p.move),
		Action{
			ID: "watchlist.select", Name: "Show this symbol in every pane", Short: "chart", Keys: []string{enterKey},
			Ready: hasRow, Run: func(h Host, f Frame) { h.Select(p.Selected(f)) },
		},
		Action{ID: "watchlist.add", Name: "Add a symbol to the list", Short: "add", Keys: []string{"+", "="}, Run: p.add},
		Action{ID: "watchlist.remove", Name: "Remove the symbol from the list", Short: "remove", Keys: []string{"x"}, Ready: hasRow, Run: p.remove},
		Action{
			ID: "watchlist.sort", Name: "Sort by name, change or volume, or as you put them", Short: "sort", Keys: []string{"o"},
			Run: func(h Host, _ Frame) {
				_ = h.Prefs().Update(func(p *prefs.Prefs) error { p.List().Sort = p.List().Sort.Next(); return nil })
			},
		},
		Action{ID: "watchlist.move-up", Name: "Move the symbol up", Keys: []string{"shift+up"}, Ready: canMove, Run: shift(-1)},
		Action{ID: "watchlist.move-down", Name: "Move the symbol down", Keys: []string{"shift+down"}, Ready: canMove, Run: shift(1)},
		Action{ID: "watchlist.previous", Name: "Go to the list before", Keys: []string{"["}, Run: other(-1)},
		Action{ID: "watchlist.next", Name: "Go to the next list", Keys: []string{"]"}, Run: other(1)},
		Action{ID: "watchlist.new", Name: "Make a new list", Keys: []string{"n"}, Run: func(h Host, _ Frame) {
			h.Prompt("Name of the new list", "", func(h Host, name string) error {
				return h.Prefs().Update(func(p *prefs.Prefs) error { return p.AddList(name) }) //nolint:wrapcheck // the text is for the trader
			})
		}},
		Action{ID: "watchlist.rename", Name: "Rename the list", Keys: []string{"e"}, Run: func(h Host, f Frame) {
			h.Prompt("Name of the list", watchlistShown(f).Name, func(h Host, name string) error {
				return h.Prefs().Update(func(p *prefs.Prefs) error { return p.Rename(name) }) //nolint:wrapcheck // the text is for the trader
			})
		}},
		Action{
			ID: "watchlist.remove-list", Name: "Remove the whole list", Keys: []string{"X"},
			Ready: func(f Frame) (bool, string) { return len(f.Prefs.Watchlists) > 1, prefs.ErrLastList.Error() },
			Run: func(h Host, f Frame) {
				list := watchlistShown(f)
				h.Ask(fmt.Sprintf("Remove the list %q with its %d symbols?", Flat(list.Name), len(list.Symbols)), func(h Host) {
					err := h.Prefs().Update(func(p *prefs.Prefs) error {
						if p.List().Name != list.Name { // another window has changed the lists
							return errors.New("that list is not on screen any more, so nothing was removed")
						}
						return p.RemoveList()
					})
					if err != nil {
						h.Say(ticket.LevelNote, sentence(err.Error()))
					}
				})
			},
		},
	)
}

func (p *watchlistPanel) add(h Host, _ Frame) {
	h.Find("Add a symbol", FindSymbols, func(h Host, found desk.SearchResult) {
		if err := h.Prefs().Update(func(p *prefs.Prefs) error { return p.List().Add(found.Ref) }); err != nil {
			h.Say(ticket.LevelNote, Flat(found.Symbol)+": "+err.Error()+".")
			return
		}
		p.cursor.key = found.Name()
	})
}

// remove takes the selected row out and selects the one that follows.
func (p *watchlistPanel) remove(h Host, f Frame) {
	ref, keys := p.Selected(f), watchlistKeys(p.refs(f))
	at := slices.Index(keys, ref.Name())
	_ = h.Prefs().Update(func(p *prefs.Prefs) error { p.List().Remove(ref); return nil })
	if keys = slices.Delete(keys, at, at+1); len(keys) > 0 {
		p.cursor.key = keys[min(at, len(keys)-1)]
	} else {
		p.cursor = sheetCursor{}
	}
	h.Say(ticket.LevelNote, Flat(ref.Symbol)+" was removed from the list.")
}
