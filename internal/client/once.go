package client

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"sync/atomic"
)

// Reply is what the server answered, whatever its status code. Nothing in it
// has been checked.
type Reply struct {
	StatusCode int
	Body       []byte
}

// NoReplyError means that no complete reply arrived.
type NoReplyError struct {
	// Sent is false only when the request certainly never left this computer. It
	// is true when it may have, and the server may then have acted on it.
	Sent bool
	// TimedOut is true when the context's deadline passed.
	TimedOut bool
	message  string
}

func (e *NoReplyError) Error() string { return e.message }

// Envelope reads the status and the message that every OpenAlgo reply has. The
// message includes the errors of single fields. ok is false when the body is not
// a JSON object, so the reply did not come from an OpenAlgo handler.
func (r Reply) Envelope() (status, message string, ok bool) {
	body, ok := parseErrorBody(r.Body)
	return body.status, body.message, ok
}

// Scrub removes the API key from a text.
func (c *Client) Scrub(text string) string { return c.scrub(text) }

// Once sends one request and returns whatever the server answers. It never sends
// a POST again and never follows a redirect, so an order cannot be placed twice.
// Only ctx limits how long it takes. It prints nothing, whatever Verbose, Debug
// and Trace say, because its caller may own the screen.
//
// The error is always a *NoReplyError and never holds the API key.
func (c *Client) Once(ctx context.Context, method, path string, params url.Values, body any) (Reply, error) {
	var connected atomic.Bool
	fail := func(err error) (Reply, error) {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err // the rest of it repeats the URL, which can hold the key
		}
		e := &NoReplyError{Sent: connected.Load(), TimedOut: errors.Is(err, context.DeadlineExceeded)}
		switch server := urlHost(c.BaseURL); {
		case e.TimedOut:
			e.message = fmt.Sprintf("no complete reply from %s in time", server)
		case !e.Sent:
			e.message = c.scrub(fmt.Sprintf("could not send the request to %s: %v", server, err))
		default:
			e.message = c.scrub(fmt.Sprintf("the connection to %s ended without a complete reply: %v", server, err))
		}
		return Reply{}, e
	}

	reqURL, payload, err := c.authenticate(method, c.BaseURL+path, params, body)
	if err != nil {
		return fail(err)
	}
	// A connection must exist before the first byte of a request is written.
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { connected.Store(true) },
	})
	req, err := http.NewRequestWithContext(ctx, method, reqURL, bytes.NewReader(payload))
	if err != nil {
		return fail(err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.UserAgent)

	once := *c.HTTP
	once.Timeout = 0
	once.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := once.Do(req)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = resp.Body.Close() }()
	content, err := io.ReadAll(resp.Body)
	if err != nil {
		return fail(err)
	}
	return Reply{StatusCode: resp.StatusCode, Body: content}, nil
}

// urlHost returns the host and port of a URL, leaving out a user name and
// password it may hold.
func urlHost(u string) string {
	if parsed, err := url.Parse(u); err == nil && parsed.Host != "" {
		return parsed.Host
	}
	return "the server"
}
