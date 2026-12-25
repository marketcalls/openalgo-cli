package terminal

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/shopspring/decimal"
)

var updatePanels = flag.Bool("update-panels", false, "rewrite the golden drawings of the panels")

func dec(text string) decimal.Decimal { return decimal.RequireFromString(text) }

func null(text string) decimal.NullDecimal { return decimal.NewNullDecimal(dec(text)) }

// hand presses keys on one panel by the rules of the shell: a field takes letters
// and the keys of editing first, and an action runs only when it is ready.
type hand struct {
	t     *testing.T
	host  *scriptHost
	panel Panel
	f     Frame
}

// scriptHost is a fakeHost whose tickets answer a check as the test wants.
type scriptHost struct {
	*fakeHost
	problems  []ticket.Problem
	confirmed error
}

func (h *scriptHost) Tickets() ticket.Tickets {
	return scriptTickets{fakeTickets{h.fakeHost}, h}
}

type scriptTickets struct {
	fakeTickets
	host *scriptHost
}

func (t scriptTickets) Check(ticket.Request) []ticket.Problem { return t.host.problems }

func (t scriptTickets) Confirm(id uint64) error {
	_ = t.fakeTickets.Confirm(id)
	return t.host.confirmed
}

func newHand(t *testing.T, panel Panel, f Frame) *hand {
	h := &hand{t: t, host: &scriptHost{fakeHost: newFakeHost(f)}, panel: panel, f: f}
	h.view()
	return h
}

// panelOf makes a panel of the registry.
func panelOf(t *testing.T, id PanelID) Panel {
	t.Helper()
	at := slices.IndexFunc(Specs(), func(s Spec) bool { return s.ID == id })
	if at < 0 {
		t.Fatalf("there is no panel %q", id)
	}
	return Specs()[at].New()
}

// drawing is the frame a panel draws from, and h.f the one it acts on.
func (h *hand) drawing() Frame {
	numbered(h.f.Desk)
	if h.f.Private {
		return redacted(h.f)
	}
	return h.f
}

func (h *hand) view() string {
	if follower, ok := h.panel.(Follower); ok {
		follower.Follow(h.f)
	}
	return ansi.Strip(h.panel.View(h.drawing()))
}

// press presses a key and returns why nothing happened, or "".
func (h *hand) press(key string) (why string) {
	numbered(h.f.Desk)
	defer h.view()
	if typist, ok := h.panel.(Typist); ok && typist.Typing() {
		if len([]rune(key)) == 1 || key == "space" {
			typist.Text(h.host, h.f, strings.ReplaceAll(key, "space", " "))
			return ""
		}
		if slices.Contains(Editing(), key) {
			typist.Edit(h.host, h.f, key)
			return ""
		}
	}
	for _, action := range h.panel.Actions() {
		if slices.Contains(action.Keys, key) {
			if action.Ready != nil {
				if ok, why := action.Ready(h.f); !ok {
					return why
				}
			}
			action.Run(h.host, h.f)
			return ""
		}
	}
	return "no such key"
}

// keys presses several and stops the test when one does nothing.
func (h *hand) keys(keys ...string) {
	h.t.Helper()
	for _, key := range keys {
		if why := h.press(key); why != "" {
			h.t.Fatalf("%s: %s", key, why)
		}
	}
}

// called returns the calls to the host since the last time.
func (h *hand) called() []string {
	calls := h.host.calls
	h.host.calls = nil
	return calls
}

// wants fails when the text lacks one of these.
func wants(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("%q is missing in:\n%s", part, text)
		}
	}
}

func lacks(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if strings.Contains(text, part) {
			t.Errorf("%q must not be in:\n%s", part, text)
		}
	}
}

// golden compares a drawing with the saved one.
func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	got += "\n"
	if *updatePanels {
		if err := os.MkdirAll("testdata", 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s has changed; if that is right, run the test with -update-panels\ngot:\n%s\nwant:\n%s", name, got, want)
	}
}

// windows are the terminals the panels are drawn for.
var windows = [][2]int{{80, 24}, {120, 40}, {200, 60}}

// goldens draws a panel in each window, with and without color.
func goldens(t *testing.T, name string, id PanelID, build func(Panel, Frame) Frame) {
	for _, window := range windows {
		for _, colors := range []bool{false, true} {
			spec := Specs()[slices.IndexFunc(Specs(), func(s Spec) bool { return s.ID == id })]
			width, height := window[0]-4, window[1]-7
			if spec.Overlay {
				width, height = min(spec.Width, width), min(spec.Height, window[1]-2)
			}
			title := fmt.Sprintf("%s-%dx%d", name, window[0], window[1])
			if colors {
				title += "-color"
			}
			t.Run(title, func(t *testing.T) {
				f := sampleFrame(width, height, false)
				theme := themed(ThemeStandard, true, colors)
				f.Theme = &theme
				panel := spec.New()
				if build != nil {
					f = build(panel, f)
				}
				golden(t, title, panel.View(f))
			})
		}
	}
}

