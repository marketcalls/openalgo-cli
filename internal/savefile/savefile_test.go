package savefile

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The tests start this program again as another window that uses the same file.
const childVar = "OPENALGO_SAVEFILE_TEST_CHILD"

func TestMain(m *testing.M) {
	switch path := os.Getenv(childVar + "_PATH"); os.Getenv(childVar) {
	case "count":
		lockTime = time.Minute // the disk can be slow, and this is about what gets lost
		for range perWindow {
			if err := Change(path, addOne); err != nil {
				fmt.Println("error:", err)
				os.Exit(1)
			}
		}
		os.Exit(0)
	case "hold":
		_ = Change(path, func([]byte) ([]byte, error) {
			fmt.Println("holding")
			time.Sleep(time.Minute) // until it is killed
			return nil, nil
		})
		os.Exit(0)
	}
	os.Exit(m.Run())
}

const perWindow = 15

func addOne(old []byte) ([]byte, error) {
	n := 0
	if old != nil {
		var err error
		if n, err = strconv.Atoi(string(old)); err != nil {
			return nil, err
		}
	}
	return []byte(strconv.Itoa(n + 1)), nil
}

func child(t *testing.T, job, path string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), childVar+"="+job, childVar+"_PATH="+path)
	cmd.Stderr = os.Stderr
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	return cmd
}

func content(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func put(t *testing.T, path, text string) {
	t.Helper()
	if err := Change(path, func([]byte) ([]byte, error) { return []byte(text), nil }); err != nil {
		t.Fatal(err)
	}
}

func TestChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.json")
	var seen []string
	edit := func(give []byte, fail error) func([]byte) ([]byte, error) {
		return func(old []byte) ([]byte, error) {
			seen = append(seen, fmt.Sprintf("%q %t", old, old == nil))
			return give, fail
		}
	}
	refused := errors.New("no")
	for _, step := range []struct {
		give []byte
		fail error
		want string
	}{
		{nil, nil, ""}, {[]byte("one"), nil, "one"}, {nil, nil, "one"}, {[]byte("bad"), refused, "one"}, {[]byte("two"), nil, "two"},
	} {
		if err := Change(path, edit(step.give, step.fail)); !errors.Is(err, step.fail) {
			t.Fatalf("Change = %v, want %v", err, step.fail)
		}
		if step.want == "" {
			if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("nothing was to be written, and there is a file: %v", err)
			}
			continue
		}
		if got := content(t, path); got != step.want {
			t.Errorf("the file has %q, want %q", got, step.want)
		}
	}
	if want := `["\"\" true" "\"\" true" "\"one\" false" "\"one\" false" "\"one\" false"]`; fmt.Sprintf("%q", seen) != want {
		t.Errorf("edit was given %q", seen)
	}
}

func TestOnlyTheUserCanRead(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no such permissions")
	}
	path := filepath.Join(t.TempDir(), "a.json")
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	put(t, path, "new")
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if info, err := e.Info(); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s has the permissions %v, %v", e.Name(), info.Mode().Perm(), err)
		}
	}
}

// What a program left behind when it died in the middle of a write goes away with
// the next one, and what others keep in the folder stays.
func TestLeftoversAreRemoved(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.json")
	for _, name := range []string{"a.json.123.tmp", "b.json.123.tmp"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("half"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put(t, path, "new")
	if _, err := os.Stat(filepath.Join(dir, "a.json.123.tmp")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the leftover is still there: %v", err)
	}
	if got := content(t, filepath.Join(dir, "b.json.123.tmp")); got != "half" {
		t.Errorf("a file of somebody else has %q", got)
	}
}

func TestFailedWriteKeepsTheOldFile(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs folders that cannot be written")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "a.json")
	put(t, path, "old")
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(dir, 0o700) }()
	err := Change(path, func([]byte) ([]byte, error) { return []byte("new"), nil })
	if err == nil {
		t.Fatal("a folder that cannot be written took a file")
	}
	if got := content(t, path); got != "old" {
		t.Errorf("the file has %q", got)
	}
	if reason := Reason(err); reason != "permission denied" {
		t.Errorf("Reason = %q", reason)
	}
}

func TestSeveralProgramsLoseNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "n.json")
	windows := []*exec.Cmd{child(t, "count", path), child(t, "count", path), child(t, "count", path)}
	for _, cmd := range windows {
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
	}
	for _, cmd := range windows {
		if err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	if got := content(t, path); got != strconv.Itoa(perWindow*len(windows)) {
		t.Errorf("after %d changes in each of %d programs the file has %s", perWindow, len(windows), got)
	}
}

