package stream

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/url"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/marketcalls/openalgo-cli/internal/wire"
)

const (
	// maxTicks is how many ticks wait for a slow owner before the oldest are
	// dropped.
	maxTicks = 4096

	// The time between attempts to connect doubles from the first to the second
	// of these. It starts over when a connection has lasted longer than maxDelay.
	firstDelay = 500 * time.Millisecond
	maxDelay   = 10 * time.Second
	// refusedDelay is the time before a key that was refused is tried again.
	refusedDelay = 30 * time.Second
	// rejectedDelay is the time after which instruments the server would not
	// subscribe are asked for again.
	rejectedDelay = 30 * time.Second

	handshakeTimeout = 15 * time.Second
	writeTimeout     = 10 * time.Second
	// A connection on which nothing arrives for deadTime, not even the answer to a
	// ping, is gone. The server can be busy for many seconds while it subscribes a
	// long list at the broker, and answers nothing then.
	pingTime = 10 * time.Second
	deadTime = 45 * time.Second
)

// levels lists the levels from low to high.
var levels = []Level{ModeLTP, ModeQuote, ModeDepth}

// live is the Session that Open returns.
type live struct {
	cfg     SessionConfig
	log     *slog.Logger
	stop    context.CancelFunc
	running sync.WaitGroup

	ticks  *queue[Tick]
	orders *queue[OrderUpdate]
	states *queue[State]

	mu      sync.Mutex
	wanted  map[Subscription]bool
	changed chan struct{} // holds a token after wanted was changed

	// told is the newest state the owner was sent. Only the goroutine of run uses
	// it.
	told *State
}

// Open starts a session. It returns at once; see Session.
func Open(cfg SessionConfig) Session {
	ctx, stop := context.WithCancel(context.Background())
	s := &live{
		cfg: cfg, log: cfg.Log, stop: stop,
		ticks: newQueue[Tick](maxTicks), orders: newQueue[OrderUpdate](0), states: newQueue[State](0),
		wanted: map[Subscription]bool{}, changed: make(chan struct{}, 1),
	}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	s.start(func() { s.ticks.deliver(ctx.Done()) })
	s.start(func() { s.orders.deliver(ctx.Done()) })
	s.start(func() { s.states.deliver(ctx.Done()) })
	s.start(func() { s.run(ctx) })
	return s
}

func (s *live) Ticks() <-chan Tick         { return s.ticks.out }
func (s *live) Orders() <-chan OrderUpdate { return s.orders.out }
func (s *live) States() <-chan State       { return s.states.out }

func (s *live) Close() error {
	s.stop()
	s.running.Wait()
	return nil
}

func (s *live) SetSubscriptions(wanted []Subscription) {
	highest := map[market.Ref]Level{}
	for _, sub := range wanted {
		if old, there := highest[sub.Ref]; !there || slices.Index(levels, sub.Level) > slices.Index(levels, old) {
			highest[sub.Ref] = sub.Level
		}
	}
	next := map[Subscription]bool{}
	for ref, level := range highest {
		next[Subscription{ref, level}] = true
		if level == ModeDepth {
			// The order book of some brokers comes without the last price, and the
			// quotes of others without bid and ask. Stops run on the last price.
			next[Subscription{ref, ModeQuote}] = true
		}
	}
	s.mu.Lock()
	s.wanted = next
	s.mu.Unlock()
	signal(s.changed)
}

// start runs work in a goroutine that Close waits for. A bug in it is logged and
// must not end the program, which may be guarding a position.
func (s *live) start(work func()) {
	s.running.Add(1)
	go func() {
		defer s.running.Done()
		defer func() {
			if fault := recover(); fault != nil {
				s.log.Error("the price feed failed", "fault", s.clean(fmt.Sprint(fault)), "stack", string(debug.Stack()))
			}
		}()
		work()
	}()
}

// clean makes a text fit to be shown and logged. A server can repeat the key in
// a message.
func (s *live) clean(text string) string {
	if s.cfg.APIKey != "" {
		text = strings.ReplaceAll(text, s.cfg.APIKey, "[REDACTED]")
	}
	return wire.Line(text)
}

// refusedError means that the server did not accept the API key.
type refusedError struct{ message string }

func (e *refusedError) Error() string { return e.message }

