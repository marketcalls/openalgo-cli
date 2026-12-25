package e2e

import (
	"slices"
	"strings"
	"testing"

	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// refuse makes the next requests to each of these paths fail in the same way.
func (r *rig) refuse(n int, fault fakeoa.Fault, paths ...string) {
	for _, path := range paths {
		r.server.Inject(path, slices.Repeat([]fakeoa.Fault{fault}, n)...)
	}
}

// The real server refuses a wrong key on every path, so the status call that would
// end the switch is refused as well. The program stays in neither mode, sends
// nothing, and says why.
func TestSwitchWithAKeyThatIsRefusedEverywhere(t *testing.T) {
	play(t, []kase{option, sandbox}, func(r *rig) {
		r.refuse(20, fakeoa.WrongKey(), fakeoa.TogglePath, "/analyzer", "/positionbook", "/orderbook", "/ping")
		r.switchTo(other(r.kase.mode))
		r.wait(10)
		r.wantSwitching()
		const refused = "the server refused: Invalid openalgo apikey: the API key is wrong, or the broker login has ended. The mode cannot be read: Invalid openalgo apikey"
		s := r.engine.Snapshot()
		if s.Switch.Text != refused {
			r.fail("it says %q", s.Switch.Text)
		}
		if !slices.ContainsFunc(s.Messages, func(m engine.Message) bool { return m.Warning && strings.Contains(m.Text, refused) }) {
			r.fail("the messages do not say it: %+v", s.Messages)
		}
		if n := r.sent(fakeoa.TogglePath); n != 1 || r.orders() != 0 {
			r.fail("%d requests to switch and %d others were sent", n, r.orders())
		}
		r.until("the key to be taken again", func() bool { return !r.engine.Snapshot().Switch.Running })
		r.wantMode(r.kase.mode, "It did not make this switch: Invalid openalgo apikey")
	})
}

// The program is killed with a stop on a position that another program has opened,
// and started again while the positions cannot be read. It must not offer to leave
// live mode, where that stop works.
func TestSwitchBeforeThePositionsWereRead(t *testing.T) {
	play(t, []kase{option}, func(r *rig) {
		r.server.TradeElsewhere(trade.ModeLive, r.kase.ref, market.ProductNRML, trade.Buy, "65")
		r.wait(3)
		r.protect("10%", "", "")
		r.wait(1)
		r.wantStop(engine.StopWorking)
		r.crash()
		r.refuse(12, fakeoa.ErrorBefore(), "/positionbook")
		r.boot()
		s := r.engine.Snapshot()
		if s.Mode != trade.ModeLive || len(s.Positions) != 0 || !strings.Contains(s.Switch.Blocked, "it is not known yet whether "+r.kase.ref.Symbol+" is still open") {
			r.fail("mode %q, positions %+v, blocked is %q", s.Mode, s.Positions, s.Switch.Blocked)
		}
		r.send(engine.SwitchMode{To: trade.ModeSandbox})
		r.wait(1)
		if r.sent(fakeoa.TogglePath) != 0 || r.server.Mode() != trade.ModeLive {
			r.fail("the server was asked to switch")
		}
		r.until("the positions to be read", func() bool { return len(r.engine.Snapshot().Positions) == 1 })
		r.wait(1)
		r.wantStop(engine.StopWorking)
		if why := r.engine.Snapshot().Switch.Blocked; !strings.Contains(why, "its stop runs only here") {
			r.fail("blocked is %q", why)
		}
	})
}
