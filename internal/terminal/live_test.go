package terminal

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/marketcalls/openalgo-cli/internal/alert"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// live is the whole program on a server in memory: the real client, price
// connection, desk, tickets, alerts and settings, wired as openalgo tui wires them.
// Only the terminal library is left out, and the clock jumps ahead.
type live struct {
	*rig
	server *fakeoa.Server
	wire   *wire
	desk   desk.Desk
	dir    string // for the files of the program
	stop   func() // ends the program
}

// wire is the network between the program and the server.
type wire struct {
	server *fakeoa.Server
	mu     sync.Mutex
	cut    bool
	open   []net.Conn
}

func (w *wire) Dial(ctx context.Context, network, address string) (net.Conn, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cut {
		return nil, errors.New("connection refused")
	}
	conn, err := w.server.Dial(ctx, network, address)
	if err == nil {
		w.open = append(w.open, conn)
	}
	return conn, err
}

// setCut ends every connection and refuses new ones, or lets them through again.
func (w *wire) setCut(cut bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.cut = cut
	for _, conn := range w.open {
		_ = conn.Close()
	}
	w.open = nil
}

// onServer runs a test in live mode on an account with a long position, a holding,
// money and a strategy. The watchlist has the stock and the call.
func onServer(t *testing.T, width, height int, test func(l *live)) {
	t.Helper()
	onServerOf(t, fakeoa.Contracts(), width, height, test)
}

// onServerOf is onServer with a server that knows these instruments.
func onServerOf(t *testing.T, contracts []fakeoa.Contract, width, height int, test func(l *live)) {
	t.Helper()
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(sampleTime))
		server := fakeoa.New(fakeoa.Config{Contracts: contracts})
		defer server.Close()
		for _, mode := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
			server.SetFunds(mode, map[string]string{"availablecash": "900000", "collateral": "0", "m2munrealized": "0", "m2mrealized": "0", "utiliseddebits": "0"})
		}
		server.TradeElsewhere(trade.ModeLive, fakeoa.Call, market.ProductNRML, trade.Buy, "130")
		server.SetHoldings(trade.ModeLive, trade.Holding{Ref: fakeoa.Stock, Quantity: null("40"), AveragePrice: dec("1310"), LastPrice: dec("1500")})
		server.AddStrategy(trade.Strategy{ID: 7, Name: "Morning straddle", Underlying: "NIFTY", Exchange: "NSE_INDEX", LiveAllowed: true})
		l := &live{rig: &rig{t: t, log: &strings.Builder{}}, server: server, wire: &wire{server: server}, dir: dir}
		settings, err := prefs.Open(filepath.Join(dir, "prefs.json"))
		if err != nil {
			t.Fatal(err)
		}
		err = settings.Update(func(p *prefs.Prefs) error {
			p.Watchlists[0].Symbols, p.Symbol = []market.Ref{fakeoa.Stock, fakeoa.Call}, fakeoa.Stock
			p.TelegramUser = fakeoa.TelegramUser
			return nil
		})
		if err = errors.Join(err, settings.Close()); err != nil {
			t.Fatal(err)
		}
		l.start(width, height)
		defer func() {
			l.stop()
			if strings.Contains(l.log.String(), "ERROR") {
				t.Errorf("the log has:\n%s", l.log)
			}
		}()
		test(l)
	})
}

