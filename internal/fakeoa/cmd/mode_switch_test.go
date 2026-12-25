package main

import (
	"strings"
	"testing"

	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// The console shows the account of the mode the server is in, also when a program
// has switched it.
func TestConsoleFollowsTheMode(t *testing.T) {
	server := fakeoa.New(fakeoa.Config{})
	defer server.Close()
	c := &console{server: server, contracts: fakeoa.Contracts()}
	program := trade.New(trade.Config{BaseURL: server.BaseURL(), APIKey: fakeoa.Key, Dial: server.Dial})
	run := func(line, want string) {
		t.Helper()
		if got := c.run(line); !strings.Contains(got, want) {
			t.Errorf("%q answered %q, want %q in it", line, got, want)
		}
	}

	run("trade 24500CE buy 65", "65")
	if got := program.SetMode(t.Context(), trade.ModeSandbox); got.Outcome != trade.SwitchDone {
		t.Fatalf("got %+v", got)
	}
	run("positions", "none")
	run("orders", "none")
	run("trade 24500CE sell 130", "130")
	run("positions", "NRML -130")
	if got := program.SetMode(t.Context(), trade.ModeLive); got.Outcome != trade.SwitchDone {
		t.Fatalf("got %+v", got)
	}
	run("positions", "NRML 65")
	run("mode sandbox", "sandbox")
	if server.Mode() != trade.ModeSandbox {
		t.Errorf("the server is in %s mode", server.Mode())
	}
	run("mode", "live or sandbox")

	for _, fault := range []struct {
		kind string
		want trade.SwitchOutcome
		mode trade.Mode
	}{
		{"switch-unreadable", trade.SwitchRefused, trade.ModeSandbox},
		{"wrong-key", trade.SwitchRefused, trade.ModeSandbox},
		{"lost-request", trade.SwitchUnknown, trade.ModeSandbox},
		{"switch-failed", trade.SwitchUnknown, trade.ModeLive},
	} {
		run("fault analyzer/toggle "+fault.kind, "the next request to /analyzer/toggle: "+fault.kind)
		if got := program.SetMode(t.Context(), trade.ModeLive); got.Outcome != fault.want || server.Mode() != fault.mode {
			t.Errorf("%s: got %+v in %s mode", fault.kind, got, server.Mode())
		}
	}
	run("fault analyzer/toggle switch-busy", "switch-busy")
	run("semi on", "on")
	run("help", "switch-busy")
}
