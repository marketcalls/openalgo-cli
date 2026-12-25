package trade

import "regexp"

// SwitchReason is why the server refused a change of the mode, where this program knows
// it. A screen that may not show the text of the server can then still say it.
type SwitchReason uint8

const (
	// SwitchOther is every other reason. Only SwitchResult.Message has it. It is also
	// the reason of whatever is not a refusal.
	SwitchOther SwitchReason = iota
	// SwitchNeedsTrader: the account needs approval for orders. Only the trader may then
	// switch, in the top bar of OpenAlgo in the browser.
	SwitchNeedsTrader
	// SwitchKeyRefused: the API key is wrong, or the broker login has ended.
	SwitchKeyRefused
)

// keyRefused is what SetMode writes when the server's text is notAccepted.
var keyRefused = regexp.MustCompile(`^Invalid (?:openalgo apikey|API key): the API key is wrong, or the broker login has ended$`)

// Reason returns why the server refused. It is only for words on the screen: what became
// of the request is Outcome.
func (r SwitchResult) Reason() SwitchReason {
	switch {
	case r.Outcome != SwitchRefused:
		return SwitchOther
	case needsApproval.MatchString(r.Message):
		return SwitchNeedsTrader
	case keyRefused.MatchString(r.Message):
		return SwitchKeyRefused
	}
	return SwitchOther
}
