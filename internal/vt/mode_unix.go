//go:build !windows

package vt

import "os"

// carryOut does nothing: only a Windows console has to be asked.
func carryOut(*os.File) (back func()) { return func() {} }
