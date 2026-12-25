package terminal

import (
	"cmp"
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
	Register(Spec{ID: PanelTicket, Title: "Ticket", New: func() Panel { return &ticketPanel{} }, Overlay: true, Width: 74, Height: 19})
}

// ticketPanel is the form of an order, of a change, of a standing order and of the
// start of a strategy. It sends nothing: Enter opens the review.
type ticketPanel struct {
	was   ticket.Request // what it was opened with; it can hold figures of the account
	order trade.NewOrder // without the numbers, which are in inputs
	way   ticketWay
	run   trade.RunMode

	at     ticketField
	inputs map[ticketField]*Input
	// fresh is true while the field was not touched since the cursor came to it. The
	// first character then replaces the value: 5 typed over 1 is 5 and not 15.
	fresh bool
	// asked is the quantity the form was opened with. It counts until the trader
	// types another one.
	asked decimal.Decimal
	typed bool
	// units is true once a quantity was typed while the lots of the contract were not
	// known. What is typed then stays in units: as lots it would be many times as much.
	units bool
	// booked has the prices of an order as the order book rounded them. They go into
	// their fields once it is known that this changed nothing, unless the trader was
	// there first.
	booked map[ticketField]decimal.Decimal
	// sideless is true while the trigger of a standing order waits for a price that
	// says on which side of it the trigger is.
	sideless bool

	problems []ticket.Problem
}

// ticketWay is how a new order is sent.
type ticketWay uint8

const (
	ticketOne ticketWay = iota
	ticketPieces
	ticketStanding
	ticketLeg // not sent, but put into the basket
)

// ticketField is one line of the form.
type ticketField uint8

const (
	ticketNone ticketField = iota
	ticketSide
	ticketType
	ticketQuantity
	ticketPrice
	ticketTrigger
	ticketBelow
	ticketBelowLimit
	ticketAbove
	ticketAboveLimit
	ticketProduct
	ticketDisclosed
	ticketSendAs
	ticketPiece
	ticketRun
)

// ticketNames are what the fields are called. The quantity has its name from the
// instrument.
var ticketNames = map[ticketField]string{
	ticketSide: "Side", ticketType: "Type", ticketPrice: "Price", ticketTrigger: "Trigger",
	ticketBelow: "Falls to", ticketBelowLimit: "  then limit", ticketAbove: "Rises to", ticketAboveLimit: "  then limit",
	ticketProduct: "Product", ticketDisclosed: "Show only", ticketSendAs: "Send as", ticketPiece: "Each piece", ticketRun: "Run as",
}

// ticketMarks says at which line a problem is shown.
var ticketMarks = map[ticket.Field]ticketField{
	ticket.FieldSide: ticketSide, ticket.FieldProduct: ticketProduct, ticket.FieldPriceType: ticketType, ticket.FieldQuantity: ticketQuantity,
	ticket.FieldPrice: ticketPrice, ticket.FieldTrigger: ticketTrigger, ticket.FieldDisclosed: ticketDisclosed, ticket.FieldPiece: ticketPiece,
	ticket.FieldBelow: ticketBelow, ticket.FieldAbove: ticketAbove, ticket.FieldRunMode: ticketRun,
}

