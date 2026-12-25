package fakeoa

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// The real server rounds the prices of its books to two decimal places, also for a
// contract with finer steps.
func TestBooksRoundPrices(t *testing.T) {
	pair := market.Ref{Exchange: "CDS", Symbol: "USDINR29DEC26FUT"}
	contracts := append(Contracts(), Contract{
		Row: market.Row{Symbol: pair.Symbol, Exchange: pair.Exchange, Type: "FUT", Expiry: "29-DEC-26", LotSize: dec("1000"), TickSize: dec("0.0025")}, Start: dec("83.1275"),
	})
	for _, mode := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		asksOf(t, Config{Contracts: contracts}, func(t *testing.T, s *Server, ask func(string, object) (int, object)) {
			s.SetMode(mode)
			order := object{
				"strategy": "test", "symbol": pair.Symbol, "exchange": pair.Exchange, "action": "SELL", "product": "NRML", "pricetype": "SL",
				"quantity": json.Number("1000"), "price": json.Number("82.0075"), "trigger_price": json.Number("82.1225"),
			}
			ask("/placeorder", order)
			order["pricetype"] = "MARKET"
			ask("/placeorder", order)
			_, body := ask("/orderbook", nil)
			if at(body, "data", "orders", 0, "price") != "82.01" || at(body, "data", "orders", 0, "trigger_price") != "82.12" {
				t.Errorf("%s: got %v", mode, body)
			}
			if at(body, "data", "orders", 1, "price") != "0" {
				t.Errorf("%s: a market order has no price: %v", mode, body)
			}
			if _, body := ask("/positionbook", nil); at(body, "data", 0, "ltp") != "83.13" {
				t.Errorf("%s: got %v", mode, body)
			}
			if kept := s.Orders(mode)[0]; !kept.Trigger.Equal(dec("82.1225")) {
				t.Errorf("%s: the broker keeps what it was sent, got %+v", mode, kept)
			}
		})
	}
}

func TestShapesOfTheBooks(t *testing.T) {
	asks(t, func(t *testing.T, s *Server, ask func(string, object) (int, object)) {
		ask("/placeorder", leg(Perpetual.Symbol, "BUY", "10", "strategy", "test", "exchange", Perpetual.Exchange))
		s.Move(Perpetual, "95100")
		s.Behave(func(b *Behavior) { b.Shapes = Shapes{BlankOrders: true, NoPositionPrice: true} })
		if _, body := ask("/orderbook", nil); at(body, "data", "orders", 0, "orderid") != "" || at(body, "data", "orders", 1) != "none" {
			t.Errorf("a book that is not there: %v", body)
		}
		if _, body := ask("/positionbook", nil); at(body, "data", 0, "ltp") != "0" || at(body, "data", 0, "pnl") == "0" {
			t.Errorf("a position without a last price: %v", body)
		}
		s.SetMode(trade.ModeSandbox)
		if _, body := ask("/orderbook", nil); at(body, "data", "orders", 0) != "none" {
			t.Errorf("the sandbox has a book of its own: %v", body)
		}
	})
}

