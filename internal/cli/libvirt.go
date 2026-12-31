package cli

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/png"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/echo"
	"github.com/maci0/sortie/internal/libvirt"
	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
	"github.com/maci0/sortie/internal/vnc"
	"golang.org/x/crypto/ssh"
)

func init() {
	addCommand((*App).libvirt, "libvirt [--ui]", "Show and control saved sessions in virt-manager and virsh as virtual machines, with a shell as text console, VNC display, screenshots, and lifecycle actions (start, stop, restart, pause, resume, rename, delete). Prints the connection URI and serves it on a private Unix socket in $XDG_RUNTIME_DIR, or in the session store without one, until interrupted. Requires Linux or macOS.", "libvirt --ui", "non_idempotent", []schemaArg{
		{Name: "--ui", Type: "boolean", Description: "launch virt-manager connected to the URI"},
	})
}

const (
	libvirtLook    = 100 * time.Millisecond // session list poll interval with connected clients
	libvirtRefresh = 5 * time.Second        // session list refresh without change signal
	// Reconnect backoff (libvirtFirst..libvirtRetry); libvirtRetry also bounds Grok agent state polls.
	libvirtFirst  = time.Second
	libvirtRetry  = 30 * time.Second
	libvirtLinger = 5 * time.Minute // keep connections open after last client disconnects
	// libvirtReading bounds wait for next sample; SSH keepalive detects dead links.
	libvirtReading = time.Minute
	// libvirtFresh is the max reading age before a connection is treated as possibly stale.
	libvirtFresh   = 5 * time.Second
	displayTimeout = 10 * time.Second // open display/console on existing connection
	// Total and per-address dial concurrency (sshd MaxStartups defaults to 10); dials slower
	// than libvirtSlow release their global slot so dead machines do not block others.
	libvirtDials     = 128
	libvirtHostDials = 8
	libvirtSlow      = 5 * time.Second
	// libvirtPictures bounds concurrent background VNC prefetches.
	libvirtPictures = 8
	// libvirtGone is how many provider-stopped polls pass before redialing.
	libvirtGone = 20
	// maxReading caps one persisted machine reading (~600 B typical).
	maxReading = 8 << 10
)

// launchVirtManager starts virt-manager connected to uri and returns a wait function.
var launchVirtManager = startVirtManager

func startVirtManager(uri string, stderr io.Writer) (func() error, error) {
	bin, err := exec.LookPath("virt-manager")
	if err != nil {
		return nil, errors.New("virt-manager not found in PATH")
	}
	cmd := exec.Command(bin, "-c", uri)
	if f, ok := stderr.(*os.File); ok {
		cmd.Stderr = f
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start virt-manager: %w", err)
	}
	return cmd.Wait, nil
}

// disabledVirtManagerGraphs returns performance graph kinds disabled in virt-manager's gsettings.
var disabledVirtManagerGraphs = queryDisabledVirtManagerGraphs

func queryDisabledVirtManagerGraphs(ctx context.Context) []string {
	if runtime.GOOS != "linux" {
		return nil
	}
	bin, err := exec.LookPath("gsettings")
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "list-recursively", "org.virt-manager.virt-manager.stats").Output()
	if err != nil {
		return nil
	}
	var off []string
	for line := range strings.SplitSeq(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[2] == "false" {
			switch fields[1] {
			case "enable-memory-poll":
				off = append(off, "memory")
			case "enable-disk-poll":
				off = append(off, "disk")
			case "enable-net-poll":
				off = append(off, "net")
			}
		}
	}
	slices.Sort(off)
	return off
}

func (a *App) hintVirtManagerPolling(ctx context.Context) {
	if off := disabledVirtManagerGraphs(ctx); len(off) > 0 {
		a.step("virt-manager has %s graph polling disabled (enable under Edit -> Preferences -> Polling)", strings.Join(off, "/"))
	}
}

func (a *App) libvirt(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("libvirt", flag.ContinueOnError)
	ui := fs.Bool("ui", false, "")
	if help, err := a.parseFlagsErr(fs, args); help || err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return usageErrf("libvirt takes no arguments")
	}
	if a.json {
		return usageErrf("libvirt requires text output")
	}
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		return errors.New("sortie libvirt requires Linux or macOS")
	}
	path := libvirtSocket(os.Getenv("XDG_RUNTIME_DIR"), a.Store.Dir)
	uri := "qemu+unix:///system?socket=" + url.QueryEscape(path)
	l, err := listenPrivate(ctx, path)
	if err != nil {
		if *ui && errors.Is(err, errAlreadyRunning) {
			waitUI, launchErr := launchVirtManager(uri, a.Err)
			if launchErr != nil {
				return launchErr
			}
			go func() { _ = waitUI() }()
			if _, werr := fmt.Fprintf(a.Out, "%s\n", uri); werr != nil {
				return werr
			}
			a.step("connected virt-manager to running sortie libvirt")
			a.hintVirtManagerPolling(ctx)
			return nil
		}
		return fmt.Errorf("listen on %s: %w", textbound.DisplayPath(path), textbound.RedactFSErr(err))
	}
	if *ui {
		waitUI, err := launchVirtManager(uri, a.Err)
		if err != nil {
			l.Close()
			return err
		}
		go func() {
			if err := waitUI(); err != nil && ctx.Err() == nil {
				a.step("virt-manager exited: %v", err)
			}
		}()
	}
	if _, err := fmt.Fprintf(a.Out, "%s\n", uri); err != nil {
		l.Close()
		return err
	}
	if *ui {
		a.step("serving sessions, launched virt-manager")
		a.hintVirtManagerPolling(ctx)
	} else {
		a.step("serving sessions, connect with: virt-manager -c '%s'", uri)
	}
	return a.serveLibvirt(ctx, l)
}

// libvirtSocket is in the user's runtime directory, or in the session store where there is none.
func libvirtSocket(runtimeDir, store string) string {
	if filepath.IsAbs(runtimeDir) {
		return filepath.Join(runtimeDir, "sortie", "libvirt.sock")
	}
	return filepath.Join(store, "libvirt", "libvirt.sock")
}

// listenPrivate listens in a directory only the user can enter, so no other user can connect, not even
// before the socket has its own mode. It replaces a socket nobody listens on.
func listenPrivate(ctx context.Context, path string) (net.Listener, error) {
	return listenPrivateAs(ctx, path, "sortie libvirt")
}

var errAlreadyRunning = errors.New("already running")

