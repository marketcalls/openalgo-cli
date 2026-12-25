package cmd

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// TestTUINeedsATerminal checks that a script or an agent gets an error instead of a
// program that waits for keys for ever.
func TestTUINeedsATerminal(t *testing.T) {
	isolateConfig(t)
	t.Setenv("OPENALGO_API_KEY", smokeKey)
	_, err := runRoot(t, "tui")
	if err == nil || !strings.Contains(err.Error(), "full-screen program") {
		t.Fatalf("got %v", err)
	}
	if code := exitCodeOf(err); code != 1 {
		t.Errorf("exit code %d, want 1", code)
	}
	for _, folder := range []string{"terminal", "scalp"} {
		if _, err := os.Stat(filepath.Join(os.Getenv("OPENALGO_CONFIG_DIR"), folder)); err == nil {
			t.Errorf("%s was written to disk", folder)
		}
	}
	if tuiCmd.GroupID != "trading" {
		t.Errorf("it is in the group %q", tuiCmd.GroupID)
	}
}

// TestTUIHelpSaysWhatItDoesNotDo: who comes from the scalper must read that nothing
// watches a position here, and a profile does not choose the mode.
func TestTUIHelpSaysWhatItDoesNotDo(t *testing.T) {
	if !strings.Contains(tuiCmd.Long, "The terminal runs no stops") {
		t.Error("the help does not say that no stops run")
	}
	if strings.Contains(tuiCmd.Example, "sandbox") {
		t.Error("an example looks as if a profile chooses sandbox mode")
	}
}

func TestTUINotices(t *testing.T) {
	dir := t.TempDir()
	open := func() store.Store {
		t.Helper()
		s, err := store.Open(dir, "acct")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	quiet := slog.New(slog.DiscardHandler)
	first := open()
	if got := tuiNotices(first, quiet); len(got) != 0 {
		t.Errorf("nothing is saved, and it says %q", got)
	}

	position := func(symbol string, stop *store.Stop) store.Position {
		return store.Position{Ref: market.Ref{Exchange: "NFO", Symbol: symbol}, Here: decimal.NewFromInt(65), Stop: stop}
	}
	save := func(mode trade.Mode, positions ...store.Position) {
		t.Helper()
		if err := first.Save(store.State{Mode: mode, Positions: positions}); err != nil {
			t.Fatal(err)
		}
	}
	save(trade.ModeLive, position("A", nil), position("B", &store.Stop{Broker: &store.BrokerStop{OrderID: "1"}}))
	if got := tuiNotices(first, quiet); len(got) != 0 {
		t.Errorf("no stop depends on this computer, and it says %q", got)
	}
	save(trade.ModeSandbox, position("A", &store.Stop{Long: true}))
	if got := tuiNotices(first, quiet); len(got) != 1 || !strings.HasPrefix(got[0], "SANDBOX") || strings.Contains(got[0], "65") {
		t.Errorf("saved stops: %q", got)
	}

	second := open()
	if got := tuiNotices(second, quiet); len(got) != 1 || !strings.Contains(got[0], "only watches") {
		t.Errorf("another window holds the account, and it says %q", got)
	}
}

func TestPartsOfTheTUI(t *testing.T) {
	var written bytes.Buffer
	log := slog.New(slog.NewTextHandler(&written, nil))
	tests := []struct {
		name string
		run  func(context.Context) error
		want string // in the error, or ""
	}{
		{"ends when asked", func(ctx context.Context) error { <-ctx.Done(); return nil }, ""},
		{"fails", func(context.Context) error { return errors.New("no more memory") }, "no more memory"},
		{"ends by itself", func(context.Context) error { return nil }, "by itself"},
		{"panics", func(context.Context) error { panic("out of range") }, "out of range"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			screen, closeScreen := context.WithCancelCause(context.Background())
			defer closeScreen(nil)
			p := startPart("the piece", test.run, closeScreen, log)
			if test.want != "" {
				select {
				case <-screen.Done(): // before anybody asks it to end
				case <-time.After(10 * time.Second):
					t.Fatal("the screen stays open without it")
				}
			}
			err := p.end()
			if test.want == "" {
				if err != nil || screen.Err() != nil {
					t.Errorf("got %v, screen %v", err, screen.Err())
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.want) || !strings.Contains(err.Error(), "check your positions") {
				t.Errorf("got %v", err)
			}
		})
	}
	if !strings.Contains(written.String(), "stack=") {
		t.Errorf("the panic is not in the log: %s", written.String())
	}
}

func TestTUINamesOpenOrders(t *testing.T) {
	s := &ticket.Snapshot{Reports: []ticket.Report{
		{ID: 1, State: ticket.Accepted, Line: "BUY 1 DONE"}, {ID: 2, State: ticket.Looking, Line: "BUY 65 ABC\x1b[2J"},
	}}
	var out bytes.Buffer
	sayOpenOrders(&out, s, false)
	if got := out.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, "BUY 65 ABC") || strings.Contains(got, "\x1b") {
		t.Errorf("said %q", got)
	}
	s.Reports[1].Mode, s.Reports[1].Astray = trade.ModeSandbox, "It may be a real order in LIVE."
	for _, private := range []bool{false, true} {
		out.Reset()
		sayOpenOrders(&out, s, private)
		if got := out.String(); !strings.Contains(got, " in SANDBOX (It may be a real order in LIVE).") {
			t.Errorf("said %q", got)
		}
	}
}

func TestTUILog(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "terminal")
	write := func(text string) {
		t.Helper()
		f, err := openTUILog(dir)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(text); err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
	}
	write("one\n")
	write("two\n")
	path := filepath.Join(dir, "tui.log")
	if got, _ := os.ReadFile(path); string(got) != "one\ntwo\n" {
		t.Errorf("the log has %q", got)
	}
	if err := os.Truncate(path, maxTUILog+1); err != nil {
		t.Fatal(err)
	}
	write("three\n")
	if got, _ := os.ReadFile(path); string(got) != "three\n" {
		t.Errorf("a full log was not put aside: %d bytes", len(got))
	}
}
