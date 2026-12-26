//go:build unix

package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/libvirt"
	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/vm"
)

func shortSocketBase(t *testing.T) string {
	t.Helper()
	// macOS caps Unix socket sun_path at 104 bytes; t.TempDir embeds the long test name.
	base, err := os.MkdirTemp("", "lp-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	return base
}

func TestListenPrivateCanceledContextKeepsLiveSocket(t *testing.T) {
	dir := filepath.Join(shortSocketBase(t), "d")
	path := filepath.Join(dir, "s")
	l, err := listenPrivate(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := listenPrivate(canceled, path); !errors.Is(err, context.Canceled) {
		t.Fatalf("listenPrivate with canceled ctx = %v, want context.Canceled", err)
	}
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("canceled listenPrivate removed live socket: %v", err)
	}
	c, err := (&net.Dialer{}).DialContext(t.Context(), "unix", path)
	if err != nil {
		t.Fatalf("live socket unreachable after canceled listenPrivate: %v", err)
	}
	c.Close()
}

func TestLibvirtPausedGrokDoesNotSpin(t *testing.T) {
	var nowCalls atomic.Int64
	fixed := time.Unix(1700000000, 0)
	a := &App{
		Store: session.Store{Dir: t.TempDir()},
		Out:   io.Discard,
		Err:   io.Discard,
		Now: func() time.Time {
			nowCalls.Add(1)
			return fixed
		},
	}
	s := &session.Session{ID: "1207-150000", Backend: "grok", Agent: "agent-1"}
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	w := newLibvirtWatch(a)
	w.paused[s.ID] = true
	w.agents = map[string]backend.Status{"agent-1": backend.Running}
	w.agentsAt = fixed

	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Millisecond)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.run(ctx, []*session.Session{s})
	}()
	<-done

	if calls := nowCalls.Load(); calls > 50 {
		t.Fatalf("libvirtWatch.run spun with paused Grok session: %d clock reads in 120ms", calls)
	}
}

func TestLibvirtDisplayReleasesStaleLinkBeforeFallback(t *testing.T) {
	a, s, _ := streamCmdFixture(t)
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	v, err := vm.Dial(t.Context(), connOf(s))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(v.Close)

	w := newLibvirtWatch(a)
	stale := newLink(v)
	stale.heard = a.now().Add(-2 * libvirtFresh)
	w.links[s.ID] = stale
	w.seen[s.ID] = machine{state: libvirt.Running, hardware: libvirt.Hardware{VNC: vncServer(t, "\x01\x01")}}

	viewer, server := net.Pipe()
	served := make(chan struct{})
	go func() {
		defer close(served)
		w.graphics(t.Context(), sessionUUID(s.ID), server)
	}()
	got := make([]byte, 12)
	if _, err := io.ReadFull(viewer, got); err != nil {
		t.Fatal(err)
	}
	// While viewer is still open on the fallback SSH connection, stale must already have been released.
	w.mu.Lock()
	users := stale.users
	w.mu.Unlock()
	if users != 1 {
		t.Fatalf("stale link still borrowed during fallback viewer: users=%d, want 1", users)
	}
	viewer.Close()
	<-served
	w.giveBack(stale)
}

func TestOrphanedNomadRejectsNonPositivePID(t *testing.T) {
	const server = "/state/nomad agent -config=server.hcl -data-dir=/state/data -node=sortie-A -log-level=warn\n"
	for _, pid := range []string{"0", "-1", "-42"} {
		if got := orphanedNomad("  "+pid+"  1 "+server, "sortie-A"); got != 0 {
			t.Errorf("pid %s: orphanedNomad = %d, want 0", pid, got)
		}
	}
}

