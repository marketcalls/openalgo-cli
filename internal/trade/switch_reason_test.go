package trade

import (
	"net/http"
	"testing"
)

// The replies are those of the server's code, sent the way it sends them, so that a
// change of the text of a message is noticed here.
func TestSwitchReason(t *testing.T) {
	const approval = "Analyzer mode cannot be switched through the API while Semi-Auto mode is on. Switch it yourself from the top bar in OpenAlgo."
	refusal := func(message string) string { return `{"message":"` + message + `","status":"error"}` }
	for _, tt := range []struct {
		name   string
		status int
		body   string
		want   SwitchReason
	}{
		{"the account needs approval", 403, refusal(approval), SwitchNeedsTrader},
		{"wrong key", 403, refusal("Invalid openalgo apikey"), SwitchKeyRefused},
		{"wrong key, the other text", 403, refusal("Invalid API key"), SwitchKeyRefused},
		{"rate limit", 429, refusal("Rate limit exceeded. Please slow down your requests."), SwitchOther},
		{"it could not read the account", 503, refusal("OpenAlgo could not read whether this account needs your approval for orders, so analyzer mode was not changed. Try again in a moment."), SwitchOther},
		{"another change is running", 409, refusal("Another mode change is still in progress. Try again in a moment."), SwitchOther},
		{"a refusal text that proves nothing", 500, refusal(approval), SwitchOther},
		{"a longer text about the key", 403, refusal("Invalid API key of user 7"), SwitchOther},
		{"success", 200, `{"data":{"mode":"live"},"status":"success"}`, SwitchOther},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := newStub(t, map[string]http.HandlerFunc{togglePath: says(tt.status, tt.body)})
			if got := c.SetMode(t.Context(), ModeLive); got.Reason() != tt.want {
				t.Errorf("got %d for %+v, want %d", got.Reason(), got, tt.want)
			}
		})
	}
}
