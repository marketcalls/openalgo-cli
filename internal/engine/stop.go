package engine

import (
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/shopspring/decimal"
)

// hit is the level a price has reached.
type hit uint8

const (
	hitNothing hit = iota
	hitStop
	hitTarget
)

// levels works out the stop, target and trail of a position from its entry
// price. One that is not set, or that would be at zero or below, does not exist.
func levels(long bool, p market.Protection, entry decimal.Decimal) store.Stop {
	s := store.Stop{Long: long, Protection: p, Best: entry, TrailPoints: p.Trail.Points(entry)}
	if p.Stop.IsSet() {
		s.StopPrice = ahead(long, entry, p.Stop.Points(entry).Neg())
	}
	if p.Target.IsSet() {
		s.TargetPrice = ahead(long, entry, p.Target.Points(entry))
	}
	return s
}

// ahead returns the price that many points in the position's favor, or zero when
// there is no such price.
func ahead(long bool, price, points decimal.Decimal) decimal.Decimal {
	if !long {
		points = points.Neg()
	}
	if price = price.Add(points); price.IsPositive() {
		return price
	}
	return decimal.Zero
}

// better returns the price that is further in the position's favor. A zero price
// is not known and never wins.
func better(long bool, a, b decimal.Decimal) decimal.Decimal {
	switch {
	case a.IsZero():
		return b
	case b.IsZero(), a.GreaterThan(b) == long:
		return a
	}
	return b
}

// added returns the protection after the position grew to a new average entry.
// The target and the trail follow the new average. The stop only moves when that
// makes it tighter.
func added(s store.Stop, entry decimal.Decimal) store.Stop {
	next := levels(s.Long, s.Protection, entry)
	next.StopPrice = better(s.Long, s.StopPrice, next.StopPrice)
	next.Best = better(s.Long, s.Best, entry)
	return next
}

// judge moves a trailing stop and says whether the price has reached the stop or
// the target. It follows evaluate_position in the server's
// services/risk/position.py, in the continuous mode: the trail moves first, only
// towards the price; it begins once the best price is ahead of the entry by 1.0
// or by the trail, whichever is smaller; and the stop wins when both are reached.
func judge(s store.Stop, entry, price decimal.Decimal) (store.Stop, hit) {
	if !price.IsPositive() {
		return s, hitNothing
	}
	if s.Best.IsZero() {
		s.Best = entry
	}
	s.Best = better(s.Long, s.Best, price)

	if s.TrailPoints.IsPositive() && entry.IsPositive() {
		gain := s.Best.Sub(entry)
		if !s.Long {
			gain = gain.Neg()
		}
		begin := decimal.Min(s.TrailPoints, decimal.NewFromInt(1))
		if gain.GreaterThanOrEqual(begin) {
			s.StopPrice = better(s.Long, s.StopPrice, ahead(s.Long, s.Best, s.TrailPoints.Neg()))
		}
	}

	switch {
	case s.StopPrice.IsPositive() && reached(s.Long, price, s.StopPrice):
		return s, hitStop
	case s.TargetPrice.IsPositive() && reached(!s.Long, price, s.TargetPrice):
		return s, hitTarget
	}
	return s, hitNothing
}

// reached reports whether a price is at a level or below it, or above it when
// down is false.
func reached(down bool, price, level decimal.Decimal) bool {
	if down {
		return price.LessThanOrEqual(level)
	}
	return price.GreaterThanOrEqual(level)
}
