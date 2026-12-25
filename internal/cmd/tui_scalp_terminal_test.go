//go:build darwin || linux

package cmd

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/fatih/color"
	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/marketcalls/openalgo-cli/internal/tui"
	"github.com/marketcalls/openalgo-cli/internal/tui/ptytest"
	"github.com/shopspring/decimal"
	"golang.org/x/sys/unix"
)

// handOver is a little longer than the time after a change in which no key counts.
const handOver = 1100 * time.Millisecond

// since waits for a text that is written after the first bytes of the output.
func (r *tuiRun) since(from int, text string) {
	r.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if strings.Contains(ansi.Strip(r.Output()[from:]), text) {
			return
		}
	}
	r.t.Fatalf("the program did not write %q but %q", text, ansi.Strip(r.Output()[from:]))
}

// after presses a key, and waits for a text that is written because of it.
func (r *tuiRun) after(key, text string) (from int) {
	r.t.Helper()
	from = len(r.Output())
	r.Type(key)
	r.since(from, text)
	return from
}

// hold types a key as a terminal does while it is held down.
func (r *tuiRun) hold(key string, length time.Duration) {
	for end := time.Now().Add(length); time.Now().Before(end); time.Sleep(30 * time.Millisecond) {
		r.Type(key)
	}
}

// choose selects a symbol with the search.
func (r *tuiRun) choose(ref market.Ref) {
	r.t.Helper()
	r.press("/")
	r.Type(ref.Symbol)
	r.WaitFor(" found ") // an option is found together with its chain
	r.press("\r")
	r.WaitFor(ref.Symbol + " is selected")
}

func account() string { return store.AccountID(os.Getenv("OPENALGO_HOST"), fakeoa.Key) }

func (r *tuiRun) store() store.Store {
	r.t.Helper()
	s, err := store.Open(filepath.Join(r.dir, "scalp"), account())
	if err != nil {
		r.t.Fatal(err)
	}
	return s
}

// held reports whether the program holds the lock that lets one window trade.
func (r *tuiRun) held() bool {
	s := r.store()
	defer func() { _ = s.Close() }()
	return s.HeldBy() != nil
}

// screensClosed checks that each full screen was closed before the next one opened, and
// that everything that was turned on is off at the end.
func (r *tuiRun) screensClosed(want int) {
	r.t.Helper()
	const opens, closes = "\x1b[?1049h", "\x1b[?1049l"
	var on []string
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		on = nil // the last bytes can still be on their way
		screens := strings.Split(r.Output(), opens)
		if len(screens) != want+1 {
			r.t.Fatalf("%d screens were opened, want %d", len(screens)-1, want)
		}
		for _, screen := range screens[1:] {
			for name, pair := range map[string][2]string{
				"the full screen": {opens, closes}, "a hidden cursor": {"\x1b[?25l", "\x1b[?25h"}, "paste": {"\x1b[?2004h", "\x1b[?2004l"},
				"the mouse": {"\x1b[?1002h", "\x1b[?1002l"}, "focus": {"\x1b[?1004h", "\x1b[?1004l"}, "the long form of keys": {"\x1b[>27u", "\x1b[<1u"},
				"the ground": {"\x1b]11;#", "\x1b]111"}, "the color of text": {"\x1b]10;#", "\x1b]110"},
			} {
				if strings.LastIndex(opens+screen, pair[0]) > strings.LastIndex(screen, pair[1])+len(opens) {
					on = append(on, name)
				}
			}
		}
		if len(on) == 0 {
			return
		}
	}
	r.t.Errorf("a screen left behind: %q", on)
}