func listenPrivateAs(ctx context.Context, path, name string) (net.Listener, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	di, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !di.IsDir() {
		return nil, errors.New("the socket directory is not a directory")
	}
	if err := os.Chmod(dir, 0o700); err != nil { // fails for a directory of another user
		return nil, err
	}
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode().Type() != os.ModeSocket {
			return nil, errors.New("the socket path exists and is no socket")
		}
		var d net.Dialer
		if c, err := d.DialContext(ctx, "unix", path); err == nil {
			c.Close()
			return nil, fmt.Errorf("%s is %w", name, errAlreadyRunning)
		} else if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

// machine is the last reading of one session.
type machine struct {
	state    libvirt.State
	forced   bool // last local stop used Destroy
	hardware libvirt.Hardware
	diskUsed uint64 // KiB
	system   string // name of the operating system
	kernel   string
	hostname string // guest hostname from uname -n
	xvnc     uint16 // port of a VNC server that outlives its viewers
	sample   libvirt.Sample
	raw      string // what parseMachine read, to be saved
}

// facts leaves out what changes with each reading.
func (m machine) facts() machine {
	return machine{hardware: m.hardware, system: m.system, kernel: m.kernel, hostname: m.hostname}
}

// libvirtWatch reads machines while a client is connected.
type libvirtWatch struct {
	a        *App
	srv      *libvirt.Server
	slots    chan struct{} // limits connection attempts
	loading  chan struct{} // limits the pictures fetched at once
	changed  chan struct{}
	syncMu   sync.Mutex         // serializes sessions + srv.Update so actions and run never reorder updates
	sessions []*session.Session // guarded by syncMu
	mu       sync.Mutex
	hosts    map[string]chan struct{} // limits the attempts at each address
	hostRefs map[string]int           // active or waiting slot callers per address
	uuids    map[string]libvirt.UUID  // cached derived UUID per session ID
	byUUID   map[libvirt.UUID]string  // reverse lookup for targeted Store.Load
	seen     map[string]machine
	unsaved  bool                          // seen has other facts than the file
	links    map[string]*link              // open connections of the readers
	opening  map[string]chan struct{}      // closed when a reader's attempt to connect ends
	readers  map[string]context.CancelFunc // cancels an active reader on pause, stop, delete, or redial
	paused   map[string]bool               // sessions paused via libvirt Suspend
	stopped  map[string]bool               // sessions stopped via libvirt Shutdown/Destroy
	deleting map[string]bool               // sessions currently being removed via libvirt Delete

	agentsMu sync.Mutex // also held while reading them
	agents   map[string]backend.Status
	agentsAt time.Time
}

func newLibvirtWatch(a *App) *libvirtWatch {
	w := &libvirtWatch{a: a, slots: make(chan struct{}, libvirtDials), loading: make(chan struct{}, libvirtPictures), changed: make(chan struct{}, 1),
		hosts: map[string]chan struct{}{}, hostRefs: map[string]int{}, uuids: map[string]libvirt.UUID{}, byUUID: map[libvirt.UUID]string{},
		seen: map[string]machine{}, links: map[string]*link{}, opening: map[string]chan struct{}{},
		readers: map[string]context.CancelFunc{}, paused: map[string]bool{}, stopped: map[string]bool{}, deleting: map[string]bool{}}
	w.srv = &libvirt.Server{
		Connected:  w.wake,
		Console:    w.console,
		Graphics:   w.graphics,
		Screenshot: w.screenshot,
		Start:      w.start,
		Stop:       w.stop,
		Reboot:     w.reboot,
		Suspend:    w.suspend,
		Resume:     w.resume,
		Wake:       w.wakeDomain,
		Delete:     w.delete,
		Rename:     w.rename,
		Edit:       w.edit,
	}
	return w
}

func (w *libvirtWatch) file() string { return filepath.Join(w.a.Store.Dir, "libvirt", "machines.json") }

// load takes the last readings of an earlier run, whose states are unknown now. A file it cannot use is as
// good as none, since the machines are read again.
func (w *libvirtWatch) load() {
	var saved map[string]string
	if readRegularJSON(w.file(), 64<<20, &saved) != nil {
		return
	}
	for id, raw := range saved {
		if m, err := parseMachine(machine{}, raw, time.Time{}); err == nil {
			m.state, m.sample = libvirt.Paused, libvirt.Sample{}
			w.seen[id] = m
		}
	}
}

// save writes the last reading of each machine if its facts changed.
func (w *libvirtWatch) save() error {
	w.mu.Lock()
	unsaved := w.unsaved
	w.unsaved = false
	saved := make(map[string]string, len(w.seen))
	for id, m := range w.seen {
		if m.raw != "" && len(m.raw) <= maxReading {
			saved[id] = m.raw
		}
	}
	w.mu.Unlock()
	if !unsaved {
		return nil
	}
	b, err := json.Marshal(saved)
	if err != nil {
		return err
	}
	return publishFleetFile(w.file(), b, false)
}

// slot waits until addr may be dialed. The caller calls done after the attempt.
func (w *libvirtWatch) slot(ctx context.Context, addr string) (done func(), err error) {
	w.mu.Lock()
	if w.hosts == nil {
		w.hosts = map[string]chan struct{}{}
	}
	if w.hostRefs == nil {
		w.hostRefs = map[string]int{}
	}
	host := w.hosts[addr]
	if host == nil {
		host = make(chan struct{}, libvirtHostDials)
		w.hosts[addr] = host
	}
	w.hostRefs[addr]++
	w.mu.Unlock()
	releaseHost := func() {
		w.mu.Lock()
		w.hostRefs[addr]--
		if w.hostRefs[addr] == 0 {
			delete(w.hostRefs, addr)
		}
		w.mu.Unlock()
	}
	select {
	case host <- struct{}{}:
	case <-ctx.Done():
		releaseHost()
		return nil, ctx.Err()
	}
	select {
	case w.slots <- struct{}{}:
	case <-ctx.Done():
		<-host
		releaseHost()
		return nil, ctx.Err()
	}
	free := sync.OnceFunc(func() { <-w.slots })
	slow := time.AfterFunc(libvirtSlow, free)
	return func() { slow.Stop(); free(); <-host; releaseHost() }, nil
}

// link is the SSH connection of a reader. Consoles and displays use it too, since a new one takes seconds.
type link struct {
	v     *vm.VM
	ready ready
	users int       // guarded by libvirtWatch.mu
	heard time.Time // the last reading, guarded by libvirtWatch.mu
}

func newLink(v *vm.VM) *link {
	return &link{v: v, users: 1, ready: ready{newSpare(func(sh *shell) { sh.stop() }), newSpare((*vnc.Server).Close)}}
}

// alive tells whether nothing speaks against the connection.
func (w *libvirtWatch) alive(l *link) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return l.heard.IsZero() || w.a.now().Sub(l.heard) < libvirtFresh
}

// opened waits for a reader that is connecting to a machine, since it is done before a second connection is.
func (w *libvirtWatch) opened(ctx context.Context, id string) {
	w.mu.Lock()
	opening := w.opening[id]
	w.mu.Unlock()
	if opening != nil {
		select {
		case <-opening:
		case <-ctx.Done():
		}
	}
}

// borrow returns the open connection to a machine, or nil without one. The caller gives it back.
func (w *libvirtWatch) borrow(id string) *link {
	w.mu.Lock()
	defer w.mu.Unlock()
	l := w.links[id]
	if l != nil {
		l.users++
	}
	return l
}

func (w *libvirtWatch) giveBack(l *link) {
	w.mu.Lock()
	l.users--
	unused := l.users == 0
	w.mu.Unlock()
	if unused {
		l.v.Close()
	}
}

func (a *App) serveLibvirt(ctx context.Context, l net.Listener) error {
	// Most of the memory are pictures, which by default could take twice as much before garbage is collected.
	defer debug.SetGCPercent(debug.SetGCPercent(25))
	ctx, cancel := context.WithCancel(ctx)
	host, err := os.Hostname()
	if err != nil {
		host = "localhost"
	}
	w := newLibvirtWatch(a)
	w.load()
	w.srv.Hostname = "sortie on " + host
	sessions, err := a.readableSessions()
	if err != nil {
		cancel()
		l.Close()
		return err
	}
	w.syncMu.Lock()
	w.sessions = sessions
	w.srv.Update(w.domains(sessions))
	w.syncMu.Unlock()
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	wg.Go(func() { w.run(ctx, sessions) })
	return w.srv.Serve(ctx, l)
}

func (w *libvirtWatch) wake() {
	select {
	case w.changed <- struct{}{}:
	default:
	}
}

func (w *libvirtWatch) currentSessions() []*session.Session {
	w.syncMu.Lock()
	defer w.syncMu.Unlock()
	return w.sessions
}

func (w *libvirtWatch) updateDomains() {
	w.syncMu.Lock()
	defer w.syncMu.Unlock()
	w.srv.Update(w.domains(w.sessions))
}

func (w *libvirtWatch) syncSessions() ([]*session.Session, error) {
	w.syncMu.Lock()
	defer w.syncMu.Unlock()
	all, err := w.a.Store.List()
	if err == nil || len(all) > 0 { // a failed listing removes no domain
		w.sessions = all
		w.srv.Update(w.domains(all))
	}
	return w.sessions, err
}

func (w *libvirtWatch) isHeldLocked(id string) bool {
	return w.paused[id] || w.stopped[id] || w.deleting[id]
}

// stopReaderLocked cancels an active reader for id. The caller holds w.mu.
func (w *libvirtWatch) stopReaderLocked(id string) {
	if stop := w.readers[id]; stop != nil {
		stop()
		delete(w.readers, id)
	}
}

// run keeps the domains current. It has one reader per session, shortly before the first client comes, while
// clients are connected and shortly after.
func (w *libvirtWatch) run(ctx context.Context, sessions []*session.Session) {
	w.syncMu.Lock()
	w.sessions = sessions
	w.syncMu.Unlock()
	var warned string
	warn := func(err error) {
		text := ""
		if err != nil {
			if text = unreadable(err); text != warned {
				w.a.writeErrLocked(text + "\n")
			}
		}
		warned = text
	}
	defer func() { warn(w.save()) }()
	var wg sync.WaitGroup
	defer wg.Wait()
	ask := func(sessions []*session.Session) { wg.Go(func() { w.ask(ctx, sessions) }) }
	type reader struct {
		ctx     context.Context
		stop    context.CancelFunc
		address string
	}
	readers := map[string]reader{}
	defer func() {
		for _, r := range readers {
			r.stop()
		}
	}()
	every := libvirtRefresh
	tick := time.NewTicker(every)
	defer tick.Stop()
	var listed, stored time.Time // when the sessions were read, and the time of their directory then
	used := w.a.now()            // the start, then when a client was last connected
	asked := false
	for {
		sessions = w.currentSessions()
		active := w.srv.Clients() > 0
		if active {
			used = w.a.now()
		}
		connected := w.a.now().Sub(used) < libvirtLinger
		if !connected {
			asked = false
		} else if !asked {
			asked = true
			ask(sessions)
		}
		live := make(map[string]bool, len(sessions))
		for _, s := range sessions {
			address := s.Transport + " " + s.User + " " + s.Addr
			r, ok := readers[s.ID]
			if ok && (r.address != address || r.ctx.Err() != nil) { // address arrived or action requested a redial
				r.stop()
				ok = false
			}
			w.mu.Lock()
			held := w.isHeldLocked(s.ID)
			live[s.ID] = connected && !held
			var startCtx context.Context
			if connected && !held && !ok {
				rctx, stop := context.WithCancel(ctx)
				readers[s.ID] = reader{rctx, stop, address}
				w.readers[s.ID] = stop
				startCtx = rctx
			}
			w.mu.Unlock()
			if startCtx != nil {
				wg.Go(func() { w.read(startCtx, s.ID) })
			}
		}
		for id, r := range readers {
			if !live[id] {
				r.stop()
				w.mu.Lock()
				delete(w.readers, id)
				w.mu.Unlock()
				delete(readers, id)
			}
		}
		w.updateDomains()
		want := libvirtRefresh
		if active {
			want = libvirtLook
		}
		if want != every {
			every = want
			tick.Reset(every)
		}
		for woken := false; !woken; {
			select {
			case <-ctx.Done():
				return
			case <-w.changed:
				woken = true
			case <-tick.C:
			}
			now, changed := w.a.now(), stored
			if fi, err := os.Stat(w.a.Store.Dir); err == nil { // every session is saved as a new file
				changed = fi.ModTime()
			}
			if changed.Equal(stored) && now.Sub(listed) < libvirtRefresh {
				continue
			}
			listed, stored, woken = now, changed, true
			_, err := w.syncSessions()
			warn(errors.Join(err, w.save()))
		}
	}
}

