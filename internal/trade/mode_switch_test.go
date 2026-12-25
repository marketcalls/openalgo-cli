package trade

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const togglePath = "/analyzer/toggle"

// The replies are written as the server's code writes them, unless the name says
// that they come from somewhere else.
func TestSwitchOutcomes(t *testing.T) {
	const (
		toSandbox = `{"data":{"analyze_mode":true,"message":"Analyzer mode switched to analyze","mode":"analyze","total_logs":12},"status":"success"}`
		toLive    = `{"data":{"analyze_mode":false,"message":"Analyzer mode switched to live","mode":"live","total_logs":12},"status":"success"}`
		page      = "<html><head><title>503 Service Temporarily Unavailable</title></head></html>"
	)
	tests := []struct {
		name    string
		asked   Mode
		status  int
		body    string
		want    SwitchOutcome
		message string // a part of it, or "" when there must be none
	}{
		{"to sandbox", ModeSandbox, 200, toSandbox, SwitchDone, ""},
		{"to live", ModeLive, 200, toLive, SwitchDone, ""},

		// A success that does not name the mode asked for proves nothing.
		{"asked for sandbox, live named", ModeSandbox, 200, toLive, SwitchUnknown, "asked for SANDBOX and reported success, but named LIVE"},
		{"asked for live, sandbox named", ModeLive, 200, toSandbox, SwitchUnknown, "asked for LIVE and reported success, but named SANDBOX"},
		{"no mode named", ModeLive, 200, `{"data":{"analyze_mode":false},"status":"success"}`, SwitchUnknown, "did not say which mode"},
		{"no mode, but one beside the data", ModeSandbox, 200, `{"mode":"analyze","status":"success"}`, SwitchUnknown, "did not say which mode"},
		{"the mode is null", ModeLive, 200, `{"data":{"mode":null},"status":"success"}`, SwitchUnknown, "did not say which mode"},
		{"the data is a text", ModeLive, 200, `{"data":"live","status":"success"}`, SwitchUnknown, "did not say which mode"},
		{"a mode this program does not know", ModeSandbox, 200, `{"data":{"mode":"replay"},"status":"success"}`, SwitchUnknown, "a mode this program does not know"},
		{"success under an error status", ModeSandbox, 500, toSandbox, SwitchUnknown, "HTTP 500"},

		// The server's own refusals, all of them before it changes anything.
		{"the account needs approval", ModeLive, 403, `{"message":"Analyzer mode cannot be switched through the API while Semi-Auto mode is on. Switch it yourself from the top bar in OpenAlgo.","status":"error"}`, SwitchRefused, "Switch it yourself from the top bar in OpenAlgo."},
		{"wrong key", ModeLive, 403, `{"message":"Invalid openalgo apikey","status":"error"}`, SwitchRefused, "Invalid openalgo apikey: the API key is wrong, or the broker login has ended"},
		{"bad request", ModeLive, 400, `{"message":"{'mode': ['Missing data for required field.']}","status":"error"}`, SwitchRefused, "'mode'"},
		{"rate limit", ModeLive, 429, `{"message":"Rate limit exceeded. Please slow down your requests.","retry_after":60,"status":"error"}`, SwitchRefused, "Rate limit exceeded"},
		{"it could not read the account", ModeSandbox, 503, `{"message":"OpenAlgo could not read whether this account needs your approval for orders, so analyzer mode was not changed. Try again in a moment.","status":"error"}`, SwitchRefused, "was not changed"},
		{"another change is running", ModeSandbox, 409, `{"message":"Another mode change is still in progress. Try again in a moment.","status":"error"}`, SwitchBusy, "still in progress"},

		// The mode may have changed.
		{"an error after the change", ModeSandbox, 500, `{"message":"database is locked","status":"error"}`, SwitchUnknown, "database is locked"},
		{"an unexpected error", ModeLive, 500, `{"message":"An unexpected error occurred","status":"error"}`, SwitchUnknown, "An unexpected error occurred"},
		{"an error inside a 200", ModeLive, 200, `{"message":"no","status":"error"}`, SwitchUnknown, "no"},
		{"another status code", ModeLive, 404, `{"message":"Not found","status":"error"}`, SwitchUnknown, "Not found"},
		{"a refusal text under another status", ModeLive, 500, `{"message":"Invalid openalgo apikey","status":"error"}`, SwitchUnknown, "Invalid openalgo apikey"},
		{"another 403", ModeLive, 403, `{"message":"Forbidden","status":"error"}`, SwitchUnknown, "Forbidden"},
		{"an error without a reason", ModeLive, 400, `{"status":"error"}`, SwitchUnknown, "cannot read"},

		// Not from an OpenAlgo handler. The status code then proves nothing: a proxy
		// can answer although the server got the request.
		{"page of a proxy, 400", ModeLive, 400, page, SwitchUnknown, "cannot read"},
		{"page of a proxy, 403", ModeSandbox, 403, page, SwitchUnknown, "HTTP 403"},
		{"page of a proxy, 409", ModeSandbox, 409, page, SwitchUnknown, "cannot read"},
		{"page of a proxy, 429", ModeLive, 429, page, SwitchUnknown, "HTTP 429"},
		{"page of a proxy, 502", ModeLive, 502, page, SwitchUnknown, "HTTP 502"},
		{"page of a proxy, 503", ModeLive, 503, page, SwitchUnknown, "HTTP 503"},
		{"page of a proxy, 504", ModeSandbox, 504, page, SwitchUnknown, "HTTP 504"},
		{"JSON of a proxy", ModeLive, 503, `{"message":"no upstream"}`, SwitchUnknown, "no upstream"},
		{"a page with status 200", ModeSandbox, 200, "<!doctype html><title>OpenAlgo</title>", SwitchUnknown, "cannot read"},
		{"empty", ModeSandbox, 200, "", SwitchUnknown, "cannot read"},
		{"a list", ModeSandbox, 200, `["success"]`, SwitchUnknown, "cannot read"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, server := newStub(t, map[string]http.HandlerFunc{togglePath: says(tt.status, tt.body)})
			got := c.SetMode(t.Context(), tt.asked)
			if got.Outcome != tt.want {
				t.Errorf("got %q, want %q", got.Outcome, tt.want)
			}
			if !strings.Contains(got.Message, tt.message) || (got.Message == "") != (got.Outcome == SwitchDone) {
				t.Errorf("got the message %q, want %q in it", got.Message, tt.message)
			}
			if got.SentAt.IsZero() || got.EndedAt.Before(got.SentAt) {
				t.Errorf("bad times: %v to %v", got.SentAt, got.EndedAt)
			}
			if sent := server.paths(); len(sent) != 1 {
				t.Errorf("sent %v, want one request", sent)
			}
		})
	}
}

