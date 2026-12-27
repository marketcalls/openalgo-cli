package fakeoa

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

const (
	smartOrderPath = "/placesmartorder"
	cancelPath     = "/cancelorder"
)

// Fault is what goes wrong with one request.
type Fault struct {
	// Hold passes before the request is handled and Delay before the reply.
	Hold, Delay time.Duration
	// Ignore means that the request has no effect.
	Ignore bool
	// Drop closes the connection instead of replying.
	Drop bool
	// Status and Body replace the reply when Status is not 0.
	Status int
	Body   string
	// NoOrderID empties the order id in the reply.
	NoOrderID bool
}

// Texts of errors that the real server writes.
const (
	internalError = `{"message":"Failed to place order due to internal error","status":"error"}`
	unanswered    = `{"message":"The connection to the broker dropped after the order was sent, so it may have been placed. Check the order book before placing it again.","status":"error"}`
	rateLimited   = `{"message":"Rate limit exceeded. Please slow down your requests.","retry_after":60,"status":"error"}`
)

// ErrorAfter handles the request and then answers HTTP 500.
func ErrorAfter() Fault { return Fault{Status: http.StatusInternalServerError, Body: internalError} }

// ErrorBefore answers HTTP 500 without having done anything.
func ErrorBefore() Fault {
	return Fault{Status: http.StatusInternalServerError, Body: internalError, Ignore: true}
}

// Unanswered handles the request and answers that the broker did not.
func Unanswered() Fault { return Fault{Status: http.StatusBadGateway, Body: unanswered} }

// RateLimited refuses the request.
func RateLimited() Fault {
	return Fault{Status: http.StatusTooManyRequests, Body: rateLimited, Ignore: true}
}

// LostReply handles the request and closes the connection.
func LostReply() Fault { return Fault{Drop: true} }

// LostRequest closes the connection without having done anything.
func LostRequest() Fault { return Fault{Drop: true, Ignore: true} }

// Slow handles the request at once and replies later.
func Slow(delay time.Duration) Fault { return Fault{Delay: delay} }

// Late handles the request later.
func Late(hold time.Duration) Fault { return Fault{Hold: hold} }

// Inject makes the next requests to a path go wrong, one fault each. The path is
// the one after /api/v1, such as "/placeorder".
func (s *Server) Inject(path string, faults ...Fault) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.faults[path] = append(s.faults[path], faults...)
}

// Request is one request the server received.
type Request struct {
	Path string
	Body map[string]any // without the API key; numbers are json.Number
	At   time.Time
	// Handled is when it had its effect, and Mode the mode the server was in then. Both
	// are empty before that, and for a request that a Fault has made ineffective.
	Handled time.Time
	Mode    trade.Mode
	// Answered is when its reply was ready, or empty before that.
	Answered time.Time
}

// turns is how many turns in the queue of the broker a request takes. The server knows
// the others by itself.
func (s *Server) turns(path string, body object) int {
	switch path {
	case "/optionchain":
		if count := int(value(body, "strike_count").IntPart()); count > 0 {
			return 1 + 2*(2*count+1)
		}
		expiry, _ := market.ParseExpiry(text(body, "expiry_date"))
		return 1 + len(s.derivatives(text(body, "underlying"), text(body, "exchange"), market.KindOption)[expiry])
	case "/multiquotes":
		asked, _ := body["symbols"].([]any)
		return len(asked)
	case "/quotes", "/depth", "/history", "/positionbook", "/orderbook", "/tradebook", "/holdings", "/funds", "/placeorder", smartOrderPath, "/modifyorder", cancelPath:
		return 1
	}
	return 0
}

// inLine puts a request into the queue of the broker and returns how long it takes until
// that has done it. The lock is held.
func (s *Server) inLine(path string, body object) time.Duration {
	turns := s.turns(path, body)
	if s.behavior.Queue <= 0 || turns == 0 {
		return 0
	}
	now := time.Now()
	if s.queueEnd.Before(now) {
		s.queueEnd = now
	}
	s.queueEnd = s.queueEnd.Add(time.Duration(turns) * s.behavior.Queue)
	return s.queueEnd.Sub(now)
}

// Requests returns every request to a path, or all of them when path is "".
func (s *Server) Requests(path string) []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Request
	for _, r := range s.requests {
		if path == "" || r.Path == path {
			out = append(out, r)
		}
	}
	return out
}

// object is a JSON object.
type object = map[string]any

type reply struct {
	status int
	body   object
}

