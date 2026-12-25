package tui

import (
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// border holds the characters of a frame. Thick lines mean that keys are orders,
// so the difference shows without color.
type border struct {
	h, v, tl, tr, bl, br, l, r, t, b string
}

var (
	thin  = border{"─", "│", "┌", "┐", "└", "┘", "├", "┤", "┬", "┴"}
	thick = border{"━", "┃", "┏", "┓", "┗", "┛", "┣", "┫", "┳", "┻"}
)

// mark is a text or a joint in a horizontal line, at a column counted from the
// left border.
type mark struct {
	at    int
	text  string
	style lipgloss.Style
}

// caption is a title in a line, with a space on both sides.
func caption(at int, text string, style lipgloss.Style) mark {
	return mark{at, " " + flat(text) + " ", style}
}

// rule draws a horizontal line of the frame, width cells wide with both ends. A
// mark that would cover an earlier one, or run over the end, is left out.
func rule(b border, style lipgloss.Style, first, last string, width int, marks ...mark) string {
	slices.SortStableFunc(marks, func(a, b mark) int { return a.at - b.at })
	var out strings.Builder
	out.WriteString(style.Render(first))
	at := 1
	for _, m := range marks {
		w := lipgloss.Width(m.text)
		if w == 0 || m.at < at || m.at+w > width-1 {
			continue
		}
		out.WriteString(style.Render(strings.Repeat(b.h, m.at-at)))
		out.WriteString(m.style.Render(m.text))
		at = m.at + w
	}
	out.WriteString(style.Render(strings.Repeat(b.h, max(width-1-at, 0)) + last))
	return out.String()
}

// window draws a box around lines: a title in the top line and the keys in the
// bottom one. A key that did nothing has just been pressed here, so the reason comes
// right above the keys, in the place of the empty line there may be. The messages of
// the main screen can be covered.
func (m *model) window(frame lipgloss.Style, title string, lines []string, width int, keys string) []string {
	t := m.theme
	if news := wrap(m.news(), width-4, 2); len(news) > 0 {
		if last := len(lines) - 1; last >= 0 && lines[last] == "" {
			lines = lines[:last]
		}
		for _, line := range news {
			lines = append(lines, t.warn.Render(line))
		}
	}
	out := make([]string, 0, len(lines)+2)
	out = append(out, rule(thick, frame, thick.tl, thick.tr, width, caption(2, title, t.bold)))
	side := frame.Render(thick.v)
	for _, line := range lines {
		out = append(out, side+" "+left(line, width-4)+" "+side)
	}
	return append(out, rule(thick, frame, thick.bl, thick.br, width, caption(2, keys, t.key)))
}

// escHint says what Esc does here. While scalping is on it turns that off first,
// and what is open stays open.
func (m *model) escHint(otherwise string) string {
	if m.snap.Activation.On {
		return "Esc scalping off"
	}
	return "Esc " + otherwise
}

// frameFor is the color of a frame in which keys are orders.
func (m *model) frameFor(mode trade.Mode) lipgloss.Style {
	switch mode {
	case trade.ModeLive:
		return m.theme.frameLive
	case trade.ModeSandbox:
		return m.theme.frameSandbox
	}
	return m.theme.frameOff
}

// mainFrame is the frame of the main screen: thick and in the color of the mode
// while keys are orders, thin and gray otherwise.
func (m *model) mainFrame() (border, lipgloss.Style) {
	if m.snap.Activation.On && !m.stale() {
		return thick, m.frameFor(m.snap.Mode)
	}
	return thin, m.theme.frameOff
}
