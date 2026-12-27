package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/config"
	"github.com/marketcalls/openalgo-cli/internal/useragent"
	"github.com/marketcalls/openalgo-cli/internal/wire"
)

const (
	ExitAPIError  = 1
	ExitAuthError = 2
)

const maxRetries = 3

// The longest wait before a request is repeated after a 429. A trader who sent an
// order looked at the price of this moment, so an order waits for no longer than a
// breath. When the server asks for more, the command ends and says so.
const (
	longestWriteWait = 2 * time.Second
	longestReadWait  = 10 * time.Second
)

type Client struct {
	HTTP      *http.Client
	BaseURL   string
	APIKey    string
	UserAgent string
	Verbose   bool
	Debug     bool
	Quiet     bool
	Trace     bool
	Timeout   time.Duration
	// SlowOp is set for operations that can run for minutes. When a gateway
	// gives up on one (504), repeating it would start the same heavy work again.
	SlowOp bool
}

type APIError struct {
	StatusCode int    `json:"-"`
	Status     string `json:"status"`
	Message    string `json:"message"`
	Method     string `json:"method,omitempty"`
	Path       string `json:"path,omitempty"`
	RequestID  string `json:"request_id,omitempty"`
	hint       string
	retryAfter time.Duration
	// envelope is true when the body was a well-formed OpenAlgo
	// {"status":"error","message":...} reply: the handler ran and gave a
	// definite answer, so repeating the request would not change it.
	envelope bool
	// transport is true when no HTTP response arrived (timeout, reset,
	// refused, ...). unsent narrows that to failures before the request
	// could have left the machine (DNS lookup or dial), where a retry is
	// always safe.
	transport bool
	unsent    bool
	// timedOut is true when the server was reached but its reply was not
	// complete before the timeout.
	timedOut bool
	// notAnswered is true when a reply with a 2xx status did not come from OpenAlgo
	// or arrived in part, so it says nothing about the request.
	notAnswered bool
}

// NewError builds an APIError that did not come from an HTTP response, such
// as a local validation failure, with an optional hint.
func NewError(message, hint string) *APIError {
	return &APIError{Message: message, hint: hint}
}

func (e *APIError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("API error (HTTP %d)", e.StatusCode)
	}
	if e.StatusCode > 0 {
		return fmt.Sprintf("%s (HTTP %d)", e.Message, e.StatusCode)
	}
	return e.Message
}

// ExitCode maps the error to a process exit code. OpenAlgo answers an
// invalid or missing API key, and an ended broker session, with 401 or 403,
// so both are auth errors.
func (e *APIError) ExitCode() int {
	if e.StatusCode == 401 || e.StatusCode == 403 {
		return ExitAuthError
	}
	return ExitAPIError
}

func (e *APIError) Hint() string {
	if e.hint != "" {
		return e.hint
	}
	switch e.StatusCode {
	case 400:
		return "Validation error. Check parameter values. Common issues: unknown symbol, wrong exchange, bad price type, or missing required fields."
	case 401, 403:
		return refusedHint(e.StatusCode, e.Message)
	case 404:
		return "Not found. Check the symbol, order ID, or strategy ID, and that the broker session is logged in."
	case 429:
		return rateLimitHint(e, readRequest)
	case 500, 502, 503:
		return "Server or broker error. Check that OpenAlgo is running and the broker session is active (`openalgo doctor`)."
	case 504:
		return "A proxy in front of OpenAlgo gave up before the server finished. Raise the read timeout of the proxy, or ask for less, such as a shorter date range."
	}
	return ""
}

