// Package libvirt serves a list of machines over libvirt's RPC protocol, so virt-manager and virsh can
// show them as QEMU domains. It implements the calls those clients need to list, describe and graph
// domains and to open their text console and VNC display. Every other call gets an error reply. The
// domains pose as QEMU because virt-manager takes a display's file descriptor only from that driver, and
// opens a TCP port, which any local user can reach, with the others. The wire format is defined by
// src/rpc/virnetprotocol.x and src/remote/remote_protocol.x in the libvirt source.
package libvirt

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"slices"
	"sync"
	"time"
)

// UUID identifies a domain across renames.
type UUID [16]byte

// State is a virDomainState.
type State int32

const (
	Running State = 1
	Paused  State = 3
	Shutoff State = 5
	Crashed State = 6
)

func (s State) active() bool { return s == Running || s == Paused }

// Domain is one machine as clients see it.
type Domain struct {
	Name        string
	UUID        UUID
	Title       string
	Description string
	State       State
	Hardware
	DiskUsedKiB uint64 // used space on the root filesystem
	Sample      Sample
}

// Hardware is what a domain's XML says about the machine. A zero field is unknown.
type Hardware struct {
	Arch       string // uname -m
	CPUs       uint32
	CPUModel   string
	MemoryKiB  uint64
	OS         string // libosinfo ID
	DiskKiB    uint64 // size of the root filesystem; without it the machine has no disk and its storage pool is inactive
	DiskDevice string // what the root filesystem is mounted from, such as /dev/vda1
	DiskFormat string
	NIC        string // interface of the default route
	MAC        string // lower case; without it the machine has no interface and its network is inactive
	IPv4, IPv6 netip.Prefix
	VNC        uint16 // port of the VNC server
}

// Sample holds readings taken at one time. All but UsedKiB are cumulative.
type Sample struct {
	At         time.Time
	UsedKiB    uint64
	CPUTime    time.Duration
	RxBytes    uint64
	TxBytes    uint64
	ReadBytes  uint64 // from disks
	WriteBytes uint64
}

type domain struct {
	Domain
	id       int32
	prev     Sample
	toldUsed uint64 // DiskUsedKiB of the last pool event
}

// at spreads the counters' last increase over the interval that follows it. Clients divide increases by
// their own polling interval, which would otherwise see none and then two at once.
func (d *domain) at(now time.Time) Sample {
	s, p := d.Sample, d.prev
	span := s.At.Sub(p.At)
	if p.At.IsZero() || span <= 0 || s.CPUTime < p.CPUTime || s.RxBytes < p.RxBytes || s.TxBytes < p.TxBytes ||
		s.ReadBytes < p.ReadBytes || s.WriteBytes < p.WriteBytes {
		return s
	}
	part := min(max(float64(now.Sub(s.At))/float64(span), 0), 1)
	between := func(a, b uint64) uint64 { return a + uint64(float64(b-a)*part) }
	s.CPUTime = time.Duration(between(uint64(p.CPUTime), uint64(s.CPUTime)))
	s.RxBytes = between(p.RxBytes, s.RxBytes)
	s.TxBytes = between(p.TxBytes, s.TxBytes)
	s.ReadBytes = between(p.ReadBytes, s.ReadBytes)
	s.WriteBytes = between(p.WriteBytes, s.WriteBytes)
	return s
}

const (
	maxClients = 32
	// maxMessage bounds one request. The calls served here take names and flags; only a domain
	// definition, which is refused, comes near it.
	maxMessage = 1 << 20
	// maxQueued bounds the replies and events a client has not read.
	maxQueued    = 1024
	writeTimeout = 10 * time.Second
)

// Server answers clients from the domains last given to Update.
type Server struct {
	Hostname string
	// Connected, when set, is called after a client connects or disconnects. It must not block.
	Connected func()
	// Console runs a terminal on a machine until it ends or ctx does.
	Console func(ctx context.Context, id UUID, in io.Reader, out io.Writer) error
	// Graphics connects a viewer to a machine's VNC server until one of them or ctx ends. The viewer is
	// already waiting, so a failure reaches it as the end of the connection only.
	Graphics func(ctx context.Context, id UUID, viewer net.Conn)
	// Now reads the clock for counters; nil uses time.Now.
	Now func() time.Time

	mu      sync.Mutex
	domains []*domain
	lastID  int32
	clients map[*client]struct{}
	events  []event       // not sent yet
	queued  chan struct{} // tells deliver about the first of them
}

type event struct {
	proc   int32
	d      *domain
	values []int32
}

// eventPause separates the events of two domains. For each one virt-manager calls back several times in its
// user interface, which freezes when the events of many machines arrive together.
const eventPause = 20 * time.Millisecond

// Clients counts the open connections.
func (s *Server) Clients() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.clients)
}

// toldStep is how far a disk's use moves before clients read it again. They show hundredths of a GiB.
const toldStep = 10 << 10

