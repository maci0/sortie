//go:build unix

package execctx

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestCommandCancelKillsGrandchildren checks process-group teardown: a
// cancelled command's children die with it instead of outliving the call
// and holding its output pipes.
func TestCommandCancelKillsGrandchildren(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	ctx, cancel := context.WithCancel(context.Background())
	c := Command(ctx, "sh", "-c", "sleep 300 & echo $! > "+pidFile+"; wait")
	runDone := make(chan error, 1)
	go func() { runDone <- c.Run() }()
	// Wait until the grandchild exists, then cancel.
	var gpid int
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) && gpid == 0 {
		if b, err := os.ReadFile(pidFile); err == nil {
			if n, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && n > 0 {
				gpid = n
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if gpid == 0 {
		cancel()
		<-runDone
		t.Fatal("grandchild pid never appeared")
	}
	t.Cleanup(func() { _ = syscall.Kill(gpid, syscall.SIGKILL) })
	cancel()
	select {
	case <-runDone:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel (grandchild still holds the pipes?)")
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(gpid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("grandchild %d still alive after cancel", gpid)
}
