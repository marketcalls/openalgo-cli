package ticket

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// bothListed are the usual instruments, and the stock a second time on another exchange.
func bothListed() options {
	contracts := fakeoa.Contracts()
	at := slices.IndexFunc(contracts, func(c fakeoa.Contract) bool { return c.Symbol == stock.Symbol })
	second := contracts[at]
	second.Exchange = twin.Exchange
	return options{contracts: append(contracts, second)}
}

// Two exchanges have a position with the same symbol and product. A close is about the
// one that was chosen: its quantity, its orders that stay open, and what is sent.
func TestCloseOfATwin(t *testing.T) {
	for closed, other := range map[market.Ref]market.Ref{stock: twin, twin: stock} {
		t.Run(closed.Name(), func(t *testing.T) {
			onBench(t, bothListed(), func(b *bench) {
				b.server.TradeElsewhere(trade.ModeLive, closed, market.ProductMIS, trade.Buy, "10")
				b.own(other, market.ProductMIS, trade.Sell, "4")
				held := b.position(closed, market.ProductMIS)
				elsewhere := trade.New(trade.Config{BaseURL: b.server.BaseURL(), APIKey: fakeoa.Key, Strategy: "other", Dial: b.server.Dial})
				waits := buying(on(other, market.ProductMIS, "1"), priced(trade.PriceLimit, "1200", "0"))
				waits.Mode = trade.ModeLive
				elsewhere.Place(b.Context(), waits)
				b.wait(2 * time.Second)

				id := b.ready(Close{held})
				if slices.Contains(b.kinds(), WarnOrdersLeft) {
					t.Errorf("an order on the other exchange is named: %+v", b.review().Warnings)
				}
				if now := b.review().Request.(Close).Position; !now.Quantity.Decimal.Equal(d("10")) || now.Ref != closed {
					t.Errorf("the review shows %+v", now)
				}
				if err := b.tickets.Confirm(id); err != nil {
					t.Fatal(err)
				}
				b.expect(id, Accepted, 5*time.Second)
				for ref, want := range map[market.Ref]string{closed: "0", other: "-4"} {
					if got := b.server.Position(trade.ModeLive, ref, market.ProductMIS).Quantity; got.String() != want {
						t.Errorf("%s are held of %s, want %s", got, ref.Name(), want)
					}
				}
				sent := b.server.Requests("/placesmartorder")
				if len(sent) != 1 || sent[0].Body["exchange"] != closed.Exchange || sent[0].Body["symbol"] != closed.Symbol {
					t.Errorf("sent was %+v", sent)
				}
			})
		})
	}
}

// An order of the same name on the other exchange is no answer to one that was lost.
func TestFoundIsNotTheTwin(t *testing.T) {
	onBench(t, bothListed(), func(b *bench) {
		other := trade.New(trade.Config{BaseURL: b.server.BaseURL(), APIKey: fakeoa.Key, Strategy: "other", Dial: b.server.Dial})
		b.server.Inject("/placeorder", fakeoa.LostRequest())
		id := b.send(Place{buying(on(stock, market.ProductMIS, "1"), atMarket)})
		same := buying(on(twin, market.ProductMIS, "1"), atMarket)
		same.Mode = trade.ModeLive
		if result := other.Place(b.Context(), same); result.OrderID == "" {
			t.Fatalf("got %+v", result)
		}
		b.wait(LookFor + 5*time.Second)
		if r := b.report(id); r.State == Found || len(r.Found) != 0 {
			t.Errorf("the order of %s was taken for it: %+v", twin.Name(), r)
		}
	})
}

// A report outlives the screen it came from, and after a restart its line is all there
// is, so it says on which exchange to look.
func TestReportsNameTheExchange(t *testing.T) {
	order := func(ref market.Ref) trade.NewOrder { return buying(on(ref, market.ProductMIS, "1"), atMarket) }
	row := trade.OrderRow{Order: trade.Order{ID: "11", Ref: twin, Side: trade.Buy, Quantity: d("1")}}
	gtt := standing(func(o *trade.NewGTT) { o.Ref = twin })
	for name, request := range map[string]Request{
		"place": Place{order(twin)}, "change": Modify{Was: row, Order: order(twin)}, "cancel": Cancel{row}, "close": Close{held(twin, market.ProductMIS, "1")},
		"basket": PlaceBasket{[]trade.NewOrder{buying(), order(twin)}}, "split": PlaceSplit{order(twin), d("1")},
		"standing": PlaceGTT{gtt}, "change standing": ModifyGTT{trade.GTT{ID: "21", Ref: twin}, gtt}, "cancel standing": CancelGTT{trade.GTT{ID: "21", Ref: twin}},
	} {
		if got := line(request, book()); !strings.Contains(got, twin.Name()) {
			t.Errorf("%s: %q does not name %s", name, got, twin.Name())
		}
		if name == "basket" {
			continue // its line is the first contract
		}
		redacted := (&Snapshot{Reports: []Report{{Request: request, Line: secret}}}).Redacted()
		if got := redacted.Reports[0].Line; got != twin.Name() {
			t.Errorf("%s: while the figures are hidden the line is %q", name, got)
		}
	}
}
