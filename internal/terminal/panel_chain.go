package terminal

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/marketcalls/openalgo-cli/internal/chart"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

func init() {
	Register(Spec{ID: PanelChain, Title: "Chain", New: func() Panel { return &chainPanel{right: market.Call} }})
}

// chainPanel is the option chain of one underlying: calls at the left, puts at the
// right, and one contract selected.
type chainPanel struct {
	of desk.ChainNeed // the chain that strike belongs to

	// The selected contract. A zero strike is the one at the money, which is filled
	// in once it is known. A strike that has left the chain leaves nothing selected:
	// the next order would otherwise be for another contract.
	strike decimal.Decimal
	right  market.Right
	at     int // where the strike was drawn last

	// middle keeps the selected strike in the middle of the pane, from when a chain opens
	// or the trader goes to the money until the next move.
	middle bool
	top    int // the first strike on screen
	line   int // on which line below the titles the selected strike is

	// What was drawn last, for the mouse and to see that strikes came or went.
	shown []desk.ChainRow // on screen
	first decimal.Decimal // the lowest strike of the chain
	count int             // of all strikes
	drawn []chainPlace
}

// chainPlace is where a column was drawn last, for the mouse.
type chainPlace struct {
	from, to int
	right    market.Right // "" for the strike
	title    string
}

// chainColumn is one column, once for the calls and once for the puts.
type chainColumn struct {
	title string
	write func(f Frame, leg *desk.ChainLeg) string
	// short writes it in fewer cells, for when there is no room for the whole number.
	short func(f Frame, leg *desk.ChainLeg) string
}

// The columns from the strike outwards. Those that do not fit are left out from the
// end.
var chainGreeks = []chainColumn{
	{title: "LAST", write: chainLast},
	{title: "DELTA", write: chainGreek(2, func(g trade.Greeks) decimal.NullDecimal { return g.Delta })},
	{title: "IV", write: chainGreek(1, func(g trade.Greeks) decimal.NullDecimal { return g.IV })},
	chainInterest,
	{title: "THETA", write: chainGreek(2, func(g trade.Greeks) decimal.NullDecimal { return g.Theta })},
	{title: "GAMMA", write: chainGreek(4, func(g trade.Greeks) decimal.NullDecimal { return g.Gamma })},
	{title: "VEGA", write: chainGreek(2, func(g trade.Greeks) decimal.NullDecimal { return g.Vega })},
}

const (
	chainBid  = "BID"
	chainAsk  = "ASK"
	chainLots = "LOTS" // what is held
)

// How many strikes the keys can show on each side of the money, and by how many they
// change that. After the most come all that there are.
const (
	chainFewest = 5
	chainMost   = 50
	chainStep   = 5
)

// chainOld is the age from which open interest and Greeks are shown as a warning.
const chainOld = 2 * time.Minute

var chainQuotes = []chainColumn{
	{title: "LAST", write: chainLast},
	{title: chainBid, write: func(f Frame, leg *desk.ChainLeg) string {
		return Price(leg.Instrument, f.Desk.Prices[leg.Instrument.Ref].Bid)
	}},
	{title: chainAsk, write: func(f Frame, leg *desk.ChainLeg) string {
		return Price(leg.Instrument, f.Desk.Prices[leg.Instrument.Ref].Ask)
	}},
	chainInterest,
	chainCount("VOLUME", func(f Frame, leg *desk.ChainLeg) decimal.NullDecimal { return f.Desk.Prices[leg.Instrument.Ref].Volume }),
}

var chainInterest = chainCount("OI", func(f Frame, leg *desk.ChainLeg) decimal.NullDecimal {
	if leg.Far {
		return f.Desk.Prices[leg.Instrument.Ref].OpenInterest
	}
	return leg.Greeks.OpenInterest
})

func chainLast(f Frame, leg *desk.ChainLeg) string {
	return Price(leg.Instrument, f.Desk.Prices[leg.Instrument.Ref].Last)
}

