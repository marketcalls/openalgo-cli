package client

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

// A redirect must not carry the API key or an order to another address, and the
// page behind it must not pass for an answer.
func TestRedirectIsNotFollowed(t *testing.T) {
	send := map[string]func(*Client) error{
		"write":   func(c *Client) error { _, err := c.DoWrite("POST", "/placeorder", nil, nil); return err },
		"message": func(c *Client) error { _, err := c.DoNotify("POST", "/slack/notify", nil, nil); return err },
		"read":    func(c *Client) error { _, err := c.Post("/funds", nil); return err },
		"get":     func(c *Client) error { _, err := c.Get("/instruments", nil); return err },
		"raw":     func(c *Client) error { _, err := c.RawRequest("POST", c.BaseURL+"/placeorder", nil); return err },
	}
	for _, status := range []int{301, 302, 303, 307, 308} {
		for name, call := range send {
			t.Run(fmt.Sprintf("%d %s", status, name), func(t *testing.T) {
				var elsewhere atomic.Int32
				other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					elsewhere.Add(1)
					_, _ = io.WriteString(w, `{"status":"success","orderid":"1"}`)
				}))
				t.Cleanup(other.Close)
				c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
					http.Redirect(w, r, other.URL+"/login?"+r.URL.RawQuery+"&next=order", status)
				})
				err := call(c)
				if n := elsewhere.Load(); n != 0 {
					t.Fatalf("the other host got %d requests", n)
				}
				apiErr, ok := err.(*APIError)
				if !ok || apiErr.StatusCode != status || apiErr.ExitCode() != ExitAPIError {
					t.Fatalf("got %T %v, want an error with status %d", err, err, status)
				}
				if !strings.Contains(apiErr.Message, other.URL+"/login") || strings.Contains(apiErr.Message+apiErr.Hint(), "?") {
					t.Errorf("message = %q, hint = %q, want the new address without its query", apiErr.Message, apiErr.Hint())
				}
				unknown := name == "write" || name == "raw" || name == "message"
				if got := strings.HasPrefix(apiErr.Message, "outcome unknown: "); got != unknown {
					t.Errorf("message = %q, outcome unknown = %v, want %v", apiErr.Message, got, unknown)
				}
				if (name == "write" || name == "raw") && (!strings.Contains(apiErr.Message, "Nothing was confirmed") || !strings.Contains(apiErr.Hint(), "order list")) {
					t.Errorf("message = %q, hint = %q", apiErr.Message, apiErr.Hint())
				}
			})
		}
	}
}

func TestRedirected(t *testing.T) {
	tests := []struct {
		name, asked, location string
		message, hint         string // what they must contain
	}{
		{"http to https", "http://algo.example.com/api/v1/ping", "https://algo.example.com/api/v1/ping", "https://algo.example.com/api/v1/ping", "--host https://algo.example.com`, with --name when the profile is not the one named default"},
		{"from another port", "http://algo.example.com:5000/api/v1/ping", "https://Algo.example.com/api/v1/ping?apikey=k", "to https://Algo.example.com/api/v1/ping,", "--host https://Algo.example.com`"},
		{"below a path", "http://algo.example.com/oa/api/v1/ping", "https://algo.example.com/oa/api/v1/ping", "https://algo.example.com/oa/", "--host https://algo.example.com/oa`"},
		{"https login page", "http://algo.example.com/api/v1/ping", "https://algo.example.com/login", "https://algo.example.com/login", "--host https://algo.example.com`"},
		{"another host", "http://algo.example.com/api/v1/ping", "https://user:pw@other.example.com/api/v1/ping", "to https://other.example.com/api/v1/ping,", "only if it is your OpenAlgo server"},
		{"back to http", "https://algo.example.com/api/v1/ping", "http://algo.example.com/api/v1/ping", "http://algo.example.com/api/v1/ping", "only if it is your OpenAlgo server"},
		// OpenAlgo answers an error that nothing else caught with this one.
		{"same server", "http://127.0.0.1:5000/api/v1/placeorder", "/error", "to http://127.0.0.1:5000/error,", "error inside OpenAlgo"},
		{"no address", "http://127.0.0.1:5000/api/v1/ping", "", "names no address", "openalgo doctor"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			asked, err := url.Parse(tt.asked)
			if err != nil {
				t.Fatal(err)
			}
			resp := &http.Response{StatusCode: 302, Header: http.Header{}, Request: &http.Request{URL: asked}}
			if tt.location != "" {
				resp.Header.Set("Location", tt.location)
			}
			e := Redirected(resp)
			if !strings.Contains(e.Message, tt.message) || !strings.Contains(e.Hint(), tt.hint) {
				t.Errorf("message = %q, hint = %q, want %q and %q", e.Message, e.Hint(), tt.message, tt.hint)
			}
		})
	}
}
