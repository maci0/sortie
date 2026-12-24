package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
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
	swapOSInfoDir(t) // without a database every ID counts as known
	const counters = "x86_64\n4\n100\n12345\n8000 6000\n10 20\n170D\n"
	const good = counters + `disk 5000 20000
root /dev/vda1 ext4
io 4096 8192
nic eth0 52:54:00:AB:00:01
inet 10.0.0.5/24
inet 10.0.0.6/24
inet6 2001:db8::5/64
os ubuntu 24.04 debian
system Ubuntu 24.04.1 LTS
kernel 6.8.0-45-generic
cpu AMD EPYC 7763 64-Core Processor
`
	hw := libvirt.Hardware{Arch: "x86_64", CPUs: 4, MemoryKiB: 8000, VNC: 5901}
	m, err := parseMachine(counters, time.Unix(1, 0))
	if err != nil || m.state != libvirt.Running || m.hardware != hw ||
		m.sample != (libvirt.Sample{At: time.Unix(1, 0), UsedKiB: 2000, CPUTime: 123450 * time.Millisecond, RxBytes: 10, TxBytes: 20}) {
		t.Fatalf("%+v, %v", m, err)
	}
	hw.DiskKiB, hw.DiskDevice, hw.DiskFormat, hw.NIC, hw.MAC = 20000, "/dev/vda1", "ext4", "eth0", "52:54:00:ab:00:01"
	hw.IPv4, hw.IPv6 = netip.MustParsePrefix("10.0.0.5/24"), netip.MustParsePrefix("2001:db8::5/64")
	hw.OS, hw.CPUModel = "http://ubuntu.com/ubuntu/24.04", "AMD EPYC 7763 64-Core Processor"
	m, err = parseMachine(good, time.Unix(1, 0))
	if err != nil || m.hardware != hw || m.diskUsed != 5000 || m.system != "Ubuntu 24.04.1 LTS" || m.kernel != "6.8.0-45-generic" ||
		m.sample.ReadBytes != 4096 || m.sample.WriteBytes != 8192 {
		t.Fatalf("%+v, %v", m, err)
	}
	for _, bad := range []string{
		"", "x86_64 4 100", strings.Replace(good, "x86_64", "<x>", 1), strings.Replace(good, "\n4\n", "\n0\n", 1),
		strings.Replace(good, "\n100\n", "\n0\n", 1), strings.Replace(good, "6000", "9000", 1),
		strings.Replace(good, "170D", "0016", 1), strings.Replace(good, "12345", "9223372036854775807", 1),
		strings.Replace(good, "10 20", "10 20 30", 1),
	} {
		if m, err := parseMachine(bad, time.Unix(1, 0)); err == nil || m.hardware != (libvirt.Hardware{}) {
			t.Errorf("%q: %+v, %v", bad, m, err)
		}
	}
	m, err = parseMachine(counters+"disk 20001 20000\nio x 1\nnic tun0 \ninet 10.0.0.300/24\ncpu a\x1b[2J"+strings.Repeat("x", 300)+"\nother 1\n", time.Unix(1, 0))
	if h := m.hardware; err != nil || h.DiskKiB != 0 || h.NIC != "" || h.IPv4.IsValid() || h.OS != "" || strings.Contains(h.CPUModel, "\x1b") || len([]rune(h.CPUModel)) != 200 {
		t.Fatalf("invalid facts: %+v, %v", m, err)
	}
}

