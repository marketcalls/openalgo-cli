package client

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/config"
)

const testKey = "test-api-key-0123456789abcdef"

func testClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return &Client{
		HTTP:      &http.Client{Timeout: 5 * time.Second},
		BaseURL:   srv.URL + "/api/v1",
		APIKey:    testKey,
		UserAgent: "openalgo-cli/test",
	}
}

// captureStderr runs fn with os.Stderr redirected to a pipe and returns what
// was written. The client writes debug/verbose output straight to os.Stderr.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	done := make(chan string)
	go func() {
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, r)
		done <- buf.String()
	}()
	fn()
	_ = w.Close()
	os.Stderr = old
	return <-done
}

func TestPostInjectsAPIKeyInBody(t *testing.T) {
	var gotBody map[string]any
	var gotPath, gotContentType, gotUA string
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotContentType = r.Header.Get("Content-Type")
		gotUA = r.Header.Get("User-Agent")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		if r.URL.Query().Get("apikey") != "" {
			t.Error("apikey must not be sent in the query for POST")
		}
		_, _ = w.Write([]byte(`{"status":"success","orderid":"123"}`))
	})

	_, err := c.Post("/placeorder", map[string]any{"symbol": "RELIANCE", "quantity": 1})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotPath != "/api/v1/placeorder" {
		t.Errorf("path = %q", gotPath)
	}
	if gotBody["apikey"] != testKey {
		t.Errorf("apikey not injected into body: %v", gotBody)
	}
	if gotBody["symbol"] != "RELIANCE" {
		t.Errorf("caller fields lost: %v", gotBody)
	}
	if gotContentType != "application/json" {
		t.Errorf("Content-Type = %q", gotContentType)
	}
	if gotUA != "openalgo-cli/test" {
		t.Errorf("User-Agent = %q", gotUA)
	}
}

func TestPostWithoutBodySendsAPIKeyObject(t *testing.T) {
	var gotBody map[string]any
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_, _ = w.Write([]byte(`{"status":"success","data":{}}`))
	})
	if _, err := c.Post("/funds", nil); err != nil {
		t.Fatal(err)
	}
	if len(gotBody) != 1 || gotBody["apikey"] != testKey {
		t.Errorf("body = %v, want only apikey", gotBody)
	}
}

func TestPostDoesNotMutateCallerBody(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"success"}`))
	})
	body := map[string]any{"symbol": "SBIN"}
	_, _ = c.Post("/placeorder", body)
	if _, ok := body["apikey"]; ok {
		t.Error("caller's body map was modified; dry-run output could leak the key")
	}
}

func TestPostKeepsExplicitAPIKey(t *testing.T) {
	var gotBody map[string]any
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_, _ = w.Write([]byte(`{"status":"success"}`))
	})
	_, _ = c.Post("/ping", map[string]any{"apikey": "other"})
	if gotBody["apikey"] != "other" {
		t.Errorf("explicit apikey overwritten: %v", gotBody["apikey"])
	}
}

func TestGetInjectsAPIKeyInQuery(t *testing.T) {
	var gotKey, gotExchange, gotMethod string
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotKey = r.URL.Query().Get("apikey")
		gotExchange = r.URL.Query().Get("exchange")
		if r.ContentLength > 0 {
			t.Error("GET must not carry a body")
		}
		_, _ = w.Write([]byte(`{"status":"success","data":[]}`))
	})

	_, err := c.Get("/instruments", map[string][]string{"exchange": {"NSE"}})
	if err != nil {
		t.Fatal(err)
	}
	if gotMethod != "GET" {
		t.Errorf("method = %s", gotMethod)
	}
	if gotKey != testKey {
		t.Errorf("apikey query = %q", gotKey)
	}
	if gotExchange != "NSE" {
		t.Errorf("exchange query = %q", gotExchange)
	}
}

func TestRawRequestAppendsQuery(t *testing.T) {
	var gotQuery string
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		_, _ = w.Write([]byte(`{"status":"success"}`))
	})
	_, err := c.RawRequest("GET", c.BaseURL+"/instruments?exchange=NSE", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gotQuery, "exchange=NSE") || !strings.Contains(gotQuery, "apikey=") {
		t.Errorf("query = %q, want both exchange and apikey", gotQuery)
	}
}

func TestSuccessReturnsBody(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"success","data":{"broker":"broker1","message":"pong"}}`))
	})
	data, err := c.Post("/ping", nil)
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Data struct {
			Broker string `json:"broker"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	if m.Data.Broker != "broker1" {
		t.Errorf("broker = %q", m.Data.Broker)
	}
}

func TestNonJSONPassthrough(t *testing.T) {
	csvBody := "symbol,exchange\nRELIANCE,NSE\n"
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/csv")
		_, _ = w.Write([]byte(csvBody))
	})
	data, err := c.Get("/instruments", map[string][]string{"format": {"csv"}})
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != csvBody {
		t.Errorf("body = %q, want verbatim CSV", string(data))
	}
}

func TestErrorEnvelope400(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		_, _ = w.Write([]byte(`{"status":"error","message":"Invalid symbol"}`))
	})

	_, err := c.Post("/placeorder", map[string]any{"symbol": "NOPE"})
	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("expected *APIError, got %T (%v)", err, err)
	}
	if apiErr.StatusCode != 400 || apiErr.Message != "Invalid symbol" {
		t.Errorf("got %d %q", apiErr.StatusCode, apiErr.Message)
	}
	if apiErr.ExitCode() != ExitAPIError {
		t.Errorf("exit code = %d, want %d", apiErr.ExitCode(), ExitAPIError)
	}
	if apiErr.Method != "POST" || apiErr.Path != "/api/v1/placeorder" {
		t.Errorf("method/path = %s %s", apiErr.Method, apiErr.Path)
	}
	if apiErr.Hint() == "" {
		t.Error("expected a hint for 400")
	}
}

func TestAuthErrorsExitCode2(t *testing.T) {
	for _, status := range []int{401, 403} {
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"status":"error","message":"Invalid openalgo apikey"}`))
		})
		_, err := c.Post("/funds", nil)
		apiErr, ok := err.(*APIError)
		if !ok {
			t.Fatalf("%d: expected *APIError, got %T", status, err)
		}
		if apiErr.ExitCode() != ExitAuthError {
			t.Errorf("%d: exit code = %d, want %d", status, apiErr.ExitCode(), ExitAuthError)
		}
		if !strings.Contains(apiErr.Hint(), "profile login") {
			t.Errorf("%d: hint = %q", status, apiErr.Hint())
		}
	}
}