// chainCount is a column with a number of contracts.
func chainCount(title string, of func(Frame, *desk.ChainLeg) decimal.NullDecimal) chainColumn {
	written := func(write func(*desk.ChainLeg, decimal.Decimal) string) func(Frame, *desk.ChainLeg) string {
		return func(f Frame, leg *desk.ChainLeg) string {
			if value := of(f, leg); value.Valid {
				return write(leg, value.Decimal)
			}
			return Unknown
		}
	}
	return chainColumn{
		title: title,
		write: written(func(leg *desk.ChainLeg, n decimal.Decimal) string {
			return market.Lookup(leg.Instrument.Exchange).FormatNumber(n, 0)
		}),
		short: written(func(_ *desk.ChainLeg, n decimal.Decimal) string { return chart.Compact(n) }),
	}
}

// chainNets adds up what is held of each contract in all products. The positions in one can
// add up to zero: that is not the same as having none, which has no entry.
func chainNets(f Frame) map[market.Ref]decimal.NullDecimal {
	nets := map[market.Ref]decimal.NullDecimal{}
	for _, row := range f.Desk.Positions.Rows {
		if positionsOpen(row) {
			net, held := nets[row.Ref]
			net.Valid = row.Quantity.Valid && (net.Valid || !held)
			net.Decimal = net.Decimal.Add(row.Quantity.Decimal)
			nets[row.Ref] = net
		}
	}
	return nets
}

// chainHeld writes how many lots are held of a contract, such as "+2" or "-1", and what
// says so in one cell: L for long and S for short. Both are "" when none is held.
func chainHeld(f Frame, nets map[market.Ref]decimal.NullDecimal, leg *desk.ChainLeg) (lots, letter string) {
	if leg == nil {
		return "", ""
	}
	net, held := nets[leg.Instrument.Ref]
	if !held {
		return "", ""
	}
	letter = "?" // held, and how many is private or not known
	lots = f.Held(net, func(q decimal.Decimal) string {
		sign := ""
		switch q.Sign() {
		case 0:
			letter = "0"
			return letter
		case 1:
			letter, sign = "L", "+"
		case -1:
			letter, sign = "S", "-"
		}
		if lot := leg.Instrument.LotSize; lot.IsPositive() {
			if n := q.Abs().DivRound(lot, 2); n.IsPositive() {
				return sign + sheetQuantity(leg.Instrument.Ref, n)
			}
		}
		return letter
	})
	return lots, letter
}

func chainGreek(places int32, of func(trade.Greeks) decimal.NullDecimal) func(Frame, *desk.ChainLeg) string {
	return func(_ Frame, leg *desk.ChainLeg) string {
		value := of(leg.Greeks)
		if !value.Valid {
			return Unknown
		}
		return value.Decimal.StringFixed(places)
	}
}

// chainNeed names the chain to read.
func chainNeed(f Frame) desk.ChainNeed {
	chain := f.Prefs.Chain
	return desk.ChainNeed{Underlying: chain.Underlying, Expiry: chain.Expiry, Strikes: chain.Strikes, All: chain.All}
}

// need is chainNeed. Another underlying or expiry begins at the money, and a click is not
// about what is still on screen of the one before.
func (p *chainPanel) need(f Frame) desk.ChainNeed {
	need := chainNeed(f)
	if p.of.Underlying != need.Underlying || p.of.Expiry != need.Expiry {
		p.toMoney()
		p.shown = nil
	}
	p.of = need
	return need
}

func (p *chainPanel) toMoney() { p.strike, p.middle = decimal.Zero, true }

// chain returns the chain that belongs on screen, and an empty one while the desk
// still has another.
func (p *chainPanel) chain(f Frame) desk.Chain {
	need, chain := p.need(f), f.Desk.Chain
	if chain == nil || chain.Need.Underlying != need.Underlying || chain.Need.Expiry != need.Expiry {
		return desk.Chain{Read: desk.Read{Busy: true}}
	}
	return *chain
}

// row returns where the selected strike is, or -1. It selects the one at the money
// when none was selected.
func (p *chainPanel) row(chain desk.Chain) int {
	if p.strike.IsZero() {
		p.strike = chain.AtTheMoney
	}
	at := slices.IndexFunc(chain.Rows, func(r desk.ChainRow) bool { return r.Strike.Equal(p.strike) })
	if at >= 0 {
		p.at = at
	}
	return at
}

func chainLeg(row desk.ChainRow, right market.Right) *desk.ChainLeg {
	if right == market.Put {
		return row.Put
	}
	return row.Call
}

// picked returns the selected contract, or nil.
func (p *chainPanel) picked(f Frame) *desk.ChainLeg {
	chain := p.chain(f)
	if at := p.row(chain); at >= 0 {
		return chainLeg(chain.Rows[at], p.right)
	}
	return nil
}