func TestOpenNomadJobLogClosesIdleConnOnBodyClose(t *testing.T) {
	const alloc = `[{"ID":"44444444-3333-2222-1111-000000000000","JobVersion":3,"CreateIndex":5,"TaskStates":{"renderer":{}}}]`
	closed := make(chan struct{}, 4)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/job/gpu-test":
			fmt.Fprint(w, `{"ID":"gpu-test","Version":3}`)
		case strings.HasSuffix(r.URL.Path, "/allocations"):
			fmt.Fprint(w, alloc)
		default:
			fmt.Fprint(w, "log-line\n")
		}
	}))
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateClosed {
			select {
			case closed <- struct{}{}:
			default:
			}
		}
	}
	srv.Start()
	defer srv.Close()

	base := &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		},
	}
	defer base.CloseIdleConnections()
	client := &http.Client{Transport: base, Timeout: 2 * time.Second}
	opts, err := new(App).parseNomadLogArgs([]string{"gpu-test"})
	if err != nil {
		t.Fatal(err)
	}
	body, err := openNomadJobLog(t.Context(), client, nomadHTTP, opts)
	if err != nil {
		t.Fatal(err)
	}
	// Drain any close events from earlier requests on base.
	base.CloseIdleConnections()
	for len(closed) > 0 {
		<-closed
	}
	data, err := io.ReadAll(body)
	if err != nil || string(data) != "log-line\n" {
		t.Fatalf("body = %q, %v", data, err)
	}
	if err := body.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("cloned transport kept idle connection open after log body closed")
	}
}

type lockCheckWriter struct {
	dir string
	err error
}

func (w *lockCheckWriter) Write(p []byte) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	unlock, err := lockInstallDir(ctx, w.dir)
	if err != nil {
		w.err = err
		return len(p), nil
	}
	unlock()
	return len(p), nil
}

func TestDrainNomadUnlocksBeforeWritingOut(t *testing.T) {
	const (
		name   = "sortie-XXXXXXXXXXXX"
		nodeID = "44444444-3333-2222-1111-000000000000"
	)
	store := session.Store{Dir: t.TempDir()}
	dir := filepath.Join(store.Dir, "nomad")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	copyTestWrite(t, filepath.Join(dir, "lease"), name, 0600)
	lease, err := os.Open(filepath.Join(dir, "lease"))
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	if err := syscall.Flock(int(lease.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	s := &session.Session{
		ID:      "1207-155553",
		Name:    "worker",
		Backend: "ssh",
		Profile: remote.ProfileNomad,
		NomadIP: "127.0.0.1",
	}
	if err := store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	old := localNomad
	t.Cleanup(func() { localNomad = old })
	localNomad = &http.Client{Transport: nomadTestTransport(func(r *http.Request) (string, error) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/agent/self":
			return fmt.Sprintf(`{"Config":{"NodeName":%q}}`, name), nil
		case "GET /v1/status/leader":
			return `"127.0.0.1:4647"`, nil
		case "GET /v1/nodes":
			return fmt.Sprintf(`[{"ID":%q,"Status":"ready"}]`, nodeID), nil
		case "GET /v1/node/" + nodeID:
			return fmt.Sprintf(`{"ID":%q,"Status":"ready","Meta":{"sortie_session_id":%q}}`, nodeID, s.ID), nil
		case "POST /v1/node/" + nodeID + "/drain":
			return "{}", nil
		}
		return "", fmt.Errorf("unexpected %s %s", r.Method, r.URL.Path)
	})}

	out := &lockCheckWriter{dir: dir}
	a := &App{Store: store, Out: out, Err: io.Discard}
	if err := a.drainNomad(t.Context(), s.ID); err != nil {
		t.Fatal(err)
	}
	if out.err != nil {
		t.Fatalf("drainNomad held Nomad directory lock while writing to Out: %v", out.err)
	}
}

