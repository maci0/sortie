package libvirt

import (
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type testClient struct {
	t      *testing.T
	conn   net.Conn
	serial uint32
}

func serve(t *testing.T, s *Server) *testClient {
	t.Helper()
	path := filepath.Join(t.TempDir(), "s")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Skipf("no Unix sockets: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); _ = s.Serve(ctx, l) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("Serve did not end")
		}
	})
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	return &testClient{t: t, conn: conn}
}

func (c *testClient) send(h header, args []byte) {
	c.t.Helper()
	if _, err := c.conn.Write(h.message(args)); err != nil {
		c.t.Fatal(err)
	}
}

func (c *testClient) next() (header, *decoder) {
	c.t.Helper()
	var size [4]byte
	if _, err := io.ReadFull(c.conn, size[:]); err != nil {
		c.t.Fatal(err)
	}
	b := make([]byte, binary.BigEndian.Uint32(size[:])-4)
	if _, err := io.ReadFull(c.conn, b); err != nil {
		c.t.Fatal(err)
	}
	d := &decoder{b: b}
	return header{prog: d.u32(), vers: d.u32(), proc: d.i32(), kind: d.u32(), serial: d.u32(), status: d.u32()}, d
}

// call returns the reply, or the code and message of an error.
func (c *testClient) call(proc int32, args func(*encoder)) (*decoder, int32, string) {
	c.t.Helper()
	c.serial++
	var e encoder
	if args != nil {
		args(&e)
	}
	c.send(header{prog: program, vers: 1, proc: proc, serial: c.serial}, e.b)
	h, d := c.next()
	if h.proc != proc || h.serial != c.serial || h.kind != kindReply {
		c.t.Fatalf("reply %+v to call %d of procedure %d", h, c.serial, proc)
	}
	if h.status == statusOK {
		return d, 0, ""
	}
	code := d.i32()
	d.i32()
	d.u32()
	return nil, code, d.str()
}

func worker(state State) Domain {
	return Domain{Name: "worker", UUID: UUID{1}, State: state, CPUs: 4, MemoryKiB: 4096}
}

func domainArg(id UUID) func(*encoder) {
	return func(e *encoder) { e.domain(&domain{Name: "x", UUID: id}) }
}

func TestHostHasMemoryBeforeTheFirstReading(t *testing.T) {
	s := &Server{}
	s.Update([]Domain{{Name: "new", UUID: UUID{1}, State: Paused}})
	d, code, msg := serve(t, s).call(procNodeGetInfo, nil)
	if code != 0 {
		t.Fatal(msg)
	}
	d.take(32 * 4)
	hi, lo, cpus := d.u32(), d.u32(), d.i32()
	// virt-manager divides by the memory in MiB and by the CPUs, and drops the connection on zero.
	if hi != 0 || lo>>10 == 0 || cpus < 1 {
		t.Fatalf("memory %d KiB, %d CPUs", lo, cpus)
	}
}

// A machine that is off lends the host nothing, though its size is still known.
func TestHostHasOnlyActiveMachines(t *testing.T) {
	s := &Server{}
	off := worker(Shutoff)
	off.Name, off.UUID = "off", UUID{2}
	s.Update([]Domain{worker(Running), off})
	d, code, msg := serve(t, s).call(procNodeGetInfo, nil)
	if code != 0 {
		t.Fatal(msg)
	}
	d.take(32 * 4)
	if hi, lo, cpus := d.u32(), d.u32(), d.i32(); hi != 0 || lo != 4096 || cpus != 4 {
		t.Fatalf("memory %d KiB, %d CPUs", lo, cpus)
	}
}

func TestListFilters(t *testing.T) {
	s := &Server{}
	off := worker(Shutoff)
	off.Name, off.UUID = "off", UUID{2}
	s.Update([]Domain{worker(Running), off})
	c := serve(t, s)
	for flags, want := range map[uint32]string{0: "worker off", 1: "worker", 2: "off", 3: "worker off", 16: "worker", 32: "", 8: "", 1 | 64: ""} {
		d, _, _ := c.call(procListAllDomains, func(e *encoder) { e.i32(1); e.u32(flags) })
		var names []string
		n := d.u32()
		for range n {
			names = append(names, d.str())
			d.uuid()
			d.i32()
		}
		if got := strings.Join(names, " "); got != want || d.u32() != n || d.err != nil {
			t.Errorf("flags %d: %q, want %q (%v)", flags, got, want, d.err)
		}
	}
}

func TestDescriptionIsEscapedXML(t *testing.T) {
	d := worker(Running)
	d.Description, d.VNC = "a <b> & \x01", 5901
	s := &Server{}
	s.Update([]Domain{d})
	r, _, msg := serve(t, s).call(procDomainGetXMLDesc, func(e *encoder) { domainArg(d.UUID)(e); e.u32(0) })
	if r == nil {
		t.Fatal(msg)
	}
	var x domainXML
	if err := xml.Unmarshal([]byte(r.str()), &x); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(x.Description, "a <b> & ") || x.Devices.Graphics == nil || x.Devices.Graphics.Port != 5901 || x.Devices.Console.Type != "pty" {
		t.Fatalf("%+v", x)
	}
}

func TestRefusals(t *testing.T) {
	s := &Server{}
	s.Update([]Domain{worker(Paused)})
	c := serve(t, s)
	for _, tc := range []struct {
		proc int32
		id   UUID
		code int32
		want string
	}{
		{procDomainCreate, UUID{1}, errUnsupported, "sortie start worker"},
		{procDomainCreateWithFlags, UUID{1}, errUnsupported, "sortie start worker"},
		{procDomainShutdown, UUID{1}, errUnsupported, "sortie stop worker"},
		{procDomainShutdownFlags, UUID{1}, errUnsupported, "sortie stop worker"},
		{procDomainDestroy, UUID{1}, errUnsupported, "sortie stop worker"},
		{procDomainDestroyFlags, UUID{1}, errUnsupported, "sortie stop worker"},
		{procDomainReboot, UUID{1}, errUnsupported, "sortie restart worker"},
		{procDomainReset, UUID{1}, errUnsupported, "sortie restart worker"},
		{procDomainSuspend, UUID{1}, errUnsupported, "sortie pause worker"},
		{procDomainResume, UUID{1}, errUnsupported, "sortie resume worker"},
		{procDomainUndefine, UUID{1}, errUnsupported, "sortie rm worker"},
		{procDomainUndefineFlags, UUID{1}, errUnsupported, "sortie rm worker"},
		{procDomainScreenshot, UUID{1}, errNoSupport, "no screenshot"},
		{procDomainGetInfo, UUID{9}, errNoDomain, "no such"},
		{9999, UUID{1}, errNoSupport, "9999"},
		{procDomainOpenGraphicsFD, UUID{1}, errInvalid, "no VNC"},
	} {
		_, code, msg := c.call(tc.proc, func(e *encoder) { domainArg(tc.id)(e); e.u32(0); e.u32(0) })
		if code != tc.code || !strings.Contains(msg, tc.want) {
			t.Errorf("procedure %d: %d %q", tc.proc, code, msg)
		}
	}
	if _, code, msg := c.call(procDomainRename, func(e *encoder) { domainArg(UUID{1})(e); e.optStr("other"); e.u32(0) }); code != errUnsupported || !strings.Contains(msg, "sortie rename worker other") {
		t.Errorf("rename refusal: %d %q", code, msg)
	}
	if _, code, _ := c.call(procLookupByName, func(e *encoder) { e.u32(1 << 31) }); code == 0 {
		t.Error("a truncated string was accepted")
	}
}

func TestLifecycleEvents(t *testing.T) {
	s := &Server{}
	s.Update([]Domain{worker(Paused)})
	c := serve(t, s)
	d, _, _ := c.call(procDomainEventRegister, func(e *encoder) { e.i32(eventIDLifecycle); e.flag(false) })
	cb := d.i32()
	expect := func(what string, want ...string) {
		t.Helper()
		for _, w := range want {
			h, d := c.next()
			id, name := d.i32(), d.str()
			d.uuid()
			d.i32()
			kind, detail := d.i32(), d.i32()
			got := name + map[int32]string{eventDefined: "+", eventUndefined: "-", eventResumed: " resumed", eventStopped: " stopped"}[kind]
			if detail == detailUpdated {
				got = name + " updated"
			}
			if h.kind != kindMessage || h.proc != procEventLifecycle || id != cb || got != w {
				t.Fatalf("%s: %+v callback %d, %q, want %q", what, h, id, got, w)
			}
		}
	}
	run := worker(Running)
	s.Update([]Domain{run})
	expect("state", "worker resumed")
	s.Update([]Domain{run}) // no change, no event
	run.VNC = 5900
	s.Update([]Domain{run})
	expect("display", "worker updated")
	run.Name = "renamed"
	s.Update([]Domain{run})
	expect("rename", "worker-", "renamed+")
	run.State = Shutoff
	s.Update([]Domain{run})
	expect("stop", "renamed stopped")
	s.Update(nil)
	expect("removal", "renamed-")
}

