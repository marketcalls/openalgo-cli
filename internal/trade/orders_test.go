package trade

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
)

const testKey = "test-key-0123456789abcdef"

// stub answers each path with a fixed reply and records what it was sent.
type stub struct {
	t       *testing.T
	handler map[string]http.HandlerFunc

	mu       sync.Mutex
	requests []request
}

type request struct {
	path string
	body map[string]any
}

func (s *stub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body := map[string]any{}
	decoder := json.NewDecoder(r.Body)
	decoder.UseNumber()
	if err := decoder.Decode(&body); err != nil || r.Method != http.MethodPost {
		s.t.Errorf("%s %s: not a JSON POST: %v", r.Method, r.URL.Path, err)
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/v1")
	s.mu.Lock()
	s.requests = append(s.requests, request{path, body})
	s.mu.Unlock()
	handler, ok := s.handler[path]
	if !ok {
		s.t.Errorf("nothing should ask for %s", path)
		w.WriteHeader(http.StatusTeapot)
		return
	}
	handler(w, r)
}

func (s *stub) paths() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, r := range s.requests {
		out = append(out, r.path)
	}
	return out
}

func newStub(t *testing.T, handler map[string]http.HandlerFunc) (*Client, *stub) {
	t.Helper()
	s := &stub{t: t, handler: handler}
	server := httptest.NewServer(s)
	t.Cleanup(server.Close)
	return New(Config{BaseURL: server.URL + "/api/v1/", APIKey: testKey, Strategy: "scalp", UserAgent: "test"}), s
}

