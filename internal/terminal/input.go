package terminal

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Input is one text field. It is for the Typist methods of a panel and has no
// style: the panel draws what Parts returns.
type Input struct {
	// Limit is the most characters it takes, or 0 for 100.
	Limit int
	// Number makes it a field for a number: digits and a point. Percent allows a % as
	// well.
	Number, Percent bool

	text   []rune
	cursor int
}

// What a text of several characters may look like in a field for a number. The groups
// are those this program writes: of three digits, or of two before the last three.
var (
	plainNumber   = regexp.MustCompile(`^(\d+\.?\d*|\.\d+)%?$`)
	groupedNumber = regexp.MustCompile(`^(\d{1,3}(,\d{3})+|\d{1,2}(,\d{2})*,\d{3})(\.\d*)?%?$`)
)

// String returns the text without blanks at its ends.
func (in *Input) String() string { return strings.TrimSpace(string(in.text)) }

// Set replaces the text and puts the cursor at its end.
func (in *Input) Set(text string) {
	in.text, in.cursor = nil, 0
	in.Insert(text)
}

// Insert adds text at the cursor, as far as there is room. A field for a number takes
// all of it or nothing, since a part of a number is another number. why then says what
// was wrong.
func (in *Input) Insert(text string) (why string) {
	limit := in.Limit
	if limit == 0 {
		limit = 100
	}
	more := []rune(Flat(text))
	if in.Number {
		if more, why = in.digits(strings.TrimSpace(string(more))); why != "" {
			return why
		}
		if len(in.text)+len(more) > limit {
			return "there is no room for a number that long"
		}
	}
	more = more[:max(min(len(more), limit-len(in.text)), 0)]
	in.text = slices.Insert(in.text, in.cursor, more...)
	in.cursor += len(more)
	return ""
}

// Replace puts text in the place of what is there. It leaves that as it is when it
// does not take the text.
func (in *Input) Replace(text string) (why string) {
	was := *in
	in.text, in.cursor = nil, 0
	if why = in.Insert(text); why != "" {
		*in = was
	}
	return why
}

// digits returns what a field for a number takes of a text.
func (in *Input) digits(text string) (digits []rune, why string) {
	percent := strings.Contains(text, "%")
	switch {
	case text == "":
		return nil, ""
	case len(text) == 1 && (text[0] >= '0' && text[0] <= '9' || text[0] == '.' || percent && in.Percent):
	case len([]rune(text)) == 1:
		return nil, "only digits and a point go here"
	case percent && !in.Percent, !plainNumber.MatchString(text) && !groupedNumber.MatchString(text):
		return nil, "what was pasted is not a plain number, so nothing was changed"
	}
	return []rune(strings.ReplaceAll(text, ",", "")), ""
}

// Edit handles one of the keys in Editing.
func (in *Input) Edit(key string) {
	switch key {
	case "left":
		in.cursor = max(in.cursor-1, 0)
	case "right":
		in.cursor = min(in.cursor+1, len(in.text))
	case "home", "ctrl+a":
		in.cursor = 0
	case "end", "ctrl+e":
		in.cursor = len(in.text)
	case "backspace":
		in.cut(in.cursor - 1)
	case "delete":
		in.text = slices.Delete(in.text, in.cursor, min(in.cursor+1, len(in.text)))
	case "ctrl+u":
		in.cut(0)
	case "ctrl+w":
		start := in.cursor
		for start > 0 && unicode.IsSpace(in.text[start-1]) {
			start--
		}
		for start > 0 && !unicode.IsSpace(in.text[start-1]) {
			start--
		}
		in.cut(start)
	}
}

// cut removes what is between start and the cursor.
func (in *Input) cut(start int) {
	start = max(start, 0)
	in.text = slices.Delete(in.text, start, in.cursor)
	in.cursor = start
}

// Parts returns the text before the cursor, the character under it, which is a
// blank at the end, and the text after it, together at most width characters. Draw
// the middle one in reverse, and the whole with Left.
func (in *Input) Parts(width int) (before, under, after string) {
	text := append(slices.Clone(in.text), ' ')
	from := max(in.cursor+1-max(width, 1), 0)
	to := min(from+max(width, 1), len(text))
	return string(text[from:in.cursor]), string(text[in.cursor]), string(text[in.cursor+1 : to])
}
