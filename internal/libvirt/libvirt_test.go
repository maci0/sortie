package libvirt

import (
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"io"
	"net"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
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
		{procDomainDestroy, UUID{1}, errUnsupported, "sortie stop worker"},
		{procDomainUndefineFlags, UUID{1}, errUnsupported, "sortie rm worker"},
		{procDomainGetInfo, UUID{9}, errNoDomain, "no such"},
		{9999, UUID{1}, errNoSupport, "9999"},
		{procDomainOpenGraphicsFD, UUID{1}, errInvalid, "no VNC"},
	} {
		_, code, msg := c.call(tc.proc, func(e *encoder) { domainArg(tc.id)(e); e.u32(0); e.u32(0) })
		if code != tc.code || !strings.Contains(msg, tc.want) {
			t.Errorf("procedure %d: %d %q", tc.proc, code, msg)
		}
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
	for _, proc := range []int32{procDomainGetXMLDesc, procGetAllDomainStats, procListAllDomains, procLookupByName} {
		f.Add(proc, e.b)
	}
	f.Fuzz(func(t *testing.T, proc int32, args []byte) {
		if runtime.GOOS == "windows" {
			t.Skip("no display descriptors")
		}
		s := &Server{}
		s.Update([]Domain{worker(Running)})
		c := &client{s: s, streams: map[uint32]*stream{}}
		var out encoder
		_ = c.call(header{prog: program, vers: 1, proc: proc}, &decoder{b: args}, &out)
		if len(out.b)%4 != 0 {
			t.Fatalf("procedure %d: reply of %d bytes is not aligned", proc, len(out.b))
		}
	})
}