// start opens the program as runTUI does.
func (l *live) start(width, height int) {
	log := slog.New(slog.NewTextHandler(l.log, nil))
	settings, err := prefs.Open(filepath.Join(l.dir, "prefs.json"))
	if err != nil {
		l.t.Fatal(err)
	}
	client := trade.New(trade.Config{BaseURL: l.server.BaseURL(), APIKey: fakeoa.Key, Strategy: "test", Dial: l.wire.Dial})
	feed := stream.Open(stream.SessionConfig{URL: l.server.StreamURL(), APIKey: fakeoa.Key, Dial: l.wire.Dial})
	journal, err := ticket.OpenJournal(filepath.Join(l.dir, "orders.json"))
	if err != nil {
		l.t.Fatal(err)
	}
	pace := desk.NewPacer()
	alerts := alert.Open(alert.Config{
		File: filepath.Join(l.dir, "alerts.json"), Notifier: client, Pace: pace, Deliver: true, Log: log,
		Username: func() string { return settings.Get().TelegramUser },
		Market:   func(exchange string) market.MarketState { return l.desk.Snapshot().Markets[exchange] },
	})
	l.desk = desk.New(desk.Config{
		Gateway: client, Records: client, Feed: feed, Pace: pace, Log: log,
		OnPrice: func(ref market.Ref, last decimal.Decimal, at time.Time) { alerts.Price(ref, last, at) },
	})
	tickets := ticket.New(ticket.Config{Server: client, Records: client, Desk: l.desk, Pace: pace, Journal: journal, Log: log, Modes: client})

	var stops []func()
	for _, run := range []func(context.Context) error{tickets.Run, alerts.Run, l.desk.Run} {
		ctx, cancel := context.WithCancel(context.Background())
		ended := make(chan error, 1)
		go func() { ended <- run(ctx) }()
		stops = append(stops, func() {
			cancel()
			if err := <-ended; err != nil {
				l.t.Error(err)
			}
		})
	}
	l.m, err = newShell(Config{
		Desk: l.desk, Tickets: tickets, Alerts: alerts, Prefs: settings, Log: log, Env: []string{"LANG=en_US.UTF-8"},
	}, Specs(), time.Now().UTC())
	if err != nil {
		l.t.Fatal(err)
	}
	l.send(tea.WindowSizeMsg{Width: width, Height: height})
	l.wait(3 * time.Second)
	l.stop = func() {
		l.m.close()
		for _, stop := range stops {
			stop()
		}
		_ = feed.Close()
		if err := settings.Close(); err != nil {
			l.t.Error(err)
		}
	}
}

// pick finds a contract with the keyboard. down is how often the cursor goes down
// before Enter.
func (l *live) pick(key, text string, down int) {
	l.t.Helper()
	l.tap(key)
	l.enter(text)
	l.wait(2 * time.Second)
	for range down {
		l.tap("down")
	}
	l.tap("enter")
	l.wait(2 * time.Second)
}

// chain opens the options of the index.
func (l *live) chain() {
	l.t.Helper()
	l.pick("/", "NIFTY", 1)
	l.tap("2")
	l.wait(3 * time.Second)
	l.has("29DEC26", "24,500")
}

// confirm waits for the review, reads it and sends what it shows. The terminal of
// these tests does not report repeats, so an Enter soon after the last one is refused.
func (l *live) confirm(texts ...string) {
	l.t.Helper()
	l.wait(longSilence)
	if l.open() != PanelReview {
		l.t.Fatalf("no review is open:\n%s", l.screen())
	}
	l.has(append(texts, " LIVE ")...)
	l.tap("enter")
	l.wait(2 * time.Second)
	if l.open() != "" {
		l.t.Fatalf("it was not sent:\n%s", l.screen())
	}
}

// sent checks how often each of these calls was asked, and that nothing else was sent.
func (l *live) sent(paths ...string) {
	l.t.Helper()
	want := map[string]int{}
	for _, path := range paths {
		want[path]++
	}
	for _, path := range []string{
		"/placeorder", "/placesmartorder", "/basketorder", "/splitorder", "/optionsorder", "/optionsmultiorder", "/modifyorder", "/cancelorder",
		"/cancelallorder", "/closeposition", "/placegttorder", "/modifygttorder", "/cancelgttorder", "/strategy/start", "/strategy/stop",
	} {
		if n := len(l.server.Requests(path)); n != want[path] {
			l.t.Errorf("%s was asked %d times, want %d", path, n, want[path])
		}
	}
}

func (l *live) held(ref market.Ref, product market.Product, want string) {
	l.t.Helper()
	if got := l.server.Position(trade.ModeLive, ref, product).Quantity.String(); got != want {
		l.t.Errorf("the account holds %s of %s, want %s", got, ref.Symbol, want)
	}
}

