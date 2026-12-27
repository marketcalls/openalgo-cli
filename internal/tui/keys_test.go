package tui

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// These tests type real bytes into the real program: the terminal library reads
// them, splits them into keys and calls the screen. Time is a fake clock.

// What terminals send.
const (
	up, down, right_, left_ = "\x1b[A", "\x1b[B", "\x1b[C", "\x1b[D"
	esc, enter, tab         = "\x1b", "\r", "\t"
	f6, f7                  = "\x1b[17~", "\x1b[18~"
	pasteOn, pasteOff       = "\x1b[200~", "\x1b[201~"
	blur, focus             = "\x1b[O", "\x1b[I"
	wheelUp, wheelDown      = "\x1b[<64;10;10M", "\x1b[<65;10;10M"

	// A terminal that reports repeats and releases answers with its flags, and
	// says what happened to the key after the colon.
	kitty                          = "\x1b[?27u"
	upPress, upRepeat, upRelease   = "\x1b[1;1:1A", "\x1b[1;1:2A", "\x1b[1;1:3A"
	xPress, xRepeat, xRelease      = "\x1b[120;1:1;120u", "\x1b[120;1:2;120u", "\x1b[120;1:3u"
	escPress, shiftPress, shiftRel = "\x1b[27;1:1u", "\x1b[57441;2:1u", "\x1b[57441;1:3u"
)

// lockedBuffer collects what the program writes.
type lockedBuffer struct {
	mu sync.Mutex
	bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.Write(p)
}

func (b *lockedBuffer) text() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.String()
}

// session is the program running in a pretended terminal.
type session struct {
	t       *testing.T
	fake    *fakeEngine
	timings *fakeTimings
	opened  []string // charts opened in the browser
	themes  *fakeThemes
	in      *io.PipeWriter
	out     *lockedBuffer
	model   *model
	program *tea.Program
	ended   chan error
}

// inside is a change of the model that a test makes where the program makes its own.
type inside func()

// start opens the screen in a test with a fake clock, and waits until it is
// ready.
func start(t *testing.T, snap engine.Snapshot, timing store.KeyTiming) *session {
	t.Helper()
	s := startWith(t, snap, timing, Config{})
	time.Sleep(time.Second)
	synctest.Wait()
	return s
}

// startWith does not wait, and has what else is in cfg.
func startWith(t *testing.T, snap engine.Snapshot, timing store.KeyTiming, cfg Config) *session {
	t.Helper()
	reader, writer := io.Pipe()
	s := &session{t: t, fake: newFakeEngine(snap), timings: &fakeTimings{timing: timing}, themes: &fakeThemes{}, in: writer, out: &lockedBuffer{}, ended: make(chan error, 1)}
	cfg.Engine, cfg.Timings, cfg.Log, cfg.Env = s.fake, s.timings, slog.New(slog.DiscardHandler), []string{"TERM=xterm-256color", "TERM_PROGRAM=test"}
	cfg.OpenChart = func(ref market.Ref) error { s.opened = append(s.opened, ref.Name()); return nil }
	cfg.SaveTheme = s.themes.save
	s.model = newModel(cfg)
	p := newProgram(s.model, cfg, tea.WithInput(reader), tea.WithOutput(s.out), tea.WithWindowSize(120, 40),
		tea.WithFilter(func(_ tea.Model, msg tea.Msg) tea.Msg {
			if change, ok := msg.(inside); ok {
				change()
				return nil
			}
			return msg
		}))
	s.program = p
	go func() {
		_, err := p.Run()
		s.ended <- s.model.wait(p, sent(err), func() {})
	}()
	t.Cleanup(func() {
		s.fake.finish()
		_ = writer.Close()
		time.Sleep(10 * time.Second) // for the timers that are still running
	})
	synctest.Wait()
	return s
}

func sent(err error) <-chan error {
	c := make(chan error, 1)
	c <- err
	return c
}

// do types text, waits, or calls a function, in order.
func (s *session) do(steps ...any) {
	s.t.Helper()
	for _, step := range steps {
		switch step := step.(type) {
		case string:
			if _, err := io.WriteString(s.in, step); err != nil {
				s.t.Fatal(err)
			}
			synctest.Wait()
		case time.Duration:
			time.Sleep(step)
			synctest.Wait()
		case func(*session):
			step(s)
		case func(*model):
			s.program.Send(inside(func() { step(s.model) }))
			synctest.Wait()
		default:
			s.t.Fatalf("step %T", step)
		}
	}
}

// held is a key held down: a press, the delay, and then repeats.
func held(key string, delay, gap, length time.Duration) []any {
	steps := []any{key}
	for at := delay; at <= length; at += gap {
		wait := gap
		if at == delay {
			wait = delay
		}
		steps = append(steps, wait, key)
	}
	return steps
}

func times(n int, steps ...any) (all []any) {
	for range n {
		all = append(all, steps...)
	}
	return all
}

func join(parts ...any) (all []any) {
	for _, p := range parts {
		if list, ok := p.([]any); ok {
			all = append(all, list...)
		} else {
			all = append(all, p)
		}
	}
	return all
}

