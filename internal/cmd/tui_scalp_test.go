package cmd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/terminal"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
	"github.com/spf13/cobra"
)

func TestTheSelectionForTheScalper(t *testing.T) {
	ref := func(exchange, symbol string) market.Ref { return market.Ref{Exchange: exchange, Symbol: symbol} }
	near := market.Date{Year: 2026, Month: time.December, Day: 29}
	last := func(exchange string, product market.Product) store.Choice {
		return store.Choice{Ref: ref(exchange, "LAST"), Product: product}
	}
	for _, test := range []struct {
		name string
		left terminal.Leaving
		last store.Choice
		want engine.Start
		note string
	}{
		{
			"a call opens its chain",
			terminal.Leaving{Symbol: ref("NFO", "NIFTY29DEC2624500CE")},
			store.Choice{},
			engine.Start{Symbol: "NIFTY", Exchange: "NFO", Expiry: near},
			"",
		},
		{
			"a put on another exchange",
			terminal.Leaving{Symbol: ref("MCX", "CRUDEOIL19JAN277100.5PE")},
			last("NFO", market.ProductMIS),
			engine.Start{Symbol: "CRUDEOIL", Exchange: "MCX", Expiry: market.Date{Year: 2027, Month: time.January, Day: 19}, Product: market.ProductMIS},
			"",
		},
		{
			"a chain",
			terminal.Leaving{Symbol: ref("NFO", "NIFTY"), Expiry: near.AddDays(7)},
			last("NFO", market.ProductNRML),
			engine.Start{Symbol: "NIFTY", Exchange: "NFO", Expiry: near.AddDays(7), Product: market.ProductNRML},
			"",
		},
		{
			"a future",
			terminal.Leaving{Symbol: ref("NFO", "NIFTY29DEC26FUT")},
			store.Choice{},
			engine.Start{Symbol: "NIFTY29DEC26FUT", Exchange: "NFO"},
			"",
		},
		{
			"a share, for which the product of the options is none",
			terminal.Leaving{Symbol: ref("NSE", "ABC")},
			last("NFO", market.ProductNRML),
			engine.Start{Symbol: "ABC", Exchange: "NSE"},
			"",
		},
		{
			"a share in cash",
			terminal.Leaving{Symbol: ref("BSE", "ABC")},
			last("NSE", market.ProductCNC),
			engine.Start{Symbol: "ABC", Exchange: "BSE", Product: market.ProductCNC},
			"",
		},
		{
			"a coin",
			terminal.Leaving{Symbol: ref("CRYPTO", "BTCUSDFUT")},
			store.Choice{},
			engine.Start{Symbol: "BTCUSDFUT", Exchange: "CRYPTO"},
			"",
		},
		{
			"an exchange that is not known here",
			terminal.Leaving{Symbol: ref("LSE", "VOD")},
			last("NSE", market.ProductMIS),
			engine.Start{Symbol: "VOD", Exchange: "LSE"},
			"",
		},
		{
			"the same one again",
			terminal.Leaving{Symbol: ref("LSE", "VOD")},
			last("LSE", market.ProductMIS),
			engine.Start{Symbol: "VOD", Exchange: "LSE", Product: market.ProductMIS},
			"",
		},
		{
			"an option of one that is not known here",
			terminal.Leaving{Symbol: ref("LIFFE", "FTSE29DEC268500CE")},
			store.Choice{},
			engine.Start{Symbol: "FTSE", Exchange: "LIFFE", Expiry: near},
			"",
		},
		{
			"an index",
			terminal.Leaving{Symbol: ref("NSE_INDEX", "NIFTY")},
			last("NFO", market.ProductMIS),
			engine.Start{},
			"NIFTY is an index and cannot be traded, so this is the last symbol of the scalper.",
		},
		{
			"nothing",
			terminal.Leaving{},
			last("NFO", market.ProductMIS),
			engine.Start{},
			"Nothing was selected in the terminal, so this is the last symbol of the scalper.",
		},
		{
			"nothing at the first start",
			terminal.Leaving{},
			store.Choice{},
			engine.Start{},
			"Nothing was selected in the terminal. Search for a symbol with /.",
		},
		{
			"a symbol without an exchange",
			terminal.Leaving{Symbol: ref("", "ABC")},
			last("NFO", market.ProductMIS),
			engine.Start{},
			"Nothing was selected in the terminal, so this is the last symbol of the scalper.",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, note := scalpSelected(test.left, test.last)
			if got != test.want || note != test.note {
				t.Errorf("got %+v and %q, want %+v and %q", got, note, test.want, test.note)
			}
		})
	}
}

