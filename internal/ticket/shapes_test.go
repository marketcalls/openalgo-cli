package ticket

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// shapes are the ways in which real brokers list a standing order.
var shapes = map[string]fakeoa.Shapes{
	"plain":            {},
	"target first":     {TargetFirst: true},
	"market as limit":  {MarketAsLimit: true},
	"trigger as limit": {TriggerAsLimit: true, NoStandingPrice: true},
	"pair as two":      {PairAsTwo: true},
}

// two is a standing order with two triggers, to sell one lot of the call.
func two(o *trade.NewGTT) {
	o.Kind = trade.GTTPair
	o.Below, o.Above = trade.GTTTrigger{Trigger: d("90"), Limit: d("89.5")}, trade.GTTTrigger{Trigger: d("110"), Limit: d("109.5")}
}

func brokenAfter(text string) fakeoa.Fault { return fakeoa.HTTPError(text) }

func brokenBefore(text string) fakeoa.Fault {
	fault := fakeoa.HTTPError(text)
	fault.Ignore = true
	return fault
}

// The list shows a standing order in the words of the broker. One that is there must
// be found in all of them, and never be called "most probably not placed".
func TestStandingOrdersAreFoundInEveryShape(t *testing.T) {
	const lost = "HTTP error: The read operation timed out"
	orders := map[string]trade.NewGTT{
		"at a limit": standing(), "at the market": standing(func(o *trade.NewGTT) { o.PriceType, o.Below.Limit = trade.PriceMarket, decimal.Zero }), "a pair": standing(two),
	}
	for shape, look := range shapes {
		for name, order := range orders {
			for fault, tt := range map[string]struct {
				fault fakeoa.Fault
				want  ReportState
			}{
				"the connection broke, but it is there":     {brokenAfter(lost), Found},
				"the connection broke, and it is not there": {brokenBefore(lost), Unknown},
				"a reason, but it is there":                 {refusedBy("Margin exceeds limit", true), Found},
				"a reason, and it is not there":             {refusedBy("Margin exceeds limit", false), NotFound},
			} {
				t.Run(shape+"/"+name+"/"+fault, func(t *testing.T) {
					t.Parallel()
					onBench(t, options{}, func(b *bench) {
						b.server.Behave(func(o *fakeoa.Behavior) { o.Shapes = look })
						b.send(PlaceGTT{standing(func(o *trade.NewGTT) { o.Ref, o.Below = put, trade.GTTTrigger{Trigger: d("70"), Limit: d("69")} })})
						b.wait(time.Second)
						b.server.Inject("/placegttorder", tt.fault)
						id := b.send(PlaceGTT{order})
						r := b.expect(id, tt.want, LookFor+5*time.Second)
						if want := 1 + boolInt(shape == "pair as two" && name == "a pair"); tt.want == Found && len(r.Found) != want {
							t.Errorf("found %v, want %d", r.Found, want)
						}
						if tt.want != Found && tt.want != Unknown {
							return
						}
						b.ready(PlaceGTT{order})
						if kinds := b.kinds(); !slices.Contains(kinds, WarnUnknownBefore) {
							t.Errorf("sending it again gives the warnings %v", kinds)
						}
					})
				})
			}
		}
	}
}

// A row that is new and for the same contract and side, but does not look like the
// order, leaves the outcome open.
func TestANewStandingRowIsNotProofOfNothing(t *testing.T) {
	for name, tt := range map[string]struct {
		side trade.Side
		want ReportState
	}{"the same side": {trade.Sell, Unknown}, "the other side": {trade.Buy, NotFound}} {
		t.Run(name, func(t *testing.T) {
			onBench(t, options{}, func(b *bench) {
				b.send(PlaceGTT{standing(func(o *trade.NewGTT) { o.Ref, o.Below = put, trade.GTTTrigger{Trigger: d("70"), Limit: d("69")} })})
				b.wait(time.Second)
				b.server.Inject("/placegttorder", refusedBy("Margin exceeds limit", false))
				id := b.send(PlaceGTT{standing()})
				other := standing(func(o *trade.NewGTT) { o.Side, o.Below.Trigger, o.Below.Limit = tt.side, d("88.8"), d("88.5") })
				other.Mode = trade.ModeLive
				b.elsewhere().PlaceGTT(b.Context(), other)
				b.expect(id, tt.want, LookFor+5*time.Second)
			})
		})
	}
}

// elsewhere is another program that trades the same account.
func (b *bench) elsewhere() *trade.Client {
	return trade.New(trade.Config{BaseURL: b.server.BaseURL(), APIKey: fakeoa.Key, Strategy: "other", Dial: b.server.Dial})
}

