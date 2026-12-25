package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAgentRPCsAndMultiplexing(t *testing.T) {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	srv := NewServer("test-1.0")
	srvDone := make(chan struct{})
	go func() {
		defer close(srvDone)
		_ = srv.Serve(ctx, c2sR, s2cW)
	}()

	client := NewClient(c2sW, s2cR, func() {
		_ = c2sR.Close()
		_ = s2cW.Close()
		_ = s2cR.Close()
	})
	defer func() {
		client.Close()
		cancel()
		<-srvDone
	}()

	// Ping
	var ping PingResult
	if err := client.Call(ctx, "ping", nil, &ping); err != nil {
		t.Fatal(err)
	}
	if ping.Version != "test-1.0" || ping.OS != runtime.GOOS {
		t.Fatalf("ping = %+v", ping)
	}

	// Concurrent inventory + run_state calls.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "exit-code"), []byte("7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			var inv InventoryResult
			if err := client.Call(ctx, "inventory", nil, &inv); err != nil || inv.LogicalCPUs == 0 {
				t.Errorf("inventory = %+v, %v", inv, err)
			}
			var rs RunStateResult
			if err := client.Call(ctx, "run_state", RunStateParams{Dir: dir, Target: "=none:"}, &rs); err != nil || rs.State != "exited 7" {
				t.Errorf("run_state = %+v, %v", rs, err)
			}
		})
	}
	wg.Wait()

	// Unknown method returns RPCError without breaking subsequent calls.
	var rpcErr *RPCError
	if err := client.Call(ctx, "no_such_method", nil, nil); !errors.As(err, &rpcErr) || rpcErr.Code != "method_not_found" {
		t.Fatalf("unknown method = %v", err)
	}

	// Sync inspect with regular file, dir, and symlink refusal.
	// Resolved first: sync_inspect refuses symlinked parents, and macOS temp dirs are below /var.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	content := []byte("hello agent")
	if err := os.WriteFile(filepath.Join(sub, "f"), content, 0o700); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	var si SyncInspectResult
	if err := client.Call(ctx, "sync_inspect", SyncInspectParams{
		Root:  root,
		Dirs:  []string{".", "sub", "missing"},
		Files: []string{"sub/f", "missing-file"},
	}, &si); err != nil {
		t.Fatal(err)
	}
	if len(si.ExistingDirs) != 2 || si.Files[0].Sum != hex.EncodeToString(sum[:]) || (runtime.GOOS != "windows" && !si.Files[0].Exec) {
		t.Fatalf("sync_inspect = %+v", si)
	}
	if runtime.GOOS != "windows" {
		link := filepath.Join(root, "link")
		if err := os.Symlink(sub, link); err != nil {
			t.Fatal(err)
		}
		err := client.Call(ctx, "sync_inspect", SyncInspectParams{Root: root, Dirs: []string{"link"}}, &si)
		if err == nil || !strings.Contains(err.Error(), "is a symbolic link") {
			t.Fatalf("symlink sync_inspect = %v", err)
		}
	}

	// Linux-only stats & machine.
	if runtime.GOOS == "linux" {
		var st StatsResult
		if err := client.Call(ctx, "stats", nil, &st); err != nil || st.MemoryTotalKiB == 0 || st.DiskTotalKiB == 0 {
			t.Fatalf("stats = %+v, %v", st, err)
		}
		var m MachineResult
		if err := client.Call(ctx, "machine", nil, &m); err != nil || m.CPUs == 0 || m.MemoryTotalKiB == 0 {
			t.Fatalf("machine = %+v, %v", m, err)
		}
		// Mid-call cancel leaves connection healthy.
		cctx, ccancel := context.WithTimeout(ctx, 10*time.Millisecond)
		defer ccancel()
		_ = client.Call(cctx, "stats", nil, &st)
		if err := client.Call(ctx, "ping", nil, &ping); err != nil {
			t.Fatalf("ping after cancel failed: %v", err)
		}
	}
}
