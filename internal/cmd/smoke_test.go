package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/api"
	"github.com/marketcalls/openalgo-cli/internal/client"
	"github.com/marketcalls/openalgo-cli/internal/config"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

const smokeKey = "smoke-test-key-0123456789"

// smokeRequest is what the mock server saw for one call.
type smokeRequest struct {
	Method string
	Path   string
	Query  url.Values
	Body   map[string]any
}

// setupMockClients starts an httptest server and pre-injects apiClient and
// openalgoClient pointing at it; PersistentPreRunE leaves an injected client
// alone. That's how the mock server URL gets into the CLI without any
// test-only env var. The returned func lists the requests received so far.
func setupMockClients(t *testing.T, status int, response string) func() []smokeRequest {
	t.Helper()
	var mu sync.Mutex
	var seen []smokeRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		req := smokeRequest{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query()}
		_ = json.Unmarshal(raw, &req.Body)
		mu.Lock()
		seen = append(seen, req)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(response))
	}))
	t.Cleanup(srv.Close)

	isolateConfig(t)
	t.Setenv("OPENALGO_API_KEY", smokeKey)

	oldAPI, oldClient := apiClient, openalgoClient
	apiClient = &client.Client{
		HTTP:      &http.Client{Timeout: 5 * time.Second},
		BaseURL:   srv.URL + "/api/v1",
		APIKey:    smokeKey,
		UserAgent: "openalgo-cli/test",
		Timeout:   5 * time.Second,
	}
	openalgoClient = api.NewClient(apiClient)
	t.Cleanup(func() { apiClient, openalgoClient = oldAPI, oldClient })

	return func() []smokeRequest {
		mu.Lock()
		defer mu.Unlock()
		return append([]smokeRequest(nil), seen...)
	}
}

// resetFlags puts every flag in the shared command tree back to its default
// and clears Changed, so one Execute does not leak --csv or --dry-run into
// the next.
func resetFlags(c *cobra.Command) {
	reset := func(f *pflag.Flag) {
		if sv, ok := f.Value.(pflag.SliceValue); ok {
			_ = sv.Replace(nil)
		} else {
			_ = f.Value.Set(f.DefValue)
		}
		f.Changed = false
	}
	c.Flags().VisitAll(reset)
	c.PersistentFlags().VisitAll(reset)
	for _, sub := range c.Commands() {
		resetFlags(sub)
	}
}

// runRoot executes args through the shared rootCmd, as main does, and
// returns stdout and the error Execute would map to an exit code.
func runRoot(t *testing.T, args ...string) (string, error) {
	t.Helper()
	stdout, _, err := runRootStderr(t, args...)
	return stdout, err
}

// runRootStderr is runRoot that also returns what the command wrote to
// stderr, such as notes.
func runRootStderr(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	setupTestOutput(t)
	root := Root()
	resetFlags(root)
	t.Cleanup(func() { resetFlags(root) })
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs(args)
	t.Cleanup(func() { root.SetOut(nil); root.SetErr(nil); root.SetArgs(nil) })
	err = root.Execute()
	return out.String(), errOut.String(), err
}

// exitCodeOf mirrors Execute's error-to-exit-code mapping.
func exitCodeOf(err error) int {
	if err == nil {
		return 0
	}
	var failed *ordersFailedError
	if errors.As(err, &failed) {
		return failed.ExitCode()
	}
	var apiErr *client.APIError
	if errors.As(err, &apiErr) {
		return apiErr.ExitCode()
	}
	var authErr *authRequiredError
	if errors.As(err, &authErr) {
		return client.ExitAuthError
	}
	return exitAPIError
}