// words says what a command does, for the tables.
func words(c engine.Command) string {
	switch c := c.(type) {
	case engine.PressEntry:
		return fmt.Sprintf("%s %s", c.Side, c.Contract.Symbol)
	case engine.ClosePosition:
		return "close " + c.Key.Symbol
	case engine.HalvePosition:
		return "half " + c.Key.Symbol
	case engine.ReversePosition:
		return "reverse " + c.Key.Symbol
	case engine.CloseAll:
		return "close all"
	case engine.CancelAll:
		return "cancel all"
	case engine.TurnOn:
		return fmt.Sprint("on ", c.Setup)
	case engine.TurnOff:
		return "off " + string(c.Reason)
	case engine.MoveStrike:
		return fmt.Sprintf("strike %+d", c.Steps)
	case engine.ChangeLots:
		return fmt.Sprintf("lots %+d", c.By)
	case engine.ChooseRight:
		return "choose " + string(c.Right)
	case engine.Choose:
		return "open " + c.Exchange + ":" + c.Symbol
	case engine.Reply:
		return fmt.Sprintf("answer %d %s", c.Question, c.Answer)
	case engine.SetEntryCap:
		if !c.Cap.IsSet() {
			return "entries at the market"
		}
		return "entries with a cap of " + c.Cap.String()
	case engine.SetLimit:
		text := fmt.Sprintf("limit the loss to %s %s in %s", c.Amount, c.Currency, c.Mode)
		if c.LockNow {
			text += ", lock now"
		}
		return text
	case engine.RaiseLimit:
		return fmt.Sprintf("raise to %s in %s after wait %d", c.Amount, c.Mode, c.Wait)
	case engine.RemoveLimit:
		return "remove the limit in " + string(c.Mode)
	case engine.SetProtection:
		return fmt.Sprintf("protect %s SL %s TGT %s TRAIL %s", c.Key.Symbol, c.Protection.Stop, c.Protection.Target, c.Protection.Trail)
	case engine.Search:
		return "search " + c.Text
	case engine.SwitchMode:
		return "switch to " + string(c.To)
	}
	return strings.TrimPrefix(fmt.Sprintf("%T", c), "engine.")
}

func (s *session) did() (did []string) {
	for _, c := range s.fake.commands() {
		did = append(did, words(c))
	}
	return did
}

const (
	buyCall, sellCall = "BUY NIFTY29DEC2624500CE", "SELL NIFTY29DEC2624500CE"
	buyPut, sellPut   = "BUY NIFTY29DEC2624500PE", "SELL NIFTY29DEC2624500PE"
	closeCall         = "close NIFTY29DEC2624500CE"
	halfCall          = "half NIFTY29DEC2624500CE"
	reverseCall       = "reverse NIFTY29DEC2624500CE"
	offByTrader       = "off trader"
)

