package ticket

import (
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// answered is an answer of the server in place of its own. The request is handled
// when done is true.
func answered(status int, body string, done bool) fakeoa.Fault {
	return fakeoa.Fault{Status: status, Body: body, Ignore: !done}
}

func refusedBy(message string, done bool) fakeoa.Fault {
	return answered(http.StatusInternalServerError, `{"status":"error","message":"`+message+`"}`, done)
}

// faults is everything that can happen to a request on its way.
var faults = map[string]func(b *bench, path string){
	"a good answer":                      func(*bench, string) {},
	"the reply is lost":                  func(b *bench, path string) { b.server.Inject(path, fakeoa.LostReply()) },
	"the request is lost":                func(b *bench, path string) { b.server.Inject(path, fakeoa.LostRequest()) },
	"a failure inside, and it was done":  func(b *bench, path string) { b.server.Inject(path, fakeoa.ErrorAfter()) },
	"a failure inside, and nothing done": func(b *bench, path string) { b.server.Inject(path, fakeoa.ErrorBefore()) },
	"the broker was silent, but did it":  func(b *bench, path string) { b.server.Inject(path, fakeoa.Unanswered()) },
	"the broker was silent":              func(b *bench, path string) { f := fakeoa.Unanswered(); f.Ignore = true; b.server.Inject(path, f) },
	"a page instead of an answer": func(b *bench, path string) {
		b.server.Inject(path, answered(http.StatusServiceUnavailable, "<html>busy</html>", false))
	},
	"the broker refused":             func(b *bench, path string) { b.server.Inject(path, refusedBy("Margin exceeds limit", false)) },
	"the broker refused, but did it": func(b *bench, path string) { b.server.Inject(path, refusedBy("Margin exceeds limit", true)) },
	"too many requests":              func(b *bench, path string) { b.server.Inject(path, fakeoa.RateLimited()) },
	"an answer after the time":       func(b *bench, path string) { b.server.Inject(path, fakeoa.Slow(70*time.Second)) },
	"done after the time":            func(b *bench, path string) { b.server.Inject(path, fakeoa.Late(70*time.Second)) },
	"no connection":                  func(b *bench, _ string) { b.server.Behave(func(o *fakeoa.Behavior) { o.Unreachable = true }) },
	"the mode changes on the way": func(b *bench, _ string) {
		if b.desk.Snapshot().Server.Mode == trade.ModeLive {
			b.server.SetMode(trade.ModeSandbox)
		} else {
			b.server.SetMode(trade.ModeLive)
		}
	},
	"it waits for approval": func(b *bench, _ string) { b.server.SetSemiAuto(true) },
}

// Every fault on every kind of request ends in the right state, and one confirmation
// sends exactly one request, whatever happens in the minutes after it.
func TestOutcomes(t *testing.T) {
	// What a request makes is looked for among the new orders, what it changes in the
	// row that it is about.
	makes := map[string]ReportState{
		"a good answer": Accepted, "the reply is lost": Found, "the request is lost": Unknown,
		"a failure inside, and it was done": Found, "a failure inside, and nothing done": Unknown,
		"the broker was silent, but did it": Found, "the broker was silent": Unknown, "a page instead of an answer": Unknown,
		"the broker refused": NotFound, "the broker refused, but did it": Found, "too many requests": NotSent,
		"an answer after the time": Found, "done after the time": Found, "no connection": NotSent,
		"the mode changes on the way": WrongMode, "it waits for approval": Queued,
	}
	changes := maps.Clone(makes)
	for _, done := range []string{
		"the reply is lost", "a failure inside, and it was done", "the broker was silent, but did it", "the broker refused, but did it",
		"an answer after the time", "done after the time",
	} {
		changes[done] = Accepted
	}
	changes["it waits for approval"] = NotSent
	// The sandbox has its own orders and says that it does not have this one.
	changes["the mode changes on the way"] = NotSent
	with := func(states map[string]ReportState, more map[string]ReportState) map[string]ReportState {
		states = maps.Clone(states)
		maps.Copy(states, more)
		return states
	}
	restingOrder := func(b *bench) trade.OrderRow {
		b.server.Plan(fakeoa.NeverFilled())
		id := b.send(Place{buying()})
		b.wait(time.Second)
		number := b.report(id).Result.OrderID
		for _, o := range b.desk.Snapshot().Orders.Rows {
			if o.ID == number {
				return o
			}
		}
		b.Fatalf("order %s is not in the book", number)
		return trade.OrderRow{}
	}
	standingOrder := func(b *bench) trade.GTT {
		b.send(PlaceGTT{standing()})
		b.wait(time.Second)
		for _, row := range b.desk.Snapshot().GTTs.Rows {
			if row.Ref == contract {
				return row
			}
		}
		b.Fatal("the standing order is not in the list")
		return trade.GTT{}
	}

	for name, kind := range map[string]struct {
		path    string
		request func(b *bench) Request
		want    map[string]ReportState
	}{
		"place": {path: "/placeorder", request: func(*bench) Request { return market130() }, want: makes},
		"close": {
			path:    "/placesmartorder",
			request: func(b *bench) Request { return Close{b.own(contract, market.ProductNRML, trade.Buy, "130")} },
			// The other mode has no such position, so nothing was placed there. After an
			// error the position is read once: a flat one means that nothing is left to do.
			want: with(makes, map[string]ReportState{"the mode changes on the way": NotSent, "the broker refused, but did it": NothingToClose, "a failure inside, and it was done": NothingToClose}),
		},
		"basket": {
			path: "/basketorder",
			request: func(*bench) Request {
				return PlaceBasket{[]trade.NewOrder{buying(atMarket), buying(atMarket, selling, on(put, market.ProductNRML, "65"))}}
			},
			// The server never passes on a reason of the broker for the whole basket.
			want: with(makes, map[string]ReportState{"the broker refused": Unknown}),
		},
		"split": {
			path: "/splitorder",
			request: func(*bench) Request {
				return PlaceSplit{buying(atMarket, func(o *trade.NewOrder) { o.Quantity = d("3575") }), d("1755")}
			},
			want: with(makes, map[string]ReportState{"the broker refused": Unknown}),
		},
		"standing order": {path: "/placegttorder", request: func(*bench) Request { return PlaceGTT{standing()} }, want: makes},
		"change": {
			path: "/modifyorder",
			request: func(b *bench) Request {
				return change(restingOrder(b), func(o *trade.NewOrder) { o.Price = d("91") })
			},
			want: changes,
		},
		"cancel": {
			path: "/cancelorder", request: func(b *bench) Request { return Cancel{restingOrder(b)} },
			// The scalper's call does not say whether a reason came from the broker.
			want: with(changes, map[string]ReportState{"the broker refused": Unknown}),
		},
		"standing change": {
			path: "/modifygttorder",
			request: func(b *bench) Request {
				return ModifyGTT{standingOrder(b), standing(func(o *trade.NewGTT) { o.Below.Trigger = d("91") })}
			},
			want: changes,
		},
		"standing cancel": {
			path: "/cancelgttorder", request: func(b *bench) Request { return CancelGTT{standingOrder(b)} },
			want: changes,
		},
		"start": {
			path:    "/strategy/start",
			request: func(b *bench) Request { return StartStrategy{b.desk.Snapshot().Strategies.Rows[0], trade.RunSandbox} },
			want:    with(makes, map[string]ReportState{"the broker refused": Unknown, "the mode changes on the way": Accepted, "it waits for approval": Accepted}),
		},
		"stop": {
			path: "/strategy/stop",
			request: func(b *bench) Request {
				b.send(StartStrategy{b.desk.Snapshot().Strategies.Rows[0], trade.RunSandbox})
				b.wait(time.Second)
				strategy := b.desk.Snapshot().Strategies.Rows[0]
				return StopStrategy{strategy, trade.StrategyRun{ID: strategy.RunID, StrategyID: strategy.ID, Mode: trade.RunSandbox}}
			},
			want: with(changes, map[string]ReportState{"the broker refused": Unknown, "the mode changes on the way": Accepted, "it waits for approval": Accepted}),
		},
	} {
		for fault, break_ := range faults {
			want, known := kind.want[fault]
			if !known {
				t.Fatalf("nobody has said what %s means for %s", fault, name)
			}
			t.Run(name+"/"+fault, func(t *testing.T) {
				t.Parallel()
				onBench(t, options{}, func(b *bench) {
					// An order that was seen before proves later that a read is a real one.
					b.send(Place{buying(on(stock, market.ProductMIS, "1"), atMarket)})
					b.send(PlaceGTT{standing(func(o *trade.NewGTT) { o.Ref, o.Below = put, trade.GTTTrigger{Trigger: d("70"), Limit: d("69")} })})
					b.wait(time.Second)
					request := kind.request(b)
					id := b.ready(request)
					before := len(b.server.Requests(kind.path))
					break_(b, kind.path)
					if err := b.tickets.Confirm(id); err != nil {
						t.Fatal(err)
					}
					r := b.expect(id, want, 75*time.Second+LookFor)
					if !r.State.Ended() || r.Text == "" {
						t.Errorf("the report is not complete: %+v", r)
					}
					b.wait(20 * time.Second)
					if got := b.report(id).State; got != want {
						t.Errorf("the state became %d later, want %d", got, want)
					}
					b.requests(kind.path, before+1-boolInt(fault == "no connection"))
				})
			})
		}
	}
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// The sandbox works out itself what happens to an order, so its refusal is certain.
func TestOutcomesInSandboxMode(t *testing.T) {
	for name, tt := range map[string]struct {
		fault fakeoa.Fault
		want  ReportState
	}{
		"a good answer":       {fakeoa.Fault{}, Accepted},
		"refused":             {answered(400, `{"status":"error","mode":"analyze","message":"Insufficient funds"}`, false), NotSent},
		"the reply is lost":   {fakeoa.LostReply(), Found},
		"the request is lost": {fakeoa.LostRequest(), Unknown},
	} {
		t.Run(name, func(t *testing.T) {
			onBench(t, options{mode: trade.ModeSandbox}, func(b *bench) {
				b.server.Inject("/placeorder", tt.fault)
				b.expect(b.send(market130()), tt.want, LookFor+time.Second)
				b.requests("/placeorder", 1)
			})
		})
	}
}

// Many brokers answer a read that failed with an empty book.
func TestAnEmptyBookProvesNothing(t *testing.T) {
	onBench(t, options{noOrders: true}, func(b *bench) {
		b.server.Inject("/placeorder", refusedBy("Margin exceeds limit", false))
		id := b.send(market130())
		b.wait(30 * time.Second)
		if r := b.report(id); r.State != Looking {
			t.Fatalf("got %+v", r)
		}
		b.expect(id, Unknown, LookFor)
	})
}

func TestNotFoundTakesItsTime(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.send(Place{buying(on(stock, market.ProductMIS, "1"), atMarket)})
		b.server.Inject("/placeorder", refusedBy("Margin exceeds limit", false))
		id := b.send(market130())
		b.wait(NotFoundAfter - 100*time.Millisecond)
		if r := b.report(id); r.State != Looking {
			t.Errorf("after less than %s: %+v", NotFoundAfter, r)
		}
		if r := b.expect(id, NotFound, 5*time.Second); !strings.Contains(r.Text, "Margin exceeds limit") {
			t.Errorf("the reason is missing: %s", r.Text)
		}
	})
}