// Take fills the form.
func (p *ticketPanel) Take(_ Host, f Frame, request ticket.Request) {
	*p = ticketPanel{was: request, at: ticketQuantity, inputs: map[ticketField]*Input{}, fresh: true}
	for _, field := range []ticketField{
		ticketQuantity, ticketPrice, ticketTrigger, ticketBelow, ticketBelowLimit, ticketAbove, ticketAboveLimit, ticketDisclosed, ticketPiece,
	} {
		p.inputs[field] = &Input{Limit: 18, Number: true}
	}
	switch r := request.(type) {
	case ticket.Place:
		p.order = r.Order
		if r.Order.PriceType == "" {
			p.order.PriceType = trade.PriceLimit
		}
	case ticket.PlaceBasket:
		p.way = ticketLeg
		if len(r.Legs) > 0 {
			p.order = r.Legs[0]
		}
	case ticket.PlaceSplit:
		p.way, p.order = ticketPieces, r.Order
		p.set(ticketPiece, r.Piece)
	case ticket.Modify:
		p.order, p.at = r.Order, ticketPrice
		p.booked = map[ticketField]decimal.Decimal{ticketPrice: r.Order.Price, ticketTrigger: r.Order.Trigger}
		p.order.Price, p.order.Trigger = decimal.Zero, decimal.Zero
	case ticket.PlaceGTT:
		p.way = ticketStanding
		p.fillStanding(f, r.Order)
	case ticket.ModifyGTT:
		p.way, p.at = ticketStanding, ticketBelow
		p.fillStanding(f, r.Order)
		p.sideless = r.Order.Kind == trade.GTTSingle && !r.Order.Below.IsSet() && !r.Order.Above.IsSet()
	case ticket.StartStrategy:
		p.at, p.run = ticketRun, r.Mode
	}
	p.asked = p.order.Quantity
	p.setPrice(f, ticketPrice, p.order.Price)
	p.setPrice(f, ticketTrigger, p.order.Trigger)
	p.set(ticketDisclosed, p.order.Disclosed)
	if p.new() {
		if p.order.Side == "" {
			p.order.Side = trade.Buy
		}
		if p.order.Product == "" {
			p.order.Product = market.Lookup(p.order.Exchange).DefaultProduct()
		}
		p.fillPrice(f)
		p.send(f, p.way)
	}
	p.Follow(f)
	p.stay()
}

// Follow fills in what the form was still waiting for.
func (p *ticketPanel) Follow(f Frame) {
	if !sheetRounded(sheetInstrument(f, p.order.Ref)) {
		for field, price := range p.booked {
			p.setPrice(f, field, price)
		}
		p.booked = nil
	}
	if was, ok := p.was.(ticket.ModifyGTT); ok && p.sideless {
		order := gttsOrder(f, was.Was)
		p.sideless = !order.Below.IsSet() && !order.Above.IsSet()
		p.fillTriggers(f, order)
	}
}

// touched forgets what the form was waiting for in a field, because the trader wrote
// something there.
func (p *ticketPanel) touched() {
	delete(p.booked, p.at)
	switch p.at {
	case ticketBelow, ticketBelowLimit, ticketAbove, ticketAboveLimit:
		p.sideless = false
	}
}

// new reports whether the form is for a new order, whose side and product can be
// chosen.
func (p *ticketPanel) new() bool {
	switch p.was.(type) {
	case ticket.Modify, ticket.ModifyGTT, ticket.StartStrategy, nil:
		return false
	}
	return true
}

func (p *ticketPanel) set(field ticketField, value decimal.Decimal) {
	if value.IsPositive() {
		p.inputs[field].Set(value.String())
	}
}

// setPrice is set with the decimals that prices of the instrument have.
func (p *ticketPanel) setPrice(f Frame, field ticketField, price decimal.Decimal) {
	if price.IsPositive() {
		places := max(sheetPlaces(sheetInstrument(f, p.order.Ref).TickSize), sheetPlaces(price))
		p.inputs[field].Set(price.StringFixed(places))
	}
}

func (p *ticketPanel) fillStanding(f Frame, o trade.NewGTT) {
	p.order = trade.NewOrder{Ref: o.Ref, Product: o.Product, Side: o.Side, PriceType: cmp.Or(o.PriceType, trade.PriceLimit), Quantity: o.Quantity}
	p.fillTriggers(f, o)
}

func (p *ticketPanel) fillTriggers(f Frame, o trade.NewGTT) {
	p.setPrice(f, ticketBelow, o.Below.Trigger)
	p.setPrice(f, ticketBelowLimit, o.Below.Limit)
	p.setPrice(f, ticketAbove, o.Above.Trigger)
	p.setPrice(f, ticketAboveLimit, o.Above.Limit)
}

