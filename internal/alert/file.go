package alert

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

// version is the format of the file. One with a higher version is read as far as
// possible and not written.
const version = 1

var errNewer = errors.New("a newer version of this program wrote it")

func encode(list []Alert) []byte {
	if list == nil {
		list = []Alert{}
	}
	data, err := json.MarshalIndent(struct {
		Version int     `json:"version"`
		Alerts  []Alert `json:"alerts"`
	}{version, list}, "", "  ")
	if err != nil {
		panic(err) // cannot happen: every field can be written
	}
	return append(data, '\n')
}

// decode reads the content of the file. lost is how many alerts in it could not be
// used. The error is errNewer, or the reason why nothing could be read.
func decode(data []byte) (list []Alert, lost int, err error) {
	var file struct {
		Version int               `json:"version"`
		Alerts  []json.RawMessage `json:"alerts"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, 0, err
	}
	if file.Version < 1 {
		return nil, 0, errors.New("it has no format number")
	}
	for _, raw := range file.Alerts {
		var a Alert
		taken := func(other Alert) bool { return other.ID == a.ID }
		if json.Unmarshal(raw, &a) != nil || a.ID == "" || slices.ContainsFunc(list, taken) ||
			a.State != Waiting && a.State != Rang || a.settle() != nil {
			lost++
			continue
		}
		list = append(list, a)
	}
	sortNewest(list)
	if file.Version > version {
		return list, lost, errNewer
	}
	return list, lost, nil
}

func sortNewest(list []Alert) {
	slices.SortStableFunc(list, func(a, b Alert) int {
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
}

// same compares two alerts as they are saved. Two equal decimals or times can be
// different in memory.
func same(a, b Alert) bool { return string(encode([]Alert{a})) == string(encode([]Alert{b})) }

func sameList(a, b []Alert) bool { return string(encode(a)) == string(encode(b)) }

// merge puts together what two windows have changed. mine is this window now, base
// is this window at its last save, and theirs is the file.
func merge(base, mine, theirs []Alert) []Alert {
	get := func(list []Alert, id string) (Alert, bool) {
		if i := slices.IndexFunc(list, func(a Alert) bool { return a.ID == id }); i >= 0 {
			return list[i], true
		}
		return Alert{}, false
	}
	var out []Alert
	for _, my := range mine {
		old, was := get(base, my.ID)
		their, there := get(theirs, my.ID)
		if there {
			out = append(out, join(old, my, their))
		} else if !was {
			out = append(out, my)
		} // else the other window removed it
	}
	for _, their := range theirs {
		_, was := get(base, their.ID)
		_, there := get(mine, their.ID)
		if !was && !there {
			out = append(out, their)
		}
	}
	sortNewest(out)
	return out
}

// join merges one alert that both windows have.
func join(base, mine, theirs Alert) Alert {
	switch {
	case theirs.Rings > mine.Rings || same(mine, base):
		return theirs
	case mine.Rings > theirs.Rings || same(theirs, base):
		return mine
	}
	if mine.Rings != base.Rings { // it rang in both, with a new notice and new messages
		base.Seen, base.Deliveries = false, nil
	}
	out := theirs
	if state(mine) != state(base) {
		out.State, out.Heading, out.Direction = mine.State, mine.Heading, mine.Direction
		out.Level, out.Base, out.RangAt, out.RangPrice = mine.Level, mine.Base, mine.RangAt, mine.RangPrice
	}
	if mine.Seen != base.Seen {
		out.Seen = mine.Seen
	}
	if !slices.Equal(mine.Deliveries, base.Deliveries) {
		out.Deliveries = mine.Deliveries
	}
	return out
}

// state is what changes when an alert rings or is armed again.
func state(a Alert) string {
	return fmt.Sprint(a.State, a.Heading, a.Direction, a.Level, a.Base, a.RangAt.UnixNano(), a.RangPrice)
}

// saved is a time without its zone and without the clock that only counts inside
// this program, so that it is the same after it was saved.
func saved(at time.Time) time.Time { return at.Round(0).UTC() }
