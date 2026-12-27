package terminal

import (
	"errors"
	"slices"
	"strings"

	"github.com/marketcalls/openalgo-cli/internal/alert"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

func init() {
	Register(Spec{ID: PanelAlerts, Title: "Alerts", New: func() Panel { return &alertsPanel{} }})
}

// alertsPanel lists the price alerts. An alert tells and never trades.
type alertsPanel struct{ cursor sheetCursor }

var alertsColumns = []sheetColumn{
	{title: "CONTRACT", tail: true},
	{title: "WHEN THE PRICE", rank: 0},
	{title: "NOW", right: true, rank: 2},
	{title: "STATE"},
	{title: "SENT TO", rank: 3},
	{title: sheetExchange, rank: 5},
	{title: "NOTE", rank: 4},
}

func (*alertsPanel) Caption(Frame) string { return "only while this terminal is open" }

func (*alertsPanel) Needs(f Frame) desk.Needs {
	var refs []market.Ref
	for _, a := range f.Alerts.Alerts {
		refs = append(refs, a.Ref)
	}
	return desk.Needs{Prices: refs}
}

func alertsKeys(f Frame) []string {
	keys := make([]string, len(f.Alerts.Alerts))
	for i, a := range f.Alerts.Alerts {
		keys[i] = a.ID
	}
	return keys
}

func (p *alertsPanel) picked(f Frame) (alert.Alert, bool) {
	if at := slices.Index(alertsKeys(f), p.cursor.key); at >= 0 {
		return f.Alerts.Alerts[at], true
	}
	return alert.Alert{}, false
}

func (p *alertsPanel) Selected(f Frame) market.Ref {
	a, _ := p.picked(f)
	return a.Ref
}

func (*alertsPanel) HasRows(f Frame) bool { return len(f.Alerts.Alerts) > 0 }

func (p *alertsPanel) Actions() []Action {
	one := func(f Frame) (bool, string) {
		_, ok := p.picked(f)
		return ok, "choose an alert first"
	}
	actions := []Action{
		{ID: "alerts.remove", Name: "Remove the alert", Short: "remove", Keys: []string{"x"}, Ready: one, Run: func(h Host, f Frame) {
			if a, ok := p.picked(f); ok {
				h.Alerts().Remove(a.ID)
				h.Say(ticket.LevelNote, "The alert on "+Flat(a.Symbol)+" is removed.")
			}
		}},
		{ID: "alerts.rearm", Name: "Let an alert that rang wait again", Short: "arm again", Keys: []string{"e"}, Ready: func(f Frame) (bool, string) {
			a, ok := p.picked(f)
			if ok && a.State == alert.Waiting {
				return false, "this alert is waiting already"
			}
			return one(f)
		}, Run: func(h Host, f Frame) {
			a, _ := p.picked(f)
			if err := h.Alerts().Rearm(a.ID, alertsLast(f, a.Ref)); err != nil {
				h.Say(ticket.LevelWarning, sentence(err.Error()))
				return
			}
			h.Say(ticket.LevelNote, "The alert on "+Flat(a.Symbol)+" waits again.")
		}},
		{ID: "alerts.test", Name: "Send a test message", Short: "test messages", Keys: []string{"t"}, Run: alertsTest},
		sheetSelect(PanelAlerts, p),
	}
	return append(actions, sheetActions(PanelAlerts, p.move)...)
}

// alertsLast is the last price when it is one of now, and otherwise zero.
func alertsLast(f Frame, ref market.Ref) decimal.Decimal {
	if price := f.Desk.Prices[ref]; !price.Stale {
		return price.Last
	}
	return decimal.Zero
}

func alertsTest(h Host, _ Frame) {
	channels := trade.Channels()
	names := make([]string, len(channels))
	for i, channel := range channels {
		names[i] = string(channel)
	}
	h.Choose("Send a test to", names, 0, func(h Host, i int) {
		alertsUser(h, channels[i], func(h Host) {
			h.Alerts().Test(channels[i])
			h.Say(ticket.LevelNote, "A test is on its way to "+names[i]+". The alerts pane says how it went.")
		})
	})
}

// alertsUser goes on at once, or first asks for the name that telegram needs. The
// field stays empty: a name that is there already is private.
func alertsUser(h Host, channel trade.Channel, then func(Host)) {
	if channel != trade.Telegram || h.Prefs().Get().TelegramUser != "" {
		then(h)
		return
	}
	h.Prompt("Your user name in OpenAlgo, for telegram", "", func(h Host, text string) error {
		name := strings.TrimSpace(text)
		if name == "" {
			return errors.New("type the name first")
		}
		if err := h.Prefs().Update(func(p *prefs.Prefs) error { p.TelegramUser = name; return nil }); err != nil {
			return err //nolint:wrapcheck // the text is for the trader
		}
		then(h)
		return nil
	})
}

func (p *alertsPanel) move(f Frame, by int) { p.cursor.move(alertsKeys(f), by) }

func (p *alertsPanel) Click(_ Host, f Frame, _, y int)  { p.cursor.click(alertsKeys(f), y) }
func (p *alertsPanel) Wheel(_ Host, f Frame, lines int) { p.move(f, lines) }

func (p *alertsPanel) View(f Frame) string {
	foot := p.foot(f)
	if len(foot) > f.Height-3 {
		foot = nil
	}
	height := f.Height - len(foot)
	var lines []string
	if list := f.Alerts.Alerts; len(list) == 0 {
		lines = strings.Split(sheetNote(f, "No alerts. Select a symbol and press a to be told when its price gets somewhere.", alert.OnlyWhileOpen), "\n")[:max(height, 0)]
	} else {
		cells := func(i int) []sheetCell { return alertsCells(f, list[i]) }
		lines = sheetDraw(f, alertsColumns, sheetRows{alertsKeys(f), cells}, &p.cursor, height)
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	return Block(append(lines, foot...), f.Width, f.Height)
}

func alertsCells(f Frame, a alert.Alert) []sheetCell {
	state, style := "waiting", &f.Theme.Plain
	switch {
	case a.Silent:
		state, style = "NOT WATCHED: no prices", &f.Theme.Warn
	case a.State == alert.Rang:
		state, style = "rang "+a.RangAt.In(f.Now.Location()).Format("02 Jan 15:04"), &f.Theme.Dim
		if !a.Seen {
			style = &f.Theme.Bold
		}
	case a.Rings > 0:
		state = "waiting, rang " + a.RangAt.In(f.Now.Location()).Format("15:04")
	}
	price := f.Desk.Prices[a.Ref]
	now := sheetCell{text: Price(sheetInstrument(f, a.Ref), price.Last)}
	if price.Stale && price.Last.IsPositive() {
		now = sheetCell{now.text + " " + Age(f.Now.Sub(price.At)), &f.Theme.Dim}
	}
	return []sheetCell{
		{text: Flat(a.Symbol)}, {text: Flat(a.Condition())}, now, {state, style}, {text: alertsChannels(a)}, {text: Flat(a.Exchange), style: &f.Theme.Dim}, {text: Flat(a.Note)},
	}
}

// alertsChannels says where an alert goes, and what became of its messages.
func alertsChannels(a alert.Alert) string {
	if len(a.Channels) == 0 {
		return Unknown
	}
	var texts []string
	for _, channel := range a.Channels {
		text := string(channel)
		for _, d := range a.Deliveries {
			if d.Channel == channel {
				text += " " + alertsDelivery(d)
			}
		}
		texts = append(texts, text)
	}
	return strings.Join(texts, ", ")
}

func alertsDelivery(d alert.Delivery) string {
	switch {
	case strings.Contains(d.Problem, "not confirmed"), strings.Contains(d.Problem, "may still arrive"):
		return "NOT CONFIRMED"
	case d.Problem != "":
		return "FAILED"
	case d.Done:
		return "sent"
	}
	return "sending"
}

// foot has what stands in the way of the selected alert, of the tests, and of all of
// them.
func (p *alertsPanel) foot(f Frame) []string {
	var lines []string
	say := func(text string) {
		for _, line := range sheetWrap(Flat(text), f.Width-2) {
			lines = append(lines, "  "+f.Theme.Warn.Render(line))
		}
	}
	if f.Alerts.Problem != "" {
		say(f.Alerts.Problem)
	}
	if f.Alerts.Muted {
		say("This window rings but sends no messages, because another window holds the account.")
	}
	if a, ok := p.picked(f); ok {
		for _, d := range a.Deliveries {
			if d.Problem != "" {
				say(string(d.Channel) + ": " + d.Problem)
			}
		}
	}
	for _, channel := range trade.Channels() {
		if d, ok := f.Alerts.Tests[channel]; ok {
			text := "Test to " + string(channel) + ": " + alertsDelivery(d)
			if d.Problem != "" {
				text += ", " + d.Problem
			}
			say(text)
		}
	}
	return lines
}
