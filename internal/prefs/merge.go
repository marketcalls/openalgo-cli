package prefs

import (
	"reflect"
	"slices"
)

// merge puts together what two windows have changed. mine is this window now, base
// is this window at its last save, and theirs is the file. A value that this window
// did not change comes from the file.
func merge(base, mine, theirs Prefs) Prefs {
	out := mine
	out.Watchlists = mergeLists(base.Watchlists, mine.Watchlists, theirs.Watchlists)
	shown := newer(base.List().Name, mine.List().Name, theirs.List().Name)
	out.Watchlist = max(find(out.Watchlists, shown), 0)

	out.Symbol = newer(base.Symbol, mine.Symbol, theirs.Symbol)
	out.Workspace = newer(base.Workspace, mine.Workspace, theirs.Workspace)
	out.Layouts = map[int]Layout{}
	for i := 1; i <= 9; i++ {
		if layout := newer(base.Layouts[i], mine.Layouts[i], theirs.Layouts[i]); layout != (Layout{}) {
			out.Layouts[i] = layout
		}
	}
	out.Theme = newer(base.Theme, mine.Theme, theirs.Theme)
	out.Themes = mergeItems(base.Themes, mine.Themes, theirs.Themes)
	out.Private = newer(base.Private, mine.Private, theirs.Private)
	out.Quiet = newer(base.Quiet, mine.Quiet, theirs.Quiet)
	out.Mouse = newer(base.Mouse, mine.Mouse, theirs.Mouse)
	out.Chart.Interval = newer(base.Chart.Interval, mine.Chart.Interval, theirs.Chart.Interval)
	out.Chart.Volume = newer(base.Chart.Volume, mine.Chart.Volume, theirs.Chart.Volume)
	out.Chart.Indicators = newerSlice(base.Chart.Indicators, mine.Chart.Indicators, theirs.Chart.Indicators)
	out.Chain = newer(base.Chain, mine.Chain, theirs.Chain)
	out.Channels = newerSlice(base.Channels, mine.Channels, theirs.Channels)
	out.TelegramUser = newer(base.TelegramUser, mine.TelegramUser, theirs.TelegramUser)
	return out
}

func newer[T comparable](base, mine, theirs T) T {
	if mine == base {
		return theirs
	}
	return mine
}

func newerSlice[T comparable](base, mine, theirs []T) []T {
	if slices.Equal(mine, base) {
		return theirs
	}
	return mine
}

// find returns the index of the list with this name, or -1.
func find(lists []Watchlist, name string) int {
	return slices.IndexFunc(lists, func(w Watchlist) bool { return w.Name == name })
}

// mergeLists merges the watchlists by their names. A list that one window changed
// stays even when the other one removed or renamed it: a list too many is no harm,
// and one too few is.
func mergeLists(base, mine, theirs []Watchlist) []Watchlist {
	switch {
	case reflect.DeepEqual(mine, base):
		return theirs
	case reflect.DeepEqual(theirs, base):
		return mine
	}
	get := func(lists []Watchlist, name string) (list Watchlist, there bool) {
		if i := find(lists, name); i >= 0 {
			return lists[i], true
		}
		return Watchlist{}, false
	}
	var out []Watchlist
	for _, their := range theirs {
		old, was := get(base, their.Name)
		if my, there := get(mine, their.Name); there {
			out = append(out, mergeList(old, my, their))
		} else if !was || !reflect.DeepEqual(their, old) {
			out = append(out, their)
		}
	}
	for _, my := range mine {
		old, was := get(base, my.Name)
		if find(theirs, my.Name) < 0 && (!was || !reflect.DeepEqual(my, old)) {
			out = append(out, my)
		}
	}
	if len(out) == 0 { // each window removed what the other one kept
		return mine
	}
	return out
}

func mergeList(base, mine, theirs Watchlist) Watchlist {
	mine.Sort = newer(base.Sort, mine.Sort, theirs.Sort)
	mine.Symbols = mergeItems(base.Symbols, mine.Symbols, theirs.Symbols)
	return mine
}

// mergeItems merges two lists of things that are only ever added, moved and removed.
// What one side added stays, and what one side removed goes.
func mergeItems[T comparable](base, mine, theirs []T) (out []T) {
	switch {
	case slices.Equal(mine, base):
		return theirs
	case slices.Equal(theirs, base):
		return mine
	}
	for _, item := range mine {
		if slices.Contains(theirs, item) || !slices.Contains(base, item) {
			out = append(out, item)
		}
	}
	for _, item := range theirs {
		if !slices.Contains(base, item) && !slices.Contains(out, item) {
			out = append(out, item)
		}
	}
	return out
}