// TestTUIOpensTheScalper goes to the scalper with a contract and comes back, while keys
// are held down over each change.
func TestTUIOpensTheScalper(t *testing.T) {
	r := startTUI(t)
	r.WaitFor("Watchlist")
	r.choose(fakeoa.Call)
	r.press("4")
	r.WaitFor("[4 Orders]")

	at := r.after("K", "KEYBOARD SCALPING OFF")
	for range 25 { // for longer than two seconds: what turns scalping on, buys and quits
		r.Type("a")
		r.hold("\r", 60*time.Millisecond)
		r.Type("\x1b[A")
	}
	r.since(at, "STRIKES")
	r.since(at, "NIFTY NFO")
	r.since(at, "29DEC26")
	r.since(at, "q back to the terminal")
	r.since(at, "at once in here, also while scalping is off")
	if shown := ansi.Strip(r.Output()[at:]); strings.Contains(shown, "HOLD THE UP KEY") || strings.Contains(shown, "SCALPING ON") {
		t.Fatalf("held keys turned scalping on: %q", shown)
	}
	if !r.held() {
		t.Error("the scalper does not hold the account")
	}

	time.Sleep(handOver)
	at = len(r.Output())
	r.hold("q", 2500*time.Millisecond)
	r.since(at, "[4 Orders]")
	select {
	case e := <-r.ended:
		t.Fatalf("a held q ended the terminal too: %+v", e)
	case <-time.After(2100 * time.Millisecond):
	}
	r.after("1", "Chart  NFO:"+fakeoa.Call.Symbol)
	r.press("q")
	if e := r.end(); e.err != nil || e.stderr != "" {
		t.Errorf("ended with %v and said %q", e.err, e.stderr)
	}
	r.screensClosed(3)
	if n := len(r.server.Orders(trade.ModeLive)); n != 0 {
		t.Errorf("%d orders were sent", n)
	}
	if strings.Contains(r.shown(), "WATCHING ONLY") {
		t.Error("one of them did not get the account")
	}
	for _, name := range []string{"terminal/tui.log", "scalp/scalp.log"} {
		log, err := os.ReadFile(filepath.Join(r.dir, name))
		if err != nil || len(log) != 0 && name == "terminal/tui.log" || bytes.Contains(log, []byte(fakeoa.Key)) {
			t.Errorf("%s: %v\n%s", name, err, log)
		}
	}
}

// buyWithAStop goes to the scalper, turns it on and buys a call that gets a stop.
func (r *tuiRun) buyWithAStop() {
	r.t.Helper()
	r.WaitFor("Watchlist")
	r.choose(fakeoa.Call)
	r.setAStop()
	r.after("K", "STRIKES")
	r.buyInTheScalper()
}

// setAStop saves the stop that the scalper gives to what it buys.
func (r *tuiRun) setAStop() {
	r.t.Helper()
	settings := r.store()
	if err := settings.UpdateSettings(func(s *store.Settings) {
		s.Protection.Stop = market.Offset{Value: decimal.NewFromInt(10)}
	}); err != nil {
		r.t.Fatal(err)
	}
	if err := settings.Close(); err != nil {
		r.t.Fatal(err)
	}
}

// buyInTheScalper turns scalping on and buys a lot of the call.
func (r *tuiRun) buyInTheScalper() {
	r.t.Helper()
	time.Sleep(handOver)
	r.press("a")
	r.WaitFor("HOLD THE UP KEY")
	r.press("\r")
	r.WaitFor("every order is real")
	time.Sleep(enterAgain)
	r.press("\r")
	r.WaitFor("LIVE, real orders")
	r.press("\x1b[A")
	eventually(r.t, "the position to open", func() bool {
		return r.server.Position(trade.ModeLive, fakeoa.Call, "NRML").Quantity.String() == "65"
	})
	r.WaitFor("FILLED")
}

// What the scalper says at its end is on the screen of the terminal, first of all that a
// stop does not run any more.
func TestTheTerminalTellsWhatTheScalperLeft(t *testing.T) {
	r := startTUI(t)
	r.buyWithAStop()
	r.after("q", "What to do with")
	time.Sleep(400 * time.Millisecond)
	at := len(r.Output())
	r.press("\x1b[A") // from "do not quit" to "leave it without a stop"
	r.confirm("\r", "the way back", func() bool { return strings.Contains(ansi.Strip(r.Output()[at:]), "Watchlist") })
	r.since(at, "NO STOP RUNS for "+fakeoa.Call.Symbol+" on NFO (LIVE), 65 still open.")
	time.Sleep(enterAgain)
	r.after("\x1b", "saved stops. They do not run in here")
	time.Sleep(400 * time.Millisecond)
	r.press("q")
	if e := r.end(); e.err != nil || e.stderr != "" {
		t.Errorf("ended with %v and said %q", e.err, e.stderr)
	}
	r.screensClosed(3)
	if n := len(r.server.Orders(trade.ModeLive)); n != 1 {
		t.Errorf("%d orders, want 1", n)
	}
}