// What the list can say about a change depends on what the broker shows of it.
func TestStandingChangesInEveryShape(t *testing.T) {
	trigger := func(o *trade.NewGTT) { o.Below.Trigger = d("91") }
	limit := func(o *trade.NewGTT) { o.Below.Limit = d("89") }
	for name, tt := range map[string]struct {
		shape  fakeoa.Shapes
		change func(*trade.NewGTT)
		fault  fakeoa.Fault
		want   ReportState
	}{
		"a trigger, done":                             {fakeoa.Shapes{}, trigger, refusedBy("no", true), Accepted},
		"a trigger, not done":                         {fakeoa.Shapes{}, trigger, refusedBy("no", false), NotFound},
		"a trigger, not done, the trigger as limit":   {fakeoa.Shapes{TriggerAsLimit: true}, trigger, refusedBy("no", false), NotFound},
		"a trigger, done, the trigger as limit":       {fakeoa.Shapes{TriggerAsLimit: true}, trigger, refusedBy("no", true), Accepted},
		"a trigger, done, the connection broke":       {fakeoa.Shapes{TriggerAsLimit: true}, trigger, brokenAfter("HTTP error: x"), Accepted},
		"a trigger, not done, the connection broke":   {fakeoa.Shapes{}, trigger, brokenBefore("HTTP error: x"), Unknown},
		"only the limit, done":                        {fakeoa.Shapes{}, limit, refusedBy("no", true), Accepted},
		"only the limit, not shown by the broker":     {fakeoa.Shapes{TriggerAsLimit: true}, limit, refusedBy("no", true), Unknown},
		"only the limit, not done, and nothing shown": {fakeoa.Shapes{TriggerAsLimit: true}, limit, refusedBy("no", false), Unknown},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			onBench(t, options{}, func(b *bench) {
				b.server.Behave(func(o *fakeoa.Behavior) { o.Shapes = tt.shape })
				b.send(PlaceGTT{standing()})
				b.wait(time.Second)
				b.server.Inject("/modifygttorder", tt.fault)
				id := b.send(ModifyGTT{b.desk.Snapshot().GTTs.Rows[0], standing(tt.change)})
				b.expect(id, tt.want, LookFor+5*time.Second)
			})
		})
	}
}

// The books of the server round prices to two decimal places, and some contracts have
// finer steps.
func TestAChangeInFineSteps(t *testing.T) {
	fine := func(b *bench) {
		b.desk.show(func(s *desk.Snapshot) {
			in := map[market.Ref]market.Instrument{}
			for ref, one := range s.Instruments {
				in[ref] = one
			}
			in[contract] = instrument(contract, "CE", "65", "0.0025", "1800")
			s.Instruments = in
		})
	}
	for name, tt := range map[string]struct {
		price string // it was 82.0075, which the book shows as 82.01
		fault fakeoa.Fault
		want  ReportState
		text  string
	}{
		"it shows the change, done":              {"82.1225", refusedBy("no", true), Accepted, "shows the new values"},
		"it shows the change, not done":          {"82.1225", refusedBy("no", false), NotFound, ""},
		"it cannot show the change, done":        {"82.0125", refusedBy("no", true), Unknown, "two decimal places"},
		"it cannot show the change, not done":    {"82.0125", refusedBy("no", false), Unknown, "two decimal places"},
		"it cannot show the change, lost at all": {"82.0125", fakeoa.LostRequest(), Unknown, "two decimal places"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			onBench(t, options{}, func(b *bench) {
				fine(b)
				b.server.Plan(fakeoa.NeverFilled())
				b.send(Place{buying(func(o *trade.NewOrder) { o.Price = d("82.0075") })})
				b.wait(time.Second)
				row := b.desk.Snapshot().Orders.Rows[0]
				if !row.Price.Equal(d("82.01")) {
					t.Fatalf("the book shows %s", row.Price)
				}
				b.server.Inject("/modifyorder", tt.fault)
				id := b.send(change(row, func(o *trade.NewOrder) { o.Price = d(tt.price) }))
				r := b.expect(id, tt.want, LookFor+5*time.Second)
				if !strings.Contains(r.Text, tt.text) {
					t.Errorf("got %q", r.Text)
				}
			})
		})
	}
}

// The hidden part of an order is in no book, so no book can prove that it changed.
func TestAChangeOfTheHiddenPartOnly(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.server.Plan(fakeoa.NeverFilled())
		b.send(Place{buying()})
		b.wait(time.Second)
		b.server.Inject("/modifyorder", refusedBy("no", false))
		id := b.send(change(b.desk.Snapshot().Orders.Rows[0], func(o *trade.NewOrder) { o.Disclosed = d("65") }))
		b.expect(id, Unknown, LookFor+5*time.Second)
	})
}

// A book that the broker did not send says nothing about an order.
func TestABlankOrderBookProvesNothing(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.server.Behave(func(o *fakeoa.Behavior) { o.Shapes.BlankOrders = true })
		b.wait(2 * time.Second)
		b.server.Inject("/placeorder", refusedBy("Margin exceeds limit", false))
		id := b.send(market130())
		b.wait(30 * time.Second)
		if r := b.report(id); r.State != Looking {
			t.Errorf("got %+v", r)
		}
	})
}
