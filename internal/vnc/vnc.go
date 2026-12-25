// Package vnc speeds up a VNC display (RFC 6143) over a slow connection with long round trips. It sits
// between a viewer on this computer and a server without a password, and asks the server for more than the
// viewer does: JPEG for photographic areas, which TigerVNC sharpens without loss once they rest, updates
// that do not wait for the viewer's requests, and fences, by which the server measures the connection and
// does not queue outdated frames. It can fetch the first picture before there is a viewer, and keep the display
// of one that left for the next.
package vnc

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"sync"
	"time"
)

const version = "RFB 003.008\n"

// Encodings and pseudo-encodings.
const (
	encRaw           = 0
	encCopyRect      = 1
	encTight         = 7
	encZRLE          = 16
	encQuality       = -32 // plus 0 to 9
	encDesktopSize   = -223
	encLastRect      = -224
	encCursor        = -239
	encCompression   = -256 // plus 0 to 9
	encPointerChange = -257
	encExtendedKey   = -258
	encLEDState      = -261
	encDesktopName   = -307
	encExtendedSize  = -308
	encFence         = -312
	encContinuous    = -313
	encAlphaCursor   = -314
	encClipboard     = -0x3F5E1A32 // 0xC0A1E5CE
)

// relayed are the encodings whose rectangles rect can delimit. A viewer gets no other.
var relayed = []int32{encRaw, encCopyRect, encTight, encZRLE, encDesktopSize, encLastRect, encCursor,
	encPointerChange, encExtendedKey, encLEDState, encDesktopName, encExtendedSize, encAlphaCursor, encClipboard}

// The quality of JPEG areas until the server sharpens them, by the round trip to it.
const (
	farQuality  = 2
	nearQuality = 8
	near        = 30 * time.Millisecond
	compression = 6
)

const (
	fenceRequest   = 1 << 31
	fenceSupported = 7 // block before, block after, synchronize next
	maxFence       = 64
	maxServerName  = 1 << 16
	maxOpening     = 1 << 10
	maxPicture     = 32 << 20
	maxKept        = 8 << 20 // the next viewer decodes it in about a second
	maxDown        = 256
	clipboardCaps  = 1 << 24 // the extended clipboard message that a viewer needs to use it
)

// VirtManager is how gtk-vnc 1.6, the viewer of virt-manager, opens a display of 24 bits per pixel.
var VirtManager = append([]byte{0, 0, 0, 0, 32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0, 0, 0, 0},
	encodingsMessage(encTight, -309, encExtendedKey, -316, encLEDState, encExtendedSize, encDesktopSize, encDesktopName, encClipboard,
		encLastRect, 0x574D5669, -259, encAlphaCursor, encCursor, -240, encPointerChange, encZRLE, 5, 2, encCopyRect, encRaw)...)

// Server is a VNC server after the handshake.
type Server struct {
	conn net.Conn
	r    *bufio.Reader
	w    *bufio.Writer // to the viewer, used by the goroutine of run
	init []byte        // the ServerInit message

	record  *recording // the end of w
	waiting bool       // for the picture of Prefetch, used by the goroutine of run
	pixels  bool       // the server sent some, used by the same
	fetched chan struct{}
	first   []byte // the first request of a viewer
	want    []byte // what a viewer has to send for the record to be right
	opening []byte // what the viewer sent before its first request
	ended   chan struct{}
	err     error // of run, once ended closes

	mu         sync.Mutex        // guards writes to conn and what follows
	early      bool              // there is no viewer yet, or no other one
	changed    bool              // the viewer chose other encodings later
	down       map[string][]byte // what releases the keys and buttons that the viewer holds down
	width      uint16
	height     uint16
	format     pixelFormat
	quality    int32
	requested  bool // the viewer asked for pixels, so its format is final
	able       bool // the server can send updates without requests
	continuous bool // and does
}

type pixelFormat struct {
	bytes int  // of a pixel
	tight int  // of a pixel in Tight
	jpeg  bool // the format can take JPEG
}

func parseFormat(b []byte) pixelFormat {
	f := pixelFormat{bytes: int(b[0]) / 8}
	f.tight, f.jpeg = f.bytes, f.bytes >= 2 && b[3] != 0
	if b[0] == 32 && b[1] == 24 && b[3] != 0 && string(b[4:10]) == "\x00\xff\x00\xff\x00\xff" {
		f.tight = 3
	}
	return f
}

