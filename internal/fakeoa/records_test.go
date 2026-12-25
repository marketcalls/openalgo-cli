package fakeoa

import (
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// asks runs a test with a server on a fake clock and a way to post to it.
func asks(t *testing.T, test func(t *testing.T, s *Server, ask func(path string, body object) (int, object))) {
	t.Helper()
	asksOf(t, Config{}, test)
}

// asksOf is asks with a server of your own.
func asksOf(t *testing.T, cfg Config, test func(t *testing.T, s *Server, ask func(path string, body object) (int, object))) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		s := New(cfg)
		defer s.Close()
		test(t, s, func(path string, body object) (int, object) { return post(t, s, path, body) })
	})
}

// at reads a value inside a decoded reply. A number in the path is an index.
func at(value any, path ...any) string {
	for _, step := range path {
		switch step := step.(type) {
		case string:
			fields, _ := value.(object)
			value = fields[step]
		case int:
			rows, _ := value.([]any)
			if step >= len(rows) {
				return "none"
			}
			value = rows[step]
		}
	}
	return fmt.Sprint(value)
}

// fromSandbox reports whether a reply names the sandbox as its mode.
func fromSandbox(body object) bool { return at(body, "mode") == modeName(trade.ModeSandbox) }

func failed(body object) bool { return at(body, "status") == "error" }

func TestFunds(t *testing.T) {
	asks(t, func(t *testing.T, s *Server, ask func(string, object) (int, object)) {
		_, live := ask("/funds", nil)
		if at(live, "data", "availablecash") != "100000.00" || fromSandbox(live) || at(live, "data", "today_charges") != "<nil>" {
			t.Errorf("live: %v", live)
		}
		s.SetFunds(trade.ModeLive, nil)
		if status, body := ask("/funds", nil); status != 200 || failed(body) || at(body, "data") != "map[]" {
			t.Errorf("a broker that failed: HTTP %d, %v", status, body)
		}
		s.SetMode(trade.ModeSandbox)
		s.SetFunds(trade.ModeSandbox, map[string]string{"availablecash": "7", "today_charges": "3.5"})
		if _, body := ask("/funds", nil); !fromSandbox(body) || at(body, "data", "availablecash") != "7" || at(body, "data", "today_charges") != "3.5" {
			t.Errorf("sandbox: %v", body)
		}
	})
}

func TestHoldings(t *testing.T) {
	asks(t, func(t *testing.T, s *Server, ask func(string, object) (int, object)) {
		if _, body := ask("/holdings", nil); at(body, "data", "holdings") != "[]" || at(body, "data", "statistics", "totalinvvalue") != "0" {
			t.Errorf("nothing held: %v", body)
		}
		s.SetHoldings(trade.ModeLive,
			trade.Holding{Ref: Stock, Quantity: decimal.NewNullDecimal(dec("10")), AveragePrice: dec("1400"), LastPrice: dec("1500")},
			trade.Holding{Ref: Coin, Quantity: decimal.NewNullDecimal(dec("0.5")), PnL: decimal.NewNullDecimal(dec("-20"))})
		_, body := ask("/holdings", nil)
		if at(body, "data", "holdings", 0, "pnl") != "1000" || at(body, "data", "holdings", 0, "average_price") != "1400" ||
			at(body, "data", "statistics", "totalprofitandloss") != "980" || at(body, "data", "statistics", "totalholdingvalue") != "15000" {
			t.Errorf("got %v", body)
		}
		if at(body, "data", "holdings", 1, "average_price") != "<nil>" || at(body, "data", "holdings", 1, "ltp") != "<nil>" {
			t.Errorf("a broker that does not send the average price must leave it out: %v", body)
		}
		s.SetMode(trade.ModeSandbox)
		if _, body := ask("/holdings", nil); !fromSandbox(body) || at(body, "data", "holdings") != "[]" {
			t.Errorf("the sandbox has its own: %v", body)
		}
	})
}

func TestTradeTimes(t *testing.T) {
	asks(t, func(t *testing.T, s *Server, ask func(string, object) (int, object)) {
		s.TradeElsewhere(trade.ModeLive, Call, market.ProductNRML, trade.Buy, "65")
		_, body := ask("/tradebook", nil)
		if at(body, "data", 0, "timestamp") != time.Now().Format(time.DateTime) || at(body, "data", 0, "quantity") != "65" {
			t.Errorf("got %v", body)
		}
	})
}

