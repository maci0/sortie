//go:build unix

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/vm"
)

func TestMuxCLIStartStatusStop(t *testing.T) {
	dir, err := os.MkdirTemp("", "sortie-mux-cli-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "mux.sock")
	t.Setenv("SORTIE_MUX", sock)

	out := &bytes.Buffer{}
	a := &App{Out: out, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}

	// Help and usage errors.
	if err := a.dispatch(t.Context(), []string{"mux", "--help"}); err != nil || !strings.Contains(out.String(), "mux start|status|stop") {
		t.Fatalf("mux --help: %q, %v", out, err)
	}
	var usage usageError
	if err := a.dispatch(t.Context(), []string{"mux", "status", "--foreground"}); !errors.As(err, &usage) {
		t.Fatalf("mux status --foreground = %v, want usage error", err)
	}

	// Stopped status (JSON and text).
	out.Reset()
	a.json = true
	if err := a.dispatch(t.Context(), []string{"mux", "status"}); err != nil {
		t.Fatal(err)
	}
	var st muxOutput
	if err := json.Unmarshal(out.Bytes(), &st); err != nil || st.Running || st.Socket != sock {
		t.Fatalf("stopped status JSON = %s, %v", out, err)
	}

	// Start in foreground, check running status, stop cleanly.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	fgApp := &App{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: a.Store}
	go func() {
		done <- fgApp.mux(ctx, []string{"start", "--foreground", "--idle", "5s"})
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := vm.MuxStatus(t.Context(), sock); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("mux foreground did not become ready")
		}
		time.Sleep(15 * time.Millisecond)
	}
	out.Reset()
	a.json = false
	if err := a.dispatch(t.Context(), []string{"mux", "status"}); err != nil || !strings.Contains(out.String(), "mux running") {
		t.Fatalf("running status = %q, %v", out, err)
	}
	out.Reset()
	a.json = true
	if err := a.dispatch(t.Context(), []string{"mux", "stop"}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("mux foreground returned %v", err)
	}
}