func success(fields object) reply {
	fields["status"] = statusSuccess
	return reply{http.StatusOK, fields}
}

func failure(status int, message string) reply {
	return reply{status, object{"status": statusError, "message": message}}
}

// in adds the mode the way the server does: only in sandbox mode.
func (r reply) in(mode trade.Mode) reply {
	if mode == trade.ModeSandbox {
		r.body["mode"] = modeName(mode)
	}
	return r
}

// num writes a decimal as a JSON number.
func num(d decimal.Decimal) json.Number { return json.Number(d.String()) }

// ServeHTTP answers the REST API, and the WebSocket on every path.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	if s.closed || s.behavior.Unreachable {
		s.mu.Unlock()
		panic(http.ErrAbortHandler) // closes the connection without an answer
	}
	s.running.Add(1)
	s.mu.Unlock()
	defer s.running.Done()

	if websocket.IsWebSocketUpgrade(r) {
		s.serveFeed(w, r)
		return
	}
	path := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1"), "/")
	body := object{}
	content, _ := io.ReadAll(r.Body)
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.UseNumber()
	readable := decoder.Decode(&body) == nil
	key, _ := body["apikey"].(string)
	delete(body, "apikey")

	s.mu.Lock()
	number := len(s.requests)
	s.requests = append(s.requests, Request{Path: path, Body: maps.Clone(body), At: time.Now()})
	var fault Fault
	if waiting := s.faults[path]; len(waiting) > 0 {
		fault, s.faults[path] = waiting[0], waiting[1:]
	}
	hangs := s.behavior.Hangs
	var queued time.Duration
	if !hangs {
		queued = s.inLine(path, body)
	}
	s.mu.Unlock()
	if hangs {
		select {
		case <-r.Context().Done():
		case <-s.stop:
		}
		panic(http.ErrAbortHandler)
	}
	s.wait(fault.Hold + queued)

	s.mu.Lock()
	var late []func()
	answer := reply{status: http.StatusOK, body: object{}}
	if !fault.Ignore && !s.closed {
		s.requests[number].Handled, s.requests[number].Mode = time.Now(), s.mode
		if !s.behavior.Updates.Early {
			s.late = &late
		}
		if readable && r.Method == http.MethodPost {
			answer = s.handle(path, key, body)
		} else {
			answer = reply{http.StatusMethodNotAllowed, object{"message": "The method is not allowed for the requested URL."}}
		}
		s.late = nil
	}
	s.mu.Unlock()
	s.wait(fault.Delay)

	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.requests[number].Answered = time.Now()
		for _, send := range late {
			send()
		}
	}()
	if fault.Drop {
		panic(http.ErrAbortHandler)
	}
	if _, there := answer.body["orderid"]; there && fault.NoOrderID {
		answer.body["orderid"] = nil
	}
	encoded, err := json.Marshal(answer.body)
	if err != nil {
		panic(err)
	}
	if fault.Status != 0 {
		answer.status, encoded = fault.Status, []byte(fault.Body)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(encoded)))
	w.WriteHeader(answer.status)
	_, _ = w.Write(encoded)
	_ = http.NewResponseController(w).Flush() // the late updates go out after this
}

// handle does one request. The lock is held.
func (s *Server) handle(path, key string, body object) reply {
	fields, known := schemas[path]
	if !known {
		return reply{http.StatusNotFound, object{"status": statusError, "message": "Not found", "path": "/api/v1" + path}}
	}
	if message := fields.check(body); message != "" {
		if path == smartOrderPath || path == cancelPath {
			return failure(http.StatusBadRequest, message).in(s.mode)
		}
		return failure(http.StatusBadRequest, message)
	}
	if key != Key {
		return wrongKey(path)
	}
	if answer, done := s.called(path, body); done {
		return answer
	}
	a := s.accounts[s.mode]
	switch path {
	case "/placeorder", smartOrderPath:
		if s.semiAuto {
			s.queued++
			s.pending = append(s.pending, Pending{ID: s.queued, Path: path, Body: body})
			return success(object{"message": "Order queued for approval in Action Center", "mode": "semi_auto", "pending_order_id": s.queued})
		}
		return s.placeOrder(path, body)
	case cancelPath:
		return s.cancelOrder(a, text(body, "orderid"))
	case "/orderstatus":
		return s.orderStatus(a, text(body, "orderid"))
	case "/orderbook":
		rows := []object{}
		for _, o := range a.orders {
			rows = append(rows, s.orderRow(a, o))
		}
		if s.shapes().BlankOrders {
			rows = []object{blankOrder()}
		}
		return success(object{"data": object{"orders": rows, "statistics": object{}}}).in(s.mode)
	case "/positionbook":
		return s.positionBook(a)
	case "/analyzer":
		return success(object{"data": object{"mode": modeName(s.mode), "analyze_mode": s.mode == trade.ModeSandbox, "total_logs": 0}})
	case TogglePath:
		return s.toggleReply(body)
	case "/ping":
		return success(object{"data": object{"message": "pong", "broker": "broker1"}})
	}
	return s.marketData(path, body)
}

