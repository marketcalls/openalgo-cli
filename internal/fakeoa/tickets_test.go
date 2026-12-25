package fakeoa

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/marketcalls/openalgo-cli/internal/trade"
)

func leg(symbol, action, quantity string, more ...any) object {
	order := object{
		"symbol": symbol, "exchange": "NFO", "action": action, "product": "NRML", "pricetype": "MARKET", "quantity": json.Number(quantity),
	}
	for i := 0; i < len(more); i += 2 {
		order[more[i].(string)] = more[i+1]
	}
	return order
}

func TestModifyOrder(t *testing.T) {
	asks(t, func(t *testing.T, s *Server, ask func(string, object) (int, object)) {
		for _, mode := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
			s.SetMode(mode)
			_, placed := ask("/placeorder", leg(Call.Symbol, "BUY", "65", "strategy", "test", "pricetype", "LIMIT", "price", json.Number("90")))
			change := leg(Call.Symbol, "BUY", "130", "strategy", "test", "orderid", placed["orderid"], "pricetype", "LIMIT",
				"price", json.Number("95"), "trigger_price", json.Number("0"))
			if status, body := ask("/modifyorder", change); status != 400 || !failed(body) {
				t.Errorf("%s: a change without the disclosed quantity: HTTP %d, %v", mode, status, body)
			}
			change["disclosed_quantity"] = json.Number("0")
			if _, body := ask("/modifyorder", change); failed(body) || body["orderid"] != placed["orderid"] || fromSandbox(body) != (mode == trade.ModeSandbox) {
				t.Errorf("%s: got %v", mode, body)
			}
			if o := s.Orders(mode)[0]; !o.Quantity.Equal(dec("130")) || o.Status != trade.OrderOpen {
				t.Errorf("%s: %+v", mode, o)
			}
			// At this price it trades at once.
			change["price"] = json.Number("200")
			ask("/modifyorder", change)
			if o := s.Orders(mode)[0]; o.Status != trade.OrderComplete {
				t.Errorf("%s: %+v", mode, o)
			}
			if status, body := ask("/modifyorder", change); status != 400 || !failed(body) {
				t.Errorf("%s: a change of an order that has ended: HTTP %d, %v", mode, status, body)
			}
		}
		// The sandbox takes a change of the price type and does not make it.
		_, placed := ask("/placeorder", leg(Call.Symbol, "BUY", "65", "strategy", "test", "pricetype", "LIMIT", "price", json.Number("90")))
		change := leg(Call.Symbol, "BUY", "65", "strategy", "test", "orderid", placed["orderid"],
			"price", json.Number("0"), "trigger_price", json.Number("0"), "disclosed_quantity", json.Number("0"))
		if _, body := ask("/modifyorder", change); failed(body) || s.Orders(trade.ModeSandbox)[1].PriceType != trade.PriceLimit {
			t.Errorf("got %v, %+v", body, s.Orders(trade.ModeSandbox)[1])
		}

		s.SetMode(trade.ModeLive)
		s.SetSemiAuto(true)
		if status, body := ask("/modifyorder", change); status != http.StatusForbidden || !failed(body) {
			t.Errorf("in Semi-Auto: HTTP %d, %v", status, body)
		}
	})
}

