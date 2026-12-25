package stream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gorilla/websocket"
	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

func dec(text string) decimal.Decimal { return decimal.RequireFromString(text) }

// watched is a session whose owner reads everything at once.
type watched struct {
	Session
	t       *testing.T
	stopped chan struct{}

	mu     sync.Mutex
	ticks  []Tick
	orders []OrderUpdate
	states []State
}

func watch(t *testing.T, s Session) *watched {
	w := &watched{Session: s, t: t, stopped: make(chan struct{})}
	go func() {
		defer close(w.stopped)
		ticks, orders, states := s.Ticks(), s.Orders(), s.States()
		for ticks != nil || orders != nil || states != nil {
			select {
			case tick, open := <-ticks:
				if !open {
					ticks = nil
					continue
				}
				w.mu.Lock()
				w.ticks = append(w.ticks, tick)
				w.mu.Unlock()
			case order, open := <-orders:
				if !open {
					orders = nil
					continue
				}
				w.mu.Lock()
				w.orders = append(w.orders, order)
				w.mu.Unlock()
			case state, open := <-states:
				if !open {
					states = nil
					continue
				}
				w.mu.Lock()
				w.states = append(w.states, state)
				w.mu.Unlock()
			}
		}
	}()
	return w
}

// drain waits until nothing more happens at this moment, and returns and forgets
// everything that arrived in one of the lists.
func drain[T any](w *watched, list *[]T) []T {
	synctest.Wait()
	w.mu.Lock()
	defer w.mu.Unlock()
	out := *list
	*list = nil
	return out
}

func (w *watched) take() []Tick              { return drain(w, &w.ticks) }
func (w *watched) takeOrders() []OrderUpdate { return drain(w, &w.orders) }
func (w *watched) takeStates() []State       { return drain(w, &w.states) }

// state returns the newest state.
func (w *watched) state() State {
	w.t.Helper()
	synctest.Wait()
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.states) == 0 {
		w.t.Fatal("there has been no state")
	}
	return w.states[len(w.states)-1]
}

func (w *watched) lasts() []string {
	var out []string
	for _, tick := range w.take() {
		out = append(out, tick.Symbol+" "+tick.Last.String())
	}
	return out
}

// session runs a test with a server and a session on a fake clock.
func session(t *testing.T, prepare func(s *fakeoa.Server), test func(t *testing.T, s *fakeoa.Server, w *watched)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		server := fakeoa.New(fakeoa.Config{})
		defer server.Close()
		if prepare != nil {
			prepare(server)
		}
		w := watch(t, Open(SessionConfig{URL: server.StreamURL(), APIKey: fakeoa.Key, UserAgent: "test", Dial: server.Dial}))
		test(t, server, w)
		if err := w.Close(); err != nil {
			t.Error(err)
		}
		<-w.stopped // all three channels are closed
	})
}

func depthOf(ref market.Ref) Subscription { return Subscription{Ref: ref, Level: ModeDepth} }
func lastOf(ref market.Ref) Subscription  { return Subscription{Ref: ref, Level: ModeLTP} }

func TestSessionDeliversPrices(t *testing.T) {
	session(t, nil, func(t *testing.T, s *fakeoa.Server, w *watched) {
		w.SetSubscriptions([]Subscription{depthOf(fakeoa.Call), lastOf(fakeoa.Put), {Ref: fakeoa.Index, Level: ModeQuote}})
		if state := w.state(); state.Status != Connected || !state.OrderUpdates || state.Message != "" || len(state.Rejected) != 0 {
			t.Fatalf("got %+v", state)
		}
		w.take() // the prices at the start

		s.Move(fakeoa.Call, "101.50")
		s.Move(fakeoa.Put, "99.50")
		s.Move(fakeoa.Index, "24500")
		s.Move(fakeoa.Stock, "1501") // no one asked for this one
		ticks := w.take()
		if len(ticks) != 4 { // the call at two levels
			t.Fatalf("got %d ticks: %+v", len(ticks), ticks)
		}
		quote, call, put, index := ticks[0], ticks[1], ticks[2], ticks[3]
		if quote.Ref != fakeoa.Call || quote.Level != ModeQuote || !quote.Last.Equal(dec("101.5")) || quote.Bids != nil {
			t.Errorf("the quote of the call: %+v", quote)
		}
		if call.Ref != fakeoa.Call || call.Level != ModeDepth || !call.Last.Equal(dec("101.5")) || !call.Bid.Equal(dec("101.45")) || !call.Ask.Equal(dec("101.55")) ||
			len(call.Bids) != 1 || len(call.Asks) != 1 || !call.Volume.Valid || !call.ServerTime.Equal(time.Now()) || !call.ReceivedAt.Equal(time.Now()) {
			t.Errorf("depth: %+v", call)
		}
		if put.Level != ModeLTP || !put.Last.Equal(dec("99.5")) || !put.Bid.IsZero() || put.Bids != nil || put.Volume.Valid {
			t.Errorf("last price: %+v", put)
		}
		if index.Level != ModeQuote || !index.Last.Equal(dec("24500")) || index.Bids != nil {
			t.Errorf("quote: %+v", index)
		}
	})
}