// An order that was there before, that another request made, or that is another one,
// is not the one that is looked for.
func TestFoundIsNotJustAnyOrder(t *testing.T) {
	type orders = []trade.NewOrder
	for name, tt := range map[string]struct {
		before, after orders // by another program
		want          ReportState
	}{
		"the same before":             {before: orders{buying(atMarket)}, want: Unknown},
		"the same after":              {after: orders{buying(atMarket)}, want: Found},
		"another side":                {after: orders{buying(atMarket, selling)}, want: Unknown},
		"another quantity":            {after: orders{buying(atMarket, on(contract, market.ProductNRML, "65"))}, want: Unknown},
		"another contract":            {after: orders{buying(atMarket, on(put, market.ProductNRML, "130"))}, want: Unknown},
		"only the product is another": {after: orders{buying(atMarket, on(contract, market.ProductMIS, "130"))}, want: Found},
	} {
		t.Run(name, func(t *testing.T) {
			onBench(t, options{}, func(b *bench) {
				other := trade.New(trade.Config{BaseURL: b.server.BaseURL(), APIKey: fakeoa.Key, Strategy: "other", Dial: b.server.Dial})
				for _, o := range tt.before {
					o.Mode = trade.ModeLive
					other.Place(b.Context(), o)
				}
				id := b.ready(market130())
				b.server.Inject("/placeorder", fakeoa.LostRequest())
				if err := b.tickets.Confirm(id); err != nil {
					t.Fatal(err)
				}
				b.wait(time.Second)
				for _, o := range tt.after {
					o.Mode = trade.ModeLive
					other.Place(b.Context(), o)
				}
				r := b.expect(id, tt.want, LookFor+time.Second)
				if (len(r.Found) > 0) != (tt.want == Found) {
					t.Errorf("found %v", r.Found)
				}
			})
		})
	}
}

