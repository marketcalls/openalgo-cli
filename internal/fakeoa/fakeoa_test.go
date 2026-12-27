package fakeoa

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gorilla/websocket"
	"github.com/marketcalls/openalgo-cli/internal/client"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

func dec(text string) decimal.Decimal { return decimal.RequireFromString(text) }

// bubble runs a test with a server and a gateway on a fake clock.
func bubble(t *testing.T, test func(t *testing.T, s *Server, g *trade.Client)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		s := New(Config{})
		defer s.Close()
		test(t, s, trade.New(trade.Config{BaseURL: s.BaseURL(), APIKey: Key, Strategy: "test", Dial: s.Dial}))
	})
}

func buy(quantity string) trade.MarketOrder {
	return trade.MarketOrder{Ref: Call, Product: market.ProductNRML, Side: trade.Buy, Quantity: dec(quantity), Mode: trade.ModeLive}
}

var closeCall = trade.FullClose{Ref: Call, Product: market.ProductNRML, Side: trade.Sell, Mode: trade.ModeLive}

// The broker does one after the other. What a client gave up is done all the same.
func TestQueue(t *testing.T) {
	bubble(t, func(t *testing.T, s *Server, g *trade.Client) {
		s.Behave(func(b *Behavior) { *b = Behavior{Queue: 100 * time.Millisecond} })
		took := func(what func()) time.Duration {
			began := time.Now()
			what()
			return time.Since(began)
		}
		near := trade.ChainRequest{Underlying: "NIFTY", Exchange: "NFO", Expiry: market.Date{Year: 2026, Month: time.December, Day: 29}, Strikes: 10}
		if d := took(func() { _, _ = g.GreekChain(t.Context(), near) }); d != 4300*time.Millisecond { // 21 strikes, and the index
			t.Errorf("a chain takes %v", d)
		}
		if d := took(func() { g.PlaceMarket(t.Context(), buy("65")) }); d != 100*time.Millisecond {
			t.Errorf("an order takes %v", d)
		}
		short, stop := context.WithTimeout(t.Context(), time.Second)
		defer stop()
		_, _ = g.GreekChain(short, near)
		if d := took(func() { g.PlaceMarket(t.Context(), buy("65")) }); d != 3400*time.Millisecond {
			t.Errorf("an order after a chain that was given up takes %v", d)
		}
		if d := took(func() { _, _ = g.Search(t.Context(), "NIFTY", "NFO") }); d != 0 {
			t.Errorf("a search takes %v", d)
		}
		time.Sleep(time.Minute)
		if reads := s.Requests("/optionchain"); len(reads) != 2 || reads[1].Answered.Sub(reads[1].At) != 4300*time.Millisecond {
			t.Errorf("got %+v", reads)
		}
	})
}

func holds(t *testing.T, s *Server, mode trade.Mode, want string) {
	t.Helper()
	if got := s.Position(mode, Call, market.ProductNRML).Quantity; !got.Equal(dec(want)) {
		t.Errorf("the %s position is %s, want %s", mode, got, want)
	}
}

// The rules of a smart order, as the server's code has them. Only target 0 with
// quantity 0 can never open a position.
func TestSmartOrderRules(t *testing.T) {
	tests := []struct {
		held, target, quantity, action string
		want                           string
		order                          string // side and quantity sent, or ""
	}{
		{"0", "0", "0", "SELL", "0", ""},
		{"65", "0", "0", "SELL", "0", "SELL 65"},
		{"65", "0", "0", "BUY", "0", "SELL 65"}, // the action does not matter
		{"-65", "0", "0", "SELL", "0", "BUY 65"},
		{"0", "0", "65", "SELL", "-65", "SELL 65"}, // opens a position
		{"65", "0", "65", "SELL", "0", "SELL 65"},
		{"65", "65", "65", "BUY", "65", ""},
		{"0", "130", "0", "BUY", "130", "BUY 130"},
		{"0", "-130", "0", "BUY", "-130", "SELL 130"},
		{"65", "130", "0", "BUY", "130", "BUY 65"},
		{"130", "65", "0", "BUY", "65", "SELL 65"},
		{"65", "-65", "0", "BUY", "-65", "SELL 130"},
	}
	for _, mode := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		for _, tt := range tests {
			t.Run(fmt.Sprintf("%s holding %s, target %s, quantity %s", mode, tt.held, tt.target, tt.quantity), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					s := New(Config{})
					defer s.Close()
					s.SetMode(mode)
					if held := dec(tt.held); held.IsPositive() {
						s.TradeElsewhere(mode, Call, market.ProductNRML, trade.Buy, tt.held)
					} else if held.IsNegative() {
						s.TradeElsewhere(mode, Call, market.ProductNRML, trade.Sell, held.Neg().String())
					}
					before := len(s.Orders(mode))
					status, body := post(t, s, "/placesmartorder", map[string]any{
						"strategy": "test", "symbol": Call.Symbol, "exchange": Call.Exchange, "action": tt.action, "product": "NRML",
						"pricetype": "MARKET", "quantity": json.Number(tt.quantity), "position_size": json.Number(tt.target),
					})
					if status != 200 || body["status"] != "success" || (body["mode"] == "analyze") != (mode == trade.ModeSandbox) {
						t.Fatalf("got HTTP %d, %v", status, body)
					}
					holds(t, s, mode, tt.want)
					sent := ""
					if orders := s.Orders(mode)[before:]; len(orders) > 0 {
						sent = fmt.Sprintf("%s %s", orders[0].Side, orders[0].Quantity)
					}
					if sent != tt.order {
						t.Errorf("sent %q, want %q", sent, tt.order)
					}
					if _, there := body["orderid"]; there != (tt.order != "") {
						t.Errorf("an order id must be there only for an order: %v", body)
					}
				})
			})
		}
	}
}

