package backend

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/maci0/sortie/internal/retry"
	"github.com/maci0/sortie/internal/textbound"
)

const (
	grokStreamMethod = "StreamBackgroundComposerUpdates"
	// grokStreamSilence ends a stream that sends nothing. The server sends a heartbeat every 10 seconds.
	grokStreamSilence = 90 * time.Second
	// maxGrokFrame bounds one message. The largest is the snapshot, which GrokFeed keeps to one agent.
	maxGrokFrame = 4 << 20
	// After grokStreamFailures connections in a row without a message, the feed forgets its place and
	// waits longer between attempts.
	grokStreamFailures = 3
)

var errNotGrokStream = errors.New(grokStreamMethod + ": the answer is not a stream")

// GrokFeed follows the update stream behind the sidebar of the grok CLI, which reports each change of the
// account's agents about 0.2 seconds after it happened: docs/labs/grok-sidebar-api.md. The stream is
// undocumented, so callers keep their own reads for the time Status and States report nothing.
type GrokFeed struct {
	// Seed, when set, reads the status of every agent. Without it an agent is unknown until it changes.
	Seed func(context.Context) (map[string]Status, error)
	// Changed, when set, is called for each agent whose status changed, or is seen for the first time in an
	// update. Updates wait while it runs.
	Changed func(agent string, st Status)

	mu     sync.Mutex
	live   bool // the stream is up, so states holds
	states map[string]Status
}

// Status returns an agent's status if the stream is up and has reported a status sortie knows.
func (f *GrokFeed) Status(agent string) (Status, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st, ok := f.states[agent]
	return st, ok && f.live && st != Unknown
}

// States returns the status of every agent if the stream is up. It needs Seed.
func (f *GrokFeed) States() (map[string]Status, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.live || f.Seed == nil {
		return nil, false
	}
	return maps.Clone(f.states), true
}

func (f *GrokFeed) setLive(live bool) {
	f.mu.Lock()
	f.live = live
	f.mu.Unlock()
}

// Follow reads the stream until ctx ends. A lost connection resumes where it stopped.
func (f *GrokFeed) Follow(ctx context.Context) {
	cursor, failures := "", 0
	for ctx.Err() == nil {
		heard, err := f.connect(ctx, &cursor)
		f.setLive(false)
		if heard {
			failures = 0
		}
		failures++
		low, high := time.Second, time.Second<<min(failures, 5)
		status, answered := errors.AsType[*rpcStatusError](err)
		if answered && status.Code < 500 || errors.Is(err, errNotGrokStream) || failures > grokStreamFailures {
			// Refused, or down for long: the server may no longer know the cursor.
			cursor = ""
			low, high = 30*time.Second, 90*time.Second
		}
		if retry.Sleep(ctx, low+rand.N(high-low)) != nil {
			return
		}
	}
}

type grokStreamMessage struct {
	Snapshot *struct {
		ResumeCursor string `json:"resumeCursor"`
	} `json:"snapshot"`
	Event *struct {
		Event struct {
			ID             string `json:"bcId"`
			WorkflowStatus string `json:"workflowStatus"`
			IsArchived     bool   `json:"isArchived"`
			Kind           string `json:"kind"`
		} `json:"event"`
		ResumeCursor string `json:"resumeCursor"`
	} `json:"event"`
	Heartbeat *struct {
		ResumeCursor string `json:"resumeCursor"`
	} `json:"heartbeat"`
}