func modeName(mode trade.Mode) string {
	if mode == trade.ModeSandbox {
		return "analyze"
	}
	return "live"
}

// placeOrder does /placeorder and /placesmartorder in the current mode.
func (s *Server) placeOrder(path string, body object) reply {
	a := s.accounts[s.mode]
	o := &order{
		ref:      market.Ref{Exchange: text(body, "exchange"), Symbol: text(body, "symbol")},
		product:  market.Product(textOr(body, "product", "MIS")), // the real server's default
		side:     trade.ParseSide(text(body, "action")),
		kind:     trade.PriceType(textOr(body, "pricetype", "MARKET")),
		quantity: value(body, "quantity"),
		price:    value(body, "price"),
		trigger:  value(body, "trigger_price"),
		strategy: text(body, "strategy"),
	}
	sandbox := s.mode == trade.ModeSandbox
	if path == smartOrderPath {
		if done, answer := s.aimSmartOrder(a, o, value(body, "position_size")); done {
			return answer
		}
		// Every smart order that reaches the broker makes the server forget its book.
		defer func() { s.cache = nil }()
	}

	if sandbox {
		o.quantity = o.quantity.Truncate(0)
		contract, there := s.contract(o.ref)
		price := s.prices[o.ref]
		switch {
		case !there:
			return failure(http.StatusBadRequest, fmt.Sprintf("Symbol %s not found on %s", o.ref.Symbol, o.ref.Exchange)).in(s.mode)
		case !o.quantity.IsPositive():
			return failure(http.StatusBadRequest, "Quantity must be greater than 0").in(s.mode)
		case contract.LotSize.IsPositive() && !o.quantity.Mod(contract.LotSize).IsZero():
			return failure(http.StatusBadRequest, "Quantity must be in multiples of lot size "+contract.LotSize.String()).in(s.mode)
		case o.kind == trade.PriceMarket && !price.Last.IsPositive():
			return failure(http.StatusBadRequest, fmt.Sprintf("Cannot place MARKET order for %s - unable to fetch current price. Please try again later or use LIMIT order with a specific price.", o.ref.Symbol)).in(s.mode)
		}
	}
	return success(object{"orderid": s.place(a, o).id}).in(s.mode)
}

// aimSmartOrder works out what a smart order has to do, exactly as the server
// does: it can open a position when the target or the quantity is not 0. done is
// true when there is nothing to send.
func (s *Server) aimSmartOrder(a *account, o *order, target decimal.Decimal) (done bool, answer reply) {
	if a.mode == trade.ModeSandbox {
		target, o.quantity = target.Truncate(0), o.quantity.Truncate(0)
	}
	held, _ := s.find(s.smartOrderBook(a), o.ref, o.product)
	current := held.Quantity
	switch {
	case target.IsZero() && current.IsZero() && !o.quantity.IsZero():
		return false, reply{} // a fresh trade, as the request says
	case target.Equal(current):
		message := "Positions Already Matched. No Action needed."
		if a.mode == trade.ModeSandbox && o.quantity.IsZero() {
			message = "No OpenPosition Found. Not placing Exit order."
		}
		if a.mode == trade.ModeLive && o.quantity.IsZero() && s.behavior.FlatIsError {
			return true, failure(http.StatusInternalServerError, "No OpenPosition Found. Not placing Exit order.")
		}
		return true, success(object{"message": message}).in(a.mode)
	}
	change := target.Sub(current)
	o.side, o.quantity, o.kind = trade.Buy, change.Abs(), trade.PriceMarket
	if change.IsNegative() {
		o.side = trade.Sell
	}
	return false, reply{}
}

