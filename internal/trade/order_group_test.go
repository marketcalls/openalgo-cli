package trade

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/marketcalls/openalgo-cli/internal/market"
)

var (
	put      = market.Ref{Exchange: "NFO", Symbol: "NIFTY29DEC2624500PE"}
	putOrder = NewOrder{Ref: put, Product: market.ProductNRML, Side: Sell, PriceType: PriceMarket, Quantity: dec("65"), Mode: ModeLive}
)

func sendBasket(t *testing.T, c *Client, mode Mode) GroupResult {
	legs := []NewOrder{limitOrder, putOrder}
	for i := range legs {
		legs[i].Mode = mode
	}
	return c.PlaceBasket(t.Context(), Basket{Legs: legs, Mode: mode})
}

// sendSplit asks for 130 in pieces of 60, which are 60, 60 and 10.
func sendSplit(t *testing.T, c *Client, mode Mode) GroupResult {
	order := limitOrder
	order.Mode = mode
	return c.PlaceSplit(t.Context(), Split{NewOrder: order, Piece: dec("60")})
}

// Every row of the table of outcomes. None of these replies has a list of answers,
// so a success is as uncertain as a reply that cannot be read.
func TestOutcomesOfGroups(t *testing.T) {
	for _, tt := range replies {
		want := tt.want
		if want == OutcomeAccepted || want == OutcomeWrongMode {
			want = OutcomeUnknown
		}
		for path, send := range map[string]func(*testing.T, *Client, Mode) GroupResult{"/basketorder": sendBasket, "/splitorder": sendSplit} {
			t.Run(tt.name+path, func(t *testing.T) {
				c, server := newStub(t, map[string]http.HandlerFunc{path: says(tt.status, tt.body)})
				got := send(t, c, tt.asked)
				if got.Outcome != want || got.OrderID != "" || got.Mode != tt.mode {
					t.Fatalf("got %q with id %q in mode %q, want %q (%s)", got.Outcome, got.OrderID, got.Mode, want, got.Message)
				}
				if got.Message == "" || got.SentAt.IsZero() || got.EndedAt.Before(got.SentAt) {
					t.Errorf("got %+v", got.OrderResult)
				}
				if want == OutcomeUnknown {
					if len(got.Legs) == 0 || slices.ContainsFunc(got.Legs, func(l LegResult) bool { return l.Outcome != OutcomeUnknown || l.Refused }) {
						t.Errorf("any of them may be placed, and the legs say %+v", got.Legs)
					}
				} else if len(got.Legs) != 0 {
					t.Errorf("nothing was placed, and the legs say %+v", got.Legs)
				}
				if sent := server.paths(); len(sent) != 1 {
					t.Errorf("sent %v", sent)
				}
			})
		}
	}
}

func TestGroupRefusals(t *testing.T) {
	tests := []struct {
		status int
		text   string
		want   Outcome
	}{
		{400, "{'orders': ['Orders must contain at least 1 item.']}", OutcomeNotSent},
		{400, "{'orders': {0: {'quantity': ['Quantity must be a positive number.']}}}", OutcomeNotSent},
		{400, "{'splitsize': ['Split size must be a positive integer.']}", OutcomeNotSent},
		{400, "Total number of orders would exceed maximum limit of 100", OutcomeNotSent},
		{400, "Split size must be greater than 0", OutcomeNotSent},
		{400, "Invalid quantity or split size", OutcomeNotSent},
		{400, "{'errors': {0: 'orders'}}", OutcomeUnknown},
		{500, "Total number of orders would exceed maximum limit of 100", OutcomeUnknown},
		{500, "An unexpected error occurred", OutcomeUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.text, func(t *testing.T) {
			c, _ := newStub(t, map[string]http.HandlerFunc{"/splitorder": says(tt.status, `{"message":"`+tt.text+`","status":"error"}`)})
			if got := sendSplit(t, c, ModeLive); got.Outcome != tt.want {
				t.Errorf("got %q", got.Outcome)
			}
		})
	}
}

