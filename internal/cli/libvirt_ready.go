package cli

import (
	"cmp"
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/maci0/sortie/internal/echo"
	"github.com/maci0/sortie/internal/held"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/vm"
	"github.com/maci0/sortie/internal/vnc"
)

// maxHeld bounds what a machine sends before it is used: one reading, or what a shell prints before a console
// takes it.
const maxHeld = 64 << 10

// shell is one that waits for a console, which then shows its prompt without a round trip.
type shell struct {
	keys   *io.PipeWriter
	screen *held.Writer
	rtt    time.Duration
	stop   context.CancelFunc
	ended  chan struct{}
	err    error // once ended closes
}

// serve connects the shell to a console until one of them ends.
func (sh *shell) serve(ctx context.Context, in io.Reader, out io.Writer) error {
	defer sh.stop()
	t := echo.New(in, out, sh.rtt)
	if err := sh.screen.Release(t); err != nil {
		return err
	}
	go func() {
		_, _ = io.Copy(sh.keys, t)
		sh.keys.Close()
	}()
	select {
	case <-sh.ended:
		return sh.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// openShell starts a shell that outlives ctx, until stop, and waits for its prompt.
func openShell(ctx context.Context, v *vm.VM, cmd string) (*shell, error) {
	opening, stop := context.WithTimeout(ctx, libvirtReading)
	defer stop()
	start := time.Now()
	run, err := v.OpenTerminal(opening)
	if err != nil {
		return nil, err
	}
	rtt := time.Since(start)
	in, keys := io.Pipe()
	sh := &shell{keys: keys, rtt: rtt, screen: held.New(maxHeld), ended: make(chan struct{})}
	ctx, sh.stop = context.WithCancel(context.WithoutCancel(ctx))
	go func() {
		sh.err = run(ctx, cmd, in, sh.screen)
		in.Close()
		close(sh.ended)
	}()
	select {
	case <-sh.screen.Some():
		return sh, nil
	case <-sh.ended:
		return nil, cmp.Or(sh.err, errNoPrompt)
	case <-opening.Done():
		sh.stop()
		return nil, opening.Err()
	}
}

var errNoPrompt = errors.New("the shell ended without a prompt")

// spare holds what waits for a click.
type spare[T any] struct {
	mu      sync.Mutex
	value   *T
	opening chan struct{} // closes when the attempt to get the next value ends, nil without one
	wanted  chan struct{} // tells that attempt that someone waits
	taken   chan struct{} // tells keep that someone took value
	free    chan *T       // tells keep what to have ready next, nil for a new one
	wake    func()        // ends the rest of keep before its next attempt, nil without one
	over    bool          // keep has ended
	end     func(*T)
}

func newSpare[T any](end func(*T)) *spare[T] {
	return &spare[T]{end: end, wanted: make(chan struct{}, 1), taken: make(chan struct{}, 1), free: make(chan *T, 1)}
}

// take returns what is ready, or nil. The caller calls done after its use, with what can be used again or nil.
func (s *spare[T]) take() (v *T, done func(next *T)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.value == nil {
		return nil, nil
	}
	v, s.value = s.value, nil
	s.taken <- struct{}{}
	return v, func(next *T) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.over {
			s.free <- next
		} else if next != nil {
			s.end(next)
		}
	}
}

// offer hands over a value that take did not return. It ends if there is another one, or about to be.
func (s *spare[T]) offer(v *T) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.wake == nil {
		s.end(v)
		return
	}
	s.free <- v
	s.wake()
	s.wake = nil
}

// nudge wakes a resting keep loop without offering a value.
func (s *spare[T]) nudge() {
	s.mu.Lock()
	wake := s.wake
	s.mu.Unlock()
	if wake != nil {
		wake()
	}
}

// rest waits for the time d, or until offer, and returns its value.
func (s *spare[T]) rest(ctx context.Context, sleep func(context.Context, time.Duration) error, d time.Duration) (v *T) {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	s.mu.Lock()
	s.wake = stop
	s.mu.Unlock()
	_ = sleep(ctx, d)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wake = nil
	select {
	case v = <-s.free:
	default:
	}
	return v
}

// wait returns when the value that is on its way is ready to be taken, or at once without one.
func (s *spare[T]) wait(ctx context.Context) {
	s.mu.Lock()
	opening := s.opening
	s.mu.Unlock()
	if opening == nil {
		return
	}
	select {
	case s.wanted <- struct{}{}:
	default:
	}
	select {
	case <-opening:
	case <-ctx.Done():
	}
}

