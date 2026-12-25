package trade

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/marketcalls/openalgo-cli/internal/market"
)

var (
	limitOrder = NewOrder{
		Ref: nifty, Product: market.ProductNRML, Side: Buy, PriceType: PriceLimit, Quantity: dec("130"), Price: dec("101.50"), Mode: ModeLive,
	}
	below = GTTTrigger{Trigger: dec("90.5"), Limit: dec("90")}
	above = GTTTrigger{Trigger: dec("120"), Limit: dec("119.95")}
	pair  = NewGTT{
		Ref: nifty, Kind: GTTPair, Product: market.ProductNRML, Side: Sell, Quantity: dec("65"), PriceType: PriceLimit,
		Below: below, Above: above, Mode: ModeLive,
	}
)

// singleCall is one of the calls that make, change or cancel a single order.
type singleCall struct {
	name, path string
	// id is the field of the reply that holds the number.
	id   string
	send func(ctx context.Context, c *Client, mode Mode) SentResult
	// want picks the outcome from a row of replies.
	want func(row int) Outcome
}

func wantOfOrder(row int) Outcome { return replies[row].want }

// wantOfChange is for the calls that the server never queues.
func wantOfChange(row int) Outcome {
	if replies[row].want == OutcomeQueued {
		return OutcomeUnknown
	}
	return replies[row].want
}

func wantOfClose(row int) Outcome {
	if replies[row].close != OutcomeUnknown {
		return replies[row].close
	}
	return replies[row].want
}

var singleCalls = []singleCall{
	{"place", "/placeorder", "orderid", func(ctx context.Context, c *Client, mode Mode) SentResult {
		order := limitOrder
		order.Mode = mode
		return c.Place(ctx, order)
	}, wantOfOrder},
	{"modify", "/modifyorder", "orderid", func(ctx context.Context, c *Client, mode Mode) SentResult {
		order := limitOrder
		order.Mode = mode
		return c.Modify(ctx, ModifyOrder{ID: "26122400001234", NewOrder: order})
	}, wantOfChange},
	{"close", "/placesmartorder", "orderid", func(ctx context.Context, c *Client, mode Mode) SentResult {
		order := fullClose
		order.Mode = mode
		return c.ClosePosition(ctx, order)
	}, wantOfClose},
	{"place a standing order", "/placegttorder", "trigger_id", func(ctx context.Context, c *Client, mode Mode) SentResult {
		order := pair
		order.Mode = mode
		return c.PlaceGTT(ctx, order)
	}, wantOfOrder},
	{"modify a standing order", "/modifygttorder", "trigger_id", func(ctx context.Context, c *Client, mode Mode) SentResult {
		order := pair
		order.Mode = mode
		return c.ModifyGTT(ctx, "2101", order)
	}, wantOfChange},
	{"cancel a standing order", "/cancelgttorder", "trigger_id", func(ctx context.Context, c *Client, mode Mode) SentResult {
		return c.CancelGTT(ctx, CancelOrder{OrderID: "2101", Mode: mode})
	}, wantOfChange},
}

// gaveAReason names the rows of replies that leave the outcome unknown although
// somebody said why the order was refused.
var gaveAReason = []string{
	"sandbox: internal error",
	"a broker's 400", "a broker's 400 that looks like validation", "a broker's 400 with a reason when meant for the sandbox",
	"a broker's 401", "a broker's 403", "a broker's 429", "a refusal text under another status",
	"an error inside a 200",
}

