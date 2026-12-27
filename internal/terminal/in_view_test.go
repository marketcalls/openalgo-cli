package terminal

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// manyRows fills every table with more rows than any window has lines, and the option chain
// with 300 strikes. The symbols are short, so that a narrow pane does not cut them.
func manyRows(f *Frame, from, to int) {
	account := f.Desk
	account.Positions.Rows, account.Orders.Rows, account.Trades.Rows, account.Holdings.Book.Rows = nil, nil, nil, nil
	account.GTTs.Rows, account.Chain.Rows, f.Prefs.Watchlists[0].Symbols = nil, nil, nil
	for i := from; i < to; i++ {
		ref := market.Ref{Exchange: "NSE", Symbol: fmt.Sprintf("S%03dX", i)}
		in := market.NewInstrument(market.Row{Symbol: ref.Symbol, Exchange: ref.Exchange, Type: "EQ", LotSize: decimal.NewFromInt(1), TickSize: decimal.New(5, -2)})
		account.Instruments[ref] = in
		id, one := "id-"+ref.Symbol, decimal.NewFromInt(1)
		order := trade.OrderRow{Order: trade.Order{ID: id, Ref: ref, Product: market.ProductMIS, Side: trade.Buy, PriceType: trade.PriceLimit, Status: trade.OrderOpen, Quantity: one}, Price: one}
		account.Orders.Rows = append(account.Orders.Rows, order)
		account.Trades.Rows = append(account.Trades.Rows, trade.TradeRow{Trade: trade.Trade{OrderID: id, Ref: ref, Product: market.ProductMIS, Side: trade.Buy, Quantity: one, Price: one}})
		account.Positions.Rows = append(account.Positions.Rows, desk.Position{Position: trade.Position{Ref: ref, Product: market.ProductMIS, Quantity: decimal.NewNullDecimal(one)}, Instrument: in})
		account.Holdings.Book.Rows = append(account.Holdings.Book.Rows, trade.Holding{Ref: ref, Product: market.ProductCNC, Quantity: decimal.NewNullDecimal(one)})
		account.GTTs.Rows = append(account.GTTs.Rows, trade.GTT{ID: id, Active: true, Ref: ref, Kind: trade.GTTSingle, Triggers: []decimal.Decimal{one}, Legs: []trade.GTTLeg{{Side: trade.Buy, Quantity: one, Product: market.ProductCNC}}})
		f.Prefs.Watchlists[0].Symbols = append(f.Prefs.Watchlists[0].Symbols, ref)
	}
	for i := from; i < from+300; i++ {
		strike := decimal.NewFromInt(int64(20000 + 50*i))
		leg := func(right market.Right) *desk.ChainLeg {
			return &desk.ChainLeg{Instrument: market.NewInstrument(market.Row{
				Symbol: fmt.Sprintf("NIFTY29DEC26%s%s", strike, right), Exchange: "NFO", Type: string(right), Strike: strike, Expiry: "29-DEC-26",
				LotSize: decimal.NewFromInt(65), TickSize: decimal.New(5, -2),
			})}
		}
		account.Chain.Rows = append(account.Chain.Rows, desk.ChainRow{Strike: strike, Call: leg(market.Call), Put: leg(market.Put)})
	}
	account.Chain.AtTheMoney = account.Chain.Rows[len(account.Chain.Rows)/2].Strike
	numbered(account)
}

// Whatever the size of the window, and with one pane or all of them: the keys for
// orders are about the row with the mark, and that row is on screen.
func TestOrderKeysAreAboutTheRowInView(t *testing.T) {
	tables := []PanelID{PanelWatchlist, PanelChain, PanelPositions, PanelHoldings, PanelOrders, PanelTrades, PanelGTTs}
	moves := []string{"up", "down", "down", "down", "pgup", "pgdown", "pgdown", "home", "end"}
	for _, at := range [][2]int{{80, 24}, {80, 60}, {109, 40}, {110, 32}, {120, 40}, {160, 33}, {200, 60}} {
		for _, zoomed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%dx%d zoomed %v", at[0], at[1], zoomed), func(t *testing.T) {
				t.Parallel()
				inRig(t, at[0], at[1], func(f *Frame) { manyRows(f, 20, 100) }, func(r *rig) {
					random := rand.New(rand.NewPCG(uint64(at[0]), uint64(at[1]))) //nolint:gosec // the same rows each time
					for _, id := range tables {
						r.m.goTo(slices.IndexFunc(Workspaces(), func(w Workspace) bool { return slices.Contains(w.Area.Panels(), id) }))
						r.m.setLayout(id, zoomed)
						r.do(func() { manyRows(&r.host.frame, 20, 100) })
						for range 25 {
							did := moves[random.IntN(len(moves))]
							switch random.IntN(5) {
							case 0: // rows come in above and go away below, or the other way round
								from := random.IntN(20)
								did = fmt.Sprint("rows from ", from)
								r.do(func() { manyRows(&r.host.frame, from, from+80) })
							case 1:
								did = "a smaller window and back"
								r.send(tea.WindowSizeMsg{Width: 80, Height: 24})
								r.send(tea.WindowSizeMsg{Width: at[0], Height: at[1]})
							default:
								r.send(keyMsg(did))
								r.wait(200 * time.Millisecond)
							}
							inView(t, r, id, did)
						}
					}
				})
			})
		}
	}
}