func validFormat(b []byte) bool { return b[0] == 8 || b[0] == 16 || b[0] == 32 }

// Handshake sends all of the client's part at once, which takes one round trip instead of four. It fails
// for a server that wants a password or is older than protocol 3.8; conn is of no further use then.
func Handshake(conn net.Conn) (*Server, error) {
	const none, shared = "\x01", "\x01"
	start := time.Now()
	// The encodings only make the server say whether it knows them. The viewer's follow.
	if _, err := conn.Write(append([]byte(version+none+shared), encodingsMessage(encFence, encContinuous)...)); err != nil {
		return nil, err
	}
	s := &Server{conn: conn, quality: farQuality, down: map[string][]byte{}}
	s.r = bufio.NewReaderSize(flushingReader{s}, 1<<16)
	hello := make([]byte, len(version))
	if _, err := io.ReadFull(s.r, hello); err != nil {
		return nil, err
	}
	if time.Since(start) < near {
		s.quality = nearQuality
	}
	if v := string(hello); v[:8] != "RFB 003." || v < version {
		return nil, errors.New("no VNC server with protocol 3.8")
	}
	count, err := s.r.ReadByte()
	if err != nil {
		return nil, err
	}
	kinds := make([]byte, count)
	if _, err := io.ReadFull(s.r, kinds); err != nil {
		return nil, err
	}
	if !slices.Contains(kinds, none[0]) {
		return nil, errors.New("the VNC server requires a login")
	}
	b := make([]byte, 4+24)
	if _, err := io.ReadFull(s.r, b); err != nil {
		return nil, err
	}
	if binary.BigEndian.Uint32(b) != 0 {
		return nil, errors.New("the VNC server refused the connection")
	}
	s.init = b[4:]
	name := binary.BigEndian.Uint32(s.init[20:])
	if name > maxServerName || !validFormat(s.init[4:]) {
		return nil, errors.New("invalid VNC server")
	}
	s.init = append(s.init, make([]byte, name)...)
	if _, err := io.ReadFull(s.r, s.init[24:]); err != nil {
		return nil, err
	}
	s.width, s.height = binary.BigEndian.Uint16(s.init), binary.BigEndian.Uint16(s.init[2:])
	s.format = parseFormat(s.init[4:])
	s.first = s.fullRequest(0)
	return s, nil
}

// flushingReader sends the viewer what arrived for it before it waits for more.
type flushingReader struct{ s *Server }

func (f flushingReader) Read(b []byte) (int, error) {
	if f.s.w != nil {
		if err := f.s.w.Flush(); err != nil {
			return 0, err
		}
	}
	return f.s.conn.Read(b)
}

// Prefetch fetches the first picture for a viewer that will open the display with opening, such as
// VirtManager or the Opening of an earlier viewer. The connection stays open until Serve or Close.
func (s *Server) Prefetch(opening []byte) error {
	s.early, s.want = true, append(slices.Clone(opening), s.first...)
	s.waiting, s.fetched = true, make(chan struct{})
	r := bufio.NewReader(bytes.NewReader(s.want))
	for {
		if err := s.message(r); err == io.EOF {
			break
		} else if err != nil {
			s.conn.Close()
			return err
		}
	}
	s.run(nil)
	return nil
}

func (s *Server) Close() { s.conn.Close() }

// Fetched closes when the picture of Prefetch has arrived. It stays open if the server ends before.
func (s *Server) Fetched() <-chan struct{} { return s.fetched }

// Ended closes when the server ends a display that Prefetch prepared or Serve returned.
func (s *Server) Ended() <-chan struct{} { return s.ended }

// Opening is what the viewer sent before its first request, or nil if that was too long.
func (s *Server) Opening() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.opening) > maxOpening {
		return nil
	}
	return slices.Clone(s.opening)
}

// recording passes on what the server sends and keeps it, so that the next viewer can have it from the start.
type recording struct {
	mu     sync.Mutex
	viewer io.Writer // nil without one
	kept   []byte
	lost   bool // it was too much to keep
	once   bool // what comes is not for the next viewer, used by the goroutine of run
}

var errFull = errors.New("the VNC server sent too much without a viewer")

