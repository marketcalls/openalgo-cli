package terminal

import (
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/alert"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// rig is the whole shell on a made-up account and a made-up clock. Messages take the
// way they take in the real program, but for the library between.
type rig struct {
	t    *testing.T
	m    *shell
	host *fakeHost // the account behind the shell, and what was asked of it
	log  *strings.Builder

	mu      sync.Mutex
	arrived []tea.Msg
	quit    bool
	raw     []string
	frame   func(page string) // gets every drawing, or nil
}

// inRig runs a test at sampleTime on a clock that jumps ahead.
func inRig(t *testing.T, width, height int, change func(*Frame), test func(r *rig)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(sampleTime))
		test(newRig(t, width, height, change, Specs()))
	})
}

func newRig(t *testing.T, width, height int, change func(*Frame), specs []Spec) *rig {
	t.Helper()
	f := sampleFrame(width, height, false)
	if change != nil {
		change(&f)
	}
	r := &rig{t: t, host: newFakeHost(f), log: &strings.Builder{}}
	r.launch(width, height, Config{}, specs)
	r.wait(time.Second)
	return r
}

// launch starts the program on the account of the rig, with what else is in cfg.
func (r *rig) launch(width, height int, cfg Config, specs []Spec) {
	r.t.Helper()
	cfg.Desk, cfg.Tickets, cfg.Alerts, cfg.Prefs = r.host.Desk(), r.host.Tickets(), r.host.Alerts(), r.host.Prefs()
	cfg.Log, cfg.Env = slog.New(slog.NewTextHandler(r.log, nil)), []string{"LANG=en_US.UTF-8"}
	m, err := newShell(cfg, specs, time.Now().UTC())
	if err != nil {
		r.t.Fatal(err)
	}
	r.m, r.quit = m, false
	r.send(tea.WindowSizeMsg{Width: width, Height: height})
}

// send gives one message to the shell and lets it draw.
func (r *rig) send(msg tea.Msg) {
	r.m.cmds = nil
	r.m.handle(msg, time.Now().UTC())
	r.m.View()
	if r.frame != nil {
		r.frame(ansi.Strip(r.m.page))
	}
	for _, cmd := range r.m.cmds {
		go func() {
			answer := cmd()
			r.mu.Lock()
			defer r.mu.Unlock()
			r.arrived = append(r.arrived, answer)
		}()
	}
	r.deliver()
}

// deliver passes on what commands have answered, and that something has changed.
func (r *rig) deliver() {
	synctest.Wait()
	for _, changed := range r.m.changed {
		select {
		case <-changed:
			r.send(changedMsg{})
		default:
		}
	}
	r.mu.Lock()
	arrived := r.arrived
	r.arrived = nil
	r.mu.Unlock()
	for _, msg := range arrived {
		switch msg := msg.(type) {
		case tea.QuitMsg:
			r.quit = true
		case tea.RawMsg:
			r.raw = append(r.raw, fmt.Sprint(msg.Msg))
		default:
			r.send(msg)
		}
	}
}

// wait lets time pass while the program runs as usual. The made-up server goes on naming
// its mode, unless the test has let that get old.
func (r *rig) wait(d time.Duration) {
	for end := time.Now().Add(d); time.Now().Before(end); {
		named := r.host != nil && time.Since(r.host.frame.Desk.Server.ModeAt) < time.Second
		going := r.host != nil && time.Since(r.host.frame.Desk.At) < time.Second
		time.Sleep(min(20*time.Millisecond, time.Until(end)))
		if named {
			r.host.frame.Desk.Server.ModeAt = time.Now().Round(0)
		}
		if going {
			r.host.frame.Desk.At = time.Now().Round(0)
		}
		r.deliver()
		r.send(heartbeatMsg{})
	}
}

var namedKeys = map[string]rune{
	"enter": tea.KeyEnter, "esc": tea.KeyEscape, "tab": tea.KeyTab, "up": tea.KeyUp, "down": tea.KeyDown, "left": tea.KeyLeft, "right": tea.KeyRight,
	"pgup": tea.KeyPgUp, "pgdown": tea.KeyPgDown, "home": tea.KeyHome, "end": tea.KeyEnd, "backspace": tea.KeyBackspace, "delete": tea.KeyDelete, "f2": tea.KeyF2, "f8": tea.KeyF8,
}

// keyMsg is the message for a key as Bubble Tea spells it.
func keyMsg(name string) tea.KeyPressMsg {
	var mod tea.KeyMod
	for prefix, m := range map[string]tea.KeyMod{"ctrl+": tea.ModCtrl, "shift+": tea.ModShift, "alt+": tea.ModAlt} {
		if rest, ok := strings.CutPrefix(name, prefix); ok && rest != "" {
			mod, name = m, rest
		}
	}
	if code, ok := namedKeys[name]; ok {
		return tea.KeyPressMsg{Code: code, Mod: mod}
	}
	if name == "space" {
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	}
	code := []rune(name)[0]
	if mod != 0 {
		return tea.KeyPressMsg{Code: code, Mod: mod}
	}
	return tea.KeyPressMsg{Code: unicode.ToLower(code), Text: name}
}

// tap presses keys one by one, like a trader who takes the time.
func (r *rig) tap(names ...string) {
	r.t.Helper()
	for _, name := range names {
		if msg := keyMsg(name); msg.String() != name {
			r.t.Fatalf("the test sends %q for %q", msg.String(), name)
		}
		r.send(keyMsg(name))
		r.wait(400 * time.Millisecond)
	}
}

// enter types a text into the field that has the cursor.
func (r *rig) enter(text string) {
	for _, letter := range text {
		name := string(letter)
		if letter == ' ' {
			name = "space"
		}
		r.send(keyMsg(name))
		r.wait(20 * time.Millisecond)
	}
}

func (r *rig) screen() string { r.m.View(); return ansi.Strip(r.m.page) }

func (r *rig) line(n int) string { return strings.Split(r.screen(), "\n")[n] }

// said is the line above the keys.
func (r *rig) said() string { return r.line(r.m.height - 2) }

// do does something that the program would do for a key, and draws.
func (r *rig) do(what func()) {
	what()
	r.m.dirty = true
	r.m.View()
}

func (r *rig) called(what string) (n int) {
	for _, call := range r.host.calls {
		if strings.HasPrefix(call, what) {
			n++
		}
	}
	return n
}

func (r *rig) has(texts ...string) {
	r.t.Helper()
	screen := r.screen()
	for _, text := range texts {
		if !strings.Contains(screen, text) {
			r.t.Errorf("the screen does not show %q:\n%s", text, screen)
		}
	}
}

func (r *rig) hasNot(texts ...string) {
	r.t.Helper()
	screen := r.screen()
	for _, text := range texts {
		if strings.Contains(screen, text) {
			r.t.Errorf("the screen shows %q:\n%s", text, screen)
		}
	}
}

func (r *rig) open() PanelID {
	if l := r.m.top(); l != nil {
		return l.id
	}
	return ""
}

func sampleOrder() ticket.Place {
	return sampleFrame(80, 24, false).Tickets.Review.Request.(ticket.Place)
}

// ---------------------------------------------------------------------------
// Orders
// ---------------------------------------------------------------------------

