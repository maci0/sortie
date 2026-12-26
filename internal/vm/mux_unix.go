//go:build unix

package vm

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/maci0/sortie/internal/retry"
)

type muxKey struct {
	transport string
	addr      string
	user      string
	hostKey   string
	authFP    string
}

type muxEntry struct {
	key       muxKey
	id        string
	v         *VM
	users     int
	idleSince time.Time
	clients   map[net.Conn]struct{}
	dead      bool
}

type muxFlight struct {
	done     chan struct{}
	entry    *muxEntry
	err      error
	perm     bool
	fallback bool
}

type muxServer struct {
	ctx    context.Context
	cancel context.CancelFunc
	l      net.Listener
	idle   time.Duration
	signer ssh.Signer
	hostKB string

	mu        sync.Mutex
	entries   map[muxKey]*muxEntry
	flights   map[muxKey]*muxFlight
	stopped   bool
	reapWake  chan struct{}
	reapScans atomic.Int64
	clients   chan struct{}
	wg        sync.WaitGroup
}

// ServeMux serves pooled SSH connections over l until ctx ends or a client sends "stop".
func ServeMux(ctx context.Context, l net.Listener, idle time.Duration) error {
	if idle <= 0 {
		idle = 10 * time.Minute
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	m := &muxServer{
		ctx:      ctx,
		cancel:   cancel,
		l:        l,
		idle:     idle,
		signer:   signer,
		hostKB:   strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))),
		entries:  make(map[muxKey]*muxEntry),
		flights:  make(map[muxKey]*muxFlight),
		reapWake: make(chan struct{}, 1),
		clients:  make(chan struct{}, muxMaxClients),
	}
	defer func() {
		cancel()
		_ = l.Close()
		m.closeAll()
		m.wg.Wait()
	}()
	stopWatch := context.AfterFunc(ctx, func() { _ = l.Close() })
	defer stopWatch()

	m.wg.Go(m.reap)

	for {
		c, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case m.clients <- struct{}{}:
		default:
			_ = c.Close()
			continue
		}
		m.wg.Go(func() {
			defer func() { <-m.clients }()
			m.handleConn(c)
		})
	}
}

func (m *muxServer) dropWhere(stop bool, pred func(muxKey, *muxEntry) bool) {
	var drop []*muxEntry
	var clientConns []net.Conn
	m.mu.Lock()
	if stop {
		m.stopped = true
	}
	for k, e := range m.entries {
		if !pred(k, e) {
			continue
		}
		e.dead = true
		drop = append(drop, e)
		for c := range e.clients {
			clientConns = append(clientConns, c)
		}
		delete(m.entries, k)
	}
	m.mu.Unlock()
	if stop || len(drop) > 0 {
		m.wakeReap()
	}
	for _, c := range clientConns {
		_ = c.Close()
	}
	for _, e := range drop {
		e.v.Close()
	}
}

func (m *muxServer) closeAll() {
	m.dropWhere(true, func(muxKey, *muxEntry) bool { return true })
}

func (m *muxServer) wakeReap() {
	select {
	case m.reapWake <- struct{}{}:
	default:
	}
}

func stopTimer(t *time.Timer) {
	if !t.Stop() {
		select {
		case <-t.C:
		default:
		}
	}
}

func (m *muxServer) reapExpired(now time.Time) (next time.Duration, hasIdle bool) {
	var drop []*muxEntry
	var clientConns []net.Conn
	var earliest time.Time

	m.mu.Lock()
	for k, e := range m.entries {
		if e.users != 0 || e.idleSince.IsZero() {
			continue
		}
		exp := e.idleSince.Add(m.idle)
		if !now.Before(exp) {
			e.dead = true
			drop = append(drop, e)
			for c := range e.clients {
				clientConns = append(clientConns, c)
			}
			delete(m.entries, k)
			continue
		}
		if !hasIdle || exp.Before(earliest) {
			earliest = exp
			hasIdle = true
		}
	}
	m.mu.Unlock()

	for _, c := range clientConns {
		_ = c.Close()
	}
	for _, e := range drop {
		e.v.Close()
	}
	if hasIdle {
		return earliest.Sub(now), true
	}
	return 0, false
}