// virt-manager reads its pool list once, then relies on events. An event for a pool it does not have makes
// it list all again, so 100 pools that appear one by one cost it seconds.
func TestStoragePoolEvents(t *testing.T) {
	s := &Server{}
	d := worker(Running)
	s.Update([]Domain{d})
	c := serve(t, s)
	register := func(event int32) int32 {
		r, _, msg := c.call(procPoolEventRegister, func(e *encoder) { e.i32(event); e.flag(false) })
		if r == nil {
			t.Fatal(msg)
		}
		return r.i32()
	}
	lifecycle, refresh := register(eventIDLifecycle), register(eventIDPoolRefresh)
	update := func(what string, want ...string) {
		t.Helper()
		s.Update([]Domain{d})
		for _, w := range want {
			h, r := c.next()
			id, got := r.i32(), r.str()
			r.uuid()
			switch {
			case h.proc == procEventPoolRefresh && id == refresh:
				got += " refreshed"
			case h.proc == procEventPoolLifecycle && id == lifecycle:
				got += map[int32]string{eventDefined: "+", eventUndefined: "-", eventStarted: " started", eventActive(false): " stopped"}[r.i32()]
				r.i32()
			default:
				t.Fatalf("%s: %+v callback %d", what, h, id)
			}
			if h.kind != kindMessage || got != w || r.err != nil || len(r.b) != 0 {
				t.Fatalf("%s: %q, want %q (%v)", what, got, w, r.err)
			}
		}
	}
	d.DiskKiB, d.DiskUsedKiB = 20<<20, 5<<20
	update("first reading", "worker started", "worker refreshed")
	for range 3 { // too little to show, until it adds up
		d.DiskUsedKiB += toldStep / 4
		update("small change")
	}
	d.DiskUsedKiB += toldStep / 4
	update("change", "worker refreshed")
	d.Name = "renamed"
	update("rename", "worker-", "renamed+")
	d.DiskKiB = 0
	update("machine lost", "renamed stopped")
	d.DiskKiB = 20 << 20
	update("machine back", "renamed started", "renamed refreshed")
	s.Update(nil)
	if _, r := c.next(); r.i32() != lifecycle || r.str() != "renamed" {
		t.Fatal("no event for a removed session")
	}
	c.call(procPoolEventDeregister, func(e *encoder) { e.i32(lifecycle) })
	s.Update([]Domain{d})
	if _, code, msg := c.call(procGetType, nil); code != 0 { // fails on an event before the reply
		t.Fatal(msg)
	}
}

// virt-manager handles each event in its user interface, so those of many machines must not arrive at once.
func TestEventsOfTwoDomainsAreSpaced(t *testing.T) {
	a, b := worker(Paused), worker(Paused)
	b.Name, b.UUID = "second", UUID{2}
	s := &Server{}
	s.Update([]Domain{a, b})
	c := serve(t, s)
	for _, proc := range []int32{procDomainEventRegister, procPoolEventRegister} {
		if r, _, msg := c.call(proc, func(e *encoder) { e.i32(eventIDLifecycle); e.flag(false) }); r == nil {
			t.Fatal(msg)
		}
	}
	a.State, a.DiskKiB, b.State = Running, 1, Running
	start := time.Now()
	s.Update([]Domain{a, b})
	for _, want := range []struct {
		proc int32
		name string
	}{{procEventLifecycle, "worker"}, {procEventPoolLifecycle, "worker"}, {procEventLifecycle, "second"}} {
		h, r := c.next()
		r.i32()
		if name := r.str(); h.proc != want.proc || name != want.name {
			t.Fatalf("event %d of %q, want %d of %q", h.proc, name, want.proc, want.name)
		}
	}
	if d := time.Since(start); d < eventPause {
		t.Errorf("the events of two domains came within %v", d)
	}
}

// virt-manager drops an event that arrives between its reading of a description and its listing of the object.
func TestDroppedEventIsRepeated(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := worker(Running)
		s := &Server{queued: make(chan struct{}, 1)}
		s.Update([]Domain{d})
		c := newClient(s, nil)
		s.clients = map[*client]struct{}{c: {}}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go s.deliver(ctx)
		list := func() {
			t.Helper()
			for _, proc := range []int32{procListAllDomains, procListAllNetworks, procListAllPools} {
				var args, reply encoder
				args.i32(1)
				args.u32(0)
				s.mu.Lock()
				err := c.call(header{prog: program, vers: 1, proc: proc}, &decoder{b: args.b}, &reply)
				s.mu.Unlock()
				if err != nil {
					t.Fatal(err)
				}
			}
		}
		read := func() {
			t.Helper()
			for _, proc := range []int32{procDomainGetXMLDesc, procNetworkGetXMLDesc, procStoragePoolGetXMLDesc} {
				var args, reply encoder
				if domainArg(d.UUID)(&args); proc != procDomainGetXMLDesc {
					args = encoder{}
					args.object(&domain{Domain: d})
				}
				args.u32(0)
				s.mu.Lock()
				err := c.call(header{prog: program, vers: 1, proc: proc}, &decoder{b: args.b}, &reply)
				s.mu.Unlock()
				if err != nil {
					t.Fatal(err)
				}
			}
		}
		events := func(after time.Duration) (n int) {
			time.Sleep(after)
			synctest.Wait()
			for len(c.out) > 0 {
				<-c.out
				n++
			}
			return n
		}
		change := func() {
			d.CPUs++
			d.DiskKiB += toldStep
			d.MAC = fmt.Sprintf("52:54:00:00:00:%02d", d.CPUs)
			s.Update([]Domain{d})
		}

		read()
		change()
		if n := events(time.Hour); n != 0 {
			t.Fatalf("%d events without a callback", n)
		}
		for _, proc := range []int32{procEventLifecycle, procEventPoolRefresh, procEventNetworkLifecycle} {
			c.callbacks[proc] = []int32{1}
		}
		change()
		if n := events(reminderFirst / 2); n != 3 {
			t.Fatalf("%d events, want 3", n)
		}
		if n := events(reminderFirst + 4*eventPause); n != 3 {
			t.Errorf("%d repeated events, want 3", n)
		}
		read()
		if n := events(time.Hour); n != 0 {
			t.Errorf("%d events about descriptions that were read again", n)
		}
		change()
		events(0)
		list()
		read() // for a copy that virt-manager drops
		if n := events(reminderFirst + 4*eventPause); n != 3 {
			t.Errorf("%d repeated events after a listing, want 3", n)
		}
		read()
		if n := events(time.Hour); n != 0 {
			t.Errorf("%d events about descriptions that were read again", n)
		}
		change()
		if n := events(time.Hour); n <= 6 || n > 30 || len(c.unread) != 0 {
			t.Errorf("%d events for a client that never reads again, %d still waiting", n, len(c.unread))
		}
		read()
		s.Update(nil)
		if n := events(time.Hour); n != 2 || len(c.knows) != 1 { // the pool has no callback for its removal
			t.Errorf("%d events about a removed session, %d descriptions known", n, len(c.knows))
		}
	})
}

func TestQueuedEventIsNotRepeated(t *testing.T) {
	s := &Server{clients: map[*client]struct{}{{}: {}}} // nothing delivers
	d := worker(Running)
	s.Update([]Domain{d})
	s.events = nil
	for i := range 5 {
		d.CPUs = uint32(i + 2)
		s.Update([]Domain{d})
	}
	if len(s.events) != 1 {
		t.Errorf("%d events queued for one change of the hardware after another", len(s.events))
	}
	for _, st := range []State{Shutoff, Running} {
		d.State = st
		s.Update([]Domain{d})
	}
	if n := len(s.events); n != 3 || s.events[2].values[0] != eventStarted {
		t.Errorf("%d events, the last has to be the current state", n)
	}
}

