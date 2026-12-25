package terminal

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
)

// The dialogs of Host. They are panels like all others, but belong to the shell and
// are not in the registry.
const (
	dialogFind   PanelID = "find"
	dialogPrompt PanelID = "prompt"
	dialogChoose PanelID = "choose"
	dialogAsk    PanelID = "ask"
	dialogMenu   PanelID = "menu"
	dialogHelp   PanelID = "help"
)

// inputLine draws a text field with its cursor.
func inputLine(f Frame, in *Input, width int) string {
	before, under, after := in.Parts(width - 2)
	return f.Theme.Key.Render("> ") + f.Theme.Bold.Render(before) + f.Theme.Bold.Reverse(true).Render(under) + f.Theme.Bold.Render(after)
}

// picker is a list to pick from with a selected row, or -1 for none.
type picker struct {
	at  int
	top int
}

func (p *picker) move(rows, by int) { p.at = max(min(p.at+by, rows-1), min(0, rows-1)) }

// window returns the rows to draw, with the selected one among them.
func (p *picker) window(rows, height int) (from, to int) {
	height = max(height, 1)
	p.top = max(min(p.top, p.at, rows-height), p.at-height+1, 0)
	return p.top, min(p.top+height, rows)
}

// line draws one row of a list.
func (p *picker) line(f Frame, row int, text string) string {
	if row == p.at {
		return f.Theme.Pick.Render(Left("> "+text, f.Width))
	}
	return Left("  "+text, f.Width)
}

// pickerActions are the keys of a list below a text field, or alone.
func pickerActions(id PanelID, p *picker, rows func(f Frame) int, choose Action) []Action {
	choose.ID, choose.Keys = string(id)+".choose", []string{enterKey}
	step := func(name, what, key string, by func(f Frame) int) Action {
		return Action{ID: string(id) + "." + name, Name: what, Keys: []string{key}, Run: func(_ Host, f Frame) { p.move(rows(f), by(f)) }}
	}
	return []Action{
		choose,
		step("up", "Go up one row", "up", func(Frame) int { return -1 }),
		step("down", "Go down one row", "down", func(Frame) int { return 1 }),
		step("page-up", "Go up one page", "pgup", func(f Frame) int { return 3 - f.Height }),
		step("page-down", "Go down one page", "pgdown", func(f Frame) int { return f.Height - 3 }),
	}
}

// ---------------------------------------------------------------------------
// Find a symbol
// ---------------------------------------------------------------------------

type findDialog struct {
	what  FindWhat
	input Input
	then  func(Host, desk.SearchResult)
	picker
	moved bool // the trader has chosen a row
}

func newFindDialog(what FindWhat, then func(Host, desk.SearchResult)) *findDialog {
	return &findDialog{what: what, input: Input{Limit: 40}, then: then, picker: picker{at: -1}}
}

// results are those that belong to what is typed now, and that this search is about.
func (d *findDialog) results(f Frame) []desk.SearchResult {
	if !strings.EqualFold(strings.TrimSpace(f.Desk.Search.Text), d.input.String()) || d.input.String() == "" {
		return nil
	}
	if d.what == FindAll {
		return f.Desk.Search.Results
	}
	var wanted []desk.SearchResult
	for _, result := range f.Desk.Search.Results {
		if result.Options == (d.what == FindOptions) {
			wanted = append(wanted, result)
		}
	}
	return wanted
}

// settle selects the first result while the trader has not chosen one, if it is what
// was typed. A search for GOLD must not open GOLDM.
func (d *findDialog) settle(results []desk.SearchResult) {
	if d.moved {
		d.at = min(d.at, len(results)-1)
		return
	}
	d.at = -1
	if len(results) > 0 && results[0].Match >= market.MatchContract {
		d.at = 0
	}
}