func (r *recording) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	limit := maxPicture
	if r.viewer != nil {
		limit = maxKept
		if _, err := r.viewer.Write(p); err != nil {
			r.viewer = nil // Serve notices its end
		}
	}
	if !r.once && !r.lost {
		if r.kept = append(r.kept, p...); len(r.kept) > limit {
			r.kept, r.lost = nil, true
		}
	}
	if r.viewer == nil && r.lost {
		return 0, errFull
	}
	return len(p), nil
}

func (r *recording) attach(viewer io.Writer) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.viewer = viewer
	_, err := viewer.Write(r.kept)
	return err
}

// detach forgets the viewer and tells whether the next one can have the record.
func (r *recording) detach() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.viewer = nil
	return !r.lost && len(r.kept) <= maxKept
}

// run passes on what the server sends until it ends.
func (s *Server) run(viewer io.Writer) {
	s.record = &recording{viewer: viewer}
	s.w = bufio.NewWriterSize(s.record, 1<<16)
	s.ended = make(chan struct{})
	go func() {
		for s.err == nil {
			s.err = s.fromServer()
		}
		s.conn.Close()
		close(s.ended)
	}()
}

// Serve relays between the server and viewer until one of them ends, and closes viewer. It returns the server if
// that can serve the next viewer, which then sees the display at once, else it closes the server. A viewer that
// opens the display in another way than the last one gets the server that again returns.
func (s *Server) Serve(viewer net.Conn, again func() (*Server, error)) (next *Server, err error) {
	defer func() {
		if next == nil {
			s.conn.Close()
		}
	}()
	defer viewer.Close()
	in := bufio.NewReader(viewer)
	if err := s.greet(in, viewer); err != nil {
		return s.unseen(viewer), err
	}
	if s.early {
		if fits, err := begins(in, s.want); err != nil {
			return s.unseen(viewer), err
		} else if fits {
			_, _ = in.Discard(len(s.want))
			if err := s.show(viewer); err != nil {
				return s.unseen(viewer), err
			}
		} else {
			s.conn.Close()
			other, err := again()
			if err != nil {
				return nil, err
			}
			s = other
		}
	}
	if s.ended == nil {
		s.run(viewer)
	}
	var left bool
	done := make(chan error, 1)
	go func() {
		var err error
		left, err = s.fromViewer(in)
		done <- err
	}()
	select {
	case <-s.ended:
		viewer.Close()
		return nil, errors.Join(s.err, <-done)
	case err := <-done:
		viewer.Close() // a write to it can block the record
		if left && s.park() {
			return s, nil
		}
		s.conn.Close()
		<-s.ended
		return nil, errors.Join(s.err, err)
	}
}

// unseen returns the server if it does not know of the viewer, which can come again.
func (s *Server) unseen(viewer net.Conn) *Server {
	viewer.Close()
	if s.early && s.record.detach() {
		return s
	}
	return nil
}

// park makes the server wait for the next viewer, without the keys and buttons that the last one held down, and
// tells whether it can.
func (s *Server) park() bool {
	kept := s.record.detach()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !kept || s.changed || !s.requested || len(s.opening) > maxOpening || len(s.down) > maxDown {
		return false
	}
	s.want = append(slices.Clone(s.opening), s.first...)
	var b []byte
	for _, up := range s.down {
		b = append(b, up...)
	}
	clear(s.down)
	if s.continuous {
		b = append(b, s.continuousUpdates(0)...)
	}
	s.early, s.continuous = true, false
	_, err := s.conn.Write(b)
	return err == nil
}

// begins tells whether the next bytes of r are want. It reads no byte beyond the first that is not, since a
// viewer may wait for an answer to it.
func begins(r *bufio.Reader, want []byte) (bool, error) {
	for n := range want {
		b, err := r.Peek(n + 1)
		if err != nil {
			return false, err
		}
		if b[n] != want[n] {
			return false, nil
		}
	}
	return true, nil
}

// show gives the viewer the record and asks the server for what has changed since.
func (s *Server) show(viewer io.Writer) error {
	if err := s.record.attach(viewer); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.early = false
	if _, err := s.conn.Write(s.fullRequest(1)); err != nil {
		return err
	}
	return s.enableContinuous()
}

// fullRequest asks for the whole display, or for its changes only.
func (s *Server) fullRequest(changes byte) []byte {
	return binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16([]byte{3, changes, 0, 0, 0, 0}, s.width), s.height)
}

