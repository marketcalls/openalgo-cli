package trade

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/shopspring/decimal"
)

// shown writes a figure the way a test can compare it: "--" when not known.
func shown(d decimal.NullDecimal) string {
	if !d.Valid {
		return "--"
	}
	return d.Decimal.String()
}

func TestRecordsReportFailures(t *testing.T) {
	reads := map[string]func(ctx context.Context, c *Client) error{
		"/funds":        func(ctx context.Context, c *Client) error { return c.Funds(ctx).Err },
		"/holdings":     func(ctx context.Context, c *Client) error { return c.Holdings(ctx).Err },
		"/orderbook":    func(ctx context.Context, c *Client) error { return c.OrderRows(ctx).Err },
		"/tradebook":    func(ctx context.Context, c *Client) error { return c.TradeRows(ctx).Err },
		"/gttorderbook": func(ctx context.Context, c *Client) error { return c.GTTs(ctx).Err },
		"/multiquotes": func(ctx context.Context, c *Client) error {
			_, err := c.FullQuotes(ctx, []market.Ref{nifty})
			return err
		},
		"/depth":           func(ctx context.Context, c *Client) error { _, err := c.FullDepth(ctx, nifty); return err },
		"/optionchain":     func(ctx context.Context, c *Client) error { _, err := c.GreekChain(ctx, ChainRequest{}); return err },
		"/strategy/list":   func(ctx context.Context, c *Client) error { _, err := c.Strategies(ctx); return err },
		"/strategy/runs":   func(ctx context.Context, c *Client) error { _, err := c.StrategyRuns(ctx, 1, 10); return err },
		"/strategy/events": func(ctx context.Context, c *Client) error { _, err := c.StrategyEvents(ctx, 1, 2, 10); return err },
	}
	failures := []struct {
		name    string
		handler http.HandlerFunc
		want    Failure
		message string
	}{
		{"wrong key", says(403, `{"message":"Invalid openalgo apikey","status":"error"}`), FailureRefused, "Invalid openalgo apikey"},
		{"rate limit", says(429, `{"message":"Rate limit exceeded. Please slow down your requests.","retry_after":60,"status":"error"}`), FailureRateLimited, "Rate limit"},
		{"broker error", says(500, `{"message":"Error fetching data","status":"error"}`), FailureServer, "Error fetching"},
		{"a page", says(200, "<!doctype html>"), FailureBadReply, "cannot read"},
		{"no data", says(200, `{"status":"success"}`), FailureBadReply, ""},
		{"data of another shape", says(200, `{"status":"success","data":7,"chain":7,"results":7}`), FailureBadReply, ""},
		{"connection dropped", dropsConnection, FailureUnreachable, "without a complete reply"},
	}
	for _, failure := range failures {
		for path, read := range reads {
			t.Run(failure.name+path, func(t *testing.T) {
				c, _ := newStub(t, only(path, failure.handler))
				err := read(t.Context(), c)
				if err == nil || FailureOf(err) != failure.want || !strings.Contains(err.Error(), failure.message) {
					t.Errorf("got %v (%d), want %q (%d)", err, FailureOf(err), failure.message, failure.want)
				}
			})
		}
	}
}

func TestFunds(t *testing.T) {
	c, _ := newStub(t, only("/funds", says(200, `{"data":{"availablecash":"15000.50","collateral":0,"m2mrealized":-12.5,"m2munrealized":null,"utiliseddebits":"100.00"},"status":"success"}`)))
	got := c.Funds(t.Context())
	if got.Err != nil || got.Mode != ModeLive || got.SentAt.IsZero() || got.At.Before(got.SentAt) {
		t.Fatalf("got %+v", got)
	}
	text := strings.Join([]string{shown(got.Available), shown(got.Collateral), shown(got.Realized), shown(got.Unrealized), shown(got.Used), shown(got.ChargesToday)}, " ")
	if text != "15000.5 0 -12.5 -- 100 --" {
		t.Errorf("got %s", text)
	}
	// Brokers that could not read them answer with a success and nothing in it.
	c, _ = newStub(t, only("/funds", says(200, `{"data":{},"mode":"analyze","status":"success"}`)))
	if got := c.Funds(t.Context()); FailureOf(got.Err) != FailureBadReply || !strings.Contains(got.Err.Error(), "no figures") || got.Mode != ModeSandbox {
		t.Errorf("no figures: got %+v", got)
	}
}

