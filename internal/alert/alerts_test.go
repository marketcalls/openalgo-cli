package alert

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// fakeService is a Notifier and a Pacer that writes down what it was asked.
type fakeService struct {
	mu     sync.Mutex
	sent   []sentNote
	orders int
	// answer, when set, decides what becomes of a message.
	answer func(ctx context.Context, channel trade.Channel, note trade.Note) error
}

type sentNote struct {
	channel trade.Channel
	note    trade.Note
	at      time.Time
}

func (f *fakeService) Notify(ctx context.Context, channel trade.Channel, note trade.Note) error {
	f.mu.Lock()
	f.sent = append(f.sent, sentNote{channel, note, time.Now()})
	answer := f.answer
	f.mu.Unlock()
	if answer == nil {
		return nil
	}
	return answer(ctx, channel, note)
}

func (f *fakeService) Order() { f.mu.Lock(); f.orders++; f.mu.Unlock() }
func (f *fakeService) Wait(context.Context, desk.Lane) error {
	panic("a message must not wait for reads")
}
func (f *fakeService) Done(desk.Lane, error)  { panic("a message is not a read") }
func (f *fakeService) SlowedUntil() time.Time { return time.Time{} }

func (f *fakeService) to(channel trade.Channel) []sentNote {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []sentNote
	for _, s := range f.sent {
		if s.channel == channel {
			out = append(out, s)
		}
	}
	return out
}

// window is one open terminal.
type window struct {
	*alerts
	t       *testing.T
	service *fakeService
	stopRun func() error
}

func open(t *testing.T, path string, change func(*Config)) *window {
	t.Helper()
	service := &fakeService{}
	cfg := Config{File: path, Notifier: service, Pace: service, Deliver: true, Username: func() string { return "trader" }}
	if change != nil {
		change(&cfg)
	}
	w := &window{alerts: Open(cfg).(*alerts), t: t, service: service}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	w.stopRun = sync.OnceValue(func() error { cancel(); return <-done })
	return w
}

// inWindow runs a test with one terminal on a fake clock.
func inWindow(t *testing.T, change func(*Config), test func(t *testing.T, w *window)) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "terminal", "alerts.json")
	synctest.Test(t, func(t *testing.T) {
		w := open(t, path, change)
		defer func() { _ = w.stopRun() }()
		test(t, w)
	})
}

// prices feeds prices a tenth of a second apart.
func (w *window) prices(ref market.Ref, prices ...string) {
	for _, p := range prices {
		w.Price(ref, dec(p), time.Now())
		time.Sleep(100 * time.Millisecond)
	}
	synctest.Wait()
}

func (w *window) add(draft Draft) string {
	w.t.Helper()
	id, err := w.Add(draft)
	if err != nil {
		w.t.Fatal(err)
	}
	return id
}

func (w *window) get(id string) Alert {
	w.t.Helper()
	for _, a := range w.Snapshot().Alerts {
		if a.ID == id {
			return a
		}
	}
	w.t.Fatalf("there is no alert %s", id)
	return Alert{}
}

func above(level string, channels ...trade.Channel) Draft {
	return Draft{Ref: stock, Direction: Rises, Level: dec(level), Channels: channels}
}

