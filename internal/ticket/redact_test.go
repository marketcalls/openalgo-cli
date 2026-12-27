package ticket

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

const secret = "987654321"

var (
	private     = decimal.RequireFromString(secret)
	privateNull = decimal.NewNullDecimal(private)
	contract    = market.Ref{Exchange: "NFO", Symbol: "NIFTY29DEC2624500CE"}
)

// requests has one of every kind, with a secret in everything that is about the
// account and not about what is being sent.
func requests() []Request {
	order := trade.NewOrder{Ref: contract, Side: trade.Buy, Quantity: decimal.NewFromInt(130)}
	row := trade.OrderRow{Time: secret, Order: trade.Order{
		ID: secret, Ref: contract, Side: trade.Buy, StatusText: secret, Quantity: private, Filled: privateNull, AveragePrice: private, Reason: secret,
	}}
	standing := trade.GTT{ID: secret, Ref: contract, Legs: []trade.GTTLeg{{Quantity: private, OrderID: secret}}}
	strategy := trade.Strategy{ID: 7, Name: "one", LastPnL: privateNull}
	return []Request{
		Place{order},
		Modify{Was: row, Order: order},
		Cancel{row},
		CancelAll{Orders: []trade.OrderRow{row}, More: 3},
		CloseAll{Positions: []SweepPosition{{Position: trade.Position{Ref: contract, Quantity: privateNull, AveragePrice: private, PnL: privateNull, Multiplier: private}, Orders: []trade.OrderRow{row}}}, More: 3},
		Close{trade.Position{Ref: contract, Quantity: privateNull, AveragePrice: private, PnL: privateNull, Multiplier: private}},
		PlaceBasket{[]trade.NewOrder{order}},
		PlaceSplit{order, decimal.NewFromInt(65)},
		PlaceGTT{trade.NewGTT{Ref: contract}},
		ModifyGTT{Was: standing, Order: trade.NewGTT{Ref: contract}},
		CancelGTT{standing},
		StartStrategy{strategy, trade.RunLive},
		StopStrategy{strategy, trade.StrategyRun{ID: 3, Realized: privateNull}},
	}
}

func TestRedactedHidesTheAccount(t *testing.T) {
	for _, request := range requests() {
		t.Run(reflect.TypeOf(request).Name(), func(t *testing.T) {
			full := &Snapshot{
				HeldBy:         &store.Holder{PID: 987654321},
				JournalProblem: secret,
				Review: &Review{
					ID: 1, Request: request, Mode: trade.ModeLive,
					Cost: Cost{Margin: trade.Margin{Required: decimal.NewNullDecimal(decimal.NewFromInt(500))}, Available: privateNull, MarginProblem: secret, ChargesProblem: secret},
					Warnings: []Warning{
						{Kind: WarnFunds, Text: secret, Private: true},
						{Kind: WarnClosed, Text: "closed"},
					},
				},
				Reports: []Report{{
					ID: 2, Request: request, Line: secret, State: Accepted, Text: secret, Found: []string{secret},
					Result: trade.OrderResult{Outcome: trade.OutcomeAccepted, OrderID: secret, PendingID: secret, Message: secret},
					Legs:   []trade.LegResult{{Ref: contract, Quantity: private, OrderID: secret, Message: secret}},
					Lines: []SweepLine{
						{Order: requests()[2].(Cancel).Order, End: SweepStillOpen, Reason: secret, Private: true},
						{Position: trade.Position{Ref: contract, Quantity: privateNull, AveragePrice: private, PnL: privateNull}, End: SweepKept},
					},
				}},
			}
			before := fmt.Sprintf("%+v", full.Review)
			got := full.Redacted()
			if text := fmt.Sprintf("%+v %+v %+v", *got, *got.Review, *got.HeldBy); strings.Contains(text, secret) {
				t.Errorf("something private is left: %s", text)
			}
			if fmt.Sprintf("%+v", full.Review) != before || full.Reports[0].Line != secret {
				t.Error("Redacted changed the snapshot it was called on")
			}
			if !got.Review.Cost.Margin.Required.Valid || got.Review.Warnings[1].Text != "closed" {
				t.Error("the review lost what the trader has to see")
			}
			if got.Reports[0].State != Accepted || got.Reports[0].Legs[0].Ref != contract {
				t.Error("the report lost its state")
			}
		})
	}
}

func TestRedactedKeepsTheNewOrder(t *testing.T) {
	for _, request := range requests() {
		switch request.(type) {
		case Place, PlaceBasket, PlaceSplit, PlaceGTT:
			if got := redactedRequest(request); !reflect.DeepEqual(got, request) {
				t.Errorf("%T changed: %+v", request, got)
			}
		}
	}
	modify := requests()[1].(Modify)
	if got := redactedRequest(modify).(Modify); !reflect.DeepEqual(got.Order, modify.Order) {
		t.Errorf("the changed order is not shown in full: %+v", got.Order)
	}
}

func TestRedactedReportFromTheJournal(t *testing.T) {
	got := (&Snapshot{Reports: []Report{{Line: secret, State: Looking}}}).Redacted()
	if got.Reports[0].Line != "an order" || got.Review != nil || got.HeldBy != nil {
		t.Errorf("got %+v", got)
	}
}

