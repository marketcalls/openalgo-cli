// Package prefs keeps what the trader has set up in the terminal: watchlists, the
// theme, the open workspace, and how charts and chains are shown. It also has the
// colors of the themes.
//
// It reads and writes one file, <config>/terminal/prefs.json. It holds no figure
// of the account and never the API key. It does not depend on the key either: a
// new key keeps the watchlists.
//
// Two terminals may be open at once. What both have in common is the watchlists;
// everything else, such as the symbol and the privacy switch, belongs to each
// window, and the next start takes it from the one that changed it last.
package prefs

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/marketcalls/openalgo-cli/internal/indicator"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// Store holds the preferences. Open makes one. All methods are safe to call from
// any goroutine, and only Close waits for the disk.
type Store interface {
	// Get returns the preferences as they are now. Never change what is behind its
	// slices.
	Get() Prefs
	// Update changes a copy, puts it in place at once, and saves it within half a
	// second in the background. Before it writes it reads the file again and applies
	// the changes to that, so that two open windows do not undo each other. An error
	// from change leaves everything as it was and is returned. change must not call
	// the Store.
	Update(change func(*Prefs) error) error
	// Problem is why the file could not be read or written, or "". The terminal
	// goes on with what it has. The text names files but no folder, so it holds
	// nothing private.
	Problem() string
	// Close saves what is not saved yet.
	Close() error
}

// Version is the format of the file. One with a higher version is left alone: it
// is read as far as possible and not written.
const Version = 1

// Prefs is everything in the file. Fields that are missing or no longer valid get
// the value of Default when it is read; one bad value never costs the others.
type Prefs struct {
	Version int `json:"version"`
	// Watchlists is never empty.
	Watchlists []Watchlist `json:"watchlists"`
	// Watchlist is the index of the one on screen.
	Watchlist int `json:"watchlist"`
	// Symbol is what charts, depth and tickets are about.
	Symbol    market.Ref `json:"symbol"`
	Workspace int        `json:"workspace"` // its number key, from 1
	// Layouts says how the panes of a workspace were left, by its number key. One
	// that is missing is shown as it comes. The map is never nil inside Update.
	Layouts map[int]Layout `json:"layouts"`
	Theme   string         `json:"theme"` // a name from ThemeNames
	// Themes are the user's own. Nothing in the program writes them: the user does, in
	// the file.
	Themes []OwnTheme `json:"themes"`
	// Private is the privacy switch. It is saved so that a restart in the middle of
	// a recording does not show what was hidden.
	Private bool `json:"private"`
	// Quiet turns the sound of alerts off. Their notices stay.
	Quiet bool `json:"quiet"`
	// Mouse is false when clicks should select text and not panes.
	Mouse bool  `json:"mouse"`
	Chart Chart `json:"chart"`
	Chain Chain `json:"chain"`
	// Channels are the services a new alert is sent to unless changed.
	Channels []trade.Channel `json:"channels"`
	// TelegramUser is the OpenAlgo user whose telegram is linked, or "". The server
	// asks for it with each message. It is private.
	TelegramUser string `json:"telegram_user"`
}

// Layout is how the panes of one workspace were left.
type Layout struct {
	Focus  string `json:"focus"`  // the terminal.PanelID with the focus, or "" for the first
	Zoomed bool   `json:"zoomed"` // that pane has the whole screen
}

// Chart is how charts are shown.
type Chart struct {
	Interval   string           `json:"interval"` // the server's code
	Volume     bool             `json:"volume"`
	Indicators []indicator.Spec `json:"indicators"` // at most MaxIndicators
}

// Chain is which option chain is shown, and how.
type Chain struct {
	Underlying market.Ref `json:"underlying"` // see desk.ChainNeed; change it with Show
	// Expiry is the one that the trader chose, or zero for the nearest. The desk shows
	// the nearest one as well once this one has passed.
	Expiry  market.Date `json:"expiry"`
	Strikes int         `json:"strikes"` // on each side, from 1 to 50
	// All shows every strike that the expiry has. Strikes stays beside it, so that a
	// version of this program that does not know All shows those.
	All    bool `json:"all"`
	Greeks bool `json:"greeks"` // show them instead of bid and ask
}

// Show makes another underlying the one on screen, at its nearest expiry.
func (c *Chain) Show(underlying market.Ref) {
	if c.Underlying != underlying {
		c.Underlying, c.Expiry = underlying, market.Date{}
	}
}

// Watchlist is a named list of instruments.
type Watchlist struct {
	Name    string       `json:"name"`
	Symbols []market.Ref `json:"symbols"`
	Sort    Sort         `json:"sort"`
}

// Sort is the order of the rows. It never changes the saved order.
type Sort string

const (
	SortOwn    Sort = "" // as the trader put them
	SortName   Sort = "name"
	SortChange Sort = "change" // the highest percent first
	SortVolume Sort = "volume" // the highest first
)