func TestOSInfoID(t *testing.T) {
	const generic = "http://libosinfo.org/linux/2024"
	for in, want := range map[string]string{
		"ubuntu 24.04 debian":            "http://ubuntu.com/ubuntu/24.04",
		"debian 12":                      "http://debian.org/debian/12",
		"debian - ":                      generic, // unstable has no version
		"alpine 3.20.3":                  "http://alpinelinux.org/alpinelinux/3.20",
		"rocky 9.4 rhel centos fedora":   "http://rockylinux.org/rocky/9",
		"arch -":                         "http://archlinux.org/archlinux/rolling",
		"cachyos - arch":                 "http://archlinux.org/archlinux/rolling",
		"opensuse-tumbleweed 20261220 x": "http://opensuse.org/opensuse/tumbleweed",
		"amzn 2 centos rhel fedora":      generic, // not Fedora 2
		"ubuntu ../24 debian":            generic,
		"ubuntu 99.04 debian":            generic,
		"linux -":                        generic,
		"":                               generic,
	} {
		has := func(id string) bool { return id != "ubuntu.com/ubuntu/99.04" }
		if got := osinfoID(strings.Fields(in), has); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// swapOSInfoDir points osinfoDir at a directory that does not exist yet.
func swapOSInfoDir(t *testing.T) {
	old := osinfoDir
	osinfoDir = filepath.Join(t.TempDir(), "os")
	t.Cleanup(func() { osinfoDir = old })
}

func TestOSInfoHas(t *testing.T) {
	swapOSInfoDir(t)
	if !osinfoHas("debian.org/debian/12") {
		t.Error("unknown without a database")
	}
	if err := os.MkdirAll(filepath.Join(osinfoDir, "debian.org"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(osinfoDir, "debian.org", "debian-12.xml"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !osinfoHas("debian.org/debian/12") || osinfoHas("debian.org/debian/99") {
		t.Error("does not tell what the database has")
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

func TestDescribe(t *testing.T) {
	s := &session.Session{ID: "1207-150000", Backend: "provider", Provider: "acme", Transport: session.TransportSSH, Addr: "vm.example:22",
		Repo: "o/r", Branch: "b", Workdir: "~/r", Labels: []string{"x", "y"}, Created: time.Unix(0, 0)}
	const known = "Backend: provider, acme, vm.example:22\nRepository: o/r@b in ~/r\nSession: 1207-150000, created 1970-01-01T00:00:00Z\nLabels: x, y"
	if got := describe(s, machine{}); got != known {
		t.Errorf("before a reading: %q", got)
	}
	if got := describe(s, machine{system: "Ubuntu 24.04.1 LTS", kernel: "6.8.0"}); got != "System: Ubuntu 24.04.1 LTS, kernel 6.8.0\n"+known {
		t.Errorf("%q", got)
	}
	s = &session.Session{ID: "1207-150001", Backend: "grok", Transport: session.TransportTailcat, Addr: "secret", Created: time.Unix(0, 0)}
	if got := describe(s, machine{}); strings.Contains(got, "secret") {
		t.Errorf("a tailcat address: %q", got)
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
	w := newLibvirtWatch(a)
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
	if m.state != libvirt.Running || runtime.GOOS == "linux" && (m.hardware.CPUs == 0 || m.hardware.MemoryKiB == 0 || m.sample.CPUTime == 0 || m.kernel == "") {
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
	var log bytes.Buffer
	a.Err = &log
	viewer, server := net.Pipe()
	w.graphics(ctx, sessionUUID(s.ID), server)
	if !strings.Contains(log.String(), "display of "+s.ID+": the machine has no VNC server") {
		t.Fatalf("display without a server: %q", &log)
	}
	viewer.Close()
	// An accelerated display, and one of a server that wants a password, which reaches the viewer as it is.
	for _, security := range []string{"\x01\x01", "\x01\x02"} {
		w.seen[s.ID] = machine{state: libvirt.Running, hardware: libvirt.Hardware{VNC: vncServer(t, security)}}
		viewer, server := net.Pipe()
		served := make(chan struct{})
		go func() { defer close(served); w.graphics(ctx, sessionUUID(s.ID), server) }()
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

// Displays and a console use the reader's connection, which stays open until the last of them ends.
func TestLibvirtSharesTheConnection(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sortie libvirt requires Linux or macOS")
	}
	a, s, _ := streamCmdFixture(t)
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	w := newLibvirtWatch(a)
	v, err := vm.Dial(t.Context(), connOf(s))
	if err != nil {
		t.Fatal(err)
	}
	reader := &link{v: v, users: 1}
	reader.idle, reader.taken = context.WithCancel(t.Context())
	w.links[s.ID] = reader
	s.Addr = "127.0.0.1:1" // so that a second connection fails
	if err := a.Store.Save(s); err != nil {
		t.Fatal(err)
	}
	w.seen[s.ID] = machine{state: libvirt.Running, hardware: libvirt.Hardware{VNC: vncServer(t, "\x01\x01")}}
	viewer, server := net.Pipe()
	served := make(chan struct{})
	go func() { defer close(served); w.graphics(t.Context(), sessionUUID(s.ID), server) }()
	if _, err := io.ReadFull(viewer, make([]byte, 12)); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	keys, typed := io.Pipe()
	defer typed.Close()
	screen, out := io.Pipe()
	ended := make(chan error, 1)
	go func() { ended <- w.console(ctx, sessionUUID(s.ID), keys, out) }()
	go func() { _, _ = io.WriteString(typed, "echo $((6*7))\n") }()
	if _, err := bufio.NewReader(screen).ReadString('2'); err != nil {
		t.Fatal(err)
	}
	if reader.idle.Err() == nil || w.links[s.ID] != nil {
		t.Fatal("the reader keeps the connection of a console")
	}
	w.giveBack(reader) // as the reader does then
	go func() { _, _ = io.Copy(io.Discard, screen) }()
	cancel()
	<-ended
	if _, err := v.OutputCtx(t.Context(), "true"); err != nil {
		t.Fatalf("the end of a console closed the connection of a display: %v", err)
	}
	viewer.Close()
	<-served
	if _, err := v.OutputCtx(t.Context(), "true"); err == nil {
		t.Fatal("still open without a user")
	}
}

func TestLibvirtDialsPerHost(t *testing.T) {
	w := newLibvirtWatch(&App{})
	ctx, cancel := context.WithCancel(t.Context())
	for range libvirtHostDials {
		if _, err := w.slot(ctx, "busy"); err != nil {
			t.Fatal(err)
		}
	}
	done, err := w.slot(ctx, "other")
	if err != nil {
		t.Fatal(err)
	}
	done()
	cancel()
	if _, err := w.slot(ctx, "busy"); !errors.Is(err, context.Canceled) {
		t.Errorf("one more attempt at a busy host: %v", err)
	}
	if n := len(w.slots); n != libvirtHostDials {
		t.Errorf("%d attempts counted, want %d", n, libvirtHostDials)
	}
}
