package vt

import (
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

// A console that prints a sequence moves its cursor. One that carries it out does not.
func TestAConsoleCarriesTheSequencesOut(t *testing.T) {
	console, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
	if err != nil {
		t.Skip("there is no console here: ", err)
	}
	defer func() { _ = console.Close() }()
	handle := windows.Handle(console.Fd())
	var before uint32
	if err := windows.GetConsoleMode(handle, &before); err != nil {
		t.Skip("there is no console here: ", err)
	}
	defer func() { _ = windows.SetConsoleMode(handle, before) }()

	const plain = windows.ENABLE_PROCESSED_OUTPUT | windows.ENABLE_WRAP_AT_EOL_OUTPUT // as a shell leaves it
	if err := windows.SetConsoleMode(handle, plain); err != nil {
		t.Fatal(err)
	}
	cursor := func() windows.Coord {
		t.Helper()
		var info windows.ConsoleScreenBufferInfo
		if err := windows.GetConsoleScreenBufferInfo(handle, &info); err != nil {
			t.Fatal(err)
		}
		return info.CursorPosition
	}
	from := cursor()
	if err := Write(console, "\x1b[?1007h"); err != nil {
		t.Fatal(err)
	}
	if to := cursor(); to != from {
		t.Errorf("the sequence was printed: the cursor went from %v to %v", from, to)
	}
	var after uint32
	if err := windows.GetConsoleMode(handle, &after); err != nil || after != plain {
		t.Errorf("the console has the mode %#x, %v, want %#x as before", after, err, uint32(plain))
	}
}