func TestPricesOfTheDay(t *testing.T) {
	asks(t, func(t *testing.T, s *Server, ask func(string, object) (int, object)) {
		s.SetDay(Call, Day{Open: dec("90"), High: dec("120"), Low: dec("80"), Close: dec("95"), OpenInterest: dec("650000")})
		_, one := ask("/quotes", object{"symbol": Call.Symbol, "exchange": Call.Exchange})
		_, many := ask("/multiquotes", object{"symbols": []object{{"symbol": Call.Symbol, "exchange": Call.Exchange}, {"symbol": "NONE", "exchange": "NSE"}}})
		for _, data := range []any{one["data"], many["results"].([]any)[0].(object)["data"]} {
			if at(data, "prev_close") != "95" || at(data, "oi") != "650000" || at(data, "high") != "120" || at(data, "ltp") != "112" {
				t.Errorf("got %v", data)
			}
		}
		_, depth := ask("/depth", object{"symbol": Call.Symbol, "exchange": Call.Exchange})
		if at(depth, "data", "totalbuyqty") != "1000" || at(depth, "data", "oi") != "650000" || at(depth, "data", "prev_close") != "95" {
			t.Errorf("depth: %v", depth)
		}
	})
}

func TestChainWithGreeks(t *testing.T) {
	request := object{"underlying": "NIFTY", "exchange": "NFO", "expiry_date": "29DEC26", "strike_count": 1}
	asks(t, func(t *testing.T, s *Server, ask func(string, object) (int, object)) {
		if _, body := ask("/optionchain", request); at(body, "chain", 1, "ce", "delta") != "<nil>" || at(body, "greeks_included") != "false" {
			t.Errorf("Greeks that nobody asked for: %v", body)
		}
		request["with_greeks"] = true
		s.SetDay(Call, Day{OpenInterest: dec("650000")})
		s.SetPrice(Put, Price{})
		_, body := ask("/optionchain", request)
		if at(body, "chain", 1, "ce", "symbol") != Call.Symbol || at(body, "chain", 1, "ce", "implied_volatility") == "<nil>" ||
			at(body, "chain", 1, "ce", "oi") != "650000" || at(body, "forward_price") == "<nil>" || at(body, "greeks_included") != "true" {
			t.Errorf("got %v", body)
		}
		if at(body, "chain", 1, "pe", "delta") != "<nil>" {
			t.Errorf("no price, so no Greeks: %v", body)
		}
		s.SetChainPrices(false)
		status, body := ask("/optionchain", request)
		if status != 200 || at(body, "chain", 1, "ce", "ltp") != "0" || at(body, "chain", 1, "ce", "oi") != "0" || at(body, "chain", 1, "ce", "lotsize") != "65" ||
			at(body, "chain", 1, "ce", "delta") != "<nil>" || at(body, "underlying_ltp") != "24512.35" {
			t.Errorf("a broker without quotes: HTTP %d, %v", status, body)
		}
		request["strike_count"] = 101
		if status, _ := ask("/optionchain", request); status != 400 {
			t.Errorf("101 strikes: HTTP %d", status)
		}
	})
}

func TestStandingOrders(t *testing.T) {
	pair := trade.GTT{
		ID: "77", Status: "active", Active: true, Ref: Stock, Kind: trade.GTTPair, Triggers: []decimal.Decimal{dec("1400"), dec("1600")}, LastPrice: dec("1500"),
		Legs: []trade.GTTLeg{
			{Side: trade.Sell, Quantity: dec("10"), Price: dec("1399"), PriceType: trade.PriceLimit, Product: market.ProductCNC},
			{Side: trade.Sell, Quantity: dec("10"), Price: dec("1601"), PriceType: trade.PriceLimit, Product: market.ProductCNC},
		},
	}
	done := trade.GTT{ID: "78", Status: "triggered", Ref: Stock, Kind: trade.GTTSingle, Triggers: []decimal.Decimal{dec("1450")}}
	asks(t, func(t *testing.T, s *Server, ask func(string, object) (int, object)) {
		s.SetGTTs(trade.ModeLive, done, pair)
		if _, body := ask("/gttorderbook", nil); at(body, "data", 0, "trigger_id") != "77" || at(body, "data", 1) != "none" {
			t.Errorf("only those that wait: %v", body)
		}
		_, body := ask("/gttorderbook", object{"status": "all"})
		if at(body, "data", 0, "trigger_type") != "two-leg" || at(body, "data", 0, "legs", 1, "price") != "1601" || at(body, "data", 0, "trigger_prices", 0) != "1400" ||
			at(body, "data", 1, "trigger_type") != "single" {
			t.Errorf("got %v", body)
		}
		s.SetGTTSupport(false)
		if status, body := ask("/gttorderbook", nil); status != http.StatusNotImplemented || !strings.Contains(at(body, "message"), "not supported for broker") {
			t.Errorf("a broker without them: HTTP %d, %v", status, body)
		}
		s.SetMode(trade.ModeSandbox)
		if status, body := ask("/gttorderbook", nil); status != 200 || !fromSandbox(body) || at(body, "data") != "[]" {
			t.Errorf("the sandbox has them whatever the broker does: HTTP %d, %v", status, body)
		}
	})
}