func (p *chainPanel) Selected(f Frame) market.Ref {
	if leg := p.picked(f); leg != nil {
		return leg.Instrument.Ref
	}
	return market.Ref{}
}

// HasRows is true as soon as there is an underlying. While its chain is read no contract is
// selected, and a ticket must not open for one of the chain before.
func (*chainPanel) HasRows(f Frame) bool { return f.Prefs.Chain.Underlying != (market.Ref{}) }

// Needs names the prices of the strikes on screen and a few beside them.
func (p *chainPanel) Needs(f Frame) desk.Needs {
	need := p.need(f)
	if need.Underlying == (market.Ref{}) {
		return desk.Needs{}
	}
	needs := desk.Needs{Chain: &need}
	chain := p.chain(f)
	const beside = 3
	from, to := max(p.top-beside, 0), min(p.top+p.room(f, chain)+beside, len(chain.Rows))
	for _, row := range chain.Rows[min(from, to):to] {
		for _, leg := range []*desk.ChainLeg{row.Call, row.Put} {
			if leg != nil {
				needs.Prices = append(needs.Prices, leg.Instrument.Ref)
			}
		}
	}
	if chain.Reference != (market.Ref{}) {
		needs.Prices = append(needs.Prices, chain.Reference)
	}
	return needs
}

func (p *chainPanel) Caption(f Frame) string {
	chain := p.chain(f)
	if p.of.Underlying == (market.Ref{}) {
		return ""
	}
	text := p.of.Underlying.Name() // another exchange can list contracts with the same symbols
	if chain.Expiry.IsZero() {
		return text + "  " + f.Fresh(chain.Read)
	}
	today := market.DateOf(f.Now, market.Lookup(p.of.Underlying.Exchange).Location)
	text += "  " + chain.Expiry.Compact() + "  " + chainDays(today, chain.Expiry) + "  " + chainShown(f, chain)
	if chain.Problem != "" {
		text += "  " + f.Fresh(chain.Read)
	}
	return text
}

// chainShown says how many strikes there are, and what is still missing.
func chainShown(f Frame, chain desk.Chain) string {
	if f.Prefs.Chain.All {
		return chainAll(f, chain)
	}
	each := f.Prefs.Chain.Strikes
	if chain.Width > 0 && chain.Width < each {
		return fmt.Sprintf("%d of %d each side", chain.Width, each)
	}
	return fmt.Sprintf("%d each side", each)
}

// chainAll is the same when all strikes are wanted. It never says "all" about a list that
// may lack some, and never promises Greeks that are not read.
func chainAll(f Frame, chain desk.Chain) string {
	if chain.Listed == 0 {
		switch {
		case chain.Names.Problem != "":
			return "no list of strikes: " + Flat(chain.Names.Problem)
		case chain.Names.At.IsZero():
			return "all strikes, reading"
		}
		return "the server lists no strikes"
	}
	text := fmt.Sprintf("all %d strikes", len(chain.Rows))
	if chain.Incomplete {
		text = fmt.Sprintf("%d strikes, maybe not all", len(chain.Rows))
	}
	switch {
	case !f.Prefs.Chain.Greeks:
	case chain.Width == 0:
		text += ", no Greeks"
	default:
		text += fmt.Sprintf(", Greeks for %d each side", chain.Width)
	}
	return text
}

// chainNote is a line of the pane with what the title says about all strikes. The title is
// cut in a small window, and nothing else tells the trader that strikes may be missing,
// where the Greeks end, or why the figures are old. It is "" when there is nothing to say.
func chainNote(f Frame, chain desk.Chain) string {
	unlisted := chain.Listed == 0 && (chain.Names.Problem != "" || !chain.Names.At.IsZero())
	missing := chain.Incomplete || unlisted
	failed, room := "", f.Width-sheetMargin
	if chain.Problem != "" && len(chain.Rows) > 0 {
		failed = f.Fresh(chain.Read)
	}
	if !f.Prefs.Chain.All || !missing && !f.Prefs.Chain.Greeks {
		if failed == "" {
			return ""
		}
		return f.Theme.Warn.Render(strings.Repeat(" ", sheetMargin) + Left(failed, room))
	}
	text, tone := chainAll(f, chain), f.Theme.Dim
	if failed != "" {
		text, missing = text+", "+failed, true
	}
	if missing {
		tone = f.Theme.Warn
	}
	if _, rest, _ := strings.Cut(text, ", "); chain.Incomplete && lipgloss.Width(text) > room {
		text = rest // the title begins with their number
	}
	return tone.Render(strings.Repeat(" ", sheetMargin) + Left(text, room))
}

