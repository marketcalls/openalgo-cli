package trade

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/shopspring/decimal"
)

func only(path string, handler http.HandlerFunc) map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{path: handler}
}

func TestMode(t *testing.T) {
	tests := []struct {
		name, body string
		want       Mode
		fails      bool
	}{
		{"live", `{"data":{"analyze_mode":false,"mode":"live","total_logs":3},"status":"success"}`, ModeLive, false},
		{"sandbox", `{"data":{"analyze_mode":true,"mode":"analyze","total_logs":3},"status":"success"}`, ModeSandbox, false},
		{"no mode is not live here", `{"data":{},"status":"success"}`, ModeUnknown, true},
		{"unknown word", `{"data":{"mode":"other"},"status":"success"}`, ModeUnknown, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := newStub(t, only("/analyzer", says(200, tt.body)))
			got, err := c.Mode(t.Context())
			if got != tt.want || (err != nil) != tt.fails {
				t.Errorf("got %q, %v", got, err)
			}
		})
	}
}

func TestBroker(t *testing.T) {
	c, server := newStub(t, only("/ping", says(200, `{"data":{"broker":"broker1","message":"pong"},"status":"success"}`)))
	if got, err := c.Broker(t.Context()); got != "broker1" || err != nil {
		t.Errorf("got %q, %v", got, err)
	}
	if server.requests[0].body["apikey"] != testKey {
		t.Error("the key was not sent")
	}
}