func TestSetSubscriptionsWhileConnected(t *testing.T) {
	session(t, nil, func(t *testing.T, s *fakeoa.Server, w *watched) {
		want := func(subscribed map[market.Ref]string) {
			t.Helper()
			synctest.Wait()
			if got := s.Subscribed(); !maps.Equal(got, subscribed) {
				t.Errorf("subscribed %v, want %v", got, subscribed)
			}
		}
		w.SetSubscriptions([]Subscription{lastOf(fakeoa.Call), lastOf(fakeoa.Put)})
		want(map[market.Ref]string{fakeoa.Call: ModeLTP, fakeoa.Put: ModeLTP})
		w.SetSubscriptions([]Subscription{depthOf(fakeoa.Call), lastOf(fakeoa.Index)})
		want(map[market.Ref]string{fakeoa.Call: ModeDepth, fakeoa.Index: ModeLTP})
		// Twice in the list: the higher level counts, whatever the order.
		w.SetSubscriptions([]Subscription{lastOf(fakeoa.Call), depthOf(fakeoa.Call), lastOf(fakeoa.Call)})
		want(map[market.Ref]string{fakeoa.Call: ModeDepth})
		w.SetSubscriptions([]Subscription{lastOf(fakeoa.Call)})
		want(map[market.Ref]string{fakeoa.Call: ModeLTP})
		w.SetSubscriptions(nil)
		want(map[market.Ref]string{})
	})
}

// Some brokers send the order book without the last price, on which stops run,
// and quotes without bid and ask. Who wants the book must get both.
func TestTheOrderBookComesWithTheLastPrice(t *testing.T) {
	apart := func(s *fakeoa.Server) { s.Behave(func(b *fakeoa.Behavior) { b.Feed.Apart = true }) }
	session(t, apart, func(t *testing.T, s *fakeoa.Server, w *watched) {
		w.SetSubscriptions([]Subscription{depthOf(fakeoa.Call)})
		w.take()
		s.Move(fakeoa.Call, "101.50")
		var last, bid, ask decimal.Decimal
		for _, tick := range w.take() {
			if tick.Last.IsPositive() {
				last = tick.Last
			}
			if tick.Level == ModeDepth {
				bid, ask = tick.Bid, tick.Ask
			}
		}
		if !last.Equal(dec("101.5")) || !bid.Equal(dec("101.45")) || !ask.Equal(dec("101.55")) {
			t.Errorf("last %s, bid %s, ask %s", last, bid, ask)
		}
		// Nothing stays behind when only the last price is wanted again.
		w.SetSubscriptions([]Subscription{lastOf(fakeoa.Call)})
		w.take()
		s.Move(fakeoa.Call, "102")
		if ticks := w.take(); len(ticks) != 1 || ticks[0].Level != ModeLTP {
			t.Errorf("got %+v", ticks)
		}
	})
}

// An instrument of which only the order book is refused still has prices.
func TestOnlyTheOrderBookIsRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server := newScripted(t)
		w := watch(t, Open(server.config()))
		defer w.Close()
		server.accept()
		w.SetSubscriptions([]Subscription{depthOf(fakeoa.Call)})
		synctest.Wait()
		answer := func(mode, status string) {
			for _, frame := range server.sent() {
				if frame["action"] == "subscribe" && (mode == "" || frame["mode"] == mode) {
					server.say(fmt.Sprintf(`{"type":"subscribe","status":"partial","request_id":%q,"subscriptions":[{"symbol":%q,"exchange":%q,"status":%q,"message":"no order book"}]}`,
						frame["request_id"], fakeoa.Call.Symbol, fakeoa.Call.Exchange, status))
				}
			}
			synctest.Wait()
		}
		answer(ModeDepth, "error")
		if state := w.state(); len(state.Rejected) != 0 {
			t.Errorf("it has quotes and is listed as rejected: %+v", state.Rejected)
		}
		time.Sleep(rejectedDelay + time.Second)
		synctest.Wait()
		var again []any
		for _, frame := range server.sent() {
			if frame["action"] == "subscribe" {
				again = append(again, frame["mode"])
			}
		}
		if !slices.Equal(again, []any{ModeDepth}) {
			t.Errorf("asked again for %v, want only the order book", again)
		}
	})
}