// Two equal orders, one of them certain: the certain one is not the lost one.
func TestFoundIsNotAnotherOrderFromHere(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.server.Inject("/placeorder", fakeoa.LostRequest(), fakeoa.Slow(20*time.Second))
		lost, slow := b.ready(market130()), uint64(0)
		if err := b.tickets.Confirm(lost); err != nil {
			t.Fatal(err)
		}
		b.wait(time.Second)
		slow = b.send(market130())
		b.wait(10 * time.Second)
		if r := b.report(lost); r.State != Looking {
			t.Errorf("an order that waits for its answer was taken for the lost one: %+v", r)
		}
		b.expect(slow, Accepted, 15*time.Second)
		b.expect(lost, Unknown, LookFor)
	})
}

func TestGroupsAreShownLegByLeg(t *testing.T) {
	basket := PlaceBasket{[]trade.NewOrder{
		buying(atMarket, selling, on(put, market.ProductNRML, "65")), buying(atMarket), buying(on(stock, market.ProductMIS, "1"), atMarket),
	}}
	states := func(r Report) (list []ReportState) {
		for _, o := range r.Orders {
			list = append(list, o.State)
		}
		return list
	}
	same := func(got, want []ReportState) bool {
		return len(got) == len(want) && got[0] == want[0] && got[1] == want[1] && got[2] == want[2]
	}
	t.Run("one is rejected by the broker later", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			b.server.Plan(fakeoa.Plan{}, fakeoa.Plan{Delay: 3 * time.Second, Reject: "too late"}, fakeoa.Plan{})
			id := b.send(basket)
			if r := b.expect(id, Accepted, time.Second); !same(states(r), []ReportState{Accepted, Accepted, Accepted}) {
				t.Errorf("got %+v", r)
			}
			b.wait(10 * time.Second)
			r := b.report(id) // the buys go first, so the second order is the last leg
			if r.State != Partly || !same(states(r), []ReportState{Accepted, Accepted, Refused}) || !strings.Contains(r.Legs[2].Message, "rejected") ||
				!strings.Contains(r.Text, "Of 3 orders: 2 accepted, 1 rejected") {
				t.Errorf("got %+v", r)
			}
		})
	})
	t.Run("one has no certain answer, but is there", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			b.server.Inject("/basketorder", answered(200, `{"status":"success","results":[
				{"symbol":"`+contract.Symbol+`","status":"success","orderid":"501"},
				{"symbol":"ABC","status":"error","message":"The connection to the broker dropped after the order was sent, so it may have been placed. Check the order book before placing it again."},
				{"symbol":"`+put.Symbol+`","status":"success","orderid":"503"}]}`, true))
			id := b.send(basket)
			r := b.expect(id, Found, 5*time.Second)
			if !same(states(r), []ReportState{Accepted, Found, Accepted}[0:3]) && !same(states(r), []ReportState{Accepted, Accepted, Found}) {
				t.Errorf("got %+v", r)
			}
			if r.Legs[0].OrderID != "503" || r.Legs[1].OrderID != "501" || r.Orders[2].State != Found {
				t.Errorf("the legs are not in their order: %+v", r)
			}
		})
	})
	t.Run("one was refused with a reason", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			b.send(Place{buying(on(stock, market.ProductMIS, "5"), atMarket)})
			b.server.Inject("/basketorder", answered(200, `{"status":"success","results":[
				{"symbol":"`+contract.Symbol+`","status":"success","orderid":"501"},
				{"symbol":"ABC","status":"error","message":"Insufficient funds"},
				{"symbol":"`+put.Symbol+`","status":"success","orderid":"503"}]}`, false))
			id := b.send(basket)
			r := b.expect(id, Partly, 20*time.Second)
			if !same(states(r), []ReportState{Accepted, Accepted, NotFound}) || !strings.Contains(r.Legs[2].Message, "Insufficient funds") ||
				!strings.Contains(r.Text, "Of 3 orders: 2 accepted, 1 most probably not placed") {
				t.Errorf("got %+v", r)
			}
		})
	})
	t.Run("in the sandbox a refusal is certain", func(t *testing.T) {
		onBench(t, options{mode: trade.ModeSandbox}, func(b *bench) {
			b.server.Inject("/basketorder", answered(200, `{"status":"success","mode":"analyze","results":[
				{"symbol":"`+contract.Symbol+`","status":"success","orderid":"501"},
				{"symbol":"ABC","status":"error","message":"Insufficient funds"},
				{"symbol":"`+put.Symbol+`","status":"success","orderid":"503"}]}`, false))
			r := b.expect(b.send(basket), Partly, time.Second)
			if !same(states(r), []ReportState{Accepted, Accepted, NotSent}) || r.Legs[2].Outcome != trade.OutcomeNotSent {
				t.Errorf("got %+v", r)
			}
		})
	})
	t.Run("equal pieces are counted", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			other := trade.New(trade.Config{BaseURL: b.server.BaseURL(), APIKey: fakeoa.Key, Strategy: "other", Dial: b.server.Dial})
			id := b.ready(PlaceSplit{buying(atMarket, func(o *trade.NewOrder) { o.Quantity = d("195") }), d("65")})
			b.server.Inject("/splitorder", fakeoa.LostRequest())
			if err := b.tickets.Confirm(id); err != nil {
				t.Fatal(err)
			}
			b.wait(time.Second)
			for range 2 { // two of the three are there
				order := buying(atMarket, on(contract, market.ProductNRML, "65"))
				order.Mode = trade.ModeLive
				other.Place(b.Context(), order)
			}
			r := b.expect(id, Unknown, LookFor+time.Second)
			if !same(states(r), []ReportState{Found, Found, Unknown}) || len(r.Found) != 2 {
				t.Errorf("got %+v", r)
			}
		})
	})
}