func pass(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

func TestAnAlertRingsOnce(t *testing.T) {
	inWindow(t, nil, func(t *testing.T, w *window) {
		id := w.add(above("100"))
		changed, stop := w.Listen()
		w.prices(stock, "98", "99")
		w.prices(coin, "500", "500")
		select {
		case <-changed:
			t.Error("there was nothing to tell")
		default:
		}
		if s := w.Snapshot(); !slices.Equal(s.Waiting(), []market.Ref{stock}) || len(s.Ringing()) != 0 {
			t.Errorf("before: waiting %v, ringing %v", s.Waiting(), s.Ringing())
		}
		w.DismissAll()
		if w.get(id).Seen {
			t.Error("there was nothing to dismiss")
		}
		at := time.Now()
		w.prices(stock, "100.5", "101", "99", "102")
		select {
		case <-changed:
		default:
			t.Error("the listener was not told")
		}
		a := w.get(id)
		if a.State != Rang || a.Rings != 1 || !a.RangPrice.Equal(dec("100.5")) || !a.RangAt.Equal(at) {
			t.Errorf("rang: %+v", a)
		}
		if s := w.Snapshot(); len(s.Waiting()) != 0 || len(s.Ringing()) != 1 {
			t.Errorf("after: waiting %v, ringing %v", s.Waiting(), s.Ringing())
		}
		w.Dismiss("another")
		if len(w.Snapshot().Ringing()) != 1 {
			t.Error("dismissing another alert ended this one")
		}
		w.Dismiss(id)
		if a := w.get(id); !a.Seen || a.State != Rang || len(w.Snapshot().Ringing()) != 0 {
			t.Errorf("dismissed: %+v", a)
		}
		stop()
		<-changed
		w.Remove(id)
		if len(w.Snapshot().Alerts) != 0 || len(changed) != 0 {
			t.Error("it is still there, or a listener that has stopped was told")
		}
	})
}

// Each case feeds prices that reach the level but say nothing about the market.
func TestPricesThatDoNotCount(t *testing.T) {
	var state atomic.Uint32
	with := func(s market.MarketState) func(*Config) {
		return func(cfg *Config) {
			cfg.Market = func(string) market.MarketState { return market.MarketState(state.Load()) }
			state.Store(uint32(s))
		}
	}
	for _, test := range []struct {
		name  string
		cfg   func(*Config)
		feed  func(w *window)
		rings int
	}{
		{"the first one, then a lower one", nil, func(w *window) { w.prices(stock, "101", "99", "99") }, 0},
		{"the first one, then another like it", nil, func(w *window) { w.prices(stock, "101", "101.5") }, 1},
		{"the first one twice, then a lower one", nil, func(w *window) { w.prices(stock, "101", "101", "99", "99") }, 0},
		{"the first one again and again", nil, func(w *window) {
			for range 6 {
				w.prices(stock, "101")
				pass(300 * time.Millisecond)
			}
		}, 1},
		{"the first one, and no other for a moment", nil, func(w *window) { w.prices(stock, "101"); pass(3 * time.Second) }, 1},
		{"the first one, and too early to tell", nil, func(w *window) { w.prices(stock, "101"); pass(time.Second) }, 0},
		{"zero and less", nil, func(w *window) {
			w.add(Draft{Ref: stock, Direction: Falls, Level: dec("50")})
			w.prices(stock, "99", "99", "0", "-1", "0", "99")
		}, 0},
		{"an old one", nil, func(w *window) {
			w.prices(stock, "99", "99")
			w.Price(stock, dec("101"), time.Now().Add(-desk.StaleAfter-time.Second))
		}, 0},
		{"nothing but old ones", nil, func(w *window) {
			for range 3 {
				w.Price(stock, dec("101"), time.Now().Add(-desk.StaleAfter-time.Second))
				pass(3 * time.Second)
			}
		}, 0},
		{"one that was overtaken", nil, func(w *window) {
			w.prices(stock, "99", "99")
			w.Price(stock, dec("101"), time.Now().Add(-time.Second))
		}, 0},
		{"the first one after the connection was gone", nil, func(w *window) {
			w.prices(stock, "99", "99")
			pass(20 * time.Second)
			w.prices(stock, "101", "99")
		}, 0},
		{"after a quiet time in which others had prices", nil, func(w *window) {
			w.prices(stock, "99", "99")
			for range 20 {
				w.prices(coin, "5")
				pass(time.Second)
			}
			w.prices(stock, "101", "99")
		}, 1},
		{"a closed exchange repeats itself", with(market.MarketClosed), func(w *window) {
			pass(time.Second)
			w.prices(stock, "101", "101", "101")
			pass(time.Minute)
		}, 0},
		{"one price of a closed exchange", with(market.MarketClosed), func(w *window) {
			pass(time.Second)
			w.prices(stock, "101")
			pass(time.Minute)
		}, 0},
		{"a price changes although the exchange should be closed", with(market.MarketClosed), func(w *window) {
			pass(time.Second)
			w.prices(stock, "99", "99", "101")
		}, 1},
		{"right after the start nobody knows the hours", with(market.MarketUnknown), func(w *window) { w.prices(stock, "101", "101", "101") }, 0},
		{"the hours stay unknown", with(market.MarketUnknown), func(w *window) {
			pass(marketTime)
			w.prices(stock, "101", "101.5")
		}, 1},
		{"it opens", with(market.MarketClosed), func(w *window) {
			w.prices(stock, "101", "101")
			state.Store(uint32(market.MarketOpen))
			pass(confirmAfter)
			w.prices(stock, "101")
		}, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			inWindow(t, test.cfg, func(t *testing.T, w *window) {
				w.add(above("100"))
				test.feed(w)
				if got := len(w.Snapshot().Ringing()); got != test.rings {
					t.Errorf("%d alerts ring, want %d: %+v", got, test.rings, w.Snapshot().Alerts)
				}
			})
		})
	}
}

// An alert that gets no prices must not look as if it worked.
// Another exchange can list the same symbol at another price.
func TestAnAlertIsAboutOneExchange(t *testing.T) {
	inWindow(t, nil, func(t *testing.T, w *window) {
		twin := market.Ref{Exchange: "BSE", Symbol: stock.Symbol}
		draft := above("100")
		draft.Ref = twin
		here, there := w.add(above("100")), w.add(draft)
		w.prices(stock, "99")
		w.prices(twin, "99", "101")
		if a, b := w.get(here), w.get(there); a.State != Waiting || b.State != Rang || !strings.Contains(b.Event(), twin.Name()) {
			t.Errorf("got %+v and %+v", a, b)
		}
	})
}

func TestSilent(t *testing.T) {
	var state atomic.Uint32
	state.Store(uint32(market.MarketOpen))
	inWindow(t, func(cfg *Config) {
		cfg.Market = func(string) market.MarketState { return market.MarketState(state.Load()) }
	}, func(t *testing.T, w *window) {
		id := w.add(above("100"))
		expect := func(when string, want bool) {
			t.Helper()
			if got := w.get(id).Silent; got != want {
				t.Errorf("%s: silent %t", when, got)
			}
		}
		pass(SilentAfter - time.Second)
		expect("soon after it was added", false)
		pass(2 * time.Second)
		expect("without any price", true)
		w.Remove(w.add(above("200")))
		expect("when the list changes", true)
		w.prices(stock, "99")
		pass(time.Second)
		expect("after a price", false)
		pass(SilentAfter)
		expect("after the prices stopped", true)
		state.Store(uint32(market.MarketClosed))
		pass(time.Second)
		expect("while the exchange is closed", false)
		pass(time.Hour)
		state.Store(uint32(market.MarketOpen))
		pass(time.Second)
		expect("when it opens again", false)
		pass(SilentAfter)
		expect("when it is open and has no price", true)
		w.prices(stock, "99", "101")
		pass(2 * SilentAfter)
		expect("when it rang", false)
	})
}

