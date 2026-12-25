package terminal

import (
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/handover"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
)

// heartbeat keeps messages coming, so that a longer pause between two of them means
// that the program was blocked. It also moves the clock on.
const heartbeat = 100 * time.Millisecond

// Messages of the shell to itself.
type (
	changedMsg   struct{} // there is a new snapshot
	heartbeatMsg struct{}
	settleMsg    struct{ ticket int } // a careful press has waited long enough
	inputMsg     struct{}             // the keyboard is gone
	doneMsg      struct{}             // Config.Done was closed
)

// shell is the program around the panels: keys, focus, layout, notices, dialogs and
// the privacy switch. It is the Host of every panel.
type shell struct {
	cfg    Config
	log    *slog.Logger
	specs  map[PanelID]Spec
	panels map[PanelID]Panel

	changed []<-chan struct{} // from the desk, the tickets and the alerts
	stop    []func()
	closed  chan struct{} // closed when the screen is over, for what still waits

	width, height int
	now           time.Time // when the newest message arrived
	ready         time.Time // when the last message was dealt with
	gate          *gate
	// allKeys asks the terminal to report letters the way it reports arrows.
	allKeys bool

	theme     Theme
	themeName string // the one asked for, or "" to make the styles anew
	dark      bool   // the ground of the terminal, which is taken for dark until it answers
	answered  bool   // it has named the color of its ground
	profile   colorprofile.Profile
	recolored atomic.Bool // the terminal was given another ground at some time
	own       []prefs.Own // the themes of the user's own, as they were at the start
	ascii     bool

	workspace int              // an index in Workspaces
	layers    []*layer         // what is open above the panes, the top one last
	failures  map[PanelID]int  // how often a panel has panicked
	spots     map[PanelID]spot // where each pane is, from the last drawing
	tabs      []tab            // where the names of the workspaces are

	said      said
	dismissed map[string]bool      // notices the trader has put away
	firstSeen map[string]time.Time // when each notice appeared
	rung      map[string]bool      // alerts whose sound was played

	page    string     // the last drawing
	dirty   bool       // it is out of date
	needs   desk.Needs // what the desk was told is on screen
	watched bool       // it was told at all

	// sending is true only while the action that sends runs for one deliberate
	// press. See guardedTickets.
	sending bool
	// arrived is the switch of this program that has brought the server into the other
	// mode, and vanished when a window has closed by itself. See switch.go.
	arrived  uint64
	vanished time.Time

	// over ignores keys that were pressed for the scalper. left is set when the trader
	// wants to go there, and from then on no key counts. See scalper.go.
	over *handover.Keys
	left atomic.Pointer[Leaving]

	cmds        []tea.Cmd // what the message at hand asks the library to do
	wheelArrows atomic.Bool
	lost        atomic.Bool // the screen ended because the keyboard is gone
	pasteCut    func() bool // whether the end of the newest paste never came
}

// newShell makes the shell from the registry. It fails when a panel that a workspace
// names is missing.
func newShell(cfg Config, specs []Spec, now time.Time) (*shell, error) {
	m := &shell{
		cfg: cfg, log: cfg.Log,
		specs: map[PanelID]Spec{}, panels: map[PanelID]Panel{},
		now: now, ready: now, gate: newGate(), allKeys: true, dark: true, ascii: plainTerminal(cfg.Env),
		own:      cfg.Prefs.Get().OwnThemes(),
		failures: map[PanelID]int{}, spots: map[PanelID]spot{},
		dismissed: map[string]bool{}, firstSeen: map[string]time.Time{}, rung: map[string]bool{},
		dirty: true, closed: make(chan struct{}),
	}
	if cfg.Kept != nil {
		cfg.Kept.restore(m)
		m.over = handover.After(cfg.LastKey, now)
	}
	for _, spec := range specs {
		m.specs[spec.ID] = spec
		if m.panels[spec.ID] == nil {
			m.panels[spec.ID] = spec.New()
		}
	}
	needed := []PanelID{PanelTicket, PanelReview, PanelAlert}
	for _, w := range Workspaces() {
		needed = append(needed, w.Area.Panels()...)
	}
	for _, id := range needed {
		if m.panels[id] == nil {
			return nil, fmt.Errorf("the panel %q is missing from this program", id)
		}
	}
	for i, w := range Workspaces() {
		if w.Key == fmt.Sprint(cfg.Prefs.Get().Workspace) {
			m.workspace = i
		}
	}
	m.applyTheme()
	for _, a := range cfg.Alerts.Snapshot().Ringing() {
		m.rung[ringID(a)] = true // it rang before this window was open
	}
	for _, listen := range []func() (<-chan struct{}, func()){cfg.Desk.Listen, cfg.Tickets.Listen, cfg.Alerts.Listen} {
		changed, stop := listen()
		m.changed, m.stop = append(m.changed, changed), append(m.stop, stop)
	}
	return m, nil
}

