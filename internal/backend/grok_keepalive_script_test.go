//go:build !windows

package backend

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Ctrl-C reaches scripts/grok-keepalive.sh and the sortie it runs. sortie handles it and exits 130, which
// the loop took for a failed poll: it went on with the next session.
func TestGrokKeepaliveScriptInterrupt(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not on PATH")
	}
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	stub := filepath.Join(dir, "sortie")
	writeStub(t, stub, "#!"+bash+"\ntrap 'exit 130' INT\necho \"$*\" >> \"$CALLS\"\nwhile :; do sleep 0.05; done\n")
	cmd := exec.Command(bash, filepath.Join("..", "..", "scripts", "grok-keepalive.sh"), "20261212-120000", "20261212-120001")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "CALLS=" + calls, "SORTIE_KEEPALIVE_BIN=" + stub}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
	read := func() string { b, _ := os.ReadFile(calls); return string(b) }
	limit := time.Now().Add(time.Minute)
	for read() == "" && time.Now().Before(limit) {
		time.Sleep(20 * time.Millisecond)
	}
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	for {
		select {
		case <-done:
			if code := cmd.ProcessState.ExitCode(); code != 130 || read() != "status 20261212-120000\n" {
				t.Errorf("exit %d after calls %q, want 130 after the first", code, read())
			}
			return
		case <-time.After(20 * time.Millisecond):
		}
		if strings.Contains(read(), "120001") || time.Now().After(limit) {
			t.Fatalf("the script goes on after Ctrl-C: calls %q", read())
		}
	}
}
