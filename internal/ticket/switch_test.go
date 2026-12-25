package ticket

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// switchBench is a ticket window with the real desk and a server in memory. Only both
// together keep an order from going out while the mode is changing.
type switchBench struct {
	*testing.T
	server  *fakeoa.Server
	wire    *cable
	desk    desk.Desk
	tickets Tickets
	end     func() // ends the window, as the end of the program does
}

// cable is the network between them. While it is cut, no connection lasts.
type cable struct {
	server *fakeoa.Server
	mu     sync.Mutex
	broken bool
	open   []net.Conn
}

func (c *cable) Dial(ctx context.Context, network, address string) (net.Conn, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.broken {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	}
	conn, err := c.server.Dial(ctx, network, address)
	if err == nil {
		c.open = append(c.open, conn)
	}
	return conn, err
}

func (c *cable) cut(broken bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.broken = broken
	for _, conn := range c.open {
		_ = conn.Close()
	}
	c.open = nil
}

func onSwitch(t *testing.T, change func(cfg *Config), test func(b *switchBench)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		server := fakeoa.New(fakeoa.Config{})
		defer server.Close()
		server.AddStrategy(trade.Strategy{ID: 1, Name: "one", LiveAllowed: true, Underlying: "NIFTY", Exchange: "NFO"})
		network := &cable{server: server}
		client := trade.New(trade.Config{BaseURL: server.BaseURL(), APIKey: fakeoa.Key, Strategy: "test", Dial: network.Dial})
		feed := stream.Open(stream.SessionConfig{URL: server.StreamURL(), APIKey: fakeoa.Key, Dial: network.Dial})
		pace := desk.NewPacer()
		b := &switchBench{T: t, server: server, wire: network}
		b.desk = desk.New(desk.Config{Gateway: client, Records: client, Feed: feed, Pace: pace})
		cfg := Config{Server: client, Records: client, Desk: b.desk, Pace: pace, Journal: &memoryJournal{}, Modes: client}
		if change != nil {
			change(&cfg)
		}
		b.tickets = New(cfg)
		start := func(run func(context.Context) error) (stop func()) {
			ctx, cancel := context.WithCancel(context.Background())
			ended := make(chan error, 1)
			go func() { ended <- run(ctx) }()
			return sync.OnceFunc(func() {
				cancel()
				if err := <-ended; err != nil {
					t.Errorf("Run: %v", err)
				}
			})
		}
		stopDesk := start(b.desk.Run)
		b.end = start(b.tickets.Run)
		b.desk.Watch(desk.Needs{Closely: true, Topics: desk.TopicOrders | desk.TopicGTTs, Prices: []market.Ref{contract}, Details: []market.Ref{contract}})
		defer func() {
			b.end()
			stopDesk()
			_ = feed.Close()
		}()
		b.wait(2 * time.Second)
		test(b)
	})
}

