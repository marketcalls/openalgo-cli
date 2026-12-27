package e2e

import (
	"testing"

	"github.com/marketcalls/openalgo-cli/internal/engine"
)

// The loss reaches the limit of the day. No entry leaves from the first moment, and none for
// the rest of the day, also after a crash. The position and its stop stay, and x closes it.
func TestLossLimit(t *testing.T) {
	amounts := map[kase]string{option: "195", sandbox: "195", stock: "300", perpetual: "5.7", coin: "240"} // a fall of 3%
	play(t, everywhere, func(r *rig) {
		r.open()
		limit := r.engine.Snapshot().Limit
		r.send(engine.SetLimit{Mode: r.kase.mode, Amount: dec(amounts[r.kase]), Currency: limit.Currency})
		r.wait(2)
		r.wantLimit(engine.LimitCounting)
		r.move("0.95")
		r.wait(1)
		r.wantLimit(engine.LimitChecking)
		r.buy()
		r.wait(1)
		r.wantMessage("may be reached, checking")
		r.wantHeld(r.kase.size)

		r.wait(10)
		r.wantLimit(engine.LimitLocked)
		r.wantOff(engine.OffLossLimit)
		r.wantAlarm(engine.AlarmLossLimit)
		r.wantStop(engine.StopWorking)
		r.wantHeld(r.kase.size)

		r.crash()
		r.wait(5)
		r.boot()
		r.wait(10)
		r.wantLimit(engine.LimitLocked)
		r.send(engine.TurnOn{Setup: r.engine.Snapshot().Setup.Number})
		r.wait(1)
		if r.engine.Snapshot().Activation.On {
			r.fail("scalping is on")
		}
		r.wantStop(engine.StopWorking)
		r.close()
		r.wait(10)
		r.wantHeld("0")
		r.wantLimit(engine.LimitLocked)
		r.wantNoAlarm()
	})
}

func (r *rig) wantLimit(state engine.LimitState) {
	r.t.Helper()
	if limit := r.engine.Snapshot().Limit; limit.State != state {
		r.fail("the loss limit is %+v, want %v", limit, state)
	}
}
