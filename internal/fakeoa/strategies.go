package fakeoa

import (
	"net/http"
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

type strategyEvent struct {
	trade.StrategyEvent
	strategyID, runID int64
}

func init() {
	id := field{name: "strategy_id", required: true, number: true}
	addCall("/strategy/list", schema{{name: "status"}, {name: "q"}}, (*Server).strategiesReply)
	addCall("/strategy/start", schema{id, {name: "mode", required: true, allowed: []string{"live", "sandbox"}}}, (*Server).startReply)
	addCall("/strategy/stop", schema{id}, (*Server).stopReply)
	addCall("/strategy/runs", schema{id, {name: "limit", number: true, check: between(1, 500)}}, (*Server).runsReply)
	addCall("/strategy/events", schema{
		id,
		{name: "run_id", number: true},
		{name: "kind"},
		{name: "severity", allowed: []string{"info", "warn", "critical"}},
		{name: "limit", number: true, check: between(1, 1000)},
	}, (*Server).eventsReply)
}

// AddStrategy adds one that is stopped. LastPnL and RunID follow from its runs.
func (s *Server) AddStrategy(strategy trade.Strategy) {
	s.mu.Lock()
	defer s.mu.Unlock()
	strategy.Status, strategy.RunID = trade.StrategyStopped, 0
	s.books.strategies = append(s.books.strategies, strategy)
}

// AddEvent writes a line into the log of a strategy's newest run.
func (s *Server) AddEvent(strategyID int64, severity, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	runs := s.runsOf(strategyID)
	s.addEvent(strategyID, runs[len(runs)-1].ID, severity, message)
}

func (s *Server) addEvent(strategyID, runID int64, severity, message string) {
	s.books.events = append(s.books.events, strategyEvent{
		StrategyEvent: trade.StrategyEvent{ID: int64(len(s.books.events) + 1), At: time.Now(), Severity: severity, Message: message},
		strategyID:    strategyID, runID: runID,
	})
}

// FinishRun ends the run of a strategy with this result, as its exit time does.
func (s *Server) FinishRun(strategyID int64, realized string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.finishRun(s.strategy(strategyID), "exit_time", decimal.RequireFromString(realized))
}

func (s *Server) finishRun(strategy *trade.Strategy, reason string, realized decimal.Decimal) {
	for i := range s.books.runs {
		if run := &s.books.runs[i]; run.ID == strategy.RunID {
			run.StoppedAt, run.StopReason, run.Realized = time.Now(), reason, decimal.NewNullDecimal(realized)
			s.addEvent(strategy.ID, run.ID, "info", "Run stopped")
		}
	}
	strategy.Status, strategy.RunID = trade.StrategyStopped, 0
}

func (s *Server) strategy(id int64) *trade.Strategy {
	i := slices.IndexFunc(s.books.strategies, func(strategy trade.Strategy) bool { return strategy.ID == id })
	if i < 0 {
		return nil
	}
	return &s.books.strategies[i]
}

func (s *Server) runsOf(strategyID int64) []trade.StrategyRun {
	return slices.DeleteFunc(slices.Clone(s.books.runs), func(run trade.StrategyRun) bool { return run.StrategyID != strategyID })
}

// asked returns the strategy a request names.
func (s *Server) asked(body object) (*trade.Strategy, reply) {
	strategy := s.strategy(value(body, "strategy_id").IntPart())
	if strategy == nil {
		return nil, failure(http.StatusNotFound, "Strategy not found")
	}
	return strategy, reply{}
}

func (s *Server) strategiesReply(object) reply {
	rows := []object{}
	for _, strategy := range slices.Backward(s.books.strategies) {
		kind := "batch"
		if strategy.Signal {
			kind = "signal"
		}
		row := object{
			"id": strategy.ID, "name": strategy.Name, "strategy_kind": kind, "underlying": strategy.Underlying,
			"underlying_exchange": strategy.Exchange, "entry_time": textOrNull(strategy.EntryTime), "exit_time": textOrNull(strategy.ExitTime),
			"product": strategy.Product, "live_enabled": strategy.LiveAllowed, "status": strategy.Status,
			"current_run_id": nil, "last_finalized_run": nil,
		}
		if strategy.RunID != 0 {
			row["current_run_id"] = strategy.RunID
		}
		for _, run := range s.runsOf(strategy.ID) {
			if !run.StoppedAt.IsZero() {
				row["last_finalized_run"] = object{"id": run.ID, "pnl_realized": num(run.Realized.Decimal), "stopped_at": isoTime(run.StoppedAt)}
			}
		}
		rows = append(rows, row)
	}
	return success(object{"data": rows})
}

func textOrNull(text string) any {
	if text == "" {
		return nil
	}
	return text
}

// isoTime writes a time the way the server's strategy tables do, or null.
func isoTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format("2006-01-02T15:04:05.999999-07:00")
}