func TestHoldings(t *testing.T) {
	c, _ := newStub(t, only("/holdings", says(200, `{"data":{"holdings":[
		{"symbol":"ABC","exchange":"NSE","product":"cnc","quantity":10,"average_price":1400,"ltp":1500.5,"pnl":1005,"pnlpercent":7.18},
		{"symbol":"XYZ","exchange":"BSE","product":"CNC","quantity":"3","pnl":"-20.00","pnlpercent":null}
	],"statistics":{"totalholdingvalue":15005,"totalinvvalue":"14000","totalprofitandloss":985}},"status":"success"}`)))
	got := c.Holdings(t.Context())
	if got.Err != nil || got.Mode != ModeLive || len(got.Rows) != 2 {
		t.Fatalf("got %+v", got)
	}
	a, b := got.Rows[0], got.Rows[1]
	if a.Ref != (market.Ref{Exchange: "NSE", Symbol: "ABC"}) || a.Product != market.ProductCNC || shown(a.Quantity) != "10" || !a.AveragePrice.Equal(dec("1400")) ||
		!a.LastPrice.Equal(dec("1500.5")) || shown(a.PnL) != "1005" || shown(a.PnLPercent) != "7.18" {
		t.Errorf("first: %+v", a)
	}
	if !b.AveragePrice.IsZero() || !b.LastPrice.IsZero() || shown(b.PnL) != "-20" || shown(b.PnLPercent) != "--" {
		t.Errorf("a row with less in it: %+v", b)
	}
	if shown(got.Value) != "15005" || shown(got.Invested) != "14000" || shown(got.PnL) != "985" || shown(got.PnLPercent) != "--" {
		t.Errorf("totals: %+v", got)
	}
	c, _ = newStub(t, only("/holdings", says(200, `{"data":{"holdings":[],"statistics":{}},"status":"success"}`)))
	if got := c.Holdings(t.Context()); got.Err != nil || len(got.Rows) != 0 || got.At.IsZero() {
		t.Errorf("nothing owned is an answer: %+v", got)
	}
}

func TestOrderRows(t *testing.T) {
	c, _ := newStub(t, only("/orderbook", says(200, `{"data":{"orders":[
		{"orderid":"1","symbol":"NIFTY29DEC2624500CE","exchange":"NFO","action":"BUY","quantity":65,"price":100.5,"trigger_price":0,"pricetype":"LIMIT","product":"NRML","order_status":"open","timestamp":"24-Dec-2026 09:15:01"},
		{"orderid":"2","symbol":"NIFTY29DEC2624500CE","exchange":"NFO","action":"SELL","quantity":65,"price":0,"trigger_price":90,"pricetype":"SL-M","product":"NRML","order_status":"trigger pending","timestamp":"24-Dec-2026 10:00:00"}
	],"statistics":{}},"mode":"analyze","status":"success"}`)))
	got := c.OrderRows(t.Context())
	if got.Err != nil || got.Mode != ModeSandbox || len(got.Rows) != 2 {
		t.Fatalf("got %+v", got)
	}
	newest, first := got.Rows[0], got.Rows[1]
	if newest.ID != "2" || !newest.Price.IsZero() || !newest.Trigger.Equal(dec("90")) || newest.Time != "24-Dec-2026 10:00:00" {
		t.Errorf("the newest order comes first: %+v", newest)
	}
	if first.ID != "1" || !first.Price.Equal(dec("100.5")) || first.Status != OrderOpen || first.Side != Buy {
		t.Errorf("got %+v", first)
	}
}

