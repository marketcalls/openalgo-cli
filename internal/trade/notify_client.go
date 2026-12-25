package trade

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/client"
	"github.com/marketcalls/openalgo-cli/internal/wire"
)

var _ Notifier = (*Client)(nil)

// notifyTimeout is how long a message may take. The server gives a service up to 30
// seconds and then says what became of it.
const notifyTimeout = 35 * time.Second

// markdown makes telegram show the signs that it would otherwise take for formats.
var markdown = strings.NewReplacer("_", `\_`, "*", `\*`, "`", "\\`", "[", `\[`)

// Notify implements Notifier.
func (c *Client) Notify(ctx context.Context, channel Channel, note Note) error {
	if !slices.Contains(Channels(), channel) {
		return &ReadError{Message: "OpenAlgo has no messaging service called " + string(channel)}
	}
	// Without waiting, the server answers success before it has tried.
	body := map[string]any{"message": note.Text, "wait_for_delivery": true}
	switch channel {
	case Telegram:
		body["message"], body["username"] = markdown.Replace(note.Text), note.Username
	case WhatsApp:
		body["self"] = true
	}

	ctx, cancel := context.WithTimeout(ctx, notifyTimeout)
	defer cancel()
	// Like an order it gets a connection of its own, since one that was just closed
	// would leave open whether the message is on its way.
	raw, err := c.orders.Once(ctx, http.MethodPost, "/"+string(channel)+"/notify", nil, body)
	if err != nil {
		message := wire.Line(err.Error())
		var noReply *client.NoReplyError
		if errors.As(err, &noReply) && noReply.Sent {
			message += "; it may still arrive"
		}
		return &ReadError{Failure: FailureUnreachable, Message: message}
	}

	status, message, ok := raw.Envelope()
	message = c.clean(message)
	if !ok || status != statusSuccess || raw.StatusCode >= http.StatusMultipleChoices {
		return readError(raw.StatusCode, message)
	}
	return notDelivered(channel, raw.Body, message)
}

// notDelivered reads a reply that says success. The server says so too when
// telegram did not take the message, which it then keeps and tries again.
func notDelivered(channel Channel, body []byte, message string) error {
	if channel == WhatsApp {
		var reply struct {
			Data struct {
				Sent []wire.Text `json:"sent"`
			} `json:"data"`
		}
		if wire.Decode(body, &reply) == nil && len(reply.Data.Sent) > 0 {
			return nil
		}
		return &ReadError{Message: cmp.Or(message, "OpenAlgo did not say that it was delivered")}
	}
	// "Notification sent successfully", "Message sent to Slack."
	if strings.Contains(message, " sent ") {
		return nil
	}
	return &ReadError{Message: "queued in OpenAlgo, arrival not confirmed"}
}
