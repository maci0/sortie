package cli

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/libvirt"
	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
	"github.com/maci0/sortie/internal/vnc"
	"golang.org/x/crypto/ssh"
)

func init() {
	addCommand((*App).libvirt, "libvirt", "Show the saved sessions in virt-manager and virsh as virtual machines, with a shell as text console and the VNC server of a machine as display. Prints the connection URI and serves it on a private Unix socket in $XDG_RUNTIME_DIR, or in the session store without one, until interrupted. Requires Linux or macOS.", "libvirt", "non_idempotent", nil)
}

const (
	libvirtRefresh = 5 * time.Second  // between readings of the session list and of each machine
	libvirtRetry   = 30 * time.Second // after a machine did not answer
	// libvirtReading limits one reading. A late one closes the connection, which displays share, so it
	// leaves a lost machine to the SSH keepalive.
	libvirtReading = time.Minute
	displayTimeout = 10 * time.Second
)

func (a *App) libvirt(ctx context.Context, args []string) error {
	if len(args) != 0 {
		return usageErrf("libvirt takes no arguments")
	}
	if a.json {
		return usageErrf("libvirt requires text output")
	}
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		return errors.New("sortie libvirt requires Linux or macOS")
	}
	path := libvirtSocket(os.Getenv("XDG_RUNTIME_DIR"), a.Store.Dir)
	l, err := listenPrivate(ctx, path)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", textbound.DisplayPath(path), textbound.RedactFSErr(err))
	}
	uri := "qemu+unix:///system?socket=" + url.QueryEscape(path)
	if _, err := fmt.Fprintf(a.Out, "%s\n", uri); err != nil {
		l.Close()
		return err
	}
	a.step("serving sessions, connect with: virt-manager -c '%s'", uri)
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
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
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
			return nil, errors.New("sortie libvirt is already running")
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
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
	state  libvirt.State
	arch   string
	cpus   uint32
	memory uint64
	vnc    uint16
	sample libvirt.Sample
}

// libvirtWatch reads machines while a client is connected.
type libvirtWatch struct {
	a       *App
	slots   chan struct{} // limits connection attempts
	changed chan struct{}
	mu      sync.Mutex
	seen    map[string]machine
	links   map[string]*link // open connections of the readers
}

// link is an SSH connection of a reader that displays use too, since a new one takes seconds.
type link struct {
	v     *vm.VM
	users int // guarded by libvirtWatch.mu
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
	ctx, cancel := context.WithCancel(ctx)
	host, err := os.Hostname()
	if err != nil {
		host = "localhost"
	}
	w := &libvirtWatch{a: a, slots: make(chan struct{}, listProbes), changed: make(chan struct{}, 1), seen: map[string]machine{}, links: map[string]*link{}}
	srv := &libvirt.Server{Hostname: "sortie on " + host, Connected: w.wake, Console: w.console, Graphics: w.graphics}
	sessions, err := a.readableSessions()
	if err != nil {
		cancel()
		l.Close()
		return err
	}
	srv.Update(w.domains(sessions))
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	wg.Go(func() { w.run(ctx, srv, sessions) })
	return srv.Serve(ctx, l)
}

func (w *libvirtWatch) wake() {
	select {
	case w.changed <- struct{}{}:
	default:
	}
}

// run keeps the domains current and one reader per session while clients are connected.
func (w *libvirtWatch) run(ctx context.Context, srv *libvirt.Server, sessions []*session.Session) {
	var wg sync.WaitGroup
	defer wg.Wait()
	readers := map[string]context.CancelFunc{}
	defer func() {
		for _, stop := range readers {
			stop()
		}
	}()
	tick := time.NewTicker(libvirtRefresh)
	defer tick.Stop()
	var warned string
	for {
		connected := srv.Clients() > 0
		live := make(map[string]bool, len(sessions))
		for _, s := range sessions {
			live[s.ID] = connected
			if connected && readers[s.ID] == nil {
				rctx, stop := context.WithCancel(ctx)
				readers[s.ID] = stop
				wg.Go(func() { w.read(rctx, s.ID) })
			}
		}
		for id, stop := range readers {
			if !live[id] {
				stop()
				delete(readers, id)
			}
		}
		srv.Update(w.domains(sessions))
		select {
		case <-ctx.Done():
			return
		case <-w.changed:
			continue
		case <-tick.C:
		}
		all, err := w.a.Store.List()
		text := ""
		if err != nil {
			if text = unreadable(err); text != warned {
				w.a.writeErrLocked(text + "\n")
			}
		}
		warned = text
		if err == nil || len(all) > 0 { // a failed listing removes no domain
			sessions = all
		}
	}
}