// An order is sent by one deliberate press of Enter on a review that was read, and
// by nothing else.
func TestWhatSendsAnOrder(t *testing.T) {
	changeReview := func(r *rig) {
		next := *r.host.frame.Tickets
		review := *next.Review
		review.ChangedAt = time.Now().UTC()
		next.Review = &review
		r.host.frame.Tickets = &next
		r.send(changedMsg{})
	}
	tests := []struct {
		name string
		do   func(r *rig)
		sent int
		says string
	}{
		{"one press", func(r *rig) { r.wait(time.Second); r.send(keyMsg("enter")) }, 1, ""},
		{"nothing", func(*rig) {}, 0, ""},
		{"a press as soon as it opens", func(r *rig) { r.wait(100 * time.Millisecond); r.send(keyMsg("enter")) }, 0, "just opened"},
		{"two presses side by side", func(r *rig) {
			r.wait(time.Second)
			r.send(keyMsg("enter"))
			r.send(keyMsg("enter"))
		}, 0, "Ignored"},
		{"a held key", func(r *rig) {
			for range 40 {
				r.send(keyMsg("enter"))
				r.wait(33 * time.Millisecond)
			}
		}, 0, "held"},
		{"a held key that the terminal reports", func(r *rig) {
			r.m.gate.reports = true
			for range 40 {
				msg := keyMsg("enter")
				msg.IsRepeat = true
				r.send(msg)
				r.wait(33 * time.Millisecond)
			}
		}, 0, "held"},
		{"a paste", func(r *rig) {
			r.wait(time.Second)
			r.send(tea.PasteStartMsg{})
			r.send(tea.PasteMsg{Content: "buy\r\r"})
			r.send(tea.PasteEndMsg{})
		}, 0, "pasted"},
		{"a paste that comes as keys", func(r *rig) {
			r.wait(time.Second)
			for _, k := range []string{"b", "u", "y", "enter", "x", "enter"} {
				r.send(keyMsg(k))
				time.Sleep(time.Millisecond)
			}
		}, 0, "Ignored"},
		{"another key right after it", func(r *rig) {
			r.wait(time.Second)
			r.send(keyMsg("enter"))
			r.wait(10 * time.Millisecond)
			r.send(keyMsg("x"))
		}, 0, "together"},
		{"esc right after it", func(r *rig) {
			r.wait(time.Second)
			r.send(keyMsg("enter"))
			r.wait(10 * time.Millisecond)
			r.send(keyMsg("esc"))
		}, 0, "together"},
		{"a click right after it", func(r *rig) {
			r.wait(time.Second)
			r.send(keyMsg("enter"))
			r.send(tea.MouseClickMsg{X: 2, Y: 2, Button: tea.MouseLeft})
		}, 0, "together"},
		{"a review that has just changed", func(r *rig) {
			r.wait(time.Second)
			changeReview(r)
			r.wait(100 * time.Millisecond)
			r.send(keyMsg("enter"))
		}, 0, "Ignored"},
		{"a review that changes under the press", func(r *rig) {
			r.wait(time.Second)
			r.send(keyMsg("enter"))
			r.wait(10 * time.Millisecond)
			changeReview(r)
		}, 0, "changed"},
		{"a mode that changes under the press", func(r *rig) {
			r.wait(time.Second)
			r.send(keyMsg("enter"))
			r.wait(10 * time.Millisecond)
			next := *r.host.frame.Desk
			next.Server.Mode = trade.ModeSandbox
			r.host.frame.Desk = &next
			r.send(changedMsg{})
		}, 0, "mode"},
		{"a press while the program was blocked", func(r *rig) {
			r.wait(time.Second)
			time.Sleep(time.Second)
			r.send(keyMsg("enter"))
		}, 0, "delayed"},
		{"the rest of a broken sequence", func(r *rig) {
			r.wait(time.Second)
			r.send(keyMsg("alt+["))
			r.send(keyMsg("enter"))
		}, 0, "Ignored"},
		{"a window that is too small", func(r *rig) {
			r.wait(time.Second)
			r.send(tea.WindowSizeMsg{Width: 40, Height: 10})
			r.wait(time.Second)
			r.send(keyMsg("enter"))
		}, 0, ""},
		{"clicks everywhere", func(r *rig) {
			r.wait(time.Second)
			for y := 0; y < 40; y += 2 {
				for x := 0; x < 120; x += 7 {
					r.send(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
				}
			}
		}, 0, ""},
		{"every other key", func(r *rig) {
			r.wait(time.Second)
			r.tap("y", "s", "b", "space", "ctrl+p", ":", "tab", "up", "f2", "f2", "1", "c")
		}, 0, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inRig(t, 120, 40, nil, func(r *rig) {
				r.do(func() { r.m.Review(sampleOrder()) })
				tt.do(r)
				r.wait(300 * time.Millisecond)
				if sent := r.called(confirmCall); sent != tt.sent {
					t.Errorf("%d orders were sent, want %d\n%s", sent, tt.sent, r.screen())
				}
				if tt.says != "" && !strings.Contains(r.said(), tt.says) {
					t.Errorf("it says %q and not why", r.said())
				}
			})
		})
	}
}

// Enter that opened the review, and is still held, must not send.
func TestEnterInTheTicketDoesNotSend(t *testing.T) {
	inRig(t, 120, 40, nil, func(r *rig) {
		r.m.Ticket(sampleOrder())
		r.wait(time.Second)
		for range 60 {
			r.send(keyMsg("enter"))
			r.wait(30 * time.Millisecond)
		}
		if r.called(confirmCall) != 0 {
			t.Error("a held Enter has sent an order")
		}
	})
}

func TestAfterSending(t *testing.T) {
	inRig(t, 120, 40, nil, func(r *rig) {
		r.do(func() { r.m.Ticket(sampleOrder()) })
		r.do(func() { r.m.Review(sampleOrder()) })
		r.wait(time.Second)
		r.tap("enter")
		if r.called(confirmCall) != 1 || r.open() != "" || r.called("tickets.drop") != 0 {
			t.Errorf("after sending: open %q, calls %q", r.open(), r.host.calls)
		}
		r.tap("enter", "enter")
		if r.called(confirmCall) != 1 {
			t.Error("the same order was sent again")
		}
	})
	inRig(t, 120, 40, nil, func(r *rig) {
		r.do(func() { r.m.Ticket(sampleOrder()) })
		r.do(func() { r.m.Review(sampleOrder()) })
		r.wait(time.Second)
		r.tap("esc")
		if r.called("tickets.drop 1") != 1 || r.open() != PanelTicket {
			t.Errorf("esc: open %q, calls %q", r.open(), r.host.calls)
		}
	})
}

// Whatever a panel does by itself, it cannot send.
func TestPanelsCannotConfirm(t *testing.T) {
	inRig(t, 120, 40, nil, func(r *rig) {
		r.m.Review(sampleOrder())
		r.wait(time.Second)
		if err := r.m.Tickets().Confirm(3); err == nil || r.called(confirmCall) != 0 {
			t.Errorf("Confirm outside a key press: %v, %q", err, r.host.calls)
		}
	})
	for _, spec := range Specs() {
		for _, a := range spec.New().Actions() {
			inRig(t, 120, 40, nil, func(r *rig) {
				for _, own := range r.m.panels[spec.ID].Actions() {
					if own.ID == a.ID {
						r.m.run(spec.ID, own, r.m.inPane(r.m.base(), spec.ID))
					}
				}
				if r.called(confirmCall)+r.called(switchCall) != 0 {
					t.Errorf("%s sends when it runs without its key", a.ID)
				}
			})
		}
	}
}

// ---------------------------------------------------------------------------
// Privacy
// ---------------------------------------------------------------------------

func (r *rig) secretsShown() []string {
	r.m.dirty = true
	return slices.DeleteFunc(slices.Clone(secrets), func(s string) bool { return !strings.Contains(r.screen(), s) })
}

// TestNothingPrivateOnAnyScreen looks at every workspace and overlay at every size,
// also right after everything a panel can do, which it does with the full figures.
func TestNothingPrivateOnAnyScreen(t *testing.T) {
	hide := func(f *Frame) {
		f.Prefs.Private = true
		f.Tickets.JournalProblem, f.Alerts.Problem = "secret folder", "secret folder"
	}
	for _, size := range [][2]int{{80, 24}, {120, 40}, {200, 60}} {
		inRig(t, size[0], size[1], nil, func(r *rig) {
			found := map[string]bool{}
			for i := range Workspaces() {
				r.m.goTo(i)
				for _, secret := range r.secretsShown() {
					found[secret] = true
				}
			}
			if len(found) != len(secrets) {
				t.Errorf("%v: only %v can be seen at all, so the test below proves little", size, found)
			}
		})
		inRig(t, size[0], size[1], hide, func(r *rig) {
			check := func(where string) {
				if shown := r.secretsShown(); len(shown) > 0 {
					t.Errorf("%v, %s shows %q:\n%s", size, where, shown, r.screen())
				}
			}
			for i, w := range Workspaces() {
				r.m.goTo(i)
				for _, id := range w.Area.Panels() {
					r.m.setFocus(id)
					check(w.Name + " with " + string(id))
				}
			}
			for _, g := range Globals() {
				if g.ID != GlobalPrivate {
					r.m.global(g.ID)
					check(g.ID)
				}
			}
			r.m.layers = nil
			r.m.Say(ticket.LevelNote, "plain")
			check("Say")
			r.m.SayPrivate(ticket.LevelNote, "secret")
			check("SayPrivate")
			if !strings.Contains(r.said(), desk.Hidden) {
				t.Errorf("a hidden answer is not even mentioned: %q", r.said())
			}
			r.m.said = said{}
			r.m.cfg.Prefs = troubled{r.m.cfg.Prefs}
			notices := 0
			for ; notices < 20 && len(r.m.notices(r.m.drawn())) > 0; notices++ {
				check("a notice: " + r.said())
				r.m.back()
			}
			if notices < 4 { // a report, an alert, and the three files
				t.Errorf("only %d notices were looked at", notices)
			}
		})
	}
	for _, spec := range Specs() {
		for n := range spec.New().Actions() {
			inRig(t, 200, 60, hide, func(r *rig) {
				r.m.Show(spec.ID)
				if spec.Overlay {
					r.m.take(spec.ID, sampleOrder())
				}
				r.m.dirty = true
				r.m.View()
				a := r.m.panels[spec.ID].Actions()[n]
				for range 2 {
					_, _, act := r.m.target()
					r.m.run(spec.ID, a, act)
					if shown := r.secretsShown(); len(shown) > 0 {
						t.Errorf("%s shows %q:\n%s", a.ID, shown, r.screen())
						return
					}
				}
			})
		}
	}
}

