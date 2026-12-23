//go:build !windows

package vm

import (
	"os"
	"os/signal"
	"syscall"
)

// winchSignal delivers SIGWINCH. Windows has no equivalent; resize is not
// forwarded there.
func winchSignal() (c chan os.Signal, stop func()) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGWINCH)
	return ch, func() { signal.Stop(ch) }
}

// rawOutput does nothing: term.MakeRaw sets a terminal's output too.
func rawOutput(*os.File) (restore func()) { return func() {} }
