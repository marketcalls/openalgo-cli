package trade

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/client"
	"github.com/marketcalls/openalgo-cli/internal/wire"
)

// Config is what a Client needs. Nothing in it is checked until a call is made.
type Config struct {
	// BaseURL is the address of the REST API, such as http://127.0.0.1:5000/api/v1.
	BaseURL string
	APIKey  string
	// Strategy is the name the server's logs show for the orders.
	Strategy  string
	UserAgent string
	// Dial replaces the network, for tests with a server in memory. Nil uses the
	// network.
	Dial func(ctx context.Context, network, address string) (net.Conn, error)
}

// Client is the Gateway that talks to a real server.
type Client struct {
	orders   *client.Client
	reads    *client.Client
	strategy string
}

var _ Gateway = (*Client)(nil)

// New returns a Client. It makes no request.
func New(cfg Config) *Client {
	dial := cfg.Dial
	if dial == nil {
		dial = (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	}
	connect := func(change func(*http.Transport)) *client.Client {
		transport := &http.Transport{
			Proxy:               http.ProxyFromEnvironment,
			DialContext:         dial,
			TLSHandshakeTimeout: 5 * time.Second,
			IdleConnTimeout:     90 * time.Second,
		}
		change(transport)
		return &client.Client{
			HTTP:      &http.Client{Transport: transport},
			BaseURL:   strings.TrimRight(cfg.BaseURL, "/"),
			APIKey:    cfg.APIKey,
			UserAgent: cfg.UserAgent,
		}
	}
	return &Client{
		strategy: cfg.Strategy,
		// An order on a reused connection fails without a reply when the server has
		// just closed it, and then no one knows whether it was placed.
		orders: connect(func(t *http.Transport) { t.DisableKeepAlives = true }),
		reads: connect(func(t *http.Transport) {
			t.ForceAttemptHTTP2 = true
			t.MaxIdleConnsPerHost = 8 // the engine asks for several things at once
		}),
	}
}

// CloseIdle closes the connections that wait for another read. They would otherwise stay
// open for a while after the last one, in a program that goes on without this Client.
func (c *Client) CloseIdle() { c.reads.HTTP.CloseIdleConnections() }

// How long a read may take. The server asks the broker for most of them.
const (
	quickRead = 10 * time.Second
	heavyRead = 30 * time.Second
	// chainRead covers a full option chain, for which the server reads the quote
	// of every contract.
	chainRead = 90 * time.Second
)

// answer is where and when the reply to a read came from.
type answer struct {
	// mode is ModeUnknown for an error that does not name one.
	mode Mode
	// at is when the reply arrived, or zero when there was none.
	at time.Time
	// status is the HTTP status, or 0 when there was no reply.
	status int
	// message is the server's own text.
	message string
}

// read asks for something and decodes the whole reply into v. The error is
// always a *ReadError.
func (c *Client) read(ctx context.Context, limit time.Duration, path string, body map[string]any, v any) (answer, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	reply, err := c.reads.Once(ctx, http.MethodPost, path, nil, body)
	if err != nil {
		return answer{}, &ReadError{Failure: FailureUnreachable, Message: wire.Line(err.Error())}
	}

	got := answer{at: time.Now(), status: reply.StatusCode}
	var envelope struct {
		Status wire.Text  `json:"status"`
		Mode   *wire.Text `json:"mode"`
	}
	if wire.Decode(reply.Body, &envelope) != nil || envelope.Status == "" {
		// A page instead of JSON: from a proxy, or the server's own error page.
		page := readError(reply.StatusCode, "")
		page.Foreign = true
		return got, page
	}
	failed := envelope.Status != statusSuccess || reply.StatusCode >= http.StatusMultipleChoices
	switch {
	case envelope.Mode != nil:
		got.mode = ParseMode(string(*envelope.Mode))
	case !failed:
		got.mode = ModeLive
	}
	if failed {
		_, message, _ := reply.Envelope()
		got.message = c.clean(message)
		return got, readError(reply.StatusCode, got.message)
	}
	if err := wire.Decode(reply.Body, v); err != nil {
		return got, errBadReply
	}
	return got, nil
}

// statusSuccess is the status field of every reply that is not an error.
const statusSuccess = "success"

var errBadReply = &ReadError{Failure: FailureBadReply, Message: "OpenAlgo sent a reply this program cannot read"}

func readError(status int, message string) *ReadError {
	e := &ReadError{Message: message, Status: status}
	switch {
	case status == http.StatusUnauthorized, status == http.StatusForbidden:
		e.Failure = FailureRefused
	case status == http.StatusTooManyRequests:
		e.Failure = FailureRateLimited
	case status == http.StatusNotFound:
		e.Failure = FailureNotFound
	case status >= http.StatusInternalServerError:
		e.Failure = FailureServer
	case message == "":
		e.Failure, e.Message = FailureBadReply, errBadReply.Message
	}
	if e.Message == "" {
		e.Message = fmt.Sprintf("OpenAlgo answered HTTP %d %s", status, http.StatusText(status))
	}
	return e
}

// clean makes a text of the server fit to be shown and logged.
func (c *Client) clean(text string) string { return wire.Line(c.orders.Scrub(text)) }

// list decodes the rows of a reply. A row that is not readable at all makes the
// whole read fail: leaving it out would look as if the server had not reported
// something.
func list[T any](raw json.RawMessage, row func(json.RawMessage) (T, error)) ([]T, error) {
	var rows []json.RawMessage
	if err := json.Unmarshal(raw, &rows); err != nil || rows == nil {
		return nil, errBadReply
	}
	out := make([]T, 0, len(rows))
	for _, data := range rows {
		value, err := row(data)
		if err != nil {
			return nil, errBadReply
		}
		out = append(out, value)
	}
	return out, nil
}