func (w *libvirtWatch) cacheUUIDLocked(id string, u libvirt.UUID) {
	if w.uuids == nil {
		w.uuids = map[string]libvirt.UUID{}
	}
	if w.byUUID == nil {
		w.byUUID = map[libvirt.UUID]string{}
	}
	w.uuids[id] = u
	w.byUUID[u] = id
}

func (w *libvirtWatch) uuidLocked(id string) libvirt.UUID {
	if u, ok := w.uuids[id]; ok {
		return u
	}
	u := sessionUUID(id)
	w.cacheUUIDLocked(id, u)
	return u
}

func (w *libvirtWatch) set(ctx context.Context, id string, m machine) {
	var wakePicture *spare[vnc.Server]
	w.mu.Lock()
	if ctx.Err() != nil || w.isHeldLocked(id) {
		w.mu.Unlock()
		return
	}
	old := w.seen[id]
	w.unsaved = w.unsaved || m.facts() != old.facts()
	w.seen[id] = m
	if m.xvnc != 0 && old.xvnc == 0 {
		if l := w.links[id]; l != nil {
			wakePicture = l.ready.picture
		}
	}
	u := w.uuidLocked(id)
	w.mu.Unlock()
	if wakePicture != nil {
		wakePicture.nudge()
	}
	if m.state == old.state && m.diskUsed == old.diskUsed && m.facts() == old.facts() {
		w.srv.SetSample(u, m.sample) // most readings, which come every second from every machine
		return
	}
	w.wake()
}

// lost keeps what is known about a machine that does not answer, except its display and use.
func (w *libvirtWatch) lost(ctx context.Context, id string, state libvirt.State) {
	w.mu.Lock()
	m := w.seen[id]
	w.mu.Unlock()
	m.state, m.sample, m.hardware.VNC = state, libvirt.Sample{}, 0
	w.set(ctx, id, m)
}

// agentStates returns the states of all Grok agents, which one call reads, or nil if that fails.
func (w *libvirtWatch) agentStates(ctx context.Context) map[string]backend.Status {
	w.agentsMu.Lock()
	defer w.agentsMu.Unlock()
	if now := w.a.now(); w.agentsAt.IsZero() || now.Sub(w.agentsAt) >= libvirtRetry {
		call, stop := context.WithTimeout(ctx, probeTimeout)
		defer stop()
		states, err := grokAgentStates(call)
		if ctx.Err() != nil { // the reader that asked has ended, not the others
			return nil
		}
		if err != nil {
			states = nil
		}
		w.agents, w.agentsAt = states, now
	}
	return w.agents
}

// ask shows the states of the Grok agents until their machines are read, which takes longer.
func (w *libvirtWatch) ask(ctx context.Context, sessions []*session.Session) {
	if !slices.ContainsFunc(sessions, func(s *session.Session) bool { return s.Backend == "grok" }) {
		return
	}
	states := w.agentStates(ctx)
	changed := false
	w.mu.Lock()
	for _, s := range sessions {
		if st, ok := states[s.Agent]; ok && s.Backend == "grok" && w.links[s.ID] == nil && !w.isHeldLocked(s.ID) {
			old := w.seen[s.ID]
			m := old
			m.state, m.sample = domainState(displayMachineState(s, st)), libvirt.Sample{}
			if m != old {
				w.seen[s.ID] = m
				changed = true
			}
		}
	}
	w.mu.Unlock()
	if changed {
		w.wake()
	}
}

// read keeps one SSH connection to a machine and samples it until ctx ends.
func (w *libvirtWatch) read(ctx context.Context, id string) {
	delay := libvirtFirst
	for {
		if s, err := w.a.Store.Load(id); err == nil && w.connect(ctx, s) {
			delay = libvirtFirst
		}
		if w.a.sleep(ctx, delay) != nil {
			return
		}
		delay = min(2*delay, libvirtRetry)
	}
}

// connect samples s until the connection ends, and tells whether the machine answered or is back.
func (w *libvirtWatch) connect(ctx context.Context, s *session.Session) bool {
	opening := make(chan struct{})
	w.mu.Lock()
	w.opening[s.ID] = opening
	w.mu.Unlock()
	opened := sync.OnceFunc(func() {
		w.mu.Lock()
		if w.opening[s.ID] == opening { // not that of another reader after a change of the address
			delete(w.opening, s.ID)
		}
		w.mu.Unlock()
		close(opening)
	})
	defer opened()
	done, err := w.slot(ctx, s.Addr)
	if err != nil {
		return false
	}
	dial, stop := context.WithTimeout(ctx, versionProbeTimeout)
	v, err := vm.Probe(dial, connOf(s))
	stop()
	done()
	if err != nil {
		opened()
		for i := range libvirtGone {
			state := w.providerState(ctx, s)
			w.lost(ctx, s.ID, state)
			if state != libvirt.Shutoff && state != libvirt.Crashed {
				return i > 0
			}
			if w.a.sleep(ctx, libvirtRetry) != nil {
				break
			}
		}
		return false
	}
	l := newLink(v)
	w.mu.Lock()
	w.links[s.ID] = l
	w.mu.Unlock()
	opened()
	defer func() {
		w.mu.Lock()
		if w.links[s.ID] == l {
			delete(w.links, s.ID)
		}
		w.mu.Unlock()
		w.giveBack(l)
	}()
	var wg sync.WaitGroup
	defer wg.Wait()
	ctx, stop = context.WithCancel(ctx)
	defer stop()
	read := make(chan struct{})
	first := sync.OnceFunc(func() { close(read) })
	wg.Go(func() {
		select {
		case <-read: // the reader's session comes first, a machine can refuse a second one
			w.prepare(ctx, s, l)
		case <-ctx.Done():
		}
	})
	answered := false
	for w.stream(ctx, s, l, first) {
		answered = true // but it has no Linux counters
		w.set(ctx, s.ID, machine{state: libvirt.Running})
		first()
		if w.a.sleep(ctx, libvirtRetry) != nil {
			break
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return answered || !l.heard.IsZero()
}

// stream takes readings until they end, and tells whether that was not for the connection. It calls first after
// the first one.
func (w *libvirtWatch) stream(ctx context.Context, s *session.Session, l *link, first func()) bool {
	run, err := l.v.OpenSession(ctx)
	if err != nil {
		return false
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	late := time.AfterFunc(libvirtReading, stop)
	defer late.Stop()
	var last machine
	err = run(ctx, libvirtSample, nil, &readings{each: func(raw string) error {
		now, base := w.a.now(), last
		full := strings.Contains(raw, "\nall\n")
		if full {
			base = machine{}
		}
		m, err := parseMachine(base, raw, now)
		if err != nil {
			return err
		}
		if full {
			m.raw = raw
		}
		late.Reset(libvirtReading)
		w.mu.Lock()
		l.heard = now
		w.mu.Unlock()
		last = m
		w.set(ctx, s.ID, m)
		first()
		return nil
	}})
	_, exited := errors.AsType[*ssh.ExitError](err)
	return err == nil || exited || errors.Is(err, errReading)
}

// providerState is for a machine that does not answer.
func (w *libvirtWatch) providerState(ctx context.Context, s *session.Session) libvirt.State {
	if s.Backend == "ssh" { // whose status is another SSH connection
		return libvirt.Paused
	}
	if s.Backend == "grok" {
		states := w.agentStates(ctx)
		if st, ok := states[s.Agent]; ok || states == nil {
			return domainState(st)
		}
	}
	b, err := backendFor(s)
	if err != nil {
		return libvirt.Paused
	}
	done, err := w.slot(ctx, s.Addr) // a provider can be a program
	if err != nil {
		return libvirt.Paused
	}
	defer done()
	ctx, stop := context.WithTimeout(ctx, probeTimeout)
	defer stop()
	st, _ := backend.StatusErrOf(ctx, b, s)
	return domainState(st)
}

// domainState maps a machine that SSH does not reach. libvirt clients show a domain without a state as
// running, so an unknown or turn-ended (suspended) one is paused; only Stopped is shutoff.
func domainState(st backend.Status) libvirt.State {
	switch st {
	case backend.Running:
		return libvirt.Running
	case backend.Stopped:
		return libvirt.Shutoff
	case backend.Failed, backend.Refused:
		return libvirt.Crashed
	}
	return libvirt.Paused
}

func (w *libvirtWatch) session(id libvirt.UUID) (*session.Session, error) {
	w.mu.Lock()
	sid := w.byUUID[id]
	w.mu.Unlock()
	if sid != "" {
		if s, err := w.a.Store.Load(sid); err == nil {
			return s, nil
		}
	}
	all, err := w.a.Store.List()
	for _, s := range all {
		if u := sessionUUID(s.ID); u == id {
			w.mu.Lock()
			w.cacheUUIDLocked(s.ID, u)
			w.mu.Unlock()
			return s, nil
		}
	}
	return nil, errors.Join(errors.New("no such session"), err)
}

// shown words an error for a client's window.
func shown(err error) error {
	return errors.New(textbound.SingleLine(textbound.RedactHome(err.Error())))
}

// console runs the shell of sortie ssh.
func (w *libvirtWatch) console(ctx context.Context, id libvirt.UUID, in io.Reader, out io.Writer) error {
	s, err := w.session(id)
	if err != nil {
		return shown(err)
	}
	run, done, err := w.terminal(ctx, s)
	if err != nil {
		return shown(err)
	}
	defer done()
	defer w.a.resumeWhile(ctx, s)()
	err = run(ctx, in, out)
	if _, exited := errors.AsType[*ssh.ExitError](err); err == nil || exited {
		return nil // the status of the last command, as in a shell
	}
	return shown(err)
}

// consoleCommand is the shell of a console. One that is ready before it is needed ends if it cannot be what the
// console shows.
func consoleCommand(s *session.Session, ready bool) string {
	cmd := `test -t 0 || test -n "$SSH_TTY" || { echo 'the machine refused a terminal'; exit 1; }; `
	if s.Gauntlet() {
		cmd += "cd " + remote.Path(s.Workdir) + " 2>/dev/null"
		if ready {
			cmd += " || exit 0"
		}
		cmd += "; "
	}
	return cmd + loginShell
}

type terminal = func(ctx context.Context, in io.Reader, out io.Writer) error

// terminal returns the shell that is ready at the reader's connection, else opens one there, or without a
// working one on a new connection. The caller calls done after it.
func (w *libvirtWatch) terminal(ctx context.Context, s *session.Session) (run terminal, done func(), err error) {
	open := func(ctx context.Context, v *vm.VM) (terminal, error) {
		start := time.Now()
		run, err := v.OpenTerminal(ctx)
		rtt := time.Since(start)
		return func(ctx context.Context, in io.Reader, out io.Writer) error {
			t := echo.New(in, out, rtt)
			return run(ctx, consoleCommand(s, false), t, t)
		}, err
	}
	w.opened(ctx, s.ID)
	if l := w.borrow(s.ID); l != nil {
		if w.alive(l) {
			if sh, free := l.ready.shell.take(); sh != nil {
				free(nil) // so that the next console has one too, even right after this one
				return sh.serve, func() { w.giveBack(l) }, nil
			}
			// Its end closes the connection, which displays can share, so it does not come from the client.
			opening, stop := context.WithTimeout(context.WithoutCancel(ctx), displayTimeout)
			run, err := open(opening, l.v)
			stop()
			if err == nil {
				return run, func() { w.giveBack(l) }, nil
			}
		}
		w.giveBack(l) // it may be lost without either side knowing yet
	}
	v, err := vm.Dial(ctx, connOf(s))
	if err != nil {
		return nil, nil, err
	}
	if run, err = open(ctx, v); err != nil {
		v.Close()
		return nil, nil, err
	}
	return run, v.Close, nil
}

// graphics serves the VNC display of a machine to a viewer. A viewer cannot show why that failed, so the
// terminal of sortie libvirt does.
func (w *libvirtWatch) graphics(ctx context.Context, id libvirt.UUID, viewer net.Conn) {
	s, err := w.session(id)
	if err == nil {
		err = w.display(ctx, s, viewer)
	}
	if err != nil && ctx.Err() == nil {
		name := id.String()
		if s != nil {
			name = cmp.Or(s.Name, s.ID)
		}
		w.a.step("display of %s: %v", name, err)
	}
}

// display returns an error only if it did not reach the server.
func (w *libvirtWatch) display(ctx context.Context, s *session.Session, viewer net.Conn) error {
	w.mu.Lock()
	port := w.seen[s.ID].hardware.VNC
	w.mu.Unlock()
	if port == 0 {
		return errors.New("the machine has no VNC server")
	}
	w.opened(ctx, s.ID)
	if l := w.borrow(s.ID); l != nil {
		if w.alive(l) {
			l.ready.picture.wait(ctx) // a second connection would slow both down
			if p, free := l.ready.picture.take(); p != nil {
				defer w.giveBack(l)
				next, _ := p.Serve(viewer)
				free(next)
				return nil
			}
			if serve, err := w.openDisplay(ctx, l.v, port); err == nil {
				defer w.giveBack(l)
				if next := serve(viewer); next != nil && w.xvnc(s.ID) == port {
					l.ready.picture.offer(next)
				} else if next != nil {
					next.Close()
				}
				return nil
			}
			// The connection may be lost without either side knowing yet.
		}
		w.giveBack(l)
	}
	dial, stop := context.WithTimeout(ctx, versionProbeTimeout)
	defer stop()
	v, err := vm.Probe(dial, connOf(s))
	if err != nil {
		return err
	}
	defer v.Close()
	serve, err := w.openDisplay(ctx, v, port)
	if err != nil {
		return err
	}
	if next := serve(viewer); next != nil {
		next.Close()
	}
	return nil
}

// openDisplay connects to a VNC server and returns what serves it to a viewer: accelerated, or for a
// server that wants a password or is too old, byte for byte. That returns the server if it can serve the next viewer.
func (w *libvirtWatch) openDisplay(ctx context.Context, v *vm.VM, port uint16) (func(net.Conn) *vnc.Server, error) {
	srv, err := dialDisplay(ctx, v, port)
	if err == nil {
		return func(c net.Conn) *vnc.Server {
			next, _ := srv.Serve(c)
			return next
		}, nil
	}
	ctx, stop := context.WithTimeout(ctx, displayTimeout)
	defer stop()
	d, err := v.DialLoopback(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port))))
	if err != nil {
		return nil, err
	}
	return func(c net.Conn) *vnc.Server {
		defer d.Close()
		relay(c, d)
		return nil
	}, nil
}

