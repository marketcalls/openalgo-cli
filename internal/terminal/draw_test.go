package terminal

import (
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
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
				r.has("NSE:ABC  from 13s ago", "price from 13s ago") // depth and chart
			}
			r.wait(10 * time.Minute)
			r.has("the figures have stopped, 10m old", "MODE UNKNOWN")

			r.host.frame.Desk.At, r.host.frame.Desk.Server.ModeAt = time.Now(), time.Now()
			r.wait(time.Second)
			r.has(" LIVE ")
			r.hasNot("have stopped", "MODE UNKNOWN", "INR old")
		})
	}
}

// Nothing is broken when an instrument does not trade for a while. But who trades by its
// price has to know how old that is.
func TestAgeOfAQuietPrice(t *testing.T) {
	captionOf := func(id PanelID) func(f Frame) string {
		return func(f Frame) string { return panelOf(t, id).(Captioned).Caption(f) }
	}
	chain := func(f Frame) string { return panelOf(t, PanelChain).View(f) }
	for _, test := range []struct {
		name string
		show func(f Frame) string
		ref  market.Ref
		says string
	}{
		{"depth", captionOf(PanelDepth), sampleStock, "NSE:ABC  from 40s ago"},
		{"chart", captionOf(PanelChart), sampleStock, "price from 40s ago"},
		{"chain", chain, sampleCall, "ask 101.55  from 40s ago"},
	} {
		f := sampleFrame(100, 30, false)
		quiet := func(age time.Duration) string {
			price, depth := f.Desk.Prices[test.ref], f.Desk.Depth[test.ref]
			price.At, depth.At = sampleTime.Add(-age), sampleTime.Add(-age)
			f.Desk.Prices[test.ref], f.Desk.Depth[test.ref] = price, depth
			return test.show(f)
		}
		lacks(t, quiet(12*time.Second), "from 12s ago")
		wants(t, quiet(40*time.Second), test.says)
		f.Desk.Markets = map[string]market.MarketState{test.ref.Exchange: market.MarketClosed}
		lacks(t, quiet(40*time.Second), "from 40s ago") // it is the last price of the day
	}
}
