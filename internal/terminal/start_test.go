package terminal

import (
	"fmt"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// All requests of the terminal share a small budget, so it matters which goes first. A
// long watchlist and many open positions must not keep the trader waiting for the chart,
// or for the lot size of the row he is about to trade.
func TestStartWithALongWatchlist(t *testing.T) {
	contracts := fakeoa.Contracts()
	var rows []market.Ref
	for i := range 40 {
		ref := market.Ref{Exchange: "NSE", Symbol: fmt.Sprintf("ROW%02d", i)}
		contracts = append(contracts, fakeoa.Contract{
			Row: market.Row{Symbol: ref.Symbol, Exchange: ref.Exchange, Type: "EQ", LotSize: dec("1"), TickSize: dec("0.05")}, Start: dec("100"),
		})
		rows = append(rows, ref)
	}
	for range 5 { // goroutines take turns as they like
		onServerOf(t, contracts, 200, 60, func(l *live) {
			for i := range 12 {
				l.server.TradeElsewhere(trade.ModeLive, option(24000+50*i, market.Put), market.ProductNRML, trade.Buy, "65")
			}
			err := l.m.cfg.Prefs.Update(func(p *prefs.Prefs) error {
				p.Watchlists[0].Symbols, p.Symbol = rows, rows[20]
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			l.stop()
			before, began := len(l.server.Requests("")), time.Now()
			l.start(200, 60)
			l.has("ROW00", "ROW39", "ROW20  5m")
			waited := func(what, path string, ref market.Ref, most time.Duration) {
				t.Helper()
				for i, r := range l.server.Requests("") {
					if i >= before && r.Path == path && r.Body["symbol"] == ref.Symbol {
						if d := r.At.Sub(began); d > most {
							t.Errorf("%s is asked for after %v", what, d)
						}
						return
					}
				}
				t.Errorf("%s is not asked for", what)
			}
			waited("the chart", "/history", rows[20], time.Second)
			waited("the lot size of the first row", "/symbol", rows[0], time.Second/2)

			began = time.Now()
			l.tap("end")
			waited("the lot size of the last row", "/symbol", rows[39], time.Second/2)
		})
	}
}