// chainDays counts the days from one date to another in words.
func chainDays(from, to market.Date) string {
	days := 0
	for from.Before(to) && days < 1000 {
		from = from.AddDays(1)
		days++
	}
	switch days {
	case 0:
		return "expires today"
	case 1:
		return "1 day"
	}
	return fmt.Sprintf("%d days", days)
}

const whyChoose = "choose a contract first"

func (p *chainPanel) Actions() []Action {
	contract := func(f Frame) (bool, string) {
		if p.picked(f) == nil {
			return false, whyChoose
		}
		return true, ""
	}
	tradable := func(f Frame) (bool, string) {
		leg := p.picked(f)
		if leg == nil {
			return contract(f)
		}
		if err := leg.Instrument.Tradable(); err != nil {
			return false, err.Error()
		}
		return true, ""
	}
	expiries := func(f Frame) (bool, string) {
		return len(p.chain(f).Expiries) > 1, "there is no other expiry"
	}
	add := func(side trade.Side) func(Host, Frame) {
		return func(h Host, f Frame) {
			in := p.picked(f).Instrument
			h.AddLeg(ticket.Place{Order: trade.NewOrder{
				Ref: in.Ref, Side: side, PriceType: trade.PriceMarket, Product: market.Lookup(in.Exchange).DefaultProduct(), Quantity: in.LotSize,
			}})
		}
	}
	strikes := func(by int) func(Host, Frame) {
		return func(h Host, _ Frame) {
			_ = h.Prefs().Update(func(p *prefs.Prefs) error {
				switch chain := &p.Chain; {
				case chain.All: // only "[" gets here
					chain.All, chain.Strikes = false, chainMost
				case by > 0 && chain.Strikes >= chainMost:
					chain.All, chain.Strikes = true, chainMost
				default:
					chain.Strikes = min(max(chain.Strikes+by, chainFewest), chainMost)
				}
				return nil
			})
		}
	}
	fewer := func(f Frame) (bool, string) {
		return f.Prefs.Chain.All || f.Prefs.Chain.Strikes > chainFewest, fmt.Sprintf("%d strikes on each side is the least", chainFewest)
	}
	more := func(f Frame) (bool, string) { return !f.Prefs.Chain.All, "all strikes are shown" }
	actions := []Action{
		{ID: "chain.leg-buy", Name: "Add a leg to the basket that buys one lot", Short: "buy leg", Keys: []string{"l"}, Ready: tradable, Run: add(trade.Buy)},
		{ID: "chain.leg-sell", Name: "Add a leg to the basket that sells one lot", Short: "sell leg", Keys: []string{"L"}, Ready: tradable, Run: add(trade.Sell)},
		{ID: "chain.expiry-next", Name: "Go to the next expiry", Short: "expiry", Keys: []string{"e"}, Ready: expiries, Run: func(h Host, f Frame) { p.turn(h, f, 1) }},
		{ID: "chain.fewer", Name: "Show fewer strikes on each side of the money", Keys: []string{"["}, Ready: fewer, Run: strikes(-chainStep)},
		{ID: "chain.more", Name: "Show more strikes on each side, up to all", Short: "strikes", Other: "[", Keys: []string{"]"}, Ready: more, Run: strikes(chainStep)},
		{ID: "chain.expiry-previous", Name: "Go to the expiry before", Keys: []string{"E"}, Ready: expiries, Run: func(h Host, f Frame) { p.turn(h, f, -1) }},
		{ID: "chain.expiry", Name: "Choose the expiry", Ready: expiries, Run: p.chooseExpiry},
		{ID: "chain.greeks", Name: "Show Greeks, or bid and ask", Short: "Greeks", Keys: []string{"g"}, Run: func(h Host, _ Frame) {
			_ = h.Prefs().Update(func(p *prefs.Prefs) error { p.Chain.Greeks = !p.Chain.Greeks; return nil })
		}},
		{ID: "chain.underlying", Name: "Choose the underlying", Short: "underlying", Keys: []string{"u"}, Run: chainFind},
		{ID: "chain.select", Name: "Show this contract in charts and depth", Short: "chart", Keys: []string{enterKey}, Ready: contract, Run: func(h Host, f Frame) { h.Select(p.Selected(f)) }},
		{ID: "chain.call", Name: "Go to the call of this strike", Keys: []string{"left"}, Run: func(Host, Frame) { p.right = market.Call }},
		{ID: "chain.put", Name: "Go to the put of this strike", Keys: []string{"right"}, Run: func(Host, Frame) { p.right = market.Put }},
		{ID: "chain.money", Name: "Go back to the money", Keys: []string{"m"}, Run: func(Host, Frame) { p.toMoney() }},
	}
	return append(actions, sheetActions(PanelChain, p.move)...)
}