// A basket and a split go out with the numbers that were reviewed.
func TestMultiLegOptionsNameExactContracts(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.send(PlaceBasket{[]trade.NewOrder{buying(), buying(on(put, market.ProductNRML, "65"), selling, func(o *trade.NewOrder) { o.Price = d("80.5") })}})
		b.wait(time.Second)
		orders := b.server.Requests("/basketorder")[0].Body["orders"].([]any)
		first, second := orders[0].(map[string]any), orders[1].(map[string]any)
		if first["symbol"] != contract.Symbol || second["symbol"] != put.Symbol || second["action"] != "SELL" || second["price"] != jsonNumber("80.5") {
			t.Errorf("sent %v", orders)
		}
	})
}

func TestApprovalIsRemembered(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.server.SetSemiAuto(true)
		held := b.own(contract, market.ProductNRML, trade.Buy, "130")
		r := b.expect(b.send(Close{held}), Queued, time.Second)
		if !strings.Contains(r.Text, "LIVE included.") || !strings.Contains(r.Text, "The position is still open.") {
			t.Errorf("got %q", r.Text)
		}
		if b.tickets.Snapshot().Waiting() {
			t.Error("a queued order is not one to wait for")
		}
		for _, request := range []Request{market130(), PlaceGTT{standing()}, Close{held}} {
			b.ready(request)
			found := false
			for _, w := range b.review().Warnings {
				found = found || w.Kind == WarnApproval && w.Level == LevelMustAccept && strings.Contains(w.Text, "LIVE included.")
			}
			if !found {
				t.Errorf("%T: warnings %v", request, b.kinds())
			}
		}
		b.server.SetSemiAuto(false)
		b.expect(b.send(Place{buying(on(stock, market.ProductMIS, "1"), atMarket)}), Accepted, time.Second)
		b.ready(Place{buying(on(stock, market.ProductMIS, "2"), atMarket)})
		for _, kind := range b.kinds() {
			if kind == WarnApproval {
				t.Error("the warning stays although an order was placed at once")
			}
		}
	})
}