// Every read reports a failure the same way, and never as an empty answer.
func TestReadFailures(t *testing.T) {
	c := func(t *testing.T, handler http.HandlerFunc) *Client {
		client, _ := newStub(t, map[string]http.HandlerFunc{
			"/analyzer": handler, "/ping": handler, "/quotes": handler, "/multiquotes": handler, "/depth": handler,
			"/positionbook": handler, "/orderstatus": handler, "/orderbook": handler, "/tradebook": handler, "/history": handler,
			"/intervals": handler, "/expiry": handler, "/optionchain": handler, "/search": handler, "/symbol": handler, "/market/timings": handler,
		})
		return client
	}
	reads := map[string]func(ctx context.Context, c *Client) error{
		"mode":      func(ctx context.Context, c *Client) error { _, err := c.Mode(ctx); return err },
		"broker":    func(ctx context.Context, c *Client) error { _, err := c.Broker(ctx); return err },
		"quote":     func(ctx context.Context, c *Client) error { _, err := c.Quote(ctx, nifty); return err },
		"quotes":    func(ctx context.Context, c *Client) error { _, err := c.Quotes(ctx, []market.Ref{nifty}); return err },
		"depth":     func(ctx context.Context, c *Client) error { _, err := c.Depth(ctx, nifty); return err },
		"positions": func(ctx context.Context, c *Client) error { return c.Positions(ctx).Err },
		"order":     func(ctx context.Context, c *Client) error { return c.OrderStatus(ctx, "1").Err },
		"orders":    func(ctx context.Context, c *Client) error { return c.OrderBook(ctx).Err },
		"trades":    func(ctx context.Context, c *Client) error { return c.TradeBook(ctx).Err },
		"history":   func(ctx context.Context, c *Client) error { _, err := c.History(ctx, HistoryRequest{}); return err },
		"intervals": func(ctx context.Context, c *Client) error { _, err := c.Intervals(ctx); return err },
		"expiries": func(ctx context.Context, c *Client) error {
			_, err := c.Expiries(ctx, nifty, market.KindOption)
			return err
		},
		"chain":       func(ctx context.Context, c *Client) error { _, err := c.OptionChain(ctx, ChainRequest{}); return err },
		"search":      func(ctx context.Context, c *Client) error { _, err := c.Search(ctx, "x", ""); return err },
		"instrument":  func(ctx context.Context, c *Client) error { _, err := c.Instrument(ctx, nifty); return err },
		"timings":     func(ctx context.Context, c *Client) error { _, err := c.Timings(ctx, market.Date{}); return err },
		"wrong shape": func(ctx context.Context, c *Client) error { return c.Positions(ctx).Err },
	}
	failures := []struct {
		name    string
		handler http.HandlerFunc
		want    Failure
		message string
	}{
		{"wrong key", says(403, `{"message":"Invalid openalgo apikey","status":"error"}`), FailureRefused, "Invalid openalgo apikey"},
		{"no session", says(401, `{"message":"Session expired","status":"error"}`), FailureRefused, "Session expired"},
		{"rate limit", says(429, `{"message":"Rate limit exceeded. Please slow down your requests.","retry_after":60,"status":"error"}`), FailureRateLimited, "Rate limit exceeded."},
		{"not found", says(404, `{"message":"Broker-specific module not found","status":"error"}`), FailureNotFound, "Broker-specific"},
		{"not found, from a proxy", says(404, "<html>404</html>"), FailureNotFound, "HTTP 404"},
		{"broker error", says(500, `{"message":"Error fetching positions data","status":"error"}`), FailureServer, "Error fetching"},
		{"gateway", says(502, "<html>502</html>"), FailureServer, "HTTP 502"},
		{"validation", says(400, `{"message":{"interval":["Must be one of: 1m, 5m."]},"status":"error"}`), FailureOther, "interval: Must be one of"},
		{"validation of a chain", says(400, `{"errors":{"expiry_date":["Missing data for required field."]},"message":"Validation error","status":"error"}`), FailureOther, "expiry_date: Missing data"},
		{"error inside a 200", says(200, `{"message":"not today","status":"error"}`), FailureOther, "not today"},
		{"error page of the server", says(302, ""), FailureBadReply, "cannot read"},
		{"a page", says(200, "<!doctype html>"), FailureBadReply, "cannot read"},
		{"nothing", says(200, ""), FailureBadReply, "cannot read"},
		{"no status", says(200, `{"data":[]}`), FailureBadReply, "cannot read"},
		{"connection dropped", dropsConnection, FailureUnreachable, "without a complete reply"},
	}
	for _, failure := range failures {
		for name, read := range reads {
			t.Run(failure.name+"/"+name, func(t *testing.T) {
				err := read(t.Context(), c(t, failure.handler))
				if err == nil || FailureOf(err) != failure.want || !strings.Contains(err.Error(), failure.message) {
					t.Errorf("got %v (%d), want %q (%d)", err, FailureOf(err), failure.message, failure.want)
				}
			})
		}
	}

	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	if err := New(Config{BaseURL: server.URL}).Positions(t.Context()).Err; FailureOf(err) != FailureUnreachable {
		t.Errorf("nothing listens there: got %v", err)
	}
}