// turn goes to another expiry, and stops at the ends.
func (p *chainPanel) turn(h Host, f Frame, by int) {
	chain := p.chain(f)
	at := slices.Index(chain.Expiries, chain.Expiry)
	chainShow(h, chain, min(max(at+by, 0), len(chain.Expiries)-1))
}

// chainShow goes to an expiry, and keeps it for the next start.
func chainShow(h Host, chain desk.Chain, at int) {
	if expiry := chain.Expiries[at]; expiry != chain.Expiry {
		_ = h.Prefs().Update(func(p *prefs.Prefs) error {
			if p.Chain.Underlying == chain.Need.Underlying {
				p.Chain.Expiry = expiry
			}
			return nil
		})
	}
}

func (p *chainPanel) chooseExpiry(h Host, f Frame) {
	chain := p.chain(f)
	names := make([]string, len(chain.Expiries))
	for i, expiry := range chain.Expiries {
		names[i] = expiry.Compact()
	}
	h.Choose("Expiry", names, slices.Index(chain.Expiries, chain.Expiry), func(h Host, i int) { chainShow(h, chain, i) })
}

func chainFind(h Host, _ Frame) {
	h.Find("Option chain of", FindOptions, func(h Host, found desk.SearchResult) {
		_ = h.Prefs().Update(func(p *prefs.Prefs) error { p.Chain.Show(found.Ref); return nil })
	})
}

// move selects another strike. When the selected one has gone, it goes on from where
// that was.
func (p *chainPanel) move(f Frame, by int) {
	chain := p.chain(f)
	if len(chain.Rows) == 0 {
		return
	}
	at := p.row(chain)
	if at < 0 {
		at = p.at
		if by > 0 {
			at--
		}
	}
	p.at = min(max(at+by, 0), len(chain.Rows)-1)
	p.strike, p.middle = chain.Rows[p.at].Strike, false
	p.line += p.at - at
}

func (p *chainPanel) Wheel(_ Host, f Frame, lines int) { p.move(f, lines) }

// Click selects a contract. A click on the bid or the ask of the contract that is
// selected already opens a ticket at that price. It is about the strike that was drawn
// there: the chain can have other rows by now.
func (p *chainPanel) Click(h Host, f Frame, x, y int) {
	p.need(f)
	line := y - chainHead
	if line < 0 || line >= len(p.shown) {
		return
	}
	i := slices.IndexFunc(p.drawn, func(place chainPlace) bool { return x >= place.from && x < place.to })
	if i < 0 {
		return
	}
	place, row := p.drawn[i], p.shown[line]
	again := row.Strike.Equal(p.strike) && place.right == p.right
	p.strike, p.at, p.line, p.middle = row.Strike, p.top+line, line, false
	if place.right != "" {
		p.right = place.right
	}
	leg := chainLeg(row, p.right)
	if !again || leg == nil {
		return
	}
	price := f.Desk.Prices[leg.Instrument.Ref]
	order := trade.NewOrder{Ref: leg.Instrument.Ref, PriceType: trade.PriceLimit, Product: market.Lookup(leg.Instrument.Exchange).DefaultProduct()}
	switch place.title {
	case chainBid:
		order.Side, order.Price = trade.Sell, price.Bid
	case chainAsk:
		order.Side, order.Price = trade.Buy, price.Ask
	}
	if order.Price.IsPositive() {
		if price.Stale {
			order.Price = decimal.Zero // the trader enters one, and not one from minutes ago
		}
		h.Ticket(ticket.Place{Order: order})
	}
}

