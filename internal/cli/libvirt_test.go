package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"image/png"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/libvirt"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/vm"
)

func TestParseMachine(t *testing.T) {
	swapOSInfoDir(t) // without a database every ID counts as known
	const counters = "x86_64\n100\n4\n12345\n8000 6000\n10 20"
	const good = counters + `
io 4096 8192
all
vnc 170D
xvnc 5910
xvnc 5901
disk 5000 20000
root /dev/vda1 ext4
nic eth0 52:54:00:AB:00:01
nicdrv virtio_net
inet 10.0.0.5/24
inet 10.0.0.6/24
inet6 2001:db8::5/64
tsinet 100.64.1.2
tsinet6 fd7a:115c:a1e0::1/128
os ubuntu 24.04 debian
system Ubuntu 24.04.1 LTS
kernel 6.8.0-45-generic
host worker-host
cpu AMD EPYC 7763 64-Core Processor
firmware efi
virt kvm
pci0 0x8086 0x0d57
acpi v02 FIRECK`
	hw := libvirt.Hardware{Arch: "x86_64", CPUs: 4, MemoryKiB: 8000}
	m, err := parseMachine(machine{}, counters, time.Unix(1, 0))
	if err != nil || m.state != libvirt.Running || m.hardware != hw ||
		m.sample != (libvirt.Sample{At: time.Unix(1, 0), UsedKiB: 2000, CPUTime: 123450 * time.Millisecond, RxBytes: 10, TxBytes: 20}) {
		t.Fatalf("%+v, %v", m, err)
	}
	hw.DiskKiB, hw.DiskDevice, hw.DiskFormat, hw.NIC, hw.NICModel, hw.MAC = 20000, "/dev/vda1", "ext4", "eth0", "virtio", "52:54:00:ab:00:01"
	hw.IPv4, hw.IPv6 = netip.MustParsePrefix("10.0.0.5/24"), netip.MustParsePrefix("2001:db8::5/64")
	hw.TailscaleIPv4, hw.TailscaleIPv6 = netip.MustParsePrefix("100.64.1.2/32"), netip.MustParsePrefix("fd7a:115c:a1e0::1/128")
	hw.OSID, hw.VersionID = "ubuntu", "24.04"
	hw.OS, hw.CPUModel, hw.Emulator, hw.Firmware, hw.VNC = "http://ubuntu.com/ubuntu/24.04", "AMD EPYC 7763 64-Core Processor", "Firecracker", "efi", 5901
	m, err = parseMachine(machine{}, good, time.Unix(1, 0))
	if err != nil || m.hardware != hw || m.diskUsed != 5000 || m.system != "Ubuntu 24.04.1 LTS" || m.kernel != "6.8.0-45-generic" || m.hostname != "worker-host" || m.xvnc != 5901 ||
		m.sample.ReadBytes != 4096 || m.sample.WriteBytes != 8192 {
		t.Fatalf("%+v, %v", m, err)
	}
	next, err := parseMachine(m, strings.Replace(counters, "6000", "5000", 1), time.Unix(2, 0))
	if err != nil || next.facts() != m.facts() || next.xvnc != 5901 || next.diskUsed != 5000 ||
		next.sample != (libvirt.Sample{At: time.Unix(2, 0), UsedKiB: 3000, CPUTime: m.sample.CPUTime, RxBytes: 10, TxBytes: 20}) {
		t.Fatalf("a short reading: %+v, %v", next, err)
	}
	for _, bad := range []string{
		"", "x86_64 4 100", strings.Replace(good, "x86_64", "<x>", 1), strings.Replace(good, "\n4\n", "\n0\n", 1),
		strings.Replace(good, "\n100\n", "\n0\n", 1), strings.Replace(good, "6000", "9000", 1),
		strings.Replace(good, "12345", "9223372036854775807", 1),
		strings.Replace(good, "10 20", "10 20 30", 1),
	} {
		if m, err := parseMachine(machine{}, bad, time.Unix(1, 0)); !errors.Is(err, errReading) || m.hardware != (libvirt.Hardware{}) {
			t.Errorf("%q: %+v, %v", bad, m, err)
		}
	}
	m, err = parseMachine(machine{}, counters+"\nvnc 0016\nxvnc 22\ndisk 20001 20000\nio x 1\nnic tun0 \ninet 10.0.0.300/24\ncpu a\x1b[2J"+strings.Repeat("x", 300)+"\nother 1\n", time.Unix(1, 0))
	if h := m.hardware; err != nil || h.VNC != 0 || m.xvnc != 0 || h.DiskKiB != 0 || h.NIC != "" || h.IPv4.IsValid() || h.OS != "" || strings.Contains(h.CPUModel, "\x1b") || len([]rune(h.CPUModel)) != 200 {
		t.Fatalf("invalid facts: %+v, %v", m, err)
	}
}

