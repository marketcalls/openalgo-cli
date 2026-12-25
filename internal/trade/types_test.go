package trade

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/shopspring/decimal"
)

func dec(text string) decimal.Decimal { return decimal.RequireFromString(text) }

func known(text string) decimal.NullDecimal { return decimal.NewNullDecimal(dec(text)) }

// Anything that was never filled in must read as the answer that is safe for
// the trader: not known, failed, still working, not flat.
func TestZeroValuesAreSafe(t *testing.T) {
	if (OrderResult{}).Outcome != OutcomeUnknown {
		t.Error("an empty order result must be an unknown outcome")
	}
	if (PositionBook{}).Find(ModeLive, market.Ref{}, "").Reading != ReadFailed {
		t.Error("an empty position book must read as failed, not as flat")
	}
	if (OrderBook{}).Find(ModeLive, "1").Reading != ReadFailed {
		t.Error("an empty order book must read as failed, not as not found")
	}
	if (OrderRead{}).In(ModeLive).Reading != ReadFailed {
		t.Error("an empty order read must be failed")
	}
	if (Order{}).Status.Ended() || (Order{}).Status.Resting() {
		t.Error("an order without a status is still working, and not known to be resting")
	}
	if (PositionRead{}).Flat() {
		t.Error("an empty position read must not be flat")
	}
}

func TestParseMode(t *testing.T) {
	tests := []struct {
		text string
		want Mode
	}{
		{"", ModeLive},
		{"live", ModeLive},
		{"analyze", ModeSandbox},
		{" Analyze ", ModeSandbox},
		{"semi_auto", ModeUnknown},
		{"something new", ModeUnknown},
	}
	for _, tt := range tests {
		if got := ParseMode(tt.text); got != tt.want {
			t.Errorf("ParseMode(%q) = %q, want %q", tt.text, got, tt.want)
		}
	}
}

func TestParseOrderStatus(t *testing.T) {
	tests := []struct {
		text           string
		want           OrderStatus
		ended, resting bool
	}{
		{"complete", OrderComplete, true, false},
		{" COMPLETE ", OrderComplete, true, false},
		{"rejected", OrderRejected, true, false},
		{"cancelled", OrderCancelled, true, false},
		{"canceled", OrderCancelled, true, false},
		{"expired", OrderCancelled, true, false},
		{"open", OrderOpen, false, true},
		{"trigger pending", OrderOpen, false, true},
		{"trigger_pending", OrderOpen, false, true},
		{"TRANSIT", OrderWorking, false, false},
		{"partially filled", OrderWorking, false, false},
		{"cancel pending", OrderWorking, false, false}, // it can still fill
		{"CANCEL_PENDING", OrderWorking, false, false},
		{"PendingCancel", OrderWorking, false, false},
		{"modify pending", OrderWorking, false, false},
		{"unknown", OrderWorking, false, false},
		{"", OrderWorking, false, false},
	}
	for _, tt := range tests {
		got := ParseOrderStatus(tt.text)
		if got != tt.want || got.Ended() != tt.ended || got.Resting() != tt.resting {
			t.Errorf("ParseOrderStatus(%q) = %v, ended %v, resting %v", tt.text, got, got.Ended(), got.Resting())
		}
	}
}