// TestRefusedHintNamesTheRightCause uses the messages the server really sends.
// A 401 is always about the key. A 403 "Invalid openalgo apikey" is sent both
// for a wrong key and for an ended broker session. Other 403s are neither.
func TestRefusedHintNamesTheRightCause(t *testing.T) {
	const (
		broker = "broker login"
		key    = "profile login"
		semi   = "Semi-Auto mode is on"
	)
	tests := []struct {
		name    string
		status  int
		body    string
		want    []string // in this order
		notWant []string
	}{
		{"wrong key or ended session", 403, `{"status":"error","message":"Invalid openalgo apikey"}`, []string{broker, key, "openalgo doctor"}, []string{semi}},
		{"same, plain text reply", 403, "Invalid openalgo apikey\n", []string{broker, key}, []string{semi}},
		{"key in sandbox mode", 403, `{"status":"error","message":"Invalid API key","mode":"analyze"}`, []string{broker, key}, []string{semi}},
		{"key on an operation without a broker", 401, `{"status":"error","message":"Invalid or missing API key"}`, []string{key}, []string{broker, semi}},
		{"key on option greeks", 401, `{"status":"error","message":"Invalid openalgo apikey"}`, []string{key}, []string{broker, semi}},
		{"no session for a backtest", 403, `{"status":"error","message":"No broker session for source='api'."}`, []string{broker}, []string{key, semi}},
		{"no session for sector rotation", 403, `{"status":"error","message":"Broker API needs an active broker login. Log in to your broker, or switch the data source to Historify."}`, []string{broker}, []string{key, semi}},
		{"cancel in Semi-Auto", 403, `{"status":"error","message":"Cancel order operation is not allowed in Semi-Auto mode. Please switch to Auto mode to cancel orders."}`, []string{semi}, []string{broker, key}},
		{"analyzer switch in Semi-Auto", 403, `{"status":"error","message":"Analyzer mode cannot be switched through the API while Semi-Auto mode is on. Switch it yourself from the top bar in OpenAlgo."}`, []string{semi}, []string{broker, key}},
		{"blocked address", 403, "Access Denied: Your IP has been banned", []string{"message"}, []string{broker, key, semi}},
		{"feature turned off", 403, `{"status":"error","message":"Broadcast is disabled"}`, []string{"message"}, []string{broker, key, semi}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			})
			_, err := c.Post("/funds", nil)
			apiErr, ok := err.(*APIError)
			if !ok {
				t.Fatalf("expected *APIError, got %T (%v)", err, err)
			}
			if apiErr.ExitCode() != ExitAuthError {
				t.Errorf("exit code = %d, want %d", apiErr.ExitCode(), ExitAuthError)
			}
			hint, from := apiErr.Hint(), 0
			for _, want := range tt.want {
				i := strings.Index(hint[from:], want)
				if i < 0 {
					t.Fatalf("hint = %q, want %q in the order %q", hint, want, tt.want)
				}
				from += i
			}
			for _, bad := range tt.notWant {
				if strings.Contains(hint, bad) {
					t.Errorf("hint = %q, must not mention %q", hint, bad)
				}
			}
		})
	}
}