// The answers for single legs, in the words of the server.
func TestLegs(t *testing.T) {
	const (
		call = "NIFTY29DEC2624500CE"
		ok   = `{"symbol":"NIFTY29DEC2624500PE","exchange":"NFO","product":"NRML","status":"success","orderid":"12"}`
	)
	failed := func(message string) string {
		return `{"symbol":"` + call + `","status":"error","message":"` + message + `"}`
	}
	tests := []struct {
		name    string
		results string
		mode    Mode
		want    Outcome // of the leg for the call
		id      string
		refused bool
	}{
		{"both placed, in another order", ok + `,{"symbol":"` + call + `","exchange":"NFO","product":"NRML","status":"success","orderid":11}`, ModeLive, OutcomeAccepted, "11", false},
		{"success without an id", ok + `,{"symbol":"` + call + `","status":"success","orderid":null}`, ModeLive, OutcomeUnknown, "", false},
		{"no answer", ok, ModeLive, OutcomeUnknown, "", false},
		{"named twice", ok + `,{"symbol":"` + call + `","status":"success","orderid":"11"},` + failed("no funds"), ModeLive, OutcomeUnknown, "", false},
		{"no status", ok + `,{"symbol":"` + call + `","orderid":"11"}`, ModeLive, OutcomeUnknown, "", false},
		{"refused by the broker", ok + "," + failed("Insufficient funds"), ModeLive, OutcomeUnknown, "", true},
		{"no reason", ok + "," + failed("Failed to place order"), ModeLive, OutcomeUnknown, "", false},
		{"no message", ok + "," + failed(""), ModeLive, OutcomeUnknown, "", false},
		{"the broker did not answer", ok + "," + failed(unansweredText), ModeLive, OutcomeUnknown, "", false},
		{"internal error", ok + "," + failed("Failed to place order due to internal error"), ModeLive, OutcomeUnknown, "", false},
		{"waited too long for its turn", ok + "," + failed("OpenAlgo is pacing requests to stay within your broker's rate limit, and this one would have had to wait too long for its turn. Try again in a few seconds."), ModeLive, OutcomeNotSent, "", false},
		{"allowance used up", ok + "," + failed("broker1 allows only so many requests each second, minute and half hour, and OpenAlgo has already used that allowance for now. This order was not sent. Try again in about 12 seconds."), ModeLive, OutcomeNotSent, "", false},
		{"missing field", ok + "," + failed("Missing mandatory field(s): product"), ModeLive, OutcomeNotSent, "", false},
		{"bad product", ok + "," + failed("Invalid product type. Must be one of: CNC, NRML, MIS"), ModeLive, OutcomeNotSent, "", false},
		{"refused by the sandbox", ok + "," + failed("Insufficient funds"), ModeSandbox, OutcomeNotSent, "", false},
		{"a leg of nobody", ok + `,{"symbol":"OTHER","status":"success","orderid":"13"}`, ModeLive, OutcomeUnknown, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mode := ""
			if tt.mode == ModeSandbox {
				mode = `"mode":"analyze",`
			}
			c, _ := newStub(t, map[string]http.HandlerFunc{"/basketorder": says(200, `{`+mode+`"status":"success","results":[`+tt.results+`]}`)})
			got := sendBasket(t, c, tt.mode)
			if got.Outcome != OutcomeAccepted || len(got.Legs) != 2 || got.OrderID != "" {
				t.Fatalf("got %+v", got)
			}
			leg, other := got.Legs[0], got.Legs[1]
			if leg.Outcome != tt.want || leg.OrderID != tt.id || leg.Refused != tt.refused || leg.Ref != nifty || !leg.Quantity.Equal(dec("130")) {
				t.Errorf("got %+v", leg)
			}
			if leg.Message == "" && leg.Outcome != OutcomeAccepted {
				t.Error("nothing says why")
			}
			if other.Outcome != OutcomeAccepted || other.OrderID != "12" || other.Ref != put {
				t.Errorf("the other leg: %+v", other)
			}
		})
	}
}