func (d *findDialog) View(f Frame) string {
	results := d.results(f)
	d.settle(results)
	search := f.Desk.Search
	status := fmt.Sprintf("%d found", len(results))
	switch typed := d.input.String(); {
	case typed == "":
		status = map[FindWhat]string{
			FindAll:     "Type a symbol, or the name of an underlying for its options.",
			FindSymbols: "Type a part of a symbol, such as a name, a strike or an expiry.",
			FindOptions: "Type the name of an underlying.",
		}[d.what]
	case len([]rune(typed)) < 2:
		status = "Type at least two letters."
	case search.Busy, !strings.EqualFold(strings.TrimSpace(search.Text), typed):
		status = "Searching..."
	case search.Problem != "":
		status = "The search failed: " + Flat(search.Problem)
	case len(results) == 0:
		status = "Nothing found."
	case d.at < 0:
		status += ", choose one with down"
	}
	lines := []string{inputLine(f, &d.input, f.Width), f.Theme.Dim.Render(status), ""}
	from, to := d.window(len(results), f.Height-len(lines))
	for i := from; i < to; i++ {
		r := results[i]
		lines = append(lines, d.line(f, i, Left(Flat(r.Symbol), 28)+" "+Left(Flat(r.Exchange), 10)+" "+findLabel(r)))
	}
	return Block(lines, f.Width, f.Height)
}

// findLabel says what a result is.
func findLabel(r desk.SearchResult) string {
	if r.Options {
		return "option chain"
	}
	in := r.Instrument
	what := map[market.Kind]string{
		market.KindEquity: "stock", market.KindIndex: "index, prices only", market.KindFuture: "future",
		market.KindPerpetual: "perpetual future", market.KindOption: "option", market.KindSpot: "coin",
	}[in.Kind]
	if what == "" {
		what = "kind not known"
	}
	if !in.Expiry.IsZero() {
		what += " " + in.Expiry.Compact()
	}
	return what
}

func (d *findDialog) Needs(Frame) desk.Needs { return desk.Needs{} }

func (d *findDialog) Actions() []Action {
	actions := pickerActions(dialogFind, &d.picker, func(f Frame) int { return len(d.results(f)) }, Action{
		Name: "Choose this one", Short: "choose",
		Ready: func(f Frame) (bool, string) {
			d.settle(d.results(f))
			return d.at >= 0, "Choose a row with down first."
		},
		Run: func(h Host, f Frame) {
			found := d.results(f)[d.at]
			h.Close()
			d.then(h, found)
		},
	})
	for i, a := range actions[1:] {
		actions[i+1].Run = func(h Host, f Frame) {
			d.settle(d.results(f))
			a.Run(h, f)
			d.moved = true
		}
	}
	return actions
}

func (d *findDialog) Typing() bool { return true }

func (d *findDialog) Text(h Host, _ Frame, text string) {
	d.input.Insert(strings.ToUpper(text))
	d.changed(h)
}

func (d *findDialog) Edit(h Host, _ Frame, key string) {
	before := d.input.String()
	if d.input.Edit(key); d.input.String() != before {
		d.changed(h)
	}
}

func (d *findDialog) changed(h Host) {
	d.moved = false
	h.Desk().Search(d.input.String())
}

func (d *findDialog) Click(_ Host, f Frame, _, y int) {
	if row := d.top + y - 3; y >= 3 && row < len(d.results(f)) {
		d.at, d.moved = row, true
	}
}

func (d *findDialog) Wheel(_ Host, f Frame, lines int) {
	d.move(len(d.results(f)), lines)
	d.moved = true
}

// ---------------------------------------------------------------------------
// Ask for a text
// ---------------------------------------------------------------------------

type promptDialog struct {
	shell   *shell
	input   Input
	then    func(Host, string) error
	problem string
}

func (m *shell) Prompt(title, value string, then func(Host, string) error) {
	d := &promptDialog{shell: m, then: then}
	d.input.Set(value)
	m.push(&layer{id: dialogPrompt, title: title, panel: d, width: 56, height: 3})
}

func (d *promptDialog) View(f Frame) string {
	return Block([]string{"", inputLine(f, &d.input, f.Width), f.Theme.Warn.Render(Flat(d.problem))}, f.Width, f.Height)
}

func (d *promptDialog) Needs(Frame) desk.Needs { return desk.Needs{} }

