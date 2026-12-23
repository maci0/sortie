package cli

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestNomadStopsWithKilledSupervisor(t *testing.T) {
	const helper = "SORTIE_TEST_SUPERVISE"
	if os.Getenv(helper) != "" {
		os.Exit(superviseNomad(t.Context(), []string{"sortie-XXXXXXXXXXXX", "10m"}))
	}
	dir := t.TempDir()
	started := filepath.Join(dir, "started")
	copyTestWrite(t, nomadPath(dir), "#!/bin/sh\ntouch started\nexec sleep 60\n", 0700)
	path := filepath.Join(dir, "lease")
	copyTestWrite(t, path, "", 0600)
	lease, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	if err := syscall.Flock(int(lease.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^"+t.Name()+"$")
	cmd.Dir, cmd.Env = dir, append(os.Environ(), helper+"=1")
	cmd.ExtraFiles = []*os.File{lease}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	defer cmd.Process.Kill()
	waitCopySignal(t, started, done)
	lease.Close()
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-done
	// The server inherits the lease, so the lock tells whether it still runs.
	again, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		err := syscall.Flock(int(again.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(deadline) {
			t.Fatalf("Nomad still holds the lease after its supervisor was killed: %v", err)
		}
	}
}