func TestPositions(t *testing.T) {
	c, _ := newStub(t, only("/positionbook", says(200, `{"data":[
		{"symbol":"NIFTY29DEC2624500CE","exchange":"NFO","product":"NRML","quantity":65,"average_price":100.5,"ltp":101.25,"pnl":-48.75},
		{"symbol":"NIFTY29DEC2624500PE","exchange":"NFO","product":"nrml","quantity":"-130","average_price":"90.10","pnl":"12"},
		{"symbol":"BANKNIFTY29DEC2652000CE","exchange":"NFO","product":"MIS","quantity":0,"average_price":0.0},
		{"symbol":"BTCUSDFUT","exchange":"CRYPTO","product":"NRML","quantity":2,"average_price":95000,"ltp":NaN,"lot_size":0.001},
		{"symbol":"NOQUANTITY","exchange":"NSE","product":"MIS","quantity":null,"average_price":1},
		{"symbol":null,"exchange":null,"product":null,"quantity":5}
	],"mode":"analyze","status":"success"}`)))
	book := c.Positions(t.Context())
	if book.Err != nil || book.Mode != ModeSandbox || book.At.IsZero() || book.SentAt.IsZero() || book.At.Before(book.SentAt) {
		t.Fatalf("got %+v", book)
	}
	if len(book.Rows) != 6 {
		t.Fatalf("got %d rows, want all 6", len(book.Rows))
	}
	long, short, flat, coin, unread := book.Rows[0], book.Rows[1], book.Rows[2], book.Rows[3], book.Rows[4]
	if long.Ref != nifty || long.Product != market.ProductNRML || !long.Quantity.Decimal.Equal(dec("65")) ||
		!long.AveragePrice.Equal(dec("100.5")) || !long.LastPrice.Equal(dec("101.25")) || !long.PnL.Decimal.Equal(dec("-48.75")) {
		t.Errorf("long row: %+v", long)
	}
	if short.Product != market.ProductNRML || !short.Quantity.Decimal.Equal(dec("-130")) || !short.AveragePrice.Equal(dec("90.1")) {
		t.Errorf("short row: %+v", short)
	}
	if !flat.Quantity.Valid || !flat.Quantity.Decimal.IsZero() || flat.PnL.Valid {
		t.Errorf("flat row: %+v", flat)
	}
	if !coin.LastPrice.IsZero() || !coin.Multiplier.Equal(dec("0.001")) {
		t.Errorf("coin row: %+v", coin)
	}
	if unread.Quantity.Valid {
		t.Error("a missing quantity became a quantity")
	}
	if read := book.Find(ModeLive, nifty, market.ProductNRML); read.Reading != ReadFailed {
		t.Error("a row of the other mode was used")
	}
}

func TestPositionsOfAStrangeShape(t *testing.T) {
	for _, body := range []string{
		`{"status":"success"}`,
		`{"data":null,"status":"success"}`,
		`{"data":{},"status":"success"}`,
		`{"data":["x"],"status":"success"}`,
	} {
		c, _ := newStub(t, only("/positionbook", says(200, body)))
		if book := c.Positions(t.Context()); FailureOf(book.Err) != FailureBadReply || book.At.IsZero() || book.Rows != nil {
			t.Errorf("%s: got %+v", body, book)
		}
	}

	c, _ := newStub(t, only("/positionbook", says(200, `{"data":[],"status":"success"}`)))
	if book := c.Positions(t.Context()); book.Err != nil || book.Mode != ModeLive || len(book.Rows) != 0 {
		t.Errorf("an empty book is a good answer: %+v", book)
	}
}