func TestPruneSyncedState(t *testing.T) {
	s1 := &session.Session{ID: "1207-150001", Addr: "10.0.0.1:22", User: "u"}
	s2 := &session.Session{ID: "1207-150002", Addr: "10.0.0.2:22", User: "u"}
	s2Moved := &session.Session{ID: "1207-150002", Addr: "10.0.0.9:22", User: "u"}
	synced := map[string]watchSyncedState{
		s1.ID:         {conn: connOf(s1)},
		s2.ID:         {conn: connOf(s2)},
		"1207-150003": {conn: connOf(s1)},
	}
	pruneSyncedState(synced, []*session.Session{s1, s2Moved})
	if _, ok := synced[s1.ID]; !ok {
		t.Error("pruned active unchanged session")
	}
	if _, ok := synced[s2.ID]; ok {
		t.Error("kept session whose connection changed")
	}
	if _, ok := synced["1207-150003"]; ok {
		t.Error("kept removed session")
	}
}

func TestComposeInitRejectsEmptyFile(t *testing.T) {
	work := t.TempDir()
	t.Chdir(work)
	a := &App{Out: new(bytes.Buffer), Err: new(bytes.Buffer)}
	err := a.dispatch(t.Context(), []string{"compose", "init", "--non-interactive", "--file="})
	if !errors.As(err, new(usageError)) {
		t.Fatalf("empty --file error = %v, want usageError", err)
	}
	entries, err := os.ReadDir(work)
	if err != nil || len(entries) != 0 {
		t.Fatalf("empty --file left entries in workdir: %v, %v", entries, err)
	}
}

func TestManagerDirNilErrDoesNotPanic(t *testing.T) {
	bin := t.TempDir()
	tool := func(name, body string) string {
		t.Helper()
		p := filepath.Join(bin, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\nset -eu\n"+body), 0700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	t.Setenv("PATH", bin)
	tool("git", `for dst do :; done
echo '{"packageManager":"bun@1.4.5"}' > "$dst/package.json"`)
	bun := tool("bun", `case "$1" in
 --version) echo "1.4.5";;
 install) :;;
 *) exit 4;;
esac`)
	a := &App{Out: io.Discard, Err: nil}
	dir, err := a.managerDir(t.Context(), t.TempDir(), "v1", bun)
	if err != nil || dir == "" {
		t.Fatalf("managerDir with nil Err = %q, %v", dir, err)
	}
}

func TestListenPrivateAsRefusesSymlinkDirAndNamesService(t *testing.T) {
	base := shortSocketBase(t)
	realDir := filepath.Join(base, "r")
	if err := os.Mkdir(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(base, "l")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	if _, err := listenPrivateAs(t.Context(), filepath.Join(linkDir, "s"), "sortie mux"); err == nil {
		t.Fatal("listenPrivateAs accepted symlinked socket directory")
	}

	sock := filepath.Join(realDir, "s")
	l, err := listenPrivateAs(t.Context(), sock, "sortie mux")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if _, err := listenPrivateAs(t.Context(), sock, "sortie mux"); err == nil || !strings.Contains(err.Error(), "sortie mux is already running") {
		t.Fatalf("second listenPrivateAs = %v, want sortie mux is already running", err)
	}
}

func TestComposeAndBatchDoubleDashFlagValueDoesNotEndFlags(t *testing.T) {
	a := &App{Out: new(bytes.Buffer), Err: new(bytes.Buffer)}
	// --file -- has "--" as the value of --file, not an end-of-flags terminator.
	// Passing -f after logs should still be rejected by badFollowShort.
	err := a.compose(t.Context(), []string{"--file", "--", "logs", "-f"})
	if !errors.As(err, new(usageError)) || !strings.Contains(err.Error(), "snapshot") {
		t.Fatalf("compose --file -- logs -f = %v, want snapshot usageError", err)
	}
	// --label -- has "--" as the value of --label, not an end-of-flags terminator.
	// Passing --yes after exec should still be rejected as misplaced batch flag.
	err = a.batch(t.Context(), []string{"--label", "--", "exec", "--yes"})
	if !errors.As(err, new(usageError)) || !strings.Contains(err.Error(), "put batch options before exec") {
		t.Fatalf("batch --label -- exec --yes = %v, want misplaced batch option usageError", err)
	}
}