// fillPrice begins with the last price, when there is one that can be believed.
func (p *ticketPanel) fillPrice(f Frame) {
	price := f.Desk.Prices[p.order.Ref]
	if p.inputs[ticketPrice].String() == "" && !p.booked[ticketPrice].IsPositive() && !price.Stale {
		p.setPrice(f, ticketPrice, sheetInstrument(f, p.order.Ref).RoundPrice(price.Last, market.RoundNearest))
	}
}

// fields lists the lines of the form as it is now.
func (p *ticketPanel) fields() []ticketField {
	limit := p.order.PriceType == trade.PriceLimit || p.order.PriceType == trade.PriceStopLimit
	stop := p.order.PriceType == trade.PriceStopLimit || p.order.PriceType == trade.PriceStopMarket
	var fields []ticketField
	add := func(when bool, more ...ticketField) {
		if when {
			fields = append(fields, more...)
		}
	}
	_, starts := p.was.(ticket.StartStrategy)
	if p.was == nil || starts {
		add(starts, ticketRun)
		return fields
	}
	standing := p.way == ticketStanding
	add(p.new(), ticketSide)
	add(true, ticketType)
	add(!p.locked(), ticketQuantity)
	add(!standing && limit, ticketPrice)
	add(!standing && stop, ticketTrigger)
	add(standing, ticketBelow)
	add(standing && limit, ticketBelowLimit)
	add(standing, ticketAbove)
	add(standing && limit, ticketAboveLimit)
	add(p.new(), ticketProduct)
	add(!standing && p.way != ticketPieces, ticketDisclosed)
	add(p.new(), ticketSendAs)
	add(p.way == ticketPieces, ticketPiece)
	return fields
}

// locked reports whether the quantity must stay: brokers disagree on what a new one
// means once part of the order is filled.
func (p *ticketPanel) locked() bool {
	r, ok := p.was.(ticket.Modify)
	return ok && r.Was.Filled.Valid && r.Was.Filled.Decimal.IsPositive()
}

// ticketChoice is one value of a field that is chosen and not typed.
type ticketChoice struct {
	name string
	on   bool
	pick func()
}

// choices lists the values of a field, or nothing for one that is typed.
func (p *ticketPanel) choices(f Frame, field ticketField) []ticketChoice {
	var list []ticketChoice
	switch field {
	case ticketSide:
		for _, side := range []trade.Side{trade.Buy, trade.Sell} {
			list = append(list, ticketChoice{string(side), p.order.Side == side, func() { p.order.Side = side }})
		}
	case ticketType:
		kinds := []trade.PriceType{trade.PriceMarket, trade.PriceLimit, trade.PriceStopLimit, trade.PriceStopMarket}
		if p.way == ticketStanding {
			kinds = kinds[:2]
		}
		for _, kind := range kinds {
			list = append(list, ticketChoice{string(kind), p.order.PriceType == kind, func() {
				p.order.PriceType = kind
				p.fillPrice(f)
			}})
		}
	case ticketProduct:
		for _, product := range market.Lookup(p.order.Exchange).Products {
			if p.way == ticketStanding && product == market.ProductMIS {
				continue // a standing order lives longer than the day
			}
			list = append(list, ticketChoice{string(product), p.order.Product == product, func() { p.order.Product = product }})
		}
	case ticketSendAs:
		for way, name := range []string{"one order", "in pieces", "standing order", "basket leg"} {
			list = append(list, ticketChoice{name, p.way == ticketWay(way), func() { p.send(f, ticketWay(way)) }})
		}
	case ticketRun:
		for _, run := range []trade.RunMode{trade.RunSandbox, trade.RunLive} {
			list = append(list, ticketChoice{strings.ToUpper(string(run)), p.run == run, func() { p.run = run }})
		}
	}
	return list
}