func TestNetworks(t *testing.T) {
	d, none := worker(Running), worker(Running)
	none.Name, none.UUID = "none", UUID{2}
	s := &Server{}
	s.Update([]Domain{d, none})
	c := serve(t, s)
	r, _, msg := c.call(procNetworkEventRegister, func(e *encoder) { e.i32(eventIDLifecycle); e.flag(false) })
	if r == nil {
		t.Fatal(msg)
	}
	cb := r.i32()
	expect := func(what string, want int32) {
		t.Helper()
		s.Update([]Domain{d, none})
		h, r := c.next()
		if id, name, _, kind, _ := r.i32(), r.str(), r.uuid(), r.i32(), r.i32(); h.proc != procEventNetworkLifecycle || id != cb || name != "worker" || kind != want || r.err != nil || len(r.b) != 0 {
			t.Fatalf("%s: %+v callback %d, %q event %d", what, h, id, name, kind)
		}
	}
	d.NIC, d.MAC, d.IPv4 = "eth0", "52:54:00:00:00:01", netip.MustParsePrefix("10.0.0.5/24")
	expect("first reading", eventStarted)
	d.IPv6 = netip.MustParsePrefix("2001:db8::5/64")
	expect("new address", eventDefined)

	for flags, want := range map[uint32][]string{0: {"worker", "none"}, 1: {"none"}, 2: {"worker"}, 3: {"worker", "none"}} {
		r, _, msg = c.call(procListAllNetworks, func(e *encoder) { e.i32(1); e.u32(flags) })
		if r == nil {
			t.Fatal(msg)
		}
		var got []string
		for range r.u32() {
			got = append(got, r.str())
			r.uuid()
		}
		if !slices.Equal(got, want) || r.u32() != uint32(len(want)) || r.err != nil {
			t.Fatalf("flags %d: networks %q, want %q", flags, got, want)
		}
	}
	if r, _, msg = c.call(procNumOfNetworks, nil); r == nil || r.u32() != 1 {
		t.Fatalf("not one network, %s", msg)
	}
	if r, _, msg = c.call(procListNetworks, func(e *encoder) { e.i32(9) }); r == nil || r.u32() != 1 || r.str() != "worker" {
		t.Fatalf("network not listed, %s", msg)
	}
	r, _, msg = c.call(procNetworkGetXMLDesc, func(e *encoder) { poolArg(d.UUID)(e); e.u32(0) })
	if r == nil {
		t.Fatal(msg)
	}
	var x networkXML
	if err := xml.Unmarshal([]byte(r.str()), &x); err != nil {
		t.Fatal(err)
	}
	if x.Bridge.Name != "eth0" || len(x.IPs) != 2 || x.IPs[0] != (ipXML{"ipv4", "10.0.0.5", 24}) || x.IPs[1] != (ipXML{"ipv6", "2001:db8::5", 64}) {
		t.Fatalf("%+v", x)
	}
	for id, want := range map[UUID]bool{d.UUID: true, none.UUID: false} {
		if r, _, msg = c.call(procNetworkIsActive, poolArg(id)); r == nil || r.i32() != 0 != want {
			t.Errorf("network %v is not active=%v %s", id, want, msg)
		}
	}
	if _, code, _ := c.call(procNetworkIsActive, poolArg(UUID{9})); code != errNoNetwork {
		t.Errorf("unknown network: code %d", code)
	}
	d.MAC = ""
	expect("machine lost", eventActive(false))
}

func TestDescriptionHasTheHardware(t *testing.T) {
	d := worker(Running)
	d.CPUModel, d.OS, d.Emulator, d.Firmware = "AMD EPYC <x>", "http://ubuntu.com/ubuntu/24.04", "Firecracker", "efi"
	d.NIC, d.NICModel, d.MAC, d.IPv4 = "eth0", "virtio", "52:54:00:00:00:01", netip.MustParsePrefix("10.0.0.5/24")
	d.TailscaleIPv4 = netip.MustParsePrefix("100.64.1.2/32")
	s := &Server{}
	s.Update([]Domain{d})
	c := serve(t, s)
	r, _, msg := c.call(procDomainGetXMLDesc, func(e *encoder) { domainArg(d.UUID)(e); e.u32(0) })
	if r == nil {
		t.Fatal(msg)
	}
	desc := r.str()
	var x domainXML
	if err := xml.Unmarshal([]byte(desc), &x); err != nil {
		t.Fatal(err)
	}
	if len(x.Devices.Interfaces) != 2 || x.CPU == nil || x.CPU.Model != d.CPUModel || x.Devices.Emulator != "Firecracker" || x.OS.Firmware != "efi" || x.Devices.Disk != nil {
		t.Fatalf("%+v", x)
	}
	n0, n1 := x.Devices.Interfaces[0], x.Devices.Interfaces[1]
	if n0.MAC.Address != d.MAC || n0.Source.Network != "worker" || n0.Source.Bridge != "eth0" || n0.Model == nil || n0.Model.Type != "virtio" {
		t.Fatalf("primary nic: %+v", n0)
	}
	if n1.MAC.Address != d.tailscaleMAC() || n1.Target.Dev != "tailscale0" || n1.Source.Bridge != "tailscale0" {
		t.Fatalf("tailscale nic: %+v", n1)
	}
	if !strings.Contains(desc, `<libosinfo:libosinfo xmlns:libosinfo="http://libosinfo.org/xmlns/libvirt/domain/1.0">`) || !strings.Contains(desc, `<libosinfo:os id="http://ubuntu.com/ubuntu/24.04">`) {
		t.Fatal(desc)
	}
	r, _, msg = c.call(procDomainInterfaceAddresses, func(e *encoder) { domainArg(d.UUID)(e); e.u32(2); e.u32(0) })
	if r == nil {
		t.Fatal(msg)
	}
	if n := r.u32(); n != 2 {
		t.Fatalf("interfaces = %d, want 2", n)
	}
	if name, _, mac, addrs, kind, addr, bits := r.str(), r.u32(), r.str(), r.u32(), r.i32(), r.str(), r.u32(); name != "eth0" ||
		mac != d.MAC || addrs != 1 || kind != 0 || addr != "10.0.0.5" || bits != 24 {
		t.Fatalf("iface 0: %q %q, %d addrs, %d %q/%d", name, mac, addrs, kind, addr, bits)
	}
	if name, _, mac, addrs, kind, addr, bits := r.str(), r.u32(), r.str(), r.u32(), r.i32(), r.str(), r.u32(); name != "tailscale0" ||
		mac != d.tailscaleMAC() || addrs != 1 || kind != 0 || addr != "100.64.1.2" || bits != 32 || r.err != nil || len(r.b) != 0 {
		t.Fatalf("iface 1: %q %q, %d addrs, %d %q/%d, %v", name, mac, addrs, kind, addr, bits, r.err)
	}
	if _, code, _ := c.call(procDomainInterfaceStats, func(e *encoder) { domainArg(d.UUID)(e); e.str("tailscale0") }); code != 0 {
		t.Fatalf("tailscale0 interfaceStats: code=%d", code)
	}
	for _, proc := range []int32{procDomainGetAutostart, procSnapshotNum, procListAllSnapshots} {
		if _, code, _ := c.call(proc, domainArg(d.UUID)); code != errNoSupport {
			t.Errorf("proc %d: code = %d, want %d (errNoSupport)", proc, code, errNoSupport)
		}
	}
}

func TestCountersAdvanceSmoothly(t *testing.T) {
	at := time.Unix(1000, 0)
	d := worker(Running)
	s := &Server{Now: func() time.Time { return at }}
	d.Sample = Sample{At: at, CPUTime: 100 * time.Second, RxBytes: 1000}
	s.Update([]Domain{d})
	d.Sample = Sample{At: at.Add(10 * time.Second), CPUTime: 110 * time.Second, RxBytes: 3000}
	s.Update([]Domain{d})
	for after, want := range map[time.Duration]Sample{
		10 * time.Second: {CPUTime: 100 * time.Second, RxBytes: 1000},
		15 * time.Second: {CPUTime: 105 * time.Second, RxBytes: 2000},
		99 * time.Second: {CPUTime: 110 * time.Second, RxBytes: 3000},
	} {
		if got := s.domains[0].at(at.Add(after)); got.CPUTime != want.CPUTime || got.RxBytes != want.RxBytes {
			t.Errorf("after %s: %+v, want %+v", after, got, want)
		}
	}
	d.Sample = Sample{At: at.Add(20 * time.Second), CPUTime: time.Second} // a reboot
	s.Update([]Domain{d})
	if got := s.domains[0].at(at.Add(21 * time.Second)); got.CPUTime != time.Second {
		t.Errorf("after a reboot: %+v", got)
	}
}

// SetSample and Update can come in any order, since the readings behind them do not wait for each other.
func TestSetSample(t *testing.T) {
	at := func(sec int64) Sample {
		if sec == 0 {
			return Sample{}
		}
		return Sample{At: time.Unix(sec, 0), RxBytes: uint64(sec)}
	}
	s := &Server{}
	id := UUID{1}
	update := func(sec int64) { s.Update([]Domain{{Name: "a", UUID: id, Sample: at(sec)}}) }
	update(1)
	for i, c := range []struct {
		set        func(sec int64)
		sec        int64
		last, prev int64
	}{
		{func(sec int64) { s.SetSample(id, at(sec)) }, 2, 2, 1},
		{func(sec int64) { s.SetSample(id, at(sec)) }, 3, 3, 2},
		{update, 2, 3, 2}, // late
		{update, 3, 3, 2},
		{update, 4, 4, 3},
		{func(sec int64) { s.SetSample(UUID{2}, at(sec)) }, 5, 4, 3},
		{update, 0, 0, 4}, // lost
		{func(sec int64) { s.SetSample(id, at(sec)) }, 6, 6, 0},
	} {
		c.set(c.sec)
		if d := s.domains[0]; d.Sample != at(c.last) || d.prev != at(c.prev) {
			t.Errorf("%d: %+v after %+v", i, d.Sample, d.prev)
		}
	}
}