// refusedHint explains a 401 or 403. OpenAlgo sends 403 "Invalid openalgo
// apikey" both for a wrong key and for a valid key whose broker session has
// ended, so that hint names both. It sends 401 only from operations that check
// the key and need no broker. Any other refusal is not about the key, so the
// hint must not send the user off to replace it.
func refusedHint(status int, message string) string {
	msg := strings.ToLower(message)
	switch {
	case strings.Contains(msg, "semi-auto"):
		return "Semi-Auto mode is on, so OpenAlgo does not allow this action through the API. The API key is fine. Do it in the OpenAlgo dashboard, or switch the order mode to Auto on the API Key page."
	case strings.Contains(msg, "broker session"), strings.Contains(msg, "broker login"):
		return "The API key is fine, but the broker is not logged in. Complete the broker login in the OpenAlgo dashboard and retry. Broker sessions usually end daily."
	case !strings.Contains(msg, "apikey") && !strings.Contains(msg, "api key"):
		return "OpenAlgo, or a proxy in front of it, refused this request. The error message is the only reason it gave."
	case status == 401:
		return "The API key is missing or wrong. Copy it from API Key in the OpenAlgo dashboard, then run `openalgo profile login` or set OPENALGO_API_KEY."
	}
	return "Either the broker session has ended or the API key is wrong; OpenAlgo reports both the same way. First check the broker login in the OpenAlgo dashboard, because sessions usually end daily. If the broker is logged in, copy the key from API Key in the dashboard and run `openalgo profile login`. `openalgo doctor` tells the two apart."
}

var Version = "dev"

func New(cfg *config.Resolved) *Client {
	return &Client{
		HTTP:      &http.Client{Timeout: 30 * time.Second},
		BaseURL:   strings.TrimRight(cfg.BaseURL, "/"),
		APIKey:    cfg.APIKey,
		UserAgent: useragent.Build(Version),
		Timeout:   30 * time.Second,
	}
}

func (c *Client) SetTimeout(d time.Duration) {
	c.Timeout = d
	c.HTTP.Timeout = d
}

// Do sends a request for an idempotent (read-only) operation. 429 and 5xx
// responses are retried with exponential backoff, except a 504 when SlowOp is
// set.
func (c *Client) Do(method, path string, params url.Values, body any) (json.RawMessage, error) {
	return c.request(method, c.BaseURL+path, params, body, readRequest)
}

// DoWrite sends a request for an operation with side effects (placing,
// modifying or canceling orders, starting strategies, ...). OpenAlgo has no
// idempotency key, so a 5xx after the broker accepted an order must not be
// replayed. Only a 429 of OpenAlgo's own rate limiter, which answers before the
// handler runs, is retried, and only after a short wait.
func (c *Client) DoWrite(method, path string, params url.Values, body any) (json.RawMessage, error) {
	return c.request(method, c.BaseURL+path, params, body, writeRequest)
}

// DoNotify sends a message to a chat channel. Like DoWrite it retries only that
// 429, so a message is never sent twice, but it trusts an OpenAlgo error body
// on a 5xx: the handler answered, and nothing is at risk as with an order.
func (c *Client) DoNotify(method, path string, params url.Values, body any) (json.RawMessage, error) {
	return c.request(method, c.BaseURL+path, params, body, notifyRequest)
}

func (c *Client) Get(path string, params url.Values) (json.RawMessage, error) {
	return c.Do(http.MethodGet, path, params, nil)
}

func (c *Client) Post(path string, body any) (json.RawMessage, error) {
	return c.Do(http.MethodPost, path, nil, body)
}

// RawRequest sends a request to a full URL. It is used by `openalgo api`,
// where the CLI cannot know whether the endpoint is safe to replay, so it is
// treated as a write.
func (c *Client) RawRequest(method, fullURL string, body any) (json.RawMessage, error) {
	return c.request(method, fullURL, nil, body, writeRequest)
}

// RawRead is RawRequest for an operation that is known to change nothing, so that a
// failure is not reported as an order that may have been placed.
func (c *Client) RawRead(method, fullURL string, body any) (json.RawMessage, error) {
	return c.request(method, fullURL, nil, body, rawReadRequest)
}

// requestKind decides what is retried and how a failure is reported.
type requestKind int

const (
	readRequest    requestKind = iota
	rawReadRequest             // a read that is not repeated after a server error
	writeRequest
	notifyRequest
)