// send chooses how the order goes out, and corrects what that way does not have.
func (p *ticketPanel) send(f Frame, way ticketWay) {
	p.way = way
	switch way {
	case ticketPieces:
		in := sheetInstrument(f, p.order.Ref)
		if p.inputs[ticketPiece].String() == "" {
			p.set(ticketPiece, in.WholeLots(in.FreezeQty))
		}
	case ticketStanding:
		if p.order.PriceType != trade.PriceMarket {
			p.order.PriceType = trade.PriceLimit
		}
		if p.order.Product == market.ProductMIS {
			p.order.Product = ""
			if others := p.choices(f, ticketProduct); len(others) == 1 {
				others[0].pick()
			}
		}
	}
}

func (p *ticketPanel) Actions() []Action {
	return []Action{
		{ID: "ticket.review", Name: "Review it, or put the leg into the basket", Short: "review", Keys: []string{enterKey}, Run: p.review},
		{ID: "ticket.next", Name: "Go to the next field", Short: "next field", Keys: []string{"tab", "down"}, Run: func(_ Host, f Frame) { p.step(f, 1) }},
		{ID: "ticket.previous", Name: "Go to the field before", Keys: []string{"shift+tab", "up"}, Run: func(_ Host, f Frame) { p.step(f, -1) }},
		{ID: "ticket.right", Name: "Choose the next value", Short: "choose", Keys: []string{"right", "space"}, Run: func(h Host, f Frame) { p.choose(h, f, 1) }},
		{ID: "ticket.left", Name: "Choose the value before", Keys: []string{"left"}, Run: func(h Host, f Frame) { p.choose(h, f, -1) }},
	}
}

// step goes to another field and round at the ends.
func (p *ticketPanel) step(f Frame, by int) {
	fields := p.fields()
	if len(fields) == 0 {
		return
	}
	p.at = fields[(slices.Index(fields, p.at)+by+len(fields))%len(fields)]
	p.fresh = true
	p.stay()
}

// stay moves the cursor to a field that is there, after the form has changed.
func (p *ticketPanel) stay() {
	if fields := p.fields(); len(fields) > 0 && !slices.Contains(fields, p.at) {
		p.at, p.fresh = fields[0], true
	}
}

func (p *ticketPanel) choose(h Host, f Frame, by int) {
	list := p.choices(f, p.at)
	if len(list) == 0 {
		return
	}
	at := slices.IndexFunc(list, func(c ticketChoice) bool { return c.on })
	if at < 0 && by < 0 {
		at = 0
	}
	list[(at+by+len(list))%len(list)].pick()
	p.changed(h, f)
}

// changed looks again at what is wrong. The marks of the form would otherwise be
// about values that are no longer there.
func (p *ticketPanel) changed(h Host, f Frame) {
	p.stay()
	if len(p.problems) > 0 {
		_, p.problems = p.build(h, f)
	}
}

// Typing is true on a field for a number.
func (p *ticketPanel) Typing() bool {
	return p.inputs[p.at] != nil && slices.Contains(p.fields(), p.at)
}

func (p *ticketPanel) Text(h Host, f Frame, text string) {
	in, put := p.input(f), (*Input).Insert
	if p.fresh {
		put = (*Input).Replace
	}
	if why := put(in, text); why != "" {
		h.Say(ticket.LevelNote, sentence(why))
		return
	}
	p.fresh = false
	p.touched()
	p.changed(h, f)
}

func (p *ticketPanel) Edit(h Host, f Frame, key string) {
	in := p.input(f)
	if p.fresh && (key == "backspace" || key == "delete") {
		in.Set("")
	}
	in.Edit(key)
	p.fresh = false
	p.touched()
	p.changed(h, f)
}

// input returns the field with the cursor. A quantity that nobody has typed yet
// first becomes text, unless it is that of an order while the privacy switch is on.
func (p *ticketPanel) input(f Frame) *Input {
	in := p.inputs[p.at]
	if p.at == ticketQuantity && !p.typed {
		if !p.masked(f) {
			in.Set(p.quantityText(f))
		}
		p.typed, p.units = true, !p.byLots(f)
	}
	return in
}

