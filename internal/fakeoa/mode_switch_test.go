package fakeoa

import (
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// toggle asks for a mode in the words of the API.
func toggle(t *testing.T, s *Server, sandbox any) (int, map[string]any) {
	t.Helper()
	return post(t, s, TogglePath, map[string]any{"mode": sandbox})
}

func TestToggleReplies(t *testing.T) {
	bubble(t, func(t *testing.T, s *Server, _ *trade.Client) {
		wants := func(what string, mode trade.Mode, status int, body map[string]any, wantStatus int, message string) {
			t.Helper()
			text, _ := body["message"].(string)
			if data, ok := body["data"].(map[string]any); ok {
				text, _ = data["message"].(string)
				if data["mode"] != modeName(mode) || data["analyze_mode"] != (mode == trade.ModeSandbox) {
					t.Errorf("%s: the reply names %v and %v", what, data["mode"], data["analyze_mode"])
				}
				if _, there := body["mode"]; there {
					t.Errorf("%s: the real server has no mode beside the data: %v", what, body)
				}
			}
			if status != wantStatus || (body["status"] == "success") != (wantStatus == 200) || text != message {
				t.Errorf("%s: got HTTP %d, %v", what, status, body)
			}
			if s.Mode() != mode {
				t.Errorf("%s: the server is in %s mode, want %s", what, s.Mode(), mode)
			}
		}
		status, body := toggle(t, s, true)
		wants("to sandbox", trade.ModeSandbox, status, body, 200, "Analyzer mode switched to analyze")
		status, body = toggle(t, s, true)
		wants("again", trade.ModeSandbox, status, body, 200, "Analyzer mode switched to analyze")
		status, body = toggle(t, s, false)
		wants("to live", trade.ModeLive, status, body, 200, "Analyzer mode switched to live")

		status, body = toggle(t, s, "maybe")
		wants("no boolean", trade.ModeLive, status, body, 400, "{'mode': ['Not a valid boolean.']}")
		status, body = post(t, s, TogglePath, nil)
		wants("no mode", trade.ModeLive, status, body, 400, "{'mode': ['Missing data for required field.']}")
		status, body = post(t, s, TogglePath, map[string]any{"mode": true, "strategy": "test"})
		wants("another field", trade.ModeLive, status, body, 400, "{'strategy': ['Unknown field.']}")
		status, body = post(t, s, TogglePath, map[string]any{"mode": true, "apikey": "wrong"})
		wants("wrong key", trade.ModeLive, status, body, 403, "Invalid openalgo apikey")

		// With approval on, the switch is refused both ways, whoever turned it on.
		s.SetSemiAuto(true)
		status, body = toggle(t, s, true)
		wants("approval, to sandbox", trade.ModeLive, status, body, 403, switchNeedsApproval)
		s.SetMode(trade.ModeSandbox)
		status, body = toggle(t, s, false)
		wants("approval, to live", trade.ModeSandbox, status, body, 403, switchNeedsApproval)
	})
}

func TestSwitchFaults(t *testing.T) {
	tests := []struct {
		name   string
		fault  Fault
		status int
		mode   trade.Mode
		took   time.Duration
	}{
		{"busy", SwitchBusy(30 * time.Second), 409, trade.ModeLive, 30 * time.Second},
		{"not readable", SwitchUnreadable(), 503, trade.ModeLive, 0},
		{"wrong key", WrongKey(), 403, trade.ModeLive, 0},
		{"rate limited", RateLimited(), 429, trade.ModeLive, 0},
		{"failed after the change", SwitchFailed(), 500, trade.ModeSandbox, 0},
		{"slow", Slow(5 * time.Second), 200, trade.ModeSandbox, 5 * time.Second},
		{"late", Late(5 * time.Second), 200, trade.ModeSandbox, 5 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bubble(t, func(t *testing.T, s *Server, _ *trade.Client) {
				s.Inject(TogglePath, tt.fault)
				started := time.Now()
				status, body := toggle(t, s, true)
				if status != tt.status || (body["status"] == "success") != (status == 200) || time.Since(started) != tt.took {
					t.Errorf("got HTTP %d, %v after %v", status, body, time.Since(started))
				}
				if s.Mode() != tt.mode {
					t.Errorf("the server is in %s mode, want %s", s.Mode(), tt.mode)
				}
				if status, _ = toggle(t, s, true); status != 200 {
					t.Errorf("the next request got HTTP %d", status)
				}
			})
		})
	}
}

// Slow switches at once, Late only when its time has passed.
func TestWhenASwitchHappens(t *testing.T) {
	for _, tt := range []struct {
		name  string
		fault Fault
		early trade.Mode
	}{{"slow", Slow(10 * time.Second), trade.ModeSandbox}, {"late", Late(10 * time.Second), trade.ModeLive}} {
		bubble(t, func(t *testing.T, s *Server, g *trade.Client) {
			s.Inject(TogglePath, tt.fault)
			go g.SetMode(t.Context(), trade.ModeSandbox)
			time.Sleep(9 * time.Second)
			if s.Mode() != tt.early {
				t.Errorf("%s: %s mode while the request is open, want %s", tt.name, s.Mode(), tt.early)
			}
			time.Sleep(2 * time.Second)
			if s.Mode() != trade.ModeSandbox {
				t.Errorf("%s: still in %s mode", tt.name, s.Mode())
			}
		})
	}
}