func TestConsoleStream(t *testing.T) {
	s := &Server{Console: func(_ context.Context, id UUID, in io.Reader, out io.Writer) error {
		if id != (UUID{1}) {
			return errors.New("wrong machine")
		}
		b := make([]byte, 5)
		if _, err := io.ReadFull(in, b); err != nil {
			return err
		}
		if _, err := out.Write([]byte(strings.Repeat("x", 3*streamChunk))); err != nil {
			return err
		}
		return errors.New("got " + string(b))
	}}
	s.Update([]Domain{worker(Running)})
	c := serve(t, s)
	open := func() header {
		t.Helper()
		if _, code, msg := c.call(procDomainOpenConsole, func(e *encoder) { domainArg(UUID{1})(e); e.flag(false); e.u32(0) }); code != 0 {
			t.Fatal(msg)
		}
		return header{prog: program, vers: 1, proc: procDomainOpenConsole, kind: kindStream, serial: c.serial, status: statusContinue}
	}
	h := open()
	c.send(h, []byte("he"))
	c.send(h, []byte("llo"))
	var out strings.Builder
	for {
		r, d := c.next()
		if r != h {
			t.Fatalf("stream packet %+v, want %+v", r, h)
		}
		if len(d.b) == 0 {
			break
		}
		out.Write(d.b)
	}
	if got := out.String(); strings.Count(got, "x") != 3*streamChunk || !strings.HasSuffix(got, "sortie: got hello\r\n") {
		t.Fatalf("%d bytes ending in %q", len(got), got[max(0, len(got)-40):])
	}
	for _, status := range []uint32{statusOK, statusError} { // a finish, then an abort of a running console
		h.status = status
		c.send(h, nil)
		if r, d := c.next(); r.serial != h.serial || r.status != statusOK || len(d.b) != 0 {
			t.Fatalf("end of stream: %+v", r)
		}
		h = open()
	}
}

func TestStuckConsoleInputEndsTheConsole(t *testing.T) {
	ended := make(chan struct{})
	s := &Server{Console: func(ctx context.Context, _ UUID, _ io.Reader, _ io.Writer) error {
		<-ctx.Done()
		close(ended)
		return ctx.Err()
	}}
	s.Update([]Domain{worker(Running)})
	c := serve(t, s)
	c.call(procDomainOpenConsole, func(e *encoder) { domainArg(UUID{1})(e); e.flag(false); e.u32(0) })
	h := header{prog: program, vers: 1, proc: procDomainOpenConsole, kind: kindStream, serial: c.serial, status: statusContinue}
	for range maxInput + 1 {
		c.send(h, []byte("x"))
	}
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("console still open")
	}
}

func TestOversizedMessageEndsTheConnection(t *testing.T) {
	c := serve(t, &Server{})
	if _, err := c.conn.Write([]byte{0xff, 0xff, 0xff, 0xff}); err != nil {
		t.Fatal(err)
	}
	if n, err := c.conn.Read(make([]byte, 1)); err == nil {
		t.Fatalf("read %d bytes", n)
	}
}

func FuzzCall(f *testing.F) {
	var e encoder
	domainArg(UUID{1})(&e)
	e.u32(0)
	for _, proc := range []int32{
		procDomainGetXMLDesc, procGetAllDomainStats, procListAllDomains, procLookupByName,
		procStoragePoolGetXMLDesc, procStorageVolGetXMLDesc, procStorageVolDelete, procDomainInterfaceAddresses,
		procDomainCreateWithFlags, procDomainShutdownFlags, procDomainDestroyFlags, procDomainReboot, procDomainReset,
		procDomainSuspend, procDomainResume, procDomainPMSuspendForDuration, procDomainPMWakeup,
		procDomainUndefine, procDomainUndefineFlags, procDomainRename, procDomainScreenshot,
		procDomainDefineXML, procDomainDefineXMLFlags, procDomainSetMetadata, procDomainGetMetadata,
		procDomainMemoryStats, procDomainBlockStats, procDomainBlockStatsFlags, procDomainGetBlockInfo,
		procDomainInterfaceStats, procDomainGetVcpusFlags, procDomainGetHostname, procDomainGetFSInfo,
		procDomainGetGuestInfo, procDomainGetControlInfo, procDomainGetJobInfo, procDomainGetJobStats,
		procDomainGetTime, procNetworkGetDHCPLeases, procConnectGetDomainCapabilities,
	} {
		f.Add(proc, e.b)
	}
	f.Fuzz(func(t *testing.T, proc int32, args []byte) {
		if runtime.GOOS == "windows" {
			t.Skip("no display descriptors")
		}
		s := &Server{}
		d := worker(Running)
		d.DiskKiB, d.MAC, d.IPv4 = 9, "52:54:00:00:00:01", netip.MustParsePrefix("10.0.0.5/24")
		s.Update([]Domain{d})
		c := newClient(s, nil)
		var out encoder
		_ = c.call(header{prog: program, vers: 1, proc: proc}, &decoder{b: args}, &out)
		if len(out.b)%4 != 0 {
			t.Fatalf("procedure %d: reply of %d bytes is not aligned", proc, len(out.b))
		}
	})
}

// poolArg also encodes a network.
func poolArg(id UUID) func(*encoder) {
	return func(e *encoder) {
		e.str("x")
		e.b = append(e.b, id[:]...)
	}
}

func TestStoragePoolReportsDisk(t *testing.T) {
	disk := worker(Running)
	disk.DiskKiB, disk.DiskUsedKiB, disk.DiskDevice, disk.DiskFormat = 20000, 5000, "/dev/vda1", "ext4"
	none := worker(Running)
	none.Name, none.UUID = "none", UUID{2} // never read, so its pool is inactive
	s := &Server{}
	s.Update([]Domain{disk, none})
	c := serve(t, s)

	r, _, msg := c.call(procListAllPools, func(e *encoder) { e.i32(1); e.u32(2) })
	if r == nil {
		t.Fatal(msg)
	}
	if n := r.u32(); n != 1 {
		t.Fatalf("listed %d active pools, want 1", n)
	}
	if name, id := r.str(), r.uuid(); name != "worker" || id != (UUID{1}) {
		t.Fatalf("pool %q %v", name, id)
	}

	r, _, msg = c.call(procStoragePoolGetInfo, poolArg(UUID{1}))
	if r == nil {
		t.Fatal(msg)
	}
	if state, cap, alloc, avail := r.u32(), r.u64(), r.u64(), r.u64(); state != 2 || cap != 20000*1024 || alloc != 5000*1024 || avail != 15000*1024 {
		t.Fatalf("info state=%d cap=%d alloc=%d avail=%d", state, cap, alloc, avail)
	}

	r, _, msg = c.call(procStoragePoolGetXMLDesc, func(e *encoder) { poolArg(UUID{1})(e); e.u32(0) })
	if r == nil {
		t.Fatal(msg)
	}
	var x poolXML
	if err := xml.Unmarshal([]byte(r.str()), &x); err != nil {
		t.Fatal(err)
	}
	if x.Type != "dir" || x.Name != "worker" || x.Capacity.Value != 20000*1024 || x.Available.Value != 15000*1024 || x.Target.Path != "/" {
		t.Fatalf("pool xml %+v", x)
	}

	r, _, msg = c.call(procStoragePoolListAllVolumes, func(e *encoder) { poolArg(UUID{1})(e); e.i32(1); e.u32(0) })
	if r == nil {
		t.Fatal(msg)
	}
	if n, pool, name, key := r.u32(), r.str(), r.str(), r.str(); n != 1 || pool != "worker" || name != "vda1" || key != "worker:/dev/vda1" {
		t.Fatalf("%d volumes, %q %q %q", n, pool, name, key)
	}
	vol := func(e *encoder) { e.str("worker"); e.str("vda1"); e.str("worker:/dev/vda1") }
	r, _, msg = c.call(procStorageVolGetXMLDesc, func(e *encoder) { vol(e); e.u32(0) })
	if r == nil {
		t.Fatal(msg)
	}
	var v volXML
	if err := xml.Unmarshal([]byte(r.str()), &v); err != nil {
		t.Fatal(err)
	}
	r, _, msg = c.call(procDomainGetXMLDesc, func(e *encoder) { domainArg(UUID{1})(e); e.u32(0) })
	if r == nil {
		t.Fatal(msg)
	}
	var dom domainXML
	if err := xml.Unmarshal([]byte(r.str()), &dom); err != nil {
		t.Fatal(err)
	}
	// virt-manager shows a disk's size by looking its source up among the paths of all volumes.
	if k := dom.Devices.Disk; k == nil || k.Source.Dev != v.Target.Path || k.Target.Bus != "virtio" || v.Capacity.Value != 20000*1024 || v.Target.Format.Type != "ext4" {
		t.Fatalf("disk %+v of volume %+v", dom.Devices.Disk, v)
	}
	if _, code, _ := c.call(procStorageVolLookupByPath, func(e *encoder) { e.str("none:root") }); code != errNoStorageVol {
		t.Errorf("lookup of a volume without a size: code %d", code)
	}

	if r, _, msg = c.call(procStoragePoolGetInfo, poolArg(UUID{2})); r == nil || r.u32() != 0 || r.u64() != 0 {
		t.Errorf("the pool of an unread machine is not inactive %s", msg)
	}
	if _, code, _ := c.call(procStoragePoolListAllVolumes, func(e *encoder) { poolArg(UUID{2})(e); e.i32(1); e.u32(0) }); code != errInvalid {
		t.Errorf("volumes of an inactive pool: code %d", code)
	}
	if _, code, _ := c.call(procStoragePoolLookupByName, func(e *encoder) { e.str("missing") }); code != errNoStoragePool {
		t.Errorf("lookup of an unknown pool: code %d", code)
	}
}

