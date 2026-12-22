//go:build windows

// Windows has no process groups to signal, so Command is plain
// exec.CommandContext.
package execctx

import (
	"context"
	"os/exec"
)

// Command is exec.CommandContext: cancelling ctx terminates the child.
func Command(ctx context.Context, name string, arg ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, name, arg...)
	c.WaitDelay = waitBound
	return c
}