func (c *Client) request(method, reqURL string, params url.Values, body any, kind requestKind) (json.RawMessage, error) {
	reqURL, payload, err := c.authenticate(method, reqURL, params, body)
	if err != nil {
		return nil, err
	}

	var lastErr error
	for attempt := range maxRetries {
		result, err := c.do(method, reqURL, payload, kind)
		if err == nil {
			return result, nil
		}
		lastErr = err

		apiErr, ok := err.(*APIError)
		retry := ok && isRetryable(apiErr, kind)
		if retry && c.SlowOp && apiErr.StatusCode == 504 {
			retry = false
		}
		var delay time.Duration
		if retry {
			longest := longestReadWait
			if kind == writeRequest || kind == notifyRequest {
				longest = longestWriteWait
			}
			delay = retryDelay(apiErr, attempt)
			retry = delay <= longest
		}
		if !retry || attempt == maxRetries-1 {
			switch {
			case ok && (kind == readRequest || kind == rawReadRequest) && apiErr.timedOut:
				apiErr.Message = fmt.Sprintf("no complete reply from %s within %g seconds", c.scrub(stripQuery(reqURL)), c.HTTP.Timeout.Seconds())
				apiErr.hint = readTimeoutHint
			case ok && kind == writeRequest:
				markOutcomeUnknown(apiErr)
			case ok && kind == notifyRequest:
				markNotifyFailure(apiErr)
			}
			if ok && apiErr.StatusCode == http.StatusTooManyRequests {
				apiErr.hint = rateLimitHint(apiErr, kind)
			}
			return nil, err
		}

		if c.Verbose {
			fmt.Fprintf(os.Stderr, "  retrying in %s (attempt %d/%d)\n", delay, attempt+1, maxRetries)
		} else if !c.Quiet && apiErr.StatusCode == 429 {
			fmt.Fprintf(os.Stderr, "Rate limited, retrying in %s...\n", delay)
		}
		time.Sleep(delay)
	}
	return nil, lastErr
}

// authenticate injects the API key. OpenAlgo reads it from the JSON body for
// POST requests and from the `apikey` query parameter for GET requests.
func (c *Client) authenticate(method, reqURL string, params url.Values, body any) (string, []byte, error) {
	q := url.Values{}
	for k, v := range params {
		q[k] = v
	}

	var payload []byte
	if method == http.MethodGet || method == http.MethodDelete {
		if c.APIKey != "" && q.Get("apikey") == "" && !strings.Contains(reqURL, "apikey=") {
			q.Set("apikey", c.APIKey)
		}
	} else {
		obj, err := toObject(body)
		if err != nil {
			return "", nil, err
		}
		if _, ok := obj["apikey"]; !ok && c.APIKey != "" {
			obj["apikey"] = c.APIKey
		}
		payload, err = json.Marshal(obj)
		if err != nil {
			return "", nil, fmt.Errorf("encoding request body: %w", err)
		}
	}

	if len(q) > 0 {
		sep := "?"
		if strings.Contains(reqURL, "?") {
			sep = "&"
		}
		reqURL += sep + q.Encode()
	}
	return reqURL, payload, nil
}

// toObject converts a request body into a JSON object so the API key can be
// added alongside the caller's fields.
func toObject(body any) (map[string]any, error) {
	switch v := body.(type) {
	case nil:
		return map[string]any{}, nil
	case map[string]any:
		out := make(map[string]any, len(v)+1)
		for k, val := range v {
			out[k] = val
		}
		return out, nil
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return nil, fmt.Errorf("encoding request body: %w", err)
		}
		out := map[string]any{}
		if err := json.Unmarshal(b, &out); err != nil {
			return nil, fmt.Errorf("request body must be a JSON object: %w", err)
		}
		return out, nil
	}
}

// isRetryable reports whether a failed request is worth repeating. A 500
// that carries an OpenAlgo {"status":"error"} body is a definite answer from
// the handler (OpenAlgo uses 500 for some input errors, such as a bad option
// symbol), so only 500s without one are retried, along with 502/503/504.
//
// A 429 can also come from the broker, or from OpenAlgo in the middle of an
// operation that sends several orders. A write is therefore repeated only after the
// words of the rate limiter in front of OpenAlgo's handlers.
func isRetryable(apiErr *APIError, kind requestKind) bool {
	status := apiErr.StatusCode
	if status == 429 {
		return kind == readRequest || kind == rawReadRequest || apiErr.neverHandled()
	}
	if kind != readRequest {
		return false
	}
	switch status {
	case 502, 503, 504:
		return true
	case 500:
		return !apiErr.envelope
	}
	return false
}