func TestSheet(t *testing.T) {
	columns := []sheetColumn{{title: "CONTRACT", tail: true}, {title: "TIME", rank: 2}, {title: "QTY", right: true}, {title: "NOTE", rank: 1}}
	rows := sheetRows{keys: []string{"a", "b"}, cells: func(i int) []sheetCell {
		contract, quantity := "NIFTY29DEC2624500CE", "130"
		if i == 1 {
			contract, quantity = "ABC", "1,200,000"
		}
		return []sheetCell{{text: contract}, {text: "11:29:10"}, {text: quantity}, {text: "note"}}
	}}
	for _, test := range []struct {
		name          string
		width, height int
		want          []string
	}{
		{"wide", 60, 4, []string{
			"  CONTRACT             TIME            QTY  NOTE            ",
			"> NIFTY29DEC2624500CE  11:29:10        130  note            ",
			"  ABC                  11:29:10  1,200,000  note            ",
		}},
		{"the highest rank goes first", 40, 3, []string{
			"  CONTRACT                   QTY  NOTE  ",
			"> NIFTY29DEC2624500CE        130  note  ",
			"  ABC                  1,200,000  note  ",
		}},
		{"then the next", 32, 3, []string{
			"  CONTRACT                   QTY",
			"> NIFTY29DEC2624500CE        130",
			"  ABC                  1,200,000",
		}},
		{"a contract keeps its end and a number is whole", 24, 3, []string{
			"  CONTRACT           QTY",
			"> …C2624500CE        130",
			"  ABC          1,200,000",
		}},
		{"only the rows that fit", 34, 2, []string{
			"  CONTRACT             QTY  NOTE  ",
			"> NIFTY29DEC2624500CE  130  note  ",
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := sampleFrame(test.width, test.height, false)
			lines := sheetDraw(f, columns, rows, &sheetCursor{}, test.height)
			for i := range lines {
				if lipgloss.Width(lines[i]) != test.width {
					t.Errorf("line %d has %d cells", i, lipgloss.Width(lines[i]))
				}
				lines[i] = ansi.Strip(lines[i])
			}
			if !slices.Equal(lines, test.want) {
				t.Errorf("got\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(test.want, "\n"))
			}
		})
	}
}

// A selection belongs to a row and not to a place in the table.
func TestSheetCursor(t *testing.T) {
	keys := []string{"a", "b", "c"}
	var c sheetCursor
	c.pin(keys)
	c.move(keys, 1)
	if c.key != "b" {
		t.Fatalf("one down from the first is %q", c.key)
	}
	if at := c.pin([]string{"new", "a", "b", "c"}); at != 2 || c.key != "b" {
		t.Errorf("a new row on top moved the selection to %q at %d", c.key, at)
	}
	if at := c.pin([]string{"new", "a", "c"}); at != -1 {
		t.Errorf("the row that has gone is still selected at %d", at)
	}
	c.move([]string{"new", "a", "c"}, 1)
	if c.key != "c" {
		t.Errorf("down goes on at %q, want the row after the one that has gone", c.key)
	}
	c.move(keys, sheetAll)
	c.move(keys, 1)
	if c.key != "c" {
		t.Errorf("the end is %q", c.key)
	}
	if top := c.scroll(3, 2); top != 1 {
		t.Errorf("the selected row is out of the window: top %d", top)
	}
	if key, ok := c.hit(keys, 2); !ok || key != "c" {
		t.Errorf("a click on the second row hit %q", key)
	}
	if _, ok := c.hit(keys, 0); ok {
		t.Error("a click on the titles hit a row")
	}
}

func TestSheetNumbers(t *testing.T) {
	in := market.NewInstrument(market.Row{Symbol: "ABC", Exchange: "NSE", Type: "EQ", TickSize: dec("0.05")})
	for _, test := range []struct{ got, want string }{
		{sheetPrice(in, dec("101.5")), "101.50"},
		{sheetPrice(in, dec("101.512")), "101.512"}, // off the tick: never shown as another price
		{sheetPrice(in, decimal.Zero), Unknown},
		{sheetQuantity(in.Ref, dec("120000")), "1,20,000"},
		{sheetQuantity(market.Ref{Exchange: "CRYPTO"}, dec("0.0010")), "0.001"},
	} {
		if test.got != test.want {
			t.Errorf("%q, want %q", test.got, test.want)
		}
	}
}

func TestSheetWrapKeepsTheMinus(t *testing.T) {
	if got := sheetWrap("the position is -130 now", 18); !slices.Equal(got, []string{"the position is", "-130 now"}) {
		t.Errorf("%q", got)
	}
}