func TestMessages(t *testing.T) {
	inWindow(t, nil, func(t *testing.T, w *window) {
		w.service.answer = func(ctx context.Context, channel trade.Channel, _ trade.Note) error {
			switch channel {
			case trade.WhatsApp: // hangs, and must not hold up anything else
				<-ctx.Done()
				return ctx.Err()
			case trade.Slack:
				return &trade.ReadError{Message: "Slack alerts are turned off."}
			}
			return nil
		}
		draft := above("100", trade.Telegram, trade.WhatsApp, trade.Slack)
		draft.Note = "look at the chart"
		first := w.add(draft)
		second := w.add(above("100.5", trade.Telegram))
		started := time.Now()
		w.prices(stock, "99", "99", "101")
		if took := time.Since(started); took != 300*time.Millisecond {
			t.Errorf("the prices were held up: %v", took)
		}
		want := []Delivery{{Channel: trade.Telegram}, {Channel: trade.WhatsApp}, {Channel: trade.Slack, Problem: "Slack alerts are turned off."}}
		got := slices.Clone(w.get(first).Deliveries)
		if !got[0].Done && w.get(second).Deliveries[0].Done {
			want[0].Done, got[0].Done = true, true // the other one was the first
		}
		want[0].Done = true
		if !slices.Equal(got, want) {
			t.Errorf("deliveries %+v, want %+v", got, want)
		}
		pass(SendEvery)
		if d := w.get(second).Deliveries; len(d) != 1 || !d[0].Done {
			t.Errorf("the second alert: %+v", d)
		}
		sent := w.service.to(trade.Telegram)
		if len(sent) != 2 || sent[1].at.Sub(sent[0].at) < SendEvery {
			t.Fatalf("telegram got %+v", sent)
		}
		texts := sent[0].note.Text + sent[1].note.Text
		at := w.get(first).RangAt.Local().Format("15:04:05 MST")
		message := "OpenAlgo alert: NSE:ABC rose to 100.00. The last price was 101.00 at " + at + ".\nlook at the chart"
		if !strings.Contains(texts, message) || sent[0].note.Username != "trader" {
			t.Errorf("telegram got %q for %q", texts, sent[0].note.Username)
		}
		if w.service.orders != 4 {
			t.Errorf("%d of 4 messages were counted in the budget", w.service.orders)
		}
		if n := len(w.service.to(trade.Slack)); n != 1 {
			t.Errorf("a message that failed was sent %d times", n)
		}
	})
}

// The messages go through the real calls to an OpenAlgo server in memory.
func TestMessagesThroughTheServer(t *testing.T) {
	var server *fakeoa.Server
	inWindow(t, func(cfg *Config) {
		server = fakeoa.New(fakeoa.Config{})
		cfg.Notifier = trade.New(trade.Config{BaseURL: server.BaseURL(), APIKey: fakeoa.Key, Strategy: "test", Dial: server.Dial})
	}, func(t *testing.T, w *window) {
		defer server.Close()
		id := w.add(above("100", trade.Channels()...))
		w.prices(stock, "99", "99", "101")
		pass(time.Second)
		for _, d := range w.get(id).Deliveries {
			if !d.Done {
				t.Errorf("%s: %q", d.Channel, d.Problem)
			}
		}
		got := server.Notifications()
		if len(got) != len(trade.Channels()) || !strings.HasPrefix(got[0].Text, "OpenAlgo alert: NSE:ABC rose to 100.00.") {
			t.Errorf("the server delivered %+v", got)
		}
		server.Refuse("/slack/notify", 409, "Slack alerts are turned off.")
		pass(SendEvery)
		w.Test(trade.Slack)
		pass(time.Second)
		if d := w.Snapshot().Tests[trade.Slack]; d.Done || d.Problem != "Slack alerts are turned off." {
			t.Errorf("a refusal: %+v", d)
		}
	})
}

func TestTelegramNeedsAUser(t *testing.T) {
	inWindow(t, func(cfg *Config) { cfg.Username = nil }, func(t *testing.T, w *window) {
		id := w.add(above("100", trade.Telegram))
		w.prices(stock, "99", "99", "101")
		if d := w.get(id).Deliveries; len(d) != 1 || d[0].Problem != problemUser || len(w.service.sent) != 0 {
			t.Errorf("%+v, sent %d", d, len(w.service.sent))
		}
	})
}

func TestChannelTest(t *testing.T) {
	inWindow(t, nil, func(t *testing.T, w *window) {
		w.service.answer = func(ctx context.Context, _ trade.Channel, _ trade.Note) error {
			time.Sleep(time.Second)
			return &trade.ReadError{Message: "queued in OpenAlgo, arrival not confirmed"}
		}
		w.Test(trade.Discord)
		w.Test(trade.Discord) // pressed twice
		w.Test("pigeon")
		if got := w.Snapshot().Tests; len(got) != 1 || got[trade.Discord] != (Delivery{Channel: trade.Discord}) {
			t.Errorf("on its way: %+v", got)
		}
		pass(time.Minute)
		if got := w.Snapshot().Tests[trade.Discord]; got.Done || got.Problem != "queued in OpenAlgo, arrival not confirmed" {
			t.Errorf("the result is %+v", got)
		}
		if sent := w.service.to(trade.Discord); len(sent) != 1 || sent[0].note.Text != "Test from OpenAlgo" {
			t.Errorf("sent %+v", sent)
		}
	})
}

func TestTooManyMessages(t *testing.T) {
	inWindow(t, nil, func(t *testing.T, w *window) {
		w.service.answer = func(ctx context.Context, _ trade.Channel, _ trade.Note) error { <-ctx.Done(); return ctx.Err() }
		for range MaxQueued + 5 {
			w.add(above("100", trade.Slack))
		}
		w.prices(stock, "99", "99", "101")
		full, waiting := 0, 0
		for _, a := range w.Snapshot().Alerts {
			switch a.Deliveries[0] {
			case Delivery{Channel: trade.Slack, Problem: problemFull}:
				full++
			case Delivery{Channel: trade.Slack}:
				waiting++
			}
		}
		if full != 5 || waiting != MaxQueued {
			t.Errorf("%d are refused and %d wait", full, waiting)
		}
	})
}

