package tui

import (
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
)

const (
	// typingPause is how long typing must stop before the server is asked.
	typingPause = 250 * time.Millisecond
	// searchFrom is how many letters a search needs.
	searchFrom = 2
	searchMax  = 40
)

// searchBox finds a symbol. With nothing typed it lists what was open before.
type searchBox struct {
	text   string
	edit   int // counts changes, so that only the last one starts a search
	choice int // the selected row, or -1
}

func (*searchBox) name(*model) string { return "search" }

func (b *searchBox) press(m *model, key, text string, repeat bool) (tea.Cmd, bool) {
	rows := b.rows(m.snap)
	switch {
	case key == keyUp:
		b.choice = max(b.choice-1, -1)
	case key == keyDown:
		b.choice = min(b.choice+1, len(rows)-1)
	case key == keyLeft, key == keyRight, key == keyTab:
	case key == keyEnter:
		if !repeat && m.confirmed() {
			b.open(m, rows)
		}
	case key == keyBack, key == "ctrl+h":
		if b.text != "" {
			return b.set(b.text[:len(b.text)-1]), true
		}
	case key == "ctrl+u":
		return b.set(""), true
	case text != "":
		return b.set(b.text + strings.ToUpper(clean(text))), true
	}
	return nil, true
}

func (b *searchBox) set(text string) tea.Cmd {
	b.text = text[:min(len(text), searchMax)]
	b.choice = -1
	b.edit++
	edit := b.edit
	return tea.Tick(typingPause, func(time.Time) tea.Msg { return searchMsg{edit} })
}

// paused asks the engine once typing has stopped.
func (b *searchBox) paused(m *model, edit int) {
	if edit == b.edit && len(b.text) >= searchFrom {
		m.send(engine.Search{Text: b.text})
	}
}

// row is one thing that can be opened.
type row struct {
	choose engine.Choose
	what   string
	exact  bool
}

// rows lists the recent symbols, or the results when they belong to what is
// typed now.
func (b *searchBox) rows(s *engine.Snapshot) []row {
	var out []row
	if b.text == "" {
		for _, c := range s.Search.Recent {
			out = append(out, recentRow(c))
		}
		return out
	}
	if s.Search.Text != b.text {
		return nil
	}
	for _, r := range s.Search.Results {
		out = append(out, row{
			choose: engine.Choose{Symbol: r.Symbol, Exchange: r.Exchange},
			what:   resultLabel(r),
			exact:  r.Match == market.MatchExact,
		})
	}
	return out
}

func recentRow(c store.Choice) row {
	what := "single symbol"
	if c.Options {
		what = strings.TrimSpace("options " + c.Expiry.Compact())
	}
	return row{choose: engine.Choose{Symbol: c.Symbol, Exchange: c.Exchange, Expiry: c.Expiry}, what: what}
}

func resultLabel(r engine.SearchResult) string {
	if r.Options {
		return "options"
	}
	in := r.Instrument
	what := map[market.Kind]string{
		market.KindEquity: "stock", market.KindIndex: "index, prices only", market.KindFuture: "future",
		market.KindPerpetual: "perpetual future", market.KindOption: "option", market.KindSpot: "coin",
	}[in.Kind]
	if what == "" {
		what = "kind not known"
	}
	if !in.Expiry.IsZero() {
		what += " " + in.Expiry.Compact()
	}
	if in.LotSize.IsPositive() && in.Kind != market.KindEquity {
		what += ", lot " + in.LotSize.String()
	}
	return what
}

// open opens the selected row. Without a selection only a single exact match may
// be opened: GOLD must not open GOLDM.
func (b *searchBox) open(m *model, rows []row) {
	picked := b.choice
	if picked < 0 {
		for i, r := range rows {
			if r.exact {
				if picked >= 0 {
					picked = -1
					break
				}
				picked = i
			}
		}
	}
	if picked < 0 || picked >= len(rows) {
		m.refuse("select a symbol with Down first", keyEnter, 1)
		return
	}
	if m.send(rows[picked].choose) {
		m.popup = nil
	}
}

func (b *searchBox) view(m *model, width, height int) []string {
	t, s := m.theme, m.snap
	width = min(width, 72)
	inner := width - 4
	lines := []string{"", left(t.key.Render("> ")+t.bold.Render(b.text+"_"), inner), ""}

	rows := b.rows(s)
	var status string
	switch {
	case b.text == "" && len(rows) > 0:
		status = "Opened before. On the main screen the keys 1 to 9 open them."
	case b.text == "":
		status = "Type a symbol or the name of an underlying."
	case len(b.text) < searchFrom:
		status = "Type at least two letters."
	case s.Search.Text != b.text, s.Search.Busy:
		status = "Searching..."
	case s.Search.Problem != "":
		status = "The search failed: " + flat(s.Search.Problem)
	case len(rows) == 0:
		status = "Nothing found."
	default:
		status = strconv.Itoa(len(rows)) + " found"
	}
	lines = append(lines, t.dim.Render(left(status, inner)))

	room := max(min(height-2, 16)-len(lines)-1, 1)
	first := max(min(b.choice-room/2, len(rows)-room), 0)
	for i := first; i < first+room; i++ {
		if i >= len(rows) {
			lines = append(lines, "")
			continue
		}
		r := rows[i]
		mark := "  "
		if b.text == "" {
			mark = strconv.Itoa(i+1) + " "
		}
		line := left(mark+left(flat(r.choose.Symbol), 28)+left(flat(r.choose.Exchange), 13)+r.what, inner)
		switch {
		case i == b.choice:
			line = t.pick.Render(">" + line[1:])
		case b.choice < 0 && r.exact:
			line = t.bold.Render(line)
		}
		lines = append(lines, line)
	}
	lines = append(lines, "")
	return m.window(t.frameOff, "OPEN A SYMBOL", lines, width, "Down select   Enter open   "+m.escHint("close"))
}