func TestPieces(t *testing.T) {
	tests := []struct {
		name string
		body string
		mode Mode
		want []Outcome
		all  Outcome
	}{
		{
			"one fails", `{"status":"success","total_quantity":130,"split_size":60,"results":[
				{"order_num":1,"quantity":60,"status":"success","orderid":"21"},
				{"order_num":2,"quantity":60,"status":"error","message":"Insufficient funds"},
				{"order_num":3,"quantity":10,"status":"success","orderid":"23"}]}`,
			ModeLive,
			[]Outcome{OutcomeAccepted, OutcomeUnknown, OutcomeAccepted},
			OutcomeAccepted,
		},
		{
			"one fails in the sandbox", `{"mode":"analyze","status":"success","results":[
				{"order_num":1,"quantity":60,"status":"success","orderid":"21"},
				{"order_num":2,"quantity":60,"status":"error","message":"Insufficient funds"},
				{"order_num":3,"quantity":10,"status":"success","orderid":"23"}]}`,
			ModeSandbox,
			[]Outcome{OutcomeAccepted, OutcomeNotSent, OutcomeAccepted},
			OutcomeAccepted,
		},
		{
			"one is missing and one is no piece", `{"status":"success","results":[
				{"order_num":3,"quantity":10,"status":"success","orderid":"23"},
				{"order_num":4,"quantity":10,"status":"success","orderid":"24"},
				{"order_num":1,"quantity":60,"status":"success","orderid":"21"}]}`,
			ModeLive,
			[]Outcome{OutcomeAccepted, OutcomeUnknown, OutcomeAccepted},
			OutcomeAccepted,
		},
		{
			"placed in the other mode", `{"mode":"analyze","status":"success","results":[
				{"order_num":1,"status":"success","orderid":"21"},{"order_num":2,"status":"success","orderid":"22"},{"order_num":3,"status":"success","orderid":"23"}]}`,
			ModeLive,
			[]Outcome{OutcomeAccepted, OutcomeAccepted, OutcomeAccepted},
			OutcomeWrongMode,
		},
		{"an empty list", `{"status":"success","results":[]}`, ModeLive, []Outcome{OutcomeUnknown, OutcomeUnknown, OutcomeUnknown}, OutcomeUnknown},
		{"no list", `{"status":"success","results":{"order_num":1}}`, ModeLive, []Outcome{OutcomeUnknown, OutcomeUnknown, OutcomeUnknown}, OutcomeUnknown},
		{
			"a mode this program does not know", `{"mode":"other","status":"success","results":[{"order_num":1,"status":"success","orderid":"21"}]}`,
			ModeLive,
			[]Outcome{OutcomeUnknown, OutcomeUnknown, OutcomeUnknown},
			OutcomeUnknown,
		},
	}
	quantities := []string{"60", "60", "10"}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := newStub(t, map[string]http.HandlerFunc{"/splitorder": says(200, tt.body)})
			got := sendSplit(t, c, tt.mode)
			if got.Outcome != tt.all || len(got.Legs) != len(tt.want) {
				t.Fatalf("got %+v", got)
			}
			for i, leg := range got.Legs {
				if leg.Outcome != tt.want[i] || leg.Ref != nifty || !leg.Quantity.Equal(dec(quantities[i])) || (leg.OrderID != "") != (leg.Outcome == OutcomeAccepted) {
					t.Errorf("piece %d: %+v", i+1, leg)
				}
			}
		})
	}
}

func TestGroupBodies(t *testing.T) {
	c, server := newStub(t, map[string]http.HandlerFunc{
		"/basketorder": says(200, `{"status":"success","results":[]}`),
		"/splitorder":  says(200, `{"status":"success","results":[]}`),
	})
	sendBasket(t, c, ModeLive)
	sendSplit(t, c, ModeLive)
	want := []string{
		`{"orders":[{"action":"BUY","exchange":"NFO","price":101.5,"pricetype":"LIMIT","product":"NRML","quantity":130,"symbol":"NIFTY29DEC2624500CE"},` +
			`{"action":"SELL","exchange":"NFO","pricetype":"MARKET","product":"NRML","quantity":65,"symbol":"NIFTY29DEC2624500PE"}]}`,
		`{"action":"BUY","exchange":"NFO","price":101.5,"pricetype":"LIMIT","product":"NRML","quantity":130,"splitsize":60,"symbol":"NIFTY29DEC2624500CE"}`,
	}
	for i := range want {
		if got := bodyWithoutKey(t, server, i); got != want[i] {
			t.Errorf("sent %s\nwant %s", got, want[i])
		}
	}
}