// The request sets the mode. The strategy name must not be in it: the server
// refuses a field it does not know.
func TestSwitchBody(t *testing.T) {
	for mode, want := range map[Mode]string{
		ModeSandbox: `{"apikey":"` + testKey + `","mode":true}`,
		ModeLive:    `{"apikey":"` + testKey + `","mode":false}`,
	} {
		c, server := newStub(t, map[string]http.HandlerFunc{togglePath: says(503, "")})
		c.SetMode(t.Context(), mode)
		if len(server.requests) != 1 {
			t.Fatalf("%s: sent %d requests", mode, len(server.requests))
		}
		if sent, err := json.Marshal(server.requests[0].body); err != nil || string(sent) != want {
			t.Errorf("%s: sent %s, want %s (%v)", mode, sent, want, err)
		}
	}
}

func TestSwitchWithoutAMode(t *testing.T) {
	for _, mode := range []Mode{ModeUnknown, "analyze", "LIVE"} {
		c, server := newStub(t, nil)
		got := c.SetMode(t.Context(), mode)
		if got.Outcome != SwitchNotSent || got.Message == "" || got.SentAt.IsZero() || got.EndedAt.IsZero() {
			t.Errorf("%q: got %+v", mode, got)
		}
		if sent := server.paths(); len(sent) != 0 {
			t.Errorf("%q: sent %v", mode, sent)
		}
	}
}