// limiterText is the bare limit, such as "10 per 1 second".
var limiterText = regexp.MustCompile(`^\d+ per \d+ (?:second|minute|hour|day|month|year)$`)

// neverHandled reports whether OpenAlgo's rate limiter refused the request before
// anything else saw it. The limiter answers in the server's own words, or with the
// bare limit in a reply without a status.
func (e *APIError) neverHandled() bool {
	switch {
	case e.StatusCode != http.StatusTooManyRequests:
		return false
	case e.envelope:
		return e.Message == "Rate limit exceeded. Please slow down your requests."
	}
	return limiterText.MatchString(e.Message)
}

// rateLimitHint says after a 429 how long to wait, and of a write whether it was
// sent.
func rateLimitHint(e *APIError, kind requestKind) string {
	hint := "Rate limited. Reduce request frequency or add delays between calls."
	if e.retryAfter > 0 {
		hint = fmt.Sprintf("Rate limited. The server asks to wait %g seconds before the next request.", e.retryAfter.Seconds())
	}
	switch {
	case kind == readRequest || kind == rawReadRequest:
		return hint
	case e.neverHandled():
		return hint + " Nothing was sent, so this can be sent again."
	}
	return hint + " This was not repeated. Unless the message says that nothing was sent, look at the order book before sending it again."
}

// readTimeoutHint is shown when a read was too slow. The server was reached, so
// it must not send the user off to check the host.
const readTimeoutHint = "OpenAlgo was reached but did not finish in time. It may be busy: try again. For a slow command, allow more seconds with --timeout, or ask for less, such as a shorter date range."

// outcomeUnknownHint is shown when a write may have been applied even though
// the CLI saw an error. OpenAlgo has no idempotency key, so blindly repeating
// the command can place a duplicate order. It names the commands that show what
// became of this request: a standing order, for one, is not in the order book.
func outcomeUnknownHint(path string) string {
	const start = "The request may have reached the server. "
	switch {
	case strings.Contains(path, "gttorder"):
		return start + "Look at the standing orders and the order book before sending it again: `openalgo gtt list` and `openalgo order list`."
	case strings.HasSuffix(path, "/closeposition"):
		return start + "Look at the positions and the order book before sending it again: `openalgo position list` and `openalgo order list`."
	case strings.HasSuffix(path, "/analyzer/toggle"):
		return start + "Check with `openalgo analyzer status` whether orders go to the sandbox or to the broker before sending anything else."
	case strings.Contains(path, "/strategy/"):
		return start + "Look at the run and the order book before sending it again: `openalgo strategy status` and `openalgo order list`."
	case isSetting(path):
		return start + "Check it in OpenAlgo before sending it again."
	}
	return start + "Look at the order book before sending it again: `openalgo order list` and `openalgo order trades`."
}

// isSetting reports whether a write concerns only OpenAlgo itself, such as its chart
// preferences, and can place no order.
func isSetting(path string) bool {
	return strings.Contains(path, "/telegram/") || strings.HasSuffix(path, "/chart")
}

// refusals are the server errors that OpenAlgo itself gives before it contacts the
// broker, word for word from its source. A broker's error passes through the server
// with the broker's own status and text, so a status alone proves nothing, and a text
// counts only under its own status.
var refusals = []struct {
	code int
	text *regexp.Regexp
}{
	{500, regexp.MustCompile(`^OpenAlgo could not read your open position from .+, so no order was sent\.`)},
	{501, regexp.MustCompile(`^GTT orders are not supported for broker '`)},
	{503, regexp.MustCompile(`^OpenAlgo could not read whether this account needs your approval for orders, so (?:nothing was sent|analyzer mode was not changed)\.`)},
}

// refusedByOpenAlgo reports whether a server error certainly means that nothing was
// done.
func refusedByOpenAlgo(e *APIError) bool {
	if !e.envelope {
		return false
	}
	if isSetting(e.Path) {
		return true // no broker stands behind it, so OpenAlgo's own word is enough
	}
	for _, known := range refusals {
		if known.code == e.StatusCode && known.text.MatchString(e.Message) {
			return true
		}
	}
	return false
}