// A strategy that was started here must be the one that is stopped.
func TestStopStrategy(t *testing.T) {
	running := func(b *bench) (trade.Strategy, trade.StrategyRun) {
		b.send(StartStrategy{b.desk.Snapshot().Strategies.Rows[0], trade.RunLive})
		b.wait(time.Second)
		strategy := b.desk.Snapshot().Strategies.Rows[0]
		return strategy, trade.StrategyRun{ID: strategy.RunID, StrategyID: strategy.ID, Mode: trade.RunLive}
	}
	t.Run("another run began during the review", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			strategy, run := running(b)
			b.tickets.Review(StopStrategy{strategy, run})
			b.wait(time.Second)
			b.desk.show(func(s *desk.Snapshot) { s.Strategies = desk.Strategies{} }) // only the ticket itself reads the list
			other := trade.New(trade.Config{BaseURL: b.server.BaseURL(), APIKey: fakeoa.Key, Strategy: "other", Dial: b.server.Dial})
			other.StopStrategy(b.Context(), 1)
			other.StartStrategy(b.Context(), 1, trade.RunSandbox)
			b.wait(LookEvery + 100*time.Millisecond)
			if r := b.review(); r.State != Blocked {
				t.Errorf("got %+v", r)
			}
		})
	})
	t.Run("the list cannot be read any more", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			strategy, run := running(b)
			id := b.ready(StopStrategy{strategy, run})
			b.server.Refuse("/strategy/list", 500, "no")
			b.wait(4 * time.Second)
			if err := b.tickets.Confirm(id); err == nil {
				t.Error("a run was stopped that may be another one")
			}
			b.requests("/strategy/stop", 0)
		})
	})
	t.Run("the answer names another run", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			strategy, run := running(b)
			b.server.Inject("/strategy/stop", answered(200, `{"status":"success","run_id":99,"stop_pending":false,"exits":[]}`, false))
			r := b.expect(b.send(StopStrategy{strategy, run}), Unknown, time.Second)
			if !strings.Contains(r.Text, "Another run was stopped") {
				t.Errorf("got %q", r.Text)
			}
		})
	})
	t.Run("exits are still open", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			strategy, run := running(b)
			b.server.Inject("/strategy/stop", answered(200, `{"status":"success","run_id":1,"stop_pending":true,"exits":[{"leg_id":2,"ok":false,"symbol":"X","error":"no price"}]}`, false))
			r := b.expect(b.send(StopStrategy{strategy, run}), Accepted, time.Second)
			if !strings.Contains(r.Text, "still open") || !strings.Contains(r.Text, "leg 2 X: no price") {
				t.Errorf("got %q", r.Text)
			}
		})
	})
}

