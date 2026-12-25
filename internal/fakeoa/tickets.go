package fakeoa

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

func init() {
	above := func(text string) func(decimal.Decimal) string {
		return func(d decimal.Decimal) string {
			if !d.IsPositive() {
				return text
			}
			return ""
		}
	}
	quantity := field{name: "quantity", required: true, number: true, check: above("Quantity must be a positive number.")}
	change := orderSchema(quantity, field{name: "orderid", required: true})
	for i := range change {
		change[i].required = true
	}
	addCall("/modifyorder", change, (*Server).modifyOrder)
	addCall("/basketorder", required("strategy", "orders"), (*Server).placeBasket)
	addCall("/splitorder", orderSchema(quantity,
		field{name: "splitsize", required: true, number: true, check: above("Split size must be a positive integer.")}), (*Server).placeSplit)

	standing := append(required("strategy", "exchange", "symbol"),
		field{name: "action", required: true, allowed: []string{"BUY", "SELL", "buy", "sell"}},
		field{name: "product", required: true, allowed: []string{"NRML", "CNC"}},
		field{name: "trigger_type", required: true, allowed: []string{"SINGLE", "OCO"}},
		field{name: "pricetype", allowed: []string{"LIMIT", "MARKET"}},
		field{name: "price", required: true, number: true, check: notNegative("Price")},
		quantity,
		field{name: "triggerprice_sl", number: true}, field{name: "triggerprice_tg", number: true},
		field{name: "stoploss", number: true}, field{name: "target", number: true})
	addCall("/placegttorder", standing, (*Server).placeGTT)
	addCall("/modifygttorder", append(slices.Clone(standing), field{name: "trigger_id", required: true}), (*Server).modifyGTT)
	addCall("/cancelgttorder", required("strategy", "trigger_id"), (*Server).cancelGTT)
}

// queue keeps a request for approval. done is false when the server does not do that
// now.
func (s *Server) queue(path string, body object) (answer reply, done bool) {
	if !s.semiAuto {
		return reply{}, false
	}
	s.queued++
	s.pending = append(s.pending, Pending{ID: s.queued, Path: path, Body: body})
	return success(object{"message": "Order queued for approval in Action Center", "mode": "semi_auto", "pending_order_id": s.queued}), true
}

// modifyOrder changes an order that has not ended. The sandbox takes another price
// type without a word and keeps the old one.
func (s *Server) modifyOrder(body object) reply {
	sandbox := s.mode == trade.ModeSandbox
	if s.semiAuto && !sandbox {
		return failure(http.StatusForbidden, "Modify order operation is not allowed in Semi-Auto mode. Please switch to Auto mode to modify orders.")
	}
	a, id := s.accounts[s.mode], text(body, "orderid")
	o := a.order(id)
	price, trigger := value(body, "price"), value(body, "trigger_price")
	switch {
	case o == nil && sandbox:
		return failure(http.StatusNotFound, "Order "+id+" not found").in(s.mode)
	case o == nil:
		return failure(http.StatusBadRequest, "no such order")
	case o.ended():
		return failure(http.StatusBadRequest, "Cannot modify order in "+o.status+" status").in(s.mode)
	case sandbox && price.IsPositive() && o.kind != trade.PriceLimit && o.kind != trade.PriceStopLimit:
		return failure(http.StatusBadRequest, string(o.kind)+" orders do not accept a price").in(s.mode)
	case sandbox && trigger.IsPositive() && o.kind != trade.PriceStopLimit && o.kind != trade.PriceStopMarket:
		return failure(http.StatusBadRequest, string(o.kind)+" orders do not accept a trigger_price").in(s.mode)
	}
	o.quantity = value(body, "quantity")
	if !sandbox {
		o.kind, o.price, o.trigger = trade.PriceType(text(body, "pricetype")), price, trigger
	} else {
		if price.IsPositive() {
			o.price = price
		}
		if trigger.IsPositive() {
			o.trigger = trigger
		}
	}
	s.push(a, o)
	s.matchOrder(a, o)
	return success(object{"orderid": id}).in(s.mode)
}