func (w *libvirtWatch) set(ctx context.Context, id string, m machine) {
	w.mu.Lock()
	if ctx.Err() == nil {
		w.seen[id] = m
	}
	w.mu.Unlock()
	w.wake()
}

// read keeps one SSH connection to a machine and samples it until ctx ends.
func (w *libvirtWatch) read(ctx context.Context, id string) {
	for {
		delay := libvirtRetry
		if s, err := w.a.Store.Load(id); err == nil && w.connect(ctx, s) { // the address may have arrived since
			delay = libvirtRefresh
		}
		if w.a.sleep(ctx, delay) != nil {
			return
		}
	}
}

// connect samples s until the connection ends, and reports whether there was one.
func (w *libvirtWatch) connect(ctx context.Context, s *session.Session) bool {
	select {
	case w.slots <- struct{}{}:
	case <-ctx.Done():
		return false
	}
	dial, stop := context.WithTimeout(ctx, versionProbeTimeout)
	v, err := vm.Probe(dial, connOf(s))
	stop()
	if err != nil {
		state := libvirt.Paused
		if s.Backend != "ssh" { // whose status is the same SSH connection
			state = w.providerState(ctx, s)
		}
		<-w.slots
		w.set(ctx, s.ID, machine{state: state})
		return false
	}
	<-w.slots
	l := &link{v: v, users: 1}
	w.mu.Lock()
	w.links[s.ID] = l
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		if w.links[s.ID] == l {
			delete(w.links, s.ID)
		}
		w.mu.Unlock()
		w.giveBack(l)
	}()
	openCtx, stopOpen := context.WithTimeout(ctx, libvirtReading)
	st, err := v.OpenStream(openCtx, libvirtStreamSetup, libvirtStreamBody)
	stopOpen()
	if err != nil {
		return true
	}
	defer st.Close()
	for {
		out, stop := context.WithTimeout(ctx, libvirtReading)
		raw, err := st.Call(out, "")
		stop()
		if _, exited := errors.AsType[*vm.StreamExitError](err); err != nil && !exited {
			return true
		}
		m, delay := machine{state: libvirt.Running}, libvirtRefresh
		if err == nil {
			m, err = parseMachine(raw, w.a.now())
		}
		if err != nil { // it answers but has no Linux counters
			delay = libvirtRetry
		}
		w.set(ctx, s.ID, m)
		if w.a.sleep(ctx, delay) != nil {
			return true
		}
	}
}

func (w *libvirtWatch) providerState(ctx context.Context, s *session.Session) libvirt.State {
	b, err := backendFor(s)
	if err != nil {
		return libvirt.Paused
	}
	ctx, stop := context.WithTimeout(ctx, probeTimeout)
	defer stop()
	st, _ := backend.StatusErrOf(ctx, b, s)
	return domainState(st)
}

// domainState maps a machine that SSH does not reach. libvirt clients show a domain without a state as
// running, so an unknown one is paused.
func domainState(st backend.Status) libvirt.State {
	switch st {
	case backend.Running:
		return libvirt.Running
	case backend.Stopped, backend.Finished:
		return libvirt.Shutoff
	case backend.Failed, backend.Refused:
		return libvirt.Crashed
	}
	return libvirt.Paused
}

func (w *libvirtWatch) session(id libvirt.UUID) (*session.Session, error) {
	all, err := w.a.Store.List()
	for _, s := range all {
		if sessionUUID(s.ID) == id {
			return s, nil
		}
	}
	return nil, errors.Join(errors.New("no such session"), err)
}

// shown words an error for a client's window.
func shown(err error) error {
	return errors.New(textbound.SingleLine(textbound.RedactHome(err.Error())))
}

