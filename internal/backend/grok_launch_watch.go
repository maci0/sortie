package backend

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/maci0/sortie/internal/retry"
)

const (
	// A launch reads the bootstrap's log every bootLogEvery, and every bootLogSlow once it took
	// bootLogPatience.
	bootLogEvery    = 2 * time.Second
	bootLogSlow     = 10 * time.Second
	bootLogPatience = 3 * time.Minute
	// agentAppears is how long a new agent may be unknown to Grok.
	agentAppears = 30 * time.Second
	// bootLastRead bounds the read after a wait that failed.
	bootLastRead = 10 * time.Second
)

// grokLaunch looks into a starting Grok VM through Grok's API, beside the rendezvous. It reads the address
// from the bootstrap's log, which works for a report that got lost and for a launcher that was restarted,
// and it learns from the update stream at once when the agent ends its turn.
type grokLaunch struct {
	agent, topic string
	only         bool         // the VM cannot report to this launch
	check        func() error // checks the agent; an error ends the launch
	done         func()       // ends the rendezvous' wait
	log          io.Writer
	feed         GrokFeed
	wg           sync.WaitGroup

	mu       sync.Mutex
	addr     string
	stage    string // how far the VM got; "" if the API did not tell
	unusable bool   // the API refused to tell, so asking again is no use
	err      error  // the failed check
}

// start watches until ctx ends, or until the launch is decided.
func (l *grokLaunch) start(ctx context.Context) {
	l.feed.Changed = func(agent string, st Status) {
		if agent != l.agent || st == Running {
			return
		}
		if err := l.check(); err != nil && ctx.Err() == nil {
			l.fail(err)
		}
	}
	l.wg.Go(func() { l.feed.Follow(ctx) })
	l.wg.Go(func() { l.readLog(ctx) })
}

// running reports that the agent's turn goes on, by the stream. Without that news the caller has to ask.
func (l *grokLaunch) running() bool {
	st, ok := l.feed.Status(l.agent)
	return ok && st == Running
}

func (l *grokLaunch) fail(err error) {
	l.mu.Lock()
	l.err = err
	l.mu.Unlock()
	l.done()
}

func (l *grokLaunch) found() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.addr != ""
}

func (l *grokLaunch) readLog(ctx context.Context) {
	started := time.Now()
	for ctx.Err() == nil {
		err := l.read(ctx, started)
		if l.found() {
			l.done()
			return
		}
		if l.unusable {
			if l.only {
				l.fail(fmt.Errorf("read the address of agent %s from its VM: %w; remove the session and launch again", l.agent, err))
			}
			return
		}
		if l.only && grokAgentMissing(err) && time.Since(started) >= agentAppears {
			l.fail(fmt.Errorf("Grok has no agent %s: its launch never arrived there, or it was deleted; remove the session and launch again", l.agent))
			return
		}
		pause := bootLogEvery
		if time.Since(started) > bootLogPatience {
			pause = bootLogSlow
		}
		if retry.Sleep(ctx, pause) != nil {
			return
		}
	}
}

func (l *grokLaunch) read(ctx context.Context, started time.Time) error {
	addr, stage, unusable, err := readBootLog(ctx, l.agent, l.topic)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.unusable = unusable
	if err != nil {
		return err
	}
	if (l.stage == "" || l.stage == bootNoVM) && stage == bootNoSetup && l.log != nil {
		fmt.Fprintf(l.log, "the VM has started (%s); waiting for its SSH server\n", time.Since(started).Round(time.Second))
	}
	l.addr, l.stage = addr, stage
	return nil
}

// result returns the address, or why the wait that ended with waitErr has none. Call it after wg.Wait, with
// the launch's own ctx.
func (l *grokLaunch) result(ctx context.Context, waitErr error) (string, error) {
	if l.addr == "" && !l.unusable && ctx.Err() == nil {
		// The agent may end its turn right after the server started.
		last, cancel := context.WithTimeout(ctx, bootLastRead)
		defer cancel()
		_ = l.read(last, time.Now())
	}
	if l.addr != "" {
		return l.addr, nil
	}
	if l.err != nil && ctx.Err() == nil {
		waitErr = l.err
	}
	if errors.Is(waitErr, ErrSetupDeclined) {
		return "", waitErr
	}
	if l.stage != "" {
		waitErr = fmt.Errorf("%w (%s)", waitErr, l.stage)
	}
	if ctx.Err() == nil {
		if trouble := bootTrouble(ctx, l.agent, l.topic); trouble != "" {
			waitErr = fmt.Errorf("%w (%s)", waitErr, trouble)
		}
	}
	return "", waitErr
}