// post sends a request that the typed gateway cannot make.
func post(t *testing.T, s *Server, path string, body map[string]any) (int, map[string]any) {
	t.Helper()
	c := newRawClient(s)
	reply, err := c.Once(t.Context(), "POST", path, nil, body)
	if err != nil {
		t.Fatal(err)
	}
	decoded := map[string]any{}
	if err := json.Unmarshal(reply.Body, &decoded); err != nil {
		t.Fatalf("%s: %v", reply.Body, err)
	}
	return reply.StatusCode, decoded
}

func TestValidation(t *testing.T) {
	good := func() map[string]any {
		return map[string]any{
			"strategy": "test", "symbol": Call.Symbol, "exchange": "NFO", "action": "BUY", "product": "NRML", "pricetype": "MARKET", "quantity": 65,
		}
	}
	tests := []struct {
		field string
		value any // nil removes the field
		want  string
	}{
		{"quantity", 0, "{'quantity': ['Quantity must be a positive number.']}"},
		{"quantity", 0.5, "{'quantity': ['Fractional quantity (0.5) is not allowed for non-crypto exchanges.']}"},
		{"quantity", "65", "{'quantity': ['Not a valid number.']}"},
		{"symbol", nil, "{'symbol': ['Missing data for required field.']}"},
		{"product", "BO", "{'product': ['Must be one of: MIS, NRML, CNC.']}"},
		{"price", -1, "{'price': ['Price must be a non-negative number.']}"},
		{"position_size", 0, "{'position_size': ['Unknown field.']}"},
	}
	synctest.Test(t, func(t *testing.T) {
		s := New(Config{})
		defer s.Close()
		for _, tt := range tests {
			body := good()
			if body[tt.field] = tt.value; tt.value == nil {
				delete(body, tt.field)
			}
			if status, reply := post(t, s, "/placeorder", body); status != 400 || reply["message"] != tt.want {
				t.Errorf("%s %v: got HTTP %d %v, want %s", tt.field, tt.value, status, reply["message"], tt.want)
			}
		}
		if status, _ := post(t, s, "/placeorder", good()); status != 200 {
			t.Errorf("a good order got HTTP %d", status)
		}
	})
}

// The live server reuses its position book for one second for smart orders, and
// a plain order does not refresh it. This is why a close must wait after one.
func TestSmartOrdersUseAPositionBookOfOneSecondAgo(t *testing.T) {
	bubble(t, func(t *testing.T, s *Server, g *trade.Client) {
		g.PlaceMarket(t.Context(), buy("130"))
		s.CacheBook()
		half := buy("65")
		half.Side = trade.Sell
		g.PlaceMarket(t.Context(), half)
		holds(t, s, trade.ModeLive, "65")

		time.Sleep(900 * time.Millisecond)
		if got := g.CloseFull(t.Context(), closeCall); got.Outcome != trade.OutcomeAccepted {
			t.Fatalf("got %+v", got)
		}
		holds(t, s, trade.ModeLive, "-65") // it sold 130, the size before the half

		// That smart order made the server read again, so the next one is right.
		g.CloseFull(t.Context(), closeCall)
		holds(t, s, trade.ModeLive, "0")
	})
	bubble(t, func(t *testing.T, s *Server, g *trade.Client) {
		g.PlaceMarket(t.Context(), buy("130"))
		s.CacheBook()
		s.TradeElsewhere(trade.ModeLive, Call, market.ProductNRML, trade.Sell, "65")
		time.Sleep(time.Second)
		g.CloseFull(t.Context(), closeCall)
		holds(t, s, trade.ModeLive, "0")
	})
	bubble(t, func(t *testing.T, s *Server, g *trade.Client) { // the sandbox has no such cache
		s.SetMode(trade.ModeSandbox)
		order, closing := buy("130"), closeCall
		order.Mode, closing.Mode = trade.ModeSandbox, trade.ModeSandbox
		g.PlaceMarket(t.Context(), order)
		s.CacheBook()
		s.TradeElsewhere(trade.ModeSandbox, Call, market.ProductNRML, trade.Sell, "65")
		g.CloseFull(t.Context(), closing)
		holds(t, s, trade.ModeSandbox, "0")
	})
}

func TestEntryAndFill(t *testing.T) {
	for _, mode := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		bubble(t, func(t *testing.T, s *Server, g *trade.Client) {
			s.SetMode(mode)
			s.Move(Call, "100")
			s.Plan(Plan{Delay: time.Second, Parts: []decimal.Decimal{dec("65")}})
			order := buy("195")
			order.Mode = mode
			placed := g.PlaceMarket(t.Context(), order)
			if placed.Outcome != trade.OutcomeAccepted || placed.Mode != mode {
				t.Fatalf("got %+v", placed)
			}
			read := g.OrderStatus(t.Context(), placed.OrderID)
			if read.Reading != trade.Reported || !read.Order.Status.Resting() || !read.Order.Filled.Decimal.IsZero() {
				t.Errorf("before the fill: %+v", read)
			}
			time.Sleep(1100 * time.Millisecond)
			if read = g.OrderStatus(t.Context(), placed.OrderID); !read.Order.Filled.Decimal.Equal(dec("65")) || read.Order.Status.Ended() {
				t.Errorf("after a part: %+v", read)
			}
			holds(t, s, mode, "65")
			s.Move(Call, "110")
			time.Sleep(time.Second)
			if read = g.OrderBook(t.Context()).Find(mode, placed.OrderID); read.Order.Status != trade.OrderComplete {
				t.Errorf("after the rest: %+v", read)
			}
			quantity, price, ok := g.TradeBook(t.Context()).Fill(mode, placed.OrderID)
			if !ok || !quantity.Equal(dec("195")) || !price.Round(2).Equal(dec("106.72")) { // 65 at 100.05 and 130 at 110.05
				t.Errorf("filled %s at %s, %v", quantity, price, ok)
			}
			position := g.Positions(t.Context()).Find(mode, Call, market.ProductNRML)
			if !position.Position.Quantity.Decimal.Equal(dec("195")) || !position.Position.AveragePrice.Equal(dec("106.72")) {
				t.Errorf("position: %+v", position)
			}
		})
	}
}

