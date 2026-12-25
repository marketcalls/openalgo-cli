package savefile

import (
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// Another program, such as a virus scanner, has the file for a moment.
func TestAFileInUse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.json")
	put(t, path, "old")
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
	if got, err := Read(path); err != nil || string(got) != "old" {
		t.Errorf("Read = %q, %v", got, err)
	}
	hold()
	if err := replace(path, []byte("new")); err != nil {
		t.Errorf("replace = %v", err)
	}
	if got := content(t, path); got != "new" {
		t.Errorf("the file has %q", got)
	}
}