const (
	chainHead = 2 // the lines above the strikes
	chainFoot = 2 // and those below without a chainNote, when there is room for them
)

// room is how many strikes fit on the screen.
func (p *chainPanel) room(f Frame, chain desk.Chain) int {
	foot := chainFoot
	if chainNote(f, chain) != "" {
		foot++
	}
	if f.Height < chainHead+foot+3 {
		return max(f.Height-chainHead, 0)
	}
	return f.Height - chainHead - foot
}

func (p *chainPanel) View(f Frame) string {
	p.drawn, p.shown = nil, nil
	chain := p.chain(f)
	switch {
	case p.of.Underlying == (market.Ref{}):
		return sheetNote(f, "Press u to choose an underlying. Its options are shown here.")
	case len(chain.Rows) == 0:
		return sheetNote(f, f.Nothing(chain.Read, "There are no options here."))
	}
	picked, room := p.row(chain), p.room(f, chain)
	if picked < 0 && p.strike.IsZero() { // the money is not known yet
		p.at = len(chain.Rows) / 2
	}
	at := min(p.at, len(chain.Rows)-1)
	switch first := chain.Rows[0].Strike; {
	case p.middle:
		p.top = at - room/2
	case !first.Equal(p.first) || len(chain.Rows) != p.count: // the selected strike stays on its line
		p.top = at - p.line
	}
	p.top = min(p.top, at, max(len(chain.Rows)-room, 0))
	p.top = max(p.top, at-room+1, 0)
	rows := chain.Rows[p.top:min(p.top+room, len(chain.Rows))]
	p.line, p.shown, p.first, p.count = at-p.top, rows, chain.Rows[0].Strike, len(chain.Rows)

	nets := chainNets(f)
	sheet := p.write(f, chain, rows, nets)
	lines := sheet.head(f)
	for i := range rows {
		lines = append(lines, sheet.line(f, i, p.top+i == picked, p.right))
	}
	p.drawn = sheet.places()
	for len(lines) < chainHead+room {
		lines = append(lines, "")
	}
	return Block(append(lines, p.foot(f, chain, nets)...), f.Width, f.Height)
}

// foot says what is missing in the list, what is selected, and how old the figures are.
func (p *chainPanel) foot(f Frame, chain desk.Chain, nets map[market.Ref]decimal.NullDecimal) []string {
	contract := "Nothing is selected. Use up and down, or m for the money."
	leg := p.picked(f)
	if leg != nil {
		price := f.Desk.Prices[leg.Instrument.Ref]
		contract = fmt.Sprintf("%s  bid %s  ask %s", Flat(leg.Instrument.Symbol), Price(leg.Instrument, price.Bid), Price(leg.Instrument, price.Ask))
		if age := f.ageOf(leg.Instrument.Ref, price.At, price.Stale); age != "" {
			contract += "  " + age
		}
		if lots, _ := chainHeld(f, nets, leg); lots != "" {
			contract += "  held " + lots + " lots"
		}
		if leg.Far && f.Prefs.Chain.Greeks {
			contract += "  no Greeks"
			if chain.Width > 0 {
				contract += fmt.Sprintf(": read up to %d strikes from the money", chain.Width)
			}
		}
		if leg.Greeks.Note != "" && f.Prefs.Chain.Greeks && !f.Private {
			contract += "  no Greeks: " + Flat(leg.Greeks.Note)
		}
	}
	lines := []string{f.Theme.Bold.Render(Left("  "+contract, f.Width)), chainMoney(f, chain, leg)}
	if note := chainNote(f, chain); note != "" {
		return append([]string{note}, lines...)
	}
	return lines
}

