package market

import (
	"errors"
	"math"
	"testing"

	"github.com/shopspring/decimal"
)

func contract(lot, freeze string) Instrument {
	return NewInstrument(Row{
		Symbol: "NIFTY29DEC2624500CE", Exchange: "NFO", Type: "CE",
		LotSize: dec(lot), FreezeQty: dec(freeze), TickSize: dec("0.05"),
	})
}

func TestQuantity(t *testing.T) {
	got, err := contract("65", "0").Quantity(2)
	if err != nil {
		t.Fatal(err)
	}
	wantDec(t, "quantity", got, "130")

	coin := NewInstrument(Row{Symbol: "BTCINR", Exchange: "CRYPTO", Type: "SPOT", LotSize: dec("0.001")})
	got, err = coin.Quantity(3)
	if err != nil {
		t.Fatal(err)
	}
	wantDec(t, "fractional quantity", got, "0.003")

	if _, err := contract("0", "0").Quantity(1); !errors.Is(err, ErrNoLotSize) {
		t.Errorf("unknown lot size: %v", err)
	}
	for _, lots := range []int{0, -1} {
		if _, err := contract("65", "0").Quantity(lots); !errors.Is(err, ErrNotWholeLots) {
			t.Errorf("%d lots: %v", lots, err)
		}
	}
}

func TestLotsWholeLotsAndHalf(t *testing.T) {
	tests := []struct {
		lot, quantity string
		lots          int
		whole         bool
		rounded, half string
	}{
		{"65", "130", 2, true, "130", "65"},
		{"65", "-130", 2, true, "-130", "65"},
		{"65", "195", 3, true, "195", "65"},
		{"65", "65", 1, true, "65", "0"},
		{"65", "100", 1, false, "65", "0"},
		{"65", "0", 0, true, "0", "0"},
		{"0.001", "0.0035", 3, false, "0.003", "0.001"},
		{"0", "130", 0, false, "0", "0"},
		// 2^64+1 lots, which no int can hold: that must not look like one lot.
		{"65", "1199038364791120855105", math.MaxInt, true, "1199038364791120855105", "599519182395560427520"},
	}
	for _, tt := range tests {
		in := contract(tt.lot, "0")
		lots, whole := in.Lots(dec(tt.quantity))
		if lots != tt.lots || whole != tt.whole {
			t.Errorf("Lots(%s) with lot %s = %d, %v", tt.quantity, tt.lot, lots, whole)
		}
		wantDec(t, "WholeLots("+tt.quantity+")", in.WholeLots(dec(tt.quantity)), tt.rounded)
		wantDec(t, "Half("+tt.quantity+")", in.Half(dec(tt.quantity)), tt.half)
	}
}

func TestPieces(t *testing.T) {
	tests := []struct {
		name                 string
		lot, quantity, limit string
		want                 []string
		rest                 string
	}{
		{"fits", "65", "130", "1755", []string{"130"}, "0"},
		{"splits on whole lots", "65", "300", "150", []string{"130", "130"}, "40"},
		{"exact", "65", "390", "130", []string{"130", "130", "130"}, "0"},
		{"short position", "65", "-260", "130", []string{"130", "130"}, "0"},
		{"limit below one lot", "65", "130", "64", nil, "130"},
		{"less than one lot", "65", "10", "130", nil, "10"},
		{"nothing", "65", "0", "130", nil, "0"},
		{"unknown lot size", "0", "130", "130", nil, "130"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pieces, rest := contract(tt.lot, "0").Pieces(dec(tt.quantity), dec(tt.limit))
			if len(pieces) != len(tt.want) {
				t.Fatalf("pieces = %v, want %v", pieces, tt.want)
			}
			for i := range pieces {
				wantDec(t, "piece", pieces[i], tt.want[i])
			}
			wantDec(t, "rest", rest, tt.rest)
		})
	}
}