func (d *promptDialog) Actions() []Action {
	return []Action{{
		ID: string(dialogPrompt) + ".take", Name: "Take it", Short: "ok", Keys: []string{enterKey},
		Run: func(h Host, _ Frame) {
			if err := d.then(h, d.input.String()); err != nil {
				d.problem = err.Error()
				return
			}
			// What follows may have opened something above this one.
			d.shell.layers = slices.DeleteFunc(d.shell.layers, func(l *layer) bool { return l.panel == Panel(d) })
		},
	}}
}

func (d *promptDialog) Typing() bool { return true }

func (d *promptDialog) Text(_ Host, _ Frame, text string) { d.input.Insert(text); d.problem = "" }
func (d *promptDialog) Edit(_ Host, _ Frame, key string)  { d.input.Edit(key); d.problem = "" }

// ---------------------------------------------------------------------------
// Pick from a list
// ---------------------------------------------------------------------------

type chooseDialog struct {
	choices []string
	then    func(Host, int)
	picker
}

func newChooseDialog(choices []string, selected int, then func(Host, int)) *chooseDialog {
	d := &chooseDialog{choices: choices, then: then}
	d.move(len(choices), selected)
	return d
}

func (d *chooseDialog) View(f Frame) string {
	var lines []string
	from, to := d.window(len(d.choices), f.Height)
	for i := from; i < to; i++ {
		lines = append(lines, d.line(f, i, Flat(d.choices[i])))
	}
	return Block(lines, f.Width, f.Height)
}

func (d *chooseDialog) Needs(Frame) desk.Needs { return desk.Needs{} }

func (d *chooseDialog) Actions() []Action {
	return pickerActions(dialogChoose, &d.picker, func(Frame) int { return len(d.choices) }, Action{
		Name: "Choose this one", Short: "choose",
		Ready: func(Frame) (bool, string) { return d.at >= 0, "There is nothing to choose." },
		Run: func(h Host, _ Frame) {
			h.Close()
			d.then(h, d.at)
		},
	})
}

func (d *chooseDialog) Click(_ Host, _ Frame, _, y int) {
	if row := d.top + y; row < len(d.choices) {
		d.at = row
	}
}

func (d *chooseDialog) Wheel(_ Host, _ Frame, lines int) { d.move(len(d.choices), lines) }

// ---------------------------------------------------------------------------
// Yes or no
// ---------------------------------------------------------------------------

type askDialog struct {
	question func(f Frame) string // made for every frame, because of the privacy switch
	then     func(Host)
}

func (d *askDialog) View(f Frame) string {
	return Block(append([]string{""}, sheetWrap(d.question(f), f.Width)...), f.Width, f.Height)
}

func (d *askDialog) Needs(Frame) desk.Needs { return desk.Needs{} }

func (d *askDialog) Actions() []Action {
	return []Action{{
		ID: string(dialogAsk) + ".yes", Name: "Yes, do it", Short: "yes", Keys: []string{"y"},
		Run: func(h Host, _ Frame) {
			h.Close()
			d.then(h)
		},
	}}
}

// ---------------------------------------------------------------------------
// The command menu
// ---------------------------------------------------------------------------

// command is one line of the command menu.
type command struct {
	name  string
	where string // the pane it belongs to
	key   string
	why   string // why it cannot be done now, or ""
	run   func()
}

type menuDialog struct {
	shell    *shell
	input    Input
	commands []command
	picker
}

func (m *shell) openMenu() {
	m.push(&layer{id: dialogMenu, title: "Commands", panel: &menuDialog{shell: m, commands: m.commands()}, width: 74, height: 18})
}

