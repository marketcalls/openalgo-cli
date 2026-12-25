package terminal

import (
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

func TestCells(t *testing.T) {
	stock := market.NewInstrument(market.Row{Symbol: "ABC", Exchange: "NSE", Type: "EQ", TickSize: decimal.RequireFromString("0.05")})
	for _, test := range []struct{ name, got, want string }{
		{"left pads", Left("ab", 4), "ab  "},
		{"left cuts", Left("abcdef", 4), "abc…"},
		{"left without room", Left("ab", -1), ""},
		{"right pads", Right("12.5", 6), "  12.5"},
		{"a number is never cut", Right("112.35", 5), "#####"},
		{"between", Between("ab", "cd", 6), "ab  cd"},
		{"between cuts the left one", Between("abcdef", "cd", 6), "abc…cd"},
		{"block fills", Block([]string{"ab"}, 3, 2), "ab \n   "},
		{"block cuts", Block([]string{"abcd", "x", "y"}, 3, 2), "ab…\nx  "},
		{"flat", Flat("a\nb\x1b[31mc\u202e"), "a bc"},
		{"price", Price(stock, decimal.RequireFromString("12.5")), "12.50"},
		{"price not known", Price(stock, decimal.Zero), Unknown},
		{"amount", Amount("NSE", decimal.NewNullDecimal(decimal.RequireFromString("123456.5"))), "+1,23,456.50"},
		{"amount below zero", Amount("CRYPTO", decimal.NewNullDecimal(decimal.RequireFromString("-1234.5"))), "-1,234.50"},
		{"amount not known", Amount("NSE", decimal.NullDecimal{}), Unknown},
		{"seconds", Age(59 * time.Second), "59s"},
		{"minutes", Age(90 * time.Second), "1m"},
		{"hours", Age(50 * time.Hour), "50h"},
	} {
		if test.got != test.want {
			t.Errorf("%s: %q, want %q", test.name, test.got, test.want)
		}
	}
}

func TestHeld(t *testing.T) {
	write := func(d decimal.Decimal) string { return d.String() }
	five := decimal.NewNullDecimal(decimal.NewFromInt(5))
	if got := (Frame{}).Held(five, write); got != "5" {
		t.Errorf("shown: %q", got)
	}
	if got := (Frame{}).Held(decimal.NullDecimal{}, write); got != Unknown {
		t.Errorf("not known: %q", got)
	}
	if got := (Frame{Private: true}).Held(five, write); got != Masked {
		t.Errorf("hidden: %q", got)
	}
}

func TestInput(t *testing.T) {
	var in Input
	in.Insert("one two\n")
	in.Edit("ctrl+w")
	if in.String() != "one" {
		t.Errorf("after ctrl+w: %q", in.String())
	}
	in.Set("12345")
	for _, key := range []string{"left", "left", "backspace", "delete", "home", "delete", "right", "right", "right"} {
		in.Edit(key)
	}
	if in.String() != "25" {
		t.Errorf("after editing: %q", in.String())
	}
	in.Edit("ctrl+u")
	in.Edit("backspace")
	in.Edit("left")
	if in.String() != "" {
		t.Errorf("after ctrl+u: %q", in.String())
	}

	price := Input{Limit: 6, Number: true}
	if why := price.Insert(" 1,234.5678 "); why == "" || price.String() != "" {
		t.Errorf("a pasted price without room for all of it: %q", price.String())
	}
	if why := price.Insert(" 1,234.5 "); why != "" || price.String() != "1234.5" {
		t.Errorf("a pasted price: %q (%s)", price.String(), why)
	}
	if why := price.Insert("6"); why == "" || price.String() != "1234.5" {
		t.Errorf("one digit too many: %q", price.String())
	}
	before, under, after := price.Parts(4)
	if before != "4.5" || under != " " || after != "" {
		t.Errorf("at the end: %q %q %q", before, under, after)
	}
	price.Edit("home")
	before, under, after = price.Parts(4)
	if before != "" || under != "1" || after != "234" {
		t.Errorf("at the start: %q %q %q", before, under, after)
	}
}

func TestPastedNumbers(t *testing.T) {
	for text, want := range map[string]string{
		"5": "5", "1500": "1500", "1500.05": "1500.05", ".5": ".5", "1500.": "1500.", "\t1,500\n": "1500",
		"1,234,567.5": "1234567.5", "12,34,567.5": "1234567.5", "1,20,099.55": "120099.55", "0.00001": "0.00001",
		"-5": "", "+5": "", "1e5": "", "1.500,50": "", "1,50": "", "12,3456": "", "1234,567": "", "1,234.5,6": "", ",500": "",
		"5 000": "", "1.2.3": "", "INR 5": "", "5%": "", "..": "", "\u0665\u0666": "",
	} {
		in := Input{Limit: 18, Number: true}
		if why := in.Insert(text); in.String() != want || (why == "") != (want != "") {
			t.Errorf("%q becomes %q (%s), want %q", text, in.String(), why, want)
		}
	}
	change := Input{Limit: 18, Number: true, Percent: true}
	if why := change.Insert("2.5%"); change.String() != "2.5%" {
		t.Errorf("a change in percent becomes %q (%s)", change.String(), why)
	}
	if change.Set(""); change.Insert("%2") == "" || change.String() != "" {
		t.Errorf("%%2 becomes %q", change.String())
	}
}

// themed is a theme of the program on a terminal that keeps its ground.
func themed(name string, dark, colors bool) Theme {
	p, _ := prefs.PaletteOf(name)
	return NewTheme(p, Canvas{Dark: dark, Colors: colors})
}

func TestThemes(t *testing.T) {
	for _, name := range append(Themes(), "removed") {
		for _, dark := range []bool{true, false} {
			for _, colors := range []bool{true, false} {
				theme := themed(name, dark, colors)
				live, sandbox := theme.Mode(trade.ModeLive), theme.Mode(trade.ModeSandbox)
				if !strings.Contains(live, " LIVE ") || !strings.Contains(sandbox, " SANDBOX ") || !strings.Contains(theme.Mode(""), "UNKNOWN") {
					t.Errorf("%s: %q %q", name, live, sandbox)
				}
				if standard := themed(ThemeStandard, true, true); theme.Colors && (live != standard.Mode(trade.ModeLive) || sandbox != standard.Mode(trade.ModeSandbox)) {
					t.Errorf("%s changes the blocks that say the mode", name)
				}
				if len(theme.Indicators) != prefs.MaxIndicators {
					t.Errorf("%s has %d styles for %d indicators", name, len(theme.Indicators), prefs.MaxIndicators)
				}
				if colored := lipgloss.NewStyle().GetForeground() != theme.Gain.GetForeground(); colored != theme.Colors || theme.Colors != (colors && name != ThemePlain) {
					t.Errorf("%s with colors %t: Colors is %t", name, colors, theme.Colors)
				}
			}
		}
	}
	if themed("removed", true, true).Name != ThemeStandard || prefs.Default().Theme != ThemeStandard {
		t.Error("the theme of a first start is not the standard one")
	}
	theme := themed(ThemeStandard, true, true)
	if theme.Side(trade.Buy).Render("x") == theme.Side(trade.Sell).Render("x") || theme.Signed(1).Render("x") == theme.Signed(-1).Render("x") {
		t.Error("buying and selling look the same")
	}
}

// An index has no tick size, and brokers send averages with many decimals.
func TestPriceOfAnIndex(t *testing.T) {
	index := market.NewInstrument(market.Row{Exchange: "NSE_INDEX", Symbol: "NIFTY"})
	unknown := market.NewInstrument(market.Row{Exchange: "NSE", Symbol: "ABC"})
	for _, test := range []struct {
		in          market.Instrument
		price, want string
	}{
		{index, "24494.629958", "24,494.63"},
		{index, "24494.6", "24,494.60"},
		{unknown, "101.123", "101.123"}, // it may be what is sent, so nothing is left out
	} {
		if got := Price(test.in, dec(test.price)); got != test.want {
			t.Errorf("%s of %s = %q, want %q", test.price, test.in.Symbol, got, test.want)
		}
	}
}

// The order book is of today, so the date says nothing.
func TestClock(t *testing.T) {
	f := Frame{Now: sampleTime}
	nse := market.Ref{Exchange: "NSE", Symbol: "ABC"}
	for text, want := range map[string]string{
		"2026-12-24 11:29:10":  "11:29:10",
		"24-Dec-2026 11:29:10": "11:29:10",
		"24-12-2026 11:29:10":  "11:29:10",
		"11:29:10":             "11:29:10",
		"2026-12-23 11:29:10":  "2026-12-23 11:29:10",
		"yesterday":            "yesterday",
		"":                     "",
	} {
		if got := clock(f, nse, text); got != want {
			t.Errorf("clock(%q) = %q, want %q", text, got, want)
		}
	}
}