// A row carries the whole result of the day, also when the position is closed.
func TestProfitOfTheDay(t *testing.T) {
	bubble(t, func(t *testing.T, s *Server, g *trade.Client) {
		s.Move(Call, "100")
		wantPnL := func(want string) {
			t.Helper()
			if row := g.Positions(t.Context()).Find(trade.ModeLive, Call, market.ProductNRML); !row.Position.PnL.Decimal.Equal(dec(want)) {
				t.Errorf("got %s, want %s", row.Position.PnL.Decimal, want)
			}
		}
		s.TradeElsewhere(trade.ModeLive, Call, market.ProductNRML, trade.Buy, "130")
		s.Move(Call, "110")
		wantPnL("1293.5") // bought at 100.05
		s.TradeElsewhere(trade.ModeLive, Call, market.ProductNRML, trade.Sell, "65")
		wantPnL("1290.25") // half is sold at 109.95
		s.TradeElsewhere(trade.ModeLive, Call, market.ProductNRML, trade.Sell, "130")
		s.Move(Call, "120")
		wantPnL("633.75") // turned at 109.95: +1287 and -653.25
		s.TradeElsewhere(trade.ModeLive, Call, market.ProductNRML, trade.Buy, "65")
		wantPnL("630.5")
	})
}

func TestPlans(t *testing.T) {
	tests := []struct {
		name   string
		plan   Plan
		status trade.OrderStatus
		reason string
		held   string
	}{
		{"filled", Plan{}, trade.OrderComplete, "", "130"},
		{"never filled", NeverFilled(), trade.OrderOpen, "", "0"},
		{"partly filled", PartlyFilled("65"), trade.OrderOpen, "", "65"},
		{"rejected", Plan{Reject: "no margin"}, trade.OrderRejected, "no margin", "0"},
		{"rejected after a part", Plan{Reject: "no margin", Parts: []decimal.Decimal{dec("65")}}, trade.OrderRejected, "no margin", "65"},
		{"cancelled after a part", Plan{Cancel: true, Parts: []decimal.Decimal{dec("65")}}, trade.OrderCancelled, "", "65"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bubble(t, func(t *testing.T, s *Server, g *trade.Client) {
				s.Plan(tt.plan)
				g.PlaceMarket(t.Context(), buy("130"))
				order := s.Orders(trade.ModeLive)[0]
				if order.Status != tt.status || order.Reason != tt.reason {
					t.Errorf("got %v, %q", order.StatusText, order.Reason)
				}
				holds(t, s, trade.ModeLive, tt.held)
			})
		})
	}
}

func TestExchangeRejects(t *testing.T) {
	bubble(t, func(t *testing.T, s *Server, g *trade.Client) {
		tooLarge, oddLot := buy("1865"), buy("70")
		for _, order := range []trade.MarketOrder{tooLarge, oddLot} {
			if got := g.PlaceMarket(t.Context(), order); got.Outcome != trade.OutcomeAccepted {
				t.Fatalf("the broker takes the order first: %+v", got)
			}
		}
		coin := trade.MarketOrder{Ref: Coin, Product: market.ProductNRML, Side: trade.Sell, Quantity: dec("0.5"), Mode: trade.ModeLive}
		g.PlaceMarket(t.Context(), coin)
		for _, order := range s.Orders(trade.ModeLive) {
			if order.Status != trade.OrderRejected || order.Reason == "" {
				t.Errorf("%s of %s: %s", order.Quantity, order.Symbol, order.StatusText)
			}
		}

		coin.Side = trade.Buy
		g.PlaceMarket(t.Context(), coin)
		if held := s.Position(trade.ModeLive, Coin, "").Quantity; !held.Equal(dec("0.4995")) {
			t.Errorf("the wallet holds %s: the fee is taken from the coin", held)
		}
	})
}

func TestStopOrders(t *testing.T) {
	bubble(t, func(t *testing.T, s *Server, g *trade.Client) {
		s.Move(Call, "100")
		g.PlaceMarket(t.Context(), buy("65"))
		stop := g.PlaceStop(t.Context(), trade.StopOrder{
			Ref: Call, Product: market.ProductNRML, Side: trade.Sell, Quantity: dec("65"), Trigger: dec("95"), Mode: trade.ModeLive,
		})
		if read := g.OrderStatus(t.Context(), stop.OrderID); !read.Order.Status.Resting() || read.Order.PriceType != trade.PriceStopMarket {
			t.Errorf("got %+v", read)
		}
		s.Move(Call, "95.05")
		holds(t, s, trade.ModeLive, "65")
		s.Move(Call, "95")
		holds(t, s, trade.ModeLive, "0")

		// The limit of a stop-limit order holds after the trigger.
		g.PlaceMarket(t.Context(), buy("65"))
		g.PlaceStop(t.Context(), trade.StopOrder{
			Ref: Call, Product: market.ProductNRML, Side: trade.Sell, Quantity: dec("65"), Trigger: dec("90"), Limit: dec("89"), Mode: trade.ModeLive,
		})
		s.Move(Call, "80")
		holds(t, s, trade.ModeLive, "65")
		s.Move(Call, "89.50")
		holds(t, s, trade.ModeLive, "0")
	})
}

