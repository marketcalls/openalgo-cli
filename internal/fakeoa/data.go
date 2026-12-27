package fakeoa

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/shopspring/decimal"
)

// marketData does the calls that have nothing to do with orders. They are the
// same in both modes.
func (s *Server) marketData(path string, body object) reply {
	ref := market.Ref{Exchange: text(body, "exchange"), Symbol: text(body, "symbol")}
	switch path {
	case "/quotes":
		if _, known := s.contract(ref); !known {
			return failure(http.StatusBadRequest, fmt.Sprintf("Symbol '%s' not found for exchange '%s'.", ref.Symbol, ref.Exchange))
		}
		return success(object{"data": s.quote(ref)})
	case "/multiquotes":
		return s.quotes(body)
	case "/depth":
		price := s.prices[ref]
		return success(object{"data": object{"ltp": num(price.Last), "bids": levels(price.Bid), "asks": levels(price.Ask)}})
	case "/history":
		return s.historyReply(ref, body)
	case "/intervals":
		return success(object{"data": object{
			"seconds": []string{}, "minutes": []string{"1m", "3m", "5m", "10m", "15m", "30m"}, "hours": []string{"1h"},
			"days": []string{"D"}, "weeks": []string{}, "months": []string{},
		}})
	case "/expiry":
		kind := market.KindOption
		if text(body, "instrumenttype") == "futures" {
			kind = market.KindFuture
		}
		expiries := []string{}
		for _, date := range byDate(s.derivatives(ref.Symbol, ref.Exchange, kind)) {
			expiries = append(expiries, date.Dashed())
		}
		return success(object{"data": expiries, "message": fmt.Sprintf("Found %d expiry dates", len(expiries))})
	case "/optionchain":
		return s.optionChain(body)
	case "/search":
		rows := []object{}
		for _, c := range s.search(text(body, "query"), ref.Exchange) {
			rows = append(rows, instrumentRow(c))
		}
		return success(object{"data": rows, "message": fmt.Sprintf("Found %d matching symbols", len(rows))})
	case "/symbol":
		c, known := s.contract(ref)
		if !known {
			return failure(http.StatusNotFound, fmt.Sprintf("Symbol %s not found in exchange %s", ref.Symbol, ref.Exchange))
		}
		return success(object{"data": instrumentRow(c)})
	}
	return s.timings(body)
}

func byDate(contracts map[market.Date][]Contract) []market.Date {
	return slices.SortedFunc(maps.Keys(contracts), func(a, b market.Date) int {
		if a.Before(b) {
			return -1
		}
		return 1
	})
}

func (s *Server) quote(ref market.Ref) object {
	price := s.prices[ref]
	c, _ := s.contract(ref)
	return object{
		"ltp": num(price.Last), "bid": num(price.Bid), "ask": num(price.Ask), "open": num(price.Last), "high": num(price.Last),
		"low": num(price.Last), "prev_close": num(price.Last), "volume": num(s.volumes[ref]), "oi": num(c.OpenInterest),
	}
}

func (s *Server) quotes(body object) reply {
	results := []object{}
	asked, _ := body["symbols"].([]any)
	for _, item := range asked {
		fields, _ := item.(object)
		ref := market.Ref{Exchange: text(fields, "exchange"), Symbol: text(fields, "symbol")}
		row := object{"symbol": ref.Symbol, "exchange": ref.Exchange}
		if _, known := s.contract(ref); known {
			row["data"] = s.quote(ref)
		} else {
			row["error"] = fmt.Sprintf("Symbol '%s' not found for exchange '%s'.", ref.Symbol, ref.Exchange)
		}
		results = append(results, row)
	}
	return success(object{"results": results})
}

// levels is one side of an order book. The server always sends five lines and
// fills up with zeros.
func levels(best decimal.Decimal) []object {
	rows := make([]object, 5)
	for i := range rows {
		rows[i] = object{"price": 0, "quantity": 0}
	}
	if best.IsPositive() {
		rows[0] = object{"price": num(best), "quantity": 1000}
	}
	return rows
}