// There must be no moment without prices when only the level changes.
func TestSubscribeComesBeforeUnsubscribe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server := newScripted(t)
		w := watch(t, Open(server.config()))
		defer w.Close()
		server.accept()
		w.SetSubscriptions([]Subscription{lastOf(fakeoa.Call), lastOf(fakeoa.Put)})
		synctest.Wait()
		server.sent()
		w.SetSubscriptions([]Subscription{depthOf(fakeoa.Call)})
		synctest.Wait()
		var actions []string
		for _, frame := range server.sent() {
			for _, symbol := range frame["symbols"].([]any) {
				actions = append(actions, fmt.Sprintf("%v %v %v", frame["action"], frame["mode"], symbol.(map[string]any)["symbol"]))
			}
		}
		want := []string{
			"subscribe Quote " + fakeoa.Call.Symbol, "subscribe Depth " + fakeoa.Call.Symbol,
			"unsubscribe LTP " + fakeoa.Call.Symbol, "unsubscribe LTP " + fakeoa.Put.Symbol,
		}
		if !slices.Equal(actions, want) {
			t.Errorf("sent %q, want %q", actions, want)
		}
		// The same list again changes nothing.
		w.SetSubscriptions([]Subscription{depthOf(fakeoa.Call)})
		synctest.Wait()
		if again := server.sent(); len(again) != 0 {
			t.Errorf("sent %v for the same list", again)
		}
	})
}

func TestSessionReconnects(t *testing.T) {
	for _, code := range []int{0, websocket.CloseServiceRestart, websocket.CloseGoingAway} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			session(t, nil, func(t *testing.T, s *fakeoa.Server, w *watched) {
				w.SetSubscriptions([]Subscription{depthOf(fakeoa.Call)})
				synctest.Wait()
				time.Sleep(time.Minute)
				w.take()
				w.takeStates()

				s.DropFeed(code)
				if state := w.state(); state.Status != Connecting || state.Message == "" || state.OrderUpdates {
					t.Errorf("after the drop: %+v", state)
				}
				w.SetSubscriptions([]Subscription{depthOf(fakeoa.Call), lastOf(fakeoa.Put)}) // while it is away
				time.Sleep(time.Second)
				if state := w.state(); state.Status != Connected || !state.OrderUpdates || state.Message != "" {
					t.Errorf("a second later: %+v", state)
				}
				if got := s.Subscribed(); got[fakeoa.Call] != ModeDepth || got[fakeoa.Put] != ModeLTP {
					t.Errorf("restored %v", got)
				}
				w.take()
				s.Move(fakeoa.Call, "77")
				if got := w.lasts(); !slices.Equal(got, []string{fakeoa.Call.Symbol + " 77", fakeoa.Call.Symbol + " 77"}) { // at both levels
					t.Errorf("got %v", got)
				}
				statuses := []Status{}
				for _, state := range w.takeStates() {
					statuses = append(statuses, state.Status)
				}
				if statuses = slices.Compact(statuses); !slices.Equal(statuses, []Status{Connecting, Connected}) {
					t.Errorf("went through %v", statuses)
				}
			})
		})
	}
}

func TestSessionBacksOffWhileTheServerIsDown(t *testing.T) {
	session(t, func(s *fakeoa.Server) { s.Behave(func(b *fakeoa.Behavior) { b.Unreachable = true }) }, func(t *testing.T, s *fakeoa.Server, w *watched) {
		w.SetSubscriptions([]Subscription{depthOf(fakeoa.Call)})
		time.Sleep(5 * time.Minute)
		if state := w.state(); state.Status != Connecting || !strings.Contains(state.Message, "refused") {
			t.Errorf("got %+v", state)
		}
		if told := len(w.takeStates()); told != 1 {
			t.Errorf("the same news was told %d times", told)
		}
		s.Behave(func(b *fakeoa.Behavior) { b.Unreachable = false })
		time.Sleep(maxDelay)
		if state := w.state(); state.Status != Connected || s.Subscribed()[fakeoa.Call] != ModeDepth {
			t.Errorf("when it is back: %+v", state)
		}
	})

	synctest.Test(t, func(t *testing.T) {
		server := newScripted(t)
		server.down = true
		w := watch(t, Open(server.config()))
		defer w.Close()
		time.Sleep(time.Minute)
		synctest.Wait()
		server.mu.Lock()
		defer server.mu.Unlock()
		var waits []time.Duration
		for i, attempt := range server.attempts[1:] {
			waits = append(waits, attempt.Sub(server.attempts[i]))
		}
		if len(waits) < 5 || waits[0] != firstDelay || !slices.IsSorted(waits) || waits[len(waits)-1] != maxDelay {
			t.Errorf("waited %v", waits)
		}
	})
}