func (b *switchBench) wait(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

func (b *switchBench) mode() desk.Server { return b.desk.Snapshot().Server }

// flip asks for the other mode, as the window does.
func (b *switchBench) flip() (uint64, error) {
	server := b.mode()
	return b.tickets.Switch(OtherMode(server.Mode), server.ModeChanges)
}

func (b *switchBench) asked(path string, want int) {
	b.Helper()
	if n := len(b.server.Requests(path)); n != want {
		b.Errorf("%d requests to %s, want %d", n, path, want)
	}
}

// order reviews an order and tries to send it.
func (b *switchBench) order(request Request) error {
	id := b.tickets.Review(request)
	for range 60 {
		b.wait(100 * time.Millisecond)
		if r := b.tickets.Snapshot().Review; r != nil && r.State != Blocked && time.Since(r.ChangedAt) >= GuardTime {
			for _, w := range r.Warnings {
				b.tickets.Accept(id, w.Kind)
			}
			if r.State == Ready {
				break
			}
		}
	}
	return b.tickets.Confirm(id)
}

// Every row of "The request" in the design, in both directions.
func TestSwitchReplies(t *testing.T) {
	inject := func(fault fakeoa.Fault) func(*fakeoa.Server) {
		return func(s *fakeoa.Server) { s.Inject(fakeoa.TogglePath, fault) }
	}
	const (
		refused = "The switch was refused and changed nothing."
		unsure  = "There was no certain answer"
	)
	otherName := func(from trade.Mode) string {
		return `{"data":{"mode":"` + modeOnTheWire(from) + `"},"status":"success"}`
	}
	for _, tt := range []struct {
		name     string
		prepare  func(s *fakeoa.Server)
		outcome  trade.SwitchOutcome
		switched bool
		least    time.Duration // that nothing can be sent
		most     time.Duration
		text     string
		message  string
	}{
		{"success", func(*fakeoa.Server) {}, trade.SwitchDone, true, 0, time.Second, "", ""},
		{"success after a while", inject(fakeoa.Slow(20 * time.Second)), trade.SwitchDone, true, 20 * time.Second, 21 * time.Second, "", ""},
		{"approval needed", func(s *fakeoa.Server) { s.SetSemiAuto(true) }, trade.SwitchRefused, false, 0, time.Second, refused, "top bar in OpenAlgo"},
		{"wrong key", inject(fakeoa.WrongKey()), trade.SwitchRefused, false, 0, time.Second, refused, "the API key is wrong, or the broker login has ended"},
		{"another change is running", inject(fakeoa.SwitchBusy(30 * time.Second)), trade.SwitchBusy, false, 35 * time.Second, 37 * time.Second, "Another change was running, so this one changed nothing.", "still in progress"},
		{"not readable", inject(fakeoa.SwitchUnreadable()), trade.SwitchRefused, false, 0, time.Second, refused, "analyzer mode was not changed"},
		{"too many requests", inject(fakeoa.RateLimited()), trade.SwitchRefused, false, 0, time.Second, refused, "Rate limit"},
		{"bad request", inject(fakeoa.Fault{Ignore: true, Status: 400, Body: `{"status":"error","message":"not valid"}`}), trade.SwitchRefused, false, 0, time.Second, refused, "not valid"},
		{"switched, then HTTP 500", inject(fakeoa.SwitchFailed()), trade.SwitchUnknown, true, 5 * time.Second, 7 * time.Second, unsure, "unexpected error"},
		{"HTTP 500, not switched", inject(fakeoa.Fault{Ignore: true, Status: 500, Body: `{"status":"error","message":"no"}`}), trade.SwitchUnknown, false, 5 * time.Second, 7 * time.Second, unsure, "no"},
		{"the reply is lost", inject(fakeoa.LostReply()), trade.SwitchUnknown, true, 5 * time.Second, 7 * time.Second, unsure, ""},
		{"the request is lost", inject(fakeoa.LostRequest()), trade.SwitchUnknown, false, 5 * time.Second, 7 * time.Second, unsure, ""},
		{"no answer in time", inject(fakeoa.Slow(2 * time.Minute)), trade.SwitchUnknown, true, 45 * time.Second, 47 * time.Second, unsure, ""},
		{"a page of a proxy", inject(fakeoa.Fault{Ignore: true, Status: 502, Body: "<html>bad gateway</html>"}), trade.SwitchUnknown, false, 5 * time.Second, 7 * time.Second, unsure, ""},
		{"a success that names the other mode", nil, trade.SwitchUnknown, false, 5 * time.Second, 7 * time.Second, unsure, "but named"},
	} {
		for _, from := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
			t.Run(tt.name+", from "+string(from), func(t *testing.T) {
				onSwitch(t, nil, func(b *switchBench) {
					b.server.SetMode(from)
					b.wait(3 * time.Second)
					if tt.prepare == nil {
						b.server.Inject(fakeoa.TogglePath, fakeoa.Fault{Ignore: true, Status: 200, Body: otherName(from)})
					} else {
						tt.prepare(b.server)
					}
					want, to := from, OtherMode(from)
					if tt.switched {
						want = to
					}
					began := time.Now()
					id, err := b.flip()
					if err != nil {
						t.Fatal(err)
					}
					for b.tickets.Snapshot().Switch.Running() {
						if server := b.mode(); server.Switching == trade.ModeUnknown && time.Since(began) > 100*time.Millisecond && server.Mode != want {
							t.Fatalf("after %s the desk says %+v", time.Since(began), server)
						}
						if time.Since(began) > 2*time.Minute {
							t.Fatal("it never ends")
						}
						if _, err := b.flip(); err == nil {
							t.Fatal("a second switch was accepted")
						}
						b.wait(100 * time.Millisecond)
					}
					took := time.Since(began)
					if took < tt.least || took > tt.most {
						t.Errorf("nothing could be sent for %s, want %s to %s", took, tt.least, tt.most)
					}
					got := b.tickets.Snapshot().Switch
					if got.ID != id || got.From != from || got.To != to || got.Outcome != tt.outcome || got.Mode != want || b.server.Mode() != want {
						t.Errorf("got %+v, and the server is in %s", got, b.server.Mode())
					}
					if !strings.Contains(got.Text, tt.text) || !strings.Contains(got.Text, ModeSentence(want)) || strings.Contains(got.Text, ModeSentence(OtherMode(want))) {
						t.Errorf("the text is %q", got.Text)
					}
					if tt.text == "" && got.Text != ModeSentence(to) {
						t.Errorf("the text is %q", got.Text)
					}
					if !strings.Contains(got.Message, tt.message) || (got.Message == "") != (tt.outcome == trade.SwitchDone) {
						t.Errorf("the message is %q", got.Message)
					}
					b.asked(fakeoa.TogglePath, 1)
					b.server.SetSemiAuto(false)
					if err := b.order(market130()); err != nil {
						t.Errorf("an order after it: %v", err)
					}
					b.wait(time.Second)
					if r := b.tickets.Snapshot().Reports[0]; r.Mode != want || r.State != Accepted {
						t.Errorf("the order after it: %+v", r)
					}
					b.asked(fakeoa.TogglePath, 1)
				})
			})
		}
	}
}