func TestCancel(t *testing.T) {
	bubble(t, func(t *testing.T, s *Server, g *trade.Client) {
		cancel := func(id string) trade.Outcome {
			return g.Cancel(t.Context(), trade.CancelOrder{OrderID: id, Mode: trade.ModeLive}).Outcome
		}
		last := func() trade.OrderStatus { orders := s.Orders(trade.ModeLive); return orders[len(orders)-1].Status }

		s.Plan(NeverFilled(), NeverFilled(), Plan{Delay: time.Second})
		if got := cancel(g.PlaceMarket(t.Context(), buy("65")).OrderID); got != trade.OutcomeAccepted || last() != trade.OrderCancelled {
			t.Errorf("got %v, order %v", got, last())
		}
		if got := cancel(s.Orders(trade.ModeLive)[0].ID); got != trade.OutcomeUnknown {
			t.Errorf("a second cancel: got %v", got)
		}

		s.Behave(func(b *Behavior) { b.IgnoreCancels = true })
		if got := cancel(g.PlaceMarket(t.Context(), buy("65")).OrderID); got != trade.OutcomeAccepted || last() != trade.OrderOpen {
			t.Errorf("ignored: got %v, order %v", got, last())
		}

		s.Behave(func(b *Behavior) { *b = Behavior{CancelDelay: 2 * time.Second} })
		cancel(g.PlaceMarket(t.Context(), buy("65")).OrderID)
		time.Sleep(3 * time.Second)
		if last() != trade.OrderComplete {
			t.Errorf("an order that fills before its cancel arrives is complete, not %v", last())
		}

		s.SetSemiAuto(true)
		if got := cancel(s.Orders(trade.ModeLive)[1].ID); got != trade.OutcomeNotSent {
			t.Errorf("in Semi-Auto: got %v", got)
		}
	})
}

func TestSemiAuto(t *testing.T) {
	bubble(t, func(t *testing.T, s *Server, g *trade.Client) {
		s.SetSemiAuto(true)
		got := g.PlaceMarket(t.Context(), buy("65"))
		if got.Outcome != trade.OutcomeQueued || got.PendingID != "1" {
			t.Fatalf("got %+v", got)
		}
		if got := g.CloseFull(t.Context(), closeCall); got.Outcome != trade.OutcomeQueued {
			t.Errorf("a close: got %+v", got)
		}
		if len(s.Orders(trade.ModeLive)) != 0 || len(s.Pending()) != 2 {
			t.Errorf("%d orders, %d pending", len(s.Orders(trade.ModeLive)), len(s.Pending()))
		}
		if !s.Approve(1) || s.Approve(1) {
			t.Error("an order can be approved once")
		}
		holds(t, s, trade.ModeLive, "65")
	})
}

func TestFaults(t *testing.T) {
	tests := []struct {
		name    string
		fault   Fault
		outcome trade.Outcome
		held    string
		took    time.Duration
	}{
		{"none", Fault{}, trade.OutcomeAccepted, "65", 0},
		{"error after placing", ErrorAfter(), trade.OutcomeUnknown, "65", 0},
		{"error before placing", ErrorBefore(), trade.OutcomeUnknown, "0", 0},
		{"the broker did not answer", Unanswered(), trade.OutcomeUnknown, "65", 0},
		{"rate limited", RateLimited(), trade.OutcomeNotSent, "0", 0},
		{"lost reply", LostReply(), trade.OutcomeUnknown, "65", 0},
		{"lost request", LostRequest(), trade.OutcomeUnknown, "0", 0},
		{"no order id", Fault{NoOrderID: true}, trade.OutcomeUnknown, "65", 0},
		{"slow reply", Slow(5 * time.Second), trade.OutcomeAccepted, "65", 5 * time.Second},
		{"too slow a reply", Slow(time.Minute), trade.OutcomeUnknown, "65", 35 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bubble(t, func(t *testing.T, s *Server, g *trade.Client) {
				s.Inject("/placeorder", tt.fault)
				got := g.PlaceMarket(t.Context(), buy("65"))
				if got.Outcome != tt.outcome || got.EndedAt.Sub(got.SentAt) != tt.took {
					t.Errorf("got %v after %v, want %v after %v (%s)", got.Outcome, got.EndedAt.Sub(got.SentAt), tt.outcome, tt.took, got.Message)
				}
				holds(t, s, trade.ModeLive, tt.held)
				if n := len(s.Requests("/placeorder")); n != 1 {
					t.Errorf("%d requests were sent", n)
				}
			})
		})
	}
	// The server can place an order long after it was asked.
	bubble(t, func(t *testing.T, s *Server, g *trade.Client) {
		s.Inject("/placeorder", Late(40*time.Second))
		if got := g.PlaceMarket(t.Context(), buy("65")); got.Outcome != trade.OutcomeUnknown {
			t.Errorf("got %+v", got)
		}
		holds(t, s, trade.ModeLive, "0")
		time.Sleep(10 * time.Second)
		holds(t, s, trade.ModeLive, "65")
	})
}

func TestBrokenPositionBooks(t *testing.T) {
	bubble(t, func(t *testing.T, s *Server, g *trade.Client) {
		read := func() trade.PositionRead {
			return g.Positions(t.Context()).Find(trade.ModeLive, Call, market.ProductNRML)
		}
		g.PlaceMarket(t.Context(), buy("65"))

		s.Behave(func(b *Behavior) { b.EmptyBook = true })
		if got := read(); got.Reading != trade.NotReported {
			t.Errorf("empty: got %+v", got)
		}
		s.Behave(func(b *Behavior) { *b = Behavior{BookDelay: 2 * time.Second} })
		if got := read(); got.Reading != trade.NotReported {
			t.Errorf("late: got %+v", got)
		}
		time.Sleep(2 * time.Second)
		if got := read(); got.Reading != trade.Reported {
			t.Errorf("no longer late: got %+v", got)
		}

		s.Behave(func(b *Behavior) { *b = Behavior{} })
		s.TradeElsewhere(trade.ModeLive, Call, market.ProductNRML, trade.Sell, "65")
		if got := read(); !got.Flat() {
			t.Errorf("a closed position keeps its row: got %+v", got)
		}
		s.Behave(func(b *Behavior) { b.HideFlatRows = true })
		if got := read(); got.Reading != trade.NotReported {
			t.Errorf("without flat rows: got %+v", got)
		}
	})
}

