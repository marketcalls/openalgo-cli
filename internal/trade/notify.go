package trade

import "context"

// Notifier delivers a message through the messaging services set up in OpenAlgo.
// *Client implements it in notify_client.go.
type Notifier interface {
	// Notify sends one message and waits until the service took it. It is not an
	// order, but it is still sent only once: a second try could say it twice. The
	// error is a *ReadError whose Message says what to set up, in the server's
	// words.
	Notify(ctx context.Context, channel Channel, note Note) error
}

// Channel is a messaging service the server can use.
type Channel string

// The channels. Each has its own path, /telegram/notify and so on, and the server
// takes 30 messages a minute on each.
const (
	Telegram Channel = "telegram"
	WhatsApp Channel = "whatsapp"
	Slack    Channel = "slack"
	Discord  Channel = "discord"
)

// Channels lists every channel in the order shown to the trader.
func Channels() []Channel { return []Channel{Telegram, WhatsApp, Slack, Discord} }

// Note is one message.
type Note struct {
	// Text is plain text, at most 1,000 characters. It holds nothing about the
	// account: the service keeps it.
	Text string
	// Username is the OpenAlgo user whose telegram is linked. Only Telegram needs
	// it; the server answers 400 without one. WhatsApp always goes to the linked
	// phone itself.
	Username string
}
