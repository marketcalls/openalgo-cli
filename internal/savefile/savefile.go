// Package savefile keeps a small file that several running programs may share, such
// as two open windows of the terminal.
//
// A file is always replaced as a whole, so that no one ever reads half of it, and
// only the user can read it. It knows nothing about what is inside, and never
// throws away what it cannot use: see Keep.
package savefile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	lockSuffix = ".lock"
	tempSuffix = ".tmp"
)

// lockTime is how long Change waits for another program that is writing. A write
// takes a few milliseconds, so one that takes longer has stopped.
var lockTime = 2 * time.Second

// ErrBusy means that another program did not finish with the file.
var ErrBusy = errors.New("another window is writing it")

// Change reads a file, gives the content to edit, and puts what edit returns in its
// place. No other program can change the file in between, so nothing written by two
// windows at the same moment is lost.
//
// old is nil when there is no file. When edit returns nil or an error, the file
// stays as it is. If Change fails before the end, the old content stays.
func Change(path string, edit func(old []byte) ([]byte, error)) error {
	lock, err := lockFile(path + lockSuffix)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }() // which also releases it

	old, err := Read(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	data, err := edit(old)
	if err != nil || data == nil {
		return err
	}
	// Whoever holds the lock is the only one that writes, so these belong to a
	// program that died.
	leftovers, _ := filepath.Glob(path + ".*" + tempSuffix)
	for _, name := range leftovers {
		_ = os.Remove(name)
	}
	return replace(path, data)
}

// Read returns the content of a file that another window may be replacing.
func Read(path string) (data []byte, err error) {
	err = insist(busy, func() error {
		data, err = os.ReadFile(path)
		return err
	})
	return data, err
}

// insist does something again for a moment while the file is busy.
func insist(busy func(error) bool, do func() error) error {
	for wait := time.Millisecond; ; wait *= 2 {
		err := do()
		if err == nil || !busy(err) || wait > 200*time.Millisecond {
			return err
		}
		time.Sleep(wait)
	}
}

// lockFile returns the open lock file, locked. It is never removed: a program
// that waits for it would then lock a file that nobody else sees.
func lockFile(path string) (*os.File, error) {
	lock, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	for until := time.Now().Add(lockTime); ; time.Sleep(5 * time.Millisecond) {
		locked, err := tryLock(lock)
		if err == nil && locked {
			return lock, nil
		}
		if err == nil && time.Now().After(until) {
			err = ErrBusy
		}
		if err != nil {
			_ = lock.Close()
			return nil, err
		}
	}
}

// replace gives a file new content and returns when that is on disk.
func replace(path string, data []byte) (err error) {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*"+tempSuffix) // with permissions 0600
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(f.Name())
		}
	}()
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := insist(busy, func() error { return os.Rename(f.Name(), path) }); err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}

// Keep gives a damaged file a second name, under which it stays when Change
// replaces the first, and returns that name without the folder. That needs no
// space and no permission to read; where the file system cannot do it, Keep writes
// a copy. The name comes from the time of the file, so a file is kept once however
// often it is read.
func Keep(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	extension := filepath.Ext(path)
	kept := strings.TrimSuffix(path, extension) + ".damaged-" + info.ModTime().UTC().Format("20060102T150405.000000000") + extension
	if err := os.Link(path, kept); err != nil && !errors.Is(err, fs.ErrExist) {
		data, err := Read(path)
		if err == nil {
			err = replace(kept, data)
		}
		if err != nil {
			return "", err
		}
	}
	return filepath.Base(kept), nil
}

// SetAside keeps a file whose content could not be used, all of it or a part, and
// adds to the problem what became of the file. With all set the file is gone from
// its place afterwards. ok is false when it could not be kept: it must then not be
// written.
func SetAside(path, problem string, all bool) (text string, ok bool) {
	kept, err := Keep(path)
	if err != nil {
		return problem + " The file could not be kept (" + Reason(err) + "), so changes made here are not saved.", false
	}
	if all {
		_ = os.Remove(path)
	}
	return problem + " The old file is now " + kept + ".", true
}

// Stamp tells one content of a file from another without reading it.
type Stamp struct{ info fs.FileInfo }

// Look returns the Stamp of a file as it is now.
func Look(path string) Stamp {
	info, err := os.Stat(path)
	if err != nil {
		return Stamp{}
	}
	// Windows finds out which file it is only when somebody compares it. By then
	// another one can be there under the same name.
	_ = os.SameFile(info, info)
	return Stamp{info}
}

// Same reports whether nobody has written the file between two looks at it.
func (s Stamp) Same(other Stamp) bool {
	if s.info == nil || other.info == nil {
		return s.info == nil && other.info == nil
	}
	return os.SameFile(s.info, other.info) && s.info.ModTime().Equal(other.info.ModTime()) && s.info.Size() == other.info.Size()
}

// Reason is what went wrong with a file, without the folder it is in: that can hold
// the name of the user, and the text is shown on a screen that may be recorded.
func Reason(err error) string {
	var path *fs.PathError
	var link *os.LinkError
	switch {
	case errors.As(err, &path):
		err = path.Err
	case errors.As(err, &link):
		err = link.Err
	}
	return err.Error()
}