// markOutcomeUnknown rewrites the error for a write whose outcome cannot be
// known: the connection failed after the request may have been sent (timeout,
// reset, EOF), the server or a gateway in front of it answered 408 or 5xx, or the
// reply was not OpenAlgo's, was cut off, or was a redirect, which OpenAlgo also sends
// after an error of its own. A 500 is no better than a 502: OpenAlgo answers it for
// every exception, also when the broker took the order and its answer got lost. Dial
// and DNS failures keep their "could not reach" wording since nothing was sent.
func markOutcomeUnknown(e *APIError) {
	switch {
	case e.transport && !e.unsent:
		e.Message = "outcome unknown: " + strings.TrimPrefix(e.Message, "could not reach ")
	case e.StatusCode == http.StatusRequestTimeout, e.StatusCode >= 500 && !refusedByOpenAlgo(e):
		e.Message = "outcome unknown: " + e.Message
	case e.notAnswered, isRedirect(e.StatusCode):
		e.Message = "outcome unknown: " + e.Message + ". Nothing was confirmed"
		e.hint = outcomeUnknownHint(e.Path) + " " + e.hint
		return
	default:
		return
	}
	e.hint = outcomeUnknownHint(e.Path)
}

// markNotifyFailure does the same for a message to a chat channel, where any
// 5xx with an OpenAlgo error body is a definite failure and keeps its message.
// Its hint is replaced too: the usual one for a 5xx is about the broker.
func markNotifyFailure(e *APIError) {
	switch {
	case e.transport && !e.unsent:
		e.Message = "outcome unknown: " + strings.TrimPrefix(e.Message, "could not reach ")
	case e.notAnswered, isRedirect(e.StatusCode), e.StatusCode >= 500 && !e.envelope:
		e.Message = "outcome unknown: " + e.Message
	case e.StatusCode >= 500:
		e.hint = "OpenAlgo reported that the message was not delivered. If the service did not answer in time, the message can still have arrived: check the channel before sending it again. Otherwise check the channel's settings in the OpenAlgo dashboard."
		return
	default:
		return
	}
	e.hint = "The message may have been sent. Check the channel before sending it again."
}

// notSent reports whether a transport error happened before the request
// could have been written: a DNS failure or a failed dial (e.g. connection
// refused).
func notSent(err error) bool {
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return true
	}
	var opErr *net.OpError
	return errors.As(err, &opErr) && opErr.Op == "dial"
}

func retryDelay(apiErr *APIError, attempt int) time.Duration {
	if apiErr.StatusCode == 429 && apiErr.retryAfter > 0 {
		return apiErr.retryAfter
	}
	base := time.Duration(math.Pow(2, float64(attempt))) * 500 * time.Millisecond
	jitter := time.Duration(rand.Int64N(int64(base/2) + 1))
	return base + jitter
}

// parseRetryAfter reads the wait a server asks for, in seconds or as a time of day. It
// is 0 when the header is missing or unreadable.
func parseRetryAfter(header string) time.Duration {
	header = strings.TrimSpace(header)
	if secs, err := strconv.Atoi(header); err == nil {
		return time.Duration(min(max(secs, 0), 24*60*60)) * time.Second
	}
	if at, err := http.ParseTime(header); err == nil {
		return max(time.Until(at), 0).Round(time.Second)
	}
	return 0
}