func (w *libvirtWatch) screenshot(ctx context.Context, id libvirt.UUID) ([]byte, string, error) {
	s, err := w.session(id)
	if err != nil {
		return nil, "", shown(err)
	}
	img, err := w.capture(ctx, s)
	if err != nil {
		return nil, "", shown(err)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, "", shown(err)
	}
	return buf.Bytes(), "image/png", nil
}

func (w *libvirtWatch) capture(ctx context.Context, s *session.Session) (*image.RGBA, error) {
	w.mu.Lock()
	port := w.seen[s.ID].hardware.VNC
	w.mu.Unlock()
	if port != 0 {
		if l := w.borrow(s.ID); l != nil {
			var img *image.RGBA
			var err error
			if w.alive(l) {
				img, err = captureVNC(ctx, l.v, port)
			}
			w.giveBack(l)
			if img != nil && err == nil {
				return img, nil
			}
		}
	}
	return captureSession(ctx, s)
}

func (w *libvirtWatch) start(ctx context.Context, id libvirt.UUID) error {
	s, err := w.session(id)
	if err != nil {
		return shown(err)
	}
	w.mu.Lock()
	wasStopped := w.stopped[s.ID]
	connected := w.links[s.ID] != nil
	w.mu.Unlock()

	switch {
	case !connected && canWake(s):
		if s.NoHold {
			err = w.a.control(ctx, s, "wake")
		} else {
			err = w.a.control(ctx, s, "resume")
			if err == nil {
				_ = w.a.control(ctx, s, "wake")
			}
		}
		if err != nil {
			return shown(err)
		}
		if wasStopped && s.Runs() && !s.Gauntlet() {
			if err := w.a.control(ctx, s, "start"); err != nil {
				return shown(err)
			}
		}
	case s.Runs():
		if err := w.a.control(ctx, s, "start"); err != nil {
			return shown(err)
		}
	case !wasStopped:
		if err := w.a.control(ctx, s, "start"); err != nil {
			return shown(err)
		}
	}

	w.mu.Lock()
	delete(w.paused, s.ID)
	delete(w.stopped, s.ID)
	m := w.seen[s.ID]
	m.state = libvirt.Running
	w.seen[s.ID] = m
	w.stopReaderLocked(s.ID)
	w.mu.Unlock()
	w.updateDomains()
	w.wake()
	return nil
}

func (w *libvirtWatch) stop(ctx context.Context, id libvirt.UUID, force bool) error {
	s, err := w.session(id)
	if err != nil {
		return shown(err)
	}
	w.mu.Lock()
	connected := w.links[s.ID] != nil
	w.mu.Unlock()

	switch {
	case s.Runs():
		if !force || connected {
			if err := w.a.control(ctx, s, "stop"); err != nil && !force {
				return shown(err)
			}
		}
	case s.Backend == "grok" && s.Agent != "":
		if !s.NoHold {
			if err := w.a.control(ctx, s, "pause"); err != nil && !force {
				return shown(err)
			}
		}
	case !force:
		return shown(w.a.control(ctx, s, "stop"))
	}

	w.mu.Lock()
	delete(w.paused, s.ID)
	w.stopped[s.ID] = true
	m := w.seen[s.ID]
	m.forced = force
	m.state, m.sample, m.hardware.VNC = libvirt.Shutoff, libvirt.Sample{}, 0
	w.seen[s.ID] = m
	w.stopReaderLocked(s.ID)
	w.mu.Unlock()
	w.updateDomains()
	w.wake()
	return nil
}

func (w *libvirtWatch) reboot(ctx context.Context, id libvirt.UUID, _ bool) error {
	s, err := w.session(id)
	if err != nil {
		return shown(err)
	}
	if err := w.a.control(ctx, s, "restart"); err != nil {
		return shown(err)
	}
	w.mu.Lock()
	delete(w.paused, s.ID)
	delete(w.stopped, s.ID)
	w.mu.Unlock()
	w.updateDomains()
	w.wake()
	return nil
}

func (w *libvirtWatch) suspend(ctx context.Context, id libvirt.UUID) error {
	s, err := w.session(id)
	if err != nil {
		return shown(err)
	}
	if err := w.a.control(ctx, s, "pause"); err != nil {
		return shown(err)
	}
	w.mu.Lock()
	delete(w.stopped, s.ID)
	w.paused[s.ID] = true
	m := w.seen[s.ID]
	m.state, m.sample, m.hardware.VNC = libvirt.Paused, libvirt.Sample{}, 0
	w.seen[s.ID] = m
	w.stopReaderLocked(s.ID)
	w.mu.Unlock()
	w.updateDomains()
	w.wake()
	return nil
}