// sorts is every order, as the sort key goes through them.
var sorts = []Sort{SortOwn, SortName, SortChange, SortVolume}

// Next returns the order that the sort key changes to.
func (s Sort) Next() Sort { return sorts[(slices.Index(sorts, s)+1)%len(sorts)] }

// The limits. They keep every list short enough to read and to subscribe.
const (
	MaxWatchlists = 20
	MaxSymbols    = 100
	MaxName       = 20 // characters
	MaxIndicators = 4
)

// Default returns the preferences of a first start. The watchlist is empty: the
// program knows no symbol that every server has.
func Default() Prefs {
	return Prefs{
		Version:    Version,
		Watchlists: []Watchlist{{Name: "Watchlist"}},
		Workspace:  1,
		Layouts:    map[int]Layout{},
		Theme:      ThemeStandard,
		Mouse:      true,
		Chart:      Chart{Interval: "5m", Volume: true},
		Chain:      Chain{Strikes: 10},
	}
}

// Why a watchlist cannot be changed. The texts are for the trader.
var (
	ErrThere     = errors.New("it is in this list already")
	ErrFull      = fmt.Errorf("a list holds at most %d symbols", MaxSymbols)
	ErrManyLists = fmt.Errorf("there can be at most %d lists", MaxWatchlists)
	ErrLastList  = errors.New("the last list cannot be removed")
	ErrName      = fmt.Errorf("a name has 1 to %d characters and is used once", MaxName)
)

// List returns the watchlist on screen, to change it inside Store.Update.
func (p *Prefs) List() *Watchlist {
	p.Watchlist = min(max(p.Watchlist, 0), len(p.Watchlists)-1)
	return &p.Watchlists[p.Watchlist]
}

// AddList adds an empty watchlist at the end and shows it.
func (p *Prefs) AddList(name string) error {
	if len(p.Watchlists) >= MaxWatchlists {
		return ErrManyLists
	}
	p.Watchlists = append(p.Watchlists, Watchlist{})
	previous := p.Watchlist
	p.Watchlist = len(p.Watchlists) - 1
	if err := p.Rename(name); err != nil {
		p.Watchlists, p.Watchlist = p.Watchlists[:p.Watchlist], previous
		return err
	}
	return nil
}

// Rename names the watchlist on screen.
func (p *Prefs) Rename(name string) error {
	list := p.List()
	name = strings.TrimSpace(name)
	used := slices.IndexFunc(p.Watchlists, func(w Watchlist) bool { return strings.EqualFold(w.Name, name) })
	if n := utf8.RuneCountInString(name); n == 0 || n > MaxName || used >= 0 && used != p.Watchlist {
		return ErrName
	}
	list.Name = name
	return nil
}

// RemoveList removes the watchlist on screen with everything in it, and shows the
// one before.
func (p *Prefs) RemoveList() error {
	if len(p.Watchlists) < 2 {
		return ErrLastList
	}
	p.List() // corrects the index
	p.Watchlists = slices.Delete(p.Watchlists, p.Watchlist, p.Watchlist+1)
	p.Watchlist = max(p.Watchlist-1, 0)
	return nil
}

// Add puts an instrument at the end.
func (w *Watchlist) Add(ref market.Ref) error {
	switch {
	case slices.Contains(w.Symbols, ref):
		return ErrThere
	case len(w.Symbols) >= MaxSymbols:
		return ErrFull
	}
	w.Symbols = append(w.Symbols, ref)
	return nil
}

// Remove takes an instrument out. One that is not there changes nothing.
func (w *Watchlist) Remove(ref market.Ref) {
	w.Symbols = slices.DeleteFunc(w.Symbols, func(r market.Ref) bool { return r == ref })
}

// Move moves an instrument by so many rows, up when negative, and stops at the
// ends.
func (w *Watchlist) Move(ref market.Ref, by int) {
	from := slices.Index(w.Symbols, ref)
	if from < 0 {
		return
	}
	to := min(max(from+by, 0), len(w.Symbols)-1)
	w.Symbols = slices.Insert(slices.Delete(w.Symbols, from, from+1), to, ref)
}

// Clone returns a copy that shares nothing.
func (p Prefs) Clone() Prefs {
	p.Watchlists = slices.Clone(p.Watchlists)
	for i := range p.Watchlists {
		p.Watchlists[i].Symbols = slices.Clone(p.Watchlists[i].Symbols)
	}
	p.Chart.Indicators = slices.Clone(p.Chart.Indicators)
	p.Channels = slices.Clone(p.Channels)
	p.Themes = slices.Clone(p.Themes)
	layouts := make(map[int]Layout, len(p.Layouts))
	maps.Copy(layouts, p.Layouts)
	p.Layouts = layouts
	return p
}

// Redacted returns a copy without what is private, to draw from while the privacy
// switch is on. TelegramUser is then "hidden", or still "" when there is none.
func (p Prefs) Redacted() Prefs {
	if p.TelegramUser != "" {
		p.TelegramUser = "hidden"
	}
	return p
}
