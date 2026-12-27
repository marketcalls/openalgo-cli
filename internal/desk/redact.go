package desk

import (
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// Redacted returns a copy without anything private: funds, profits, quantities
// held, prices paid, order numbers, the broker's name, and texts of the server,
// which can hold any of these. The screen draws from this copy while the privacy
// switch is on, so that a panel cannot show by mistake what it does not have.
//
// What stays: prices, charts, chains, the mode, which contracts are held, and the
// status of orders and strategies.
func (s *Snapshot) Redacted() *Snapshot {
	none := decimal.NullDecimal{}
	out := *s
	out.Server.Broker = ""
	out.Server.Message = hidden(out.Server.Message)
	out.Feed.Message = hidden(out.Feed.Message)

	out.Positions.Read = s.Positions.redacted()
	out.Positions.Totals = nil
	out.Positions.Rows = redactedRows(s.Positions.Rows, func(p *Position) {
		p.Quantity, p.PnL, p.Profit, p.Problem = none, none, none, hidden(p.Problem)
		p.AveragePrice, p.Multiplier = decimal.Zero, decimal.Zero
	})
	out.Orders.Read, out.Orders.Reasons = s.Orders.redacted(), nil
	out.Orders.Rows = redactedRows(s.Orders.Rows, func(o *trade.OrderRow) {
		if o.Status == trade.OrderComplete || o.Filled.Decimal.IsPositive() {
			o.Price, o.Trigger = decimal.Zero, decimal.Zero // about what was paid
		}
		if o.Status == trade.OrderWorking {
			o.StatusText = hidden(o.StatusText) // no word this program knows
		}
		o.ID, o.Reason = "", hidden(o.Reason)
		o.Quantity, o.Filled, o.AveragePrice, o.Limit = decimal.Zero, none, decimal.Zero, decimal.Zero
	})
	out.Trades.Read = s.Trades.redacted()
	out.Trades.Rows = redactedRows(s.Trades.Rows, func(t *trade.TradeRow) {
		t.OrderID, t.Quantity, t.Price = "", decimal.Zero, decimal.Zero
	})
	out.Holdings.Read = s.Holdings.redacted()
	out.Holdings.Book = trade.HoldingBook{Book: trade.Book{Mode: s.Holdings.Book.Mode, At: s.Holdings.Book.At}}
	out.Holdings.Book.Rows = redactedRows(s.Holdings.Book.Rows, func(h *trade.Holding) {
		h.Quantity, h.PnL, h.PnLPercent, h.AveragePrice = none, none, none, decimal.Zero
	})
	out.Funds = Funds{Read: s.Funds.redacted()}
	out.GTTs.Read = s.GTTs.redacted()
	out.GTTs.Rows = redactedRows(s.GTTs.Rows, func(g *trade.GTT) {
		g.ID = ""
		g.Legs = redactedRows(g.Legs, func(l *trade.GTTLeg) {
			l.OrderID, l.Quantity, l.Reason = "", decimal.Zero, hidden(l.Reason)
		})
	})
	out.Strategies.Read = s.Strategies.redacted()
	out.Strategies.RunsRead = s.Strategies.RunsRead.redacted()
	out.Strategies.Rows = redactedRows(s.Strategies.Rows, func(r *trade.Strategy) { r.LastPnL = none })
	out.Strategies.Runs = redactedRows(s.Strategies.Runs, func(r *trade.StrategyRun) { r.Realized = none })
	out.Strategies.Events = redactedRows(s.Strategies.Events, func(e *trade.StrategyEvent) { e.Message = hidden(e.Message) })

	// The reasons a price or a chart could not be read come from the broker too.
	out.Prices = redactedMap(s.Prices, func(p *Price) { p.Problem = hidden(p.Problem) })
	out.Depth = redactedMap(s.Depth, func(d *Depth) { d.Read = d.redacted() })
	out.Charts = redactedMap(s.Charts, func(c *Chart) { c.Read = c.redacted() })
	out.Unknown = redactedMap(s.Unknown, func(why *string) { *why = hidden(*why) })
	out.Intervals.Read = s.Intervals.redacted()
	out.Search.Problem = hidden(s.Search.Problem)
	if s.Chain != nil {
		chain := *s.Chain
		chain.Read, chain.Names = chain.redacted(), chain.Names.redacted()
		out.Chain = &chain
	}
	return &out
}

// Hidden is what stands for a text of the server while the privacy switch is on.
const Hidden = "hidden while private figures are off"

func hidden(text string) string {
	if text == "" {
		return ""
	}
	return Hidden
}

func (r Read) redacted() Read {
	r.Problem = hidden(r.Problem)
	return r
}

func redactedRows[T any](rows []T, change func(*T)) []T {
	if rows == nil {
		return nil
	}
	out := make([]T, len(rows))
	copy(out, rows)
	for i := range out {
		change(&out[i])
	}
	return out
}

func redactedMap[K comparable, V any](from map[K]V, change func(*V)) map[K]V {
	if from == nil {
		return nil
	}
	out := make(map[K]V, len(from))
	for key, value := range from {
		change(&value)
		out[key] = value
	}
	return out
}