func modeOnTheWire(mode trade.Mode) string {
	if mode == trade.ModeSandbox {
		return "analyze"
	}
	return "live"
}

// A request that never left is called so.
func TestSwitchNotSent(t *testing.T) {
	onSwitch(t, nil, func(b *switchBench) {
		b.wire.cut(true)
		if _, err := b.flip(); err != nil {
			t.Fatal(err)
		}
		b.wait(4 * time.Second)
		if s := b.tickets.Snapshot().Switch; !s.Running() || s.Outcome != trade.SwitchNotSent {
			t.Fatalf("got %+v without the server", s)
		}
		b.wire.cut(false)
		b.wait(10 * time.Second)
		s := b.tickets.Snapshot().Switch
		if s.Running() || s.Mode != trade.ModeLive || !strings.HasPrefix(s.Text, "The request did not leave this computer and changed nothing. The server is now LIVE.") {
			t.Errorf("got %+v", s)
		}
		b.asked(fakeoa.TogglePath, 0)
	})
}

// Every row of "When it is refused" in the design.
func TestSwitchRefused(t *testing.T) {
	silent := func(b *switchBench) { // it answers, and does not say its mode
		for range 20 {
			b.server.Inject("/positionbook", fakeoa.ErrorBefore())
			b.server.Inject("/analyzer", fakeoa.ErrorBefore())
			b.server.Inject("/orderbook", fakeoa.ErrorBefore())
			b.server.Inject("/gttorderbook", fakeoa.ErrorBefore())
		}
	}
	for _, tt := range []struct {
		name   string
		change func(*Config)
		before func(b *switchBench)
		want   error
	}{
		{"the mode is not known", nil, func(b *switchBench) {
			b.wire.cut(true)
			b.wait(time.Minute)
		}, ErrSwitchUnknown},
		{"the mode is old", nil, func(b *switchBench) {
			silent(b)
			for time.Since(b.mode().ModeAt) <= ModeTime {
				b.wait(50 * time.Millisecond)
			}
			if b.mode().Mode != trade.ModeLive {
				b.Fatal("the desk has given the mode up already")
			}
		}, ErrSwitchOld},
		{"the mode is too old to be named", nil, func(b *switchBench) {
			silent(b)
			b.wait(ModeTime + 3*time.Second)
			if b.mode().Mode != trade.ModeUnknown {
				b.Error("the desk still names a mode that nobody has seen for so long")
			}
		}, ErrSwitchUnknown},
		{"an order is on its way", nil, func(b *switchBench) {
			b.server.Inject("/placeorder", fakeoa.Slow(10*time.Second))
			if err := b.order(market130()); err != nil {
				b.Fatal(err)
			}
		}, ErrSwitchSending},
		{"a cancel is on its way", nil, func(b *switchBench) {
			b.server.Behave(func(o *fakeoa.Behavior) { o.Plan = fakeoa.NeverFilled() })
			if err := b.order(market130()); err != nil {
				b.Fatal(err)
			}
			b.wait(4 * time.Second)
			b.server.Inject("/cancelorder", fakeoa.Slow(10*time.Second))
			if err := b.order(Cancel{b.desk.Snapshot().Orders.Rows[0]}); err != nil {
				b.Fatal(err)
			}
		}, ErrSwitchSending},
		{"another window trades", func(cfg *Config) { cfg.HeldBy = &store.Holder{PID: 7} }, nil, ErrHeld},
		{"a switch is running", nil, func(b *switchBench) {
			b.server.Inject(fakeoa.TogglePath, fakeoa.Slow(10*time.Second))
			if _, err := b.flip(); err != nil {
				b.Fatal(err)
			}
			b.wait(time.Second)
		}, ErrSwitching},
		{"it is not offered", func(cfg *Config) { cfg.Modes = nil }, nil, ErrNoSwitch},
		{"the program ends", nil, func(b *switchBench) { b.end() }, ErrNoSwitch},
	} {
		t.Run(tt.name, func(t *testing.T) {
			onSwitch(t, tt.change, func(b *switchBench) {
				if tt.before != nil {
					tt.before(b)
				}
				asked := len(b.server.Requests(fakeoa.TogglePath))
				if _, err := b.flip(); !errors.Is(err, tt.want) {
					t.Errorf("got %v, want %v", err, tt.want)
				}
				b.wait(time.Minute)
				b.asked(fakeoa.TogglePath, asked)
			})
		})
	}
}

