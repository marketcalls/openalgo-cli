package fakeoa

import (
	"encoding/json"
	"net/http"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/shopspring/decimal"
)

func init() {
	addCall("/quotes", schemas["/quotes"], func(s *Server, body object) reply {
		return s.marketData("/quotes", body).withData(func(data object) { s.addDay(refOf(body), data) })
	})
	addCall("/multiquotes", schemas["/multiquotes"], func(s *Server, body object) reply {
		answer := s.marketData("/multiquotes", body)
		for _, row := range answer.body["results"].([]object) {
			if data, there := row["data"].(object); there {
				s.addDay(refOf(row), data)
			}
		}
		return answer
	})
	addCall("/depth", schemas["/depth"], func(s *Server, body object) reply {
		ref := refOf(body)
		return s.marketData("/depth", body).withData(func(data object) {
			price := s.prices[ref]
			data["totalbuyqty"], data["totalsellqty"], data["volume"] = depthTotal(price.Bid), depthTotal(price.Ask), num(s.volumes[ref])
			s.addDay(ref, data)
		})
	})
	addCall("/optionchain", append(required("underlying", "exchange", "expiry_date"),
		field{name: "strike_count", number: true, check: between(1, 100)},
		field{name: "with_greeks"}, field{name: "interest_rate", number: true},
	), (*Server).chainReply)
}

func refOf(fields object) market.Ref {
	return market.Ref{Exchange: text(fields, "exchange"), Symbol: text(fields, "symbol")}
}

// withData changes the data of a successful reply.
func (r reply) withData(change func(data object)) reply {
	if data, there := r.body["data"].(object); there {
		change(data)
	}
	return r
}

func between(low, high int64) func(decimal.Decimal) string {
	return func(d decimal.Decimal) string {
		if d.LessThan(decimal.NewFromInt(low)) || d.GreaterThan(decimal.NewFromInt(high)) {
			return "Must be greater than or equal to " + decimal.NewFromInt(low).String() + " and less than or equal to " + decimal.NewFromInt(high).String() + "."
		}
		return ""
	}
}

func depthTotal(best decimal.Decimal) int {
	if best.IsPositive() {
		return 1000
	}
	return 0
}

// Day is what a quote says about the day. Without it the prices are the last one
// and the open interest is 0.
type Day struct{ Open, High, Low, Close, OpenInterest decimal.Decimal }

// SetDay sets the prices of the day of one instrument. A zero field is sent as 0,
// which many brokers do for one they do not know.
func (s *Server) SetDay(ref market.Ref, day Day) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.books.days = put(s.books.days, ref, day)
}

func (s *Server) addDay(ref market.Ref, data object) {
	if day, there := s.books.days[ref]; there {
		data["open"], data["high"], data["low"], data["prev_close"] = num(day.Open), num(day.High), num(day.Low), num(day.Close)
		data["oi"] = num(day.OpenInterest)
	}
}

// SetChainPrices says whether the broker answers the quotes of an option chain.
// Without them the server still reports a success, with every price at 0.
func (s *Server) SetChainPrices(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.books.noChainPrices = !on
}

// SetChainPricesUpTo makes the broker refuse the quotes of a chain with more than this many
// strikes on each side, so that all its prices are 0. With 0 it answers every one.
func (s *Server) SetChainPricesUpTo(strikes int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.books.pricedStrikes = strikes
}

// chainReply is the chain of data.go with the prices of the day and, when asked
// for, with Greeks.
func (s *Server) chainReply(body object) reply {
	answer := s.marketData("/optionchain", body)
	if answer.status != http.StatusOK {
		return answer
	}
	greeks, _ := body["with_greeks"].(bool)
	count, _ := body["strike_count"].(json.Number)
	wanted, _ := count.Int64()
	refused := s.books.pricedStrikes > 0 && (wanted == 0 || int(wanted) > s.books.pricedStrikes)
	spot := decimal.RequireFromString(answer.body["underlying_ltp"].(json.Number).String())
	for _, row := range answer.body["chain"].([]object) {
		for _, right := range []string{"ce", "pe"} {
			leg, there := row[right].(object)
			if !there {
				continue
			}
			ref := market.Ref{Exchange: text(body, "exchange"), Symbol: text(leg, "symbol")}
			s.addDay(ref, leg)
			if s.books.noChainPrices || refused {
				for _, name := range []string{"ltp", "bid", "ask", "open", "high", "low", "prev_close", "volume", "oi"} {
					leg[name] = 0
				}
				continue
			}
			if contract, _ := s.contract(ref); greeks && s.prices[ref].Last.IsPositive() {
				addGreeks(leg, contract, spot)
			}
		}
	}
	answer.body["quotes_included"], answer.body["greeks_included"] = true, greeks
	answer.body["forward_price"], answer.body["forward_source"] = nil, nil
	if greeks {
		answer.body["forward_price"], answer.body["forward_source"] = num(spot), "spot"
	}
	return answer
}

// addGreeks makes up Greeks that look right: the delta moves by one hundredth for
// every ten points that the strike is away from the money.
func addGreeks(leg object, contract Contract, spot decimal.Decimal) {
	d := decimal.RequireFromString
	delta := spot.Sub(contract.Strike).Shift(-3).Add(d("0.5"))
	delta = decimal.Max(d("0.01"), decimal.Min(d("0.99"), delta)).Round(4)
	if contract.Type == string(market.Put) {
		delta = delta.Sub(decimal.NewFromInt(1))
	}
	leg["implied_volatility"], leg["delta"], leg["gamma"] = num(d("13.25")), num(delta), num(d("0.0009"))
	leg["theta"], leg["vega"] = num(d("-8.4")), num(d("12.1"))
}