// run keeps a connection up until ctx ends.
func (s *live) run(ctx context.Context) {
	delay := firstDelay
	for {
		started := time.Now()
		err := s.connect(ctx)
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) > maxDelay {
			delay = firstDelay
		}
		wait := delay
		delay = min(2*delay, maxDelay)

		state := State{Status: Connecting, Message: s.clean(err.Error())}
		var refused *refusedError
		if errors.As(err, &refused) {
			state.Status, wait = Refused, refusedDelay
		}
		s.log.Warn("the price feed is not connected", "reason", state.Message, "next_attempt_in", wait.String())
		s.tell(state)

		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return
		}
	}
}

// tell sends the owner a state, unless it says nothing new.
func (s *live) tell(state State) {
	state.At, state.Dropped = time.Now(), s.ticks.droppedSoFar()
	if old := s.told; old != nil && old.Status == state.Status && old.Message == state.Message &&
		old.OrderUpdates == state.OrderUpdates && old.Dropped == state.Dropped && maps.Equal(old.Rejected, state.Rejected) {
		return
	}
	state.Rejected = maps.Clone(state.Rejected)
	s.told = &state
	s.states.put(state)
}

// link is one connection and what has been asked for on it.
type link struct {
	*live
	conn    *websocket.Conn
	control *queue[frame] // every frame that is not a price or an order update
	pings   chan string   // from the server, to be answered

	ready bool // the key was accepted
	state State
	have  map[Subscription]bool // what has been asked for
	// refused holds what the server would not subscribe, with the reason.
	refused map[Subscription]string
	// requests holds the subscribe requests that have no answer yet.
	requests map[string]request
	number   int // of the newest request
}

type request struct {
	level Level
	refs  []market.Ref
}

// connect opens a connection and serves it until it ends, and returns why.
func (s *live) connect(ctx context.Context) (err error) {
	defer func() {
		if fault := recover(); fault != nil {
			s.log.Error("the price feed failed", "fault", s.clean(fmt.Sprint(fault)), "stack", string(debug.Stack()))
			err = errors.New("the price feed failed inside this program")
		}
	}()
	conn, err := s.dial(ctx)
	if err != nil {
		return err
	}
	defer conn.Close() // also ends the reader
	// Close must not wait long for a server that takes nothing any more.
	defer context.AfterFunc(ctx, func() { _ = conn.NetConn().SetDeadline(time.Now().Add(time.Second)) })()
	l := &link{
		live: s, conn: conn, control: newQueue[frame](0), pings: make(chan string, 1),
		state: State{Status: Connected, Rejected: map[market.Ref]string{}},
		have:  map[Subscription]bool{}, refused: map[Subscription]string{}, requests: map[string]request{},
	}
	ended := make(chan error, 1)
	s.start(func() {
		err := errors.New("the price feed failed inside this program")
		defer func() { ended <- err }()
		err = l.read()
	})
	reason, reading := l.serve(ctx, ended)
	_ = conn.Close()
	if reading {
		<-ended
	}
	return reason
}

func (s *live) dial(ctx context.Context) (*websocket.Conn, error) {
	dialer := websocket.Dialer{Proxy: http.ProxyFromEnvironment, HandshakeTimeout: handshakeTimeout, NetDialContext: s.cfg.Dial}
	header := http.Header{}
	if s.cfg.UserAgent != "" {
		header.Set("User-Agent", s.cfg.UserAgent)
	}
	conn, resp, err := dialer.DialContext(ctx, s.cfg.URL, header)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err == nil {
		return conn, nil
	}
	server := "the server"
	if parsed, parseErr := url.Parse(s.cfg.URL); parseErr == nil && parsed.Host != "" {
		server = parsed.Host
	}
	if resp != nil {
		return nil, fmt.Errorf("the price feed at %s answered HTTP %d", server, resp.StatusCode)
	}
	return nil, fmt.Errorf("could not connect to the price feed at %s: %w", server, err)
}

// read takes everything off the network until the connection ends. It never
// waits for anything else, not even to answer a ping, because one slow client
// delays every other client of the server.
func (l *link) read() error {
	alive := func() { _ = l.conn.SetReadDeadline(time.Now().Add(deadTime)) }
	l.conn.SetPongHandler(func(string) error {
		alive()
		return nil
	})
	l.conn.SetPingHandler(func(data string) error {
		alive()
		select {
		case l.pings <- data:
		default: // the one before is not answered yet, and one answer is enough
		}
		return nil
	})
	alive()
	for {
		_, data, err := l.conn.ReadMessage()
		if err != nil {
			return readFailure(err)
		}
		alive()
		l.receive(data, time.Now())
	}
}