// Somebody else changes the mode while an order is on its way, and the answer does not
// say what became of it. It can be a real order of the other account, which the book of
// this one never shows, so the report says that and does not call it not placed.
func TestAnUnknownOrderMayBeInTheOtherMode(t *testing.T) {
	const realOrder, simulated = "It may be a real order in LIVE: ", "It may be an order in SANDBOX: "
	reply := map[string]fakeoa.Fault{
		"the reply is lost":     fakeoa.LostReply(),
		"the broker refused it": refusedBy("Margin exceeds limit", true),
	}
	for name, tt := range map[string]struct {
		from    trade.Mode
		request func(b *bench) Request
		path    string
		back    time.Duration // when the mode is as before, or 0 for never
		want    string
	}{
		"sandbox to live":          {trade.ModeSandbox, func(*bench) Request { return market130() }, "/placeorder", 0, realOrder},
		"sandbox to live and back": {trade.ModeSandbox, func(*bench) Request { return market130() }, "/placeorder", 3 * time.Second, realOrder},
		"live to sandbox and back": {trade.ModeLive, func(*bench) Request { return market130() }, "/placeorder", 3 * time.Second, simulated},
		"a basket, there and back": {trade.ModeSandbox, func(*bench) Request {
			return PlaceBasket{[]trade.NewOrder{buying(atMarket), buying(atMarket, selling, on(put, market.ProductNRML, "65"))}}
		}, "/basketorder", 3 * time.Second, "These may be real orders in LIVE: "},
		"a close, there and back": {trade.ModeSandbox, func(b *bench) Request {
			b.server.TradeElsewhere(trade.ModeLive, contract, market.ProductNRML, trade.Buy, "65")
			return Close{b.own(contract, market.ProductNRML, trade.Buy, "130")}
		}, "/placesmartorder", 3 * time.Second, realOrder},
	} {
		for fault, broken := range reply {
			t.Run(name+"/"+fault, func(t *testing.T) {
				onBench(t, options{mode: tt.from}, func(b *bench) {
					b.send(Place{buying(on(stock, market.ProductMIS, "1"), atMarket)}) // seen later, so a read is a real one
					b.wait(time.Second)
					id := b.ready(tt.request(b))
					b.server.Inject(tt.path, broken)
					b.server.SetMode(OtherMode(tt.from))
					if err := b.tickets.Confirm(id); err != nil {
						t.Fatal(err)
					}
					if tt.back != 0 {
						b.wait(tt.back)
						b.server.SetMode(tt.from)
					}
					r := b.expect(id, Unknown, LookFor+10*time.Second)
					if !strings.HasPrefix(r.Text, tt.want) || !strings.HasPrefix(r.Astray, tt.want) {
						t.Errorf("the report does not begin with the other mode: %s", r.Text)
					}
					for _, r := range b.tickets.Snapshot().Redacted().Reports {
						if r.ID == id && (r.Text != r.Astray || !strings.HasPrefix(r.Text, tt.want)) {
							t.Errorf("with the figures hidden it says %q", r.Text)
						}
					}
				})
			})
		}
	}
	t.Run("after the next start", func(t *testing.T) {
		onBench(t, options{mode: trade.ModeSandbox}, func(b *bench) {
			id := b.ready(market130())
			b.server.Inject("/placeorder", fakeoa.LostReply())
			b.server.SetMode(trade.ModeLive)
			if err := b.tickets.Confirm(id); err != nil {
				t.Fatal(err)
			}
			b.wait(3 * time.Second)
			b.server.SetMode(trade.ModeSandbox)
			b.wait(3 * time.Second)
			b.stop()
			b.open(options{journal: b.journal})
			b.wait(5 * time.Second)
			if r := b.tickets.Snapshot().Reports; len(r) != 1 || !strings.HasPrefix(r[0].Text, realOrder) {
				t.Errorf("got %+v", r)
			}
		})
	})
	t.Run("the mode stays", func(t *testing.T) {
		onBench(t, options{mode: trade.ModeSandbox}, func(b *bench) {
			b.server.Inject("/placeorder", fakeoa.LostRequest())
			id := b.send(market130())
			b.expect(id, Unknown, LookFor+10*time.Second)
			b.wait(time.Minute)
			b.server.SetMode(trade.ModeLive) // much later, so it has nothing to do with the order
			b.wait(10 * time.Second)
			if r := b.report(id); strings.Contains(r.Text, "LIVE") {
				t.Errorf("got %s", r.Text)
			}
		})
	})
}