func TestKeys(t *testing.T) {
	on, off := optionsScene(), offScene()
	noPosition := optionsScene()
	noPosition.Positions, noPosition.Selected = nil, market.Key{}
	offWithPosition := optionsScene()
	offWithPosition.Activation = engine.Activation{Off: engine.OffByTrader, OffText: "turned off by you"}
	asked := optionsScene()
	asked.Questions = []engine.Question{quitQuestion()}
	pastStop := offWithPosition
	pastStop.Questions = []engine.Question{pastStopQuestion()}
	alarmed := optionsScene()
	alarmed.Alarms = []engine.Alarm{exitAlarm()}

	const (
		pause = 2 * time.Second
		// late is after the library has given up waiting for the rest of a
		// sequence. That is 50 ms, and twice as long with a fake clock.
		late = 120 * ms
	)
	unmeasured := store.KeyTiming{}

	tests := []struct {
		name   string
		snap   engine.Snapshot
		timing store.KeyTiming
		steps  []any
		want   []string
		says   string // part of a report, or "" when nothing may be reported
	}{
		// What each key does.
		{"arrows trade", on, typical, []any{up, pause, down, pause, right_, pause, left_, pause}, []string{buyCall, sellCall, buyPut, sellPut}, ""},
		{"arrows in the other spelling", on, typical, []any{"\x1bOA", pause, "\x1bOD", pause}, []string{buyCall, sellPut}, ""},
		{"arrows of a single symbol", singleScene(), typical, []any{up, pause, down, pause, right_, pause, left_, pause}, []string{"BUY RELIANCE", "SELL RELIANCE", "BUY RELIANCE", "SELL RELIANCE"}, ""},
		{"arrows while off", off, typical, []any{up, pause, down, pause, left_, pause, right_, pause}, []string{"strike -1", "strike +1", "choose CE", "choose PE"}, ""},
		{"strike and lots", on, typical, []any{"[", pause, "]", pause, "+", pause, "=", pause, "-", pause}, []string{"strike -1", "strike +1", "lots +1", "lots +1", "lots -1"}, ""},
		{"exits", on, typical, []any{"x", pause, "h", pause, "r", pause, f6, pause, f7, pause}, []string{closeCall, halfCall, reverseCall, "close all", "cancel all"}, ""},
		{"exits while off", offWithPosition, typical, []any{"x", pause, "h", pause, f6, pause, f7, pause}, []string{closeCall, halfCall, "close all", "cancel all"}, ""},
		{"no reverse while off", offWithPosition, typical, []any{"r", pause}, nil, whyOff},
		{"arrows with another key", on, typical, []any{"\x1b[1;2A", pause, "\x1b[1;5C", pause}, nil, whyModified},
		{"no selected position", noPosition, typical, []any{"x", pause}, nil, whyNoTarget},
		{"others", on, typical, []any{tab, pause, "e", pause, "p", pause, "t", pause, "2", pause}, []string{"NextPosition", "NextExpiry", "NextProduct", "NextInterval", "open NSE:RELIANCE"}, ""},
		{"quit", off, typical, []any{"q", pause}, []string{"Quit"}, ""},
		{"ctrl+c quits", on, typical, []any{"\x03", pause}, []string{"Quit"}, ""},
		{"ctrl+z does not stop the program", on, typical, []any{"\x1a", pause, up, pause}, []string{buyCall}, "Ctrl+Z does nothing"},
		{"capital letters", on, typical, []any{"X", pause, "R", pause, "H", pause}, nil, whyCaps},

		// Escape.
		{"esc turns off", on, typical, []any{esc, pause}, []string{offByTrader}, ""},
		{"esc turns off with a popup open", on, typical, []any{"s", pause, esc, pause}, []string{offByTrader}, ""},
		{"esc and a letter in one piece", on, typical, []any{esc + "x", pause}, []string{offByTrader}, "Esc arrived together with another key"},
		{"esc and an arrow in one piece", on, typical, []any{esc + up, pause}, []string{offByTrader}, "Esc arrived together with another key"},
		{"esc drops a press that waits", on, typical, []any{up, 400 * ms, up, 10 * ms, esc, pause}, []string{buyCall, offByTrader}, "scalping was turned off"},

		// Holding a key.
		{"held", on, typical, join(held(up, 500*ms, 33*ms, 3*time.Second), pause), []string{buyCall}, whyHeld},
		{"held, slow to repeat", on, store.KeyTiming{Delay: 1800 * ms, Gap: 500 * ms}, join(held(up, 1800*ms, 500*ms, 6*time.Second), 3*time.Second), []string{buyCall}, whyHeld},
		{"held, without a measurement", on, unmeasured, join(held(up, 500*ms, 33*ms, 9*time.Second), pause), []string{buyCall}, whyHeld},
		{"held, 130 ms instead of 33", on, typical, join(held(up, 500*ms, 130*ms, 3*time.Second), pause), []string{buyCall}, whyHeld},
		{"held, 180 ms instead of 33", on, typical, join(held(up, 500*ms, 180*ms, 3*time.Second), pause), []string{buyCall}, whyHeld},
		{"held, 250 ms instead of 33", on, typical, join(held(up, 500*ms, 250*ms, 3*time.Second), pause), []string{buyCall}, whyHeld},
		{"held, 400 ms instead of 33", on, typical, join(held(up, 500*ms, 400*ms, 2600*ms), pause), []string{buyCall, buyCall, buyCall, buyCall, "off held_key"}, "not as it was measured here"},
		{"held half, 400 ms instead of 33", on, typical, join(held("h", 500*ms, 400*ms, 9*time.Second), pause), []string{halfCall, halfCall, halfCall, halfCall, "off held_key"}, "not as it was measured here"},
		{"four taps at an even beat", on, typical, []any{up, 450 * ms, up, 450 * ms, up, 450 * ms, up, 700 * ms, up, pause}, []string{buyCall, buyCall, buyCall, buyCall}, whyHeld},
		{"held reverse", on, typical, join(held("r", 500*ms, 33*ms, 3*time.Second), pause), []string{reverseCall}, whyHeld},
		{"held half", on, typical, join(held("h", 500*ms, 33*ms, 3*time.Second), pause), []string{halfCall}, whyHeld},
		{"two quick taps", on, typical, []any{up, 400 * ms, up, pause}, []string{buyCall, buyCall}, ""},
		{"two quick taps, without a measurement", on, unmeasured, []any{up, 400 * ms, up, pause}, []string{buyCall}, whyHeld},
		{"taps 2 seconds apart, without a measurement", on, unmeasured, []any{up, 2050 * ms, up, pause}, []string{buyCall, buyCall}, ""},
		{"different arrows in turn", on, typical, []any{up, 60 * ms, right_, 60 * ms, down, pause}, []string{buyCall, buyPut, sellCall}, ""},
		{"held, one thing per press", on, typical, join(held("e", 500*ms, 33*ms, 2*time.Second), pause), []string{"NextExpiry", "NextExpiry"}, whyHeld},
		{"held strike", off, typical, join(held("]", 500*ms, 100*ms, 800*ms), pause), []string{"strike +1", "strike +1", "strike +1", "strike +1", "strike +1"}, ""},

		// A terminal that reports repeats and releases.
		{"reported repeats", on, unmeasured, join(kitty, 100*ms, upPress, 500*ms, times(40, upRepeat, 33*ms), upRelease, pause), []string{buyCall}, whyHeld},
		{"reported releases", on, unmeasured, join(kitty, 100*ms, times(4, upPress, 80*ms, upRelease, 80*ms), pause), []string{buyCall, buyCall, buyCall, buyCall}, ""},
		{"reported exit", on, unmeasured, join(kitty, 100*ms, xPress, 500*ms, times(40, xRepeat, 33*ms), xRelease, pause), []string{closeCall}, whyHeld},
		{"reported esc", on, unmeasured, []any{kitty, 100 * ms, escPress, pause}, []string{offByTrader}, ""},
		{"reported with Num Lock", on, unmeasured, []any{kitty, 100 * ms, "\x1b[1;129:1A", pause, "\x1b[120;129:1;120u", pause, "\x1b[27;129:1u", pause}, []string{buyCall, closeCall, offByTrader}, ""},
		{"a modifier alone", on, unmeasured, []any{kitty, 100 * ms, shiftPress, 100 * ms, shiftRel, pause}, nil, ""},

		// Pastes.
		{"paste", on, typical, []any{pasteOn + "xhr1q" + pasteOff, pause}, nil, "Pasted text is ignored"},
		{"paste with arrows", on, typical, []any{pasteOn, "x", up, "r", up + down, pasteOff, pause}, nil, whyPaste},
		{"paste with function keys", on, typical, []any{pasteOn, f6, pasteOff, pause}, []string{"close all"}, ""},
		{"paste without marks", on, typical, []any{"buy rrxhq[A up\r", pause}, nil, whyTogether},
		{"paste without marks, in pieces", on, typical, []any{"rel", "xhr", "iance\r", pause}, nil, whyTogether},
		{"two arrows at once", on, typical, []any{up, ms, right_, pause}, []string{buyCall, buyPut}, ""},
		{"an arrow and a letter together", on, typical, []any{up + "r", pause, "r" + up, pause}, nil, whyTogether},
		{"an arrow and an exit together", on, typical, []any{up + "x", pause}, []string{closeCall}, whyTogether},
		{"trading after a paste", on, typical, []any{pasteOn + "abc" + pasteOff, 200 * ms, up, pause}, []string{buyCall}, "Pasted text is ignored"},

		// The wheel.
		{"wheel", on, typical, times(20, wheelUp+wheelUp+wheelUp, 20*ms, wheelDown, 20*ms), nil, ""},
		{"wheel as arrows", on, typical, join(times(10, up+up+up, 15*ms), pause), nil, whyHeld},
		{"trackpad as arrows", on, typical, join(times(30, up, 16*ms), pause), nil, whyHeld},
		{"trackpad as arrows, without a measurement", on, unmeasured, join(times(200, down, 16*ms), pause), nil, whyHeld},

		// Broken sequences.
		{"split arrow, in time", on, typical, []any{"\x1b", 20 * ms, "[A", pause}, []string{buyCall}, ""},
		{"split arrow, late", on, typical, []any{"\x1b[", late, "A", pause}, nil, whyGarbled},
		{"split arrow, very late", on, typical, []any{"\x1b", late, "[A", pause}, []string{offByTrader}, whyGarbled},
		{"split function key", on, typical, []any{"\x1b[1", late, "7~", pause}, nil, whyGarbled},
		{"broken sequence, then letters", on, typical, []any{"\x1b[1;", late, "x", 60 * ms, "r", 60 * ms, "h", pause}, nil, whyGarbled},
		{"unknown sequence, then an arrow", on, typical, []any{"\x1b[99;99;99X", 50 * ms, up, pause}, nil, whyGarbled},
		{"unknown sequence, long before", on, typical, []any{"\x1b[99;99;99X", 200 * ms, up, pause}, []string{buyCall}, whyGarbled},
		{"replies of the terminal", on, typical, []any{"\x1b]11;rgb:1e1e/1e1e/2e2e\x07", "\x1b[?1007;2$y", "\x1b[?62;22c", 200 * ms, up, pause}, []string{buyCall}, ""},

		// Focus.
		{"focus lost", on, typical, []any{blur, 100 * ms, up, pause}, []string{"off focus_lost", "strike -1"}, ""},
		{"focus lost while off", off, typical, []any{blur, 100 * ms, focus, pause}, nil, ""},

		// Turning on.
		{"turn on", off, typical, []any{"a", 400 * ms, enter, pause}, []string{"on 41"}, ""},
		{"turn on, too fast", off, typical, []any{"a", 200 * ms, enter, pause}, nil, "read it and press again"},
		{"turn on, pasted", off, typical, []any{"a\r", pause}, nil, whyTogether},
		{"turn on, too fast and again at once", off, typical, []any{"a", 200 * ms, enter, 500 * ms, enter, pause}, nil, whyHeldEnter},
		{"turn on, too fast and again", off, typical, []any{"a", 200 * ms, enter, 1100 * ms, enter, pause}, []string{"on 41"}, "read it and press again"},
		{"turn on, held", off, typical, join("a", 200*ms, held(enter, 500*ms, 33*ms, 4*time.Second), pause), nil, whyHeldEnter},
		{"turn on, held in an unknown terminal", off, unmeasured, join("a", 200*ms, held(enter, 1500*ms, 90*ms, 6*time.Second), pause), nil, whyHeldEnter},
		{"turn on, cancelled", off, typical, []any{"a", 400 * ms, esc, 100 * ms, enter, pause}, nil, ""},
		{"arrows do not trade in the popup", off, typical, []any{"a", 400 * ms, up, pause}, nil, ""},

		// Other layers.
		{"arrows in the stops window", on, typical, []any{"s", 400 * ms, up, 100 * ms, down, pause}, nil, ""},
		{"exits in the stops window", on, typical, []any{"s", 400 * ms, "x", 100 * ms, f6, pause}, []string{closeCall, "close all"}, ""},
		{"r in the stops window", on, typical, []any{"s", 400 * ms, "r", pause}, nil, whyOpen},
		{"letters in the search", on, typical, []any{"/", 400 * ms, "x", 100 * ms, "h", 100 * ms, "r", pause}, []string{"search XHR"}, ""},
		{"exit in the search", on, typical, []any{"/", 400 * ms, f6, pause}, []string{"close all"}, ""},
		{"question, enter", asked, typical, []any{enter, pause}, []string{"answer 7 stay"}, ""},
		{"question, choose", asked, typical, []any{up, 100 * ms, up, 100 * ms, enter, pause}, []string{"answer 7 broker_stop"}, ""},
		{"question, esc turns off first", asked, typical, []any{esc, 200 * ms, esc, pause}, []string{offByTrader, "answer 7 stay"}, ""},
		{"question, esc is no answer", pastStop, typical, []any{esc, pause, down, 100 * ms, enter, pause}, []string{"answer 8 close"}, whyNoChoice},
		{"question, enter alone is no answer", pastStop, typical, []any{enter, pause}, nil, whyNoChoice},
		{"question, exits work", asked, typical, []any{"x", pause}, []string{closeCall}, ""},
		{"alarm, arrows do not trade", alarmed, typical, []any{up, pause}, nil, whyAlarm},
		{"alarm, exits work", alarmed, typical, []any{"x", 100 * ms, f6, pause}, []string{closeCall, "close all"}, ""},
		{"alarm, tab", alarmed, typical, []any{tab, pause}, []string{"NextPosition"}, ""},
		{"alarm, seen", alarmed, typical, []any{enter, 400 * ms, up, pause}, []string{buyCall}, ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := start(t, test.snap, test.timing)
				s.do(test.steps...)
				s.do(time.Second) // reports are written when the presses stop
				if got := s.did(); !slices.Equal(got, test.want) {
					t.Errorf("did %q, want %q", got, test.want)
				}
				said := strings.Join(s.fake.reports(), "\n")
				if test.says == "" && said != "" || !strings.Contains(said, test.says) {
					t.Errorf("said %q, want %q", said, test.says)
				}
			})
		})
	}
}