func TestShapesOfStandingOrders(t *testing.T) {
	number := func(text string) json.Number { return json.Number(text) }
	pair := leg(Stock.Symbol, "SELL", "40", "strategy", "test", "exchange", Stock.Exchange, "product", "CNC", "trigger_type", "OCO", "pricetype", "LIMIT",
		"price", number("0"), "triggerprice_sl", number("1470"), "stoploss", number("1469"), "triggerprice_tg", number("1530"), "target", number("1531"))
	atMarket := leg(Stock.Symbol, "BUY", "40", "strategy", "test", "exchange", Stock.Exchange, "product", "CNC", "trigger_type", "SINGLE", "pricetype", "MARKET",
		"price", number("0"), "triggerprice_sl", number("1400"))
	tests := []struct {
		name   string
		shapes Shapes
		order  object
		id     string
		want   map[string]string // field of the first row's first leg, or of the row
		second string            // the first trigger of the second row
	}{
		{"plain", Shapes{}, pair, "2101", map[string]string{"price": "1469", "pricetype": "LIMIT", "last_price": "1500"}, ""},
		{"target first", Shapes{TargetFirst: true}, pair, "2101", map[string]string{"price": "1531"}, ""},
		{"market as limit", Shapes{MarketAsLimit: true}, atMarket, "2101", map[string]string{"price": "1414", "pricetype": "LIMIT"}, ""},
		{"trigger as limit", Shapes{TriggerAsLimit: true, NoStandingPrice: true}, pair, "2101", map[string]string{"price": "1470", "last_price": "0"}, ""},
		{"two of a pair", Shapes{PairAsTwo: true}, pair, "2101-2102", map[string]string{"price": "1469"}, "1530"},
	}
	for _, tt := range tests {
		asks(t, func(t *testing.T, s *Server, ask func(string, object) (int, object)) {
			s.Behave(func(b *Behavior) { b.Shapes = tt.shapes })
			if _, body := ask("/placegttorder", tt.order); at(body, "trigger_id") != tt.id {
				t.Errorf("%s: got %v", tt.name, body)
			}
			_, book := ask("/gttorderbook", nil)
			for name, want := range tt.want {
				got := at(book, "data", 0, "legs", 0, name)
				if name == "last_price" {
					got = at(book, "data", 0, name)
				}
				if got != want {
					t.Errorf("%s: %s is %s, want %s", tt.name, name, got, want)
				}
			}
			if at(book, "data", 0, "trigger_prices", 0) == "1530" {
				t.Errorf("%s: triggers go from low to high: %v", tt.name, book)
			}
			if tt.second != "" && at(book, "data", 1, "trigger_prices", 0) != tt.second {
				t.Errorf("%s: got %v", tt.name, book)
			}
		})
	}
}

// Some brokers have today's candles in a place of its own, and the server looks
// there only when the range ends today.
func TestHistoryWithTodayApart(t *testing.T) {
	asks(t, func(t *testing.T, s *Server, ask func(string, object) (int, object)) {
		zone := market.Lookup(Call.Exchange).Location
		today := market.DateOf(time.Now(), zone)
		last := func(interval string, end market.Date) market.Date {
			_, body := ask("/history", object{
				"symbol": Call.Symbol, "exchange": Call.Exchange, "interval": interval, "start_date": today.AddDays(-2).String(), "end_date": end.String(),
			})
			rows, _ := body["data"].([]any)
			if len(rows) == 0 {
				t.Fatalf("no candles: %v", body)
			}
			start, _ := rows[len(rows)-1].(object)["timestamp"].(float64)
			return market.DateOf(time.Unix(int64(start), 0), zone)
		}
		time.Sleep(12 * time.Hour) // a bubble begins at midnight in UTC
		today = market.DateOf(time.Now(), zone)
		if got := last("5m", today.AddDays(1)); got != today {
			t.Errorf("without it the last candle is of %v", got)
		}
		s.Behave(func(b *Behavior) { b.Shapes.TodayApart = true })
		for _, tt := range []struct {
			interval string
			end      market.Date
			want     market.Date
		}{{"5m", today, today}, {"5m", today.AddDays(1), today.AddDays(-1)}, {"D", today.AddDays(1), today}} {
			if got := last(tt.interval, tt.end); got != tt.want {
				t.Errorf("%s until %v: the last candle is of %v, want %v", tt.interval, tt.end, got, tt.want)
			}
		}
	})
}

func TestHTTPError(t *testing.T) {
	asks(t, func(t *testing.T, s *Server, ask func(string, object) (int, object)) {
		s.Inject("/placeorder", HTTPError("HTTP error: ReadTimeout"))
		status, body := ask("/placeorder", leg(Call.Symbol, "BUY", "65", "strategy", "test"))
		if status != http.StatusInternalServerError || at(body, "message") != "HTTP error: ReadTimeout" || len(s.Orders(trade.ModeLive)) != 1 {
			t.Errorf("HTTP %d, %v", status, body)
		}
	})
}
