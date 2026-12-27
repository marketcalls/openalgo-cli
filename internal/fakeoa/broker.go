package fakeoa

import (
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// Plan is what the broker does with an order it has accepted. The zero Plan
// fills all of it at once at the market price.
type Plan struct {
	// Delay passes before every step.
	Delay time.Duration
	// Reject is why the order is rejected, after the parts below if there are any.
	Reject string
	// Parts are the quantities filled one after another. Nil fills everything in
	// one step.
	Parts []decimal.Decimal
	// Rest says that Parts is all that ever fills. The order then stays open, or
	// is rejected or cancelled if the plan says so. Without it the last step fills
	// whatever is left.
	Rest bool
	// Cancel ends the order as cancelled after the parts.
	Cancel bool
	// Price is the fill price, or zero for the market's.
	Price decimal.Decimal
}

// NeverFilled is the plan of an order that stays open.
func NeverFilled() Plan { return Plan{Rest: true} }

// PartlyFilled is the plan of an order that fills this much and stays open.
func PartlyFilled(quantity string) Plan {
	return Plan{Parts: []decimal.Decimal{decimal.RequireFromString(quantity)}, Rest: true}
}

// Plan sets what happens to the next orders that reach the broker, one plan each.
func (s *Server) Plan(plans ...Plan) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.plans = append(s.plans, plans...)
}

// The server's words for the state of an order.
const (
	statusOpen      = "open"
	statusTrigger   = "trigger pending"
	statusComplete  = "complete"
	statusRejected  = "rejected"
	statusCancelled = "cancelled"
)

type order struct {
	id        string
	ref       market.Ref
	product   market.Product
	side      trade.Side
	quantity  decimal.Decimal
	kind      trade.PriceType
	price     decimal.Decimal
	trigger   decimal.Decimal
	strategy  string
	status    string
	reason    string
	filled    decimal.Decimal
	value     decimal.Decimal // filled times price
	at        time.Time
	endedAt   time.Time
	plan      Plan
	held      []func() // updates kept back until the final one is out
	cancelled bool     // a cancel was accepted and is on its way
	paused    bool     // the next step of the plan waits until the server is back in sandbox mode
}

func (o *order) ended() bool {
	return o.status == statusComplete || o.status == statusRejected || o.status == statusCancelled
}

func (o *order) average() decimal.Decimal {
	if o.filled.IsZero() {
		return decimal.Zero
	}
	return o.value.Div(o.filled)
}

// Holding is one position as it really is.
type Holding struct {
	market.Ref
	Product  market.Product
	Quantity decimal.Decimal // signed
	Average  decimal.Decimal // zero when flat
	Realized decimal.Decimal // what closed parts have brought, for a multiplier of 1
}

// account is everything of one mode.
type account struct {
	mode   trade.Mode
	orders []*order
	trades []trade.Trade
	// books holds the positions after every change, the newest last.
	books []book
	last  int // number of the newest order
}

// book is the position book from one moment on, in the order the positions were
// opened. It is never changed.
type book struct {
	at   time.Time
	rows []Holding
}

func newAccount(mode trade.Mode) *account {
	return &account{mode: mode, books: []book{{}}}
}

func (a *account) positions() []Holding { return a.books[len(a.books)-1].rows }

// positionsAt returns the positions as they were at a moment.
func (a *account) positionsAt(at time.Time) []Holding {
	for i := len(a.books) - 1; i > 0; i-- {
		if !a.books[i].at.After(at) {
			return a.books[i].rows
		}
	}
	return a.books[0].rows
}

func (a *account) order(id string) *order {
	i := slices.IndexFunc(a.orders, func(o *order) bool { return o.id == id })
	if i < 0 {
		return nil
	}
	return a.orders[i]
}

// find returns the row a smart order for this contract and product acts on.
func (s *Server) find(rows []Holding, ref market.Ref, product market.Product) (Holding, bool) {
	key := market.NewKey(ref, product)
	i := slices.IndexFunc(rows, func(h Holding) bool { return market.NewKey(h.Ref, h.Product) == key })
	if i < 0 {
		return Holding{Ref: ref, Product: product}, false
	}
	return rows[i], true
}

