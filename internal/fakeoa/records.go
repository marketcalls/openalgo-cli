package fakeoa

import (
	"maps"
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// books is what the terminal uses and the scalper does not. Its zero value is an
// account that has none of it.
type books struct {
	refusals map[string]refusal
	funds    map[trade.Mode]object
	holdings map[trade.Mode][]trade.Holding

	days          map[market.Ref]Day
	noChainPrices bool
	pricedStrikes int // more than this on each side get no prices; 0 is any number

	gtts          map[trade.Mode][]trade.GTT
	noGTT         bool
	strategies    []trade.Strategy
	runs          []trade.StrategyRun // the oldest first, like events
	events        []strategyEvent
	notifications []Notification
}

func init() {
	addCall("/funds", schema{}, (*Server).fundsReply)
	addCall("/holdings", schema{}, (*Server).holdingsReply)
	addCall("/tradebook", schema{}, (*Server).tradesReply)
}

// SetFunds sets the money of one mode, by the server's names. Nil is a broker that
// could not read it: many then answer with a success and no field at all.
func (s *Server) SetFunds(mode trade.Mode, fields map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data := object{}
	for name, value := range fields {
		data[name] = value
	}
	s.books.funds = put(s.books.funds, mode, data)
}

// put sets a value of a map that may not be made yet.
func put[K comparable, V any](in map[K]V, key K, value V) map[K]V {
	if in == nil {
		in = map[K]V{}
	}
	in[key] = value
	return in
}

func (s *Server) fundsReply(object) reply {
	data, set := s.books.funds[s.mode]
	if !set {
		data = object{
			"availablecash": "100000.00", "collateral": "0.00", "m2munrealized": "0.00", "m2mrealized": "0.00", "utiliseddebits": "0.00",
		}
		if s.mode == trade.ModeSandbox {
			data["today_charges"], data["total_charges"] = 0, 0
		}
	}
	return success(object{"data": maps.Clone(data)}).in(s.mode)
}

// SetHoldings sets what is owned in one mode. An average or last price of zero is
// left out of the row, as many brokers do. A profit that is not given is worked out.
func (s *Server) SetHoldings(mode trade.Mode, rows ...trade.Holding) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.books.holdings = put(s.books.holdings, mode, rows)
}

func (s *Server) holdingsReply(object) reply {
	rows := []object{}
	var value, invested, profit decimal.Decimal
	for _, h := range s.books.holdings[s.mode] {
		pnl := h.PnL
		if !pnl.Valid && h.AveragePrice.IsPositive() {
			pnl = decimal.NewNullDecimal(h.LastPrice.Sub(h.AveragePrice).Mul(h.Quantity.Decimal))
		}
		product := h.Product
		if product == "" {
			product = market.ProductCNC
		}
		row := object{
			"symbol": h.Symbol, "exchange": h.Exchange, "product": product, "quantity": num(h.Quantity.Decimal),
			"pnl": num(pnl.Decimal), "pnlpercent": num(h.PnLPercent.Decimal),
		}
		if h.AveragePrice.IsPositive() {
			row["average_price"] = num(h.AveragePrice)
		}
		if h.LastPrice.IsPositive() {
			row["ltp"] = num(h.LastPrice)
		}
		rows = append(rows, row)
		value = value.Add(h.Quantity.Decimal.Mul(h.LastPrice))
		invested = invested.Add(h.Quantity.Decimal.Mul(h.AveragePrice))
		profit = profit.Add(pnl.Decimal)
	}
	percent := decimal.Zero
	if invested.IsPositive() {
		percent = profit.Shift(2).DivRound(invested, 2)
	}
	return success(object{"data": object{"holdings": rows, "statistics": object{
		"totalholdingvalue": num(value), "totalinvvalue": num(invested), "totalprofitandloss": num(profit), "totalpnlpercentage": num(percent),
	}}}).in(s.mode)
}

func (s *Server) tradesReply(object) reply {
	a := s.accounts[s.mode]
	rows := []object{}
	for _, t := range a.trades {
		// The time of the order stands for that of its trades.
		placed := a.orders[slices.IndexFunc(a.orders, func(o *order) bool { return o.id == t.OrderID })].at
		rows = append(rows, object{
			"orderid": t.OrderID, "symbol": t.Symbol, "exchange": t.Exchange, "product": t.Product, "action": t.Side,
			"quantity": num(t.Quantity), "average_price": num(t.Price.Round(2)), "trade_value": num(t.Quantity.Mul(t.Price).Round(2)),
			"timestamp": placed.Format(time.DateTime),
		})
	}
	return success(object{"data": rows}).in(s.mode)
}
