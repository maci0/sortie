// Package libvirt serves saved sessions as QEMU domains over libvirt's RPC
// protocol (virnetprotocol.x / remote_protocol.x) for virt-manager and virsh
// (list, describe, stats, console, VNC, screenshot, and lifecycle actions; other
// calls error). Domains pose as QEMU so virt-manager passes display FDs over the
// Unix socket instead of opening a local TCP port.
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
	Name          string
	UUID          UUID
	Title         string
	Description   string
	GuestHostname string // guest hostname for domhostname/guestinfo; empty falls back to Name
	OSName        string // human-readable OS name for guestinfo
	KernelRelease string // kernel release for guestinfo
	State         State
	Reason        int32 // virDomain*Reason for the current state
	Hardware
	Session     SessionInfo
	DiskUsedKiB uint64 // used space on the root filesystem
	Sample      Sample
}

// SessionInfo contains only fields safe to publish in domain metadata.
type SessionInfo struct {
	ID, Backend, Provider, Profile, Created, Cloud, GPU, Rate string
	GPUCount                                                  int
}

// DomainEdit carries mutable fields parsed from a client's domain XML or metadata update.
type DomainEdit struct {
	Name           string // empty if unchanged
	Description    string
	HasDescription bool
}

// Hardware is what a domain's XML says about the machine. A zero field is unknown.
type Hardware struct {
	Arch                    string // uname -m
	OSID, VersionID         string
	Distro, OSVersion       string
	KernelVersion           string
	Sockets, Cores, Threads uint32
	BootTime                int64
	CPUs                    uint32
	CPUModel                string
	Emulator                string // detected hypervisor, VMM, container runtime, or host hardware
	Firmware                string // "efi" for UEFI, empty for BIOS
	MemoryKiB               uint64
	OS                      string // libosinfo ID
	DiskKiB                 uint64 // size of the root filesystem; without it the machine has no disk and its storage pool is inactive
	DiskDevice              string // what the root filesystem is mounted from, such as /dev/vda1
	DiskFormat              string
	NIC                     string // interface of the default route
	NICLink, TailscaleLink  string
	NICMTU, TailscaleMTU    uint32
	NICModel                string // libvirt NIC model (e.g. virtio, e1000)
	MAC                     string // lower case; without it and Tailscale the machine has no interface
	IPv4, IPv6              netip.Prefix
	TailscaleIPv4           netip.Prefix
	TailscaleIPv6           netip.Prefix
	VNC                     uint16 // port of the VNC server
}

// InterfaceSample follows the receive and transmit fields in /proc/net/dev.
type InterfaceSample struct {
	Name   string
	Rx, Tx [4]uint64 // bytes, packets, errors, drops
}

// Sample holds readings taken at one time. Published slices are immutable.
type Sample struct {
	At         time.Time
	GuestTime  time.Time
	Zone       string
	Offset     int32
	Load       *[3]float64
	Interfaces *[]InterfaceSample
	VCPU       *[]uint64 // busy nanoseconds of each online CPU
	CPU        *CPUStats
	Paging     *PagingStats
	Memory     *MemoryStats
	IO         *IOStats
	UsedKiB    uint64
	CPUTime    time.Duration
	RxBytes    uint64
	TxBytes    uint64
	ReadBytes  uint64 // from disks
	WriteBytes uint64
}