func TestStoragePoolAvailableClampsUnderflow(t *testing.T) {
	disk := worker(Running)
	disk.DiskKiB, disk.DiskUsedKiB = 1000, 1500 // used exceeds capacity
	s := &Server{}
	s.Update([]Domain{disk})
	c := serve(t, s)

	r, _, msg := c.call(procStoragePoolGetInfo, poolArg(UUID{1}))
	if r == nil {
		t.Fatal(msg)
	}
	if state, capBytes, alloc, avail := r.u32(), r.u64(), r.u64(), r.u64(); state != 2 || capBytes != 1000*1024 || alloc != 1500*1024 || avail != 0 {
		t.Fatalf("info state=%d cap=%d alloc=%d avail=%d, want avail=0", state, capBytes, alloc, avail)
	}

	r, _, msg = c.call(procStoragePoolGetXMLDesc, func(e *encoder) { poolArg(UUID{1})(e); e.u32(0) })
	if r == nil {
		t.Fatal(msg)
	}
	var x poolXML
	if err := xml.Unmarshal([]byte(r.str()), &x); err != nil {
		t.Fatal(err)
	}
	if x.Available.Value != 0 || x.Capacity.Value != 1000*1024 || x.Allocation.Value != 1500*1024 {
		t.Fatalf("pool xml %+v, want Available=0", x)
	}
}

func TestDeliverDoesNotSpinIdleAndWakesPromptly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := worker(Running)
		s := &Server{queued: make(chan struct{}, 1)}
		s.Update([]Domain{d})
		c := newClient(s, nil)
		c.callbacks[procEventLifecycle] = []int32{1}
		s.clients = map[*client]struct{}{c: {}}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.deliver(ctx)
		}()
		synctest.Wait()

		// Prime c.knows so the subsequent update schedules a reminder.
		s.mu.Lock()
		c.described(procDomainGetXMLDesc, d.UUID)
		s.mu.Unlock()
		synctest.Wait()

		// No events or reminders: cancel must stop deliver promptly even while s.mu
		// is held across many reminderFirst intervals (proving no idle timer fired).
		s.mu.Lock()
		time.Sleep(10 * reminderFirst)
		cancel()
		synctest.Wait()
		select {
		case <-done:
		default:
			s.mu.Unlock()
			t.Fatal("deliver woke on an idle timer while no reminders were pending")
		}
		s.mu.Unlock()

		// Restart deliver to verify prompt event wakeup and timer disarm on described.
		ctx, cancel = context.WithCancel(t.Context())
		done = make(chan struct{})
		go func() {
			defer close(done)
			s.deliver(ctx)
		}()
		synctest.Wait()

		d.CPUs++
		s.Update([]Domain{d})
		synctest.Wait()
		if got := len(c.out); got != 1 {
			t.Fatalf("got %d delivered events immediately, want 1", got)
		}
		<-c.out

		// Clear the last unread reminder after eventPause; deliver must disarm its timer.
		time.Sleep(eventPause)
		synctest.Wait()
		s.mu.Lock()
		c.described(procDomainGetXMLDesc, d.UUID)
		s.mu.Unlock()
		synctest.Wait()

		s.mu.Lock()
		time.Sleep(10 * reminderFirst)
		cancel()
		synctest.Wait()
		select {
		case <-done:
		default:
			s.mu.Unlock()
			t.Fatal("deliver kept a reminder timer armed after unread cleared")
		}
		s.mu.Unlock()
	})
}

func TestEventQueueCompactionAndDedup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const n = 10
		ds := make([]Domain, n)
		for i := range ds {
			ds[i] = worker(Running)
			ds[i].Name = fmt.Sprintf("w%d", i)
			ds[i].UUID = UUID{byte(i + 1)}
		}
		s := &Server{queued: make(chan struct{}, 1)}
		s.Update(ds)
		c := newClient(s, nil)
		c.callbacks[procEventLifecycle] = []int32{1}
		s.clients = map[*client]struct{}{c: {}}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go s.deliver(ctx)

		for i := range ds {
			ds[i].CPUs++
		}
		// Duplicate updates before delivery must coalesce to one event per domain.
		s.Update(ds)
		s.Update(ds)
		time.Sleep(time.Duration(n+2) * eventPause)
		synctest.Wait()
		if got := len(c.out); got != n {
			t.Fatalf("got %d events for %d domains, want %d", got, n, n)
		}
		s.mu.Lock()
		if len(s.events) != 0 || s.eventHead != 0 || len(s.lastEvent) != 0 {
			t.Fatalf("queue not empty after drain: len=%d head=%d lastEvent=%d", len(s.events), s.eventHead, len(s.lastEvent))
		}
		s.mu.Unlock()

		// After draining, the same transition must be queued again.
		for i := range ds {
			ds[i].CPUs++
		}
		s.Update(ds)
		time.Sleep(time.Duration(n+2) * eventPause)
		synctest.Wait()
		if got := len(c.out); got != 2*n {
			t.Fatalf("got %d total events after second batch, want %d", got, 2*n)
		}
	})
}