func TestAlreadyFlat(t *testing.T) {
	bubble(t, func(t *testing.T, s *Server, g *trade.Client) {
		if got := g.CloseFull(t.Context(), closeCall); got.Outcome != trade.OutcomeNothingToClose {
			t.Errorf("got %+v", got)
		}
		s.Behave(func(b *Behavior) { b.FlatIsError = true })
		if got := g.CloseFull(t.Context(), closeCall); got.Outcome != trade.OutcomeUnknown {
			t.Errorf("an error without a row in the book: got %+v", got)
		}
		s.TradeElsewhere(trade.ModeLive, Call, market.ProductNRML, trade.Buy, "65")
		s.TradeElsewhere(trade.ModeLive, Call, market.ProductNRML, trade.Sell, "65")
		if got := g.CloseFull(t.Context(), closeCall); got.Outcome != trade.OutcomeNothingToClose {
			t.Errorf("an error with a flat row: got %+v", got)
		}
	})
}

func TestTheTwoModesAreSeparate(t *testing.T) {
	bubble(t, func(t *testing.T, s *Server, g *trade.Client) {
		s.SetMode(trade.ModeSandbox)
		if mode, err := g.Mode(t.Context()); mode != trade.ModeSandbox || err != nil {
			t.Errorf("got %q, %v", mode, err)
		}
		got := g.PlaceMarket(t.Context(), buy("65")) // meant for live
		if got.Outcome != trade.OutcomeWrongMode || got.Mode != trade.ModeSandbox {
			t.Errorf("got %+v", got)
		}
		holds(t, s, trade.ModeSandbox, "65")
		holds(t, s, trade.ModeLive, "0")
		s.SetMode(trade.ModeLive)
		if read := g.OrderStatus(t.Context(), got.OrderID); read.Reading != trade.NotReported || read.Mode != trade.ModeLive {
			t.Errorf("got %+v", read)
		}
	})
}

func TestSandboxWorksInWholeQuantities(t *testing.T) {
	bubble(t, func(t *testing.T, s *Server, g *trade.Client) {
		s.SetMode(trade.ModeSandbox)
		order := trade.MarketOrder{Ref: Coin, Product: market.ProductNRML, Side: trade.Buy, Quantity: dec("0.5"), Mode: trade.ModeSandbox}
		if got := g.PlaceMarket(t.Context(), order); got.Outcome != trade.OutcomeNotSent {
			t.Errorf("got %+v", got)
		}
		s.SetPrice(Call, Price{})
		sandbox := buy("65")
		sandbox.Mode = trade.ModeSandbox
		if got := g.PlaceMarket(t.Context(), sandbox); got.Outcome != trade.OutcomeNotSent || !strings.Contains(got.Message, "unable to fetch") {
			t.Errorf("without a price: got %+v", got)
		}
	})
}

func TestMarketData(t *testing.T) {
	bubble(t, func(t *testing.T, s *Server, g *trade.Client) {
		ctx := t.Context()
		s.Move(Call, "101.50")
		if q, err := g.Quote(ctx, Call); err != nil || !q.Last.Equal(dec("101.5")) || !q.Bid.Equal(dec("101.45")) || !q.Ask.Equal(dec("101.55")) {
			t.Errorf("quote: %+v, %v", q, err)
		}
		if q, err := g.Quotes(ctx, []market.Ref{Call, Put, {Exchange: "NFO", Symbol: "NONE"}}); err != nil || len(q) != 2 {
			t.Errorf("quotes: %+v, %v", q, err)
		}
		if d, err := g.Depth(ctx, Call); err != nil || len(d.Bids) != 1 || !d.Asks[0].Price.Equal(dec("101.55")) {
			t.Errorf("depth: %+v, %v", d, err)
		}
		if broker, err := g.Broker(ctx); broker != "broker1" || err != nil {
			t.Errorf("broker: %q, %v", broker, err)
		}
		in, err := g.Instrument(ctx, Call)
		if err != nil || !in.FreezeQty.Equal(dec("1800")) || in.Kind != market.KindOption {
			t.Errorf("instrument: %+v, %v", in, err)
		}
		underlying := market.Ref{Exchange: "NFO", Symbol: "NIFTY"}
		expiries, err := g.Expiries(ctx, underlying, market.KindOption)
		if err != nil || len(expiries) != 2 || expiries[0].Compact() != "29DEC26" {
			t.Fatalf("expiries: %v, %v", expiries, err)
		}
		chain, err := g.OptionChain(ctx, trade.ChainRequest{Underlying: "NIFTY", Exchange: "NFO", Expiry: expiries[0], Strikes: 5})
		if err != nil || len(chain.Rows) != 11 || chain.Reference != Index || !chain.Rows[5].Strike.Equal(dec("24500")) || chain.Rows[5].Call.Instrument.Ref != Call {
			t.Errorf("chain: %+v, %v", chain, err)
		}
		if found, err := g.Search(ctx, "gold", ""); err != nil || len(found) != 2 {
			t.Errorf("search: %v, %v", found, err)
		}
		intervals, err := g.Intervals(ctx)
		if err != nil || len(intervals) == 0 {
			t.Fatalf("intervals: %v, %v", intervals, err)
		}
		today := market.DateOf(time.Now(), market.Lookup("NFO").Location)
		candles, err := g.History(ctx, trade.HistoryRequest{Ref: Call, Interval: intervals[0], From: today.AddDays(-1), To: today})
		if err != nil || len(candles) < 1440 || !candles[len(candles)-1].Close.Equal(dec("101.5")) {
			t.Errorf("history: %d candles, %v", len(candles), err)
		}
		sessions, err := g.Timings(ctx, today)
		if err != nil || market.StateAt(sessions, "NFO", time.Now()) != market.MarketOpen {
			t.Errorf("timings: %v, %v", sessions, err)
		}
	})
}

