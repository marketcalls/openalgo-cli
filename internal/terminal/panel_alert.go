package terminal

import (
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
	Register(Spec{ID: PanelAlert, Title: "New alert", New: func() Panel { return &alertPanel{} }, Overlay: true, Width: 74, Height: 13})
}

// alertPanel is the form of a new alert on Frame.Symbol.
type alertPanel struct {
	of        market.Ref // what the form was filled in for
	at        alertField
	level     Input
	again     Input
	note      Input
	direction alert.Direction
	chosen    bool // the trader chose the direction; before that it follows the price
	channels  []trade.Channel
	problem   string
}

type alertField uint8

const (
	alertLevel alertField = iota
	alertWhen
	alertAgain
	alertNote
	alertChannel // the first of the channels, one line for each
)

var alertDirections = []alert.Direction{alert.Rises, alert.Falls, alert.Crosses, alert.Moves}

// Opened empties the form. A number that was left in it would go in front of the next
// one.
func (p *alertPanel) Opened() { p.of = market.Ref{} }

// begin empties the form when it is opened for another symbol.
func (p *alertPanel) begin(f Frame) {
	if p.of == f.Symbol {
		return
	}
	*p = alertPanel{
		of: f.Symbol, channels: slices.Clone(f.Prefs.Channels),
		level: Input{Limit: 18, Number: true, Percent: true}, again: Input{Limit: 18, Number: true, Percent: true}, note: Input{Limit: alert.MaxNote},
	}
}

func alertFields() int { return int(alertChannel) + len(trade.Channels()) }

func (p *alertPanel) Actions() []Action {
	step := func(by int) func(Host, Frame) {
		return func(Host, Frame) { p.at = alertField((int(p.at) + by + alertFields()) % alertFields()) }
	}
	return []Action{
		{ID: "alert.add", Name: "Set the alert", Short: "set it", Keys: []string{enterKey}, Run: p.add},
		{ID: "alert.next", Name: "Go to the next field", Short: "next field", Keys: []string{"tab", "down"}, Run: step(1)},
		{ID: "alert.previous", Name: "Go to the field before", Keys: []string{"shift+tab", "up"}, Run: step(-1)},
		{ID: "alert.right", Name: "Choose the next value", Short: "choose", Keys: []string{"right", "space"}, Run: func(_ Host, f Frame) { p.choose(f, 1) }},
		{ID: "alert.left", Name: "Choose the value before", Keys: []string{"left"}, Run: func(_ Host, f Frame) { p.choose(f, -1) }},
	}
}

func (p *alertPanel) choose(f Frame, by int) {
	p.begin(f)
	p.problem = ""
	switch {
	case p.at == alertWhen:
		at := slices.Index(alertDirections, p.way(f))
		if at < 0 && by < 0 {
			at = 0
		}
		n := len(alertDirections)
		p.direction, p.chosen = alertDirections[(at+by+n)%n], true
	case p.at >= alertChannel:
		p.toggle(trade.Channels()[p.at-alertChannel])
	}
}

func (p *alertPanel) toggle(channel trade.Channel) {
	if at := slices.Index(p.channels, channel); at >= 0 {
		p.channels = slices.Delete(p.channels, at, at+1)
	} else {
		p.channels = append(p.channels, channel)
	}
}

// way is the direction: the one that was chosen, or the only one the price can go to
// get to the level. A change in percent is either way.
func (p *alertPanel) way(f Frame) alert.Direction {
	if p.chosen {
		return p.direction
	}
	level, percent, err := p.target()
	switch {
	case err != nil:
		return ""
	case percent:
		return alert.Moves
	}
	direction, _ := alert.DirectionFrom(alertsLast(f, p.of), level)
	return direction
}

// target reads the level, such as "1550", or a change from the price of now, such as
// "2%".
func (p *alertPanel) target() (value decimal.Decimal, percent bool, err error) {
	text, percent := strings.CutSuffix(p.level.String(), "%")
	value, err = decimal.NewFromString(text)
	if err != nil || !value.IsPositive() {
		return decimal.Zero, percent, alert.ErrNoLevel
	}
	return value, percent, nil
}

func (p *alertPanel) draft(f Frame) (alert.Draft, error) {
	value, percent, err := p.target()
	if err != nil {
		return alert.Draft{}, err
	}
	draft := alert.Draft{Ref: p.of, Direction: p.way(f), Note: p.note.String(), Channels: p.channels}
	if percent || draft.Direction == alert.Moves {
		draft.Percent, draft.Base = value, alertsLast(f, p.of)
	} else {
		draft.Level = value
	}
	draft.Again, err = market.ParseOffset(p.again.String())
	return draft, err //nolint:wrapcheck // the text is for the trader
}