// chainMoney is the line with the price of the underlying and the age of the open
// interest, in the color of a warning once it has been read long ago: while a ticket is
// open, nothing beyond the money is read. That of a contract far from the money came with
// its own quote. Where there is no room for all of it, the words give way and never the
// price.
func chainMoney(f Frame, chain desk.Chain, picked *desk.ChainLeg) string {
	price, words := "at the money: not known", []string{""}
	if last := f.Desk.Prices[chain.Reference]; chain.AtTheMoney.IsPositive() && last.Last.IsPositive() {
		price = Flat(chain.Reference.Symbol) + " " + Price(sheetInstrument(f, chain.Reference), last.Last)
		if last.Stale {
			price += " from " + Age(f.Now.Sub(last.At)) + " ago"
		}
		words = []string{"* at the money, ", "* money, ", "* "}
	}
	read, far := chain.At, picked != nil && picked.Far
	if far {
		read = f.Desk.Prices[picked.Instrument.Ref].InterestAt
	}
	ages, tone := []string{"OI not known"}, f.Theme.Dim
	if !read.IsZero() {
		age := f.Now.Sub(read)
		ages = []string{"OI from " + Age(age) + " ago", "OI " + Age(age)}
		if age >= chainOld {
			tone = f.Theme.Warn
		}
	}
	between := func(money, age string) string {
		return f.Theme.Dim.Render(Left(money, f.Width-lipgloss.Width(age))) + tone.Render(age)
	}
	money := func(words string) string { return strings.Repeat(" ", sheetMargin) + words + price }
	if f.Prefs.Chain.Greeks && !far {
		if all := "Greeks and " + ages[0]; lipgloss.Width(money(words[0])+all) < f.Width {
			return between(money(words[0]), all)
		}
	}
	for _, age := range ages {
		for _, word := range words {
			if lipgloss.Width(money(word)+age) < f.Width {
				return between(money(word), age)
			}
		}
	}
	return f.Theme.Dim.Render(Left(money(words[len(words)-1]), f.Width))
}

// chainSheet is the part of the chain on screen as text.
type chainSheet struct {
	columns []chainColumn
	widths  []int
	strikes []string
	calls   [][]string // a nil row has no such contract
	puts    [][]string
	stale   [][2]bool // the last price of the call and of the put is old
	money   []bool
	held    [][2]string // what is held of the call and of the put
	mark    int         // the width of its lots, or 0 for a letter in place of the bar
	strike  int         // the width of the strikes
	side    int         // the width of all columns of one side
}

// write formats the rows, with what is held beside the strike. When there is no room for
// the lots, a letter takes the place of the bar there, so that no column has to go.
func (p *chainPanel) write(f Frame, chain desk.Chain, rows []desk.ChainRow, nets map[market.Ref]decimal.NullDecimal) chainSheet {
	width := 0
	for _, row := range chain.Rows { // all of them, so that no column moves with the rows
		for _, leg := range []*desk.ChainLeg{row.Call, row.Put} {
			lots, _ := chainHeld(f, nets, leg)
			width = max(width, lipgloss.Width(lots))
		}
	}
	s := p.fit(f, chain, rows, 0)
	if width > 0 {
		with := p.fit(f, chain, rows, width)
		used := 2*(sheetMargin+with.side+with.mark) + with.strike + len("| *|")
		if len(with.columns) == len(s.columns) && used <= f.Width {
			s = with
		}
	}
	for i, row := range rows {
		for side, leg := range []*desk.ChainLeg{row.Call, row.Put} {
			lots, letter := chainHeld(f, nets, leg)
			if s.mark == 0 {
				lots = letter
			}
			s.held[i][side] = lots
		}
	}
	return s
}

// fit formats the rows with room for the lots held, and leaves out the columns that do
// not fit.
func (p *chainPanel) fit(f Frame, chain desk.Chain, rows []desk.ChainRow, mark int) chainSheet {
	s := chainSheet{columns: chainQuotes, strike: len("STRIKE"), mark: mark, held: make([][2]string, len(rows))}
	if f.Prefs.Chain.Greeks {
		s.columns = chainGreeks
	}
	for _, row := range rows {
		strike := chainStrike(p.of.Underlying.Exchange, row.Strike)
		s.strike = max(s.strike, lipgloss.Width(strike))
		s.strikes = append(s.strikes, strike)
		s.money = append(s.money, row.Strike.Equal(chain.AtTheMoney))
	}
	room := (f.Width-2*sheetMargin-s.strike-len("| *|"))/2 - mark
	s.widths = make([]int, len(s.columns))
	s.calls, s.puts = make([][]string, len(rows)), make([][]string, len(rows))
	for i, column := range s.columns {
		calls, puts, width := column.cells(f, rows, column.write)
		if s.side+width+1 > room && column.short != nil {
			calls, puts, width = column.cells(f, rows, column.short)
		}
		s.widths[i] = width
		if i > 0 && s.side+width+1 > room {
			s.columns, s.widths = s.columns[:i], s.widths[:i]
			break
		}
		s.side += s.widths[i] + 1
		for j := range rows {
			s.calls[j], s.puts[j] = append(s.calls[j], calls[j]), append(s.puts[j], puts[j])
		}
	}
	for _, row := range rows {
		stale := func(leg *desk.ChainLeg) bool { return leg != nil && f.Desk.Prices[leg.Instrument.Ref].Stale }
		s.stale = append(s.stale, [2]bool{stale(row.Call), stale(row.Put)})
	}
	return s
}