func (s *Server) greet(r io.Reader, w io.Writer) error {
	if _, err := io.WriteString(w, version); err != nil {
		return err
	}
	hello := make([]byte, len(version))
	if _, err := io.ReadFull(r, hello); err != nil {
		return err
	}
	if string(hello) != version {
		return errors.New("the viewer does not support VNC protocol 3.8")
	}
	if _, err := w.Write([]byte{1, 1}); err != nil { // one security type: none
		return err
	}
	var b [1]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return err
	}
	if b[0] != 1 {
		return errors.New("the viewer chose an unknown security type")
	}
	if _, err := w.Write(make([]byte, 4)); err != nil {
		return err
	}
	if _, err := io.ReadFull(r, b[:]); err != nil { // shared, which the server already knows
		return err
	}
	_, err := w.Write(s.init)
	return err
}

func (s *Server) send(b []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.conn.Write(b)
	return err
}

// fromViewer passes on what the viewer sends until it ends, and tells whether that was between two messages.
func (s *Server) fromViewer(r *bufio.Reader) (left bool, err error) {
	for {
		if _, err := r.Peek(1); err != nil {
			return true, err
		}
		if err := s.message(r); err != nil {
			return false, err
		}
	}
}

// message handles one message of the viewer.
func (s *Server) message(r *bufio.Reader) error {
	kind, err := r.Peek(1)
	if err != nil {
		return err
	}
	switch kind[0] {
	case 0:
		return s.setFormat(r)
	case 2:
		return s.setEncodings(r)
	case 3:
		return s.request(r)
	case 4: // key
		return s.forward(r, 8, nil)
	case 5: // pointer
		return s.forward(r, 6, nil)
	case 6: // clipboard
		return s.forward(r, 8, func(b []byte) int64 { return clipboardLength(b[4:]) })
	case 251: // desktop size
		return s.forward(r, 8, func(b []byte) int64 { return 16 * int64(b[6]) })
	case 255: // extended key
		return s.forward(r, 12, nil)
	}
	return fmt.Errorf("unknown viewer message %d", kind[0])
}

// opened notes a message from before the first request. The caller holds s.mu.
func (s *Server) opened(b ...byte) {
	if !s.requested && len(s.opening) <= maxOpening {
		s.opening = append(s.opening, b...)
	}
}

// clipboardLength is negative for the extended clipboard.
func clipboardLength(b []byte) int64 {
	n := int64(int32(binary.BigEndian.Uint32(b)))
	return max(n, -n)
}

// forward sends a viewer message of n bytes and as many as rest reads from them.
func (s *Server) forward(r io.Reader, n int, rest func([]byte) int64) error {
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.conn.Write(b); err != nil {
		return err
	}
	if rest == nil {
		s.hold(b)
		return nil
	}
	_, err := io.CopyN(s.conn, r, rest(b))
	return err
}

// hold notes a key or button that the viewer pressed or released. The caller holds s.mu.
func (s *Server) hold(b []byte) {
	id, up := string(b[:1]), slices.Clone(b)
	switch b[0] {
	case 4:
		id += string(b[4:]) // the symbol
		up[1] = 0
	case 5:
		up[1] = 0
	case 255:
		id += string(b[8:]) // the key
		up[2], up[3] = 0, 0
	}
	if bytes.Equal(up, b) {
		delete(s.down, id)
	} else if len(s.down) <= maxDown { // more than that, and park gives up
		s.down[id] = up
	}
}

func (s *Server) setFormat(r io.Reader) error {
	b := make([]byte, 20)
	if _, err := io.ReadFull(r, b); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.requested || !validFormat(b[4:]) { // updates on their way would still have the old format
		return errors.New("the viewer changed its pixel format")
	}
	s.format = parseFormat(b[4:])
	s.opened(b...)
	_, err := s.conn.Write(b)
	return err
}

func encodingsMessage(encodings ...int32) []byte {
	b := binary.BigEndian.AppendUint16([]byte{2, 0}, uint16(len(encodings)))
	for _, e := range encodings {
		b = binary.BigEndian.AppendUint32(b, uint32(e))
	}
	return b
}

