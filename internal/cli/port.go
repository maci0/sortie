package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
)

func init() {
	addCommand((*App).port, "port [ID] LOCAL:REMOTE", "Forward a local loopback TCP port to the machine's loopback through SSH, reconnecting with backoff until interrupted. Requires SSH direct-tcpip.", "port worker 8080:80", "read_only", []schemaArg{idArg, {Name: "LOCAL:REMOTE", Type: "string", Required: true, Description: "two port numbers from 1 to 65535"}})
}

func ports(spec string) (string, string, error) {
	l, r, _ := strings.Cut(spec, ":")
	for _, p := range []*string{&l, &r} {
		n, err := strconv.ParseUint(*p, 10, 16)
		if err != nil || n == 0 {
			return "", "", usageErrf("expected LOCAL:REMOTE ports in 1-65535")
		}
		*p = strconv.FormatUint(n, 10) // one spelling per port: 080 is 80
	}
	return "127.0.0.1:" + l, "127.0.0.1:" + r, nil
}

func (a *App) port(ctx context.Context, args []string) error {
	var id, spec string
	switch len(args) {
	case 1:
		if !strings.Contains(args[0], ":") {
			return usageErrf("port requires [ID] LOCAL:REMOTE")
		}
		spec = args[0]
	case 2:
		if args[0] == "" {
			return errEmptyID
		}
		id, spec = args[0], args[1]
	default:
		return usageErrf("port requires [ID] LOCAL:REMOTE")
	}
	l, r, err := ports(spec)
	if err != nil {
		return err
	}
	s, err := a.resolve(ctx, id)
	if err != nil {
		return err
	}
	return a.forwardPort(ctx, s, l, r, false)
}

type vmLease struct {
	v         *vm.VM
	dead      chan struct{}
	once      sync.Once
	closeOnce sync.Once
	refs      int
	drop      bool
}

func (l *vmLease) markDead() {
	l.once.Do(func() { close(l.dead) })
}

func (l *vmLease) closeVM() {
	l.closeOnce.Do(func() { l.v.Close() })
}

// sharedVM lets a supervisor's state probe and published port forwards share one SSH connection.
type sharedVM struct {
	dialMu  sync.Mutex
	mu      sync.Mutex
	conn    vm.Conn
	current *vmLease
	closed  bool
}

func (s *sharedVM) reuse(conn vm.Conn) (*vmLease, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errors.New("shared SSH connection closed")
	}
	if l := s.current; l != nil && !l.drop && s.conn == conn {
		l.refs++
		return l, nil
	}
	return nil, nil
}

func (s *sharedVM) acquire(ctx context.Context, conn vm.Conn) (*vmLease, error) {
	if l, err := s.reuse(conn); l != nil || err != nil {
		return l, err
	}
	s.dialMu.Lock()
	defer s.dialMu.Unlock()
	if l, err := s.reuse(conn); l != nil || err != nil {
		return l, err
	}

	dial, stop := context.WithTimeout(ctx, 15*time.Second)
	v, err := vm.Probe(dial, conn)
	stop()
	if err != nil {
		return nil, err
	}
	l := &vmLease{v: v, dead: make(chan struct{}), refs: 1}
	var old *vmLease
	var closeOld bool
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		l.markDead()
		l.closeVM()
		return nil, errors.New("shared SSH connection closed")
	}
	if s.current != nil {
		old = s.current
		old.drop = true
		closeOld = old.refs == 0
	}
	s.conn = conn
	s.current = l
	s.mu.Unlock()
	if old != nil {
		old.markDead()
		if closeOld {
			old.closeVM()
		}
	}
	go func() {
		v.Wait()
		s.mu.Lock()
		l.drop = true
		if s.current == l {
			s.current = nil
		}
		closeVM := l.refs == 0
		s.mu.Unlock()
		l.markDead()
		if closeVM {
			l.closeVM()
		}
	}()
	return l, nil
}

func (s *sharedVM) release(l *vmLease, broken bool) {
	s.mu.Lock()
	l.refs--
	if broken {
		l.drop = true
		if s.current == l {
			s.current = nil
		}
		l.markDead()
	}
	closeVM := l.drop && l.refs == 0
	s.mu.Unlock()
	if closeVM {
		l.closeVM()
	}
}

