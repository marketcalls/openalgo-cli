package handover

import (
	"testing"
	"time"
)

func TestKeys(t *testing.T) {
	type press struct {
		after   time.Duration // since the change
		key     string
		repeat  bool
		ignored bool
	}
	ms := time.Millisecond
	held := func(key string, from, every, to time.Duration, repeat bool) (presses []press) {
		for at := from; at <= to; at += every {
			presses = append(presses, press{at, key, repeat, true})
		}
		return presses
	}
	tests := []struct {
		name    string
		last    string
		reports bool
		presses []press
	}{
		{"a key right after the change", "q", false, []press{{300 * ms, "x", false, true}, {1500 * ms, "x", false, false}, {1600 * ms, "x", false, false}}},
		{"the key that ended the program before, held", "q", false, append(held("q", 400*ms, 30*ms, 5*time.Second, false), press{6 * time.Second, "q", false, true}, press{8100 * ms, "q", false, false})},
		{"held with a late first repeat", "enter", false, []press{{1800 * ms, "enter", false, true}, {1830 * ms, "enter", false, true}, {3900 * ms, "enter", false, false}}},
		{"another key, held", "q", false, append(held("up", 650*ms, 40*ms, 3*time.Second, false), press{3700 * ms, "up", false, false})},
		{"another key does not wait for it", "q", false, append(held("q", 500*ms, 50*ms, 1500*ms, false), press{1550 * ms, "tab", false, false})},
		{"a repeat of a key that was never pressed here", "q", true, append(held("down", 1100*ms, 700*ms, 4*time.Second, true), press{4100 * ms, "down", false, false}, press{4600 * ms, "down", true, false})},
		{"pressed anew where the terminal reports it", "q", true, []press{{900 * ms, "q", true, true}, {1100 * ms, "q", false, false}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			began := time.Now()
			keys := After(test.last, began)
			for _, p := range test.presses {
				if why := keys.Ignore(p.key, p.repeat, test.reports, began.Add(p.after)); (why != "") != p.ignored {
					t.Errorf("%s after %v: %q", p.key, p.after, why)
				}
			}
		})
	}
	var alone *Keys
	if why := alone.Ignore("q", true, false, time.Now()); why != "" {
		t.Errorf("a program that was started by itself ignores a key: %s", why)
	}
}