// A window that was stopped while it wrote must not hang the others for ever.
func TestAStoppedProgramIsNotWaitedForForever(t *testing.T) {
	saved := lockTime
	lockTime = 50 * time.Millisecond
	defer func() { lockTime = saved }()

	path := filepath.Join(t.TempDir(), "a.json")
	put(t, path, "old")
	cmd := child(t, "hold", path)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || line != "holding\n" {
		t.Fatalf("the other program said %q, %v", line, err)
	}
	if err := Change(path, addOne); !errors.Is(err, ErrBusy) {
		t.Errorf("Change = %v", err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	put(t, path, "new") // a program that died holds nothing
}

func TestKeep(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.json")
	if _, err := Keep(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("keeping a file that is not there: %v", err)
	}
	if err := os.WriteFile(path, []byte("{damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	when := time.Date(2026, 12, 24, 9, 30, 0, 0, time.UTC)
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatal(err)
	}
	for range 2 { // it is kept once, however often it is read
		name, err := Keep(path)
		if err != nil || !strings.HasPrefix(name, "a.damaged-20261224T093000") || filepath.Ext(name) != ".json" {
			t.Fatalf("Keep = %q, %v", name, err)
		}
		put(t, filepath.Join(dir, "other.json"), "x")
		if got := content(t, filepath.Join(dir, name)); got != "{damaged" {
			t.Errorf("the copy has %q", got)
		}
	}
	name, _ := Keep(path)
	put(t, path, "good")
	if got := content(t, filepath.Join(dir, name)); got != "{damaged" {
		t.Errorf("after the next write the copy has %q", got)
	}
}

func TestSetAside(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret-name", "a.json")
	if text, ok := SetAside(path, "It is bad.", true); ok || !strings.HasPrefix(text, "It is bad. ") || strings.Contains(text, "secret") {
		t.Errorf("a file that is not there: %q, %t", text, ok)
	}
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	put(t, path, "x")
	for _, all := range []bool{false, true} {
		text, ok := SetAside(path, "It is bad.", all)
		if !ok || !strings.HasPrefix(text, "It is bad. The old file is now a.damaged-") {
			t.Errorf("SetAside = %q, %t", text, ok)
		}
		if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) != all {
			t.Errorf("with all %t the file: %v", all, err)
		}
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

func TestSame(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.json")
	none := Look(path)
	// The clock of a file system can stand still for some milliseconds, so both have
	// the same time. They have the same size as well.
	when := time.Date(2026, 12, 24, 9, 30, 0, 0, time.UTC)
	write := func(text string) Stamp {
		t.Helper()
		put(t, path, text)
		if err := os.Chtimes(path, when, when); err != nil {
			t.Fatal(err)
		}
		return Look(path)
	}
	one, two := write("one"), write("two")
	for _, test := range []struct {
		name string
		a, b Stamp
		want bool
	}{
		{"nothing twice", none, Look(filepath.Join(t.TempDir(), "b.json")), true},
		{"a new file", none, one, false},
		{"written again", one, two, false},
		{"looked at twice", two, Look(path), true},
	} {
		if got := test.a.Same(test.b); got != test.want {
			t.Errorf("%s: %t", test.name, got)
		}
	}
}

// The text is shown on a screen that may be recorded, and a folder can hold the
// name of the user.
func TestReasonNamesNoFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "secret-name")
	_, missing := os.ReadFile(filepath.Join(dir, "a.json"))
	for _, err := range []error{
		missing,
		fmt.Errorf("saving: %w", missing),
		os.Rename(filepath.Join(dir, "a"), filepath.Join(dir, "b")),
	} {
		if reason := Reason(err); strings.Contains(reason, "secret") || reason == "" {
			t.Errorf("%v gives %q", err, reason)
		}
	}
	if got := Reason(errors.New("not a list")); got != "not a list" {
		t.Errorf("another error gives %q", got)
	}
}