// TestStatusErrorIn200 covers OpenAlgo endpoints that report failures with
// HTTP 200 and {"status":"error"}: the CLI must still exit non-zero.
func TestStatusErrorIn200(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"error","message":"Order not found"}`))
	})
	_, err := c.Post("/orderstatus", map[string]any{"orderid": "1"})
	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("expected *APIError, got %T (%v)", err, err)
	}
	if apiErr.Message != "Order not found" {
		t.Errorf("message = %q", apiErr.Message)
	}
	if apiErr.ExitCode() != ExitAPIError {
		t.Errorf("exit code = %d", apiErr.ExitCode())
	}
}

func TestHTMLErrorGetsHostHint(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(404)
		_, _ = w.Write([]byte("<!DOCTYPE html><html><body>Not Found</body></html>"))
	})
	_, err := c.Post("/ping", nil)
	apiErr := err.(*APIError)
	if apiErr.Message != "Not Found" {
		t.Errorf("message = %q, want status text instead of HTML", apiErr.Message)
	}
	if !strings.Contains(apiErr.Hint(), "doctor") {
		t.Errorf("hint = %q", apiErr.Hint())
	}
}

func TestRetryReadOn5xx(t *testing.T) {
	var attempts atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) < 2 {
			w.WriteHeader(503)
			_, _ = w.Write([]byte(`{"status":"error","message":"busy"}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"success"}`))
	})
	if _, err := c.Post("/funds", nil); err != nil {
		t.Fatalf("expected success after retry, got %v", err)
	}
	if got := attempts.Load(); got != 2 {
		t.Errorf("attempts = %d, want 2", got)
	}
}

// TestNoRetryWriteOn5xx guards against duplicate orders: OpenAlgo has no
// idempotency key, so a 5xx on a mutating call must never be replayed.
func TestNoRetryWriteOn5xx(t *testing.T) {
	var attempts atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(500)
		_, _ = w.Write([]byte(`{"status":"error","message":"broker timeout"}`))
	})
	_, err := c.DoWrite("POST", "/placeorder", nil, map[string]any{"symbol": "SBIN"})
	if err == nil {
		t.Fatal("expected error")
	}
	if got := attempts.Load(); got != 1 {
		t.Errorf("attempts = %d, want 1 (no retry for writes)", got)
	}
}

func TestRawRequestNoRetryOn5xx(t *testing.T) {
	var attempts atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(502)
	})
	_, _ = c.RawRequest("POST", c.BaseURL+"/placeorder", nil)
	if got := attempts.Load(); got != 1 {
		t.Errorf("attempts = %d, want 1", got)
	}
}

// `openalgo api` with an operation that only reads places nothing, so its failure
// must not send anybody to the order book.
func TestRawReadIsNoOrder(t *testing.T) {
	var attempts atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(500)
	})
	_, err := c.RawRead("POST", c.BaseURL+"/quotes", nil)
	apiErr, ok := err.(*APIError)
	if !ok || strings.Contains(apiErr.Message, "unknown") || strings.Contains(apiErr.Hint(), "order list") || attempts.Load() != 1 {
		t.Errorf("got %T %v after %d attempts", err, err, attempts.Load())
	}
}

// TestSlowOpNotRepeatedAfter504: a gateway that gave up on a slow operation
// must not make the server start it again. Other reads are still retried.
func TestSlowOpNotRepeatedAfter504(t *testing.T) {
	tests := []struct {
		name   string
		slowOp bool
		status int
		want   int32
	}{
		{"slow operation, 504", true, 504, 1},
		{"slow operation, 503", true, 503, 2},
		{"other read, 504", false, 504, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var attempts atomic.Int32
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				if attempts.Add(1) == 1 {
					w.WriteHeader(tt.status)
					return
				}
				_, _ = w.Write([]byte(`{"status":"success"}`))
			})
			c.SlowOp = tt.slowOp
			_, err := c.Post("/portfolio/backtest", nil)
			if got := attempts.Load(); got != tt.want {
				t.Errorf("attempts = %d, want %d", got, tt.want)
			}
			if tt.want > 1 {
				if err != nil {
					t.Errorf("err = %v, want success after a retry", err)
				}
				return
			}
			apiErr, ok := err.(*APIError)
			if !ok || !strings.Contains(apiErr.Hint(), "proxy") {
				t.Errorf("got %T %v, want a hint about the proxy", err, err)
			}
		})
	}
}

// TestReadTimeout: a server that was reached but is slow must not be reported
// as unreachable, whether it is silent or stops in the middle of its reply.
func TestReadTimeout(t *testing.T) {
	tests := map[string]http.HandlerFunc{
		"no reply": func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(300 * time.Millisecond)
		},
		"half a reply": func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"status":`))
			w.(http.Flusher).Flush()
			time.Sleep(300 * time.Millisecond)
		},
	}
	for name, handler := range tests {
		t.Run(name, func(t *testing.T) {
			var attempts atomic.Int32
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				attempts.Add(1)
				handler(w, r)
			})
			c.SetTimeout(50 * time.Millisecond)
			_, err := c.Get("/instruments", nil)
			apiErr, ok := err.(*APIError)
			if !ok {
				t.Fatalf("expected *APIError, got %T (%v)", err, err)
			}
			if want := "no complete reply from " + c.BaseURL + "/instruments within 0.05 seconds"; apiErr.Message != want {
				t.Errorf("message = %q, want %q", apiErr.Message, want)
			}
			if !strings.Contains(apiErr.Hint(), "--timeout") || strings.Contains(apiErr.Hint(), "host is correct") {
				t.Errorf("hint = %q, want it to name --timeout and not the host", apiErr.Hint())
			}
			if apiErr.ExitCode() != ExitAPIError || attempts.Load() != 1 {
				t.Errorf("exit code = %d after %d attempts, want 1 and 1", apiErr.ExitCode(), attempts.Load())
			}
		})
	}
}

// A host that swallows packets also ends in a timeout, but there the server
// was never reached and --timeout would not help.
func TestReadTimeoutWhileConnecting(t *testing.T) {
	c := &Client{
		HTTP: &http.Client{
			Timeout: 50 * time.Millisecond,
			Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			}},
		},
		BaseURL: "http://openalgo.example.com/api/v1",
		APIKey:  testKey,
	}
	_, err := c.Post("/funds", nil)
	apiErr, ok := err.(*APIError)
	if !ok || !strings.HasPrefix(apiErr.Message, "could not reach ") || !strings.Contains(apiErr.Hint(), "host is correct") {
		t.Fatalf("got %T %v, want could not reach", err, err)
	}
}

