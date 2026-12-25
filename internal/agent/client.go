package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"sync/atomic"
)

const maxQueuedCancels = 64

// Client sends multiplexed NDJSON RPC requests over an SSH-stdio channel.
// Cancelling a Call sends a cancel notification without closing the channel.
type Client struct {
	stdin   io.WriteCloser
	closeFn func()

	writeMu       sync.Mutex
	cancelMu      sync.Mutex
	cancels       []uint64
	cancelRunning bool
	mu            sync.Mutex
	nextID        uint64
	pending       map[uint64]chan Response
	readErr       error
	done          chan struct{}
	closed        atomic.Bool
}

// NewClient wraps stdin/stdout pipes and begins reading responses immediately.
func NewClient(stdin io.WriteCloser, stdout io.Reader, closeFn func()) *Client {
	if closeFn == nil {
		closeFn = func() {}
	}
	c := &Client{
		stdin:   stdin,
		closeFn: closeFn,
		pending: make(map[uint64]chan Response),
		done:    make(chan struct{}),
	}
	go c.readLoop(stdout)
	return c
}

func (c *Client) readLoop(r io.Reader) {
	br := bufio.NewReader(r)
	var err error
	for {
		var line []byte
		line, err = readNDJSONLine(br)
		if err != nil {
			break
		}
		if len(line) == 0 {
			continue
		}
		var resp Response
		if json.Unmarshal(line, &resp) != nil {
			continue
		}
		c.mu.Lock()
		ch := c.pending[resp.ID]
		delete(c.pending, resp.ID)
		c.mu.Unlock()
		if ch != nil {
			ch <- resp
		}
	}
	if errors.Is(err, io.EOF) {
		err = io.ErrUnexpectedEOF
	}
	c.mu.Lock()
	c.readErr = err
	for id, ch := range c.pending {
		delete(c.pending, id)
		close(ch)
	}
	c.mu.Unlock()
	close(c.done)
}

func (c *Client) writeRequest(req Request) error {
	b, err := json.Marshal(req)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err = c.stdin.Write(b)
	return err
}

// Call sends method with params and decodes the response into out (may be nil).
func (c *Client) Call(ctx context.Context, method string, params, out any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.closed.Load() {
		return errors.New("agent client closed")
	}
	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		rawParams = b
	}
	ch := make(chan Response, 1)
	c.mu.Lock()
	select {
	case <-c.done:
		err := c.readErr
		c.mu.Unlock()
		return err
	default:
	}
	c.nextID++
	id := c.nextID
	c.pending[id] = ch
	c.mu.Unlock()

	if err := c.writeRequest(Request{ID: id, Method: method, Params: rawParams}); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return err
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			c.mu.Lock()
			err := c.readErr
			c.mu.Unlock()
			return err
		}
		if resp.Error != nil {
			return resp.Error
		}
		if out != nil && len(resp.Result) > 0 {
			return json.Unmarshal(resp.Result, out)
		}
		return nil
	case <-c.done:
		c.mu.Lock()
		err := c.readErr
		c.mu.Unlock()
		return err
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		c.sendCancel(id)
		return ctx.Err()
	}
}

func (c *Client) isDone() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

func (c *Client) sendCancel(id uint64) {
	if c.closed.Load() || c.isDone() {
		return
	}
	c.cancelMu.Lock()
	if len(c.cancels) >= maxQueuedCancels {
		c.cancelMu.Unlock()
		return
	}
	c.cancels = append(c.cancels, id)
	running := c.cancelRunning
	if !running {
		c.cancelRunning = true
	}
	c.cancelMu.Unlock()
	if running {
		return
	}
	go c.drainCancels()
}

func (c *Client) drainCancels() {
	for {
		c.cancelMu.Lock()
		if len(c.cancels) == 0 || c.closed.Load() || c.isDone() {
			c.cancels = nil
			c.cancelRunning = false
			c.cancelMu.Unlock()
			return
		}
		id := c.cancels[0]
		c.cancels[0] = 0
		c.cancels = c.cancels[1:]
		if len(c.cancels) == 0 {
			c.cancels = nil
		}
		c.cancelMu.Unlock()
		cp, _ := json.Marshal(CancelParams{ID: id})
		_ = c.writeRequest(Request{Method: "cancel", Params: cp})
	}
}

// Close closes the agent stdin/channel without closing the parent SSH connection.
func (c *Client) Close() {
	if !c.closed.CompareAndSwap(false, true) {
		return
	}
	_ = c.stdin.Close()
	c.closeFn()
	<-c.done
}