// Close codes of the server.
const (
	closeNotAuthenticated = 4401
	closeSignedOut        = 4403
)

func readFailure(err error) error {
	var closed *websocket.CloseError
	var netErr net.Error
	switch {
	case websocket.IsCloseError(err, closeNotAuthenticated, closeSignedOut):
		return &refusedError{"the server ended the connection because the API key was not accepted"}
	case websocket.IsCloseError(err, websocket.CloseServiceRestart):
		return errors.New("the server is starting its price feed again")
	case errors.As(err, &closed) && closed.Text != "":
		return fmt.Errorf("the server closed the price feed: %s", closed.Text)
	case errors.As(err, &netErr) && netErr.Timeout():
		return fmt.Errorf("the price feed has been silent for %d seconds", int(deadTime.Seconds()))
	}
	return lost(err)
}

// receive passes one frame on to where it belongs.
func (l *link) receive(data []byte, at time.Time) {
	var f frame
	if err := wire.Decode(data, &f); err != nil {
		l.log.Warn("a frame of the price feed cannot be read", "size", len(data))
		return
	}
	switch f.Type {
	case TypeMarketData:
		if tick, ok := f.tick(at); ok {
			l.ticks.put(tick)
		}
	case TypeOrderUpdate:
		order, err := trade.ParseOrder(data)
		if err != nil || order.ID == "" {
			l.log.Warn("an order update without an order id was left out")
			return
		}
		l.orders.put(OrderUpdate{Order: order, Mode: trade.ParseMode(string(f.Mode)), ReceivedAt: at})
	default:
		l.control.put(f)
	}
}

// serve talks to the server until the connection ends, and returns why. reading
// is false when the end came from the reader, which has then stopped.
func (l *link) serve(ctx context.Context, ended <-chan error) (reason error, reading bool) {
	answer := time.NewTimer(DefaultAckTimeout)
	defer answer.Stop()
	ping := time.NewTicker(pingTime)
	defer ping.Stop()
	count := time.NewTicker(time.Second) // tells the owner about dropped ticks
	defer count.Stop()
	again := time.NewTicker(rejectedDelay)
	defer again.Stop()

	if err := l.send(map[string]any{"action": "authenticate", "api_key": l.cfg.APIKey}); err != nil {
		return err, true
	}
	for {
		var err error
		select {
		case <-ctx.Done():
			closeConn(l.conn)
			return ctx.Err(), true
		case err := <-ended:
			// The reason may be in a frame that came just before the end.
			return cmp.Or(l.handleAll(), err), false
		case <-l.control.wake:
			err = l.handleAll()
		case <-l.changed:
			err = l.update()
		case <-answer.C:
			if !l.ready {
				err = errors.New("the server did not answer the API key in time")
			}
		case <-again.C:
			err = l.askAgain()
		case data := <-l.pings:
			err = l.sendControl(websocket.PongMessage, data)
		case <-ping.C:
			err = l.sendControl(websocket.PingMessage, "")
		case <-count.C:
			if l.ready {
				l.tell(l.state)
			}
		}
		if err != nil {
			return err, true
		}
	}
}

func (l *link) send(message map[string]any) error {
	data, err := json.Marshal(message)
	if err != nil {
		return err
	}
	_ = l.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	return lost(l.conn.WriteMessage(websocket.TextMessage, data))
}

func (l *link) sendControl(kind int, data string) error {
	return lost(l.conn.WriteControl(kind, []byte(data), time.Now().Add(writeTimeout)))
}

func lost(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("the connection to the price feed was lost: %w", err)
}

func (l *link) handleAll() error {
	for {
		f, ok := l.control.take()
		if !ok {
			return nil
		}
		if err := l.handle(f); err != nil {
			return err
		}
	}
}

// ordersRequest is the number of the request for order updates.
const ordersRequest = "orders"