// What the trader has confirmed is about one mode and one moment.
func TestSwitchAfterAChange(t *testing.T) {
	onSwitch(t, nil, func(b *switchBench) {
		seen := b.mode().ModeChanges
		for _, to := range []trade.Mode{trade.ModeLive, trade.ModeUnknown, "other"} {
			if _, err := b.tickets.Switch(to, seen); !errors.Is(err, ErrSwitchChanged) {
				t.Errorf("a switch from live to %q: %v", to, err)
			}
		}
		b.server.SetMode(trade.ModeSandbox)
		b.wait(3 * time.Second)
		if _, err := b.tickets.Switch(trade.ModeSandbox, seen); !errors.Is(err, ErrSwitchChanged) {
			t.Errorf("a switch to the mode it is in: %v", err)
		}
		if _, err := b.tickets.Switch(trade.ModeLive, seen); !errors.Is(err, ErrSwitchChanged) {
			t.Errorf("a switch that nobody has asked for: %v", err)
		}
		b.server.SetMode(trade.ModeLive)
		b.wait(3 * time.Second)
		if _, err := b.tickets.Switch(trade.ModeSandbox, seen); !errors.Is(err, ErrSwitchChanged) {
			t.Errorf("a switch after two changes: %v", err)
		}
		b.asked(fakeoa.TogglePath, 0)
	})
}

