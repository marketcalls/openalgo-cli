package trade

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/client"
	"github.com/marketcalls/openalgo-cli/internal/wire"
)

// ModeSetter changes the mode of the server. It is not part of Gateway, so that
// only a program that offers the switch to the trader can reach it.
//
// The mode belongs to the server: one switch changes it for every program that
// uses the server, and in live mode new orders are real. Call it only when the
// trader has just confirmed the switch, never by itself.
type ModeSetter interface {
	// SetMode asks the server for a mode, once. It sets the mode and does not flip
	// it. It can take 40 seconds, because the server may wait 30 for another change
	// to end. Ending the context of a request that has left the machine does not
	// undo it: the outcome is then SwitchUnknown.
	//
	// The result never says which mode the server is in, not even after
	// SwitchDone. Only Gateway.Mode does, asked after this call has returned.
	SetMode(ctx context.Context, mode Mode) SwitchResult
}

// SwitchOutcome is what became of a request to change the mode.
type SwitchOutcome uint8

const (
	// SwitchUnknown is everything that is not certainly one of the others: a lost
	// reply, no reply in time, HTTP 500, a page instead of JSON, or a success that
	// does not name the mode asked for. The server may have switched, and it may
	// still do so a while later. It is the zero value on purpose.
	SwitchUnknown SwitchOutcome = iota
	// SwitchDone: the server says that it is in the mode asked for.
	SwitchDone
	// SwitchBusy: this request changed nothing and will not, but another change was
	// running. The mode may be changing right now.
	SwitchBusy
	// SwitchRefused: the server certainly changed nothing, and the message says why.
	SwitchRefused
	// SwitchNotSent: the request certainly never left this computer.
	SwitchNotSent
)

func (o SwitchOutcome) String() string {
	switch o {
	case SwitchDone:
		return "done"
	case SwitchBusy:
		return "another change was running"
	case SwitchRefused:
		return "refused"
	case SwitchNotSent:
		return "not sent"
	}
	return "unknown"
}

// SwitchResult is the answer to a request to change the mode. There is no separate
// error: Outcome says everything a caller may act on.
type SwitchResult struct {
	Outcome SwitchOutcome
	// Message is the reason given by the server or by this program, for the trader
	// to read. It is empty only for SwitchDone. Never decide anything by its text.
	Message string
	// SentAt is when the request started and EndedAt when it ended, with a reply or
	// without one.
	SentAt  time.Time
	EndedAt time.Time
}

var _ ModeSetter = (*Client)(nil)

// switchTimeout is how long a change of the mode may take. The server waits up to
// 30 seconds for another change and then still has to make this one.
const switchTimeout = 40 * time.Second

// SetMode implements ModeSetter.
func (c *Client) SetMode(ctx context.Context, mode Mode) SwitchResult {
	result := SwitchResult{SentAt: time.Now()}
	if !mode.known() {
		result.Outcome, result.EndedAt = SwitchNotSent, result.SentAt
		result.Message = "it was not said whether to switch to live or sandbox mode"
		return result
	}
	ctx, cancel := context.WithTimeout(ctx, switchTimeout)
	defer cancel()

	raw, err := c.orders.Once(ctx, http.MethodPost, "/analyzer/toggle", nil, map[string]any{"mode": mode == ModeSandbox})
	result.EndedAt = time.Now()
	if err != nil {
		result.Message = wire.Line(err.Error())
		var noReply *client.NoReplyError
		if errors.As(err, &noReply) && !noReply.Sent {
			result.Outcome = SwitchNotSent
		}
		return result
	}

	reply := readOrderReply(raw)
	if reply.success {
		result.Outcome, result.Message = switched(raw.Body, mode)
		return result
	}
	result.Outcome, result.Message = reply.outcomeOfSwitch(), c.clean(reply.message)
	switch {
	case result.Message == "":
		result.Message = readError(raw.StatusCode, "").Message
	case result.Outcome == SwitchRefused && notAccepted.MatchString(reply.message):
		result.Message += ": the API key is wrong, or the broker login has ended"
	}
	return result
}

// switched checks that a success is about the mode asked for. The server reads the
// mode back after writing it and always names it.
func switched(body []byte, asked Mode) (SwitchOutcome, string) {
	var reply struct {
		Data struct {
			Mode wire.Text `json:"mode"`
		} `json:"data"`
	}
	if wire.Decode(body, &reply) != nil || reply.Data.Mode == "" {
		return SwitchUnknown, "the server reported success but did not say which mode it is in"
	}
	switch named := ParseMode(string(reply.Data.Mode)); {
	case named == asked:
		return SwitchDone, ""
	case named.known():
		return SwitchUnknown, "the server was asked for " + strings.ToUpper(string(asked)) + " and reported success, but named " + strings.ToUpper(string(named))
	}
	return SwitchUnknown, "the server reported success but named a mode this program does not know"
}

// The two texts with which the server refuses a switch by HTTP 403, word for word
// from its source. It writes the second also when the key is right and the broker
// login has ended. A 403 with another text can come from anywhere.
var (
	needsApproval = regexp.MustCompile(`^Analyzer mode cannot be switched through the API while Semi-Auto mode is on\.`)
	notAccepted   = regexp.MustCompile(`^Invalid (?:openalgo apikey|API key)$`)
)

// outcomeOfSwitch sorts a reply that is not a success. No broker takes part in a
// switch, so an error in the server's own form comes from OpenAlgo itself, and the
// status code says how far it got. Without that form it is the page of a proxy, or
// the server's own error page, and its status code proves nothing.
func (r *orderReply) outcomeOfSwitch() SwitchOutcome {
	if !r.failure || r.message == "" {
		return SwitchUnknown
	}
	switch r.code {
	case http.StatusConflict:
		return SwitchBusy
	case http.StatusBadRequest, http.StatusTooManyRequests, http.StatusServiceUnavailable:
		return SwitchRefused
	case http.StatusForbidden:
		if needsApproval.MatchString(r.message) || notAccepted.MatchString(r.message) {
			return SwitchRefused
		}
	}
	return SwitchUnknown
}