func (s *Server) cancelOrder(a *account, id string) reply {
	if s.semiAuto && a.mode == trade.ModeLive {
		return failure(http.StatusForbidden, "Cancel order operation is not allowed in Semi-Auto mode. Please switch to Auto mode to cancel orders.")
	}
	o := a.order(id)
	switch {
	case o == nil && a.mode == trade.ModeSandbox:
		return failure(http.StatusNotFound, "Order "+id+" not found").in(a.mode)
	case o == nil:
		return failure(http.StatusBadRequest, "no such order")
	case o.ended() && a.mode == trade.ModeSandbox:
		return failure(http.StatusBadRequest, "Cannot cancel order in "+o.status+" status").in(a.mode)
	case o.ended():
		return failure(http.StatusBadRequest, "the order is no longer open")
	}
	if !s.behavior.IgnoreCancels {
		o.cancelled = true
		s.after(s.behavior.CancelDelay, func() {
			if !o.ended() {
				s.end(a, o, statusCancelled, "")
			}
		})
	}
	answer := success(object{"orderid": id}).in(a.mode)
	if a.mode == trade.ModeSandbox {
		answer.body["message"] = "Order cancelled successfully"
	}
	return answer
}

// restStatus is the status as the REST API writes it: it calls a stop that waits
// for its trigger open.
func restStatus(o *order) string {
	if o.status == statusTrigger {
		return statusOpen
	}
	return o.status
}

// orderRow is one order the way the server sends it: with every price rounded to two
// decimal places, however fine the steps of the contract are.
func (s *Server) orderRow(a *account, o *order) object {
	price := o.price.Round(2)
	if o.kind == trade.PriceMarket {
		price = decimal.Zero
	}
	row := object{
		"orderid": o.id, "symbol": o.ref.Symbol, "exchange": o.ref.Exchange, "action": o.side, "quantity": num(o.quantity),
		"price": num(price), "trigger_price": num(o.trigger.Round(2)), "pricetype": o.kind, "product": o.product,
		"order_status": restStatus(o), "timestamp": o.at.Format(time.DateTime),
	}
	if a.mode == trade.ModeSandbox {
		row["average_price"] = num(o.average().Round(2))
		row["pending_quantity"] = num(o.quantity.Sub(o.filled))
		row["rejection_reason"] = o.reason
		row["strategy"] = o.strategy
	}
	if a.mode == trade.ModeSandbox || !s.behavior.HideFilled {
		row["filled_quantity"] = num(s.toldFilled(a, o))
	}
	return row
}

// toldFilled is how much of an order has filled as the server says it.
func (s *Server) toldFilled(a *account, o *order) decimal.Decimal {
	if s.behavior.ZeroFilled && a.mode == trade.ModeLive && o.status == statusCancelled {
		return decimal.Zero
	}
	return o.filled
}

func (s *Server) orderStatus(a *account, id string) reply {
	o := a.order(id)
	if o == nil {
		return failure(http.StatusNotFound, "Order "+id+" not found").in(a.mode)
	}
	row := s.orderRow(a, o)
	if a.mode == trade.ModeSandbox {
		row["price_type"] = row["pricetype"]
		delete(row, "pricetype")
		delete(row, "rejection_reason")
	} else {
		// The price of the first trade only, and only once the order is complete.
		row["average_price"] = json.Number("0.0")
		if o.status == statusComplete {
			first := slices.IndexFunc(a.trades, func(t trade.Trade) bool { return t.OrderID == id })
			row["average_price"] = num(a.trades[first].Price.Round(2))
		}
	}
	return success(object{"data": row}).in(a.mode)
}

func (s *Server) positionBook(a *account) reply {
	rows := []object{}
	for _, h := range s.brokerBook(a) {
		if h.Quantity.IsZero() && s.behavior.HideFlatRows {
			continue
		}
		contract, _ := s.contract(h.Ref)
		last := s.prices[h.Ref].Last
		multiplier := decimal.NewFromInt(1)
		row := object{
			"symbol": h.Symbol, "exchange": h.Exchange, "product": h.Product, "quantity": num(h.Quantity),
			"average_price": num(h.Average.Round(2)), "ltp": num(last.Round(2)),
		}
		if s.shapes().NoPositionPrice {
			row["ltp"] = 0
		}
		if contract.Multiplier.IsPositive() {
			multiplier = contract.Multiplier
			row["lot_size"] = num(multiplier)
		}
		row["pnl"] = num(last.Sub(h.Average).Mul(h.Quantity).Add(h.Realized).Mul(multiplier).Round(2))
		rows = append(rows, row)
	}
	return success(object{"data": rows}).in(a.mode)
}

