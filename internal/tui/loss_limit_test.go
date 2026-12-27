package tui

import (
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

const lossTitle = "LOSS LIMIT OF THE DAY"

// byHand types an amount as a hand does, and Enter soon after the last key.
func byHand(text string) (steps []any) {
	for _, r := range text {
		steps = append(steps, string(r), 150*ms)
	}
	return append(steps, enter)
}

// The window for the loss limit: when it opens, what goes into the field, and what is sent.
func TestLossLimitWindow(t *testing.T) {
	const pause = 500 * ms
	set := withLoss(offScene(), engine.LimitCounting, "3120")
	live := withLoss(optionsScene(), engine.LimitCounting, "3120")
	locked := withLoss(offScene(), engine.LimitLocked, "5010")
	erased := times(4, backspace, 50*ms)
	for _, test := range []struct {
		name  string
		snap  engine.Snapshot
		steps []any
		want  []string
		shows string // on screen at the end; when empty no window is open
	}{
		{"opened and left", offScene(), join("l", pause, esc, pause), nil, ""},
		{"set", offScene(), join("l", pause, typed("5000"), enter, pause), []string{"limit the loss to 5000 INR in sandbox"}, ""},
		{"set with scalping on", optionsScene(), join("l", pause, typed("5000.50"), enter, pause), []string{"limit the loss to 5000.5 INR in live"}, ""},
		{"Esc turns scalping off first", live, join("l", pause, esc, pause), []string{offByTrader}, lossTitle},
		{"arrows do not trade in it", live, join("l", pause, up, 3*time.Second, right_, pause), nil, lossTitle},
		{"typed over the old one", set, join("l", pause, byHand("4000"), pause), []string{"limit the loss to 4000 INR in sandbox"}, ""},
		{"corrected", set, join("l", pause, backspace, 50*ms, backspace, 50*ms, backspace, 50*ms, backspace, 50*ms, byHand("4500"), pause), []string{"limit the loss to 4500 INR in sandbox"}, ""},
		{"the same amount", set, join("l", pause, enter, pause), []string{"limit the loss to 5000 INR in sandbox"}, ""},
		{"pasted", offScene(), join("l", pause, pasteOn+" 2500\n"+pasteOff, pause, enter, pause), []string{"limit the loss to 2500 INR in sandbox"}, ""},

		{"nothing typed", offScene(), join("l", pause, enter, pause), nil, "Type an amount first"},
		{"zero", offScene(), join("l", pause, typed("0"), enter, pause), nil, "above zero"},
		{"two points", offScene(), join("l", pause, typed("1.2.3"), enter, pause), nil, "above zero"},
		{"a percentage", offScene(), join("l", pause, typed("5%"), pause), nil, "Digits only, such as 5000"},
		{"a comma", offScene(), join("l", pause, typed("5,"), pause), nil, "Digits only, such as 5000"},
		{"a letter", offScene(), join("l", pause, typed("5k"), pause), nil, "Digits only, such as 5000"},
		{"thirteen characters", offScene(), join("l", pause, typed("1234567890123"), pause), nil, "There is no room for a number that long"},
		{"a paste that is no amount", set, join("l", pause, pasteOn+"5,000"+pasteOff, pause), nil, "Nothing was pasted"},
		{"a paste that is too long", set, join("l", pause, pasteOn+"1234567890123"+pasteOff, pause), nil, "Nothing was pasted"},
		{"an early Enter", offScene(), join("l", 50*ms, typed("5"), enter, pause), nil, lossTitle},
		{"an Enter in the first moment", set, join("l", 50*ms, enter, pause), nil, lossTitle},
		{"a held Enter from the main screen", set, join("l", 350*ms, times(20, enter, 33*ms), pause), []string{"limit the loss to 5000 INR in sandbox"}, ""},

		{"lost already, without y", set, join("l", pause, typed("3000"), pause, enter, pause), nil, "press y first"},
		{"lost already", set, join("l", pause, typed("3000"), pause, "y", pause, enter, pause), []string{"limit the loss to 3000 INR in sandbox, lock now"}, ""},
		{"lost already, another amount after y", set, join("l", pause, typed("300"), pause, "y", pause, typed("0"), pause, enter, pause), nil, "press y first"},
		{"removed", set, join("l", pause, erased, pause, "y", pause, enter, pause), []string{"remove the limit in sandbox"}, ""},
		{"not removed without y", set, join("l", pause, erased, pause, enter, pause), nil, "press y first"},
		{"not removed with an Enter right after y", set, join("l", pause, erased, pause, "y", 50*ms, enter, pause), nil, "Press Enter to do it."},

		{"raised with scalping on", live, join("l", pause, byHand("8000"), pause), nil, "press Esc first"},
		{"raised", set, join("l", pause, byHand("8000"), pause), []string{"raise to 8000 in sandbox after wait 0"}, "RAISE THE LOSS LIMIT?"},
		{"raised below the loss", locked, join("l", pause, byHand("5005"), pause), nil, "You have lost that much today already."},
		{"Enter before the time is over", set, join("l", pause, byHand("8000"), 1500*ms, enter, pause), []string{"raise to 8000 in sandbox after wait 0"}, "nothing has changed yet"},
		{"left while it waits", set, join("l", pause, byHand("8000"), 1500*ms, esc, pause), []string{"raise to 8000 in sandbox after wait 0", "DropRaise"}, ""},

		{"with Caps Lock", offScene(), join("L", pause), nil, ""},
		{"in the search box", offScene(), join("/", pause, typed("nifl"), pause), []string{"search NIFL"}, "> NIFL"},
		{"held", offScene(), join(times(20, "l", 33*ms), pause), nil, lossTitle},
		{"x closes meanwhile", withPosition(set), join("l", pause, "x", pause), []string{"close NIFTY29DEC2624500CE"}, lossTitle},
		{"h halves meanwhile", withPosition(set), join("l", pause, "h", pause), []string{"half NIFTY29DEC2624500CE"}, lossTitle},
		{"F6 closes meanwhile", withPosition(set), join("l", pause, f6, pause), []string{"close all"}, lossTitle},
		{"F7 cancels meanwhile", set, join("l", pause, f7, pause), []string{"cancel all"}, lossTitle},

		{"from the turn-on window", offScene(), join("a", pause, "l", pause), nil, lossTitle},
		{"and back with Esc", offScene(), join("a", pause, "l", pause, esc, pause), nil, "TURN ON KEYBOARD SCALPING?"},
		{"and back with Enter", offScene(), join("a", pause, "l", pause, typed("5000"), enter, 2*time.Second), []string{"limit the loss to 5000 INR in sandbox"}, "TURN ON KEYBOARD SCALPING?"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := start(t, test.snap, typical)
				s.do(test.steps...)
				if got := s.did(); !slices.Equal(got, test.want) {
					t.Errorf("did %q, want %q", got, test.want)
				}
				if page := s.page(); !strings.Contains(page, test.shows) || test.shows == "" && s.model.popup != nil {
					t.Errorf("shows, want %q:\n%s", test.shows, page)
				}
			})
		})
	}
}

