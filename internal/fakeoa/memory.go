package fakeoa

import (
	"context"
	"io"
	"log"
	"net"
	"net/http"
	"sync"
	"time"
)

// Memory serves HTTP and WebSocket connections that exist only in memory, so
// that they work inside a testing/synctest bubble.
type Memory struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
	http   *http.Server
	served chan struct{}
}

// Serve starts serving a handler in memory. Call Close when done.
func Serve(handler http.Handler) *Memory {
	m := &Memory{
		conns:  make(chan net.Conn),
		closed: make(chan struct{}),
		served: make(chan struct{}),
		http:   &http.Server{Handler: handler, ErrorLog: log.New(io.Discard, "", 0), ReadHeaderTimeout: time.Minute},
	}
	go func() {
		defer close(m.served)
		_ = m.http.Serve((*memoryListener)(m))
	}()
	return m
}

// Dial connects, whatever the address says.
func (m *Memory) Dial(ctx context.Context, _, _ string) (net.Conn, error) {
	client, server := net.Pipe()
	select {
	case m.conns <- server:
		return client, nil
	case <-m.closed:
		return nil, net.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Close stops serving. A handler that is still running, or that has taken over
// its connection for a WebSocket, has to end by itself.
func (m *Memory) Close() {
	_ = m.http.Close()
	<-m.served
}

// memoryListener is a Memory as its own server sees it.
type memoryListener Memory

func (l *memoryListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conns:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *memoryListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *memoryListener) Addr() net.Addr { return &net.UnixAddr{Name: "memory", Net: "unix"} }
