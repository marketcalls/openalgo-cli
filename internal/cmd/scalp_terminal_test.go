//go:build darwin || linux

package cmd

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/marketcalls/openalgo-cli/internal/tui/ptytest"
	"github.com/shopspring/decimal"
)

// enterAgain is how long Enter has to be let go before it confirms something else, in a
// terminal where nobody has measured how a held key repeats.
const enterAgain = 2 * time.Second

// TestScalpInATerminal runs the whole program in a pseudo-terminal against a
// made-up server: it opens an option chain, turns scalping on, buys, closes and
// quits.
func TestScalpInATerminal(t *testing.T) {
	dir := isolateConfig(t)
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

	terminal := ptytest.Open(t, 120, 40)
	terminal.Read()
	stdin, stdout := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = terminal.Program, terminal.Program
	t.Cleanup(func() { os.Stdin, os.Stdout = stdin, stdout })

	type result struct {
		stderr string
		err    error
	}
	ended := make(chan result, 1)
	go func() {
		_, stderr, err := runRootStderr(t, "scalp", "--symbol", "NIFTY", "--exchange", "NFO", "--sl", "10")
		ended <- result{stderr, err}
	}()

	held := func() string { return server.Position(trade.ModeLive, fakeoa.Call, "NRML").Quantity.String() }
	press := func(key string) {
		terminal.Type(key)
		time.Sleep(400 * time.Millisecond) // Enter needs this after a window opens
	}
	terminal.WaitFor("a = on")
	terminal.WaitFor("STRIKES")
	press("a")
	terminal.WaitFor("HOLD THE UP KEY")
	press("\r")
	terminal.WaitFor("every order is real")
	time.Sleep(enterAgain)
	press("\r")
	terminal.WaitFor("LIVE, real orders")

	press("\x1b[A")
	eventually(t, "the position to open", func() bool { return held() == "65" })
	terminal.WaitFor("FILLED")
	press("x")
	eventually(t, "the position to close", func() bool { return held() == "0" })
	press("\x1b")
	eventually(t, "scalping to turn off", func() bool { return strings.Contains(terminal.Output(), "KEYBOARD SCALPING OFF") })
	press("q")

	select {
	case r := <-ended:
		if r.err != nil {
			t.Errorf("ended with %v", r.err)
		}
		if r.stderr != "" {
			t.Errorf("said %q", r.stderr)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the program did not end")
	}
	if terminal.Raw() {
		t.Error("the terminal was not given back")
	}
	if n := len(server.Orders(trade.ModeLive)); n != 2 {
		t.Errorf("%d orders, want 2", n)
	}
	log, err := os.ReadFile(filepath.Join(dir, "scalp", "scalp.log"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(log), fakeoa.Key) || strings.Contains(terminal.Output(), fakeoa.Key) {
		t.Error("the API key was written")
	}
}

// TestProgram is not a test. It is the program itself, for tests that need another
// process: they run this test binary with OPENALGO_TEST_PROGRAM set, and the arguments
// after two dashes.
func TestProgram(*testing.T) {
	if os.Getenv("OPENALGO_TEST_PROGRAM") == "" {
		return
	}
	os.Args = append(os.Args[:1], flag.Args()...)
	_ = Execute()
	os.Exit(0)
}

// TestScalpEndsWhenTheTerminalStalls ends the program from another window, after the
// connection to its own terminal has dropped. The stops end then, so the process has
// to end too: as long as it lives and holds the account, no other can take over.
func TestScalpEndsWhenTheTerminalStalls(t *testing.T) {
	dir := isolateConfig(t)
	server := fakeoa.New(fakeoa.Config{})
	t.Cleanup(server.Close)
	address, err := server.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	terminal := ptytest.Open(t, 120, 40)
	terminal.Read()

	program := exec.Command(os.Args[0], "-test.run=^TestProgram$", "--", "scalp", "--symbol", "NIFTY", "--exchange", "NFO", "--sl", "10")
	program.Env = append(os.Environ(), "OPENALGO_TEST_PROGRAM=1", "TERM=xterm-256color", "TERM_PROGRAM=",
		"OPENALGO_API_KEY="+fakeoa.Key, "OPENALGO_HOST=http://"+address.String(), "OPENALGO_WS_URL=ws://"+address.String())
	program.Stdin, program.Stdout, program.Stderr = terminal.Program, terminal.Program, terminal.Program
	if err := program.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- program.Wait() }()
	t.Cleanup(func() { _ = program.Process.Kill() })

	press := func(key string) {
		terminal.Type(key)
		time.Sleep(400 * time.Millisecond)
	}
	terminal.WaitFor("a = on")
	terminal.WaitFor("STRIKES")
	press("a")
	terminal.WaitFor("HOLD THE UP KEY")
	press("\r")
	terminal.WaitFor("every order is real")
	time.Sleep(enterAgain)
	press("\r")
	terminal.WaitFor("LIVE, real orders")
	press("\x1b[A")
	eventually(t, "the position to open", func() bool {
		return server.Position(trade.ModeLive, fakeoa.Call, "NRML").Quantity.String() == "65"
	})
	terminal.WaitFor("FILLED")

	price := server.Price(fakeoa.Call).Last
	terminal.Stall()
	for i := range 100 { // until nothing more fits between the program and the terminal
		server.Move(fakeoa.Call, price.Add(decimal.NewFromInt(int64(i%3))).String())
		terminal.Type("c") // the chart comes and goes
		time.Sleep(50 * time.Millisecond)
	}
	if held := server.Position(trade.ModeLive, fakeoa.Call, "NRML").Quantity.String(); held != "65" {
		t.Fatalf("%s are held, want 65", held)
	}
	if err := program.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	account := store.AccountID("http://"+address.String(), fakeoa.Key)
	eventually(t, "the account to be free", func() bool {
		next, err := store.Open(filepath.Join(dir, "scalp"), account)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = next.Close() }()
		return next.HeldBy() == nil
	})
	select {
	case err := <-ended:
		if err != nil {
			t.Errorf("ended with %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the program did not end")
	}
}

func eventually(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !done(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("waited in vain for %s", what)
		}
	}
}