// close ends what newShell started, and what waits for it.
func (m *shell) close() {
	close(m.closed)
	for _, stop := range m.stop {
		stop()
	}
}

// Mode 1007 makes a terminal turn the mouse wheel into arrow keys on a full-screen
// page. Ask how it was set, so that it can be put back, and turn it off.
const wheelMode = ansi.DECMode(1007)

var (
	wheelArrowsOff = ansi.RequestMode(wheelMode) + ansi.ResetMode(wheelMode)
	wheelArrowsOn  = ansi.SetMode(wheelMode)
)

func (m *shell) Init() tea.Cmd {
	return tea.Batch(tea.Raw(wheelArrowsOff), tea.RequestBackgroundColor, beat(), m.waitForChange, m.waitForDone)
}

func beat() tea.Cmd {
	return tea.Tick(heartbeat, func(time.Time) tea.Msg { return heartbeatMsg{} })
}

// waitForChange runs outside the loop of the screen.
func (m *shell) waitForChange() tea.Msg {
	select {
	case <-m.changed[0]:
	case <-m.changed[1]:
	case <-m.changed[2]:
	case <-m.closed:
		return nil
	}
	return changedMsg{}
}

func (m *shell) waitForDone() tea.Msg {
	select {
	case <-m.cfg.Done:
		return doneMsg{}
	case <-m.closed:
		return nil
	}
}

// Update deals with one message. It never does anything slow, and a panic in it does
// not end the program.
func (m *shell) Update(msg tea.Msg) (_ tea.Model, cmd tea.Cmd) {
	// These two keep the screen going, so they do not depend on what follows.
	var next tea.Cmd
	switch msg.(type) {
	case heartbeatMsg:
		next = beat()
	case changedMsg:
		next = m.waitForChange
	}
	m.cmds = nil
	defer func() {
		if r := recover(); r != nil {
			m.sending, m.dirty = false, true
			m.gate.drop()
			m.logPanic("a message", r)
			m.Say(ticket.LevelWarning, "The screen had a fault. Orders are not affected. Look at the orders before you go on.")
		}
		cmd = tea.Batch(append(m.cmds, next)...)
	}()
	m.handle(msg, time.Now())
	return m, nil
}