// place takes an order. The checks that make an exchange refuse one end in a
// rejected order, as they do behind the real server.
func (s *Server) place(a *account, o *order) *order {
	a.last++
	o.at = time.Now()
	o.id = fmt.Sprintf("%s%08d", o.at.UTC().Format("060102"), a.last)
	if a.mode == trade.ModeLive {
		o.id = "9" + o.id // so that no id exists on both sides
	}
	o.plan = s.behavior.Plan
	if len(s.plans) > 0 {
		o.plan, s.plans = s.plans[0], s.plans[1:]
	}
	a.orders = append(a.orders, o)

	contract, known := s.contract(o.ref)
	held, _ := s.find(a.positions(), o.ref, o.product)
	reason := ""
	switch {
	case !known:
		reason = "unknown contract"
	case contract.LotSize.IsPositive() && !o.quantity.Mod(contract.LotSize).IsZero():
		reason = "quantity is not a multiple of the lot size"
	case a.mode == trade.ModeLive && contract.FreezeQty.IsPositive() && o.quantity.GreaterThan(contract.FreezeQty):
		reason = "quantity is above the freeze quantity"
	case contract.Type == "SPOT" && o.side == trade.Sell && o.quantity.GreaterThan(held.Quantity):
		reason = "not enough coins"
	}
	if reason != "" {
		o.plan = Plan{Reject: reason, Rest: true}
	}

	o.status = statusOpen
	if o.kind == trade.PriceStopMarket || o.kind == trade.PriceStopLimit {
		o.status = statusTrigger
	}
	s.push(a, o)
	if o.status == statusTrigger && reason == "" && o.plan.Reject == "" {
		s.matchOrder(a, o)
	} else {
		s.work(a, o)
	}
	return o
}

// matchOrders gives the resting orders of a contract their chance at a new price.
func (s *Server) matchOrders(ref market.Ref) {
	for _, a := range s.accounts {
		for _, o := range slices.Clone(a.orders) {
			if o.ref == ref && !o.ended() && !s.frozen(a) {
				s.matchOrder(a, o)
			}
		}
	}
}

func (s *Server) matchOrder(a *account, o *order) {
	last := s.prices[o.ref].Last
	if o.status == statusTrigger {
		reached := last.IsPositive() &&
			(o.side == trade.Buy && last.GreaterThanOrEqual(o.trigger) || o.side == trade.Sell && last.LessThanOrEqual(o.trigger))
		if !reached {
			return
		}
		o.status = statusOpen
		s.push(a, o)
		s.work(a, o)
		return
	}
	if o.waiting() {
		o.plan.Delay = 0
		s.work(a, o)
	}
}

// waiting reports whether the order stands still only because the market has no
// price for it.
func (o *order) waiting() bool { return !o.plan.Rest && o.plan.Reject == "" && !o.cancelled }

// fillPrice returns the price an order fills at now, or false when there is none.
func (s *Server) fillPrice(a *account, o *order) (decimal.Decimal, bool) {
	if o.plan.Price.IsPositive() {
		return o.plan.Price, true
	}
	market := s.prices[o.ref]
	if a.mode == trade.ModeSandbox && o.kind == trade.PriceLimit {
		// The sandbox looks at the last price, and fills at the limit itself.
		return o.price, market.Last.IsPositive() && !o.side.Signed(market.Last.Sub(o.price)).IsPositive()
	}
	price := market.Ask
	if o.side == trade.Sell {
		price = market.Bid
	}
	if !price.IsPositive() {
		price = market.Last
	}
	if o.price.IsPositive() && (o.side == trade.Buy && price.GreaterThan(o.price) || o.side == trade.Sell && price.LessThan(o.price)) {
		return decimal.Zero, false // beyond the limit
	}
	return price, price.IsPositive()
}

// work carries out the next step of an order's plan.
func (s *Server) work(a *account, o *order) {
	delayed := o.plan.Delay > 0
	s.after(o.plan.Delay, func() {
		if o.ended() {
			return
		}
		if delayed && s.frozen(a) {
			o.paused = true
			return
		}
		left := o.quantity.Sub(o.filled)
		switch {
		case len(o.plan.Parts) > 0:
			part := decimal.Min(o.plan.Parts[0], left)
			if a.mode == trade.ModeSandbox && o.kind == trade.PriceLimit {
				part = left // all or nothing there
			}
			if !s.fill(a, o, part) {
				return
			}
			o.plan.Parts = o.plan.Parts[1:]
		case o.plan.Reject != "":
			s.end(a, o, statusRejected, o.plan.Reject)
			return
		case o.plan.Cancel:
			s.end(a, o, statusCancelled, "")
			return
		case o.plan.Rest:
			return
		default:
			s.fill(a, o, left)
			return
		}
		if !o.ended() {
			s.work(a, o)
		}
	})
}

