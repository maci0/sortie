package backend

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"regexp"
	"sync"
	"time"

	"github.com/tailscale/tailcat"

	"github.com/maci0/sortie/internal/ntfy"
	"github.com/maci0/sortie/internal/retry"
)

const (
	// reportPort is the port of the launcher's listener and of a boot VM's gate.
	reportPort = 1
	// maxReportBytes bounds one connection's input: whoever holds the listener's address can connect.
	maxReportBytes = 4096
	// reportTimeout bounds one connection.
	reportTimeout = 30 * time.Second
	// listenTimeout bounds one attempt to pick a relay and start the listener.
	listenTimeout = 30 * time.Second
	// reportDrain bounds the wait at close for the VM to learn that its report arrived.
	reportDrain = 3 * time.Second
)

// tailcatAddrRe matches a whole tailcat address. None of its characters is special to a shell.
var tailcatAddrRe = regexp.MustCompile(`^tc[A-Za-z0-9_-]{40,}$`)

// opener is a Rendezvous the launcher opens before the VM starts and closes after the wait.
type opener interface {
	open(ctx context.Context) error
	close()
}

// TailcatRendezvous has the VM report to a tailcat listener in the launcher, whose address is in the
// prompt. The report crosses the relay SSH needs anyway and no other service: docs/rendezvous/tailcat.md.
// One value serves one launch.
type TailcatRendezvous struct {
	Timing *ntfy.Client // poll interval, sleep and clock for the wait; its server is not used
	// listen starts the listener; nil uses tailcat. Tests set a local one.
	listen func(context.Context) (reportListener, error)

	ln      reportListener
	arrived chan struct{} // holds one value once a report arrived
	conns   sync.WaitGroup

	mu   sync.Mutex // guards the fields below
	addr string     // the first address reported
	err  error      // ErrConflict once another address was reported
}

// reportListener is the launcher's end of the channel.
type reportListener interface {
	net.Listener
	// address is the tailcat address the VM reports to.
	address() string
	// shutdown closes the tunnel after its connections delivered what they hold, or when ctx ends.
	shutdown(ctx context.Context)
}

type tailcatListener struct {
	net.Listener
	server *tailcat.Server
}

func (l tailcatListener) address() string { return string(l.server.TailcatAddr()) }

func (l tailcatListener) shutdown(ctx context.Context) {
	_ = l.server.DrainTCP(ctx) // a dead peer never confirms
	_ = l.server.Close()
}

func quietLog(string, ...any) {} // the tunnel's debug log is noise here

// Tailscale's packages also print to the standard logger, which sortie does not use, whatever Logf is. One
// line holds the proxy's URL with its password.
func init() { log.SetOutput(io.Discard) }

func listenTailcat(ctx context.Context) (ln reportListener, err error) {
	err = retry.Do(ctx, retry.Network, func() error {
		ctx, cancel := context.WithTimeout(ctx, listenTimeout)
		defer cancel()
		ln, err = startListener(ctx, &tailcat.Server{Logf: quietLog})
		return err
	})
	return ln, err
}

// startListener starts s and pings it through its relay: Listen succeeds without one, and no VM could
// report then.
func startListener(ctx context.Context, s *tailcat.Server) (reportListener, error) {
	ln, err := s.Listen(ctx, "tcp", fmt.Sprintf(":%d", reportPort))
	if err != nil {
		return nil, err
	}
	c := tailcat.NewClient(s.TailcatAddr())
	c.Logf = quietLog
	defer c.Close()
	if err := pingRelay(ctx, c.Ping); err != nil {
		_ = s.Close()
		return nil, fmt.Errorf("no answer over the Tailscale relay: %w", err)
	}
	return tailcatListener{ln, s}, nil
}

// pingRelay repeats ping until ctx ends. One ping gives up after 10 seconds, too soon for a distant relay
// where UDP is blocked: the server measures it over HTTPS before it joins.
func pingRelay(ctx context.Context, ping func(context.Context) (tailcat.PingResult, error)) error {
	for {
		if _, err := ping(ctx); err == nil || ctx.Err() != nil || !errors.Is(err, context.DeadlineExceeded) {
			return err
		}
	}
}

func (*TailcatRendezvous) describe() string {
	return "reports the address straight to my machine over tailcat"
}

func (r *TailcatRendezvous) postCmd(_, addr string) (string, error) {
	if r.ln == nil {
		return "", errors.New("the tailcat rendezvous is not open")
	}
	return reportCmd(r.ln.address(), addr)
}

// reportCmd reports addr to listener with the bootstrap's own ./tailcat. The launcher answers "ok" once it
// has the address. A lost answer does not matter after sortie connected.
func reportCmd(listener, addr string) (string, error) {
	if !tailcatAddrRe.MatchString(listener) {
		return "", errors.New("invalid tailcat address for cloud prompt")
	}
	return fmt.Sprintf(`{ [ -e %s ] || [ "$(printf 'tailcat=%%s\n' "%s" | timeout 30 ./tailcat --key=new %s %d)" = ok ]; }`, ConnectedFile, addr, listener, reportPort), nil
}