func says(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func dropsConnection(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }

var (
	nifty      = market.Ref{Exchange: "NFO", Symbol: "NIFTY29DEC2624500CE"}
	perpetual  = market.Ref{Exchange: "CRYPTO", Symbol: "BTCUSDFUT"}
	entryOrder = MarketOrder{Ref: nifty, Product: market.ProductNRML, Side: Buy, Quantity: dec("65"), Mode: ModeLive}
	limitEntry = LimitOrder{Ref: nifty, Product: market.ProductNRML, Side: Buy, Quantity: dec("130"), Limit: dec("114.60"), Mode: ModeLive}
	fullClose  = FullClose{Ref: nifty, Product: market.ProductNRML, Side: Sell, Mode: ModeLive}
	stopOrder  = StopOrder{Ref: nifty, Product: market.ProductNRML, Side: Sell, Quantity: dec("65"), Trigger: dec("90.5"), Mode: ModeLive}
	cancel     = CancelOrder{OrderID: "26122400001234", Mode: ModeLive}
)

// Every reply below is written as the server's code writes it. The outcome must
// be the same whichever kind of order asked, except where a row says otherwise.
var replies = []struct {
	name   string
	status int
	body   string
	asked  Mode
	// want is the outcome of an entry and a stop order. close and cancel are given
	// when they differ. The position reads open in these tests.
	want, close, cancel Outcome
	mode                Mode
	orderID, pendingID  string
}{
	// Accepted.
	{
		name: "live success", status: 200, body: `{"orderid":"26122400001234","status":"success"}`,
		asked: ModeLive, want: OutcomeAccepted, mode: ModeLive, orderID: "26122400001234",
	},
	{
		name: "live success with a number as id", status: 200, body: `{"orderid":1100000000012345678,"status":"success"}`,
		asked: ModeLive, want: OutcomeAccepted, mode: ModeLive, orderID: "1100000000012345678",
	},
	{
		name: "sandbox success", status: 200, body: `{"mode":"analyze","orderid":"26122400000001","status":"success"}`,
		asked: ModeSandbox, want: OutcomeAccepted, mode: ModeSandbox, orderID: "26122400000001",
	},
	{
		name: "sandbox cancel", status: 200, body: `{"message":"Order cancelled successfully","mode":"analyze","orderid":"26122400000001","status":"success"}`,
		asked: ModeSandbox, want: OutcomeAccepted, mode: ModeSandbox, orderID: "26122400000001",
	},

	// Accepted in the other mode.
	{
		name: "meant for live, reached the sandbox", status: 200, body: `{"mode":"analyze","orderid":"26122400000001","status":"success"}`,
		asked: ModeLive, want: OutcomeWrongMode, mode: ModeSandbox, orderID: "26122400000001",
	},
	{
		name: "meant for the sandbox, reached live", status: 200, body: `{"orderid":"26122400001234","status":"success"}`,
		asked: ModeSandbox, want: OutcomeWrongMode, mode: ModeLive, orderID: "26122400001234",
	},

	// Queued. A cancel is never queued by the server, so such a reply to one means
	// nothing certain.
	{
		name: "queued", status: 200, body: `{"message":"Order queued for approval in Action Center","mode":"semi_auto","pending_order_id":17,"status":"success"}`,
		asked: ModeLive, want: OutcomeQueued, cancel: OutcomeUnknown, pendingID: "17",
	},
	{
		name: "queued while in sandbox mode", status: 200, body: `{"message":"Order queued for approval in Action Center","mode":"semi_auto","pending_order_id":18,"status":"success"}`,
		asked: ModeSandbox, want: OutcomeQueued, cancel: OutcomeUnknown, pendingID: "18",
	},
	{
		name: "queued without a number", status: 200, body: `{"mode":"semi_auto","status":"success"}`,
		asked: ModeLive, want: OutcomeQueued, cancel: OutcomeUnknown,
	},
	{
		name: "queued without a mode", status: 200, body: `{"pending_order_id":"19","status":"success"}`,
		asked: ModeLive, want: OutcomeQueued, cancel: OutcomeUnknown, pendingID: "19",
	},

	// Success without an order id. Only a full close can read it as "nothing to
	// close", and only when the server left the id out. An id it could not read
	// belongs to an order it did send.
	{
		name: "no action needed, live", status: 200, body: `{"message":"Positions Already Matched. No Action needed.","status":"success"}`,
		asked: ModeLive, want: OutcomeUnknown, close: OutcomeNothingToClose, mode: ModeLive,
	},
	{
		name: "no action needed, sandbox", status: 200, body: `{"message":"No OpenPosition Found. Not placing Exit order.","mode":"analyze","status":"success"}`,
		asked: ModeSandbox, want: OutcomeUnknown, close: OutcomeNothingToClose, mode: ModeSandbox,
	},
	{
		// The other mode has no such position, which says nothing about this one.
		// Nothing was sent, though.
		name: "no action needed, but in the other mode", status: 200, body: `{"message":"No OpenPosition Found. Not placing Exit order.","mode":"analyze","status":"success"}`,
		asked: ModeLive, want: OutcomeUnknown, close: OutcomeNotSent, mode: ModeSandbox,
	},
	{
		name: "id is null", status: 200, body: `{"orderid":null,"status":"success"}`,
		asked: ModeLive, want: OutcomeUnknown, mode: ModeLive,
	},
	{
		name: "id is empty", status: 200, body: `{"orderid":"","status":"success"}`,
		asked: ModeLive, want: OutcomeUnknown, mode: ModeLive,
	},
	{
		name: "a mode this program does not know", status: 200, body: `{"mode":"other","orderid":"26122400001234","status":"success"}`,
		asked: ModeLive, want: OutcomeUnknown,
	},

	// OpenAlgo's own refusals.
	{
		name: "validation by the route", status: 400, body: `{"message":"{'quantity': ['Quantity must be a positive number.']}","status":"error"}`,
		asked: ModeLive, want: OutcomeNotSent,
	},
	{
		name: "validation by the route, in sandbox mode", status: 400, body: `{"message":"{'exchange': ['Must be one of: NSE, NFO, CDS.']}","mode":"analyze","status":"error"}`,
		asked: ModeSandbox, want: OutcomeNotSent, mode: ModeSandbox,
	},
	{
		name: "fraction where whole numbers are needed", status: 400, body: `{"message":"{'quantity': ['Fractional quantity (0.5) is not allowed for non-crypto exchanges.']}","status":"error"}`,
		asked: ModeSandbox, want: OutcomeNotSent,
	},
	{
		name: "missing field", status: 400, body: `{"message":"Missing mandatory field(s): product","status":"error"}`,
		asked: ModeLive, want: OutcomeNotSent,
	},
	{
		name: "bad exchange", status: 400, body: `{"message":"Invalid exchange. Must be one of: NSE, NFO","status":"error"}`,
		asked: ModeLive, want: OutcomeNotSent,
	},
	{
		name: "bad action", status: 400, body: `{"message":"Invalid action. Must be one of: BUY, SELL (case insensitive)","status":"error"}`,
		asked: ModeLive, want: OutcomeNotSent,
	},
	{
		name: "bad price type", status: 400, body: `{"message":"Invalid price type. Must be one of: MARKET, LIMIT, SL, SL-M","status":"error"}`,
		asked: ModeLive, want: OutcomeNotSent,
	},
	{
		name: "bad product", status: 400, body: `{"message":"Invalid product type. Must be one of: CNC, NRML, MIS","status":"error"}`,
		asked: ModeLive, want: OutcomeNotSent,
	},
	{
		name: "wrong key", status: 403, body: `{"message":"Invalid openalgo apikey","status":"error"}`,
		asked: ModeLive, want: OutcomeNotSent,
	},
	{
		name: "wrong key while queueing", status: 403, body: `{"message":"Invalid API key","status":"error"}`,
		asked: ModeLive, want: OutcomeNotSent,
	},
	{
		name: "cancel in Semi-Auto", status: 403, body: `{"message":"Cancel order operation is not allowed in Semi-Auto mode. Please switch to Auto mode to cancel orders.","status":"error"}`,
		asked: ModeLive, want: OutcomeNotSent,
	},
	{
		name: "no broker module", status: 404, body: `{"message":"Broker-specific module not found","status":"error"}`,
		asked: ModeLive, want: OutcomeNotSent,
	},
	{
		name: "rate limit of OpenAlgo", status: 429, body: `{"message":"Rate limit exceeded. Please slow down your requests.","retry_after":60,"status":"error"}`,
		asked: ModeLive, want: OutcomeNotSent,
	},
	{
		name: "waited too long for its turn", status: 429, body: `{"message":"OpenAlgo is pacing requests to stay within your broker's rate limit, and this one would have had to wait too long for its turn. Try again in a few seconds.","status":"error"}`,
		asked: ModeLive, want: OutcomeNotSent,
	},
	{
		name: "allowance used up", status: 429, body: `{"message":"broker1 allows only so many requests each second, minute and half hour, and OpenAlgo has already used that allowance for now. This order was not sent. Try again in about 12 seconds.","status":"error"}`,
		asked: ModeLive, want: OutcomeNotSent,
	},
	{
		name: "another smart order is busy", status: 429, body: `{"message":"Another smart order for NIFTY29DEC2624500CE is still being placed, and this one waited too long for it to finish. Check your positions, then try again.","status":"error"}`,
		asked: ModeLive, want: OutcomeNotSent,
	},
	{
		name: "the mode could not be read", status: 503, body: `{"message":"OpenAlgo could not read whether this account needs your approval for orders, so nothing was sent. Try again in a moment.","status":"error"}`,
		asked: ModeLive, want: OutcomeNotSent,
	},
	{
		name: "the position could not be read", status: 500, body: `{"message":"OpenAlgo could not read your open position from broker1, so no order was sent. Check your positions and try again.","status":"error"}`,
		asked: ModeLive, want: OutcomeNotSent,
	},

	// Any 4xx of the sandbox.
	{
		name: "sandbox: no price", status: 400, body: `{"message":"Cannot place MARKET order for NIFTY29DEC2624500CE - unable to fetch current price. Please try again later or use LIMIT order with a specific price.","mode":"analyze","status":"error"}`,
		asked: ModeSandbox, want: OutcomeNotSent, mode: ModeSandbox,
	},
	{
		name: "sandbox: refused with the id of the rejected order", status: 400, body: `{"message":"Cannot sell","mode":"analyze","orderid":"26122400000002","status":"error"}`,
		asked: ModeSandbox, want: OutcomeNotSent, mode: ModeSandbox,
	},
	{
		name: "sandbox: busy", status: 409, body: `{"message":"Another order for NIFTY29DEC2624500CE is still being processed. Try again in a moment.","mode":"analyze","status":"error"}`,
		asked: ModeSandbox, want: OutcomeNotSent, mode: ModeSandbox,
	},
	{
		name: "sandbox: order to cancel not found", status: 404, body: `{"message":"Order 26122400000009 not found","mode":"analyze","status":"error"}`,
		asked: ModeSandbox, want: OutcomeNotSent, mode: ModeSandbox,
	},
	{
		name: "meant for live, refused by the sandbox", status: 400, body: `{"message":"Quantity must be in multiples of lot size 65","mode":"analyze","status":"error"}`,
		asked: ModeLive, want: OutcomeNotSent, mode: ModeSandbox,
	},

	// Everything else is unknown.
	{
		name: "sandbox: internal error", status: 500, body: `{"message":"Error placing order: database is locked","mode":"analyze","status":"error"}`,
		asked: ModeSandbox, want: OutcomeUnknown, mode: ModeSandbox,
	},
	{
		name: "a broker's 400", status: 400, body: `{"message":"Insufficient funds. Required margin is 1200.00","status":"error"}`,
		asked: ModeLive, want: OutcomeUnknown,
	},
	{
		name: "a broker's 400 that looks like validation", status: 400, body: `{"message":"{'errors': ['Invalid quantity']}","status":"error"}`,
		asked: ModeLive, want: OutcomeUnknown,
	},
	{
		name: "a broker's 400 when meant for the sandbox", status: 400, body: `{"message":"Order timed out","status":"error"}`,
		asked: ModeSandbox, want: OutcomeUnknown,
	},
	{
		name: "a broker's 400 with a reason when meant for the sandbox", status: 400, body: `{"message":"Insufficient funds","status":"error"}`,
		asked: ModeSandbox, want: OutcomeUnknown,
	},
	{
		name: "a broker's 401", status: 401, body: `{"message":"Session expired","status":"error"}`,
		asked: ModeLive, want: OutcomeUnknown,
	},
	{
		name: "a broker's 403", status: 403, body: `{"message":"Forbidden","status":"error"}`,
		asked: ModeLive, want: OutcomeUnknown,
	},
	{
		name: "a broker's 429", status: 429, body: `{"message":"Too many requests","status":"error"}`,
		asked: ModeLive, want: OutcomeUnknown,
	},
	{
		name: "a refusal text under another status", status: 500, body: `{"message":"Invalid openalgo apikey","status":"error"}`,
		asked: ModeLive, want: OutcomeUnknown,
	},
	{
		name: "internal error", status: 500, body: `{"message":"Failed to place order due to internal error","status":"error"}`,
		asked: ModeLive, want: OutcomeUnknown,
	},
	{
		name: "queueing failed", status: 500, body: `{"message":"Failed to queue order","status":"error"}`,
		asked: ModeLive, want: OutcomeUnknown,
	},
	{
		name: "the broker did not answer", status: 502, body: `{"message":"The connection to the broker dropped after the order was sent, so it may have been placed. Check the order book before placing it again.","status":"error"}`,
		asked: ModeLive, want: OutcomeUnknown,
	},
	{
		name: "a broker's 503", status: 503, body: `{"message":"Service unavailable","status":"error"}`,
		asked: ModeLive, want: OutcomeUnknown,
	},
	{
		name: "gateway timeout", status: 504, body: "<html><body>504 Gateway Time-out</body></html>",
		asked: ModeLive, want: OutcomeUnknown,
	},
	{
		name: "gateway error page", status: 502, body: "<html><body>502 Bad Gateway</body></html>",
		asked: ModeLive, want: OutcomeUnknown,
	},
	{
		name: "refused by a proxy", status: 403, body: "<html><body>403 Forbidden</body></html>",
		asked: ModeSandbox, want: OutcomeUnknown,
	},
	{
		name: "not JSON", status: 200, body: "<!doctype html><title>OpenAlgo</title>",
		asked: ModeLive, want: OutcomeUnknown,
	},
	{
		name: "empty", status: 200, body: "",
		asked: ModeLive, want: OutcomeUnknown,
	},
	{
		name: "a list", status: 200, body: `["success"]`,
		asked: ModeLive, want: OutcomeUnknown,
	},
	{
		name: "no status field", status: 200, body: `{"orderid":"26122400001234"}`,
		asked: ModeLive, want: OutcomeUnknown,
	},
	{
		name: "an error inside a 200", status: 200, body: `{"message":"Order rejected","status":"error"}`,
		asked: ModeLive, want: OutcomeUnknown,
	},
	{
		name: "success under an error status", status: 500, body: `{"orderid":"26122400001234","status":"success"}`,
		asked: ModeLive, want: OutcomeUnknown,
	},
}

func TestOutcomes(t *testing.T) {
	const book = `{"data":[{"symbol":"NIFTY29DEC2624500CE","exchange":"NFO","product":"NRML","quantity":65,"average_price":100.5}],"status":"success"%s}`
	for _, tt := range replies {
		closing, canceling := tt.close, tt.cancel
		if closing == OutcomeUnknown {
			closing = tt.want
		}
		if canceling == OutcomeUnknown && tt.want != OutcomeQueued {
			canceling = tt.want
		}
		bookMode := ""
		if tt.asked == ModeSandbox {
			bookMode = `,"mode":"analyze"`
		}
		calls := []struct {
			name, path string
			want       Outcome
			send       func(ctx context.Context, c *Client) OrderResult
		}{
			{"entry", "/placeorder", tt.want, func(ctx context.Context, c *Client) OrderResult {
				order := entryOrder
				order.Mode = tt.asked
				return c.PlaceMarket(ctx, order)
			}},
			{"limit entry", "/placeorder", tt.want, func(ctx context.Context, c *Client) OrderResult {
				order := limitEntry
				order.Mode = tt.asked
				return c.PlaceLimit(ctx, order)
			}},
			{"stop order", "/placeorder", tt.want, func(ctx context.Context, c *Client) OrderResult {
				order := stopOrder
				order.Mode = tt.asked
				return c.PlaceStop(ctx, order)
			}},
			{"full close", "/placesmartorder", closing, func(ctx context.Context, c *Client) OrderResult {
				order := fullClose
				order.Mode = tt.asked
				return c.CloseFull(ctx, order)
			}},
			{"cancel", "/cancelorder", canceling, func(ctx context.Context, c *Client) OrderResult {
				order := cancel
				order.Mode = tt.asked
				return c.Cancel(ctx, order)
			}},
		}
		for _, call := range calls {
			t.Run(tt.name+"/"+call.name, func(t *testing.T) {
				c, server := newStub(t, map[string]http.HandlerFunc{
					call.path:       says(tt.status, tt.body),
					"/positionbook": says(200, strings.Replace(book, "%s", bookMode, 1)),
				})
				got := call.send(t.Context(), c)
				if got.Outcome != call.want {
					t.Fatalf("got %q, want %q (%s)", got.Outcome, call.want, got.Message)
				}
				wantID, wantPending := "", ""
				switch got.Outcome {
				case OutcomeAccepted, OutcomeWrongMode:
					wantID = tt.orderID
				case OutcomeQueued:
					wantPending = tt.pendingID
				}
				if got.OrderID != wantID || got.PendingID != wantPending {
					t.Errorf("got id %q and pending %q, want %q and %q", got.OrderID, got.PendingID, wantID, wantPending)
				}
				if got.Mode != tt.mode {
					t.Errorf("got mode %q, want %q", got.Mode, tt.mode)
				}
				if got.Message == "" && got.Outcome != OutcomeAccepted {
					t.Error("there is no message for the trader")
				}
				if got.SentAt.IsZero() || got.EndedAt.Before(got.SentAt) {
					t.Errorf("bad times: %v to %v", got.SentAt, got.EndedAt)
				}
				orders := 0
				for _, path := range server.paths() {
					if path != "/positionbook" {
						orders++
					}
				}
				if orders != 1 {
					t.Errorf("%d order requests were sent", orders)
				}
			})
		}
	}
}

// A refused close is only "nothing to close" when the position's own row then
// shows quantity 0 in the same mode.
func TestCloseFullReadsThePositionAfterAnError(t *testing.T) {
	const (
		noPosition = `{"message":"No OpenPosition Found. Not placing Exit order.","status":"error"}`
		row        = `{"data":[{"symbol":"NIFTY29DEC2624500CE","exchange":"NFO","product":"NRML","quantity":0,"average_price":0}],"status":"success"}`
	)
	tests := []struct {
		name  string
		reply http.HandlerFunc
		book  http.HandlerFunc // nil when the position must not be read
		want  Outcome
	}{
		{"flat", says(500, noPosition), says(200, row), OutcomeNothingToClose},
		{"flat after a broker's 400", says(400, `{"message":"no position","status":"error"}`), says(200, row), OutcomeNothingToClose},
		{"flat, with the quantity as text", says(500, noPosition), says(200, strings.Replace(row, ":0,", `:"0",`, 1)), OutcomeNothingToClose},
		{"still open", says(500, noPosition), says(200, strings.Replace(row, `:0,`, `:65,`, 1)), OutcomeUnknown},
		{"no row", says(500, noPosition), says(200, `{"data":[],"status":"success"}`), OutcomeUnknown},
		{"row of another product", says(500, noPosition), says(200, strings.Replace(row, "NRML", "MIS", 1)), OutcomeUnknown},
		{"quantity missing", says(500, noPosition), says(200, strings.Replace(row, `"quantity":0,`, "", 1)), OutcomeUnknown},
		{"read from the other mode", says(500, noPosition), says(200, strings.Replace(row, `"status"`, `"mode":"analyze","status"`, 1)), OutcomeUnknown},
		{"read failed", says(500, noPosition), says(500, `{"message":"no session","status":"error"}`), OutcomeUnknown},
		{"read without a reply", says(500, noPosition), dropsConnection, OutcomeUnknown},

		// The close may be on its way to the broker. That the position is flat does
		// not make it go away.
		{"the broker did not answer", says(502, `{"message":"The connection to the broker dropped after the order was sent, so it may have been placed. Check the order book before placing it again.","status":"error"}`), nil, OutcomeUnknown},
		{"gateway timeout", says(504, "<html>"), nil, OutcomeUnknown},
		{"unavailable", says(503, `{"message":"try later","status":"error"}`), nil, OutcomeUnknown},
		{"internal error page", says(302, "<html>"), nil, OutcomeUnknown},
		{"no reply", dropsConnection, nil, OutcomeUnknown},
		// Certainly not sent, so there is nothing to find out.
		{"rate limited", says(429, `{"message":"Rate limit exceeded. Please slow down your requests.","retry_after":60,"status":"error"}`), nil, OutcomeNotSent},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handlers := map[string]http.HandlerFunc{"/placesmartorder": tt.reply}
			if tt.book != nil {
				handlers["/positionbook"] = tt.book
			}
			c, server := newStub(t, handlers)
			got := c.CloseFull(t.Context(), fullClose)
			if got.Outcome != tt.want {
				t.Errorf("got %q, want %q", got.Outcome, tt.want)
			}
			if reads := len(server.paths()) - 1; tt.book != nil && reads != 1 {
				t.Errorf("read the position %d times, want once", reads)
			}
		})
	}
}