// The engine keeps the wait. The window follows it, and Enter raises with its number.
func TestRaiseLossLimitWindow(t *testing.T) {
	const pause = 500 * ms
	begin := func(s *session) {
		s.fake.change(func(snap *engine.Snapshot) {
			snap.Limit.Raising = &engine.Raising{Number: 7, To: dec("8000"), ReadyAt: time.Now().Add(time.Minute)}
		})
	}
	end := func(s *session) { s.fake.change(func(snap *engine.Snapshot) { snap.Limit.Raising = nil }) }
	first := "raise to 8000 in sandbox after wait 0"
	for name, test := range map[string]struct {
		steps []any
		want  []string
		shows string
	}{
		"after the minute":        {join(61*time.Second, enter, pause), []string{first, "raise to 8000 in sandbox after wait 7"}, ""},
		"too early":               {join(50*time.Second, enter, pause), []string{first}, "Wait 10 seconds"},
		"just when it is over":    {join(59500*ms, enter, 700*ms), []string{first}, "Enter raises it now"},
		"the engine has ended it": {join(30*time.Second, end, pause), []string{first}, "The wait has ended before the limit was raised"},
		"and it begins again":     {join(30*time.Second, end, pause, enter, pause), []string{first, first}, "RAISE THE LOSS LIMIT?"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := start(t, withLoss(offScene(), engine.LimitLocked, "5010"), typical)
				s.do(join("l", pause, byHand("8000"), 10*ms, begin, test.steps)...)
				if got := s.did(); !slices.Equal(got, test.want) {
					t.Errorf("did %q, want %q", got, test.want)
				}
				if page := s.page(); !strings.Contains(page, test.shows) || test.shows == "" && s.model.popup != nil {
					t.Errorf("shows, want %q:\n%s", test.shows, page)
				}
			})
		})
	}
}