// TestEveryPressIsAccountedFor holds and taps keys and checks that each press
// either acted or was counted in a report.
func TestEveryPressIsAccountedFor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := start(t, optionsScene(), typical)
		s.do(held(up, 500*ms, 33*ms, 2*time.Second)...)
		s.do(2 * time.Second)
		repeats := (2000-500)/33 + 1
		want := fmt.Sprintf("%s: %d presses ignored", whyHeld, repeats)
		if got := s.fake.reports(); !slices.Equal(got, []string{want}) {
			t.Errorf("said %q, want %q", got, want)
		}
	})
}

// TestEntryCommand checks what an entry says about the screen.
func TestEntryCommand(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := start(t, optionsScene(), typical)
		pressed := time.Now()
		s.do(right_, time.Second)
		got, ok := s.fake.commands()[0].(engine.PressEntry)
		if !ok || got.Setup != 41 || !got.ShownPrice.Equal(dec("98.60")) || !got.PressedAt.Equal(pressed) {
			t.Errorf("sent %+v", got)
		}
	})
}

func TestMissingContract(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		snap := optionsScene()
		snap.Setup.Panels = []engine.Panel{snap.Setup.Panels[0], {}}
		s := start(t, snap, typical)
		s.do(left_, 2*time.Second)
		if len(s.did()) != 0 || !strings.Contains(strings.Join(s.fake.reports(), ""), whyNoSuch) {
			t.Errorf("did %q and said %q", s.did(), s.fake.reports())
		}
	})
}