// From the confirmation until the mode is known, nothing of any kind goes out.
func TestNothingIsSentDuringASwitch(t *testing.T) {
	onSwitch(t, nil, func(b *switchBench) {
		waiting := b.tickets.Review(market130())
		b.wait(4 * time.Second)
		if r := b.tickets.Snapshot().Review; r == nil || r.State != Ready {
			t.Fatalf("the review is not ready: %+v", r)
		}
		b.server.Inject(fakeoa.TogglePath, fakeoa.Slow(30*time.Second))
		if _, err := b.flip(); err != nil {
			t.Fatal(err)
		}
		// In the very same moment, before the desk or the server knows of it.
		if err := b.tickets.Confirm(waiting); !errors.Is(err, ErrGone) {
			t.Errorf("the review that waited: %v", err)
		}
		for _, request := range []Request{
			market130(), Cancel{resting()}, Modify{Was: resting(), Order: market130().Order}, StartStrategy{trade.Strategy{ID: 1, Name: "one"}, trade.RunSandbox},
		} {
			id := b.tickets.Review(request)
			if err := b.tickets.Confirm(id); !errors.Is(err, ErrSwitching) {
				t.Errorf("%T at once: %v", request, err)
			}
			b.wait(5 * time.Second)
			if err := b.tickets.Confirm(id); !errors.Is(err, ErrSwitching) {
				t.Errorf("%T after a while: %v", request, err)
			}
			if r := b.tickets.Snapshot().Review; r.State != Blocked || r.Problems[0].Text != ErrSwitching.Error() {
				t.Errorf("the review of %T says %+v", request, r)
			}
		}
		late := b.tickets.Review(market130())
		b.wait(20 * time.Second)
		if b.mode().Mode != trade.ModeSandbox {
			t.Fatalf("got %+v", b.mode())
		}
		if err := b.tickets.Confirm(late); err == nil {
			t.Error("a review from during the switch was sent after it")
		}
		for _, path := range []string{"/placeorder", "/cancelorder", "/modifyorder", "/strategy/start"} {
			b.asked(path, 0)
		}
	})
}

// An order and a switch that are confirmed in the same moment never both go out.
func TestSwitchAgainstAnOrder(t *testing.T) {
	orders, switches := 0, 0
	for i := range 10 {
		onSwitch(t, nil, func(b *switchBench) {
			id := b.tickets.Review(market130())
			b.wait(4 * time.Second)
			server := b.mode()
			var sent, switched error
			var both sync.WaitGroup
			calls := []func(){
				func() { sent = b.tickets.Confirm(id) },
				func() { _, switched = b.tickets.Switch(trade.ModeSandbox, server.ModeChanges) },
			}
			both.Go(calls[i%2])
			both.Go(calls[1-i%2])
			both.Wait()
			if (sent == nil) == (switched == nil) {
				t.Errorf("the order: %v, the switch: %v", sent, switched)
			}
			if sent == nil {
				orders++
			} else {
				switches++
			}
			b.wait(10 * time.Second)
			for _, order := range b.server.Orders(trade.ModeSandbox) {
				t.Errorf("an order for the live account is in the sandbox: %+v", order)
			}
			if r := b.tickets.Snapshot().Reports; len(r) > 0 && r[0].State != Accepted {
				t.Errorf("got %+v", r[0])
			}
		})
	}
	if orders == 0 || switches == 0 {
		t.Errorf("%d orders and %d switches were first, so only one of the two was tried", orders, switches)
	}
}

// A server that switches only after the program gave up: first it names the old mode
// twice, and then the switch comes through after all.
func TestALateSwitch(t *testing.T) {
	onSwitch(t, nil, func(b *switchBench) {
		b.server.Inject(fakeoa.TogglePath, fakeoa.Late(70*time.Second))
		if _, err := b.flip(); err != nil {
			t.Fatal(err)
		}
		b.wait(50 * time.Second)
		s := b.tickets.Snapshot().Switch
		if s.Running() || s.Mode != trade.ModeLive || !strings.HasPrefix(s.Text, "The server is now LIVE.") || !strings.Contains(s.Text, "it may still switch to SANDBOX") {
			t.Fatalf("before the switch: %+v", s)
		}
		b.wait(25 * time.Second)
		if s = b.tickets.Snapshot().Switch; s == nil || s.Text != "The server has switched late. The server is now in SANDBOX. Orders are simulated." || b.mode().Mode != trade.ModeSandbox {
			t.Errorf("after it: %+v", s)
		}
	})
}

