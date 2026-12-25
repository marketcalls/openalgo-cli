package fakeoa

import (
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// Shapes are the ways in which brokers report the same thing differently. Each field
// is the way of at least one real broker, and the zero value is the plainest of
// them. They change live mode only: the sandbox has books of its own.
type Shapes struct {
	// BlankOrders answers the order book with one row that names neither an order nor
	// a contract, whatever there is. The server makes that of a book that the broker
	// did not send.
	BlankOrders bool
	// NoPositionPrice sends 0 for the last price of a position, beside its true profit.
	NoPositionPrice bool
	// TodayApart sends the candles of today that are shorter than a day only when the
	// range that was asked for ends today, and not when it ends later.
	TodayApart bool

	// TargetFirst lists the triggers of a pair from low to high, but its legs with the
	// target in front of the stop.
	TargetFirst bool
	// MarketAsLimit lists a standing order at the market price as one with a limit
	// that is a little worse than its trigger.
	MarketAsLimit bool
	// TriggerAsLimit knows no limit price and lists the trigger in its place.
	TriggerAsLimit bool
	// PairAsTwo makes two standing orders of a pair, which know nothing of each other.
	PairAsTwo bool
	// NoStandingPrice sends 0 for the last price of the contract of a standing order.
	NoStandingPrice bool
}

// pairMark joins the numbers of the two halves of a pair, as the server does.
const pairMark = "-"

// shapes returns how the books of the current mode look.
func (s *Server) shapes() Shapes {
	if s.mode != trade.ModeLive {
		return Shapes{}
	}
	return s.behavior.Shapes
}

// halves returns what the broker keeps of a new standing order.
func (s *Server) halves(g trade.GTT) []trade.GTT {
	if g.Kind != trade.GTTPair || !s.shapes().PairAsTwo {
		return []trade.GTT{g}
	}
	out := make([]trade.GTT, len(g.Legs))
	for i := range out {
		out[i] = g
		out[i].Kind, out[i].Triggers, out[i].Legs = trade.GTTSingle, g.Triggers[i:i+1], g.Legs[i:i+1]
	}
	return out
}

// listed returns a standing order the way the book shows it.
func (s *Server) listed(g trade.GTT) trade.GTT {
	shapes := s.shapes()
	g.Legs = slices.Clone(g.Legs)
	for i := range min(len(g.Legs), len(g.Triggers)) {
		leg, trigger := &g.Legs[i], g.Triggers[i]
		if shapes.MarketAsLimit && leg.PriceType == trade.PriceMarket {
			worse := trigger.Shift(-2)
			if leg.Side == trade.Sell {
				worse = worse.Neg()
			}
			leg.PriceType, leg.Price = trade.PriceLimit, trigger.Add(worse).Round(1)
		}
		if shapes.TriggerAsLimit {
			leg.PriceType, leg.Price = trade.PriceLimit, trigger
		}
		if s.mode == trade.ModeSandbox {
			leg.Price = leg.Price.Round(2)
		}
	}
	if shapes.TargetFirst {
		slices.Reverse(g.Legs)
	}
	if shapes.NoStandingPrice {
		g.LastPrice = decimal.Zero
	}
	return g
}

// blankOrder is what the server makes of a book that is not there.
func blankOrder() object {
	return object{
		"orderid": "", "symbol": "", "exchange": "", "action": "", "quantity": 0, "price": num(decimal.Zero), "trigger_price": num(decimal.Zero),
		"pricetype": "", "product": "", "order_status": "", "timestamp": "",
	}
}

// withoutToday leaves out what the broker keeps apart; see Shapes.TodayApart.
func (s *Server) withoutToday(candles []market.Candle, interval market.Interval, zone *time.Location, end string) []market.Candle {
	today := market.DateOf(time.Now(), zone)
	if !s.behavior.Shapes.TodayApart || interval.Length <= 0 || interval.Length >= 24*time.Hour || end == today.String() {
		return candles
	}
	return slices.DeleteFunc(slices.Clone(candles), func(c market.Candle) bool { return market.DateOf(c.Start, zone) == today })
}

// HTTPError handles the request and answers what the server passes on when the
// connection to the broker broke: HTTP 500 and the text of the exception, which does
// not say what became of the order. The text is one like "HTTP error: ReadTimeout".
func HTTPError(text string) Fault {
	body := strings.ReplaceAll(text, `"`, `\"`)
	return Fault{Status: http.StatusInternalServerError, Body: `{"message":"` + body + `","status":"error"}`}
}