type CPUStats struct{ User, System, Idle, IOWait uint64 } // nanoseconds
type MemoryStats struct{ Free, Buffers, Cached uint64 }   // KiB
type PagingStats struct{ SwapIn, SwapOut, Major, Minor uint64 }
type IOStats struct{ Reads, Writes, ReadNS, WriteNS uint64 }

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
	if s.Interfaces != nil && p.Interfaces != nil {
		nics := slices.Clone(*s.Interfaces)
		for i, nic := range nics {
			if prev, ok := p.nic(nic.Name); ok && nic.Rx[0] >= prev.Rx[0] && nic.Tx[0] >= prev.Tx[0] {
				nics[i].Rx[0] = between(prev.Rx[0], nic.Rx[0])
				nics[i].Tx[0] = between(prev.Tx[0], nic.Tx[0])
			}
		}
		s.Interfaces = &nics
	}
	if s.CPU != nil && p.CPU != nil && s.CPU.User >= p.CPU.User && s.CPU.System >= p.CPU.System {
		cpu := *s.CPU
		cpu.User = between(p.CPU.User, cpu.User)
		cpu.System = between(p.CPU.System, cpu.System)
		s.CPU = &cpu
	}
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
	maxCallbacks = 256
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
	// Screenshot captures the machine's current display and returns image bytes and MIME type.
	Screenshot func(ctx context.Context, id UUID) (data []byte, mime string, err error)
	// Domain lifecycle and metadata actions. A nil callback refuses the corresponding RPCs.
	Start   func(ctx context.Context, id UUID) error
	Stop    func(ctx context.Context, id UUID, force bool) error
	Reboot  func(ctx context.Context, id UUID, force bool) error
	Suspend func(ctx context.Context, id UUID) error
	Resume  func(ctx context.Context, id UUID) error
	Wake    func(ctx context.Context, id UUID) error
	Delete  func(ctx context.Context, id UUID) error
	Rename  func(ctx context.Context, id UUID, name string) error
	Edit    func(ctx context.Context, id UUID, edit DomainEdit) error
	// Now reads the clock for counters; nil uses time.Now.
	Now func() time.Time

	mu        sync.Mutex
	domains   []*domain
	lastID    int32
	clients   map[*client]struct{}
	events    []event            // queued events; active slice is events[eventHead:]
	eventHead int                // index of the first unsent event in events
	eventSeq  uint64             // monotonic sequence assigned on enqueue
	lastEvent map[eventKey]event // latest unsent event per (proc, UUID)
	queued    chan struct{}      // wakes deliver on new events or cleared reminders
}

type eventKey struct {
	proc int32
	id   UUID
}

type event struct {
	proc   int32
	d      *domain
	values []int32
	seq    uint64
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
			n.id = o.id
			n.sampled(o.Sample, o.prev, d.Sample)
		}
		next = append(next, n)
		if o != nil && o.Name != d.Name { // clients track everything by name, so a rename is a removal and an addition
			o = nil
		}
		if o == nil {
			for _, proc := range [...]int32{procEventLifecycle, procEventPoolLifecycle, procEventNetworkLifecycle} {
				changed = append(changed, event{proc: proc, d: n, values: []int32{eventDefined, 0}})
			}
			continue
		}
		delete(old, d.UUID)
		if o.State != d.State { // clients read the XML again after any event
			changed = append(changed, event{proc: procEventLifecycle, d: n, values: []int32{eventFor(o.State, d.State), 0}})
		} else if o.Session != d.Session || o.Title != d.Title || o.Description != d.Description || o.Hardware != d.Hardware {
			changed = append(changed, event{proc: procEventLifecycle, d: n, values: []int32{eventDefined, detailUpdated}})
		}
		if was, is := o.poolActive(), d.poolActive(); was != is {
			changed = append(changed, event{proc: procEventPoolLifecycle, d: n, values: []int32{eventActive(is), 0}})
		}
		moved := max(o.toldUsed, d.DiskUsedKiB) - min(o.toldUsed, d.DiskUsedKiB)
		if d.poolActive() && (o.DiskKiB != d.DiskKiB || o.DiskDevice != d.DiskDevice || o.DiskFormat != d.DiskFormat || moved >= toldStep) {
			changed = append(changed, event{proc: procEventPoolRefresh, d: n})
		} else {
			n.toldUsed = o.toldUsed
		}
		switch was, is := o.networkActive(), d.networkActive(); {
		case was != is:
			changed = append(changed, event{proc: procEventNetworkLifecycle, d: n, values: []int32{eventActive(is), 0}})
		case is && (o.NIC != d.NIC || o.MAC != d.MAC || o.IPv4 != d.IPv4 || o.IPv6 != d.IPv6 ||
			o.TailscaleIPv4 != d.TailscaleIPv4 || o.TailscaleIPv6 != d.TailscaleIPv6):
			changed = append(changed, event{proc: procEventNetworkLifecycle, d: n, values: []int32{eventDefined, 0}})
		}
	}
	for _, d := range s.domains {
		if old[d.UUID] != d {
			continue
		}
		for _, proc := range [...]int32{procEventLifecycle, procEventPoolLifecycle, procEventNetworkLifecycle} {
			gone = append(gone, event{proc: proc, d: d, values: []int32{eventUndefined, 0}})
		}
	}
	s.domains = next
	if len(s.clients) == 0 {
		return
	}
	if s.eventHead == len(s.events) && len(s.lastEvent) > 0 {
		clear(s.lastEvent)
	}
	for _, e := range gone {
		s.enqueue(e)
	}
	for _, e := range changed {
		s.enqueue(e)
	}
	s.wake()
}