// A switch there and back leaves both accounts as they were.
func TestASwitchKeepsBothAccounts(t *testing.T) {
	bubble(t, func(t *testing.T, s *Server, g *trade.Client) {
		s.Move(Call, "100")
		switchTo := func(mode trade.Mode) {
			t.Helper()
			if got := g.SetMode(t.Context(), mode); got.Outcome != trade.SwitchDone {
				t.Fatalf("to %s: %+v", mode, got)
			}
		}
		place := func(mode trade.Mode, quantity string) string {
			t.Helper()
			order := buy(quantity)
			order.Mode = mode
			got := g.PlaceMarket(t.Context(), order)
			if got.Outcome != trade.OutcomeAccepted {
				t.Fatalf("in %s mode: %+v", mode, got)
			}
			return got.OrderID
		}
		live := place(trade.ModeLive, "65")
		switchTo(trade.ModeSandbox)
		if book := g.Positions(t.Context()); book.Mode != trade.ModeSandbox || book.Err != nil || len(book.Rows) != 0 {
			t.Errorf("the sandbox shows %+v", book)
		}
		sandbox := place(trade.ModeSandbox, "130")
		if read := g.OrderStatus(t.Context(), live); read.Reading != trade.NotReported {
			t.Errorf("the sandbox knows a live order: %+v", read)
		}
		switchTo(trade.ModeLive)
		holds(t, s, trade.ModeLive, "65")
		holds(t, s, trade.ModeSandbox, "130")
		if read := g.OrderStatus(t.Context(), live); read.Reading != trade.Reported || read.Mode != trade.ModeLive {
			t.Errorf("the live order is gone: %+v", read)
		}
		if read := g.OrderStatus(t.Context(), sandbox); read.Reading != trade.NotReported {
			t.Errorf("the live side knows a sandbox order: %+v", read)
		}
		switchTo(trade.ModeSandbox)
		if read := g.OrderStatus(t.Context(), sandbox); read.Reading != trade.Reported || read.Mode != trade.ModeSandbox {
			t.Errorf("the sandbox order is gone: %+v", read)
		}
		if len(s.Orders(trade.ModeLive)) != 1 || len(s.Orders(trade.ModeSandbox)) != 1 {
			t.Error("a switch made or lost an order")
		}
	})
}

// stopSelling leaves a stop order of one mode, which must be the mode now.
func stopSelling(t *testing.T, g *trade.Client, mode trade.Mode, trigger string) {
	t.Helper()
	got := g.PlaceStop(t.Context(), trade.StopOrder{
		Ref: Call, Product: market.ProductNRML, Side: trade.Sell, Quantity: dec("65"), Trigger: dec(trigger), Mode: mode,
	})
	if got.Outcome != trade.OutcomeAccepted {
		t.Fatalf("got %+v", got)
	}
}

// Nothing fills in the sandbox while the server is live, however far the price
// goes. The broker does not care about the mode of the server.
func TestOrdersOfTheModeThatIsLeft(t *testing.T) {
	bubble(t, func(t *testing.T, s *Server, g *trade.Client) {
		s.Move(Call, "100")
		s.TradeElsewhere(trade.ModeLive, Call, market.ProductNRML, trade.Buy, "65")
		s.TradeElsewhere(trade.ModeSandbox, Call, market.ProductNRML, trade.Buy, "65")
		stopSelling(t, g, trade.ModeLive, "90")
		s.SetMode(trade.ModeSandbox)
		stopSelling(t, g, trade.ModeSandbox, "95")

		s.SetMode(trade.ModeLive)
		s.Move(Call, "94")
		holds(t, s, trade.ModeSandbox, "65")
		s.Move(Call, "100") // it came back, so the sandbox never hears of it
		s.SetMode(trade.ModeSandbox)
		holds(t, s, trade.ModeSandbox, "65")

		s.Move(Call, "96")
		s.SetMode(trade.ModeLive)
		s.Move(Call, "94")
		time.Sleep(time.Hour)
		holds(t, s, trade.ModeSandbox, "65")
		holds(t, s, trade.ModeLive, "65")
		if got := g.SetMode(t.Context(), trade.ModeSandbox); got.Outcome != trade.SwitchDone {
			t.Fatalf("got %+v", got)
		}
		holds(t, s, trade.ModeSandbox, "0") // the price is still below the trigger

		s.Move(Call, "89") // the stop of live mode, while the server is in the sandbox
		holds(t, s, trade.ModeLive, "0")
	})
}