// masked reports whether the quantity is a figure of the account that may not be
// shown now: the one of the order that is being changed.
func (p *ticketPanel) masked(f Frame) bool { return f.Private && !p.new() && !p.typed }

// ticketByLots reports whether quantities are typed in lots. Where one lot is one unit
// or a fraction of one, the quantity itself is easier to read.
func ticketByLots(in market.Instrument) bool {
	return in.LotSize.IsInteger() && in.LotSize.GreaterThan(decimal.NewFromInt(1))
}

func (p *ticketPanel) byLots(f Frame) bool {
	return !p.units && ticketByLots(sheetInstrument(f, p.order.Ref))
}

// quantityText is what the quantity field shows.
func (p *ticketPanel) quantityText(f Frame) string {
	if p.typed {
		return p.inputs[ticketQuantity].String()
	}
	in := sheetInstrument(f, p.order.Ref)
	quantity := p.asked
	if quantity.IsZero() {
		quantity = in.LotSize
	}
	if quantity.IsZero() {
		return ""
	}
	if lots, whole := in.Lots(quantity); p.byLots(f) && whole {
		return fmt.Sprint(lots)
	}
	return quantity.String()
}

// quantity works out the quantity in the unit orders are sent in.
func (p *ticketPanel) quantity(f Frame) (decimal.Decimal, string) {
	in := sheetInstrument(f, p.order.Ref)
	if !p.typed && p.asked.IsPositive() {
		return p.asked, ""
	}
	if !in.LotSize.IsPositive() {
		if _, unknown := f.Desk.Unknown[p.order.Ref]; unknown {
			return decimal.Zero, "OpenAlgo does not know this contract"
		}
		return decimal.Zero, sheetNoLot
	}
	number, err := decimal.NewFromString(p.quantityText(f))
	switch {
	case err != nil || !number.IsPositive():
		return decimal.Zero, "type a number above zero"
	case p.byLots(f) && !number.IsInteger():
		return decimal.Zero, "only whole lots can be sent"
	case p.byLots(f):
		return number.Mul(in.LotSize), ""
	}
	return number, ""
}

// build makes the request of the form and lists what is wrong with it.
func (p *ticketPanel) build(h Host, f Frame) (ticket.Request, []ticket.Problem) {
	var problems []ticket.Problem
	problem := func(field ticket.Field, text string) {
		problems = append(problems, ticket.Problem{Field: field, Text: text})
	}
	fields := p.fields()
	number := func(field ticketField, mark ticket.Field) decimal.Decimal {
		text := p.inputs[field].String()
		if !slices.Contains(fields, field) || text == "" {
			return decimal.Zero
		}
		value, err := decimal.NewFromString(text)
		if err != nil {
			problem(mark, "this is not a number")
		}
		return value
	}

	var request ticket.Request
	if r, ok := p.was.(ticket.StartStrategy); ok {
		r.Mode = p.run
		request = r
	} else {
		order := p.order
		quantity, why := p.quantity(f)
		if order.Quantity = quantity; why != "" {
			problem(ticket.FieldQuantity, why)
		}
		order.Price = number(ticketPrice, ticket.FieldPrice)
		order.Trigger = number(ticketTrigger, ticket.FieldTrigger)
		order.Disclosed = number(ticketDisclosed, ticket.FieldDisclosed)
		order.Mode = trade.ModeUnknown // the review fills it in
		request = p.wrap(order, number, problem)
	}
	if len(problems) == 0 {
		problems = h.Tickets().Check(request)
	}
	return request, problems
}