// A part that fails must say so and leave the rest running.
func TestAPanicWhileSending(t *testing.T) {
	inWindow(t, nil, func(t *testing.T, w *window) {
		w.service.answer = func(context.Context, trade.Channel, trade.Note) error { panic("bug") }
		id := w.add(above("100", trade.Slack))
		w.prices(stock, "99", "99", "101")
		if d := w.get(id).Deliveries[0]; d.Done || d.Problem != problemPanic {
			t.Errorf("delivery %+v", d)
		}
		w.service.answer = nil
		pass(SendEvery)
		w.Test(trade.Slack)
		pass(time.Second)
		if !w.Snapshot().Tests[trade.Slack].Done {
			t.Error("the channel does not work any more")
		}
	})
}

func TestAMutedWindow(t *testing.T) {
	inWindow(t, func(cfg *Config) { cfg.Deliver = false }, func(t *testing.T, w *window) {
		id := w.add(above("100", trade.Slack))
		w.prices(stock, "99", "99", "101")
		w.Test(trade.Slack)
		pass(time.Minute)
		s := w.Snapshot()
		if !s.Muted || len(s.Ringing()) != 1 || len(w.get(id).Deliveries) != 0 || len(w.service.sent) != 0 {
			t.Errorf("%+v, sent %d", s, len(w.service.sent))
		}
		if got := s.Tests[trade.Slack]; got.Done || got.Problem != problemMuted {
			t.Errorf("the test says %+v", got)
		}
	})
}

func TestAddAndRearm(t *testing.T) {
	inWindow(t, nil, func(t *testing.T, w *window) {
		if _, err := w.Add(Draft{}); !errors.Is(err, ErrNoContract) {
			t.Errorf("an empty draft: %v", err)
		}
		w.prices(stock, "101")
		early := w.add(above("100")) // one price alone is not believed
		w.prices(stock, "99.5", "100")
		if w.get(early).State != Rang {
			t.Fatal("it did not ring")
		}
		if _, err := w.Add(above("100")); !errors.Is(err, ErrReached) {
			t.Errorf("a level that is reached: %v", err)
		}
		if _, err := w.Add(Draft{Ref: stock, Direction: Moves, Percent: dec("1"), Base: dec("98")}); !errors.Is(err, ErrReached) {
			t.Errorf("a change that has happened: %v", err)
		}
		crossing := w.add(Draft{Ref: stock, Direction: Crosses, Level: dec("90")})
		if got := w.get(crossing).Heading; got != Falls {
			t.Errorf("from 100 to 90 it is heading %q", got)
		}

		if err := w.Rearm("gone", dec("1")); !errors.Is(err, ErrGone) {
			t.Errorf("an alert that is not there: %v", err)
		}
		if err := w.Rearm(early, dec("100")); !errors.Is(err, ErrReached) || w.get(early).State != Rang {
			t.Errorf("armed at the level: %v", err)
		}
		if err := w.Rearm(early, dec("102")); err != nil {
			t.Fatal(err)
		}
		a := w.get(early)
		if a.State != Waiting || a.Direction != Falls || !a.RangAt.IsZero() || a.Seen || len(w.Snapshot().Ringing()) != 0 {
			t.Errorf("armed again from 102: %+v", a)
		}
		w.prices(stock, "101", "99.9")
		if a := w.get(early); a.State != Rang || a.Rings != 2 {
			t.Errorf("the second time: %+v", a)
		}
		if err := w.Rearm(early, decimal.Zero); err != nil || w.get(early).Direction != Falls {
			t.Errorf("without a price: %v, %+v", err, w.get(early))
		}

		percent := w.add(Draft{Ref: coin, Direction: Rises, Percent: dec("10"), Base: dec("100")})
		w.prices(coin, "100", "100", "115")
		if err := w.Rearm(percent, dec("120")); err != nil {
			t.Fatal(err)
		}
		if a := w.get(percent); !a.Base.Equal(dec("120")) || !a.Level.Equal(dec("132")) || a.Direction != Rises {
			t.Errorf("a percentage armed again: %+v", a)
		}

		for i := len(w.Snapshot().Alerts); i < MaxAlerts; i++ {
			w.add(above("500"))
		}
		if _, err := w.Add(above("500")); !errors.Is(err, ErrTooMany) {
			t.Errorf("one too many: %v", err)
		}
	})
}

// One price that nothing has corrected for a moment is believed, also while it had no
// alert: a level that it has reached is refused.
func TestAddAfterASinglePrice(t *testing.T) {
	inWindow(t, nil, func(t *testing.T, w *window) {
		w.prices(stock, "101", "101")
		pass(confirmAfter)
		if _, err := w.Add(above("100")); !errors.Is(err, ErrReached) {
			t.Errorf("a level that is reached: %v", err)
		}
	})
}

func TestARepeatingAlert(t *testing.T) {
	inWindow(t, nil, func(t *testing.T, w *window) {
		draft := above("100", trade.Slack)
		draft.Again = back(t, "1")
		id := w.add(draft)
		w.prices(stock, "98", "98", "100")
		if s := w.Snapshot(); len(s.Waiting()) != 1 || len(s.Ringing()) != 1 {
			t.Errorf("it needs prices while it rings: %v, %v", s.Waiting(), s.Ringing())
		}
		w.prices(stock, "99")
		if a := w.get(id); a.State != Waiting || len(w.Snapshot().Ringing()) != 1 {
			t.Errorf("the notice must stay while it waits again: %+v", a)
		}
		w.Dismiss(id)
		pass(SendEvery)
		w.prices(stock, "99", "100")
		if a := w.get(id); a.State != Rang || a.Rings != 2 || a.Seen {
			t.Errorf("the second time: %+v", a)
		}
		if n := len(w.service.to(trade.Slack)); n != 2 {
			t.Errorf("%d messages", n)
		}
		w.DismissAll()
		if len(w.Snapshot().Ringing()) != 0 {
			t.Error("it still rings")
		}
	})
}