// handle deals with one message at a moment.
func (m *shell) handle(msg tea.Msg, now time.Time) {
	// By the wall clock, so that a sleeping computer counts as well.
	if now.Sub(m.ready) > delayLimit || now.Round(0).Sub(m.ready.Round(0)) > delayLimit {
		m.gate.delay(now)
	}
	before := m.now
	m.now = now
	m.tidySwitch()
	m.dirty = m.dirty || m.redraws(msg, before)
	if m.left.Load() != nil && isInput(msg) {
		return // it was typed ahead
	}

	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		text := msg.Key().Text
		if strings.ContainsFunc(text, unicode.IsControl) {
			text = "" // some terminals say what enter and tab would type
		}
		m.press(msg.String(), text, msg.IsRepeat, msg.Mod.Contains(tea.ModAlt))
	case tea.KeyReleaseMsg:
		m.gate.release(msg.String())
	case tea.PasteStartMsg:
		m.gate.pasteStart(now)
	case tea.PasteEndMsg:
		m.gate.pasteEnd()
	case tea.PasteMsg:
		m.paste(msg.Content)
	case tea.MouseClickMsg:
		m.click(msg.Mouse())
	case tea.MouseWheelMsg:
		m.wheel(msg.Mouse())
	case uv.UnknownEvent, uv.UnknownCsiEvent, uv.UnknownSs3Event,
		uv.UnknownOscEvent, uv.UnknownDcsEvent, uv.UnknownApcEvent, uv.UnknownPmEvent, uv.UnknownSosEvent:
		m.gate.garbled(now)

	case settleMsg:
		if run, why := m.gate.settle(msg.ticket, now); run != nil {
			run()
		} else if why != "" {
			m.refuse(why)
		}
	case changedMsg:
		m.follow()
		m.ring()

	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tea.KeyboardEnhancementsMsg:
		// Half of it is worse than nothing: without the text of a key, ? and + cannot
		// be told from / and = with Shift.
		m.allKeys = msg.SupportsEventTypes() && msg.SupportsAllKeysAsEscapeCodes() && msg.SupportsAssociatedText()
		m.gate.reports = m.allKeys
	case tea.BackgroundColorMsg:
		m.dark, m.answered = msg.IsDark(), msg.Color != nil
		m.themeName = ""
	case tea.ColorProfileMsg:
		m.profile = msg.Profile
		m.themeName = ""
	case tea.ModeReportMsg:
		if msg.Mode == wheelMode {
			m.wheelArrows.Store(msg.Value.IsSet())
		}

	case inputMsg:
		m.lost.Store(true)
		m.cmds = append(m.cmds, tea.Quit)
	case doneMsg:
		m.cmds = append(m.cmds, tea.Quit)
	}
}

// redraws reports whether a message can change what is on screen.
func (m *shell) redraws(msg tea.Msg, before time.Time) bool {
	switch msg.(type) {
	case tea.MouseMotionMsg, tea.MouseReleaseMsg, tea.KeyReleaseMsg:
		return false
	case heartbeatMsg:
		return m.now.Unix() != before.Unix() || m.said.ends(before) != m.said.ends(m.now)
	}
	return true
}

// applyTheme makes the styles again when the theme or the terminal has changed. While the
// window of the themes is open, the theme is the one selected there. Nothing else knows
// about that, so it ends with the window, however that closes.
func (m *shell) applyTheme() {
	settings := m.cfg.Prefs.Get()
	for _, l := range m.layers {
		if d, ok := l.panel.(*themeDialog); ok {
			settings.Theme = d.selected()
		}
	}
	if settings.Theme == m.themeName {
		return
	}
	m.themeName = settings.Theme
	p, _ := settings.Palette()
	m.theme = NewTheme(p, Canvas{
		Dark: m.dark, Colors: !m.cfg.NoColor, Only256: m.profile == colorprofile.ANSI256, Only16: m.profile == colorprofile.ANSI,
		// With 16 colors the terminal shows those that its user has chosen for its own ground.
		Ground: m.answered && m.profile >= colorprofile.ANSI256,
	})
}

// base is everything a frame has but its size, with nothing left out.
func (m *shell) base() Frame {
	settings := m.cfg.Prefs.Get()
	return Frame{
		Now: m.now, Theme: &m.theme, ASCII: m.ascii, Private: settings.Private,
		Desk: m.cfg.Desk.Snapshot(), Tickets: m.cfg.Tickets.Snapshot(), Alerts: m.cfg.Alerts.Snapshot(),
		Prefs: settings, Symbol: settings.Symbol,
	}
}

// drawn is what may be drawn now: base, without what is private while the switch is
// on.
func (m *shell) drawn() Frame {
	f := m.base()
	if f.Private {
		return redacted(f)
	}
	return f
}