func TestNewestFirst(t *testing.T) {
	tests := []struct {
		name        string
		times, want string
	}{
		{"oldest first", "2026-12-24 09:15:00,2026-12-24 09:16:00,2026-12-24 09:16:00", "2,1,0"},
		{"newest first already", "2026-12-24 09:17:00,2026-12-24 09:16:00,2026-12-24 09:16:00", "0,1,2"},
		{"clock only", "09:15:00,14:00:01", "1,0"},
		{"the clock before the date", "09:15:00 24-12-2026,09:14:00 25-12-2026", "1,0"},
		{"with a zone", "2026-12-24T09:15:00+05:30,2026-12-24T09:15:00+00:00", "1,0"},
		{"one that cannot be read keeps the order of the server", "09:15:00,later,14:00:01", "0,1,2"},
		{"nothing", ",", "0,1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var rows []OrderRow
			for i, text := range strings.Split(tt.times, ",") {
				rows = append(rows, OrderRow{Order: Order{ID: string(rune('0' + i))}, Time: text})
			}
			newestFirst(rows, func(r OrderRow) string { return r.Time })
			var got []string
			for _, r := range rows {
				got = append(got, r.ID)
			}
			if strings.Join(got, ",") != tt.want {
				t.Errorf("got %v, want %s", got, tt.want)
			}
		})
	}
}

func TestTradeRows(t *testing.T) {
	c, _ := newStub(t, only("/tradebook", says(200, `{"data":[
		{"orderid":"1","symbol":"NIFTY29DEC2624500CE","exchange":"NFO","product":"NRML","action":"BUY","quantity":65,"average_price":100.5,"trade_value":6532.5,"timestamp":"09:15:01"},
		{"orderid":null,"symbol":"ABC","exchange":"NSE","product":"MIS","action":"SELL","quantity":"1","average_price":"1500","timestamp":"09:16:00\n"}
	],"status":"success"}`)))
	got := c.TradeRows(t.Context())
	if got.Err != nil || got.Mode != ModeLive || len(got.Rows) != 2 {
		t.Fatalf("got %+v", got)
	}
	if a := got.Rows[1]; a.OrderID != "1" || !a.Price.Equal(dec("100.5")) || !a.Quantity.Equal(dec("65")) || a.Side != Buy || a.Time != "09:15:01" {
		t.Errorf("got %+v", a)
	}
	if b := got.Rows[0]; b.OrderID != "" || !b.Price.Equal(dec("1500")) || b.Time != "09:16:00" {
		t.Errorf("a trade without an order id is still a trade: %+v", b)
	}
}

func TestFullQuotes(t *testing.T) {
	ref := func(symbol string) market.Ref { return market.Ref{Exchange: "NFO", Symbol: symbol} }
	c, server := newStub(t, only("/multiquotes", says(200, `{"results":[
		{"symbol":"A","exchange":"NFO","data":{"ltp":10.5,"bid":10.4,"ask":10.6,"volume":7,"open":9,"high":12,"low":8,"prev_close":10,"oi":650}},
		{"symbol":"B","exchange":"NFO","ltp":"20.5","prev_close":"0","oi":0},
		{"symbol":"C","exchange":"NFO","error":"not found"},
		{"symbol":"D","exchange":"NFO","data":{"ltp":0,"prev_close":5}}
	],"status":"success"}`)))
	got, err := c.FullQuotes(t.Context(), []market.Ref{ref("A"), ref("B")})
	if err != nil || len(got) != 2 {
		t.Fatalf("got %v, %v", got, err)
	}
	a, b := got[ref("A")], got[ref("B")]
	if !a.Last.Equal(dec("10.5")) || !a.Open.Equal(dec("9")) || !a.High.Equal(dec("12")) || !a.Low.Equal(dec("8")) || !a.Close.Equal(dec("10")) || shown(a.OpenInterest) != "650" || a.At.IsZero() {
		t.Errorf("A: %+v", a)
	}
	if !b.Last.Equal(dec("20.5")) || !b.Close.IsZero() || b.OpenInterest.Valid {
		t.Errorf("B: %+v", b)
	}
	if asked := server.requests[0].body["symbols"].([]any); len(asked) != 2 {
		t.Errorf("asked for %v", asked)
	}
}

