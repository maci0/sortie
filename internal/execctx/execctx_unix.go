//go:build unix

// Unix command execution whose cancellation kills the whole process group.
//
// exec.CommandContext's default Cancel kills only the direct child. Helpers
// that git, gh and grok spawn (credential helpers, transport processes)
// inherit the captured-output pipes; on timeout or Ctrl-C they would outlive
// the child and block the cancelled call until they exit. Signalling the
// child's own process group on cancel reaps the tree together.
package execctx

import (
	"context"
	"os/exec"
	"syscall"
)

// Command is exec.CommandContext with process-group cancellation: the child
// starts in a new process group, which ctx cancellation or deadline SIGKILLs.
// A grandchild that starts its own session (a daemon such as a tmux server)
// leaves the group and survives, so do not use this for commands that
// daemonize; waitBound still bounds Run's wait on the pipes it inherited.
func Command(ctx context.Context, name string, arg ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, name, arg...)
	c.WaitDelay = waitBound
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error {
		if c.Process == nil {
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
