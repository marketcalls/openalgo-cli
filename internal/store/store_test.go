package store

import (
	"encoding/json"
	"errors"
	"io/fs"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// What is saved must come back exactly: a stop that loses a digit or its side
// on the way through the file is a wrong stop.
func TestStateSurvivesJSON(t *testing.T) {
	dec := decimal.RequireFromString
	offset := func(text string) market.Offset {
		o, err := market.ParseOffset(text)
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	ref := market.Ref{Exchange: "NFO", Symbol: "NIFTY29DEC2624500CE"}
	at := time.Date(2026, 12, 24, 9, 30, 0, 123456789, time.UTC)
	in := State{
		Version: Version, Mode: trade.ModeLive, SavedAt: at,
		Orders: []Order{
			{ID: "a", Ref: ref, Product: market.ProductNRML, Side: trade.Buy, Quantity: dec("130"), Purpose: PurposeEntry, SentAt: at, Held: decimal.NewNullDecimal(dec("0")), SeenIDs: []string{"7"}},
			{ID: "b", Ref: ref, Product: market.ProductNRML, Side: trade.Sell, Purpose: PurposeStop, SentAt: at, OrderID: "8"},
			{ID: "c", Ref: ref, Product: market.ProductNRML, Side: trade.Sell, Purpose: PurposeClose, SentAt: at, Queued: true},
		},
		Positions: []Position{{
			Ref: ref, Product: market.ProductNRML, Here: dec("-0.00001"), Entry: dec("0.0042"), EntryApproximate: true,
			Unclaimed: true,
			Stop: &Stop{
				Protection: market.Protection{Stop: offset("5%"), Trail: offset("0.5")},
				StopPrice:  dec("0.00441"), TrailPoints: dec("0.5"), Best: dec("0.004"), Provisional: true,
				Broker: &BrokerStop{OrderID: "9", Quantity: dec("1"), Trigger: dec("0.00441"), PlacedAt: at},
			},
		}},
	}
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out State
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	again, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(data) {
		t.Errorf("saved\n%s\nread back as\n%s", data, again)
	}
	if out.Orders[1].Held.Valid || !out.Orders[0].Held.Valid {
		t.Error("a position that was not known must not come back as zero")
	}
	if out.Positions[0].Stop.Protection.Target.IsSet() {
		t.Error("a target that was not set must not appear")
	}
	if !reflect.DeepEqual(out.Orders[0].SeenIDs, in.Orders[0].SeenIDs) || !out.SavedAt.Equal(in.SavedAt) {
		t.Errorf("read back %+v", out)
	}
	if strings.Contains(string(data), `"Ref"`) {
		t.Errorf("exchange and symbol must be plain fields: %s", data)
	}
}

func TestSettingsSurviveJSON(t *testing.T) {
	in := Settings{
		Last: Choice{Ref: market.Ref{Exchange: "NFO", Symbol: "NIFTY"}, Options: true, Expiry: market.Date{Year: 2026, Month: time.December, Day: 29}},
		Lots: 2, Interval: "5m",
	}
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out Settings
	if err := json.Unmarshal(data, &out); err != nil || !reflect.DeepEqual(out, in) {
		t.Errorf("read back %+v, %v", out, err)
	}
}

func TestDamagedError(t *testing.T) {
	err := error(&DamagedError{Path: "scalp/x.json", Err: fs.ErrInvalid})
	if !errors.Is(err, fs.ErrInvalid) || !strings.Contains(err.Error(), "scalp/x.json") {
		t.Errorf("err = %v", err)
	}
}