func TestOrderStatus(t *testing.T) {
	const id = "26122400001234"
	complete := Order{
		ID: id, Ref: nifty, Product: market.ProductNRML, Side: Buy, PriceType: PriceMarket, Status: OrderComplete,
		StatusText: "complete", Quantity: dec("65"), Filled: known("65"), AveragePrice: dec("100.55"),
	}
	unreported := complete
	unreported.Filled = decimal.NullDecimal{}
	partial := complete
	partial.Status, partial.StatusText, partial.Filled, partial.AveragePrice = OrderCancelled, "cancelled", known("20"), dec("0")
	rejected := complete
	rejected.PriceType, rejected.Status, rejected.StatusText = PriceStopMarket, OrderRejected, "rejected"
	rejected.Filled, rejected.AveragePrice, rejected.Trigger, rejected.Reason = known("0"), dec("0"), dec("90.5"), "too large"
	working := complete
	working.Status, working.StatusText, working.Filled, working.AveragePrice = OrderWorking, "partially filled", decimal.NullDecimal{}, dec("0")

	const fields = `"orderid":"26122400001234","symbol":"NIFTY29DEC2624500CE","exchange":"NFO","action":"BUY","quantity":65,"price":0,"product":"NRML"`
	tests := []struct {
		name    string
		status  int
		body    string
		reading Reading
		mode    Mode
		want    Order
	}{
		{
			"live, complete", 200, `{"data":{` + fields + `,"trigger_price":0.0,"pricetype":"MARKET","order_status":"complete","average_price":100.55,"filled_quantity":65,"timestamp":"24-Dec-2026 09:20:01"},"status":"success"}`,
			Reported, ModeLive, complete,
		},
		{
			"live, complete, filled quantity not sent", 200, `{"data":{` + fields + `,"pricetype":"MARKET","order_status":"complete","average_price":100.55},"status":"success"}`,
			Reported, ModeLive, unreported,
		},
		{
			"complete with nothing filled cannot be", 200, `{"data":{` + fields + `,"pricetype":"MARKET","order_status":"complete","average_price":100.55,"filled_quantity":0},"status":"success"}`,
			Reported, ModeLive, unreported,
		},
		{
			"sandbox, cancelled after a part", 200, `{"data":{` + fields + `,"trigger_price":0,"price_type":"MARKET","order_status":"cancelled","average_price":0,"filled_quantity":20,"pending_quantity":45,"strategy":"scalp"},"mode":"analyze","status":"success"}`,
			Reported, ModeSandbox, partial,
		},
		{
			"rejected", 200, `{"data":{` + fields + `,"trigger_price":90.5,"pricetype":"SL-M","order_status":"rejected","average_price":0,"filled_quantity":0,"rejection_reason":"too large"},"mode":"analyze","status":"success"}`,
			Reported, ModeSandbox, rejected,
		},
		{
			"a status this program does not know", 200, `{"data":{` + fields + `,"pricetype":"MARKET","order_status":"partially filled","average_price":0.0},"status":"success"}`,
			Reported, ModeLive, working,
		},
		{"not found, live", 404, `{"message":"Order 26122400001234 not found","status":"error"}`, NotReported, ModeLive, Order{}},
		{"not found, sandbox", 404, `{"message":"Order 26122400001234 not found","mode":"analyze","status":"error"}`, NotReported, ModeSandbox, Order{}},
		{"some other 404", 404, `{"message":"Broker-specific module not found","status":"error"}`, ReadFailed, ModeUnknown, Order{}},
		{"404 from a proxy", 404, `<html>`, ReadFailed, ModeUnknown, Order{}},
		{"the book failed", 500, `{"message":"Failed to fetch orderbook","status":"error"}`, ReadFailed, ModeUnknown, Order{}},
		{"another order", 200, `{"data":{"orderid":"7","order_status":"complete"},"status":"success"}`, ReadFailed, ModeLive, Order{}},
		{"no data", 200, `{"status":"success"}`, ReadFailed, ModeLive, Order{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, server := newStub(t, only("/orderstatus", says(tt.status, tt.body)))
			got := c.OrderStatus(t.Context(), id)
			if got.Reading != tt.reading || got.Mode != tt.mode || got.At.IsZero() || (got.Err != nil) != (tt.reading == ReadFailed) {
				t.Fatalf("got %+v", got)
			}
			sameOrder(t, got.Order, tt.want)
			if body := server.requests[0].body; body["orderid"] != id || body["strategy"] != "scalp" {
				t.Errorf("sent %v", body["orderid"])
			}
		})
	}
}