func TestSessionRefused(t *testing.T) {
	session(t, func(s *fakeoa.Server) { s.Behave(func(b *fakeoa.Behavior) { b.Feed.RefuseKey = true }) }, func(t *testing.T, s *fakeoa.Server, w *watched) {
		w.SetSubscriptions([]Subscription{lastOf(fakeoa.Call)})
		if state := w.state(); state.Status != Refused || !strings.Contains(state.Message, "Invalid API key") {
			t.Fatalf("got %+v", state)
		}
		s.Behave(func(b *fakeoa.Behavior) { b.Feed.RefuseKey = false })
		time.Sleep(29 * time.Second)
		if state := w.state(); state.Status != Refused {
			t.Errorf("too early: %+v", state)
		}
		time.Sleep(2 * time.Second)
		if state := w.state(); state.Status != Connected || s.Subscribed()[fakeoa.Call] != ModeLTP {
			t.Errorf("after 30 seconds: %+v", state)
		}
	})
}

// The key is fine, but the broker's feed is not. The connection would stay open
// and never carry anything.
func TestSessionWithoutABroker(t *testing.T) {
	session(t, func(s *fakeoa.Server) { s.Behave(func(b *fakeoa.Behavior) { b.Feed.BrokerDown = true }) }, func(t *testing.T, s *fakeoa.Server, w *watched) {
		if state := w.state(); state.Status != Connecting || !strings.Contains(state.Message, "Failed to connect to broker") {
			t.Fatalf("got %+v", state)
		}
		time.Sleep(time.Minute)
		s.Behave(func(b *fakeoa.Behavior) { b.Feed.BrokerDown = false })
		time.Sleep(maxDelay)
		if state := w.state(); state.Status != Connected {
			t.Errorf("got %+v", state)
		}
	})
}

func TestRejectedInstruments(t *testing.T) {
	unknown := market.Ref{Exchange: "NFO", Symbol: "NONE"}
	reject := func(s *fakeoa.Server) {
		s.Behave(func(b *fakeoa.Behavior) { b.Feed.Reject = map[market.Ref]string{fakeoa.Put: "limit reached"} })
	}
	session(t, reject, func(t *testing.T, _ *fakeoa.Server, w *watched) {
		w.SetSubscriptions([]Subscription{lastOf(fakeoa.Call), lastOf(fakeoa.Put), depthOf(unknown)})
		want := map[market.Ref]string{fakeoa.Put: "limit reached", unknown: "Symbol not found"}
		if state := w.state(); state.Status != Connected || !maps.Equal(state.Rejected, want) {
			t.Errorf("got %+v", state)
		}
		w.SetSubscriptions([]Subscription{lastOf(fakeoa.Call), lastOf(fakeoa.Put)})
		if state := w.state(); !maps.Equal(state.Rejected, map[market.Ref]string{fakeoa.Put: "limit reached"}) {
			t.Errorf("one that is no longer wanted is still listed: %+v", state)
		}
		w.SetSubscriptions([]Subscription{lastOf(fakeoa.Call)})
		if state := w.state(); len(state.Rejected) != 0 {
			t.Errorf("got %+v", state)
		}
	})
}

// The reason may pass, and a position must not run on slow quotes all day.
func TestRejectedInstrumentsAreAskedForAgain(t *testing.T) {
	reject := func(s *fakeoa.Server) {
		s.Behave(func(b *fakeoa.Behavior) { b.Feed.Reject = map[market.Ref]string{fakeoa.Put: "limit reached"} })
	}
	session(t, reject, func(t *testing.T, s *fakeoa.Server, w *watched) {
		w.SetSubscriptions([]Subscription{lastOf(fakeoa.Call), depthOf(fakeoa.Put)})
		synctest.Wait()
		w.takeStates()
		time.Sleep(5 * time.Minute)
		if states := w.takeStates(); len(states) != 0 {
			t.Errorf("the same answer was told again: %+v", states)
		}
		s.Behave(func(b *fakeoa.Behavior) { b.Feed.Reject = nil })
		time.Sleep(rejectedDelay)
		if state := w.state(); len(state.Rejected) != 0 || state.Status != Connected {
			t.Errorf("got %+v", state)
		}
		if got := s.Subscribed(); got[fakeoa.Put] != ModeDepth || got[fakeoa.Call] != ModeLTP {
			t.Errorf("subscribed %v", got)
		}
	})
}

