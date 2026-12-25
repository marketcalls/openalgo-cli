// Package vt writes control sequences to a terminal after a full screen has closed.
package vt

import (
	"io"
	"os"
)

// Write writes control sequences to a terminal and returns when it has taken them. A
// Windows console carries them out only while a program asks for that, and prints them
// as text otherwise. The terminal library asks for it only while its screen is open.
func Write(terminal *os.File, sequences string) error {
	defer carryOut(terminal)()
	_, err := io.WriteString(terminal, sequences)
	return err
}