func (m *muxServer) reap() {
	var timer *time.Timer
	var timerC <-chan time.Time
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		if m.ctx.Err() != nil {
			return
		}
		m.reapScans.Add(1)
		wait, hasIdle := m.reapExpired(time.Now())
		if hasIdle {
			if timer == nil {
				timer = time.NewTimer(wait)
			} else {
				stopTimer(timer)
				timer.Reset(wait)
			}
			timerC = timer.C
		} else {
			if timer != nil {
				stopTimer(timer)
			}
			timerC = nil
		}
		select {
		case <-m.ctx.Done():
			return
		case <-m.reapWake:
		case <-timerC:
		}
	}
}

func (m *muxServer) evict(conn Conn) {
	m.dropWhere(false, func(k muxKey, _ *muxEntry) bool {
		return k.transport == conn.Transport && k.addr == conn.Addr && k.user == conn.User && k.hostKey == conn.HostKey
	})
}

func (m *muxServer) status() []MuxConnInfo {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]MuxConnInfo, 0, len(m.entries))
	for _, e := range m.entries {
		var idleSec int64
		if e.users == 0 && !e.idleSince.IsZero() {
			idleSec = int64(now.Sub(e.idleSince) / time.Second)
		}
		out = append(out, MuxConnInfo{
			ID:          e.id,
			Addr:        e.key.addr,
			Transport:   e.key.transport,
			Users:       e.users,
			IdleSeconds: idleSec,
		})
	}
	return out
}

func writeMuxResp(c net.Conn, resp muxResponse) error {
	b, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	_, err = c.Write(b)
	return err
}

func readMuxLine(r *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		frag, err := r.ReadSlice('\n')
		if len(line)+len(frag) > muxMaxLine {
			return nil, errors.New("request too large")
		}
		if err == nil {
			return append(line, frag...), nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			line = append(line, frag...)
			continue
		}
		return nil, err
	}
}

// bufConn feeds any bytes buffered by bufio.Reader before handing the connection to x/crypto/ssh.
type bufConn struct {
	net.Conn
	r *bufio.Reader
}

func (c bufConn) Read(p []byte) (int, error) { return c.r.Read(p) }

func (m *muxServer) handleConn(c net.Conn) {
	_ = c.SetDeadline(time.Now().Add(muxHeaderTimeout))
	br := bufio.NewReader(c)
	line, err := readMuxLine(br)
	if err != nil {
		_ = c.Close()
		return
	}
	bc := bufConn{Conn: c, r: br}
	var req muxRequest
	if err := json.Unmarshal(line, &req); err != nil {
		_ = writeMuxResp(c, muxResponse{Error: "invalid request"})
		_ = c.Close()
		return
	}
	switch req.Op {
	case "status":
		_ = writeMuxResp(c, muxResponse{OK: true, Connections: m.status()})
		_ = c.Close()
	case "stop":
		_ = writeMuxResp(c, muxResponse{OK: true})
		_ = c.Close()
		m.cancel()
		_ = m.l.Close()
	case "evict":
		m.evict(req.Conn)
		_ = writeMuxResp(c, muxResponse{OK: true})
		_ = c.Close()
	case "dial":
		m.handleDial(bc, req)
	default:
		_ = writeMuxResp(c, muxResponse{Error: "unknown operation"})
		_ = c.Close()
	}
}

