package terminal

import (
	"slices"
	"strconv"
	"strings"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

func init() {
	Register(Spec{ID: PanelStrategies, Title: "Strategies", New: func() Panel { return &strategiesPanel{} }})
}

// strategiesPanel lists the strategies that are set up on the server. Starting and
// stopping one goes through a review, since both send orders.
type strategiesPanel struct{ cursor sheetCursor }

// The result of the last run is not in the list: the server does not say there
// whether that run was live or in sandbox mode. The runs have both.
var strategiesColumns = []sheetColumn{
	{title: "NAME"},
	{title: "STATE"},
	{title: "KIND", rank: 2},
	{title: "UNDERLYING", rank: 4},
	{title: "TIMES", rank: 5},
	{title: "LIVE RUNS", rank: 3},
}

func (*strategiesPanel) Caption(f Frame) string { return f.Fresh(f.Desk.Strategies.Read) }

func strategiesKeys(f Frame) []string {
	keys := make([]string, len(f.Desk.Strategies.Rows))
	for i, s := range f.Desk.Strategies.Rows {
		keys[i] = strconv.FormatInt(s.ID, 10)
	}
	return keys
}

func (p *strategiesPanel) picked(f Frame) (trade.Strategy, bool) {
	if at := slices.Index(strategiesKeys(f), p.cursor.key); at >= 0 {
		return f.Desk.Strategies.Rows[at], true
	}
	return trade.Strategy{}, false
}

// Needs asks for the runs of the selected strategy, which the pane beside shows.
func (p *strategiesPanel) Needs(f Frame) desk.Needs {
	s, _ := p.picked(f)
	return desk.Needs{Topics: desk.TopicStrategies, Strategy: s.ID}
}

func (p *strategiesPanel) Actions() []Action {
	actions := []Action{
		{ID: "strategies.start", Name: "Start a run of the strategy", Short: "start", Keys: []string{"S"}, Ready: func(f Frame) (bool, string) {
			s, ok := p.picked(f)
			switch {
			case !ok:
				return false, "choose a strategy first"
			case s.Signal:
				return false, "this strategy starts by itself, on its first signal"
			case s.RunID != 0:
				return false, "it is running already"
			}
			return true, ""
		}, Run: func(h Host, f Frame) {
			if s, ok := p.picked(f); ok {
				h.Ticket(ticket.StartStrategy{Strategy: s})
			}
		}},
		{ID: "strategies.stop", Name: "Stop the run and close what it holds", Short: "stop", Keys: []string{"X"}, Ready: func(f Frame) (bool, string) {
			s, ok := p.picked(f)
			switch {
			case !ok:
				return false, "choose a strategy first"
			case s.RunID == 0:
				return false, "it is not running"
			}
			return true, ""
		}, Run: func(h Host, f Frame) {
			if s, ok := p.picked(f); ok {
				h.Review(ticket.StopStrategy{Strategy: s, Run: strategiesRun(f, s)})
			}
		}},
	}
	return append(actions, sheetActions(PanelStrategies, p.move)...)
}

// strategiesRun is the run that is going on, with its mode when that was read.
func strategiesRun(f Frame, s trade.Strategy) trade.StrategyRun {
	for _, run := range f.Desk.Strategies.Runs {
		if run.ID == s.RunID && f.Desk.Strategies.Selected == s.ID {
			return run
		}
	}
	return trade.StrategyRun{ID: s.RunID, StrategyID: s.ID}
}

func (p *strategiesPanel) move(f Frame, by int) { p.cursor.move(strategiesKeys(f), by) }

func (p *strategiesPanel) Click(_ Host, f Frame, _, y int)  { p.cursor.click(strategiesKeys(f), y) }
func (p *strategiesPanel) Wheel(_ Host, f Frame, lines int) { p.move(f, lines) }

func (p *strategiesPanel) View(f Frame) string {
	rows := f.Desk.Strategies.Rows
	if len(rows) == 0 {
		return sheetNote(f, f.Nothing(f.Desk.Strategies.Read, "No strategies. Set one up in OpenAlgo to start and stop it from here."))
	}
	cells := func(i int) []sheetCell { return strategiesCells(f, rows[i]) }
	return Block(sheetDraw(f, strategiesColumns, sheetRows{strategiesKeys(f), cells}, &p.cursor, f.Height), f.Width, f.Height)
}

func strategiesCells(f Frame, s trade.Strategy) []sheetCell {
	kind, state, allowed := "by hand", &f.Theme.Plain, "not allowed"
	if s.Signal {
		kind = "on a signal"
	}
	switch s.Status {
	case trade.StrategyRunning:
		state = &f.Theme.Bold
	case trade.StrategyErrored:
		state = &f.Theme.Warn
	}
	if s.LiveAllowed {
		allowed = "allowed"
	}
	times := strings.Trim(Flat(s.EntryTime)+"-"+Flat(s.ExitTime), "-")
	return []sheetCell{
		{text: Flat(s.Name)}, {Flat(string(s.Status)), state}, {text: kind}, {text: Flat(s.Underlying)}, {text: times}, {text: allowed},
	}
}