func TestDomainLifecycleActions(t *testing.T) {
	dom := worker(Running)
	dom.DiskKiB, dom.DiskDevice = 20000, "/dev/vda1"
	var log []string
	var s *Server
	s = &Server{
		Start: func(_ context.Context, id UUID) error {
			log = append(log, "start")
			dom.State = Running
			s.Update([]Domain{dom})
			return nil
		},
		Stop: func(_ context.Context, id UUID, force bool) error {
			log = append(log, fmt.Sprintf("stop:%t", force))
			dom.State = Shutoff
			s.Update([]Domain{dom})
			return nil
		},
		Reboot: func(_ context.Context, id UUID, force bool) error {
			log = append(log, fmt.Sprintf("reboot:%t", force))
			return nil
		},
		Suspend: func(_ context.Context, id UUID) error {
			log = append(log, "suspend")
			dom.State = Paused
			s.Update([]Domain{dom})
			return nil
		},
		Resume: func(_ context.Context, id UUID) error {
			log = append(log, "resume")
			dom.State = Running
			s.Update([]Domain{dom})
			return nil
		},
		Rename: func(_ context.Context, id UUID, name string) error {
			log = append(log, "rename:"+name)
			dom.Name = name
			s.Update([]Domain{dom})
			return nil
		},
		Delete: func(_ context.Context, id UUID) error {
			log = append(log, "delete")
			s.Update(nil)
			return nil
		},
	}
	s.Update([]Domain{dom})
	c := serve(t, s)

	// Precondition errors on Running domain.
	for _, proc := range []int32{procDomainCreate, procDomainCreateWithFlags, procDomainResume} {
		if _, code, msg := c.call(proc, func(e *encoder) { domainArg(dom.UUID)(e); e.u32(0) }); code != errInvalid {
			t.Errorf("proc %d on Running: code=%d msg=%q, want errInvalid", proc, code, msg)
		}
	}
	if _, code, _ := c.call(procDomainRename, func(e *encoder) { domainArg(dom.UUID)(e); e.optStr(""); e.u32(0) }); code != errInvalid {
		t.Errorf("empty rename: code=%d, want errInvalid", code)
	}
	vol := func(e *encoder) { e.str(dom.Name); e.str("vda1"); e.str(dom.Name + ":/dev/vda1"); e.u32(0) }
	if _, code, _ := c.call(procStorageVolDelete, vol); code != errInvalid {
		t.Errorf("storage vol delete on active domain: code=%d, want errInvalid", code)
	}

	// Suspend -> Resume -> Reboot -> Reset -> Shutdown -> CreateWithFlags -> Destroy -> VolDelete -> Rename -> UndefineFlags.
	if _, code, msg := c.call(procDomainSuspend, domainArg(dom.UUID)); code != 0 {
		t.Fatalf("suspend: %d %q", code, msg)
	}
	if _, code, _ := c.call(procDomainSuspend, domainArg(dom.UUID)); code != errInvalid {
		t.Errorf("suspend while paused: code=%d, want errInvalid", code)
	}
	if _, code, msg := c.call(procDomainResume, domainArg(dom.UUID)); code != 0 {
		t.Fatalf("resume: %d %q", code, msg)
	}
	if _, code, msg := c.call(procDomainReboot, func(e *encoder) { domainArg(dom.UUID)(e); e.u32(0) }); code != 0 {
		t.Fatalf("reboot: %d %q", code, msg)
	}
	if _, code, msg := c.call(procDomainReset, func(e *encoder) { domainArg(dom.UUID)(e); e.u32(0) }); code != 0 {
		t.Fatalf("reset: %d %q", code, msg)
	}
	if _, code, msg := c.call(procDomainShutdownFlags, func(e *encoder) { domainArg(dom.UUID)(e); e.u32(0) }); code != 0 {
		t.Fatalf("shutdownFlags: %d %q", code, msg)
	}
	for _, proc := range []int32{procDomainShutdown, procDomainDestroy, procDomainReboot, procDomainReset, procDomainSuspend, procDomainResume} {
		if _, code, _ := c.call(proc, func(e *encoder) { domainArg(dom.UUID)(e); e.u32(0) }); code != errInvalid {
			t.Errorf("proc %d on Shutoff: code=%d, want errInvalid", proc, code)
		}
	}
	// CreateWithFlags returns the newly active domain with positive ID.
	r, code, msg := c.call(procDomainCreateWithFlags, func(e *encoder) { domainArg(dom.UUID)(e); e.u32(0) })
	if code != 0 {
		t.Fatalf("createWithFlags: %d %q", code, msg)
	}
	if name, u, id := r.str(), r.uuid(), r.i32(); name != "worker" || u != dom.UUID || id <= 0 || r.err != nil {
		t.Fatalf("createWithFlags reply: %q %v id=%d err=%v", name, u, id, r.err)
	}
	if _, code, msg := c.call(procDomainDestroy, domainArg(dom.UUID)); code != 0 {
		t.Fatalf("destroy: %d %q", code, msg)
	}
	if _, code, msg := c.call(procStorageVolDelete, vol); code != 0 {
		t.Fatalf("storage vol delete on shutoff domain: %d %q", code, msg)
	}
	r, code, msg = c.call(procDomainRename, func(e *encoder) { domainArg(dom.UUID)(e); e.optStr("renamed"); e.u32(0) })
	if code != 0 || r.i32() != 0 || r.err != nil {
		t.Fatalf("rename: code=%d msg=%q err=%v", code, msg, r.err)
	}
	if _, code, msg := c.call(procDomainUndefineFlags, func(e *encoder) { domainArg(dom.UUID)(e); e.u32(3) }); code != 0 {
		t.Fatalf("undefineFlags: %d %q", code, msg)
	}
	want := []string{"suspend", "resume", "reboot:false", "reboot:true", "stop:false", "start", "stop:true", "rename:renamed", "delete"}
	if !slices.Equal(log, want) {
		t.Fatalf("actions = %v, want %v", log, want)
	}
}

func TestActionsRunAsynchronouslyAndAreBounded(t *testing.T) {
	started := make(chan struct{}, maxActions+1)
	release := make(chan struct{})
	s := &Server{
		Reboot: func(_ context.Context, _ UUID, _ bool) error {
			started <- struct{}{}
			<-release
			return errors.New("boom")
		},
	}
	s.Update([]Domain{worker(Running)})
	c := serve(t, s)

	// Start maxActions concurrent reboots; the client must remain responsive to other RPCs.
	for range maxActions {
		c.serial++
		var e encoder
		domainArg(UUID{1})(&e)
		e.u32(0)
		c.send(header{prog: program, vers: 1, proc: procDomainReboot, serial: c.serial}, e.b)
	}
	for range maxActions {
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("actions did not start concurrently")
		}
	}
	// A synchronous read RPC must finish while all action slots are occupied.
	if r, code, msg := c.call(procGetType, nil); code != 0 || r.str() != "QEMU" {
		t.Fatalf("GetType while actions blocked: code=%d msg=%q", code, msg)
	}
	// One more action exceeds maxActions.
	if _, code, msg := c.call(procDomainReboot, func(e *encoder) { domainArg(UUID{1})(e); e.u32(0) }); code != errInvalid || !strings.Contains(msg, "too many") {
		t.Fatalf("overflow action: code=%d msg=%q", code, msg)
	}
	close(release)
	for range maxActions {
		h, d := c.next()
		if h.proc != procDomainReboot || h.status != statusError {
			t.Fatalf("expected error reply for reboot, got %+v", h)
		}
		d.i32()
		d.i32()
		d.u32()
		if msg := d.str(); msg != "boom" {
			t.Fatalf("error msg = %q, want boom", msg)
		}
	}
}

func TestScreenshotStream(t *testing.T) {
	payload := append([]byte("\x89PNG\r\n\x1a\n"), []byte(strings.Repeat("a", 2*streamChunk+17))...)
	var failErr error
	s := &Server{
		Screenshot: func(_ context.Context, id UUID) ([]byte, string, error) {
			if id != (UUID{1}) {
				return nil, "", errors.New("wrong domain")
			}
			if failErr != nil {
				return nil, "", failErr
			}
			return payload, "image/png", nil
		},
	}
	d := worker(Running)
	d.VNC = 5901
	s.Update([]Domain{d})
	c := serve(t, s)

	// Invalid screen number.
	if _, code, _ := c.call(procDomainScreenshot, func(e *encoder) { domainArg(UUID{1})(e); e.u32(1); e.u32(0) }); code != errInvalid {
		t.Fatalf("screen=1: code=%d, want errInvalid", code)
	}
	// Callback error returns RPC error and does not leak stream slot.
	failErr = errors.New("vnc failed")
	if _, code, msg := c.call(procDomainScreenshot, func(e *encoder) { domainArg(UUID{1})(e); e.u32(0); e.u32(0) }); code == 0 || !strings.Contains(msg, "vnc failed") {
		t.Fatalf("failed screenshot: code=%d msg=%q", code, msg)
	}
	failErr = nil

	// Successful screenshot: reply carries MIME, followed by stream chunks and EOF.
	r, code, msg := c.call(procDomainScreenshot, func(e *encoder) { domainArg(UUID{1})(e); e.u32(0); e.u32(0) })
	if code != 0 || r.optStr() != "image/png" || r.err != nil {
		t.Fatalf("screenshot reply: code=%d msg=%q err=%v", code, msg, r.err)
	}
	sh := header{prog: program, vers: 1, proc: procDomainScreenshot, kind: kindStream, serial: c.serial, status: statusContinue}
	var got []byte
	for {
		h, rd := c.next()
		if h != sh {
			t.Fatalf("stream packet %+v, want %+v", h, sh)
		}
		if len(rd.b) == 0 {
			break
		}
		got = append(got, rd.b...)
	}
	if !slices.Equal(got, payload) {
		t.Fatalf("screenshot got %d bytes, want %d", len(got), len(payload))
	}
	sh.status = statusOK
	c.send(sh, nil)
	if h, rd := c.next(); h.serial != sh.serial || h.status != statusOK || len(rd.b) != 0 {
		t.Fatalf("finish reply: %+v", h)
	}
}