func TestMarginAndCharges(t *testing.T) {
	leg := func(changes ...string) object {
		leg := object{"symbol": Call.Symbol, "exchange": "NFO", "action": "SELL", "product": "NRML", "pricetype": "LIMIT", "quantity": "65", "price": "100"}
		for i := 0; i+1 < len(changes); i += 2 {
			leg[changes[i]] = changes[i+1]
		}
		return leg
	}
	asks(t, func(t *testing.T, s *Server, ask func(string, object) (int, object)) {
		s.SetMode(trade.ModeSandbox)
		status, body := ask("/margin", object{"positions": []object{leg()}})
		if status != 200 || at(body, "data", "total_margin_required") != "1300" || at(body, "mode") != "<nil>" {
			t.Errorf("margin comes from the live broker and names no mode: HTTP %d, %v", status, body)
		}
		for name, positions := range map[string][]object{
			"none": {}, "too many": make([]object, 51), "no quantity": {leg("quantity", "0")}, "a part": {leg("quantity", "0.5")}, "bad product": {leg("product", "BO")},
		} {
			if status, body := ask("/margin", object{"positions": positions}); status != 400 {
				t.Errorf("%s: HTTP %d, %v", name, status, body)
			}
		}
		s.Refuse("/margin", http.StatusNotFound, "Margin calculation not supported for broker: broker1")
		if status, body := ask("/margin", object{"positions": []object{leg()}}); status != 404 || !strings.HasPrefix(at(body, "message"), "Margin calculation") {
			t.Errorf("refused: HTTP %d, %v", status, body)
		}
		s.Refuse("/margin", 0, "")
		if status, _ := ask("/margin", object{"positions": []object{leg()}}); status != 200 {
			t.Errorf("allowed again: HTTP %d", status)
		}

		order := object{"symbol": Call.Symbol, "exchange": "NFO", "action": "BUY", "product": "NRML", "quantity": 65, "price": 100}
		if status, body := ask("/charges", order); status != 200 || at(body, "data", "charges", "total") == "<nil>" || at(body, "data", "charges", "taxes", "gst") == "<nil>" {
			t.Errorf("charges: HTTP %d, %v", status, body)
		}
		order["price"] = 0
		if status, _ := ask("/charges", order); status != 400 {
			t.Errorf("charges without a price: HTTP %d", status)
		}
		order["price"], order["symbol"] = 100, "NONE"
		if status, body := ask("/charges", order); status != 400 || at(body, "message") != "Symbol NONE not found on NFO" {
			t.Errorf("charges of an unknown symbol: HTTP %d, %v", status, body)
		}
	})
}

