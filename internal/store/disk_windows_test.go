package store

import (
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// Another program, such as a virus scanner, has the saved stops for a moment. They
// are not damaged, and the next save must not fail.
func TestAFileInUse(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, "acct")
	if err := s.Save(numbered(1)); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "acct-live.json")
	hold := func() {
		t.Helper()
		name, err := windows.UTF16PtrFromString(path)
		if err != nil {
			t.Fatal(err)
		}
		const shared = 0 // with nobody
		var file windows.Handle
		// A real virus scanner may have it at this moment. A file that this program
		// forgot to close stays open, and fails the test.
		err = insist(busy, func() error {
			file, err = windows.CreateFile(name, windows.GENERIC_READ, shared, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		time.AfterFunc(20*time.Millisecond, func() { _ = windows.CloseHandle(file) })
	}
	hold()
	if n := number(t, s); n != 1 {
		t.Errorf("state %d is on disk, want 1", n)
	}
	hold()
	if err := s.Save(numbered(2)); err != nil {
		t.Errorf("Save = %v", err)
	}
	if n := number(t, s); n != 2 {
		t.Errorf("state %d is on disk, want 2", n)
	}
}
