package tui

import (
	"strings"
	"unicode"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// flat makes one plain line of a text that may come from the server. A newline in
// it would break the screen, and a control sequence would reach the terminal.
func flat(text string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r):
			return ' '
		case unicode.Is(unicode.Cf, r): // invisible, or turns the direction round
			return -1
		}
		return r
	}, ansi.Strip(text))
}

// asciiSigns replaces what a terminal without line characters cannot draw. Thick lines
// stay different from thin ones, since they mean that keys are orders.
var asciiSigns = strings.NewReplacer(
	"─", "-", "│", "|", "┌", "+", "┐", "+", "└", "+", "┘", "+", "├", "+", "┤", "+", "┬", "+", "┴", "+",
	"━", "=", "┃", "#", "┏", "#", "┓", "#", "┗", "#", "┛", "#", "┣", "#", "┫", "#", "┳", "#", "┻", "#",
	"█", "#", "░", ".", "…", ".",
)

// plain makes a page fit for a terminal that knows only ASCII.
func (m *model) plain(page string) string {
	if m.ascii {
		return asciiSigns.Replace(page)
	}
	return page
}

// left writes text in exactly width cells, cut with an ellipsis when it is too
// long. The text may contain styles.
func left(text string, width int) string {
	width = max(width, 0)
	if over := lipgloss.Width(text) - width; over > 0 {
		text = ansi.Truncate(text, width, "…")
	}
	return text + strings.Repeat(" ", max(width-lipgloss.Width(text), 0))
}

// right writes a number at the right end of width cells. A number that does not
// fit becomes a row of #, since a number cut short looks like another number.
func right(number string, width int) string {
	width = max(width, 0)
	n := lipgloss.Width(number)
	if n > width {
		return strings.Repeat("#", width)
	}
	return strings.Repeat(" ", width-n) + number
}

// widest returns the width of the widest number, or least when that is more.
func widest(least int, numbers ...string) int {
	for _, n := range numbers {
		least = max(least, lipgloss.Width(n))
	}
	return least
}

// center writes text in the middle of width cells.
func center(text string, width int) string {
	space := max(width-lipgloss.Width(text), 0)
	return left(strings.Repeat(" ", space/2)+text, width)
}

// between writes one text at the left and one at the right end of width cells.
// When there is no room for both, the left one is cut.
func between(l, r string, width int) string {
	room := width - lipgloss.Width(r)
	if room <= 0 {
		return left(r, width)
	}
	return left(l, room) + r
}

// wrap breaks plain text into lines of at most width cells, at most limit of them. The
// last one ends in an ellipsis when there is more.
func wrap(text string, width, limit int) []string {
	if text == "" || width <= 0 || limit <= 0 {
		return nil
	}
	lines := strings.Split(ansi.Wrap(flat(text), width, ""), "\n")
	if len(lines) > limit {
		lines = lines[:limit]
		lines[limit-1] = left(lines[limit-1]+" …", width)
		if last := lines[limit-1]; !strings.Contains(last, "…") {
			lines[limit-1] = ansi.Truncate(last, width-1, "") + "…"
		}
	}
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " ")
	}
	return lines
}

// place draws a box over a page, both made of whole lines.
func place(page, box []string, top, column int) []string {
	out := append([]string(nil), page...)
	for i, line := range box {
		if y := top + i; y >= 0 && y < len(out) {
			under := out[y]
			end := column + lipgloss.Width(line)
			out[y] = ansi.Cut(under, 0, column) + line + ansi.Cut(under, end, lipgloss.Width(under))
		}
	}
	return out
}
