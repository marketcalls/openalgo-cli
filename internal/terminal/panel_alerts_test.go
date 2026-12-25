package terminal

import (
	"strings"
	"testing"

	"github.com/marketcalls/openalgo-cli/internal/alert"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

func TestAlerts(t *testing.T) {
	f := sampleFrame(118, 12, false)
	h := newHand(t, &alertsPanel{}, f)
	wants(t, h.view(), "> ABC", "rises to 1,550", "1,500.00", "waiting", "telegram", "BTCUSDFUT", "falls to 96,000", "95,000.0 1m", "rang 24 Dec 06:00", "look at the chart")

	if why := h.press("e"); why != "this alert is waiting already" {
		t.Errorf("e: %q", why)
	}
	h.keys("down", "e")
	if calls := h.called(); len(calls) != 2 || calls[0] != "alerts.rearm a2 0" { // its price is old
		t.Errorf("e calls %q", calls)
	}
	h.keys("up", "x")
	if calls := h.called(); len(calls) != 2 || calls[0] != "alerts.remove a1" {
		t.Errorf("x calls %q", calls)
	}

	f.Alerts.Alerts[0].Silent = true
	f.Alerts.Alerts[0].Deliveries = []alert.Delivery{{Channel: trade.Telegram, Problem: "queued in OpenAlgo, arrival not confirmed"}}
	f.Alerts.Muted = true
	wants(t, h.view(), "NOT WATCHED", "telegram NOT CONFIRMED", "arrival not confirmed", "sends no messages")
	f.Alerts.Alerts[0].Deliveries[0].Problem = "telegram has no such user"
	f.Alerts.Problem = "The alerts were not saved: the disk is full."
	wants(t, h.view(), "telegram FAILED", "no such user", "  The alerts were not saved: the disk is full.")
	lacks(t, h.view(), "waiting")
	f.Alerts.Alerts = nil
	wants(t, h.view(), "No alerts", alert.OnlyWhileOpen)
}

func TestAlertsTestMessage(t *testing.T) {
	h := newHand(t, &alertsPanel{}, sampleFrame(118, 12, false))
	h.host.frame.Prefs.TelegramUser = ""
	h.keys("t")
	h.host.chosen(h.host, 0)
	if calls := h.called(); strings.Contains(strings.Join(calls, "\n"), "alerts.test") {
		t.Errorf("telegram is tried without a user name: %q", calls)
	}
	if err := h.host.prompted(h.host, " "); err == nil {
		t.Error("an empty name is taken")
	}
	if err := h.host.prompted(h.host, "someone"); err != nil {
		t.Fatal(err)
	}
	if calls := h.called(); calls[0] != "alerts.test telegram" || h.host.frame.Prefs.TelegramUser != "someone" {
		t.Errorf("%q", calls)
	}
	h.host.chosen(h.host, 3)
	if calls := h.called(); calls[0] != "alerts.test discord" {
		t.Errorf("%q", calls)
	}
}

func TestAlertForm(t *testing.T) {
	for _, test := range []struct {
		name string
		do   func(h *hand)
		want alert.Draft
	}{
		{"above the price", func(h *hand) { h.typed("1550") }, alert.Draft{Ref: sampleStock, Direction: alert.Rises, Level: dec("1550")}},
		{"below the price", func(h *hand) { h.typed("1,450.5") }, alert.Draft{Ref: sampleStock, Direction: alert.Falls, Level: dec("1450.5")}},
		{"either way", func(h *hand) { h.typed("1550"); h.keys("tab", "right", "right") }, alert.Draft{Ref: sampleStock, Direction: alert.Crosses, Level: dec("1550")}},
		{"by percent", func(h *hand) { h.typed("2%"); h.keys("tab", "right", "right") }, alert.Draft{Ref: sampleStock, Direction: alert.Falls, Percent: dec("2"), Base: dec("1500")}},
		{"away from here", func(h *hand) { h.typed("2"); h.keys("tab", "left", "left") }, alert.Draft{Ref: sampleStock, Direction: alert.Moves, Percent: dec("2"), Base: dec("1500")}},
		{"again and again, with a note, to slack", func(h *hand) {
			h.typed("1550")
			h.keys("tab", "tab")
			h.typed("1%")
			h.keys("tab")
			h.typed("Sell half")
			h.keys("down", "down", "down", "space")
		}, alert.Draft{Ref: sampleStock, Direction: alert.Rises, Level: dec("1550"), Again: market.Offset{Value: dec("1"), Percent: true}, Note: "Sell half", Channels: []trade.Channel{trade.Slack}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := &alertPanel{}
			h := newHand(t, p, sampleFrame(74, 13, false))
			test.do(h)
			got, err := p.draft(h.f)
			if err != nil || got.Ref != test.want.Ref || got.Direction != test.want.Direction || !got.Level.Equal(test.want.Level) || !got.Percent.Equal(test.want.Percent) ||
				!got.Base.Equal(test.want.Base) || got.Again.String() != test.want.Again.String() || got.Note != test.want.Note || len(got.Channels) != len(test.want.Channels) {
				t.Errorf("got  %+v (%v)\nwant %+v\n%s", got, err, test.want, h.view())
			}
			h.keys("enter")
			calls := h.called()
			if len(calls) != 3 || !strings.HasPrefix(calls[0], "alerts.add") || calls[1] != "close" {
				t.Errorf("enter calls %q", calls)
			}
			if len(h.host.frame.Prefs.Channels) != len(test.want.Channels) {
				t.Errorf("the next alert goes to %v", h.host.frame.Prefs.Channels)
			}
		})
	}
}

func TestAlertFormRefuses(t *testing.T) {
	h := newHand(t, &alertPanel{}, sampleFrame(74, 14, false))
	h.keys("enter")
	wants(t, h.view(), "! the price must be above zero")
	if calls := h.called(); len(calls) != 0 {
		t.Errorf("an empty form calls %q", calls)
	}
	h.typed("15")
	lacks(t, h.view(), "!")
	// Another symbol gets an empty form.
	h.f.Symbol = sampleCoin
	lacks(t, h.view(), "15")
	wants(t, h.view(), "BTCUSDFUT", "from 1m ago")
}

func TestAlertFormAsksForTheTelegramUser(t *testing.T) {
	f := sampleFrame(74, 14, false)
	f.Prefs.Channels, f.Prefs.TelegramUser = []trade.Channel{trade.Telegram}, ""
	h := newHand(t, &alertPanel{}, f)
	wants(t, h.view(), "[x] telegram", "[ ] slack")
	h.typed("1550")
	h.keys("enter")
	if calls := h.called(); len(calls) != 1 || !strings.HasPrefix(calls[0], "prompt") {
		t.Fatalf("enter calls %q", calls)
	}
	_ = h.host.prompted(h.host, "someone")
	wants(t, h.view(), "press enter to set the alert", "1550")
	h.keys("enter")
	if calls := h.called(); len(calls) != 3 || !strings.HasPrefix(calls[0], "alerts.add") {
		t.Errorf("%q", calls)
	}
}

// A click chooses and never sets an alert.
func TestAlertClick(t *testing.T) {
	p := &alertPanel{}
	h := newHand(t, p, sampleFrame(74, 14, false))
	for y, line := range strings.Split(h.view(), "\n") {
		if x := strings.Index(line, "crosses"); x >= 0 {
			p.Click(h.host, h.f, x, y)
		}
		if x := strings.Index(line, "slack"); x >= 0 {
			p.Click(h.host, h.f, x, y)
		}
	}
	wants(t, h.view(), "[crosses", "[x] slack")
	for y := range 14 {
		for x := range 74 {
			p.Click(h.host, h.f, x, y)
		}
	}
	if calls := h.called(); len(calls) != 0 {
		t.Errorf("clicks call %q", calls)
	}
}