// Update replaces the domains and tells clients what changed. UUIDs and names must be unique.
func (s *Server) Update(domains []Domain) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := make(map[UUID]*domain, len(s.domains))
	for _, d := range s.domains {
		old[d.UUID] = d
	}
	next := make([]*domain, 0, len(domains))
	var gone, changed []event // sent once s.domains is current
	for _, d := range domains {
		n := &domain{Domain: d, toldUsed: d.DiskUsedKiB}
		o := old[d.UUID]
		if o == nil {
			s.lastID++
			n.id = s.lastID
		} else {
			n.id, n.prev = o.id, o.prev
			if !d.Sample.At.Equal(o.Sample.At) {
				n.prev = o.Sample
			}
		}
		next = append(next, n)
		if o != nil && o.Name != d.Name { // clients track everything by name, so a rename is a removal and an addition
			o = nil
		}
		if o == nil {
			for _, proc := range [...]int32{procEventLifecycle, procEventPoolLifecycle, procEventNetworkLifecycle} {
				changed = append(changed, event{proc, n, []int32{eventDefined, 0}})
			}
			continue
		}
		delete(old, d.UUID)
		if o.State != d.State { // clients read the XML again after any event
			changed = append(changed, event{procEventLifecycle, n, []int32{eventFor(o.State, d.State), 0}})
		} else if o.Title != d.Title || o.Description != d.Description || o.Hardware != d.Hardware {
			changed = append(changed, event{procEventLifecycle, n, []int32{eventDefined, detailUpdated}})
		}
		if was, is := o.poolActive(), d.poolActive(); was != is {
			changed = append(changed, event{procEventPoolLifecycle, n, []int32{eventActive(is), 0}})
		}
		moved := max(o.toldUsed, d.DiskUsedKiB) - min(o.toldUsed, d.DiskUsedKiB)
		if d.poolActive() && (o.DiskKiB != d.DiskKiB || o.DiskDevice != d.DiskDevice || o.DiskFormat != d.DiskFormat || moved >= toldStep) {
			changed = append(changed, event{procEventPoolRefresh, n, nil})
		} else {
			n.toldUsed = o.toldUsed
		}
		switch was, is := o.networkActive(), d.networkActive(); {
		case was != is:
			changed = append(changed, event{procEventNetworkLifecycle, n, []int32{eventActive(is), 0}})
		case is && (o.NIC != d.NIC || o.MAC != d.MAC || o.IPv4 != d.IPv4 || o.IPv6 != d.IPv6):
			changed = append(changed, event{procEventNetworkLifecycle, n, []int32{eventDefined, 0}})
		}
	}
	for _, d := range s.domains {
		if old[d.UUID] != d {
			continue
		}
		for _, proc := range [...]int32{procEventLifecycle, procEventPoolLifecycle, procEventNetworkLifecycle} {
			gone = append(gone, event{proc, d, []int32{eventUndefined, 0}})
		}
	}
	s.domains = next
	if len(s.clients) == 0 {
		return
	}
	for _, e := range append(gone, changed...) {
		if !s.repeats(e) {
			s.events = append(s.events, e)
		}
	}
	select {
	case s.queued <- struct{}{}:
	default:
	}
}

// repeats tells whether the last queued event about the same object is the same, so that a client which has
// not read the object yet needs no other.
func (s *Server) repeats(e event) bool {
	for _, q := range slices.Backward(s.events) {
		if q.proc == e.proc && q.d.UUID == e.d.UUID {
			return q.d.Name == e.d.Name && slices.Equal(q.values, e.values)
		}
	}
	return false
}

// deliver sends the queued events until ctx ends.
func (s *Server) deliver(ctx context.Context) {
	for {
		s.mu.Lock()
		n := 0
		for n < len(s.events) && s.events[n].d.UUID == s.events[0].d.UUID {
			s.emit(s.events[n])
			n++
		}
		s.events = slices.Delete(s.events, 0, n)
		s.mu.Unlock()
		if n == 0 {
			select {
			case <-s.queued:
			case <-ctx.Done():
				return
			}
			continue
		}
		select {
		case <-time.After(eventPause):
		case <-ctx.Done():
			return
		}
	}
}

// virDomainEventType values. The first three are also those of pool and network events, whose stop is 3.
const (
	eventDefined   = 0
	eventUndefined = 1
	eventStarted   = 2
	eventSuspended = 3
	eventResumed   = 4
	eventStopped   = 5
	eventCrashed   = 8

	detailUpdated = 1 // VIR_DOMAIN_EVENT_DEFINED_UPDATED
)

// eventActive is the event of a pool or network that became active or inactive.
func eventActive(active bool) int32 {
	if active {
		return eventStarted
	}
	return 3
}

func eventFor(from, to State) int32 {
	switch {
	case to == Paused:
		return eventSuspended
	case to == Running && from == Paused:
		return eventResumed
	case to == Running:
		return eventStarted
	case to == Crashed:
		return eventCrashed
	}
	return eventStopped
}