func TestStrategies(t *testing.T) {
	asks(t, func(t *testing.T, s *Server, ask func(string, object) (int, object)) {
		if _, body := ask("/strategy/list", nil); at(body, "data") != "[]" {
			t.Errorf("none set up: %v", body)
		}
		s.AddStrategy(trade.Strategy{ID: 1, Name: "one", Underlying: "NIFTY", Exchange: "NSE_INDEX", EntryTime: "09:20"})
		s.AddStrategy(trade.Strategy{ID: 2, Name: "two", LiveAllowed: true})
		_, body := ask("/strategy/list", nil)
		if at(body, "data", 0, "name") != "two" || at(body, "data", 1, "entry_time") != "09:20" || at(body, "data", 1, "exit_time") != "<nil>" ||
			at(body, "data", 1, "status") != "stopped" || at(body, "data", 1, "last_finalized_run") != "<nil>" {
			t.Errorf("list: %v", body)
		}
		refusals := []struct {
			path string
			body object
			want int
		}{
			{"/strategy/start", object{"strategy_id": 1, "mode": "live"}, 409},
			{"/strategy/start", object{"strategy_id": 9, "mode": "live"}, 404},
			{"/strategy/start", object{"strategy_id": 1}, 400},
			{"/strategy/start", object{"strategy_id": 1, "mode": modeName(trade.ModeSandbox)}, 400},
			{"/strategy/stop", object{"strategy_id": 1}, 409},
			{"/strategy/runs", object{"strategy_id": 9}, 404},
			{"/strategy/runs", object{"strategy_id": 1, "limit": 501}, 400},
			{"/strategy/events", object{"strategy_id": 1, "limit": 0}, 400},
		}
		for _, tt := range refusals {
			if status, body := ask(tt.path, tt.body); status != tt.want || !failed(body) {
				t.Errorf("%s %v: HTTP %d, %v", tt.path, tt.body, status, body)
			}
		}

		status, body := ask("/strategy/start", object{"strategy_id": 1, "mode": "sandbox"})
		if status != 200 || at(body, "mode") != "sandbox" || at(body, "run_id") != "1" {
			t.Fatalf("start: HTTP %d, %v", status, body)
		}
		if status, _ := ask("/strategy/start", object{"strategy_id": 1, "mode": "sandbox"}); status != 409 {
			t.Errorf("a second start: HTTP %d", status)
		}
		s.AddEvent(1, "warn", "an entry was refused")
		_, body = ask("/strategy/events", object{"strategy_id": 1, "run_id": 1})
		if at(body, "data", 0, "message") != "an entry was refused" || at(body, "data", 0, "severity") != "warn" || at(body, "data", 1, "run_id") != "1" {
			t.Errorf("events: %v", body)
		}
		if _, body := ask("/strategy/list", nil); at(body, "data", 1, "status") != "running" || at(body, "data", 1, "current_run_id") != "1" {
			t.Errorf("running: %v", body)
		}
		s.FinishRun(1, "-250.5")
		if _, body := ask("/strategy/runs", object{"strategy_id": 1}); at(body, "data", 0, "pnl_realized") != "-250.5" || at(body, "data", 0, "stopped_at") == "<nil>" {
			t.Errorf("runs: %v", body)
		}
		if _, body := ask("/strategy/list", nil); at(body, "data", 1, "last_finalized_run", "pnl_realized") != "-250.5" || at(body, "data", 1, "status") != "stopped" {
			t.Errorf("finished: %v", body)
		}
		ask("/strategy/start", object{"strategy_id": 1, "mode": "sandbox"})
		if status, body := ask("/strategy/stop", object{"strategy_id": 1}); status != 200 || at(body, "run_id") != "2" || at(body, "stop_pending") != "false" {
			t.Errorf("stop: HTTP %d, %v", status, body)
		}
	})
}

func TestNotifications(t *testing.T) {
	asks(t, func(t *testing.T, s *Server, ask func(string, object) (int, object)) {
		tests := []struct {
			path   string
			body   object
			status int
			fails  bool
		}{
			{"/telegram/notify", object{"username": "trader", "message": "up", "wait_for_delivery": true}, 200, false},
			{"/telegram/notify", object{"message": "up"}, 400, true},
			{"/telegram/notify", object{"username": "nobody", "message": "up"}, 404, true},
			{"/whatsapp/notify", object{"self": true, "message": "up"}, 200, false},
			{"/whatsapp/notify", object{"message": "up"}, 400, true},
			{"/slack/notify", object{"message": "up"}, 200, false},
			{"/discord/notify", object{"message": ""}, 400, true},
		}
		for _, tt := range tests {
			if status, body := ask(tt.path, tt.body); status != tt.status || failed(body) != tt.fails {
				t.Errorf("%s %v: HTTP %d, %v", tt.path, tt.body, status, body)
			}
		}
		want := []Notification{{trade.Telegram, "up"}, {trade.WhatsApp, "up"}, {trade.Slack, "up"}}
		if got := s.Notifications(); !reflect.DeepEqual(got, want) {
			t.Errorf("delivered %v", got)
		}
		s.Refuse("/whatsapp/notify", 200, "Delivered to 0, failed 1")
		if status, body := ask("/whatsapp/notify", object{"self": true, "message": "up"}); status != 200 || !failed(body) {
			t.Errorf("HTTP 200 with an error inside: HTTP %d, %v", status, body)
		}
		c := newRawClient(s)
		c.APIKey = "wrong"
		reply, err := c.Once(t.Context(), "POST", "/slack/notify", nil, object{"message": "up"})
		if err != nil || reply.StatusCode != 401 {
			t.Errorf("a wrong key: %v, %v", reply, err)
		}
	})
}
