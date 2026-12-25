package desk

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/trade"
)

var errLimited = &trade.ReadError{Failure: trade.FailureRateLimited, Message: "Rate limit exceeded."}

// clocked starts the calls and returns when each of them was let through, in
// milliseconds, in the order they went.
type clocked struct {
	mu    sync.Mutex
	start time.Time
	went  []string
}

func (c *clocked) call(p Pacer, name string, lane Lane, err error) {
	go func() {
		if p.Wait(context.Background(), lane) != nil {
			return
		}
		c.mu.Lock()
		c.went = append(c.went, fmt.Sprintf("%s@%d", name, time.Since(c.start).Milliseconds()))
		c.mu.Unlock()
		p.Done(lane, err)
	}()
	synctest.Wait()
}

func (c *clocked) want(t *testing.T, want string) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if got := strings.Join(c.went, " "); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, c := NewPacer(), &clocked{start: time.Now()}
		for i := range ReadBurst + 3 {
			c.call(p, fmt.Sprint(i), LaneScreen, nil)
		}
		c.want(t, "0@0 1@0 2@0 3@0 4@0 5@0 6@0 7@0")
		time.Sleep(time.Second)
		synctest.Wait()
		c.want(t, "0@0 1@0 2@0 3@0 4@0 5@0 6@0 7@0 8@200 9@400 10@600")
	})
}

func TestLanesGoInOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := NewPacer()
		for range ReadBurst {
			_ = p.Wait(t.Context(), LaneScreen)
			p.Done(LaneScreen, nil)
		}
		c := &clocked{start: time.Now()}
		c.call(p, "idle", LaneIdle, nil)
		c.call(p, "slow", LaneSlow, nil)
		c.call(p, "screen1", LaneScreen, nil)
		c.call(p, "screen2", LaneScreen, nil)
		c.call(p, "account", LaneAccount, nil)
		time.Sleep(2 * time.Second)
		synctest.Wait()
		c.want(t, "account@200 screen1@400 screen2@600 slow@800 idle@1000")
	})
}

// Two slow reads may be open at once, half a second apart, and the lane for what
// can wait sends one a second.
func TestSlowLanes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := NewPacer()
		start, went := time.Now(), []int64{}
		for _, lane := range []Lane{LaneSlow, LaneSlow} {
			if err := p.Wait(t.Context(), lane); err != nil {
				t.Fatal(err)
			}
			went = append(went, time.Since(start).Milliseconds())
		}
		if !slices.Equal(went, []int64{0, 500}) {
			t.Errorf("two slow reads went at %v", went)
		}
		ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
		defer stop()
		if p.Wait(ctx, LaneSlow) == nil {
			t.Error("a third slow read went out while two were open")
		}
		p.Done(LaneSlow, nil)
		if err := p.Wait(t.Context(), LaneSlow); err != nil {
			t.Error(err)
		}

		c := &clocked{start: time.Now()}
		for i := range 3 {
			c.call(p, fmt.Sprint(i), LaneIdle, nil)
		}
		time.Sleep(5 * time.Second)
		synctest.Wait()
		c.want(t, "0@0 1@1000 2@2000")
	})
}

// A refusal holds up its own lane, for at most three seconds, and no other.
func TestTooManyRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, c := NewPacer(), &clocked{start: time.Now()}
		c.call(p, "refused1", LaneScreen, errLimited)
		if got := p.SlowedUntil(); !got.Equal(c.start.Add(time.Second)) {
			t.Errorf("slowed until %v", got.Sub(c.start))
		}
		c.call(p, "refused2", LaneScreen, errLimited)
		c.call(p, "account", LaneAccount, nil)
		time.Sleep(time.Second)
		synctest.Wait()
		c.call(p, "refused3", LaneScreen, errLimited)
		time.Sleep(2 * time.Second)
		synctest.Wait()
		c.call(p, "refused4", LaneScreen, errLimited)
		time.Sleep(3 * time.Second)
		synctest.Wait()
		c.call(p, "good", LaneScreen, nil)
		time.Sleep(3 * time.Second)
		synctest.Wait()
		c.want(t, "refused1@0 account@0 refused2@1000 refused3@3000 refused4@6000 good@9000")
		if got := p.SlowedUntil(); !got.IsZero() {
			t.Errorf("a good answer ends it, but reads are still slowed until %v", got.Sub(c.start))
		}
	})
}

// Orders never wait, and take their share of what reads may use.
func TestOrdersUseTheBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := NewPacer()
		for range 100 {
			p.Order()
		}
		c := &clocked{start: time.Now()}
		c.call(p, "position", LaneAccount, nil)
		time.Sleep(time.Second)
		synctest.Wait()
		c.want(t, "position@200") // however many orders there were
	})
}

func TestWaitEndsWithItsContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := NewPacer()
		for range ReadBurst {
			_ = p.Wait(t.Context(), LaneScreen)
		}
		ctx, stop := context.WithCancel(t.Context())
		ended := make(chan error)
		go func() { ended <- p.Wait(ctx, LaneScreen) }()
		synctest.Wait()
		stop()
		if err := <-ended; err == nil {
			t.Error("Wait went on after its context")
		}
		c := &clocked{start: time.Now()}
		c.call(p, "next", LaneScreen, nil)
		time.Sleep(time.Second)
		synctest.Wait()
		c.want(t, "next@200") // the one that gave up used nothing
	})
}