// connect opens the stream at cursor and applies its messages. heard reports whether one arrived.
func (f *GrokFeed) connect(ctx context.Context, cursor *string) (heard bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	silence := time.AfterFunc(grokStreamSilence, cancel)
	defer silence.Stop()
	request := map[string]any{"snapshotN": 1}
	complete := *cursor != "" // states holds every change up to the cursor
	if complete {
		request["resumeCursor"] = *cursor
	}
	body, err := openGrokStream(ctx, grokStreamMethod, request)
	if err != nil {
		return false, err
	}
	defer body.Close()
	for {
		data, err := readGrokFrame(body)
		if err != nil {
			return heard, err
		}
		silence.Reset(grokStreamSilence)
		var m grokStreamMessage
		if err := json.Unmarshal(data, &m); err != nil {
			return heard, fmt.Errorf("%s: %w", grokStreamMethod, err)
		}
		switch {
		case m.Snapshot != nil: // a new start: changes may have been missed
			states := map[string]Status{}
			if f.Seed != nil {
				if states, err = f.Seed(ctx); err != nil {
					return heard, err
				}
				silence.Reset(grokStreamSilence)
			}
			f.mu.Lock()
			f.states = states
			f.mu.Unlock()
			complete = true
			*cursor = m.Snapshot.ResumeCursor
		case m.Event != nil:
			e := m.Event.Event
			if e.ID != "" {
				f.apply(e.ID, feedStatus(e.Kind, e.WorkflowStatus, e.IsArchived))
			}
			silence.Reset(grokStreamSilence) // Changed can take long
			if m.Event.ResumeCursor != "" {
				*cursor = m.Event.ResumeCursor
			}
		case m.Heartbeat != nil:
			if m.Heartbeat.ResumeCursor != "" {
				*cursor = m.Heartbeat.ResumeCursor
			}
		default:
			continue // a message this version does not know
		}
		heard = true
		f.setLive(complete)
	}
}

func (f *GrokFeed) apply(agent string, st Status) {
	f.mu.Lock()
	if f.states == nil {
		f.states = map[string]Status{}
	}
	old, known := f.states[agent]
	f.states[agent] = st
	f.mu.Unlock()
	if f.Changed != nil && (!known || old != st) {
		f.Changed(agent, st)
	}
}

// feedStatus maps an update to the status grokStatusOf gives the same agent.
func feedStatus(kind, workflow string, archived bool) Status {
	switch {
	case archived, strings.HasSuffix(kind, "_DELETED"), strings.HasSuffix(workflow, "_ARCHIVED"),
		strings.HasSuffix(workflow, "_EXPIRED"):
		return Stopped
	case strings.HasSuffix(workflow, "_RUNNING"), strings.HasSuffix(workflow, "_NOT_YET_STARTED"),
		strings.HasSuffix(workflow, "_WAITING_FOR_BACKGROUND_WORK"):
		return Running
	case strings.HasSuffix(workflow, "_IDLE"):
		return Finished
	case strings.HasSuffix(workflow, "_ERROR"):
		return Failed
	}
	return Unknown
}

// openGrokStream starts a Connect server stream. Unlike rpc, only ctx bounds it.
func openGrokStream(ctx context.Context, method string, request any) (io.ReadCloser, error) {
	token, err := rpcToken()
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	frame := binary.BigEndian.AppendUint32([]byte{0}, uint32(len(payload)))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rpcEndpoint+method, bytes.NewReader(append(frame, payload...)))
	if err != nil {
		return nil, err
	}
	const contentType = "application/connect+json"
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Connect-Protocol-Version", "1")
	var blocked atomic.Bool
	hc := rpcClient(&blocked)
	hc.Timeout = 0
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	got, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
	if resp.StatusCode != http.StatusOK || strings.ToLower(strings.TrimSpace(got)) != contentType {
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			textbound.DrainBody(resp.Body)
			return nil, errNotGrokStream
		}
		return nil, newRPCStatusError(method, resp)
	}
	return resp.Body, nil
}

// readGrokFrame reads one message: a flag byte, a big-endian length and the JSON. Flag 2 marks the last
// message, which carries the error that ended the stream, if any.
func readGrokFrame(r io.Reader) ([]byte, error) {
	var head [5]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return nil, err
	}
	size := binary.BigEndian.Uint32(head[1:])
	if size > maxGrokFrame {
		return nil, fmt.Errorf("%s: message of %d bytes exceeds the limit", grokStreamMethod, size)
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(r, data); err != nil {
		return nil, err
	}
	switch head[0] {
	case 0:
		return data, nil
	case 2:
		return nil, io.EOF
	}
	return nil, fmt.Errorf("%s: unsupported message flag %d", grokStreamMethod, head[0])
}