func TestSwitchWithoutAReply(t *testing.T) {
	c, server := newStub(t, map[string]http.HandlerFunc{togglePath: dropsConnection})
	if got := c.SetMode(t.Context(), ModeLive); got.Outcome != SwitchUnknown || got.Message == "" {
		t.Errorf("connection dropped: got %+v", got)
	}
	if sent := server.paths(); len(sent) != 1 {
		t.Errorf("connection dropped: sent %v, want one request", sent)
	}

	arrived := make(chan struct{}, 1)
	c, _ = newStub(t, map[string]http.HandlerFunc{togglePath: func(_ http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		<-r.Context().Done()
	}})
	ctx, stop := context.WithCancel(t.Context())
	go func() {
		<-arrived
		stop()
	}()
	if got := c.SetMode(ctx, ModeSandbox); got.Outcome != SwitchUnknown || got.Message == "" {
		t.Errorf("context ended after sending: got %+v", got)
	}
	if got := c.SetMode(ctx, ModeSandbox); got.Outcome != SwitchNotSent || got.Message == "" {
		t.Errorf("context ended before sending: got %+v", got)
	}

	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	c = New(Config{BaseURL: gone.URL, APIKey: testKey})
	if got := c.SetMode(t.Context(), ModeLive); got.Outcome != SwitchNotSent || got.Message == "" || got.EndedAt.Before(got.SentAt) {
		t.Errorf("nothing listens there: got %+v", got)
	}
}

// The server's own handler for a crash redirects to a page. Following it would
// read as a success.
func TestSwitchDoesNotFollowARedirect(t *testing.T) {
	c, server := newStub(t, map[string]http.HandlerFunc{togglePath: func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/api/v1/error", http.StatusFound)
	}})
	if got := c.SetMode(t.Context(), ModeLive); got.Outcome != SwitchUnknown || got.Message == "" {
		t.Errorf("got %+v", got)
	}
	if sent := server.paths(); len(sent) != 1 {
		t.Errorf("sent %v, want one request", sent)
	}
}

// A reused connection can be closed just then, and the request would be lost
// without a trace.
func TestSwitchUsesItsOwnConnection(t *testing.T) {
	addresses := map[string]bool{} // the calls come one after another
	c, _ := newStub(t, map[string]http.HandlerFunc{togglePath: func(w http.ResponseWriter, r *http.Request) {
		addresses[r.RemoteAddr] = true
		says(503, "")(w, r)
	}})
	for range 3 {
		c.SetMode(t.Context(), ModeSandbox)
	}
	if len(addresses) != 3 {
		t.Errorf("3 requests used %d connections", len(addresses))
	}
}

func TestTheKeyIsNeverInASwitchResult(t *testing.T) {
	for name, handler := range map[string]http.HandlerFunc{
		"refusal": says(400, `{"message":"bad key `+testKey+`\u001b[2J","status":"error"}`),
		"error":   says(500, `{"message":"bad key `+testKey+`","status":"error"}`),
		"success": says(200, `{"data":{"mode":"`+testKey+`"},"message":"`+testKey+`","status":"success"}`),
		"page":    says(502, testKey),
		"dropped": dropsConnection,
	} {
		c, _ := newStub(t, map[string]http.HandlerFunc{togglePath: handler})
		got := c.SetMode(t.Context(), ModeLive)
		if strings.Contains(got.Message, testKey) || strings.Contains(got.Message, "\x1b") || got.Message == "" {
			t.Errorf("%s: got message %q", name, got.Message)
		}
	}
	c := New(Config{BaseURL: "http://user:" + testKey + "@127.0.0.1:1/" + testKey, APIKey: testKey})
	if got := c.SetMode(t.Context(), ModeLive); got.Outcome != SwitchNotSent || strings.Contains(got.Message, testKey) {
		t.Errorf("got %+v", got)
	}
}

func TestSwitchOutcomeWords(t *testing.T) {
	seen := map[string]bool{}
	for o := SwitchUnknown; o <= SwitchNotSent; o++ {
		if o.String() == "" || seen[o.String()] {
			t.Errorf("outcome %d reads %q", o, o)
		}
		seen[o.String()] = true
	}
	if (SwitchResult{}).Outcome != SwitchUnknown {
		t.Error("an empty result must be an unknown outcome")
	}
}