func TestFullDepth(t *testing.T) {
	c, _ := newStub(t, only("/depth", says(200, `{"data":{"asks":[{"price":100.7,"quantity":65},{"price":100.6,"quantity":130}],"bids":[{"price":100.4,"quantity":65}],
		"ltp":100.55,"totalbuyqty":5000,"totalsellqty":"7000","oi":0,"volume":12},"status":"success"}`)))
	got, err := c.FullDepth(t.Context(), nifty)
	if err != nil || got.Ref != nifty || got.At.IsZero() || !got.Asks[0].Price.Equal(dec("100.6")) || len(got.Bids) != 1 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if shown(got.TotalBids) != "5000" || shown(got.TotalAsks) != "7000" || got.OpenInterest.Valid || shown(got.Volume) != "12" {
		t.Errorf("totals: %+v", got)
	}
}

// Only the server knows which instrument the options are about: it can be on another
// exchange than they are, and have another name.
func TestReferenceOfAChain(t *testing.T) {
	want := market.Ref{Exchange: "BSE_INDEX", Symbol: "SNSX50"}
	c, server := newStub(t, only("/optionchain", says(200, `{"status":"success","underlying":"SENSEX50","underlying_symbol":"SNSX50","underlying_exchange":"BSE_INDEX",
		"underlying_ltp":25510.5,"chain":[{"strike":25500,"ce":{"symbol":"SENSEX5031DEC2625500CE","ltp":80,"lotsize":60,"tick_size":0.05},"pe":null}]}`)))
	request := ChainRequest{Underlying: "SENSEX50", Exchange: "BFO", Expiry: market.Date{Year: 2026, Month: time.December, Day: 31}, Strikes: 10}
	plain, err := c.OptionChain(t.Context(), request)
	if err != nil || plain.Reference != want || !plain.ReferencePrice.Equal(dec("25510.5")) {
		t.Errorf("got %+v, %v", plain, err)
	}
	greeks, err := c.GreekChain(t.Context(), request)
	if err != nil || greeks.Reference != want || !greeks.ReferencePrice.Equal(dec("25510.5")) {
		t.Errorf("got %+v, %v", greeks, err)
	}
	for _, r := range server.requests {
		if r.body["underlying"] != "SENSEX50" || r.body["exchange"] != "BFO" {
			t.Errorf("asked for %v", r.body)
		}
	}
}

func TestGreekChain(t *testing.T) {
	c, server := newStub(t, only("/optionchain", says(200, `{"status":"success","underlying":"NIFTY","underlying_symbol":"NIFTY","underlying_exchange":"NSE_INDEX","underlying_ltp":24512.35,
		"forward_price":24530.5,"chain":[
		{"strike":24550,"ce":{"symbol":"NIFTY29DEC2624550CE","ltp":80,"lotsize":65,"tick_size":0.05,"oi":0,"volume":5,"implied_volatility":13.25,"delta":0.46,"gamma":0.0009,"theta":-8.4,"vega":12.1},"pe":null},
		{"strike":24500,"ce":{"symbol":"NIFTY29DEC2624500CE","ltp":112,"bid":111.95,"ask":112.05,"lotsize":65,"tick_size":0.05,"oi":650000,"volume":0,"implied_volatility":null,"delta":1,"gamma":0,"theta":0,"vega":0,"greeks_note":"the price is\nold"},
			"pe":{"symbol":"NIFTY29DEC2624500PE","ltp":0,"lotsize":65,"tick_size":0.05,"oi":0,"volume":null}}
	]}`)))
	request := ChainRequest{Underlying: "NIFTY", Exchange: "NFO", Expiry: market.Date{Year: 2026, Month: time.December, Day: 29}, Strikes: 10}
	got, err := c.GreekChain(t.Context(), request)
	if err != nil || got.At.IsZero() || !got.Forward.Equal(dec("24530.5")) || len(got.Rows) != 2 || got.Reference != (market.Ref{Exchange: "NSE_INDEX", Symbol: "NIFTY"}) {
		t.Fatalf("got %+v, %v", got, err)
	}
	if body := server.requests[0].body; body["with_greeks"] != true || body["expiry_date"] != "29DEC26" || body["strike_count"] == nil {
		t.Errorf("asked for %v", body)
	}
	call := got.Rows[0].Call
	if call.Instrument.Ref != nifty || !call.Instrument.LotSize.Equal(dec("65")) || !call.Ask.Equal(dec("112.05")) || got.Rows[1].Put != nil {
		t.Errorf("the lowest strike comes first: %+v", got.Rows)
	}
	if g := got.Greeks[nifty]; g.IV.Valid || shown(g.Delta) != "1" || g.Note != "the price is old" || shown(g.OpenInterest) != "650000" || shown(g.Volume) != "0" {
		t.Errorf("a contract without a volatility: %+v", g)
	}
	if g := got.Greeks[market.Ref{Exchange: "NFO", Symbol: "NIFTY29DEC2624550CE"}]; shown(g.IV) != "13.25" || shown(g.Theta) != "-8.4" || g.OpenInterest.Valid {
		t.Errorf("got %+v", g)
	}
	if g, there := got.Greeks[market.Ref{Exchange: "NFO", Symbol: "NIFTY29DEC2624500PE"}]; there {
		t.Errorf("a contract with nothing to report: %+v", g)
	}
}