func TestPositionAndPieceLimits(t *testing.T) {
	tests := []struct {
		name            string
		lot, freeze     string
		maxLots         int
		position, piece string
	}{
		{"max lots is lower", "65", "1755", 20, "1300", "1755"},
		{"freeze is lower", "65", "1000", 20, "975", "975"},
		{"freeze unknown", "65", "0", 20, "1300", "1300"},
		{"freeze below one lot is nonsense", "65", "10", 20, "1300", "1300"},
		{"no lots allowed", "65", "0", 0, "0", "0"},
		{"negative lots allow nothing", "65", "0", -1, "0", "0"},
		{"lot size unknown", "0", "1755", 20, "0", "0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := contract(tt.lot, tt.freeze)
			wantDec(t, "PositionLimit", in.PositionLimit(tt.maxLots), tt.position)
			wantDec(t, "PieceLimit", in.PieceLimit(tt.maxLots), tt.piece)
		})
	}
}

func TestCheckEntry(t *testing.T) {
	spot := NewInstrument(Row{Symbol: "BTCINR", Exchange: "CRYPTO", Type: "SPOT", LotSize: dec("0.001")})
	index := NewInstrument(Row{Symbol: "NIFTY", Exchange: "NSE_INDEX", Type: "INDEX", LotSize: dec("1")})
	odd := NewInstrument(Row{Symbol: "X", Exchange: "CRYPTO", Type: "MOVE", LotSize: dec("1")})
	elsewhere := NewInstrument(Row{Symbol: "X", Exchange: "XNEW", LotSize: dec("1")})
	tests := []struct {
		name  string
		in    Instrument
		entry Entry
		want  error
	}{
		{"first entry", contract("65", "1755"), Entry{Quantity: dec("130"), MaxLots: 20}, nil},
		{"up to the limit", contract("65", "0"), Entry{Quantity: dec("130"), Position: dec("1170"), MaxLots: 20}, nil},
		{"one lot over", contract("65", "0"), Entry{Quantity: dec("130"), Position: dec("1235"), MaxLots: 20}, ErrAboveLimit},
		{"short, one lot over", contract("65", "0"), Entry{Quantity: dec("-130"), Position: dec("-1235"), MaxLots: 20}, ErrAboveLimit},
		{"above one freeze quantity", contract("65", "650"), Entry{Quantity: dec("65"), Position: dec("650"), MaxLots: 20}, ErrAboveLimit},
		{"not whole lots", contract("65", "0"), Entry{Quantity: dec("100"), MaxLots: 20}, ErrNotWholeLots},
		{"nothing", contract("65", "0"), Entry{MaxLots: 20}, ErrNotWholeLots},
		{"no lot size", contract("0", "0"), Entry{Quantity: dec("65"), MaxLots: 20}, ErrNoLotSize},
		{"index", index, Entry{Quantity: dec("1"), MaxLots: 20}, ErrNotTradable},
		{"unknown type on a known exchange", odd, Entry{Quantity: dec("1"), MaxLots: 20}, ErrNotTradable},
		{"unknown type on an unknown exchange", elsewhere, Entry{Quantity: dec("1"), MaxLots: 20}, nil},
		{"fraction, live", spot, Entry{Quantity: dec("0.002"), MaxLots: 20}, nil},
		{"fraction, sandbox", spot, Entry{Quantity: dec("0.002"), MaxLots: 20, Sandbox: true}, ErrFractionInSandbox},
		{"whole amount of a fractional step, sandbox", spot, Entry{Quantity: dec("1"), MaxLots: 2000, Sandbox: true}, ErrFractionInSandbox},
		{"whole lots, sandbox", contract("65", "0"), Entry{Quantity: dec("65"), MaxLots: 20, Sandbox: true}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.in.CheckEntry(tt.entry); !errors.Is(err, tt.want) {
				t.Errorf("CheckEntry = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestRoundPrice(t *testing.T) {
	tests := []struct {
		tick, price       string
		down, up, nearest string
	}{
		{"0.05", "112.37", "112.35", "112.4", "112.35"},
		{"0.05", "112.375", "112.35", "112.4", "112.4"},
		{"0.05", "112.35", "112.35", "112.35", "112.35"},
		{"0.5", "62000.2", "62000", "62000.5", "62000"},
		{"5", "7", "5", "10", "5"},
		{"0.0025", "83.4561", "83.455", "83.4575", "83.455"},
		{"0.05", "-1.02", "-1.05", "-1", "-1"},
		{"0", "112.37", "112.37", "112.37", "112.37"},
	}
	for _, tt := range tests {
		in := Instrument{TickSize: dec(tt.tick)}
		wantDec(t, tt.price+" down", in.RoundPrice(dec(tt.price), RoundDown), tt.down)
		wantDec(t, tt.price+" up", in.RoundPrice(dec(tt.price), RoundUp), tt.up)
		wantDec(t, tt.price+" nearest", in.RoundPrice(dec(tt.price), RoundNearest), tt.nearest)
	}
}

func TestFormatPrice(t *testing.T) {
	tests := []struct {
		exchange, tick, price, want string
	}{
		{"NFO", "0.05", "112.3", "112.30"},
		{"NFO", "0.05", "24512.4", "24,512.40"},
		{"NFO", "0.05", "1234567.891", "12,34,567.89"},
		{"CRYPTO", "0.5", "1234567.5", "1,234,567.5"},
		{"CRYPTO", "0.00001", "0.0042", "0.00420"},
		{"CDS", "0.0025", "83.4575", "83.4575"},
		{"XNYS", "1", "1500", "1,500"},
		{"XNYS", "0", "187.5", "187.50"},
		{"XNYS", "0", "0.00004213", "0.00004213"},
		{"NFO", "0.05", "-539.5", "-539.50"},
		{"NFO", "0.0500", "1", "1.00"},
	}
	for _, tt := range tests {
		in := Instrument{Ref: Ref{Exchange: tt.exchange}, TickSize: dec(tt.tick)}
		if got := in.FormatPrice(dec(tt.price)); got != tt.want {
			t.Errorf("%s tick %s: FormatPrice(%s) = %q, want %q", tt.exchange, tt.tick, tt.price, got, tt.want)
		}
	}
}

func TestFormatNumber(t *testing.T) {
	tests := []struct {
		exchange, value string
		places          int32
		want            string
	}{
		{"NSE", "999", 0, "999"},
		{"NSE", "1000", 0, "1,000"},
		{"NSE", "100000", 0, "1,00,000"},
		{"NSE", "-1840.255", 2, "-1,840.26"},
		{"NSE", "-0.001", 2, "0.00"},
		{"CRYPTO", "100000", 0, "100,000"},
		{"XNYS", "1000000", 2, "1,000,000.00"},
	}
	for _, tt := range tests {
		if got := Lookup(tt.exchange).FormatNumber(dec(tt.value), tt.places); got != tt.want {
			t.Errorf("%s: FormatNumber(%s, %d) = %q, want %q", tt.exchange, tt.value, tt.places, got, tt.want)
		}
	}
}

func TestOffset(t *testing.T) {
	tests := []struct {
		text, on, points string
	}{
		{"10", "200", "10"},
		{"0.5", "200", "0.5"},
		{"5%", "200", "10"},
		{" 2.5 % ", "200", "5"},
	}
	for _, tt := range tests {
		o, err := ParseOffset(tt.text)
		if err != nil {
			t.Fatalf("ParseOffset(%q): %v", tt.text, err)
		}
		wantDec(t, tt.text+" on "+tt.on, o.Points(dec(tt.on)), tt.points)
	}
	for _, text := range []string{"0", "-5", "0%", "abc", "%", "5%%", "1e3", "NaN", "+5"} {
		if o, err := ParseOffset(text); err == nil {
			t.Errorf("ParseOffset(%q) = %v, want an error", text, o)
		}
	}
	none, err := ParseOffset("")
	if err != nil || none.IsSet() || !none.Points(dec("200")).Equal(decimal.Zero) || none.String() != "" {
		t.Errorf("an empty offset must be off: %v, %v", none, err)
	}
}

func TestOffsetText(t *testing.T) {
	for _, text := range []string{"10", "5%", "2.5%", ""} {
		var o Offset
		if err := o.UnmarshalText([]byte(text)); err != nil {
			t.Fatal(err)
		}
		got, err := o.MarshalText()
		if err != nil || string(got) != text {
			t.Errorf("round trip of %q gave %q, %v", text, got, err)
		}
	}
}

func TestProtectionValidate(t *testing.T) {
	parse := func(text string) Offset {
		o, err := ParseOffset(text)
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	tests := []struct {
		name string
		p    Protection
		ok   bool
	}{
		{"nothing set", Protection{}, true},
		{"all set", Protection{Stop: parse("10"), Target: parse("20"), Trail: parse("5")}, true},
		{"target may be more than double", Protection{Target: parse("300%")}, true},
		{"stop of the whole price", Protection{Stop: parse("100%")}, false},
		{"trail of the whole price", Protection{Trail: parse("150%")}, false},
	}
	for _, tt := range tests {
		if err := tt.p.Validate(); (err == nil) != tt.ok {
			t.Errorf("%s: Validate = %v", tt.name, err)
		}
	}
	if (Protection{}).IsSet() || !(Protection{Trail: parse("5")}).IsSet() {
		t.Error("IsSet is wrong")
	}
}

func TestValidateCap(t *testing.T) {
	for text, good := range map[string]bool{
		"0.1%": true, "2%": true, "1.25%": true, "20%": true,
		"0.09%": false, "20.01%": false, "99%": false, "100%": false, "5": false, "0.5": false, "": false,
	} {
		limit, err := ParseOffset(text)
		if err != nil {
			t.Fatal(err)
		}
		if err := limit.ValidateCap(); (err == nil) != good {
			t.Errorf("a cap of %q: %v", text, err)
		}
	}
	if (Offset{Value: dec("-1"), Percent: true}).ValidateCap() == nil {
		t.Error("a cap below zero is taken")
	}
}

// A limit is never further from the best price than the cap, whatever the tick.
func TestLimitFrom(t *testing.T) {
	tests := []struct {
		best, limit, tick string
		buy, sell         string
	}{
		{"112.40", "2%", "0.05", "114.60", "110.20"},
		{"100", "2%", "0.05", "102", "98"},
		{"112.37", "2%", "0.05", "114.60", "110.15"}, // a best price off the tick
		{"100", "0.1%", "1", "100", "100"},           // less than one tick: at the best price
		{"24510", "0.1%", "1", "24534", "24486"},
		{"0.0000123", "2%", "0.0000001", "0.0000125", "0.0000121"},
		{"0.05", "20%", "0.05", "0.05", "0.05"},
		{"60000.5", "0.1%", "0.1", "60060.5", "59940.5"},
	}
	for _, tt := range tests {
		in := Instrument{TickSize: dec(tt.tick)}
		limit, best := mustOffset(tt.limit), dec(tt.best)
		for _, side := range []struct {
			buy  bool
			want string
		}{{true, tt.buy}, {false, tt.sell}} {
			got, err := in.LimitFrom(best, limit, side.buy)
			if err != nil {
				t.Errorf("%s with %s, buy %v: %v", tt.best, tt.limit, side.buy, err)
				continue
			}
			wantDec(t, tt.best+" with "+tt.limit, got, side.want)
			away := got.Sub(best)
			if !side.buy {
				away = away.Neg()
			}
			if away.GreaterThan(limit.Points(best)) {
				t.Errorf("%s is further than %s from %s", got, tt.limit, best)
			}
		}
	}
}

func TestLimitFromRefuses(t *testing.T) {
	known := Instrument{TickSize: dec("0.05")}
	for name, tt := range map[string]struct {
		in    Instrument
		best  string
		limit Offset
		buy   bool
	}{
		"no tick size":      {Instrument{}, "100", mustOffset("2%"), true},
		"no price":          {known, "0", mustOffset("2%"), true},
		"no cap":            {known, "100", Offset{}, true},
		"points":            {known, "100", mustOffset("5"), true},
		"more than allowed": {known, "100", mustOffset("21%"), false},
		"a limit of zero":   {Instrument{TickSize: dec("10")}, "4", mustOffset("20%"), true},
	} {
		if got, err := tt.in.LimitFrom(dec(tt.best), tt.limit, tt.buy); err == nil || !got.IsZero() {
			t.Errorf("%s: got %s, %v", name, got, err)
		}
	}
}

func mustOffset(text string) Offset {
	offset, err := ParseOffset(text)
	if err != nil {
		panic(err)
	}
	return offset
}