// troubled is a store whose file cannot be read.
type troubled struct{ prefs.Store }

func (troubled) Problem() string { return "secret folder: no space left" }

func TestPrivacyKey(t *testing.T) {
	inRig(t, 120, 40, nil, func(r *rig) {
		private := func() bool { return r.host.frame.Prefs.Private }
		r.send(keyMsg("h"))
		if !private() {
			t.Fatal("h does not hide at once")
		}
		for range 30 { // held
			r.send(keyMsg("h"))
			r.wait(30 * time.Millisecond)
		}
		if !private() {
			t.Error("a held h shows the figures again")
		}
		r.wait(3 * time.Second)
		r.send(tea.PasteStartMsg{})
		r.send(tea.PasteMsg{Content: "h"})
		r.send(tea.PasteEndMsg{})
		if !private() {
			t.Error("a paste shows the figures")
		}
		r.wait(time.Second)
		r.tap("h")
		if private() {
			t.Error("one press does not show them again")
		}
		r.wait(3 * time.Second)
		r.tap("/")
		r.enter("h")
		if private() {
			t.Error("h in a text field hides the figures")
		}
		r.tap("f2")
		if !private() || r.open() != dialogFind {
			t.Error("f2 does not hide the figures while a text is typed")
		}
	})
}

// ---------------------------------------------------------------------------
// Layout
// ---------------------------------------------------------------------------

