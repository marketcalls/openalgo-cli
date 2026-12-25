package terminal

import (
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

func strategyFrame(width, height int) Frame {
	f := sampleFrame(width, height, false)
	f.Desk.Strategies.Rows = append(f.Desk.Strategies.Rows,
		trade.Strategy{ID: 8, Name: "Breakout", Signal: true, Status: trade.StrategyStopped},
		trade.Strategy{ID: 9, Name: "Evening", Status: trade.StrategyStopped},
	)
	f.Desk.Strategies.Runs = append(f.Desk.Strategies.Runs, trade.StrategyRun{
		ID: 39, StrategyID: 7, Mode: trade.RunLive, StartedAt: sampleTime.Add(-26 * time.Hour), StoppedAt: sampleTime.Add(-24 * time.Hour), StopReason: "stop loss", Realized: null("-5024"),
	})
	return f
}

func TestStrategies(t *testing.T) {
	p := &strategiesPanel{}
	h := newHand(t, p, strategyFrame(100, 10))
	wants(t, h.view(), "Morning straddle", "running", "Breakout", "on a signal")
	lacks(t, h.view(), "7,531") // the last result has no mode here, so it is not shown

	if reviewed, _, why := h.requests("S"); len(reviewed) != 0 || why != "it is running already" {
		t.Errorf("S: %q", why)
	}
	reviewed, _, _ := h.requests("X")
	stop, ok := reviewed[0].(ticket.StopStrategy)
	if !ok || stop.Strategy.ID != 7 || stop.Run.ID != 42 || stop.Run.Mode != trade.RunSandbox {
		t.Errorf("X reviews %+v", reviewed)
	}

	h.keys("down")
	if p.Needs(h.f).Strategy != 8 {
		t.Errorf("the runs of %d are wanted", p.Needs(h.f).Strategy)
	}
	if _, opened, why := h.requests("S"); len(opened) != 0 || why == "" {
		t.Errorf("a strategy that waits for a signal is started: %+v", opened)
	}
	h.keys("down")
	if _, _, why := h.requests("X"); why != "it is not running" {
		t.Errorf("X: %q", why)
	}
	_, opened, _ := h.requests("S")
	start, ok := opened[0].(ticket.StartStrategy)
	if !ok || start.Strategy.ID != 9 || start.Mode != "" {
		t.Errorf("S opens %+v", opened)
	}
}

// The mode of a run is only taken from the runs of the same strategy.
func TestStrategiesRunOfAnother(t *testing.T) {
	f := strategyFrame(100, 10)
	f.Desk.Strategies.Selected = 9
	run := strategiesRun(f, f.Desk.Strategies.Rows[0])
	if run.ID != 42 || run.Mode != "" {
		t.Errorf("%+v", run)
	}
}

func TestRuns(t *testing.T) {
	p := &runsPanel{}
	h := newHand(t, p, strategyFrame(100, 10))
	wants(t, h.view(), "42", "SANDBOX", "running", "39", "LIVE", "-5,024.00", "stop loss", "secret event")
	lacks(t, h.view(), "7,531") // a run that goes on has no result
	if needs := p.Needs(h.drawing()); needs.Strategy != 7 || needs.Topics&desk.TopicStrategies == 0 {
		t.Errorf("%+v", needs)
	}
	if got := p.Caption(h.drawing()); got != "of Morning straddle  "+h.f.Fresh(h.f.Desk.Strategies.RunsRead) {
		t.Errorf("%q", got)
	}
	h.f.Private = true
	lacks(t, h.view(), "5,024", "secret")

	h.f.Private = false
	h.f.Height = 3
	h.view()
	h.keys("end")
	wants(t, h.view(), "secret event")
	h.keys("home")
	wants(t, h.view(), "RUN")
	h.f.Desk.Strategies.Selected = 0
	wants(t, h.view(), "Select a strategy")
}
