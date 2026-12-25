package terminal

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/desk"
)

// The tests in this file hold for every panel in the registry. A new panel is
// covered as soon as it registers itself.

func TestEveryPanelFillsItsRectangle(t *testing.T) {
	sizes := [][2]int{{118, 36}, {78, 20}, {60, 12}, {40, 8}, {24, 4}, {1, 1}}
	for _, spec := range Specs() {
		for _, size := range sizes {
			for _, empty := range []bool{false, true} {
				f := sampleFrame(size[0], size[1], false)
				if empty {
					f.Desk = &desk.Snapshot{}
				}
				lines := strings.Split(spec.New().View(f), "\n")
				if len(lines) != f.Height {
					t.Errorf("%s at %v, empty %t: %d lines", spec.ID, size, empty, len(lines))
				}
				for i, line := range lines {
					if got := lipgloss.Width(line); got != f.Width {
						t.Errorf("%s at %v, empty %t: line %d has %d cells", spec.ID, size, empty, i, got)
						break
					}
				}
			}
		}
	}
}

func TestNoPanelShowsPrivateFigures(t *testing.T) {
	for _, spec := range Specs() {
		if shown := shownSecrets(spec.New(), true); len(shown) > 0 {
			t.Errorf("%s shows %q while the privacy switch is on", spec.ID, shown)
		}
	}
}

func shownSecrets(p Panel, private bool) []string {
	screen := ansi.Strip(p.View(sampleFrame(200, 60, private)))
	return slices.DeleteFunc(slices.Clone(secrets), func(s string) bool { return !strings.Contains(screen, s) })
}

// careless writes what it finds in the frame, without a thought for the privacy
// switch.
type careless struct{}

func (careless) Needs(Frame) desk.Needs { return desk.Needs{} }
func (careless) Actions() []Action      { return nil }
func (careless) View(f Frame) string {
	row, order := f.Desk.Positions.Rows[0], f.Desk.Orders.Rows[0]
	return fmt.Sprintln(row.Quantity, Amount(row.Exchange, row.Profit), order.ID, order.Reason, f.Desk.Funds, f.Desk.Server,
		f.Tickets.Reports[0], f.Tickets.Review.Warnings, f.Prefs)
}

func TestACarelessPanelHasNothingToShow(t *testing.T) {
	if shown := shownSecrets(careless{}, false); len(shown) != len(secrets) {
		t.Errorf("the sample has only %q, so the test above proves nothing", shown)
	}
	if shown := shownSecrets(careless{}, true); len(shown) > 0 {
		t.Errorf("the redacted frame still has %q", shown)
	}
}

func TestEveryActionHasItsOwnKey(t *testing.T) {
	taken, always := map[string]string{}, map[string]string{} // for panes, and for overlays
	for _, w := range Workspaces() {
		taken[w.Key] = "workspace " + w.Name
	}
	ids := map[string]bool{}
	for _, g := range Globals() {
		if ids[g.ID] || g.Name == "" || len(g.Keys) == 0 {
			t.Errorf("the global %q is there twice or not complete", g.ID)
		}
		ids[g.ID] = true
		for _, key := range g.Keys {
			if taken[key] != "" {
				t.Errorf("%s is used by %s and %s", key, taken[key], g.ID)
			}
			taken[key] = g.ID
			if g.Always {
				always[key] = g.ID
			}
		}
		if g.Always && !slices.ContainsFunc(g.Keys, func(key string) bool { return len(key) > 1 }) {
			t.Errorf("%s must work while a text is typed, and has only a letter", g.ID)
		}
	}
	for key := range Forbidden() {
		if taken[key] != "" {
			t.Errorf("%s uses the forbidden key %s", taken[key], key)
		}
		taken[key], always[key] = "forbidden", "forbidden"
	}

	for _, spec := range Specs() {
		own, others := map[string]string{}, taken
		if spec.Overlay {
			others = always
		}
		for _, a := range spec.New().Actions() {
			if !strings.HasPrefix(a.ID, string(spec.ID)+".") || ids[a.ID] || a.Name == "" || a.Run == nil {
				t.Errorf("%s: the action %q has a wrong id, no name or no Run", spec.ID, a.ID)
			}
			ids[a.ID] = true
			if a.Sends && spec.ID != PanelReview && spec.ID != PanelSwitch {
				t.Errorf("%s: only the review may send, and the switch", a.ID)
			}
			for _, key := range a.Keys {
				if others[key] != "" || own[key] != "" {
					t.Errorf("%s: the key %s belongs to %s%s", a.ID, key, others[key], own[key])
				}
				own[key] = a.ID
			}
		}
	}
}

func TestRegister(t *testing.T) {
	saved := registry.specs
	registry.specs = nil
	defer func() { registry.specs = saved }()

	build := func() Panel { return careless{} }
	Register(Spec{ID: "b", Title: "B", New: build})
	Register(Spec{ID: "a", Title: "A", New: build, Overlay: true, Width: 60, Height: 10})
	if specs := Specs(); len(specs) != 2 || specs[0].ID != "a" || specs[1].ID != "b" {
		t.Errorf("Specs = %v", specs)
	}
	for name, spec := range map[string]Spec{
		"twice": {ID: "b", Title: "B", New: build}, "no title": {ID: "c", New: build}, "no constructor": {ID: "c", Title: "C"},
		"overlay without a size": {ID: "c", Title: "C", New: build, Overlay: true}, "pane with a size": {ID: "c", Title: "C", New: build, Width: 10, Height: 10},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: Register took it", name)
				}
			}()
			Register(spec)
		}()
	}
}

func TestWorkspaces(t *testing.T) {
	for i, w := range Workspaces() {
		if want := string(rune('1' + i)); w.Key != want || w.Name == "" {
			t.Errorf("workspace %d has the key %q and the name %q", i, w.Key, w.Name)
		}
		panels := w.Area.Panels()
		if slices.Contains(panels, "") {
			t.Errorf("%s has an area without a panel: %v", w.Name, panels)
		}
		seen := slices.Clone(panels)
		slices.Sort(seen)
		if len(slices.Compact(seen)) != len(panels) {
			t.Errorf("%s has a panel twice: %v", w.Name, panels)
		}
	}
	want := []PanelID{PanelWatchlist, PanelChart, PanelDepth}
	if got := Workspaces()[0].Area.Panels(); !slices.Equal(got, want) {
		t.Errorf("tab goes through %v, want %v", got, want)
	}
}