func TestLivePricesReachEveryPane(t *testing.T) {
	onServer(t, 200, 60, func(l *live) {
		move := func(ref market.Ref, last string, wants ...string) {
			t.Helper()
			l.server.Move(ref, last)
			l.wait(time.Second)
			l.has(wants...)
		}
		move(fakeoa.Stock, "1512.35", "LTP 1,512.35", "1,512.30", "1,512.40") // chart and depth
		if n := strings.Count(l.screen(), "1,512.35"); n < 3 {
			t.Errorf("the price is in %d places:\n%s", n, l.screen())
		}
		move(fakeoa.Call, "118.35", "118.35", "P&L +819.00 INR") // watchlist and top line

		l.chain()
		l.tap("down", "enter") // the contract below the one at the money
		l.wait(3 * time.Second)
		move(fakeoa.Index, "24523.45", "LTP 24,523.45")
		move(fakeoa.Call, "121.15", "121.15", "121.20", "121.10")
		move(market.Ref{Exchange: "NFO", Symbol: "NIFTY29DEC2624550CE"}, "77.65", "LTP 77.65", "77.60")

		l.tap("3")
		l.wait(2 * time.Second)
		move(fakeoa.Call, "123.25", "123.25", "+1,456.00")
		if n := l.server.FeedClients(); n != 1 {
			t.Errorf("there are %d price connections", n)
		}
		if subscribed := l.server.Subscribed(); len(subscribed) != 1 {
			t.Errorf("only the position is on screen, and subscribed are %v", subscribed)
		}
	})
}

func TestPlaceChangeCancel(t *testing.T) {
	onServer(t, 120, 40, func(l *live) {
		l.server.Behave(func(b *fakeoa.Behavior) { b.Plan = fakeoa.NeverFilled() })
		l.tap("b")
		l.has("New BUY order", "ABC")
		l.tap("enter")
		l.wait(time.Second)
		l.sent() // the review sends nothing
		l.confirm("Send this order?", "LIMIT at 1,500.00", "Margin", "Charges")
		if said := l.said(); !strings.Contains(said, "ACCEPTED  LIVE BUY 1 NSE:ABC at 1,500.00: Order ") || !strings.Contains(said, "is open") {
			t.Errorf("after sending it says %q", said)
		}
		l.tap("4")
		l.wait(3 * time.Second)
		l.has("ACCEPTED", "ABC", "open")

		l.tap("m")
		l.enter("1490")
		l.tap("enter")
		l.confirm("1,500.00", "1,490.00")
		l.wait(3 * time.Second)
		l.has("1,490.00")

		l.tap("x")
		l.confirm("Cancel this order?")
		l.wait(3 * time.Second)
		l.has("cancelled")
		if orders := l.server.Orders(trade.ModeLive); len(orders) != 2 || orders[1].Status != trade.OrderCancelled {
			t.Errorf("the server has %+v", orders)
		}
		l.sent("/placeorder", "/modifyorder", "/cancelorder")
	})
}

