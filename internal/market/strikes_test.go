package market

import (
	"testing"

	"github.com/shopspring/decimal"
)

func strikes(list ...string) Strikes {
	values := make([]decimal.Decimal, len(list))
	for i, s := range list {
		values[i] = dec(s)
	}
	return NewStrikes(values)
}

func TestNewStrikes(t *testing.T) {
	got := strikes("24500", "24400", "24500.0", "0", "-5", "24450")
	want := []string{"24400", "24450", "24500"}
	if len(got) != len(want) {
		t.Fatalf("NewStrikes = %v, want %v", got, want)
	}
	for i := range want {
		wantDec(t, "strike", got[i], want[i])
	}
}

func TestAtTheMoney(t *testing.T) {
	list := strikes("24400", "24450", "24500", "24600")
	tests := []struct{ price, want string }{
		{"24451", "24450"},
		{"24475", "24450"}, // half way: the lower one, as the server does
		{"24475.05", "24500"},
		{"24549", "24500"}, // uneven steps
		{"24551", "24600"},
		{"1", "24400"},
		{"99999", "24600"},
	}
	for _, tt := range tests {
		got, ok := list.AtTheMoney(dec(tt.price))
		if !ok {
			t.Fatalf("AtTheMoney(%s) found nothing", tt.price)
		}
		wantDec(t, "at the money for "+tt.price, got, tt.want)
	}
	if _, ok := (Strikes{}).AtTheMoney(dec("24451")); ok {
		t.Error("no strikes, no answer")
	}
	// A price of zero means the server had none, not that the market crashed.
	if _, ok := list.AtTheMoney(decimal.Zero); ok {
		t.Error("no price, no answer")
	}
}

func TestStep(t *testing.T) {
	list := strikes("24400", "24450", "24500", "24600")
	tests := []struct {
		from  string
		steps int
		want  string
		moved bool
	}{
		{"24450", 1, "24500", true},
		{"24450", -1, "24400", true},
		{"24450", 2, "24600", true},
		{"24450", 9, "24600", true},
		{"24600", 1, "24600", false},
		{"24400", -1, "24400", false},
		{"24450", 0, "24450", false},
		{"24470", 1, "24500", true}, // not in the list: the next one that way
		{"24470", -1, "24450", true},
		{"24470", 2, "24600", true},
		{"99999", 1, "99999", false},
		{"99999", -1, "24600", true},
		{"1", -1, "1", false},
	}
	for _, tt := range tests {
		got, moved := list.Step(dec(tt.from), tt.steps)
		if moved != tt.moved {
			t.Errorf("Step(%s, %d) moved = %v, want %v", tt.from, tt.steps, moved, tt.moved)
		}
		wantDec(t, "step from "+tt.from, got, tt.want)
	}
	if got, moved := (Strikes{}).Step(dec("24450"), 1); moved || !got.Equal(dec("24450")) {
		t.Errorf("Step on no strikes = %s, %v", got, moved)
	}
}

func TestStepsBetween(t *testing.T) {
	list := strikes("24400", "24450", "24500", "24600")
	tests := []struct {
		from, to string
		want     int
		ok       bool
	}{
		{"24450", "24600", 2, true},
		{"24600", "24450", -2, true},
		{"24450", "24450", 0, true},
		{"24470", "24600", 0, false},
	}
	for _, tt := range tests {
		got, ok := list.StepsBetween(dec(tt.from), dec(tt.to))
		if got != tt.want || ok != tt.ok {
			t.Errorf("StepsBetween(%s, %s) = %d, %v", tt.from, tt.to, got, ok)
		}
	}
}

func TestAround(t *testing.T) {
	list := strikes("1", "2", "3", "4", "5", "6")
	tests := []struct {
		center      string
		rows        int
		first, last string
	}{
		{"3", 3, "2", "4"},
		{"1", 3, "1", "3"},
		{"6", 3, "4", "6"},
		{"3", 99, "1", "6"},
		{"3.4", 3, "2", "4"},
	}
	for _, tt := range tests {
		got := list.Around(dec(tt.center), tt.rows)
		if len(got) == 0 {
			t.Fatalf("Around(%s, %d) is empty", tt.center, tt.rows)
		}
		wantDec(t, "first", got[0], tt.first)
		wantDec(t, "last", got[len(got)-1], tt.last)
	}
	if len(list.Around(dec("3"), 0)) != 0 || len((Strikes{}).Around(dec("3"), 3)) != 0 {
		t.Error("nothing to show must give nothing")
	}
}
