//go:build !windows

package cmd

import "golang.org/x/sys/unix"

// quietInput stops the terminal from showing what is typed and from waiting for Enter.
// Ctrl+C stays a signal. The keys that would stop the program or end it on the spot do
// nothing: it would leave the terminal like this.
func quietInput(fd int) error {
	settings, err := unix.IoctlGetTermios(fd, getSettings)
	if err != nil {
		return err //nolint:wrapcheck // nobody reads it
	}
	settings.Lflag &^= unix.ECHO | unix.ICANON
	settings.Cc[unix.VQUIT], settings.Cc[unix.VSUSP] = noKey, noKey
	return unix.IoctlSetTermios(fd, setSettings, settings) //nolint:wrapcheck // nobody reads it
}