// field is what a request schema says about one field.
type field struct {
	name     string
	required bool
	number   bool
	allowed  []string
	check    func(decimal.Decimal) string // for a number
}

type schema []field

func required(names ...string) schema {
	var out schema
	for _, name := range names {
		out = append(out, field{name: name, required: true})
	}
	return out
}

func notNegative(what string) func(decimal.Decimal) string {
	return func(d decimal.Decimal) string {
		if d.IsNegative() {
			return what + " must be a non-negative number."
		}
		return ""
	}
}

func orderSchema(more ...field) schema {
	return append(schema{
		{name: "strategy", required: true},
		{name: "exchange", required: true},
		{name: "symbol", required: true},
		{name: "action", required: true, allowed: []string{"BUY", "SELL", "buy", "sell"}},
		{name: "pricetype", allowed: []string{"MARKET", "LIMIT", "SL", "SL-M"}},
		{name: "product", allowed: []string{"MIS", "NRML", "CNC"}},
		{name: "price", number: true, check: notNegative("Price")},
		{name: "trigger_price", number: true, check: notNegative("Trigger price")},
		{name: "disclosed_quantity", number: true, check: notNegative("Disclosed quantity")},
	}, more...)
}

// schemas are the request bodies the server accepts, apart from the key.
var schemas = map[string]schema{
	"/ping": {}, "/analyzer": {}, "/orderbook": {}, "/positionbook": {}, "/intervals": {},
	TogglePath:     required("mode"),
	"/orderstatus": required("strategy", "orderid"),
	cancelPath:     required("strategy", "orderid"),
	"/placeorder": orderSchema(field{name: "quantity", required: true, number: true, check: func(d decimal.Decimal) string {
		if !d.IsPositive() {
			return "Quantity must be a positive number."
		}
		return ""
	}}),
	smartOrderPath: orderSchema(
		field{name: "quantity", required: true, number: true, check: notNegative("Quantity")},
		field{name: "position_size", required: true, number: true},
	),
	"/quotes": required("symbol", "exchange"), "/depth": required("symbol", "exchange"), "/symbol": required("symbol", "exchange"),
	"/multiquotes": {{name: "symbols", required: true}},
	"/history":     required("symbol", "exchange", "interval", "start_date", "end_date"),
	"/expiry": append(required("symbol", "exchange"),
		field{name: "instrumenttype", required: true, allowed: []string{"futures", "options"}}),
	"/optionchain":    append(required("underlying", "exchange", "expiry_date"), field{name: "strike_count", number: true}),
	"/search":         append(required("query"), field{name: "exchange"}),
	"/market/timings": required("date"),
}

// check returns the server's complaint about a body, or "". The real one writes
// it as a Python dictionary, and so does this.
func (fields schema) check(body object) string {
	complain := func(name, text string) string { return fmt.Sprintf("{'%s': ['%s']}", name, text) }
	for _, name := range slices.Sorted(maps.Keys(body)) {
		if !slices.ContainsFunc(fields, func(f field) bool { return f.name == name }) {
			return complain(name, "Unknown field.")
		}
	}
	for _, f := range fields {
		raw, there := body[f.name]
		word, _ := raw.(string)
		switch {
		case !there && f.required:
			return complain(f.name, "Missing data for required field.")
		case !there:
			continue
		case len(f.allowed) > 0 && !slices.Contains(f.allowed, word):
			return complain(f.name, "Must be one of: "+strings.Join(f.allowed, ", ")+".")
		case f.number:
			number, ok := raw.(json.Number)
			if !ok {
				return complain(f.name, "Not a valid number.")
			}
			if f.check != nil {
				if text := f.check(decimal.RequireFromString(number.String())); text != "" {
					return complain(f.name, text)
				}
			}
		}
	}
	if raw, there := body["quantity"].(json.Number); there {
		quantity := decimal.RequireFromString(raw.String())
		if market.Lookup(text(body, "exchange")).Kind != market.ExchangeCrypto && !quantity.IsInteger() {
			return complain("quantity", fmt.Sprintf("Fractional quantity (%s) is not allowed for non-crypto exchanges.", quantity))
		}
	}
	return ""
}

func text(body object, name string) string {
	word, _ := body[name].(string)
	return word
}

func textOr(body object, name, otherwise string) string {
	if word := text(body, name); word != "" {
		return word
	}
	return otherwise
}

func value(body object, name string) decimal.Decimal {
	number, _ := body[name].(json.Number)
	d, _ := decimal.NewFromString(number.String())
	return d
}