// fill executes a part of an order at the market price. It reports false when
// there is no price to do it at. An open limit order of the same account that is the best
// price of the other side is met first.
func (s *Server) fill(a *account, o *order, quantity decimal.Decimal) bool {
	for quantity.IsPositive() {
		own := s.meets(a, o)
		if own == nil {
			break
		}
		part := decimal.Min(quantity, own.quantity.Sub(own.filled))
		s.execute(a, own, part, own.price)
		s.execute(a, o, part, own.price)
		if quantity = quantity.Sub(part); quantity.IsZero() {
			return true
		}
	}
	price, ok := s.fillPrice(a, o)
	if !ok || !quantity.IsPositive() {
		return false
	}
	s.execute(a, o, quantity, price)
	return true
}

// meets returns the open limit order of this account that an order trades with, or nil.
// Orders of the sandbox do not meet.
func (s *Server) meets(a *account, o *order) *order {
	if a.mode == trade.ModeSandbox || o.plan.Price.IsPositive() {
		return nil
	}
	best := s.prices[o.ref].Bid
	if o.side == trade.Buy {
		best = s.prices[o.ref].Ask
	}
	i := slices.IndexFunc(a.orders, func(own *order) bool {
		return own.ref == o.ref && own.side != o.side && own.status == statusOpen && own.price.IsPositive() &&
			(!best.IsPositive() || !own.side.Signed(own.price.Sub(best)).IsNegative()) &&
			(!o.price.IsPositive() || !o.side.Signed(own.price.Sub(o.price)).IsPositive())
	})
	if i < 0 {
		return nil
	}
	return a.orders[i]
}

func (s *Server) execute(a *account, o *order, quantity, price decimal.Decimal) {
	o.filled = o.filled.Add(quantity)
	o.value = o.value.Add(quantity.Mul(price))
	a.trades = append(a.trades, trade.Trade{OrderID: o.id, Ref: o.ref, Product: o.product, Side: o.side, Quantity: quantity, Price: price})
	s.book(a, o.ref, o.product, o.side, quantity, price)
	if o.filled.Equal(o.quantity) {
		s.end(a, o, statusComplete, "")
	} else {
		s.push(a, o)
	}
}

func (s *Server) end(a *account, o *order, status, reason string) {
	o.status, o.reason, o.endedAt = status, reason, time.Now()
	s.push(a, o)
}

// book adds a trade to the positions.
func (s *Server) book(a *account, ref market.Ref, product market.Product, side trade.Side, quantity, price decimal.Decimal) {
	contract, _ := s.contract(ref)
	if contract.ReportedProduct != "" {
		product = contract.ReportedProduct
	}
	change := side.Signed(quantity)
	if side == trade.Buy {
		change = change.Sub(quantity.Mul(contract.Fee))
	}
	rows := slices.Clone(a.positions())
	h, there := s.find(rows, ref, product)
	before, after := h.Quantity, h.Quantity.Add(change)
	if before.Sign() != change.Sign() {
		closed := decimal.Min(before.Abs(), change.Abs()).Mul(decimal.NewFromInt(int64(before.Sign())))
		h.Realized = h.Realized.Add(price.Sub(h.Average).Mul(closed))
	}
	switch {
	case after.IsZero():
		h.Average = decimal.Zero
	case before.IsZero() || before.Sign() != after.Sign():
		h.Average = price
	case before.Sign() == change.Sign():
		h.Average = before.Mul(h.Average).Add(change.Mul(price)).Div(after)
	}
	h.Quantity = after
	if there {
		rows[slices.IndexFunc(rows, func(row Holding) bool { return row.Ref == h.Ref && row.Product == h.Product })] = h
	} else {
		rows = append(rows, h)
	}
	a.books = append(a.books, book{at: time.Now(), rows: rows})
}

// cachedBook is the position book the live server keeps for one second for its
// smart orders, across all contracts.
type cachedBook struct {
	at   time.Time
	rows []Holding
}

const bookCacheTime = time.Second

// brokerBook is the position book as the broker reports it, right or wrong.
func (s *Server) brokerBook(a *account) []Holding {
	switch {
	case s.behavior.EmptyBook:
		return nil
	case a.mode == trade.ModeLive && s.behavior.BookDelay > 0:
		return a.positionsAt(time.Now().Add(-s.behavior.BookDelay))
	}
	return a.positions()
}