// Everything that the scalper prints when it ends is a notice of the terminal too, and
// none of them shows a quantity while the figures are hidden.
func TestWhatTheScalperLeavesToTheTerminal(t *testing.T) {
	quantity := decimal.NewFromInt(7531)
	position := func(symbol string, stop engine.Stop) engine.Position {
		return engine.Position{Key: market.Key{Exchange: "NFO", Symbol: symbol}, Mode: trade.ModeLive, Quantity: quantity, Here: quantity, Stop: stop}
	}
	set := market.Protection{Stop: market.Offset{Value: decimal.NewFromInt(10)}}
	order := engine.Order{
		Instrument: market.Instrument{Ref: market.Ref{Exchange: "NFO", Symbol: "D"}}, Mode: trade.ModeLive, Side: trade.Buy, Quantity: quantity,
		Purpose: store.PurposeEntry, State: engine.OrderQueued,
	}
	left := leftOvers(&engine.Snapshot{
		Switch: engine.Switch{Running: true, To: trade.ModeLive},
		Positions: []engine.Position{
			position("A", engine.Stop{State: engine.StopWorking, Protection: set}), position("B", engine.Stop{State: engine.StopAtBroker, Protection: set}), position("C", engine.Stop{}),
		},
		Orders: []engine.Order{order},
	})
	want := []terminal.Notice{
		{Level: ticket.LevelWarning, Text: "The scalper asked the server to switch to LIVE, which it has not confirmed. Look at the mode before you trade."},
		{
			Level: ticket.LevelMustAccept, Text: "NO STOP RUNS for A on NFO (LIVE), 7531 still open. Its stop runs only in the scalper: press K.",
			Hidden: "NO STOP RUNS for A on NFO (LIVE), still open. Its stop runs only in the scalper: press K.",
		},
		{Level: ticket.LevelNote, Text: "A stop order at the broker stays for B on NFO (LIVE), 7531 still open.", Hidden: "A stop order at the broker stays for B on NFO (LIVE), still open."},
		{Level: ticket.LevelWarning, Text: "NO STOP is set for C on NFO (LIVE), 7531 still open.", Hidden: "NO STOP is set for C on NFO (LIVE), still open."},
		{
			Level: ticket.LevelWarning, Text: "Not finished: BUY 7531 D on NFO (LIVE), waiting for approval. What it opens has no stop while openalgo scalp is not running.",
			Hidden: "Not finished: BUY D on NFO (LIVE), waiting for approval. What it opens has no stop while openalgo scalp is not running.",
		},
	}
	if len(left) != len(want) {
		t.Fatalf("%d notices, want %d", len(left), len(want))
	}
	for i, l := range left {
		if l.notice != want[i] {
			t.Errorf("notice %d is\n%+v, want\n%+v", i, l.notice, want[i])
		}
		if l.words == "" {
			t.Errorf("nothing is printed for %q", l.notice.Text)
		}
	}

	ended := leftOvers(&engine.Snapshot{HeldBy: &store.Holder{PID: 1}, HolderEnded: true})
	if len(ended) != 1 || ended[0].notice.Level != ticket.LevelMustAccept || !strings.HasPrefix(ended[0].notice.Text, "NO STOP RUNS") {
		t.Errorf("after the end of the window that traded: %+v", ended)
	}
	if failed := scalperFailed("HAS ENDED", errors.New("order 7531 failed")); strings.Contains(failed.Hidden, "7531") || !strings.Contains(failed.Text, "7531") {
		t.Errorf("an error becomes %+v", failed)
	}
}