func TestCommandSmoke(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		status   int
		response string
		wantPath string
		wantOut  string
		wantBody map[string]any
		wantExit int
	}{
		{
			name:     "order place",
			args:     []string{"order", "place", "--symbol", "SBIN", "--exchange", "nse", "--action", "buy", "--quantity", "1", "--product", "CNC"},
			status:   200,
			response: `{"status":"success","orderid":"250408000989443","mode":"analyze"}`,
			wantPath: "/api/v1/placeorder",
			wantOut:  `"orderid": "250408000989443"`,
			// apikey injected, CLI strategy default applied, enum case
			// canonicalized, number sent as a JSON number.
			wantBody: map[string]any{"apikey": smokeKey, "strategy": "openalgo-cli", "exchange": "NSE", "action": "BUY", "quantity": float64(1), "product": "CNC"},
		},
		{
			name:     "order list csv",
			args:     []string{"order", "list", "--csv"},
			status:   200,
			response: orderbookResponse,
			wantPath: "/api/v1/orderbook",
			wantOut:  "SBIN",
			wantBody: map[string]any{"apikey": smokeKey},
		},
		{
			name:     "data quote",
			args:     []string{"data", "quote", "--symbol", "RELIANCE", "--exchange", "NSE"},
			status:   200,
			response: `{"status":"success","data":{"ltp":2800.5,"open":2790}}`,
			wantPath: "/api/v1/quotes",
			wantOut:  `"ltp": 2800.5`,
			wantBody: map[string]any{"apikey": smokeKey, "symbol": "RELIANCE", "exchange": "NSE"},
		},
		{
			name:     "status error in 200",
			args:     []string{"account", "funds"},
			status:   200,
			response: `{"status":"error","message":"broker session expired"}`,
			wantPath: "/api/v1/funds",
			wantExit: 1,
		},
		{
			name:     "invalid key",
			args:     []string{"account", "funds"},
			status:   403,
			response: `{"status":"error","message":"Invalid openalgo apikey"}`,
			wantPath: "/api/v1/funds",
			wantExit: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requests := setupMockClients(t, tt.status, tt.response)
			out, err := runRoot(t, tt.args...)
			if got := exitCodeOf(err); got != tt.wantExit {
				t.Fatalf("exit = %d, want %d (err %v)", got, tt.wantExit, err)
			}
			if tt.wantOut != "" && !strings.Contains(out, tt.wantOut) {
				t.Errorf("stdout missing %q:\n%s", tt.wantOut, out)
			}
			reqs := requests()
			if len(reqs) != 1 {
				t.Fatalf("server saw %d requests, want 1", len(reqs))
			}
			if reqs[0].Method != "POST" || reqs[0].Path != tt.wantPath {
				t.Errorf("request = %s %s, want POST %s", reqs[0].Method, reqs[0].Path, tt.wantPath)
			}
			for k, want := range tt.wantBody {
				if got := reqs[0].Body[k]; got != want {
					t.Errorf("body[%s] = %#v, want %#v (body %v)", k, got, want, reqs[0].Body)
				}
			}
		})
	}
}

// TestCommandSmoke_NoRequest covers commands that must fail or finish
// before any HTTP request is sent.
func TestCommandSmoke_NoRequest(t *testing.T) {
	t.Run("dry-run prints body without key", func(t *testing.T) {
		requests := setupMockClients(t, 200, `{}`)
		out, err := runRoot(t, "order", "place", "--symbol", "SBIN", "--exchange", "NSE", "--action", "BUY", "--quantity", "1", "--product", "CNC", "--dry-run")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out, smokeKey) || strings.Contains(out, "apikey") {
			t.Errorf("dry-run leaked the API key:\n%s", out)
		}
		if !strings.Contains(out, `"strategy": "openalgo-cli"`) {
			t.Errorf("dry-run body missing strategy default:\n%s", out)
		}
		if n := len(requests()); n != 0 {
			t.Errorf("dry-run sent %d requests", n)
		}
	})

	for _, args := range [][]string{
		{"order", "modify", "--orderid", "1", "--symbol", "SBIN", "--exchange", "NSE", "--action", "BUY", "--product", "CNC", "--pricetype", "SL", "--price", "781", "--quantity", "1", "--dry-run"},
		{"order", "place", "--symbol", "SBIN", "--exchange", "NSE", "--action", "BUY", "--quantity", "1", "--product", "CNC", "--pricetype", "sl-m", "--trigger-price", "0"},
		{"order", "place", "--symbol", "SBIN", "--exchange", "NSE", "--action", "HOLD", "--quantity", "1"},
		{"order", "place", "--exchange", "NSE", "--action", "BUY", "--quantity", "1"},
	} {
		t.Run(strings.Join(args[:2], " ")+" rejected", func(t *testing.T) {
			requests := setupMockClients(t, 200, `{}`)
			if _, err := runRoot(t, args...); exitCodeOf(err) != 1 {
				t.Errorf("args %v: err = %v, want a validation error", args, err)
			}
			if n := len(requests()); n != 0 {
				t.Errorf("sent %d requests despite a validation error", n)
			}
		})
	}
}

