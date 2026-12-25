package store

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// lockHigh is where the locked byte is, in steps of 4 GB. Windows does not let others
// read a locked part of a file, so it lies far behind the content, which says who holds
// the lock.
const lockHigh = 1

// tryLock takes the lock of an open file without waiting. locked is false when
// another terminal has it. The system releases it when the file is closed or the
// process ends.
//
// The lock is on one byte: see lockHigh.
func tryLock(f *os.File) (locked bool, err error) {
	const flags = windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY
	err = windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, &windows.Overlapped{OffsetHigh: lockHigh})
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return false, nil
	}
	return err == nil, err
}

// unlock gives back what tryLock has taken.
func unlock(f *os.File) error {
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &windows.Overlapped{OffsetHigh: lockHigh})
}

// busy reports whether another program is in the way. Windows does not let a file be
// replaced while it is open somewhere, such as in a virus scanner or a second
// terminal, nor be opened while it is replaced.
func busy(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}

// syncDir does nothing: Windows cannot sync a folder, and its file system keeps
// a journal of renames.
func syncDir(string) error { return nil }