func TestTheScreenFillsTheWindow(t *testing.T) {
	inRig(t, 80, 24, nil, func(r *rig) {
		overlays := []func(){func() {}, func() { r.m.openMenu() }, func() { r.m.openHelp() }, func() { r.m.Review(sampleOrder()) }, func() { r.m.Ticket(sampleOrder()) }, func() { r.m.Ask("sure?", nil) }, func() { r.m.openSwitch("") }}
		for i, size := range [][2]int{{1, 1}, {30, 8}, {79, 24}, {80, 23}, {80, 24}, {99, 31}, {101, 33}, {120, 40}, {123, 41}, {200, 60}, {317, 90}} {
			for w := range Workspaces() {
				r.m.goTo(w)
				r.m.layers = nil
				overlays[(i+w)%len(overlays)]()
				r.send(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
				lines := strings.Split(r.m.page, "\n")
				if len(lines) != size[1] {
					t.Errorf("%v, workspace %d: %d lines", size, w+1, len(lines))
				}
				for n, line := range lines {
					if got := lipgloss.Width(line); got != size[0] {
						t.Errorf("%v, workspace %d: line %d has %d cells: %q", size, w+1, n, got, ansi.Strip(line))
						break
					}
				}
			}
		}
	})
}

func TestTheModeIsAlwaysInView(t *testing.T) {
	for _, mode := range []trade.Mode{trade.ModeLive, trade.ModeSandbox, trade.ModeUnknown} {
		change := func(f *Frame) {
			f.Desk.Server.Mode, f.Desk.Server.Reach, f.Desk.Server.Since = mode, desk.Down, sampleTime
			f.Desk.Server.Broker = "a name that is far longer than any other"
			f.Tickets.HeldBy = new(store.Holder)
		}
		inRig(t, 80, 24, change, func(r *rig) {
			want := strings.TrimSpace(ansi.Strip(r.m.theme.Mode(mode)))
			for _, open := range []func(){func() {}, r.m.openHelp, r.m.openMenu, func() { r.m.Review(sampleOrder()) }} {
				open()
				r.m.dirty = true
				if first := r.line(0); !strings.Contains(first, want) || !strings.Contains(first, "WATCHING ONLY") || !strings.Contains(first, "does not answer") {
					t.Errorf("%s: the first line is %q", mode, first)
				}
			}
		})
	}
}

func TestFocusAndWorkspaces(t *testing.T) {
	inRig(t, 120, 40, nil, func(r *rig) {
		if r.m.focused() != PanelWatchlist {
			t.Fatalf("starts at %s", r.m.focused())
		}
		r.tap("tab")
		if r.m.focused() != PanelChart {
			t.Errorf("tab goes to %s", r.m.focused())
		}
		r.tap("z")
		if len(r.m.onScreen()) != 1 {
			t.Error("z does not zoom")
		}
		r.has("[Chart]", "Watchlist", "Depth")
		r.tap("3", "shift+tab")
		if r.m.focused() != PanelFunds || len(r.m.onScreen()) != 3 {
			t.Errorf("3 and shift+tab: %s, %v", r.m.focused(), r.m.onScreen())
		}
		r.tap("1")
		if r.m.focused() != PanelChart || len(r.m.onScreen()) != 1 {
			t.Errorf("the first workspace is not as it was left: %s, %v", r.m.focused(), r.m.onScreen())
		}
		if p := r.host.frame.Prefs; p.Workspace != 1 || p.Layouts[1] != (prefs.Layout{Focus: string(PanelChart), Zoomed: true}) {
			t.Errorf("not saved: %d, %+v", p.Workspace, p.Layouts)
		}
		r.tap("8")
		if r.m.workspace != 0 {
			t.Error("8 opens something")
		}
	})
	inRig(t, 80, 24, nil, func(r *rig) {
		r.tap("z")
		if !strings.Contains(r.said(), "larger") {
			t.Errorf("z in a small window says %q", r.said())
		}
	})
}

// Only what is on screen may be read and subscribed.
func TestOnlyWhatIsOnScreenIsWatched(t *testing.T) {
	answered := func(f *Frame) { f.Tickets.Reports[0].State = ticket.Accepted }
	inRig(t, 120, 40, answered, func(r *rig) {
		needs := func() desk.Needs { r.do(func() {}); return r.m.needs }
		n := needs()
		if len(n.Charts) != 1 || len(n.Depth) != 1 || len(n.Prices) != 3 || n.Topics != 0 || n.Chain != nil || n.Closely {
			t.Errorf("the market workspace needs %+v", n)
		}
		watched := r.called("watch")
		for range 5 {
			needs()
		}
		if r.called("watch") != watched {
			t.Error("the desk is told again although nothing has changed")
		}
		r.tap("z")
		if n = needs(); len(n.Charts) != 0 || len(n.Depth) != 0 {
			t.Errorf("a zoomed watchlist needs %+v", n)
		}
		r.tap("3")
		if n = needs(); len(n.Charts) != 0 || !n.Topics.Has(desk.TopicFunds|desk.TopicHoldings) || n.Topics.Has(desk.TopicOrders) {
			t.Errorf("the portfolio needs %+v", n)
		}
		r.m.Ticket(sampleOrder())
		if n = needs(); !n.Closely {
			t.Error("an open ticket does not ask for the mode more often")
		}
		r.send(tea.WindowSizeMsg{Width: 20, Height: 5})
		if n = needs(); !slices.Equal(n.Prices, []market.Ref{sampleStock}) {
			t.Errorf("a window that shows nothing needs %+v, and not only the waiting alert", n)
		}
	})
}

// ---------------------------------------------------------------------------
// Faults and strange input
// ---------------------------------------------------------------------------

type broken struct{ view, needs, action bool }

func (b broken) View(f Frame) string {
	if b.view {
		panic("view")
	}
	return "fine"
}

func (b broken) Needs(Frame) desk.Needs {
	if b.needs {
		panic("needs")
	}
	return desk.Needs{}
}

func (b broken) Actions() []Action {
	return []Action{{ID: "x", Name: "Fail", Keys: []string{"x"}, Run: func(Host, Frame) {
		if b.action {
			panic("action")
		}
	}}}
}

func TestAFaultStaysInItsPane(t *testing.T) {
	for name, panel := range map[string]broken{"drawing": {view: true}, "needs": {needs: true}, "action": {action: true}} {
		synctest.Test(t, func(t *testing.T) {
			time.Sleep(time.Until(sampleTime))
			specs := Specs()
			for i := range specs {
				if specs[i].ID == PanelWatchlist {
					specs[i].New = func() Panel { return panel }
				}
			}
			r := newRig(t, 120, 40, nil, specs)
			r.tap("x")
			r.wait(3 * time.Second)
			r.has("Chart", "1,500.05") // the panes beside it
			if !panel.action {
				r.has("This part has failed")
			}
			if n := strings.Count(r.log.String(), "the screen failed"); n < 1 || n > 5 {
				t.Errorf("%s: the log has %d entries", name, n)
			}
			r.tap("3")
			r.has("Positions")
		})
	}
}

func TestEveryPanelOfTheWorkspacesIsThere(t *testing.T) {
	r := newFakeHost(sampleFrame(80, 24, false))
	cfg := Config{Desk: r.Desk(), Tickets: r.Tickets(), Alerts: r.Alerts(), Prefs: r.Prefs(), Log: slog.New(slog.DiscardHandler)}
	if _, err := newShell(cfg, Specs(), sampleTime); err != nil {
		t.Error(err)
	}
	if _, err := newShell(cfg, nil, sampleTime); err == nil {
		t.Error("a program without panels starts")
	}
}

var styles = regexp.MustCompile(`\x1b\[[0-9;:]*m`)

// Nothing the server sends may move the cursor or break a line.
func TestServerTextsAreHarmless(t *testing.T) {
	const evil = "a\x1b[2Jb\nc\x07\u202ed\x9b5n"
	change := func(f *Frame) {
		f.Desk.Server.Broker, f.Desk.Server.Reach, f.Desk.Server.Message = evil, desk.Refused, evil
		f.Desk.Positions.Problem, f.Desk.Holdings.Problem, f.Desk.Funds.Problem = evil, evil, evil
		f.Desk.Positions.Rows[0].Product, f.Desk.Positions.Rows[0].Instrument.Currency = evil, evil
		f.Desk.Orders.Rows[0].Reason, f.Desk.Orders.Rows[0].StatusText, f.Desk.Orders.Rows[0].Time = evil, evil, evil
		f.Desk.Trades.Rows[0].Time = evil
		f.Desk.Strategies.Rows[0].Name, f.Desk.Strategies.Rows[0].Underlying = evil, evil
		f.Desk.Strategies.Events[0].Message, f.Desk.Strategies.Events[0].Severity = evil, evil
		f.Desk.GTTs.Rows[0].Status = evil
		f.Tickets.Reports[0].Line, f.Tickets.Reports[0].Text = evil, evil
		f.Tickets.Review.Warnings[0].Text = evil
		f.Prefs.Watchlists[0].Name = evil
		f.Prefs.Watchlists[0].Symbols[1].Symbol = evil
		f.Desk.Search = desk.Search{Text: "AB", Results: []desk.SearchResult{{Ref: market.Ref{Exchange: evil, Symbol: evil}}}}
	}
	inRig(t, 200, 60, change, func(r *rig) {
		check := func(where string) {
			r.m.dirty = true
			r.m.View()
			for n, line := range strings.Split(r.m.page, "\n") {
				if at := strings.IndexFunc(styles.ReplaceAllString(line, ""), func(c rune) bool { return unicode.IsControl(c) || unicode.Is(unicode.Cf, c) }); at >= 0 || lipgloss.Width(line) != 200 {
					t.Errorf("%s: line %d is %q", where, n, line)
				}
			}
			if n := strings.Count(r.m.page, "\n"); n != 59 {
				t.Errorf("%s: %d lines", where, n+1)
			}
		}
		for i, w := range Workspaces() {
			r.m.goTo(i)
			check(w.Name)
		}
		r.m.openMenu()
		check("menu")
		r.m.Close()
		r.m.openHelp()
		check("help")
		r.m.Close()
		r.m.Review(sampleOrder())
		check("review")
		r.m.Close()
		r.tap("/")
		r.enter("AB")
		r.has("1 found")
		check("search")
	})
}

func TestTheScreenWithoutColorsAndLines(t *testing.T) {
	inRig(t, 120, 40, nil, func(r *rig) {
		r.m.cfg.NoColor, r.m.themeName, r.m.ascii = true, "", true
		for i, w := range Workspaces() {
			r.m.goTo(i)
			r.m.dirty = true
			for _, c := range r.screen() {
				if c > unicode.MaxASCII {
					t.Errorf("%s has the sign %q on a terminal that knows only ASCII", w.Name, c)
					break
				}
			}
			if strings.Contains(r.m.page, "\x1b[3") || strings.Contains(r.m.page, "\x1b[4") {
				t.Errorf("%s has colors", w.Name)
			}
		}
	})
}

func TestPlainTerminal(t *testing.T) {
	for env, want := range map[string]bool{
		"LANG=en_US.UTF-8": false, "LC_ALL=C": true, "": false, "TERM=linux LANG=de_DE.UTF-8": true, "LANG=C LC_ALL=en_IN.utf8": false,
	} {
		if got := plainTerminal(strings.Fields(env)); got != want {
			t.Errorf("%q: %t", env, got)
		}
	}
}

// ---------------------------------------------------------------------------
// The menu, help and dialogs
// ---------------------------------------------------------------------------

func TestMatch(t *testing.T) {
	tests := []struct {
		text, typed string
		ok          bool
	}{
		{"Go to Orders", "ord", true}, {"Go to Orders", "gto", true}, {"Go to Orders", "GO TO", true}, {"Go to Orders", "sr", false}, {"Go", "gogo", false}, {"Go", "", true},
	}
	for _, tt := range tests {
		if _, ok := match(tt.text, tt.typed); ok != tt.ok {
			t.Errorf("match(%q, %q) = %t", tt.text, tt.typed, ok)
		}
	}
	list := []command{{name: "Remove the symbol"}, {name: "Go to the last row"}, {name: "Show or hide the volume"}}
	if got := search(list, "vol"); len(got) == 0 || got[0].name != "Show or hide the volume" {
		t.Errorf("vol finds %+v", got)
	}
	if got := search(list, ""); len(got) != 3 {
		t.Errorf("nothing typed finds %d", len(got))
	}
}

func TestMenu(t *testing.T) {
	inRig(t, 120, 40, nil, func(r *rig) {
		r.tap("ctrl+p")
		r.enter("go to portfolio")
		r.tap("enter")
		if r.m.workspace != 2 || r.open() != "" {
			t.Errorf("workspace %d, open %q\n%s", r.m.workspace, r.open(), r.screen())
		}
		r.tap(":")
		r.enter("close the whole position")
		r.tap("enter")
		if r.open() != PanelReview || r.called(confirmCall) != 0 {
			t.Errorf("closing a position from the menu: open %q, %q", r.open(), r.host.calls)
		}
		r.tap("esc", "1", ":")
		r.enter("close the whole position")
		r.tap("enter")
		if r.open() != "" || r.m.focused() != PanelPositions || !strings.Contains(r.said(), "press c") {
			t.Errorf("an action of another workspace: open %q, focus %s, says %q", r.open(), r.m.focused(), r.said())
		}
		r.tap(":")
		r.enter("theme dusk")
		r.tap("enter")
		if got := r.host.frame.Prefs.Theme; got != prefs.ThemeDusk || r.m.themeName != got {
			t.Errorf("the theme is %q", got)
		}
		r.tap(":")
		r.enter("qqqqq")
		r.tap("enter")
		if r.open() != dialogMenu || !strings.Contains(r.said(), "No command") {
			t.Errorf("no match: open %q, says %q", r.open(), r.said())
		}
	})
}

func TestSettings(t *testing.T) {
	inRig(t, 120, 40, nil, func(r *rig) {
		choose := func(text string) {
			t.Helper()
			for _, c := range r.m.settings() {
				if strings.Contains(c.name, text) {
					c.run()
					return
				}
			}
			t.Errorf("there is no setting %q", text)
		}
		choose("sound of alerts off")
		choose("Leave the mouse")
		if p := r.host.frame.Prefs; !p.Quiet || p.Mouse {
			t.Errorf("quiet %t, mouse %t", p.Quiet, p.Mouse)
		}
		choose("sound of alerts on")
		choose("Use the mouse")
		if p := r.host.frame.Prefs; p.Quiet || !p.Mouse {
			t.Errorf("quiet %t, mouse %t", p.Quiet, p.Mouse)
		}
		for _, name := range Themes() {
			choose("theme " + name)
			r.do(func() {})
			if r.m.theme.Name != name {
				t.Errorf("the theme is %q, want %q", r.m.theme.Name, name)
			}
		}
	})
}

// Everything that can be done is in the menu, and it never sends.
func TestTheMenuHasEverything(t *testing.T) {
	inRig(t, 120, 40, nil, func(r *rig) {
		names := map[string]bool{}
		for _, c := range r.m.commands() {
			names[c.name] = true
		}
		for _, w := range Workspaces() {
			for _, id := range w.Area.Panels() {
				for _, a := range r.m.panels[id].Actions() {
					if (len(a.Keys) == 0 || !moving[a.Keys[0]]) && !names[a.Name] && (len(a.Keys) > 0 || w.Key == "1") {
						t.Errorf("%s is not in the menu", a.ID)
					}
				}
			}
		}
		for _, a := range r.m.panels[PanelReview].Actions() {
			if names[a.Name] {
				t.Errorf("%s of the review is in the menu", a.ID)
			}
		}
	})
}

func TestHelpHasEveryKey(t *testing.T) {
	inRig(t, 120, 40, nil, func(r *rig) {
		for i, w := range Workspaces() {
			r.m.goTo(i)
			help := ansi.Strip(strings.Join((&helpDialog{shell: r.m}).lines(r.m.base()), "\n"))
			for _, id := range w.Area.Panels() {
				for _, a := range r.m.panels[id].Actions() {
					if len(a.Keys) > 0 && !strings.Contains(help, a.Name) {
						t.Errorf("%s is not in the help", a.ID)
					}
				}
			}
			for _, g := range Globals() {
				if !strings.Contains(help, g.Name) {
					t.Errorf("%s is not in the help", g.ID)
				}
			}
		}
		r.tap("1", "?")
		r.has("Keys", "Show this symbol in every pane")
		before := r.screen()
		r.tap("down")
		if r.screen() == before {
			t.Error("the help does not scroll")
		}
		r.tap("esc")
		if r.open() != "" {
			t.Error("esc does not close the help")
		}
	})
}

// A sentence that is cut at the end of the window tells nobody anything, also on the
// smallest one. Who comes from the scalper must read here that no stop runs.
func TestTheHelpIsWholeAndSaysThatNoStopsRun(t *testing.T) {
	inRig(t, 80, 24, nil, func(r *rig) {
		r.tap("?")
		r.screen()
		width := r.m.layers[0].at.width
		for i, w := range Workspaces() {
			r.m.goTo(i)
			lines := (&helpDialog{shell: r.m}).lines(r.m.base())
			for _, line := range lines {
				if got := ansi.StringWidth(line); got > width {
					t.Errorf("%s: %d columns do not fit into %d: %s", w.Name, got, width, ansi.Strip(line))
				}
			}
			if !strings.Contains(ansi.Strip(strings.Join(lines, "\n")), "No stops run here") {
				t.Errorf("%s: the help does not say that no stops run", w.Name)
			}
		}
	})
}

func TestFind(t *testing.T) {
	result := func(symbol string, match market.Match) desk.SearchResult {
		return desk.SearchResult{Ref: market.Ref{Exchange: "NSE", Symbol: symbol}, Match: match}
	}
	inRig(t, 120, 40, nil, func(r *rig) {
		answer := func(text string, results ...desk.SearchResult) {
			next := *r.host.frame.Desk
			next.Search = desk.Search{Text: text, Results: results}
			r.host.frame.Desk = &next
			r.send(changedMsg{})
		}
		r.tap("/")
		r.enter("gold")
		if r.called("search GOLD") != 1 {
			t.Errorf("asked for %q", r.host.calls)
		}
		answer("GOL", result("WRONG", market.MatchExact))
		r.hasNot("WRONG")
		r.tap("enter")
		if r.open() != dialogFind {
			t.Error("Enter took an answer to another text")
		}
		answer("GOLD", result("GOLDM", market.MatchOther), result("GOLDPETAL", market.MatchOther))
		r.has("2 found", "GOLDPETAL")
		r.tap("enter")
		if r.open() != dialogFind {
			t.Fatal("Enter took a symbol that was not typed")
		}
		r.tap("down", "down", "enter")
		if r.open() != "" || r.host.frame.Prefs.Symbol.Symbol != "GOLDPETAL" {
			t.Errorf("chosen: %v, open %q", r.host.frame.Prefs.Symbol, r.open())
		}

		r.tap("/")
		r.enter("abc")
		answer("ABC", result("ABC", market.MatchExact), result("ABCD", market.MatchOther))
		r.tap("enter")
		if r.host.frame.Prefs.Symbol != sampleStock {
			t.Errorf("an exact match is not chosen by Enter alone: %v", r.host.frame.Prefs.Symbol)
		}

		r.tap("/")
		r.enter("nifty")
		answer("NIFTY", desk.SearchResult{Ref: market.Ref{Exchange: "NFO", Symbol: "NIFTY"}, Options: true, Match: market.MatchExact})
		r.has("option chain")
		r.tap("enter")
		if r.m.workspace != 1 || r.host.frame.Prefs.Chain.Underlying != (market.Ref{Exchange: "NFO", Symbol: "NIFTY"}) {
			t.Errorf("an underlying: workspace %d, chain %v", r.m.workspace, r.host.frame.Prefs.Chain.Underlying)
		}
	})
}

// w puts what the trader looks at in the watchlist, from a chart and from a table.
func TestWatch(t *testing.T) {
	inRig(t, 120, 40, nil, func(r *rig) {
		list := func() []market.Ref { return r.host.frame.Prefs.List().Symbols }
		r.host.frame.Prefs.List().Symbols = nil
		r.send(changedMsg{})
		r.has("This list is empty.")

		chosen(r.m, desk.SearchResult{Ref: sampleStock, Match: market.MatchExact})
		r.wait(time.Second)
		if r.tap("w"); !slices.Equal(list(), []market.Ref{sampleStock}) {
			t.Fatalf("from the chart: %v", list())
		}
		r.has(Flat(sampleStock.Name()) + " is in the watchlist now.")
		if r.tap("w"); len(list()) != 1 {
			t.Errorf("twice: %v", list())
		}
		r.has("was in the watchlist already.")

		r.tap("3")
		r.wait(time.Second)
		ref, ok := r.m.selected()
		if r.tap("w"); !ok || !slices.Contains(list(), ref) {
			t.Errorf("the selected position %v is not in %v", ref, list())
		}
	})
}

// A list takes no option chain and a chain no contract, so neither is offered.
func TestFindOffersWhatFits(t *testing.T) {
	chain := desk.SearchResult{Ref: market.Ref{Exchange: "MCX", Symbol: "GOLDM"}, Options: true, Match: market.MatchContract}
	future := desk.SearchResult{Ref: market.Ref{Exchange: "MCX", Symbol: "GOLDM05JAN27FUT"}, Match: market.MatchContract}
	inRig(t, 120, 40, nil, func(r *rig) {
		answer := func() {
			next := *r.host.frame.Desk
			next.Search = desk.Search{Text: "GOLDM", Results: []desk.SearchResult{chain, future}}
			r.host.frame.Desk = &next
			r.send(changedMsg{})
		}
		r.tap("+")
		r.enter("goldm")
		answer()
		r.has("1 found")
		r.hasNot("option chain")
		r.tap("enter")
		if list := r.host.frame.Prefs.Watchlists[0].Symbols; !slices.Contains(list, future.Ref) {
			t.Errorf("the list has %v", list)
		}
		r.tap("2", "u")
		r.enter("goldm")
		answer()
		r.has("1 found")
		r.hasNot("GOLDM05JAN27FUT")
		r.tap("enter")
		if got := r.host.frame.Prefs.Chain.Underlying; got != chain.Ref {
			t.Errorf("the chain is of %v", got)
		}
	})
}

func TestDialogs(t *testing.T) {
	inRig(t, 120, 40, nil, func(r *rig) {
		got := ""
		r.m.Prompt("Name", "old", func(_ Host, text string) error {
			if text == "old" {
				return fmt.Errorf("a new one, please")
			}
			got = text
			return nil
		})
		r.wait(time.Second)
		r.tap("enter")
		r.has("a new one, please")
		r.enter("er")
		r.tap("enter")
		if got != "older" || r.open() != "" {
			t.Errorf("prompt: %q, open %q", got, r.open())
		}

		chosen := -1
		r.m.Choose("Pick", []string{"a", "b", "c"}, 1, func(_ Host, i int) { chosen = i })
		r.wait(time.Second)
		r.tap("down", "down", "enter")
		if chosen != 2 || r.open() != "" {
			t.Errorf("choose: %d, open %q", chosen, r.open())
		}

		answered := 0
		r.m.Ask("Sure?", func(Host) { answered++ })
		r.send(keyMsg("y"))
		if answered != 0 {
			t.Error("y was taken as soon as the question opened")
		}
		r.wait(time.Second)
		r.tap("enter", "n", "y")
		if answered != 1 || r.open() != "" {
			t.Errorf("ask: %d, open %q", answered, r.open())
		}
	})
}

// ---------------------------------------------------------------------------
// The mouse
// ---------------------------------------------------------------------------

func TestMouse(t *testing.T) {
	inRig(t, 120, 40, nil, func(r *rig) {
		click := func(text string) {
			t.Helper()
			for y, line := range strings.Split(r.screen(), "\n") {
				if at := strings.Index(line, text); at >= 0 {
					r.send(tea.MouseClickMsg{X: lipgloss.Width(line[:at]), Y: y, Button: tea.MouseLeft})
					r.wait(100 * time.Millisecond)
					return
				}
			}
			t.Fatalf("there is no %q to click on:\n%s", text, r.screen())
		}
		click("Depth")
		if r.m.focused() != PanelDepth {
			t.Errorf("a click on the depth focuses %s", r.m.focused())
		}
		click("NIFTY  ")
		if got, _ := r.m.selected(); r.m.focused() != PanelWatchlist || got != sampleIndex {
			t.Errorf("a click on a row: %s, %v", r.m.focused(), got)
		}
		at := r.m.spots[PanelChart]
		before := r.screen()
		r.send(tea.MouseWheelMsg{X: at.x + 5, Y: at.y + 5, Button: tea.MouseWheelUp})
		if r.m.focused() != PanelWatchlist || r.screen() == before {
			t.Error("the wheel does not scroll the pane under it, or moves the focus")
		}
		click("1,500.05")
		if r.open() != PanelTicket || r.called("tickets.review") != 0 || r.called(confirmCall) != 0 {
			t.Errorf("a click on the ask: open %q, %q", r.open(), r.host.calls)
		}
		r.tap("esc")
		click("3 Portfolio")
		if r.m.workspace != 2 {
			t.Errorf("a click on a workspace opens %d", r.m.workspace+1)
		}
	})
}

func TestTheMouseCanBeLeftToTheTerminal(t *testing.T) {
	inRig(t, 120, 40, nil, func(r *rig) {
		if r.m.View().MouseMode != tea.MouseModeCellMotion {
			t.Error("the mouse is not used")
		}
		r.host.frame.Prefs.Mouse = false
		if r.m.View().MouseMode != tea.MouseModeNone {
			t.Error("the mouse is used although it is off")
		}
	})
}

// ---------------------------------------------------------------------------
// Notices and leaving
// ---------------------------------------------------------------------------

func TestNotices(t *testing.T) {
	inRig(t, 120, 40, nil, func(r *rig) {
		r.m.said = said{}
		r.m.dirty = true
		if first := r.said(); !strings.Contains(first, "secret text") || !strings.Contains(first, "1 more") {
			t.Errorf("the first notice is %q", first)
		}
		r.tap("esc")
		if second := r.said(); !strings.Contains(second, "Alert: CRYPTO:BTCUSDFUT fell to 96,000.") {
			t.Errorf("the second notice is %q", second)
		}
		r.tap("esc")
		if r.called("alerts.dismiss a2") != 1 || strings.TrimSpace(r.said()) != "" {
			t.Errorf("after the last: %q, %q", r.said(), r.host.calls)
		}
		r.m.Say(ticket.LevelNote, "done")
		r.wait(4 * time.Second)
		if !strings.Contains(r.said(), "done") {
			t.Error("the answer is gone too soon")
		}
		r.wait(2 * time.Second)
		if strings.Contains(r.said(), "done") {
			t.Error("the answer stays")
		}
	})
}

// An order in the other mode has its own line, which nothing covers.
func TestWrongMode(t *testing.T) {
	inRig(t, 80, 24, func(f *Frame) {
		f.Tickets.Reports[0].State, f.Tickets.Reports[0].Line = ticket.WrongMode, "BUY 65 ABC"
	}, func(r *rig) {
		for range 5 {
			r.tap("esc")
			if !strings.Contains(r.line(2), "ALARM") || !strings.Contains(r.line(2), "BUY 65 ABC") {
				t.Fatalf("the third line is %q", r.line(2))
			}
		}
	})
}

// The account that has the order is on every screen, however long the order is: the rest
// names the mode that it was meant for.
func TestTheAlarmNamesTheAccountThatHasTheOrder(t *testing.T) {
	for _, width := range []int{80, 120} {
		for _, meant := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
			reached := ticket.OtherMode(meant)
			inRig(t, width, 30, func(f *Frame) {
				f.Tickets.Reports = []ticket.Report{{
					ID: 5, Mode: meant, State: ticket.WrongMode, Result: trade.OrderResult{Outcome: trade.OutcomeWrongMode, Mode: reached},
					Line: "basket of 2: BUY 65 NIFTY29DEC2624500CE at market, SELL 65 NIFTY29DEC2624500PE at market", Text: "x",
				}}
			}, func(r *rig) {
				r.has(" ALARM  REACHED "+strings.ToUpper(string(reached))+"  WRONG MODE  "+strings.ToUpper(string(meant))+" ", "dismiss it under 4 Orders")
			})
		}
	}
}

