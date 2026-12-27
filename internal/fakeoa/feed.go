package fakeoa

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// CloseServiceRestart is the close code the server uses when the broker's login
// has changed.
const CloseServiceRestart = websocket.CloseServiceRestart

const (
	// authTimeout is how long a client may take to send its key.
	authTimeout = 15 * time.Second
	// pingTime is the time between the server's pings, and how long it waits for
	// an answer to one.
	pingTime = 20 * time.Second
)

// levelsByName are the server's data modes.
var levelsByName = map[string]int{"LTP": 1, "Quote": 2, "Depth": 3}

// feedClient is one WebSocket connection.
type feedClient struct {
	server *Server
	conn   *websocket.Conn

	// The server's lock guards these.
	ready  bool // the key was accepted
	orders bool
	levels map[market.Ref]map[string]bool

	mu     sync.Mutex
	queue  [][]byte // a nil entry closes the connection
	ending int      // the close code, or 0 to close without a word
	wake   chan struct{}
}

func (s *Server) serveFeed(w http.ResponseWriter, r *http.Request) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	c := &feedClient{server: s, conn: conn, levels: map[market.Ref]map[string]bool{}, wake: make(chan struct{}, 1)}
	s.mu.Lock()
	s.clients[c] = true
	closed := s.closed
	s.mu.Unlock()
	if closed {
		c.close(0)
	}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		c.write()
	}()
	c.read()
	s.mu.Lock()
	delete(s.clients, c)
	s.mu.Unlock()
	c.close(0)
	<-finished
}

// send queues a frame, so that a client that does not read holds up no one.
func (c *feedClient) send(frame []byte) {
	c.mu.Lock()
	c.queue = append(c.queue, frame)
	c.mu.Unlock()
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *feedClient) say(message object) {
	encoded, err := json.Marshal(message)
	if err != nil {
		panic(err)
	}
	c.send(encoded)
}

// close ends the connection after the frames that wait. The first code stays.
func (c *feedClient) close(code int) {
	c.mu.Lock()
	if c.ending == 0 {
		c.ending = code
	}
	c.mu.Unlock()
	c.send(nil)
}

func (c *feedClient) write() {
	defer func() { _ = c.conn.Close() }()
	ping := time.NewTicker(pingTime)
	defer ping.Stop()
	for {
		select {
		case <-ping.C:
			if c.conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(pingTime)) != nil {
				return
			}
		case <-c.wake:
		}
		c.mu.Lock()
		queue, code := c.queue, c.ending
		c.queue = nil
		c.mu.Unlock()
		for _, frame := range queue {
			if frame == nil {
				if code != 0 {
					_ = c.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, "closed by the server"), time.Now().Add(time.Second))
				}
				return
			}
			_ = c.conn.SetWriteDeadline(time.Now().Add(pingTime))
			if c.conn.WriteMessage(websocket.TextMessage, frame) != nil {
				return
			}
		}
	}
}

func (c *feedClient) read() {
	alive := func(string) error { return c.conn.SetReadDeadline(time.Now().Add(2 * pingTime)) }
	c.conn.SetPongHandler(alive)
	_ = c.conn.SetReadDeadline(time.Now().Add(authTimeout))
	for {
		_, data, err := c.conn.ReadMessage()
		if err != nil {
			c.server.mu.Lock()
			ready := c.ready
			c.server.mu.Unlock()
			if !ready {
				c.close(4401)
			}
			return
		}
		var request feedRequest
		if json.Unmarshal(data, &request) != nil {
			c.fail("PROCESSING_ERROR", "Invalid JSON format", nil)
			continue
		}
		c.server.mu.Lock()
		c.handle(request)
		ready := c.ready
		c.server.mu.Unlock()
		if ready {
			_ = alive("")
		}
	}
}

type feedRequest struct {
	Action    string          `json:"action"`
	Key       string          `json:"api_key"`
	Mode      string          `json:"mode"`
	RequestID json.RawMessage `json:"request_id"`
	Symbols   []market.Ref    `json:"symbols"`
}

