package chart

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
)

// The screen is built from blocks of a fixed size. A chart that is one cell too
// wide or one line too high pushes the prices and positions out of place.
func TestDrawFillsExactlyTheBlock(t *testing.T) {
	tests := []struct {
		name          string
		width, height int
		notice        string
	}{
		{"normal", 60, 12, ""},
		{"long notice", 30, 3, "the server's clock is off by half an hour, so live prices are not added to this chart"},
		{"one line", 40, 1, "loading"},
		{"tiny", 3, 2, "loading history"},
		{"wide characters", 5, 2, "読み込み中です"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := Draw(Series{Notice: tt.notice}, Options{Width: tt.width, Height: tt.height})
			lines := strings.Split(out, "\n")
			if len(lines) != tt.height {
				t.Fatalf("%d lines, want %d:\n%s", len(lines), tt.height, out)
			}
			for i, line := range lines {
				if got := lipgloss.Width(line); got != tt.width {
					t.Errorf("line %d is %d cells wide, want %d: %q", i, got, tt.width, line)
				}
			}
		})
	}
	for _, o := range []Options{{}, {Width: 10}, {Height: 10}, {Width: -1, Height: -1}} {
		if out := Draw(Series{}, o); out != "" {
			t.Errorf("Draw with no room = %q, want nothing", out)
		}
	}
}

func TestDrawShowsTheNotice(t *testing.T) {
	if out := Draw(Series{Notice: "loading history"}, Options{Width: 40, Height: 3}); !strings.Contains(out, "loading history") {
		t.Errorf("the notice is missing:\n%s", out)
	}
	if out := Draw(Series{}, Options{Width: 40, Height: 3}); !strings.Contains(out, "no candles yet") {
		t.Errorf("an empty chart must say so:\n%s", out)
	}
}