func TestReadAndMonitorRPCs(t *testing.T) {
	at := time.Unix(1700000000, 123456)
	d := worker(Running)
	d.Title = "worker (shell)"
	d.Description = "Backend: grok"
	d.GuestHostname = "vm-guest"
	d.OSName = "Ubuntu 24.04 LTS"
	d.KernelRelease = "6.8.0"
	d.Arch = "x86_64"
	d.OS = "http://ubuntu.com/ubuntu/24.04"
	d.DiskKiB, d.DiskUsedKiB, d.DiskDevice, d.DiskFormat = 20000, 5000, "/dev/vda1", "ext4"
	d.NIC, d.MAC, d.IPv4 = "eth0", "52:54:00:00:00:01", netip.MustParsePrefix("10.0.0.5/24")
	d.Sample = Sample{At: at, GuestTime: at, UsedKiB: 1024, CPUTime: time.Second, RxBytes: 111, TxBytes: 222, ReadBytes: 333, WriteBytes: 444}
	s := &Server{Now: func() time.Time { return at }}
	s.Update([]Domain{d})
	c := serve(t, s)

	// MemoryStats + SetMemoryStatsPeriod.
	if _, code, msg := c.call(procDomainSetMemoryStatsPeriod, func(e *encoder) { domainArg(d.UUID)(e); e.i32(5); e.u32(1) }); code != 0 {
		t.Fatalf("setMemoryStatsPeriod: %d %q", code, msg)
	}
	r, code, msg := c.call(procDomainMemoryStats, func(e *encoder) { domainArg(d.UUID)(e); e.u32(10); e.u32(0) })
	if code != 0 || r.u32() != 5 {
		t.Fatalf("memoryStats: code=%d msg=%q", code, msg)
	}

	// BlockStats + BlockStatsFlags (two-phase: nparams=0 then nparams=2).
	r, code, msg = c.call(procDomainBlockStats, func(e *encoder) { domainArg(d.UUID)(e); e.str("vda1") })
	if code != 0 {
		t.Fatalf("blockStats: %d %q", code, msg)
	}
	r.u64() // rd_req
	rdBytes := r.u64()
	r.u64() // wr_req
	wrBytes := r.u64()
	if rdBytes != 333 || wrBytes != 444 {
		t.Fatalf("blockStats bytes = (%d,%d), want (333,444)", rdBytes, wrBytes)
	}
	r, code, msg = c.call(procDomainBlockStatsFlags, func(e *encoder) { domainArg(d.UUID)(e); e.str("vda1"); e.i32(0); e.u32(0) })
	if code != 0 || r.u32() != 0 || r.i32() != 2 {
		t.Fatalf("blockStatsFlags(0): code=%d msg=%q", code, msg)
	}
	r, code, msg = c.call(procDomainBlockStatsFlags, func(e *encoder) { domainArg(d.UUID)(e); e.str(""); e.i32(2); e.u32(0) })
	if code != 0 || r.u32() != 2 {
		t.Fatalf("blockStatsFlags(2): code=%d msg=%q", code, msg)
	}
	if _, code, _ := c.call(procDomainBlockStats, func(e *encoder) { domainArg(d.UUID)(e); e.str("bogus") }); code != errInvalid {
		t.Errorf("unknown block dev: code=%d", code)
	}

	// GetBlockInfo.
	r, code, msg = c.call(procDomainGetBlockInfo, func(e *encoder) { domainArg(d.UUID)(e); e.str("vda1"); e.u32(0) })
	if code != 0 || r.u64() != 5000*1024 || r.u64() != 20000*1024 || r.u64() != 5000*1024 {
		t.Fatalf("getBlockInfo: code=%d msg=%q", code, msg)
	}

	// InterfaceStats.
	r, code, msg = c.call(procDomainInterfaceStats, func(e *encoder) { domainArg(d.UUID)(e); e.str("eth0") })
	if code != 0 || r.u64() != 111 {
		t.Fatalf("interfaceStats: code=%d msg=%q", code, msg)
	}

	// GetVcpusFlags, GetHostname, GetFSInfo, GetGuestInfo, GetControlInfo, GetJobInfo, GetJobStats, GetTime.
	if r, code, _ := c.call(procDomainGetVcpusFlags, func(e *encoder) { domainArg(d.UUID)(e); e.u32(0) }); code != 0 || r.i32() != 4 {
		t.Fatalf("getVcpusFlags: code=%d", code)
	}
	if r, code, _ := c.call(procDomainGetHostname, func(e *encoder) { domainArg(d.UUID)(e); e.u32(0) }); code != 0 || r.str() != "vm-guest" {
		t.Fatalf("getHostname: code=%d", code)
	}
	if r, code, _ := c.call(procDomainGetFSInfo, func(e *encoder) { domainArg(d.UUID)(e); e.u32(0) }); code != 0 || r.u32() != 1 || r.str() != "/" || r.str() != "/dev/vda1" || r.str() != "ext4" {
		t.Fatalf("getFSInfo: code=%d", code)
	}
	if r, code, _ := c.call(procDomainGetGuestInfo, func(e *encoder) { domainArg(d.UUID)(e); e.u32(guestInfoHostname); e.u32(0) }); code != 0 || r.u32() != 1 || r.str() != "hostname" || r.i32() != paramString || r.str() != "vm-guest" {
		t.Fatalf("getGuestInfo: code=%d", code)
	}
	if r, code, _ := c.call(procDomainGetControlInfo, func(e *encoder) { domainArg(d.UUID)(e); e.u32(0) }); code != 0 || r.u32() != 0 {
		t.Fatalf("getControlInfo: code=%d", code)
	}
	if r, code, _ := c.call(procDomainGetJobInfo, domainArg(d.UUID)); code != 0 || r.u32() != 0 {
		t.Fatalf("getJobInfo: code=%d", code)
	}
	if r, code, _ := c.call(procDomainGetJobStats, func(e *encoder) { domainArg(d.UUID)(e); e.u32(0) }); code != 0 || r.i32() != 0 || r.u32() != 0 {
		t.Fatalf("getJobStats: code=%d", code)
	}
	if r, code, _ := c.call(procDomainGetTime, func(e *encoder) { domainArg(d.UUID)(e); e.u32(0) }); code != 0 || r.u64() != 1700000000 || r.u32() != 123456 {
		t.Fatalf("getTime: code=%d", code)
	}

	// GetMetadata (description, title, libosinfo, missing).
	if r, code, _ := c.call(procDomainGetMetadata, func(e *encoder) { domainArg(d.UUID)(e); e.i32(0); e.optStr(""); e.u32(0) }); code != 0 || r.str() != "Backend: grok" {
		t.Fatalf("getMetadata desc: code=%d", code)
	}
	if r, code, _ := c.call(procDomainGetMetadata, func(e *encoder) { domainArg(d.UUID)(e); e.i32(1); e.optStr(""); e.u32(0) }); code != 0 || r.str() != "worker (shell)" {
		t.Fatalf("getMetadata title: code=%d", code)
	}
	if _, code, _ := c.call(procDomainGetMetadata, func(e *encoder) { domainArg(d.UUID)(e); e.i32(2); e.optStr("http://other"); e.u32(0) }); code != errNoDomainMetadata {
		t.Fatalf("missing metadata: code=%d, want %d", code, errNoDomainMetadata)
	}

	// NetworkGetDHCPLeases + ConnectGetDomainCapabilities.
	if r, code, _ := c.call(procNetworkGetDHCPLeases, func(e *encoder) { poolArg(d.UUID)(e); e.optStr(""); e.i32(1); e.u32(0) }); code != 0 || r.u32() != 1 || r.str() != "eth0" {
		t.Fatalf("dhcpLeases: code=%d", code)
	}
	if r, code, _ := c.call(procNetworkGetDHCPLeases, func(e *encoder) { poolArg(d.UUID)(e); e.optStr("00:00:00:00:00:00"); e.i32(1); e.u32(0) }); code != 0 || r.u32() != 0 {
		t.Fatalf("dhcpLeases filtered: code=%d", code)
	}
	if r, code, _ := c.call(procConnectGetDomainCapabilities, func(e *encoder) { e.optStr(""); e.optStr("aarch64"); e.optStr(""); e.optStr(""); e.u32(0) }); code != 0 || !strings.Contains(r.str(), "<arch>aarch64</arch>") {
		t.Fatalf("domcapabilities: code=%d", code)
	}
	if r, code, _ := c.call(procConnectGetDomainCapabilities, func(e *encoder) { e.optStr("Firecracker"); e.optStr("x86_64"); e.optStr(""); e.optStr(""); e.u32(0) }); code != 0 {
		t.Fatalf("domcapabilities with emulator: code=%d", code)
	} else if got := r.str(); !strings.Contains(got, "<path>Firecracker</path>") || !strings.Contains(got, "<arch>x86_64</arch>") {
		t.Fatalf("domcapabilities with emulator: %s", got)
	}
}