func (c *Client) do(method, reqURL string, payload []byte, kind requestKind) (json.RawMessage, error) {
	start := time.Now()

	var bodyReader io.Reader
	if payload != nil {
		bodyReader = bytes.NewReader(payload)
	}

	req, err := http.NewRequest(method, reqURL, bodyReader)
	if err != nil {
		return nil, fmt.Errorf("creating request: %w", err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.UserAgent)

	if c.Debug {
		fmt.Fprintf(os.Stderr, "> %s %s\n", method, c.scrub(reqURL))
		c.debugHeaders(">", req.Header)
		if len(payload) > 0 {
			fmt.Fprintf(os.Stderr, "> %s\n", c.scrub(string(payload)))
		}
	}

	var tt *traceTimings
	if c.Trace {
		tt = newTrace(os.Stderr, method, c.scrub(reqURL))
		req = req.WithContext(httptrace.WithClientTrace(req.Context(), tt.clientTrace()))
	}

	// A timeout alone does not tell a slow server from one that was never
	// reached, such as a host that swallows packets.
	var connected atomic.Bool
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { connected.Store(true) },
	}))

	path := c.scrub(urlPath(reqURL))
	httpClient := *c.HTTP
	httpClient.CheckRedirect = NoRedirect
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, &APIError{
			Message:   fmt.Sprintf("could not reach %s: %v", c.scrub(reqURL), c.scrubErr(err)),
			Method:    method,
			Path:      path,
			hint:      "check that OpenAlgo is running and the host is correct. Run `openalgo doctor` to verify configuration",
			transport: true,
			unsent:    notSent(err),
			timedOut:  connected.Load() && errors.Is(err, context.DeadlineExceeded),
		}
	}
	defer func() { _ = resp.Body.Close() }()

	elapsed := time.Since(start)
	if tt != nil {
		tt.finish(os.Stderr, resp.StatusCode, elapsed)
	} else if c.Verbose {
		fmt.Fprintf(os.Stderr, "%s %s -> %d (%dms)\n", method, c.scrub(reqURL), resp.StatusCode, elapsed.Milliseconds())
	}

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, &APIError{
			Message:   fmt.Sprintf("reading response from %s: %v", path, c.scrubErr(err)),
			Method:    method,
			Path:      path,
			transport: true,
			timedOut:  errors.Is(err, context.DeadlineExceeded),
		}
	}

	if c.Debug {
		fmt.Fprintf(os.Stderr, "< %s %s\n", resp.Proto, resp.Status)
		c.debugHeaders("<", resp.Header)
		if len(respBody) > 0 {
			fmt.Fprintf(os.Stderr, "< %s\n", c.scrub(string(respBody)))
		}
	}

	if isRedirect(resp.StatusCode) {
		apiErr := Redirected(resp)
		apiErr.Message, apiErr.hint = c.scrub(apiErr.Message), c.scrub(apiErr.hint)
		apiErr.Method, apiErr.Path = method, path
		return nil, apiErr
	}

	if resp.StatusCode >= 400 {
		apiErr := &APIError{StatusCode: resp.StatusCode, Method: method, Path: path, RequestID: resp.Header.Get("X-Request-Id")}
		if env, ok := parseErrorBody(respBody); ok {
			apiErr.Status, apiErr.Message, apiErr.envelope = env.status, env.message, env.status == "error"
		}
		if apiErr.Message == "" {
			apiErr.Message = strings.TrimSpace(string(respBody))
			if apiErr.Message == "" || looksLikeHTML(apiErr.Message) {
				apiErr.Message = http.StatusText(resp.StatusCode)
				if looksLikeHTML(string(respBody)) {
					apiErr.hint = "Received a non-API (HTML) response. Verify the host with `openalgo doctor`: it should point at the OpenAlgo server, e.g. http://127.0.0.1:5000."
				}
			}
		}
		if resp.StatusCode == 429 {
			apiErr.retryAfter = parseRetryAfter(resp.Header.Get("Retry-After"))
		}
		return nil, apiErr
	}

	// OpenAlgo occasionally reports failures in a 200 response with
	// {"status": "error"}. Surface those as errors so the exit code is honest.
	if env, ok := parseErrorBody(respBody); ok && env.status == "error" {
		msg := env.message
		if msg == "" {
			msg = "request failed"
		}
		return nil, &APIError{StatusCode: resp.StatusCode, Status: "error", Message: msg, Method: method, Path: path, envelope: true}
	}

	if problem := notAnAnswer(kind, path, resp.Header.Get("Content-Type"), respBody); problem != "" {
		return nil, &APIError{StatusCode: resp.StatusCode, Message: c.scrub(problem), Method: method, Path: path, hint: notAnsweredHint, notAnswered: true}
	}

	if len(respBody) == 0 {
		return nil, nil
	}

	return json.RawMessage(respBody), nil
}

const notAnsweredHint = "Something other than OpenAlgo can have answered, such as a login page or a proxy. Verify the host with `openalgo doctor`: it should point at the OpenAlgo server."

