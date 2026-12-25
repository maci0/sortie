package cli

import (
	"context"
	"sync"
	"time"

	"github.com/maci0/sortie/internal/agent"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/vm"
)

type probeConn struct {
	conn vm.Conn
	v    *vm.VM
	st   *vm.Stream
	ag   *agent.Client
}

func (c *probeConn) close() {
	if c.ag != nil {
		c.ag.Close()
	}
	if c.st != nil {
		c.st.Close()
	}
	c.v.Close()
}

type probeSpec struct {
	timeout       time.Duration // 0 uses caller ctx
	keep          func(*session.Session) bool
	agentCall     func(context.Context, *agent.Client, *session.Session) (string, error)
	agentKeepErr  func(error) bool
	streamSetup   func(*session.Session) string
	streamBody    string
	streamKeepErr func(error) bool
	callOnOpen    bool
}

// probePool caches one SSH connection and either an agent client or a command stream per session.
type probePool struct {
	spec      probeSpec
	openAgent func(context.Context, *vm.VM) (*agent.Client, error)
	mu        sync.Mutex
	conns     map[string]*probeConn
}

func newProbePool(spec probeSpec) *probePool {
	return &probePool{spec: spec, conns: make(map[string]*probeConn)}
}

func (p *probePool) prune(sessions []*session.Session) {
	keep := make(map[string]vm.Conn, len(sessions))
	for _, s := range sessions {
		if p.spec.keep == nil || p.spec.keep(s) {
			keep[s.ID] = connOf(s)
		}
	}
	var drop []*probeConn
	p.mu.Lock()
	for id, c := range p.conns {
		if conn, ok := keep[id]; !ok || conn != c.conn {
			drop = append(drop, c)
			delete(p.conns, id)
		}
	}
	p.mu.Unlock()
	for _, c := range drop {
		c.close()
	}
}

func (p *probePool) take(id string, conn vm.Conn) *probeConn {
	p.mu.Lock()
	c := p.conns[id]
	if c != nil {
		delete(p.conns, id)
	}
	p.mu.Unlock()
	if c != nil && c.conn != conn {
		c.close()
		return nil
	}
	return c
}

func (p *probePool) put(id string, c *probeConn) {
	p.mu.Lock()
	old := p.conns[id]
	p.conns[id] = c
	p.mu.Unlock()
	if old != nil {
		old.close()
	}
}

func (p *probePool) closeAll() {
	p.mu.Lock()
	drop := make([]*probeConn, 0, len(p.conns))
	for id, c := range p.conns {
		drop = append(drop, c)
		delete(p.conns, id)
	}
	p.mu.Unlock()
	for _, c := range drop {
		c.close()
	}
}

func (p *probePool) call(ctx context.Context, s *session.Session, refresh func(*vm.VM)) (string, error) {
	pctx := ctx
	if p.spec.timeout > 0 {
		var cancel context.CancelFunc
		pctx, cancel = context.WithTimeout(ctx, p.spec.timeout)
		defer cancel()
	}
	keepErr := func(fn func(error) bool, err error) bool {
		return err == nil || fn != nil && fn(err)
	}
	conn := connOf(s)
	if c := p.take(s.ID, conn); c != nil {
		var out string
		var err error
		var keep bool
		if c.ag != nil {
			out, err = p.spec.agentCall(pctx, c.ag, s)
			keep = keepErr(p.spec.agentKeepErr, err)
		} else {
			out, err = c.st.Call(pctx, "")
			keep = keepErr(p.spec.streamKeepErr, err)
		}
		if keep {
			if err == nil && refresh != nil {
				refresh(c.v)
			}
			p.put(s.ID, c)
			return out, err
		}
		c.close()
		if pctx.Err() != nil {
			return "", pctx.Err()
		}
	}
	v, err := vm.Probe(pctx, conn)
	if err != nil {
		return "", err
	}
	if p.openAgent != nil && agentEnabled() {
		ag, aerr := p.openAgent(pctx, v)
		if aerr != nil {
			v.Close()
			return "", aerr
		}
		if ag != nil {
			if !p.spec.callOnOpen {
				if refresh != nil {
					refresh(v)
				}
				p.put(s.ID, &probeConn{conn: conn, v: v, ag: ag})
				return "", nil
			}
			out, err := p.spec.agentCall(pctx, ag, s)
			if keepErr(p.spec.agentKeepErr, err) {
				if err == nil && refresh != nil {
					refresh(v)
				}
				p.put(s.ID, &probeConn{conn: conn, v: v, ag: ag})
				return out, err
			}
			ag.Close()
			v.Close()
			return "", err
		}
	}
	st, err := v.OpenStream(pctx, p.spec.streamSetup(s), p.spec.streamBody)
	if err != nil {
		v.Close()
		return "", err
	}
	out, err := st.Call(pctx, "")
	if keepErr(p.spec.streamKeepErr, err) {
		if err == nil && refresh != nil {
			refresh(v)
		}
		p.put(s.ID, &probeConn{conn: conn, v: v, st: st})
		return out, err
	}
	st.Close()
	v.Close()
	return "", err
}

func callRunStateAgent(ctx context.Context, ag *agent.Client, s *session.Session) (string, error) {
	var rs agent.RunStateResult
	err := ag.Call(ctx, "run_state", agent.RunStateParams{Dir: sessionDirPath(s), Target: "=sortie-" + s.ID + ":"}, &rs)
	return rs.State, err
}

// runStateCursor keeps one SSH connection and either an agent client or a run_state
// stream open across polling rounds for a single session.
type runStateCursor struct {
	openAgent func(context.Context, *vm.VM) (*agent.Client, error)
	shared    *sharedVM
	conn      vm.Conn
	lease     *vmLease
	v         *vm.VM
	st        *vm.Stream
	ag        *agent.Client
}

func (c *runStateCursor) close(broken bool) {
	if c.ag != nil {
		c.ag.Close()
		c.ag = nil
	}
	if c.st != nil {
		c.st.Close()
		c.st = nil
	}
	if c.lease != nil {
		c.shared.release(c.lease, broken)
		c.lease = nil
		c.v = nil
	} else if c.v != nil {
		c.v.Close()
		c.v = nil
	}
}

func (c *runStateCursor) read(ctx context.Context, s *session.Session) (string, error) {
	conn := connOf(s)
	if c.v != nil && c.conn != conn {
		c.close(false)
	}
	pctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	var err error
	if c.v == nil {
		if c.shared != nil {
			c.lease, err = c.shared.acquire(pctx, conn)
			if err == nil {
				c.v = c.lease.v
			}
		} else {
			c.v, err = vm.Probe(pctx, conn)
		}
		if err == nil && c.openAgent != nil && agentEnabled() {
			c.ag, err = c.openAgent(pctx, c.v)
		}
		if err == nil && c.ag == nil {
			c.st, err = c.v.OpenStream(pctx, runStateSetup(s), runStateBody)
		}
		if err != nil {
			c.close(true)
			return "", err
		}
		c.conn = conn
	}
	var state string
	if c.ag != nil {
		state, err = callRunStateAgent(pctx, c.ag, s)
	} else {
		state, err = c.st.Call(pctx, "")
	}
	if err != nil {
		c.close(true)
	}
	return state, err
}