// commands lists everything the menu can do: what the panes on screen can, then what
// the program can, then what the other panes can. It never sends: an order action
// opens its review.
func (m *shell) commands() (list []command) {
	act := m.base()
	onScreen := m.onScreen()
	workspace := Workspaces()[m.workspace].Area.Panels()
	for _, id := range append(onScreen, others(workspace, onScreen)...) {
		for _, a := range m.panels[id].Actions() {
			if len(a.Keys) > 0 && moving[a.Keys[0]] && a.Short == "" {
				continue // moving around is for the keys themselves
			}
			c := command{name: a.Name, where: m.specs[id].Title, run: func() {
				m.setFocus(id)
				m.run(id, a, m.inPane(m.base(), id))
			}}
			if len(a.Keys) > 0 {
				c.key = a.Keys[0]
			}
			m.guard(id, a.ID, func() {
				if a.Ready != nil {
					if ok, why := a.Ready(m.inPane(act, id)); !ok {
						c.why = why
					}
				}
			})
			list = append(list, c)
		}
	}
	for i, w := range Workspaces() {
		list = append(list, command{name: "Go to " + w.Name, where: "workspace", key: w.Key, run: func() { m.goTo(i) }})
	}
	for _, g := range Globals() {
		if g.ID != GlobalMenu && g.ID != GlobalBack && g.ID != GlobalLeave {
			c := command{name: g.Name, key: g.Keys[0], run: func() { m.global(g.ID) }}
			if g.ID == GlobalSwitch {
				mode := act.Desk.Server.Mode
				c.name, c.run = switchName(mode), func() { m.openSwitch(ticket.OtherMode(mode)) }
			}
			list = append(list, c)
		}
	}
	list = append(list, m.settings()...)
	for i, w := range Workspaces() {
		if i == m.workspace {
			continue
		}
		for _, id := range w.Area.Panels() {
			for _, a := range m.panels[id].Actions() {
				if len(a.Keys) == 0 || moving[a.Keys[0]] {
					continue
				}
				// Its rows are not on screen, so this only goes there.
				list = append(list, command{name: a.Name, where: w.Key + " " + m.specs[id].Title, key: a.Keys[0], run: func() {
					m.Show(id)
					m.Say(0, "Choose a row, then press "+keyLabel(a.Keys[0])+": "+a.Name+".")
				}})
			}
		}
	}
	return list
}

// others returns what is in all and not in some.
func others(all, some []PanelID) (rest []PanelID) {
	for _, id := range all {
		if !slices.Contains(some, id) {
			rest = append(rest, id)
		}
	}
	return rest
}

func (d *menuDialog) matching() []command { return search(d.commands, d.input.String()) }

func (d *menuDialog) View(f Frame) string {
	list := d.matching()
	d.move(len(list), 0)
	count := strconv.Itoa(len(list)) + " commands"
	if len(list) == 1 {
		count = "1 command"
	}
	lines := []string{inputLine(f, &d.input, f.Width), f.Theme.Dim.Render(count), ""}
	from, to := d.window(len(list), f.Height-len(lines))
	for i := from; i < to; i++ {
		c := list[i]
		what, end := c.name, c.where
		if c.why != "" {
			what, end = c.name+": "+Flat(c.why), ""
		}
		line := Between(what, "  "+end+"  "+Right(keyLabel(c.key), 9), f.Width-2)
		if c.why != "" && i != d.at {
			line = f.Theme.Dim.Render(line)
		}
		lines = append(lines, d.line(f, i, line))
	}
	return Block(lines, f.Width, f.Height)
}

func (d *menuDialog) Needs(Frame) desk.Needs { return desk.Needs{} }

func (d *menuDialog) Actions() []Action {
	return pickerActions(dialogMenu, &d.picker, func(Frame) int { return len(d.matching()) }, Action{
		Name: "Do this", Short: "do it",
		Ready: func(Frame) (bool, string) {
			list := d.matching()
			if d.at < 0 || d.at >= len(list) {
				return false, "No command has these letters."
			}
			return list[d.at].why == "", list[d.at].why
		},
		Run: func(h Host, _ Frame) {
			c := d.matching()[d.at]
			h.Close()
			c.run()
		},
	})
}

func (d *menuDialog) Typing() bool { return true }

func (d *menuDialog) Text(_ Host, _ Frame, text string) {
	d.input.Insert(text)
	d.at, d.top = 0, 0
}