// A fill that is on its way stands still too, and goes on afterwards.
func TestAPlanWaitsForTheSandbox(t *testing.T) {
	bubble(t, func(t *testing.T, s *Server, g *trade.Client) {
		s.SetMode(trade.ModeSandbox)
		s.Move(Call, "100")
		s.Plan(Plan{Delay: 10 * time.Second, Parts: []decimal.Decimal{dec("65")}})
		order := buy("195")
		order.Mode = trade.ModeSandbox
		g.PlaceMarket(t.Context(), order)

		// Away and back before the first step is due: nothing is early or late.
		s.SetMode(trade.ModeLive)
		s.SetMode(trade.ModeSandbox)
		time.Sleep(9 * time.Second)
		holds(t, s, trade.ModeSandbox, "0")
		time.Sleep(2 * time.Second)
		holds(t, s, trade.ModeSandbox, "65")

		s.SetMode(trade.ModeLive)
		time.Sleep(time.Hour)
		holds(t, s, trade.ModeSandbox, "65")
		s.SetMode(trade.ModeSandbox)
		time.Sleep(11 * time.Second)
		holds(t, s, trade.ModeSandbox, "195")
		if orders := s.Orders(trade.ModeSandbox); len(orders) != 1 || orders[0].Status != trade.OrderComplete {
			t.Errorf("got %+v", orders)
		}
	})
	// A live order fills late whatever the mode is by then.
	bubble(t, func(t *testing.T, s *Server, g *trade.Client) {
		s.Plan(Plan{Delay: 10 * time.Second})
		g.PlaceMarket(t.Context(), buy("65"))
		s.SetMode(trade.ModeSandbox)
		time.Sleep(11 * time.Second)
		holds(t, s, trade.ModeLive, "65")
	})
}

// A price change makes an order that waits for a price try again, but not in the
// sandbox of a live server, and not by a step that was due earlier either.
func TestAnOrderBeyondItsLimitWaitsForTheSandbox(t *testing.T) {
	bubble(t, func(t *testing.T, s *Server, g *trade.Client) {
		s.SetMode(trade.ModeSandbox)
		s.Move(Call, "100")
		s.TradeElsewhere(trade.ModeSandbox, Call, market.ProductNRML, trade.Buy, "65")
		s.Plan(Plan{Delay: 10 * time.Second})
		got := g.PlaceStop(t.Context(), trade.StopOrder{
			Ref: Call, Product: market.ProductNRML, Side: trade.Sell, Quantity: dec("65"), Trigger: dec("90"), Limit: dec("89"), Mode: trade.ModeSandbox,
		})
		if got.Outcome != trade.OutcomeAccepted {
			t.Fatalf("got %+v", got)
		}
		s.Move(Call, "80") // triggered, and beyond the limit
		s.Move(Call, "81")
		s.SetMode(trade.ModeLive)
		s.Move(Call, "95")
		time.Sleep(time.Minute)
		holds(t, s, trade.ModeSandbox, "65")
		s.SetMode(trade.ModeSandbox)
		time.Sleep(time.Minute)
		holds(t, s, trade.ModeSandbox, "0")
	})
}

// A test can set up either account before the server is in its mode.
func TestTradesOfAnotherProgramNeedNoMode(t *testing.T) {
	bubble(t, func(t *testing.T, s *Server, _ *trade.Client) {
		s.TradeElsewhere(trade.ModeSandbox, Call, market.ProductNRML, trade.Buy, "65")
		holds(t, s, trade.ModeSandbox, "65")
	})
}

// A test can ask in which mode the server handled a request, and when it was in which.
func TestTheServerRemembersItsModes(t *testing.T) {
	bubble(t, func(t *testing.T, s *Server, client *trade.Client) {
		began := time.Now()
		s.Inject("/orderbook", Late(3*time.Second), ErrorBefore(), ErrorAfter())
		go func() {
			time.Sleep(time.Second)
			s.SetMode(trade.ModeSandbox)
			s.SetMode(trade.ModeSandbox) // no change
		}()
		for range 3 {
			client.OrderRows(t.Context())
		}
		toggle(t, s, false)

		want := []ModeSince{{trade.ModeLive, began}, {trade.ModeSandbox, began.Add(time.Second)}, {trade.ModeLive, began.Add(3 * time.Second)}}
		got := s.Modes()
		if len(got) != len(want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		for i := range want {
			if got[i].Mode != want[i].Mode || !got[i].At.Equal(want[i].At) {
				t.Errorf("got %v, want %v", got[i], want[i])
			}
		}
		handled := began.Add(3 * time.Second)
		reads := s.Requests("/orderbook")
		if r := reads[0]; !r.At.Equal(began) || !r.Handled.Equal(handled) || r.Mode != trade.ModeSandbox {
			t.Errorf("the late one is %+v", r)
		}
		if r := reads[1]; !r.Handled.IsZero() || r.Mode != trade.ModeUnknown {
			t.Errorf("the one without an effect is %+v", r)
		}
		if r := reads[2]; !r.Handled.Equal(handled) || r.Mode != trade.ModeSandbox {
			t.Errorf("the one with an error after its effect is %+v", r)
		}
	})
}