// TestWriteTimeoutOutcomeUnknown guards against duplicate orders: a write
// that times out after it was sent must not claim the server was unreachable.
func TestWriteTimeoutOutcomeUnknown(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
	})
	c.HTTP.Timeout = 50 * time.Millisecond
	_, err := c.DoWrite("POST", "/placeorder", nil, map[string]any{"symbol": "SBIN"})
	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("expected *APIError, got %T %v", err, err)
	}
	if strings.Contains(apiErr.Message, "could not reach") || !strings.Contains(apiErr.Message, "outcome unknown") {
		t.Errorf("message = %q, want outcome unknown", apiErr.Message)
	}
	if !strings.Contains(apiErr.Hint(), "order list") {
		t.Errorf("hint = %q, want a check-before-retry hint", apiErr.Hint())
	}
}

func TestWriteGatewayErrorOutcomeUnknown(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(504)
	})
	_, err := c.DoWrite("POST", "/placeorder", nil, nil)
	apiErr, ok := err.(*APIError)
	if !ok || !strings.Contains(apiErr.Message, "outcome unknown") || !strings.Contains(apiErr.Hint(), "order list") {
		t.Fatalf("got %T %v", err, err)
	}
}

// A refused connection means nothing was sent, so the plain wording stays.
func TestWriteDialErrorCouldNotReach(t *testing.T) {
	c := &Client{HTTP: &http.Client{Timeout: time.Second}, BaseURL: "http://127.0.0.1:1/api/v1", APIKey: testKey}
	_, err := c.DoWrite("POST", "/placeorder", nil, nil)
	apiErr, ok := err.(*APIError)
	if !ok || !strings.Contains(apiErr.Message, "could not reach") || !strings.Contains(apiErr.Hint(), "doctor") {
		t.Fatalf("got %T %v", err, err)
	}
}

// limiterReply is what OpenAlgo's rate limiter answers before any handler runs.
const limiterReply = `{"status":"error","message":"Rate limit exceeded. Please slow down your requests.","retry_after":60}`

func TestWriteRetriesOn429(t *testing.T) {
	for _, limited := range []string{limiterReply, `{"message":"10 per 1 second"}`} {
		var attempts atomic.Int32
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
			if attempts.Add(1) == 1 {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(429)
				_, _ = w.Write([]byte(limited))
				return
			}
			_, _ = w.Write([]byte(`{"status":"success"}`))
		})
		c.Quiet = true
		if _, err := c.DoWrite("POST", "/placeorder", nil, nil); err != nil {
			t.Fatalf("%s: expected success after 429 retry, got %v", limited, err)
		}
		if got := attempts.Load(); got != 2 {
			t.Errorf("%s: attempts = %d, want 2", limited, got)
		}
	}
}

// A MARKET order must not be placed a minute later at a price nobody looked at, and
// nothing that may have been sent is ever sent again.
func TestWait429(t *testing.T) {
	write := func(c *Client) error { _, err := c.DoWrite("POST", "/placeorder", nil, nil); return err }
	message := func(c *Client) error { _, err := c.DoNotify("POST", "/slack/notify", nil, nil); return err }
	read := func(c *Client) error { _, err := c.Post("/quotes", nil); return err }
	tests := []struct {
		name, body, retryAfter string
		send                   func(*Client) error
		hint                   []string
	}{
		{"a write and a long wait", limiterReply, "60", write, []string{"60 seconds", "Nothing was sent"}},
		{"a message and a long wait", limiterReply, "60", message, []string{"60 seconds", "Nothing was sent"}},
		{"a read and a long wait", limiterReply, "60", read, []string{"60 seconds"}},
		{"a wait beyond all numbers", limiterReply, "99999999999999", read, []string{"86400 seconds"}},
		{"a wait until tomorrow", limiterReply, time.Now().Add(24 * time.Hour).UTC().Format(http.TimeFormat), write, []string{"seconds", "Nothing was sent"}},
		{"the broker's limit", `{"status":"error","message":"Too many requests"}`, "", write, []string{"order book"}},
		{"after some of several orders", `{"status":"error","message":"OpenAlgo is pacing requests to stay within your broker's rate limit, and this one would have had to wait too long for its turn."}`, "", write, []string{"order book"}},
		{"a proxy", "", "", write, []string{"order book"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var attempts atomic.Int32
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				if attempts.Add(1) > 1 {
					_, _ = w.Write([]byte(`{"status":"success"}`))
					return
				}
				if tt.retryAfter != "" {
					w.Header().Set("Retry-After", tt.retryAfter)
				}
				w.WriteHeader(429)
				_, _ = w.Write([]byte(tt.body))
			})
			c.Quiet = true
			done := make(chan error, 1)
			go func() { done <- tt.send(c) }()
			var err error
			select {
			case err = <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("still waiting after 2 seconds, want the 429 at once")
			}
			apiErr, ok := err.(*APIError)
			if !ok || apiErr.StatusCode != 429 || attempts.Load() != 1 {
				t.Fatalf("got %T %v after %d requests, want the 429 at once", err, err, attempts.Load())
			}
			for _, want := range tt.hint {
				if !strings.Contains(apiErr.Hint(), want) {
					t.Errorf("hint = %q, want %q in it", apiErr.Hint(), want)
				}
			}
		})
	}
}

