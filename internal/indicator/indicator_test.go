package indicator

import (
	"math"
	"testing"
)

func TestSpec(t *testing.T) {
	for _, test := range []struct {
		spec Spec
		name string
		ok   bool
	}{
		{Default(SMA), "SMA 20", true},
		{Default(EMA), "EMA 9", true},
		{Default(Bollinger), "BB 20,2", true},
		{Default(RSI), "RSI 14", true},
		{Default(MACD), "MACD 12,26,9", true},
		{Spec{Kind: Bollinger, Length: 20, Width: 2.5}, "BB 20,2.5", true},
		{Spec{Kind: SMA}, "SMA 0", false},
		{Spec{Kind: SMA, Length: MaxLength + 1}, "SMA 201", false},
		{Spec{Kind: Bollinger, Length: 20}, "BB 20,0", false},
		{Spec{Kind: Bollinger, Length: 20, Width: math.NaN()}, "BB 20,NaN", false},
		{Spec{Kind: MACD, Length: 26, Slow: 26, Signal: 9}, "MACD 26,26,9", false},
		{Spec{Kind: MACD, Length: 12, Slow: 26}, "MACD 12,26,0", false},
		{Spec{Kind: "other", Length: 5}, "OTHER 5", false},
	} {
		if got := test.spec.String(); got != test.name {
			t.Errorf("%+v is called %q, want %q", test.spec, got, test.name)
		}
		if err := test.spec.Validate(); (err == nil) != test.ok {
			t.Errorf("%s: %v", test.name, err)
		}
	}
	for _, kind := range Kinds() {
		if Default(kind).Kind != kind {
			t.Errorf("the default of %s is another indicator", kind)
		}
	}
}

func TestKnown(t *testing.T) {
	for value, want := range map[float64]bool{0: true, -3.5: true, math.Inf(1): false, math.Inf(-1): false} {
		if Known(value) != want {
			t.Errorf("Known(%v) is %t", value, !want)
		}
	}
	if Known(math.NaN()) {
		t.Error("NaN is known")
	}
}
