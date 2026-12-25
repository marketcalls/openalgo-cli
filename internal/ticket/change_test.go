package ticket

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// rests places a limit order for two lots that nobody fills and returns its row. The
// desk has read the order book once, and never does again.
func (b *bench) rests() trade.OrderRow {
	b.Helper()
	b.server.Plan(fakeoa.NeverFilled())
	b.send(Place{buying()})
	b.wait(time.Second)
	b.desk.mu.Lock()
	b.desk.blind = true
	b.desk.mu.Unlock()
	b.wait(time.Second + 50*time.Millisecond) // so that no read begins at the same moment as the review
	return b.desk.Snapshot().Orders.Rows[0]
}

func lots(quantity string) func(*trade.NewOrder) {
	return func(o *trade.NewOrder) { o.Quantity = d(quantity) }
}

func limitOf(price string) func(*trade.NewOrder) {
	return func(o *trade.NewOrder) { o.Price = d(price) }
}

// The quantity in a change is the one of the whole order at some brokers and that of
// the open rest at others. So it must not go out once a part is filled, and an old
// order book cannot say that none is.
func TestAChangeNeedsTheNewestOrderBook(t *testing.T) {
	t.Run("a part was filled before the review", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			row := b.rests()
			b.wait(LookFor) // nothing follows the order any more
			b.server.FillPart(trade.ModeLive, row.ID, "65")
			b.wait(time.Minute)
			if got := b.desk.Snapshot().Orders.Rows[0].Filled; !got.Decimal.IsZero() {
				t.Fatalf("the desk knows of the fill: %s", got.Decimal)
			}
			id := b.tickets.Review(change(row, lots("195")))
			b.wait(GuardTime)
			for range 30 {
				_ = b.tickets.Confirm(id)
				b.wait(100 * time.Millisecond)
			}
			if r := b.review(); r == nil || r.State != Blocked || !strings.Contains(r.Problems[0].Text, "part of the order is filled") {
				t.Errorf("got %+v", r)
			}
			b.requests("/modifyorder", 0)
		})
	})
	t.Run("a part is filled during the review", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			row := b.rests()
			b.wait(LookFor)
			id := b.ready(change(row, lots("195")))
			b.server.FillPart(trade.ModeLive, row.ID, "65")
			b.wait(bookTime + time.Second)
			if err := b.tickets.Confirm(id); !errors.Is(err, ErrBlocked) {
				t.Errorf("Confirm: %v", err)
			}
			b.requests("/modifyorder", 0)
		})
	})
	t.Run("the order book does not come, another quantity", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			row := b.rests()
			b.server.Refuse("/orderbook", 500, "no")
			b.tickets.Review(change(row, lots("195")))
			b.wait(DetailsTime - time.Second)
			if r := b.review(); r.State != Checking {
				t.Errorf("got %+v", r)
			}
			b.wait(2 * time.Second)
			if r := b.review(); r.State != Blocked || !strings.Contains(r.Problems[0].Text, "the order book") {
				t.Errorf("got %+v", r)
			}
		})
	})
	t.Run("the order book does not come any more", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			row := b.rests()
			id := b.ready(change(row, lots("195")))
			b.server.Refuse("/orderbook", 500, "no")
			b.wait(bookTime + time.Second)
			if err := b.tickets.Confirm(id); err == nil {
				t.Error("the quantity was changed by an order book that is too old")
			}
			b.requests("/modifyorder", 0)
		})
	})
	t.Run("the order book does not come, another price", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			row := b.rests()
			b.server.Refuse("/orderbook", 500, "no")
			id := b.ready(change(row, limitOf("91")))
			at := slices.IndexFunc(b.review().Warnings, func(w Warning) bool { return w.Kind == WarnOldBook && w.Level == LevelWarning })
			if at < 0 || !strings.Contains(b.review().Warnings[at].Text, "could not be read again") {
				t.Fatalf("warnings %+v", b.review().Warnings)
			}
			if err := b.tickets.Confirm(id); err != nil {
				t.Errorf("Confirm: %v", err)
			}
		})
	})
	t.Run("nothing is in the way", func(t *testing.T) {
		onBench(t, options{}, func(b *bench) {
			row := b.rests()
			id := b.send(change(row, lots("195")))
			b.expect(id, Accepted, time.Second)
			if body := b.server.Requests("/modifyorder")[0].Body; body["quantity"] != jsonNumber("195") {
				t.Errorf("sent %v", body)
			}
		})
	})
}

func TestAChangeOfAPartlyFilledOrderSaysSo(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		row := b.rests()
		b.server.FillPart(trade.ModeLive, row.ID, "65")
		id := b.ready(change(row, limitOf("91")))
		at := slices.IndexFunc(b.review().Warnings, func(w Warning) bool { return w.Kind == WarnPartFilled })
		if at < 0 {
			t.Fatalf("warnings %+v", b.review().Warnings)
		}
		w := b.review().Warnings[at]
		if w.Text != "65 of 130 are filled already. This changes the other 65, and the cost shown is that of all 130." || !w.Private ||
			strings.ContainsAny(w.Hidden, "0123456789") || w.Hidden == "" || w.Level != LevelNote {
			t.Errorf("got %+v", w)
		}
		if err := b.tickets.Confirm(id); err != nil {
			t.Fatal(err)
		}
		b.wait(time.Second)
		if body := b.server.Requests("/modifyorder")[0].Body; body["quantity"] != jsonNumber("130") {
			t.Errorf("the server takes the quantity of the whole order, sent %v", body)
		}
	})
}

// A computer clock that was set back makes everything look new. Then nothing says in
// which mode the server is.
func TestConfirmRefusesAModeFromTheFuture(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		id := b.ready(market130())
		b.desk.show(func(s *desk.Snapshot) { s.Server.ModeAt = time.Now().Add(time.Hour).Round(0) })
		if err := b.tickets.Confirm(id); !errors.Is(err, ErrModeUnknown) {
			t.Errorf("Confirm: %v", err)
		}
		b.requests("/placeorder", 0)
	})
}

// What was read before the clock of the computer was set back looks new for as long as
// it was set back. It must not hide what is read now.
func TestBooksFromBeforeTheClockWasSetBack(t *testing.T) {
	onBench(t, options{}, func(b *bench) {
		b.server.Plan(fakeoa.NeverFilled())
		id := b.send(Place{buying()})
		b.wait(3 * time.Second)
		e, later := b.tickets.(*engine), time.Now().Add(time.Hour).Round(0)
		e.mu.Lock()
		if len(e.booksOf.orders.Rows) == 0 {
			t.Error("the ticket has no order book of its own")
		}
		e.booksOf.orders.SentAt, e.booksOf.orders.At = later, later
		e.sent[0].orders[0].readAt = later
		e.mu.Unlock()
		b.server.FillPart(trade.ModeLive, b.report(id).Result.OrderID, "130")
		b.wait(LookFor)
		if o := b.report(id).Orders[0]; o.Row.Status != trade.OrderComplete {
			t.Errorf("the order is still %q", o.Row.StatusText)
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		if rows := e.view().Orders.Rows; len(rows) != 1 || rows[0].Status != trade.OrderComplete {
			t.Errorf("the old order book is shown: %+v", rows)
		}
	})
}