// TestScalpTheme runs the whole program with the settings of openalgo tui: it starts in the
// theme that is saved there, T and Enter save another one and nothing else, and a file that
// cannot be read stops neither the start nor anything after it.
func TestScalpTheme(t *testing.T) {
	const midnight, home = "\x1b]11;#080f24\x07", "\x1b[H"
	for name, test := range map[string]struct {
		content string // of the file, or "" for none
		ground  bool   // it starts on a background of its own
		says    string
		want    string // the theme in the file at the end
	}{
		"a saved theme": {`{"version": 1, "theme": "midnight", "workspace": 3, "themes": [{"name": "mine", "gain": "#22AA55"}]}`, true, "The theme standard is in use.", `"theme": "standard"`},
		"no file":       {"", false, "The theme standard is in use.", `"theme": "standard"`},
		"a damaged one": {`{"theme": "midnight", "watch`, false, "could not be read", `{"theme": "midnight", "watch`},
	} {
		t.Run(name, func(t *testing.T) {
			dir := isolateConfig(t)
			path := filepath.Join(dir, "terminal", "prefs.json")
			if test.content != "" {
				if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(test.content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			server := fakeoa.New(fakeoa.Config{})
			t.Cleanup(server.Close)
			address, err := server.Listen("127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			terminal := ptytest.Open(t, 120, 40)
			terminal.Read()
			program := exec.Command(os.Args[0], "-test.run=^TestProgram$", "--", "scalp", "--symbol", "NIFTY", "--exchange", "NFO")
			program.Env = append(os.Environ(), "OPENALGO_TEST_PROGRAM=1", "TERM=xterm-256color", "COLORTERM=truecolor", "TERM_PROGRAM=", "NO_COLOR=",
				"OPENALGO_API_KEY="+fakeoa.Key, "OPENALGO_HOST=http://"+address.String(), "OPENALGO_WS_URL=ws://"+address.String())
			program.Stdin, program.Stdout, program.Stderr = terminal.Program, terminal.Program, terminal.Program
			if err := program.Start(); err != nil {
				t.Fatal(err)
			}
			ended := make(chan error, 1)
			go func() { ended <- program.Wait() }()
			t.Cleanup(func() { _ = program.Process.Kill() })
			press := func(key string) {
				terminal.Type(key)
				time.Sleep(500 * time.Millisecond)
			}

			terminal.WaitFor("a = on")
			terminal.WaitFor("STRIKES")
			press("\x1b]11;rgb:1010/1010/1010\x07")
			if got := strings.Contains(strings.ToLower(terminal.Output()), midnight); got != test.ground {
				t.Errorf("it starts in the saved theme: %t, want %t", got, test.ground)
			}
			press("T")
			terminal.WaitFor("COLOR THEMES")
			press(home) // the standard theme
			time.Sleep(enterAgain)
			press("\r")
			terminal.WaitFor(test.says)
			eventually(t, "the file", func() bool {
				data, err := os.ReadFile(path)
				return err == nil && strings.Contains(string(data), test.want)
			})
			press("q")
			select {
			case err := <-ended:
				if err != nil {
					t.Errorf("ended with %v", err)
				}
			case <-time.After(15 * time.Second):
				t.Fatal("the program did not end")
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if test.ground && (!strings.Contains(string(data), `"mine"`) || !strings.Contains(string(data), `"workspace": 3`)) {
				t.Errorf("something else was lost:\n%s", data)
			}
			if out := terminal.Output(); test.ground != strings.Contains(out, "\x1b]111\x07") {
				t.Errorf("the terminal has its background back: %t", !test.ground)
			}
			if files, err := os.ReadDir(filepath.Dir(path)); err != nil || slices.ContainsFunc(files, func(f os.DirEntry) bool { return strings.Contains(f.Name(), "damaged") }) {
				t.Errorf("the folder has %v, %v", files, err)
			}
		})
	}
}