// A run has a mode of its own, so what counts is only whether orders can have gone
// out.
func TestStrategyOutcomes(t *testing.T) {
	const (
		start = "/strategy/start"
		stop  = "/strategy/stop"
	)
	tests := []struct {
		name, path string
		status     int
		body       string
		want       Outcome
		result     StrategyResult // RunID, RunMode, Stopping and Failed
	}{
		{
			"started", start, 200, `{"status":"success","run_id":42,"mode":"sandbox","legs":[{"leg_id":1,"ok":true,"symbol":"A","broker_order_id":"1","error":null}]}`,
			OutcomeAccepted,
			StrategyResult{RunID: 42, RunMode: RunSandbox},
		},
		{
			"started without one leg", start, 200, `{"status":"success","run_id":42,"mode":"sandbox","legs":[{"leg_id":1,"ok":true},{"leg_id":2,"ok":false,"symbol":"B","error":"no funds"}]}`,
			OutcomeAccepted,
			StrategyResult{RunID: 42, RunMode: RunSandbox, Failed: []string{"leg 2 B: no funds"}},
		},
		{
			"started in the other mode", start, 200, `{"status":"success","run_id":42,"mode":"live","legs":[]}`,
			OutcomeWrongMode,
			StrategyResult{RunID: 42, RunMode: RunLive},
		},
		{"started without a number", start, 200, `{"status":"success","mode":"sandbox"}`, OutcomeUnknown, StrategyResult{RunMode: RunSandbox}},
		{"started without a mode", start, 200, `{"status":"success","run_id":42}`, OutcomeUnknown, StrategyResult{RunID: 42}},
		{"runs already", start, 409, `{"status":"error","message":"This strategy is already running"}`, OutcomeNotSent, StrategyResult{}},
		{"no live runs", start, 409, `{"status":"error","message":"This strategy is not enabled for live trading. Enable it on the strategy page, or start it with mode 'sandbox'."}`, OutcomeNotSent, StrategyResult{}},
		{"bad setup", start, 400, `{"status":"error","message":"No API key is configured for this user"}`, OutcomeNotSent, StrategyResult{}},
		{"bad fields", start, 400, `{"status":"error","message":{"mode":["Must be one of: sandbox, live."]}}`, OutcomeNotSent, StrategyResult{}},
		{"wrong key", start, 403, `{"status":"error","message":"Invalid openalgo apikey"}`, OutcomeNotSent, StrategyResult{}},
		{"no such strategy", start, 404, `{"status":"error","message":"Strategy not found"}`, OutcomeNotSent, StrategyResult{}},
		{"too many requests", start, 429, `{"status":"error","message":"Rate limit exceeded. Please slow down your requests."}`, OutcomeNotSent, StrategyResult{}},
		{"every entry was refused", start, 400, `{"status":"error","message":"Every entry order was rejected: no funds"}`, OutcomeUnknown, StrategyResult{}},
		{"failed after the entries", start, 400, `{"status":"error","message":"Could not start the strategy; possible entry exposure remains managed"}`, OutcomeUnknown, StrategyResult{}},
		{"failed somewhere", start, 400, `{"status":"error","message":"Could not start the strategy"}`, OutcomeUnknown, StrategyResult{}},
		{"internal error", start, 500, `{"status":"error","message":"An unexpected error occurred"}`, OutcomeUnknown, StrategyResult{}},
		{"refused by a proxy", start, 403, `<html>`, OutcomeUnknown, StrategyResult{}},
		{"not found by a proxy", start, 404, `<html>`, OutcomeUnknown, StrategyResult{}},
		{"gateway timeout", start, 504, `<html>`, OutcomeUnknown, StrategyResult{}},
		{"unavailable", start, 503, `{"status":"error","message":"try later"}`, OutcomeUnknown, StrategyResult{}},
		{"not JSON", start, 200, `ok`, OutcomeUnknown, StrategyResult{}},

		{"stopped", stop, 200, `{"status":"success","run_id":42,"stop_pending":false,"exits":[{"leg_id":1,"ok":true,"error":null}]}`, OutcomeAccepted, StrategyResult{RunID: 42}},
		{"exits still open", stop, 200, `{"status":"success","run_id":42,"stop_pending":true,"exits":[{"leg_id":1,"ok":true}]}`, OutcomeAccepted, StrategyResult{RunID: 42, Stopping: true}},
		{"stopped without a number", stop, 200, `{"status":"success","stop_pending":false,"exits":[]}`, OutcomeUnknown, StrategyResult{}},
		{"does not run", stop, 409, `{"status":"error","message":"This strategy is not running"}`, OutcomeNotSent, StrategyResult{}},
		{
			"nothing was sent", stop, 409, `{"status":"error","message":"Could not persist the stop request; no exit order was placed","stop_pending":false,"exits":[]}`,
			OutcomeNotSent,
			StrategyResult{},
		},
		{
			"some exits were refused", stop, 409, `{"status":"error","message":"1 of 2 exit order(s) were refused. The run is still open and still managed; retry the stop.","stop_pending":true,"exits":[{"leg_id":1,"ok":true},{"leg_id":2,"ok":false,"error":"no session"}]}`,
			OutcomeUnknown,
			StrategyResult{Stopping: true, Failed: []string{"leg 2: no session"}},
		},
		{
			"exits and no word about the stop", stop, 409, `{"status":"error","message":"no","stop_pending":false,"exits":[{"leg_id":1,"ok":true}]}`,
			OutcomeUnknown,
			StrategyResult{},
		},
		{
			// The server keeps the stop and sends the exits later.
			"the stop is kept", stop, 409, `{"status":"error","message":"No API key is configured for this user; the run remains managed","stop_pending":true,"exits":[]}`,
			OutcomeUnknown,
			StrategyResult{Stopping: true},
		},
		{"stop: internal error", stop, 500, `{"status":"error","message":"An unexpected error occurred"}`, OutcomeUnknown, StrategyResult{}},
		{"stop: refused by a proxy", stop, 409, `<html>`, OutcomeUnknown, StrategyResult{}},
		{"stop: no such strategy", stop, 404, `{"status":"error","message":"Strategy not found"}`, OutcomeNotSent, StrategyResult{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, server := newStub(t, map[string]http.HandlerFunc{tt.path: says(tt.status, tt.body)})
			var got StrategyResult
			body := `{"apikey":"` + testKey + `","strategy_id":7}`
			if tt.path == start {
				got = c.StartStrategy(t.Context(), 7, RunSandbox)
				body = `{"apikey":"` + testKey + `","mode":"sandbox","strategy_id":7}`
			} else {
				got = c.StopStrategy(t.Context(), 7)
			}
			if got.Outcome != tt.want || got.OrderID != "" || got.Mode != ModeUnknown {
				t.Fatalf("got %+v", got)
			}
			if got.RunID != tt.result.RunID || got.RunMode != tt.result.RunMode || got.Stopping != tt.result.Stopping || !slices.Equal(got.Failed, tt.result.Failed) {
				t.Errorf("got %+v, want %+v", got, tt.result)
			}
			if got.Message == "" && got.Outcome != OutcomeAccepted {
				t.Error("there is no message for the trader")
			}
			if sent := asJSON(t, server.requests[0].body); len(server.requests) != 1 || sent != body {
				t.Errorf("sent %d requests, the first with %s", len(server.requests), sent)
			}
		})
	}
}