func TestAlertsRingOnce(t *testing.T) {
	for _, quiet := range []bool{false, true} {
		inRig(t, 120, 40, func(f *Frame) { f.Prefs.Quiet = quiet }, func(r *rig) {
			r.send(changedMsg{})
			if len(r.raw) != 0 {
				t.Error("an alert from before the start rings")
			}
			next := *r.host.frame.Alerts
			next.Alerts = slices.Clone(next.Alerts)
			next.Alerts[0].State, next.Alerts[0].RangAt = alert.Rang, time.Now()
			r.host.frame.Alerts = &next
			r.send(changedMsg{})
			r.send(changedMsg{})
			r.wait(time.Second)
			if want := map[bool]int{false: 1, true: 0}[quiet]; len(r.raw) != want {
				t.Errorf("quiet %t: it rang %d times", quiet, len(r.raw))
			}
		})
	}
}

func TestLeaving(t *testing.T) {
	ended := func(f *Frame) { f.Tickets.Reports[0].State = ticket.Accepted }
	inRig(t, 120, 40, ended, func(r *rig) {
		if r.tap("q"); !r.quit {
			t.Error("q does not quit")
		}
	})
	inRig(t, 120, 40, ended, func(r *rig) {
		r.tap("/")
		if r.enter("q"); r.quit {
			t.Error("q in a text field quits")
		}
		if r.tap("ctrl+c"); !r.quit {
			t.Error("ctrl+c in a text field does not quit")
		}
	})
	// An order without an answer.
	inRig(t, 120, 40, nil, func(r *rig) {
		r.tap("q")
		if r.quit || r.open() != dialogAsk {
			t.Fatal("it quits without a word about the order")
		}
		r.has("not known yet", "secret BUY")
		if r.tap("esc"); r.quit || r.open() != "" {
			t.Error("esc does not stay")
		}
		if r.tap("q", "y"); !r.quit {
			t.Error("y does not quit")
		}
	})
	inRig(t, 120, 40, nil, func(r *rig) {
		if r.tap("ctrl+c", "ctrl+c"); !r.quit {
			t.Error("a second ctrl+c does not quit")
		}
	})
	inRig(t, 120, 40, nil, func(r *rig) {
		r.send(doneMsg{})
		if r.wait(50 * time.Millisecond); !r.quit {
			t.Error("Config.Done does not end it")
		}
	})
	inRig(t, 120, 40, nil, func(r *rig) {
		r.send(inputMsg{})
		if r.wait(50 * time.Millisecond); !r.quit || !r.m.lost.Load() {
			t.Error("a lost keyboard does not end it")
		}
	})
}

