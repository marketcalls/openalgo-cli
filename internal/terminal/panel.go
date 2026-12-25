package terminal

import (
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/alert"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
)

// Panel is one pane or one overlay. It keeps only what is about its own screen:
// the selected row, how far it is scrolled, what is typed. The rest is in the Frame.
//
// A panel with a list of instruments also implements Selector, one with a text
// field Typist, one that uses the mouse Pointer, one that is opened for a request
// Taker, and one that remembers what became of something Follower.
type Panel interface {
	// View draws the panel: exactly f.Height lines of exactly f.Width cells, joined
	// by newlines, without a border. The shell draws the border, one blank cell
	// inside it on both sides, and the title. It
	// is called for every frame, so it only formats what is there, in well under a
	// millisecond. It may move its own scrolling so that the selected row is
	// visible, and changes nothing else.
	View(f Frame) string
	// Needs says what the panel needs from the desk while it is visible, for the
	// rows that this Frame shows. The shell asks after every View.
	Needs(f Frame) desk.Needs
	// Actions lists what the panel can do, always all of it in the same order. The
	// keys, the command menu and the help are all made from this list, so there is
	// no other place where a key is written down.
	Actions() []Action
}

// Selector is a panel whose selected row is an instrument. The keys for a buy
// ticket, a sell ticket and an alert are about that row while the panel is focused,
// and about Frame.Symbol in every other panel and in an empty one.
type Selector interface {
	// Selected returns the instrument, or a zero Ref for none.
	Selected(f Frame) market.Ref
	// HasRows reports whether there is a row to select.
	HasRows(f Frame) bool
}

// ProductSelector is a Selector whose rows have a product. A new ticket takes the one
// of the selected row, since an order in another product does not touch what the row
// is about.
type ProductSelector interface {
	SelectedProduct(f Frame) market.Product
}

// Captioned is a panel whose title says more than its name, such as the symbol of a
// chart or the age of a table. Caption returns that part as plain text; Frame.Fresh
// writes the part about the last read.
type Captioned interface {
	Caption(f Frame) string
}

// Typist is a panel with a text field.
type Typist interface {
	// Typing reports whether a field has the cursor. Letters, digits and signs then
	// go to Text and no action with such a key runs. The keys in Editing go to Edit.
	// All other keys work as ever: use up, down, tab and enter to move on.
	Typing() bool
	// Text gets what was typed or pasted, as one line without control characters.
	Text(h Host, f Frame, text string)
	Edit(h Host, f Frame, key string)
}

// Pointer is a panel that uses the mouse. A click has already focused it. It may
// select, scroll, or put a price into a ticket, and never does what an Action with
// Sends does.
type Pointer interface {
	// Click gets a position inside the panel, from 0.
	Click(h Host, f Frame, x, y int)
	// Wheel gets the lines to scroll, negative for up.
	Wheel(h Host, f Frame, lines int)
}

// Follower is a panel that must not miss a change of the state, also while it is not
// on screen. The shell calls Follow with the frame to act on after every change and
// before every action, whatever the privacy switch says.
type Follower interface {
	Follow(f Frame)
}

// Opener is an overlay that begins anew each time it is opened. The shell calls Opened
// before the first View.
type Opener interface{ Opened() }

// Taker is a panel that is opened for a request: PanelTicket shows it in a form,
// PanelReview shows its review, and PanelBasket adds its order as a leg.
type Taker interface {
	Take(h Host, f Frame, request ticket.Request)
}

// Frame is what a panel may draw from. It is made anew for every frame and never
// changes.
type Frame struct {
	Width   int
	Height  int
	Focused bool
	Now     time.Time
	Theme   *Theme
	// ASCII asks for plain characters only.
	ASCII bool

	// Private is the privacy switch. There are two frames while it is set, and
	// frame.go is the only place that makes them:
	//
	//   - The one to draw from is redacted. View, Needs, Caption and Selected get it.
	//     What is private is simply not there; use Held to write it.
	//   - The one to act on has everything. Run, Ready, Take, Click, Wheel, Text and
	//     Edit get it, because a cancel needs the number of its order. Whatever they
	//     keep and View draws later must hold nothing of the account.
	//
	// Remember a selected row by something that is in both, never by its number: a
	// new row would move the selection to another order.
	Private bool
	Desk    *desk.Snapshot
	Tickets *ticket.Snapshot
	Alerts  *alert.Snapshot
	Prefs   prefs.Prefs
	// Symbol is the instrument that charts and depth are about. It is zero before
	// the first one was chosen.
	Symbol market.Ref
}

// FindWhat says which results a symbol search is about.
type FindWhat uint8

const (
	FindAll     FindWhat = iota
	FindSymbols          // that have a price, so no option chains
	FindOptions          // the underlyings of option chains only
)