// What is said about a switch must never outlive the mode it names.
func TestTextAfterTheNextChange(t *testing.T) {
	onSwitch(t, nil, func(b *switchBench) {
		if _, err := b.flip(); err != nil {
			t.Fatal(err)
		}
		b.wait(time.Second)
		if s := b.tickets.Snapshot().Switch; s == nil || s.Text != "The server is now in SANDBOX. Orders are simulated." {
			t.Fatalf("got %+v", s)
		}
		b.server.SetMode(trade.ModeLive)
		for range 50 {
			b.wait(100 * time.Millisecond)
			if s := b.tickets.Snapshot().Switch; s != nil && s.Text != "" && b.mode().Mode != trade.ModeSandbox && time.Since(b.mode().ModeAt) > time.Second {
				t.Fatalf("the server is in %s, and the text is %q", b.mode().Mode, s.Text)
			}
		}
		if s := b.tickets.Snapshot().Switch; s != nil {
			t.Errorf("got %+v", s)
		}
	})
	onSwitch(t, nil, func(b *switchBench) {
		if _, err := b.flip(); err != nil {
			t.Fatal(err)
		}
		b.wait(time.Second)
		b.wire.cut(true)
		b.wait(time.Minute)
		if s := b.tickets.Snapshot().Switch; b.mode().Mode != trade.ModeUnknown || s == nil || s.Text != "" {
			t.Errorf("without the server: %+v", s)
		}
	})
}

// The end of the program waits for the answer, and for the mode after it.
func TestTheProgramEndsDuringASwitch(t *testing.T) {
	for name, tt := range map[string]struct {
		fault fakeoa.Fault
		mode  trade.Mode // or unknown when the server has not named one
		cut   bool
	}{
		"success":           {fakeoa.Slow(10 * time.Second), trade.ModeSandbox, false},
		"a lost reply":      {fakeoa.Fault{Hold: 5 * time.Second, Drop: true}, trade.ModeSandbox, false},
		"without a server":  {fakeoa.Slow(10 * time.Second), trade.ModeUnknown, true},
		"nothing is broken": {fakeoa.Fault{}, trade.ModeSandbox, false},
	} {
		t.Run(name, func(t *testing.T) {
			onSwitch(t, nil, func(b *switchBench) {
				b.server.Inject(fakeoa.TogglePath, tt.fault)
				if _, err := b.flip(); err != nil {
					t.Fatal(err)
				}
				b.wait(time.Second)
				if tt.cut {
					b.wire.cut(true)
				}
				began := time.Now()
				b.end()
				if took := time.Since(began); took > time.Minute {
					t.Errorf("the end took %s", took)
				}
				s := b.tickets.Snapshot().Switch
				if s.Running() != (tt.mode == trade.ModeUnknown) || s.Mode != tt.mode {
					t.Errorf("got %+v", s)
				}
				b.asked(fakeoa.TogglePath, 1)
			})
		})
	}
}

// brokenModes stands for a bug in the code that asks.
type brokenModes struct{}

func (brokenModes) SetMode(context.Context, trade.Mode) trade.SwitchResult { panic("a bug") }

func TestABugWhileSwitching(t *testing.T) {
	onSwitch(t, func(cfg *Config) { cfg.Modes = brokenModes{} }, func(b *switchBench) {
		if _, err := b.flip(); err != nil {
			t.Fatal(err)
		}
		b.wait(2 * time.Second)
		if s := b.tickets.Snapshot().Switch; !s.Running() || s.Outcome != trade.SwitchUnknown {
			t.Errorf("got %+v right after it", s)
		}
		b.wait(6 * time.Second)
		if s := b.tickets.Snapshot().Switch; s.Running() || s.Mode != trade.ModeLive {
			t.Errorf("got %+v", s)
		}
	})
}