// console runs the shell of sortie ssh. It has its own connection, which a cancelled reading of the
// counters cannot close.
func (w *libvirtWatch) console(ctx context.Context, id libvirt.UUID, in io.Reader, out io.Writer) error {
	s, err := w.session(id)
	if err != nil {
		return shown(err)
	}
	v, err := vm.Dial(ctx, connOf(s))
	if err != nil {
		return shown(err)
	}
	defer v.Close()
	defer w.a.resumeWhile(ctx, s)()
	var cd string
	if s.Gauntlet() {
		cd = "cd " + remote.Path(s.Workdir) + " 2>/dev/null; "
	}
	err = v.Terminal(ctx, cd+loginShell, in, out)
	if _, exited := errors.AsType[*ssh.ExitError](err); err == nil || exited {
		return nil // the status of the last command, as in a shell
	}
	return shown(err)
}

func (w *libvirtWatch) graphics(ctx context.Context, id libvirt.UUID) (func(net.Conn), error) {
	s, err := w.session(id)
	if err != nil {
		return nil, shown(err)
	}
	w.mu.Lock()
	port := w.seen[s.ID].vnc
	w.mu.Unlock()
	if port == 0 {
		return nil, errors.New("the machine has no VNC server")
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port)))
	l := w.borrow(s.ID)
	if l != nil {
		serve, err := openDisplay(ctx, l.v, addr)
		if err == nil {
			return func(c net.Conn) {
				defer w.giveBack(l)
				serve(c)
			}, nil
		}
		w.giveBack(l) // it may be lost without either side knowing yet
	}
	dial, stop := context.WithTimeout(ctx, versionProbeTimeout)
	defer stop()
	v, err := vm.Probe(dial, connOf(s))
	if err != nil {
		return nil, shown(err)
	}
	serve, err := openDisplay(ctx, v, addr)
	if err != nil {
		v.Close()
		return nil, shown(err)
	}
	return func(c net.Conn) {
		defer v.Close()
		serve(c)
	}, nil
}

// openDisplay connects to a VNC server and returns what serves it to a viewer: accelerated, or for a
// server that wants a password or is too old, byte for byte.
func openDisplay(ctx context.Context, v *vm.VM, addr string) (func(net.Conn), error) {
	ctx, stop := context.WithTimeout(ctx, displayTimeout)
	defer stop()
	d, err := v.DialLoopback(ctx, addr)
	if err != nil {
		return nil, err
	}
	unwatch := context.AfterFunc(ctx, func() { d.Close() }) // an SSH channel has no deadlines
	srv, err := vnc.Handshake(d)
	if !unwatch() && err == nil {
		err = ctx.Err()
	}
	if err == nil {
		return func(c net.Conn) { _ = srv.Serve(c) }, nil
	}
	d.Close()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if d, err = v.DialLoopback(ctx, addr); err != nil {
		return nil, err
	}
	return func(c net.Conn) {
		defer d.Close()
		relay(c, d)
	}, nil
}

func (w *libvirtWatch) domains(sessions []*session.Session) []libvirt.Domain {
	w.mu.Lock()
	defer w.mu.Unlock()
	live := make(map[string]bool, len(sessions))
	names := make(map[string]bool, len(sessions))
	domains := make([]libvirt.Domain, 0, len(sessions))
	for _, s := range sessions {
		live[s.ID] = true
		m, ok := w.seen[s.ID]
		if !ok {
			m.state = libvirt.Paused
		}
		name := cmp.Or(s.Name, s.ID)
		if names[name] { // imported records can repeat a name
			name = s.ID
		}
		names[name] = true
		d := libvirt.Domain{Name: name, UUID: sessionUUID(s.ID), Title: name + " (" + s.ProfileName() + ")",
			State: m.state, Arch: m.arch, CPUs: m.cpus, MemoryKiB: m.memory, VNC: m.vnc, Sample: m.sample}
		d.Description = "Session: " + s.ID + "\nProfile: " + s.ProfileName() + "\nBackend: " + s.Backend
		if s.Provider != "" {
			d.Description += " (" + s.Provider + ")"
		}
		if s.Repo != "" {
			d.Description += "\nRepository: " + s.Repo + "@" + s.Branch
		}
		d.Description += "\nCreated: " + s.Created.UTC().Format(time.RFC3339)
		domains = append(domains, d)
	}
	for id := range w.seen {
		if !live[id] {
			delete(w.seen, id)
		}
	}
	return domains
}

// sessionUUID derives a stable version 8 UUID from a session ID.
func sessionUUID(id string) (u libvirt.UUID) {
	sum := sha256.Sum256([]byte("sortie session " + id))
	copy(u[:], sum[:])
	u[6] = u[6]&0x0f | 0x80
	u[8] = u[8]&0x3f | 0x80
	return u
}