func TestOrderUpdates(t *testing.T) {
	session(t, nil, func(t *testing.T, s *fakeoa.Server, w *watched) {
		synctest.Wait()
		s.TradeElsewhere(trade.ModeLive, fakeoa.Call, market.ProductNRML, trade.Buy, "65")
		s.TradeElsewhere(trade.ModeSandbox, fakeoa.Call, market.ProductNRML, trade.Sell, "130")
		updates := w.takeOrders()
		if len(updates) != 4 {
			t.Fatalf("got %d updates: %+v", len(updates), updates)
		}
		open, complete, sandbox := updates[0], updates[1], updates[3]
		id := s.Orders(trade.ModeLive)[0].ID
		if open.ID != id || open.Status != trade.OrderOpen || !open.Filled.Valid || !open.Filled.Decimal.IsZero() {
			t.Errorf("open: %+v", open)
		}
		if complete.ID != id || complete.Mode != trade.ModeLive || complete.Ref != fakeoa.Call || complete.Product != market.ProductNRML || complete.Side != trade.Buy ||
			complete.PriceType != trade.PriceMarket || complete.Status != trade.OrderComplete || !complete.Quantity.Equal(dec("65")) ||
			!complete.Filled.Decimal.Equal(dec("65")) || !complete.AveragePrice.IsPositive() || !complete.ReceivedAt.Equal(time.Now()) {
			t.Errorf("complete: %+v", complete)
		}
		if sandbox.Mode != trade.ModeSandbox || sandbox.Side != trade.Sell {
			t.Errorf("sandbox: %+v", sandbox)
		}

		s.Broadcast(`{"type":"order_update","orderid":7,"order_status":"complete","filled_quantity":0,"average_price":NaN}`)
		s.Broadcast(`{"type":"order_update","mode":"analyze","orderid":"8","order_status":"rejected","rejection_reason":"no\nmargin"}`)
		s.Broadcast(`{"type":"order_update","order_status":"complete"}`)
		updates = w.takeOrders()
		if len(updates) != 2 || updates[0].ID != "7" || updates[0].Mode != trade.ModeLive || updates[0].Filled.Valid || !updates[0].AveragePrice.IsZero() ||
			updates[1].Reason != "no margin" {
			t.Errorf("got %+v", updates)
		}
	})
	session(t, func(s *fakeoa.Server) { s.Behave(func(b *fakeoa.Behavior) { b.Feed.NoOrders = true }) }, func(t *testing.T, s *fakeoa.Server, w *watched) {
		w.SetSubscriptions([]Subscription{lastOf(fakeoa.Call)})
		if state := w.state(); state.Status != Connected || state.OrderUpdates || s.Subscribed()[fakeoa.Call] != ModeLTP {
			t.Errorf("prices must work without order updates: %+v", state)
		}
	})
}