func TestMargin(t *testing.T) {
	const path = "/margin"
	c, server := newStub(t, map[string]http.HandlerFunc{path: says(200, `{"status":"success","data":{"total_margin_required":125000.5,"span_margin":"100000","exposure_margin":null}}`)})
	got, err := c.Margin(t.Context(), []NewOrder{limitOrder, putOrder})
	if err != nil || !got.Required.Decimal.Equal(dec("125000.5")) || !got.Span.Decimal.Equal(dec("100000")) || got.Exposure.Valid {
		t.Errorf("got %+v, %v", got, err)
	}
	want := `{"apikey":"` + testKey + `","positions":[` +
		`{"action":"BUY","exchange":"NFO","price":"101.5","pricetype":"LIMIT","product":"NRML","quantity":"130","symbol":"NIFTY29DEC2624500CE","trigger_price":"0"},` +
		`{"action":"SELL","exchange":"NFO","price":"0","pricetype":"MARKET","product":"NRML","quantity":"65","symbol":"NIFTY29DEC2624500PE","trigger_price":"0"}]}`
	if sent := asJSON(t, server.requests[0].body); sent != want {
		t.Errorf("sent %s\nwant %s", sent, want)
	}

	fraction := limitOrder
	fraction.Quantity = dec("0.5")
	for name, legs := range map[string][]NewOrder{"none": nil, "too many": make([]NewOrder, MaxMarginLegs+1), "a fraction": {fraction}} {
		if _, err := c.Margin(t.Context(), legs); err == nil || err.Error() == "" {
			t.Errorf("%s: no error", name)
		}
	}
	if sent := server.paths(); len(sent) != 1 {
		t.Errorf("sent %v", sent)
	}

	for _, tt := range []struct {
		name string
		says http.HandlerFunc
		want Failure
	}{
		{"not for this broker", says(404, `{"status":"error","message":"Margin calculation not supported for broker: broker1"}`), FailureNotFound},
		{"not built for this broker", says(501, `{"status":"error","message":"Margin calculation not implemented for broker: broker1"}`), FailureServer},
		{"rate limited", says(429, `{"status":"error","message":"Rate limit exceeded. Please slow down your requests."}`), FailureRateLimited},
		{"no figures", says(200, `{"status":"success","data":{}}`), FailureBadReply},
		{"no reply", dropsConnection, FailureUnreachable},
	} {
		c, _ := newStub(t, map[string]http.HandlerFunc{path: tt.says})
		if got, err := c.Margin(t.Context(), []NewOrder{limitOrder}); FailureOf(err) != tt.want || err == nil || got.Required.Valid {
			t.Errorf("%s: %+v, %v", tt.name, got, err)
		}
	}
}

