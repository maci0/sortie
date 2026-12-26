package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultAgentPathsFallback(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	t.Setenv("HOMEDRIVE", "")
	t.Setenv("HOMEPATH", "")
	sock, stateDir := defaultAgentPaths()
	wantDir := filepath.Join(os.TempDir(), fmt.Sprintf("sortie-agent-%d", os.Getuid()))
	if stateDir != wantDir {
		t.Fatalf("stateDir = %q, want %q", stateDir, wantDir)
	}
	if sock != filepath.Join(wantDir, "daemon.sock") {
		t.Fatalf("sock = %q, want %q", sock, filepath.Join(wantDir, "daemon.sock"))
	}
	if strings.Contains(stateDir, filepath.Join(os.TempDir(), ".sortie")) {
		t.Fatalf("fallback stateDir %q uses shared temp path", stateDir)
	}
}