// SetSample updates the counters of one domain, about which clients get no event.
func (s *Server) SetSample(id UUID, sample Sample) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d, err := s.find(func(d *domain) bool { return d.UUID == id }); err == nil {
		d.sampled(d.Sample, d.prev, sample)
	}
}

// sampled continues from the last two samples, unless next is older.
func (d *domain) sampled(last, prev, next Sample) {
	switch {
	case next.At.Equal(last.At), next.At.Before(last.At) && !next.At.IsZero():
		d.Sample, d.prev = last, prev
	default:
		d.Sample, d.prev = next, last
	}
}

// enqueue appends e unless the latest queued event for the same object and procedure matches.
// The caller holds s.mu.
func (s *Server) enqueue(e event) {
	key := eventKey{e.proc, e.d.UUID}
	if q, ok := s.lastEvent[key]; ok && q.d.Name == e.d.Name && slices.Equal(q.values, e.values) {
		return
	}
	s.eventSeq++
	e.seq = s.eventSeq
	s.events = append(s.events, e)
	if s.lastEvent == nil {
		s.lastEvent = map[eventKey]event{}
	}
	s.lastEvent[key] = e
}

// wake notifies deliver without blocking. The caller holds s.mu.
func (s *Server) wake() {
	select {
	case s.queued <- struct{}{}:
	default:
	}
}

// nextReminder returns the delay until the earliest unread reminder across all clients.
// The caller holds s.mu.
func (s *Server) nextReminder(now time.Time) (time.Duration, bool) {
	var earliest time.Time
	for c := range s.clients {
		for _, r := range c.unread {
			if earliest.IsZero() || r.at.Before(earliest) {
				earliest = r.at
			}
		}
	}
	if earliest.IsZero() {
		return 0, false
	}
	return max(earliest.Sub(now), 0), true
}