// Every row of the table of outcomes, for every call that is about one order.
func TestOutcomesOfSingleCalls(t *testing.T) {
	const book = `{"data":[{"symbol":"NIFTY29DEC2624500CE","exchange":"NFO","product":"NRML","quantity":65,"average_price":100.5}],"status":"success"%s}`
	names := map[string]bool{}
	for row, tt := range replies {
		names[tt.name] = true
		bookMode := ""
		if tt.asked == ModeSandbox {
			bookMode = `,"mode":"analyze"`
		}
		for _, call := range singleCalls {
			t.Run(tt.name+"/"+call.name, func(t *testing.T) {
				c, server := newStub(t, map[string]http.HandlerFunc{
					call.path:       says(tt.status, strings.ReplaceAll(tt.body, `"orderid"`, `"`+call.id+`"`)),
					"/positionbook": says(200, strings.Replace(book, "%s", bookMode, 1)),
				})
				got, want := call.send(t.Context(), c, tt.asked), call.want(row)
				if got.Outcome != want {
					t.Fatalf("got %q, want %q (%s)", got.Outcome, want, got.Message)
				}
				wantID, wantPending := "", ""
				switch got.Outcome {
				case OutcomeAccepted, OutcomeWrongMode:
					wantID = tt.orderID
				case OutcomeQueued:
					wantPending = tt.pendingID
				}
				if got.OrderID != wantID || got.PendingID != wantPending || got.Mode != tt.mode {
					t.Errorf("got id %q, pending %q, mode %q; want %q, %q, %q", got.OrderID, got.PendingID, got.Mode, wantID, wantPending, tt.mode)
				}
				if got.Message == "" && got.Outcome != OutcomeAccepted {
					t.Error("there is no message for the trader")
				}
				if want := got.Outcome == OutcomeUnknown && slices.Contains(gaveAReason, tt.name); got.Refused != want {
					t.Errorf("Refused is %t, want %t", got.Refused, want)
				}
				if got.SentAt.IsZero() || got.EndedAt.Before(got.SentAt) {
					t.Errorf("bad times: %v to %v", got.SentAt, got.EndedAt)
				}
				if orders := slices.DeleteFunc(server.paths(), func(path string) bool { return path == "/positionbook" }); len(orders) != 1 {
					t.Errorf("sent %v", orders)
				}
			})
		}
	}
	for _, name := range gaveAReason {
		if !names[name] {
			t.Errorf("no reply is called %q", name)
		}
	}
}

const unansweredText = "The connection to the broker dropped after the order was sent, so it may have been placed. Check the order book before placing it again."