// Everything else that can be sent, each with its own review and its own call.
func TestOtherRequests(t *testing.T) {
	tests := []struct {
		name  string
		send  func(l *live)
		paths []string
		says  []string
	}{
		{"a close", func(l *live) {
			l.tap("3", "c")
			l.confirm("Close this whole position?", "+130", "NIFTY29DEC2624500CE")
			l.held(fakeoa.Call, market.ProductNRML, "0")
		}, []string{"/placesmartorder"}, []string{"ACCEPTED", "complete"}},
		{"in pieces", func(l *live) {
			l.tap("down", "b") // the call
			l.enter("40")      // lots, more than one order may have
			l.tap("up", "left", "up", "up", "right")
			l.has("[in pieces]", "1755")
			l.tap("enter")
			l.confirm("2,600")
			l.held(fakeoa.Call, market.ProductNRML, "2730")
		}, []string{"/splitorder"}, []string{"ACCEPTED", "2 orders"}},
		{"a standing order, changed and cancelled", func(l *live) {
			l.tap("6", "n", "tab")
			l.enter("1400")
			l.tap("tab")
			l.enter("1401")
			l.tap("enter")
			l.confirm("1,400.00", "1,401.00")
			l.tap("m")
			l.enter("1380")
			l.tap("enter")
			l.confirm("1,380.00")
			l.has("1,380.00")
			l.tap("x")
			l.confirm("ABC")
			l.has("cancelled")
		}, []string{"/placegttorder", "/modifygttorder", "/cancelgttorder"}, []string{"ACCEPTED"}},
		// A sandbox run while OpenAlgo is in live mode: the run has its own mode.
		{"a strategy", func(l *live) {
			l.tap("7")
			l.wait(3 * time.Second)
			for _, keys := range [][]string{{"S", "right", "enter"}, {"X"}} {
				l.tap(keys...)
				l.wait(longSilence)
				l.has("Morning straddle", "enter st", ", SANDBOX", "sandbox mode, no real order is sent")
				l.tap("enter")
				l.wait(4 * time.Second)
			}
			l.has("ACCEPTED  SANDBOX stop strategy Morning straddle, run 1")
		}, []string{"/strategy/start", "/strategy/stop"}, []string{"SANDBOX  stop strategy Morning straddle", "ACCEPTED"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			onServer(t, 120, 40, func(l *live) {
				l.server.Behave(func(b *fakeoa.Behavior) { b.Plan = fakeoa.Plan{Price: dec("100")} })
				tt.send(l)
				l.tap("esc", "esc", "4")
				l.wait(3 * time.Second)
				l.has(tt.says...)
				l.sent(tt.paths...)
			})
		})
	}
}

// Whatever goes wrong on the way, one confirmation is one request, and the screen
// says what is known and no more.
func TestTroubleOnTheWay(t *testing.T) {
	const like, look = "Looks like this one:", "Look at the order book"
	const soon, long = 5 * time.Second, ticket.LookFor + 5*time.Second
	tests := []struct {
		name  string
		fault fakeoa.Fault
		plan  fakeoa.Plan
		after time.Duration
		says  []string
		held  string // of the stock in the end
	}{
		{"the reply is lost", fakeoa.LostReply(), fakeoa.Plan{}, soon, []string{"UNKNOWN", like}, "1"},
		{"the request is lost", fakeoa.LostRequest(), fakeoa.Plan{}, long, []string{"UNKNOWN", look}, "0"},
		{"the server fails after sending", fakeoa.ErrorAfter(), fakeoa.Plan{}, soon, []string{"UNKNOWN", like}, "1"},
		{"the broker does not answer", fakeoa.Unanswered(), fakeoa.Plan{}, soon, []string{"UNKNOWN", like}, "1"},
		{"too many requests", fakeoa.RateLimited(), fakeoa.Plan{}, soon, []string{"NOT PLACED"}, "0"},
		{"the broker rejects it", fakeoa.Fault{}, fakeoa.Plan{Reject: "not enough margin"}, soon, []string{"REFUSED", "not enough margin"}, "0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			onServer(t, 120, 40, func(l *live) {
				l.server.Inject("/placeorder", tt.fault)
				l.server.Plan(tt.plan)
				l.server.SetPrice(fakeoa.Stock, fakeoa.Price{Last: dec("1500"), Bid: dec("1499"), Ask: dec("1499.5")})
				l.wait(time.Second)
				l.tap("b", "enter")
				l.confirm("Send this order?")
				l.tap("4")
				l.wait(tt.after)
				l.has(tt.says...)
				l.sent("/placeorder")
				l.held(fakeoa.Stock, market.ProductMIS, tt.held)
			})
		})
	}
}

