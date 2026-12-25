package tui

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestCells(t *testing.T) {
	tests := []struct{ name, got, want string }{
		{"left pads", left("ab", 4), "ab  "},
		{"left cuts", left("abcdef", 4), "abc…"},
		{"left with no room", left("ab", -1), ""},
		{"right pads", right("12.5", 6), "  12.5"},
		{"a number is never cut", right("112.35", 5), "#####"},
		{"center", center("ab", 5), " ab  "},
		{"between", between("ab", "cd", 6), "ab  cd"},
		{"between cuts the left one", between("abcdef", "cd", 6), "abc…cd"},
	}
	for _, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, tt.got, tt.want)
		}
	}
}

func TestWrap(t *testing.T) {
	if got := wrap("one two three four", 9, 5); strings.Join(got, "|") != "one two|three|four" {
		t.Errorf("%q", got)
	}
	got := wrap("one two three four", 9, 2)
	if len(got) != 2 || !strings.HasSuffix(got[1], "…") || lipgloss.Width(got[1]) > 9 {
		t.Errorf("a text that was cut must show it: %q", got)
	}
	if wrap("", 9, 2) != nil {
		t.Error("nothing is no lines")
	}
}

func TestPlaceKeepsWhatIsAround(t *testing.T) {
	red := lipgloss.NewStyle().Foreground(lipgloss.Color("#FF0000"))
	page := []string{red.Render("aaaaaaaa"), "bbbbbbbb", "cccccccc"}
	got := place(page, []string{"[xx]", "[yy]"}, 1, 2)
	if plain := ansi.Strip(strings.Join(got, "\n")); plain != "aaaaaaaa\nbb[xx]bb\ncc[yy]cc" {
		t.Errorf("%q", plain)
	}
	got = place(page, []string{"[xx]"}, 0, 2)
	if plain := ansi.Strip(got[0]); plain != "aa[xx]aa" || !strings.Contains(got[0], "\x1b[") {
		t.Errorf("%q", got[0])
	}
	if page[1] != "bbbbbbbb" {
		t.Error("the page itself must not change")
	}
}