// Whatever ends everything does so with the same care as ever, and the terminal does not
// come back.
func TestEverythingEndsInTheScalper(t *testing.T) {
	kill := func(sig syscall.Signal) func(r *tuiRun) {
		return func(r *tuiRun) {
			if err := syscall.Kill(os.Getpid(), sig); err != nil {
				r.t.Fatal(err)
			}
		}
	}
	t.Run("SIGTERM with a stop", func(t *testing.T) {
		r := startTUI(t)
		r.buyWithAStop()
		kill(syscall.SIGTERM)(r)
		e := r.end()
		if e.err != nil || !strings.Contains(e.stderr, "Still open: 65 "+fakeoa.Call.Symbol+" on NFO (LIVE). Its stop does not run until you start openalgo scalp again.") {
			t.Errorf("ended with %v and said %q", e.err, e.stderr)
		}
		r.screensClosed(2)
	})
	for name, end := range map[string]func(r *tuiRun){
		"SIGHUP": kill(syscall.SIGHUP),
		"ctrl+c": func(r *tuiRun) { r.Type("\x03") },
	} {
		t.Run(name, func(t *testing.T) {
			r := startTUI(t)
			r.WaitFor("Watchlist")
			r.after("K", "KEYBOARD SCALPING OFF")
			end(r)
			if e := r.end(); e.err != nil || e.stderr != "" {
				t.Errorf("ended with %v and said %q", e.err, e.stderr)
			}
			r.screensClosed(2)
			if r.held() {
				t.Error("the account is not free")
			}
		})
	}
	t.Run("the window is closed", func(t *testing.T) {
		r := startTUI(t)
		r.WaitFor("Watchlist")
		r.after("K", "KEYBOARD SCALPING OFF")
		r.Close()
		select {
		case e := <-r.ended:
			if !errors.Is(e.err, tui.ErrClosed) {
				t.Errorf("ended with %v and said %q", e.err, e.stderr)
			}
		case <-time.After(20 * time.Second):
			t.Fatal("the program did not end")
		}
		if r.held() {
			t.Error("the account is not free")
		}
	})
}

// A scalper that cannot start brings the terminal back, which says why.
func TestTheScalperCannotStart(t *testing.T) {
	r := startTUI(t)
	r.WaitFor("Watchlist")
	r.choose(fakeoa.Stock)
	log := filepath.Join(r.dir, "scalp", "scalp.log")
	if err := os.Mkdir(log, 0o700); err != nil {
		t.Fatal(err)
	}
	at := r.after("K", "THE SCALPER DID NOT START: open ")
	r.since(at, "Chart  NSE:ABC")
	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2100 * time.Millisecond) // K was the last key, so it can still be held down
	r.after("K", "KEYBOARD SCALPING OFF")
	time.Sleep(handOver)
	r.after("q", "Chart  NSE:ABC")
	time.Sleep(2100 * time.Millisecond)
	r.press("q")
	if e := r.end(); e.err != nil || e.stderr != "" {
		t.Errorf("ended with %v and said %q", e.err, e.stderr)
	}
	r.screensClosed(4)
}