// An entry that is still open, or of which nobody knows how much filled, must not end with
// the program without a word.
func TestWhatIsSaidOfAnEntryAtTheEnd(t *testing.T) {
	quantity, limit := decimal.NewFromInt(7531), decimal.RequireFromString("114.60")
	filled := func(n int64) decimal.NullDecimal { return decimal.NewNullDecimal(decimal.NewFromInt(n)) }
	const place = "D on NFO (LIVE)"
	for name, test := range map[string]struct {
		order        engine.Order
		want, hidden string
	}{
		"a limit entry that is open": {
			engine.Order{Purpose: store.PurposeEntry, Side: trade.Buy, State: engine.OrderWorking, Limit: limit},
			"Not finished: BUY 7531 " + place + ", working, can fill up to 114.60. Cancel it at your broker: what it opens has no stop while openalgo scalp is not running.",
			"Not finished: BUY " + place + ", working, can fill up to 114.60. Cancel it at your broker: what it opens has no stop while openalgo scalp is not running.",
		},
		"a limit entry to sell": {
			engine.Order{Purpose: store.PurposeReentry, Side: trade.Sell, State: engine.OrderUnknown, Limit: limit},
			"Not finished: SELL 7531 " + place + ", unknown, can fill down to 114.60. Cancel it at your broker: what it opens has no stop while openalgo scalp is not running.",
			"Not finished: SELL " + place + ", unknown, can fill down to 114.60. Cancel it at your broker: what it opens has no stop while openalgo scalp is not running.",
		},
		"nobody knows how much filled": {
			engine.Order{Purpose: store.PurposeEntry, Side: trade.Buy, State: engine.OrderCancelled, Limit: limit},
			"BUY 7531 " + place + " was cancelled, and it is not known how much of it filled. Look at your positions: what it opened has no stop.",
			"BUY " + place + " was cancelled, and it is not known how much of it filled. Look at your positions: what it opened has no stop.",
		},
		"the books can be late": {
			engine.Order{Purpose: store.PurposeEntry, Side: trade.Buy, State: engine.OrderCancelled, Limit: limit, Filled: filled(0), MayGrow: true},
			"BUY 7531 " + place + " was cancelled a moment ago, and the books can still show that more of it filled. Look at your positions: that part has no stop.",
			"BUY " + place + " was cancelled a moment ago, and the books can still show that more of it filled. Look at your positions: that part has no stop.",
		},
		"nothing filled":    {engine.Order{Purpose: store.PurposeEntry, Side: trade.Buy, State: engine.OrderCancelled, Limit: limit, Filled: filled(0)}, "", ""},
		"a cancelled close": {engine.Order{Purpose: store.PurposeClose, Side: trade.Sell, State: engine.OrderCancelled}, "", ""},
	} {
		test.order.Instrument, test.order.Mode, test.order.Quantity = market.Instrument{Ref: market.Ref{Exchange: "NFO", Symbol: "D"}}, trade.ModeLive, quantity
		left := leftOvers(&engine.Snapshot{Orders: []engine.Order{test.order}})
		if test.want == "" {
			if len(left) != 0 {
				t.Errorf("%s: %+v", name, left)
			}
			continue
		}
		want := leftOver{test.want, terminal.Notice{Level: ticket.LevelWarning, Text: test.want, Hidden: test.hidden}}
		if len(left) != 1 || left[0] != want {
			t.Errorf("%s:\n%+v, want\n%+v", name, left, want)
		}
	}
}

// asking is an engine that answers Quit in its own way.
type asking struct {
	engine.Engine
	done, changed chan struct{}
	quit          func(e *asking)
	snap          engine.Snapshot
}

func (e *asking) Send(c engine.Command) bool {
	if _, ok := c.(engine.Quit); ok && e.quit != nil {
		e.quit(e)
	}
	return true
}
func (e *asking) Done() <-chan struct{}      { return e.done }
func (e *asking) Changed() <-chan struct{}   { return e.changed }
func (e *asking) Snapshot() *engine.Snapshot { return &e.snap }

// After a failure of the screen the terminal comes back only if no stop needs the engine.
func TestAnEngineWithoutAScreen(t *testing.T) {
	for _, test := range []struct {
		name string
		quit func(e *asking)
		want bool
	}{
		{"nothing is open", func(e *asking) { e.changed <- struct{}{}; close(e.done) }, true},
		{"a stop is open", func(e *asking) {
			e.snap.Questions = []engine.Question{{Kind: engine.AskQuit}}
			e.changed <- struct{}{}
		}, false},
		{"it does not answer", nil, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				if got := quits(&asking{done: make(chan struct{}), changed: make(chan struct{}, 1), quit: test.quit}); got != test.want {
					t.Errorf("it ends: %t, want %t", got, test.want)
				}
			})
		})
	}
}