// The answer to the first message comes after the alert rang again. It says nothing
// about the second one.
func TestALateAnswer(t *testing.T) {
	inWindow(t, nil, func(t *testing.T, w *window) {
		w.service.answer = func(ctx context.Context, _ trade.Channel, _ trade.Note) error {
			select {
			case <-time.After(20 * time.Second):
			case <-ctx.Done():
			}
			return nil
		}
		draft := above("100", trade.Slack)
		draft.Again = back(t, "1")
		id := w.add(draft)
		w.prices(stock, "98", "98", "100", "98", "100")
		pass(30 * time.Second)
		if a := w.get(id); a.Rings != 2 || a.Deliveries[0] != (Delivery{Channel: trade.Slack}) {
			t.Errorf("after the first answer: %+v", a)
		}
		pass(20 * time.Second)
		if a := w.get(id); !a.Deliveries[0].Done || len(w.service.sent) != 2 {
			t.Errorf("after the second answer: %+v, sent %d", a, len(w.service.sent))
		}
	})
}

func TestAlertsSurviveARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cfg", "terminal", "alerts.json")
	synctest.Test(t, func(t *testing.T) {
		w := open(t, path, nil)
		w.service.answer = func(ctx context.Context, _ trade.Channel, _ trade.Note) error { <-ctx.Done(); return ctx.Err() }
		draft := Draft{Ref: coin, Direction: Moves, Percent: dec("2.5"), Base: dec("0.00001234"), Again: back(t, "0.5%"), Note: "é", Channels: trade.Channels()}
		moves := w.add(draft)
		crosses := w.add(Draft{Ref: stock, Direction: Crosses, Level: dec("100")})
		sending, queued := w.add(above("101", trade.Slack)), w.add(above("101", trade.Slack))
		w.prices(stock, "98", "98")
		w.prices(stock, "99", "101")
		pass(tickEvery) // a program that is killed now has all of it
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if list, lost, err := decode(data); err != nil || lost != 0 || !sameList(list, w.Snapshot().Alerts) {
			t.Errorf("the file has %s", data)
		}
		if err := w.stopRun(); err != nil {
			t.Fatal(err)
		}
		before := w.Snapshot()
		problems := []string{w.get(sending).Deliveries[0].Problem, w.get(queued).Deliveries[0].Problem}
		slices.Sort(problems)
		if want := []string{problemClosed, problemCut}; !slices.Equal(problems, want) {
			t.Errorf("the messages say %q, want %q", problems, want)
		}

		again := open(t, path, nil)
		defer func() { _ = again.stopRun() }()
		if s := again.Snapshot(); !sameList(s.Alerts, before.Alerts) || s.Problem != "" {
			t.Errorf("read back %+v\nwant %+v\n%s", s.Alerts, before.Alerts, s.Problem)
		}
		if a := again.get(moves); a.Condition() != w.get(moves).Condition() || a.Again.String() != "0.5%" {
			t.Errorf("read back %+v", a)
		}
		if a := again.get(crosses); a.State != Rang || !a.RangPrice.Equal(dec("101")) {
			t.Errorf("read back %+v", a)
		}
		pass(time.Minute)
		if len(again.service.sent) != 0 {
			t.Errorf("messages from before were sent: %+v", again.service.sent)
		}
	})
	if info, err := os.Stat(path); runtime.GOOS != "windows" && (err != nil || info.Mode().Perm() != 0o600) {
		t.Errorf("the permissions are %v, %v", info.Mode().Perm(), err)
	}
}

// The program was killed while messages were on their way. Nobody knows whether
// they arrived.
func TestMessagesAfterACrash(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	rang := Alert{
		ID: "a", Ref: stock, Direction: Rises, Level: dec("100"), State: Rang, Rings: 1,
		Deliveries: []Delivery{{Channel: trade.Slack}, {Channel: trade.Discord, Done: true}, {Channel: trade.Telegram, Problem: "no"}},
	}
	if err := os.WriteFile(path, encode([]Alert{rang}), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := Open(Config{File: path}).Snapshot().Alerts[0]; !same(got, rang) {
		t.Errorf("another window may be sending them: %+v", got)
	}
	want := slices.Clone(rang.Deliveries)
	want[0].Problem = problemCut
	if got := Open(Config{File: path, Deliver: true}).Snapshot().Alerts[0].Deliveries; !slices.Equal(got, want) {
		t.Errorf("%+v, want %+v", got, want)
	}
}

// The price passed the level while the terminal was closed.
func TestALevelReachedWhileClosed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	synctest.Test(t, func(t *testing.T) {
		w := open(t, path, nil)
		up, across := w.add(above("100")), w.add(Draft{Ref: stock, Direction: Crosses, Level: dec("100")})
		w.prices(stock, "98", "99")
		_ = w.stopRun()
		again := open(t, path, nil)
		defer func() { _ = again.stopRun() }()
		pass(time.Hour)
		again.prices(stock, "109", "110")
		for _, id := range []string{up, across} {
			if a := again.get(id); a.State != Rang || !a.RangPrice.Equal(dec("110")) {
				t.Errorf("%+v", a)
			}
		}
	})
}