func TestEditAndPMRPCs(t *testing.T) {
	dom := worker(Running)
	dom.Title = "worker (shell)"
	dom.Description = "Backend: grok"
	var gotEdit DomainEdit
	var suspended, woken int
	var s *Server
	s = &Server{
		Suspend: func(_ context.Context, _ UUID) error {
			suspended++
			dom.State = Paused
			s.Update([]Domain{dom})
			return nil
		},
		Wake: func(_ context.Context, _ UUID) error {
			woken++
			dom.State = Running
			s.Update([]Domain{dom})
			return nil
		},
		Edit: func(_ context.Context, _ UUID, edit DomainEdit) error {
			gotEdit = edit
			if edit.Name != "" {
				dom.Name = edit.Name
			}
			if edit.HasDescription {
				dom.Description = edit.Description
			}
			s.Update([]Domain{dom})
			return nil
		},
	}
	s.Update([]Domain{dom})
	c := serve(t, s)

	// PMSuspendForDuration -> Suspend, PMWakeup -> Wake.
	if _, code, msg := c.call(procDomainPMSuspendForDuration, func(e *encoder) { domainArg(dom.UUID)(e); e.u32(0); e.u64(0); e.u32(0) }); code != 0 {
		t.Fatalf("pmSuspend: %d %q", code, msg)
	}
	if _, code, msg := c.call(procDomainPMWakeup, func(e *encoder) { domainArg(dom.UUID)(e); e.u32(0) }); code != 0 {
		t.Fatalf("pmWakeup: %d %q", code, msg)
	}
	if suspended != 1 || woken != 1 {
		t.Fatalf("suspended=%d woken=%d", suspended, woken)
	}

	// SetMetadata description -> Edit; unchanged title -> ok; changed title -> refused.
	if _, code, msg := c.call(procDomainSetMetadata, func(e *encoder) {
		domainArg(dom.UUID)(e)
		e.i32(0)
		e.optStr("Labels: role=gpu")
		e.optStr("")
		e.optStr("")
		e.u32(0)
	}); code != 0 {
		t.Fatalf("setMetadata desc: %d %q", code, msg)
	}
	if !gotEdit.HasDescription || gotEdit.Description != "Labels: role=gpu" {
		t.Fatalf("gotEdit = %+v", gotEdit)
	}
	if _, code, msg := c.call(procDomainSetMetadata, func(e *encoder) {
		domainArg(dom.UUID)(e)
		e.i32(1)
		e.optStr(dom.Title)
		e.optStr("")
		e.optStr("")
		e.u32(0)
	}); code != 0 {
		t.Fatalf("unchanged title: %d %q", code, msg)
	}
	if _, code, _ := c.call(procDomainSetMetadata, func(e *encoder) {
		domainArg(dom.UUID)(e)
		e.i32(1)
		e.optStr("other")
		e.optStr("")
		e.optStr("")
		e.u32(0)
	}); code != errUnsupported {
		t.Fatalf("changed title: code=%d, want errUnsupported", code)
	}

	// DefineXML: unknown UUID refused; hardware change refused; name+description change accepted.
	if _, code, _ := c.call(procDomainDefineXML, func(e *encoder) {
		e.str("<domain><uuid>99999999-9999-9999-9999-999999999999</uuid><name>new</name></domain>")
	}); code != errUnsupported {
		t.Fatalf("define unknown uuid: code=%d, want errUnsupported", code)
	}
	badVCPU := fmt.Sprintf("<domain><uuid>%s</uuid><name>worker</name><vcpu>16</vcpu></domain>", dom.UUID)
	if _, code, _ := c.call(procDomainDefineXMLFlags, func(e *encoder) { e.str(badVCPU); e.u32(0) }); code != errUnsupported {
		t.Fatalf("define changed vcpu: code=%d, want errUnsupported", code)
	}
	goodXML := fmt.Sprintf("<domain><uuid>%s</uuid><name>renamed</name><description>Labels: env=prod</description><vcpu>4</vcpu><memory unit=\"KiB\">4096</memory></domain>", dom.UUID)
	r, code, msg := c.call(procDomainDefineXMLFlags, func(e *encoder) { e.str(goodXML); e.u32(0) })
	if code != 0 || r.str() != "renamed" || r.uuid() != dom.UUID {
		t.Fatalf("defineXMLFlags edit: code=%d msg=%q", code, msg)
	}
	if gotEdit.Name != "renamed" || gotEdit.Description != "Labels: env=prod" {
		t.Fatalf("gotEdit after defineXMLFlags = %+v", gotEdit)
	}
}

func TestAllStatsRejectsInflatedDomainCount(t *testing.T) {
	s := &Server{}
	s.Update([]Domain{worker(Running)})
	c := serve(t, s)
	if _, code, _ := c.call(procGetAllDomainStats, func(e *encoder) {
		e.u32(10000)
		e.u32(0)
		e.u32(0)
	}); code == 0 {
		t.Fatal("inflated domain count in allStats was accepted")
	}
}

func TestTruncatedOpenGraphicsAndConsole(t *testing.T) {
	called := false
	s := &Server{
		Graphics: func(_ context.Context, _ UUID, _ net.Conn) { called = true },
		Console:  func(_ context.Context, _ UUID, _ io.Reader, _ io.Writer) error { called = true; return nil },
	}
	d := worker(Running)
	d.VNC = 5900
	s.Update([]Domain{d})
	c := serve(t, s)
	if _, code, _ := c.call(procDomainOpenGraphicsFD, domainArg(d.UUID)); code == 0 {
		t.Fatal("truncated openGraphicsFD succeeded")
	}
	if _, code, _ := c.call(procDomainOpenConsole, domainArg(d.UUID)); code == 0 {
		t.Fatal("truncated openConsole succeeded")
	}
	if called {
		t.Fatal("callback invoked on truncated request")
	}
}

func TestEventCallbackLimit(t *testing.T) {
	s := &Server{}
	s.Update([]Domain{worker(Running)})
	c := serve(t, s)
	var firstCB int32
	for i := range maxCallbacks {
		r, code, msg := c.call(procDomainEventRegister, func(e *encoder) { e.i32(eventIDLifecycle); e.flag(false) })
		if code != 0 {
			t.Fatalf("register %d failed: %d %q", i, code, msg)
		}
		if i == 0 {
			firstCB = r.i32()
		}
	}
	if _, code, _ := c.call(procDomainEventRegister, func(e *encoder) { e.i32(eventIDLifecycle); e.flag(false) }); code != errInvalid {
		t.Fatalf("exceeding maxCallbacks: code=%d, want %d", code, errInvalid)
	}
	if _, code, msg := c.call(procDomainEventDeregister, func(e *encoder) { e.i32(firstCB) }); code != 0 {
		t.Fatalf("deregister: %d %q", code, msg)
	}
	if _, code, msg := c.call(procDomainEventRegister, func(e *encoder) { e.i32(eventIDLifecycle); e.flag(false) }); code != 0 {
		t.Fatalf("register after deregister: %d %q", code, msg)
	}
}

func TestStatsGroupsAndLimits(t *testing.T) {
	dom := worker(Running)
	dom.Sample = Sample{At: time.Unix(123, 0), CPUTime: time.Second}
	s := &Server{}
	s.Update([]Domain{dom})
	stats := func(groups, flags uint32) ([]byte, error) {
		var args, out encoder
		args.count(0)
		args.u32(groups)
		args.u32(flags)
		err := s.allStats(&decoder{b: args.b}, &out)
		return out.b, err
	}
	fields, err := stats(statsCPU, 0)
	if err != nil || !strings.Contains(string(fields), "cpu.time") || strings.Contains(string(fields), "state.state") || strings.Contains(string(fields), "balloon") {
		t.Fatalf("CPU group: %q %v", fields, err)
	}
	if _, err = stats(1<<10, 1<<31); err == nil {
		t.Fatal("unsupported enforced group accepted")
	}
	if fields, err = stats(statsState, 2); err != nil || string(fields) != "\x00\x00\x00\x00" {
		t.Fatalf("inactive filter: %q %v", fields, err)
	}
	var args, out encoder
	args.i32(16384)
	args.i32(2048)
	if err := s.domains[0].cpuStats(procDomainGetVcpus, &decoder{b: args.b}, &out, s); err == nil || len(out.b) != 0 {
		t.Fatal("oversized CPU map accepted")
	}
}

func TestInterfaceInterpolation(t *testing.T) {
	at := time.Unix(100, 0)
	sample := func(name string, n uint64, at time.Time) Sample {
		return Sample{At: at, Interfaces: &[]InterfaceSample{{Name: name, Rx: [4]uint64{n}}}}
	}
	d := domain{Sample: sample("eth0", 300, at), prev: sample("eth0", 100, at.Add(-time.Second))}
	nic, _ := d.at(at.Add(500 * time.Millisecond)).nic("eth0")
	if nic.Rx[0] != 200 || (*d.Sample.Interfaces)[0].Rx[0] != 300 {
		t.Fatalf("interpolated %+v, stored %+v", nic, d.Sample)
	}
	d.prev = sample("other", 100, at.Add(-time.Second))
	nic, _ = d.at(at).nic("eth0")
	if nic.Rx[0] != 300 {
		t.Fatalf("interpolated across interfaces: %+v", nic)
	}
}