// Refusals of the server that only these calls get, word for word from its source,
// and texts beside them that prove nothing.
func TestRefusalsOfTickets(t *testing.T) {
	const (
		place, modify       = "/placeorder", "/modifyorder"
		gtt, change, cancel = "/placegttorder", "/modifygttorder", "/cancelgttorder"
	)
	tests := []struct {
		path   string
		status int
		text   string
		want   Outcome
		// refused is SentResult.Refused.
		refused bool
	}{
		{modify, 403, "Modify order operation is not allowed in Semi-Auto mode. Please switch to Auto mode to modify orders.", OutcomeNotSent, false},
		{change, 403, "Modify GTT order is not allowed in Semi-Auto mode. Switch to Auto mode.", OutcomeNotSent, false},
		{cancel, 403, "Cancel GTT order is not allowed in Semi-Auto mode. Switch to Auto mode.", OutcomeNotSent, false},
		{gtt, 501, "GTT orders are not supported for broker 'broker1' yet", OutcomeNotSent, false},
		{change, 501, "GTT orders are not supported for broker 'broker1' yet", OutcomeNotSent, false},
		{cancel, 501, "GTT orders are not supported for broker 'broker1' yet", OutcomeNotSent, false},
		{cancel, 400, "trigger_id is missing", OutcomeNotSent, false},
		{cancel, 400, "{'trigger_id': ['Missing data for required field.']}", OutcomeNotSent, false},
		{gtt, 400, "{'trigger_type': [\"Must be 'SINGLE' or 'OCO'.\"]}", OutcomeNotSent, false},
		{gtt, 400, "{'triggerprice_sl': ['Stoploss trigger must be less than target trigger (triggerprice_tg).']}", OutcomeNotSent, false},
		{gtt, 400, "{'triggerprice_tg': ['Required for OCO (target trigger).']}", OutcomeNotSent, false},
		{gtt, 400, "{'stoploss': ['Required for OCO (stoploss leg limit).']}", OutcomeNotSent, false},
		{gtt, 400, "{'target': ['Required for OCO (target leg limit).']}", OutcomeNotSent, false},
		{gtt, 400, "{'product': ['GTT supports only CNC (delivery) or NRML (overnight F&O); MIS is intraday-only.']}", OutcomeNotSent, false},
		{gtt, 429, "OpenAlgo is pacing requests to stay within your broker's rate limit, and this one would have had to wait too long for its turn. Try again in a few seconds.", OutcomeNotSent, false},

		// The same words under another status, or other words under the same status.
		{modify, 400, "Modify order operation is not allowed in Semi-Auto mode. Please switch to Auto mode to modify orders.", OutcomeUnknown, true},
		{modify, 403, "The order cannot be modified. Modify order operation is not allowed in Semi-Auto mode.", OutcomeUnknown, true},
		{gtt, 400, "GTT orders are not supported for broker 'broker1' yet", OutcomeUnknown, true},
		{gtt, 501, "Not implemented", OutcomeUnknown, false},
		{gtt, 400, "{'errors': ['trigger_type is wrong']}", OutcomeUnknown, true},
		{modify, 400, "A required field is missing: 'data'", OutcomeUnknown, true},

		// Failures inside the server say nothing about the broker.
		{place, 502, unansweredText, OutcomeUnknown, false},
		{place, 500, unansweredText, OutcomeUnknown, false},
		{place, 500, "Failed to place order due to internal error", OutcomeUnknown, false},
		{place, 500, "Failed to queue order", OutcomeUnknown, false},
		{modify, 500, "Failed to modify order due to internal error", OutcomeUnknown, false},
		{modify, 400, "Failed to modify order", OutcomeUnknown, false},
		{gtt, 500, "Failed to place GTT due to internal error", OutcomeUnknown, false},
		{gtt, 400, "Failed to place GTT", OutcomeUnknown, false},
		{change, 500, "Failed to modify GTT due to internal error", OutcomeUnknown, false},
		{cancel, 500, "Failed to cancel GTT due to internal error", OutcomeUnknown, false},
		{gtt, 500, "An unexpected error occurred", OutcomeUnknown, false},
		{place, 500, "An unexpected error occurred in the API endpoint", OutcomeUnknown, false},
		{place, 400, "", OutcomeUnknown, false},
		{place, 503, "Service unavailable", OutcomeUnknown, false},
		{place, 400, "Failed to place order: insufficient funds", OutcomeUnknown, true},

		// The connection to the broker broke, or its answer was lost. The order may be there.
		{gtt, 500, "HTTP error: The read operation timed out", OutcomeUnknown, false},
		{gtt, 500, "General error: 'NoneType' object has no attribute 'json'", OutcomeUnknown, false},
		{change, 500, "HTTP error: Server disconnected without sending a response.", OutcomeUnknown, false},
		{modify, 500, "HTTP error 502: <html>bad gateway</html>", OutcomeUnknown, false},
		{cancel, 500, "General error: [Errno 54] Connection reset by peer", OutcomeUnknown, false},
		{place, 500, "Invalid JSON response: Expecting value: line 1 column 1 (char 0)", OutcomeUnknown, false},
		{modify, 400, "Invalid JSON response from server", OutcomeUnknown, false},
		{place, 500, "Invalid JSON in place order response (HTTP 200): <html>", OutcomeUnknown, false},
		{modify, 400, "Request timeout - please try again", OutcomeUnknown, false},
		{modify, 400, "Connection error - please check your internet connection", OutcomeUnknown, false},
		{modify, 500, "Unexpected error", OutcomeUnknown, false},
		{gtt, 400, "The broker did not answer, so the GTT may or may not have been placed. Check the GTT list.", OutcomeUnknown, false},
		{gtt, 400, "The broker's answer could not be read, so the GTT may or may not have been placed.", OutcomeUnknown, false},
		{gtt, 400, "The broker accepted the GTT but did not return its id. Check the GTT list before placing it again.", OutcomeUnknown, false},
		{place, 400, "The broker did not return an order ID. Check the order book before placing it again.", OutcomeUnknown, false},
		{gtt, 400, "GTT quantity exceeds the freeze limit", OutcomeUnknown, true},
	}
	for _, tt := range tests {
		t.Run(tt.path+" "+tt.text, func(t *testing.T) {
			body, err := json.Marshal(map[string]string{"status": "error", "message": tt.text})
			if err != nil {
				t.Fatal(err)
			}
			c, _ := newStub(t, map[string]http.HandlerFunc{tt.path: says(tt.status, string(body))})
			at := slices.IndexFunc(singleCalls, func(call singleCall) bool { return call.path == tt.path })
			got := singleCalls[at].send(t.Context(), c, ModeLive)
			if got.Outcome != tt.want || got.Refused != tt.refused || got.Message == "" {
				t.Errorf("got %q, refused %t, message %q", got.Outcome, got.Refused, got.Message)
			}
		})
	}
}

