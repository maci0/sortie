package cli

import (
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/libvirt"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/vm"
)

func TestParseMachine(t *testing.T) {
	const good = "x86_64\n4\n100\n12345\n8000 6000\n10 20\n170D\n"
	m, err := parseMachine(good, time.Unix(1, 0))
	if err != nil || m.arch != "x86_64" || m.cpus != 4 || m.memory != 8000 || m.vnc != 5901 || m.state != libvirt.Running ||
		m.sample.UsedKiB != 2000 || m.sample.CPUTime != 123450*time.Millisecond || m.sample.RxBytes != 10 || m.sample.TxBytes != 20 {
		t.Fatalf("%+v, %v", m, err)
	}
	for _, bad := range []string{
		"", "x86_64 4 100", strings.Replace(good, "x86_64", "<x>", 1), strings.Replace(good, "\n4\n", "\n0\n", 1),
		strings.Replace(good, "\n100\n", "\n0\n", 1), strings.Replace(good, "6000", "9000", 1),
		strings.Replace(good, "170D", "0016", 1), strings.Replace(good, "12345", "9223372036854775807", 1), good + "1",
	} {
		if m, err := parseMachine(bad, time.Unix(1, 0)); err == nil || m.memory != 0 {
			t.Errorf("%q: %+v, %v", bad, m, err)
		}
	}
}

func TestDomainState(t *testing.T) {
	for st, want := range map[backend.Status]libvirt.State{
		backend.Running: libvirt.Running, backend.Stopped: libvirt.Shutoff, backend.Finished: libvirt.Shutoff,
		backend.Failed: libvirt.Crashed, backend.Refused: libvirt.Crashed, backend.Unknown: libvirt.Paused,
	} {
		if got := domainState(st); got != want {
			t.Errorf("%s: %d, want %d", st, got, want)
		}
	}
}

func TestLibvirtDomainNamesAreUnique(t *testing.T) {
	w := &libvirtWatch{seen: map[string]machine{"gone": {}}}
	got := w.domains([]*session.Session{{ID: "1207-150000", Name: "a"}, {ID: "1207-150001", Name: "a"}, {ID: "1207-150002"}})
	if got[0].Name != "a" || got[1].Name != "1207-150001" || got[2].Name != "1207-150002" || got[0].UUID == got[1].UUID {
		t.Fatalf("%+v", got)
	}
	if got[0].State != libvirt.Paused || len(w.seen) != 0 {
		t.Fatalf("state %d, %d readings of removed sessions", got[0].State, len(w.seen))
	}
}

func TestListenPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no Unix permissions")
	}
	dir := filepath.Join(t.TempDir(), "d")
	path := filepath.Join(dir, "s")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	l, err := listenPrivate(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]os.FileMode{dir: 0o700, path: 0o600} {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: %v, %v", p, fi.Mode(), err)
		}
	}
	if _, err := listenPrivate(t.Context(), path); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("second listener: %v", err)
	}
	l.(*net.UnixListener).SetUnlinkOnClose(false) // as after a crash
	l.Close()
	l, err = listenPrivate(t.Context(), path)
	if err != nil {
		t.Fatalf("stale socket: %v", err)
	}
	l.Close()
	if err := os.WriteFile(path, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := listenPrivate(t.Context(), path); err == nil {
		t.Fatal("replaced a file that is no socket")
	}
}

