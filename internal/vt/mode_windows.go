package vt

import (
	"os"

	"golang.org/x/sys/windows"
)

// carryOut makes a console carry out control sequences. back sets it as it was.
func carryOut(terminal *os.File) (back func()) {
	console := windows.Handle(terminal.Fd())
	var was uint32
	if err := windows.GetConsoleMode(console, &was); err != nil {
		return func() {} // not a console
	}
	if err := windows.SetConsoleMode(console, was|windows.ENABLE_PROCESSED_OUTPUT|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING); err != nil {
		return func() {} // too old for it
	}
	return func() { _ = windows.SetConsoleMode(console, was) }
}
