package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Whatever the server answers, Once asks once and hands the answer over as it
// is. Following a redirect would send an order a second time.
func TestOnceSendsExactlyOneRequest(t *testing.T) {
	tests := []struct {
		name   string
		status int
		header http.Header
		body   string
	}{
		{"success", 200, nil, `{"status":"success"}`},
		{"error inside a 200", 200, nil, `{"status":"error","message":"no"}`},
		{"rate limited", 429, http.Header{"Retry-After": {"1"}}, `{"status":"error"}`},
		{"server error", 500, nil, "oops"},
		{"bad gateway", 502, nil, ""},
		{"unavailable", 503, nil, `{"status":"error"}`},
		{"gateway timeout", 504, nil, "<html>"},
		{"redirect to a page", 302, http.Header{"Location": {"/error"}}, ""},
		{"redirect that repeats the body", 307, http.Header{"Location": {"/again"}}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var requests atomic.Int32
			var got map[string]any
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				_ = json.NewDecoder(r.Body).Decode(&got)
				for name, values := range tt.header {
					w.Header()[name] = values
				}
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			})
			reply, err := c.Once(t.Context(), http.MethodPost, "/placeorder", nil, map[string]any{"symbol": "ABC"})
			if err != nil {
				t.Fatal(err)
			}
			if reply.StatusCode != tt.status || string(reply.Body) != tt.body {
				t.Errorf("got %d %q, want %d %q", reply.StatusCode, reply.Body, tt.status, tt.body)
			}
			if n := requests.Load(); n != 1 {
				t.Errorf("sent %d requests, want 1", n)
			}
			if got["apikey"] != testKey || got["symbol"] != "ABC" {
				t.Errorf("the body lost something: %v", got)
			}
		})
	}
}

// The caller's context is the only limit. The timeout of the shared HTTP client
// is meant for the other commands and is shorter than an order may take.
func TestOnceUsesOnlyTheContext(t *testing.T) {
	c := testClient(t, func(_ http.ResponseWriter, _ *http.Request) {
		time.Sleep(50 * time.Millisecond)
	})
	c.HTTP.Timeout = time.Millisecond
	if _, err := c.Once(t.Context(), http.MethodPost, "/ping", nil, nil); err != nil {
		t.Errorf("the client's own timeout ended the request: %v", err)
	}
	if c.HTTP.Timeout != time.Millisecond || c.HTTP.CheckRedirect != nil {
		t.Error("Once changed the shared HTTP client")
	}
}

// When no reply arrives, Sent decides whether an order may exist. It may be
// false only when the request certainly never left.
func TestOnceWithoutAReply(t *testing.T) {
	hang := func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}
	short := func(t *testing.T) context.Context {
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		t.Cleanup(cancel)
		return ctx
	}
	tests := []struct {
		name     string
		client   func(t *testing.T) *Client
		ctx      func(t *testing.T) context.Context
		sent     bool
		timedOut bool
	}{
		{name: "nothing listens there", client: func(t *testing.T) *Client {
			c := testClient(t, nil)
			listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			c.BaseURL = "http://" + listener.Addr().String()
			_ = listener.Close()
			return c
		}},
		{name: "no secure connection", client: func(t *testing.T) *Client {
			server := httptest.NewUnstartedServer(http.NotFoundHandler())
			server.Config.ErrorLog = discardLog()
			server.StartTLS()
			t.Cleanup(server.Close)
			c := testClient(t, nil)
			c.BaseURL = server.URL // its certificate is not trusted
			return c
		}},
		{name: "the context ended before", client: func(t *testing.T) *Client { return testClient(t, hang) }, ctx: func(t *testing.T) context.Context {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			return ctx
		}},
		{name: "the address cannot be used", client: func(t *testing.T) *Client {
			c := testClient(t, nil)
			c.BaseURL = "http://bad host"
			return c
		}},
		{name: "too slow", client: func(t *testing.T) *Client { return testClient(t, hang) }, ctx: short, sent: true, timedOut: true},
		{name: "connection dropped", client: func(t *testing.T) *Client {
			return testClient(t, func(_ http.ResponseWriter, _ *http.Request) { panic(http.ErrAbortHandler) })
		}, sent: true},
		{name: "reply cut off", client: func(t *testing.T) *Client {
			return testClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", "100")
				_, _ = io.WriteString(w, `{"status":"succ`)
			})
		}, sent: true},
		{name: "reply too slow", client: func(t *testing.T) *Client {
			return testClient(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, `{"status":"succ`)
				_ = http.NewResponseController(w).Flush()
				hang(w, r)
			})
		}, ctx: short, sent: true, timedOut: true},
	}
	for _, tt := range tests {
		for _, method := range []string{http.MethodPost, http.MethodGet} {
			t.Run(tt.name+" "+method, func(t *testing.T) {
				ctx := t.Context()
				if tt.ctx != nil {
					ctx = tt.ctx(t)
				}
				_, err := tt.client(t).Once(ctx, method, "/placeorder", url.Values{}, nil)
				var failed *NoReplyError
				if !errors.As(err, &failed) {
					t.Fatalf("got %v, want a NoReplyError", err)
				}
				if failed.Sent != tt.sent || failed.TimedOut != tt.timedOut {
					t.Errorf("got sent %v and timed out %v, want %v and %v (%v)", failed.Sent, failed.TimedOut, tt.sent, tt.timedOut, err)
				}
				if err.Error() == "" || strings.Contains(err.Error(), testKey) {
					t.Errorf("bad message: %q", err)
				}
			})
		}
	}
}

func discardLog() *log.Logger { return log.New(io.Discard, "", 0) }