func TestCharges(t *testing.T) {
	const reply = `{"status":"success","data":{"symbol":"NIFTY29DEC2624500CE","charges":{"total":61.37,"brokerage":20,
		"taxes":{"gst":5.1,"stt":12.25,"stamp_duty":0.4},"other_charges":{"transaction":6.5,"clearing":0,"ipft":0.01,"sebi_turnover":null}}}}`
	c, server := newStub(t, map[string]http.HandlerFunc{"/charges": says(200, reply)})
	got, err := c.Charges(t.Context(), putOrder, dec("88.05"))
	if err != nil || !got.Total.Decimal.Equal(dec("61.37")) || !got.Brokerage.Decimal.Equal(dec("20")) ||
		!got.Taxes.Decimal.Equal(dec("17.75")) || !got.Other.Decimal.Equal(dec("6.51")) {
		t.Errorf("got %+v, %v", got, err)
	}
	want := `{"action":"SELL","apikey":"` + testKey + `","exchange":"NFO","price":88.05,"product":"NRML","quantity":65,"symbol":"NIFTY29DEC2624500PE"}`
	if sent := asJSON(t, server.requests[0].body); sent != want {
		t.Errorf("sent %s\nwant %s", sent, want)
	}
	if _, err := c.Charges(t.Context(), putOrder, dec("0")); err == nil || len(server.paths()) != 1 {
		t.Errorf("asked for charges at no price: %v", err)
	}

	c, _ = newStub(t, map[string]http.HandlerFunc{"/charges": says(200, `{"status":"success","data":{"charges":{"brokerage":20}}}`)})
	if got, err := c.Charges(t.Context(), putOrder, dec("88.05")); FailureOf(err) != FailureBadReply || got.Taxes.Valid {
		t.Errorf("without a total: %+v, %v", got, err)
	}
	c, _ = newStub(t, map[string]http.HandlerFunc{"/charges": says(400, `{"status":"error","message":"no plan"}`)})
	if _, err := c.Charges(t.Context(), putOrder, dec("88.05")); err == nil || !strings.Contains(err.Error(), "no plan") {
		t.Errorf("got %v", err)
	}
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
