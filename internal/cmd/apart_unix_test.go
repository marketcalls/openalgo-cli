//go:build !windows

package cmd

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// A started browser must not be able to read the keys of this terminal.
func TestStartedProgramHasNoTerminal(t *testing.T) {
	const variable = "OPENALGO_TEST_SESSION"
	session, err := unix.Getsid(0)
	if err != nil {
		t.Fatal(err)
	}
	if path := os.Getenv(variable); path != "" { // this is the started program
		if err := os.WriteFile(path, []byte(strconv.Itoa(session)), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	path := filepath.Join(t.TempDir(), "session")
	t.Setenv(variable, path)
	if err := startProgram(30*time.Second, os.Args[0], "-test.run=^TestStartedProgramHasNoTerminal$"); err != nil {
		t.Fatal(err)
	}
	theirs, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(theirs) == strconv.Itoa(session) {
		t.Error("it runs in the session of this terminal")
	}
}