// follow tells the panels that remember what became of something about the newest
// state.
func (m *shell) follow() {
	for id, panel := range m.panels {
		if p, ok := panel.(Follower); ok {
			m.guard(id, "following", func() { p.Follow(m.inPane(m.base(), id)) })
		}
	}
}

// inPane makes a frame the frame of one pane.
func (m *shell) inPane(f Frame, id PanelID) Frame {
	at := m.spots[id]
	f.Width, f.Height, f.Focused = at.width, at.height, id == m.focused() && len(m.layers) == 0
	return f
}

// inLayer makes a frame the frame of an overlay.
func (m *shell) inLayer(f Frame, l *layer) Frame {
	f.Width, f.Height, f.Focused = l.at.width, l.at.height, l == m.top()
	if l.symbol != (market.Ref{}) {
		f.Symbol = l.symbol
	}
	return f
}

// layout is which pane of the open workspace has the keyboard when nothing is open
// above it, and whether it has the whole screen.
func (m *shell) layout() (focus PanelID, zoomed bool) {
	ids := Workspaces()[m.workspace].Area.Panels()
	saved := m.cfg.Prefs.Get().Layouts[m.workspace+1]
	if id := PanelID(saved.Focus); slices.Contains(ids, id) {
		return id, saved.Zoomed
	}
	return ids[0], saved.Zoomed
}

func (m *shell) focused() PanelID {
	id, _ := m.layout()
	return id
}

// setLayout is remembered for the next start.
func (m *shell) setLayout(focus PanelID, zoomed bool) {
	number := m.workspace + 1
	_ = m.cfg.Prefs.Update(func(p *prefs.Prefs) error {
		p.Layouts[number] = prefs.Layout{Focus: string(focus), Zoomed: zoomed}
		return nil
	})
}

// setFocus moves the keyboard to another pane of the workspace.
func (m *shell) setFocus(id PanelID) {
	if focus, zoomed := m.layout(); focus != id {
		m.setLayout(id, zoomed)
	}
}

func (m *shell) tooSmall() bool { return m.width < MinWidth || m.height < MinHeight }

// single reports whether only the focused pane is on screen.
func (m *shell) single() bool {
	_, zoomed := m.layout()
	return zoomed || m.width < WideWidth || m.height < WideHeight
}

// onScreen lists the panes that are drawn, the focused one first.
func (m *shell) onScreen() []PanelID {
	ids := []PanelID{m.focused()}
	if m.single() {
		return ids
	}
	for _, id := range Workspaces()[m.workspace].Area.Panels() {
		if id != ids[0] {
			ids = append(ids, id)
		}
	}
	return ids
}

// goTo opens a workspace.
func (m *shell) goTo(index int) {
	if index == m.workspace {
		return
	}
	m.workspace = index
	number := index + 1
	_ = m.cfg.Prefs.Update(func(p *prefs.Prefs) error { p.Workspace = number; return nil })
}

// step moves the focus by so many panes, going round.
func (m *shell) step(by int) {
	ids := Workspaces()[m.workspace].Area.Panels()
	at := slices.Index(ids, m.focused())
	m.setFocus(ids[(at+by+len(ids))%len(ids)])
}

// ---------------------------------------------------------------------------
// Panics
// ---------------------------------------------------------------------------

// guard runs a piece of a panel. A panic in it is written down and said in its pane,
// and everything else goes on. ok is false after one.
func (m *shell) guard(id PanelID, what string, run func()) (ok bool) {
	defer func() {
		if r := recover(); r != nil {
			m.failures[id]++
			if m.failures[id] <= 5 { // it is drawn many times a second
				m.logPanic(string(id)+": "+what, r)
			}
			ok = false
		}
	}()
	run()
	return true
}

func (m *shell) logPanic(where string, reason any) {
	m.log.Error("the screen failed on "+where, "reason", fmt.Sprint(reason), "stack", string(debug.Stack()))
}