// dropConnection reads the request and closes the connection without a reply,
// as a server that dies mid-request does.
func dropConnection(t *testing.T, w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	conn, _, err := w.(http.Hijacker).Hijack()
	if err != nil {
		t.Error(err)
		return
	}
	_ = conn.Close()
}

// TestWriteFailuresPinned pins how DoWrite reports each failure of an order.
// 408 and every 5xx are "outcome unknown" even with an OpenAlgo error body: the
// server answers 500 for any exception, also when only the broker's answer got
// lost, and for an order, wrongly saying "failed" can cause a duplicate.
func TestWriteFailuresPinned(t *testing.T) {
	const (
		envelope  = `{"status":"error","message":"no answer"}`
		orderHint = "The request may have reached the server. Look at the order book before sending it again: `openalgo order list` and `openalgo order trades`."
		busyHint  = "Server or broker error. Check that OpenAlgo is running and the broker session is active (`openalgo doctor`)."
	)
	tests := []struct {
		name    string
		status  int // 0 drops the connection
		body    string
		wantMsg string
		hint    string
	}{
		{"408", 408, "", "outcome unknown: Request Timeout", orderHint},
		{"500 with error body", 500, envelope, "outcome unknown: no answer", orderHint},
		{"500 without error body", 500, "", "outcome unknown: Internal Server Error", orderHint},
		{"520 from a proxy", 520, "", "outcome unknown: ", orderHint},
		{"502 with error body", 502, envelope, "outcome unknown: no answer", orderHint},
		{"502 without error body", 502, "", "outcome unknown: Bad Gateway", orderHint},
		{"503 with error body", 503, envelope, "outcome unknown: no answer", orderHint},
		{"504 with error body", 504, envelope, "outcome unknown: no answer", orderHint},
		{"connection lost", 0, "", "outcome unknown: ", orderHint},
		// What OpenAlgo itself refuses before it contacts the broker stays a failure.
		{
			"position not read", 500, `{"status":"error","message":"OpenAlgo could not read your open position from broker1, so no order was sent. Check your positions and try again."}`,
			"OpenAlgo could not read your open position from broker1, so no order was sent. Check your positions and try again.", busyHint,
		},
		{
			"approval not read", 503, `{"status":"error","message":"OpenAlgo could not read whether this account needs your approval for orders, so nothing was sent. Try again in a moment."}`,
			"OpenAlgo could not read whether this account needs your approval for orders, so nothing was sent. Try again in a moment.", busyHint,
		},
		{"no standing orders", 501, `{"status":"error","message":"GTT orders are not supported for broker 'broker1' yet"}`, "GTT orders are not supported for broker 'broker1' yet", ""},
		// The same words under another status, or not from OpenAlgo, prove nothing.
		{"the text under another status", 502, `{"status":"error","message":"GTT orders are not supported for broker 'broker1' yet"}`, "outcome unknown: GTT orders are not supported for broker 'broker1' yet", orderHint},
		{"the text without OpenAlgo's reply", 501, "GTT orders are not supported for broker 'broker1' yet", "outcome unknown: GTT orders are not supported for broker 'broker1' yet", orderHint},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var attempts atomic.Int32
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				attempts.Add(1)
				if tt.status == 0 {
					dropConnection(t, w, r)
					return
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			})
			_, err := c.DoWrite("POST", "/placeorder", nil, map[string]any{"symbol": "SBIN"})
			apiErr, ok := err.(*APIError)
			if !ok {
				t.Fatalf("expected *APIError, got %T (%v)", err, err)
			}
			if tt.status == 0 {
				if !strings.HasPrefix(apiErr.Message, tt.wantMsg) {
					t.Errorf("message = %q, want prefix %q", apiErr.Message, tt.wantMsg)
				}
			} else if apiErr.Message != tt.wantMsg {
				t.Errorf("message = %q, want %q", apiErr.Message, tt.wantMsg)
			}
			if apiErr.Hint() != tt.hint {
				t.Errorf("hint = %q, want %q", apiErr.Hint(), tt.hint)
			}
			if got := attempts.Load(); got != 1 {
				t.Errorf("attempts = %d, want 1", got)
			}
		})
	}
}