// wrap puts the order into the request of the way it goes out.
func (p *ticketPanel) wrap(order trade.NewOrder, number func(ticketField, ticket.Field) decimal.Decimal, problem func(ticket.Field, string)) ticket.Request {
	if was, ok := p.was.(ticket.Modify); ok {
		was.Order = order
		return was
	}
	switch p.way {
	case ticketPieces:
		return ticket.PlaceSplit{Order: order, Piece: number(ticketPiece, ticket.FieldPiece)}
	case ticketStanding:
		standing := trade.NewGTT{
			Ref: order.Ref, Kind: trade.GTTSingle, Product: order.Product, Side: order.Side, Quantity: order.Quantity, PriceType: order.PriceType,
			Below: trade.GTTTrigger{Trigger: number(ticketBelow, ticket.FieldBelow), Limit: number(ticketBelowLimit, ticket.FieldBelow)},
			Above: trade.GTTTrigger{Trigger: number(ticketAbove, ticket.FieldAbove), Limit: number(ticketAboveLimit, ticket.FieldAbove)},
		}
		if standing.Below.IsSet() && standing.Above.IsSet() {
			standing.Kind = trade.GTTPair
		}
		const lonely = "a limit needs its trigger"
		if standing.Below.Limit.IsPositive() && !standing.Below.IsSet() {
			problem(ticket.FieldBelow, lonely)
		}
		if standing.Above.Limit.IsPositive() && !standing.Above.IsSet() {
			problem(ticket.FieldAbove, lonely)
		}
		if was, ok := p.was.(ticket.ModifyGTT); ok {
			was.Order = standing
			return was
		}
		return ticket.PlaceGTT{Order: standing}
	}
	return ticket.Place{Order: order}
}

// review opens the review when nothing is wrong, and otherwise goes to the first
// field that has a problem.
func (p *ticketPanel) review(h Host, f Frame) {
	if p.was == nil {
		return
	}
	var request ticket.Request
	request, p.problems = p.build(h, f)
	if len(p.problems) > 0 {
		if field, ok := ticketMarks[p.problems[0].Field]; ok && slices.Contains(p.fields(), field) {
			p.at, p.fresh = field, true
		}
		return
	}
	if leg, ok := request.(ticket.Place); ok && p.way == ticketLeg {
		if _, edited := p.was.(ticket.PlaceBasket); edited {
			request = ticket.PlaceBasket{Legs: []trade.NewOrder{leg.Order}}
		}
		h.AddLeg(request)
		h.Close()
		return
	}
	h.Review(request)
}

// Needs asks for the contract, its details and its price.
func (p *ticketPanel) Needs(Frame) desk.Needs {
	if p.order.Ref == (market.Ref{}) {
		return desk.Needs{}
	}
	refs := []market.Ref{p.order.Ref}
	return desk.Needs{Prices: refs, Details: refs, Closely: true}
}

// Click goes to the field under the mouse, and picks the value there.
func (p *ticketPanel) Click(h Host, f Frame, x, y int) {
	lines := p.lines(f)
	if y += p.top(lines, f.Height); y >= len(lines) || lines[y].field == ticketNone {
		return
	}
	if p.at != lines[y].field {
		p.at, p.fresh = lines[y].field, true
	}
	from := ticketValueAt
	for _, choice := range p.choices(f, p.at) {
		to := from + len(choice.name) + 2
		if x >= from && x < to {
			choice.pick()
			p.changed(h, f)
			return
		}
		from = to + 1
	}
}

// Wheel does nothing: a wheel over a form must not change an order.
func (p *ticketPanel) Wheel(Host, Frame, int) {}

// ticketValueAt is the column where the values begin.
const ticketValueAt = 15

// ticketLine is one line of the drawing, and the field it belongs to.
type ticketLine struct {
	text  string
	field ticketField
}

func (p *ticketPanel) View(f Frame) string {
	if p.was == nil {
		return sheetNote(f, "There is no order to fill in.")
	}
	lines := p.lines(f)
	top := p.top(lines, f.Height)
	var drawn []string
	for _, line := range lines[top:] {
		drawn = append(drawn, line.text)
	}
	return Block(drawn, f.Width, f.Height)
}

// top is the first line to draw, so that the field with the cursor is in view.
func (p *ticketPanel) top(lines []ticketLine, height int) int {
	at := slices.IndexFunc(lines, func(l ticketLine) bool { return l.field == p.at })
	return min(max(at-height+2, 0), max(len(lines)-1, 0))
}