// webPagePath is the one operation whose reply is a web page by design.
const webPagePath = "/portfolio/tearsheet"

// notAnAnswer says what is wrong with a body that came with a 2xx status, or "". A
// login page, a proxy and a hotel network all answer with 200, and a reply can be cut
// off, so for a write only OpenAlgo's own word for success counts. A read can return
// CSV or text, so there only a web page, or nothing at all, cannot be the answer.
func notAnAnswer(kind requestKind, path, contentType string, body []byte) string {
	page := looksLikeHTML(string(body)) && !strings.HasSuffix(path, webPagePath)
	empty := len(bytes.TrimSpace(body)) == 0
	if kind == readRequest || kind == rawReadRequest {
		switch {
		case page:
			return "the reply is a web page, not an answer from OpenAlgo"
		case empty && strings.Contains(path, "/ticker/") && strings.HasPrefix(contentType, "text/plain"):
			return "" // the candles as text, of a time that has none
		case empty && kind == readRequest:
			return "the reply is empty"
		}
		return ""
	}
	var fields struct {
		Status wire.Text `json:"status"`
	}
	err := wire.Decode(body, &fields)
	switch {
	case page:
		return "the reply is a web page, not an answer from OpenAlgo"
	case empty:
		return "the reply is empty"
	case err != nil:
		return "the reply is not an answer from OpenAlgo, or only a part of one: " + excerpt(body)
	case fields.Status != "success":
		return "the reply does not say that it worked: " + excerpt(body)
	}
	return ""
}

// excerpt is the beginning of a reply in one line.
func excerpt(body []byte) string {
	const most = 200
	text := []rune(wire.Line(string(body)))
	if len(text) > most {
		return string(text[:most]) + "..."
	}
	return string(text)
}

// QueuedForApproval reports whether a successful order reply means the order
// was queued in the Action Center (Semi-Auto mode) instead of being placed,
// and the pending order's ID when the reply has one. OpenAlgo sends the ID as
// a number; a string is accepted too.
func QueuedForApproval(raw json.RawMessage) (pendingID string, queued bool) {
	var reply struct {
		Mode           any             `json:"mode"`
		PendingOrderID json.RawMessage `json:"pending_order_id"`
	}
	if json.Unmarshal(raw, &reply) != nil {
		return "", false
	}
	if json.Unmarshal(reply.PendingOrderID, &pendingID) != nil {
		var n json.Number
		if json.Unmarshal(reply.PendingOrderID, &n) == nil {
			pendingID = n.String()
		}
	}
	return pendingID, pendingID != "" || reply.Mode == "semi_auto"
}

type errorBody struct {
	status  string
	message string
}

// parseErrorBody reads an OpenAlgo JSON reply's status and message. The
// message may be a string or, for request validation failures, an object of
// field errors ({"interval": ["Must be one of: ..."]}); objects are flattened
// to "interval: Must be one of: ...". Field errors in a separate "errors"
// object are appended the same way. ok is false when the body is not a JSON
// object.
func parseErrorBody(body []byte) (errorBody, bool) {
	var raw struct {
		Status  string          `json:"status"`
		Message json.RawMessage `json:"message"`
		Errors  json.RawMessage `json:"errors"`
	}
	if json.Unmarshal(body, &raw) != nil {
		return errorBody{}, false
	}
	msg := flattenMessage(raw.Message)
	if details := flattenMessage(raw.Errors); details != "" && details != msg {
		if msg == "" {
			msg = details
		} else {
			msg += ": " + details
		}
	}
	return errorBody{status: raw.Status, message: msg}, true
}

// flattenMessage renders a JSON message value as one line of text: strings
// as-is, arrays joined with "; ", objects as "field: msg; field2: msg" with
// keys sorted so the text is stable.
func flattenMessage(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return ""
	}
	return flattenValue(v)
}