func (r *TailcatRendezvous) open(ctx context.Context) error {
	listen := r.listen
	if listen == nil {
		listen = listenTailcat
	}
	ln, err := listen(ctx)
	if err != nil {
		return fmt.Errorf("start the tailcat listener for the VM's address: %w", err)
	}
	r.ln, r.arrived = ln, make(chan struct{}, 1)
	r.conns.Go(func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			r.conns.Go(func() { r.receive(c) })
		}
	})
	return nil
}

// receive reads one report. The VM ends its input first, so reading to the end makes it the side that
// closes first, which shutdown needs to see the answer delivered.
func (r *TailcatRendezvous) receive(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(reportTimeout))
	b, err := io.ReadAll(io.LimitReader(c, maxReportBytes))
	if err != nil {
		return
	}
	addr, err := ntfy.AddressIn(string(b))
	if err != nil || addr == "" {
		return
	}
	r.mu.Lock()
	if r.addr == "" {
		r.addr = addr
	} else if r.addr != addr {
		r.err = ntfy.ErrConflict
	}
	accepted := r.addr == addr
	r.mu.Unlock()
	select {
	case r.arrived <- struct{}{}:
	default:
	}
	if accepted {
		_, _ = io.WriteString(c, "ok\n")
	}
}

func (r *TailcatRendezvous) close() {
	if r.ln == nil {
		return
	}
	_ = r.ln.Close()
	ctx, cancel := context.WithTimeout(context.Background(), reportDrain)
	defer cancel()
	answered := make(chan struct{})
	go func() {
		r.conns.Wait()
		close(answered)
	}()
	select {
	case <-answered:
	case <-ctx.Done():
	}
	r.ln.shutdown(ctx)
}

// WaitAddress waits for the first report. A second one with another address before the first is read fails
// the launch, as two messages on an ntfy topic do.
func (r *TailcatRendezvous) WaitAddress(ctx context.Context, _ string, timeout time.Duration, alive func() error) (string, error) {
	if r.ln == nil {
		return "", errors.New("the tailcat rendezvous is not open")
	}
	timing := *r.Timing
	timing.Wake = r.arrived
	return timing.WaitWith(ctx, func(context.Context) (string, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.err != nil {
			return "", r.err
		}
		return r.addr, nil
	}, timeout, alive)
}

// bootGateKeyFormat is the tailcat key file of a boot VM's gate, for its private and pre-shared key in hex.
// The boot script fills it with the same digests as bootGateAddr. Both sides need the relay before they can
// talk, so it is fixed: 301 is New York City, the nearest to Grok's VMs.
const bootGateKeyFormat = `{"Private":"privkey:%s","Public":{"PresharedKey":"psk:%s","RegionID":301}}`

// bootGateAddr is the address of the gate a boot VM opens for topic. Only the seed and the agent ID
// determine it, so the launcher can dial it before the VM reported anything.
func bootGateAddr(topic string) (string, error) {
	digest := func(use string) string {
		sum := sha256.Sum256([]byte(use + topic))
		return hex.EncodeToString(sum[:])
	}
	var gate tailcat.PrivateKey
	if err := json.Unmarshal(fmt.Appendf(nil, bootGateKeyFormat, digest("gate-key:"), digest("gate-psk:")), &gate); err != nil {
		return "", fmt.Errorf("boot gate key: %w", err)
	}
	gate.Public.ServerPublic = tailcat.NodePublic{NodePublic: gate.Private.Public()}
	gate.Public.ServerDiscoPublic = tailcat.DiscoPublicForNode(gate.Private)
	return string(gate.Public.Addr()), nil
}

// announceTailcat tells the VM behind gate to start SSH and report to listener. It retries until the VM
// has booted and answered, or ctx ends.
func announceTailcat(ctx context.Context, gate, listener string) {
	c := tailcat.NewClient(tailcat.Addr(gate))
	c.Logf = quietLog
	defer c.Close()
	for ctx.Err() == nil {
		dial, cancel := context.WithTimeout(ctx, reportTimeout)
		if conn, err := c.DialTCPPort(dial, reportPort); err == nil {
			_ = conn.SetDeadline(time.Now().Add(reportTimeout))
			_, _ = io.WriteString(conn, listener+"\n")
			answer, _ := io.ReadAll(io.LimitReader(conn, 16))
			_ = conn.Close()
			if string(answer) == "ok\n" {
				_ = c.DrainTCP(dial)
				cancel()
				return
			}
		}
		cancel()
		if retry.Sleep(ctx, time.Second) != nil {
			return
		}
	}
}