func (m *muxServer) acquire(req muxRequest) (entry *muxEntry, perm, fallback bool, err error) {
	if req.AuthFP == "" {
		return nil, false, true, nil
	}
	k := muxKey{
		transport: req.Conn.Transport,
		addr:      req.Conn.Addr,
		user:      req.Conn.User,
		hostKey:   req.Conn.HostKey,
		authFP:    req.AuthFP,
	}
	for {
		m.mu.Lock()
		if m.stopped {
			m.mu.Unlock()
			return nil, true, false, errors.New("SSH mux daemon stopping")
		}
		if e := m.entries[k]; e != nil && !e.dead {
			wasIdle := !e.idleSince.IsZero()
			e.users++
			e.idleSince = time.Time{}
			m.mu.Unlock()
			if wasIdle {
				m.wakeReap()
			}
			return e, false, false, nil
		}
		if f := m.flights[k]; f != nil {
			m.mu.Unlock()
			select {
			case <-f.done:
			case <-m.ctx.Done():
				return nil, true, false, m.ctx.Err()
			}
			if f.fallback {
				return nil, false, true, nil
			}
			if f.err != nil {
				return nil, f.perm, false, f.err
			}
			continue
		}
		if len(m.entries)+len(m.flights) >= muxMaxConns {
			m.mu.Unlock()
			return nil, false, false, errors.New("SSH mux connection limit reached")
		}
		f := &muxFlight{done: make(chan struct{})}
		m.flights[k] = f
		m.mu.Unlock()

		policy := DialRetry
		if req.Probe {
			policy = retry.Policy{Attempts: 1}
		} else if req.Attempts > 0 {
			policy.Attempts = req.Attempts
		}
		if policy.Sleep == nil {
			policy.Sleep = dialSleepFn()
		}
		v, perm, fb, err := m.dialVerified(req.Conn, req.AuthFP, policy)
		perm = perm || errors.Is(err, errHostKey)

		var newEntry *muxEntry
		m.mu.Lock()
		delete(m.flights, k)
		if !fb && err == nil && !m.stopped {
			newEntry = &muxEntry{
				key:     k,
				id:      req.Conn.ID,
				v:       v,
				users:   1,
				clients: make(map[net.Conn]struct{}),
			}
			m.entries[k] = newEntry
			m.wg.Go(func() { m.watchEntry(newEntry) })
		} else if !fb && err == nil {
			err = errors.New("SSH mux daemon stopping")
			perm = true
		}
		f.entry, f.err, f.perm, f.fallback = newEntry, err, perm, fb
		close(f.done)
		m.mu.Unlock()

		if fb {
			return nil, false, true, nil
		}
		if err != nil {
			if v != nil {
				v.Close()
			}
			return nil, perm, false, err
		}
		return newEntry, false, false, nil
	}
}

// dialVerified checks that the daemon's own signers and host-key verification
// material match the client's authFP before dialing; on mismatch it signals
// fallback so the client dials directly with its own credentials and policy.
func (m *muxServer) dialVerified(s Conn, wantFP string, policy retry.Policy) (v *VM, perm, fallback bool, err error) {
	signers, am, done, err := signersFor(m.ctx, s.Transport)
	if err != nil {
		return nil, false, true, nil
	}
	defer done()
	defer context.AfterFunc(m.ctx, done)()
	hk, algos, khBytes, herr := sshHostKey(s)
	if herr != nil {
		return nil, false, true, nil
	}
	if s.Transport == transportSSH && s.HostKey == "" && khBytes == nil {
		khBytes, err = readKnownHosts()
		if err != nil {
			return nil, false, true, nil
		}
	}
	fp, err := authFingerprintFrom(s, signers, khBytes)
	if err != nil || fp != wantFP {
		return nil, false, true, nil
	}
	v, perm, err = dialNoMuxWith(m.ctx, s, policy, am, hk, algos)
	return v, perm, false, err
}

func (m *muxServer) watchEntry(e *muxEntry) {
	e.v.Wait()
	var clientConns []net.Conn
	m.mu.Lock()
	e.dead = true
	wasIdle := !e.idleSince.IsZero()
	if m.entries[e.key] == e {
		delete(m.entries, e.key)
	}
	for c := range e.clients {
		clientConns = append(clientConns, c)
		delete(e.clients, c)
	}
	m.mu.Unlock()
	if wasIdle {
		m.wakeReap()
	}
	for _, c := range clientConns {
		_ = c.Close()
	}
	e.v.Close()
}

func (m *muxServer) release(e *muxEntry, c net.Conn) {
	m.mu.Lock()
	delete(e.clients, c)
	becameIdle := false
	if e.users > 0 {
		e.users--
		if e.users == 0 && !e.dead {
			e.idleSince = time.Now()
			becameIdle = true
		}
	}
	m.mu.Unlock()
	if becameIdle {
		m.wakeReap()
	}
}