func flattenValue(v any) string {
	switch val := v.(type) {
	case nil:
		return ""
	case string:
		return val
	case []any:
		parts := make([]string, 0, len(val))
		for _, item := range val {
			if s := flattenValue(item); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "; ")
	case map[string]any:
		keys := make([]string, 0, len(val))
		for k := range val {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			if s := flattenValue(val[k]); s != "" {
				parts = append(parts, k+": "+s)
			}
		}
		return strings.Join(parts, "; ")
	default:
		return fmt.Sprint(val)
	}
}

func stripQuery(u string) string {
	if i := strings.IndexByte(u, '?'); i >= 0 {
		return u[:i]
	}
	return u
}

// urlPath returns just the path of a request URL (e.g. /api/v1/placeorder)
// for error reports; the host is already known and the query may hold the key.
func urlPath(u string) string {
	if parsed, err := url.Parse(u); err == nil && parsed.Path != "" {
		return parsed.Path
	}
	return stripQuery(u)
}

func looksLikeHTML(s string) bool {
	s = strings.TrimSpace(s)
	s = strings.ToLower(s[:min(len(s), len("<!doctype"))]) // the rest can be a long list
	return strings.HasPrefix(s, "<!doctype") || strings.HasPrefix(s, "<html")
}

// debugHeaders prints headers sorted by name so runs can be diffed.
func (c *Client) debugHeaders(prefix string, h http.Header) {
	names := make([]string, 0, len(h))
	for name := range h {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		for _, v := range h[name] {
			fmt.Fprintf(os.Stderr, "%s %s: %s\n", prefix, name, c.scrub(v))
		}
	}
}

func (c *Client) scrub(s string) string {
	if c.APIKey != "" {
		s = strings.ReplaceAll(s, c.APIKey, "[REDACTED]")
		s = strings.ReplaceAll(s, url.QueryEscape(c.APIKey), "[REDACTED]")
	}
	return s
}

func (c *Client) scrubErr(err error) error {
	if err == nil {
		return nil
	}
	msg := c.scrub(err.Error())
	if msg == err.Error() {
		return err
	}
	return fmt.Errorf("%s", msg)
}

// traceTimings prints each HTTP phase to stderr as it completes.
type traceTimings struct {
	w                      io.Writer
	dnsStart, connectStart time.Time
	tlsStart, wroteRequest time.Time
	gotFirstByte           time.Time
}

func newTrace(w io.Writer, method, url string) *traceTimings {
	fmt.Fprintf(w, "trace: %s %s\n", method, url)
	return &traceTimings{w: w}
}

func (t *traceTimings) clientTrace() *httptrace.ClientTrace {
	return &httptrace.ClientTrace{
		DNSStart: func(_ httptrace.DNSStartInfo) { t.dnsStart = time.Now() },
		DNSDone: func(_ httptrace.DNSDoneInfo) {
			fmt.Fprintf(t.w, "  dns:     %dms\n", time.Since(t.dnsStart).Milliseconds())
		},
		ConnectStart: func(_, _ string) { t.connectStart = time.Now() },
		ConnectDone: func(_, addr string, _ error) {
			fmt.Fprintf(t.w, "  tcp:     %dms  (%s)\n", time.Since(t.connectStart).Milliseconds(), addr)
		},
		TLSHandshakeStart: func() { t.tlsStart = time.Now() },
		TLSHandshakeDone: func(_ tls.ConnectionState, _ error) {
			fmt.Fprintf(t.w, "  tls:     %dms\n", time.Since(t.tlsStart).Milliseconds())
		},
		WroteRequest:         func(_ httptrace.WroteRequestInfo) { t.wroteRequest = time.Now() },
		GotFirstResponseByte: func() { t.gotFirstByte = time.Now() },
		GotConn: func(info httptrace.GotConnInfo) {
			if info.Reused {
				fmt.Fprintf(t.w, "  conn:    reused (%s)\n", info.Conn.RemoteAddr())
			}
		},
	}
}

func (t *traceTimings) finish(w io.Writer, status int, elapsed time.Duration) {
	if !t.wroteRequest.IsZero() && !t.gotFirstByte.IsZero() {
		fmt.Fprintf(w, "  ttfb:    %dms\n", t.gotFirstByte.Sub(t.wroteRequest).Milliseconds())
	}
	fmt.Fprintf(w, "  total:   %dms -> %d\n", elapsed.Milliseconds(), status)
}