// emit sends one event to the callbacks registered for it.
func (s *Server) emit(ev event) {
	for c := range s.clients {
		for _, cb := range c.callbacks[ev.proc] {
			var e encoder
			e.i32(cb)
			if ev.proc == procEventLifecycle {
				e.domain(ev.d)
			} else {
				e.object(ev.d)
			}
			for _, v := range ev.values {
				e.i32(v)
			}
			h := header{prog: program, vers: 1, proc: ev.proc, kind: kindMessage}
			c.send(item{msg: h.message(e.b)})
		}
	}
}

// Serve accepts clients on l until ctx ends, then closes l and every connection.
func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	defer context.AfterFunc(ctx, func() { l.Close() })()
	defer l.Close()
	s.mu.Lock()
	s.queued = make(chan struct{}, 1)
	s.mu.Unlock()
	wg.Go(func() { s.deliver(ctx) })
	for {
		conn, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		c := &client{s: s, conn: conn, out: make(chan item, maxQueued), output: make(chan struct{}, maxOutput), streams: map[uint32]*stream{}, callbacks: map[int32][]int32{}}
		c.ctx, c.cancel = context.WithCancel(ctx)
		if !s.add(c) {
			c.cancel()
			conn.Close()
			continue
		}
		wg.Go(func() {
			defer context.AfterFunc(ctx, func() { conn.Close() })()
			c.run()
		})
	}
}

func (s *Server) add(c *client) bool {
	s.mu.Lock()
	if len(s.clients) >= maxClients {
		s.mu.Unlock()
		return false
	}
	if s.clients == nil {
		s.clients = map[*client]struct{}{}
	}
	s.clients[c] = struct{}{}
	s.mu.Unlock()
	s.changed()
	return true
}

func (s *Server) remove(c *client) {
	s.mu.Lock()
	delete(s.clients, c)
	close(c.out) // senders hold mu and look c up in clients
	s.mu.Unlock()
	s.changed()
}

func (s *Server) changed() {
	if s.Connected != nil {
		s.Connected()
	}
}

// item is one queued message.
type item struct {
	msg   []byte
	file  *os.File // passed after msg, then closed
	chunk bool     // holds a slot of client.output
}

type client struct {
	s         *Server
	conn      net.Conn
	ctx       context.Context // ends with the connection
	cancel    context.CancelFunc
	out       chan item          // guarded by s.mu for sends
	output    chan struct{}      // slots for console output in out
	jobs      sync.WaitGroup     // consoles and displays
	streams   map[uint32]*stream // by serial, guarded by s.mu
	displays  int                // guarded by s.mu
	nextCB    int32              // guarded by s.mu
	callbacks map[int32][]int32  // IDs by the procedure of their event, guarded by s.mu
}

func (c *client) run() {
	var writer sync.WaitGroup
	writer.Go(func() {
		for m := range c.out {
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
			_, err := c.conn.Write(m.msg)
			if m.file != nil {
				if err == nil {
					err = sendFile(c.conn, m.file)
				}
				m.file.Close()
			}
			if m.chunk {
				<-c.output
			}
			if err != nil {
				c.conn.Close() // ends the read below
			}
		}
	})
	_ = c.read()
	c.cancel()
	c.s.remove(c)
	c.jobs.Wait()
	writer.Wait()
	c.conn.Close()
}

// send queues one message. The caller holds s.mu. A client that stops reading is disconnected.
func (c *client) send(m item) {
	if _, ok := c.s.clients[c]; ok {
		select {
		case c.out <- m:
			return
		default:
			c.conn.Close()
		}
	}
	if m.file != nil {
		m.file.Close()
	}
	if m.chunk {
		<-c.output
	}
}

func (c *client) read() error {
	for {
		var size [4]byte
		if _, err := io.ReadFull(c.conn, size[:]); err != nil {
			return err
		}
		n := binary.BigEndian.Uint32(size[:])
		if n < 4+headerSize || n > maxMessage {
			return errors.New("bad message length")
		}
		body := make([]byte, n-4)
		if _, err := io.ReadFull(c.conn, body); err != nil {
			return err
		}
		d := decoder{b: body}
		h := header{prog: d.u32(), vers: d.u32(), proc: d.i32(), kind: d.u32(), serial: d.u32(), status: d.u32()}
		c.s.mu.Lock()
		switch h.kind {
		case kindCall:
			c.answer(h, &d)
		case kindStream:
			c.streamPacket(h, d.b)
		default:
			c.s.mu.Unlock()
			return errors.New("unexpected message type")
		}
		c.s.mu.Unlock()
		if h.proc == procClose && h.prog == program {
			return nil
		}
	}
}

// answer runs one call. The caller holds s.mu.
func (c *client) answer(h header, d *decoder) {
	h.kind = kindReply
	var e encoder
	err := c.call(h, d, &e)
	if errors.Is(err, errLater) {
		return
	}
	if err != nil {
		h.status = statusError
		e = encoder{}
		e.fail(err)
	}
	c.send(item{msg: h.message(e.b)})
}

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Server) find(match func(*domain) bool) (*domain, error) {
	if i := slices.IndexFunc(s.domains, match); i >= 0 {
		return s.domains[i], nil
	}
	return nil, &rpcError{errNoDomain, "no such sortie session"}
}