// TestMeasurement goes through the one-time measurement of a held key.
func TestMeasurement(t *testing.T) {
	t.Run("measured", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := start(t, offScene(), store.KeyTiming{})
			s.do("a", 500*ms)
			s.do(held(up, 400*ms, 30*ms, 2100*ms)...)
			s.do(time.Second)
			if got, _ := s.timings.KeyTiming(""); got.Delay != 400*ms || got.Gap != 30*ms {
				t.Fatalf("saved %+v", got)
			}
			// Held keys sent nothing, and the next window asks before turning on.
			if len(s.did()) != 0 {
				t.Fatalf("did %q", s.did())
			}
			s.do(enter, time.Second)
			if got := s.did(); !slices.Equal(got, []string{"on 41"}) {
				t.Errorf("did %q", got)
			}
		})
	})
	t.Run("let go too early", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := start(t, offScene(), store.KeyTiming{})
			s.do("a", 500*ms)
			s.do(held(up, 400*ms, 30*ms, 900*ms)...)
			s.do(2 * time.Second)
			s.do(held(up, 400*ms, 30*ms, 2100*ms)...)
			s.do(time.Second)
			if got, _ := s.timings.KeyTiming(""); got.Delay != 400*ms || got.Gap != 30*ms {
				t.Fatalf("saved %+v", got)
			}
		})
	})
	t.Run("skipped", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := start(t, offScene(), store.KeyTiming{})
			s.do("a", 500*ms, enter, 500*ms, enter, 2*time.Second)
			if got := s.did(); len(got) > 0 { // the first one may still be held down
				t.Errorf("did %q", got)
			}
			s.do(enter, time.Second)
			if got := s.did(); !slices.Equal(got, []string{"on 41"}) {
				t.Errorf("did %q", got)
			}
			if _, ok := s.timings.KeyTiming(""); ok {
				t.Error("something was saved")
			}
		})
	})
	t.Run("not needed when repeats are reported", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := start(t, offScene(), store.KeyTiming{})
			s.do(kitty, 100*ms, "\x1b[97;1:1;97u", 500*ms, "\x1b[13;1:1u", time.Second)
			if got := s.did(); !slices.Equal(got, []string{"on 41"}) {
				t.Errorf("did %q", got)
			}
		})
	})
	t.Run("the disk refuses", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := start(t, offScene(), store.KeyTiming{})
			s.timings.err = errors.New("no space left")
			s.do("a", 500*ms)
			s.do(held(up, 400*ms, 30*ms, 2100*ms)...)
			s.do(time.Second)
			if said := strings.Join(s.fake.reports(), "\n"); !strings.Contains(said, "no space left") {
				t.Errorf("said %q", said)
			}
		})
	})
}

