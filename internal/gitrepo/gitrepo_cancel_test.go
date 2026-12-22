//go:build unix

package gitrepo

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestGitCtxCancelKillsGrandchildren(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	git := "#!/bin/sh\nsleep 30 &\necho $! > " + pidFile + "\nwait\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(git), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := GitCtx(ctx, "status"); done <- err }()
	var gpid int
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline) && gpid == 0; {
		if b, err := os.ReadFile(pidFile); err == nil {
			gpid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if gpid == 0 {
		cancel()
		t.Fatal("no grandchild")
	}
	t.Cleanup(func() {
		if b, err := os.ReadFile(pidFile); err == nil {
			if n, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				if p, perr := os.FindProcess(n); perr == nil {
					_ = p.Kill()
				}
			}
		}
	})
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("GitCtx did not return after cancel; grandchild %d alive=%v", gpid, alive(gpid))
	}
	// SIGKILL delivery and the reparented grandchild's reaping are not instant on a
	// loaded machine, so poll for its death instead of sleeping a fixed 200ms.
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if !alive(gpid) {
			return
		}
	}
	t.Fatalf("grandchild %d still alive 5s after cancel", gpid)
}

func alive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}