// The frames of different brokers differ. What is missing must stay missing: a
// price that was never sent must not look like zero, or like the last one.
func TestTickDecoding(t *testing.T) {
	at := time.Date(2026, time.December, 24, 3, 45, 0, 0, time.UTC)
	levels := func(texts ...string) []trade.Level {
		var out []trade.Level
		for _, text := range texts {
			price, quantity, _ := strings.Cut(text, "x")
			out = append(out, trade.Level{Price: dec(price), Quantity: dec(quantity)})
		}
		return out
	}
	volume := func(text string) decimal.NullDecimal { return decimal.NewNullDecimal(dec(text)) }
	tests := []struct {
		name, frame string
		want        *Tick // nil when nothing must be delivered
	}{
		{"last price", `"mode":1,"data":{"ltp":100.55,"timestamp":1798083900000}`, &Tick{Level: ModeLTP, Last: dec("100.55"), ServerTime: at}},
		{"time in seconds", `"mode":1,"data":{"ltp":100.55,"timestamp":1798083900}`, &Tick{Level: ModeLTP, Last: dec("100.55"), ServerTime: at}},
		{"no usable time", `"mode":1,"data":{"ltp":"100.55","timestamp":"soon"}`, &Tick{Level: ModeLTP, Last: dec("100.55")}},
		{"bid_price", `"mode":2,"data":{"ltp":100,"bid_price":99,"ask_price":101,"volume":7}`, &Tick{Level: ModeQuote, Last: dec("100"), Bid: dec("99"), Ask: dec("101"), Volume: volume("7")}},
		{"bid", `"mode":2,"data":{"ltp":100,"bid":99,"ask":101,"volume":0}`, &Tick{Level: ModeQuote, Last: dec("100"), Bid: dec("99"), Ask: dec("101"), Volume: volume("0")}},
		{"best_bid_price", `"mode":"Quote","data":{"ltp":100,"best_bid_price":99,"best_ask_price":101}`, &Tick{Level: ModeQuote, Last: dec("100"), Bid: dec("99"), Ask: dec("101")}},
		{"an empty name does not hide another", `"mode":2,"data":{"ltp":100,"bid_price":0,"bid":99,"ask_price":null,"ask":101}`, &Tick{Level: ModeQuote, Last: dec("100"), Bid: dec("99"), Ask: dec("101")}},
		{
			"depth filled up with zeros", `"mode":3,"data":{"ltp":100,"bid":1,"ask":2,"depth":{"buy":[{"price":98,"quantity":5,"orders":1},{"price":99,"quantity":10},{"price":0,"quantity":0}],"sell":[{"price":101,"quantity":65},{"price":0.0,"quantity":0}]}}`,
			&Tick{Level: ModeDepth, Last: dec("100"), Bid: dec("99"), Ask: dec("101"), Bids: levels("99x10", "98x5"), Asks: levels("101x65")},
		},
		{
			"depth with other names", `"mode":3,"data":{"ltp":100,"depth":{"bids":[{"price":99,"quantity":10}],"asks":[{"price":101,"quantity":65}]}}`,
			&Tick{Level: ModeDepth, Last: dec("100"), Bid: dec("99"), Ask: dec("101"), Bids: levels("99x10"), Asks: levels("101x65")},
		},
		{
			"depth beside the prices", `"mode":3,"data":{"ltp":100,"bids":[{"price":99,"quantity":10}],"asks":[]}`,
			&Tick{Level: ModeDepth, Last: dec("100"), Bid: dec("99"), Bids: levels("99x10")},
		},
		{"no last price", `"mode":3,"data":{"depth":{"buy":[{"price":99,"quantity":10}],"sell":[]}}`, &Tick{Level: ModeDepth, Bid: dec("99"), Bids: levels("99x10")}},
		{"last price of zero", `"mode":2,"data":{"ltp":0,"bid":99}`, &Tick{Level: ModeQuote, Bid: dec("99")}},
		{"negative last price", `"mode":2,"data":{"ltp":-5,"ask":99}`, &Tick{Level: ModeQuote, Ask: dec("99")}},
		{"not a number", `"mode":2,"data":{"ltp":NaN,"ask":99,"volume":NaN}`, &Tick{Level: ModeQuote, Ask: dec("99")}},
		{"a mode without a name", `"mode":9,"data":{"ltp":5}`, &Tick{Last: dec("5")}},
		{"nothing usable", `"mode":1,"data":{"ltp":0}`, nil},
		{"only a volume", `"mode":1,"data":{"volume":5}`, nil},
		{"no data", `"mode":1`, nil},
		{"data is a text", `"mode":1,"data":"x"`, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			session(t, nil, func(t *testing.T, s *fakeoa.Server, w *watched) {
				w.take()
				s.Broadcast(`{"type":"market_data","symbol":"X","exchange":"NSE",` + tt.frame + `}`)
				got := w.take()
				if tt.want == nil {
					if len(got) != 0 {
						t.Errorf("got %+v", got)
					}
					return
				}
				if len(got) != 1 {
					t.Fatalf("got %d ticks", len(got))
				}
				tt.want.Ref, tt.want.ReceivedAt = market.Ref{Exchange: "NSE", Symbol: "X"}, time.Now()
				if got, want := show(got[0]), show(*tt.want); got != want {
					t.Errorf("got  %s\nwant %s", got, want)
				}
			})
		})
	}
}

func show(t Tick) string {
	encoded, err := json.Marshal([]any{t, t.ServerTime.UTC(), t.ReceivedAt.UTC()})
	if err != nil {
		panic(err)
	}
	var fields []any
	_ = json.Unmarshal(encoded, &fields)
	tick := fields[0].(map[string]any)
	delete(tick, "ServerTime")
	delete(tick, "ReceivedAt")
	return fmt.Sprint(fields)
}

func TestStrangeFramesDoNoHarm(t *testing.T) {
	session(t, nil, func(t *testing.T, s *fakeoa.Server, w *watched) {
		w.SetSubscriptions([]Subscription{lastOf(fakeoa.Call)})
		w.take()
		for _, frame := range []string{
			"", "null", "[]", "5", "hello", `{"type":7}`, `{"type":"market_data"}`, `{"type":"market_data","data":[]}`, `{"type":"news","text":"x"}`,
			`{"status":"error","code":"PROCESSING_ERROR","message":"x"}`, `{"type":"subscribe","status":"partial","subscriptions":"x"}`, `{"type":"subscribe","request_id":"999","status":"error"}`,
		} {
			s.Broadcast(frame)
		}
		s.Move(fakeoa.Call, "55")
		if got := w.lasts(); !slices.Equal(got, []string{fakeoa.Call.Symbol + " 55"}) || w.state().Status != Connected {
			t.Errorf("got %v, %+v", got, w.state())
		}
	})
}