// TestMeasurementThatDoesNotFit holds a key that repeats much more slowly than it did
// when it was measured. The measurement is taken back, also for the next start.
func TestMeasurementThatDoesNotFit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := start(t, optionsScene(), typical)
		s.do(held(up, 500*ms, 400*ms, 5*time.Second)...)
		s.do(func(s *session) { s.fake.change(func(s *engine.Snapshot) { s.Activation = offScene().Activation }) })
		s.do(2 * time.Second)
		if _, ok := s.timings.KeyTiming(""); ok {
			t.Error("the measurement is still saved")
		}
		s.do("a", 500*ms)
		s.wantPage("HOLD THE UP KEY")
	})
}

// TestMeasurementOverAConnection starts the program again. A new connection can come
// from another computer with another keyboard.
func TestMeasurementOverAConnection(t *testing.T) {
	timings := &fakeTimings{}
	begin := func(env ...string) *model {
		return newModel(Config{Engine: newFakeEngine(offScene()), Timings: timings, Log: slog.New(slog.DiscardHandler), Env: append(env, "TERM=xterm")})
	}
	const first, second = "SSH_CONNECTION=192.0.2.7 50000 192.0.2.1 22", "SSH_CONNECTION=192.0.2.7 50001 192.0.2.1 22"
	begin(first).saveTiming(typical)()
	for env, want := range map[string]bool{first: true, second: false, "SSH_TTY=/dev/ttys004": false, "": false} {
		if got := begin(env).gate.measured(); got != want {
			t.Errorf("%q: measured is %v, want %v", env, got, want)
		}
	}
	begin("").saveTiming(typical)()
	if !begin("").gate.measured() || begin(first).gate.measured() {
		t.Error("what was measured on this computer counts here, and only here")
	}
}

// TestHoldAcrossChanges holds an arrow while what it does changes under it. Only
// a new press may trade.
func TestHoldAcrossChanges(t *testing.T) {
	turnOn := func(s *session) {
		s.fake.change(func(s *engine.Snapshot) { s.Activation = engine.Activation{On: true} })
	}
	for name, timing := range map[string]store.KeyTiming{"measured": typical, "not measured": {}} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := start(t, offScene(), timing)
				s.do(held(up, 500*ms, 33*ms, time.Second)...)
				s.do(turnOn)
				s.do(join(times(60, 33*ms, up), 3*time.Second)...)
				for _, did := range s.did() {
					if did == buyCall {
						t.Fatal("a held key traded")
					}
				}
				s.do(up, time.Second)
				if got := s.did(); got[len(got)-1] != buyCall {
					t.Errorf("a new press did not trade: %q", got)
				}
			})
		})
	}
}

// TestHeldExitStaysWithItsPosition holds x while the position closes and another
// one becomes the selected one.
func TestHeldExitStaysWithItsPosition(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := start(t, busyScene(), typical)
		s.do("x", 500*ms, "x", 33*ms, "x")
		s.do(func(s *session) { s.fake.change(func(s *engine.Snapshot) { s.Selected = putKey }) })
		s.do(join(times(60, 33*ms, "x"), 2*time.Second)...)
		for _, did := range s.did() {
			if did != closeCall {
				t.Errorf("a held key did %q", did)
			}
		}
		before := len(s.did())
		s.do("x", time.Second)
		if got := s.did(); len(got) != before+1 || got[before] != "close NIFTY29DEC2624450PE" {
			t.Errorf("a new press did %q", got[before:])
		}
	})
}

// TestFirstExitActsAtOnce checks that x and F6 do not wait.
func TestFirstExitActsAtOnce(t *testing.T) {
	for _, key := range []string{"x", f6, f7} {
		synctest.Test(t, func(t *testing.T) {
			s := start(t, optionsScene(), store.KeyTiming{})
			s.do(key)
			if len(s.did()) != 1 {
				t.Errorf("%q did %q", key, s.did())
			}
		})
	}
}

