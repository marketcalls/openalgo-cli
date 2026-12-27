package terminal

import (
	"fmt"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

func init() {
	Register(Spec{ID: PanelReview, Title: "Review", New: func() Panel { return &reviewPanel{} }, Overlay: true, Width: 74, Height: 20})
}

// reviewPanel shows ticket.Snapshot.Review and has the only key that sends. It is
// the last thing between the trader and an order, so it shows everything that is
// sent, and Enter works only after all of it was on screen.
type reviewPanel struct {
	id   uint64 // the review that top and seen are about
	top  int
	last int             // the largest top at the newest drawing
	seen map[string]bool // the marks of the lines that were on screen
}

// reviewLine is one line of the part that scrolls. A mark names something that must
// have been read before Enter works, and is on its last line.
type reviewLine struct {
	text string
	mark string
}

// Take shows the review that the shell has started.
func (p *reviewPanel) Take(Host, Frame, ticket.Request) { *p = reviewPanel{} }

// Needs asks for what the review compares the order with.
func (p *reviewPanel) Needs(f Frame) desk.Needs {
	if f.Tickets.Review == nil {
		return desk.Needs{}
	}
	refs := ticket.Contracts(f.Tickets.Review.Request)
	if _, all := f.Tickets.Review.Request.(ticket.CancelAll); all {
		return desk.Needs{Details: refs, Closely: true} // the orders go, whatever the price
	}
	return desk.Needs{Prices: refs, Details: refs, Closely: true}
}

func (p *reviewPanel) Actions() []Action {
	scroll := func(by func(f Frame) int) func(Host, Frame) {
		return func(_ Host, f Frame) { p.scroll(by(f)) }
	}
	page := func(f Frame) int { return max(f.Height-6, 1) }
	return []Action{
		{
			ID: "review.send", Name: "Send exactly what the review shows", Keys: []string{enterKey}, Sends: true,
			Ready: p.ready, Run: reviewSend,
		},
		{
			ID: "review.accept", Name: "Accept the warning that asks for it", Keys: []string{"y"},
			Ready: func(f Frame) (bool, string) {
				if p.unaccepted(f.Tickets.Review) == nil {
					return false, "there is no warning on screen to accept"
				}
				return true, ""
			},
			Run: func(h Host, f Frame) {
				if w := p.unaccepted(f.Tickets.Review); w != nil {
					h.Tickets().Accept(f.Tickets.Review.ID, w.Kind)
				}
			},
		},
		{ID: "review.up", Name: "Scroll up", Keys: []string{"up"}, Run: scroll(func(Frame) int { return -1 })},
		{ID: "review.down", Name: "Scroll down", Keys: []string{"down"}, Run: scroll(func(Frame) int { return 1 })},
		{ID: "review.page-up", Name: "Scroll up one page", Keys: []string{"pgup"}, Run: scroll(func(f Frame) int { return -page(f) })},
		{ID: "review.page-down", Name: "Scroll down one page", Keys: []string{"pgdown"}, Run: scroll(page)},
	}
}

func (p *reviewPanel) scroll(by int) { p.top = min(max(p.top+by, 0), p.last) }

// Click does nothing: no click may be mistaken for a yes.
func (p *reviewPanel) Click(Host, Frame, int, int)      {}
func (p *reviewPanel) Wheel(_ Host, _ Frame, lines int) { p.scroll(lines) }

func reviewSend(h Host, f Frame) {
	if err := h.Tickets().Confirm(f.Tickets.Review.ID); err != nil {
		h.Say(ticket.LevelWarning, reviewSentence(reviewWhy(f.Tickets.Review.Request, err))+".")
		return
	}
	h.Close()
	h.Say(ticket.LevelNote, "") // the notice about this order takes the line
}

// ready says whether Enter may send. ticket.Tickets checks everything again but
// whether the order was on screen, which only this panel knows.
func (p *reviewPanel) ready(f Frame) (ok bool, why string) {
	r := f.Tickets.Review
	switch {
	case r == nil:
		return false, "there is nothing to send"
	case r.State == ticket.Blocked:
		return false, reviewWhy(r.Request, ticket.ErrBlocked)
	case r.Mode == trade.ModeUnknown || f.Desk.Server.Mode == trade.ModeUnknown:
		return false, ticket.ErrModeUnknown.Error()
	case f.Desk.Server.Mode != r.Mode:
		return false, ticket.ErrModeChanged.Error()
	case r.State != ticket.Ready:
		return false, reviewWhy(r.Request, ticket.ErrNotReady)
	case p.unread(f, r):
		return false, "scroll down first, there is more to read"
	case slices.ContainsFunc(r.Warnings, reviewMustAccept):
		return false, ticket.ErrNotAccepted.Error()
	case f.Now.Sub(r.ChangedAt) < ticket.Guard(r.Request):
		return false, reviewWhy(r.Request, ticket.ErrTooEarly)
	}
	return true, ""
}

func reviewMustAccept(w ticket.Warning) bool {
	return w.Level == ticket.LevelMustAccept && !w.Accepted
}

// unaccepted returns the first warning that waits for y and was on screen.
func (p *reviewPanel) unaccepted(r *ticket.Review) *ticket.Warning {
	if r == nil || r.ID != p.id {
		return nil
	}
	for i, w := range r.Warnings {
		if reviewMustAccept(w) && p.seen[string(w.Kind)] {
			return &r.Warnings[i]
		}
	}
	return nil
}

// unread reports whether part of the review was not on screen yet.
func (p *reviewPanel) unread(f Frame, r *ticket.Review) bool {
	return r.ID != p.id || slices.ContainsFunc(reviewBody(f, r), func(l reviewLine) bool { return l.mark != "" && !p.seen[l.mark] })
}

// View draws the mode, the question and what Enter does in fixed places, and what
// is sent between them. That part scrolls when there is no room for all of it.
func (p *reviewPanel) View(f Frame) string {
	r := f.Tickets.Review
	if r == nil {
		return sheetNote(f, "This review has ended. Nothing more is sent from here.")
	}
	if r.ID != p.id || p.seen == nil {
		*p = reviewPanel{id: r.ID, seen: map[string]bool{}}
	}

	head := []string{reviewBand(f, r)}
	if f.Height >= 8 {
		head = append(head, "", f.Theme.Bold.Render(reviewQuestion(f, r.Request)), "")
	}
	body := reviewBody(f, r)
	room := max(f.Height-len(head)-1, 0)
	p.last = max(len(body)-room, 0)
	p.scroll(0)
	lines := head
	for i := range room {
		if at := p.top + i; at < len(body) {
			lines = append(lines, body[at].text)
			if body[at].mark != "" {
				p.seen[body[at].mark] = true
			}
		} else {
			lines = append(lines, "")
		}
	}
	return Block(append(lines, p.foot(f, r)), f.Width, f.Height)
}

// foot says what Enter does now.
func (p *reviewPanel) foot(f Frame, r *ticket.Review) string {
	more := ""
	if p.top < p.last {
		more = f.Theme.Warn.Render(fmt.Sprintf("%d more lines: down", p.last-p.top))
	}
	back := "     " + f.Theme.Key.Render("esc") + " go back"
	if ok, why := p.ready(f); !ok {
		return Between(f.Theme.Warn.Render(reviewSentence(why))+back, more, f.Width)
	}
	what := "send"
	switch request := r.Request.(type) {
	case ticket.CancelAll:
		what = cancelAllDoes(request)
	case ticket.CloseAll:
		what = closeAllDoes(request)
	case ticket.StartStrategy:
		what = "start"
	case ticket.StopStrategy:
		what = "stop"
	case ticket.Cancel, ticket.CancelGTT:
		what = "cancel the order"
	}
	return Between(f.Theme.Key.Render(enterKey)+" "+what+", "+reviewModeName(reviewMode(r))+back, more, f.Width)
}

func reviewMode(r *ticket.Review) trade.Mode { return ticket.ModeOf(r.Request, r.Mode) }

func reviewRunName(run trade.RunMode) string { return reviewModeName(ticket.RunMode(run)) }

func reviewModeName(mode trade.Mode) string {
	if mode == trade.ModeUnknown {
		return "MODE UNKNOWN"
	}
	return strings.ToUpper(string(mode))
}

// reviewBand is the first line. It says the mode over the whole width, in the
// color of the mode, so that it cannot be taken for the other one.
func reviewBand(f Frame, r *ticket.Review) string {
	mode := reviewMode(r)
	style, text := f.Theme.Quiet, "it is not known whether real orders are sent"
	switch mode {
	case trade.ModeLive:
		style, text = f.Theme.Live, "real orders with real money"
	case trade.ModeSandbox:
		style, text = f.Theme.Sandbox, "sandbox mode, no real order is sent"
	}
	return style.Render(Left(" "+reviewModeName(mode)+"   "+text, f.Width))
}

func reviewQuestion(f Frame, request ticket.Request) string {
	switch r := request.(type) {
	case ticket.Modify:
		return "Change this order?"
	case ticket.Cancel:
		return "Cancel this order?"
	case ticket.CancelAll:
		return cancelAllQuestion(r)
	case ticket.CloseAll:
		return closeAllQuestion(r)
	case ticket.Close:
		if sheetInstrument(f, r.Position.Ref).Kind == market.KindSpot {
			return "Sell all of this coin?"
		}
		return "Close this whole position?"
	case ticket.PlaceBasket:
		return fmt.Sprintf("Send these %d orders together?", len(r.Legs))
	case ticket.PlaceSplit:
		return "Send this order in pieces?"
	case ticket.PlaceGTT:
		return "Leave this standing order at the broker?"
	case ticket.ModifyGTT:
		return "Change this standing order?"
	case ticket.CancelGTT:
		return "Cancel this standing order?"
	case ticket.StartStrategy:
		return "Start this strategy?"
	case ticket.StopStrategy:
		return "Stop this strategy and close what it holds?"
	}
	return "Send this order?"
}

// reviewBody is everything between the question and the keys: the order, why it
// cannot be sent, its cost, and the warnings.
func reviewBody(f Frame, r *ticket.Review) []reviewLine {
	body := reviewRequest(f, r.Request)
	if len(body) == 0 && len(r.Problems) == 0 {
		reading := "The order book is being read."
		if _, closes := r.Request.(ticket.CloseAll); closes {
			reading = "The order book and the position book are being read."
		}
		body = reviewText(f, "", reading, &f.Theme.Dim)
	}
	if len(r.Problems) > 0 {
		body = append(body, reviewLine{}, reviewLine{text: f.Theme.Alarm.Render(" THIS CANNOT BE SENT ")})
		for _, problem := range r.Problems {
			text := sheetProblem(f, problem)
			if basket, ok := r.Request.(ticket.PlaceBasket); ok && len(basket.Legs) > 1 {
				text = fmt.Sprintf("leg %d: %s", problem.Leg+1, text)
			}
			body = append(body, reviewText(f, "x ", text, &f.Theme.Warn)...)
		}
	}
	if cost := reviewCost(f, r); len(cost) > 0 {
		body = append(append(body, reviewLine{}), cost...)
	}
	if len(r.Warnings) > 0 {
		body = append(body, reviewLine{})
	}
	for _, w := range r.Warnings {
		sign, style, text := "- ", &f.Theme.Dim, sheetPublic(f, w.Text, w.Private, w.Hidden)
		switch {
		case w.Level == ticket.LevelWarning:
			sign, style = "! ", &f.Theme.Warn
		case w.Level == ticket.LevelMustAccept && w.Accepted:
			sign, style, text = "! ", &f.Theme.Warn, text+" [accepted]"
		case w.Level == ticket.LevelMustAccept:
			sign, style, text = "! ", &f.Theme.Alarm, text+" [press y to accept]"
		}
		lines := reviewText(f, sign, text, style)
		if w.Level > ticket.LevelNote {
			lines[len(lines)-1].mark = string(w.Kind)
		}
		body = append(body, lines...)
	}
	return reviewFold(body, f.Width)
}

// reviewFold continues what is too long in the next line, so that nothing of an
// order is ever cut.
func reviewFold(body []reviewLine, width int) []reviewLine {
	var folded []reviewLine
	for _, line := range body {
		if lipgloss.Width(line.text) <= width {
			folded = append(folded, line)
			continue
		}
		for _, text := range sheetWrap(line.text, width) {
			folded = append(folded, reviewLine{text: text})
		}
		folded[len(folded)-1].mark = line.mark
	}
	return folded
}

// reviewText breaks a sentence into lines, with a sign before the first.
func reviewText(f Frame, sign, text string, style *lipgloss.Style) []reviewLine {
	var lines []reviewLine
	for _, line := range sheetWrap(Flat(text), f.Width-len(sign)) {
		lines = append(lines, reviewLine{text: style.Render(sign + line)})
		sign = strings.Repeat(" ", len(sign))
	}
	return lines
}

// reviewIndent puts the second line of an order under its quantity.
const reviewIndent = "       "

func reviewRequest(f Frame, request ticket.Request) []reviewLine {
	switch r := request.(type) {
	case ticket.Place:
		return append(reviewOrder(f, r.Order, "", "order"), reviewNow(f, r.Order.Ref))
	case ticket.PlaceSplit:
		lines := reviewOrder(f, r.Order, "", "order")
		lines = append(lines, reviewLine{text: reviewIndent + f.Theme.Bold.Render(reviewPieces(r)), mark: "pieces"})
		return append(lines, reviewNow(f, r.Order.Ref))
	case ticket.PlaceBasket:
		var lines []reviewLine
		for i, leg := range r.Legs {
			lines = append(lines, reviewOrder(f, leg, fmt.Sprintf("%2d ", i+1), fmt.Sprintf("leg %d", i))...)
		}
		return lines
	case ticket.Modify:
		lines := reviewOrder(f, r.Order, "", "order")
		was := sheetHeld(f, r.Was.Quantity, func(d decimal.Decimal) string { return sheetQuantity(r.Was.Ref, d) }) + ", " +
			reviewPriced(sheetInstrument(f, r.Was.Ref), r.Was.PriceType, r.Was.Price, r.Was.Trigger)
		if in := sheetInstrument(f, r.Was.Ref); r.Was.PriceType != trade.PriceMarket && in.TickSize.IsPositive() && sheetRounded(in) {
			was += ", as OpenAlgo rounds it"
		}
		return append(lines, reviewLine{text: reviewIndent + "it was " + was, mark: "was"},
			reviewLine{text: reviewIndent + reviewNumber(f, r.Was.ID)}, reviewNow(f, r.Was.Ref))
	case ticket.Cancel:
		return reviewResting(f, r.Order)
	case ticket.CancelAll:
		return reviewCancelAll(f, r)
	case ticket.CloseAll:
		return reviewCloseAll(f, r)
	case ticket.Close:
		return reviewClose(f, r.Position)
	case ticket.PlaceGTT:
		return append(reviewStanding(f, r.Order), reviewNow(f, r.Order.Ref))
	case ticket.ModifyGTT:
		lines := append(reviewStanding(f, r.Order), reviewStood(f, r.Was)...)
		return append(lines, reviewLine{text: reviewIndent + reviewNumber(f, r.Was.ID)}, reviewNow(f, r.Was.Ref))
	case ticket.CancelGTT:
		return reviewWaiting(f, r.Was)
	case ticket.StartStrategy:
		return reviewStrategy(f, r.Strategy, "Its entry orders are sent at once, as a "+reviewRunName(r.Mode)+" run.")
	case ticket.StopStrategy:
		return reviewStrategy(f, r.Strategy, fmt.Sprintf("Run %d, a %s run", r.Run.ID, reviewRunName(r.Run.Mode)))
	}
	return []reviewLine{{text: f.Theme.Alarm.Render(" THIS REQUEST CANNOT BE SHOWN ")}, {mark: "never seen"}}
}

// reviewSide writes BUY or SELL as a block.
func reviewSide(f Frame, side trade.Side) string {
	if side == "" {
		return f.Theme.Quiet.Render(" ???? ")
	}
	return f.Theme.Side(side).Bold(true).Reverse(true).Render(" " + Left(string(side), 4) + " ")
}

// reviewOrder writes one new order: side, quantity and contract, then its price,
// then the rest.
func reviewOrder(f Frame, o trade.NewOrder, number, mark string) []reviewLine {
	in := sheetInstrument(f, o.Ref)
	first := number + reviewSide(f, o.Side) + " " + f.Theme.Bold.Render(sheetQuantity(o.Ref, o.Quantity)+"  "+Flat(o.Symbol))
	indent := strings.Repeat(" ", len(number)) + reviewIndent
	second := reviewPriced(in, o.PriceType, o.Price, o.Trigger)
	third := strings.Join([]string{reviewLots(in, o.Quantity), Flat(o.Exchange), reviewProduct(o.Product)}, "   ")
	lines := []reviewLine{{text: first}, {text: indent + f.Theme.Bold.Render(second)}, {text: indent + third}}
	if o.Disclosed.IsPositive() {
		lines = append(lines, reviewLine{text: indent + "shows " + sheetQuantity(o.Ref, o.Disclosed) + " of it to the market"})
	}
	lines[len(lines)-1].mark = mark
	return lines
}

// reviewPriced says at what price an order trades, in words that cannot be taken
// for another price type.
func reviewPriced(in market.Instrument, kind trade.PriceType, price, trigger decimal.Decimal) string {
	switch kind {
	case trade.PriceMarket:
		return "MARKET, at the price it gets"
	case trade.PriceLimit:
		return "LIMIT at " + sheetPrice(in, price)
	case trade.PriceStopLimit:
		return "SL, at the trigger " + sheetPrice(in, trigger) + " it becomes a LIMIT at " + sheetPrice(in, price)
	case trade.PriceStopMarket:
		return "SL-M, at the trigger " + sheetPrice(in, trigger) + " it becomes a MARKET order"
	}
	return "price type not known"
}

// reviewTriggered is like reviewPriced, for what a standing order sends at its trigger.
// With MARKET it depends on the broker what that is, so no price is promised.
func reviewTriggered(in market.Instrument, kind trade.PriceType, price decimal.Decimal) string {
	if kind == trade.PriceMarket {
		return "MARKET"
	}
	return reviewPriced(in, kind, price, decimal.Zero)
}

func reviewLots(in market.Instrument, quantity decimal.Decimal) string {
	lots, whole := in.Lots(quantity)
	switch {
	case !in.LotSize.IsPositive():
		return "lot size not known"
	case !whole:
		return "not whole lots of " + in.LotSize.String()
	case in.LotSize.Equal(decimal.NewFromInt(1)):
		return "lot size 1"
	case lots == 1:
		return "1 lot of " + in.LotSize.String()
	}
	return fmt.Sprintf("%d lots of %s", lots, in.LotSize)
}

func reviewProduct(product market.Product) string {
	if product == "" {
		return "product not chosen"
	}
	return string(product)
}

func reviewPieces(r ticket.PlaceSplit) string {
	if !r.Piece.IsPositive() {
		return "in pieces of an unknown size"
	}
	count, rest := r.Order.Quantity.QuoRem(r.Piece, 0)
	piece := sheetQuantity(r.Order.Ref, r.Piece)
	if rest.IsPositive() {
		return fmt.Sprintf("in %s orders: %s of %s and 1 of %s", count.Add(decimal.NewFromInt(1)), count, piece, sheetQuantity(r.Order.Ref, rest))
	}
	return fmt.Sprintf("in %s orders of %s", count, piece)
}

// reviewNow is the market at this moment, to compare the order with.
func reviewNow(f Frame, ref market.Ref) reviewLine {
	in, price := sheetInstrument(f, ref), f.Desk.Prices[ref]
	text := fmt.Sprintf("now %s   bid %s   ask %s", Price(in, price.Last), Price(in, price.Bid), Price(in, price.Ask))
	if price.Stale {
		text += "   from " + Age(f.Now.Sub(price.At)) + " ago"
	}
	return reviewLine{text: reviewIndent + f.Theme.Dim.Render(text)}
}

func reviewNumber(f Frame, id string) string {
	switch {
	case f.Private:
		id = Masked
	case id == "":
		id = Unknown
	}
	return "order number " + Flat(id)
}

func reviewResting(f Frame, o trade.OrderRow) []reviewLine {
	in := sheetInstrument(f, o.Ref)
	write := func(d decimal.Decimal) string { return sheetQuantity(o.Ref, d) }
	lines := []reviewLine{
		{text: reviewSide(f, o.Side) + " " + f.Theme.Bold.Render(sheetHeld(f, o.Quantity, write)+"  "+Flat(o.Symbol))},
		{text: reviewIndent + f.Theme.Bold.Render(reviewPriced(in, o.PriceType, o.Price, o.Trigger))},
		{text: reviewIndent + Flat(o.Exchange) + "   " + reviewProduct(o.Product) + "   filled so far " + f.Held(o.Filled, write)},
		{text: reviewIndent + reviewNumber(f, o.ID), mark: "order"},
	}
	return append(lines, reviewNow(f, o.Ref))
}

func reviewClose(f Frame, p trade.Position) []reviewLine {
	side, action := trade.Side(""), "at the market, whatever its size is then"
	if p.Quantity.Valid && !f.Private {
		side = trade.ClosingSide(p.Quantity.Decimal)
		action = "at the market. The position is " + reviewSigned(p.Ref, p.Quantity.Decimal) + " now"
	}
	head := f.Theme.Bold.Render("CLOSE")
	if side != "" {
		head = reviewSide(f, side) + " " + f.Theme.Bold.Render("ALL")
	}
	lines := []reviewLine{
		{text: head + "  " + f.Theme.Bold.Render(Flat(p.Symbol))},
		{text: reviewIndent + f.Theme.Bold.Render(action)},
		{text: reviewIndent + Flat(p.Exchange) + "   " + reviewProduct(p.Product)},
	}
	lines = append(lines, reviewText(f, reviewIndent, "OpenAlgo reads the position itself and sends its opposite.", &f.Theme.Dim)...)
	lines[len(lines)-1].mark = "order"
	return append(lines, reviewNow(f, p.Ref))
}

// reviewSigned writes a quantity held with its sign.
func reviewSigned(ref market.Ref, quantity decimal.Decimal) string {
	if quantity.IsPositive() {
		return "+" + sheetQuantity(ref, quantity)
	}
	return sheetQuantity(ref, quantity)
}

func reviewStanding(f Frame, o trade.NewGTT) []reviewLine {
	in := sheetInstrument(f, o.Ref)
	lines := []reviewLine{{text: reviewSide(f, o.Side) + " " + f.Theme.Bold.Render(sheetQuantity(o.Ref, o.Quantity)+"  "+Flat(o.Symbol))}}
	for _, side := range []struct {
		when    string
		trigger trade.GTTTrigger
	}{{"falls to", o.Below}, {"rises to", o.Above}} {
		if side.trigger.IsSet() {
			text := fmt.Sprintf("when the price %s %s: %s", side.when, sheetPrice(in, side.trigger.Trigger), reviewTriggered(in, o.PriceType, side.trigger.Limit))
			lines = append(lines, reviewLine{text: reviewIndent + f.Theme.Bold.Render(text)})
		}
	}
	if o.Kind == trade.GTTPair {
		lines = append(lines, reviewLine{text: reviewIndent + "one of the two is meant to trade"})
	}
	return append(lines, reviewLine{text: reviewIndent + strings.Join([]string{reviewLots(in, o.Quantity), Flat(o.Exchange), reviewProduct(o.Product)}, "   "), mark: "order"})
}

func reviewWaiting(f Frame, g trade.GTT) []reviewLine {
	in := sheetInstrument(f, g.Ref)
	lines := []reviewLine{{text: f.Theme.Bold.Render(Flat(g.Symbol)) + "   " + Flat(g.Exchange)}}
	for i, trigger := range g.Triggers {
		text := "at the trigger " + sheetPrice(in, trigger)
		if i < len(g.Legs) {
			leg := g.Legs[i]
			quantity := sheetHeld(f, leg.Quantity, func(d decimal.Decimal) string { return sheetQuantity(g.Ref, d) })
			text += fmt.Sprintf(": %s %s, %s", leg.Side, quantity, reviewTriggered(in, leg.PriceType, leg.Price))
		}
		lines = append(lines, reviewLine{text: reviewIndent + f.Theme.Bold.Render(text)})
	}
	lines = append(lines, reviewLine{text: reviewIndent + reviewNumber(f, g.ID), mark: "order"})
	return append(lines, reviewNow(f, g.Ref))
}

// reviewStood says what a standing order was before the change, one line for each trigger.
func reviewStood(f Frame, g trade.GTT) []reviewLine {
	in, start := sheetInstrument(f, g.Ref), "it was "
	var lines []reviewLine
	for i, trigger := range g.Triggers {
		text := "at the trigger " + sheetPrice(in, trigger)
		if i < len(g.Legs) {
			leg := g.Legs[i]
			quantity := sheetHeld(f, leg.Quantity, func(d decimal.Decimal) string { return sheetQuantity(g.Ref, d) })
			text = quantity + " " + text + ": " + reviewTriggered(in, leg.PriceType, leg.Price)
		}
		lines = append(lines, reviewLine{text: reviewIndent + start + text})
		start = "and "
	}
	if len(lines) > 0 {
		lines[len(lines)-1].mark = "was"
	}
	return lines
}

func reviewStrategy(f Frame, s trade.Strategy, run string) []reviewLine {
	about := []string{Flat(s.Underlying), Flat(s.Exchange), string(s.Product)}
	if s.EntryTime != "" || s.ExitTime != "" {
		about = append(about, "from "+Flat(s.EntryTime)+" to "+Flat(s.ExitTime))
	}
	lines := []reviewLine{
		{text: f.Theme.Bold.Render(Flat(s.Name))},
		{text: strings.Join(slices.DeleteFunc(about, func(s string) bool { return s == "" }), "   ")},
		{},
	}
	lines = append(lines, reviewText(f, "", run, &f.Theme.Bold)...)
	lines = append(lines, reviewText(f, "", "A run has its own mode. The mode of OpenAlgo does not change it.", &f.Theme.Plain)...)
	lines[len(lines)-1].mark = "order"
	return lines
}

// reviewCost says what a request costs. A cancel and a strategy have no cost that
// could be told before, and a close needs no margin. A close all has a price on each line.
func reviewCost(f Frame, r *ticket.Review) []reviewLine {
	closes := false
	switch r.Request.(type) {
	case ticket.Cancel, ticket.CancelAll, ticket.CloseAll, ticket.CancelGTT, ticket.StartStrategy, ticket.StopStrategy:
		return nil
	case ticket.Close:
		closes = true
		if f.Private {
			return nil // it would tell how much is held
		}
	}
	exchange := ""
	for i, ref := range ticket.Contracts(r.Request) {
		if i > 0 && ref.Exchange != exchange {
			exchange = ""
			break
		}
		exchange = ref.Exchange
	}
	money := func(d decimal.Decimal) string { return market.Lookup(exchange).FormatNumber(d, 2) }
	line := func(name, text string) reviewLine {
		return reviewLine{text: f.Theme.Dim.Render(Left(name, 11)) + text}
	}
	missing := func(why string) string {
		switch {
		case r.Cost.Busy && why == "":
			return f.Theme.Dim.Render("being asked for")
		case why == "":
			return "not known"
		}
		return "not known: " + Flat(why)
	}

	var lines []reviewLine
	for _, value := range r.Cost.Value {
		currency := value.Currency
		if currency == "" {
			currency = "(currency not known)"
		}
		for _, part := range []struct {
			name   string
			amount decimal.Decimal
		}{{"Buys for", value.Buy}, {"Sells for", value.Sell}} {
			if part.amount.IsPositive() {
				lines = append(lines, line(part.name, f.Theme.Bold.Render(money(part.amount))+" "+currency))
			}
		}
	}
	if len(lines) == 0 {
		lines = append(lines, line("Value", "not known"))
	}

	charges := missing(r.Cost.ChargesProblem)
	if r.Cost.Charges.Total.Valid {
		charges = "about " + f.Theme.Bold.Render(money(r.Cost.Charges.Total.Decimal)) + ", estimated from the plan saved in OpenAlgo"
	}
	if closes {
		return append(lines, line("Charges", charges))
	}
	margin := missing(r.Cost.MarginProblem)
	if r.Cost.Margin.Required.Valid {
		margin = f.Theme.Bold.Render(money(r.Cost.Margin.Required.Decimal))
		if r.Mode == trade.ModeSandbox {
			margin += " at the live broker"
		}
	}
	if r.Cost.Available.Valid || f.Private {
		// As in the pane with the funds: the server does not say of what country it is.
		margin += "   available " + f.Held(r.Cost.Available, f.Money)
	}
	return append(lines, line("Margin", margin), line("Charges", charges))
}

// reviewSentence begins a text with a capital letter.
func reviewSentence(text string) string {
	if text == "" {
		return ""
	}
	return strings.ToUpper(text[:1]) + text[1:]
}