// deliver sends the queued events and the due reminders until ctx ends.
func (s *Server) deliver(ctx context.Context) {
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	arm := func(d time.Duration) <-chan time.Time {
		if timer == nil {
			timer = time.NewTimer(d)
		} else {
			timer.Reset(d)
		}
		return timer.C
	}
	for {
		s.mu.Lock()
		n := 0
		rem := s.events[s.eventHead:]
		for n < len(rem) && rem[n].d.UUID == rem[0].d.UUID {
			ev := rem[n]
			key := eventKey{ev.proc, ev.d.UUID}
			if q, ok := s.lastEvent[key]; ok && q.seq == ev.seq {
				delete(s.lastEvent, key)
			}
			s.emit(ev)
			n++
		}
		if n > 0 {
			clear(rem[:n])
			s.eventHead += n
			if s.eventHead == len(s.events) {
				s.events = s.events[:0]
				s.eventHead = 0
			} else if s.eventHead >= len(s.events)/2 {
				left := copy(s.events, s.events[s.eventHead:])
				clear(s.events[left:])
				s.events = s.events[:left]
				s.eventHead = 0
			}
		}
		var wait time.Duration
		var hasReminder bool
		if n == 0 {
			now := time.Now()
			if s.remind(now) {
				n = 1
			} else {
				wait, hasReminder = s.nextReminder(now)
			}
		}
		s.mu.Unlock()
		if n == 0 {
			if !hasReminder {
				select {
				case <-s.queued:
				case <-ctx.Done():
					return
				}
				continue
			}
			select {
			case <-s.queued:
				timer.Stop()
			case <-arm(wait):
			case <-ctx.Done():
				timer.Stop()
				return
			}
			continue
		}
		select {
		case <-arm(eventPause):
		case <-ctx.Done():
			timer.Stop()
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
		if !c.event(ev) {
			continue
		}
		switch o := (object{describes[ev.proc], ev.d.UUID}); {
		case ev.proc != procEventPoolRefresh && ev.values[0] == eventUndefined:
			delete(c.knows, o)
			delete(c.unread, o)
		case c.knows[o]:
			c.unread[o] = &reminder{event: ev, at: time.Now().Add(reminderFirst), wait: reminderFirst}
		}
	}
}

// virt-manager drops events arriving between reading an object's XML and registering it, then
// relists and discards a second XML read. Re-emit events (doubling reminderFirst..reminderLast)
// until the client reads the object's XML outside a full listing.
const (
	reminderFirst = 250 * time.Millisecond
	reminderLast  = 16 * time.Second
)

// object is a domain, pool or network, by the procedure that reads its description.
type object struct {
	proc int32
	id   UUID
}

// describes has that procedure for each event.
var describes = map[int32]int32{
	procEventLifecycle:        procDomainGetXMLDesc,
	procEventPoolLifecycle:    procStoragePoolGetXMLDesc,
	procEventPoolRefresh:      procStoragePoolGetXMLDesc,
	procEventNetworkLifecycle: procNetworkGetXMLDesc,
}

type reminder struct {
	event
	at     time.Time
	wait   time.Duration
	listed bool // the client listed all since the event
}

// remind repeats one event that is due, and tells whether there was one.
func (s *Server) remind(now time.Time) bool {
	for c := range s.clients {
		for o, r := range c.unread {
			if now.Before(r.at) {
				continue
			}
			c.event(r.event)
			if r.wait *= 2; r.wait > reminderLast {
				delete(c.unread, o)
			}
			r.at, r.listed = now.Add(r.wait), false
			return true
		}
	}
	return false
}

// described notes that the client has the current description of an object.
func (c *client) described(proc int32, id UUID) {
	o := object{proc, id}
	c.knows[o] = true
	if r := c.unread[o]; r != nil && !r.listed {
		delete(c.unread, o)
		if len(c.unread) == 0 {
			c.s.wake()
		}
	}
}

// listing notes that the client lists all objects whose description proc reads.
func (c *client) listing(proc int32) {
	for o, r := range c.unread {
		r.listed = r.listed || o.proc == proc
	}
}

// event sends ev to the callbacks registered for it, and tells whether there are any.
func (c *client) event(ev event) bool {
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
	return len(c.callbacks[ev.proc]) > 0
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
		c := newClient(s, conn)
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
	if len(c.unread) > 0 {
		s.wake()
	}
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
	out       chan item            // guarded by s.mu for sends
	output    chan struct{}        // slots for console output in out
	jobs      sync.WaitGroup       // consoles and displays
	streams   map[uint32]*stream   // by serial, guarded by s.mu
	displays  int                  // guarded by s.mu
	actions   int                  // in-flight async actions, guarded by s.mu
	nextCB    int32                // guarded by s.mu
	callbacks map[int32][]int32    // IDs by the procedure of their event, guarded by s.mu
	knows     map[object]bool      // whose description it has read, guarded by s.mu
	unread    map[object]*reminder // of them, those with an event since, guarded by s.mu
}

func newClient(s *Server, conn net.Conn) *client {
	return &client{s: s, conn: conn, out: make(chan item, maxQueued), output: make(chan struct{}, maxOutput), streams: map[uint32]*stream{},
		callbacks: map[int32][]int32{}, knows: map[object]bool{}, unread: map[object]*reminder{}}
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
