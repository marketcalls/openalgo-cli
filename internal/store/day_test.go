package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

func TestSavedDay(t *testing.T) {
	s := open(t, t.TempDir(), "a")
	at := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	want := &Day{
		Date: market.Date{Year: 2026, Month: 12, Day: 27}, Clock: "NFO",
		Rows: []DayRow{{
			Key: market.Key{Exchange: "NFO", Symbol: "NIFTY29DEC2624500CE", Product: market.ProductNRML},
			Net: decimal.NewFromInt(-65), Cash: decimal.New(65125, -1), Value: decimal.NewFromInt(1), Currency: "INR",
			Mark: decimal.New(1002, -1), MarkAt: at, Approximate: true,
		}},
		Limit: &LossLimit{Amount: decimal.NewFromInt(5000), Currency: "INR", LockedAt: at, Loss: decimal.NewFromInt(5010), Warned: true, Ends: true},
	}
	if err := s.Save(State{Mode: trade.ModeLive, Day: want}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load(trade.ModeLive)
	if err != nil {
		t.Fatal(err)
	}
	gotText, _ := json.Marshal(got.Day)
	wantText, _ := json.Marshal(want)
	if string(gotText) != string(wantText) {
		t.Errorf("got  %s\nwant %s", gotText, wantText)
	}
	if other, err := s.Load(trade.ModeSandbox); err != nil || other.Day != nil {
		t.Errorf("the other mode has the day %+v, %v", other.Day, err)
	}
}

// A limit that limits nothing must not pass for one, so the file counts as damaged.
func TestSavedLimitThatIsNone(t *testing.T) {
	for _, limit := range []string{
		`{"amount":"0","currency":"INR"}`, `{"amount":"-5","currency":"INR"}`, `{"amount":"5000"}`, `{"currency":"INR"}`,
	} {
		dir := t.TempDir()
		s := open(t, dir, "a")
		text := `{"version":1,"mode":"live","orders":null,"positions":null,"day":{"date":"2026-12-27","clock":"NFO","limit":` + limit + `}}`
		if err := os.WriteFile(filepath.Join(dir, "a-live.json"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Load(trade.ModeLive); !errors.As(err, new(*DamagedError)) || !strings.Contains(err.Error(), "the loss limit") {
			t.Errorf("%s: %v", limit, err)
		}
	}
}
