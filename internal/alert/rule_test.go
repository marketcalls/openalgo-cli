package alert

import (
	"errors"
	"strings"
	"testing"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

var (
	dec   = decimal.RequireFromString
	stock = market.Ref{Exchange: "NSE", Symbol: "ABC"}
	coin  = market.Ref{Exchange: "CRYPTO", Symbol: "BTCUSDFUT"}
)

func back(t *testing.T, text string) market.Offset {
	t.Helper()
	offset, err := market.ParseOffset(text)
	if err != nil {
		t.Fatal(err)
	}
	return offset
}

func TestCheck(t *testing.T) {
	good := Draft{Ref: stock, Direction: Rises, Level: dec("100")}
	percent := Draft{Ref: stock, Direction: Moves, Percent: dec("2"), Base: dec("50")}
	for _, test := range []struct {
		name  string
		draft Draft
		edit  func(*Draft)
		want  error
		level string
	}{
		{"a level", good, func(*Draft) {}, nil, "100"},
		{"no symbol", good, func(d *Draft) { d.Symbol = "" }, ErrNoContract, ""},
		{"no exchange", good, func(d *Draft) { d.Exchange = "" }, ErrNoContract, ""},
		{"no direction", good, func(d *Draft) { d.Direction = "" }, ErrNoDirection, ""},
		{"another direction", good, func(d *Draft) { d.Direction = "sideways" }, ErrNoDirection, ""},
		{"no level", good, func(d *Draft) { d.Level = decimal.Zero }, ErrNoLevel, ""},
		{"a level below zero", good, func(d *Draft) { d.Level = dec("-1") }, ErrNoLevel, ""},
		{"moves without percent", good, func(d *Draft) { d.Direction = Moves }, ErrPercent, ""},
		{"moves", percent, func(*Draft) {}, nil, "0"},
		{"rises by percent", percent, func(d *Draft) { d.Direction = Rises }, nil, "51"},
		{"falls by percent", percent, func(d *Draft) { d.Direction = Falls }, nil, "49"},
		{"a small percent", percent, func(d *Draft) { d.Direction, d.Percent = Rises, dec("0.05") }, nil, "50.025"},
		{"crosses by percent", percent, func(d *Draft) { d.Direction = Crosses }, ErrNoLevel, ""},
		{"by everything", percent, func(d *Draft) { d.Percent = dec("100") }, ErrPercent, ""},
		{"by less than nothing", percent, func(d *Draft) { d.Percent = dec("-3") }, ErrPercent, ""},
		{"percent of nothing", percent, func(d *Draft) { d.Base = decimal.Zero }, ErrNoBase, ""},
		{"repeats", good, func(d *Draft) { d.Again = back(t, "0.5%") }, nil, "100"},
		{"repeats after all of the price", good, func(d *Draft) { d.Again = back(t, "100") }, ErrAgain, ""},
		{"repeats after more than the move", percent, func(d *Draft) { d.Again = back(t, "1.01") }, ErrAgain, ""},
		{"repeats after the whole move", percent, func(d *Draft) { d.Again = back(t, "1") }, nil, "0"},
		{"a long note", good, func(d *Draft) { d.Note = strings.Repeat("é", MaxNote) }, nil, "100"},
		{"too long a note", good, func(d *Draft) { d.Note = strings.Repeat("é", MaxNote+1) }, ErrNote, ""},
		{"a channel", good, func(d *Draft) { d.Channels = trade.Channels() }, nil, "100"},
		{"no such channel", good, func(d *Draft) { d.Channels = []trade.Channel{"pigeon"} }, ErrChannel, ""},
	} {
		draft := test.draft
		test.edit(&draft)
		a, err := draft.alert()
		if !errors.Is(err, test.want) {
			t.Errorf("%s: %v, want %v", test.name, err, test.want)
		} else if err == nil && !a.Level.Equal(dec(test.level)) {
			t.Errorf("%s: the level is %s, want %s", test.name, a.Level, test.level)
		}
	}
}

func TestNotesAreOneLine(t *testing.T) {
	a, err := Draft{Ref: stock, Direction: Rises, Level: dec("1"), Note: "  buy\nmore \x1b[31m "}.alert()
	if err != nil || a.Note != "buy more [31m" {
		t.Errorf("Note = %q, %v", a.Note, err)
	}
}

// Each step is a price; "!" after it means that the alert must ring there.
func TestTake(t *testing.T) {
	for _, test := range []struct {
		name  string
		draft Draft
		steps string
	}{
		{"rises", Draft{Direction: Rises, Level: dec("100")}, "99 99.99 100! 99 101"},
		{"rises over a gap", Draft{Direction: Rises, Level: dec("100")}, "90 110!"},
		{"rises, and is there at once", Draft{Direction: Rises, Level: dec("100")}, "100.5!"},
		{"falls", Draft{Direction: Falls, Level: dec("100")}, "101 100.01 100! 101 99"},
		{"crosses from below", Draft{Direction: Crosses, Level: dec("100")}, "99 99.5 100! 99 101"},
		{"crosses from above", Draft{Direction: Crosses, Level: dec("100")}, "101 102 99! 101"},
		{"crosses, and begins on the level", Draft{Direction: Crosses, Level: dec("100")}, "100 100 101 102 100!"},
		{"moves up", Draft{Direction: Moves, Percent: dec("2"), Base: dec("100")}, "100 101.99 98.01 102! 98"},
		{"moves down", Draft{Direction: Moves, Percent: dec("2"), Base: dec("100")}, "100 98!"},

		{"rises again", Draft{Direction: Rises, Level: dec("100"), Again: back(t, "1")}, "99 100! 99.01 100 99 99.99 100! 105 100 98.99 100!"},
		{"falls again", Draft{Direction: Falls, Level: dec("100"), Again: back(t, "1%")}, "101 100! 100.99 99 101 100!"},
		{"crosses again", Draft{Direction: Crosses, Level: dec("100"), Again: back(t, "1")}, "99.5 100! 99.5 100.5 101 100! 99.5 100.5 99 100!"},
		{"crosses again over gaps", Draft{Direction: Crosses, Level: dec("100"), Again: back(t, "1")}, "98 102! 98! 102! 100.2"},
		{"moves again", Draft{Direction: Moves, Percent: dec("2"), Base: dec("100"), Again: back(t, "0.5")}, "100 102! 101.6 102 101.5 102! 97! 98.4 98 98.5 98!"},
		{"tiny prices", Draft{Direction: Rises, Level: dec("0.00001234"), Again: back(t, "0.00000002")}, "0.00001233 0.00001234! 0.00001233 0.00001234 0.00001232 0.00001235!"},
	} {
		test.draft.Ref = stock
		a, err := test.draft.alert()
		if err != nil {
			t.Fatalf("%s: %v", test.name, err)
		}
		rings := 0
		for i, step := range strings.Fields(test.steps) {
			price, want := strings.CutSuffix(step, "!")
			got := a.take(dec(price))
			if got != want {
				t.Fatalf("%s: price %d, %s: rang %t, want %t; now %+v", test.name, i+1, price, got, want, a)
			}
			if got {
				rings++
				if !a.RangPrice.Equal(dec(price)) {
					t.Errorf("%s: rang at %s and says %s", test.name, price, a.RangPrice)
				}
			}
		}
		if a.Rings != rings {
			t.Errorf("%s: rang %d times and says %d", test.name, rings, a.Rings)
		}
	}
}

func TestCondition(t *testing.T) {
	up := Draft{Ref: stock, Direction: Rises, Level: dec("1550")}
	percent := Draft{Ref: stock, Direction: Moves, Percent: dec("2.5"), Base: dec("1480")}
	for _, test := range []struct {
		draft      Draft
		condition  string
		rangAt     string
		message    string
		messageFor market.Ref
	}{
		{up, "rises to 1,550.00", "1551.2", "NSE:ABC rose to 1,550.00.", stock},
		{Draft{Ref: stock, Direction: Falls, Level: dec("123456.05")}, "falls to 1,23,456.05", "1", "NSE:ABC fell to 1,23,456.05.", stock},
		{Draft{Ref: coin, Direction: Crosses, Level: dec("123456.5")}, "crosses 123,456.50", "1", "CRYPTO:BTCUSDFUT crossed 123,456.50.", coin},
		{percent, "moves 2.5% from 1,480.00, to 1,443.00 or 1,517.00", "1517", "NSE:ABC rose 2.5% from 1,480.00, to 1,517.00.", stock},
		{percent, "moves 2.5% from 1,480.00, to 1,443.00 or 1,517.00", "1440", "NSE:ABC fell 2.5% from 1,480.00, to 1,443.00.", stock},
		{
			Draft{Ref: stock, Direction: Falls, Percent: dec("2.5"), Base: dec("1480")},
			"falls 2.5% from 1,480.00, to 1,443.00", "1",
			"NSE:ABC fell 2.5% from 1,480.00, to 1,443.00.", stock,
		},
		// What the percentage makes of the base has more decimals than any price.
		{
			Draft{Ref: stock, Direction: Moves, Percent: dec("0.01"), Base: dec("1499.70")},
			"moves 0.01% from 1,499.70, to 1,499.55 or 1,499.85", "1499.45",
			"NSE:ABC fell 0.01% from 1,499.70, to 1,499.55.", stock,
		},
		{
			Draft{Ref: coin, Direction: Rises, Percent: dec("2.5"), Base: dec("0.00001234")},
			"rises 2.5% from 0.00001234, to 0.00001265", "0.0000127",
			"CRYPTO:BTCUSDFUT rose 2.5% from 0.00001234, to 0.00001265.", coin,
		},
	} {
		a, err := test.draft.alert()
		if err != nil {
			t.Fatal(err)
		}
		if got := a.Condition(); got != test.condition {
			t.Errorf("Condition = %q, want %q", got, test.condition)
		}
		a.RangPrice = dec(test.rangAt)
		if got := a.Event(); got != test.message {
			t.Errorf("Event = %q, want %q", got, test.message)
		}
	}
}