// ---------------------------------------------------------------------------
// Pictures and speed
// ---------------------------------------------------------------------------

func TestGoldenScreens(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {120, 40}, {200, 60}} {
		inRig(t, size[0], size[1], nil, func(r *rig) {
			name := func(what string) string { return fmt.Sprintf("screen-%s-%dx%d", what, size[0], size[1]) }
			r.m.now = sampleTime
			picture := func(what string) {
				r.m.dirty = true
				r.m.View()
				golden(t, name(what), ansi.Strip(r.m.page))
			}
			for i, w := range Workspaces()[:3] {
				if i != 1 { // the chain is drawn by the tests of its own panel
					r.m.goTo(i)
					picture(strings.ToLower(w.Name))
				}
			}
			r.do(func() { r.m.goTo(0) })
			golden(t, name("market-color"), r.m.page)
			r.m.openHelp()
			picture("help")
			r.m.Close()
			r.m.openMenu()
			picture("menu")
			r.m.Close()
			r.host.frame.Prefs.Private = true
			r.m.goTo(2)
			picture("portfolio-private")
		})
	}
}

func BenchmarkFrame(b *testing.B) {
	for _, test := range []struct {
		name string
		edit func(*Frame)
	}{
		{"the first screen", func(*Frame) {}},
		{"300 strikes and 50 positions", func(f *Frame) {
			longChain(f, 0, 300)
			f.Prefs.Workspace, f.Prefs.Chain.All, f.Prefs.Chain.Strikes = 2, true, 50
			f.Desk.Positions.Rows = nil
			for i := range 50 {
				ref := option(24000+50*i, market.Put)
				f.Desk.Positions.Rows = append(f.Desk.Positions.Rows, desk.Position{Position: trade.Position{Ref: ref, Product: market.ProductNRML, Quantity: null("65")}})
				f.Desk.Prices[ref] = desk.Price{Last: dec("80"), Bid: dec("79.95"), Ask: dec("80.05"), Source: desk.SourceLive, At: sampleTime}
			}
			numbered(f.Desk)
		}},
	} {
		b.Run(test.name, func(b *testing.B) {
			f := sampleFrame(200, 60, false)
			test.edit(&f)
			host := newFakeHost(f)
			m, err := newShell(Config{Desk: host.Desk(), Tickets: host.Tickets(), Alerts: host.Alerts(), Prefs: host.Prefs(), Log: slog.New(slog.DiscardHandler)}, Specs(), sampleTime)
			if err != nil {
				b.Fatal(err)
			}
			m.width, m.height = 200, 60
			for b.Loop() {
				m.dirty = true
				m.View()
			}
		})
	}
}

