package trade

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/marketcalls/openalgo-cli/internal/wire"
)

// strategyReply is what a start and a stop answer, in a success and in an error.
type strategyReply struct {
	RunID    wire.Number   `json:"run_id"`
	Mode     wire.Text     `json:"mode"`
	Stopping bool          `json:"stop_pending"`
	Legs     []strategyLeg `json:"legs"`
	Exits    []strategyLeg `json:"exits"`
}

type strategyLeg struct {
	Leg    wire.Text `json:"leg_id"`
	OK     bool      `json:"ok"`
	Symbol wire.Text `json:"symbol"`
	Error  wire.Text `json:"error"`
}

// StartStrategy implements Tickets.
func (c *Client) StartStrategy(ctx context.Context, strategyID int64, mode RunMode) StrategyResult {
	if mode != RunLive && mode != RunSandbox {
		return StrategyResult{OrderResult: notSent(errors.New("choose whether the run is live or sandbox"))}
	}
	result, reply := c.sendStrategy(ctx, "/strategy/start", strategyID, map[string]any{"mode": mode})
	if reply == nil {
		return result
	}
	result.RunMode = RunMode(reply.fieldsOfRun.Mode)
	result.Failed = c.failed(reply.fieldsOfRun.Legs)
	switch {
	case reply.success && result.RunID != 0 && result.RunMode == mode:
		result.Outcome = OutcomeAccepted
	case reply.success && result.RunID != 0 && (result.RunMode == RunLive || result.RunMode == RunSandbox):
		result.Outcome = OutcomeWrongMode
	case reply.refusedByRoute() && !entriesMayBeOut(reply.message):
		result.Outcome = OutcomeNotSent
	}
	return result.explained(reply)
}

// entriesMayBeOut reports whether an error of a start can come after entry orders
// were sent. All others are given before the first one.
func entriesMayBeOut(message string) bool {
	return strings.HasPrefix(message, "Every entry order was rejected") || strings.HasPrefix(message, "Could not start the strategy")
}

// StopStrategy implements Tickets.
func (c *Client) StopStrategy(ctx context.Context, strategyID int64) StrategyResult {
	result, reply := c.sendStrategy(ctx, "/strategy/stop", strategyID, map[string]any{})
	if reply == nil {
		return result
	}
	run := reply.fieldsOfRun
	result.Stopping = run.Stopping
	result.Failed = c.failed(run.Exits)
	switch {
	case reply.success && result.RunID != 0:
		result.Outcome = OutcomeAccepted
	case reply.refusedByRoute() && !run.Stopping && len(run.Exits) == 0:
		result.Outcome = OutcomeNotSent
	}
	return result.explained(reply)
}

// runReply is a reply with the fields of a strategy run.
type runReply struct {
	*ticketReply
	fieldsOfRun strategyReply
}

func (c *Client) sendStrategy(ctx context.Context, path string, strategyID int64, body map[string]any) (StrategyResult, *runReply) {
	if strategyID <= 0 {
		return StrategyResult{OrderResult: notSent(errors.New("no strategy is chosen"))}, nil
	}
	body["strategy_id"] = strategyID
	result, reply := c.post(ctx, groupTimeout, path, body)
	// The mode in the reply is that of the run and says nothing about the server.
	result.Mode = ModeUnknown
	if reply == nil {
		return StrategyResult{OrderResult: result}, nil
	}
	run := &runReply{ticketReply: reply}
	for name, into := range map[string]any{
		"run_id": &run.fieldsOfRun.RunID, "mode": &run.fieldsOfRun.Mode, "stop_pending": &run.fieldsOfRun.Stopping,
		"legs": &run.fieldsOfRun.Legs, "exits": &run.fieldsOfRun.Exits,
	} {
		_ = wire.Decode(reply.fields[name], into) // one odd field must not hide the others
	}
	return StrategyResult{OrderResult: result, RunID: run.fieldsOfRun.RunID.Positive().IntPart()}, run
}

// refusedByRoute reports whether the server itself refused a start or a stop. Its
// broker never answers there, so the status is enough.
func (r *runReply) refusedByRoute() bool {
	return r.failure && slices.Contains([]int{
		http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusTooManyRequests,
	}, r.code)
}

func (r StrategyResult) explained(reply *runReply) StrategyResult {
	if r.Message == "" && r.Outcome != OutcomeAccepted {
		r.Message = "the server did not say what became of the run"
		if reply.failure {
			r.Message = readError(reply.code, "").Message
		}
	}
	return r
}

// failed lists the legs that did not work.
func (c *Client) failed(legs []strategyLeg) []string {
	var lines []string
	for _, leg := range legs {
		if !leg.OK {
			line := strings.TrimSpace(fmt.Sprintf("leg %s %s", leg.Leg, leg.Symbol))
			lines = append(lines, c.clean(line+": "+cmp.Or(string(leg.Error), "OpenAlgo gave no reason")))
		}
	}
	return lines
}