// The system can free the lock a moment after the other screen has closed.
func TestTheLockComesFree(t *testing.T) {
	setupTestOutput(t)
	dir := t.TempDir()
	first, err := openState(dir)
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(100*time.Millisecond, func() { _ = first.Close() })
	second, err := openState(dir)
	if err != nil {
		t.Fatal(err)
	}
	if second.HeldBy() != nil {
		t.Error("it only watches")
	}
	if third, err := openState(dir); err != nil || third.HeldBy() == nil {
		t.Errorf("two of them trade, %v", err)
	} else {
		_ = third.Close()
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
}

// A signal can arrive while neither screen is open. Then none opens any more.
func TestASignalBetweenTheScreens(t *testing.T) {
	isolateConfig(t)
	setupTestOutput(t)
	cfg.APIKey, cfg.BaseURL, cfg.WSURL = "key", "http://127.0.0.1:1/api/v1", "ws://127.0.0.1:1"
	ctx, stop := context.WithCancel(context.Background())
	stop()
	var said bytes.Buffer
	end, err := openScalper(ctx, &lastWords{w: &said}, scalper{maxLots: 1, from: &terminal.Leaving{}, words: "an open order\n"})
	if err != nil || !end.over || end.shown || end.words+said.String() != "an open order\n" {
		t.Errorf("ended with %+v, %v, and said %q", end, err, said.String())
	}
}

// A scalper that does not start has no key of its own, so the one that asked for it is still
// the last: held down, it must not count again.
func TestTheKeyBeforeAScalperThatDoesNotStart(t *testing.T) {
	dir := isolateConfig(t)
	setupTestOutput(t)
	cfg.APIKey, cfg.BaseURL, cfg.WSURL = "key", "http://127.0.0.1:1/api/v1", "ws://127.0.0.1:1"
	if err := os.MkdirAll(filepath.Join(dir, "scalp", "scalp.log"), 0o700); err != nil {
		t.Fatal(err)
	}
	end, err := openScalper(context.Background(), &lastWords{w: io.Discard}, scalper{maxLots: 1, from: &terminal.Leaving{Key: "K"}})
	if err == nil || end.over || end.shown || end.key != "K" {
		t.Errorf("ended with %+v, %v", end, err)
	}
}

// A server that takes the connection for the live prices and says nothing does not leave
// the trader without a screen.
func TestASilentServerDoesNotHoldUpTheChange(t *testing.T) {
	server, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = server.Close() }()
	feed := stream.Open(stream.SessionConfig{URL: "ws://" + server.Addr().String(), APIKey: "key"})
	conn, err := server.Accept()
	if err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	closeFeed(feed)
	if took := time.Since(began); took > 3*time.Second {
		t.Errorf("it took %s", took)
	}
	_ = conn.Close()
	_ = feed.Close() // so that nothing is left of it
}

// The help must not promise that a key does nothing which closes a position.
func TestTheHelpNamesTheKeysThatAlwaysWork(t *testing.T) {
	for cmd, want := range map[*cobra.Command]string{
		tuiCmd:   "Those that close always work: x and h close the selected position or half of it, F6 closes all that was opened there, and F7 cancels its orders.",
		scalpCmd: "The keys that get you out always work at once: x and h close the selected position or half of it, F6 closes all that was opened here, and F7 cancels the orders placed here.",
	} {
		if help := strings.Join(strings.Fields(cmd.Long), " "); !strings.Contains(help, want) {
			t.Errorf("the help of %s does not say %q but %q", cmd.Name(), want, help)
		}
	}
}

// The scalper looks for its own lost orders by what they look like, and an order of the
// terminal is none of them.
func TestTheOrdersOfTheTerminalAreSetApart(t *testing.T) {
	setupTestOutput(t)
	state, err := openState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = state.Close() }()
	at := time.Date(2026, 12, 24, 11, 0, 0, 0, time.UTC)
	day := &store.Day{Date: market.DateOf(at, time.UTC), Clock: "NFO", Limit: &store.LossLimit{Amount: decimal.NewFromInt(5000), Currency: "INR", LockedAt: at}}
	for _, mode := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		if err := state.Save(store.State{Mode: mode, Orders: []store.Order{{ID: "lost", SeenIDs: []string{"1"}}, {ID: "known", OrderID: "2"}}, Day: day}); err != nil {
			t.Fatal(err)
		}
	}
	setApart(state, map[trade.Mode][]string{trade.ModeLive: {"7", "8"}}, slog.New(slog.DiscardHandler))
	for mode, want := range map[trade.Mode][]string{trade.ModeLive: {"1", "7", "8"}, trade.ModeSandbox: {"1"}} {
		saved, err := state.Load(mode)
		if err != nil || len(saved.Orders) != 2 || !slices.Equal(saved.Orders[0].SeenIDs, want) || len(saved.Orders[1].SeenIDs) != 0 {
			t.Errorf("%s: %+v, %v", mode, saved.Orders, err)
		}
		if d := saved.Day; d == nil || d.Date != day.Date || d.Limit == nil || !d.Limit.LockedAt.Equal(at) {
			t.Errorf("%s: the loss limit of the day is lost: %+v", mode, d)
		}
	}
}