// The reader, console and display against one SSH server.
func TestLibvirtMachine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sortie libvirt requires Linux or macOS")
	}
	a, s, _ := streamCmdFixture(t)
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	w := &libvirtWatch{a: a, slots: make(chan struct{}, 1), changed: make(chan struct{}, 1), seen: map[string]machine{}, links: map[string]*link{}}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	rctx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); w.read(rctx, s.ID) }()
	select {
	case <-w.changed:
	case <-ctx.Done():
		t.Fatal("no reading")
	}
	stop()
	<-done
	m := w.seen[s.ID]
	if m.state != libvirt.Running || runtime.GOOS == "linux" && (m.cpus == 0 || m.memory == 0 || m.sample.CPUTime == 0) {
		t.Fatalf("%+v", m)
	}

	var out bytes.Buffer
	if err := w.console(ctx, sessionUUID(s.ID), strings.NewReader("echo $((6*7))\nexit 3\n"), &out); err != nil || !strings.Contains(out.String(), "42") {
		t.Fatalf("console: %q, %v", &out, err)
	}
	if err := w.console(ctx, libvirt.UUID{}, strings.NewReader(""), &out); err == nil {
		t.Fatal("console of an unknown session")
	}

	w.seen[s.ID] = machine{state: libvirt.Running}
	if _, err := w.graphics(ctx, sessionUUID(s.ID)); err == nil || !strings.Contains(err.Error(), "no VNC server") {
		t.Fatalf("display without a server: %v", err)
	}
	// An accelerated display, and one of a server that wants a password, which reaches the viewer as it is.
	for _, security := range []string{"\x01\x01", "\x01\x02"} {
		w.seen[s.ID] = machine{state: libvirt.Running, vnc: vncServer(t, security)}
		serve, err := w.graphics(ctx, sessionUUID(s.ID))
		if err != nil {
			t.Fatal(err)
		}
		viewer, server := net.Pipe()
		served := make(chan struct{})
		go func() { defer close(served); serve(server) }()
		if err := viewer.SetDeadline(time.Now().Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		hello := make([]byte, 14)
		if _, err := io.ReadFull(viewer, hello[:12]); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(viewer, "RFB 003.008\n"); err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadFull(viewer, hello[12:]); err != nil || string(hello) != "RFB 003.008\n"+security {
			t.Fatalf("display: %q, %v", hello, err)
		}
		viewer.Close()
		<-served
	}
}

// vncServer accepts connections until the test ends and sends each the start of a handshake.
func vncServer(t *testing.T, security string) uint16 {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = io.WriteString(c, "RFB 003.008\n"+security)
				if security == "\x01\x01" {
					_, _ = c.Write(append(be(uint32(0)), vncInit(9, 9)...))
				}
				_, _ = io.Copy(io.Discard, c)
			}()
		}
	}()
	return uint16(l.Addr().(*net.TCPAddr).Port)
}

// Displays use the reader's connection, which stays open until the last of them ends.
func TestLibvirtSharesTheConnection(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sortie libvirt requires Linux or macOS")
	}
	a, s, _ := streamCmdFixture(t)
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	w := &libvirtWatch{a: a, slots: make(chan struct{}, 1), changed: make(chan struct{}, 1), seen: map[string]machine{}, links: map[string]*link{}}
	v, err := vm.Dial(t.Context(), connOf(s))
	if err != nil {
		t.Fatal(err)
	}
	reader := &link{v: v, users: 1}
	w.links[s.ID] = reader
	s.Addr = "127.0.0.1:1" // so that a second connection fails
	if err := a.Store.Save(s); err != nil {
		t.Fatal(err)
	}
	w.seen[s.ID] = machine{state: libvirt.Running, vnc: vncServer(t, "\x01\x01")}
	serve, err := w.graphics(t.Context(), sessionUUID(s.ID))
	if err != nil {
		t.Fatal(err)
	}
	w.giveBack(reader)
	if _, err := v.OutputCtx(t.Context(), "true"); err != nil {
		t.Fatalf("closed under an open display: %v", err)
	}
	viewer, server := net.Pipe()
	viewer.Close()
	serve(server)
	if _, err := v.OutputCtx(t.Context(), "true"); err == nil {
		t.Fatal("still open without a user")
	}
}

func TestLibvirtStreamReusesConnectionAndChannel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sortie libvirt requires Linux or macOS")
	}
	f := newFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	readings := 0
	f.app.Sleep = func(ctx context.Context, _ time.Duration) error {
		readings++
		if readings == 2 {
			cancel()
		}
		return ctx.Err()
	}
	w := &libvirtWatch{a: f.app, slots: make(chan struct{}, 1), changed: make(chan struct{}, 1), seen: map[string]machine{}, links: map[string]*link{}}
	beforeConns := f.srv.Conns()
	beforeCmds := len(f.srv.Commands())
	if !w.connect(ctx, f.s) {
		t.Fatal("connect returned false")
	}
	if readings != 2 {
		t.Fatalf("readings = %d, want 2", readings)
	}
	if got := f.srv.Conns() - beforeConns; got != 1 {
		t.Errorf("connections = %d, want 1", got)
	}
	if got := len(f.srv.Commands()) - beforeCmds; got != 1 {
		t.Errorf("commands = %d, want 1", got)
	}
}