// deafDesk never says that the mode is changing.
type deafDesk struct{ desk.Desk }

func (deafDesk) BeginSwitch(trade.Mode)        {}
func (deafDesk) EndSwitch(trade.SwitchOutcome) {}

// The request does not leave before the screen has stopped to name a mode.
func TestSwitchWaitsForTheDesk(t *testing.T) {
	onSwitch(t, func(cfg *Config) { cfg.Desk = deafDesk{cfg.Desk} }, func(b *switchBench) {
		if _, err := b.flip(); err != nil {
			t.Fatal(err)
		}
		b.wait(10 * time.Second)
		b.asked(fakeoa.TogglePath, 0)
		if s := b.tickets.Snapshot().Switch; !s.Running() || s.Outcome != trade.SwitchNotSent {
			t.Errorf("got %+v", s)
		}
	})
}

// After a switch there and back, the books from before it are not taken for new ones.
func TestBooksFromBeforeASwitch(t *testing.T) {
	onSwitch(t, nil, func(b *switchBench) {
		if err := b.order(market130()); err != nil { // reads the order book for itself
			t.Fatal(err)
		}
		b.desk.Watch(desk.Needs{Closely: true, Prices: []market.Ref{contract}, Details: []market.Ref{contract}})
		b.wait(5 * time.Minute)
		e := b.tickets.(*engine)
		orders := func() int {
			e.mu.Lock()
			defer e.mu.Unlock()
			return len(e.view().Orders.Rows)
		}
		if orders() == 0 {
			t.Fatal("the order is not in the book")
		}
		for _, want := range []trade.Mode{trade.ModeSandbox, trade.ModeLive} {
			if _, err := b.flip(); err != nil {
				t.Fatal(err)
			}
			b.wait(time.Second)
			if b.mode().Mode != want || orders() != 0 {
				t.Errorf("in %s there are %d old orders", b.mode().Mode, orders())
			}
		}
	})
}

func TestUncertain(t *testing.T) {
	var s Snapshot
	for state := Sending; state <= Partly; state++ {
		s.Reports = append(s.Reports, Report{ID: uint64(state), State: state})
	}
	unknown, queued := s.Uncertain()
	states := func(reports []Report) (list []ReportState) {
		for _, r := range reports {
			list = append(list, r.State)
		}
		return list
	}
	if got := states(unknown); !slices.Equal(got, []ReportState{Sending, Looking, Found, Unknown}) {
		t.Errorf("unknown are %v", got)
	}
	if got := states(queued); !slices.Equal(got, []ReportState{Queued}) {
		t.Errorf("queued are %v", got)
	}
}

func TestRedactedSwitch(t *testing.T) {
	full := &Snapshot{Switch: &ModeSwitch{ID: 3, From: trade.ModeLive, To: trade.ModeSandbox, Text: "words", Message: secret}}
	got := full.Redacted().Switch
	if got.Message != desk.Hidden || got.Text != "words" || got.To != trade.ModeSandbox || full.Switch.Message != secret {
		t.Errorf("got %+v", got)
	}
	if none := (&Snapshot{}).Redacted().Switch; none != nil {
		t.Errorf("got %+v out of nothing", none)
	}
}