func (m *muxServer) handleDial(c net.Conn, req muxRequest) {
	// Clear the request-header deadline before acquire, which may dial the remote
	// host for up to dialTimeout (plus retries).
	_ = c.SetDeadline(time.Time{})
	e, perm, fallback, err := m.acquire(req)
	if fallback {
		_ = c.SetDeadline(time.Now().Add(muxHeaderTimeout))
		_ = writeMuxResp(c, muxResponse{Fallback: true})
		_ = c.Close()
		return
	}
	if err != nil {
		_ = c.SetDeadline(time.Now().Add(muxHeaderTimeout))
		_ = writeMuxResp(c, muxResponse{Error: err.Error(), Permanent: perm})
		_ = c.Close()
		return
	}
	m.mu.Lock()
	if e.dead {
		m.mu.Unlock()
		m.release(e, c)
		_ = c.SetDeadline(time.Now().Add(muxHeaderTimeout))
		_ = writeMuxResp(c, muxResponse{Error: "remote SSH connection lost"})
		_ = c.Close()
		return
	}
	e.clients[c] = struct{}{}
	m.mu.Unlock()
	defer m.release(e, c)
	defer c.Close()

	// Bound both the response write and the local SSH handshake so a stalled
	// local client cannot wedge a worker slot or pin e.users indefinitely.
	_ = c.SetDeadline(time.Now().Add(muxHeaderTimeout))
	if err := writeMuxResp(c, muxResponse{OK: true, HostKey: m.hostKB}); err != nil {
		return
	}

	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(m.signer)
	sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	_ = c.SetDeadline(time.Time{})
	defer sc.Close()

	var wg sync.WaitGroup
	wg.Go(func() {
		for r := range reqs {
			if r.WantReply {
				_ = r.Reply(r.Type == "keepalive@openssh.com", nil)
			}
		}
	})
	for nc := range chans {
		kind := nc.ChannelType()
		if kind != "session" && kind != "direct-tcpip" {
			_ = nc.Reject(ssh.UnknownChannelType, "unsupported channel type")
			continue
		}
		rch, rreqs, err := e.v.ssh.OpenChannel(kind, nc.ExtraData())
		if err != nil {
			if oe, ok := errors.AsType[*ssh.OpenChannelError](err); ok {
				_ = nc.Reject(oe.Reason, oe.Message)
			} else {
				_ = nc.Reject(ssh.ConnectionFailed, err.Error())
			}
			continue
		}
		lch, lreqs, err := nc.Accept()
		if err != nil {
			go ssh.DiscardRequests(rreqs)
			_ = rch.Close()
			continue
		}
		wg.Go(func() { bridgeChannel(lch, lreqs, rch, rreqs) })
	}
	wg.Wait()
}

func bridgeChannel(lch ssh.Channel, lreqs <-chan *ssh.Request, rch ssh.Channel, rreqs <-chan *ssh.Request) {
	var clientWG sync.WaitGroup
	// Client -> remote
	clientWG.Go(func() {
		_, _ = io.Copy(rch, lch)
		_ = rch.CloseWrite()
	})
	clientWG.Go(func() {
		for r := range lreqs {
			ok, err := rch.SendRequest(r.Type, r.WantReply, r.Payload)
			if r.WantReply {
				_ = r.Reply(ok && err == nil, nil)
			}
		}
		_ = rch.Close()
	})
	// Remote -> client: drain both stdout and stderr before CloseWrite, since
	// x/crypto/ssh CloseWrite sets sentEOF without synchronization and causes
	// concurrent Stderr writes to race and fail with io.EOF.
	var copyWG sync.WaitGroup
	copyWG.Go(func() {
		var streamsWG sync.WaitGroup
		streamsWG.Go(func() {
			_, _ = io.Copy(lch, rch)
		})
		streamsWG.Go(func() {
			_, _ = io.Copy(lch.Stderr(), rch.Stderr())
		})
		streamsWG.Wait()
		_ = lch.CloseWrite()
	})
	copyWG.Go(func() {
		for r := range rreqs {
			ok, err := lch.SendRequest(r.Type, r.WantReply, r.Payload)
			if r.WantReply {
				_ = r.Reply(ok && err == nil, nil)
			}
		}
	})
	copyWG.Wait()
	_ = lch.Close()
	_ = rch.Close()
	clientWG.Wait()
}