func (s *sharedVM) close() {
	s.mu.Lock()
	s.closed = true
	l := s.current
	s.current = nil
	closeVM := false
	if l != nil {
		l.drop = true
		l.markDead()
		closeVM = l.refs == 0
	}
	s.mu.Unlock()
	if closeVM {
		l.closeVM()
	}
}

func (a *App) forwardPort(ctx context.Context, s *session.Session, l, r string, retryBind bool) error {
	return a.forwardPortOn(ctx, nil, s, l, r, retryBind)
}

func (a *App) forwardPortOn(ctx context.Context, shared *sharedVM, s *session.Session, l, r string, retryBind bool) error {
	delay := time.Second
	for ctx.Err() == nil {
		retry, stable, err := a.forwardPortOnce(ctx, shared, s, l, r, retryBind)
		if !retry {
			return err
		}
		if stable {
			delay = time.Second
		}
		if err != nil {
			a.step("tunnel %s on %s unavailable (%s); reconnecting in %s", l, s.ID, textbound.SingleLine(textbound.RedactHome(err.Error())), delay)
		} else {
			a.step("tunnel %s on %s unavailable; reconnecting in %s", l, s.ID, delay)
		}
		if err := a.sleep(ctx, delay); err != nil {
			return err
		}
		delay = min(delay*2, 30*time.Second)
	}
	return ctx.Err()
}

// portConns limits the open connections of one forward. A var so tests can shrink it.
var portConns = 512

func (a *App) forwardPortOnce(ctx context.Context, shared *sharedVM, s *session.Session, l, r string, retryBind bool) (retry, stable bool, err error) {
	listener, err := net.Listen("tcp4", l)
	if err != nil {
		return retryBind, false, err
	}
	defer listener.Close()
	var v *vm.VM
	var lease *vmLease
	if shared != nil {
		lease, err = shared.acquire(ctx, connOf(s))
		if err != nil {
			return true, false, err
		}
		v = lease.v
	} else {
		dial, stop := context.WithTimeout(ctx, 15*time.Second)
		if !retryBind {
			dial = a.withWake(dial, s, false)
		}
		v, err = vm.Probe(dial, connOf(s))
		stop()
		if err != nil {
			return true, false, err
		}
	}
	connected := a.now()
	if shared != nil {
		defer shared.release(lease, false)
	} else {
		defer v.Close()
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	parent := ctx
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	if shared != nil {
		go func() {
			select {
			case <-lease.dead:
				cancel()
			case <-ctx.Done():
			}
		}()
	} else {
		go func() { v.Wait(); cancel() }()
	}
	stopAccept := context.AfterFunc(ctx, func() { listener.Close() })
	defer stopAccept()
	a.step("%s -> %s on %s", l, r, s.ID)
	slots := make(chan struct{}, portConns)
	for {
		c, err := listener.Accept()
		if err != nil {
			return parent.Err() == nil && ctx.Err() != nil, a.now().Sub(connected) >= time.Minute, errors.Join(parent.Err(), err)
		}
		select {
		case slots <- struct{}{}:
		default:
			c.Close()
			a.writeErrLocked(fmt.Sprintf("warning: refused a connection, %d are open\n", portConns))
			continue
		}
		wg.Go(func() {
			defer func() { <-slots }()
			defer c.Close()
			stop := context.AfterFunc(ctx, func() { c.Close() })
			defer stop()
			dial, done := context.WithTimeout(ctx, 15*time.Second)
			d, err := v.DialLoopback(dial, r)
			done()
			if err != nil {
				a.writeErrLocked("warning: SSH could not forward the connection: " + textbound.SingleLine(textbound.RedactHome(err.Error())) + "\n")
				return
			}
			defer d.Close()
			stopD := context.AfterFunc(ctx, func() { d.Close() })
			defer stopD()
			relay(c, d)
		})
	}
}

// relay copies both ways until each side has ended.
func relay(c, d net.Conn) {
	var copies sync.WaitGroup
	pump := func(dst, src net.Conn) {
		_, err := io.Copy(dst, src)
		if w, ok := dst.(interface{ CloseWrite() error }); ok && err == nil {
			_ = w.CloseWrite()
		} else {
			dst.Close()
		}
	}
	copies.Go(func() { pump(c, d) })
	pump(d, c)
	copies.Wait()
}
