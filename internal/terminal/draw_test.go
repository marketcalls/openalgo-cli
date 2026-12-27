package terminal

import (
	"strings"
	"testing"
	"time"
)

// When a fault in this program stops the part that reads prices, the clock goes on and
// the last figures stay. They must not look like those of now.
func TestFiguresThatStandStill(t *testing.T) {
	for _, size := range [][2]int{{200, 60}, {120, 40}, {80, 24}} {
		inRig(t, size[0], size[1], nil, func(r *rig) {
			first := func() string { return r.line(0) }
			r.wait(10 * time.Second)
			if strings.Contains(first(), "stopped") || !strings.Contains(first(), "LIVE") {
				t.Fatalf("at %v the first line of a program that works is %q", size, first())
			}
			last := time.Now().Add(-2 * time.Second)
			r.host.frame.Desk.At, r.host.frame.Desk.Server.ModeAt = last, last
			r.wait(500 * time.Millisecond)
			if strings.Contains(first(), "stopped") {
				t.Errorf("at %v a slow moment is taken for a fault: %q", size, first())
			}
			r.wait(2 * time.Second)
			line := first()
			if !strings.Contains(line, "the figures have stopped, 4s old") || strings.Contains(line, "prices live") {
				t.Errorf("at %v the first line is %q", size, line)
			}
			if strings.Contains(line, "P&L") && !strings.Contains(line, "INR old") {
				t.Errorf("at %v the profit does not look old: %q", size, line)
			}
			r.has("1,500.00 13s") // the price in the watchlist has an age
			if size[0] == 200 {
				r.has("NSE:ABC  13s ago", "price from 13s ago") // depth and chart
			}
			r.wait(10 * time.Minute)
			r.has("the figures have stopped, 10m old", "MODE UNKNOWN")

			r.host.frame.Desk.At, r.host.frame.Desk.Server.ModeAt = time.Now(), time.Now()
			r.wait(time.Second)
			r.has(" LIVE ")
			r.hasNot("have stopped", "13s", "10m")
		})
	}
}