func TestGTTs(t *testing.T) {
	c, server := newStub(t, only("/gttorderbook", says(200, `{"status":"success","data":[
		{"trigger_id":77,"trigger_type":"two-leg","status":"active","symbol":"ABC","exchange":"NSE","trigger_prices":[1600,1400],"last_price":1500,
			"legs":[{"action":"SELL","quantity":10,"price":1601,"pricetype":"LIMIT","product":"CNC"},{"action":"SELL","quantity":10,"price":1399,"pricetype":"LIMIT","product":"CNC","triggered_order_id":"5","rejection_reason":"no\tmoney"}],
			"created_at":"2026-12-20T09:15:00","expires_at":""},
		{"trigger_id":"78","trigger_type":"SINGLE","status":"Triggered","symbol":"ABC","exchange":"NSE","trigger_prices":[1450],"legs":[]},
		{"trigger_id":"79","trigger_type":"ladder","status":"unknown","symbol":"ABC","exchange":"NSE","trigger_prices":["1450",1500]}
	]}`)))
	got := c.GTTs(t.Context())
	if got.Err != nil || got.Unsupported || got.Mode != ModeLive || len(got.Rows) != 3 {
		t.Fatalf("got %+v", got)
	}
	if server.requests[0].body["status"] != "all" {
		t.Errorf("asked for %v", server.requests[0].body)
	}
	pair := got.Rows[0]
	if pair.ID != "77" || !pair.Active || pair.Kind != GTTPair || !pair.Triggers[0].Equal(dec("1400")) || !pair.Legs[0].Price.Equal(dec("1399")) ||
		pair.Legs[0].OrderID != "5" || pair.Legs[0].Reason != "no money" || pair.Legs[1].OrderID != "" || pair.Created != "2026-12-20T09:15:00" {
		t.Errorf("the lowest trigger comes first, with its own leg: %+v", pair)
	}
	if one := got.Rows[1]; one.Active || one.Kind != GTTSingle || one.Status != "Triggered" {
		t.Errorf("got %+v", one)
	}
	if odd := got.Rows[2]; odd.Active || odd.Kind != GTTPair {
		t.Errorf("a kind with another name goes by its triggers: %+v", odd)
	}

	c, _ = newStub(t, only("/gttorderbook", says(501, `{"status":"error","message":"GTT orders are not supported for broker 'broker1' yet"}`)))
	if got := c.GTTs(t.Context()); !got.Unsupported || got.Err == nil || got.At.IsZero() {
		t.Errorf("not supported: got %+v", got)
	}
	c, _ = newStub(t, only("/gttorderbook", says(500, `{"status":"error","message":"Failed"}`)))
	if got := c.GTTs(t.Context()); got.Unsupported || got.Err == nil {
		t.Errorf("a failure is not a refusal: got %+v", got)
	}
}