func newRawClient(s *Server) *client.Client {
	return &client.Client{HTTP: &http.Client{Transport: &http.Transport{DialContext: s.Dial}}, BaseURL: s.BaseURL(), APIKey: Key}
}

// feed connects to the WebSocket and returns a way to send and to read all
// frames that have arrived.
func feed(t *testing.T, s *Server) (send func(message object), received func() []object) {
	t.Helper()
	dialer := websocket.Dialer{NetDialContext: s.Dial}
	conn, resp, err := dialer.DialContext(t.Context(), s.StreamURL(), nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	frames := make(chan object, 1000)
	go func() {
		defer close(frames)
		for {
			frame := object{}
			if err := conn.ReadJSON(&frame); err != nil {
				if closed, ok := err.(*websocket.CloseError); ok {
					frames <- object{"closed": closed.Code}
				}
				return
			}
			frames <- frame
		}
	}()
	send = func(message object) {
		if err := conn.WriteJSON(message); err != nil {
			t.Error(err)
		}
	}
	received = func() []object {
		synctest.Wait()
		var out []object
		for {
			select {
			case frame, open := <-frames:
				if !open {
					return out
				}
				out = append(out, frame)
			default:
				return out
			}
		}
	}
	return send, received
}

func statuses(frames []object) []string {
	var out []string
	for _, frame := range frames {
		if frame["type"] == "order_update" {
			out = append(out, fmt.Sprint(frame["order_status"]))
		}
	}
	return out
}

func TestFeed(t *testing.T) {
	bubble(t, func(t *testing.T, s *Server, g *trade.Client) {
		send, received := feed(t, s)
		send(object{"action": "subscribe", "mode": "LTP", "symbols": []market.Ref{Call}, "request_id": "1"})
		if got := received(); len(got) != 1 || got[0]["code"] != "NOT_AUTHENTICATED" || got[0]["request_id"] != "1" {
			t.Fatalf("got %v", got)
		}
		send(object{"action": "authenticate", "api_key": Key})
		send(object{"action": "subscribe", "mode": "Depth", "symbols": []market.Ref{Call, {Exchange: "NFO", Symbol: "NONE"}}, "request_id": "2"})
		send(object{"action": "subscribe_orders"})
		got := received()
		if len(got) != 4 || got[0]["type"] != "auth" || got[1]["status"] != "partial" || got[2]["type"] != "market_data" || got[3]["type"] != "subscribe_orders" {
			t.Fatalf("got %v", got)
		}
		s.Move(Call, "120")
		got = received()
		if len(got) != 1 || got[0]["mode"] != 3.0 || got[0]["data"].(object)["ltp"] != 120.0 {
			t.Errorf("got %v", got)
		}
		if s.Subscribed()[Call] != "Depth" || s.FeedClients() != 1 {
			t.Errorf("subscribed: %v", s.Subscribed())
		}

		g.PlaceMarket(t.Context(), buy("65"))
		if got := statuses(received()); !slices.Equal(got, []string{"open", "complete"}) {
			t.Errorf("order updates: %v", got)
		}
		s.Behave(func(b *Behavior) { b.Updates = Updates{Reversed: true, Twice: true} })
		g.PlaceMarket(t.Context(), buy("65"))
		if got := statuses(received()); !slices.Equal(got, []string{"complete", "complete", "open", "open"}) {
			t.Errorf("reversed: %v", got)
		}
		s.Behave(func(b *Behavior) { b.Updates = Updates{Off: true} })
		g.PlaceMarket(t.Context(), buy("65"))
		if got := received(); len(got) != 0 {
			t.Errorf("off: %v", got)
		}

		time.Sleep(5 * time.Minute) // pings keep the connection up
		s.Behave(func(b *Behavior) { b.Feed.Silent = true })
		s.Move(Call, "121")
		if got := received(); len(got) != 0 {
			t.Errorf("silent: %v", got)
		}
		s.DropFeed(CloseServiceRestart)
		if got := received(); len(got) != 1 || got[0]["closed"] != 1012 {
			t.Errorf("closed: %v", got)
		}
	})
}

// An update may overtake the reply to the order it is about.
func TestUpdatesBeforeTheReply(t *testing.T) {
	for _, mode := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		bubble(t, func(t *testing.T, s *Server, g *trade.Client) {
			s.SetMode(mode)
			s.Behave(func(b *Behavior) { b.Updates.Early = mode == trade.ModeLive })
			send, received := feed(t, s)
			send(object{"action": "authenticate", "api_key": Key})
			send(object{"action": "subscribe_orders"})
			received()
			s.Inject("/placeorder", Slow(time.Second))
			go func() {
				order := buy("65")
				order.Mode = mode
				g.PlaceMarket(t.Context(), order)
			}()
			if got := statuses(received()); !slices.Equal(got, []string{"open", "complete"}) {
				t.Errorf("%s: while the request was open: %v", mode, got)
			}
			time.Sleep(2 * time.Second)
		})
	}
}