func TestBadFiles(t *testing.T) {
	good := string(encode([]Alert{
		{ID: "a", Ref: stock, Direction: Rises, Level: dec("100"), State: Waiting},
		{ID: "b", Ref: stock, Direction: Falls, Level: dec("90"), State: Waiting},
	}))
	for _, test := range []struct {
		name, content string
		alerts        int
		problem       string
		kept, written bool
	}{
		{"no file", "", 0, "", false, true},
		{"good", good, 2, "", false, true},
		{"cut", good[:80], 0, "alerts.json could not be read", true, true},
		{"no version", `{"alerts":[]}`, 0, "alerts.json could not be read", true, true},
		{"one bad level", strings.Replace(good, `"90"`, `"-90"`, 1), 1, "1 of the alerts in alerts.json could not be read", true, true},
		{"no such state", strings.Replace(good, `"waiting"`, `"asleep"`, 1), 1, "1 of the alerts", true, true},
		{"the same id", strings.Replace(good, `"id": "b"`, `"id": "a"`, 1), 1, "1 of the alerts", true, true},
		{"a newer version", strings.Replace(good, `"version": 1`, `"version": 2`, 1), 2, "newer version", false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "secret-name")
			path := filepath.Join(dir, "alerts.json")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if test.content != "" {
				if err := os.WriteFile(path, []byte(test.content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			synctest.Test(t, func(t *testing.T) {
				w := open(t, path, nil)
				defer func() { _ = w.stopRun() }()
				s := w.Snapshot()
				if len(s.Alerts) != test.alerts || !strings.Contains(s.Problem, test.problem) || (s.Problem == "") != (test.problem == "") || strings.Contains(s.Problem, "secret") {
					t.Errorf("%d alerts, %q", len(s.Alerts), s.Problem)
				}
				kept, _ := filepath.Glob(filepath.Join(dir, "*.damaged-*"))
				if (len(kept) == 1) != test.kept {
					t.Errorf("kept %q", kept)
				}
				if test.kept {
					if data, err := os.ReadFile(kept[0]); err != nil || string(data) != test.content || !strings.Contains(s.Problem, filepath.Base(kept[0])) {
						t.Errorf("the copy has %q, %v; %q", data, err, s.Problem)
					}
				}
				w.add(above("120"))
				pass(tickEvery)
				data, _ := os.ReadFile(path)
				if written := strings.Contains(string(data), `"120"`); written != test.written {
					t.Errorf("the new alert was written: %t", written)
				}
				if !test.written && string(data) != test.content {
					t.Errorf("the file was changed: %s", data)
				}
			})
		})
	}
}

// The file is damaged while the terminal is open. What this window knows is not lost.
func TestAFileDamagedLater(t *testing.T) {
	for _, damage := range []struct{ name, old, new string }{
		{"one alert", `"100"`, `"-100"`},
		{"everything", `"version"`, `version`},
	} {
		t.Run(damage.name, func(t *testing.T) {
			inWindow(t, nil, func(t *testing.T, w *window) {
				w.add(above("100"))
				w.add(above("110"))
				pass(tickEvery)
				data, err := os.ReadFile(w.cfg.File)
				if err != nil {
					t.Fatal(err)
				}
				bad := strings.Replace(string(data), damage.old, damage.new, 1) + "\n"
				if err := os.WriteFile(w.cfg.File, []byte(bad), 0o600); err != nil {
					t.Fatal(err)
				}
				pass(lookEvery + tickEvery)
				s := w.Snapshot()
				if len(s.Alerts) != 2 || !strings.Contains(s.Problem, "alerts.damaged-") {
					t.Errorf("%d alerts, %q", len(s.Alerts), s.Problem)
				}
				if data, err := os.ReadFile(w.cfg.File); err != nil || !sameList(s.Alerts, must(decode(data))) {
					t.Errorf("the file has %s, %v", data, err)
				}
			})
		})
	}
}

func must(list []Alert, _ int, err error) []Alert {
	if err != nil {
		return nil
	}
	return list
}

// Changes that a newer version's file keeps this program from saving are reported
// at the end too.
func TestTheEndSaysWhatIsNotSaved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	if err := os.WriteFile(path, []byte(`{"version":2,"alerts":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		w := open(t, path, nil)
		pass(time.Second)
		if err := w.stopRun(); err != nil {
			t.Errorf("without changes: %v", err)
		}
		w = open(t, path, nil)
		w.add(above("100"))
		pass(time.Second)
		if err := w.stopRun(); err == nil || !strings.Contains(err.Error(), "newer version") {
			t.Errorf("with changes: %v", err)
		}
	})
}

// The clock of the computer is set back by an hour while the terminal is open.
func TestTheClockIsSetBack(t *testing.T) {
	inWindow(t, nil, func(t *testing.T, w *window) {
		id := w.add(above("100"))
		w.prices(stock, "99", "99")
		w.mu.Lock()
		w.heard = w.heard.Add(time.Hour)
		p := w.price(stock)
		p.at = p.at.Add(time.Hour)
		w.find(id).CreatedAt = w.heard
		next := *w.snapshot.Load()
		next.Since = w.heard
		w.snapshot.Store(&next)
		w.mu.Unlock()
		pass(time.Second)
		if !w.get(id).Silent {
			t.Error("there is no price at this hour yet, and nothing says so")
		}
		w.prices(stock, "101", "101.5")
		if a := w.get(id); a.State != Rang {
			t.Errorf("the prices are ignored: %+v", a)
		}
	})
}

func TestAFolderThatCannotBeWritten(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs folders that cannot be written")
	}
	inWindow(t, nil, func(t *testing.T, w *window) {
		dir := filepath.Dir(w.cfg.File)
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chmod(dir, 0o700) }()
		id := w.add(above("100"))
		w.prices(stock, "99", "99", "101")
		pass(time.Second)
		if got := w.Snapshot().Problem; got != "alerts.json could not be saved: permission denied." {
			t.Errorf("Problem = %q", got)
		}
		if w.get(id).State != Rang {
			t.Error("it does not ring without a file")
		}
		saved := func(when string) {
			t.Helper()
			data, err := os.ReadFile(w.cfg.File)
			if err != nil || !strings.Contains(string(data), w.Snapshot().Alerts[0].ID) || w.Snapshot().Problem != "" {
				t.Errorf("%s: the file has %s, %v; %q", when, data, err, w.Snapshot().Problem)
			}
		}
		allow := func(mode os.FileMode) {
			if err := os.Chmod(dir, mode); err != nil {
				t.Fatal(err)
			}
		}
		allow(0o700)
		pass(retryAfter + tickEvery)
		saved("later")

		allow(0o500)
		w.add(above("200"))
		pass(time.Second)
		if w.Snapshot().Problem == "" {
			t.Error("nothing says that it is not saved")
		}
		allow(0o700)
		if err := w.stopRun(); err != nil {
			t.Error(err)
		}
		saved("at the end")
	})
}

// A message that has gone out is not sent again when its alert comes from the file.
func TestAnAlertFromTheFileIsNotSentAgain(t *testing.T) {
	inWindow(t, nil, func(t *testing.T, w *window) {
		a := Alert{ID: "a", Ref: stock, Direction: Rises, Level: dec("100"), State: Rang, Rings: 1, RangAt: saved(time.Now()), Channels: []trade.Channel{trade.Slack}}
		a.Deliveries = []Delivery{{Channel: trade.Slack, Done: true}}
		if err := os.WriteFile(w.cfg.File, encode([]Alert{a}), 0o600); err != nil {
			t.Fatal(err)
		}
		pass(lookEvery + SendEvery)
		if got := w.get("a"); !same(got, a) || len(w.service.sent) != 0 {
			t.Errorf("%+v, sent %d", got, len(w.service.sent))
		}
	})
}

// Two terminals are open: the first holds the account and sends messages.
func TestTwoWindows(t *testing.T) {
	const shared = lookEvery + 2*tickEvery
	path := filepath.Join(t.TempDir(), "alerts.json")
	synctest.Test(t, func(t *testing.T) {
		first := open(t, path, nil)
		second := open(t, path, func(cfg *Config) { cfg.Deliver = false })
		defer func() { _, _ = first.stopRun(), second.stopRun() }()
		both := func(ref market.Ref, prices ...string) {
			for _, p := range prices {
				first.Price(ref, dec(p), time.Now())
				second.Price(ref, dec(p), time.Now())
				time.Sleep(100 * time.Millisecond)
			}
			synctest.Wait()
		}

		// Alerts added at the same moment are both kept, and each window has both.
		mine, other := first.add(above("100", trade.Slack)), second.add(above("200", trade.Slack))
		pass(shared)
		for _, w := range []*window{first, second} {
			if n := len(w.Snapshot().Alerts); n != 2 {
				t.Fatalf("a window has %d alerts", n)
			}
		}

		// Both ring, and one message goes out.
		both(stock, "99", "99", "101")
		if len(first.Snapshot().Ringing()) != 1 || len(second.Snapshot().Ringing()) != 1 {
			t.Error("a window does not ring")
		}
		pass(shared)
		if a := second.get(mine); a.Rings != 1 || len(a.Deliveries) != 1 || !a.Deliveries[0].Done {
			t.Errorf("the second window shows %+v", a)
		}
		if n := len(first.service.sent) + len(second.service.sent); n != 1 {
			t.Errorf("%d messages were sent", n)
		}

		// A notice dismissed in one window goes away in the other.
		second.Dismiss(mine)
		pass(shared)
		if len(first.Snapshot().Ringing()) != 0 {
			t.Error("the first window still rings")
		}

		// Only the second window gets this price. The first one sends for it.
		second.prices(stock, "101", "201")
		pass(shared + SendEvery)
		if a := first.get(other); a.State != Rang || len(a.Deliveries) != 1 || !a.Deliveries[0].Done || len(first.service.sent) != 2 {
			t.Errorf("the first window has %+v and sent %d", a, len(first.service.sent))
		}

		// It is added in the second window and rings before the first one knows of it.
		second.prices(coin, "5", "5")
		draft := Draft{Ref: coin, Direction: Rises, Level: dec("6"), Again: back(t, "1"), Channels: []trade.Channel{trade.Slack}}
		quick := second.add(draft)
		second.prices(coin, "6")
		pass(shared + SendEvery)
		if a := second.get(quick); a.Rings != 1 || len(a.Deliveries) != 1 || !a.Deliveries[0].Done || len(first.service.sent) != 3 {
			t.Errorf("the second window has %+v, and the first one sent %d", a, len(first.service.sent))
		}
		second.prices(coin, "4.9", "5", "6")
		if a := second.get(quick); a.Rings != 2 || len(a.Deliveries) != 0 {
			t.Errorf("the second time it says already %+v", a)
		}
		pass(shared + SendEvery)
		if a := second.get(quick); a.Rings != 2 || len(a.Deliveries) != 1 || !a.Deliveries[0].Done || len(first.service.sent) != 4 {
			t.Errorf("the second window has %+v, and the first one sent %d", a, len(first.service.sent))
		}
		first.Remove(quick)
		pass(shared)

		// An alert removed in one window does not come back from the other.
		first.Remove(mine)
		second.add(above("300"))
		pass(shared)
		for _, w := range []*window{first, second} {
			if s := w.Snapshot(); len(s.Alerts) != 2 || slices.ContainsFunc(s.Alerts, func(a Alert) bool { return a.ID == mine }) {
				t.Errorf("a window has %+v", s.Alerts)
			}
		}
	})
}

func TestMerge(t *testing.T) {
	at := time.Date(2026, 12, 24, 9, 30, 0, 0, time.UTC)
	base := Alert{ID: "a", Ref: stock, Direction: Rises, Level: dec("100"), State: Waiting, Channels: []trade.Channel{trade.Slack}, CreatedAt: at}
	rang := func(a Alert, times int) Alert {
		a.State, a.Rings, a.RangAt, a.RangPrice = Rang, times, at.Add(time.Duration(times)*time.Minute), dec("101")
		return a
	}
	edit := func(a Alert, change func(*Alert)) Alert { change(&a); return a }
	pending := edit(rang(base, 1), func(a *Alert) { a.Deliveries = []Delivery{{Channel: trade.Slack}} })
	done := edit(pending, func(a *Alert) { a.Deliveries = []Delivery{{Channel: trade.Slack, Done: true}} })
	again := edit(rang(base, 2), func(a *Alert) { a.Deliveries = pending.Deliveries })
	seen := func(a Alert) Alert { return edit(a, func(a *Alert) { a.Seen = true }) }
	list := func(alerts ...Alert) []Alert { return alerts }
	for _, test := range []struct {
		name               string
		base, mine, theirs []Alert
		want               []Alert
	}{
		{"nothing changed", list(base), list(base), list(base), list(base)},
		{"it rang there", list(base), list(base), list(pending), list(pending)},
		{"it rang here", list(base), list(pending), list(base), list(pending)},
		{"it rang in both, and one of them sends", list(base), list(rang(base, 1)), list(pending), list(pending)},
		{"the same, seen from the other", list(base), list(pending), list(rang(base, 1)), list(pending)},
		{"it rang again in both, and one of them sends", list(seen(done)), list(rang(base, 2)), list(again), list(again)},
		{"the same again, seen from the other", list(seen(done)), list(again), list(rang(base, 2)), list(again)},
		{"dismissed here and delivered there", list(pending), list(seen(pending)), list(done), list(seen(done))},
		{"delivered here and dismissed there", list(pending), list(done), list(seen(pending)), list(seen(done))},
		{"dismissed here, and it rang again there", list(rang(base, 1)), list(seen(rang(base, 1))), list(rang(base, 2)), list(rang(base, 2))},
		{"armed again here and dismissed there", list(done), list(edit(base, func(a *Alert) { a.Rings = 1 })), list(seen(done)), list(edit(base, func(a *Alert) { a.Rings, a.Seen = 1, true }))},
		{"removed here", list(base), nil, list(base), nil},
		{"removed here while it rang there", list(base), nil, list(pending), nil},
		{"removed there while it rang here", list(base), list(pending), nil, nil},
		{"added here", nil, list(base), nil, list(base)},
		{"added there", nil, nil, list(base), list(base)},
	} {
		if got := merge(test.base, test.mine, test.theirs); !sameList(got, test.want) {
			t.Errorf("%s:\n%s\nwant\n%s", test.name, encode(got), encode(test.want))
		}
	}
}

func TestRedacted(t *testing.T) {
	s := &Snapshot{
		Problem: "secret", Tests: map[trade.Channel]Delivery{trade.Slack: {Problem: "secret"}, trade.Discord: {Done: true}},
		Alerts: []Alert{{ID: "a", Ref: stock, Note: "secret", Deliveries: []Delivery{{Problem: "secret"}, {Done: true}}}, {ID: "b"}},
	}
	before := fmt.Sprintf("%+v", s)
	got := s.Redacted()
	if text := fmt.Sprintf("%+v", got); strings.Contains(text, "secret") || strings.Count(text, desk.Hidden) != 4 || got.Alerts[0].ID != "a" {
		t.Errorf("redacted: %s", text)
	}
	if fmt.Sprintf("%+v", s) != before {
		t.Error("the original was changed")
	}
}

// Everything at once, for the race detector.
func TestConcurrentUse(t *testing.T) {
	inWindow(t, nil, func(t *testing.T, w *window) {
		var all sync.WaitGroup
		for worker := range 4 {
			all.Go(func() {
				changed, stop := w.Listen()
				defer stop()
				for i := range 50 {
					ref := market.Ref{Exchange: "NSE", Symbol: fmt.Sprint(i % 5)}
					draft := Draft{Ref: ref, Direction: Rises, Level: dec("100"), Again: back(t, "1"), Channels: []trade.Channel{trade.Slack}}
					id, err := w.Add(draft)
					if err != nil && !errors.Is(err, ErrReached) && !errors.Is(err, ErrTooMany) {
						t.Error(err)
					}
					w.Price(ref, dec(fmt.Sprint(98+(i+worker)%4)), time.Now())
					_ = w.Snapshot().Ringing()
					w.Dismiss(id)
					if i%2 == 0 {
						w.Remove(id)
					}
					_ = w.Rearm(id, dec("98"))
					time.Sleep(50 * time.Millisecond)
				}
				_ = len(changed)
			})
		}
		all.Wait()
	})
}

func BenchmarkPriceWithoutAnAlert(b *testing.B) {
	service := &fakeService{}
	a := Open(Config{File: filepath.Join(b.TempDir(), "alerts.json"), Notifier: service, Pace: service})
	for i := range MaxAlerts {
		if _, err := a.Add(Draft{Ref: market.Ref{Exchange: "NSE", Symbol: fmt.Sprint(i)}, Direction: Rises, Level: dec("100")}); err != nil {
			b.Fatal(err)
		}
	}
	last := dec("99.95")
	b.ReportAllocs()
	for b.Loop() {
		a.Price(stock, last, time.Now())
	}
}

func BenchmarkPriceNotReached(b *testing.B) {
	service := &fakeService{}
	a := Open(Config{File: filepath.Join(b.TempDir(), "alerts.json"), Notifier: service, Pace: service})
	for range 5 {
		if _, err := a.Add(above("100")); err != nil {
			b.Fatal(err)
		}
	}
	last := dec("99.95")
	b.ReportAllocs()
	for b.Loop() {
		a.Price(stock, last, time.Now())
	}
}
