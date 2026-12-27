package tui

import (
	"strings"

	"github.com/marketcalls/openalgo-cli/internal/market"
)

// A field for a distance, such as 10 or 5%. The window that has it keeps its value and
// whether that was typed: the first key replaces a value that was there before, so that
// nobody makes 105 out of 10.

const (
	fieldRoom = 10 // characters
	noRoom    = "there is no room for a number that long"
)

// isOffset reports whether text can be part of a distance.
func isOffset(text string) bool { return text != "" && strings.Trim(text, "0123456789.%") == "" }

// erase takes the last character away.
func erase(value string) string { return value[:max(len(value)-1, 0)] }

// typeInto returns the value after a key, or what is wrong with it. room is how many
// characters the field takes.
func typeInto(value string, typed bool, text string, room int) (after, problem string) {
	if !typed && text != "%" { // which only makes 10 points 10 percent
		value = ""
	}
	if len(value)+len(text) > room {
		return "", noRoom
	}
	return value + text, ""
}

// pasteInto takes the whole text or nothing. A part of a number is another number, and an
// empty field would turn a stop off.
func pasteInto(value string, typed bool, text, example string) (after, problem string) {
	text = strings.TrimSpace(text)
	if !typed {
		value = ""
	}
	offset, err := market.ParseOffset(value + text)
	switch {
	case err != nil, !offset.IsSet(), text == "":
		return "", "nothing was pasted: only a number above zero goes here, " + example + "."
	case len(value+text) > fieldRoom:
		return "", "nothing was pasted: " + noRoom
	}
	return value + text, ""
}

// offsetBox draws the field for a distance.
func (t theme) offsetBox(value string, cursor, typed bool) string {
	return t.numberBox(value, cursor, typed, fieldRoom)
}

// numberBox draws a field with room for so many characters. With the cursor in it, a value
// that the next key replaces is marked, and another one has the cursor behind it.
func (t theme) numberBox(value string, cursor, typed bool, room int) string {
	switch {
	case !cursor:
		return "[" + left(value, room+1) + "]"
	case !typed && value != "":
		return "[" + t.pick.Render(value) + left("", room+1-len(value)) + "]"
	}
	return t.bold.Render("[" + left(value+"_", room+1) + "]")
}
