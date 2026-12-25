package cmd

import "golang.org/x/sys/windows"

// quietInput stops the console from showing what is typed and from waiting for Enter.
// Ctrl+C stays a signal.
func quietInput(fd int) error {
	console := windows.Handle(fd)
	var mode uint32
	if err := windows.GetConsoleMode(console, &mode); err != nil {
		return err //nolint:wrapcheck // nobody reads it
	}
	return windows.SetConsoleMode(console, mode&^(windows.ENABLE_ECHO_INPUT|windows.ENABLE_LINE_INPUT)) //nolint:wrapcheck // nobody reads it
}

// dropInput throws away what was typed and not read yet.
func dropInput(fd int) error { return windows.FlushConsoleInputBuffer(windows.Handle(fd)) }
