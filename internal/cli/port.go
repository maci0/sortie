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

func (a *App) forwardPort(ctx context.Context, s *session.Session, l, r string, retryBind bool) error {
	delay := time.Second
	for ctx.Err() == nil {
		retry, stable, err := a.forwardPortOnce(ctx, s, l, r, retryBind)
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

func (a *App) forwardPortOnce(ctx context.Context, s *session.Session, l, r string, retryBind bool) (retry, stable bool, err error) {
	listener, err := net.Listen("tcp4", l)
	if err != nil {
		return retryBind, false, err
	}
	defer listener.Close()
	dial, stop := context.WithTimeout(ctx, 15*time.Second)
	v, err := vm.Probe(dial, connOf(s))
	stop()
	if err != nil {
		return true, false, err
	}
	connected := a.now()
	var wg sync.WaitGroup
	defer wg.Wait()
	defer v.Close()
	parent := ctx
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	go func() { v.Wait(); cancel() }()
	context.AfterFunc(ctx, func() { listener.Close() })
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
