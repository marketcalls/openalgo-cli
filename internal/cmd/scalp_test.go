package cmd

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// TestScalpNeedsATerminal checks that a script or an agent gets an error instead
// of a program that waits for keys for ever.
func TestScalpNeedsATerminal(t *testing.T) {
	isolateConfig(t)
	t.Setenv("OPENALGO_API_KEY", smokeKey)
	_, err := runRoot(t, "scalp", "--symbol", "NIFTY", "--exchange", "NFO")
	if err == nil || !strings.Contains(err.Error(), "full-screen program") {
		t.Fatalf("got %v", err)
	}
	if code := exitCodeOf(err); code != 1 {
		t.Errorf("exit code %d, want 1", code)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("OPENALGO_CONFIG_DIR"), "scalp")); err == nil {
		t.Error("something was written to disk")
	}
}

func TestScalpStart(t *testing.T) {
	points := func(text string) market.Offset {
		o, err := market.ParseOffset(text)
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	tests := []struct {
		args    []string
		want    engine.Start
		wantErr string
	}{
		{nil, engine.Start{}, ""},
		{
			[]string{"--symbol", "nifty", "--exchange", "nfo", "--expiry", "29DEC26", "--lots", "2", "--product", "nrml", "--sl", "10", "--target", "5%"},
			engine.Start{
				Symbol: "NIFTY", Exchange: "NFO", Expiry: market.Date{Year: 2026, Month: 12, Day: 29}, Lots: 2, Product: market.ProductNRML,
				Protection: &market.Protection{Stop: points("10"), Target: points("5%")},
			},
			"",
		},
		{[]string{"--sl", ""}, engine.Start{Protection: &market.Protection{}}, ""},
		{[]string{"--symbol", "NIFTY"}, engine.Start{}, "belong together"},
		{[]string{"--exchange", "NFO"}, engine.Start{}, "belong together"},
		{[]string{"--expiry", "29DEC26"}, engine.Start{}, "--expiry needs"},
		{[]string{"--symbol", "NIFTY", "--exchange", "NFO", "--expiry", "soon"}, engine.Start{}, "--expiry"},
		{[]string{"--lots", "0"}, engine.Start{}, "--lots"},
		{[]string{"--lots", "-1"}, engine.Start{}, "--lots"},
		{[]string{"--lots", "21"}, engine.Start{}, "--max-lots"},
		{[]string{"--lots", "21", "--max-lots", "25"}, engine.Start{Lots: 21}, ""},
		{[]string{"--product", "BO"}, engine.Start{}, "--product"},
		{[]string{"--sl", "ten"}, engine.Start{}, "--sl"},
		{[]string{"--sl", "-5"}, engine.Start{}, "--sl"},
		{[]string{"--sl", "120%"}, engine.Start{}, "stop"},
	}
	for _, test := range tests {
		t.Run(strings.Join(test.args, " "), func(t *testing.T) {
			resetFlags(scalpCmd)
			t.Cleanup(func() { resetFlags(scalpCmd) })
			if err := scalpCmd.ParseFlags(test.args); err != nil {
				t.Fatal(err)
			}
			got, err := scalpStart(scalpCmd)
			if test.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantErr) {
					t.Fatalf("got error %v, want %q", err, test.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if (got.Protection == nil) != (test.want.Protection == nil) {
				t.Fatalf("protection %v, want %v", got.Protection, test.want.Protection)
			}
			if got.Protection != nil {
				for _, pair := range [][2]market.Offset{
					{got.Protection.Stop, test.want.Protection.Stop}, {got.Protection.Target, test.want.Protection.Target}, {got.Protection.Trail, test.want.Protection.Trail},
				} {
					if pair[0].String() != pair[1].String() {
						t.Errorf("protection %v, want %v", got.Protection, test.want.Protection)
					}
				}
			}
			got.Protection, test.want.Protection = nil, nil
			if got != test.want {
				t.Errorf("got %+v, want %+v", got, test.want)
			}
		})
	}
}

// endedEngine is an engine that has ended with a snapshot.
type endedEngine struct {
	engine.Engine
	snap engine.Snapshot
}

func (e endedEngine) Snapshot() *engine.Snapshot { return &e.snap }

func TestScalpSaysWhatIsLeft(t *testing.T) {
	position := func(symbol, here string, stop engine.Stop) engine.Position {
		quantity := decimal.RequireFromString(here)
		return engine.Position{Key: market.Key{Exchange: "NFO", Symbol: symbol}, Mode: trade.ModeLive, Quantity: quantity, Here: quantity, Stop: stop}
	}
	order := func(symbol string, side trade.Side, purpose store.Purpose, state engine.OrderState) engine.Order {
		in := market.Instrument{Ref: market.Ref{Exchange: "NFO", Symbol: symbol}}
		return engine.Order{Instrument: in, Mode: trade.ModeLive, Side: side, Quantity: decimal.NewFromInt(65), Purpose: purpose, State: state}
	}
	set := market.Protection{Stop: market.Offset{Value: decimal.NewFromInt(10)}}
	elsewhere := position("D", "5", engine.Stop{})
	elsewhere.Here = decimal.Zero
	snap := engine.Snapshot{Positions: []engine.Position{
		position("A", "65", engine.Stop{State: engine.StopWorking, Protection: set}),
		position("B", "-65", engine.Stop{State: engine.StopAtBroker, Protection: set}),
		position("C", "130", engine.Stop{}),
		elsewhere,
	}, Orders: []engine.Order{
		order("E", trade.Buy, store.PurposeEntry, engine.OrderQueued),
		order("F", trade.Sell, store.PurposeClose, engine.OrderUnknown),
		order("G", trade.Buy, store.PurposeEntry, engine.OrderFilled),
		order("H", trade.Buy, store.PurposeEntry, engine.OrderNotSent),
	}}
	const want = `Still open: 65 A on NFO (LIVE). Its stop does not run until you start openalgo scalp again.
Still open: -65 B on NFO (LIVE). A stop order at the broker stays.
Still open: 130 C on NFO (LIVE). It has no stop.
Not finished: BUY 65 E on NFO (LIVE), waiting for approval. What it opens has no stop while openalgo scalp is not running.
Not finished: SELL 65 F on NFO (LIVE), unknown. Look it up at your broker.
`
	ran := make(chan error, 1)
	problem := errors.New("a problem")
	ran <- problem
	var out bytes.Buffer
	if err := endScalp(context.Background(), &out, endedEngine{snap: snap}, ran); !errors.Is(err, problem) {
		t.Errorf("returned %v", err)
	}
	if out.String() != want {
		t.Errorf("said %q, want %q", out.String(), want)
	}

	out.Reset()
	ran <- nil
	switching := engine.Snapshot{Switch: engine.Switch{Running: true, To: trade.ModeLive}}
	if err := endScalp(context.Background(), &out, endedEngine{snap: switching}, ran); err != nil || !strings.Contains(out.String(), "asked to switch to LIVE and has not confirmed it") {
		t.Errorf("during a switch it returned %v and said %q", err, out.String())
	}

	snap.HeldBy = &store.Holder{PID: 1}
	out.Reset()
	ran <- nil
	if err := endScalp(context.Background(), &out, endedEngine{snap: snap}, ran); err != nil || out.Len() > 0 {
		t.Errorf("a watching terminal returned %v and said %q", err, out.String())
	}

	snap.HolderEnded = true
	ran <- nil
	if err := endScalp(context.Background(), &out, endedEngine{snap: snap}, ran); err != nil || !strings.Contains(out.String(), "so no stop runs") {
		t.Errorf("a terminal that watched a dead one returned %v and said %q", err, out.String())
	}
}

func TestScalpLog(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "scalp.log")
	if err := os.WriteFile(path, make([]byte, maxScalpLog+1), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := openScalpLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if n, err := (withoutKey{f, smokeKey}).Write([]byte("key=" + smokeKey + " end")); err != nil || n != len(smokeKey)+8 {
		t.Fatalf("wrote %d, %v", n, err)
	}
	if got, _ := os.ReadFile(path); string(got) != "key=[REDACTED] end" {
		t.Errorf("the log has %q", got)
	}
	if _, err := os.Stat(path + ".old"); err != nil {
		t.Error("the log before it was not kept")
	}
}

// TestScalpHelpSaysWhatWorksWhileScalpingIsOff: the keys that close a position work all
// the time. Who reads that no key sends an order yet would try them out.
func TestScalpHelpSaysWhatWorksWhileScalpingIsOff(t *testing.T) {
	help := strings.Join(strings.Fields(scalpCmd.Long), " ")
	for _, want := range []string{
		"No key opens a position until you press a and then Enter",
		"choosing another symbol",
		"only watches",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("the help does not say %q", want)
		}
	}
}