// handle acts on an answer of the server. An error ends the connection.
func (l *link) handle(f frame) error {
	message := cmp.Or(string(f.Message), string(f.Code), "the server gave no reason")
	asked, known := l.requests[string(f.RequestID)]
	switch {
	case !l.ready && f.Status == statusError:
		if f.Code == "AUTHENTICATION_ERROR" {
			return &refusedError{message}
		}
		// The socket stays open, but nothing would ever arrive on it.
		return errors.New(message)

	case !l.ready && f.Type == "auth" && f.Status == statusSuccess:
		l.ready = true
		if err := l.send(map[string]any{"action": subscribeOrders, "request_id": ordersRequest}); err != nil {
			return err
		}
		return l.update()

	case f.Type == subscribeOrders && f.Status == statusSuccess:
		l.state.OrderUpdates = true

	case f.Type == subscribePrices && f.Status != statusError:
		delete(l.requests, string(f.RequestID))
		var results []result
		_ = wire.Decode(f.Subscriptions, &results)
		for _, r := range results {
			ref := market.Ref{Exchange: string(r.Exchange), Symbol: string(r.Symbol)}
			for _, level := range levels {
				sub := Subscription{ref, level}
				if !l.have[sub] || known && level != asked.level {
					continue // an answer to a wish that has changed since
				}
				if r.Status == statusSuccess {
					delete(l.refused, sub)
				} else {
					l.refused[sub] = l.clean(cmp.Or(string(r.Message), "the server gave no reason"))
				}
			}
		}

	case f.Status == statusError && known:
		if f.Code == "NOT_AUTHENTICATED" || strings.HasPrefix(string(f.Code), "BROKER_") {
			return errors.New(message)
		}
		delete(l.requests, string(f.RequestID))
		for _, ref := range asked.refs {
			if sub := (Subscription{ref, asked.level}); l.have[sub] {
				l.refused[sub] = l.clean(message)
			}
		}

	case f.Status == statusError:
		l.log.Warn("the price feed reported an error", "code", l.clean(string(f.Code)), "message", l.clean(message))
	}
	if l.ready {
		l.report()
	}
	return nil
}

// report tells the owner how things are. An instrument counts as rejected when
// nothing of it could be subscribed.
func (l *link) report() {
	l.state.Rejected = map[market.Ref]string{}
	for _, level := range levels {
		for sub, reason := range l.refused {
			if sub.Level == level {
				l.state.Rejected[sub.Ref] = reason
			}
		}
	}
	for sub := range l.have {
		if _, refused := l.refused[sub]; !refused {
			delete(l.state.Rejected, sub.Ref)
		}
	}
	l.tell(l.state)
}

// update asks for what is wanted now and was not before. It subscribes before it
// unsubscribes, so that an instrument whose level changes has prices all the
// time.
func (l *link) update() error {
	if !l.ready {
		return nil
	}
	l.mu.Lock()
	wanted := l.wanted // never changed after it was set
	l.mu.Unlock()

	add, remove := map[Level][]market.Ref{}, map[Level][]market.Ref{}
	for sub := range wanted {
		if !l.have[sub] {
			add[sub.Level] = append(add[sub.Level], sub.Ref)
		}
	}
	for sub := range l.have {
		if !wanted[sub] {
			remove[sub.Level] = append(remove[sub.Level], sub.Ref)
			delete(l.refused, sub)
		}
	}
	l.have = wanted

	if err := l.ask(subscribePrices, add); err != nil {
		return err
	}
	if err := l.ask("unsubscribe", remove); err != nil {
		return err
	}
	l.report()
	return nil
}

// askAgain subscribes what was refused. It stays refused until the server says
// otherwise.
func (l *link) askAgain() error {
	again := map[Level][]market.Ref{}
	for sub := range l.refused {
		again[sub.Level] = append(again[sub.Level], sub.Ref)
	}
	return l.ask(subscribePrices, again)
}

// ask sends one request for each level, the order book last: where a broker
// serves only the newest request for an instrument, that is the one with most in
// it.
func (l *link) ask(action string, instruments map[Level][]market.Ref) error {
	for _, level := range levels {
		refs := instruments[level]
		if len(refs) == 0 {
			continue
		}
		slices.SortFunc(refs, func(a, b market.Ref) int { return cmp.Compare(a.Name(), b.Name()) })
		symbols := make([]map[string]string, len(refs))
		for i, ref := range refs {
			symbols[i] = map[string]string{"symbol": ref.Symbol, "exchange": ref.Exchange}
		}
		l.number++
		id := strconv.Itoa(l.number)
		if action == subscribePrices {
			l.requests[id] = request{level: level, refs: refs}
		}
		if err := l.send(map[string]any{"action": action, "symbols": symbols, "mode": level, "request_id": id}); err != nil {
			return err
		}
	}
	return nil
}