// TestDelayedInput blocks the program for a while, the way a stalled terminal
// does, with keys waiting. Entries are dropped, exits are not.
func TestDelayedInput(t *testing.T) {
	press := func(key rune, text string) tea.KeyPressMsg { return tea.KeyPressMsg{Code: key, Text: text} }
	synctest.Test(t, func(t *testing.T) {
		fake := newFakeEngine(optionsScene())
		m := newModel(Config{Engine: fake, Timings: &fakeTimings{timing: typical}, Log: slog.New(slog.DiscardHandler)})
		step := func(msg tea.Msg) { m.Update(msg); m.View() }
		step(tea.WindowSizeMsg{Width: 120, Height: 40})
		step(heartbeatMsg{})

		time.Sleep(400 * ms) // nothing came, not even the heartbeat
		step(press(tea.KeyUp, ""))
		time.Sleep(settleTime)
		step(settleMsg{keyUp, 1})
		step(press('x', "x"))
		if got := fake.commands(); len(got) != 1 || words(got[0]) != closeCall {
			t.Errorf("did %v", got)
		}
		if m.refused.why == "" {
			t.Error("nothing was said")
		}
		for range 20 {
			time.Sleep(heartbeat)
			step(heartbeatMsg{})
		}
		step(press(tea.KeyUp, ""))
		time.Sleep(settleTime)
		step(settleMsg{keyUp, m.gate.ticket})
		if got := fake.commands(); len(got) != 2 || words(got[1]) != buyCall {
			t.Errorf("a later press did %v", got)
		}
	})
}

// TestEngineTakesNothing checks that a press that the engine does not take is
// said on screen.
func TestEngineTakesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := start(t, optionsScene(), typical)
		s.fake.set(func(f *fakeEngine) { f.full = true })
		s.do(up, time.Second)
		if !strings.Contains(ansi.Strip(s.out.text()), "NOT DONE") {
			t.Error("the trader was not told")
		}
	})
}

// TestStaleEngine checks that nothing pretends to work when the engine hangs,
// and that the trader can still leave.
func TestStaleEngine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := start(t, optionsScene(), typical)
		s.fake.set(func(f *fakeEngine) { f.stopped = true })
		s.do(4*time.Second, up, time.Second)
		if len(s.did()) != 0 {
			t.Errorf("did %q", s.did())
		}
		if !strings.Contains(ansi.Strip(s.out.text()), "NOT WORKING") {
			t.Error("the trader was not told")
		}
		s.do("q", 400*ms, enter, time.Second)
		select {
		case err := <-s.ended:
			if !errors.Is(err, ErrClosed) {
				t.Errorf("ended with %v", err)
			}
		default:
			t.Error("the screen is still open")
		}
	})
}

// TestOffBeforeTheEngineAnswered turns scalping on and off again before a
// snapshot has said that it is on.
func TestOffBeforeTheEngineAnswered(t *testing.T) {
	for key, want := range map[string]string{esc: offByTrader, blur: "off focus_lost"} {
		synctest.Test(t, func(t *testing.T) {
			s := start(t, offScene(), typical)
			s.fake.set(func(f *fakeEngine) { f.slow = true })
			s.do("a", 400*ms, enter, 5*ms, key, time.Second)
			if got := s.did(); !slices.Equal(got, []string{"on 41", want}) {
				t.Errorf("%q did %q", key, got)
			}
		})
	}
}

// TestHalfReports answers like a terminal that reports keys but not their text.
// The screen must then ask for less, or ? and + could not be read.
func TestHalfReports(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := start(t, optionsScene(), typical)
		if asked := s.out.text(); !strings.Contains(asked, "\x1b[>27u") {
			t.Fatalf("asked for %q", asked)
		}
		s.out.mu.Lock()
		s.out.Reset()
		s.out.mu.Unlock()
		s.do("\x1b[?11u", time.Second)
		if asked := s.out.text(); !strings.Contains(asked, "\x1b[=3;1u") {
			t.Fatalf("asked for %q", asked)
		}
	})
}

// brokenPopup fails on every key.
type brokenPopup struct{ onView bool }

func (*brokenPopup) name(*model) string { return "broken" }

func (*brokenPopup) press(*model, string, string, bool) (tea.Cmd, bool) { panic("broken") }

func (p *brokenPopup) view(*model, int, int) []string {
	if p.onView {
		panic("broken")
	}
	return []string{"broken"}
}

// TestPanics checks that a fault of the screen turns scalping off, and that the
// keys that close positions go on working.
func TestPanics(t *testing.T) {
	for _, onView := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			fake := newFakeEngine(optionsScene())
			m := newModel(Config{Engine: fake, Timings: &fakeTimings{timing: typical}, Log: slog.New(slog.DiscardHandler)})
			m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
			m.popup = &brokenPopup{onView}
			if onView {
				if text := m.View().Content; !strings.Contains(text, "Stops keep running") {
					t.Errorf("drew %q", text)
				}
			} else {
				m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
			}
			time.Sleep(200 * ms)
			m.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
			var did []string
			for _, c := range fake.commands() {
				did = append(did, words(c))
			}
			if !slices.Equal(did, []string{offByTrader, closeCall}) || len(fake.reports()) != 1 {
				t.Errorf("did %q and said %q", did, fake.reports())
			}
			if text := m.View().Content; !strings.Contains(text, "STRIKES") {
				t.Errorf("did not recover: %q", text)
			}
		})
	}
}

// TestScreenEndsWithTheEngine checks the ordinary way out.
func TestScreenEndsWithTheEngine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := start(t, optionsScene(), typical)
		s.fake.finish()
		time.Sleep(time.Second)
		select {
		case err := <-s.ended:
			if err != nil {
				t.Error(err)
			}
		default:
			t.Error("the screen is still open")
		}
	})
}

