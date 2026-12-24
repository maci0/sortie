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
	Arch        string // uname -m; empty when unknown
	CPUs        uint32
	MemoryKiB   uint64
	VNC         uint16 // port of the VNC server on the machine; 0 without one
	Sample      Sample
}

// Sample holds readings taken at one time. CPUTime, RxBytes and TxBytes are cumulative.
type Sample struct {
	At      time.Time
	UsedKiB uint64
	CPUTime time.Duration
	RxBytes uint64
	TxBytes uint64
}

type domain struct {
	Domain
	id   int32
	prev Sample
}

// at spreads the counters' last increase over the interval that follows it. Clients divide increases by
// their own polling interval, which would otherwise see none and then two at once.
func (d *domain) at(now time.Time) Sample {
	s, p := d.Sample, d.prev
	span := s.At.Sub(p.At)
	if p.At.IsZero() || span <= 0 || s.CPUTime < p.CPUTime || s.RxBytes < p.RxBytes || s.TxBytes < p.TxBytes {
		return s
	}
	part := min(max(float64(now.Sub(s.At))/float64(span), 0), 1)
	between := func(a, b uint64) uint64 { return a + uint64(float64(b-a)*part) }
	s.CPUTime = time.Duration(between(uint64(p.CPUTime), uint64(s.CPUTime)))
	s.RxBytes = between(p.RxBytes, s.RxBytes)
	s.TxBytes = between(p.TxBytes, s.TxBytes)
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
	// Graphics connects to a machine's VNC server. The function it returns relays one connection, then
	// releases the machine; it is called exactly once.
	Graphics func(ctx context.Context, id UUID) (func(net.Conn), error)
	// Now reads the clock for counters; nil uses time.Now.
	Now func() time.Time

	mu      sync.Mutex
	domains []*domain
	lastID  int32
	clients map[*client]struct{}
}

// Clients counts the open connections.
func (s *Server) Clients() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.clients)
}

// Update replaces the domains and tells clients what changed. UUIDs and names must be unique.
func (s *Server) Update(domains []Domain) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := make(map[UUID]*domain, len(s.domains))
	for _, d := range s.domains {
		old[d.UUID] = d
	}
	next := make([]*domain, 0, len(domains))
	type event struct {
		d            *domain
		kind, detail int32
	}
	var added []event
	for _, d := range domains {
		n := &domain{Domain: d}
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
		// Clients track domains by name, so a rename is a removal and an addition.
		if o == nil || o.Name != d.Name {
			added = append(added, event{n, eventDefined, 0})
			continue
		}
		delete(old, d.UUID)
		if o.State != d.State {
			added = append(added, event{n, eventFor(o.State, d.State), 0})
		}
		if o.Title != d.Title || o.Description != d.Description || o.Arch != d.Arch || o.CPUs != d.CPUs ||
			o.MemoryKiB != d.MemoryKiB || o.VNC != d.VNC {
			added = append(added, event{n, eventDefined, detailUpdated}) // clients read the XML again
		}
	}
	gone := s.domains
	s.domains = next
	for _, d := range gone {
		if old[d.UUID] == d {
			s.broadcast(d, eventUndefined, 0)
		}
	}
	for _, e := range added {
		s.broadcast(e.d, e.kind, e.detail)
	}
}

// virDomainEventType values.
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

func (s *Server) broadcast(d *domain, kind, detail int32) {
	for c := range s.clients {
		for _, cb := range c.lifecycle {
			var e encoder
			e.i32(cb)
			e.domain(d)
			e.i32(kind)
			e.i32(detail)
			h := header{prog: program, vers: 1, proc: procEventLifecycle, kind: kindMessage}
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
	for {
		conn, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		c := &client{s: s, conn: conn, out: make(chan item, maxQueued), output: make(chan struct{}, maxOutput), streams: map[uint32]*stream{}}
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
	lifecycle []int32            // callback IDs of lifecycle events, guarded by s.mu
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

func (c *client) lockedSend(m item) {
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	c.send(m)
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