func (s *Server) startReply(body object) reply {
	strategy, missing := s.asked(body)
	mode := trade.RunMode(text(body, "mode"))
	switch {
	case strategy == nil:
		return missing
	case mode == trade.RunLive && !strategy.LiveAllowed:
		return failure(http.StatusConflict, "This strategy is not enabled for live trading. Enable it on the strategy page, or start it with mode 'sandbox'.")
	case strategy.Signal:
		return failure(http.StatusBadRequest, "This strategy starts on its first signal and cannot be started by hand")
	case strategy.RunID != 0:
		return failure(http.StatusConflict, "This strategy is already running")
	}
	run := trade.StrategyRun{ID: int64(len(s.books.runs) + 1), StrategyID: strategy.ID, Mode: mode, StartedAt: time.Now()}
	s.books.runs = append(s.books.runs, run)
	strategy.Status, strategy.RunID = trade.StrategyRunning, run.ID
	s.addEvent(strategy.ID, run.ID, "info", "Run started")
	return success(object{"run_id": run.ID, "mode": mode, "legs": []object{}})
}

func (s *Server) stopReply(body object) reply {
	strategy, missing := s.asked(body)
	switch {
	case strategy == nil:
		return missing
	case strategy.RunID == 0:
		return failure(http.StatusConflict, "This strategy is not running")
	}
	id := strategy.RunID
	s.finishRun(strategy, "manual", decimal.Zero)
	return success(object{"run_id": id, "stop_pending": false, "exits": []object{}})
}

func (s *Server) runsReply(body object) reply {
	strategy, missing := s.asked(body)
	if strategy == nil {
		return missing
	}
	rows := []object{}
	for _, run := range slices.Backward(s.runsOf(strategy.ID)) {
		row := object{
			"id": run.ID, "strategy_id": run.StrategyID, "mode": run.Mode, "broker": "broker1", "started_at": isoTime(run.StartedAt),
			"stopped_at": isoTime(run.StoppedAt), "stop_reason": textOrNull(run.StopReason), "stop_requested_at": nil, "pnl_realized": nil,
		}
		if run.Realized.Valid {
			row["pnl_realized"] = num(run.Realized.Decimal)
		}
		rows = append(rows, row)
	}
	return success(object{"data": firstOf(rows, body)})
}

func (s *Server) eventsReply(body object) reply {
	strategy, missing := s.asked(body)
	if strategy == nil {
		return missing
	}
	rows := []object{}
	for _, e := range slices.Backward(s.books.events) {
		if _, one := body["run_id"]; e.strategyID != strategy.ID || one && e.runID != value(body, "run_id").IntPart() {
			continue
		}
		rows = append(rows, object{
			"id": e.ID, "run_id": e.runID, "strategy_id": e.strategyID, "ts": isoTime(e.At), "kind": "note",
			"severity": e.Severity, "leg_id": nil, "message": e.Message, "payload": nil,
		})
	}
	return success(object{"data": firstOf(rows, body)})
}

// firstOf returns as many rows as the request asked for.
func firstOf(rows []object, body object) []object {
	limit := 100
	if _, set := body["limit"]; set {
		limit = int(value(body, "limit").IntPart())
	}
	return rows[:min(limit, len(rows))]
}