// With a damaged config.yaml the CLI does not guess to which server an order goes, and
// `profile switch` settles it.
func TestDamagedConfigSendsNothing(t *testing.T) {
	requests := setupMockClients(t, 200, `{"status":"success","orderid":"1"}`)
	t.Setenv("OPENALGO_API_KEY", "")
	for _, name := range []string{"default", "office"} {
		if err := config.SaveProfile(name, &config.Profile{APIKey: smokeKey}); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(t, filepath.Join(config.Dir(), "config.yaml"), "")

	place := []string{"order", "place", "--symbol", "SBIN", "--exchange", "NSE", "--action", "BUY", "--quantity", "1", "--product", "CNC"}
	if _, err := runRoot(t, place...); exitCodeOf(err) != 1 || !strings.Contains(err.Error(), "profile switch") || len(requests()) != 0 {
		t.Fatalf("err = %v after %d requests, want an error before anything is sent", err, len(requests()))
	}
	if out, err := runRoot(t, "version"); err != nil {
		t.Errorf("version: %v\n%s", err, out)
	}
	if out, stderr, err := runRootStderr(t, "profile", "list"); err != nil || strings.Contains(out, "(active)") || !strings.Contains(stderr, "profile switch") {
		t.Errorf("profile list: %v\n%s%s", err, out, stderr)
	}
	if _, err := runRoot(t, "profile", "switch", "office"); err != nil {
		t.Fatal(err)
	}
	if _, err := runRoot(t, place...); err != nil || len(requests()) != 1 {
		t.Errorf("after the switch: %v, %d requests", err, len(requests()))
	}
}

func TestCompletionSkipsAuth(t *testing.T) {
	isolateConfig(t)
	out, err := runRoot(t, cobra.ShellCompRequestCmd, "order", "place", "--exchange", "")
	if err != nil {
		t.Fatalf("completion failed without credentials: %v", err)
	}
	if !strings.Contains(out, "NSE") || !strings.Contains(out, "NFO") {
		t.Errorf("completion output missing exchanges:\n%s", out)
	}
}

// TestNewOperationRequests checks the exact request each portfolio, SIP,
// sector, charges and webhook command sends.
func TestNewOperationRequests(t *testing.T) {
	const (
		holdings  = `[{"symbol":"RELIANCE","weight":60},{"symbol":"INFY","exchange":"BSE","weight":40.5}]`
		wantHoldg = `"holdings":[{"symbol":"RELIANCE","weight":60},{"exchange":"BSE","symbol":"INFY","weight":40.5}]`
	)
	tests := []struct {
		args     []string
		method   string
		path     string
		wantBody string // JSON body without the API key; empty for GET
	}{
		{
			[]string{"account", "charges", "--symbol", "RELIANCE", "--exchange", "nse", "--action", "buy", "--product", "cnc", "--quantity", "50", "--price", "1350.05"},
			"POST", "/charges",
			`{"action":"BUY","exchange":"NSE","price":1350.05,"product":"CNC","quantity":50,"symbol":"RELIANCE"}`,
		},
		{[]string{"portfolio", "benchmarks"}, "GET", "/portfolio/benchmarks", ""},
		{
			[]string{"portfolio", "backtest", "--holdings", holdings, "--start-date", "2023-01-01", "--end-date", "2025-12-31", "--benchmark", "NIFTY", "--rebalance", "Quarterly", "--brokerage-pct", "0.001", "--charges", `{"brokerage":{"flat":10}}`},
			"POST", "/portfolio/backtest",
			`{"benchmark":"NIFTY","brokerage_pct":0.001,"charges":{"brokerage":{"flat":10}},"end_date":"2025-12-31",` + wantHoldg + `,"rebalance":"quarterly","start_date":"2023-01-01"}`,
		},
		{
			[]string{"portfolio", "tearsheet", "--holdings", holdings, "--start-date", "2023-01-01", "--end-date", "2025-12-31"},
			"POST", "/portfolio/tearsheet",
			`{"end_date":"2025-12-31",` + wantHoldg + `,"start_date":"2023-01-01"}`,
		},
		{
			[]string{"portfolio", "holdings", "--lookback-days", "730", "--benchmark", ""},
			"POST", "/portfolio/holdings",
			`{"benchmark":"","lookback_days":730}`,
		},
		{[]string{"sip", "frequencies"}, "GET", "/sip/frequencies", ""},
		{
			[]string{"sip", "backtest", "--symbol", "INFY", "--start-date", "2020-01-01", "--end-date", "2025-12-31", "--amount", "5000", "--brokerage-percent", "0.1", "--include-grids=false"},
			"POST", "/sip/backtest",
			`{"amount":5000,"brokerage_percent":0.1,"end_date":"2025-12-31","include_grids":false,"start_date":"2020-01-01","symbol":"INFY"}`,
		},
		{[]string{"sector", "options"}, "GET", "/sectorrotation/options", ""},
		{
			[]string{"sector", "rotation", "--benchmark", "nifty500", "--timeframe", "weekly", "--instruments", `[{"symbol":"INFY","exchange":"NSE"}]`},
			"POST", "/sectorrotation",
			`{"benchmark":"NIFTY500","instruments":[{"exchange":"NSE","symbol":"INFY"}],"timeframe":"weekly"}`,
		},
		{
			[]string{"slack", "notify", "--message", "SBIN filled"},
			"POST", "/slack/notify", `{"message":"SBIN filled"}`,
		},
		{
			[]string{"discord", "notify", "--message", "SBIN filled", "--wait-for-delivery=true"},
			"POST", "/discord/notify", `{"message":"SBIN filled","wait_for_delivery":true}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.args[0]+" "+tt.args[1], func(t *testing.T) {
			requests := setupMockClients(t, 200, `{"status":"success"}`)
			if _, err := runRoot(t, tt.args...); err != nil {
				t.Fatal(err)
			}
			reqs := requests()
			if len(reqs) != 1 {
				t.Fatalf("server saw %d requests, want 1", len(reqs))
			}
			got := reqs[0]
			if got.Method != tt.method || got.Path != "/api/v1"+tt.path {
				t.Errorf("request = %s %s, want %s /api/v1%s", got.Method, got.Path, tt.method, tt.path)
			}
			if tt.wantBody == "" {
				if got.Query.Get("apikey") != smokeKey {
					t.Error("GET request carries no API key")
				}
				return
			}
			if got.Body["apikey"] != smokeKey {
				t.Error("request body carries no API key")
			}
			delete(got.Body, "apikey")
			if body := marshal(t, got.Body); body != tt.wantBody {
				t.Errorf("body =\n  %s\nwant\n  %s", body, tt.wantBody)
			}
		})
	}
}

func TestPortfolioTearsheetWritesHTML(t *testing.T) {
	const html = "<!DOCTYPE html>\n<html><body>report</body></html>\n"
	args := []string{"portfolio", "tearsheet", "--holdings", `[{"symbol":"INFY","weight":1}]`, "--start-date", "2023-01-01", "--end-date", "2025-12-31"}

	setupMockClients(t, 200, html)
	out, err := runRoot(t, args...)
	if err != nil {
		t.Fatal(err)
	}
	if out != html {
		t.Errorf("stdout = %q, want the HTML unchanged", out)
	}

	setupMockClients(t, 422, `{"status":"error","message":"no history for INFY"}`)
	out, err = runRoot(t, args...)
	if exitCodeOf(err) != 1 || out != "" {
		t.Errorf("exit %d, stdout %q; want 1 and nothing, so a redirected report is not an error page", exitCodeOf(err), out)
	}
}

func TestNewOperationCSV(t *testing.T) {
	tests := []struct {
		args     []string
		response string
		want     string
	}{
		{
			[]string{"account", "charges", "--symbol", "SBIN", "--exchange", "NSE", "--action", "BUY", "--product", "CNC", "--quantity", "1", "--price", "800", "--csv"},
			`{"status":"success","data":{"symbol":"SBIN","exchange":"NSE","product":"CNC","action":"BUY","quantity":1,"price":800.0,"segment":"Equity delivery","trade_value":800.0,"charges":{"total":1.05,"brokerage":0.0,"taxes":{"gst":0.01,"stt":1.0,"stamp_duty":0.12},"other_charges":{"transaction":0.02,"clearing":0.0,"ipft":0.0,"sebi_turnover":0.0}}}}`,
			"symbol,exchange,product,action,quantity,price,segment,trade_value,charges.total,charges.brokerage,charges.taxes.gst,charges.taxes.stt,charges.taxes.stamp_duty,charges.other_charges.transaction,charges.other_charges.clearing,charges.other_charges.ipft,charges.other_charges.sebi_turnover\n" +
				"SBIN,NSE,CNC,BUY,1,800.0,Equity delivery,800.0,1.05,0.0,0.01,1.0,0.12,0.02,0.0,0.0,0.0\n",
		},
		{
			[]string{"sip", "backtest", "--symbol", "INFY", "--start-date", "2024-01-01", "--end-date", "2024-12-31", "--amount", "5000", "--csv"},
			`{"status":"success","headline":{"xirr":0.1},"yearly":[{"year":2024,"invested_during_year":55000.0,"invested_to_date":60000.0,"value":64000.5,"gain":4000.5,"change":4000.5}]}`,
			"year,invested_during_year,invested_to_date,value,gain,change\n2024,55000.0,60000.0,64000.5,4000.5,4000.5\n",
		},
		{
			[]string{"portfolio", "holdings", "--csv"},
			`{"status":"success","summary":{"holdings":[{"symbol":"INFY","exchange":"NSE","quantity":2.0,"average_price":0.0,"last_price":1500.0,"invested":0.0,"current":3000.0,"pnl":10.0,"pnl_pct":null,"weight":1.0,"product":"CNC"}]},"analysis":null,"analysis_error":"no history"}`,
			"symbol,exchange,quantity,average_price,last_price,invested,current,pnl,pnl_pct,weight,product\nINFY,NSE,2.0,0.0,1500.0,0.0,3000.0,10.0,,1.0,CNC\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.args[0]+" "+tt.args[1], func(t *testing.T) {
			setupMockClients(t, 200, tt.response)
			out, err := runRoot(t, tt.args...)
			if err != nil {
				t.Fatal(err)
			}
			if out != tt.want {
				t.Errorf("csv =\n%s\nwant\n%s", out, tt.want)
			}
		})
	}
}

// TestUnknownExchangeIsSent: an exchange the CLI has never heard of goes to
// the server, which decides. Closed lists still fail locally.
func TestUnknownExchangeIsSent(t *testing.T) {
	for _, args := range [][]string{
		{"order", "place", "--symbol", "AAA", "--exchange", "NEWEX", "--action", "BUY", "--quantity", "1", "--product", "CNC"},
		{"data", "quote", "--symbol", "AAA", "--exchange", "NEWEX"},
		{"symbol", "expiry", "--symbol", "AAA", "--exchange", "NEWEX", "--instrumenttype", "options"},
		{"option", "greeks", "--symbol", "AAA", "--exchange", "NEWEX"},
		{"account", "charges", "--symbol", "AAA", "--exchange", "NEWEX", "--action", "BUY", "--product", "CNC", "--quantity", "1", "--price", "1"},
		{"sip", "backtest", "--symbol", "AAA", "--exchange", "NEWEX", "--start-date", "2024-01-01", "--end-date", "2024-12-31", "--amount", "10"},
	} {
		t.Run(strings.Join(args[:2], " "), func(t *testing.T) {
			requests := setupMockClients(t, 200, `{"status":"success"}`)
			if _, err := runRoot(t, args...); err != nil {
				t.Fatal(err)
			}
			if reqs := requests(); len(reqs) != 1 || reqs[0].Body["exchange"] != "NEWEX" {
				t.Errorf("requests = %+v, want one with exchange NEWEX", reqs)
			}
		})
	}
	t.Run("instruments query", func(t *testing.T) {
		requests := setupMockClients(t, 200, `{"status":"success"}`)
		if _, err := runRoot(t, "symbol", "instruments", "--exchange", "NEWEX"); err != nil {
			t.Fatal(err)
		}
		if reqs := requests(); len(reqs) != 1 || reqs[0].Query.Get("exchange") != "NEWEX" {
			t.Errorf("requests = %+v, want one with exchange NEWEX", reqs)
		}
	})
}

// TestTimeoutSelection: a slow operation gets its own timeout, unless the
// user passed --timeout, even with the value that is the default elsewhere.
func TestTimeoutSelection(t *testing.T) {
	const untouched = 5 * time.Second // what setupMockClients configures
	tests := []struct {
		name string
		args []string
		want time.Duration
	}{
		{"slow operation", []string{"sector", "rotation"}, 180 * time.Second},
		{"slow operation, explicit default", []string{"sector", "rotation", "--timeout", "30"}, 30 * time.Second},
		{"slow operation, explicit value", []string{"sector", "rotation", "--timeout", "240"}, 240 * time.Second},
		{"fast operation", []string{"account", "funds"}, untouched},
		{"fast operation, explicit default", []string{"account", "funds", "--timeout", "30"}, 30 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupMockClients(t, 200, `{"status":"success"}`)
			if _, err := runRoot(t, tt.args...); err != nil {
				t.Fatal(err)
			}
			if apiClient.HTTP.Timeout != tt.want {
				t.Errorf("timeout = %s, want %s", apiClient.HTTP.Timeout, tt.want)
			}
		})
	}
	// Counted in nanoseconds, the first of the large ones is a time in the past and the
	// other a third of a second, after which an order would end as unknown.
	for _, seconds := range []string{"0", "-5", "9223372037", "18446744074"} {
		t.Run(seconds+" is rejected", func(t *testing.T) {
			requests := setupMockClients(t, 200, `{}`)
			if _, err := runRoot(t, "sector", "rotation", "--timeout", seconds); err == nil || !strings.Contains(err.Error(), "--timeout") {
				t.Errorf("the error is %v", err)
			}
			if n := len(requests()); n != 0 {
				t.Errorf("sent %d requests", n)
			}
		})
	}
	t.Run("the longest", func(t *testing.T) {
		setupMockClients(t, 200, `{"status":"success"}`)
		if _, err := runRoot(t, "account", "funds", "--timeout", "9223372036"); err != nil || apiClient.HTTP.Timeout <= 0 {
			t.Errorf("timeout = %s, error %v", apiClient.HTTP.Timeout, err)
		}
	})
}

// TestSlowOperationSentOnceOn504: a proxy that gave up on a slow operation
// must not make the CLI start it again.
func TestSlowOperationSentOnceOn504(t *testing.T) {
	requests := setupMockClients(t, 504, "")
	if _, err := runRoot(t, "sector", "rotation"); exitCodeOf(err) != 1 {
		t.Fatalf("err = %v, want exit code 1", err)
	}
	if n := len(requests()); n != 1 {
		t.Errorf("sent %d requests, want 1", n)
	}
}

// TestNotificationFailures: a send that the server answered with an error is
// a definite failure; a bare 502 is not. Orders stay strict in both cases.
func TestNotificationFailures(t *testing.T) {
	const refused = `{"status":"error","message":"Slack did not answer in time. Try again shortly."}`
	place := []string{"order", "place", "--symbol", "SBIN", "--exchange", "NSE", "--action", "BUY", "--quantity", "1", "--product", "CNC"}
	tests := []struct {
		name        string
		args        []string
		response    string
		wantUnknown bool
	}{
		{"slack with error body", []string{"slack", "notify", "--message", "hi"}, refused, false},
		{"discord with error body", []string{"discord", "notify", "--message", "hi"}, refused, false},
		{"telegram with error body", []string{"telegram", "notify", "--username", "admin", "--message", "hi"}, refused, false},
		{"whatsapp with error body", []string{"whatsapp", "notify", "--self", "--message", "hi"}, refused, false},
		{"slack without error body", []string{"slack", "notify", "--message", "hi"}, "bad gateway", true},
		{"order with error body", place, refused, true},
		{"order without error body", place, "bad gateway", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requests := setupMockClients(t, 502, tt.response)
			_, err := runRoot(t, tt.args...)
			if exitCodeOf(err) != 1 {
				t.Fatalf("err = %v, want exit code 1", err)
			}
			if got := strings.Contains(err.Error(), "outcome unknown"); got != tt.wantUnknown {
				t.Errorf("error = %q, outcome unknown = %v, want %v", err, got, tt.wantUnknown)
			}
			if n := len(requests()); n != 1 {
				t.Errorf("sent %d requests, want 1: a send is never repeated on a 5xx", n)
			}
		})
	}
}

// A login page with status 200 must not end with exit code 0, neither for an order
// nor for the ping that scripts use to test the connection.
func TestWebPageIsNoAnswer(t *testing.T) {
	const page = "<!DOCTYPE html><html><title>Sign in</title></html>"
	tests := []struct {
		args    []string
		unknown bool
	}{
		{[]string{"order", "place", "--symbol", "SBIN", "--exchange", "NSE", "--action", "BUY", "--quantity", "1", "--product", "CNC"}, true},
		{[]string{"api", "POST", "/placeorder", "--body", `{"symbol":"SBIN"}`}, true},
		{[]string{"ping", "--quiet"}, false},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args[:2], " "), func(t *testing.T) {
			setupMockClients(t, 200, page)
			t.Setenv("OPENALGO_HOST", apiClient.BaseURL) // api takes the host from the config
			stdout, err := runRoot(t, tt.args...)
			if exitCodeOf(err) != 1 || stdout != "" {
				t.Fatalf("err = %v, stdout = %q, want exit code 1 and no output", err, stdout)
			}
			if got := strings.Contains(err.Error(), "outcome unknown"); got != tt.unknown {
				t.Errorf("err = %v, outcome unknown = %v, want %v", err, got, tt.unknown)
			}
		})
	}
}

func TestQueuedOrderNote(t *testing.T) {
	const queued = `{"status":"success","message":"Order queued for approval in Action Center","mode":"semi_auto","pending_order_id":42}`
	place := []string{"order", "place", "--symbol", "SBIN", "--exchange", "NSE", "--action", "BUY", "--quantity", "1", "--product", "CNC"}
	tests := []struct {
		name     string
		args     []string
		response string
		wantNote bool
	}{
		{"queued", place, queued, true},
		{"queued basket", []string{"order", "basket", "--orders", `[{"symbol":"SBIN","exchange":"NSE","action":"BUY","quantity":1}]`}, queued, true},
		{"queued, quiet", append([]string{"--quiet"}, place...), queued, false},
		{"placed", place, `{"status":"success","orderid":"250408000989443"}`, false},
		{"dry run", append([]string{"--dry-run"}, place...), queued, false},
		{"read-only operation", []string{"account", "funds"}, queued, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupMockClients(t, 200, tt.response)
			args := tt.args
			if args[0] == "--dry-run" { // --dry-run is not a global flag
				args = append(append([]string{}, args[1:]...), args[0])
			}
			stdout, stderr, err := runRootStderr(t, args...)
			if err != nil {
				t.Fatal(err)
			}
			if !tt.wantNote {
				if stderr != "" {
					t.Errorf("stderr = %q, want nothing", stderr)
				}
				return
			}
			if strings.Count(stderr, "\n") != 1 || !strings.Contains(stderr, "not placed") || !strings.Contains(stderr, "42") {
				t.Errorf("stderr = %q, want one line saying the order is not placed, with its id", stderr)
			}
			if !strings.Contains(stdout, `"pending_order_id": 42`) || strings.Contains(stdout, "not placed") {
				t.Errorf("stdout must stay the server's reply:\n%s", stdout)
			}
		})
	}
}

// TestQueuedOrderNote_RawAPI: an order sent with `openalgo api` can be queued
// too, and the reply is just as easy to take for a placed order.
func TestQueuedOrderNote_RawAPI(t *testing.T) {
	setupMockClients(t, 200, `{"status":"success","mode":"semi_auto","pending_order_id":42}`)
	t.Setenv("OPENALGO_HOST", apiClient.BaseURL) // api takes the host from the config
	args := []string{"api", "POST", "/placeorder", "--body", `{"symbol":"SBIN"}`}
	stdout, stderr, err := runRootStderr(t, args...)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(stderr, "\n") != 1 || !strings.Contains(stderr, "not placed") || !strings.Contains(stderr, "42") {
		t.Errorf("stderr = %q, want one line saying the order is not placed, with its id", stderr)
	}
	if !strings.Contains(stdout, `"pending_order_id": 42`) {
		t.Errorf("stdout must stay the server's reply:\n%s", stdout)
	}
	if _, stderr, _ := runRootStderr(t, append(args, "--quiet")...); stderr != "" {
		t.Errorf("--quiet: stderr = %q, want nothing", stderr)
	}
}

// A stop written as a standing order at MARKET may never trade behind some brokers.
func TestMarketGTTNote(t *testing.T) {
	order := []string{"--symbol", "SBIN", "--exchange", "NSE", "--action", "SELL", "--product", "CNC", "--quantity", "1", "--triggerprice-sl", "740"}
	with := func(base []string, more ...string) []string { return append(append(base, order...), more...) }
	place := func(more ...string) []string { return with([]string{"gtt", "place"}, more...) }
	tests := []struct {
		name string
		args []string
		want bool
	}{
		{"place at market", place("--trigger-type", "single", "--price", "0", "--pricetype", "market"), true},
		{"dry run", place("--trigger-type", "SINGLE", "--price", "0", "--pricetype", "MARKET", "--dry-run"), true},
		{"modify to market", with([]string{"gtt", "modify", "--trigger-id", "1"}, "--trigger-type", "SINGLE", "--price", "0", "--pricetype", "MARKET"), true},
		{"quiet", place("--trigger-type", "SINGLE", "--price", "0", "--pricetype", "MARKET", "--quiet"), false},
		{"limit", place("--trigger-type", "SINGLE", "--price", "739", "--pricetype", "LIMIT"), false},
		{"no price type means limit", place("--trigger-type", "SINGLE", "--price", "739"), false},
		{"pair", place("--trigger-type", "OCO", "--price", "0", "--pricetype", "MARKET", "--stoploss", "739", "--triggerprice-tg", "860", "--target", "861"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupMockClients(t, 200, `{"status":"success","trigger_id":"1"}`)
			stdout, stderr, err := runRootStderr(t, tt.args...)
			if err != nil {
				t.Fatal(err)
			}
			if !tt.want {
				if stderr != "" {
					t.Errorf("stderr = %q, want nothing", stderr)
				}
				return
			}
			if strings.Count(stderr, "\n") != 1 || !strings.Contains(stderr, "may not trade") || !strings.Contains(stderr, "LIMIT") {
				t.Errorf("stderr = %q, want one line that names the safer way", stderr)
			}
			if strings.Contains(stdout, "may not trade") {
				t.Errorf("stdout must stay the server's reply:\n%s", stdout)
			}
		})
	}
}

// A change of the price alone also sends disclosed quantity 0, which can show the
// whole order to the market.
func TestDisclosedQuantityNote(t *testing.T) {
	modify := []string{"order", "modify", "--orderid", "1", "--symbol", "SBIN", "--exchange", "NSE", "--action", "BUY", "--product", "CNC", "--quantity", "5000", "--pricetype", "LIMIT", "--price", "780"}
	for _, tt := range []struct {
		more []string
		want bool
	}{
		{nil, true},
		{[]string{"--dry-run"}, true},
		{[]string{"--quiet"}, false},
		{[]string{"--disclosed-quantity", "500"}, false},
		{[]string{"--disclosed-quantity", "0"}, false},
	} {
		setupMockClients(t, 200, `{"status":"success","orderid":"1"}`)
		_, stderr, err := runRootStderr(t, append(append([]string{}, modify...), tt.more...)...)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(stderr, "disclosed quantity 0 is sent"); got != tt.want || !tt.want && stderr != "" {
			t.Errorf("%v: stderr = %q, want the note: %v", tt.more, stderr, tt.want)
		}
	}
}

func TestLimitPriceRule(t *testing.T) {
	place := []string{"order", "place", "--symbol", "SBIN", "--exchange", "NSE", "--action", "BUY", "--quantity", "1", "--product", "CNC"}
	modify := []string{"order", "modify", "--orderid", "1", "--symbol", "SBIN", "--exchange", "NSE", "--action", "BUY", "--product", "CNC", "--quantity", "1"}
	gtt := []string{"gtt", "place", "--symbol", "SBIN", "--exchange", "NSE", "--action", "SELL", "--product", "CNC", "--quantity", "1", "--triggerprice-sl", "740"}
	option := []string{"option", "order", "--underlying", "NIFTY", "--exchange", "NSE_INDEX", "--expiry-date", "27OCT26", "--offset", "ATM", "--option-type", "CE", "--action", "BUY", "--quantity", "65", "--product", "NRML"}
	legs := []string{"option", "multi-order", "--underlying", "NIFTY", "--exchange", "NSE_INDEX", "--expiry-date", "27OCT26", "--legs"}
	with := func(base []string, more ...string) []string { return append(append([]string{}, base...), more...) }

	tests := []struct {
		name    string
		args    []string
		wantErr []string // substrings of the error; empty when the order is sent
	}{
		{"limit without price", with(place, "--pricetype", "limit"), []string{"--price", "LIMIT"}},
		{"limit with price 0", with(place, "--pricetype", "LIMIT", "--price", "0"), []string{"--price", "LIMIT"}},
		{"limit with price", with(place, "--pricetype", "LIMIT", "--price", "780.5"), nil},
		{"stop-limit without price", with(place, "--pricetype", "SL", "--trigger-price", "780"), []string{"--price", "SL"}},
		{"stop-market needs no price", with(place, "--pricetype", "SL-M", "--trigger-price", "780"), nil},
		{"market needs no price", place, nil},
		{"smart", []string{"order", "smart", "--symbol", "SBIN", "--exchange", "NSE", "--action", "BUY", "--quantity", "0", "--position-size", "5", "--pricetype", "LIMIT"}, []string{"--price"}},
		{"split", []string{"order", "split", "--symbol", "SBIN", "--exchange", "NSE", "--action", "BUY", "--quantity", "10", "--splitsize", "5", "--pricetype", "LIMIT"}, []string{"--price"}},
		{"modify to price 0", with(modify, "--pricetype", "LIMIT", "--price", "0"), []string{"--price"}},
		{"modify to market", with(modify, "--pricetype", "MARKET", "--price", "0"), nil},
		{"option order", with(option, "--pricetype", "LIMIT"), []string{"--price"}},
		{"basket item", []string{"order", "basket", "--orders", `[{"symbol":"SBIN","exchange":"NSE","action":"BUY","quantity":1},{"symbol":"INFY","exchange":"NSE","action":"BUY","quantity":1,"pricetype":"LIMIT"}]`}, []string{"--orders", "item 2", "INFY", "LIMIT"}},
		{"basket item with a text price", []string{"order", "basket", "--orders", `[{"symbol":"INFY","exchange":"NSE","action":"BUY","quantity":"1","pricetype":"LIMIT","price":"1500"}]`}, nil},
		{"basket item priced NaN", []string{"order", "basket", "--orders", `[{"symbol":"INFY","exchange":"NSE","action":"BUY","quantity":1,"pricetype":"LIMIT","price":"NaN"}]`}, []string{"--orders", "item 1", "INFY", "LIMIT"}},
		{"basket item priced Inf", []string{"order", "basket", "--orders", `[{"symbol":"INFY","exchange":"NSE","action":"BUY","quantity":1,"pricetype":"LIMIT","price":"Inf"}]`}, []string{"--orders", "item 1", "INFY", "LIMIT"}},
		{"basket stop without a trigger", []string{"order", "basket", "--orders", `[{"symbol":"SBIN","exchange":"NSE","action":"BUY","quantity":1},{"symbol":"SBIN","exchange":"NSE","action":"SELL","quantity":1,"pricetype":"sl-m"}]`, "--dry-run"}, []string{"--orders", "item 2", "SBIN", "trigger_price", "SL-M"}},
		{"basket stop-limit with trigger 0", []string{"order", "basket", "--orders", `[{"symbol":"SBIN","exchange":"NSE","action":"SELL","quantity":1,"pricetype":"SL","price":700,"trigger_price":0}]`}, []string{"--orders", "item 1", "trigger_price", "SL"}},
		{"basket stop with a trigger", []string{"order", "basket", "--orders", `[{"symbol":"SBIN","exchange":"NSE","action":"SELL","quantity":1,"pricetype":"SL-M","trigger_price":"700.5"}]`}, nil},
		{"option leg without a trigger", with(legs, `[{"offset":"OTM2","option_type":"CE","action":"SELL","quantity":65,"pricetype":"SL-M"}]`), []string{"--legs", "item 1", "OTM2 CE", "trigger_price"}},
		{"option leg", with(legs, `[{"offset":"OTM2","option_type":"CE","action":"BUY","quantity":65,"pricetype":"SL","price":0,"trigger_price":10}]`), []string{"--legs", "item 1", "OTM2 CE", "SL"}},
		{"option leg at market", with(legs, `[{"offset":"OTM2","option_type":"CE","action":"BUY","quantity":65}]`), nil},
		// GTT child orders are LIMIT unless told otherwise, and OCO takes its
		// prices from --stoploss and --target.
		{"gtt single, default price type", with(gtt, "--trigger-type", "SINGLE", "--price", "0"), []string{"--price", "LIMIT"}},
		{"gtt single at market", with(gtt, "--trigger-type", "SINGLE", "--price", "0", "--pricetype", "MARKET"), nil},
		{"gtt oco", with(gtt, "--trigger-type", "OCO", "--price", "0", "--stoploss", "739", "--triggerprice-tg", "860", "--target", "861"), nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requests := setupMockClients(t, 200, `{"status":"success","orderid":"1"}`)
			_, err := runRoot(t, tt.args...)
			if len(tt.wantErr) == 0 {
				if err != nil || len(requests()) != 1 {
					t.Errorf("err = %v with %d requests, want the order sent", err, len(requests()))
				}
				return
			}
			if exitCodeOf(err) != 1 || len(requests()) != 0 {
				t.Fatalf("err = %v with %d requests, want a local error", err, len(requests()))
			}
			for _, w := range tt.wantErr {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not mention %q", err, w)
				}
			}
		})
	}
}

// TestLimitPriceRule_Stdin: the items are checked on the parsed body, so a
// list piped to stdin is read once and still reaches the server.
func TestLimitPriceRule_Stdin(t *testing.T) {
	old := stdinReader
	t.Cleanup(func() { stdinReader = old })
	stdinReader = strings.NewReader(`[{"symbol":"INFY","exchange":"NSE","action":"BUY","quantity":1,"pricetype":"LIMIT","price":1500}]`)
	requests := setupMockClients(t, 200, `{"status":"success"}`)
	if _, err := runRoot(t, "order", "basket", "--orders", "-"); err != nil {
		t.Fatal(err)
	}
	if reqs := requests(); len(reqs) != 1 || len(reqs[0].Body["orders"].([]any)) != 1 {
		t.Errorf("requests = %+v, want one with the piped order", reqs)
	}
}