// add sets the alert and closes the form.
func (p *alertPanel) add(h Host, f Frame) {
	p.begin(f)
	draft, err := p.draft(f)
	if err != nil {
		p.problem = err.Error()
		return
	}
	if slices.Contains(draft.Channels, trade.Telegram) && h.Prefs().Get().TelegramUser == "" {
		alertsUser(h, trade.Telegram, func(Host) { p.problem = "the name is saved; press enter to set the alert" })
		return
	}
	if _, err := h.Alerts().Add(draft); err != nil {
		p.problem = err.Error()
		return
	}
	rule := alert.Alert{Ref: draft.Ref, Direction: draft.Direction, Level: draft.Level, Percent: draft.Percent, Base: draft.Base}.Condition()
	_ = h.Prefs().Update(func(s *prefs.Prefs) error { s.Channels = slices.Clone(draft.Channels); return nil })
	p.of = market.Ref{} // the next one begins anew
	h.Close()
	h.Say(ticket.LevelNote, "Alert: "+Flat(draft.Symbol)+" "+rule+". "+alert.OnlyWhileOpen)
}

// field returns the text field with the cursor, or nil.
func (p *alertPanel) field() *Input {
	switch p.at {
	case alertLevel:
		return &p.level
	case alertAgain:
		return &p.again
	case alertNote:
		return &p.note
	}
	return nil
}

func (p *alertPanel) Typing() bool { return p.field() != nil }

func (p *alertPanel) Text(_ Host, f Frame, text string) {
	p.begin(f)
	p.problem = p.field().Insert(text)
}

func (p *alertPanel) Edit(_ Host, f Frame, key string) {
	p.begin(f)
	p.field().Edit(key)
	p.problem = ""
}

func (p *alertPanel) Needs(f Frame) desk.Needs {
	if f.Symbol == (market.Ref{}) {
		return desk.Needs{}
	}
	refs := []market.Ref{f.Symbol}
	return desk.Needs{Prices: refs, Details: refs}
}

// alertHead is how many lines there are above the fields.
const alertHead = 3

func (p *alertPanel) Click(_ Host, f Frame, x, y int) {
	p.begin(f)
	at := y - alertHead
	if at < 0 || at >= alertFields() {
		return
	}
	p.at = alertField(at)
	if p.at >= alertChannel {
		p.toggle(trade.Channels()[p.at-alertChannel])
	}
	if p.at != alertWhen {
		return
	}
	from := ticketValueAt
	for _, direction := range alertDirections {
		to := from + len(direction) + len(" to") + 2
		if x >= from && x < to {
			p.direction, p.chosen = direction, true
		}
		from = to + 1
	}
}

// Wheel does nothing: a form is not scrolled.
func (p *alertPanel) Wheel(Host, Frame, int) {}

func (p *alertPanel) View(f Frame) string {
	if f.Symbol == (market.Ref{}) {
		return sheetNote(f, "Find a symbol with / first.")
	}
	p.begin(f)
	in, price := sheetInstrument(f, p.of), f.Desk.Prices[p.of]
	last := "last " + Price(in, price.Last)
	if price.Stale && price.Last.IsPositive() {
		last += "  from " + Age(f.Now.Sub(price.At)) + " ago"
	}
	lines := []string{
		f.Theme.Bold.Render(Flat(p.of.Symbol)) + "   " + Flat(p.of.Exchange) + "   " + last,
		f.Theme.Dim.Render(alert.OnlyWhileOpen + " It never places an order."),
		"",
	}
	row := func(field alertField, name, value string) {
		mark := "  "
		if field == p.at {
			mark, name = "> ", f.Theme.Key.Render(name)
		}
		lines = append(lines, mark+Left(name, ticketValueAt-2)+value)
	}
	row(alertLevel, "Price", p.input(f, alertLevel, &p.level, "or a change such as 2%"))
	var ways []string
	for _, direction := range alertDirections {
		name := string(direction) + " to"
		if direction == alert.Crosses || direction == alert.Moves {
			name = string(direction) + "   "
		}
		if direction == p.way(f) {
			ways = append(ways, f.Theme.Bold.Render("["+name+"]"))
		} else {
			ways = append(ways, f.Theme.Dim.Render(" "+name+" "))
		}
	}
	row(alertWhen, "When it", strings.Join(ways, " "))
	row(alertAgain, "Ring again", p.input(f, alertAgain, &p.again, "once only; or after it went back by 5 or 1%"))
	row(alertNote, "Note", p.input(f, alertNote, &p.note, ""))
	for i, channel := range trade.Channels() {
		name, box := "", "[ ] "
		if i == 0 {
			name = "Send it to"
		}
		if slices.Contains(p.channels, channel) {
			box = "[x] "
		}
		row(alertChannel+alertField(i), name, box+string(channel))
	}
	if p.problem != "" {
		lines = append(lines, "", "  "+f.Theme.Warn.Render("! "+Flat(p.problem)))
	}
	return Block(lines, f.Width, f.Height)
}

// input draws a text field, and what it may hold while it is empty.
func (p *alertPanel) input(f Frame, field alertField, in *Input, hint string) string {
	if field != p.at {
		if in.String() == "" {
			return f.Theme.Dim.Render(Unknown + "   " + hint)
		}
		return Flat(in.String())
	}
	before, under, after := in.Parts(max(f.Width-ticketValueAt-2, 1))
	text := before + f.Theme.Plain.Reverse(true).Render(under) + after
	if in.String() == "" {
		text += f.Theme.Dim.Render("   " + hint)
	}
	return text
}
