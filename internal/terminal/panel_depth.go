package terminal

import (
	"strings"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

func init() {
	Register(Spec{ID: PanelDepth, Title: "Depth", New: func() Panel { return &depthPanel{} }})
}

// depthPanel shows the order book of Frame.Symbol, bids at the left and asks at the
// right, the best on top.
type depthPanel struct{ rows int } // how many levels are on screen

const (
	// depthFoot is how many lines are below the levels, with the empty one.
	depthFoot = 4
	// depthFirst is how many levels are worth more than those lines.
	depthFirst = 5
)

func (p *depthPanel) View(f Frame) string {
	p.rows = 0
	if f.Symbol == (market.Ref{}) {
		return sheetNote(f, "Find a symbol with / to see its order book.")
	}
	depth, price, in := f.Desk.Depth[f.Symbol], f.Desk.Prices[f.Symbol], sheetInstrument(f, f.Symbol)
	levels := max(len(depth.Bids), len(depth.Asks))
	if in.Kind == market.KindIndex {
		return sheetNote(f, "An index has no order book.")
	}
	if levels == 0 {
		return sheetNote(f, sentence(f.Nothing(depth.Read, "the server has no depth for this symbol")))
	}

	t := f.Theme
	half := (f.Width - 3) / 2
	quantity := func(q decimal.Decimal) string { return sheetQuantity(f.Symbol, q) }
	total := func(q decimal.NullDecimal) string {
		if !q.Valid {
			return Unknown
		}
		return quantity(q.Decimal)
	}
	// A price is next to the middle, and its quantity outside.
	line := func(bidQuantity, bid, ask, askQuantity string) string {
		outer := max(half/2, 1)
		return Right(bidQuantity, half-outer) + Right(bid, outer) + " | " + Right(ask, outer) + Right(askQuantity, half-outer)
	}
	p.rows = min(levels, max(f.Height-1-depthFoot, min(f.Height-1, depthFirst), 1))
	lines := []string{t.Dim.Render(line("BID QTY", "BID", "ASK", "ASK QTY"))}
	for i := range p.rows {
		var bidQuantity, bid, ask, askQuantity string
		if i < len(depth.Bids) {
			bid, bidQuantity = in.FormatPrice(depth.Bids[i].Price), quantity(depth.Bids[i].Quantity)
		}
		if i < len(depth.Asks) {
			ask, askQuantity = in.FormatPrice(depth.Asks[i].Price), quantity(depth.Asks[i].Quantity)
		}
		row := line(bidQuantity, bid, ask, askQuantity)
		if depth.Stale {
			row = t.Dim.Render(row)
		}
		lines = append(lines, row)
	}

	spread := Unknown
	if len(depth.Bids) > 0 && len(depth.Asks) > 0 {
		spread = in.FormatPrice(depth.Asks[0].Price.Sub(depth.Bids[0].Price))
	}
	volume := Unknown
	if price.Volume.Valid {
		volume = market.Lookup(f.Symbol.Exchange).FormatNumber(price.Volume.Decimal, 0)
	}
	interest := Unknown
	if price.OpenInterest.Valid {
		interest = market.Lookup(f.Symbol.Exchange).FormatNumber(price.OpenInterest.Decimal, 0)
	}
	facts := func(parts ...string) string {
		for i := 0; i < len(parts); i += 2 {
			parts[i] = t.Dim.Render(parts[i])
		}
		return strings.Join(parts, " ")
	}
	if len(lines)+depthFoot <= f.Height {
		lines = append(lines, "")
	}
	lines = append(lines,
		facts("spread", spread, " total bids", total(depth.TotalBids), " total asks", total(depth.TotalAsks)),
		facts("open", Price(in, price.Open), " high", Price(in, price.High), " low", Price(in, price.Low), " close before", Price(in, price.Close)),
		facts("volume", volume, " open interest", interest),
	)
	return Block(lines, f.Width, f.Height)
}

func (p *depthPanel) Caption(f Frame) string {
	if f.Symbol == (market.Ref{}) {
		return ""
	}
	text, depth := f.Symbol.Name(), f.Desk.Depth[f.Symbol]
	age := f.ageOf(f.Symbol, depth.At, depth.Stale)
	switch {
	case depth.Problem != "":
		text += "  " + f.Fresh(depth.Read)
	case age != "":
		text += "  " + age
	}
	return text
}

func (p *depthPanel) Needs(f Frame) desk.Needs {
	if f.Symbol == (market.Ref{}) {
		return desk.Needs{}
	}
	refs := []market.Ref{f.Symbol}
	needs := desk.Needs{Prices: refs, Details: refs}
	if sheetInstrument(f, f.Symbol).Kind != market.KindIndex {
		needs.Depth = refs
	}
	return needs
}

// Actions is empty: there is nothing here but prices to look at and to click.
func (p *depthPanel) Actions() []Action { return nil }

// Click on a price opens a ticket at that price: a buy at an ask, a sell at a bid.
func (p *depthPanel) Click(h Host, f Frame, x, y int) {
	half := (f.Width - 3) / 2
	depth := f.Desk.Depth[f.Symbol]
	side, levels := trade.Sell, depth.Bids
	switch {
	case x >= half+3:
		side, levels = trade.Buy, depth.Asks
	case x >= half:
		return
	}
	if row := y - 1; row >= 0 && row < p.rows && row < len(levels) {
		h.Ticket(ticket.Place{Order: trade.NewOrder{
			Ref: f.Symbol, Side: side, PriceType: trade.PriceLimit, Price: levels[row].Price, Product: market.Lookup(f.Symbol.Exchange).DefaultProduct(),
		}})
	}
}

// Wheel does nothing: all levels are on screen, or the pane is too small for them.
func (p *depthPanel) Wheel(Host, Frame, int) {}