// How many orders there were can be read in the panes too, and what became of them has to be
// told.
func TestRedactedReportOfACancelAll(t *testing.T) {
	rows := []trade.OrderRow{resting(), partly(), ended()}
	r := Report{
		ID: 5, Request: CancelAll{Orders: rows}, Line: "cancel all 3 open orders", Mode: trade.ModeLive, State: Partly, Text: secret,
		Lines: []SweepLine{
			{Order: rows[0], End: SweepNotSent, Reason: secret, Private: true},
			{Order: rows[1], End: SweepNotSent, Reason: "stopped by you"},
			{Order: rows[2], End: SweepCancelled, Reason: "65 of 130 was filled before", Private: true},
		},
	}
	got := (&Snapshot{Reports: []Report{r}}).Redacted().Reports[0]
	if got.Line != r.Line || got.Text != "2 not sent. 1 cancelled. 1 of them was filled in part before." || got.State != Partly {
		t.Errorf("got %+v", got)
	}
	if len(got.Lines) != 3 || got.Lines[0].Reason != desk.Hidden || got.Lines[1].Reason != "stopped by you" || got.Lines[2].Reason != "a part was filled before" ||
		got.Lines[0].Order.Ref != contract || got.Lines[0].Order.ID != "" || !got.Lines[1].Order.Quantity.IsZero() || got.Lines[1].Order.Filled.Valid {
		t.Errorf("the lines are %+v", got.Lines)
	}
	if r.Lines[0].Reason != secret {
		t.Error("Redacted changed the report it was called on")
	}
}

func TestRedactedReportOfACloseAll(t *testing.T) {
	position := func(ref market.Ref) trade.Position {
		return trade.Position{Ref: ref, Product: market.ProductNRML, Quantity: privateNull, AveragePrice: private, LastPrice: private}
	}
	r := Report{
		ID: 5, Request: CloseAll{Positions: []SweepPosition{{Position: position(contract)}, {Position: position(put)}}, More: 1}, Line: secret, Mode: trade.ModeLive, State: Partly, Text: secret,
		Lines: []SweepLine{
			{Position: position(contract), End: SweepBare, Stop: true, Reason: secret, Private: true},
			{Position: position(put), End: SweepClosed},
		},
	}
	got := (&Snapshot{Reports: []Report{r}}).Redacted().Reports[0]
	if got.Line != "close 2 of 3 positions" || got.Text != "1 IS OPEN WITHOUT ITS STOP: NIFTY29DEC2624500CE. 1 closed." || got.State != Partly {
		t.Errorf("got %+v", got)
	}
	want := SweepLine{Position: trade.Position{Ref: contract, Product: market.ProductNRML}, End: SweepBare, Stop: true, Reason: desk.Hidden, Private: true}
	if len(got.Lines) != 2 || !reflect.DeepEqual(got.Lines[0], want) {
		t.Errorf("the lines are %+v", got.Lines)
	}
	if !r.Lines[0].Position.Quantity.Valid || r.Lines[0].Reason != secret {
		t.Error("Redacted changed the report it was called on")
	}
}

// The review says which ones stay, but not what tells their size or side.
func TestRedactedReviewOfACloseAll(t *testing.T) {
	positions := []SweepPosition{{Stays: staysLarge}, {Stays: staysSold}, {Stays: "the market is closed"}}
	got := (&Snapshot{Review: &Review{Request: CloseAll{Positions: positions}}}).Redacted().Review.Request.(CloseAll).Positions
	for i, want := range []string{"it cannot be closed together with others", "it cannot be closed together with others", "the market is closed"} {
		if got[i].Stays != want {
			t.Errorf("position %d stays because %q", i+1, got[i].Stays)
		}
	}
	if positions[0].Stays != staysLarge {
		t.Error("Redacted changed the review it was called on")
	}
}

// Without the request nobody could tell the mode of a run any more.
func TestRedactedReportOfARun(t *testing.T) {
	got := (&Snapshot{Reports: []Report{{Line: secret, Mode: trade.ModeLive, Request: StopStrategy{Run: trade.StrategyRun{Mode: trade.RunSandbox}}}}}).Redacted()
	if r := got.Reports[0]; r.Line != "a strategy" || r.Mode != trade.ModeSandbox {
		t.Errorf("got %+v", r)
	}
}

func TestContracts(t *testing.T) {
	for _, request := range requests() {
		want := 1
		switch request.(type) {
		case StartStrategy, StopStrategy:
			want = 0
		}
		if got := Contracts(request); len(got) != want || want == 1 && got[0] != contract {
			t.Errorf("%T: %v", request, got)
		}
	}
}

func TestWaiting(t *testing.T) {
	for state, waiting := range map[ReportState]bool{
		Sending: true, Looking: true, Accepted: false, Queued: false, NotSent: false, WrongMode: false,
		Found: false, NotFound: false, Unknown: false, NothingToClose: false, Refused: false,
	} {
		s := Snapshot{Reports: []Report{{State: Accepted}, {State: state}}}
		if s.Waiting() != waiting {
			t.Errorf("state %d: Waiting is %t", state, s.Waiting())
		}
	}
}