func TestBasketWithALegThatFails(t *testing.T) {
	onServer(t, 200, 60, func(l *live) {
		l.chain()
		l.tap("5", "L", "right", "L") // the call and the put at the money
		l.wait(2 * time.Second)
		l.server.Plan(fakeoa.Plan{}, fakeoa.Plan{Reject: "not enough margin"})
		l.tap("tab", "enter")
		l.confirm("Send these 2 orders together?", "NIFTY29DEC2624500CE", "NIFTY29DEC2624500PE")
		if said := l.said(); !strings.Contains(said, "PARTLY PLACED  LIVE basket of 2: ") {
			t.Errorf("after sending it says %q", said)
		}
		l.tap("4")
		l.wait(3 * time.Second)
		l.has("PARTLY PLACED", "1 accepted, 1 rejected by the broker", "not enough margin")
		l.sent("/basketorder")
		l.tap("5", "enter") // out of habit
		l.wait(2 * time.Second)
		l.has("This basket was sent.")
		if l.open() != "" {
			t.Error("the same basket can be sent again")
		}
		l.tap("4", "tab", "tab", "d", "5", "enter") // also when its report is gone
		l.wait(2 * time.Second)
		l.has("This basket was sent.")
		if l.open() != "" || len(l.m.cfg.Tickets.Snapshot().Reports) != 0 {
			t.Errorf("after its report was dismissed, the same basket can be sent again:\n%s", l.screen())
		}
		l.sent("/basketorder")
	})
}

func TestTheModeChangesBeforeSending(t *testing.T) {
	onServer(t, 120, 40, func(l *live) {
		l.server.SetMode(trade.ModeSandbox)
		l.wait(20 * time.Second)
		l.tap("b", "enter")
		l.wait(time.Second)
		l.has(" SANDBOX ", "Send this order?")
		l.server.SetMode(trade.ModeLive)
		l.wait(100 * time.Millisecond)
		l.tap("enter")
		l.wait(2 * time.Second)
		l.has("THIS CANNOT BE SENT", "OpenAlgo changed its mode, so nothing was sent")
		l.tap("enter", "enter")
		l.sent()
		// The next order is about the mode that OpenAlgo is in now.
		l.tap("esc", "enter")
		l.confirm("Send this order?")
		l.sent("/placeorder")
	})
}

func TestTheServerGoesAndComesBack(t *testing.T) {
	onServer(t, 120, 40, func(l *live) {
		l.tap("b")
		l.tap("enter")
		l.wait(time.Second)
		l.has("Send this order?")
		l.wire.setCut(true)
		l.wait(30 * time.Second)
		l.has("MODE UNKNOWN", "OpenAlgo does not answer", "no live prices", "THIS CANNOT BE SENT", "it is not known whether OpenAlgo is in live or sandbox mode")
		l.tap("enter")
		l.wait(time.Second)
		l.tap("esc", "esc")
		l.server.Move(fakeoa.Stock, "1555.55")
		l.wire.setCut(false)
		l.wait(40 * time.Second)
		l.has(" LIVE ", "live prices silent", "1,555.55") // nobody has traded since
		l.server.Move(fakeoa.Stock, "1556.65")
		l.wait(time.Second)
		l.has("prices live", "1,556.65")
		if n := l.server.FeedClients(); n != 1 {
			t.Errorf("there are %d price connections", n)
		}
		l.sent()
	})
}

// What is still open on a contract after its position was closed can open a new one.
// The trader hears of it, and nothing is cancelled for him.
func TestOrdersThatAreLeftAfterAClose(t *testing.T) {
	onServer(t, 120, 40, func(l *live) {
		l.tap("3", "b", "tab") // more of the call that is held, at a price far away
		l.enter("60")
		l.tap("enter")
		l.confirm("Send this order?", "LIMIT at 60.00")
		l.tap("esc", "c")
		l.confirm("Close", "1 order on this contract stays open")
		l.wait(6 * time.Second)
		if said := l.said(); !strings.Contains(said, "1 order is still open on NFO:NIFTY29DEC2624500CE after the close. Press 4 to see it.") {
			t.Fatalf("it says %q\n%s", said, l.screen())
		}
		l.wait(time.Minute) // it does not go by itself
		if said := l.said(); !strings.Contains(said, "1 order is still open") {
			t.Errorf("then it says %q", said)
		}
		l.sent("/placeorder", "/placesmartorder")

		l.tap("4", "down", "x")
		l.confirm("Cancel this order?")
		l.wait(6 * time.Second)
		if strings.Contains(l.screen(), "still open on") {
			t.Errorf("after the cancel:\n%s", l.screen())
		}
		l.sent("/placeorder", "/placesmartorder", "/cancelorder")
		l.held(fakeoa.Call, market.ProductNRML, "0")
	})
}