func (p *ticketPanel) lines(f Frame) []ticketLine {
	var lines []ticketLine
	add := func(text string) { lines = append(lines, ticketLine{text: text}) }
	if r, ok := p.was.(ticket.StartStrategy); ok {
		add(f.Theme.Bold.Render("Start " + Flat(r.Strategy.Name)))
		add("")
		add("A run has its own mode. A LIVE run sends real orders at once,")
		add("also while OpenAlgo is in sandbox mode.")
	} else {
		p.head(f, add)
	}
	add("")
	for _, field := range p.fields() {
		line, wrong := p.line(f, field), ""
		if at := slices.IndexFunc(p.problems, func(problem ticket.Problem) bool { return ticketMarks[problem.Field] == field }); at >= 0 {
			wrong = "! " + sheetProblem(f, p.problems[at])
		}
		if room := f.Width - lipgloss.Width(line) - 2; wrong == "" || lipgloss.Width(wrong) <= room {
			lines = append(lines, ticketLine{line + "  " + f.Theme.Warn.Render(wrong), field})
			continue
		}
		lines = append(lines, ticketLine{line, field})
		for _, text := range sheetWrap(wrong, f.Width-ticketValueAt) {
			lines = append(lines, ticketLine{strings.Repeat(" ", ticketValueAt) + f.Theme.Warn.Render(text), field})
		}
	}
	add("")
	for _, problem := range p.problems {
		if field, ok := ticketMarks[problem.Field]; ok && slices.Contains(p.fields(), field) {
			continue // it is written beside its field
		}
		for _, line := range sheetWrap("! "+sheetProblem(f, problem), f.Width-2) {
			add(f.Theme.Warn.Render(line))
		}
	}
	return lines
}

// head says what the form is about: the mode, the contract and the market.
func (p *ticketPanel) head(f Frame, add func(string)) {
	in, price := sheetInstrument(f, p.order.Ref), f.Desk.Prices[p.order.Ref]
	what := "New " + string(p.order.Side) + " order"
	switch p.was.(type) {
	case ticket.Modify:
		what = "Change an order"
	case ticket.ModifyGTT:
		what = "Change a standing order"
	}
	if !p.new() {
		what += "   " + string(p.order.Side) + "   " + string(p.order.Product)
	}
	add(f.Theme.Server(f.Desk.Server) + "  " + f.Theme.Bold.Render(what))
	add(f.Theme.Bold.Render(Flat(p.order.Symbol)) + "   " + Flat(p.order.Exchange) + "   " + p.held(f))
	market := fmt.Sprintf("last %s   bid %s   ask %s", Price(in, price.Last), Price(in, price.Bid), Price(in, price.Ask))
	if price.Stale {
		market += "   from " + Age(f.Now.Sub(price.At)) + " ago"
	}
	add(market)
	details := []string{"lot size not known"}
	if in.LotSize.IsPositive() {
		details[0] = "lot " + in.LotSize.String()
	}
	if in.TickSize.IsPositive() {
		details = append(details, "tick "+in.TickSize.String())
	}
	if in.FreezeQty.IsPositive() {
		details = append(details, "one order takes at most "+sheetQuantity(p.order.Ref, in.FreezeQty))
	}
	add(f.Theme.Dim.Render(strings.Join(details, "   ")))
}

// held says what the account has of the contract, and in which other products, which
// this order leaves as they are.
func (p *ticketPanel) held(f Frame) string {
	key := market.NewKey(p.order.Ref, p.order.Product)
	var parts []string
	for _, row := range f.Desk.Positions.Rows {
		if row.Ref != p.order.Ref || !f.Private && row.Quantity.Valid && row.Quantity.Decimal.IsZero() {
			continue
		}
		text := f.Held(row.Quantity, func(d decimal.Decimal) string { return reviewSigned(row.Ref, d) })
		if market.NewKey(row.Ref, row.Product) == key {
			parts = slices.Insert(parts, 0, text)
			continue
		}
		parts = append(parts, text+" in "+cmp.Or(Flat(string(row.Product)), "an unknown product"))
	}
	if len(parts) == 0 {
		return ""
	}
	return "position " + strings.Join(parts, ", ")
}

