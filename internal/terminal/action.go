package terminal

// Action is one thing that can be done, by its key, from the command menu, or both.
type Action struct {
	// ID is unique in the whole program, such as "watchlist.remove". A panel's
	// actions begin with its PanelID.
	ID string
	// Name says what it does, beginning with a verb: "Remove from the list". The
	// command menu searches it and the help shows it.
	Name string
	// Short is one or two words for the line of keys at the bottom, such as "remove".
	// One without it is only in the help and the menu.
	Short string
	// Other is a key of another action that the line of keys names before this one, for
	// two that belong together, such as fewer and more. Short is then about both.
	Other string
	// Keys are the keys that run it while the panel is focused, spelled as Bubble Tea
	// spells them: "x", "X", "shift+up", "pgdown". The help shows the first. It may
	// be empty for something rare that only the menu offers.
	Keys []string
	// Run does it. It never waits.
	Run func(h Host, f Frame)
	// Ready says whether it can be done now, or why not. A key then shows why
	// instead of running, and the menu shows it dimmed. Nil means always. why is on
	// screen while the privacy switch is on: it holds no figure of the account.
	Ready func(f Frame) (ok bool, why string)
	// Sends is set for the action that calls ticket.Tickets.Confirm, and for those that
	// lead to ticket.Tickets.Switch. No other panel may have one. The shell
	// runs it only for a single deliberate press: not in the first GuardTime after
	// the overlay opened or its review changed, not for a held or repeated key, not
	// together with other keys, and not from pasted text, the command menu or the
	// mouse.
	Sends bool
	// Careful asks for one deliberate press as well, for an action that sends nothing.
	Careful bool
}

// Global is a key that works in every pane. The shell runs it.
type Global struct {
	ID    string
	Name  string
	Short string // for the line of keys, or ""
	Keys  []string
	// Always is set for a key that also works above an overlay. The others do not,
	// so an overlay may use their keys for itself. While a field has the cursor, a
	// letter is typed even so; that is why each of these has a key that is none.
	Always bool
}

// The ids of the global keys.
const (
	GlobalNext    = "focus.next"
	GlobalPrev    = "focus.previous"
	GlobalZoom    = "zoom"
	GlobalMenu    = "menu"
	GlobalHelp    = "help"
	GlobalFind    = "find"
	GlobalPrivate = "private"
	GlobalBuy     = "buy"
	GlobalSell    = "sell"
	GlobalAlert   = "alert"
	GlobalWatch   = "watch"
	GlobalRefresh = "refresh"
	GlobalBack    = "back"
	GlobalQuit    = "quit"
	GlobalLeave   = "leave"
	GlobalSwitch  = "switch"
	GlobalThemes  = "themes"
	GlobalScalper = "scalper"
)

// Globals lists the global keys in the order of the help. The number keys of
// Workspaces come before them. No pane may use any of these keys, and no overlay
// one that is set to Always.
func Globals() []Global {
	return []Global{
		{ID: GlobalNext, Name: "Go to the next pane", Short: "pane", Keys: []string{"tab"}},
		{ID: GlobalPrev, Name: "Go to the pane before", Keys: []string{"shift+tab"}},
		{ID: GlobalZoom, Name: "Give this pane the whole screen, or put it back", Short: "zoom", Keys: []string{"z"}},
		{ID: GlobalMenu, Name: "Search every command", Short: "commands", Keys: []string{":", "ctrl+p"}},
		{ID: GlobalHelp, Name: "Show all keys", Short: "keys", Keys: []string{"?"}},
		{ID: GlobalFind, Name: "Find a symbol", Short: "find", Keys: []string{"/"}},
		{ID: GlobalPrivate, Name: "Hide or show private figures", Short: "hide", Keys: []string{"h", "f2"}, Always: true},
		{ID: GlobalBuy, Name: "Open a buy ticket for the selected symbol", Short: "buy", Keys: []string{"b"}},
		{ID: GlobalSell, Name: "Open a sell ticket for the selected symbol", Short: "sell", Keys: []string{"s"}},
		{ID: GlobalAlert, Name: "Set a price alert for the selected symbol", Short: "alert", Keys: []string{"a"}},
		{ID: GlobalWatch, Name: "Put the selected symbol in the watchlist", Keys: []string{"w"}},
		{ID: GlobalRefresh, Name: "Read everything on screen again", Keys: []string{"r"}},
		{ID: GlobalThemes, Name: "Choose a color theme", Keys: []string{"T"}},
		{ID: GlobalSwitch, Name: "Switch the server between live and sandbox", Keys: []string{"M", "f8"}, Always: true},
		{ID: GlobalScalper, Name: "Keyboard scalper for the selected symbol", Keys: []string{"K"}},
		{ID: GlobalBack, Name: "Close what is open, or dismiss the notice", Short: "close", Keys: []string{"esc"}, Always: true},
		{ID: GlobalQuit, Name: "Quit", Short: "quit", Keys: []string{"q"}},
		{ID: GlobalLeave, Name: "Quit, from anywhere", Short: "quit", Keys: []string{"ctrl+c"}, Always: true},
	}
}

// Editing lists the keys that go to Typist.Edit while a text is typed.
func Editing() []string {
	return []string{"left", "right", "home", "end", "backspace", "delete", "ctrl+a", "ctrl+e", "ctrl+u", "ctrl+w"}
}

// Forbidden lists keys that no panel may use, with the reason.
func Forbidden() map[string]string {
	return map[string]string{
		"f3":     "terminals mistake a report of the cursor position for it",
		"ctrl+z": "the program must never be suspended with an order on its way",
		"ctrl+h": "many terminals send it for backspace",
		"ctrl+i": "it is the same as tab",
		"ctrl+m": "it is the same as enter",
		"ctrl+[": "it is the same as esc",
		"ctrl+s": "some terminals stop all output on it",
		"ctrl+q": "some terminals take it for themselves",
	}
}