func TestSide(t *testing.T) {
	if Buy.Opposite() != Sell || Sell.Opposite() != Buy {
		t.Error("Opposite is wrong")
	}
	if !Buy.Signed(dec("65")).Equal(dec("65")) || !Sell.Signed(dec("65")).Equal(dec("-65")) {
		t.Error("Signed is wrong")
	}
	if ClosingSide(dec("65")) != Sell || ClosingSide(dec("-65")) != Buy {
		t.Error("ClosingSide is wrong")
	}
	for text, want := range map[string]Side{"BUY": Buy, "sell": Sell, " Buy ": Buy, "": "", "B": ""} {
		if got := ParseSide(text); got != want {
			t.Errorf("ParseSide(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestPositionBookFind(t *testing.T) {
	now := time.Now()
	nifty := market.Ref{Exchange: "NFO", Symbol: "NIFTY29DEC2624500CE"}
	coin := market.Ref{Exchange: "CRYPTO", Symbol: "BTCUSDFUT"}
	row := func(ref market.Ref, product market.Product, quantity string) Position {
		p := Position{Ref: ref, Product: product}
		if quantity != "" {
			p.Quantity = known(quantity)
		}
		return p
	}
	tests := []struct {
		name     string
		asked    Mode // live when empty
		book     PositionBook
		ref      market.Ref
		product  market.Product
		want     Reading
		quantity string
		flat     bool
	}{
		{
			name: "reported",
			book: PositionBook{Mode: ModeLive, At: now, Rows: []Position{row(nifty, "NRML", "130")}},
			ref:  nifty, product: "NRML", want: Reported, quantity: "130",
		},
		{
			name: "reported flat",
			book: PositionBook{Mode: ModeLive, At: now, Rows: []Position{row(nifty, "NRML", "0")}},
			ref:  nifty, product: "NRML", want: Reported, quantity: "0", flat: true,
		},
		{
			name: "no row is not the same as flat",
			book: PositionBook{Mode: ModeLive, At: now},
			ref:  nifty, product: "NRML", want: NotReported,
		},
		{
			name: "another product is another position",
			book: PositionBook{Mode: ModeLive, At: now, Rows: []Position{row(nifty, "MIS", "130")}},
			ref:  nifty, product: "NRML", want: NotReported,
		},
		{
			name: "failed read",
			book: PositionBook{Mode: ModeLive, At: now, Err: errors.New("timeout")},
			ref:  nifty, product: "NRML", want: ReadFailed,
		},
		{
			name: "the other mode says nothing about this one",
			book: PositionBook{Mode: ModeSandbox, At: now, Rows: []Position{row(nifty, "NRML", "0")}},
			ref:  nifty, product: "NRML", want: ReadFailed,
		},
		{
			name: "quantity could not be read",
			book: PositionBook{Mode: ModeLive, At: now, Rows: []Position{row(nifty, "NRML", "")}},
			ref:  nifty, product: "NRML", want: ReadFailed,
		},
		{
			name: "crypto reports its own product",
			book: PositionBook{Mode: ModeLive, At: now, Rows: []Position{row(coin, "NRML", "3")}},
			ref:  coin, product: "MIS", want: Reported, quantity: "3",
		},
		{
			name: "crypto, flat row beside the open one", asked: ModeSandbox,
			book: PositionBook{Mode: ModeSandbox, At: now, Rows: []Position{row(coin, "NRML", "0"), row(coin, "MIS", "3")}},
			ref:  coin, product: "NRML", want: Reported, quantity: "3",
		},
		{
			name: "crypto, own product first when both are open", asked: ModeSandbox,
			book: PositionBook{Mode: ModeSandbox, At: now, Rows: []Position{row(coin, "MIS", "3"), row(coin, "NRML", "2")}},
			ref:  coin, product: "NRML", want: Reported, quantity: "2",
		},
		{
			name: "crypto, two open rows and neither is ours", asked: ModeSandbox,
			book: PositionBook{Mode: ModeSandbox, At: now, Rows: []Position{row(coin, "MIS", "3"), row(coin, "CNC", "2")}},
			ref:  coin, product: "NRML", want: ReadFailed,
		},
		{
			name: "crypto, one row unreadable", asked: ModeSandbox,
			book: PositionBook{Mode: ModeSandbox, At: now, Rows: []Position{row(coin, "MIS", ""), row(coin, "NRML", "0")}},
			ref:  coin, product: "NRML", want: ReadFailed,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			asked := tt.asked
			if asked == ModeUnknown {
				asked = ModeLive
			}
			got := tt.book.Find(asked, tt.ref, tt.product)
			if got.Reading != tt.want || got.Flat() != tt.flat {
				t.Fatalf("Find = %+v, want %v", got, tt.want)
			}
			if got.Mode != tt.book.Mode || !got.At.Equal(tt.book.At) {
				t.Errorf("Find lost the mode or the time: %+v", got)
			}
			if tt.want == Reported && !got.Position.Quantity.Decimal.Equal(dec(tt.quantity)) {
				t.Errorf("quantity = %v, want %s", got.Position.Quantity.Decimal, tt.quantity)
			}
			if tt.want == ReadFailed && got.Err == nil {
				t.Error("a failed read must say why")
			}
		})
	}
}

func TestOrderReads(t *testing.T) {
	now := time.Now()
	book := OrderBook{Mode: ModeLive, At: now, Orders: []Order{{ID: "7", Status: OrderComplete}}}
	if got := book.Find(ModeLive, "7"); got.Reading != Reported || got.Order.Status != OrderComplete {
		t.Errorf("Find = %+v", got)
	}
	if got := book.Find(ModeLive, "8"); got.Reading != NotReported {
		t.Errorf("Find of another id = %+v", got)
	}
	if got := book.Find(ModeSandbox, "8"); got.Reading != ReadFailed || got.Err == nil {
		t.Errorf("Find in the other mode = %+v", got)
	}
	missing := OrderRead{Reading: NotReported, Mode: ModeSandbox, At: now}
	if got := missing.In(ModeSandbox); got.Reading != NotReported {
		t.Errorf("In the same mode = %+v", got)
	}
	if got := missing.In(ModeLive); got.Reading != ReadFailed || got.Err == nil || got.Mode != ModeSandbox {
		t.Errorf("In the other mode = %+v", got)
	}
	failed := OrderRead{Err: errors.New("timeout"), Mode: ModeLive, At: now}
	if got := failed.In(ModeLive); got.Reading != ReadFailed || got.Err.Error() != "timeout" {
		t.Errorf("a failed read must keep its own reason: %+v", got)
	}
}

func TestTradeBookFill(t *testing.T) {
	book := TradeBook{Mode: ModeLive, At: time.Now(), Trades: []Trade{
		{OrderID: "1", Quantity: dec("65"), Price: dec("112")},
		{OrderID: "2", Quantity: dec("65"), Price: dec("999")},
		{OrderID: "1", Quantity: dec("130"), Price: dec("112.30")},
	}}
	quantity, price, ok := book.Fill(ModeLive, "1")
	if !ok || !quantity.Equal(dec("195")) || !price.Equal(dec("112.2")) {
		t.Errorf("Fill = %s @ %s, %v", quantity, price, ok)
	}
	if _, _, ok := book.Fill(ModeLive, "3"); ok {
		t.Error("an order without trades has no fill price")
	}
	if _, _, ok := book.Fill(ModeSandbox, "1"); ok {
		t.Error("trades of the other mode must be ignored")
	}
	// A row without a price would pull the average down.
	book.Trades = append(book.Trades, Trade{OrderID: "1", Quantity: dec("65")})
	if _, _, ok := book.Fill(ModeLive, "1"); ok {
		t.Error("an average over a trade without a price is not known")
	}
	book.Err = errors.New("timeout")
	if _, _, ok := book.Fill(ModeLive, "2"); ok {
		t.Error("a failed read has no fills")
	}
}

func TestFailureOf(t *testing.T) {
	limited := &ReadError{Failure: FailureRateLimited, Message: "too many requests"}
	if got := FailureOf(fmt.Errorf("history: %w", limited)); got != FailureRateLimited {
		t.Errorf("FailureOf = %v", got)
	}
	if got := FailureOf(errors.New("other")); got != FailureOther {
		t.Errorf("FailureOf = %v", got)
	}
	if limited.Error() != "too many requests" {
		t.Errorf("Error = %q", limited.Error())
	}
}

func TestOutcomeNames(t *testing.T) {
	seen := map[string]bool{}
	for o := OutcomeUnknown; o <= OutcomeNotSent; o++ {
		name := o.String()
		if name == "" || seen[name] {
			t.Errorf("outcome %d has name %q", o, name)
		}
		seen[name] = true
	}
}