// Host is what a panel may ask the shell for. Nothing in it waits.
type Host interface {
	Desk() desk.Desk
	Tickets() ticket.Tickets
	Alerts() alert.Alerts
	Prefs() prefs.Store

	// Select makes an instrument the Symbol of every panel.
	Select(ref market.Ref)
	// Ticket opens the form with a request filled in, to be changed and reviewed.
	Ticket(request ticket.Request)
	// Review starts a review and opens it. Use it for a request that needs no form,
	// such as a cancel or a full close. Tickets().Confirm works only inside the Run of
	// an Action with Sends, whoever calls it.
	Review(request ticket.Request)
	// AddLeg puts an order into the basket and says so. A ticket.Place is a new leg. A
	// ticket.PlaceBasket hands back the one leg that was opened from there, changed.
	AddLeg(request ticket.Request)
	// Show goes to the first workspace that has the panel, and focuses it.
	Show(id PanelID)
	// Open opens an overlay above everything, and Close closes the top one. Closing
	// the review drops it, and after it was sent the form below it closes as well.
	Open(id PanelID)
	Close()

	// Find opens the symbol search for these results. then gets the chosen one.
	Find(title string, what FindWhat, then func(Host, desk.SearchResult))
	// Prompt asks for one line of text. When then returns an error, it is shown and
	// the line stays open.
	Prompt(title, value string, then func(Host, string) error)
	// Choose opens a list to pick from.
	Choose(title string, choices []string, selected int, then func(h Host, index int))
	// Ask asks before something that cannot be undone and is no order, such as
	// removing a watchlist. then runs only for y.
	Ask(question string, then func(Host))
	// Say shows a line until something else is said or 5 seconds have passed. The
	// text is on screen while the privacy switch is on, so it may hold no figure of
	// the account and no text of the server.
	Say(level ticket.Level, text string)
	// SayPrivate is for a text that may hold one of these. While the switch is on,
	// desk.Hidden is shown in its place.
	SayPrivate(level ticket.Level, text string)
}

// PanelID names a panel in the registry and in Workspaces.
type PanelID string

// The panes. A pane appears in the workspaces that name it. Its state is shared
// between them: there is one of each.
const (
	PanelWatchlist  PanelID = "watchlist"
	PanelChart      PanelID = "chart" // of Frame.Symbol
	PanelDepth      PanelID = "depth" // of Frame.Symbol
	PanelChain      PanelID = "chain"
	PanelUnderlying PanelID = "underlying" // the chart of desk.Chain.Reference
	PanelContract   PanelID = "contract"   // the chart of the contract selected in the chain
	PanelBasket     PanelID = "basket"
	PanelPositions  PanelID = "positions"
	PanelHoldings   PanelID = "holdings"
	PanelFunds      PanelID = "funds"
	PanelOrders     PanelID = "orders"
	PanelTrades     PanelID = "trades"
	PanelReports    PanelID = "reports" // ticket.Snapshot.Reports
	PanelGTTs       PanelID = "gtts"
	PanelAlerts     PanelID = "alerts"
	PanelStrategies PanelID = "strategies"
	PanelRuns       PanelID = "runs" // of the strategy selected in PanelStrategies
)

// The overlays that panels open. The common dialogs of Host belong to the shell and
// are not in the registry.
const (
	PanelTicket PanelID = "ticket" // implements Taker
	// PanelReview implements Taker and has the only Action that sends an order. Its Ready is
	// false until every leg of the request has been on screen.
	PanelReview PanelID = "review"
	PanelAlert  PanelID = "alert" // a new alert for Frame.Symbol
	// PanelSwitch asks before the server is switched between live and sandbox. It is
	// the only other one with an Action with Sends.
	PanelSwitch PanelID = "switch"
)

// Spec is one entry of the registry.
type Spec struct {
	ID    PanelID
	Title string // one or two words, for the border
	// New makes the panel. It is called once, when the terminal starts.
	New func() Panel
	// Overlay is set for a panel that opens above the others. Width and Height are
	// then the size it would like, without the border.
	Overlay bool
	Width   int
	Height  int
}

var registry struct {
	sync.Mutex
	specs map[PanelID]Spec
}

// Register adds a panel. Call it from an init function in the file of the panel,
// and nowhere else. It panics when the entry is not complete or the ID is taken,
// which every test of this package then shows.
func Register(spec Spec) {
	registry.Lock()
	defer registry.Unlock()
	if spec.ID == "" || spec.Title == "" || spec.New == nil {
		panic(fmt.Sprintf("the panel %q has no id, title or constructor", spec.ID))
	}
	if spec.Overlay != (spec.Width > 0 && spec.Height > 0) {
		panic(fmt.Sprintf("the panel %q must have a size if it is an overlay, and none otherwise", spec.ID))
	}
	if _, taken := registry.specs[spec.ID]; taken {
		panic(fmt.Sprintf("there are two panels called %q", spec.ID))
	}
	if registry.specs == nil {
		registry.specs = map[PanelID]Spec{}
	}
	registry.specs[spec.ID] = spec
}

// Specs lists the registry in the order of the ids, so that nothing depends on the
// order of the files.
func Specs() []Spec {
	registry.Lock()
	defer registry.Unlock()
	specs := make([]Spec, 0, len(registry.specs))
	for _, spec := range registry.specs {
		specs = append(specs, spec)
	}
	slices.SortFunc(specs, func(a, b Spec) int {
		if a.ID < b.ID {
			return -1
		}
		return 1
	})
	return specs
}