func (w *libvirtWatch) resume(ctx context.Context, id libvirt.UUID) error {
	s, err := w.session(id)
	if err != nil {
		return shown(err)
	}
	if err := w.a.control(ctx, s, "resume"); err != nil {
		return shown(err)
	}
	if canWake(s) {
		_ = w.a.control(ctx, s, "wake")
	}
	w.mu.Lock()
	delete(w.paused, s.ID)
	delete(w.stopped, s.ID)
	m := w.seen[s.ID]
	m.state = libvirt.Running
	w.seen[s.ID] = m
	w.stopReaderLocked(s.ID)
	w.mu.Unlock()
	w.updateDomains()
	w.wake()
	return nil
}

func (w *libvirtWatch) wakeDomain(ctx context.Context, id libvirt.UUID) error {
	s, err := w.session(id)
	if err != nil {
		return shown(err)
	}
	if err := w.a.control(ctx, s, "wake"); err != nil {
		return shown(err)
	}
	w.mu.Lock()
	delete(w.paused, s.ID)
	delete(w.stopped, s.ID)
	m := w.seen[s.ID]
	m.state = libvirt.Running
	w.seen[s.ID] = m
	w.stopReaderLocked(s.ID)
	w.mu.Unlock()
	w.updateDomains()
	w.wake()
	return nil
}

func (w *libvirtWatch) delete(ctx context.Context, id libvirt.UUID) error {
	s, err := w.session(id)
	if err != nil {
		return shown(err)
	}
	w.mu.Lock()
	if w.deleting[s.ID] {
		w.mu.Unlock()
		return errors.New("session is already being removed")
	}
	w.deleting[s.ID] = true
	w.stopReaderLocked(s.ID)
	w.mu.Unlock()
	removed := false
	defer func() {
		w.mu.Lock()
		delete(w.deleting, s.ID)
		if removed {
			delete(w.paused, s.ID)
			delete(w.stopped, s.ID)
		}
		w.mu.Unlock()
		if !removed {
			w.wake()
		}
	}()
	gh := ghLazy{app: w.a}
	client := gh.forSession(ctx, s)
	if s.DeployKeyID != 0 && client == nil {
		return shown(fmt.Errorf("deploy key %d cannot be deleted without a GitHub token: %w (it was not removed)", s.DeployKeyID, gh.cause))
	}
	if err := w.a.removeOne(ctx, s, client, !s.Gauntlet(), &keySweep{}); err != nil {
		return shown(err)
	}
	removed = true
	_, _ = w.syncSessions()
	w.wake()
	return nil
}

func (w *libvirtWatch) rename(_ context.Context, id libvirt.UUID, name string) error {
	if !session.ValidName(name) {
		return shown(usageErrf("invalid NAME (%s)", nameRules))
	}
	s, err := w.session(id)
	if err != nil {
		return shown(err)
	}
	if err := w.a.Store.Rename(s.ID, name); err != nil {
		return shown(err)
	}
	_, _ = w.syncSessions()
	w.wake()
	return nil
}

func (w *libvirtWatch) edit(_ context.Context, id libvirt.UUID, edit libvirt.DomainEdit) error {
	if edit.Name != "" && !session.ValidName(edit.Name) {
		return shown(usageErrf("invalid NAME (%s)", nameRules))
	}
	s, err := w.session(id)
	if err != nil {
		return shown(err)
	}
	var labels []string
	var labelsChanged bool
	if edit.HasDescription {
		w.mu.Lock()
		m := w.seen[s.ID]
		w.mu.Unlock()
		labels, labelsChanged, err = parseLabelsEdit(describe(s, m), edit.Description)
		if err != nil {
			return shown(err)
		}
	}
	if edit.Name != "" && edit.Name != cmp.Or(s.Name, s.ID) {
		if err := w.a.Store.Rename(s.ID, edit.Name); err != nil {
			return shown(err)
		}
	}
	if labelsChanged {
		cur, err := w.a.Store.Load(s.ID)
		if err != nil {
			return shown(err)
		}
		cur.Labels = labels
		if err := w.a.Store.Save(cur); err != nil {
			return shown(err)
		}
	}
	_, _ = w.syncSessions()
	w.wake()
	return nil
}

// parseLabelsEdit extracts updated session labels from an edited domain description. It accepts
// editing the "Labels:" line inside the generated description, a standalone "Labels: k=v, ..."
// line, a bare list of valid KEY=VALUE labels, or an empty string to clear all labels.
func parseLabelsEdit(currentDesc, submitted string) ([]string, bool, error) {
	norm := func(s string) string { return strings.TrimRight(strings.ReplaceAll(s, "\r\n", "\n"), "\n") }
	cur, sub := norm(currentDesc), norm(submitted)
	if sub == cur {
		return nil, false, nil
	}
	if strings.TrimSpace(sub) == "" {
		return nil, true, nil
	}
	parseList := func(text string) ([]string, error) {
		text = strings.TrimSpace(text)
		if text == "" {
			return nil, nil
		}
		var out []string
		for line := range strings.SplitSeq(text, "\n") {
			for item := range strings.SplitSeq(line, ",") {
				item = strings.TrimSpace(item)
				if item == "" {
					continue
				}
				if !session.ValidLabel(item) {
					return nil, fmt.Errorf("invalid label %q (expected KEY=VALUE)", item)
				}
				out = append(out, item)
			}
		}
		return out, nil
	}
	splitDesc := func(s string) (base []string, labelLines []string) {
		for line := range strings.SplitSeq(s, "\n") {
			if rest, ok := strings.CutPrefix(line, "Labels:"); ok {
				labelLines = append(labelLines, rest)
			} else if rest, ok := strings.CutPrefix(line, "labels:"); ok {
				labelLines = append(labelLines, rest)
			} else if line != "" {
				base = append(base, line)
			}
		}
		return base, labelLines
	}
	subBase, subLabels := splitDesc(sub)
	if len(subBase) == 0 && len(subLabels) > 0 {
		labels, err := parseList(strings.Join(subLabels, "\n"))
		return labels, err == nil, err
	}
	curBase, _ := splitDesc(cur)
	if slices.Equal(curBase, subBase) {
		labels, err := parseList(strings.Join(subLabels, "\n"))
		return labels, err == nil, err
	}
	if len(subLabels) == 0 {
		if labels, err := parseList(sub); err == nil && len(labels) > 0 {
			return labels, true, nil
		}
	}
	return nil, false, errors.New("only the 'Labels: key=value, ...' line can be edited in description")
}

func (w *libvirtWatch) domains(sessions []*session.Session) []libvirt.Domain {
	w.mu.Lock()
	defer w.mu.Unlock()
	live := make(map[string]bool, len(sessions))
	liveAddrs := make(map[string]bool, len(sessions))
	names := make(map[string]bool, len(sessions))
	domains := make([]libvirt.Domain, 0, len(sessions))
	for _, s := range sessions {
		live[s.ID] = true
		if s.Addr != "" {
			liveAddrs[s.Addr] = true
		}
		m, ok := w.seen[s.ID]
		if !ok {
			m.state = libvirt.Paused
		}
		var reason int32
		switch {
		case w.stopped[s.ID]:
			reason = 1 // VIR_DOMAIN_SHUTOFF_SHUTDOWN
			if m.forced {
				reason = 2 // VIR_DOMAIN_SHUTOFF_DESTROYED
			}
			m.state, m.sample, m.hardware.VNC = libvirt.Shutoff, libvirt.Sample{}, 0
		case w.paused[s.ID]:
			reason = 1 // VIR_DOMAIN_PAUSED_USER
			m.state, m.sample, m.hardware.VNC = libvirt.Paused, libvirt.Sample{}, 0
		}
		name := cmp.Or(s.Name, s.ID)
		if names[name] { // imported records can repeat a name
			name = s.ID
		}
		names[name] = true
		domains = append(domains, libvirt.Domain{Name: name, UUID: w.uuidLocked(s.ID), Title: name + " (" + s.ProfileName() + ")",
			Session: sessionInfo(s), Description: describe(s, m), GuestHostname: m.hostname, OSName: m.system, KernelRelease: m.kernel,
			State: m.state, Reason: reason, Hardware: m.hardware, DiskUsedKiB: m.diskUsed, Sample: m.sample})
	}
	for id := range w.seen {
		if !live[id] {
			delete(w.seen, id)
			w.unsaved = true
		}
	}
	for id := range w.paused {
		if !live[id] {
			delete(w.paused, id)
		}
	}
	for id := range w.stopped {
		if !live[id] {
			delete(w.stopped, id)
		}
	}
	for id, u := range w.uuids {
		if !live[id] {
			delete(w.uuids, id)
			delete(w.byUUID, u)
		}
	}
	for addr := range w.hosts {
		if !liveAddrs[addr] && w.hostRefs[addr] == 0 {
			delete(w.hosts, addr)
		}
	}
	return domains
}

func sessionInfo(s *session.Session) libvirt.SessionInfo {
	info := libvirt.SessionInfo{ID: s.ID, Backend: s.Backend, Profile: s.ProfileName(), Provider: s.Provider, Created: s.Created.UTC().Format(time.RFC3339), Cloud: s.Cloud, GPU: s.GPU, GPUCount: s.GPUCount}
	if s.CostPerHour > 0 {
		info.Rate = strconv.FormatFloat(s.CostPerHour, 'f', -1, 64)
	}
	return info
}