func (c *feedClient) fail(code, message string, id json.RawMessage) {
	c.say(withID(object{"status": statusError, "code": code, "message": message}, id))
}

// withID repeats the number of the request, as the server does.
func withID(message object, id json.RawMessage) object {
	if id != nil {
		message["request_id"] = id
	}
	return message
}

// handle does one request of a client. The server's lock is held.
func (c *feedClient) handle(r feedRequest) {
	feed := c.server.behavior.Feed
	if r.Action == "authenticate" {
		switch {
		case feed.RefuseKey || r.Key != Key:
			c.fail("AUTHENTICATION_ERROR", "Invalid API key", nil)
		case feed.BrokerDown:
			c.fail("BROKER_CONNECTION_ERROR", "Failed to connect to broker", nil)
		default:
			c.ready = true
			c.say(object{
				"type": "auth", "status": statusSuccess, "message": "Authentication successful", "broker": "broker1", "user_id": "user",
				"supported_features": object{"ltp": true, "quote": true, "depth": true},
			})
		}
		return
	}
	if !c.ready {
		c.fail("NOT_AUTHENTICATED", "You must authenticate first", r.RequestID)
		return
	}
	switch r.Action {
	case "subscribe":
		c.subscribe(r, feed)
	case "unsubscribe":
		done := []object{}
		for _, ref := range r.Symbols {
			delete(c.levels[ref], r.Mode)
			done = append(done, object{"symbol": ref.Symbol, "exchange": ref.Exchange, "status": statusSuccess})
		}
		c.say(withID(object{"type": "unsubscribe", "status": statusSuccess, "message": "Unsubscription processing complete", "successful": done, "failed": []object{}, "broker": "broker1"}, r.RequestID))
	case "subscribe_orders":
		if feed.NoOrders {
			c.fail("SERVER_ERROR", "Order updates are not available", r.RequestID)
			return
		}
		c.orders = true
		c.say(withID(object{"type": "subscribe_orders", "status": statusSuccess, "message": "Subscribed to order updates"}, r.RequestID))
	case "unsubscribe_orders":
		c.orders = false
		c.say(withID(object{"type": "unsubscribe_orders", "status": statusSuccess}, r.RequestID))
	default:
		c.fail("INVALID_ACTION", "Invalid action: "+r.Action, r.RequestID)
	}
}

func (c *feedClient) subscribe(r feedRequest, feed Feed) {
	if levelsByName[r.Mode] == 0 {
		c.fail("INVALID_MODE", "Invalid mode: "+r.Mode, r.RequestID)
		return
	}
	if len(r.Symbols) == 0 {
		c.fail("INVALID_PARAMETERS", "At least one symbol must be specified", r.RequestID)
		return
	}
	status := statusSuccess
	results := []object{}
	var accepted []market.Ref
	for _, ref := range r.Symbols {
		result := object{"symbol": ref.Symbol, "exchange": ref.Exchange, "status": statusSuccess, "mode": r.Mode, "message": "Subscribed"}
		reason := feed.Reject[ref]
		if _, known := c.server.contract(ref); !known && reason == "" {
			reason = "Symbol not found"
		}
		if reason != "" {
			result["status"], result["message"], status = statusError, reason, "partial"
		} else {
			if c.levels[ref] == nil {
				c.levels[ref] = map[string]bool{}
			}
			c.levels[ref][r.Mode] = true
			accepted = append(accepted, ref)
		}
		results = append(results, result)
	}
	c.say(withID(object{"type": "subscribe", "status": status, "subscriptions": results, "message": "Subscription processing complete", "broker": "broker1"}, r.RequestID))
	if feed.NoFirst {
		return
	}
	for _, ref := range accepted {
		c.server.publishTo(c, ref, c.server.prices[ref])
	}
}

// publish pushes a price to everyone who asked for the instrument.
func (s *Server) publish(ref market.Ref, price Price) {
	for c := range s.clients {
		s.publishTo(c, ref, price)
	}
}

