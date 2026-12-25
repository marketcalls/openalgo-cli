package fakeoa

import (
	"net/http"
	"slices"
	"strings"

	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// TelegramUser is the only user whose telegram is linked.
const TelegramUser = "trader"

// Notification is a message that a service took.
type Notification struct {
	Channel trade.Channel
	Text    string
}

// Notifications returns every message delivered, the oldest first.
func (s *Server) Notifications() []Notification {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.books.notifications)
}

const notifyPath = "/notify"

func init() {
	message, wait := field{name: "message"}, field{name: "wait_for_delivery"}
	for channel, fields := range map[trade.Channel]schema{
		trade.Telegram: {message, wait, {name: "username"}, {name: "priority", number: true}},
		trade.WhatsApp: {message, wait, {name: "self"}, {name: "username"}, {name: "phone"}, {name: "phones"}},
		trade.Slack:    {message, wait},
		trade.Discord:  {message, wait},
	} {
		addCall("/"+string(channel)+notifyPath, fields, func(s *Server, body object) reply { return s.notifyReply(channel, body) })
	}
}

// wrongKey is the refusal of a key. The messaging calls have one of their own.
func wrongKey(path string) reply {
	if strings.HasSuffix(path, notifyPath) {
		return failure(http.StatusUnauthorized, "Invalid or missing API key")
	}
	return failure(http.StatusForbidden, "Invalid openalgo apikey")
}

func (s *Server) notifyReply(channel trade.Channel, body object) reply {
	message, username := text(body, "message"), text(body, "username")
	done := object{"message": "Notification sent successfully"}
	switch channel {
	case trade.Telegram:
		if message == "" || username == "" {
			return failure(http.StatusBadRequest, "Username and message are required")
		}
		if username != TelegramUser {
			return failure(http.StatusNotFound, "User not found or not linked to Telegram")
		}
		if waits, _ := body["wait_for_delivery"].(bool); !waits {
			done["message"] = "Notification queued for delivery"
		}
	case trade.WhatsApp:
		if message == "" {
			return failure(http.StatusBadRequest, "Provide at least one of: message, image_path, document_path")
		}
		if self, _ := body["self"].(bool); !self && username == "" && body["phone"] == nil && body["phones"] == nil {
			return failure(http.StatusBadRequest, "Specify one of: 'self', 'username', 'phone', or 'phones'")
		}
		done["message"] = "Delivered to 1, failed 0"
		done["data"] = object{"sent": []string{"1@s.whatsapp.net"}, "failed": []string{}, "skipped": 0}
	default:
		if strings.TrimSpace(message) == "" {
			return failure(http.StatusBadRequest, "'message' is required.")
		}
		done["message"] = map[trade.Channel]string{trade.Slack: "Message sent to Slack.", trade.Discord: "Message sent to Discord."}[channel]
	}
	s.books.notifications = append(s.books.notifications, Notification{channel, message})
	return success(done)
}
