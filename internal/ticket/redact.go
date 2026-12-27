package ticket

import (
	"cmp"
	"slices"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// Redacted returns a copy for the screen while the privacy switch is on.
//
// The review keeps the new order itself, its value and its margin, since no order
// may be sent without showing it. What it loses are figures of the account: the
// money available, the size and the value of the position a full close is about, order
// numbers, and what an order to cancel or change has already done. Reports of earlier
// orders lose everything but their contract, mode and state, how many orders are left
// open, and what became of each line of a CancelAll or a CloseAll.
func (s *Snapshot) Redacted() *Snapshot {
	out := *s
	if s.HeldBy != nil {
		out.HeldBy = &store.Holder{}
	}
	if s.Review != nil {
		review := *s.Review
		review.Request = redactedRequest(review.Request)
		review.Cost.Available = decimal.NullDecimal{}
		review.Cost.MarginProblem = hidden(review.Cost.MarginProblem)
		review.Cost.ChargesProblem = hidden(review.Cost.ChargesProblem)
		if _, closes := review.Request.(Close); closes { // these tell the size of the position
			review.Cost.Value, review.Cost.Charges = nil, trade.Charges{}
		}
		review.Warnings = append([]Warning(nil), review.Warnings...)
		for i := range review.Warnings {
			if w := &review.Warnings[i]; w.Private {
				w.Text = cmp.Or(w.Hidden, desk.Hidden)
			}
		}
		review.Problems = append([]Problem(nil), review.Problems...)
		for i := range review.Problems {
			if p := &review.Problems[i]; p.Private {
				p.Text = cmp.Or(p.Hidden, desk.Hidden)
			}
		}
		out.Review = &review
	}
	out.Reports = make([]Report, len(s.Reports))
	for i, r := range s.Reports {
		line := "an order"
		switch request := r.Request.(type) {
		case StartStrategy, StopStrategy:
			line = "a strategy"
		case CancelAll:
			line = cancelAllLine(request)
		case CloseAll:
			line = closeAllLine(request)
		default:
			if refs := Contracts(request); len(refs) > 0 {
				line = refs[0].Name()
			}
		}
		out.Reports[i] = Report{
			ID: r.ID, Line: line, Mode: ModeOf(r.Request, r.Mode), State: r.State, Astray: r.Astray, Text: cmp.Or(r.Astray, hidden(r.Text)), Left: r.Left,
			Result: trade.OrderResult{Outcome: r.Result.Outcome, Mode: r.Result.Mode, SentAt: r.Result.SentAt, EndedAt: r.Result.EndedAt},
		}
		if r.Lines != nil {
			out.Reports[i].Lines = redactedLines(r.Lines)
			out.Reports[i].Text = out.Reports[i].sumUp()
		}
		for _, leg := range r.Legs {
			out.Reports[i].Legs = append(out.Reports[i].Legs, trade.LegResult{Ref: leg.Ref, Outcome: leg.Outcome})
		}
		for _, o := range r.Orders {
			out.Reports[i].Orders = append(out.Reports[i].Orders, Followed{State: o.State, Row: trade.OrderRow{Order: trade.Order{
				Ref: o.Row.Ref, Product: o.Row.Product, Side: o.Row.Side, PriceType: o.Row.PriceType, Status: o.Row.Status,
			}}})
		}
	}
	out.JournalProblem = hidden(s.JournalProblem)
	if s.Switch != nil {
		change := *s.Switch
		change.Message = cmp.Or(switchReasons[trade.SwitchResult{Outcome: change.Outcome, Message: change.Message}.Reason()], hidden(change.Message))
		out.Switch = &change
	}
	return &out
}

func redactedLines(lines []SweepLine) []SweepLine {
	out := slices.Clone(lines)
	for i := range out {
		l := &out[i]
		l.Order, l.Position = redactedRow(l.Order), redactedPosition(l.Position)
		switch {
		case !l.Private:
		case l.End == SweepCancelled:
			l.Reason = "a part was filled before"
		default:
			l.Reason = hidden(l.Reason)
		}
	}
	return out
}

// switchReasons says in the words of this program why a switch was refused, since the
// trader has to do something about it. They hold nothing private.
var switchReasons = map[trade.SwitchReason]string{
	trade.SwitchNeedsTrader: "this account needs approval for orders, so switch it yourself in the top bar of OpenAlgo in the browser",
	trade.SwitchKeyRefused:  "the API key is wrong, or the broker login has ended",
}

func redactedRow(o trade.OrderRow) trade.OrderRow {
	return trade.OrderRow{Order: trade.Order{
		Ref: o.Ref, Product: o.Product, Side: o.Side, PriceType: o.PriceType, Status: o.Status, Trigger: o.Trigger,
	}, Price: o.Price}
}

func redactedPosition(p trade.Position) trade.Position {
	return trade.Position{Ref: market.Ref{Exchange: p.Exchange, Symbol: p.Symbol}, Product: p.Product}
}

// redactedRequest removes what a request says about the account as it is.
func redactedRequest(request Request) Request {
	standing := func(g trade.GTT) trade.GTT {
		legs := make([]trade.GTTLeg, len(g.Legs))
		for i, leg := range g.Legs {
			legs[i] = trade.GTTLeg{Side: leg.Side, Product: leg.Product, PriceType: leg.PriceType, Price: leg.Price}
		}
		return trade.GTT{Status: g.Status, Active: g.Active, Ref: g.Ref, Kind: g.Kind, Triggers: g.Triggers, Legs: legs}
	}
	switch r := request.(type) {
	case Modify:
		r.Was = redactedRow(r.Was)
		return r
	case Cancel:
		r.Order = redactedRow(r.Order)
		return r
	case CancelAll:
		r.Orders = slices.Clone(r.Orders)
		for i := range r.Orders {
			r.Orders[i] = redactedRow(r.Orders[i])
		}
		return r
	case Close:
		r.Position = redactedPosition(r.Position)
		return r
	case CloseAll:
		r.Positions = slices.Clone(r.Positions)
		for i := range r.Positions {
			p := &r.Positions[i]
			p.Position, p.Orders = redactedPosition(p.Position), slices.Clone(p.Orders)
			for j := range p.Orders {
				p.Orders[j] = redactedRow(p.Orders[j])
			}
			if p.Stays == staysLarge || p.Stays == staysSold { // these tell its size or its side
				p.Stays = "it cannot be closed together with others"
			}
		}
		return r
	case ModifyGTT:
		r.Was = standing(r.Was)
		return r
	case CancelGTT:
		r.Was = standing(r.Was)
		return r
	case StartStrategy:
		r.Strategy.LastPnL = decimal.NullDecimal{}
		return r
	case StopStrategy:
		r.Strategy.LastPnL, r.Run.Realized = decimal.NullDecimal{}, decimal.NullDecimal{}
		return r
	}
	return request
}

func hidden(text string) string {
	if text == "" {
		return ""
	}
	return desk.Hidden
}
