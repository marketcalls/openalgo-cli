// Package fakeoa is an OpenAlgo server in memory, for tests and for trying the
// scalping terminal by hand. It speaks the REST API and the WebSocket protocol,
// keeps a true record of orders and positions for the live and the sandbox side,
// and can misbehave in every way the real server and the brokers behind it do.
//
// It is never part of the released program and must not be imported by it.
//
// A test drives it like this:
//
//	server := fakeoa.New(fakeoa.Config{})
//	defer server.Close()
//	gateway := trade.New(trade.Config{BaseURL: server.BaseURL(), APIKey: fakeoa.Key, Dial: server.Dial})
//	server.Move(fakeoa.Call, "100.50")                   // the price changes
//	server.Inject("/placeorder", fakeoa.ErrorAfter())    // the next reply is an HTTP 500
//	server.Plan(fakeoa.Plan{Delay: time.Second})         // the next order fills late
//	server.Position(trade.ModeLive, fakeoa.Call, "NRML") // what is really held
//
// Dial connects without a network, so all of it works inside a testing/synctest
// bubble, where the server uses the bubble's clock. Close must then be called
// before the bubble ends.
package fakeoa

import (
	"context"
	"errors"
	"maps"
	"net"
	"slices"
	"sync"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// Key is the API key the server accepts.
const Key = "fakeoa-key"

// Config describes a server. The zero Config is ready to use.
type Config struct {
	// Contracts are the instruments it knows; [Contracts] when nil.
	Contracts []Contract
}

// Server is one fake server. Its methods are safe to call at any time and from
// any goroutine.
type Server struct {
	memory  *Memory
	stop    chan struct{}  // closed by Close
	running sync.WaitGroup // the requests being handled

	// mu guards everything below.
	mu       sync.Mutex
	closed   bool
	behavior Behavior
	mode     trade.Mode
	modes    []ModeSince
	semiAuto bool

	contracts []Contract
	prices    map[market.Ref]Price
	volumes   map[market.Ref]decimal.Decimal
	candles   map[candleKey][]market.Candle

	accounts map[trade.Mode]*account
	cache    *cachedBook
	pending  []Pending
	queued   int
	plans    []Plan

	books    books     // everything of the calls in records.go
	queueEnd time.Time // when the broker has done all that waits in its queue
	faults   map[string][]Fault
	requests []Request
	clients  map[*feedClient]bool
	// late holds the order updates of the request being handled until its reply is
	// out.
	late *[]func()
}

// Behavior is how the server and the broker behind it act until it is changed.
// The zero value is a well-behaved broker that fills orders at once.
type Behavior struct {
	// Plan is used for every order that no plan was given for with Server.Plan.
	Plan Plan
	// FlatIsError makes a live full close without a position answer HTTP 500 with
	// the text many brokers use, instead of a success without an order id.
	FlatIsError bool
	// EmptyBook makes the position book empty although there are positions. The
	// server's own smart orders then see no position either.
	EmptyBook bool
	// HideFlatRows leaves closed positions out of the position book.
	HideFlatRows bool
	// BookDelay is how far the live position book runs behind the truth.
	BookDelay time.Duration
	// HideFilled leaves the filled quantity out of live orders.
	HideFilled bool
	// ZeroFilled reports 0 as the filled quantity of a cancelled live order, whatever
	// has filled, as many brokers do.
	ZeroFilled bool
	// IgnoreCancels accepts a cancel and lets the order carry on.
	IgnoreCancels bool
	// CancelDelay is the time between accepting a cancel and the order ending.
	CancelDelay time.Duration
	Updates     Updates
	Feed        Feed
	// Unreachable refuses every new connection, and drops requests that come in on
	// an open one. A WebSocket that is open stays so until DropFeed.
	Unreachable bool
	// Queue is how long the broker takes for one contract, one book or one order. It does
	// one after the other, whoever asks, and goes on for a client that has gone. 0 is no
	// time.
	Queue time.Duration
	// SearchMost is how many instruments one search finds at most, or 0 for the 500 of a
	// real server.
	SearchMost int
	// Hangs takes connections and requests, does nothing about them, and never answers. A
	// request that came in then stays without an answer also when this is over.
	Hangs bool
	// Shapes are how the books of the broker look.
	Shapes Shapes
	// Sessions gives the trading hours of a date. Nil means open all day.
	Sessions func(date market.Date) []market.Session
}

// Updates says how order updates are pushed. The sandbox sends its first ones
// before the reply to the order, whatever this says.
type Updates struct {
	Off bool // many brokers send none
	// Early sends the updates of a new order before the reply to the request.
	Early bool
	// Reversed sends the final update of an order before the earlier ones.
	Reversed bool
	Twice    bool
	Delay    time.Duration
}

// Feed says what is wrong with the WebSocket.
type Feed struct {
	RefuseKey  bool // the key is not accepted
	BrokerDown bool // authentication works, but the broker's feed does not
	Silent     bool // everything looks well, but nothing is sent
	NoOrders   bool // order updates cannot be subscribed
	// NoFirst sends nothing for a new subscription until the price changes, as brokers
	// do that have no picture of the market to begin with.
	NoFirst bool
	// Apart sends quotes without bid and ask, and order books without the last
	// price, each to those who asked for that level, as some brokers do.
	Apart bool
	// Reject lists instruments that cannot be subscribed, with the reason.
	Reject map[market.Ref]string
}

// New returns a running server in live mode.
func New(cfg Config) *Server {
	s := &Server{
		stop:      make(chan struct{}),
		mode:      trade.ModeLive,
		contracts: slices.Clone(cfg.Contracts),
		prices:    map[market.Ref]Price{},
		volumes:   map[market.Ref]decimal.Decimal{},
		candles:   map[candleKey][]market.Candle{},
		faults:    map[string][]Fault{},
		clients:   map[*feedClient]bool{},
		accounts: map[trade.Mode]*account{
			trade.ModeLive:    newAccount(trade.ModeLive),
			trade.ModeSandbox: newAccount(trade.ModeSandbox),
		},
	}
	if s.contracts == nil {
		s.contracts = Contracts()
	}
	for _, c := range s.contracts {
		if c.Start.IsPositive() {
			s.prices[c.ref()] = c.around(c.Start)
		}
	}
	s.modes = []ModeSince{{s.mode, time.Now()}}
	s.memory = Serve(s)
	return s
}

// BaseURL is the address of the REST API when connecting with Dial.
func (s *Server) BaseURL() string { return "http://openalgo.example.com/api/v1" }

// StreamURL is the address of the WebSocket when connecting with Dial.
func (s *Server) StreamURL() string { return "ws://openalgo.example.com/ws" }

// Dial connects to the server in memory, whatever the address says.
func (s *Server) Dial(ctx context.Context, network, address string) (net.Conn, error) {
	s.mu.Lock()
	down := s.closed || s.behavior.Unreachable
	s.mu.Unlock()
	if down {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	}
	return s.memory.Dial(ctx, network, address)
}

// Listen serves on a real address too, such as 127.0.0.1:0, until Close.
func (s *Server) Listen(address string) (net.Addr, error) {
	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", address)
	if err != nil {
		return nil, err
	}
	go func() { _ = s.memory.http.Serve(listener) }()
	return listener.Addr(), nil
}

// Close stops the server and returns when it has stopped. Call it once.
func (s *Server) Close() {
	s.mu.Lock()
	s.closed = true
	close(s.stop)
	clients := slices.Collect(maps.Keys(s.clients))
	s.mu.Unlock()
	for _, c := range clients {
		c.close(0)
	}
	s.memory.Close()
	s.running.Wait()
}

// Behave changes how the server acts from now on.
func (s *Server) Behave(change func(b *Behavior)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change(&s.behavior)
}

// SetMode switches the server between live and sandbox mode.
func (s *Server) SetMode(mode trade.Mode) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.switchTo(mode)
}

// SetSemiAuto makes the server keep orders until someone approves them.
func (s *Server) SetSemiAuto(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.semiAuto = on
}

// wait passes the time, or returns when the server stops.
func (s *Server) wait(d time.Duration) {
	if d <= 0 {
		return
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-s.stop:
	}
}

// after runs f later with the lock held, or at once when there is nothing to
// wait for. The lock is held by the caller.
func (s *Server) after(d time.Duration, f func()) {
	if d <= 0 {
		f()
		return
	}
	time.AfterFunc(d, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.closed {
			f()
		}
	})
}
