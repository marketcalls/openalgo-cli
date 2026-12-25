package vt

import (
	"io"
	"os"
	"testing"
)

// The output is not always a terminal. The text arrives all the same.
func TestWrite(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	if err := Write(w, "\x1b[?1007h"); err != nil {
		t.Error(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(r); err != nil || string(got) != "\x1b[?1007h" {
		t.Errorf("it wrote %q, %v", got, err)
	}
	if err := Write(w, "x"); err == nil {
		t.Error("nothing says that the terminal is gone")
	}
}