// cells writes the column for both sides, and says how wide it is then.
func (c chainColumn) cells(f Frame, rows []desk.ChainRow, write func(Frame, *desk.ChainLeg) string) (calls, puts []string, width int) {
	cell := func(leg *desk.ChainLeg) string {
		if leg == nil {
			return ""
		}
		text := write(f, leg)
		width = max(width, lipgloss.Width(text))
		return text
	}
	width = len(c.title)
	for _, row := range rows {
		calls, puts = append(calls, cell(row.Call)), append(puts, cell(row.Put))
	}
	return calls, puts, width
}

// chainStrike writes a strike with only the decimals it has.
func chainStrike(exchange string, strike decimal.Decimal) string {
	return market.Lookup(exchange).FormatNumber(strike, sheetPlaces(strike))
}

// call writes the cells of a call, which are mirrored: the last price is next to the
// strike.
func (s chainSheet) call(cells []string) string {
	var text strings.Builder
	for i := len(cells) - 1; i >= 0; i-- {
		text.WriteString(Right(cells[i], s.widths[i]) + " ")
	}
	return text.String()
}

func (s chainSheet) put(cells []string) string {
	var text strings.Builder
	for i, cell := range cells {
		text.WriteString(" " + Right(cell, s.widths[i]))
	}
	return text.String()
}

func (s chainSheet) head(f Frame) []string {
	titles := make([]string, len(s.columns))
	for i, column := range s.columns {
		titles[i] = column.title
	}
	middle := strings.Repeat(" ", s.strike+len("| *|"))
	held := chainLots
	if s.mark < len(held) {
		held = ""
	}
	return []string{
		f.Theme.Bold.Render("  " + strings.Repeat(" ", max(s.side+s.mark-len("CALLS "), 0)) + "CALLS " + middle + " PUTS"),
		f.Theme.Dim.Render("  " + s.call(titles) + Right(held, s.mark) + "| " + Right("STRIKE", s.strike) + " |" + Left(held, s.mark) + s.put(titles)),
	}
}

// line draws one strike. The mark is on the side of the selected contract, and only
// that side has the color of the selection.
func (s chainSheet) line(f Frame, i int, picked bool, right market.Right) string {
	side := func(text string, chosen, stale bool) string {
		switch {
		case chosen:
			return sheetGround(f).Render(text)
		case stale:
			return f.Theme.Dim.Render(text)
		}
		return text
	}
	call, put := picked && right == market.Call, picked && right == market.Put
	marks := map[bool][2]string{false: {"  ", "  "}, true: {"> ", " <"}}
	strike, star := Right(s.strikes[i], s.strike), " "
	if s.money[i] {
		strike, star = f.Theme.Money.Render(strike+"*"), ""
	}
	held, bars := s.held[i], [2]string{"|", "|"}
	if s.mark == 0 {
		for side, letter := range held {
			if letter != "" {
				bars[side] = f.Theme.Bold.Render(letter)
			}
		}
		held = [2]string{}
	}
	return side(marks[call][0]+s.call(s.calls[i])+Right(held[0], s.mark), call, s.stale[i][0]) + bars[0] + " " + strike + star + bars[1] +
		side(Left(held[1], s.mark)+s.put(s.puts[i])+marks[put][1], put, s.stale[i][1])
}

// places says where the columns are.
func (s chainSheet) places() []chainPlace {
	var places []chainPlace
	x := sheetMargin
	add := func(width int, right market.Right, title string) {
		places = append(places, chainPlace{x, x + width, right, title})
		x += width
	}
	for i := len(s.columns) - 1; i >= 0; i-- {
		add(s.widths[i]+1, market.Call, s.columns[i].title)
	}
	add(s.mark, market.Call, chainLots)
	add(s.strike+len("| *|"), "", "")
	add(s.mark, market.Put, chainLots)
	for i, column := range s.columns {
		add(s.widths[i]+1, market.Put, column.title)
	}
	return places
}
