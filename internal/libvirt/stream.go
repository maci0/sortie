package libvirt

import (
	"context"
	"io"
)

const (
	maxStreams = 16 // consoles, screenshots and displays of one client
	maxActions = 16 // concurrent async domain actions per client
	// maxInput bounds the console packets a machine has not taken yet.
	maxInput = 64
	// maxOutput bounds the console chunks in a client's queue, which slows the machine down instead of
	// filling the queue.
	maxOutput   = 16
	streamChunk = 32 << 10
)

// stream is an open console.
type stream struct {
	cancel context.CancelFunc
	in     chan []byte // sent to and closed by the read loop only
}

// input ends the console when the machine does not keep up.
func (st *stream) input(b []byte) {
	select {
	case st.in <- b:
	default:
		st.cancel()
	}
}

// chanReader reads the packets of a channel until it closes or ctx ends.
type chanReader struct {
	ctx  context.Context
	in   <-chan []byte
	rest []byte
}

func (r *chanReader) Read(p []byte) (int, error) {
	for len(r.rest) == 0 {
		select {
		case b, ok := <-r.in:
			if !ok {
				return 0, io.EOF
			}
			r.rest = b
		case <-r.ctx.Done():
			return 0, r.ctx.Err()
		}
	}
	n := copy(p, r.rest)
	r.rest = r.rest[n:]
	return n, nil
}

type streamWriter struct {
	c   *client
	ctx context.Context
	st  *stream
	h   header
}

// send queues a packet unless the client has ended the stream.
func (w streamWriter) send(m item) {
	w.c.s.mu.Lock()
	defer w.c.s.mu.Unlock()
	if w.c.streams[w.h.serial] == w.st {
		w.c.send(m)
	} else if m.chunk {
		<-w.c.output
	}
}

func (w streamWriter) Write(p []byte) (int, error) {
	done := 0
	for done < len(p) {
		select {
		case w.c.output <- struct{}{}:
		case <-w.ctx.Done():
			return done, w.ctx.Err()
		}
		n := min(len(p)-done, streamChunk)
		w.send(item{msg: w.h.message(p[done : done+n]), chunk: true})
		done += n
	}
	return done, nil
}

// openConsole starts a console whose stream has the serial of the call h. The caller holds s.mu.
func (c *client) openConsole(h header, d *domain) error {
	if c.s.Console == nil {
		return &rpcError{errNoSupport, "no console"}
	}
	if d.State != Running {
		return &rpcError{errInvalid, "the machine is not running"}
	}
	if len(c.streams) >= maxStreams {
		return &rpcError{errInvalid, "too many open consoles"}
	}
	if c.streams[h.serial] != nil {
		return &rpcError{errRPC, "stream already open"}
	}
	ctx, cancel := context.WithCancel(c.ctx)
	st := &stream{cancel: cancel, in: make(chan []byte, maxInput)}
	c.streams[h.serial] = st
	id := d.UUID
	h.kind, h.status = kindStream, statusContinue
	c.jobs.Go(func() {
		defer cancel()
		out := streamWriter{c, ctx, st, h}
		if err := c.s.Console(ctx, id, &chanReader{ctx: ctx, in: st.in}, out); err != nil && ctx.Err() == nil {
			// virt-manager only logs a stream's error, so show it in the terminal.
			_, _ = io.WriteString(out, "\r\nsortie: "+err.Error()+"\r\n")
		}
		out.send(item{msg: h.message(nil)}) // an empty packet is the end of the output
	})
	return nil
}

// openScreenshot captures a domain screenshot asynchronously, replies with its MIME type, and streams
// the image bytes on h.serial. The caller holds s.mu.
func (c *client) openScreenshot(h header, d *domain) error {
	if c.s.Screenshot == nil {
		return &rpcError{errNoSupport, "no screenshot"}
	}
	if !d.State.active() || d.VNC == 0 {
		return &rpcError{errInvalid, "the machine has no VNC server"}
	}
	if len(c.streams) >= maxStreams {
		return &rpcError{errInvalid, "too many open streams"}
	}
	if c.actions >= maxActions {
		return &rpcError{errInvalid, "too many concurrent actions"}
	}
	if c.streams[h.serial] != nil {
		return &rpcError{errRPC, "stream already open"}
	}
	ctx, cancel := context.WithCancel(c.ctx)
	st := &stream{cancel: cancel, in: make(chan []byte, maxInput)}
	c.streams[h.serial] = st
	c.actions++
	id := d.UUID
	c.jobs.Go(func() {
		defer cancel()
		data, mime, err := c.s.Screenshot(ctx, id)
		c.s.mu.Lock()
		c.actions--
		if c.streams[h.serial] != st {
			c.s.mu.Unlock()
			return
		}
		replyH := h
		replyH.kind = kindReply
		var e encoder
		if err != nil {
			delete(c.streams, h.serial)
			close(st.in)
			replyH.status = statusError
			e.fail(err)
			c.send(item{msg: replyH.message(e.b)})
			c.s.mu.Unlock()
			return
		}
		e.optStr(mime)
		c.send(item{msg: replyH.message(e.b)})
		c.s.mu.Unlock()

		streamH := h
		streamH.kind, streamH.status = kindStream, statusContinue
		out := streamWriter{c, ctx, st, streamH}
		_, _ = out.Write(data)
		out.send(item{msg: streamH.message(nil)}) // an empty packet is the end of the output
	})
	return errLater
}

// streamPacket handles input for a console, or its end. The caller holds s.mu.
func (c *client) streamPacket(h header, payload []byte) {
	st := c.streams[h.serial]
	if h.status == statusContinue {
		if st != nil && len(payload) > 0 {
			st.input(payload)
		}
		return
	}
	if st != nil {
		delete(c.streams, h.serial)
		close(st.in)
		st.cancel()
	}
	h.status = statusOK // both a finish and an abort wait for this
	c.send(item{msg: h.message(nil)})
}

// openGraphics answers the call h with a descriptor at once and connects it to the display afterwards. Clients
// wait for the answer in their user interface, which would freeze for the round trips to the machine. The
// caller holds s.mu.
func (c *client) openGraphics(h header, d *domain) error {
	if c.s.Graphics == nil || d.VNC == 0 {
		return &rpcError{errInvalid, "the machine has no VNC server"}
	}
	if c.displays >= maxStreams {
		return &rpcError{errInvalid, "too many open displays"}
	}
	conn, file, err := socketPair()
	if err != nil {
		return err
	}
	h.kind = kindReplyFDs
	var e encoder
	e.count(1)
	c.send(item{msg: h.message(e.b), file: file})
	c.displays++
	id := d.UUID
	c.jobs.Go(func() {
		defer func() {
			c.s.mu.Lock()
			c.displays--
			c.s.mu.Unlock()
		}()
		defer conn.Close()
		defer context.AfterFunc(c.ctx, func() { conn.Close() })()
		c.s.Graphics(c.ctx, id, conn)
	})
	return nil
}