func (s *Server) publishTo(c *feedClient, ref market.Ref, price Price) {
	if s.behavior.Feed.Silent {
		return
	}
	if asked := c.levels[ref]; s.behavior.Feed.Apart && asked["Depth"] {
		if asked["Quote"] {
			c.price(ref, "Quote", object{"ltp": num(price.Last), "volume": num(s.volumes[ref]), "timestamp": time.Now().UnixMilli()})
		}
		c.price(ref, "Depth", object{"depth": object{"buy": levels(price.Bid), "sell": levels(price.Ask)}, "timestamp": time.Now().UnixMilli()})
		return
	}
	// Each level that was asked for gets a frame of its own, with the same price.
	for _, level := range []string{"LTP", "Quote", "Depth"} {
		if !c.levels[ref][level] {
			continue
		}
		data := object{"ltp": num(price.Last), "timestamp": time.Now().UnixMilli()}
		if level != "LTP" {
			data["volume"] = num(s.volumes[ref])
			data["open"], data["high"], data["low"], data["close"] = num(price.Last), num(price.Last), num(price.Last), num(price.Last)
		}
		switch level {
		case "Quote":
			if !s.behavior.Feed.Apart {
				data["bid_price"], data["ask_price"] = num(price.Bid), num(price.Ask)
			}
		case "Depth":
			data["depth"] = object{"buy": levels(price.Bid), "sell": levels(price.Ask)}
		}
		c.price(ref, level, data)
	}
}

func (c *feedClient) price(ref market.Ref, level string, data object) {
	c.say(object{
		"type": "market_data", "symbol": ref.Symbol, "exchange": ref.Exchange, "mode": levelsByName[level], "broker": "broker1", "data": data,
	})
}

// push sends the state of an order to everyone who asked for order updates.
func (s *Server) push(a *account, o *order) {
	how := s.behavior.Updates
	if how.Off {
		return
	}
	filled := s.toldFilled(a, o)
	pending := o.quantity.Sub(filled)
	if a.mode == trade.ModeSandbox && o.status == statusOpen {
		pending = decimal.Zero // the sandbox sends zeros until something fills
	}
	frame := object{
		"type": "order_update", "user_id": "user", "mode": modeName(a.mode), "broker": "broker1", "orderid": o.id,
		"symbol": o.ref.Symbol, "exchange": o.ref.Exchange, "action": o.side, "quantity": num(o.quantity), "price": num(o.price),
		"trigger_price": num(o.trigger), "pricetype": o.kind, "product": o.product, "order_status": o.status,
		"filled_quantity": num(filled), "pending_quantity": num(pending), "average_price": num(o.average().Round(2)), "rejection_reason": o.reason,
	}
	send := func() {
		s.after(how.Delay, func() {
			for c := range s.clients {
				if !c.orders {
					continue
				}
				c.say(frame)
				if how.Twice {
					c.say(frame)
				}
			}
		})
	}
	if how.Reversed && !o.ended() {
		o.held = append(o.held, send)
		return
	}
	sends := append([]func(){send}, o.held...)
	o.held = nil
	for _, send := range sends {
		if s.late != nil && a.mode == trade.ModeLive {
			*s.late = append(*s.late, send)
		} else {
			send()
		}
	}
}

// DropFeed closes every WebSocket connection, with a close code or, when it is
// 0, without a word.
func (s *Server) DropFeed(code int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.clients {
		c.close(code)
	}
}

// Broadcast pushes a frame, word for word, to every client.
func (s *Server) Broadcast(frame string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.clients {
		c.send([]byte(frame))
	}
}

// Subscribed returns the highest level each instrument is subscribed at, over
// all clients: LTP, Quote or Depth.
func (s *Server) Subscribed() map[market.Ref]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[market.Ref]string{}
	for c := range s.clients {
		for ref, names := range c.levels {
			for name, on := range names {
				if on && levelsByName[name] > levelsByName[out[ref]] {
					out[ref] = name
				}
			}
		}
	}
	return out
}

// FeedClients returns how many authenticated WebSocket clients there are.
func (s *Server) FeedClients() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for c := range s.clients {
		if c.ready {
			count++
		}
	}
	return count
}