// inView checks the row that b and s would open a form for now.
func inView(t *testing.T, r *rig, id PanelID, after string) {
	t.Helper()
	marked := ""
	for line := range strings.Lines(r.screen()) {
		// Each pane has a frame, so the mark of the one with the keyboard stands after it.
		for _, part := range strings.FieldsFunc(line, func(c rune) bool { return c == '│' || c == '┃' }) {
			if strings.HasPrefix(strings.TrimLeft(part, " "), "> ") {
				marked += part + "\n"
			}
		}
	}
	ref, ok := r.m.selected()
	if !ok {
		return // no row is selected, and the keys say so
	}
	want := ref.Symbol
	if id == PanelChain {
		want = market.NewInstrument(market.Row{Symbol: ref.Symbol, Exchange: ref.Exchange}).Strike.String()
	}
	if ref.Exchange != "NSE" && id != PanelChain || !strings.Contains(strings.ReplaceAll(marked, ",", ""), want) {
		t.Fatalf("%s after %s: b would be about %s, and the marked rows are\n%s\n%s", id, after, ref.Symbol, marked, r.screen())
	}
}

// A pane that is alone on the screen from the start asks for its lines itself, and does
// not wait for the pane that is beside it in a large window.
func TestRunsAlone(t *testing.T) {
	for _, at := range [][2]int{{80, 24}, {120, 40}} {
		inRig(t, at[0], at[1], func(f *Frame) {
			f.Prefs.Workspace, f.Prefs.Layouts[7] = 7, prefs.Layout{Focus: string(PanelRuns), Zoomed: true}
			f.Desk.Strategies.Selected, f.Desk.Strategies.Runs, f.Desk.Strategies.Events = 0, nil, nil
		}, func(r *rig) {
			if ids := r.m.onScreen(); len(ids) != 1 || ids[0] != PanelRuns {
				t.Fatalf("on screen are %v", ids)
			}
			if got := r.m.needs.Strategy; got != 7 {
				t.Errorf("%v: the runs of strategy %d are asked for, want those of the first, 7", at, got)
			}
			// The one that was selected before stays.
			r.do(func() { r.host.frame.Desk.Strategies.Selected = 9 })
			if got := r.m.needs.Strategy; got != 9 {
				t.Errorf("%v: the runs of strategy %d are asked for, want 9", at, got)
			}
		})
	}
}

// Another window may remove the list while this one asks about it. The answer is about
// the list that was asked about, and not about the one that is on screen then.
func TestRemovingAListThatHasGone(t *testing.T) {
	lists := func(names ...string) (all []prefs.Watchlist) {
		for _, name := range names {
			all = append(all, prefs.Watchlist{Name: name, Symbols: []market.Ref{sampleStock}})
		}
		return all
	}
	names := func(r *rig) (all []string) {
		for _, list := range r.host.frame.Prefs.Watchlists {
			all = append(all, list.Name)
		}
		return all
	}
	inRig(t, 120, 40, func(f *Frame) { f.Prefs.Watchlists, f.Prefs.Watchlist = lists("One", "Two", "Three"), 2 }, func(r *rig) {
		r.tap("X")
		r.has(`Remove the list "Three"`)
		r.do(func() { r.host.frame.Prefs.Watchlists, r.host.frame.Prefs.Watchlist = lists("One", "Two"), 1 })
		r.tap("y")
		if got := names(r); !slices.Equal(got, []string{"One", "Two"}) {
			t.Errorf("the lists are %q", got)
		}
		r.tap("X", "y")
		if got := names(r); !slices.Equal(got, []string{"One"}) {
			t.Errorf("the lists are %q after a removal", got)
		}
	})
}