// The sentence of a notice about an alert is the one that is also sent to a phone.
func TestAlertNotices(t *testing.T) {
	for _, test := range []struct {
		name string
		edit func(*alert.Alert)
		want string
	}{
		{"falls", func(*alert.Alert) {}, "Alert: CRYPTO:BTCUSDFUT fell to 96,000.00. The price was 95,000.0 at 06:00:00. look at the chart"},
		{"crosses", func(a *alert.Alert) { a.Direction = alert.Crosses }, "crossed 96,000.00."},
		{"moves up", func(a *alert.Alert) {
			a.Direction, a.Percent, a.Base, a.RangPrice = alert.Moves, dec("1"), dec("96000"), dec("97000")
		}, "rose 1% from 96,000.00, to 96,960.00."},
		{"moves down", func(a *alert.Alert) {
			a.Direction, a.Percent, a.Base, a.RangPrice = alert.Moves, dec("1"), dec("96000"), dec("95000")
		}, "fell 1% from 96,000.00, to 95,040.00."},
	} {
		t.Run(test.name, func(t *testing.T) {
			change := func(f *Frame) {
				f.Tickets.Reports = nil
				a := &f.Alerts.Alerts[1]
				test.edit(a)
			}
			inRig(t, 160, 40, change, func(r *rig) { r.has(test.want) })
		})
	}
}

// An alert that rings again after it came back is news again.
func TestAnAlertThatRingsAgain(t *testing.T) {
	first := alert.Alert{ID: "a", Rings: 1, RangAt: sampleTime}
	again := alert.Alert{ID: "a", Rings: 2, RangAt: sampleTime} // both within one tick of the clock
	if ringID(first) == ringID(again) {
		t.Error("the second ring of an alert looks like the first")
	}
}

// A request that the broker refused after the server took it stays until it is seen.
func TestRefusedNotice(t *testing.T) {
	inRig(t, 120, 40, func(f *Frame) {
		f.Tickets.Reports[0].State, f.Tickets.Reports[0].Line, f.Tickets.Reports[0].Text = ticket.Refused, "BUY 65 ABC", ""
	}, func(r *rig) {
		r.wait(time.Minute)
		r.has("BUY 65 ABC: refused by the broker")
	})
}

// b, s and a are about the row with the mark. When there is none, they must not take
// the symbol of the program instead: the trader looks at the table.
func TestATicketNeedsARow(t *testing.T) {
	change := func(f *Frame) {
		busy(f)
		f.Symbol = sampleStock
	}
	inRig(t, 120, 40, change, func(r *rig) {
		r.do(func() { r.m.Show(PanelOrders) })
		r.wait(time.Second)
		r.tap("down")
		snapshot := *r.host.frame.Desk // the selected order goes away
		snapshot.Orders.Rows = slices.Delete(slices.Clone(snapshot.Orders.Rows), 1, 2)
		numbered(&snapshot)
		r.host.frame.Desk = &snapshot
		r.wait(time.Second)
		for _, key := range []string{"b", "s", "a"} {
			if r.tap(key); r.open() != "" {
				t.Fatalf("%s opens %q for a symbol that is not in the table\n%s", key, r.open(), r.screen())
			}
			r.has("Choose a row first")
		}
		if r.tap("down", "b"); r.open() != PanelTicket {
			t.Errorf("with a row b opens %q", r.open())
		}
	})
}

// Whether a leg came into the basket is for the basket to say.
func TestAFullBasketTakesNoLeg(t *testing.T) {
	inRig(t, 120, 40, busy, func(r *rig) {
		for i := range trade.MaxBasketLegs {
			r.do(func() {
				r.m.AddLeg(ticket.Place{Order: basketLeg(market.Ref{Exchange: "NFO", Symbol: fmt.Sprintf("LEG%dCE", i)}, trade.Buy, "65")})
			})
		}
		r.has("LEG19CE is in the basket")
		r.do(func() { r.m.AddLeg(ticket.Place{Order: basketLeg(sampleCall, trade.Buy, "65")}) })
		r.has("was not added: a basket has at most 20 legs")
		r.hasNot(sampleCall.Symbol + " is in the basket")
	})
}

// In a small window there is room for few keys. Those of the pane matter most: the
// others are the same everywhere.
func TestKeysOfThePaneInASmallWindow(t *testing.T) {
	inRig(t, 80, 24, busy, func(r *rig) {
		for id, want := range map[PanelID]string{
			PanelOrders: "x cancel", PanelPositions: "c close ", PanelGTTs: "x cancel", PanelChain: "l buy leg",
			PanelBasket: "enter review all", PanelStrategies: "X stop", PanelWatchlist: "+ add",
		} {
			r.do(func() { r.m.Show(id) })
			if keys := r.line(23); !strings.Contains(keys, "b buy   s sell") || !strings.Contains(keys, want) || !strings.Contains(keys, "? keys") {
				t.Errorf("%s: the keys are %q", id, keys)
			}
		}
	})
}

// What was found is in view, and the keys for tickets are about it.
func TestAfterFinding(t *testing.T) {
	inRig(t, 120, 40, busy, func(r *rig) {
		r.do(func() { r.m.Show(PanelPositions) })
		r.do(func() { chosen(r.m, desk.SearchResult{Ref: sampleCoin}) })
		if r.tap("b"); r.open() != PanelTicket {
			t.Fatalf("b opens %q", r.open())
		}
		r.has("BTCUSDFUT   CRYPTO")
	})
}

