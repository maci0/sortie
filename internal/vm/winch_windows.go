//go:build windows

package vm

import (
	"os"

	"golang.org/x/sys/windows"
)

// winchSignal returns a channel that never fires: Windows consoles do not
// deliver SIGWINCH.
func winchSignal() (c chan os.Signal, stop func()) {
	return make(chan os.Signal), func() {}
}

// rawOutput makes the console on out interpret escape sequences, which the classic console prints as text, and
// keeps the column on a line feed, as a terminal in raw mode does. restore undoes it.
func rawOutput(out *os.File) (restore func()) {
	h := windows.Handle(out.Fd())
	var old uint32
	if err := windows.GetConsoleMode(h, &old); err != nil {
		return func() {} // no console
	}
	const raw = windows.ENABLE_PROCESSED_OUTPUT | windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING | windows.DISABLE_NEWLINE_AUTO_RETURN
	if err := windows.SetConsoleMode(h, old|raw); err != nil {
		return func() {} // a console without escape sequences still shows the text
	}
	return func() { _ = windows.SetConsoleMode(h, old) }
}