// A 200 is no answer when it does not come from OpenAlgo or is cut off: an order that
// nobody confirmed must not look placed.
func TestWriteNeedsAnAnswerFromOpenAlgo(t *testing.T) {
	tests := []struct{ name, body, want string }{
		{"login page", "<!DOCTYPE html><html><title>Sign in</title></html>", "web page"},
		{"empty", "", "empty"},
		{"only a line break", "\n", "empty"},
		{"cut off", `{"status":"success","orderid":"25040`, "orderid"},
		{"text", "Welcome to the hotel\x1b[2J network", "Welcome to the hotel[2J network"},
		{"a list", `[]`, "[]"},
		{"no status", `{"orderid":"1"}`, `{"orderid":"1"}`},
		{"no word of success", `{"status":"ok"}`, `{"status":"ok"}`},
		{"echoes the key", testKey, "[REDACTED]"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var attempts atomic.Int32
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				attempts.Add(1)
				_, _ = w.Write([]byte(tt.body))
			})
			for name, send := range map[string]func(string, string, url.Values, any) (json.RawMessage, error){"order list": c.DoWrite, "channel": c.DoNotify} {
				attempts.Store(0)
				_, err := send("POST", "/placeorder", nil, nil)
				apiErr, ok := err.(*APIError)
				if !ok || !strings.HasPrefix(apiErr.Message, "outcome unknown: ") || !strings.Contains(apiErr.Message, tt.want) {
					t.Fatalf("got %T %v, want outcome unknown with %q", err, err, tt.want)
				}
				if !strings.Contains(apiErr.Hint(), name) || apiErr.ExitCode() != ExitAPIError || attempts.Load() != 1 {
					t.Errorf("hint = %q, exit code %d, %d attempts", apiErr.Hint(), apiErr.ExitCode(), attempts.Load())
				}
			}
		})
	}

	for _, body := range []string{`{"status":"success","orderid":"1"}`, `{"status":"success","data":{"pnl":NaN}}`} {
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) })
		if got, err := c.DoWrite("POST", "/placeorder", nil, nil); err != nil || string(got) != body {
			t.Errorf("%s: got %s, %v", body, got, err)
		}
	}
}

// A login page is no list of positions either, and an empty reply is no empty list.
func TestReadNeedsAnAnswer(t *testing.T) {
	const page = "<html><title>Sign in</title></html>"
	for _, tt := range []struct {
		path, body, want string // want is empty when the reply is passed on
	}{
		{"/positionbook", page, "web page"},
		{"/positionbook", "", "empty"},
		{"/portfolio/tearsheet", page, ""},
		{"/instruments", "symbol,exchange\n", ""},
	} {
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(tt.body)) })
		got, err := c.Post(tt.path, nil)
		if tt.want == "" {
			if err != nil || string(got) != tt.body {
				t.Errorf("%s: got %q, %v", tt.path, got, err)
			}
			continue
		}
		apiErr, ok := err.(*APIError)
		if !ok || !strings.Contains(apiErr.Message, tt.want) || strings.Contains(apiErr.Message, "unknown") || !strings.Contains(apiErr.Hint(), "openalgo doctor") {
			t.Errorf("%s %q: got %T %v", tt.path, tt.body, err, err)
		}
	}
}

// The server sends the candles of a time that has none as an empty text.
func TestATickerCanBeEmpty(t *testing.T) {
	for contentType, works := range map[string]bool{"text/plain; charset=utf-8": true, "text/html": false} {
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) { w.Header().Set("Content-Type", contentType) })
		if _, err := c.Get("/ticker/NSE:SBIN", nil); (err == nil) != works {
			t.Errorf("%s: got %v", contentType, err)
		}
	}
}

// The hint names the commands that show what became of the request: a standing
// order is not in the order book, and nothing is in it after a switch of the mode.
func TestOutcomeUnknownHintFitsTheRequest(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		_, _ = w.Write([]byte(`{"status":"error","message":"Failed due to internal error"}`))
	})
	for path, want := range map[string][]string{
		"/placeorder":         {"order list", "order trades"},
		"/placegttorder":      {"gtt list", "order list"},
		"/modifygttorder":     {"gtt list"},
		"/closeposition":      {"position list", "order list"},
		"/analyzer/toggle":    {"analyzer status"},
		"/strategy/close_all": {"strategy status", "order list"},
	} {
		_, err := c.DoWrite("POST", path, nil, nil)
		apiErr, ok := err.(*APIError)
		if !ok || apiErr.Message != "outcome unknown: Failed due to internal error" || apiErr.ExitCode() != ExitAPIError {
			t.Errorf("%s: got %T %v", path, err, err)
			continue
		}
		for _, w := range want {
			if !strings.Contains(apiErr.Hint(), "`openalgo "+w+"`") {
				t.Errorf("%s: hint = %q, want it to name %q", path, apiErr.Hint(), w)
			}
		}
	}
	// No broker stands behind a setting, so OpenAlgo's own word is enough.
	for _, path := range []string{"/chart", "/telegram/start"} {
		if _, err := c.DoWrite("POST", path, nil, nil); err == nil || strings.Contains(err.Error(), "unknown") {
			t.Errorf("%s: err = %v, want the plain failure", path, err)
		}
	}
}