// The two refusals that this program knows are named in its own words, so that the
// trader learns what to do. No word of the server is among them.
func TestRedactedSwitchNamesAKnownReason(t *testing.T) {
	for name, tt := range map[string]struct {
		prepare func(s *fakeoa.Server)
		want    string
	}{
		"approval":  {func(s *fakeoa.Server) { s.SetSemiAuto(true) }, "this account needs approval for orders, so switch it yourself in the top bar of OpenAlgo in the browser"},
		"wrong key": {func(s *fakeoa.Server) { s.Inject(fakeoa.TogglePath, fakeoa.WrongKey()) }, "the API key is wrong, or the broker login has ended"},
		"another":   {func(s *fakeoa.Server) { s.Inject(fakeoa.TogglePath, fakeoa.RateLimited()) }, desk.Hidden},
	} {
		onSwitch(t, nil, func(b *switchBench) {
			tt.prepare(b.server)
			if _, err := b.flip(); err != nil {
				t.Fatal(err)
			}
			b.wait(2 * time.Second)
			full := b.tickets.Snapshot()
			if got := full.Redacted().Switch.Message; got != tt.want || full.Switch.Message == got {
				t.Errorf("%s: got %q for %q, want %q", name, got, full.Switch.Message, tt.want)
			}
		})
	}
	// A text that only begins like one of them can hold anything behind it.
	full := &Snapshot{Switch: &ModeSwitch{
		State: SwitchEnded, Outcome: trade.SwitchRefused,
		Message: "Analyzer mode cannot be switched through the API while Semi-Auto mode is on. " + secret,
	}}
	if got := full.Redacted().Switch.Message; strings.Contains(got, secret) || !strings.Contains(got, "top bar") {
		t.Errorf("got %q", got)
	}
}

// A mode that was seen later than now was seen before the clock of the computer was set
// back. Nobody knows how long ago that is, so it is as good as an old one.
func TestSwitchRefusesAModeFromTheFuture(t *testing.T) {
	now := time.Now().Round(0)
	for age, want := range map[time.Duration]error{
		0: nil, ModeTime: nil, ModeTime + time.Millisecond: ErrSwitchOld, -time.Second / 2: nil, -2 * time.Second: ErrSwitchOld, -time.Hour: ErrSwitchOld,
	} {
		if err := (&Snapshot{}).SwitchRefused(desk.Server{Mode: trade.ModeLive, ModeAt: now.Add(-age)}, now); !errors.Is(err, want) {
			t.Errorf("a mode of %s ago: %v, want %v", age, err, want)
		}
	}
}

// The moment of a switch is later than now once the clock was set back. The books that
// are read from then on are about now all the same.
func TestBooksAfterASwitchAndAClockSetBack(t *testing.T) {
	onBench(t, options{noOrders: true}, func(b *bench) {
		b.server.Plan(fakeoa.NeverFilled())
		e := b.tickets.(*engine)
		e.mu.Lock()
		e.modeFrom = time.Now().Add(time.Hour).Round(0)
		e.mu.Unlock()
		b.send(Place{buying()})
		b.wait(3 * time.Second)
		e.mu.Lock()
		defer e.mu.Unlock()
		if len(e.booksOf.orders.Rows) != 1 {
			t.Fatal("the ticket has no order book of its own")
		}
		if rows := e.view().Orders.Rows; len(rows) != 1 {
			t.Errorf("what was read after the clock was set back is hidden: %+v", rows)
		}
	})
}

// The text of the server can hold figures and names, so the log has only what became of
// the request.
func TestTheLogHasNoTextOfTheServer(t *testing.T) {
	log := &strings.Builder{}
	onSwitch(t, func(cfg *Config) { cfg.Log = slog.New(slog.NewTextHandler(log, nil)) }, func(b *switchBench) {
		b.server.Inject(fakeoa.TogglePath, fakeoa.Fault{Ignore: true, Status: 400, Body: `{"status":"error","message":"account 7531 may not"}`})
		if _, err := b.flip(); err != nil {
			t.Fatal(err)
		}
		b.wait(2 * time.Second)
		if s := b.tickets.Snapshot().Switch; s.Running() || !strings.Contains(s.Message, "7531") {
			t.Errorf("the trader is not told the reason: %+v", s)
		}
	})
	if text := log.String(); !strings.Contains(text, trade.SwitchRefused.String()) || strings.Contains(text, "7531") {
		t.Errorf("the log says %q", text)
	}
}
