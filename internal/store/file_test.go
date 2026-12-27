package store

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// The tests start this program again as another terminal, which can then die or
// hold the lock for real.
const childVar = "OPENALGO_STORE_TEST_CHILD"

func TestMain(m *testing.M) {
	if job := os.Getenv(childVar); job != "" {
		if err := child(job, os.Args[1]); err != nil {
			fmt.Println("error:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func child(job, dir string) error {
	s, err := Open(dir, "acct")
	if err != nil {
		return err
	}
	job, step, _ := strings.Cut(job, " ")
	switch job {
	case "hold":
		fmt.Println("ready")
		_, _ = io.Copy(io.Discard, os.Stdin) // until it is killed or told to stop
		return s.Close()
	case "die":
		s.(*fileStore).step = func(at string) error {
			if at == step {
				dieNow()
			}
			return nil
		}
		return s.Save(numbered(2))
	case "limit":
		if err := limitFileSize(); err != nil {
			return err
		}
		return s.Save(numbered(2))
	case "save":
		for n := 1; ; n++ {
			if err := s.Save(numbered(n)); err != nil {
				return err
			}
			fmt.Println(n)
		}
	}
	return errors.New("unknown job")
}

func dieNow() {
	self, err := os.FindProcess(os.Getpid())
	if err == nil {
		err = self.Kill()
	}
	time.Sleep(time.Minute) // the kill may take a moment to arrive
	panic(err)
}

func startChild(t *testing.T, job, dir string) (*exec.Cmd, *bufio.Reader, io.WriteCloser) {
	t.Helper()
	cmd := exec.Command(os.Args[0], dir)
	cmd.Env = append(os.Environ(), childVar+"="+job)
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return cmd, bufio.NewReader(out), in
}

// numbered is a state that can be recognized, and is large enough to be written
// in more than one piece.
func numbered(n int) State {
	s := State{Mode: trade.ModeLive}
	for i := range 200 {
		s.Orders = append(s.Orders, Order{ID: strconv.Itoa(n), SeenIDs: []string{strconv.Itoa(i)}})
	}
	return s
}

func number(t *testing.T, s Store) int {
	t.Helper()
	state, err := s.Load(trade.ModeLive)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Orders) == 0 {
		return 0
	}
	if len(state.Orders) != 200 || state.Orders[0].ID != state.Orders[199].ID {
		t.Fatalf("the state is a mixture: %d orders", len(state.Orders))
	}
	n, err := strconv.Atoi(state.Orders[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func open(t *testing.T, dir, account string) *fileStore {
	t.Helper()
	s, err := Open(dir, account)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s.(*fileStore)
}

func files(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func hasTemporary(t *testing.T, dir string) bool {
	t.Helper()
	for _, name := range files(t, dir) {
		if strings.HasSuffix(name, ".tmp") {
			return true
		}
	}
	return false
}

func protected(symbol, stop string) State {
	price := decimal.RequireFromString(stop)
	return State{Mode: trade.ModeLive, Positions: []Position{{
		Ref: market.Ref{Exchange: "NFO", Symbol: symbol}, Product: market.ProductNRML,
		Stop: &Stop{Long: true, StopPrice: price},
	}}}
}

func TestSaveAndLoad(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cfg", "scalp")
	s := open(t, dir, "acct")
	if s.HeldBy() != nil {
		t.Fatalf("held by %+v", s.HeldBy())
	}
	for _, mode := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		if got, err := s.Load(mode); err != nil || !reflect.DeepEqual(got, State{Mode: mode}) {
			t.Errorf("before anything was saved: %+v, %v", got, err)
		}
	}
	before := time.Now()
	if err := s.Save(protected("NIFTY29DEC2624500CE", "102.35")); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Load(trade.ModeSandbox); err != nil || len(got.Positions) != 0 {
		t.Errorf("the live state is in the sandbox file: %+v, %v", got, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	got, err := open(t, dir, "acct").Load(trade.ModeLive)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != Version || got.SavedAt.Before(before.Add(-time.Second)) || got.SavedAt.After(time.Now()) {
		t.Errorf("version %d, saved at %s", got.Version, got.SavedAt)
	}
	if len(got.Positions) != 1 || got.Positions[0].Stop.StopPrice.String() != "102.35" || !got.Positions[0].Stop.Long {
		t.Errorf("read back %+v", got)
	}

	other := open(t, dir, "other")
	if other.HeldBy() != nil {
		t.Error("another account must not be locked")
	}
	if got, err := other.Load(trade.ModeLive); err != nil || len(got.Positions) != 0 {
		t.Errorf("another account sees %+v, %v", got, err)
	}
}

func TestUnknownModeIsRefused(t *testing.T) {
	s := open(t, t.TempDir(), "acct")
	if err := s.Save(State{}); err == nil {
		t.Error("a state without a mode was saved")
	}
	if _, err := s.Load("other"); err == nil {
		t.Error("a mode that does not exist was read")
	}
}

func TestSaveAfterClose(t *testing.T) {
	s := open(t, t.TempDir(), "acct")
	for range 2 {
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	// The lock is gone, so another terminal may be writing now.
	if err := s.Save(numbered(1)); err == nil {
		t.Error("a closed store still writes")
	}
}

func TestOpenRefusesAPathAsAccount(t *testing.T) {
	for _, account := range []string{"", ".", "..", "../x", "a/b"} {
		if _, err := Open(t.TempDir(), account); err == nil {
			t.Errorf("account %q was accepted", account)
		}
	}
}

func TestPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no such permissions")
	}
	dir := filepath.Join(t.TempDir(), "scalp")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// A file that everyone can read does not stay so.
	if err := os.WriteFile(filepath.Join(dir, "acct-live.json"), []byte(`{"version":1,"mode":"live"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	s := open(t, dir, "acct")
	for _, err := range []error{
		s.Save(numbered(1)),
		s.Save(State{Mode: trade.ModeSandbox}),
		s.UpdateSettings(func(s *Settings) { s.Lots = 2 }),
		s.SaveKeyTiming("term", KeyTiming{Delay: time.Second, Gap: time.Millisecond}),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	names := files(t, dir)
	if len(names) != 6 { // with the locks of the account and of the settings
		t.Errorf("files %v, want six", names)
	}
	for _, name := range names {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s has permissions %o", name, info.Mode().Perm())
		}
	}
}

func skipIfPermissionsDoNotApply(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permissions do not stop this user")
	}
}

func TestFolderThatCannotBeWritten(t *testing.T) {
	skipIfPermissionsDoNotApply(t)
	dir := t.TempDir()
	s := open(t, dir, "acct")
	if err := s.Save(numbered(1)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if err := s.Save(numbered(2)); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("err = %v, want a permission error", err)
	}
	if n := number(t, s); n != 1 {
		t.Errorf("state %d is on disk, want 1", n)
	}
	if _, err := Open(dir, "new"); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("Open without a lock file: %v, want a permission error", err)
	}
}

func TestDamagedFile(t *testing.T) {
	good := `{"version":1,"mode":"live","positions":[{"exchange":"NFO","symbol":"X","product":"NRML","here":"65","entry":"108.2","stop":{"long":true,"stop_price":"102.35"}}]}`
	tests := []struct{ name, content string }{
		{"cut off", good[:len(good)/2]},
		{"empty", ""},
		{"zeros", strings.Repeat("\x00", 200)},
		{"text after the end", good + "}"},
		{"a price that is not a number", strings.Replace(good, "102.35", "1x2.35", 1)},
		{"a newer format", strings.Replace(good, `"version":1`, `"version":2`, 1)},
		{"no format", strings.Replace(good, `"version":1,`, "", 1)},
		{"nothing in it", "{}"},
		{"the other mode", strings.Replace(good, "live", "sandbox", 1)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "acct-live.json")
			if err := os.WriteFile(path, []byte(tt.content), 0o600); err != nil {
				t.Fatal(err)
			}
			s := open(t, dir, "acct")
			var damaged *DamagedError
			for range 3 { // reading again must not add more copies
				if _, err := s.Load(trade.ModeLive); !errors.As(err, &damaged) {
					t.Fatalf("err = %v, want a DamagedError", err)
				}
			}
			if damaged.Path != path || !strings.Contains(damaged.Error(), damaged.Copy) {
				t.Errorf("the error does not say where the files are: %v", damaged)
			}
			if names := files(t, dir); len(names) != 3 { // the file, its copy and the lock
				t.Errorf("files %v", names)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != tt.content {
				t.Errorf("the file was changed: %q, %v", got, err)
			}
			if err := s.Save(numbered(1)); err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(damaged.Copy); err != nil || string(got) != tt.content {
				t.Errorf("the copy holds %q, %v", got, err)
			}
			if n := number(t, s); n != 1 {
				t.Errorf("state %d is on disk, want 1", n)
			}
		})
	}
}

// Saving must not destroy a damaged file that nobody has looked at yet.
func TestSaveKeepsADamagedFileWithoutLoad(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "acct-live.json"), []byte("stops"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := open(t, dir, "acct").Save(numbered(1)); err != nil {
		t.Fatal(err)
	}
	checkCopy(t, dir)
}

// checkCopy looks for the one copy of a damaged file that held "stops".
func checkCopy(t *testing.T, dir string) {
	t.Helper()
	copies, err := filepath.Glob(filepath.Join(dir, "acct-live.damaged-*.json"))
	if err != nil || len(copies) != 1 {
		t.Fatalf("copies %v, %v", copies, err)
	}
	if got, err := os.ReadFile(copies[0]); err != nil || string(got) != "stops" {
		t.Errorf("the copy holds %q, %v", got, err)
	}
}

func TestDamagedFileThatCannotBeKeptIsNotOverwritten(t *testing.T) {
	skipIfPermissionsDoNotApply(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "acct-live.json")
	if err := os.WriteFile(path, []byte("stops"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := open(t, dir, "acct")
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	var damaged *DamagedError
	if _, err := s.Load(trade.ModeLive); !errors.As(err, &damaged) || damaged.Copy != "" || !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("err = %v, want a DamagedError without a copy, and why there is none", err)
	}
	if err := s.Save(numbered(1)); err == nil {
		t.Error("the damaged file was overwritten without a copy")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(numbered(1)); err != nil {
		t.Errorf("once a copy can be made, saving works again: %v", err)
	}
	checkCopy(t, dir)
}

func TestFileThatCannotBeRead(t *testing.T) {
	skipIfPermissionsDoNotApply(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "acct-live.json"), []byte("stops"), 0o000); err != nil {
		t.Fatal(err)
	}
	s := open(t, dir, "acct")
	var damaged *DamagedError
	for range 2 {
		if _, err := s.Load(trade.ModeLive); !errors.As(err, &damaged) || !errors.Is(err, fs.ErrPermission) || damaged.Copy == "" {
			t.Fatalf("err = %v, want a DamagedError with a copy", err)
		}
	}
	if err := s.Save(numbered(1)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(damaged.Copy, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(damaged.Copy); err != nil || string(got) != "stops" {
		t.Errorf("the copy holds %q, %v", got, err)
	}
}

func TestSecondTerminalOnlyReads(t *testing.T) {
	dir := t.TempDir()
	first := open(t, dir, "acct")
	if err := first.Save(numbered(1)); err != nil {
		t.Fatal(err)
	}
	second := open(t, dir, "acct")
	holder := second.HeldBy()
	if holder == nil || holder.PID != os.Getpid() || time.Since(holder.StartedAt) > time.Minute {
		t.Fatalf("held by %+v, want this process", holder)
	}
	if n := number(t, second); n != 1 {
		t.Errorf("the second terminal reads state %d, want 1", n)
	}
	for _, mode := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		if err := second.Save(State{Mode: mode}); !errors.Is(err, ErrReadOnly) {
			t.Errorf("Save = %v, want ErrReadOnly", err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "acct-sandbox.json"), []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	var damaged *DamagedError
	if _, err := second.Load(trade.ModeSandbox); !errors.As(err, &damaged) || damaged.Copy != "" {
		t.Errorf("err = %v, want a DamagedError without a copy", err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}

	if err := first.Save(numbered(2)); err != nil {
		t.Errorf("the first terminal lost its lock: %v", err)
	}
	if third := open(t, dir, "acct"); third.HeldBy() == nil {
		t.Error("closing the second terminal released the lock of the first")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if fourth := open(t, dir, "acct"); fourth.HeldBy() != nil {
		t.Errorf("still held by %+v", fourth.HeldBy())
	}
}

// A terminal that only watches must not go on saying that the other one trades.
func TestLookingAgainAtWhoHoldsTheAccount(t *testing.T) {
	dir := t.TempDir()
	first := open(t, dir, "acct")
	if first.LookAgain() != nil {
		t.Error("nobody else holds the account")
	}
	second := open(t, dir, "acct")
	if holder := second.LookAgain(); holder == nil || holder.PID != os.Getpid() {
		t.Errorf("held by %+v, want this process", holder)
	}
	if err := first.Save(numbered(1)); err != nil {
		t.Errorf("looking took the lock of the first terminal away: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if holder := second.LookAgain(); holder != nil {
		t.Errorf("held by %+v, and the first terminal has ended", holder)
	}
	if err := second.Save(State{Mode: trade.ModeLive}); !errors.Is(err, ErrReadOnly) || second.HeldBy() == nil {
		t.Errorf("Save = %v: the second terminal must go on watching", err)
	}
	third := open(t, dir, "acct")
	if third.HeldBy() != nil {
		t.Error("looking kept the lock")
	}
	if holder := second.LookAgain(); holder == nil {
		t.Error("the third terminal holds the account now")
	}
}

func TestHolderThatCannotBeRead(t *testing.T) {
	dir := t.TempDir()
	if err := open(t, dir, "acct").lock.Truncate(0); err != nil {
		t.Fatal(err)
	}
	if holder := open(t, dir, "acct").HeldBy(); holder == nil || holder.PID != 0 {
		t.Errorf("held by %+v, want a holder without a process", holder)
	}
}

func TestLockOfAnotherProcess(t *testing.T) {
	dir := t.TempDir()
	for _, killed := range []bool{false, true} {
		cmd, out, in := startChild(t, "hold", dir)
		if line, err := out.ReadString('\n'); err != nil || line != "ready\n" {
			t.Fatalf("the other terminal says %q, %v", line, err)
		}
		s := open(t, dir, "acct")
		if holder := s.HeldBy(); holder == nil || holder.PID != cmd.Process.Pid {
			t.Fatalf("held by %+v, want process %d", holder, cmd.Process.Pid)
		}
		if err := s.Save(numbered(1)); !errors.Is(err, ErrReadOnly) {
			t.Errorf("Save = %v, want ErrReadOnly", err)
		}
		if killed {
			_ = cmd.Process.Kill()
		} else {
			_ = in.Close()
		}
		_ = cmd.Wait()
		again := open(t, dir, "acct")
		if holder := again.HeldBy(); holder != nil {
			t.Errorf("killed %v: still held by %+v", killed, holder)
		}
		_ = again.Close()
	}
}

func TestDyingWhileSaving(t *testing.T) {
	for step, want := range map[string]int{"written": 1, "synced": 1, "renamed": 2} {
		t.Run(step, func(t *testing.T) {
			dir := t.TempDir()
			s := open(t, dir, "acct")
			if err := s.Save(numbered(1)); err != nil {
				t.Fatal(err)
			}
			_ = s.Close()

			cmd, out, _ := startChild(t, "die "+step, dir)
			said, _ := io.ReadAll(out)
			if err := cmd.Wait(); err == nil || len(said) > 0 {
				t.Fatalf("the other terminal did not die: %v, %q", err, said)
			}
			if got := hasTemporary(t, dir); got != (step != "renamed") {
				t.Fatalf("a temporary file is there: %v", got)
			}
			s = open(t, dir, "acct")
			if n := number(t, s); n != want {
				t.Errorf("state %d is on disk, want %d", n, want)
			}
			if hasTemporary(t, dir) {
				t.Errorf("the temporary file is still there: %v", files(t, dir))
			}
			if err := s.Save(numbered(3)); err != nil {
				t.Fatal(err)
			}
			if n := number(t, s); n != 3 {
				t.Errorf("state %d is on disk, want 3", n)
			}
		})
	}
}

// Killed at any moment, a state that Save reported as written is still there, and
// nothing is half written.
func TestKilledAtAnyMoment(t *testing.T) {
	dir := t.TempDir()
	for round := range 15 {
		cmd, out, _ := startChild(t, "save", dir)
		saved := 0
		for range 1 + round%3 {
			line, err := out.ReadString('\n')
			if err != nil {
				t.Fatalf("the other terminal stopped: %q, %v", line, err)
			}
			if saved, err = strconv.Atoi(strings.TrimSpace(line)); err != nil {
				t.Fatal(line)
			}
		}
		time.Sleep(time.Duration(round) * 700 * time.Microsecond)
		_ = cmd.Process.Kill()
		rest, _ := io.ReadAll(out)
		_ = cmd.Wait()
		if lines := strings.Fields(string(rest)); len(lines) > 0 {
			if n, err := strconv.Atoi(lines[len(lines)-1]); err == nil {
				saved = max(saved, n)
			}
		}
		s := open(t, dir, "acct")
		if n := number(t, s); n < saved || n > saved+1 {
			t.Fatalf("round %d: state %d is on disk, but %d was saved", round, n, saved)
		}
		if hasTemporary(t, dir) {
			t.Fatalf("round %d: files %v", round, files(t, dir))
		}
		_ = s.Close()
	}
}

func TestFailedSaveLeavesTheOldState(t *testing.T) {
	for _, step := range []string{"written", "synced"} {
		t.Run(step, func(t *testing.T) {
			dir := t.TempDir()
			s := open(t, dir, "acct")
			if err := s.Save(numbered(1)); err != nil {
				t.Fatal(err)
			}
			s.step = func(at string) error {
				if at == step {
					return syscall.ENOSPC
				}
				return nil
			}
			if err := s.Save(numbered(2)); !errors.Is(err, syscall.ENOSPC) {
				t.Errorf("err = %v, want no space", err)
			}
			if n := number(t, s); n != 1 {
				t.Errorf("state %d is on disk, want 1", n)
			}
			if hasTemporary(t, dir) {
				t.Errorf("files %v", files(t, dir))
			}
			s.step = func(string) error { return nil }
			if err := s.Save(numbered(3)); err != nil {
				t.Fatal(err)
			}
			if n := number(t, s); n != 3 {
				t.Errorf("state %d is on disk, want 3", n)
			}
		})
	}
}

// The system refuses to write past a limit, as it does on a full disk.
func TestFileThatCannotGrow(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no limit on the size of a file")
	}
	dir := t.TempDir()
	s := open(t, dir, "acct")
	if err := s.Save(numbered(1)); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	cmd, out, _ := startChild(t, "limit", dir)
	said, _ := io.ReadAll(out)
	if err := cmd.Wait(); err == nil || !strings.Contains(string(said), "too large") {
		t.Fatalf("the other terminal says %q, %v; want an error", said, err)
	}
	if hasTemporary(t, dir) {
		t.Errorf("files %v", files(t, dir))
	}
	if n := number(t, open(t, dir, "acct")); n != 1 {
		t.Errorf("state %d is on disk, want 1", n)
	}
}

// Windows refuses for a moment to open or replace a file that another program is
// using.
func TestInsist(t *testing.T) {
	inUse, gone := errors.New("in use"), errors.New("gone")
	busy := func(err error) bool { return errors.Is(err, inUse) }
	for _, test := range []struct {
		name    string
		answers []error // the last one stays
		want    error
		tries   int
	}{
		{"free", []error{nil}, nil, 1},
		{"in use for a moment", []error{inUse, inUse, inUse, nil}, nil, 4},
		{"another error", []error{gone}, gone, 1},
		{"in use, then another error", []error{inUse, gone}, gone, 2},
		{"in use for ever", []error{inUse}, inUse, 9},
	} {
		tries := 0
		start := time.Now()
		err := insist(busy, func() error {
			tries++
			return test.answers[min(tries, len(test.answers))-1]
		})
		if !errors.Is(err, test.want) || tries != test.tries {
			t.Errorf("%s: %v after %d tries, want %v after %d", test.name, err, tries, test.want, test.tries)
		}
		if took := time.Since(start); took > 5*time.Second {
			t.Errorf("%s: it took %v", test.name, took)
		}
	}
}

func TestSettings(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, "acct")
	if got := s.Settings(); !reflect.DeepEqual(got, Settings{}) {
		t.Errorf("before anything was saved: %+v", got)
	}
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if err := s.UpdateSettings(func(s *Settings) { s.Lots++ }); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if got := s.Settings().Lots; got != 20 {
		t.Errorf("%d changes are left of 20", got)
	}
	// A second terminal may trade nothing, but it remembers what it shows.
	if err := open(t, dir, "acct").UpdateSettings(func(s *Settings) { s.Interval = "5m" }); err != nil {
		t.Error(err)
	}
	if got := s.Settings(); got.Interval != "5m" || got.Lots != 20 {
		t.Errorf("settings %+v", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "acct-settings.json"), []byte(`{"lots":7,`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := s.Settings(); !reflect.DeepEqual(got, Settings{CapUnread: true}) {
		t.Errorf("damaged settings give %+v", got)
	}
	if err := s.UpdateSettings(func(s *Settings) { s.Lots++ }); err != nil || s.Settings().Lots != 1 {
		t.Errorf("settings %+v, %v", s.Settings(), err)
	}
}

// Two terminals on one account change the settings at the same moment.
func TestSettingsOfTwoTerminals(t *testing.T) {
	dir := t.TempDir()
	first, second := open(t, dir, "acct"), open(t, dir, "acct")
	done := make(chan error, 1)
	first.step = func(at string) error {
		if at == "written" {
			// A slow disk can keep the second one waiting for longer than it waits.
			waited := func(err error) bool { return errors.Is(err, errSettingsBusy) }
			go func() {
				done <- insist(waited, func() error { return second.UpdateSettings(func(s *Settings) { s.Interval = "5m" }) })
			}()
			time.Sleep(50 * time.Millisecond)
		}
		return nil
	}
	if err := first.UpdateSettings(func(s *Settings) { s.Lots = 3 }); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := first.Settings(); got.Lots != 3 || got.Interval != "5m" {
		t.Errorf("a change is lost: %+v", got)
	}
}

// A terminal that hangs while it writes the settings holds up another one only for a
// moment, since the same goroutine saves the orders.
func TestSettingsThatAnotherTerminalNeverReleases(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, "acct")
	lock, err := os.OpenFile(filepath.Join(dir, "acct-settings.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if locked, err := tryLock(lock); !locked || err != nil {
		t.Fatal(locked, err)
	}
	began := time.Now()
	if err := s.UpdateSettings(func(s *Settings) { s.Lots = 3 }); err == nil || time.Since(began) > time.Second {
		t.Errorf("after %v the error is %v", time.Since(began), err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateSettings(func(s *Settings) { s.Lots = 3 }); err != nil || s.Settings().Lots != 3 {
		t.Errorf("settings %+v, %v", s.Settings(), err)
	}
}

func TestKeyTiming(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, "acct")
	want := KeyTiming{Delay: 480 * time.Millisecond, Gap: 33 * time.Millisecond, MeasuredAt: time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)}
	names := []string{"xterm-256color", "../../evil", "a/b\\c:d*", strings.Repeat("long", 100), ""}
	for i, name := range names {
		if _, ok := s.KeyTiming(name); ok {
			t.Errorf("%q was never measured", name)
		}
		timing := want
		timing.Gap += time.Duration(i)
		if err := s.SaveKeyTiming(name, timing); err != nil {
			t.Fatal(err)
		}
	}
	other := open(t, dir, "other") // it is a fact about the terminal, not the account
	for i, name := range names {
		if got, ok := other.KeyTiming(name); !ok || got.Delay != want.Delay || got.Gap != want.Gap+time.Duration(i) || !got.MeasuredAt.Equal(want.MeasuredAt) {
			t.Errorf("%q: %+v, %v", name, got, ok)
		}
	}
	// No key takes that long to repeat, and more of it would not fit a clock.
	for _, timing := range []KeyTiming{{Delay: math.MaxInt64, Gap: want.Gap}, {Delay: want.Delay, Gap: math.MaxInt64 / 2}} {
		if err := s.SaveKeyTiming("damaged", timing); err != nil {
			t.Fatal(err)
		}
		if got, ok := s.KeyTiming("damaged"); ok {
			t.Errorf("%+v counts as a measurement", got)
		}
	}
	for _, name := range files(t, dir) {
		if !strings.HasPrefix(name, "key-timing-") {
			continue
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got, ok := s.KeyTiming(names[0]); ok {
		t.Errorf("a file without a measurement gives %+v", got)
	}
}

// The engine saves from one goroutine while others read.
func TestUseFromSeveralGoroutines(t *testing.T) {
	s := open(t, t.TempDir(), "acct")
	var wg sync.WaitGroup
	for n := range 4 {
		wg.Go(func() {
			for i := range 5 {
				if err := s.Save(numbered(10*n + i)); err != nil {
					t.Error(err)
				}
				if _, err := s.Load(trade.ModeLive); err != nil {
					t.Error(err)
				}
				s.Settings()
				s.HeldBy()
			}
		})
	}
	wg.Wait()
}

func TestAccountID(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef"
	id := AccountID("http://127.0.0.1:5000", key)
	if len(id) != 16 || strings.Trim(id, "0123456789abcdef") != "" {
		t.Errorf("id %q is not a short hash", id)
	}
	// The same server under another name must not look like another account: its
	// stops would be missing, and a second terminal could trade it.
	for _, host := range []string{"http://localhost:5000", "http://LOCALHOST:5000/", "http://[::1]:5000", "http://127.0.0.1:5000/api/v1"} {
		if got := AccountID(host, key); got != id {
			t.Errorf("%s gives another account", host)
		}
	}
	if AccountID("https://a.example.com", key) != AccountID("https://A.example.com:443/", key) {
		t.Error("the default port gives another account")
	}
	seen := map[string]string{id: "the first"}
	for _, other := range [][2]string{
		{"http://127.0.0.1:5001", key},
		{"http://192.168.1.5:5000", key},
		{"http://127.0.0.1:5000", key + "0"},
		{"http://127.0.0.1:50000", key[1:]},
	} {
		got := AccountID(other[0], other[1])
		if before, ok := seen[got]; ok {
			t.Errorf("%s has the same id as %s", other[0], before)
		}
		seen[got] = other[0]
	}
}

// A cap that cannot be read must not be taken for "market orders, as chosen", and it
// must not cost the other settings either.
func TestSettingsWithACap(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, "acct")
	if got := s.Settings(); got.EntryCap.IsSet() || got.CapUnread {
		t.Errorf("before anything was saved: %+v", got)
	}
	two, err := market.ParseOffset("2%")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateSettings(func(s *Settings) { s.Lots, s.EntryCap = 4, two }); err != nil {
		t.Fatal(err)
	}
	if got := s.Settings(); got.EntryCap.String() != "2%" || got.CapUnread || got.Lots != 4 {
		t.Errorf("settings %+v", got)
	}
	path := filepath.Join(dir, "acct-settings.json")
	for name, test := range map[string]struct {
		content string
		lots    int
		cap     string
		unread  bool
	}{
		"from an older program": {`{"lots":7}`, 7, "", false},
		"market orders":         {`{"lots":7,"entry_cap":""}`, 7, "", false},
		"a good cap":            {`{"lots":7,"entry_cap":"0.5%"}`, 7, "0.5%", false},
		"points":                {`{"lots":7,"entry_cap":"5"}`, 7, "", true},
		"too much":              {`{"lots":7,"entry_cap":"50%"}`, 7, "", true},
		"below zero":            {`{"lots":7,"entry_cap":"-2%"}`, 7, "", true},
		"nothing":               {`{"lots":7,"entry_cap":"0%"}`, 7, "", true},
		"not a cap":             {`{"lots":7,"entry_cap":"two"}`, 7, "", true},
		"another kind of value": {`{"lots":7,"entry_cap":{"percent":2}}`, 7, "", true},
		"a file cut off":        {`{"lots":7,"entry_cap":"2`, 0, "", true},
		"an empty file":         {``, 0, "", true},
	} {
		if err := os.WriteFile(path, []byte(test.content), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := s.Settings(); got.Lots != test.lots || got.EntryCap.String() != test.cap || got.CapUnread != test.unread {
			t.Errorf("%s: settings %+v", name, got)
		}
	}
}

// The program saves other settings at every start. The mark must outlast that, or nothing
// would say at the next start that the entries are market orders now. It ends when the
// trader chooses.
func TestAnUnreadCapStaysUnreadUntilTheTraderChooses(t *testing.T) {
	for name, content := range map[string]string{
		"a cap that is not valid": `{"lots":7,"entry_cap":"50%"}`,
		"a damaged file":          `{"lots":7,"entry_cap":"2`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "acct-settings.json"), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			s := open(t, dir, "acct")
			for lots := 1; lots <= 2; lots++ {
				if err := s.UpdateSettings(func(s *Settings) { s.Lots = lots }); err != nil {
					t.Fatal(err)
				}
				if got := s.Settings(); got.Lots != lots || got.EntryCap.IsSet() || !got.CapUnread {
					t.Errorf("after %d changes: %+v", lots, got)
				}
			}
			if err := s.UpdateSettings(func(s *Settings) { s.CapUnread = false }); err != nil {
				t.Fatal(err)
			}
			if got := s.Settings(); got.Lots != 2 || got.CapUnread {
				t.Errorf("after the trader has chosen: %+v", got)
			}
		})
	}
}

func TestLimitOfASavedOrder(t *testing.T) {
	s := open(t, t.TempDir(), "acct")
	limit := decimal.RequireFromString("114.60")
	if err := s.Save(State{Mode: trade.ModeLive, Orders: []Order{{ID: "1", Limit: limit}, {ID: "2"}}}); err != nil {
		t.Fatal(err)
	}
	state, err := s.Load(trade.ModeLive)
	if err != nil || len(state.Orders) != 2 || !state.Orders[0].Limit.Equal(limit) || !state.Orders[1].Limit.IsZero() {
		t.Errorf("read %+v, %v", state.Orders, err)
	}
}
