package fakeoa

import (
	"net/http"

	"github.com/marketcalls/openalgo-cli/internal/trade"
)

func init() {
	addCall("/gttorderbook", schema{{name: "status", allowed: []string{"active", "all"}}}, (*Server).gttBookReply)
}

// SetGTTs sets the standing orders of one mode.
func (s *Server) SetGTTs(mode trade.Mode, rows ...trade.GTT) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.books.gtts = put(s.books.gtts, mode, rows)
}

// SetGTTSupport says whether standing orders work with the live broker. The
// sandbox has its own whatever the broker does.
func (s *Server) SetGTTSupport(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.books.noGTT = !on
}

// gttUnsupported answers a call about standing orders that the live broker cannot
// do.
func (s *Server) gttUnsupported() (answer reply, refused bool) {
	if s.mode != trade.ModeLive || !s.books.noGTT {
		return reply{}, false
	}
	return failure(http.StatusNotImplemented, "GTT orders are not supported for broker 'broker1' yet"), true
}

func (s *Server) gttBookReply(body object) reply {
	if answer, refused := s.gttUnsupported(); refused {
		return answer
	}
	waiting, ended := []object{}, []object{}
	for _, g := range s.books.gtts[s.mode] {
		row := gttRow(s.listed(g))
		if g.Active {
			waiting = append(waiting, row)
		} else {
			ended = append(ended, row)
		}
	}
	if text(body, "status") == "all" {
		waiting = append(waiting, ended...)
	}
	return success(object{"data": waiting}).in(s.mode)
}

func gttRow(g trade.GTT) object {
	kind := map[trade.GTTKind]string{trade.GTTSingle: "single", trade.GTTPair: "two-leg"}[g.Kind]
	triggers := []any{}
	for _, t := range g.Triggers {
		triggers = append(triggers, num(t))
	}
	legs := []object{}
	for _, l := range g.Legs {
		leg := object{
			"action": l.Side, "quantity": num(l.Quantity), "price": num(l.Price), "pricetype": l.PriceType, "product": l.Product,
			"triggered_order_id": nil,
		}
		if l.OrderID != "" {
			leg["triggered_order_id"] = l.OrderID
		}
		legs = append(legs, leg)
	}
	return object{
		"trigger_id": g.ID, "trigger_type": kind, "status": g.Status, "symbol": g.Symbol, "exchange": g.Exchange,
		"trigger_prices": triggers, "last_price": num(g.LastPrice), "legs": legs,
		"created_at": g.Created, "updated_at": g.Created, "expires_at": g.Expires,
	}
}