// describe lists what virt-manager has no field for. Its window shows four lines without scrolling. No line
// changes with each reading, since clients read the domain again after a change.
func describe(s *session.Session, m machine) string {
	var lines []string
	add := func(name string, values ...string) {
		if v := strings.Join(slices.DeleteFunc(values, func(v string) bool { return v == "" }), ", "); v != "" {
			lines = append(lines, name+": "+v)
		}
	}
	kernel, address, repo := "", "", ""
	if m.kernel != "" {
		kernel = "kernel " + m.kernel
	}
	switch s.Transport {
	case session.TransportSSH:
		address = s.Addr
	case session.TransportTailcat:
		if s.Addr != "" {
			sum := sha256.Sum256([]byte(s.Addr))
			address = "tailcat:" + hex.EncodeToString(sum[:4])
		} else {
			address = "tailcat"
		}
	}
	if s.Repo != "" {
		repo = s.Repo + "@" + s.Branch
		if s.Workdir != "" {
			repo += " in " + s.Workdir
		}
	}
	var tsAddrs []string
	if m.hardware.TailscaleIPv4.IsValid() {
		tsAddrs = append(tsAddrs, m.hardware.TailscaleIPv4.Addr().String())
	}
	if m.hardware.TailscaleIPv6.IsValid() {
		tsAddrs = append(tsAddrs, m.hardware.TailscaleIPv6.Addr().String())
	}
	add("System", m.system, kernel)
	add("Backend", s.Backend, s.Provider, address)
	add("Hostname", m.hostname)
	if m.hardware.BootTime > 0 {
		add("Booted", time.Unix(m.hardware.BootTime, 0).UTC().Format(time.RFC3339))
	}
	if m.hardware.NICMTU > 0 {
		add("Network", m.hardware.NIC, m.hardware.NICLink, fmt.Sprintf("MTU %d", m.hardware.NICMTU))
	}
	if m.hardware.IPv4.IsValid() {
		add("IPv4", m.hardware.IPv4.String())
	}
	if m.hardware.IPv6.IsValid() {
		add("IPv6", m.hardware.IPv6.String())
	}
	if m.hardware.DiskDevice != "" {
		add("Root", m.hardware.DiskDevice, m.hardware.DiskFormat)
	}
	info := sessionInfo(s)
	if s.GPUCount > 0 && s.GPU != "" {
		add("GPU", fmt.Sprintf("%d × %s", s.GPUCount, s.GPU))
	} else {
		add("GPU", s.GPU)
	}
	add("Cloud", s.Cloud)
	if info.Rate != "" {
		add("Rate", "$"+info.Rate+"/hour")
	}
	add("Tailscale", tsAddrs...)
	add("Repository", repo)
	add("Session", s.ID, "created "+s.Created.UTC().Format(time.RFC3339))
	add("Image", s.Image)
	add("Labels", s.Labels...)
	return strings.Join(lines, "\n")
}

// sessionUUID derives a stable version 8 UUID from a session ID.
func sessionUUID(id string) (u libvirt.UUID) {
	sum := sha256.Sum256([]byte("sortie session " + id))
	copy(u[:], sum[:])
	u[6] = u[6]&0x0f | 0x80
	u[8] = u[8]&0x3f | 0x80
	return u
}

// libvirtSample prints a reading every second. It has the architecture, clock ticks per second, CPUs, busy ticks,
// memory total and available in KiB, received and sent bytes, and then lines that can be missing, each with a
// name that parseMachine knows. All but the counters come only every five seconds, after the line "all". A line with a
// dot ends each reading.
const libvirtSample = `arch=$(uname -m) || exit 1
hz=$(getconf CLK_TCK 2>/dev/null || echo 100)
page=$(getconf PAGESIZE 2>/dev/null)
static=$(
awk '$2=="/"{d=$1;f=$3} END{print "root",d,f}' /proc/mounts
(. /etc/os-release; echo "os ${ID:-linux} ${VERSION_ID:--} $ID_LIKE"; echo "system $PRETTY_NAME"; echo "distro $NAME"; echo "version $VERSION")
echo "kernel $(uname -r)"
echo "build $(uname -v)"
awk -F': *' '/^physical id/{s[$2]=1;p=$2} /^core id/{c[p,$2]=1} END{for(i in s)ns++;for(i in c)nc++;if(ns&&nc)print "topology",ns,nc}' /proc/cpuinfo
echo "host $(uname -n)"
awk -F': *' '/^model name/{print "cpu",$2;exit}' /proc/cpuinfo
test -d /sys/firmware/efi && echo "firmware efi"
test -f /.dockerenv && echo "virt docker"
test -f /run/.containerenv && echo "virt podman"
v=$(systemd-detect-virt 2>/dev/null) && test -n "$v" && echo "virt $v"
test -r /sys/hypervisor/type && echo "virt $(cat /sys/hypervisor/type 2>/dev/null)"
for f in sys_vendor product_name bios_vendor; do
test -r "/sys/class/dmi/id/$f" && printf 'dmi %s %s\n' "$f" "$(cat "/sys/class/dmi/id/$f" 2>/dev/null)"
done
test -r /sys/bus/pci/devices/0000:00:00.0/vendor && echo "pci0 $(cat /sys/bus/pci/devices/0000:00:00.0/vendor 2>/dev/null) $(cat /sys/bus/pci/devices/0000:00:00.0/device 2>/dev/null)"
test ! -r /sys/class/dmi/id/sys_vendor && dmesg 2>/dev/null | awk '/ACPI: (RSDP|XSDT|FACP) /{if(match($0,/\([^)]+\)/)){print "acpi",substr($0,RSTART+1,RLENGTH-2);exit}}'
)
set -- /proc/stat /proc/meminfo /proc/net/dev
test -r /proc/vmstat && set -- "$@" /proc/vmstat
test -r /proc/loadavg && set -- "$@" /proc/loadavg
test -r /proc/diskstats && set -- "$@" /proc/diskstats
round=0
while echo "$arch" && echo "$hz" && {
if test $((round%5)) = 0; then
nic=$(awk '$2=="00000000"&&$8=="00000000"{print $1;exit}' /proc/net/route)
fi
awk -v primary="$nic" -v page="$page" '
FILENAME=="/proc/stat"{
 if($1=="cpu"){u=$2+$3;k=$4+$7+$8;idle=$5;wait=$6}
 else if($1~/^cpu[0-9]/){n++;if(n<=256)cpu[n]=$2+$3+$4+$7+$8}
 else if($1=="btime")boot=$2
 next}
FILENAME=="/proc/meminfo"{mem[$1]=$2;next}
FILENAME=="/proc/vmstat"{vm[$1]=$2;next}
FILENAME=="/proc/loadavg"{load=$1" "$2" "$3;next}
FILENAME=="/proc/net/dev"{
 if(FNR>2){sub(/^ */,"");i=index($0,":");dev=substr($0,1,i-1)
 if(dev!="lo"){split(substr($0,i+1),f," ");rx+=f[1];tx+=f[9]
 net[dev]=f[1]" "f[2]" "f[3]" "f[4]" "f[9]" "f[10]" "f[11]" "f[12]}}
 next}
$3~/^(loop|ram|zram|dm-|md|sr|fd)/{next}
d!=""&&index($3,d)==1&&substr($3,length(d)+1)~/^p?[0-9]+$/{next}
{d=$3;r+=$6;w+=$10;reads+=$4;writes+=$8;rt+=$7;wt+=$11}
END{
 if(!("MemAvailable:" in mem)||!mem["MemTotal:"]||!n)exit 1
 printf "%.0f\n%.0f\n%.0f %.0f\n%.0f %.0f\nio %.0f %.0f\n",n,u+k,mem["MemTotal:"],mem["MemAvailable:"],rx,tx,r*512,w*512
 printf "times %.0f %.0f %.0f %.0f\n",u,k,idle,wait
 if(n<=256){printf "cores";for(i=1;i<=n;i++)printf " %.0f",cpu[i];print ""}
 if(d!="")printf "ops %.0f %.0f %.0f %.0f\n",reads,writes,rt,wt
 print "mem",mem["MemFree:"],mem["Buffers:"],mem["Cached:"]
 if(page>0&&("pswpin" in vm)&&("pswpout" in vm)&&("pgfault" in vm)&&("pgmajfault" in vm))
  printf "paging %.0f %.0f %.0f %.0f\n",vm["pswpin"]*page/1024,vm["pswpout"]*page/1024,vm["pgmajfault"],vm["pgfault"]-vm["pgmajfault"]
 print "load",load
 print "boot",boot
 for(dev in net)if(dev==primary||dev=="tailscale0")print "net",dev,net[dev]
}' "$@"; }; do
date "+clock %s %Z %z"
if test $((round%5)) = 0; then
echo all
vnc=$(` + vncPortScript + `)
echo "vnc $vnc"
if test "$vnc" != 0; then
cat /proc/[0-9]*/cmdline 2>/dev/null | tr '\0' '\n' | awk 'x&&/^:[0-9]+$/{print "xvnc",5900+substr($0,2)} {x=$0~/(^|\/)(Xvnc|Xtigervnc)$/}'
fi
df -Pk / | awk 'NR==2{print "disk",$3,$2}'
ip=$(PATH="$PATH:/usr/sbin:/sbin" command -v ip 2>/dev/null)
if test -n "$nic"; then
echo "nic $nic $(cat "/sys/class/net/$nic/address")"
if test -L "/sys/class/net/$nic/device/driver"; then
drv=$(readlink "/sys/class/net/$nic/device/driver" 2>/dev/null)
test -n "$drv" && echo "nicdrv ${drv##*/}"
fi
if test -n "$ip"; then
"$ip" -o addr show dev "$nic" scope global | awk '{print $3,$4}'
else
(
set -- /proc/net/route
test -r /proc/net/fib_trie && set -- "$@" /proc/net/fib_trie
test -r /proc/net/if_inet6 && set -- "$@" /proc/net/if_inet6
awk -v nic="$nic" -v arch="$arch" '
function hex2(s, h){h="0123456789ABCDEF";return (index(h,toupper(substr(s,1,1)))-1)*16+(index(h,toupper(substr(s,2,1)))-1)}
function bits(b, c){c=0;while(b>0){if(b>=128)c++;b=(b*2)%256};return c}
FILENAME=="/proc/net/route"{
if($1!=nic||$3!="00000000"||$8=="00000000")next
m0=hex2(substr($8,1,2));m1=hex2(substr($8,3,2));m2=hex2(substr($8,5,2));m3=hex2(substr($8,7,2))
d0=hex2(substr($2,1,2));d1=hex2(substr($2,3,2));d2=hex2(substr($2,5,2));d3=hex2(substr($2,7,2))
le=(m0<m3)||(m0==m3&&arch!~/^(s390|ppc64$|mips$|sparc|m68k|parisc)/)
rn++
if(le){rd0[rn]=d3;rd1[rn]=d2;rd2[rn]=d1;rd3[rn]=d0;rm0[rn]=m3;rm1[rn]=m2;rm2[rn]=m1;rm3[rn]=m0}
else{rd0[rn]=d0;rd1[rn]=d1;rd2[rn]=d2;rd3[rn]=d3;rm0[rn]=m0;rm1[rn]=m1;rm2[rn]=m2;rm3[rn]=m3}
rp[rn]=bits(rm0[rn])+bits(rm1[rn])+bits(rm2[rn])+bits(rm3[rn])
next
}
FILENAME=="/proc/net/fib_trie"{
if(/^[^ ]/){loc=/^Local:/;next}
if(!loc)next
if($1=="|--"){ip=$2;next}
if(ip!=""&&$1=="/32"&&$2=="host"&&$3=="LOCAL"){
split(ip,o,".")
for(i=1;i<=rn;i++){
if(int(o[1]/(256-rm0[i]))*(256-rm0[i])==rd0[i]&&int(o[2]/(256-rm1[i]))*(256-rm1[i])==rd1[i]&&int(o[3]/(256-rm2[i]))*(256-rm2[i])==rd2[i]&&int(o[4]/(256-rm3[i]))*(256-rm3[i])==rd3[i]){
print "inet",ip "/" rp[i]
break
}
}
ip=""
}
next
}
FILENAME=="/proc/net/if_inet6"&&$6==nic&&$4=="00"&&length($1)==32{
printf "inet6 %s:%s:%s:%s:%s:%s:%s:%s/%d\n",substr($1,1,4),substr($1,5,4),substr($1,9,4),substr($1,13,4),substr($1,17,4),substr($1,21,4),substr($1,25,4),substr($1,29,4),hex2($3)
}' "$@"
)
fi
fi
if test -d /sys/class/net/tailscale0; then
if test -n "$ip"; then
"$ip" -o addr show dev tailscale0 scope global | awk '{print "ts"$3,$4}'
else
(
set --
test -r /proc/net/fib_trie && set -- "$@" /proc/net/fib_trie
test -r /proc/net/if_inet6 && set -- "$@" /proc/net/if_inet6
test $# -gt 0 && awk '
function hex2(s, h){h="0123456789ABCDEF";return (index(h,toupper(substr(s,1,1)))-1)*16+(index(h,toupper(substr(s,2,1)))-1)}
FILENAME=="/proc/net/fib_trie"{
if(/^[^ ]/){loc=/^Local:/;next}
if(!loc)next
if($1=="|--"){ip=$2;next}
if(ip!=""&&$1=="/32"&&$2=="host"&&$3=="LOCAL"){
split(ip,o,".")
if(o[1]==100&&o[2]>=64&&o[2]<=127)print "tsinet",ip "/32"
ip=""
}
next
}
FILENAME=="/proc/net/if_inet6"&&$6=="tailscale0"&&$4=="00"&&length($1)==32{
printf "tsinet6 %s:%s:%s:%s:%s:%s:%s:%s/%d\n",substr($1,1,4),substr($1,5,4),substr($1,9,4),substr($1,13,4),substr($1,17,4),substr($1,21,4),substr($1,25,4),substr($1,29,4),hex2($3)
}' "$@"
)
fi
fi
for dev in "$nic" tailscale0; do
test -n "$dev" && test -d "/sys/class/net/$dev" || continue
read -r mtu <"/sys/class/net/$dev/mtu" && echo "mtu $dev $mtu"
read -r link <"/sys/class/net/$dev/operstate" && echo "link $dev $link"
done
test -n "$static" && printf '%s\n' "$static"
fi
echo . || exit 0
round=$((round+1))
sleep 1 || exit 0
done
exit 1`

