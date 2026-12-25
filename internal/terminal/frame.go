package terminal

import "github.com/marketcalls/openalgo-cli/internal/desk"

// redacted returns the frame to draw from while the privacy switch is on. It is the
// only way from the state of the program to the screen: whatever is drawn, by a
// panel or by the shell, comes from here. So nothing private can be shown by
// mistake, only by leaving it out of the list of what is private.
func redacted(f Frame) Frame {
	f.Private = true
	f.Desk = f.Desk.Redacted()
	f.Tickets = f.Tickets.Redacted()
	f.Alerts = f.Alerts.Redacted()
	f.Prefs = f.Prefs.Redacted()
	return f
}

// Fresh says how old a section is and whether its last read failed, for the title of
// its pane: "4s ago", "reading", or "2m old, because ...".
func (f Frame) Fresh(read desk.Read) string {
	why := Flat(read.Problem)
	switch {
	case read.Unsupported:
		return "not available here"
	case read.At.IsZero() && why != "":
		return "not read: " + why
	case read.At.IsZero():
		return "reading"
	case why != "":
		return Age(f.Now.Sub(read.At)) + " old, because " + why
	}
	return Age(f.Now.Sub(read.At)) + " ago"
}

// Nothing is what an empty table says. "No orders today" is only true after a good
// answer.
func (f Frame) Nothing(read desk.Read, empty string) string {
	if read.At.IsZero() || read.Unsupported {
		text := f.Fresh(read)
		if text == "reading" {
			text = "Reading..."
		}
		return text
	}
	return empty
}