// The scalper does not need the alerts, so a file of them that cannot be saved is told and
// does not end everything.
func TestTheScalperWithoutAnAlertsFile(t *testing.T) {
	r := startTUI(t)
	r.WaitFor("Watchlist")
	r.choose(fakeoa.Stock)
	if err := os.Mkdir(filepath.Join(r.dir, "terminal", "alerts.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	r.press("a")
	r.WaitFor("New alert")
	r.press("9", "9", "9", "9")
	r.press("\r")
	r.WaitFor("Alert: ")
	at := r.after("K", "1 price alert is on.")
	r.confirm("\r", "the way to the scalper", func() bool { return strings.Contains(ansi.Strip(r.Output()[at:]), "KEYBOARD SCALPING OFF") })
	time.Sleep(handOver)
	r.after("q", "The alerts were not saved: alerts.json could not be")
	time.Sleep(enterAgain)
	r.press("q")
	if e := r.end(); e.err != nil || e.stderr != "" { // it could not be read either, so nothing in it has changed
		t.Errorf("ended with %v and said %q", e.err, e.stderr)
	}
	r.screensClosed(3)
}

// An order of the terminal was lost, and the trader buys the same in the scalper. That is
// not the lost one, which nobody would look for any more.
func TestAnOrderOfTheScalperIsNotTheLostOne(t *testing.T) {
	r := startTUIAs(t, "", func() (string, error) {
		journal, err := ticket.OpenJournal(filepath.Join(os.Getenv("OPENALGO_CONFIG_DIR"), "terminal", account()+"-orders.json"))
		if err != nil {
			return "", err
		}
		if err := journal.Save([]ticket.Entry{{Mode: trade.ModeLive, SentAt: time.Now(), Line: "BUY 65 of the call", Orders: []ticket.Sought{
			{Ref: fakeoa.Call, Side: trade.Buy, Product: market.ProductNRML, Quantity: decimal.NewFromInt(65)},
		}}}); err != nil {
			return "", err
		}
		_, stderr, err := runRootStderr(t, "tui")
		return stderr, err
	})
	r.WaitFor("Watchlist")
	r.choose(fakeoa.Call)
	at := r.after("K", "It is not known what became of")
	r.confirm("\r", "the way to the scalper", func() bool { return strings.Contains(ansi.Strip(r.Output()[at:]), "STRIKES") })
	time.Sleep(enterAgain) // Enter was the last key
	r.buyInTheScalper()
	at = r.after("q", "NO STOP is set for ")
	time.Sleep(3 * time.Second) // it reads the order book
	r.press("4")
	r.since(at, "Sent before this program was started")
	if shown := ansi.Strip(r.Output()[at:]); strings.Contains(shown, "looks like") {
		t.Errorf("the order of the scalper is taken for the lost one: %q", shown)
	}
	time.Sleep(enterAgain)
	r.press("q")
	r.WaitFor("Quit now?")
	r.press("y")
	if e := r.end(); e.err != nil || !strings.Contains(e.stderr, "BUY 65 of the call") {
		t.Errorf("ended with %v and said %q", e.err, e.stderr)
	}
}

// The same the other way round: the scalper has lost an order, and the trader places the same
// in the terminal. The scalper must not give that one a stop, or cancel it with F7.
func TestAnOrderOfTheTerminalIsNotTheLostOne(t *testing.T) {
	r := startTUIAs(t, "", func() (string, error) {
		state, err := store.Open(filepath.Join(os.Getenv("OPENALGO_CONFIG_DIR"), "scalp"), account())
		if err != nil {
			return "", err
		}
		if err := errors.Join(state.Save(store.State{Mode: trade.ModeLive, Orders: []store.Order{{
			ID: "lost", Ref: fakeoa.Call, Product: market.ProductNRML, Side: trade.Buy, Quantity: decimal.NewFromInt(65),
			Purpose: store.PurposeEntry, SentAt: time.Now(),
		}}}), state.Close()); err != nil {
			return "", err
		}
		_, stderr, err := runRootStderr(t, "tui")
		return stderr, err
	})
	r.WaitFor("LIVE")
	r.WaitFor("Watchlist")
	r.choose(fakeoa.Call)
	r.after("b", "New BUY order")
	time.Sleep(enterAgain)
	r.after("\r", "Send this order?")
	time.Sleep(enterAgain)
	r.confirm("\r", "the order", func() bool { return len(r.server.Orders(trade.ModeLive)) == 1 })
	r.WaitFor("ACCEPTED")
	time.Sleep(enterAgain)
	at := r.after("K", "following the BUY order of the last session")
	time.Sleep(4 * time.Second) // it reads the order book
	if shown := ansi.Strip(r.Output()[at:]); strings.Contains(shown, "was placed after all") {
		t.Errorf("the order of the terminal is taken for the lost one: %q", shown)
	}
	r.Type("\x03")
	if e := r.end(); e.err != nil || !strings.Contains(e.stderr, "Not finished: BUY 65") {
		t.Errorf("ended with %v and said %q", e.err, e.stderr)
	}
}

// ownRoutines counts the goroutines, except those of requests and their connections, which
// come and go.
func ownRoutines() (n int) {
	stacks := make([]byte, 1<<22)
	stacks = stacks[:runtime.Stack(stacks, true)]
	for _, stack := range strings.Split(string(stacks), "\n\n") {
		if !strings.Contains(stack, "net/http.") {
			n++
		}
	}
	return n
}

// openFiles counts what this process has open.
func openFiles() (files, sockets int) {
	for fd := range 256 {
		var info unix.Stat_t
		switch err := unix.Fstat(fd, &info); {
		case err != nil:
		case info.Mode&unix.S_IFMT == unix.S_IFSOCK:
			sockets++
		default:
			files++
		}
	}
	return files, sockets
}

// After many changes nothing is left behind: no goroutine, no file, no connection, and
// no color or mode of the terminal.
func TestTenChanges(t *testing.T) {
	_, sockets := openFiles()
	r := startTUIAs(t, `{"version":1,"theme":"midnight"}`, func() (string, error) {
		setupTestOutput(t)
		color.NoColor = false // so that the theme sets the ground of the window
		root := Root()
		resetFlags(root)
		var said bytes.Buffer
		root.SetErr(&said)
		root.SetArgs([]string{"tui"})
		err := root.Execute()
		root.SetErr(nil)
		return said.String(), err
	})
	stop := make(chan struct{})
	defer close(stop)
	go func() { // a terminal names the color of its ground when it is asked
		for answered := 0; ; time.Sleep(5 * time.Millisecond) {
			select {
			case <-stop:
				return
			default:
			}
			if strings.Count(r.Output(), "\x1b]11;?") > answered {
				answered++
				r.Type("\x1b]11;rgb:1010/1010/1010\x07")
			}
		}
	}()
	r.WaitFor("Watchlist")
	r.choose(fakeoa.Stock)

	var routines, files int
	for i := range 5 {
		at := r.after("K", "KEYBOARD SCALPING OFF")
		r.since(at, "ABC NSE")
		time.Sleep(handOver)
		r.after("q", "Chart  NSE:ABC")
		time.Sleep(handOver)
		eventually(t, "a live connection, and only one", func() bool { return r.server.FeedClients() == 1 })
		if i == 0 {
			routines = ownRoutines()
			files, _ = openFiles()
			continue
		}
		eventually(t, "the goroutines to end", func() bool { return ownRoutines() <= routines })
		eventually(t, "the files to be closed", func() bool { now, _ := openFiles(); return now <= files })
	}
	time.Sleep(enterAgain)
	r.press("q")
	if e := r.end(); e.err != nil || e.stderr != "" {
		t.Errorf("ended with %v and said %q", e.err, e.stderr)
	}
	r.screensClosed(11)
	// How many connections a program has for its reads differs from moment to moment, so
	// they are counted when all are over. The one that is left belongs to the server.
	eventually(t, "the connections to be closed", func() bool { _, now := openFiles(); return now <= sockets+1 })
	if n := strings.Count(r.Output(), "\x1b]11;#"); n < 6 {
		t.Errorf("the theme has set the ground %d times, want 6", n)
	}
	if strings.Contains(r.shown(), "WATCHING ONLY") {
		t.Error("one of them did not get the account")
	}
}

// While another window trades the account, both only watch.
func TestTheScalperWatchesToo(t *testing.T) {
	var other store.Store
	r := startTUIAs(t, "", func() (string, error) {
		var err error
		if other, err = store.Open(filepath.Join(os.Getenv("OPENALGO_CONFIG_DIR"), "scalp"), account()); err != nil {
			return "", err
		}
		_, stderr, err := runRootStderr(t, "tui")
		return stderr, err
	})
	r.WaitFor("trades this account.")
	r.choose(fakeoa.Stock)
	r.after("K", "WATCHING ONLY")
	time.Sleep(handOver)
	at := r.after("q", "Chart  NSE:ABC")
	r.since(at, "trades this account.")
	time.Sleep(2100 * time.Millisecond)
	r.press("q")
	if e := r.end(); e.err != nil || e.stderr != "" {
		t.Errorf("ended with %v and said %q", e.err, e.stderr)
	}
	r.screensClosed(3)
	if err := other.Close(); err != nil {
		t.Fatal(err)
	}
}

// When no terminal can open after the scalper, the window still gets its last words.
func TestTheTerminalCannotComeBack(t *testing.T) {
	r := startTUI(t)
	r.WaitFor("Watchlist")
	for _, log := range []string{filepath.Join(r.dir, "scalp", "scalp.log"), filepath.Join(r.dir, "terminal", "tui.log")} {
		if err := os.RemoveAll(log); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(log, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	r.press("K")
	if e := r.end(); e.err == nil || !strings.Contains(e.err.Error(), "the log cannot be opened") || !strings.Contains(e.stderr, "scalp.log") {
		t.Errorf("ended with %v and said %q", e.err, e.stderr)
	}
	r.screensClosed(1)
}

func signalKeys(t *testing.T, window *os.File) (quit, suspend, interrupt uint8) {
	t.Helper()
	settings, err := unix.IoctlGetTermios(int(window.Fd()), getSettings)
	if err != nil {
		t.Fatal(err)
	}
	return settings.Cc[unix.VQUIT], settings.Cc[unix.VSUSP], settings.Cc[unix.VINTR]
}

// Between the two screens nothing that is typed shows itself, and nothing of it is there
// for the next screen.
func TestThePauseDropsWhatIsTyped(t *testing.T) {
	window := ptytest.Open(t, 80, 24)
	window.Read()
	device := &pause{file: window.Program}
	for range 2 {
		device.begin()
		device.begin() // asks for nothing more
		if !window.Raw() {
			t.Fatal("what is typed would show itself")
		}
		// Ctrl+\ and Ctrl+Z would leave the window like this. Ctrl+C is caught.
		if quit, suspend, interrupt := signalKeys(t, window.Program); quit != noKey || suspend != noKey || interrupt == noKey {
			t.Errorf("the keys of the signals are %d, %d and %d", quit, suspend, interrupt)
		}
		window.Type("typed ahead\r")
		time.Sleep(50 * time.Millisecond)
		device.end()
		device.end()
		if window.Raw() {
			t.Fatal("the settings were not given back")
		}
		if quit, suspend, _ := signalKeys(t, window.Program); quit == noKey || suspend == noKey {
			t.Error("the keys of the signals were not given back")
		}
	}
	if out := window.Output(); strings.Contains(out, "typed") {
		t.Errorf("the window shows %q", out)
	}
	window.Type("after\r")
	line := make([]byte, 100)
	n, err := window.Program.Read(line)
	if err != nil || string(line[:n]) != "after\n" {
		t.Errorf("the next screen reads %q, %v", line[:n], err)
	}

	device.begin()
	device.close()
	device.begin()
	if window.Raw() {
		t.Error("a pause began although the program ends")
	}
}

// An order that is on its way keeps the scalper closed. One whose outcome nobody knows does
// not, after a question, and the terminal goes on looking for it when it is back.
func TestOrdersBeforeTheScalper(t *testing.T) {
	const path = "/placeorder"
	r := startTUI(t)
	r.WaitFor("LIVE")
	r.WaitFor("Watchlist")
	r.choose(fakeoa.Stock)
	order := func(fault fakeoa.Fault, n int) {
		t.Helper()
		r.server.Inject(path, fault)
		r.after("b", "New BUY order")
		time.Sleep(enterAgain)
		r.after("\r", "Send this order?")
		time.Sleep(enterAgain)
		r.confirm("\r", "the order", func() bool { return len(r.server.Requests(path)) == n })
	}
	order(fakeoa.Slow(4*time.Second), 1)
	r.after("K", "An order is on its way")
	eventually(t, "the order", func() bool { return len(r.server.Orders(trade.ModeLive)) == 1 })
	time.Sleep(4 * time.Second)
	r.after("K", "KEYBOARD SCALPING OFF")
	time.Sleep(handOver)
	r.after("q", "Chart  NSE:ABC")
	time.Sleep(enterAgain)

	order(fakeoa.LostRequest(), 2)
	r.after("K", "It is not known what became of")
	at := len(r.Output())
	r.confirm("\r", "the way to the scalper", func() bool { return strings.Contains(ansi.Strip(r.Output()[at:]), "KEYBOARD SCALPING OFF") })
	time.Sleep(handOver)
	at = r.after("q", "Chart  NSE:ABC")
	r.since(at, "UNKNOWN")
	time.Sleep(enterAgain)
	r.press("q")
	r.WaitFor("Quit now?")
	r.press("y")
	if e := r.end(); e.err != nil || !strings.Contains(e.stderr, "It is not known what became of: BUY 1 NSE:ABC at 1,500.00 in LIVE.") {
		t.Errorf("ended with %v and said %q", e.err, e.stderr)
	}
	if n := len(r.server.Requests(path)); n != 2 {
		t.Errorf("%d requests, want 2: an order must never be sent again", n)
	}
	r.screensClosed(5)
}