func TestGroups(t *testing.T) {
	asks(t, func(t *testing.T, s *Server, ask func(string, object) (int, object)) {
		basket := object{"strategy": "test", "orders": []any{leg(Call.Symbol, "SELL", "65"), leg(Put.Symbol, "BUY", "65")}}
		_, body := ask("/basketorder", basket)
		if at(body, "results", 0, "symbol") != Put.Symbol || at(body, "results", 1, "status") != "success" || at(body, "results", 1, "orderid") == "" {
			t.Errorf("buys come first: %v", body)
		}
		if held := s.Positions(trade.ModeLive); len(held) != 2 {
			t.Errorf("holds %+v", held)
		}

		split := leg(Call.Symbol, "BUY", "195", "strategy", "test", "splitsize", json.Number("130"))
		if _, body := ask("/splitorder", split); at(body, "results", 0, "order_num") != "1" || at(body, "results", 1, "quantity") != "65" || at(body, "results", 1, "orderid") == "" {
			t.Errorf("got %v", body)
		}
		if orders := s.Orders(trade.ModeLive); len(orders) != 4 || !orders[3].Quantity.Equal(dec("65")) {
			t.Errorf("got %+v", orders)
		}

		// In the sandbox an order that cannot be is an answer of its own.
		s.SetMode(trade.ModeSandbox)
		basket["orders"] = []any{leg(Call.Symbol, "SELL", "66"), leg(Put.Symbol, "BUY", "65")}
		if _, body := ask("/basketorder", basket); at(body, "results", 1, "status") != "error" || at(body, "results", 1, "message") == "" || !fromSandbox(body) {
			t.Errorf("got %v", body)
		}
		basket["orders"] = []any{leg(Call.Symbol, "HOLD", "65")}
		if status, body := ask("/basketorder", basket); status != 400 || !failed(body) || at(body, "message")[:12] != "{'orders': {" {
			t.Errorf("HTTP %d, %v", status, body)
		}

		s.SetSemiAuto(true)
		if _, body := ask("/splitorder", split); at(body, "mode") != "semi_auto" || len(s.Pending()) != 1 {
			t.Errorf("in Semi-Auto: %v", body)
		}
	})
}

func TestStandingOrderCalls(t *testing.T) {
	asks(t, func(t *testing.T, s *Server, ask func(string, object) (int, object)) {
		pair := leg(Call.Symbol, "SELL", "65", "strategy", "test", "trigger_type", "OCO", "pricetype", "LIMIT", "price", json.Number("0"),
			"triggerprice_sl", json.Number("80"), "stoploss", json.Number("79"), "triggerprice_tg", json.Number("130"), "target", json.Number("129"))
		_, body := ask("/placegttorder", pair)
		id := at(body, "trigger_id")
		_, book := ask("/gttorderbook", object{"status": "all"})
		if at(book, "data", 0, "trigger_id") != id || at(book, "data", 0, "trigger_type") != "two-leg" || at(book, "data", 0, "legs", 1, "price") != "129" {
			t.Errorf("got %v", book)
		}
		change := object{"trigger_id": id}
		for name, v := range pair {
			change[name] = v
		}
		change["target"] = json.Number("128")
		if _, body := ask("/modifygttorder", change); at(body, "trigger_id") != id {
			t.Errorf("got %v", body)
		}
		if _, book := ask("/gttorderbook", nil); at(book, "data", 0, "legs", 1, "price") != "128" {
			t.Errorf("got %v", book)
		}
		cancel := object{"strategy": "test", "trigger_id": id}
		if _, body := ask("/cancelgttorder", cancel); at(body, "trigger_id") != id {
			t.Errorf("got %v", body)
		}
		if _, book := ask("/gttorderbook", nil); at(book, "data", 0) != "none" {
			t.Errorf("got %v", book)
		}
		if status, body := ask("/cancelgttorder", cancel); status != 400 || !failed(body) {
			t.Errorf("a second cancel: HTTP %d, %v", status, body)
		}
		pair["trigger_type"] = "TWO"
		if status, body := ask("/placegttorder", pair); status != 400 || !failed(body) {
			t.Errorf("HTTP %d, %v", status, body)
		}
		pair["trigger_type"] = "SINGLE"
		s.SetGTTSupport(false)
		if status, body := ask("/placegttorder", pair); status != http.StatusNotImplemented || !failed(body) {
			t.Errorf("HTTP %d, %v", status, body)
		}
		s.SetSemiAuto(true)
		if _, body := ask("/placegttorder", pair); at(body, "mode") != "semi_auto" {
			t.Errorf("in Semi-Auto: %v", body)
		}
		if status, _ := ask("/cancelgttorder", cancel); status != http.StatusForbidden {
			t.Errorf("in Semi-Auto: HTTP %d", status)
		}
	})
}