// drop empties s unless v was taken.
func (s *spare[T]) drop() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	was := s.value != nil
	s.value = nil
	return was
}

// keep has a value of open ready until ctx ends. open returns how long to wait after a failure.
func (s *spare[T]) keep(ctx context.Context, sleep func(context.Context, time.Duration) error, open func() (*T, time.Duration), ended func(*T) <-chan struct{}) {
	var v *T
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.over = true
		select {
		case v = <-s.free:
		default:
		}
		if v != nil {
			s.end(v)
		}
	}()
	for ctx.Err() == nil {
		opening := make(chan struct{})
		s.mu.Lock()
		s.opening = opening
		s.mu.Unlock()
		var retry time.Duration
		if v == nil {
			v, retry = open()
		}
		s.mu.Lock()
		s.value, s.opening = v, nil
		s.mu.Unlock()
		close(opening)
		select {
		case <-s.wanted:
		default:
		}
		if v == nil {
			v = s.rest(ctx, sleep, retry)
			continue
		}
		select {
		case <-s.taken:
		case <-ended(v):
			if s.drop() {
				v = s.rest(ctx, sleep, libvirtRetry)
				continue
			}
			<-s.taken
		case <-ctx.Done():
			if !s.drop() {
				v = nil
			}
			return
		}
		v = nil
		select {
		case v = <-s.free:
		case <-ctx.Done():
		}
	}
}

// ready is what waits at the connection of a reader.
type ready struct {
	shell   *spare[shell]
	picture *spare[vnc.Server]
}

// prepare keeps a shell and the picture of the display ready until ctx ends.
func (w *libvirtWatch) prepare(ctx context.Context, s *session.Session, l *link) {
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() {
		l.ready.shell.keep(ctx, w.a.sleep, func() (*shell, time.Duration) {
			sh, err := openShell(ctx, l.v, consoleCommand(s, true))
			if err != nil {
				return nil, libvirtRetry
			}
			return sh, 0
		}, func(sh *shell) <-chan struct{} { return sh.ended })
	})
	l.ready.picture.keep(ctx, w.a.sleep, func() (*vnc.Server, time.Duration) {
		port := w.xvnc(s.ID)
		if port == 0 {
			return nil, libvirtRetry
		}
		if !vnc.Room() {
			return nil, libvirtRefresh
		}
		p, err := dialDisplay(ctx, l.v, port)
		if err != nil {
			return nil, libvirtRetry
		}
		select {
		case w.loading <- struct{}{}:
		case <-l.ready.picture.wanted:
			if p.Prefetch() != nil {
				return nil, libvirtRetry
			}
			return p, 0
		case <-ctx.Done():
			p.Close()
			return nil, 0
		}
		if p.Prefetch() != nil {
			<-w.loading
			return nil, libvirtRetry
		}
		go func() {
			defer func() { <-w.loading }()
			t := time.NewTimer(displayTimeout) // without holding up the other machines
			defer t.Stop()
			select {
			case <-p.Fetched():
			case <-p.Ended():
			case <-t.C:
			}
		}()
		return p, 0
	}, (*vnc.Server).Ended)
}

// xvnc returns the port of the display of a machine if it can be kept without a viewer, or 0. Another server than
// Xvnc can end with its first viewer.
func (w *libvirtWatch) xvnc(id string) uint16 {
	w.mu.Lock()
	defer w.mu.Unlock()
	if m := w.seen[id]; m.hardware.VNC == m.xvnc {
		return m.xvnc
	}
	return 0
}

// dialDisplay connects to a VNC server that Handshake accepts.
func dialDisplay(ctx context.Context, v *vm.VM, port uint16) (*vnc.Server, error) {
	ctx, stop := context.WithTimeout(ctx, displayTimeout)
	defer stop()
	d, err := v.DialLoopback(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port))))
	if err != nil {
		return nil, err
	}
	unwatch := context.AfterFunc(ctx, func() { d.Close() }) // an SSH channel has no deadlines
	srv, err := vnc.Handshake(d)
	if !unwatch() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		d.Close()
		return nil, err
	}
	return srv, nil
}

// readings splits the output of libvirtSample.
type readings struct {
	rest []byte
	each func(raw string) error
}

func (r *readings) Write(p []byte) (int, error) {
	r.rest = append(r.rest, p...)
	for {
		raw, rest, ok := cutReading(r.rest)
		if !ok {
			break
		}
		if err := r.each(raw); err != nil {
			return 0, err
		}
		r.rest = rest
	}
	if len(r.rest) > maxHeld {
		return 0, errReading
	}
	return len(p), nil
}