func TestFeedRefusals(t *testing.T) {
	bubble(t, func(t *testing.T, s *Server, _ *trade.Client) {
		s.Behave(func(b *Behavior) { b.Feed.RefuseKey = true })
		send, received := feed(t, s)
		send(object{"action": "authenticate", "api_key": Key})
		if got := received(); len(got) != 1 || got[0]["code"] != "AUTHENTICATION_ERROR" {
			t.Errorf("got %v", got)
		}
		s.Behave(func(b *Behavior) { b.Feed = Feed{BrokerDown: true} })
		send(object{"action": "authenticate", "api_key": Key})
		if got := received(); len(got) != 1 || got[0]["code"] != "BROKER_CONNECTION_ERROR" {
			t.Errorf("got %v", got)
		}
		time.Sleep(authTimeout)
		if got := received(); len(got) != 1 || got[0]["closed"] != 4401 {
			t.Errorf("without a key in time: got %v", got)
		}
		s.Behave(func(b *Behavior) { b.Unreachable = true })
		if _, err := s.Dial(t.Context(), "", ""); err == nil {
			t.Error("an unreachable server accepted a connection")
		}
	})
}

// A server that is gone does not answer on a connection that is still open either.
func TestUnreachable(t *testing.T) {
	bubble(t, func(t *testing.T, s *Server, g *trade.Client) {
		if book := g.Positions(t.Context()); book.Err != nil {
			t.Fatal(book.Err)
		}
		s.Behave(func(b *Behavior) { b.Unreachable = true })
		if book := g.Positions(t.Context()); book.Err == nil {
			t.Error("an unreachable server answered")
		}
		g.PlaceMarket(t.Context(), buy("65"))
		if orders := s.Orders(trade.ModeLive); len(orders) != 0 {
			t.Errorf("an unreachable server placed %v", orders)
		}
		s.Behave(func(b *Behavior) { b.Unreachable = false })
		if book := g.Positions(t.Context()); book.Err != nil {
			t.Error(book.Err)
		}
	})
}

// A server that hangs takes a request, and only the patience of the caller ends it.
func TestHangs(t *testing.T) {
	bubble(t, func(t *testing.T, s *Server, g *trade.Client) {
		s.Behave(func(b *Behavior) { b.Hangs = true })
		began := time.Now()
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		if book := g.Positions(ctx); book.Err == nil || time.Since(began) != 3*time.Second {
			t.Errorf("after %s: %v", time.Since(began), book.Err)
		}
		if got := g.PlaceMarket(t.Context(), buy("65")); got.Outcome != trade.OutcomeUnknown || len(s.Orders(trade.ModeLive)) != 0 {
			t.Errorf("an order that got no answer: %+v", got)
		}
		s.Behave(func(b *Behavior) { b.Hangs = false })
		if book := g.Positions(t.Context()); book.Err != nil {
			t.Error(book.Err)
		}
	})
}

// It also works over a real network, for the program in cmd.
func TestListen(t *testing.T) {
	s := New(Config{})
	defer s.Close()
	address, err := s.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	g := trade.New(trade.Config{BaseURL: "http://" + address.String() + "/api/v1", APIKey: Key})
	if mode, err := g.Mode(t.Context()); mode != trade.ModeLive || err != nil {
		t.Errorf("got %q, %v", mode, err)
	}
}

// The chain of an exchange has its own contracts and its own reference price,
// also when another exchange uses the same symbols.
func TestSameNamesOnTwoExchanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := New(Config{Contracts: SameNames()})
		defer s.Close()
		g := trade.New(trade.Config{BaseURL: s.BaseURL(), APIKey: Key, Dial: s.Dial})
		for call, want := range map[market.Ref]struct{ price, lot, last string }{
			GoldCall:      {"125650", "100", "1000"},
			OtherGoldCall: {"161600", "10", "36000"},
		} {
			expiry := market.Date{Year: 2027, Month: time.January, Day: 29}
			expiries, err := g.Expiries(t.Context(), market.Ref{Exchange: call.Exchange, Symbol: "GOLD"}, market.KindOption)
			if err != nil || len(expiries) != 2 || !slices.Contains(expiries, expiry) {
				t.Errorf("%s: the expiries are %v, %v", call.Exchange, expiries, err)
			}
			chain, err := g.OptionChain(t.Context(), trade.ChainRequest{Underlying: "GOLD", Exchange: call.Exchange, Expiry: expiry, Strikes: 10})
			if err != nil || chain.Reference != (market.Ref{Exchange: call.Exchange, Symbol: "GOLD05MAR27FUT"}) || !chain.ReferencePrice.Equal(dec(want.price)) {
				t.Fatalf("%s: the reference is %v at %s, %v", call.Exchange, chain.Reference, chain.ReferencePrice, err)
			}
			found := false
			for _, row := range chain.Rows {
				if leg := row.Call; leg != nil && leg.Instrument.Ref == call {
					found = leg.Last.Equal(dec(want.last)) && leg.Instrument.LotSize.Equal(dec(want.lot))
				}
			}
			if !found {
				t.Errorf("%s: the chain has no such call: %+v", call.Exchange, chain.Rows)
			}
		}
	})
}