func (s *Server) historyReply(ref market.Ref, body object) reply {
	interval, known := market.ParseInterval(text(body, "interval"))
	zone := market.Lookup(ref.Exchange).Location
	from, err1 := time.ParseInLocation(time.DateOnly, text(body, "start_date"), zone)
	to, err2 := time.ParseInLocation(time.DateOnly, text(body, "end_date"), zone)
	if !known || err1 != nil || err2 != nil {
		return reply{http.StatusBadRequest, object{"status": statusError, "message": object{"start_date": []string{"Not a valid date."}}}}
	}
	rows := []object{}
	for _, c := range s.withoutToday(s.history(ref, interval, from, to.AddDate(0, 0, 1)), interval, zone, text(body, "end_date")) {
		row := object{"timestamp": c.Start.Unix(), "open": num(c.Open), "high": num(c.High), "low": num(c.Low), "close": num(c.Close), "oi": 0, "volume": nil}
		if c.Volume.Valid {
			row["volume"] = num(c.Volume.Decimal)
		}
		rows = append(rows, row)
	}
	return success(object{"data": rows})
}

func instrumentRow(c Contract) object {
	return object{
		"symbol": c.Symbol, "brsymbol": c.Symbol, "name": c.Symbol, "exchange": c.Exchange, "brexchange": c.Exchange, "token": "1",
		"expiry": c.Expiry, "strike": num(c.Strike), "lotsize": num(c.LotSize), "instrumenttype": c.Type,
		"tick_size": num(c.TickSize), "freeze_qty": num(c.FreezeQty),
	}
}

func (s *Server) optionChain(body object) reply {
	underlying, exchange := text(body, "underlying"), text(body, "exchange")
	expiry, err := market.ParseExpiry(text(body, "expiry_date"))
	contracts := s.derivatives(underlying, exchange, market.KindOption)[expiry]
	if err != nil || len(contracts) == 0 {
		return failure(http.StatusNotFound, fmt.Sprintf("No strikes found for %s expiring %s. Please check expiry date or update master contract.", underlying, text(body, "expiry_date")))
	}
	reference := s.reference(underlying, exchange, expiry)
	last := s.prices[reference].Last

	rows := map[string]object{}
	var strikes []decimal.Decimal
	for _, c := range contracts {
		key := c.Strike.String()
		if rows[key] == nil {
			rows[key] = object{"strike": num(c.Strike), "ce": nil, "pe": nil}
			strikes = append(strikes, c.Strike)
		}
		leg := s.quote(c.ref())
		leg["symbol"], leg["label"], leg["lotsize"], leg["tick_size"] = c.Symbol, "", num(c.LotSize), num(c.TickSize)
		if c.Type == string(market.Call) {
			rows[key]["ce"] = leg
		} else {
			rows[key]["pe"] = leg
		}
	}
	slices.SortFunc(strikes, decimal.Decimal.Cmp)
	money := 0
	for i, strike := range strikes {
		if strike.Sub(last).Abs().LessThan(strikes[money].Sub(last).Abs()) {
			money = i
		}
	}
	low, high := 0, len(strikes)
	if count := int(value(body, "strike_count").IntPart()); count > 0 {
		low, high = max(money-count, 0), min(money+count+1, len(strikes))
	}
	chain := []object{}
	for _, strike := range strikes[low:high] {
		chain = append(chain, rows[strike.String()])
	}
	return success(object{
		"underlying": underlying, "underlying_symbol": reference.Symbol, "underlying_exchange": reference.Exchange,
		"underlying_ltp": num(last), "expiry_date": expiry.Compact(), "atm_strike": num(strikes[money]), "chain": chain,
	})
}

func (s *Server) timings(body object) reply {
	day, err := time.Parse(time.DateOnly, text(body, "date"))
	if err != nil {
		return failure(http.StatusBadRequest, "Invalid date format. Use YYYY-MM-DD")
	}
	date := market.DateOf(day, time.UTC)
	hours := s.behavior.Sessions
	if hours == nil {
		hours = s.openAllDay
	}
	rows := []object{}
	for _, session := range hours(date) {
		rows = append(rows, object{"exchange": session.Exchange, "start_time": session.Open.UnixMilli(), "end_time": session.Close.UnixMilli()})
	}
	return success(object{"data": rows})
}

// openAllDay returns a session from midnight to midnight for every exchange that
// can be traded.
func (s *Server) openAllDay(date market.Date) []market.Session {
	var sessions []market.Session
	for _, c := range s.contracts {
		ex := market.Lookup(c.Exchange)
		seen := slices.ContainsFunc(sessions, func(session market.Session) bool { return session.Exchange == c.Exchange })
		if ex.Trading == market.No || seen {
			continue
		}
		opens := time.Date(date.Year, date.Month, date.Day, 0, 0, 0, 0, ex.Location)
		sessions = append(sessions, market.Session{Exchange: c.Exchange, Open: opens, Close: opens.AddDate(0, 0, 1)})
	}
	return sessions
}