// The product of a new order is that of the selected row. With another one a sale of
// what is held would open a second position the other way.
func TestTheTicketHasTheProductOfTheRow(t *testing.T) {
	leg := basketLeg(sampleCall, trade.Buy, "65")
	leg.Product = market.ProductMIS
	for _, test := range []struct {
		at      PanelID
		change  func(*Frame)
		product market.Product
	}{
		{PanelPositions, func(f *Frame) {
			f.Desk.Positions.Rows = []desk.Position{{Position: trade.Position{Ref: sampleStock, Product: market.ProductCNC, Quantity: null("10")}}}
		}, market.ProductCNC},
		{PanelPositions, func(f *Frame) { // this exchange has one product, whatever the broker calls it
			f.Desk.Positions.Rows = []desk.Position{{Position: trade.Position{Ref: sampleCoin, Product: market.ProductCNC, Quantity: null("10")}}}
		}, market.ProductNRML},
		{PanelPositions, func(f *Frame) { // one that this program does not know has to be chosen
			f.Desk.Positions.Rows = []desk.Position{{Position: trade.Position{Ref: sampleStock, Product: "OTHER", Quantity: null("10")}}}
		}, "OTHER"},
		{PanelHoldings, nil, market.ProductCNC},
		{PanelOrders, func(f *Frame) { f.Desk.Orders.Rows[0].Product = market.ProductMIS }, market.ProductMIS},
		{PanelTrades, func(f *Frame) { f.Desk.Trades.Rows[0].Product = market.ProductMIS }, market.ProductMIS},
		{PanelGTTs, nil, market.ProductCNC},
		{PanelBasket, nil, market.ProductMIS},
		{PanelChart, func(f *Frame) { f.Prefs.Symbol = sampleStock }, market.ProductMIS}, // about no row
	} {
		for _, private := range []bool{false, true} {
			for _, key := range []string{"b", "s"} {
				t.Run(fmt.Sprintf("%s, %q, private %t, %s", test.at, test.product, private, key), func(t *testing.T) {
					change := func(f *Frame) {
						if f.Prefs.Private = private; test.change != nil {
							test.change(f)
						}
					}
					inRig(t, 120, 40, change, func(r *rig) {
						r.m.AddLeg(ticket.Place{Order: leg})
						r.do(func() { r.m.Show(test.at) })
						r.wait(time.Second)
						r.tap(key)
						if form := r.m.panels[PanelTicket].(*ticketPanel); r.open() != PanelTicket || form.order.Product != test.product {
							t.Errorf("%q opens with %q\n%s", r.open(), form.order.Product, r.screen())
						}
					})
				})
			}
		}
	}
}

// An index has a price and a chart, but nothing to buy.
func TestNoTicketForAnIndex(t *testing.T) {
	inRig(t, 120, 40, func(f *Frame) { f.Prefs.Symbol = sampleIndex }, func(r *rig) {
		r.do(func() { chosen(r.m, desk.SearchResult{Ref: sampleIndex}) })
		r.hasNot("b buys")
		for _, open := range []func(){
			func() { r.tap("b") }, func() { r.tap("s") },
			func() { r.do(func() { r.m.Ticket(ticket.PlaceGTT{Order: trade.NewGTT{Ref: sampleIndex}}) }) },
		} {
			if open(); r.open() != "" {
				t.Errorf("%q is open\n%s", r.open(), r.screen())
			}
			r.has("cannot be traded")
		}
	})
	// A form of one, however it came about, says what is wrong.
	h, _ := filling(t, sampleFrame(74, 19, false), ticket.Place{Order: trade.NewOrder{Ref: sampleIndex, Side: trade.Buy}})
	wants(t, h.view(), "Product")
}

func TestStatusLine(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*Frame)
		wants  string
		lacks  string
	}{
		{"all is well", nil, "prices live", "no live prices"},
		{"a connection that carries nothing", func(f *Frame) { f.Desk.Feed.Silent = true }, "live prices silent", "  prices live"},
		{"a connection that is gone", func(f *Frame) { f.Desk.Feed.Status = stream.Connecting }, "no live prices", "  prices live"},
		{"all positions are added", nil, "P&L +7,531.75 INR ", "not added"},
		{"one position is not added", func(f *Frame) { f.Desk.Positions.NotAdded = 1 }, "P&L +7,531.75 INR + 1 not added", ""},
		{"none could be added", func(f *Frame) { f.Desk.Positions.NotAdded, f.Desk.Positions.Totals = 2, nil }, "P&L -- + 2 not added", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			inRig(t, 120, 40, test.change, func(r *rig) {
				if line := r.line(0); !strings.Contains(line, test.wants) || test.lacks != "" && strings.Contains(line, test.lacks) {
					t.Errorf("%q", line)
				}
			})
		})
	}
}

// The question before leaving is drawn anew when the figures are hidden.
func TestLeavingInPrivate(t *testing.T) {
	inRig(t, 120, 40, nil, func(r *rig) {
		r.tap("q")
		r.has("secret BUY")
		r.tap("f2")
		if r.has("not known yet", "Quit now?", sampleCall.Symbol); len(r.secretsShown()) > 0 {
			t.Errorf("it shows %q\n%s", r.secretsShown(), r.screen())
		}
		r.wait(3 * time.Second)
		r.tap("f2")
		r.wait(time.Second)
		if r.has("secret BUY"); r.open() != dialogAsk {
			t.Errorf("open %q", r.open())
		}
	})
}

// A file that is lost is a problem of its own, whatever the privacy switch says.
func TestLostFilesInPrivate(t *testing.T) {
	inRig(t, 120, 40, func(f *Frame) {
		f.Prefs.Private, f.Tickets.Reports, f.Alerts.Alerts, f.Alerts.Problem = true, nil, nil, "secret folder: gone"
	}, func(r *rig) {
		r.m.cfg.Prefs = troubled{r.m.cfg.Prefs}
		r.m.said, r.m.dirty = said{}, true
		if first := r.said(); !strings.Contains(first, "The settings file") || !strings.Contains(first, "1 more") {
			t.Errorf("the first notice is %q", first)
		}
		r.tap("esc")
		if second := r.said(); !strings.Contains(second, "The alerts file") || strings.Contains(second, "more") {
			t.Errorf("the second notice is %q", second)
		}
		r.tap("esc")
		if shown := r.secretsShown(); len(shown) > 0 || strings.TrimSpace(r.said()) != "" {
			t.Errorf("then it says %q", r.said())
		}
	})
}

// A form that was closed is empty the next time, and the confirmation names the rule.
func TestAlertFormBeginsAnew(t *testing.T) {
	inRig(t, 120, 40, func(f *Frame) { f.Prefs.Symbol, f.Prefs.Workspace = sampleStock, 1 }, func(r *rig) {
		r.do(func() { r.m.Show(PanelChart) })
		r.tap("a")
		r.enter("15")
		r.tap("esc", "a")
		if r.open() != PanelAlert {
			t.Fatalf("a opens %q", r.open())
		}
		r.enter("1550")
		r.tap("enter")
		if r.called("alerts.add {Ref:{Exchange:NSE Symbol:ABC} Direction:rises Level:1550 ") != 1 {
			t.Errorf("%q", r.host.calls)
		}
		if said := r.said(); !strings.Contains(said, "ABC") || !strings.Contains(said, "rises to 1,550.00") {
			t.Errorf("it says %q", said)
		}
	})
}

// The keys of the panes that show what is left are those of the workspaces.
func TestNoticeOfOrdersLeft(t *testing.T) {
	order := trade.OrderRow{Order: trade.Order{ID: "1", Ref: sampleCall, Status: trade.OrderOpen}}
	standing := trade.GTT{ID: "2", Ref: sampleCall, Active: true}
	for _, test := range []struct {
		left   int
		orders []trade.OrderRow
		gtts   []trade.GTT
		want   string
	}{
		{1, []trade.OrderRow{order}, nil, "1 order is still open on NFO:NIFTY29DEC2624500CE after the close. Press 4 to see it."},
		{2, nil, []trade.GTT{standing, standing}, "2 orders are still open on NFO:NIFTY29DEC2624500CE after the close. Press 6 to see them."},
		{2, []trade.OrderRow{order}, []trade.GTT{standing}, "2 orders are still open on NFO:NIFTY29DEC2624500CE after the close. Press 4 and 6 to see them."},
	} {
		for _, private := range []bool{false, true} {
			inRig(t, 200, 40, func(f *Frame) {
				f.Prefs.Private, f.Alerts.Alerts = private, nil
				f.Desk.Orders.Rows, f.Desk.GTTs.Rows = test.orders, test.gtts
				f.Tickets.Reports = []ticket.Report{{
					ID: 3, Request: ticket.Close{Position: trade.Position{Ref: sampleCall}}, Line: "close " + sampleCall.Symbol, State: ticket.Accepted, Left: test.left,
				}}
			}, func(r *rig) {
				r.wait(time.Minute)
				r.m.said, r.m.dirty = said{}, true
				if got := r.said(); !strings.Contains(got, test.want) {
					t.Errorf("private %t: it says %q, want %q", private, got, test.want)
				}
				r.tap("esc")
				if got := r.said(); strings.Contains(got, "still open") {
					t.Errorf("esc does not put it away: %q", got)
				}
			})
		}
	}
}