func TestStrategies(t *testing.T) {
	c, _ := newStub(t, only("/strategy/list", says(200, `{"status":"success","data":[
		{"id":2,"name":"Two\nlines","strategy_kind":"batch","underlying":"NIFTY","underlying_exchange":"NSE_INDEX","entry_time":"09:20","exit_time":null,"product":"MIS",
			"live_enabled":true,"status":"running","current_run_id":14,"last_finalized_run":{"id":13,"pnl_realized":-250.5,"stopped_at":"2026-12-23T09:45:00+00:00"}},
		{"id":1,"name":"one","strategy_kind":"signal","live_enabled":false,"status":"stopped","current_run_id":null,"last_finalized_run":null}
	]}`)))
	got, err := c.Strategies(t.Context())
	if err != nil || len(got) != 2 {
		t.Fatalf("got %+v, %v", got, err)
	}
	two, one := got[0], got[1]
	if two.ID != 2 || two.Name != "Two lines" || two.Signal || two.EntryTime != "09:20" || two.ExitTime != "" || !two.LiveAllowed || two.Status != StrategyRunning ||
		two.RunID != 14 || two.LastRunID != 13 || shown(two.LastPnL) != "-250.5" || two.Product != market.ProductMIS {
		t.Errorf("got %+v", two)
	}
	if !one.Signal || one.RunID != 0 || one.LastRunID != 0 || one.LastPnL.Valid || one.LiveAllowed {
		t.Errorf("got %+v", one)
	}
	c, _ = newStub(t, only("/strategy/list", says(200, `{"status":"success","data":[{"name":"no id"}]}`)))
	if got, err := c.Strategies(t.Context()); FailureOf(err) != FailureBadReply {
		t.Errorf("without an id nothing can be done with it: %+v, %v", got, err)
	}
}

func TestStrategyRunsAndEvents(t *testing.T) {
	c, server := newStub(t, map[string]http.HandlerFunc{
		"/strategy/runs": says(200, `{"status":"success","data":[
			{"id":14,"strategy_id":2,"mode":"live","started_at":"2026-12-24T03:50:00.123456+00:00","stopped_at":null,"stop_requested_at":"2026-12-24T04:00:00+00:00","pnl_realized":0},
			{"id":13,"strategy_id":2,"mode":"sandbox","started_at":"2026-12-23T03:50:00+00:00","stopped_at":"2026-12-23T09:45:00+00:00","stop_reason":"exit_time","stop_requested_at":"2026-12-23T09:44:00+00:00","pnl_realized":-250.5},
			{"id":12,"strategy_id":2,"mode":"other","started_at":"2026-12-22T03:50:00+00:00","stopped_at":"2026-12-22T09:45:00+00:00","pnl_realized":null}
		]}`),
		"/strategy/events": says(200, `{"status":"success","data":[{"id":5,"run_id":14,"ts":"2026-12-24T03:50:01+00:00","kind":"entry","severity":"warn","message":"refused\nby the broker"}]}`),
	})
	runs, err := c.StrategyRuns(t.Context(), 2, 20)
	if err != nil || len(runs) != 3 {
		t.Fatalf("got %+v, %v", runs, err)
	}
	if r := runs[0]; r.ID != 14 || r.StrategyID != 2 || r.Mode != RunLive || !r.Stopping || !r.StoppedAt.IsZero() || r.Realized.Valid ||
		!r.StartedAt.Equal(time.Date(2026, 12, 24, 3, 50, 0, 123456000, time.UTC)) {
		t.Errorf("a run that is stopping: %+v", r)
	}
	if r := runs[1]; r.Mode != RunSandbox || r.Stopping || r.StopReason != "exit_time" || shown(r.Realized) != "-250.5" {
		t.Errorf("a run that ended: %+v", r)
	}
	if r := runs[2]; r.Mode != "" || r.Realized.Valid {
		t.Errorf("a mode this program does not know is not known: %+v", r)
	}
	events, err := c.StrategyEvents(t.Context(), 2, 14, 50)
	if err != nil || len(events) != 1 || events[0].ID != 5 || events[0].Severity != "warn" || events[0].Message != "refused by the broker" || events[0].At.IsZero() {
		t.Errorf("events: %+v, %v", events, err)
	}
	body := server.requests[1].body
	for _, name := range []string{"strategy_id", "run_id", "limit"} {
		if body[name] == nil {
			t.Errorf("%s is missing in %v", name, body)
		}
	}
	if !slices.Equal(server.paths(), []string{"/strategy/runs", "/strategy/events"}) {
		t.Errorf("sent %v", server.paths())
	}
}