// The standing orders are read for a close, although no pane on screen shows them.
func TestAStandingOrderThatIsLeftAfterAClose(t *testing.T) {
	onServer(t, 120, 40, func(l *live) {
		l.server.SetGTTs(trade.ModeLive, trade.GTT{
			ID: "gtt-1", Status: "active", Active: true, Ref: fakeoa.Call, Kind: trade.GTTSingle, Triggers: []decimal.Decimal{dec("90")}, LastPrice: dec("112"),
			Legs: []trade.GTTLeg{{Side: trade.Sell, Quantity: dec("130"), Price: dec("89"), PriceType: trade.PriceLimit, Product: market.ProductNRML}},
		})
		l.tap("3", "c")
		l.wait(3 * time.Second)
		l.confirm("Close", "1 order on this contract stays open")
		l.wait(6 * time.Second)
		if said := l.said(); !strings.Contains(said, "1 order is still open on NFO:NIFTY29DEC2624500CE after the close. Press 6 to see it.") {
			t.Errorf("it says %q\n%s", said, l.screen())
		}
		l.sent("/placesmartorder")
	})
}

func TestAnAlertIsDelivered(t *testing.T) {
	for at, channel := range trade.Channels() {
		t.Run(string(channel), func(t *testing.T) {
			onServer(t, 120, 40, func(l *live) {
				l.tap("a")
				l.enter("1510")
				l.tap("tab", "tab", "tab", "tab") // past when, again and note
				for range at {
					l.tap("tab")
				}
				l.tap("space")
				if l.has("[x] " + string(channel)); strings.Count(l.screen(), "[x]") != 1 {
					t.Errorf("more than one service is chosen:\n%s", l.screen())
				}
				l.tap("enter", "7") // a page without the price of the stock
				l.wait(2 * time.Second)
				if len(l.raw) != 0 || len(l.server.Notifications()) != 0 {
					t.Errorf("it rang at once: %q", l.raw)
				}
				l.server.Move(fakeoa.Stock, "1512")
				l.wait(5 * time.Second)
				l.has("NSE:ABC rose to 1,510.00", "1,512.00")
				if len(l.raw) != 1 {
					t.Errorf("it rang %d times", len(l.raw))
				}
				sent := l.server.Notifications()
				if len(sent) != 1 || sent[0].Channel != channel || !strings.Contains(sent[0].Text, "NSE:ABC rose to 1,510.00. The last price was 1,512.00") {
					t.Errorf("delivered were %+v", sent)
				}
				for _, other := range trade.Channels() {
					want := 0
					if other == channel {
						want = 1
					}
					if n := len(l.server.Requests("/" + string(other) + "/notify")); n != want {
						t.Errorf("%s was asked %d times, want %d", other, n, want)
					}
				}
				l.tap("6", "tab")
				l.wait(time.Second)
				l.has(string(channel) + " sent")
				l.sent() // an alert never places an order
			})
		})
	}
}

// A service that does not take the message says why, and is not asked again.
func TestAnAlertThatIsNotDelivered(t *testing.T) {
	onServer(t, 120, 40, func(l *live) {
		l.server.Refuse("/slack/notify", http.StatusForbidden, "Slack alerts are turned off.")
		l.tap("a")
		l.enter("1510")
		l.tap("tab", "tab", "tab", "tab", "tab", "tab", "space")
		l.has("[x] slack")
		l.tap("enter", "6", "tab")
		l.server.Move(fakeoa.Stock, "1512")
		l.wait(time.Minute)
		l.has("NSE:ABC rose to 1,510.00", "Slack alerts are turned off.")
		l.hasNot("slack sent")
		if n := len(l.server.Requests("/slack/notify")); n != 1 {
			t.Errorf("slack was asked %d times", n)
		}
	})
}

