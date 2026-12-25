package terminal

import (
	"slices"
	"strconv"

	"charm.land/lipgloss/v2"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

func init() {
	Register(Spec{ID: PanelRuns, Title: "Runs", New: func() Panel { return &runsPanel{} }})
}

// runsPanel shows the runs of the strategy selected in the pane beside it, and what
// the newest one has reported.
type runsPanel struct {
	top  int
	last int // the largest top at the newest drawing
}

var runsColumns = []sheetColumn{
	{title: "RUN", right: true},
	{title: "MODE"},
	{title: "STARTED"},
	{title: "ENDED"},
	{title: "P&L", right: true},
	{title: "REASON", rank: 1},
}

func (*runsPanel) Caption(f Frame) string {
	for _, s := range f.Desk.Strategies.Rows {
		if s.ID == f.Desk.Strategies.Selected {
			return "of " + s.Name + "  " + f.Fresh(f.Desk.Strategies.RunsRead)
		}
	}
	return ""
}

// Needs keeps the strategy that was selected while the list is not on screen. When none
// was, it is the first, which the list would select.
func (*runsPanel) Needs(f Frame) desk.Needs {
	s := f.Desk.Strategies
	if s.Selected == 0 && len(s.Rows) > 0 {
		s.Selected = s.Rows[0].ID
	}
	return desk.Needs{Topics: desk.TopicStrategies, Strategy: s.Selected}
}

func (p *runsPanel) Actions() []Action {
	return sheetActions(PanelRuns, func(_ Frame, by int) { p.top = min(max(p.top+by, 0), p.last) })
}

func (p *runsPanel) Click(Host, Frame, int, int) {}

func (p *runsPanel) Wheel(_ Host, _ Frame, lines int) { p.top = min(max(p.top+lines, 0), p.last) }

func (p *runsPanel) View(f Frame) string {
	s := f.Desk.Strategies
	switch {
	case s.Selected == 0:
		return sheetNote(f, "Select a strategy to see its runs.")
	case len(s.Runs) == 0:
		return sheetNote(f, f.Nothing(s.RunsRead, "This strategy has not run yet."))
	}
	keys := make([]string, len(s.Runs))
	lines := sheetDraw(f, runsColumns, sheetRows{keys, func(i int) []sheetCell { return runsCells(f, s.Runs[i]) }}, nil, len(s.Runs)+1)
	lines = append(lines, "")
	for _, event := range s.Events {
		lines = append(lines, runsEvent(f, event)...)
	}
	p.last = max(len(lines)-f.Height, 0)
	p.top = min(p.top, p.last)
	return Block(lines[p.top:], f.Width, f.Height)
}

func runsCells(f Frame, run trade.StrategyRun) []sheetCell {
	clock := func(run trade.StrategyRun) (started, ended string) {
		here := f.Now.Location()
		started, ended = run.StartedAt.In(here).Format("02 Jan 15:04"), run.StoppedAt.In(here).Format("02 Jan 15:04")
		if run.StartedAt.IsZero() {
			started = Unknown
		}
		switch {
		case run.Stopping:
			ended = "stopping"
		case run.StoppedAt.IsZero():
			ended = "running"
		}
		return started, ended
	}
	started, ended := clock(run)
	mode := &f.Theme.Quiet
	switch run.Mode {
	case trade.RunLive:
		mode = &f.Theme.Live
	case trade.RunSandbox:
		mode = &f.Theme.Sandbox
	}
	result, style := decimal.NullDecimal{}, f.Theme.Plain
	if !run.StoppedAt.IsZero() { // before that it says nothing
		result = run.Realized
	}
	if result.Valid {
		style = f.Theme.Signed(result.Decimal.Sign())
	}
	profit := f.Held(result, func(d decimal.Decimal) string {
		sign := ""
		if d.IsPositive() {
			sign = "+"
		}
		return sign + f.Money(d)
	})
	return []sheetCell{
		{text: strconv.FormatInt(run.ID, 10)}, {reviewRunName(run.Mode), mode}, {text: started}, {text: ended}, {profit, &style}, {text: Flat(run.StopReason)},
	}
}

// runsEvent writes one line of the log of a run, continued below its text.
func runsEvent(f Frame, event trade.StrategyEvent) []string {
	style := map[string]lipgloss.Style{"warn": f.Theme.Warn, "critical": f.Theme.Alarm}[event.Severity]
	head := event.At.In(f.Now.Location()).Format("15:04:05") + " "
	if slices.Contains([]string{"warn", "critical"}, event.Severity) {
		head += event.Severity + " "
	}
	var lines []string
	for _, line := range sheetWrap(Flat(event.Message), max(f.Width-len(head), 1)) {
		lines = append(lines, Left(head, len(head))+style.Render(line))
		head = Left("", len(head))
	}
	return lines
}
