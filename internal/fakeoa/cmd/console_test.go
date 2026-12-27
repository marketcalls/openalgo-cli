package main

import (
	"strings"
	"testing"

	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

func TestConsole(t *testing.T) {
	server := fakeoa.New(fakeoa.Config{})
	defer server.Close()
	c := &console{server: server, contracts: fakeoa.Contracts()}

	const call = "NIFTY29DEC2624500CE"
	steps := []struct{ line, want string }{
		{"", ""},
		{"help", "lost-reply"},
		{"dance", `unknown command "dance"`},
		{"price 24500CE 101.5", call + " 101.5"},
		{"price 24500CE many", "not a number"},
		{"price NOTHING 5", "no instrument"},
		{"price 24500CE", "usage: price"},
		{"bad 24500CE 1", call},
		{"trade 24500CE buy 65", call},
		{"trade 24500CE hold 65", "buy or sell"},
		{"positions", call + " NRML 65"},
		{"orders", "complete"},
		{"mode sandbox", "sandbox"},
		{"positions", "none"},
		{"mode other", "live or sandbox"},
		{"mode live", "live"},
		{"plan partly 25", "partly"},
		{"plan late 2s", "late"},
		{"plan reject", "reject"},
		{"plan never", "never"},
		{"plan sometimes", "usage: plan"},
		{"fault /placeorder lost-reply", "lost-reply"},
		{"fault placesmartorder slow 5s", "/placesmartorder"},
		{"fault placeorder slow", "a time such as 5s"},
		{"fault placeorder strange", "unknown fault"},
		{"semi on", "on"},
		{"pending", "none"},
		{"approve 7", "no order 7"},
		{"approve x", "usage: approve"},
		{"semi maybe", "on or off"},
		{"semi off", "off"},
		{"empty on", "on"},
		{"flat-error on", "on"},
		{"updates off", "off"},
		{"feed silent", "silent"},
		{"feed ok", "ok"},
		{"feed drop 1012", "drop"},
		{"feed drop x", "usage: feed"},
		{"feed loud", "usage: feed"},
		{"hang on", "on"},
		{"hang off", "off"},
		{"unreachable on", "on"},
		{"walk on", "on"},
	}
	for _, step := range steps {
		if got := c.run(step.line); !strings.Contains(got, step.want) || step.want == "" && got != "" {
			t.Errorf("%q answered %q, want %q in it", step.line, got, step.want)
		}
	}
	if !c.walking.Load() {
		t.Error("the prices do not move")
	}
	if held := server.Position(trade.ModeLive, fakeoa.Call, market.ProductNRML); held.Quantity.String() != "65" {
		t.Errorf("holds %s", held.Quantity)
	}
	if got := server.Price(fakeoa.Call).Last.String(); got != "101.5" {
		t.Errorf("a bad tick changed the true price to %s", got)
	}
}

func TestStepKeepsPricesValid(t *testing.T) {
	server := fakeoa.New(fakeoa.Config{})
	defer server.Close()
	c := &console{server: server, contracts: fakeoa.Contracts()}
	start := server.Price(fakeoa.Index).Last
	for range 200 {
		c.step()
	}
	if server.Price(fakeoa.Index).Last.Equal(start) {
		t.Error("the index did not move")
	}
	for _, contract := range c.contracts {
		last := server.Price(market.Ref{Exchange: contract.Exchange, Symbol: contract.Symbol}).Last
		if !last.IsPositive() || contract.TickSize.IsPositive() && !last.Mod(contract.TickSize).IsZero() {
			t.Errorf("%s is at %s", contract.Symbol, last)
		}
	}
}
