package prefs

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/marketcalls/openalgo-cli/internal/indicator"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// errNewer is returned by decode with what it could read.
var errNewer = errors.New("a newer version of this program wrote it")

// encode is the content of the file.
func encode(p Prefs) []byte {
	var data bytes.Buffer
	to := json.NewEncoder(&data)
	to.SetIndent("", "  ")
	to.SetEscapeHTML(false) // people read and edit this file, and names can have an &
	if err := to.Encode(p); err != nil {
		panic(err) // cannot happen: every field can be written
	}
	return data.Bytes()
}

// decode reads the content of the file. lost names the fields whose value was
// there and could not be used. The error is errNewer, or the reason why nothing
// could be read.
func decode(data []byte) (p Prefs, lost []string, err error) {
	p = Default()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return p, nil, err
	}
	d := &decoder{fields: fields}
	version := Version
	take(d, "version", &version, nil)

	var lists []json.RawMessage
	take(d, "watchlists", &lists, nil)
	if len(lists) > 0 {
		p.Watchlists = nil
	}
	for _, raw := range lists {
		p.Watchlists = append(p.Watchlists, d.watchlist(raw, p.Watchlists))
	}
	take(d, "watchlist", &p.Watchlist, nil)
	p.List() // corrects the index

	take(d, "symbol", &p.Symbol, func(ref market.Ref) bool { return ref == market.Ref{} || isRef(ref) })
	take(d, "workspace", &p.Workspace, func(n int) bool { return n >= 1 && n <= 9 })
	take(d, "layouts", &p.Layouts, nil)
	var ok bool
	if p.Themes, ok = ownThemes(fields["themes"]); !ok {
		d.lost = append(d.lost, "themes")
	}
	take(d, "theme", &p.Theme, func(name string) bool { return slices.Contains(p.ThemeNames(), name) })
	take(d, "private", &p.Private, nil)
	if slices.Contains(d.lost, "private") {
		p.Private = true // rather hide too much
	}
	take(d, "quiet", &p.Quiet, nil)
	take(d, "mouse", &p.Mouse, nil)

	chart := d.part("chart")
	take(chart, "interval", &p.Chart.Interval, func(code string) bool { _, ok := market.ParseInterval(code); return ok })
	take(chart, "volume", &p.Chart.Volume, nil)
	takeAll(chart, "indicators", &p.Chart.Indicators, func(s indicator.Spec) bool { return s.Validate() == nil })
	p.Chart.Indicators = p.Chart.Indicators[:min(len(p.Chart.Indicators), MaxIndicators)]

	chain := d.part("chain")
	take(chain, "underlying", &p.Chain.Underlying, func(ref market.Ref) bool { return ref == market.Ref{} || isRef(ref) })
	take(chain, "expiry", &p.Chain.Expiry, nil)
	take(chain, "strikes", &p.Chain.Strikes, func(n int) bool { return n >= 1 && n <= 50 })
	take(chain, "all", &p.Chain.All, nil)
	take(chain, "greeks", &p.Chain.Greeks, nil)

	takeAll(d, "channels", &p.Channels, func(c trade.Channel) bool { return slices.Contains(trade.Channels(), c) })
	take(d, "telegram_user", &p.TelegramUser, nil)

	lost = slices.Concat(d.lost, chart.lost, chain.lost)
	slices.Sort(lost)
	lost = slices.Compact(lost)
	if version > Version {
		return p, lost, errNewer
	}
	return p, lost, nil
}

func isRef(ref market.Ref) bool { return ref.Exchange != "" && ref.Symbol != "" }

// watchlist reads one list. Its symbols are worth more than its name, so a list
// without a good name gets one.
func (d *decoder) watchlist(raw json.RawMessage, before []Watchlist) Watchlist {
	list := Watchlist{Name: fmt.Sprintf("List %d", len(before)+1)}
	part := &decoder{path: "watchlists."}
	if json.Unmarshal(raw, &part.fields) != nil {
		d.lost = append(d.lost, "watchlists")
		return list
	}
	take(part, "name", &list.Name, func(name string) bool {
		n := utf8.RuneCountInString(name)
		return n > 0 && n <= MaxName && !slices.ContainsFunc(before, func(w Watchlist) bool { return strings.EqualFold(w.Name, name) })
	})
	takeAll(part, "symbols", &list.Symbols, isRef)
	take(part, "sort", &list.Sort, func(s Sort) bool { return slices.Contains(sorts, s) })
	d.lost = append(d.lost, part.lost...)
	return list
}

// decoder reads the fields of one object, each by itself.
type decoder struct {
	fields map[string]json.RawMessage
	path   string // before the names in lost
	lost   []string
}

// part returns a decoder for an object inside this one.
func (d *decoder) part(name string) *decoder {
	part := &decoder{path: name + "."}
	take(d, name, &part.fields, nil)
	return part
}

// take reads one field. into keeps its value when the field is missing, null,
// of another type or not valid.
func take[T any](d *decoder, name string, into *T, valid func(T) bool) {
	raw, there := d.fields[name]
	if !there || string(raw) == "null" {
		return
	}
	var value T
	if json.Unmarshal(raw, &value) != nil || valid != nil && !valid(value) {
		d.lost = append(d.lost, d.path+name)
		return
	}
	*into = value
}

// takeAll reads a list and leaves out the elements that are not valid or there
// twice.
func takeAll[T comparable](d *decoder, name string, into *[]T, valid func(T) bool) {
	var elements []json.RawMessage
	take(d, name, &elements, nil)
	for _, raw := range elements {
		var value T
		if json.Unmarshal(raw, &value) != nil || !valid(value) {
			d.lost = append(d.lost, d.path+name)
		} else if !slices.Contains(*into, value) {
			*into = append(*into, value)
		}
	}
}