func TestDetectEmulator(t *testing.T) {
	cases := []struct {
		name string
		in   emulatorHints
		want string
	}{
		{"firecracker acpi", emulatorHints{any: true, virts: []string{"kvm"}, pci0: "0x8086 0x0d57", acpi: "v02 FIRECK"}, "Firecracker"},
		{"rust-vmm pci only", emulatorHints{any: true, virts: []string{"kvm"}, pci0: "0x8086 0x0d57"}, "Firecracker / Cloud Hypervisor"},
		{"cloud hypervisor acpi", emulatorHints{any: true, virts: []string{"kvm"}, pci0: "0x8086 0x0d57", acpi: "v01 CLOUDH"}, "Cloud Hypervisor"},
		{"qemu dmi", emulatorHints{any: true, vendor: "QEMU", product: "Standard PC (Q35 + ICH9, 2009)", bios: "SeaBIOS"}, "QEMU"},
		{"qemu pci", emulatorHints{any: true, pci0: "0x8086 0x29c0"}, "QEMU"},
		{"gce with seabios", emulatorHints{any: true, vendor: "Google", product: "Google Compute Engine", bios: "SeaBIOS"}, "Google Compute Engine"},
		{"aws ec2", emulatorHints{any: true, vendor: "Amazon EC2", product: "c6i.xlarge"}, "Amazon EC2"},
		{"docker inside qemu", emulatorHints{any: true, virts: []string{"docker", "kvm"}, vendor: "QEMU"}, "Docker"},
		{"podman", emulatorHints{any: true, virts: []string{"podman"}}, "Podman"},
		{"hyper-v", emulatorHints{any: true, vendor: "Microsoft Corporation", product: "Virtual Machine"}, "Hyper-V"},
		{"vmware", emulatorHints{any: true, vendor: "VMware, Inc."}, "VMware"},
		{"virtualbox", emulatorHints{any: true, vendor: "innotek GmbH", product: "VirtualBox"}, "VirtualBox"},
		{"kvm fallback", emulatorHints{any: true, virts: []string{"kvm"}}, "KVM"},
		{"bare metal vendor", emulatorHints{any: true, virts: []string{"none"}, vendor: "ASUS", product: "System Product Name", pci0: "0x1022 0x14d8"}, "Bare metal (ASUS)"},
		{"bare metal generic", emulatorHints{any: true, virts: []string{"none"}, vendor: "To be filled by O.E.M.", pci0: "0x1022 0x14d8"}, "Bare metal"},
	}
	for _, tc := range cases {
		if got := detectEmulator(tc.in); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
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
		backend.Running: libvirt.Running, backend.Stopped: libvirt.Shutoff, backend.Finished: libvirt.Paused,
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
	if got := describe(s, machine{}); strings.Contains(got, "secret") || !strings.Contains(got, "Backend: grok, tailcat:") {
		t.Errorf("a tailcat address: %q", got)
	}
	tsm := machine{hardware: libvirt.Hardware{TailscaleIPv4: netip.MustParsePrefix("100.64.1.2/32")}}
	if got := describe(s, tsm); !strings.Contains(got, "Tailscale: 100.64.1.2\n") {
		t.Errorf("tailscale line missing: %q", got)
	}
	s = &session.Session{ID: "1207-150002", Backend: "grok", Repo: "o/r", Branch: "main", Created: time.Unix(0, 0)}
	if got := describe(s, machine{}); !strings.Contains(got, "Repository: o/r@main\n") {
		t.Errorf("empty workdir: %q", got)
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
	if _, err := parseMachine(machine{}, m.raw, time.Now()); (m.raw != "") != (err == nil) {
		t.Fatalf("keeps %q to be saved: %v", m.raw, err)
	}
	if m.state != libvirt.Running || runtime.GOOS == "linux" && (m.raw == "" || m.hardware.CPUs == 0 || m.hardware.MemoryKiB == 0 || m.sample.CPUTime == 0 || m.kernel == "") {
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

// vncUpdate is a picture of one raw pixel, and vncShown what a viewer gets of it: the whole display.
const vncUpdate = "\x00\x00\x00\x01" + "\x00\x00\x00\x00\x00\x01\x00\x01\x00\x00\x00\x00" + "blue"

var vncShown = "\x00\x00\x00\x01" + "\x00\x00\x00\x00\x00\x09\x00\x09\x00\x00\x00\x00" + "blue" + strings.Repeat("\x00", 4*(9*9-1))

// vncServer accepts connections until the test ends and sends each its part of a handshake and a picture.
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
					_, _ = c.Write(be(uint32(0), uint16(9), uint16(9), [16]byte{32, 24}, uint32(4), "desk", vncUpdate))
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
	t.Cleanup(v.Close) // of a failed test
	reader := newLink(v)
	opening := make(chan struct{})
	w.opening[s.ID] = opening
	s.Addr = "127.0.0.1:1" // so that a second connection fails
	if err := a.Store.Save(s); err != nil {
		t.Fatal(err)
	}
	w.seen[s.ID] = machine{state: libvirt.Running, hardware: libvirt.Hardware{VNC: vncServer(t, "\x01\x01")}}
	viewer, server := net.Pipe()
	served := make(chan struct{})
	go func() { defer close(served); w.graphics(t.Context(), sessionUUID(s.ID), server) }()
	select {
	case <-served:
		t.Fatal("the display did not wait for the reader's connection")
	case <-time.After(100 * time.Millisecond):
	}
	w.mu.Lock()
	w.links[s.ID] = reader
	w.mu.Unlock()
	close(opening)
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
	w.giveBack(reader) // it ends first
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

// All readings of a machine use one connection and one command.
func TestLibvirtStreamReusesConnectionAndChannel(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("needs /proc of the test machine")
	}
	f := newFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := newLibvirtWatch(f.app)
	beforeConns := f.srv.Conns()
	beforeCmds := len(f.srv.Commands())
	ended := make(chan bool, 1)
	go func() { ended <- w.connect(ctx, f.s) }()
	readings := map[time.Time]bool{}
	for len(readings) < 2 {
		select {
		case <-ended:
			t.Fatal("the reader ended")
		case <-time.After(10 * time.Millisecond):
		}
		w.mu.Lock()
		if at := w.seen[f.s.ID].sample.At; !at.IsZero() {
			readings[at] = true
		}
		w.mu.Unlock()
	}
	cancel()
	if !<-ended {
		t.Error("connect returned false")
	}
	if got := f.srv.Conns() - beforeConns; got != 1 {
		t.Errorf("connections = %d, want 1", got)
	}
	got := 0
	for _, cmd := range f.srv.Commands()[beforeCmds:] {
		if strings.Contains(cmd, libvirtSample) {
			got++
		}
	}
	if got != 1 {
		t.Errorf("commands = %d, want 1", got)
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

// A lost machine leaves its place to others, but not at its address.
func TestLibvirtSlowDial(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newLibvirtWatch(&App{})
		ctx, cancel := context.WithTimeout(t.Context(), 2*libvirtSlow)
		defer cancel()
		var ends []func()
		for i := range libvirtDials {
			done, err := w.slot(ctx, strconv.Itoa(i))
			if err != nil {
				t.Fatal(err)
			}
			ends = append(ends, done)
		}
		start := time.Now()
		done, err := w.slot(ctx, "waiting")
		if waited := time.Since(start); err != nil || waited != libvirtSlow {
			t.Fatalf("waited %v, %v", waited, err)
		}
		for _, end := range append(ends, done) {
			end()
		}
		if len(w.slots) != 0 || len(w.hosts["0"]) != 0 {
			t.Errorf("%d attempts and %d at one address still counted", len(w.slots), len(w.hosts["0"]))
		}
	})
}

const testReading = "x86_64\n100\n4\n500\n8000 6000\n10 20\nall\nvnc 170D\ndisk 10 90\nkernel 6.1"

func TestLibvirtRemembersMachines(t *testing.T) {
	a := &App{Store: session.Store{Dir: t.TempDir()}}
	w := newLibvirtWatch(a)
	read := func(id, raw string) {
		t.Helper()
		m, err := parseMachine(machine{}, raw, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		m.raw = raw
		w.set(t.Context(), id, m)
	}
	save := func(want bool) {
		t.Helper()
		if err := os.Remove(w.file()); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if err := w.save(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(w.file()); (err == nil) != want {
			t.Fatalf("saved %t, want %t", err == nil, want)
		}
	}
	read("a", testReading)
	read("b", testReading+"\n"+strings.Repeat("x", maxReading))
	save(true)
	read("a", strings.Replace(testReading, "500", "600", 1))
	save(false) // no fact changed
	read("a", strings.Replace(testReading, "6.1", "6.2", 1))
	save(true)
	if fi, err := os.Stat(w.file()); err != nil || runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("%v, %v", fi, err)
	}

	next := newLibvirtWatch(a)
	next.load()
	m := next.seen["a"]
	if len(next.seen) != 1 || m.state != libvirt.Paused || m.kernel != "6.2" || m.hardware.VNC != 5901 || m.hardware.DiskKiB != 90 || m.sample != (libvirt.Sample{}) {
		t.Fatalf("%+v", next.seen)
	}
	next.domains(nil) // the session is gone
	if err := next.save(); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"{}", "[", `{"a":"x"}`, ""} {
		if b, err := os.ReadFile(w.file()); text == "{}" && (err != nil || string(b) != text) {
			t.Fatalf("%q, %v", b, err)
		}
		last := newLibvirtWatch(a)
		if last.load(); len(last.seen) != 0 {
			t.Fatalf("%q: %+v", text, last.seen)
		}
		if err := os.WriteFile(w.file(), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// One call tells the states of all agents, and an ended machine is not dialed until its agent is back.
func TestLibvirtAgentStates(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SSH_AUTH_SOCK", "")
	calls, states := 0, map[string]backend.Status{"bc-1": backend.Stopped, "bc-2": backend.Running, "bc-3": backend.Finished}
	old := grokAgentStates
	defer func() { grokAgentStates = old }()
	grokAgentStates = func(context.Context) (map[string]backend.Status, error) { calls++; return states, nil }
	now, slept := time.Now(), 0
	a := &App{Now: func() time.Time { return now }}
	a.Sleep = func(_ context.Context, d time.Duration) error {
		now = now.Add(d)
		if slept++; slept == 3 {
			states = map[string]backend.Status{"bc-1": backend.Running, "bc-3": backend.Finished}
		}
		return nil
	}
	w := newLibvirtWatch(a)
	gone := &session.Session{ID: "1", Backend: "grok", Agent: "bc-1", Transport: "none", Addr: "x"}
	live := &session.Session{ID: "2", Backend: "grok", Agent: "bc-2"}
	open := &session.Session{ID: "3", Backend: "grok", Agent: "bc-1"}
	other := &session.Session{ID: "4", Backend: "ssh", Agent: "bc-1"}
	idle := &session.Session{ID: "5", Backend: "grok", Agent: "bc-3", Transport: "none", Addr: "y"}
	w.ask(t.Context(), []*session.Session{other})
	if calls != 0 {
		t.Error("asked without a Grok session")
	}
	w.links["3"], w.seen["3"] = &link{}, machine{state: libvirt.Running}
	w.seen["1"] = machine{state: libvirt.Paused, kernel: "6.1", hardware: libvirt.Hardware{CPUs: 4, VNC: 5901}}
	w.ask(t.Context(), []*session.Session{gone, live, open, other, idle})
	if w.seen["1"].state != libvirt.Shutoff || w.seen["2"].state != libvirt.Running || w.seen["3"].state != libvirt.Running || w.seen["4"].state != 0 || w.seen["5"].state != libvirt.Running || calls != 1 {
		t.Fatalf("%+v after %d calls", w.seen, calls)
	}

	if back := w.connect(t.Context(), gone); !back || slept != 3 {
		t.Errorf("back %t after %d waits", back, slept)
	}
	if m := w.seen["1"]; m.state != libvirt.Running || m.kernel != "6.1" || m.hardware != (libvirt.Hardware{CPUs: 4}) {
		t.Errorf("%+v", m)
	}
	if calls != 4 {
		t.Errorf("%d calls", calls)
	}
	if w.connect(t.Context(), gone) {
		t.Error("a machine that does not answer did")
	}
	// An unreachable turn-ended Grok VM is paused (suspended), not shutoff.
	if w.connect(t.Context(), idle) {
		t.Error("an unreachable idle VM answered")
	}
	if w.seen["5"].state != libvirt.Paused {
		t.Errorf("unreachable idle Grok VM state = %d, want Paused (%d)", w.seen["5"].state, libvirt.Paused)
	}
	if len(w.slots) != 0 || len(w.opening) != 0 {
		t.Errorf("%d attempts counted, %d opening", len(w.slots), len(w.opening))
	}

	grokAgentStates = func(context.Context) (map[string]backend.Status, error) { calls++; return nil, errors.New("no login") }
	now, calls = now.Add(libvirtRetry), 0
	for range 2 {
		if st := w.providerState(t.Context(), gone); st != libvirt.Paused {
			t.Errorf("state %v without an answer", st)
		}
	}
	if calls != 1 {
		t.Errorf("%d calls after a failure", calls)
	}
}

// The connections outlive the last client for a while, for the next one.
func TestLibvirtLingers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sortie libvirt requires Linux or macOS")
	}
	a, s, _ := streamCmdFixture(t)
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	var late atomic.Int64
	a.Now = func() time.Time { return time.Now().Add(time.Duration(late.Load())) }
	w := newLibvirtWatch(a)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	wg.Go(func() { _ = w.srv.Serve(ctx, l) })
	wg.Go(func() { w.run(ctx, []*session.Session{s}) })
	reader := func() *link {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.links[s.ID]
	}
	until := func(what string, ok func() bool) {
		t.Helper()
		for !ok() {
			if ctx.Err() != nil {
				t.Fatal("no " + what)
			}
			w.wake()
			time.Sleep(time.Millisecond)
		}
	}
	client, err := net.Dial("tcp4", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	until("connection", func() bool { return reader() != nil })
	first := reader()
	client.Close()
	until("end of the client", func() bool { return w.srv.Clients() == 0 })
	for range 3 { // rounds of run, which take one each
		w.changed <- struct{}{}
	}
	if reader() != first {
		t.Fatal("the connection ended with the client")
	}
	late.Store(int64(libvirtLinger))
	until("end of the connection", func() bool { return reader() == nil })
}

func TestLibvirtUUIDCacheAndHostPruning(t *testing.T) {
	a := &App{Store: session.Store{Dir: t.TempDir()}}
	s1 := &session.Session{ID: "20261225-120001", Backend: "ssh", Transport: session.TransportSSH, User: "tester", Addr: "old.example:22"}
	s2 := &session.Session{ID: "20261225-120002", Backend: "ssh", Transport: session.TransportSSH, User: "tester", Addr: "busy.example:22"}
	if err := a.Store.SaveNew(s1); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.SaveNew(s2); err != nil {
		t.Fatal(err)
	}
	w := newLibvirtWatch(a)
	done, err := w.slot(t.Context(), s2.Addr)
	if err != nil {
		t.Fatal(err)
	}
	w.mu.Lock()
	w.hosts[s1.Addr] = make(chan struct{}, libvirtHostDials)
	w.mu.Unlock()

	ds := w.domains([]*session.Session{s1, s2})
	u1 := ds[0].UUID
	if len(w.uuids) != 2 || w.byUUID[u1] != s1.ID {
		t.Fatalf("UUID cache not populated: uuids=%d byUUID=%v", len(w.uuids), w.byUUID)
	}
	if got, err := w.session(u1); err != nil || got.ID != s1.ID {
		t.Fatalf("session(%v) = (%v, %v), want %s", u1, got, err, s1.ID)
	}

	// Remove both sessions: s1's idle host entry is pruned, s2's active slot host entry stays.
	w.domains(nil)
	if len(w.uuids) != 0 || len(w.byUUID) != 0 {
		t.Fatalf("stale UUID cache not pruned: uuids=%d byUUID=%d", len(w.uuids), len(w.byUUID))
	}
	if _, ok := w.hosts[s1.Addr]; ok {
		t.Errorf("idle host entry %q was not pruned", s1.Addr)
	}
	if _, ok := w.hosts[s2.Addr]; !ok {
		t.Errorf("active host entry %q was pruned while in use", s2.Addr)
	}
	done()
	w.domains(nil)
	if _, ok := w.hosts[s2.Addr]; ok {
		t.Errorf("host entry %q was not pruned after release", s2.Addr)
	}
}

type fakeGrokActionBackend struct {
	backend.Backend
	paused  int
	resumed int
	woken   int
}

func (f *fakeGrokActionBackend) Cloud() bool { return true }
func (f *fakeGrokActionBackend) Pause(_ context.Context, _ *session.Session) error {
	f.paused++
	return nil
}
func (f *fakeGrokActionBackend) Resume(_ context.Context, _ *session.Session) (bool, error) {
	f.resumed++
	return true, nil
}
func (f *fakeGrokActionBackend) Wake(_ context.Context, _ *session.Session) error {
	f.woken++
	return nil
}

func TestLibvirtWatchGrokActions(t *testing.T) {
	a := &App{Store: session.Store{Dir: t.TempDir()}}
	s := &session.Session{ID: "20261226-120001", Name: "desk", Backend: "grok", Agent: "bc-1", Transport: session.TransportTailcat, Addr: "tcAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", Profile: "shell", Created: time.Unix(0, 0)}
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	fb := &fakeGrokActionBackend{}
	oldWake := wakeBackendFor
	wakeBackendFor = func(*session.Session) (backend.Backend, error) { return fb, nil }
	t.Cleanup(func() { wakeBackendFor = oldWake })
	var deletedAgent string
	oldDelete := deleteGrokAgent
	deleteGrokAgent = func(_ context.Context, id string) error { deletedAgent = id; return nil }
	t.Cleanup(func() { deleteGrokAgent = oldDelete })

	w := newLibvirtWatch(a)
	w.sessions = []*session.Session{s}
	w.seen[s.ID] = machine{state: libvirt.Running, hardware: libvirt.Hardware{CPUs: 4, MemoryKiB: 4096}}
	cancelled := false
	w.readers[s.ID] = func() { cancelled = true }
	id := sessionUUID(s.ID)
	w.updateDomains()

	// Pause (Suspend): calls Grok Pause, sets NoHold, cancels reader, marks Paused, ignores stale readings.
	if err := w.suspend(t.Context(), id); err != nil {
		t.Fatalf("suspend: %v", err)
	}
	if fb.paused != 1 || !cancelled || !w.paused[s.ID] || w.seen[s.ID].state != libvirt.Paused {
		t.Fatalf("after suspend: paused=%d cancelled=%t map=%t state=%v", fb.paused, cancelled, w.paused[s.ID], w.seen[s.ID].state)
	}
	saved, err := a.Store.Load(s.ID)
	if err != nil || !saved.NoHold {
		t.Fatalf("saved session after suspend: %+v, %v", saved, err)
	}
	w.set(t.Context(), s.ID, machine{state: libvirt.Running})
	if w.seen[s.ID].state != libvirt.Paused {
		t.Fatalf("stale reading overwrote paused state: %v", w.seen[s.ID].state)
	}

	// Resume: calls Grok Resume + Wake, clears paused, clears NoHold, marks Running.
	if err := w.resume(t.Context(), id); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if fb.resumed != 1 || fb.woken != 1 || w.paused[s.ID] || w.seen[s.ID].state != libvirt.Running {
		t.Fatalf("after resume: resumed=%d woken=%d map=%t state=%v", fb.resumed, fb.woken, w.paused[s.ID], w.seen[s.ID].state)
	}

	// Graceful stop on Grok shell: pauses turn and marks Shutoff.
	if err := w.stop(t.Context(), id, false); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if fb.paused != 2 || !w.stopped[s.ID] || w.seen[s.ID].state != libvirt.Shutoff {
		t.Fatalf("after stop: paused=%d stopped=%t state=%v", fb.paused, w.stopped[s.ID], w.seen[s.ID].state)
	}

	// Start on stopped Grok shell (now NoHold): wakes VM and marks Running.
	if err := w.start(t.Context(), id); err != nil {
		t.Fatalf("start: %v", err)
	}
	if fb.woken != 2 || w.stopped[s.ID] || w.seen[s.ID].state != libvirt.Running {
		t.Fatalf("after start: woken=%d stopped=%t state=%v", fb.woken, w.stopped[s.ID], w.seen[s.ID].state)
	}

	// Rename validates and updates store + server domains.
	if err := w.rename(t.Context(), id, "bad name"); err == nil {
		t.Fatal("accepted invalid name")
	}
	if err := w.rename(t.Context(), id, "workstation"); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if saved, err := a.Store.Load(s.ID); err != nil || saved.Name != "workstation" {
		t.Fatalf("renamed session = %+v, %v", saved, err)
	}

	// Delete removes the cloud shell session and deletes its Grok agent.
	if err := w.delete(t.Context(), id); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if deletedAgent != "bc-1" {
		t.Fatalf("deletedAgent = %q, want bc-1", deletedAgent)
	}
	if _, err := a.Store.Load(s.ID); err == nil {
		t.Fatal("session still exists in store after delete")
	}
}

func TestLibvirtWatchActionGuards(t *testing.T) {
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("PATH", t.TempDir()) // no gh CLI
	a := &App{Store: session.Store{Dir: t.TempDir()}}
	sh := &session.Session{ID: "20261226-120002", Name: "box", Backend: "ssh", Transport: session.TransportSSH, User: "u", Addr: "127.0.0.1:1", Profile: "shell", Created: time.Unix(0, 0)}
	g := &session.Session{ID: "20261226-120003", Name: "rev", Backend: "ssh", Transport: session.TransportSSH, User: "u", Addr: "127.0.0.1:1", Repo: "o/r", Branch: "b", Workdir: "~/.sortie/20261226-120003/r", DeployKeyID: 42, Created: time.Unix(0, 0)}
	for _, s := range []*session.Session{sh, g} {
		if err := a.Store.SaveNew(s); err != nil {
			t.Fatal(err)
		}
	}
	w := newLibvirtWatch(a)
	w.sessions = []*session.Session{sh, g}
	w.seen[sh.ID] = machine{state: libvirt.Running}
	w.seen[g.ID] = machine{state: libvirt.Running}
	shID, gID := sessionUUID(sh.ID), sessionUUID(g.ID)

	if err := w.suspend(t.Context(), shID); err == nil || !strings.Contains(err.Error(), "cannot pause") {
		t.Errorf("suspend on ssh: %v", err)
	}
	if err := w.resume(t.Context(), shID); err == nil || !strings.Contains(err.Error(), "cannot resume") {
		t.Errorf("resume on ssh: %v", err)
	}
	if err := w.reboot(t.Context(), shID, false); err == nil || !strings.Contains(err.Error(), "no workload") {
		t.Errorf("reboot on shell: %v", err)
	}
	if err := w.stop(t.Context(), shID, false); err == nil || !strings.Contains(err.Error(), "no workload") {
		t.Errorf("graceful stop on ssh shell: %v", err)
	}
	// Force stop (Destroy) on ssh shell disconnects reader and marks Shutoff so virt-manager Delete can proceed.
	if err := w.stop(t.Context(), shID, true); err != nil || !w.stopped[sh.ID] {
		t.Fatalf("force stop on ssh shell: %v, stopped=%t", err, w.stopped[sh.ID])
	}
	if err := w.start(t.Context(), shID); err != nil || w.stopped[sh.ID] {
		t.Fatalf("start after force stop on ssh shell: %v, stopped=%t", err, w.stopped[sh.ID])
	}
	// Delete refuses missing GitHub token for a session with a deploy key.
	if err := w.delete(t.Context(), gID); err == nil || !strings.Contains(err.Error(), "deploy key 42") {
		t.Fatalf("delete without GitHub token: %v", err)
	}
	if _, err := a.Store.Load(g.ID); err != nil {
		t.Fatalf("gauntlet session was removed despite missing token: %v", err)
	}
}

func TestLibvirtWatchScreenshot(t *testing.T) {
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
	defer v.Close()
	// Serve a complete 2x2 raw frame so readFrame finishes immediately.
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		frame := "\x00\x00\x00\x01" + "\x00\x00\x00\x00\x00\x02\x00\x02\x00\x00\x00\x00" + strings.Repeat("blue", 4)
		_, _ = io.WriteString(c, "RFB 003.008\n\x01\x01")
		_, _ = c.Write(be(uint32(0), uint16(2), uint16(2), [16]byte{32, 24}, uint32(4), "desk", frame))
		_, _ = io.Copy(io.Discard, c)
	}()
	w.links[s.ID] = newLink(v)
	w.seen[s.ID] = machine{state: libvirt.Running, hardware: libvirt.Hardware{VNC: uint16(l.Addr().(*net.TCPAddr).Port)}}

	data, mime, err := w.screenshot(t.Context(), sessionUUID(s.ID))
	if err != nil || mime != "image/png" {
		t.Fatalf("screenshot: mime=%q err=%v", mime, err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil || img.Bounds().Dx() != 2 || img.Bounds().Dy() != 2 {
		t.Fatalf("decoded png: %v %v", img, err)
	}
}

func TestLibvirtWatchWakeAndEdit(t *testing.T) {
	a := &App{Store: session.Store{Dir: t.TempDir()}}
	s := &session.Session{ID: "20261226-140001", Name: "desk", Backend: "grok", Agent: "bc-1", Transport: session.TransportTailcat, Addr: "tcAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", Profile: "shell", Labels: []string{"role=old"}, Created: time.Unix(0, 0)}
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	fb := &fakeGrokActionBackend{}
	oldWake := wakeBackendFor
	wakeBackendFor = func(*session.Session) (backend.Backend, error) { return fb, nil }
	t.Cleanup(func() { wakeBackendFor = oldWake })

	w := newLibvirtWatch(a)
	w.sessions = []*session.Session{s}
	w.paused[s.ID] = true
	w.seen[s.ID] = machine{state: libvirt.Paused}
	id := sessionUUID(s.ID)

	// Zero-token wake clears paused and marks Running without calling Resume.
	if err := w.wakeDomain(t.Context(), id); err != nil {
		t.Fatalf("wakeDomain: %v", err)
	}
	if fb.woken != 1 || fb.resumed != 0 || w.paused[s.ID] || w.seen[s.ID].state != libvirt.Running {
		t.Fatalf("after wakeDomain: woken=%d resumed=%d paused=%t state=%v", fb.woken, fb.resumed, w.paused[s.ID], w.seen[s.ID].state)
	}

	// Edit via full description (updating Labels: line) + rename together.
	desc := strings.Replace(describe(s, w.seen[s.ID]), "Labels: role=old", "Labels: role=gpu, env=prod", 1)
	if err := w.edit(t.Context(), id, libvirt.DomainEdit{Name: "gpu1", Description: desc, HasDescription: true}); err != nil {
		t.Fatalf("edit name+desc: %v", err)
	}
	saved, err := a.Store.Load(s.ID)
	if err != nil || saved.Name != "gpu1" || strings.Join(saved.Labels, ",") != "role=gpu,env=prod" {
		t.Fatalf("after edit: %+v, %v", saved, err)
	}

	// Edit via bare label list (e.g. virsh desc gpu1 "tier=1").
	if err := w.edit(t.Context(), id, libvirt.DomainEdit{Description: "tier=1", HasDescription: true}); err != nil {
		t.Fatalf("edit bare labels: %v", err)
	}
	if saved, err := a.Store.Load(s.ID); err != nil || strings.Join(saved.Labels, ",") != "tier=1" {
		t.Fatalf("after bare label edit: %+v, %v", saved, err)
	}

	// Clearing description clears labels.
	if err := w.edit(t.Context(), id, libvirt.DomainEdit{Description: "", HasDescription: true}); err != nil {
		t.Fatalf("clear labels: %v", err)
	}
	if saved, err := a.Store.Load(s.ID); err != nil || len(saved.Labels) != 0 {
		t.Fatalf("after clear labels: %+v, %v", saved, err)
	}

	// Refuses editing read-only lines or invalid labels without mutating the name.
	if err := w.edit(t.Context(), id, libvirt.DomainEdit{Name: "other", Description: "Backend: tampered", HasDescription: true}); err == nil {
		t.Fatal("accepted read-only description edit")
	}
	if err := w.edit(t.Context(), id, libvirt.DomainEdit{Description: "Labels: not-a-label", HasDescription: true}); err == nil {
		t.Fatal("accepted invalid label")
	}
	if saved, err := a.Store.Load(s.ID); err != nil || saved.Name != "gpu1" {
		t.Fatalf("failed edit mutated session: %+v, %v", saved, err)
	}
}

func TestLibvirtSampleProcNetFallback(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux /proc/net only")
	}
	runOne := func(script string) machine {
		t.Helper()
		script = strings.Replace(script, "sleep 1 || exit 0", "exit 0", 1)
		out, err := exec.CommandContext(t.Context(), "sh", "-c", script).Output()
		if err != nil {
			t.Fatalf("sample script failed: %v", err)
		}
		raw, _, ok := cutReading(out)
		if !ok {
			t.Fatalf("no reading terminator in %q", out)
		}
		m, err := parseMachine(machine{}, raw, time.Unix(1, 0))
		if err != nil {
			t.Fatalf("parseMachine: %v\n%s", err, raw)
		}
		return m
	}
	withIP := runOne(libvirtSample)
	noIPScript := strings.Replace(libvirtSample, `ip=$(PATH="$PATH:/usr/sbin:/sbin" command -v ip 2>/dev/null)`, "ip=", 1)
	if noIPScript == libvirtSample {
		t.Fatal("failed to disable ip branch in libvirtSample")
	}
	noIP := runOne(noIPScript)
	if withIP.hardware.IPv4.IsValid() && noIP.hardware.IPv4 != withIP.hardware.IPv4 {
		t.Errorf("fallback IPv4 = %v, want %v", noIP.hardware.IPv4, withIP.hardware.IPv4)
	}
	if withIP.hardware.IPv6.IsValid() && noIP.hardware.IPv6 != withIP.hardware.IPv6 {
		t.Errorf("fallback IPv6 = %v, want %v", noIP.hardware.IPv6, withIP.hardware.IPv6)
	}
	if noIP.hardware.Emulator == "" {
		t.Errorf("expected non-empty Emulator on Linux host, got empty: %+v", noIP.hardware)
	}
}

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

func TestLibvirtUI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sortie libvirt requires Linux or macOS")
	}
	t.Setenv("XDG_RUNTIME_DIR", shortSocketBase(t))

	// Unknown flags and extra arguments are usage errors.
	for _, args := range [][]string{{"libvirt", "--bogus"}, {"libvirt", "extra"}} {
		app := &App{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
		if err := app.dispatch(t.Context(), args); !errors.As(err, new(usageError)) {
			t.Errorf("%v: err = %v, want usageError", args, err)
		}
	}

	// Launch failure closes the socket and prints no URI.
	oldLaunch := launchVirtManager
	oldPoll := disabledVirtManagerGraphs
	t.Cleanup(func() {
		launchVirtManager = oldLaunch
		disabledVirtManagerGraphs = oldPoll
	})
	disabledVirtManagerGraphs = func(context.Context) []string { return []string{"disk", "memory", "net"} }
	launchVirtManager = func(string, io.Writer) (func() error, error) {
		return nil, errors.New("virt-manager not found in PATH")
	}
	out, errb := &bytes.Buffer{}, &bytes.Buffer{}
	app := &App{Out: out, Err: errb, Store: session.Store{Dir: t.TempDir()}}
	if err := app.dispatch(t.Context(), []string{"libvirt", "--ui"}); err == nil || !strings.Contains(err.Error(), "virt-manager not found") {
		t.Fatalf("missing virt-manager: err = %v", err)
	}
	if out.Len() != 0 {
		t.Fatalf("printed URI on launch error: %q", out.String())
	}

	// Successful --ui passes the served URI to launchVirtManager and serves until canceled.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	gotURI := make(chan string, 1)
	launchVirtManager = func(uri string, _ io.Writer) (func() error, error) {
		gotURI <- uri
		cancel()
		return func() error { return nil }, nil
	}
	out, errb = &bytes.Buffer{}, &bytes.Buffer{}
	app = &App{Out: out, Err: errb, Store: session.Store{Dir: t.TempDir()}}
	err := app.dispatch(ctx, []string{"libvirt", "--ui"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("libvirt --ui: err = %v, want context.Canceled", err)
	}
	wantURI := strings.TrimSpace(out.String())
	select {
	case uri := <-gotURI:
		if uri == "" || uri != wantURI || !strings.HasPrefix(uri, "qemu+unix:///system?socket=") {
			t.Fatalf("launched URI = %q, stdout = %q", uri, wantURI)
		}
	default:
		t.Fatal("launchVirtManager was not called")
	}
	if !strings.Contains(errb.String(), "launched virt-manager") || !strings.Contains(errb.String(), "disk/memory/net graph polling disabled") {
		t.Errorf("stderr = %q, want launched virt-manager and polling hint", errb.String())
	}

	// When sortie libvirt is already listening, --ui connects virt-manager to it and exits 0.
	sockPath := libvirtSocket(os.Getenv("XDG_RUNTIME_DIR"), app.Store.Dir)
	existing, err := listenPrivate(t.Context(), sockPath)
	if err != nil {
		t.Fatalf("existing listener: %v", err)
	}
	defer existing.Close()
	go func() {
		for {
			c, err := existing.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	attachURI := make(chan string, 1)
	launchVirtManager = func(uri string, _ io.Writer) (func() error, error) {
		attachURI <- uri
		return func() error { return nil }, nil
	}
	out, errb = &bytes.Buffer{}, &bytes.Buffer{}
	app = &App{Out: out, Err: errb, Store: session.Store{Dir: t.TempDir()}}
	if err := app.dispatch(t.Context(), []string{"libvirt", "--ui"}); err != nil {
		t.Fatalf("libvirt --ui with running server: %v", err)
	}
	if uri := <-attachURI; uri != strings.TrimSpace(out.String()) || !strings.Contains(errb.String(), "running sortie libvirt") {
		t.Fatalf("attached URI=%q out=%q err=%q", uri, out.String(), errb.String())
	}
}

func TestLibvirtExtendedReadings(t *testing.T) {
	m, err := parseMachine(machine{}, testReading+`
nic eth0 52:54:00:aa:bb:cc
link eth0 down
mtu eth0 1500
link tailscale0 unknown
mtu tailscale0 1280
boot 1700000000
topology 1 2
times 300 200 123 5
cores 100 150 125 125
clock 1700000010 NPT +0545
load 0.25 1 3.5
mem 512 32 640
paging 4 8 9 11
ops 1 2 3 4
net eth0 100 2 3 4 500 6 7 8
net tailscale0 300 4 0 1 200 3 0 1`, time.Unix(42, 0))
	if err != nil {
		t.Fatal(err)
	}
	h, s := m.hardware, m.sample
	if h.NICLink != "down" || h.NICMTU != 1500 || h.TailscaleMTU != 1280 || h.TailscaleLink != "" || h.Sockets != 1 || h.Cores != 2 || h.Threads != 2 || h.BootTime != 1700000000 {
		t.Fatalf("hardware %+v", h)
	}
	if s.CPU.User != 3000000000 || (*s.VCPU)[2] != 1250000000 || s.GuestTime.Unix() != 1700000010 || s.Zone != "NPT" || s.Offset != 20700 || s.Load[2] != 3.5 || s.Memory.Cached != 640 || s.Paging.Minor != 11 || s.IO.WriteNS != 4000000 || (*s.Interfaces)[1].Rx[0] != 300 || (*s.Interfaces)[0].Tx[3] != 8 {
		t.Fatalf("sample %+v", s)
	}
	next, err := parseMachine(m, testReading+`
times 0 0 0 9223372036854775807
cores 1 2
load NaN 2 3
ops 1 2 3 -1
net eth0 1
mem 9000 0 0
paging 1 x 3 4
clock invalid`, time.Unix(43, 0))
	if err != nil || next.sample.CPU != nil || next.sample.VCPU != nil || next.sample.Load != nil || next.sample.Memory != nil || next.sample.IO != nil || next.sample.Interfaces != nil || next.sample.Paging != nil || !next.sample.GuestTime.IsZero() {
		t.Fatalf("malformed readings: %+v, %v", next.sample, err)
	}
}

func TestLibvirtOverviewRunPod(t *testing.T) {
	s := &session.Session{ID: "demo", Backend: "runpod", GPU: "A100", GPUCount: 2, CostPerHour: 1.25, Cloud: "secure", Transport: session.TransportTailcat, Addr: "private-address", HostKey: "private-key", Args: []string{"private-arg"}}
	desc := describe(s, machine{hostname: "gpu-host"})
	for _, part := range []string{"Hostname: gpu-host", "2 × A100", "Cloud: secure", "$1.25/hour"} {
		if !strings.Contains(desc, part) {
			t.Errorf("missing %s in %s", part, desc)
		}
	}
	if strings.Contains(desc, "private-") {
		t.Fatal("private session data in overview")
	}
}
