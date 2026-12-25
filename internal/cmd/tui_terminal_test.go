//go:build darwin || linux

package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/marketcalls/openalgo-cli/internal/tui/ptytest"
)

// tuiRun is the whole command in a pseudo-terminal, against a made-up server.
type tuiRun struct {
	*ptytest.Terminal
	t      *testing.T
	dir    string
	server *fakeoa.Server
	ended  chan tuiEnd
}

type tuiEnd struct {
	stderr string
	err    error
}

func startTUI(t *testing.T) *tuiRun { return startTUIWith(t, "") }

// startTUIWith starts it with a settings file, or without one for "".
func startTUIWith(t *testing.T, settings string) *tuiRun {
	t.Helper()
	return startTUIAs(t, settings, func() (string, error) {
		_, stderr, err := runRootStderr(t, "tui")
		return stderr, err
	})
}

// startTUIAs starts it with run.
func startTUIAs(t *testing.T, settings string, run func() (stderr string, err error)) *tuiRun {
	t.Helper()
	dir := isolateConfig(t)
	if settings != "" {
		if err := os.MkdirAll(filepath.Join(dir, "terminal"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "terminal", "prefs.json"), []byte(settings), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	server := fakeoa.New(fakeoa.Config{})
	t.Cleanup(server.Close)
	address, err := server.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENALGO_API_KEY", fakeoa.Key)
	t.Setenv("OPENALGO_HOST", "http://"+address.String())
	t.Setenv("OPENALGO_WS_URL", "ws://"+address.String())
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("TERM_PROGRAM", "")
	t.Setenv("LC_ALL", "en_US.UTF-8")

	r := &tuiRun{ptytest.Open(t, 120, 40), t, dir, server, make(chan tuiEnd, 1)}
	r.Read()
	stdin, stdout := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = r.Program, r.Program
	t.Cleanup(func() { os.Stdin, os.Stdout = stdin, stdout })
	go func() {
		stderr, err := run()
		r.ended <- tuiEnd{stderr, err}
	}()
	return r
}

func (r *tuiRun) press(keys ...string) {
	for _, key := range keys {
		r.Type(key)
		time.Sleep(400 * time.Millisecond) // like a hand; Enter needs it after a window opens
	}
}

func (r *tuiRun) end() tuiEnd {
	r.t.Helper()
	select {
	case e := <-r.ended:
		if r.Raw() {
			r.t.Error("the terminal was not given back")
		}
		return e
	case <-time.After(20 * time.Second):
		r.t.Fatal("the program did not end")
		return tuiEnd{}
	}
}

// TestTUIInATerminal finds a symbol, buys it, hides the figures and quits.
func TestTUIInATerminal(t *testing.T) {
	r := startTUI(t)
	r.WaitFor("LIVE")
	r.WaitFor("Watchlist")
	r.press("/")
	r.Type("ABC")
	r.WaitFor("1 found")
	r.press("\r")
	r.WaitFor("ABC is selected")
	r.press("b")
	r.WaitFor("New BUY order")
	r.press("\r")
	r.WaitFor("Send this order?")
	if n := len(r.server.Orders(trade.ModeLive)); n != 0 {
		t.Fatalf("%d orders were sent before the review", n)
	}
	r.WaitFor("enter send, LIVE")
	// This terminal does not say whether a key is held, so an Enter that follows the
	// one before it too soon can be a repeat.
	r.press("\r")
	r.WaitFor("leave it alone for two seconds")
	if n := len(r.server.Orders(trade.ModeLive)); n != 0 {
		t.Fatalf("%d orders were sent by an Enter that can be a repeat", n)
	}
	time.Sleep(2 * time.Second)
	r.press("\r")
	eventually(t, "the order", func() bool { return len(r.server.Orders(trade.ModeLive)) == 1 })
	r.press("3")
	r.WaitFor("Holdings")
	r.press("h")
	r.WaitFor("Private figures are hidden")
	r.press("q")
	if e := r.end(); e.err != nil || e.stderr != "" {
		t.Errorf("ended with %v and said %q", e.err, e.stderr)
	}
	if n := len(r.server.Orders(trade.ModeLive)); n != 1 {
		t.Errorf("%d orders, want 1", n)
	}
	log, err := os.ReadFile(filepath.Join(r.dir, "terminal", "tui.log"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(log), fakeoa.Key) || strings.Contains(r.Output(), fakeoa.Key) {
		t.Error("the API key was written")
	}
	if len(log) != 0 {
		t.Errorf("problems in the log:\n%s", log)
	}
}

func TestTUIEndsWithASignal(t *testing.T) {
	r := startTUI(t)
	r.WaitFor("Watchlist")
	if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	if e := r.end(); e.err != nil {
		t.Errorf("ended with %v", e.err)
	}
}

// A theme of the user's own is kept with enter, and stays in the file as it was written.
// Another one that is only looked at when the program is stopped is not saved.
func TestTUIThemes(t *testing.T) {
	const mine = `{"name":"my desk","ground":"#203040","gain":"red"}`
	r := startTUIWith(t, `{"version":1,"themes":[`+mine+`]}`)
	r.WaitFor("Watchlist")
	r.press("T")
	r.WaitFor("in use")
	r.press("desk", "\r")
	r.WaitFor("The theme my desk is in use.")
	r.press("T", "plum")
	r.WaitFor("> plum")
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if e := r.end(); e.err != nil {
		t.Errorf("ended with %v", e.err)
	}
	data, err := os.ReadFile(filepath.Join(r.dir, "terminal", "prefs.json"))
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Theme  string            `json:"theme"`
		Themes []json.RawMessage `json:"themes"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	var text bytes.Buffer
	if len(file.Themes) != 1 || json.Compact(&text, file.Themes[0]) != nil || text.String() != mine || file.Theme != "my desk" {
		t.Errorf("the file has the theme %q and the themes %s", file.Theme, file.Themes)
	}
}