// smartOrderBook is the position book a smart order decides from. Live, it may
// be one second old, and a plain order does not refresh it.
func (s *Server) smartOrderBook(a *account) []Holding {
	if a.mode == trade.ModeSandbox {
		return s.brokerBook(a)
	}
	if s.cache == nil || time.Since(s.cache.at) >= bookCacheTime {
		s.cache = &cachedBook{at: time.Now(), rows: s.brokerBook(a)}
	}
	return s.cache.rows
}

// CacheBook makes the live server read its position book now, as a smart order
// of any other program does. Its own smart orders then use it for one second.
func (s *Server) CacheBook() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.smartOrderBook(s.accounts[trade.ModeLive])
}

// Position returns what is really held. The broker's report of it can be late or
// wrong; this is not.
func (s *Server) Position(mode trade.Mode, ref market.Ref, product market.Product) Holding {
	s.mu.Lock()
	defer s.mu.Unlock()
	held, _ := s.find(s.accounts[mode].positions(), ref, product)
	return held
}

// Positions returns everything really held in one mode, without flat rows.
func (s *Server) Positions(mode trade.Mode) []Holding {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(s.accounts[mode].positions()), func(h Holding) bool { return h.Quantity.IsZero() })
}

// Order is an order as it really is.
type Order struct {
	trade.Order
	Limit    decimal.Decimal
	Strategy string
	PlacedAt time.Time
	EndedAt  time.Time
}

// Orders returns every order of one mode, the oldest first.
func (s *Server) Orders(mode trade.Mode) []Order {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Order
	for _, o := range s.accounts[mode].orders {
		out = append(out, Order{
			Order: trade.Order{
				ID: o.id, Ref: o.ref, Product: o.product, Side: o.side, PriceType: o.kind,
				Status: trade.ParseOrderStatus(o.status), StatusText: o.status, Quantity: o.quantity,
				Filled: decimal.NewNullDecimal(o.filled), AveragePrice: o.average(), Trigger: o.trigger, Reason: o.reason,
			},
			Limit: o.price, Strategy: o.strategy, PlacedAt: o.at, EndedAt: o.endedAt,
		})
	}
	return out
}

// Trades returns every trade of one mode, the oldest first.
func (s *Server) Trades(mode trade.Mode) []trade.Trade {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.accounts[mode].trades)
}

// TradeElsewhere trades in the same account with another program: a market order
// that fills at once.
func (s *Server) TradeElsewhere(mode trade.Mode, ref market.Ref, product market.Product, side trade.Side, quantity string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.plans = append([]Plan{{}}, s.plans...)
	s.place(s.accounts[mode], &order{
		ref: ref, product: product, side: side, kind: trade.PriceMarket,
		quantity: decimal.RequireFromString(quantity), strategy: "elsewhere",
	})
}

// Finish fills what is left of an open order now, whatever its plan was.
func (s *Server) Finish(mode trade.Mode, orderID string) bool {
	return s.settle(mode, orderID, func(a *account, o *order) { s.fill(a, o, o.quantity.Sub(o.filled)) })
}

// FillPart fills this much of an open order now, whatever its plan was, and leaves the
// rest open.
func (s *Server) FillPart(mode trade.Mode, orderID, quantity string) {
	s.settle(mode, orderID, func(a *account, o *order) {
		if o.price.IsPositive() {
			o.plan.Price = o.price // somebody met it, wherever the market is
		}
		s.fill(a, o, decimal.RequireFromString(quantity))
	})
}

// Expire ends an open order as cancelled, as an exchange does.
func (s *Server) Expire(mode trade.Mode, orderID string) bool {
	return s.settle(mode, orderID, func(a *account, o *order) { s.end(a, o, statusCancelled, "") })
}

func (s *Server) settle(mode trade.Mode, orderID string, act func(a *account, o *order)) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.accounts[mode]
	o := a.order(orderID)
	if o == nil || o.ended() {
		return false
	}
	act(a, o)
	return o.ended()
}

// Pending is an order that waits for approval.
type Pending struct {
	ID   int
	Path string // the call it came from
	Body map[string]any
}

// Pending returns the orders that wait for approval, the oldest first.
func (s *Server) Pending() []Pending {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := slices.Clone(s.pending)
	for i := range out {
		out[i].Body = maps.Clone(out[i].Body)
	}
	return out
}

// Approve places a waiting order, as a press in the dashboard does. It reports
// whether the server then accepted it.
func (s *Server) Approve(id int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.pending, func(p Pending) bool { return p.ID == id })
	if i < 0 {
		return false
	}
	waiting := s.pending[i]
	s.pending = slices.Delete(s.pending, i, i+1)
	reply := s.placeOrder(waiting.Path, waiting.Body)
	return reply.status == 200
}