const libvirtStreamSetup = `_arch=$(uname -m 2>/dev/null || true)
_hz=$(getconf CLK_TCK 2>/dev/null || echo 100)`

// libvirtStreamBody prints the architecture, CPUs, clock ticks per second, busy ticks, memory total and
// available in KiB, received and sent bytes, and the port of vncPortScript.
const libvirtStreamBody = `if [ -n "$_arch" ]; then
    set -- /proc/stat /proc/meminfo /proc/net/dev
    [ -r /proc/net/tcp ] && set -- "$@" /proc/net/tcp
    [ -r /proc/net/tcp6 ] && set -- "$@" /proc/net/tcp6
    awk -v arch="$_arch" -v hz="$_hz" '
    BEGIN { p="0" }
    FILENAME=="/proc/stat" && /^cpu[0-9]/ { n++ }
    FILENAME=="/proc/stat" && /^cpu / { busy=$2+$3+$4+$7+$8; has_cpu=1 }
    FILENAME=="/proc/meminfo" && /^MemTotal:/ { mt=$2 }
    FILENAME=="/proc/meminfo" && /^MemAvailable:/ { ma=$2; has_mem=1 }
    FILENAME=="/proc/net/dev" && FNR>2 {
        sub(/^ */,""); i=index($0,":")
        if (i>0 && substr($0,1,i)!="lo:") {
            split(substr($0,i+1),f," "); rx+=f[1]; tx+=f[9]
        }
    }
    (FILENAME=="/proc/net/tcp" || FILENAME=="/proc/net/tcp6") && $4=="0A" {
        split($2,a,":")
        if ((a[1]=="0100007F" || a[1]=="7F000001" || a[1]~/^0+$/) && a[2]>="170C" && a[2]<="176F" && (p=="0" || a[2]<p)) p=a[2]
    }
    END {
        if (!has_cpu || !has_mem || !mt) exit 1
        printf "%s\n%d\n%s\n%.0f\n%.0f %.0f\n%.0f %.0f\n%s\n", arch, n+0, hz, busy, mt, ma, rx, tx, p
    }' "$@"
else
    false
fi`

// vncPortScript prints in hex the lowest port from 5900 to 5999 that listens on 127.0.0.1 or every address,
// or 0.
const vncPortScript = `cat /proc/net/tcp /proc/net/tcp6 2>/dev/null | awk 'BEGIN{p="0"} $4=="0A" {split($2,a,":"); if((a[1]=="0100007F"||a[1]=="7F000001"||a[1]~/^0+$/) && a[2]>="170C" && a[2]<="176F" && (p=="0"||a[2]<p)) p=a[2]} END{print p}'`

func parseVNCPort(s string) (uint16, error) {
	port, err := strconv.ParseUint(s, 16, 16)
	if err != nil || port != 0 && (port < 5900 || port > 5999) {
		return 0, errors.New("invalid Linux reading")
	}
	return uint16(port), nil
}

var archPattern = regexp.MustCompile(`^[A-Za-z0-9_]{1,32}$`)

func parseMachine(raw string, now time.Time) (machine, error) {
	m := machine{state: libvirt.Running}
	fields := strings.Fields(raw)
	if len(fields) != 9 || !archPattern.MatchString(fields[0]) {
		return m, errors.New("missing Linux metrics")
	}
	var n [7]uint64
	for i, f := range fields[1:8] {
		v, err := strconv.ParseUint(f, 10, 63)
		if err != nil {
			return m, errors.New("invalid Linux reading")
		}
		n[i] = v
	}
	vnc, err := parseVNCPort(fields[8])
	if err != nil {
		return m, err
	}
	cpus, hz, busy, total, free := n[0], n[1], n[2], n[3], n[4]
	if cpus == 0 || cpus > 1<<16 || hz == 0 || hz > 1e6 || busy/hz > 1<<33 || free > total {
		return m, errors.New("invalid Linux reading")
	}
	m.arch, m.cpus, m.memory, m.vnc = fields[0], uint32(cpus), total, vnc
	m.sample = libvirt.Sample{At: now, UsedKiB: total - free,
		CPUTime: time.Duration(busy) * (time.Second / time.Duration(hz)), RxBytes: n[5], TxBytes: n[6]}
	return m, nil
}