// The list of all strikes of an expiry is found with a search, so the order and the limit
// must be those of a real server.
func TestSearchOrder(t *testing.T) {
	expiry := market.Date{Year: 2026, Month: time.December, Day: 29}
	contracts := slices.Concat(Ladder("BANKNIFTY", "NFO", expiry, "9000", "100", 2), Ladder("NIFTY", "NFO", expiry, "24000", "50", 3), ContractsFrom())
	synctest.Test(t, func(t *testing.T) {
		s := New(Config{Contracts: contracts})
		defer s.Close()
		g := trade.New(trade.Config{BaseURL: s.BaseURL(), APIKey: Key, Strategy: "test", Dial: s.Dial})
		names := func(text, exchange string) (names []string) {
			found, err := g.Search(t.Context(), text, exchange)
			if err != nil {
				t.Errorf("%q: %v", text, err)
			}
			for _, in := range found {
				names = append(names, in.Symbol)
			}
			return names
		}
		all := []string{
			"NIFTY29DEC2624000CE", "NIFTY29DEC2624000PE", "NIFTY29DEC2624050CE", "NIFTY29DEC2624050PE", "NIFTY29DEC2624100CE", "NIFTY29DEC2624100PE",
			"BANKNIFTY29DEC269000CE", "BANKNIFTY29DEC269000PE", "BANKNIFTY29DEC269100CE", "BANKNIFTY29DEC269100PE",
		}
		if got := names("nifty29dec26", "NFO"); !slices.Equal(got, all) {
			t.Errorf("those that begin with the text come first, the short ones before the long ones: %v", got)
		}
		if got := names("NIFTY29DEC2624050PE", ""); !slices.Equal(got, all[3:4]) {
			t.Errorf("an exact name: %v", got)
		}
		if got := names("24050 bank nifty", "NFO"); got != nil {
			t.Errorf("a word that is missing: %v", got)
		}
		if got := names("9000 nifty pe", "NFO"); !slices.Equal(got, all[7:8]) {
			t.Errorf("words in any order: %v", got)
		}
		if got := names("NIFTY", ""); got[0] != "NIFTY" {
			t.Errorf("the exact name comes first: %v", got)
		}
		s.Behave(func(b *Behavior) { b.SearchMost = 7 })
		if got := names("NIFTY29DEC26", "NFO"); !slices.Equal(got, all[:7]) {
			t.Errorf("the most that is sent: %v", got)
		}
	})
}

func limited(quantity, limit string) trade.LimitOrder {
	o := buy(quantity)
	return trade.LimitOrder{Ref: o.Ref, Product: o.Product, Side: o.Side, Quantity: o.Quantity, Limit: dec(limit), Mode: o.Mode}
}

// What is left of a limit order can be the best price there is. An order on the other
// side then trades with it, and the position stays what it was.
func TestOrdersOfOneAccountMeet(t *testing.T) {
	bubble(t, func(t *testing.T, s *Server, g *trade.Client) {
		s.SetPrice(Call, Price{Last: dec("100"), Bid: dec("99.95"), Ask: dec("100.05")})
		s.Plan(PartlyFilled("65"))
		g.PlaceLimit(t.Context(), limited("195", "102.05"))
		holds(t, s, trade.ModeLive, "65")

		sell := buy("65")
		sell.Side = trade.Sell
		g.PlaceMarket(t.Context(), sell)
		holds(t, s, trade.ModeLive, "65")
		if o := s.Orders(trade.ModeLive); !o[0].Filled.Decimal.Equal(dec("130")) || o[1].Status != trade.OrderComplete || !o[1].AveragePrice.Equal(dec("102.05")) {
			t.Errorf("got %+v", o)
		}
		sell.Quantity = dec("130") // half of it meets our own order, and the rest the market
		g.PlaceMarket(t.Context(), sell)
		holds(t, s, trade.ModeLive, "0")
		if o := s.Orders(trade.ModeLive); o[0].Status != trade.OrderComplete || !o[2].AveragePrice.Equal(dec("101")) {
			t.Errorf("got %+v", o)
		}
		// Below the bid of the market nobody meets it.
		s.Plan(NeverFilled())
		g.PlaceLimit(t.Context(), limited("65", "99"))
		g.PlaceMarket(t.Context(), sell)
		holds(t, s, trade.ModeLive, "-130")
	})
}

// The sandbox goes by the last price, fills all or nothing, and at the limit itself.
func TestLimitOrdersInTheSandbox(t *testing.T) {
	bubble(t, func(t *testing.T, s *Server, g *trade.Client) {
		s.SetMode(trade.ModeSandbox)
		order := limited("130", "101")
		order.Mode = trade.ModeSandbox
		s.SetPrice(Call, Price{Last: dec("102"), Bid: dec("99.95"), Ask: dec("100.05")})
		g.PlaceLimit(t.Context(), order)
		holds(t, s, trade.ModeSandbox, "0")
		s.SetPrice(Call, Price{Last: dec("100.50"), Bid: dec("105"), Ask: dec("106")})
		holds(t, s, trade.ModeSandbox, "130")
		if o := s.Orders(trade.ModeSandbox)[0]; !o.AveragePrice.Equal(dec("101")) {
			t.Errorf("filled at %s", o.AveragePrice)
		}
	})
}

// Many brokers say of a cancelled order that nothing has filled, whatever did.
func TestCancelledOrderThatReportsZero(t *testing.T) {
	bubble(t, func(t *testing.T, s *Server, g *trade.Client) {
		s.Move(Call, "100")
		s.Behave(func(b *Behavior) { b.ZeroFilled = true })
		s.Plan(PartlyFilled("65"))
		id := g.PlaceLimit(t.Context(), limited("130", "102.05")).OrderID
		if read := g.OrderStatus(t.Context(), id); !read.Order.Filled.Decimal.Equal(dec("65")) {
			t.Errorf("while it is open: %+v", read.Order)
		}
		g.Cancel(t.Context(), trade.CancelOrder{OrderID: id, Mode: trade.ModeLive})
		read := g.OrderStatus(t.Context(), id)
		if read.Order.Status != trade.OrderCancelled || !read.Order.Filled.Valid || !read.Order.Filled.Decimal.IsZero() {
			t.Errorf("after the cancel: %+v", read.Order)
		}
		holds(t, s, trade.ModeLive, "65")
	})
}