// line draws one field: its name and its value.
func (p *ticketPanel) line(f Frame, field ticketField) string {
	name, value := ticketNames[field], ""
	if field == ticketQuantity {
		name = "Quantity"
		if p.byLots(f) {
			name = "Lots"
		}
	}
	mark := "  "
	if field == p.at {
		mark, name = "> ", f.Theme.Key.Render(name)
	}
	if p.inputs[field] != nil {
		value = p.value(f, field)
	} else {
		parts := []string{}
		for _, choice := range p.choices(f, field) {
			parts = append(parts, p.choice(f, field, choice))
		}
		if value = strings.Join(parts, " "); value == "" {
			value = Unknown // nothing can be chosen, as for an index
		}
	}
	return mark + Left(name, ticketValueAt-2) + value
}

// choice draws one value. The chosen one is in brackets, so that it shows without
// color.
func (p *ticketPanel) choice(f Frame, field ticketField, choice ticketChoice) string {
	if !choice.on {
		return f.Theme.Dim.Render(" " + choice.name + " ")
	}
	style := f.Theme.Bold
	switch {
	case field == ticketSide:
		style = f.Theme.Side(p.order.Side).Bold(true)
	case field == ticketRun && p.run == trade.RunLive:
		style = f.Theme.Live
	case field == ticketRun:
		style = f.Theme.Sandbox
	}
	return style.Render("[" + choice.name + "]")
}

// value draws a number, with the cursor when it is in this field.
func (p *ticketPanel) value(f Frame, field ticketField) string {
	in := p.inputs[field]
	text := in.String()
	if field == ticketQuantity {
		text = p.quantityText(f)
	}
	if field == ticketQuantity && p.masked(f) {
		return p.cursor(f, field, Masked) + "   the quantity stays as it is"
	}
	if field == p.at && !p.fresh {
		before, under, after := in.Parts(20)
		text = before + f.Theme.Plain.Reverse(true).Render(under) + after
	} else {
		text = p.cursor(f, field, text)
	}
	if field == ticketQuantity {
		if quantity, why := p.quantity(f); why == "" && p.byLots(f) {
			text += "   = " + sheetQuantity(p.order.Ref, quantity)
		} else if in := sheetInstrument(f, p.order.Ref); why == "" && ticketByLots(in) {
			text += "   = " + reviewLots(in, quantity)
		}
	}
	if in.String() == "" {
		text += p.hint(f, field)
	}
	return text
}

// hint says about an empty field what the form knows about it.
func (p *ticketPanel) hint(f Frame, field ticketField) string {
	contract := sheetInstrument(f, p.order.Ref)
	if price := p.booked[field]; price.IsPositive() {
		why := "OpenAlgo rounds it, type it again"
		if !contract.TickSize.IsPositive() {
			why = "the tick size is not known"
		}
		return "   about " + market.Lookup(contract.Exchange).FormatNumber(price, 2) + "; " + why
	}
	if was, ok := p.was.(ticket.ModifyGTT); ok && p.sideless && (field == ticketBelow || field == ticketAbove) {
		return "   it is " + sheetPrice(contract, was.Was.Triggers[0]) + "; no price yet says on which side"
	}
	if field == ticketDisclosed {
		return "   all of the quantity is shown to the market"
	}
	return ""
}

// cursor marks a value that the next character will replace.
func (p *ticketPanel) cursor(f Frame, field ticketField, text string) string {
	switch {
	case field == p.at:
		return f.Theme.Plain.Reverse(true).Render(text + strings.Repeat(" ", max(1-lipgloss.Width(text), 0)))
	case text == "":
		return f.Theme.Dim.Render(Unknown)
	}
	return text
}
