//go:build !windows

package store

import (
	"syscall"
	"testing"
)

// A program that is just being started, such as the browser, has a copy of every open
// file for a moment. It must not keep the account from the screen that comes next.
func TestACopyOfTheLockHoldsNothing(t *testing.T) {
	dir := t.TempDir()
	first := open(t, dir, "acct")
	copied, err := syscall.Dup(int(first.lock.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = syscall.Close(copied) }()
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if holder := open(t, dir, "acct").HeldBy(); holder != nil {
		t.Errorf("held by %+v, and the first terminal has ended", holder)
	}
}