// A refused close is only "nothing to close" when the position's own row then shows
// quantity 0 in the same mode.
func TestClosePositionReadsThePositionAfterAnError(t *testing.T) {
	const (
		noPosition = `{"message":"No OpenPosition Found. Not placing Exit order.","status":"error"}`
		flat       = `{"data":[{"symbol":"NIFTY29DEC2624500CE","exchange":"NFO","product":"NRML","quantity":0,"average_price":0}],"status":"success"}`
	)
	tests := []struct {
		name  string
		reply http.HandlerFunc
		book  http.HandlerFunc // nil when the position must not be read
		want  Outcome
	}{
		{"flat", says(500, noPosition), says(200, flat), OutcomeNothingToClose},
		{"still open", says(500, noPosition), says(200, strings.Replace(flat, `:0,`, `:65,`, 1)), OutcomeUnknown},
		{"no row", says(500, noPosition), says(200, `{"data":[],"status":"success"}`), OutcomeUnknown},
		{"read from the other mode", says(500, noPosition), says(200, strings.Replace(flat, `"status"`, `"mode":"analyze","status"`, 1)), OutcomeUnknown},
		{"read failed", says(500, noPosition), says(500, `{"message":"no session","status":"error"}`), OutcomeUnknown},
		{"the broker did not answer", says(502, `{"message":"`+unansweredText+`","status":"error"}`), nil, OutcomeUnknown},
		{"gateway timeout", says(504, "<html>"), nil, OutcomeUnknown},
		{"no reply", dropsConnection, nil, OutcomeUnknown},
		{"accepted", says(200, `{"orderid":"1","status":"success"}`), nil, OutcomeAccepted},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handlers := map[string]http.HandlerFunc{"/placesmartorder": tt.reply}
			if tt.book != nil {
				handlers["/positionbook"] = tt.book
			}
			c, server := newStub(t, handlers)
			got := c.ClosePosition(t.Context(), fullClose)
			if got.Outcome != tt.want || got.Refused != (tt.want == OutcomeUnknown && tt.book != nil) {
				t.Errorf("got %q, refused %t", got.Outcome, got.Refused)
			}
			if reads := len(server.paths()) - 1; tt.book != nil && reads != 1 {
				t.Errorf("read the position %d times, want once", reads)
			}
		})
	}
}