func (s *Server) setEncodings(r io.Reader) error {
	head := make([]byte, 4)
	if _, err := io.ReadFull(r, head); err != nil {
		return err
	}
	list := make([]byte, 4*int(binary.BigEndian.Uint16(head[2:])))
	if _, err := io.ReadFull(r, list); err != nil {
		return err
	}
	var encodings []int32
	for b := list; len(b) > 0; b = b[4:] {
		if e := int32(binary.BigEndian.Uint32(b)); slices.Contains(relayed, e) {
			encodings = append(encodings, e)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opened(append(head, list...)...)
	s.changed = s.changed || s.requested
	if s.format.jpeg {
		encodings = append(encodings, encQuality+s.quality)
	}
	encodings = append(encodings, encCompression+compression, encFence, encContinuous)
	_, err := s.conn.Write(encodingsMessage(encodings...))
	return err
}

// request drops the viewer's requests for changes while the server sends them on its own.
func (s *Server) request(r io.Reader) error {
	b := make([]byte, 10)
	if _, err := io.ReadFull(r, b); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requested = true
	if incremental := b[1] != 0; incremental && s.continuous {
		return nil
	}
	if _, err := s.conn.Write(b); err != nil || s.continuous {
		return err
	}
	return s.enableContinuous()
}

// copyN passes n bytes to the viewer.
func (s *Server) copyN(n int64) error {
	for n > 0 { // io.CopyN would let flushingReader flush s.w in the middle of a write to it
		if _, err := s.r.Peek(1); err != nil {
			return err
		}
		b, _ := s.r.Peek(int(min(n, int64(s.r.Buffered()))))
		if _, err := s.w.Write(b); err != nil {
			return err
		}
		_, _ = s.r.Discard(len(b))
		n -= int64(len(b))
	}
	return nil
}

// take passes n bytes to the viewer and returns them. n is at most the size of s.r.
func (s *Server) take(n int) ([]byte, error) {
	b := make([]byte, n)
	if _, err := io.ReadFull(s.r, b); err != nil {
		return nil, err
	}
	_, err := s.w.Write(b)
	return b, err
}

func (s *Server) fromServer() error {
	kind, err := s.r.Peek(1)
	if err != nil {
		return err
	}
	switch kind[0] {
	case 0:
		return s.update()
	case 1: // color map
		b, err := s.take(6)
		if err != nil {
			return err
		}
		return s.copyN(6 * int64(binary.BigEndian.Uint16(b[4:])))
	case 2: // bell
		return s.once(1)
	case 3:
		return s.clipboard()
	case 150: // the server can send updates without requests
		_, _ = s.r.Discard(1)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.able = true
		return s.enableContinuous()
	case 248:
		return s.fence()
	}
	return fmt.Errorf("unknown VNC message %d", kind[0])
}

// clipboard passes the contents of the clipboard on, but not to the next viewer, for which they are outdated.
func (s *Server) clipboard() error {
	b, err := s.r.Peek(8)
	if err != nil {
		return err
	}
	n, extended := clipboardLength(b[4:]), b[4]&0x80 != 0
	if extended && n >= 4 {
		if b, err = s.r.Peek(12); err != nil {
			return err
		}
		if binary.BigEndian.Uint32(b[8:])&clipboardCaps != 0 {
			return s.copyN(8 + n)
		}
	}
	return s.once(8 + n)
}

// once passes n bytes to this viewer only.
func (s *Server) once(n int64) error {
	if err := s.w.Flush(); err != nil {
		return err
	}
	s.record.once = true
	defer func() { s.record.once = false }()
	if err := s.copyN(n); err != nil {
		return err
	}
	return s.w.Flush()
}

// enableContinuous asks for updates of the whole display, if the server can and the viewer is ready. The
// caller holds s.mu.
func (s *Server) enableContinuous() error {
	if !s.able || !s.requested || s.early {
		return nil
	}
	s.continuous = true
	_, err := s.conn.Write(s.continuousUpdates(1))
	return err
}

func (s *Server) continuousUpdates(enable byte) []byte {
	return binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16([]byte{150, enable, 0, 0, 0, 0}, s.width), s.height)
}

// fence answers the server once the viewer has everything before it.
func (s *Server) fence() error {
	b := make([]byte, 9)
	if _, err := io.ReadFull(s.r, b); err != nil {
		return err
	}
	if b[8] > maxFence {
		return errors.New("invalid VNC fence")
	}
	b = append(b, make([]byte, b[8])...)
	if _, err := io.ReadFull(s.r, b[9:]); err != nil {
		return err
	}
	flags := binary.BigEndian.Uint32(b[4:])
	if flags&fenceRequest == 0 {
		return nil
	}
	if err := s.w.Flush(); err != nil {
		return err
	}
	binary.BigEndian.PutUint32(b[4:], flags&fenceSupported)
	return s.send(b)
}

func (s *Server) update() error {
	head, err := s.take(4)
	if err != nil {
		return err
	}
	for range binary.BigEndian.Uint16(head[2:]) {
		last, err := s.rect()
		if err != nil {
			return err
		}
		if last {
			break
		}
	}
	if !s.waiting {
		return nil
	}
	if s.pixels {
		s.waiting = false
		close(s.fetched)
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.early { // the viewer asks itself
		return nil
	}
	// TigerVNC first sends the pointer and layout alone, and takes the request as answered.
	_, err = s.conn.Write(s.fullRequest(1))
	return err
}

var errRect = errors.New("invalid VNC rectangle")

// rect passes one rectangle on and reports whether it ends the update.
func (s *Server) rect() (last bool, err error) {
	head, err := s.take(12)
	if err != nil {
		return false, err
	}
	x, y := binary.BigEndian.Uint16(head), binary.BigEndian.Uint16(head[2:])
	width, height := binary.BigEndian.Uint16(head[4:]), binary.BigEndian.Uint16(head[6:])
	w, h := int64(width), int64(height)
	s.mu.Lock()
	format := s.format
	s.mu.Unlock()
	mask := (w + 7) / 8 * h
	encoding := int32(binary.BigEndian.Uint32(head[8:]))
	s.pixels = s.pixels || encoding >= 0
	switch encoding {
	case encRaw:
		return false, s.copyN(w * h * int64(format.bytes))
	case encCopyRect:
		return false, s.copyN(4)
	case encTight:
		return false, s.tight(w, h, format)
	case encZRLE, encDesktopName:
		b, err := s.take(4)
		if err != nil {
			return false, err
		}
		return false, s.copyN(int64(binary.BigEndian.Uint32(b)))
	case encLastRect:
		return true, nil
	case encPointerChange, encExtendedKey:
		return false, nil
	case encLEDState:
		return false, s.copyN(1)
	case encCursor:
		return false, s.copyN(w*h*int64(format.bytes) + mask)
	case encAlphaCursor:
		b, err := s.take(4)
		if err != nil {
			return false, err
		}
		if binary.BigEndian.Uint32(b) != encRaw {
			return false, errRect
		}
		return false, s.copyN(w * h * 4)
	case encDesktopSize:
		return false, s.resize(width, height)
	case encExtendedSize:
		b, err := s.take(4)
		if err != nil {
			return false, err
		}
		if err := s.copyN(16 * int64(b[0])); err != nil {
			return false, err
		}
		if byViewer, refused := x == 1, y != 0; byViewer && refused {
			return false, nil
		}
		return false, s.resize(width, height)
	}
	return false, errRect
}

func (s *Server) resize(w, h uint16) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.width == w && s.height == h {
		return nil
	}
	s.width, s.height = w, h
	return s.enableContinuous()
}

// tight passes the data of a Tight rectangle on.
func (s *Server) tight(w, h int64, format pixelFormat) error {
	b, err := s.take(1)
	if err != nil {
		return err
	}
	switch kind := b[0] >> 4; {
	case kind == 8: // one color
		return s.copyN(int64(format.tight))
	case kind == 9: // JPEG
		return s.compact()
	case kind > 9:
		return errRect
	}
	size := w * h * int64(format.tight)
	if hasFilter := b[0]&0x40 != 0; hasFilter {
		filter, err := s.take(1)
		if err != nil {
			return err
		}
		switch filter[0] {
		case 0, 2: // copy, gradient
		case 1:
			n, err := s.take(1)
			if err != nil {
				return err
			}
			colors := int64(n[0]) + 1
			if err := s.copyN(colors * int64(format.tight)); err != nil {
				return err
			}
			size = w * h
			if colors == 2 {
				size = (w + 7) / 8 * h
			}
		default:
			return errRect
		}
	}
	if size < 12 { // too small to compress
		return s.copyN(size)
	}
	return s.compact()
}

// compact passes data on that follows its length in one to three bytes of seven bits.
func (s *Server) compact() error {
	var n int64
	for shift := 0; shift <= 14; shift += 7 {
		b, err := s.take(1)
		if err != nil {
			return err
		}
		if shift == 14 {
			n |= int64(b[0]) << shift
			break
		}
		n |= int64(b[0]&0x7f) << shift
		if b[0]&0x80 == 0 {
			break
		}
	}
	return s.copyN(n)
}
