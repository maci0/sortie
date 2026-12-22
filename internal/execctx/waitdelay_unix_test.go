//go:build unix

package execctx

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestCommandRunBoundedByPipeHoldingDescendant pins the WaitDelay bound:
// a descendant that leaves the process group (setsid) survives the group
// kill and holds the inherited output pipes open, yet Run must return
// shortly after the delay instead of blocking until that descendant exits.
func TestCommandRunBoundedByPipeHoldingDescendant(t *testing.T) {
	if _, err := exec.LookPath("setsid"); err != nil {
		t.Skip("no setsid (stock macOS) to start a descendant outside the process group")
	}
	old := waitBound
	waitBound = 300 * time.Millisecond
	t.Cleanup(func() { waitBound = old })

	pidFile := filepath.Join(t.TempDir(), "holder.pid")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	c := Command(ctx, "sh", "-c", "setsid sh -c 'echo $$ > "+pidFile+"; sleep 30' & exit 0")
	var out bytes.Buffer
	c.Stdout = &out
	start := time.Now()
	err := c.Run()
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("Run blocked %v on pipes held by an escaped descendant (err=%v)", elapsed, err)
	}
	if err == nil {
		t.Errorf("Run err = nil, want ErrWaitDelay/context error for pipe-held exit")
	}
	if b, rerr := os.ReadFile(pidFile); rerr == nil {
		if pid, perr := strconv.Atoi(strings.TrimSpace(string(b))); perr == nil && pid > 1 {
			t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
		}
	}
}