func TestTicketBodies(t *testing.T) {
	const accepted = `{"orderid":"1","trigger_id":"1","status":"success"}`
	with := func(change func(*NewOrder)) NewOrder {
		order := limitOrder
		change(&order)
		return order
	}
	market1 := with(func(o *NewOrder) { o.PriceType, o.Price = PriceMarket, dec("0") })
	stop := with(func(o *NewOrder) { o.PriceType, o.Trigger, o.Disclosed = PriceStopLimit, dec("101"), dec("65") })
	stopMarket := with(func(o *NewOrder) { o.PriceType, o.Price, o.Trigger = PriceStopMarket, dec("0"), dec("101") })
	coin := with(func(o *NewOrder) { o.Ref, o.Quantity = perpetual, dec("0.00000001") })
	single := pair
	single.Kind, single.PriceType, single.Below, single.Above = GTTSingle, PriceMarket, GTTTrigger{Trigger: dec("90.5")}, GTTTrigger{}
	rising := pair
	rising.Kind, rising.Below = GTTSingle, GTTTrigger{}

	place := func(order NewOrder) func(c *Client) SentResult {
		return func(c *Client) SentResult { return c.Place(t.Context(), order) }
	}
	modify := func(order NewOrder) func(c *Client) SentResult {
		return func(c *Client) SentResult {
			return c.Modify(t.Context(), ModifyOrder{ID: "26122400001234", NewOrder: order})
		}
	}
	leave := func(order NewGTT) func(c *Client) SentResult {
		return func(c *Client) SentResult { return c.PlaceGTT(t.Context(), order) }
	}
	tests := []struct {
		name string
		send func(c *Client) SentResult
		path string
		body string
	}{
		{
			"limit", place(limitOrder), "/placeorder",
			`{"action":"BUY","exchange":"NFO","price":101.5,"pricetype":"LIMIT","product":"NRML","quantity":130,"symbol":"NIFTY29DEC2624500CE"}`,
		},
		{
			"market", place(market1), "/placeorder",
			`{"action":"BUY","exchange":"NFO","pricetype":"MARKET","product":"NRML","quantity":130,"symbol":"NIFTY29DEC2624500CE"}`,
		},
		{
			"stop with a limit, partly shown", place(stop), "/placeorder",
			`{"action":"BUY","disclosed_quantity":65,"exchange":"NFO","price":101.5,"pricetype":"SL","product":"NRML","quantity":130,"symbol":"NIFTY29DEC2624500CE","trigger_price":101}`,
		},
		{
			"stop at the market", place(stopMarket), "/placeorder",
			`{"action":"BUY","exchange":"NFO","pricetype":"SL-M","product":"NRML","quantity":130,"symbol":"NIFTY29DEC2624500CE","trigger_price":101}`,
		},
		{
			"fraction of a coin", place(coin), "/placeorder",
			`{"action":"BUY","exchange":"CRYPTO","price":101.5,"pricetype":"LIMIT","product":"NRML","quantity":0.00000001,"symbol":"BTCUSDFUT"}`,
		},
		// The server needs every field of a change, also those that are zero.
		{
			"change to a limit", modify(limitOrder), "/modifyorder",
			`{"action":"BUY","disclosed_quantity":0,"exchange":"NFO","orderid":"26122400001234","price":101.5,"pricetype":"LIMIT","product":"NRML","quantity":130,"symbol":"NIFTY29DEC2624500CE","trigger_price":0}`,
		},
		{
			"change of a stop", modify(stop), "/modifyorder",
			`{"action":"BUY","disclosed_quantity":65,"exchange":"NFO","orderid":"26122400001234","price":101.5,"pricetype":"SL","product":"NRML","quantity":130,"symbol":"NIFTY29DEC2624500CE","trigger_price":101}`,
		},
		{
			"full close", func(c *Client) SentResult { return c.ClosePosition(t.Context(), fullClose) }, "/placesmartorder",
			`{"action":"SELL","exchange":"NFO","position_size":0,"pricetype":"MARKET","product":"NRML","quantity":0,"symbol":"NIFTY29DEC2624500CE"}`,
		},
		// A pair has no price of its own: the server asks for 0 there.
		{
			"pair", leave(pair), "/placegttorder",
			`{"action":"SELL","exchange":"NFO","price":0,"pricetype":"LIMIT","product":"NRML","quantity":65,"stoploss":90,"symbol":"NIFTY29DEC2624500CE","target":119.95,"trigger_type":"OCO","triggerprice_sl":90.5,"triggerprice_tg":120}`,
		},
		{
			"single below, at the market", leave(single), "/placegttorder",
			`{"action":"SELL","exchange":"NFO","price":0,"pricetype":"MARKET","product":"NRML","quantity":65,"symbol":"NIFTY29DEC2624500CE","trigger_type":"SINGLE","triggerprice_sl":90.5,"triggerprice_tg":0}`,
		},
		{
			"single above, with a limit", leave(rising), "/placegttorder",
			`{"action":"SELL","exchange":"NFO","price":119.95,"pricetype":"LIMIT","product":"NRML","quantity":65,"symbol":"NIFTY29DEC2624500CE","trigger_type":"SINGLE","triggerprice_sl":0,"triggerprice_tg":120}`,
		},
		{
			"change of a standing order", func(c *Client) SentResult { return c.ModifyGTT(t.Context(), "2101", rising) }, "/modifygttorder",
			`{"action":"SELL","exchange":"NFO","price":119.95,"pricetype":"LIMIT","product":"NRML","quantity":65,"symbol":"NIFTY29DEC2624500CE","trigger_id":"2101","trigger_type":"SINGLE","triggerprice_sl":0,"triggerprice_tg":120}`,
		},
		{
			"cancel of a standing order", func(c *Client) SentResult {
				return c.CancelGTT(t.Context(), CancelOrder{OrderID: "2101", Mode: ModeLive})
			}, "/cancelgttorder",
			`{"trigger_id":"2101"}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, server := newStub(t, map[string]http.HandlerFunc{tt.path: says(200, accepted)})
			if got := tt.send(c); got.Outcome != OutcomeAccepted {
				t.Fatalf("got %q: %s", got.Outcome, got.Message)
			}
			if sent := bodyWithoutKey(t, server, 0); sent != tt.body {
				t.Errorf("sent %s\nwant %s", sent, tt.body)
			}
		})
	}
}

// bodyWithoutKey returns what one order request held, sorted by name. It checks the
// key and the name of the strategy and leaves them out.
func bodyWithoutKey(t *testing.T, server *stub, n int) string {
	t.Helper()
	body := maps.Clone(server.requests[n].body)
	if body["apikey"] != testKey || body["strategy"] != "scalp" {
		t.Errorf("the key or the strategy name is wrong: %v", body["strategy"])
	}
	delete(body, "apikey")
	delete(body, "strategy")
	sent, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return string(sent)
}

// The server fills in what is missing, such as another product. So nothing that is
// not complete may leave, and nothing that says two things.
func TestIncompleteTicketsAreNotSent(t *testing.T) {
	order := func(change func(*NewOrder)) func(c *Client) OrderResult {
		return func(c *Client) OrderResult {
			o := limitOrder
			change(&o)
			return c.Place(t.Context(), o).OrderResult
		}
	}
	gtt := func(change func(*NewGTT)) func(c *Client) OrderResult {
		return func(c *Client) OrderResult {
			o := pair
			change(&o)
			return c.PlaceGTT(t.Context(), o).OrderResult
		}
	}
	basket := func(change func(*Basket)) func(c *Client) OrderResult {
		return func(c *Client) OrderResult {
			b := Basket{Legs: []NewOrder{limitOrder, putOrder}, Mode: ModeLive}
			change(&b)
			return c.PlaceBasket(t.Context(), b).OrderResult
		}
	}
	split := func(change func(*Split)) func(c *Client) OrderResult {
		return func(c *Client) OrderResult {
			s := Split{NewOrder: limitOrder, Piece: dec("65")}
			change(&s)
			return c.PlaceSplit(t.Context(), s).OrderResult
		}
	}
	tests := map[string]func(c *Client) OrderResult{
		"no contract":                 order(func(o *NewOrder) { o.Symbol = "" }),
		"no product":                  order(func(o *NewOrder) { o.Product = "" }),
		"no side":                     order(func(o *NewOrder) { o.Side = "" }),
		"no mode":                     order(func(o *NewOrder) { o.Mode = ModeUnknown }),
		"no quantity":                 order(func(o *NewOrder) { o.Quantity = dec("0") }),
		"no price type":               order(func(o *NewOrder) { o.PriceType = "" }),
		"limit without a price":       order(func(o *NewOrder) { o.Price = dec("0") }),
		"limit with a trigger":        order(func(o *NewOrder) { o.Trigger = dec("1") }),
		"market with a price":         order(func(o *NewOrder) { o.PriceType = PriceMarket }),
		"stop without a trigger":      order(func(o *NewOrder) { o.PriceType = PriceStopLimit }),
		"stop market with a price":    order(func(o *NewOrder) { o.PriceType, o.Trigger = PriceStopMarket, dec("1") }),
		"negative disclosed quantity": order(func(o *NewOrder) { o.Disclosed = dec("-1") }),
		"disclosed more than ordered": order(func(o *NewOrder) { o.Disclosed = dec("131") }),
		"half a lot disclosed":        order(func(o *NewOrder) { o.Disclosed = dec("0.5") }),
		"change without an id": func(c *Client) OrderResult {
			return c.Modify(t.Context(), ModifyOrder{NewOrder: limitOrder}).OrderResult
		},
		"close without a mode": func(c *Client) OrderResult {
			return c.ClosePosition(t.Context(), FullClose{Ref: nifty, Product: market.ProductNRML, Side: Sell}).OrderResult
		},

		"standing order without a kind":           gtt(func(o *NewGTT) { o.Kind = "" }),
		"standing order without a quantity":       gtt(func(o *NewGTT) { o.Quantity = dec("0") }),
		"standing order for the day":              gtt(func(o *NewGTT) { o.Product = market.ProductMIS }),
		"standing order without a mode":           gtt(func(o *NewGTT) { o.Mode = ModeUnknown }),
		"pair with one trigger":                   gtt(func(o *NewGTT) { o.Below = GTTTrigger{} }),
		"pair the wrong way round":                gtt(func(o *NewGTT) { o.Below, o.Above = o.Above, o.Below }),
		"pair at the market":                      gtt(func(o *NewGTT) { o.PriceType = PriceMarket }),
		"pair without a limit":                    gtt(func(o *NewGTT) { o.Above.Limit = dec("0") }),
		"single with two triggers":                gtt(func(o *NewGTT) { o.Kind = GTTSingle }),
		"single with no trigger":                  gtt(func(o *NewGTT) { o.Kind, o.Below, o.Above = GTTSingle, GTTTrigger{}, GTTTrigger{} }),
		"single without a limit":                  gtt(func(o *NewGTT) { o.Kind, o.Above, o.Below.Limit = GTTSingle, GTTTrigger{}, dec("0") }),
		"single at the market, with a limit":      gtt(func(o *NewGTT) { o.Kind, o.Above, o.PriceType = GTTSingle, GTTTrigger{}, PriceMarket }),
		"standing order with a stop price type":   gtt(func(o *NewGTT) { o.PriceType = PriceStopLimit }),
		"change of a standing order without a id": func(c *Client) OrderResult { return c.ModifyGTT(t.Context(), "", pair).OrderResult },
		"cancel of a standing order without a id": func(c *Client) OrderResult { return c.CancelGTT(t.Context(), CancelOrder{Mode: ModeLive}).OrderResult },
		"cancel of a standing order without a mode": func(c *Client) OrderResult {
			return c.CancelGTT(t.Context(), CancelOrder{OrderID: "1"}).OrderResult
		},

		"empty basket":                 basket(func(b *Basket) { b.Legs = nil }),
		"basket that is too long":      basket(func(b *Basket) { b.Legs = make([]NewOrder, MaxBasketLegs+1) }),
		"basket with one bad leg":      basket(func(b *Basket) { b.Legs[1].Product = "" }),
		"basket with a contract twice": basket(func(b *Basket) { b.Legs[1] = b.Legs[0] }),
		"basket with a symbol twice":   basket(func(b *Basket) { b.Legs[1].Symbol, b.Legs[1].Exchange = b.Legs[0].Symbol, "BFO" }),
		"basket without a mode":        basket(func(b *Basket) { b.Mode = ModeUnknown }),
		"basket for two modes":         basket(func(b *Basket) { b.Legs[1].Mode = ModeSandbox }),

		"split without a piece":        split(func(s *Split) { s.Piece = dec("0") }),
		"split into fractions":         split(func(s *Split) { s.Piece = dec("0.5") }),
		"split of a fraction":          split(func(s *Split) { s.Quantity = dec("130.5") }),
		"split into too many":          split(func(s *Split) { s.Quantity = dec("1365") }),
		"split that hides a part":      split(func(s *Split) { s.Disclosed = dec("65") }),
		"split of an incomplete order": split(func(s *Split) { s.Price = dec("0") }),

		"start without a strategy": func(c *Client) OrderResult { return c.StartStrategy(t.Context(), 0, RunSandbox).OrderResult },
		"start without a mode":     func(c *Client) OrderResult { return c.StartStrategy(t.Context(), 7, "").OrderResult },
		"stop without a strategy":  func(c *Client) OrderResult { return c.StopStrategy(t.Context(), 0).OrderResult },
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

// allCalls sends one of everything, for the tests of what happens without a reply.
var allCalls = func() map[string]func(ctx context.Context, c *Client) OrderResult {
	calls := map[string]func(ctx context.Context, c *Client) OrderResult{
		"/basketorder": func(ctx context.Context, c *Client) OrderResult {
			return c.PlaceBasket(ctx, Basket{Legs: []NewOrder{limitOrder, putOrder}, Mode: ModeLive}).OrderResult
		},
		"/splitorder": func(ctx context.Context, c *Client) OrderResult {
			return c.PlaceSplit(ctx, Split{NewOrder: limitOrder, Piece: dec("65")}).OrderResult
		},
		"/strategy/start": func(ctx context.Context, c *Client) OrderResult {
			return c.StartStrategy(ctx, 7, RunSandbox).OrderResult
		},
		"/strategy/stop": func(ctx context.Context, c *Client) OrderResult { return c.StopStrategy(ctx, 7).OrderResult },
	}
	for _, call := range singleCalls {
		calls[call.path] = func(ctx context.Context, c *Client) OrderResult { return call.send(ctx, c, ModeLive).OrderResult }
	}
	return calls
}()

func TestTicketsWithoutAReply(t *testing.T) {
	for _, path := range slices.Sorted(maps.Keys(allCalls)) {
		send := allCalls[path]
		t.Run(path, func(t *testing.T) {
			c, server := newStub(t, map[string]http.HandlerFunc{path: dropsConnection})
			if got := send(t.Context(), c); got.Outcome != OutcomeUnknown || got.Message == "" || got.EndedAt.Before(got.SentAt) {
				t.Errorf("connection dropped: got %+v", got)
			}
			if sent := server.paths(); len(sent) != 1 {
				t.Errorf("sent %v", sent)
			}

			arrived := make(chan struct{}, 1)
			c, _ = newStub(t, map[string]http.HandlerFunc{path: func(_ http.ResponseWriter, r *http.Request) {
				arrived <- struct{}{}
				<-r.Context().Done()
			}})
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
		})
	}
}

func TestTheKeyIsNeverInATicketResult(t *testing.T) {
	c, _ := newStub(t, map[string]http.HandlerFunc{
		"/basketorder": says(200, `{"status":"success","results":[{"symbol":"NIFTY29DEC2624500CE","status":"error","message":"bad key `+testKey+`\u001b[2J"}]}`),
		"/margin":      says(500, `{"message":"bad key `+testKey+`","status":"error"}`),
	})
	got := c.PlaceBasket(t.Context(), Basket{Legs: []NewOrder{limitOrder}, Mode: ModeLive})
	if len(got.Legs) != 1 || strings.Contains(got.Legs[0].Message, testKey) || strings.Contains(got.Legs[0].Message, "\x1b") || !strings.Contains(got.Legs[0].Message, "bad key") {
		t.Errorf("got legs %+v", got.Legs)
	}
	if _, err := c.Margin(t.Context(), []NewOrder{limitOrder}); err == nil || strings.Contains(err.Error(), testKey) {
		t.Errorf("got error %v", err)
	}
}
