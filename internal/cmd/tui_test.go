package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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
	sayOpenOrders(&out, s, false, time.Now())
	if got := out.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, "BUY 65 ABC") || strings.Contains(got, "\x1b") {
		t.Errorf("said %q", got)
	}
	s.Reports[1].Mode, s.Reports[1].Astray = trade.ModeSandbox, "It may be a real order in LIVE."
	for _, private := range []bool{false, true} {
		out.Reset()
		sayOpenOrders(&out, s, private, time.Now())
		if got := out.String(); !strings.Contains(got, " in SANDBOX (It may be a real order in LIVE).") {
			t.Errorf("said %q", got)
		}
	}
}

// A cancel all that was cut short says at the end what was not sent. What was over before
// the trader left was on screen.
func TestTUISaysHowACancelAllEnded(t *testing.T) {
	left := time.Date(2026, 12, 24, 6, 0, 0, 0, time.UTC)
	order := func(symbol string) trade.OrderRow {
		return trade.OrderRow{Order: trade.Order{ID: "7001", Ref: market.Ref{Exchange: "NSE", Symbol: symbol}, Quantity: decimal.NewFromInt(130), Status: trade.OrderOpen}}
	}
	report := func(id uint64, state ticket.ReportState, ended time.Time, text string, lines ...ticket.SweepLine) ticket.Report {
		var all ticket.CancelAll
		for _, l := range lines {
			all.Orders = append(all.Orders, l.Order)
		}
		line := "cancel the one open order"
		if len(lines) > 1 {
			line = fmt.Sprintf("cancel all %d open orders", len(lines))
		}
		return ticket.Report{ID: id, Request: all, Mode: trade.ModeLive, State: state, Line: line, Text: text, Lines: lines, Result: trade.OrderResult{EndedAt: ended}}
	}
	s := &ticket.Snapshot{Reports: []ticket.Report{
		report(3, ticket.Partly, left.Add(time.Second), "2 not sent: the program ended. 1 cancelled.",
			ticket.SweepLine{Order: order("ABC"), End: ticket.SweepCancelled}, ticket.SweepLine{Order: order("XYZ"), End: ticket.SweepNotSent, Reason: "the program ended"},
			ticket.SweepLine{Order: order("DEF"), End: ticket.SweepNotSent, Reason: "the program ended"}),
		report(2, ticket.Unknown, left.Add(time.Second), "1 UNKNOWN: XYZ.", ticket.SweepLine{Order: order("XYZ"), End: ticket.SweepUnknown, Reason: "the order book could not be read"}),
		report(1, ticket.Partly, left.Add(-time.Minute), "1 STILL OPEN: OLD.", ticket.SweepLine{Order: order("OLD"), End: ticket.SweepStillOpen}),
		report(5, ticket.Accepted, left.Add(time.Second), "It is cancelled.", ticket.SweepLine{Order: order("ABC"), End: ticket.SweepCancelled}),
		{ID: 4, State: ticket.Accepted, Line: "BUY 1 DONE", Result: trade.OrderResult{EndedAt: left.Add(time.Second)}},
	}}
	for _, private := range []bool{false, true} {
		var out bytes.Buffer
		sayOpenOrders(&out, s, private, left)
		got := out.String()
		for _, want := range []string{
			"Cancel all 3 open orders in LIVE: 2 not sent: the program ended. 1 cancelled. Look at your orders.\n",
			"Cancel the one open order in LIVE: 1 UNKNOWN: XYZ. Look at your orders.\n",
			"Cancel the one open order in LIVE: It is cancelled.\n",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("private %t: %q is missing in %q", private, want, got)
			}
		}
		if strings.Count(got, "\n") != 3 || strings.Contains(got, "7001") {
			t.Errorf("private %t: it says %q", private, got)
		}
	}
}

// Leaving in the middle of a close all finishes the position that has begun. When that one is
// left without its stop, this is the last chance to say so.
func TestTUISaysHowACloseAllEnded(t *testing.T) {
	left := time.Date(2026, 12, 24, 6, 0, 0, 0, time.UTC)
	held := func(symbol string) trade.Position {
		return trade.Position{Ref: market.Ref{Exchange: "NSE", Symbol: symbol}, Product: market.ProductMIS, Quantity: decimal.NewNullDecimal(decimal.NewFromInt(130))}
	}
	bare := ticket.SweepLine{Position: held("ABC"), End: ticket.SweepBare, Stop: true, Reason: "the broker rejected its close: no margin for 130", Private: true}
	waiting := ticket.SweepLine{Position: held("XYZ"), End: ticket.SweepNotSent, Reason: "the program ended"}
	report := func(id uint64, state ticket.ReportState, text string, lines ...ticket.SweepLine) ticket.Report {
		var all ticket.CloseAll
		for _, l := range lines {
			all.Positions = append(all.Positions, ticket.SweepPosition{Position: l.Position})
		}
		return ticket.Report{
			ID: id, Request: all, Mode: trade.ModeLive, State: state, Line: fmt.Sprintf("close all %d positions", len(lines)), Text: text, Lines: lines,
			Result: trade.OrderResult{EndedAt: left.Add(time.Second)},
		}
	}
	closed := ticket.SweepLine{Position: held("ABC"), End: ticket.SweepClosed}
	s := &ticket.Snapshot{Reports: []ticket.Report{
		report(1, ticket.NotSent, "1 IS OPEN WITHOUT ITS STOP: ABC. 1 not sent: the program ended.", bare, waiting),
		report(2, ticket.Accepted, "All 2 are closed.", closed, closed),
	}}
	for _, private := range []bool{false, true} {
		var out bytes.Buffer
		sayOpenOrders(&out, s, private, left)
		want := "Close all 2 positions in LIVE: 1 IS OPEN WITHOUT ITS STOP: ABC. 1 not sent: the program ended. Look at your positions and orders.\n" +
			"Close all 2 positions in LIVE: All 2 are closed.\n"
		if got := out.String(); got != want {
			t.Errorf("private %t: it says %q", private, got)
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