func dialMux(ctx context.Context, sock string, s Conn, authFP string, policy retry.Policy) (v *VM, used bool, permanent bool, err error) {
	d := net.Dialer{Timeout: dialTimeout}
	c, err := d.DialContext(ctx, "unix", sock)
	if err != nil {
		if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) {
			return nil, false, false, nil
		}
		return nil, false, false, nil
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	attempts := max(policy.Attempts, 1)
	waitLimit := time.Duration(attempts)*(dialTimeout+policy.Max) + muxHeaderTimeout
	_ = c.SetWriteDeadline(time.Now().Add(muxHeaderTimeout))
	_ = c.SetReadDeadline(time.Now().Add(waitLimit))

	req := muxRequest{
		Op:       "dial",
		Conn:     s,
		AuthFP:   authFP,
		Attempts: policy.Attempts,
		Probe:    policy.Attempts == 1,
	}
	b, err := json.Marshal(req)
	if err != nil {
		_ = c.Close()
		return nil, true, true, err
	}
	if _, err := c.Write(append(b, '\n')); err != nil {
		_ = c.Close()
		if ctx.Err() != nil {
			return nil, true, false, ctx.Err()
		}
		return nil, true, false, err
	}
	br := bufio.NewReader(c)
	line, err := readMuxLine(br)
	if err != nil {
		_ = c.Close()
		if ctx.Err() != nil {
			return nil, true, false, ctx.Err()
		}
		return nil, true, false, err
	}
	var resp muxResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		_ = c.Close()
		return nil, true, false, errors.New("invalid SSH mux response")
	}
	if !resp.OK {
		_ = c.Close()
		if resp.Fallback {
			return nil, false, false, nil
		}
		if strings.Contains(resp.Error, errHostKey.Error()) {
			return nil, true, true, fmt.Errorf("%w: %s", errHostKey, resp.Error)
		}
		if resp.Permanent {
			return nil, true, true, errors.New(resp.Error)
		}
		return nil, true, false, fmt.Errorf("machine unreachable (stopped, or not up yet): %s", resp.Error)
	}
	hk, algos, err := pinnedHostKey(resp.HostKey)
	if err != nil {
		_ = c.Close()
		return nil, true, true, err
	}
	_ = c.SetDeadline(time.Time{})
	v, err = handshake(ctx, bufConn{Conn: c, r: br}, s.Addr, nil, &ssh.ClientConfig{
		KeyExchanges:      sshKeyExchanges,
		User:              s.User,
		HostKeyCallback:   hk,
		HostKeyAlgorithms: algos,
	})
	if err != nil {
		return nil, true, retry.IsPermanent(err), err
	}
	return v, true, false, nil
}

func muxControl(ctx context.Context, sock string, req muxRequest) (muxResponse, error) {
	var resp muxResponse
	if sock == "" {
		return resp, ErrMuxNotRunning
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	d := net.Dialer{Timeout: 2 * time.Second}
	c, err := d.DialContext(ctx, "unix", sock)
	if err != nil {
		if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) {
			return resp, ErrMuxNotRunning
		}
		return resp, err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	b, err := json.Marshal(req)
	if err != nil {
		return resp, err
	}
	if _, err := c.Write(append(b, '\n')); err != nil {
		return resp, err
	}
	line, err := readMuxLine(bufio.NewReader(c))
	if err != nil {
		return resp, err
	}
	if err := json.Unmarshal(line, &resp); err != nil {
		return resp, errors.New("invalid SSH mux response")
	}
	if !resp.OK {
		return resp, errors.New(resp.Error)
	}
	return resp, nil
}

// MuxStatus returns the active connections held by the mux daemon on sock.
func MuxStatus(ctx context.Context, sock string) ([]MuxConnInfo, error) {
	resp, err := muxControl(ctx, sock, muxRequest{Op: "status"})
	return resp.Connections, err
}

// MuxStop stops the mux daemon on sock.
func MuxStop(ctx context.Context, sock string) error {
	_, err := muxControl(ctx, sock, muxRequest{Op: "stop"})
	return err
}

// MuxEvict drops any pooled mux connection matching conn (no-op when mux is off or stopped).
func MuxEvict(ctx context.Context, conn Conn) {
	sock := muxSocket()
	if sock == "" {
		return
	}
	_, _ = muxControl(ctx, sock, muxRequest{Op: "evict", Conn: conn})
}