// TestSmallWindow checks that scalping goes off, and that exits still work.
func TestSmallWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := newFakeEngine(optionsScene())
		m := newModel(Config{Engine: fake, Timings: &fakeTimings{timing: typical}, Log: slog.New(slog.DiscardHandler)})
		m.Update(tea.WindowSizeMsg{Width: 70, Height: 40})
		m.Update(tea.KeyPressMsg{Code: tea.KeyF6})
		var did []string
		for _, c := range fake.commands() {
			did = append(did, words(c))
		}
		if !slices.Equal(did, []string{offByTrader, "close all"}) {
			t.Errorf("did %q", did)
		}
	})
}

// TestRandomBytes types nonsense, in pieces and with pauses, and checks that the
// screen survives it.
func TestRandomBytes(t *testing.T) {
	alphabet := []string{
		"\x1b", "[", "O", "A", "B", "C", "D", "1", ";", "2", "~", "x", "h", "r", "q", "M", "<", "6", "4", "u", "a", " ", "\x00", "\x7f", "é", "\xff",
		pasteOn, pasteOff, up, down, f6, enter, "\x1b[1;5", "\x1bP", "\x1b]", "\x07", "\x1b\\",
	}
	for seed := range uint64(12) {
		synctest.Test(t, func(t *testing.T) {
			random := rand.New(rand.NewPCG(seed, 1))
			s := start(t, optionsScene(), typical)
			for range 60 {
				var piece strings.Builder
				for range 1 + random.IntN(6) {
					piece.WriteString(alphabet[random.IntN(len(alphabet))])
				}
				s.do(piece.String(), time.Duration(random.IntN(9))*ms)
			}
			s.do(2 * time.Second)
			if s.model.failures > 0 {
				t.Fatalf("seed %d: the screen failed", seed)
			}
		})
	}
}

// The stop of the selected position fires just before the trader closes it by hand.
// The key was not meant for the position that is selected from then on.
func TestKeysAfterThePositionEndedByItself(t *testing.T) {
	const pause = time.Second
	ends := change(func(s *engine.Snapshot) { s.Positions, s.Selected = s.Positions[1:], putKey })
	closing := change(func(s *engine.Snapshot) { s.Positions[0].Busy = "closing" })
	pastStop := change(func(s *engine.Snapshot) { s.Questions = []engine.Question{pastStopQuestion()} })
	asks := change(func(s *engine.Snapshot) {
		s.Questions = []engine.Question{{
			ID: 9, Kind: engine.AskCloseElsewhere, Key: callKey, Mode: trade.ModeLive, Title: "Close it?",
			Choices: []engine.Choice{{Answer: engine.AnswerYes, Label: "close it"}, {Answer: engine.AnswerNo, Label: "leave it"}},
			Enter:   engine.AnswerYes, Esc: engine.AnswerNo, AskedAt: sceneTime,
		}}
	})
	for name, test := range map[string]struct {
		steps []any
		want  []string
	}{
		"x at once":              {[]any{ends, 300 * time.Millisecond, "x", pause}, nil},
		"h at once":              {[]any{ends, 300 * time.Millisecond, "h", pause}, nil},
		"r at once":              {[]any{ends, 300 * time.Millisecond, "r", pause}, nil},
		"x a second later":       {[]any{ends, 1100 * time.Millisecond, "x", pause}, []string{"close NIFTY29DEC2624450PE"}},
		"x again":                {[]any{ends, 300 * time.Millisecond, "x", pause, "x", pause}, []string{"close NIFTY29DEC2624450PE"}},
		"after x closed it":      {[]any{"x", closing, 5 * pause, ends, 300 * time.Millisecond, "x", pause}, []string{"close NIFTY29DEC2624500CE", "close NIFTY29DEC2624450PE"}},
		"after x closed nothing": {[]any{"x", 5 * pause, ends, 300 * time.Millisecond, "x", pause}, []string{"close NIFTY29DEC2624500CE"}},
		"after x was answered":   {[]any{"x", asks, 5 * pause, enter, closing, 5 * pause, ends, 300 * time.Millisecond, "x", pause}, []string{"close NIFTY29DEC2624500CE", "answer 9 yes", "close NIFTY29DEC2624450PE"}},
		"after it was past stop": {[]any{pastStop, pause, down, pause, enter, closing, 5 * pause, ends, 300 * time.Millisecond, "x", pause}, []string{"answer 8 close", "close NIFTY29DEC2624450PE"}},
		"after h halved it":      {[]any{"h", pause, ends, 300 * time.Millisecond, "x", pause}, []string{"half NIFTY29DEC2624500CE"}},
		"after another was next": {[]any{change(func(s *engine.Snapshot) { s.Selected = putKey }), 300 * time.Millisecond, "x", pause}, []string{"close NIFTY29DEC2624450PE"}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := start(t, optionsScene(), typical)
				s.do(test.steps...)
				if got := s.did(); !slices.Equal(got, test.want) {
					t.Errorf("did %q, want %q", got, test.want)
				}
				if said := strings.Join(s.fake.reports(), "\n"); len(test.want) == 0 && !strings.Contains(said, whyMoved) {
					t.Errorf("said %q", said)
				}
			})
		})
	}
}