func sameOrder(t *testing.T, got, want Order) {
	t.Helper()
	sameFilled := got.Filled.Valid == want.Filled.Valid && got.Filled.Decimal.Equal(want.Filled.Decimal)
	if !sameFilled || !got.Quantity.Equal(want.Quantity) || !got.AveragePrice.Equal(want.AveragePrice) || !got.Limit.Equal(want.Limit) || !got.Trigger.Equal(want.Trigger) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	for _, order := range []*Order{&got, &want} {
		order.Filled, order.Quantity, order.AveragePrice, order.Limit, order.Trigger = decimal.NullDecimal{}, decimal.Decimal{}, decimal.Decimal{}, decimal.Decimal{}, decimal.Decimal{}
	}
	if got != want {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestOrderBook(t *testing.T) {
	c, _ := newStub(t, only("/orderbook", says(200, `{"data":{"orders":[
		{"orderid":1100000000012345678,"symbol":"NIFTY29DEC2624500CE","exchange":"NFO","action":"SELL","quantity":65,"price":90.25,"trigger_price":90.5,"pricetype":"SL","product":"NRML","order_status":"open","timestamp":"09:20:01"},
		{"orderid":"","symbol":"X","exchange":"NSE","order_status":"rejected"}
	],"statistics":{"total_buy_orders":0}},"status":"success"}`)))
	book := c.OrderBook(t.Context())
	if book.Err != nil || book.Mode != ModeLive || len(book.Orders) != 2 {
		t.Fatalf("got %+v", book)
	}
	read := book.Find(ModeLive, "1100000000012345678")
	if read.Reading != Reported || !read.Order.Status.Resting() || read.Order.Side != Sell || !read.Order.Trigger.Equal(dec("90.5")) || !read.Order.Limit.Equal(dec("90.25")) || read.Order.Filled.Valid {
		t.Errorf("got %+v", read)
	}

	for body, want := range map[string]Failure{
		`{"data":{},"status":"success"}`:             FailureBadReply,
		`{"data":[],"status":"success"}`:             FailureBadReply,
		`{"data":{"orders":[5]},"status":"success"}`: FailureBadReply,
	} {
		c, _ := newStub(t, only("/orderbook", says(200, body)))
		if book := c.OrderBook(t.Context()); FailureOf(book.Err) != want || book.Orders != nil {
			t.Errorf("%s: got %+v", body, book)
		}
	}
}

func TestTradeBook(t *testing.T) {
	c, _ := newStub(t, only("/tradebook", says(200, `{"data":[
		{"orderid":"7","symbol":"NIFTY29DEC2624500CE","exchange":"NFO","action":"BUY","quantity":25,"average_price":100.5,"product":"NRML","trade_value":2512.5},
		{"orderid":7,"symbol":"NIFTY29DEC2624500CE","exchange":"NFO","action":"BUY","quantity":"40","average_price":"100.75","product":"NRML"},
		{"orderid":"8","symbol":"NIFTY29DEC2624500CE","exchange":"NFO","action":"BUY","quantity":65,"average_price":0,"product":"NRML"}
	],"mode":"analyze","status":"success"}`)))
	book := c.TradeBook(t.Context())
	quantity, price, ok := book.Fill(ModeSandbox, "7")
	if !ok || !quantity.Equal(dec("65")) || !price.Round(4).Equal(dec("100.6538")) {
		t.Errorf("got %s at %s, %v (%v)", quantity, price, ok, book.Err)
	}
	if _, _, ok := book.Fill(ModeSandbox, "8"); ok {
		t.Error("a trade without a price gave a fill price")
	}
}

// The server makes one row without a word in it of an order book that its broker did
// not send, or that is empty.
func TestABlankOrderBookHasNoOrders(t *testing.T) {
	const (
		blank = `{"orderid":"","symbol":"","exchange":"","action":"","quantity":0,"price":0.0,"trigger_price":0.0,"pricetype":"","product":"","order_status":"","timestamp":""}`
		order = `{"orderid":"1","symbol":"ABC","exchange":"NSE","action":"BUY","quantity":1,"price":100,"pricetype":"LIMIT","product":"CNC","order_status":"open"}`
	)
	for name, tt := range map[string]struct {
		rows  string
		want  int
		blank bool
	}{
		"nothing at all":              {"", 0, false},
		"only a blank row":            {blank, 0, true},
		"an order beside a blank row": {order + "," + blank, 1, false},
	} {
		c, _ := newStub(t, only("/orderbook", says(200, `{"data":{"orders":[`+tt.rows+`]},"status":"success"}`)))
		if book := c.OrderBook(t.Context()); book.Err != nil || len(book.Orders) != tt.want || book.Blank != tt.blank {
			t.Errorf("%s: got %+v", name, book)
		}
	}
}