// One key hides the account in every workspace, and orders still go out right.
func TestPrivacyEverywhere(t *testing.T) {
	onServer(t, 200, 60, func(l *live) {
		l.server.SetFunds(trade.ModeLive, map[string]string{"availablecash": "912345.67", "collateral": "0", "m2munrealized": "0", "m2mrealized": "0", "utiliseddebits": "0"})
		l.server.TradeElsewhere(trade.ModeLive, fakeoa.Put, market.ProductNRML, trade.Sell, "195")
		l.server.SetHoldings(trade.ModeLive, trade.Holding{Ref: fakeoa.Stock, Quantity: null("43"), AveragePrice: dec("1313.15"), LastPrice: dec("1500")})
		l.wait(time.Minute)
		l.tap("b", "enter")
		l.confirm()
		// broker, cash, holding, positions, order number, profit
		secrets := []string{"broker1", "9,12,345.67", "1,313.15", " 43 ", "+130", "-195", "926122400000003", "-16.25"}
		tour := func() (shown []string) {
			for _, w := range Workspaces() {
				l.tap(w.Key)
				l.wait(3 * time.Second)
				for _, secret := range secrets {
					if strings.Contains(l.screen(), secret) && !slices.Contains(shown, secret) {
						shown = append(shown, secret)
					}
				}
			}
			return shown
		}
		if shown := tour(); len(shown) != len(secrets) {
			t.Fatalf("without the switch only %q can be seen", shown)
		}
		l.tap("h")
		if shown := tour(); len(shown) != 0 {
			t.Errorf("with the switch on, %q can be seen", shown)
		}
		l.tap("3", "down", "c")
		l.wait(3 * time.Second)
		l.has("Close this whole position?", "NIFTY29DEC2624500PE")
		l.hasNot("195", "9,12,345.67", "broker1")
		l.confirm("Close this whole position?")
		l.held(fakeoa.Put, market.ProductNRML, "0")
		l.held(fakeoa.Call, market.ProductNRML, "130")
		l.hasNot("195", "9,12,345.67", "broker1")
	})
}

// The next start looks the same, still waits for the alert, and still knows that an
// order has no answer.
func TestTheNextStart(t *testing.T) {
	onServer(t, 120, 40, func(l *live) {
		l.tap("a")
		l.enter("1510")
		l.tap("enter")
		l.server.Inject("/placeorder", fakeoa.LostRequest())
		l.tap("b", "enter")
		l.confirm()
		l.tap("6")
		l.stop()
		l.start(120, 40)
		l.has("[6 Standing]", "rises to 1,510.00", "waiting")
		l.tap("4")
		l.wait(3 * time.Second)
		l.has("BUY 1 NSE:ABC at 1,500.00", "UNKNOWN", "Sent before this program was started")
		l.sent("/placeorder")
	})
}

func TestTheNextExpiry(t *testing.T) {
	onServer(t, 120, 40, func(l *live) {
		l.chain()
		before := len(l.server.Subscribed())
		l.tap("e")
		l.wait(3 * time.Second)
		l.server.Move(market.Ref{Exchange: "NFO", Symbol: "NIFTY05JAN2724500CE"}, "143.15")
		l.wait(time.Second)
		l.has("05JAN27", "143.15", "NIFTY05JAN2724500CE")
		// Of the contracts before, only the one with a position is still needed.
		if after := len(l.server.Subscribed()); after != before+1 {
			t.Errorf("%d prices are subscribed, and %d before", after, before)
		}

		// The next start has the expiry that was chosen, until that has passed.
		l.stop()
		l.start(120, 40)
		l.has("[2 Options]", "05JAN27", "NIFTY05JAN2724500CE")
		l.stop()
		save := func(expiry market.Date) {
			settings, err := prefs.Open(filepath.Join(l.dir, "prefs.json"))
			if err == nil {
				err = settings.Update(func(p *prefs.Prefs) error { p.Chain.Expiry = expiry; return nil })
			}
			if err = errors.Join(err, settings.Close()); err != nil {
				t.Fatal(err)
			}
		}
		save(market.Date{Year: 2026, Month: time.December, Day: 22})
		l.start(120, 40)
		l.has("[2 Options]", "29DEC26", "NIFTY29DEC2624500CE")
		l.tap("e")
		l.wait(3 * time.Second)
		l.has("05JAN27")
	})
}
