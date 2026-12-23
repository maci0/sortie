package vm

import (
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

// The classic console prints escape sequences as text until a program asks for more.
func TestRawOutputInterpretsEscapes(t *testing.T) {
	out, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("no console: %v", err)
	}
	defer out.Close()
	mode := func() (m uint32) {
		if err := windows.GetConsoleMode(windows.Handle(out.Fd()), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	const plain = windows.ENABLE_PROCESSED_OUTPUT | windows.ENABLE_WRAP_AT_EOL_OUTPUT // a new console's mode
	old := mode()
	if err := windows.SetConsoleMode(windows.Handle(out.Fd()), plain); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.SetConsoleMode(windows.Handle(out.Fd()), old) }()
	restore := rawOutput(out)
	const want = plain | windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING | windows.DISABLE_NEWLINE_AUTO_RETURN
	if got := mode(); got != want {
		t.Errorf("mode = %#x, want %#x", got, want)
	}
	restore()
	if got := mode(); got != plain {
		t.Errorf("mode after restore = %#x, want %#x", got, plain)
	}
}
