//go:build !windows

package cmd

import (
	"os/exec"
	"syscall"
)

// apart lets a program run without this terminal. Without a desktop it can be a
// browser made of text, which would take keys away from the screen that started it.
// And a browser stays open when the window of this program closes.
func apart(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
