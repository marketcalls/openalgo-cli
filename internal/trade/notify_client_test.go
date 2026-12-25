package trade

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
)

// Every reply is written as the server's code writes it. A message counts as
// delivered only when the server says that the service took it.
func TestNotify(t *testing.T) {
	const text = "NSE:ABC rose to 1,550.00"
	for _, test := range []struct {
		name    string
		channel Channel
		status  int
		body    string
		want    string // the problem, or "" when delivered
		failure Failure
	}{
		{name: "telegram", channel: Telegram, status: 200, body: `{"status":"success","message":"Notification sent successfully"}`},
		{
			name: "telegram that failed is kept by the server", channel: Telegram, status: 200,
			body: `{"status":"success","message":"Notification queued for delivery"}`, want: "queued in OpenAlgo, arrival not confirmed",
		},
		{
			name: "no user", channel: Telegram, status: 400, body: `{"status":"error","message":"Username and message are required"}`,
			want: "Username and message are required",
		},
		{
			name: "user not linked", channel: Telegram, status: 404, body: `{"status":"error","message":"User not found or not linked to Telegram"}`,
			want: "User not found or not linked to Telegram", failure: FailureNotFound,
		},
		{
			name: "bot stopped", channel: Telegram, status: 409, body: `{"status":"error","message":"Telegram bot is stopped. Start the bot to send notifications."}`,
			want: "Telegram bot is stopped. Start the bot to send notifications.",
		},
		{
			name: "whatsapp", channel: WhatsApp, status: 200,
			body: `{"status":"success","message":"Delivered to 1, failed 0","data":{"sent":["1@s.whatsapp.net"],"failed":[],"skipped":0}}`,
		},
		{
			name: "whatsapp reached nobody", channel: WhatsApp, status: 200, want: "send timeout",
			body: `{"status":"error","message":"send timeout","data":{"sent":[],"failed":[{"to":"<bot>","error":"send timeout"}],"skipped":0}}`,
		},
		{
			name: "whatsapp has nothing to report", channel: WhatsApp, status: 200, want: "Delivered to 0, failed 0",
			body: `{"status":"success","message":"Delivered to 0, failed 0","data":{"sent":[],"failed":[],"skipped":0}}`,
		},
		{
			name: "whatsapp not paired", channel: WhatsApp, status: 409, body: `{"status":"error","message":"WhatsApp is not paired or not connected."}`,
			want: "WhatsApp is not paired or not connected.",
		},
		{name: "slack", channel: Slack, status: 200, body: `{"status":"success","message":"Message sent to Slack."}`},
		{
			name: "slack only queued", channel: Slack, status: 200, body: `{"status":"success","message":"Notification queued."}`,
			want: "queued in OpenAlgo, arrival not confirmed",
		},
		{
			name: "slack turned off", channel: Slack, status: 409, body: `{"status":"error","message":"Slack alerts are turned off."}`,
			want: "Slack alerts are turned off.",
		},
		{name: "discord", channel: Discord, status: 200, body: `{"status":"success","message":"Message sent to Discord."}`},
		{
			name: "discord did not take it", channel: Discord, status: 502, body: `{"status":"error","message":"Discord did not answer in time. Try again shortly."}`,
			want: "Discord did not answer in time. Try again shortly.", failure: FailureServer,
		},
		{
			name: "wrong key", channel: Discord, status: 401, body: `{"status":"error","message":"Invalid or missing API key"}`,
			want: "Invalid or missing API key", failure: FailureRefused,
		},
		{
			name: "too many", channel: Discord, status: 429, body: `{"status":"error","message":"Rate limit exceeded. Please slow down your requests.","retry_after":60}`,
			want: "Rate limit exceeded. Please slow down your requests.", failure: FailureRateLimited,
		},
		{name: "a page", channel: Slack, status: 502, body: `<html>Bad Gateway</html>`, want: "OpenAlgo answered HTTP 502 Bad Gateway", failure: FailureServer},
		{name: "a page that says it is fine", channel: Slack, status: 200, body: `<html>hello</html>`, want: errBadReply.Message, failure: FailureBadReply},
		{
			name: "the key in a message", channel: Slack, status: 400, body: `{"status":"error","message":"bad ` + testKey + `\nline two"}`,
			want: "bad [REDACTED] line two",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := "/" + string(test.channel) + "/notify"
			c, server := newStub(t, map[string]http.HandlerFunc{path: says(test.status, test.body)})
			err := c.Notify(t.Context(), test.channel, Note{Text: text, Username: "trader"})
			got := ""
			if err != nil {
				got = err.Error()
				if strings.Contains(test.want, "[REDACTED]") { // however the client writes that
					got = test.want
					if strings.Contains(err.Error(), testKey) || strings.Contains(err.Error(), "\n") {
						t.Errorf("the problem is %q", err)
					}
				}
				if FailureOf(err) != test.failure {
					t.Errorf("failure %d, want %d", FailureOf(err), test.failure)
				}
			}
			if got != test.want {
				t.Errorf("problem %q, want %q", got, test.want)
			}
			if n := len(server.paths()); n != 1 {
				t.Errorf("sent %d requests", n)
			}
		})
	}
}

func TestNotifyBodies(t *testing.T) {
	const text = `NFO:NIFTY_X rose *fast* [see] \ note_`
	for channel, want := range map[Channel]map[string]any{
		// Telegram reads the text as Markdown, where these signs would vanish.
		Telegram: {"message": `NFO:NIFTY\_X rose \*fast\* \[see] \ note\_`, "username": "trader", "wait_for_delivery": true},
		WhatsApp: {"message": text, "self": true, "wait_for_delivery": true},
		Slack:    {"message": text, "wait_for_delivery": true},
		Discord:  {"message": text, "wait_for_delivery": true},
	} {
		c, server := newStub(t, map[string]http.HandlerFunc{"/" + string(channel) + "/notify": says(200, `{"status":"success","message":"x"}`)})
		_ = c.Notify(t.Context(), channel, Note{Text: text, Username: "trader"})
		if len(server.requests) != 1 {
			t.Fatalf("%s: %d requests", channel, len(server.requests))
		}
		body := server.requests[0].body
		if body["apikey"] != testKey {
			t.Errorf("%s: the key is missing", channel)
		}
		delete(body, "apikey")
		if !reflect.DeepEqual(body, want) {
			t.Errorf("%s was sent %v, want %v", channel, body, want)
		}
	}
}

// Nobody knows whether it arrived, and it must not be sent again to find out.
func TestNotifyWithoutAReply(t *testing.T) {
	c, server := newStub(t, map[string]http.HandlerFunc{"/slack/notify": dropsConnection})
	err := c.Notify(t.Context(), Slack, Note{Text: "x"})
	if FailureOf(err) != FailureUnreachable || !strings.HasSuffix(err.Error(), "it may still arrive") {
		t.Errorf("err = %v", err)
	}
	if n := len(server.paths()); n != 1 {
		t.Errorf("sent %d requests", n)
	}
	nobody := New(Config{BaseURL: "http://127.0.0.1:1/api/v1", APIKey: testKey})
	if err := nobody.Notify(t.Context(), Slack, Note{Text: "x"}); FailureOf(err) != FailureUnreachable || strings.Contains(err.Error(), "arrive") {
		t.Errorf("a message that never left: %v", err)
	}
	if err := c.Notify(t.Context(), "pigeon", Note{Text: "x"}); err == nil {
		t.Error("a channel that does not exist took a message")
	}
}