// The engine does not begin the wait, and says why in a message. The window does not wait then.
func TestRaiseLossLimitRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := start(t, withLoss(offScene(), engine.LimitCounting, "100"), typical)
		tick := func(s *session) { s.fake.change(func(snap *engine.Snapshot) { snap.At = time.Now() }) }
		s.do(join("l", 500*ms, byHand("8000"), time.Second, tick, 100*ms)...)
		if page := s.page(); !strings.Contains(page, "RAISE THE LOSS LIMIT?") {
			t.Errorf("it gave up at once:\n%s", page)
		}
		s.do(1500*ms, tick, 500*ms)
		if page := s.page(); !strings.Contains(page, "The limit cannot be raised now.") || !strings.Contains(page, lossTitle) {
			t.Errorf("it still waits:\n%s", page)
		}
	})
}

// The window is about the mode and the currency it was opened with.
func TestLossLimitWindowThatIsOutOfDate(t *testing.T) {
	const pause = 500 * ms
	for name, change := range map[string]func(*engine.Snapshot){
		"another mode":     func(s *engine.Snapshot) { s.Mode = trade.ModeLive },
		"another currency": func(s *engine.Snapshot) { s.Limit.Currency = "USD" },
		"another terminal": func(s *engine.Snapshot) { s.Limit.Unset = "the other terminal keeps the loss limit, set it there" },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := start(t, offScene(), typical)
				s.do(join("l", pause, typed("5000"), func(s *session) { s.fake.change(change) }, pause, enter, pause)...)
				if got := s.did(); len(got) > 0 {
					t.Errorf("did %q", got)
				}
			})
		})
	}
}

// Prices that move are no reason to press Enter again. Another amount is.
func TestTurnOnWithALossLimit(t *testing.T) {
	const pause = 500 * ms
	for name, test := range map[string]struct {
		change func(*engine.Snapshot)
		want   []string
	}{
		"the loss moves": {func(s *engine.Snapshot) { s.Limit.Loss = some("3500") }, []string{"on 41"}},
		"another amount": {func(s *engine.Snapshot) { s.Limit.Amount = dec("9000") }, nil},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := start(t, withLoss(offScene(), engine.LimitCounting, "3120"), typical)
				s.do("a", pause, func(s *session) { s.fake.change(test.change) }, 100*ms, enter, pause)
				if got := s.did(); !slices.Equal(got, test.want) {
					t.Errorf("did %q, want %q", got, test.want)
				}
			})
		})
	}
}

// While the entries are locked r still gets the trader out of a position. The engine closes
// it and does not reverse.
func TestReverseWhileLocked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := start(t, withLoss(optionsScene(), engine.LimitLocked, "5010"), typical)
		s.do("r", time.Second, up, time.Second)
		if got, want := s.did(), []string{reverseCall, "strike -1"}; !slices.Equal(got, want) {
			t.Errorf("did %q, want %q", got, want)
		}
	})
}

