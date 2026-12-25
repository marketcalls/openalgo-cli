package prefs

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/marketcalls/openalgo-cli/internal/savefile"
)

// What follows is for the scalper. It takes its theme from the file of the terminal and
// keeps nothing else there, so it never repairs the file nor moves it away: somebody
// would lose watchlists because of a color.

// Read returns the preferences and changes nothing on the disk. What is missing or cannot
// be read has the value of Default. problem says why the theme is not the one in the file,
// or is "".
func Read(path string) (p Prefs, problem string) {
	data, err := savefile.Read(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Default(), ""
	}
	var lost []string
	if err == nil {
		p, lost, err = decode(data)
	}
	switch {
	case err != nil && !errors.Is(err, errNewer):
		return Default(), fmt.Sprintf("%s could not be read (%s), so the colors are the standard ones.", filepath.Base(path), savefile.Reason(err))
	case slices.Contains(lost, "theme"):
		problem = fmt.Sprintf("The theme named in %s does not exist, so the colors are the standard ones.", filepath.Base(path))
	}
	return p, problem
}

// SaveTheme writes which theme is in use and leaves every other byte of the file as it is,
// also what another window has written a moment ago and what this program does not know. It
// does not touch a file in which something cannot be read. It waits for the disk.
func SaveTheme(path, name string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return errors.New(savefile.Reason(err))
	}
	err := savefile.Change(path, func(old []byte) ([]byte, error) {
		p := Default()
		if old != nil {
			var lost []string
			var err error
			p, lost, err = decode(old)
			lost = slices.DeleteFunc(lost, func(field string) bool { return field == "theme" })
			switch {
			case err != nil:
				return nil, err
			case len(lost) > 0:
				return nil, fmt.Errorf("something in it cannot be read: %s", strings.Join(lost, ", "))
			}
		}
		if !slices.Contains(p.ThemeNames(), name) {
			return nil, fmt.Errorf("it has no theme %q any more", name)
		}
		if old == nil {
			p.Theme = name
			return encode(p), nil
		}
		return withTheme(old, name)
	})
	if err != nil {
		return fmt.Errorf("%s: %s", filepath.Base(path), savefile.Reason(err))
	}
	return nil
}

// withTheme returns the content of a file with another theme in it and nothing else changed.
// decode must have read the content before.
func withTheme(content []byte, name string) ([]byte, error) {
	var value bytes.Buffer
	to := json.NewEncoder(&value)
	to.SetEscapeHTML(false) // as in encode
	if err := to.Encode(name); err != nil {
		return nil, err
	}
	theme := bytes.TrimSpace(value.Bytes())

	d := json.NewDecoder(bytes.NewReader(content))
	if first, err := d.Token(); err != nil {
		return nil, err
	} else if first != json.Delim('{') { // null, which has nothing to keep
		return slices.Concat([]byte("{\"theme\": "), theme, []byte("}\n")), nil
	}
	from := int(d.InputOffset())
	end, before, after := from, "\n  \"theme\": ", ","
	if !d.More() {
		after = "\n"
	}
	for d.More() {
		field, err := d.Token()
		if err != nil {
			return nil, err
		}
		var old json.RawMessage
		if err := d.Decode(&old); err != nil {
			return nil, err
		}
		if field == "theme" { // of two, decode takes the last one
			end = int(d.InputOffset())
			from, before, after = end-len(old), "", ""
		}
	}
	return slices.Concat(content[:from], []byte(before), theme, []byte(after), content[end:]), nil
}