func (d *menuDialog) Edit(_ Host, _ Frame, key string) {
	d.input.Edit(key)
	d.at, d.top = 0, 0
}

func (d *menuDialog) Click(_ Host, _ Frame, _, y int) {
	if row := d.top + y - 3; y >= 3 && row < len(d.matching()) {
		d.at = row
	}
}

func (d *menuDialog) Wheel(_ Host, _ Frame, lines int) { d.move(len(d.matching()), lines) }

// ---------------------------------------------------------------------------
// Help
// ---------------------------------------------------------------------------

type helpDialog struct {
	shell *shell
	top   int
}

func (m *shell) openHelp() {
	m.push(&layer{id: dialogHelp, title: "Keys", panel: &helpDialog{shell: m}, width: 76, height: 50})
}

// lines writes the help from the same lists that the keys are handled with.
func (d *helpDialog) lines(f Frame) []string {
	m, t := d.shell, f.Theme
	row := func(keys []string, what string) string {
		labels := make([]string, len(keys))
		for i, key := range keys {
			labels[i] = keyLabel(key)
		}
		return "  " + t.Key.Render(Left(strings.Join(labels, " or "), 20)) + " " + what
	}
	var lines []string
	workspace := Workspaces()[m.workspace].Area.Panels()
	onScreen := m.onScreen()
	for _, id := range append(onScreen, others(workspace, onScreen)...) {
		lines = append(lines, t.Bold.Render(m.specs[id].Title))
		var moves []string
		for _, a := range m.panels[id].Actions() {
			switch {
			case len(a.Keys) == 0:
			case moving[a.Keys[0]]:
				moves = append(moves, row(a.Keys, a.Name))
			default:
				lines = append(lines, row(a.Keys, a.Name))
			}
		}
		lines = append(append(lines, moves...), "")
	}
	lines = append(lines, t.Bold.Render("Everywhere"))
	for _, w := range Workspaces() {
		lines = append(lines, row([]string{w.Key}, "Go to "+w.Name))
	}
	for _, g := range Globals() {
		lines = append(lines, row(g.Keys, g.Name))
	}
	return append(lines, "",
		t.Bold.Render("Good to know"),
		"  No stops run here: only an order you send protects a position.",
		"  P&L is what your broker reports for the open positions, moved on with",
		"  live prices. It can include earlier days: it is not the profit of today.",
		"  "+Unknown+" means not known, and "+Masked+" that you have hidden it.",
		"  An order is sent only from its review, with one press of its key.",
		"  A click selects a pane or a row. On a depth price it opens a ticket.",
	)
}

func (d *helpDialog) View(f Frame) string {
	lines := d.lines(f)
	d.top = max(min(d.top, len(lines)-f.Height), 0)
	return Block(lines[d.top:], f.Width, f.Height)
}

func (d *helpDialog) Caption(f Frame) string {
	if more := len(d.lines(f)) - f.Height; more > 0 {
		return fmt.Sprintf("line %d of %d", d.top+1, more+f.Height)
	}
	return ""
}

func (d *helpDialog) Needs(Frame) desk.Needs { return desk.Needs{} }

func (d *helpDialog) Actions() []Action {
	step := func(name, what, key, short string, by func(f Frame) int) Action {
		return Action{ID: string(dialogHelp) + "." + name, Name: what, Short: short, Keys: []string{key}, Run: func(_ Host, f Frame) { d.top = max(d.top+by(f), 0) }}
	}
	return []Action{
		step("down", "Go down one line", "down", "scroll", func(Frame) int { return 1 }),
		step("up", "Go up one line", "up", "", func(Frame) int { return -1 }),
		step("page-down", "Go down one page", "pgdown", "", func(f Frame) int { return f.Height - 1 }),
		step("page-up", "Go up one page", "pgup", "", func(f Frame) int { return 1 - f.Height }),
	}
}

func (d *helpDialog) Click(Host, Frame, int, int)      {}
func (d *helpDialog) Wheel(_ Host, _ Frame, lines int) { d.top = max(d.top+lines, 0) }