func TestLimitText(t *testing.T) {
	limit := withLoss(optionsScene(), engine.LimitCounting, "3120").Limit
	with := func(edits ...func(*engine.Limit)) engine.Limit {
		l := limit
		for _, edit := range edits {
			edit(&l)
		}
		return l
	}
	gold := market.Ref{Exchange: "MCX", Symbol: "GOLD05FEB27FUT"}
	for _, test := range []struct {
		limit        engine.Limit
		want, hidden string
	}{
		{engine.Limit{}, "", ""},
		{limit, "LOSS LIMIT 3,120 of 5,000 INR", "LOSS LIMIT set"},
		{with(func(l *engine.Limit) { l.Loss = some("-900") }), "LOSS LIMIT 0 of 5,000 INR", "LOSS LIMIT set"},
		{with(func(l *engine.Limit) { l.Loss = some("4999.99") }), "LOSS LIMIT 4,999 of 5,000 INR", "LOSS LIMIT set"},
		{with(func(l *engine.Limit) { l.Loss = decimal.NullDecimal{} }), "LOSS LIMIT -- of 5,000 INR", "LOSS LIMIT set"},
		{with(func(l *engine.Limit) { l.Amount, l.Loss = dec("12.5"), some("3.129") }), "LOSS LIMIT 3.12 of 12.50 INR", "LOSS LIMIT set"},
		{with(func(l *engine.Limit) { l.State = engine.LimitNear }), "LOSS LIMIT 3,120 of 5,000 INR, OVER 80% USED", "LOSS LIMIT set, OVER 80% USED"},
		{with(func(l *engine.Limit) { l.State = engine.LimitChecking }), "LOSS LIMIT 3,120 of 5,000 INR, CHECKING", "LOSS LIMIT set, CHECKING"},
		{with(func(l *engine.Limit) { l.State = engine.LimitLocked }), "LOSS LIMIT REACHED, LOCKED to 25 Dec 00:00", "LOSS LIMIT REACHED, LOCKED to 25 Dec 00:00"},
		{with(func(l *engine.Limit) { l.State = engine.LimitNotWorking }), "LOSS LIMIT NOT WORKING", "LOSS LIMIT NOT WORKING"},
		{with(func(l *engine.Limit) { l.NotCounted = []market.Ref{gold} }), "LOSS LIMIT 3,120 of 5,000 INR, GOLD05FEB27FUT NOT COUNTED", "LOSS LIMIT set, GOLD05FEB27FUT NOT COUNTED"},
		{with(func(l *engine.Limit) { l.NotCounted = []market.Ref{gold, gold} }), "LOSS LIMIT 3,120 of 5,000 INR, 2 NOT COUNTED", "LOSS LIMIT set, 2 NOT COUNTED"},
		{with(func(l *engine.Limit) {
			l.State, l.Clock, l.Until = engine.LimitLocked, "CRYPTO", time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
		}), "LOSS LIMIT REACHED, LOCKED to 25 Dec 00:00 UTC", "LOSS LIMIT REACHED, LOCKED to 25 Dec 00:00 UTC"},
	} {
		if got := limitText(test.limit, false); got != test.want {
			t.Errorf("shows %q, want %q", got, test.want)
		}
		if got := limitText(test.limit, true); got != test.hidden {
			t.Errorf("shows %q without amounts, want %q", got, test.hidden)
		}
	}
}

// A press that waited when the limit was reached can still close something. Esc takes it back,
// also while a window is open.
func TestEscAfterTheLockWithdrawsWhatWaits(t *testing.T) {
	const pause = 500 * ms
	for name, test := range map[string]struct {
		snap  engine.Snapshot
		steps []any
		want  []string
	}{
		"locked":                 {withLoss(offScene(), engine.LimitLocked, "5010"), join(esc, pause), []string{offByTrader}},
		"locked, in a list":      {withLoss(offScene(), engine.LimitLocked, "5010"), join("?", pause, esc, pause), []string{offByTrader}},
		"off for another reason": {offScene(), join(esc, pause), nil},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := start(t, test.snap, typical)
				s.do(test.steps...)
				if got := s.did(); !slices.Equal(got, test.want) {
					t.Errorf("did %q, want %q", got, test.want)
				}
			})
		})
	}
}
