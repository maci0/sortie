//go:build unix

// Unix command execution that SIGKILLs the child's process group on cancel,
// reaping helper grandchildren (git/gh/grok) that inherit output pipes.
package execctx

import (
	"context"
	"os/exec"
	"syscall"
)

// Command runs name in its own process group, SIGKILLed on ctx cancel/deadline.
// Daemons creating a new session (e.g. tmux server) survive; waitBound still caps pipe wait.
func Command(ctx context.Context, name string, arg ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, name, arg...)
	c.WaitDelay = waitBound
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error {
		if c.Process == nil || c.Process.Pid <= 0 {
			return nil
		}
		// Negative pid: the child's whole group. Already-gone group is fine.
		if err := syscall.Kill(-c.Process.Pid, syscall.SIGKILL); err != nil {
			return c.Process.Kill()
		}
		return nil
	}
	return c
}