// TestNotifyFailures covers messages sent to a chat channel. An OpenAlgo
// error body is a definite failure whatever its status; without one the
// message may have gone out.
func TestNotifyFailures(t *testing.T) {
	const envelope = `{"status":"error","message":"The webhook was refused."}`
	tests := []struct {
		name    string
		status  int // 0 drops the connection
		body    string
		wantMsg string
		unknown bool
	}{
		{"500 with error body", 500, envelope, "The webhook was refused.", false},
		{"502 with error body", 502, envelope, "The webhook was refused.", false},
		{"503 with error body", 503, envelope, "The webhook was refused.", false},
		{"500 without error body", 500, "", "outcome unknown: Internal Server Error", true},
		{"502 without error body", 502, "<html>bad gateway</html>", "outcome unknown: Bad Gateway", true},
		{"504 without error body", 504, "", "outcome unknown: Gateway Timeout", true},
		{"502 with other JSON", 502, `{"message":"upstream died"}`, "outcome unknown: upstream died", true},
		{"connection lost", 0, "", "outcome unknown: ", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var attempts atomic.Int32
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				attempts.Add(1)
				if tt.status == 0 {
					dropConnection(t, w, r)
					return
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			})
			_, err := c.DoNotify("POST", "/slack/notify", nil, map[string]any{"message": "hi"})
			apiErr, ok := err.(*APIError)
			if !ok {
				t.Fatalf("expected *APIError, got %T (%v)", err, err)
			}
			if tt.status == 0 {
				if !strings.HasPrefix(apiErr.Message, tt.wantMsg) || strings.Contains(apiErr.Message, "could not reach") {
					t.Errorf("message = %q, want prefix %q", apiErr.Message, tt.wantMsg)
				}
			} else if apiErr.Message != tt.wantMsg {
				t.Errorf("message = %q, want %q", apiErr.Message, tt.wantMsg)
			}
			if !strings.Contains(apiErr.Hint(), "channel") {
				t.Errorf("hint = %q, want it to point at the channel", apiErr.Hint())
			}
			if got := strings.Contains(apiErr.Hint(), "may have been sent"); got != tt.unknown {
				t.Errorf("hint = %q, says the message may have been sent = %v, want %v", apiErr.Hint(), got, tt.unknown)
			}
			for _, bad := range []string{"order", "broker"} {
				if strings.Contains(apiErr.Hint(), bad) {
					t.Errorf("hint = %q, must not mention %q", apiErr.Hint(), bad)
				}
			}
			if apiErr.ExitCode() != ExitAPIError {
				t.Errorf("exit code = %d, want %d", apiErr.ExitCode(), ExitAPIError)
			}
			if got := attempts.Load(); got != 1 {
				t.Errorf("attempts = %d, want 1 (a message must not be sent twice)", got)
			}
		})
	}
}

// The service can post a message and still answer OpenAlgo too late. OpenAlgo
// calls that a failure, so the hint must not invite a second send.
func TestNotifyFailureHintWarnsOfDuplicate(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(502)
		_, _ = w.Write([]byte(`{"status":"error","message":"Slack did not answer in time. Try again shortly."}`))
	})
	_, err := c.DoNotify("POST", "/slack/notify", nil, map[string]any{"message": "hi"})
	apiErr, ok := err.(*APIError)
	if !ok || !strings.Contains(apiErr.Hint(), "check the channel before sending it again") {
		t.Errorf("got %T %v, want a hint to check the channel first", err, err)
	}
}

func TestNotifyTimeoutOutcomeUnknown(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
	})
	c.HTTP.Timeout = 50 * time.Millisecond
	_, err := c.DoNotify("POST", "/discord/notify", nil, map[string]any{"message": "hi"})
	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("expected *APIError, got %T (%v)", err, err)
	}
	if !strings.HasPrefix(apiErr.Message, "outcome unknown: ") || !strings.Contains(apiErr.Hint(), "channel") {
		t.Errorf("message = %q, hint = %q", apiErr.Message, apiErr.Hint())
	}
}

// Nothing was sent when the connection was refused, and a 4xx keeps its
// usual hint.
func TestNotifyDefiniteFailuresUnchanged(t *testing.T) {
	c := &Client{HTTP: &http.Client{Timeout: time.Second}, BaseURL: "http://127.0.0.1:1/api/v1", APIKey: testKey}
	_, err := c.DoNotify("POST", "/slack/notify", nil, nil)
	apiErr, ok := err.(*APIError)
	if !ok || !strings.Contains(apiErr.Message, "could not reach") || !strings.Contains(apiErr.Hint(), "doctor") {
		t.Errorf("refused connection: got %T %v", err, err)
	}

	c = testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		_, _ = w.Write([]byte(`{"status":"error","message":"Invalid or missing API key"}`))
	})
	_, err = c.DoNotify("POST", "/slack/notify", nil, nil)
	apiErr, ok = err.(*APIError)
	if !ok || apiErr.Message != "Invalid or missing API key" || !strings.Contains(apiErr.Hint(), "profile login") {
		t.Errorf("401: got %T %v", err, err)
	}
}

func TestNotifyRetriesOn429(t *testing.T) {
	var attempts atomic.Int32
	var gotBody map[string]any
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			w.WriteHeader(429)
			_, _ = w.Write([]byte(limiterReply))
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_, _ = w.Write([]byte(`{"status":"success","message":"Notification queued."}`))
	})
	c.Quiet = true
	if _, err := c.DoNotify("POST", "/slack/notify", nil, map[string]any{"message": "hi"}); err != nil {
		t.Fatalf("expected success after 429 retry, got %v", err)
	}
	if got := attempts.Load(); got != 2 {
		t.Errorf("attempts = %d, want 2", got)
	}
	if gotBody["message"] != "hi" || gotBody["apikey"] != testKey {
		t.Errorf("body = %v", gotBody)
	}
}