// An owner that does not read must not slow down the server or lose an order.
func TestSlowOwner(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server := fakeoa.New(fakeoa.Config{})
		defer server.Close()
		s := Open(SessionConfig{URL: server.StreamURL(), APIKey: fakeoa.Key, Dial: server.Dial})
		s.SetSubscriptions([]Subscription{lastOf(fakeoa.Call)})
		synctest.Wait()

		const extra = 500
		trades := 0
		for i := range maxTicks + extra {
			server.Move(fakeoa.Call, fmt.Sprint(i+1))
			if i%100 == 0 {
				trades++
				server.TradeElsewhere(trade.ModeLive, fakeoa.Put, market.ProductNRML, trade.Buy, "65")
			}
		}
		synctest.Wait() // the session has read everything from the network
		time.Sleep(2 * time.Second)

		w := watch(t, s)
		ticks := w.take()
		if last := ticks[len(ticks)-1].Last; !last.Equal(decimal.NewFromInt(maxTicks + extra)) {
			t.Errorf("the newest tick is %s", last)
		}
		for i := 2; i < len(ticks); i++ { // the first can be older: it was on its way out
			if !ticks[i].Last.Equal(ticks[i-1].Last.Add(decimal.NewFromInt(1))) {
				t.Fatalf("tick %s follows %s", ticks[i].Last, ticks[i-1].Last)
			}
		}
		if state := w.state(); int(state.Dropped)+len(ticks) != maxTicks+extra+1 || state.Dropped == 0 { // one more at the subscription
			t.Errorf("%d dropped and %d delivered", state.Dropped, len(ticks))
		}
		if got := len(w.takeOrders()); got != 2*trades { // open and complete
			t.Errorf("got %d order updates for %d trades", got, trades)
		}
		if states := w.takeStates(); states[0].Status != Connected {
			t.Errorf("states were lost: %+v", states)
		}
		_ = s.Close()
		<-w.stopped
	})
}

// Close must work although no one reads, twice, and before a connection exists.
func TestClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server := fakeoa.New(fakeoa.Config{})
		defer server.Close()
		s := Open(SessionConfig{URL: server.StreamURL(), APIKey: fakeoa.Key, Dial: server.Dial})
		s.SetSubscriptions([]Subscription{depthOf(fakeoa.Call)})
		synctest.Wait()
		server.Move(fakeoa.Call, "5")
		started := time.Now()
		_ = s.Close()
		_ = s.Close()
		if took := time.Since(started); took > 3*time.Second {
			t.Errorf("Close took %v", took)
		}
		if _, open := <-s.Ticks(); open {
			t.Error("something was sent after Close")
		}
		if _, open := <-s.States(); open {
			t.Error("a state was sent after Close")
		}
		s.SetSubscriptions([]Subscription{lastOf(fakeoa.Put)}) // too late, and harmless
		synctest.Wait()
		if server.FeedClients() != 0 {
			t.Error("the connection is still there")
		}

		early := Open(SessionConfig{URL: server.StreamURL(), APIKey: fakeoa.Key, Dial: server.Dial})
		_ = early.Close()

		server.Behave(func(b *fakeoa.Behavior) { b.Unreachable = true })
		away := Open(SessionConfig{URL: server.StreamURL(), APIKey: fakeoa.Key, Dial: server.Dial})
		time.Sleep(time.Second)
		started = time.Now()
		_ = away.Close()
		if time.Since(started) != 0 {
			t.Error("Close waited for the next attempt")
		}
	})
}

// A connection can die without a word, such as when a laptop sleeps.
func TestDeadConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server := newScripted(t)
		w := watch(t, Open(server.config()))
		defer w.Close()
		server.accept()
		if state := w.state(); state.Status != Connected {
			t.Fatalf("got %+v", state)
		}
		time.Sleep(10 * time.Minute)                    // quiet, but alive: the pings are answered
		if states := w.takeStates(); len(states) != 2 { // connected, then order updates
			t.Errorf("got %+v", states)
		}
		close(server.frozen)
		w.SetSubscriptions([]Subscription{lastOf(fakeoa.Call)}) // the last frame it reads
		time.Sleep(deadTime + pingTime)
		if state := w.state(); state.Status != Connecting || state.Message == "" {
			t.Errorf("got %+v", state)
		}
	})
}

