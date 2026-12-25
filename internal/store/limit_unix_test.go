//go:build !windows

package store

import (
	"os/signal"
	"syscall"
)

// limitFileSize makes the system refuse to write more than a few bytes to any
// file of this process.
func limitFileSize() error {
	signal.Ignore(syscall.SIGXFSZ)
	return syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: 1000, Max: 1000})
}