func TestQueuedForApproval(t *testing.T) {
	tests := []struct {
		name   string
		raw    string
		wantID string
		want   bool
	}{
		{"numeric id", `{"status":"success","message":"Order queued for approval in Action Center","mode":"semi_auto","pending_order_id":42}`, "42", true},
		{"string id", `{"status":"success","mode":"semi_auto","pending_order_id":"a-42"}`, "a-42", true},
		{"large id keeps every digit", `{"pending_order_id":12345678901234567890}`, "12345678901234567890", true},
		{"id without mode", `{"status":"success","pending_order_id":7}`, "7", true},
		{"mode without id", `{"status":"success","mode":"semi_auto"}`, "", true},
		{"null id with mode", `{"mode":"semi_auto","pending_order_id":null}`, "", true},
		{"placed order", `{"status":"success","orderid":"250408000989443"}`, "", false},
		{"placed in sandbox mode", `{"status":"success","mode":"analyze","orderid":"1"}`, "", false},
		{"null id", `{"status":"success","orderid":"1","pending_order_id":null}`, "", false},
		{"empty id", `{"status":"success","orderid":"1","pending_order_id":""}`, "", false},
		{"id of another type", `{"status":"success","pending_order_id":{"a":1}}`, "", false},
		{"mode of another type", `{"mode":true,"pending_order_id":5}`, "5", true},
		{"malformed", `{"mode":"semi_auto","pending_order_id":42`, "", false},
		{"trailing text", `{"mode":"semi_auto","pending_order_id":42} x`, "", false},
		{"array", `[{"mode":"semi_auto"}]`, "", false},
		{"not JSON", "symbol,exchange\n", "", false},
		{"empty", "", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id, queued := QueuedForApproval(json.RawMessage(tt.raw))
			if id != tt.wantID || queued != tt.want {
				t.Errorf("QueuedForApproval() = %q, %v, want %q, %v", id, queued, tt.wantID, tt.want)
			}
		})
	}
}

func TestNoRetryOn400(t *testing.T) {
	var attempts atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(400)
		_, _ = w.Write([]byte(`{"status":"error","message":"bad"}`))
	})
	_, _ = c.Post("/quotes", nil)
	if got := attempts.Load(); got != 1 {
		t.Errorf("attempts = %d, want 1", got)
	}
}

func TestDebugScrubsAPIKey(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		// Echo the key back to make sure response bodies are scrubbed too.
		_, _ = w.Write([]byte(`{"status":"success","echo":"` + testKey + `"}`))
	})
	c.Debug = true

	out := captureStderr(t, func() {
		_, _ = c.Post("/ping", nil)
		_, _ = c.Get("/instruments", nil)
	})
	if strings.Contains(out, testKey) {
		t.Errorf("API key leaked in debug output:\n%s", out)
	}
	if !strings.Contains(out, "[REDACTED]") {
		t.Errorf("expected [REDACTED] in debug output:\n%s", out)
	}
}

func TestErrorPathScrubsAPIKey(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		_, _ = w.Write([]byte(`{"status":"error","message":"bad"}`))
	})
	_, err := c.Get("/instruments", nil)
	apiErr := err.(*APIError)
	if strings.Contains(apiErr.Path, testKey) || strings.Contains(apiErr.Error(), testKey) {
		t.Errorf("API key leaked in error: %+v", apiErr)
	}
}

func TestConnectionErrorScrubsAPIKey(t *testing.T) {
	c := &Client{
		HTTP:    &http.Client{Timeout: time.Second},
		BaseURL: "http://127.0.0.1:1/api/v1",
		APIKey:  testKey,
	}
	_, err := c.Get("/instruments", nil)
	if err == nil {
		t.Fatal("expected connection error")
	}
	if strings.Contains(err.Error(), testKey) {
		t.Errorf("API key leaked in connection error: %v", err)
	}
	apiErr, ok := err.(*APIError)
	if !ok || !strings.Contains(apiErr.Hint(), "doctor") {
		t.Errorf("expected APIError with doctor hint, got %T %v", err, err)
	}
}

func TestScrub(t *testing.T) {
	c := &Client{APIKey: "abc+def/ghi"}
	in := "key=abc+def/ghi and escaped=abc%2Bdef%2Fghi"
	out := c.scrub(in)
	if strings.Contains(out, "abc+def/ghi") || strings.Contains(out, "abc%2Bdef%2Fghi") {
		t.Errorf("scrub left key material: %s", out)
	}
	if (&Client{}).scrub("plain text") != "plain text" {
		t.Error("empty key should not alter text")
	}
}

func TestNewClient(t *testing.T) {
	c := New(&config.Resolved{BaseURL: "http://127.0.0.1:5000/api/v1/", APIKey: "k"})
	if c.BaseURL != "http://127.0.0.1:5000/api/v1" {
		t.Errorf("trailing slash not trimmed: %s", c.BaseURL)
	}
	if c.Timeout != 30*time.Second {
		t.Errorf("Timeout = %s", c.Timeout)
	}
	if re := regexp.MustCompile(`^\S+/\S* \S+/\S+`); !re.MatchString(c.UserAgent) {
		t.Errorf("UserAgent = %q", c.UserAgent)
	}
	c.SetTimeout(5 * time.Second)
	if c.HTTP.Timeout != 5*time.Second {
		t.Errorf("SetTimeout did not apply to HTTP client")
	}
}

func TestErrorString(t *testing.T) {
	tests := []struct {
		name string
		err  APIError
		want string
	}{
		{"empty message", APIError{StatusCode: 500}, "API error (HTTP 500)"},
		{"message and status", APIError{StatusCode: 400, Message: "invalid"}, "invalid (HTTP 400)"},
		{"no status", APIError{Message: "something"}, "something"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.err.Error(); got != tt.want {
				t.Errorf("Error() = %q, want %q", got, tt.want)
			}
		})
	}
}