// The time of the position read is not part of the order.
func TestCloseFullTimesOnlyTheOrder(t *testing.T) {
	asked := make(chan time.Time, 1)
	c, _ := newStub(t, map[string]http.HandlerFunc{
		"/placesmartorder": says(500, `{"message":"No OpenPosition Found. Not placing Exit order.","status":"error"}`),
		"/positionbook": func(w http.ResponseWriter, r *http.Request) {
			asked <- time.Now()
			time.Sleep(100 * time.Millisecond)
			says(200, `{"data":[],"status":"success"}`)(w, r)
		},
	})
	got := c.CloseFull(t.Context(), fullClose)
	if len(asked) != 1 {
		t.Fatal("the position was not read")
	}
	if late := got.EndedAt.Sub(<-asked); late > 0 {
		t.Errorf("the order is said to have ended %v after the position was asked for", late)
	}
}

func TestOrderBodies(t *testing.T) {
	stopLimit := stopOrder
	stopLimit.Limit = dec("85.95")
	smallLimit := LimitOrder{Ref: perpetual, Product: market.ProductNRML, Side: Sell, Quantity: dec("0.00000001"), Limit: dec("0.0000000121"), Mode: ModeLive}
	fraction := MarketOrder{Ref: perpetual, Product: market.ProductNRML, Side: Sell, Quantity: dec("0.00000001"), Mode: ModeLive}
	tests := []struct {
		name string
		send func(c *Client) OrderResult
		path string
		body string
	}{
		{
			"entry", func(c *Client) OrderResult { return c.PlaceMarket(t.Context(), entryOrder) }, "/placeorder",
			`{"action":"BUY","exchange":"NFO","pricetype":"MARKET","product":"NRML","quantity":65,"symbol":"NIFTY29DEC2624500CE"}`,
		},
		{
			"fraction of a coin", func(c *Client) OrderResult { return c.PlaceMarket(t.Context(), fraction) }, "/placeorder",
			`{"action":"SELL","exchange":"CRYPTO","pricetype":"MARKET","product":"NRML","quantity":0.00000001,"symbol":"BTCUSDFUT"}`,
		},
		{
			"limit entry", func(c *Client) OrderResult { return c.PlaceLimit(t.Context(), limitEntry) }, "/placeorder",
			`{"action":"BUY","exchange":"NFO","price":114.6,"pricetype":"LIMIT","product":"NRML","quantity":130,"symbol":"NIFTY29DEC2624500CE"}`,
		},
		{
			"limit entry with many decimals", func(c *Client) OrderResult { return c.PlaceLimit(t.Context(), smallLimit) }, "/placeorder",
			`{"action":"SELL","exchange":"CRYPTO","price":0.0000000121,"pricetype":"LIMIT","product":"NRML","quantity":0.00000001,"symbol":"BTCUSDFUT"}`,
		},
		{
			"full close", func(c *Client) OrderResult { return c.CloseFull(t.Context(), fullClose) }, "/placesmartorder",
			`{"action":"SELL","exchange":"NFO","position_size":0,"pricetype":"MARKET","product":"NRML","quantity":0,"symbol":"NIFTY29DEC2624500CE"}`,
		},
		{
			"stop market", func(c *Client) OrderResult { return c.PlaceStop(t.Context(), stopOrder) }, "/placeorder",
			`{"action":"SELL","exchange":"NFO","pricetype":"SL-M","product":"NRML","quantity":65,"symbol":"NIFTY29DEC2624500CE","trigger_price":90.5}`,
		},
		{
			"stop limit", func(c *Client) OrderResult { return c.PlaceStop(t.Context(), stopLimit) }, "/placeorder",
			`{"action":"SELL","exchange":"NFO","price":85.95,"pricetype":"SL","product":"NRML","quantity":65,"symbol":"NIFTY29DEC2624500CE","trigger_price":90.5}`,
		},
		{
			"cancel", func(c *Client) OrderResult { return c.Cancel(t.Context(), cancel) }, "/cancelorder",
			`{"orderid":"26122400001234"}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, server := newStub(t, map[string]http.HandlerFunc{tt.path: says(200, `{"orderid":"1","status":"success"}`)})
			if got := tt.send(c); got.Outcome != OutcomeAccepted {
				t.Fatalf("got %q: %s", got.Outcome, got.Message)
			}
			body := maps.Clone(server.requests[0].body)
			if body["apikey"] != testKey || body["strategy"] != "scalp" {
				t.Errorf("the key or the strategy name is wrong: %v", body["strategy"])
			}
			delete(body, "apikey")
			delete(body, "strategy")
			sent, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			if string(sent) != tt.body {
				t.Errorf("sent %s\nwant %s", sent, tt.body)
			}
		})
	}
}

// An order that is not complete is refused here. The server would fill in its
// own defaults, such as another product.
func TestIncompleteOrdersAreNotSent(t *testing.T) {
	change := func(edit func(*MarketOrder)) func(c *Client) OrderResult {
		return func(c *Client) OrderResult {
			order := entryOrder
			edit(&order)
			return c.PlaceMarket(t.Context(), order)
		}
	}
	tests := map[string]func(c *Client) OrderResult{
		"no symbol":         change(func(o *MarketOrder) { o.Symbol = "" }),
		"no exchange":       change(func(o *MarketOrder) { o.Exchange = "" }),
		"no product":        change(func(o *MarketOrder) { o.Product = "" }),
		"unknown product":   change(func(o *MarketOrder) { o.Product = "BO" }),
		"no side":           change(func(o *MarketOrder) { o.Side = "" }),
		"unknown side":      change(func(o *MarketOrder) { o.Side = "HOLD" }),
		"no quantity":       change(func(o *MarketOrder) { o.Quantity = dec("0") }),
		"negative quantity": change(func(o *MarketOrder) { o.Quantity = dec("-65") }),
		"no mode":           change(func(o *MarketOrder) { o.Mode = ModeUnknown }),
		"close without a product": func(c *Client) OrderResult {
			return c.CloseFull(t.Context(), FullClose{Ref: nifty, Side: Sell, Mode: ModeLive})
		},
		"close without a mode": func(c *Client) OrderResult {
			return c.CloseFull(t.Context(), FullClose{Ref: nifty, Product: market.ProductNRML, Side: Sell})
		},
		"limit entry without a limit": func(c *Client) OrderResult {
			order := limitEntry
			order.Limit = dec("0")
			return c.PlaceLimit(t.Context(), order)
		},
		"limit entry below zero": func(c *Client) OrderResult {
			order := limitEntry
			order.Limit = dec("-114.60")
			return c.PlaceLimit(t.Context(), order)
		},
		"limit entry without a quantity": func(c *Client) OrderResult {
			order := limitEntry
			order.Quantity = dec("0")
			return c.PlaceLimit(t.Context(), order)
		},
		"limit entry without a mode": func(c *Client) OrderResult {
			order := limitEntry
			order.Mode = ModeUnknown
			return c.PlaceLimit(t.Context(), order)
		},
		"stop without a trigger": func(c *Client) OrderResult {
			order := stopOrder
			order.Trigger = dec("0")
			return c.PlaceStop(t.Context(), order)
		},
		"stop with a negative limit": func(c *Client) OrderResult {
			order := stopOrder
			order.Limit = dec("-1")
			return c.PlaceStop(t.Context(), order)
		},
		"cancel without an id": func(c *Client) OrderResult {
			return c.Cancel(t.Context(), CancelOrder{Mode: ModeLive})
		},
		"cancel without a mode": func(c *Client) OrderResult {
			return c.Cancel(t.Context(), CancelOrder{OrderID: "1"})
		},
	}
	for name, send := range tests {
		t.Run(name, func(t *testing.T) {
			c, server := newStub(t, nil)
			got := send(c)
			if got.Outcome != OutcomeNotSent || got.Message == "" || got.SentAt.IsZero() || got.EndedAt.IsZero() {
				t.Errorf("got %+v", got)
			}
			if sent := server.paths(); len(sent) != 0 {
				t.Errorf("sent %v", sent)
			}
		})
	}
}

func TestOrdersWithoutAReply(t *testing.T) {
	sends := map[string]func(ctx context.Context, c *Client) OrderResult{
		"entry":  func(ctx context.Context, c *Client) OrderResult { return c.PlaceMarket(ctx, entryOrder) },
		"limit":  func(ctx context.Context, c *Client) OrderResult { return c.PlaceLimit(ctx, limitEntry) },
		"close":  func(ctx context.Context, c *Client) OrderResult { return c.CloseFull(ctx, fullClose) },
		"stop":   func(ctx context.Context, c *Client) OrderResult { return c.PlaceStop(ctx, stopOrder) },
		"cancel": func(ctx context.Context, c *Client) OrderResult { return c.Cancel(ctx, cancel) },
	}
	for _, name := range slices.Sorted(maps.Keys(sends)) {
		send := sends[name]
		t.Run(name, func(t *testing.T) {
			all := func(h http.HandlerFunc) map[string]http.HandlerFunc {
				return map[string]http.HandlerFunc{"/placeorder": h, "/placesmartorder": h, "/cancelorder": h}
			}

			c, _ := newStub(t, all(dropsConnection))
			if got := send(t.Context(), c); got.Outcome != OutcomeUnknown || got.Message == "" {
				t.Errorf("connection dropped: got %q, %q", got.Outcome, got.Message)
			}

			arrived := make(chan struct{}, 1)
			c, _ = newStub(t, all(func(_ http.ResponseWriter, r *http.Request) {
				arrived <- struct{}{}
				<-r.Context().Done()
			}))
			ctx, stop := context.WithCancel(t.Context())
			go func() {
				<-arrived
				stop()
			}()
			if got := send(ctx, c); got.Outcome != OutcomeUnknown {
				t.Errorf("context ended after sending: got %q", got.Outcome)
			}
			if got := send(ctx, c); got.Outcome != OutcomeNotSent {
				t.Errorf("context ended before sending: got %q", got.Outcome)
			}

			server := httptest.NewServer(http.NotFoundHandler())
			server.Close()
			c = New(Config{BaseURL: server.URL, APIKey: testKey})
			if got := send(t.Context(), c); got.Outcome != OutcomeNotSent || got.EndedAt.Before(got.SentAt) {
				t.Errorf("nothing listens there: got %+v", got)
			}
		})
	}
}

// A reused connection may have been closed by the server in the meantime. An
// order lost that way would have an unknown outcome, so each one gets its own.
func TestEachOrderUsesANewConnection(t *testing.T) {
	var mu sync.Mutex
	addresses := map[string]int{}
	c, _ := newStub(t, map[string]http.HandlerFunc{"/placeorder": func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		addresses[r.RemoteAddr]++
		mu.Unlock()
		says(200, `{"orderid":"1","status":"success"}`)(w, r)
	}})
	for range 3 {
		c.PlaceMarket(t.Context(), entryOrder)
	}
	if len(addresses) != 3 {
		t.Errorf("3 orders used %d connections", len(addresses))
	}
}

func TestTheKeyIsNeverInAResult(t *testing.T) {
	c, _ := newStub(t, map[string]http.HandlerFunc{
		"/placeorder": says(400, `{"message":"bad key `+testKey+`\u001b[2J","status":"error"}`),
		"/quotes":     says(500, `{"message":"bad key `+testKey+`","status":"error"}`),
	})
	got := c.PlaceMarket(t.Context(), entryOrder)
	if strings.Contains(got.Message, testKey) || strings.Contains(got.Message, "\x1b") || !strings.Contains(got.Message, "bad key") {
		t.Errorf("got message %q", got.Message)
	}
	if _, err := c.Quote(t.Context(), nifty); err == nil || strings.Contains(err.Error(), testKey) {
		t.Errorf("got error %v", err)
	}
}