// cutReading splits a reading of libvirtSample off.
func cutReading(b []byte) (raw string, rest []byte, ok bool) {
	head, rest, ok := bytes.Cut(b, []byte("\n.\n"))
	return string(head), rest, ok
}

// vncPortScript prints in hex the lowest port from 5900 to 5999 that listens on 127.0.0.1 or every address,
// or 0.
const vncPortScript = `cat /proc/net/tcp /proc/net/tcp6 2>/dev/null | awk 'BEGIN{p="0"} $4=="0A" {split($2,a,":"); if((a[1]=="0100007F"||a[1]=="7F000001"||a[1]~/^0+$/) && a[2]>="170C" && a[2]<="176F" && (p=="0"||a[2]<p)) p=a[2]} END{print p}'`

func parseVNCPort(s string) (uint16, error) {
	port, err := strconv.ParseUint(s, 16, 16)
	if err != nil || port != 0 && (port < 5900 || port > 5999) {
		return 0, errReading
	}
	return uint16(port), nil
}

var archPattern = regexp.MustCompile(`^[A-Za-z0-9_]{1,32}$`)

var errReading = errors.New("invalid Linux reading")

// parseMachine reads a reading into m, which keeps what the reading does not have.
func parseMachine(m machine, raw string, now time.Time) (machine, error) {
	m.state = libvirt.Running
	lines := strings.Split(raw, "\n")
	const counters = 6 // lines
	if len(lines) < counters {
		return m, errReading
	}
	fields := strings.Fields(strings.Join(lines[:counters], " "))
	if len(fields) != 8 || !archPattern.MatchString(fields[0]) {
		return m, errReading
	}
	var n [7]uint64
	for i, f := range fields[1:] {
		v, err := strconv.ParseUint(f, 10, 63)
		if err != nil {
			return m, errReading
		}
		n[i] = v
	}
	hz, cpus, busy, total, free := n[0], n[1], n[2], n[3], n[4]
	if cpus == 0 || cpus > 1<<16 || hz == 0 || hz > 1e6 || busy/hz > 1<<33 || free > total {
		return m, errReading
	}
	if m.hardware.CPUs != uint32(cpus) {
		m.hardware.Sockets, m.hardware.Cores, m.hardware.Threads = 0, 0, 0
	}
	m.hardware.Arch, m.hardware.CPUs, m.hardware.MemoryKiB = fields[0], uint32(cpus), total
	m.sample = libvirt.Sample{At: now, UsedKiB: total - free,
		CPUTime: time.Duration(busy) * (time.Second / time.Duration(hz)), RxBytes: n[5], TxBytes: n[6]}
	var emu emulatorHints
	for _, line := range lines[counters:] {
		name, value, _ := strings.Cut(line, " ")
		if !m.counter(name, value, hz) {
			m.fact(name, clip(value), &emu)
		}
	}
	if emu.any {
		m.hardware.Emulator = detectEmulator(emu)
	}
	return m, nil
}

type emulatorHints struct {
	any     bool
	virts   []string
	vendor  string
	product string
	bios    string
	pci0    string
	acpi    string
}

// clip words a machine's text for a client's window.
func clip(s string) string {
	s = strings.TrimSpace(textbound.SingleLine(s))
	if r := []rune(s); len(r) > 200 {
		return string(r[:200])
	}
	return s
}