// placeBasket places the buys first, as the real server does.
func (s *Server) placeBasket(body object) reply {
	legs, _ := body["orders"].([]any)
	if len(legs) == 0 {
		return failure(http.StatusBadRequest, "{'orders': ['Orders must contain at least 1 item.']}")
	}
	fields := slices.DeleteFunc(slices.Clone(schemas["/placeorder"]), func(f field) bool { return f.name == "strategy" })
	var buys, sells []object
	for i, entry := range legs {
		order, _ := entry.(object)
		if problem := fields.check(order); problem != "" {
			return failure(http.StatusBadRequest, fmt.Sprintf("{'orders': {%d: %s}}", i, problem))
		}
		if trade.ParseSide(text(order, "action")) == trade.Buy {
			buys = append(buys, order)
		} else {
			sells = append(sells, order)
		}
	}
	if answer, done := s.queue("/basketorder", body); done {
		return answer
	}
	results := []object{}
	for _, order := range slices.Concat(buys, sells) {
		answer := s.placeOrder("/placeorder", order).body
		row := object{"symbol": order["symbol"], "status": answer["status"]}
		if id, placed := answer["orderid"]; placed {
			row["orderid"], row["exchange"], row["product"] = id, order["exchange"], order["product"]
		} else {
			row["message"] = answer["message"]
		}
		results = append(results, row)
	}
	return success(object{"results": results}).in(s.mode)
}

func (s *Server) placeSplit(body object) reply {
	if answer, done := s.queue("/splitorder", body); done {
		return answer
	}
	size, left := value(body, "splitsize"), value(body, "quantity")
	results := []object{}
	for n := 1; left.IsPositive(); n++ {
		if n > 100 {
			return failure(http.StatusBadRequest, "Total number of orders would exceed maximum limit of 100").in(s.mode)
		}
		quantity := decimal.Min(size, left)
		left = left.Sub(quantity)
		piece := object{}
		for name, v := range body {
			piece[name] = v
		}
		piece["quantity"] = num(quantity)
		answer := s.placeOrder("/placeorder", piece).body
		row := object{"order_num": n, "quantity": num(quantity), "status": answer["status"]}
		if id, placed := answer["orderid"]; placed {
			row["orderid"] = id
		} else {
			row["message"] = answer["message"]
		}
		results = append(results, row)
	}
	return success(object{"total_quantity": body["quantity"], "split_size": body["splitsize"], "results": results}).in(s.mode)
}

func (s *Server) placeGTT(body object) reply {
	if answer, done := s.queue("/placegttorder", body); done {
		return answer
	}
	if answer, refused := s.gttUnsupported(); refused {
		return answer
	}
	rows := s.books.gtts[s.mode]
	order := standingOrder(body)
	order.LastPrice = s.prices[order.Ref].Last
	var ids []string
	rows = slices.Clone(rows)
	for _, half := range s.halves(order) {
		half.ID = strconv.Itoa(2101 + len(rows))
		ids, rows = append(ids, half.ID), append(rows, half)
	}
	s.books.gtts = put(s.books.gtts, s.mode, rows)
	return success(object{"trigger_id": strings.Join(ids, pairMark)}).in(s.mode)
}

func (s *Server) modifyGTT(body object) reply {
	return s.changeGTT(body, "Modify", func(g *trade.GTT) {
		order := standingOrder(body)
		order.ID, order.LastPrice = g.ID, g.LastPrice
		*g = order
	})
}

func (s *Server) cancelGTT(body object) reply {
	return s.changeGTT(body, "Cancel", func(g *trade.GTT) { g.Status, g.Active = statusCancelled, false })
}

func (s *Server) changeGTT(body object, what string, change func(*trade.GTT)) reply {
	if s.semiAuto && s.mode == trade.ModeLive {
		return failure(http.StatusForbidden, what+" GTT order is not allowed in Semi-Auto mode. Switch to Auto mode.")
	}
	if answer, refused := s.gttUnsupported(); refused {
		return answer
	}
	id := text(body, "trigger_id")
	rows := slices.Clone(s.books.gtts[s.mode])
	i := slices.IndexFunc(rows, func(g trade.GTT) bool { return g.ID == id && g.Active })
	if i < 0 {
		return failure(http.StatusBadRequest, "no active GTT "+id).in(s.mode)
	}
	change(&rows[i])
	s.books.gtts = put(s.books.gtts, s.mode, rows)
	return success(object{"trigger_id": id}).in(s.mode)
}

// standingOrder reads a standing order from the fields of a request.
func standingOrder(body object) trade.GTT {
	g := trade.GTT{Ref: refOf(body), Kind: trade.GTTKind(text(body, "trigger_type")), Status: "active", Active: true}
	leg := func(trigger, price string) {
		if at := value(body, trigger); at.IsPositive() {
			g.Triggers = append(g.Triggers, at)
			g.Legs = append(g.Legs, trade.GTTLeg{
				Side: trade.ParseSide(text(body, "action")), Quantity: value(body, "quantity"), Price: value(body, price),
				PriceType: trade.PriceType(textOr(body, "pricetype", "LIMIT")), Product: market.Product(text(body, "product")),
			})
		}
	}
	if g.Kind == trade.GTTPair {
		leg("triggerprice_sl", "stoploss")
		leg("triggerprice_tg", "target")
	} else {
		leg("triggerprice_sl", "price")
		leg("triggerprice_tg", "price")
	}
	return g
}
