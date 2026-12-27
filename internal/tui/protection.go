package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// protectionForm sets the stop, the target and the trail of one open position,
// or the standard ones for new entries.
type protectionForm struct {
	key    market.Key // the zero Key is the standard for new entries
	mode   trade.Mode // the mode of the position
	over   string     // why the window has ended, or ""
	fields [3]string
	at     int
	// typed is false as long as the field with the cursor has the value it came with.
	// A number then takes its place, so that nobody makes 105 out of 10.
	typed bool
	// problem is what is wrong with what was typed, or "".
	problem string
}

const (
	fieldRoom = 10 // characters
	noRoom    = "there is no room for a number that long"
)

var protectionFields = [3][2]string{
	{"Stop", "closes this far against you"},
	{"Target", "closes this far in your favor"},
	{"Trail", "the stop follows this far behind"},
}

// newProtectionForm starts with the selected position, whose stop is the more
// urgent one, or with new entries when there is none.
func newProtectionForm(s *engine.Snapshot) *protectionForm {
	f := &protectionForm{}
	f.load(s, s.Selected)
	return f
}

func (f *protectionForm) load(s *engine.Snapshot, key market.Key) {
	protection, mode := s.Standard, trade.ModeUnknown
	if p, ok := s.Position(key); ok {
		protection, mode = p.Stop.Protection, p.Mode
	} else {
		key = market.Key{}
	}
	*f = protectionForm{key: key, mode: mode, at: f.at, fields: [3]string{
		protection.Stop.String(), protection.Target.String(), protection.Trail.String(),
	}}
	f.follow(s)
}

// next goes from new entries through every open position of this mode and back.
func (f *protectionForm) next(s *engine.Snapshot) {
	keys := []market.Key{{}}
	for _, p := range s.Positions {
		if p.Mode == s.Mode {
			keys = append(keys, p.Key)
		}
	}
	for i, key := range keys {
		if key == f.key {
			f.load(s, keys[(i+1)%len(keys)])
			return
		}
	}
	f.load(s, market.Key{})
}

// gone reports whether the position was closed while the form was open. Enter
// must then not change something else instead.
func (f *protectionForm) gone(s *engine.Snapshot) bool {
	_, ok := f.position(s)
	return !f.key.IsZero() && !ok
}

func (f *protectionForm) name(m *model) string {
	name := "protection " + f.key.Ref().Name() + string(f.key.Product) + string(f.mode) + f.over
	if f.gone(m.snap) {
		name += " gone"
	}
	return name
}

func (f *protectionForm) press(m *model, key, text string, repeat bool) (tea.Cmd, bool) {
	if f.over != "" && key != keyTab {
		return nil, false // there is nothing left to change
	}
	switch key {
	case keyUp:
		f.at, f.typed = (f.at+2)%3, false
	case keyDown:
		f.at, f.typed = (f.at+1)%3, false
	case keyLeft, keyRight:
	case keyTab:
		f.next(m.snap)
	case keyBack, "ctrl+h":
		if value := f.fields[f.at]; value != "" {
			f.fields[f.at] = value[:len(value)-1]
		}
		f.typed = true
		f.problem = ""
	case keyEnter:
		if !repeat && m.confirmed() {
			f.save(m)
		}
	case keyPaste:
		f.paste(text)
	default:
		if text == "" || strings.Trim(text, "0123456789.%") != "" {
			return nil, false
		}
		f.add(text)
	}
	return nil, true
}

func (f *protectionForm) add(text string) {
	value := f.fields[f.at]
	if !f.typed && text != "%" { // which only makes 10 points 10 percent
		value = ""
	}
	if len(value)+len(text) > fieldRoom {
		f.problem = noRoom
		return
	}
	f.fields[f.at], f.typed, f.problem = value+text, true, ""
}

// paste takes the whole text or nothing. A part of a number is another number, and an
// empty field would turn the stop off.
func (f *protectionForm) paste(text string) {
	value := strings.TrimSpace(text)
	if f.typed {
		value = f.fields[f.at] + value
	}
	offset, err := market.ParseOffset(value)
	switch {
	case err != nil, !offset.IsSet(), strings.TrimSpace(text) == "":
		f.problem = "nothing was pasted: only a number above zero goes here, such as 10 or 5%."
	case len(value) > fieldRoom:
		f.problem = "nothing was pasted: " + noRoom
	default:
		f.fields[f.at], f.typed, f.problem = value, true, ""
	}
}

func (f *protectionForm) save(m *model) {
	if f.gone(m.snap) {
		f.problem = "this position is closed; Tab goes to another"
		return
	}
	var protection market.Protection
	for i, offset := range []*market.Offset{&protection.Stop, &protection.Target, &protection.Trail} {
		parsed, err := market.ParseOffset(f.fields[i])
		if err != nil {
			f.at, f.typed, f.problem = i, false, err.Error()
			return
		}
		*offset = parsed
	}
	if err := protection.Validate(); err != nil {
		f.problem = err.Error()
		return
	}
	if m.send(engine.SetProtection{Key: f.key, Mode: f.mode, Protection: protection}) {
		m.popup = nil
	}
}

func (f *protectionForm) view(m *model, width, _ int) []string {
	t, s := m.theme, m.snap
	width = min(width, 72)
	inner := width - 4
	if f.over != "" {
		return f.ended(m, width)
	}

	target := t.pick.Render(" new entries ")
	if !f.key.IsZero() {
		target = t.pick.Render(" " + flat(f.key.Symbol+" "+f.key.Exchange) + " ")
	}
	p, open := f.position(s)
	if open {
		target += "  " + quantity(p.Quantity) + " @ " + price(p.Instrument, p.Entry)
	}
	lines := []string{"", t.dim.Render(left("For", 9)) + left(target, inner-9)}
	switch {
	case f.gone(s):
		lines = append(lines, t.warn.Render(left("         this position is closed", inner)))
	case open:
		now := "stop " + price(p.Instrument, p.Stop.StopPrice) + "   target " + price(p.Instrument, p.Stop.Target)
		lines = append(lines, t.dim.Render(left("Now", 9))+left(now, inner-9))
	default:
		lines = append(lines, t.dim.Render(left("         open positions keep the stop they have", inner)))
	}
	lines = append(lines, "")
	for i, field := range protectionFields {
		mark, value := "  ", f.fields[i]
		picked := i == f.at && !f.typed && value != ""
		if i == f.at {
			mark = t.key.Render("> ")
			if !picked {
				value += "_"
			}
		}
		unit := "points"
		if strings.HasSuffix(f.fields[i], "%") {
			unit = "percent"
		}
		if f.fields[i] == "" {
			unit = "off"
		}
		box := "[" + left(value, 11) + "]"
		switch {
		case picked:
			box = "[" + t.pick.Render(value) + left("", 11-len(value)) + "]"
		case i == f.at:
			box = t.bold.Render(box)
		}
		lines = append(lines, left(mark+left(field[0], 7)+box+" "+left(unit, 8)+t.dim.Render(field[1]), inner))
	}
	lines = append(lines, "")
	if f.problem != "" {
		for _, line := range wrap(f.problem, inner, 2) {
			lines = append(lines, t.warn.Render(left(line, inner)))
		}
	} else {
		lines = append(lines, t.dim.Render(left("10 means points, 5% percent, empty off. Typing replaces the value.", inner)))
	}
	if s.Activation.On {
		lines = append(lines, t.warn.Render(left("The arrow keys do not trade while this is open.", inner)))
	}
	return m.window(t.frameOff, "STOP, TARGET AND TRAIL", lines, width, "Enter save   Tab other position   "+m.escHint("cancel"))
}