// fact stores one of the lines a machine can leave out, unless it is invalid.
func (m *machine) fact(name, value string, emu *emulatorHints) {
	h := &m.hardware
	first, second, _ := strings.Cut(value, " ")
	a, errA := strconv.ParseUint(first, 10, 53) // bytes stay in range as KiB times 1024
	b, errB := strconv.ParseUint(second, 10, 53)
	numbers := errA == nil && errB == nil
	switch name {
	case "disk":
		if numbers && a <= b {
			m.diskUsed, h.DiskKiB = a, b
		}
	case "io":
		if numbers {
			m.sample.ReadBytes, m.sample.WriteBytes = a, b
		}
	case "vnc":
		if port, err := parseVNCPort(value); err == nil {
			h.VNC = port
		}
	case "xvnc":
		if errA == nil && a == uint64(h.VNC) {
			m.xvnc = h.VNC
		}
	case "root":
		h.DiskDevice, h.DiskFormat = first, second
	case "nic":
		if mac, err := net.ParseMAC(second); err == nil && len(mac) == 6 {
			h.NIC, h.MAC = first, mac.String()
		}
	case "link", "mtu":
		link, mtu := &h.NICLink, &h.NICMTU
		if first == "tailscale0" && h.NIC != "tailscale0" {
			link, mtu = &h.TailscaleLink, &h.TailscaleMTU
		} else if first != h.NIC || first == "" {
			return
		}
		if name == "mtu" && errB == nil && b > 0 && b <= 1<<24 {
			*mtu = uint32(b)
		}
		if name == "link" && (second == "up" || second == "down") {
			*link = second
		}
	case "nicdrv":
		if model := nicModel(first); model != "" {
			h.NICModel = model
		}
	case "inet", "inet6":
		if p, ok := parseIPPrefix(value); ok {
			if p.Addr().Is4() && !h.IPv4.IsValid() {
				h.IPv4 = p
			} else if p.Addr().Is6() && !h.IPv6.IsValid() {
				h.IPv6 = p
			}
		}
	case "tsinet", "tsinet6":
		if p, ok := parseIPPrefix(value); ok {
			if p.Addr().Is4() && !h.TailscaleIPv4.IsValid() {
				h.TailscaleIPv4 = p
			} else if p.Addr().Is6() && !h.TailscaleIPv6.IsValid() {
				h.TailscaleIPv6 = p
			}
		}
	case "distro":
		h.Distro = value
	case "version":
		h.OSVersion = value
	case "build":
		h.KernelVersion = value
	case "boot":
		if errA == nil && a > 0 {
			h.BootTime = int64(a)
		}
	case "topology":
		if numbers && a > 0 && b > 0 && b%a == 0 && uint64(h.CPUs)%b == 0 {
			h.Sockets, h.Cores, h.Threads = uint32(a), uint32(b/a), h.CPUs/uint32(b)
		}
	case "os":
		fields := strings.Fields(value)
		if len(fields) > 0 {
			h.OSID = fields[0]
		}
		if len(fields) > 1 && fields[1] != "-" {
			h.VersionID = fields[1]
		}
		h.OS = osinfoID(strings.Fields(value), osinfoHas)
	case "system":
		m.system = value
	case "kernel":
		m.kernel = value
	case "host":
		m.hostname = value
	case "cpu":
		h.CPUModel = value
	case "firmware":
		if value == "efi" {
			h.Firmware = "efi"
		}
	case "virt":
		if value != "" {
			emu.any = true
			emu.virts = append(emu.virts, strings.ToLower(value))
		}
	case "dmi":
		if second != "" {
			emu.any = true
			switch first {
			case "sys_vendor":
				emu.vendor = second
			case "product_name":
				emu.product = second
			case "bios_vendor":
				emu.bios = second
			}
		}
	case "pci0":
		if first != "" && second != "" {
			emu.any = true
			emu.pci0 = strings.ToLower(first + " " + second)
		}
	case "acpi":
		if value != "" {
			emu.any = true
			emu.acpi = value
		}
	}
}

// detectEmulator identifies the VMM, container runtime, or host platform from unprivileged Linux hints.
func detectEmulator(h emulatorHints) string {
	containers := map[string]string{
		"docker":          "Docker",
		"podman":          "Podman",
		"lxc":             "LXC",
		"lxc-libvirt":     "LXC",
		"systemd-nspawn":  "systemd-nspawn",
		"openvz":          "OpenVZ",
		"wsl":             "WSL",
		"container-other": "Container",
	}
	for _, v := range h.virts {
		if label, ok := containers[v]; ok {
			return label
		}
	}
	all := strings.ToLower(h.vendor + " " + h.product + " " + h.bios + " " + h.acpi)
	for _, rule := range [...]struct {
		sub   string
		label string
	}{
		{"firecracker", "Firecracker"},
		{"fireck", "Firecracker"},
		{"fcvm", "Firecracker"},
		{"cloud hypervisor", "Cloud Hypervisor"},
		{"cloudh", "Cloud Hypervisor"},
		{"crosvm", "crosvm"},
		{"google compute engine", "Google Compute Engine"},
		{"amazon ec2", "Amazon EC2"},
		{"vmware", "VMware"},
		{"virtualbox", "VirtualBox"},
		{"innotek", "VirtualBox"},
		{"vbox", "VirtualBox"},
		{"hyper-v", "Hyper-V"},
		{"parallels", "Parallels"},
		{"apple virtualization", "Apple Virtualization"},
		{"bhyve", "bhyve"},
		{"digitalocean", "DigitalOcean"},
		{"hetzner", "Hetzner"},
		{"vultr", "Vultr"},
		{"linode", "Linode"},
		{"qemu", "QEMU"},
		{"bochs", "QEMU"},
		{"seabios", "QEMU"},
		{"xen", "Xen"},
	} {
		if strings.Contains(all, rule.sub) {
			return rule.label
		}
	}
	if strings.Contains(strings.ToLower(h.vendor), "microsoft") && strings.Contains(strings.ToLower(h.product), "virtual machine") {
		return "Hyper-V"
	}
	switch h.pci0 {
	case "0x8086 0x0d57":
		return "Firecracker / Cloud Hypervisor"
	case "0x8086 0x1237", "0x8086 0x29c0", "0x1b36 0x0008":
		return "QEMU"
	}
	if strings.HasPrefix(h.pci0, "0x15ad ") {
		return "VMware"
	}
	if strings.HasPrefix(h.pci0, "0x80ee ") {
		return "VirtualBox"
	}
	if strings.HasPrefix(h.pci0, "0x1d0f ") {
		return "Amazon Nitro"
	}
	virts := map[string]string{
		"qemu":      "QEMU",
		"kvm":       "KVM",
		"xen":       "Xen",
		"vmware":    "VMware",
		"microsoft": "Hyper-V",
		"oracle":    "VirtualBox",
		"amazon":    "Amazon EC2",
		"google":    "Google Compute Engine",
		"bochs":     "Bochs",
		"bhyve":     "bhyve",
		"apple":     "Apple Virtualization",
	}
	for _, v := range h.virts {
		if v == "none" {
			continue
		}
		if label, ok := virts[v]; ok {
			return label
		}
		return v
	}
	if v := strings.TrimSpace(h.vendor); v != "" && !isGenericDMI(v) {
		return "Bare metal (" + v + ")"
	}
	if h.pci0 != "" || slices.Contains(h.virts, "none") {
		return "Bare metal"
	}
	return ""
}

func isGenericDMI(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "none", "unknown", "n/a", "default string", "system manufacturer", "system product name", "to be filled by o.e.m.":
		return true
	}
	return false
}

func parseIPPrefix(s string) (netip.Prefix, bool) {
	if p, err := netip.ParsePrefix(s); err == nil {
		return p, true
	}
	if a, err := netip.ParseAddr(s); err == nil {
		return netip.PrefixFrom(a, a.BitLen()), true
	}
	return netip.Prefix{}, false
}

func nicModel(driver string) string {
	switch strings.ToLower(driver) {
	case "virtio_net":
		return "virtio"
	case "e1000":
		return "e1000"
	case "e1000e":
		return "e1000e"
	case "8139cp", "8139too":
		return "rtl8139"
	case "vmxnet3":
		return "vmxnet3"
	case "igb":
		return "igb"
	}
	return ""
}

// osinfoIDs maps ID of os-release to libosinfo IDs without "http://".
var osinfoIDs = map[string]string{
	"almalinux":           "almalinux.org/almalinux/MAJOR",
	"alpine":              "alpinelinux.org/alpinelinux/MINOR",
	"arch":                "archlinux.org/archlinux/rolling",
	"centos":              "centos.org/centos-stream/MAJOR",
	"debian":              "debian.org/debian/MAJOR",
	"fedora":              "fedoraproject.org/fedora/MAJOR",
	"gentoo":              "gentoo.org/gentoo/rolling",
	"mageia":              "mageia.org/mageia/MAJOR",
	"manjaro":             "manjaro.org/manjaro/rolling",
	"nixos":               "nixos.org/nixos/MINOR",
	"ol":                  "oracle.com/ol/MINOR",
	"opensuse-leap":       "opensuse.org/opensuse/MINOR",
	"opensuse-tumbleweed": "opensuse.org/opensuse/tumbleweed",
	"raspbian":            "debian.org/debian/MAJOR",
	"rhel":                "redhat.com/rhel/MINOR",
	"rocky":               "rockylinux.org/rocky/MAJOR",
	"sles":                "suse.com/sle/MINOR",
	"ubuntu":              "ubuntu.com/ubuntu/MINOR",
	"void":                "voidlinux.org/voidlinux/rolling",
}

var numericVersion = regexp.MustCompile(`^[0-9]+(\.[0-9]+)*$`)

// osinfoID translates ID, VERSION_ID and the IDs of ID_LIKE in os-release to the libosinfo ID by which
// virt-manager names an operating system. For one that libosinfo does not have it is the rolling system it
// derives from, else a generic Linux. The version of any other base is not known.
func osinfoID(release []string, has func(id string) bool) string {
	const generic = "http://libosinfo.org/linux/2024"
	if len(release) < 2 {
		return generic
	}
	major, version := "", release[1]
	if numericVersion.MatchString(version) {
		parts := strings.Split(version, ".")
		major, version = parts[0], strings.Join(parts[:min(2, len(parts))], ".")
	}
	for i, name := range slices.Delete(slices.Clone(release), 1, 2) {
		id := osinfoIDs[name]
		rolling := !strings.HasSuffix(id, "/MAJOR") && !strings.HasSuffix(id, "/MINOR")
		if id == "" || !rolling && (i > 0 || major == "") {
			continue
		}
		if id = strings.NewReplacer("MAJOR", major, "MINOR", version).Replace(id); has(id) {
			return "http://" + id
		}
	}
	return generic
}

// osinfoDir is a var so tests can replace it.
var osinfoDir = "/usr/share/osinfo/os"

// osinfoHas tells whether the database of libosinfo on this computer, where the clients run, has an ID. It is
// true without a database there.
func osinfoHas(id string) bool {
	if _, err := os.Stat(osinfoDir); err != nil {
		return true
	}
	base, version := path.Split(id)
	_, err := os.Stat(filepath.Join(osinfoDir, strings.TrimSuffix(base, "/")+"-"+version+".xml"))
	return err == nil
}