// The server has stopped reading, so what the session writes gets stuck.
func TestCloseWhileAWriteIsStuck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server := newScripted(t)
		w := watch(t, Open(server.config()))
		server.accept()
		close(server.frozen)
		w.SetSubscriptions([]Subscription{lastOf(fakeoa.Call)}) // the last frame it reads
		synctest.Wait()
		w.SetSubscriptions([]Subscription{lastOf(fakeoa.Put)})
		synctest.Wait()
		started := time.Now()
		_ = w.Close()
		if took := time.Since(started); took > 3*time.Second {
			t.Errorf("Close took %v", took)
		}
		<-w.stopped
	})
}

// Pings of both sides cross each other every 20 seconds.
func TestTheConnectionLasts(t *testing.T) {
	session(t, nil, func(t *testing.T, s *fakeoa.Server, w *watched) {
		w.SetSubscriptions([]Subscription{lastOf(fakeoa.Call)})
		synctest.Wait()
		w.takeStates()
		time.Sleep(time.Hour)
		if states := w.takeStates(); len(states) != 0 {
			t.Errorf("got %d states, the first %+v", len(states), states[0])
		}
	})
}

// The server says nothing after the key was sent.
func TestNoAnswerToTheKey(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server := newScripted(t)
		w := watch(t, Open(server.config()))
		defer w.Close()
		time.Sleep(DefaultAckTimeout + time.Second)
		if state := w.state(); state.Status != Connecting || !strings.Contains(state.Message, "in time") {
			t.Errorf("got %+v", state)
		}
	})
}

func TestTheKeyIsNeverLogged(t *testing.T) {
	const secret = "secret-key-0123456789"
	var logged bytes.Buffer
	synctest.Test(t, func(t *testing.T) {
		server := newScripted(t)
		config := server.config()
		config.APIKey = secret
		config.Log = slog.New(slog.NewTextHandler(&logged, nil))
		w := watch(t, Open(config))
		synctest.Wait()
		server.say(`{"status":"error","code":"AUTHENTICATION_ERROR","message":"bad key ` + secret + `"}`)
		if state := w.state(); state.Status != Refused || strings.Contains(state.Message, secret) || !strings.Contains(state.Message, "bad key") {
			t.Errorf("got %+v", state)
		}
		_ = w.Close()
		<-w.stopped
	})
	if logged.Len() == 0 || strings.Contains(logged.String(), secret) {
		t.Errorf("logged %q", logged.String())
	}
}

// scripted is a WebSocket server that does only what the test tells it to.
type scripted struct {
	t      *testing.T
	memory *fakeoa.Memory
	down   bool
	frozen chan struct{}
	done   chan struct{}

	mu       sync.Mutex
	attempts []time.Time
	conn     *websocket.Conn
	frames   []map[string]any // what the session sent
}

func newScripted(t *testing.T) *scripted {
	s := &scripted{t: t, frozen: make(chan struct{}), done: make(chan struct{})}
	s.memory = fakeoa.Serve(http.HandlerFunc(s.serve))
	t.Cleanup(func() {
		close(s.done)
		s.memory.Close()
	})
	return s
}

func (s *scripted) serve(w http.ResponseWriter, r *http.Request) {
	conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
	if err != nil {
		s.t.Error(err)
		return
	}
	defer conn.Close()
	s.mu.Lock()
	s.conn = conn
	s.mu.Unlock()
	for {
		var frame map[string]any
		if conn.ReadJSON(&frame) != nil {
			return
		}
		s.mu.Lock()
		s.frames = append(s.frames, frame)
		s.mu.Unlock()
		select {
		case <-s.frozen: // it does not read any more, but the connection stays
			<-s.done
			return
		default:
		}
	}
}

func (s *scripted) config() SessionConfig {
	return SessionConfig{URL: "ws://openalgo.example.com", APIKey: fakeoa.Key, Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
		s.mu.Lock()
		s.attempts = append(s.attempts, time.Now())
		s.mu.Unlock()
		if s.down {
			return nil, errors.New("connection refused")
		}
		return s.memory.Dial(ctx, network, address)
	}}
}

func (s *scripted) say(frame string) {
	synctest.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.conn.WriteMessage(websocket.TextMessage, []byte(frame)); err != nil {
		s.t.Error(err)
	}
}

// accept lets the session in, with order updates.
func (s *scripted) accept() {
	s.say(`{"type":"auth","status":"success","message":"Authentication successful"}`)
	s.say(`{"type":"subscribe_orders","status":"success"}`)
}

// sent returns what the session has sent since the last call.
func (s *scripted) sent() []map[string]any {
	synctest.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	frames := s.frames
	s.frames = nil
	return frames
}
