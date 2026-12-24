// Package vnc speeds up a VNC display (RFC 6143) over a slow connection with long round trips. It sits
// between a viewer on this computer and a server without a password, and asks the server for more than the
// viewer does: JPEG for photographic areas, which TigerVNC sharpens without loss once they rest, updates
// that do not wait for the viewer's requests, and fences, by which the server measures the connection and
// does not queue outdated frames.
package vnc

import (
	"bufio"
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
)

// Server is a VNC server after the handshake.
type Server struct {
	conn net.Conn
	r    *bufio.Reader
	w    *bufio.Writer // to the viewer
	init []byte        // the ServerInit message

	mu         sync.Mutex // guards writes to conn and what follows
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
	s := &Server{conn: conn, quality: farQuality}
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

// Serve relays between the server and viewer until one of them ends, and closes both.
func (s *Server) Serve(viewer net.Conn) error {
	defer s.conn.Close()
	defer viewer.Close()
	in := bufio.NewReader(viewer)
	if err := s.greet(in, viewer); err != nil {
		return err
	}
	s.w = bufio.NewWriterSize(viewer, 1<<16)
	done := make(chan error, 1)
	go func() {
		err := s.fromViewer(in)
		s.conn.Close()
		viewer.Close()
		done <- err
	}()
	var err error
	for err == nil {
		err = s.fromServer()
	}
	s.conn.Close()
	viewer.Close()
	return errors.Join(err, <-done)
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

func (s *Server) fromViewer(r *bufio.Reader) error {
	for {
		kind, err := r.Peek(1)
		if err != nil {
			return err
		}
		switch kind[0] {
		case 0:
			err = s.setFormat(r)
		case 2:
			err = s.setEncodings(r)
		case 3:
			err = s.request(r)
		case 4: // key
			err = s.forward(r, 8, nil)
		case 5: // pointer
			err = s.forward(r, 6, nil)
		case 6: // clipboard
			err = s.forward(r, 8, func(b []byte) int64 { return clipboardLength(b[4:]) })
		case 251: // desktop size
			err = s.forward(r, 8, func(b []byte) int64 { return 16 * int64(b[6]) })
		case 255: // extended key
			err = s.forward(r, 12, nil)
		default:
			err = fmt.Errorf("unknown viewer message %d", kind[0])
		}
		if err != nil {
			return err
		}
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
	if rest == nil {
		return s.send(b)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.conn.Write(b); err != nil {
		return err
	}
	_, err := io.CopyN(s.conn, r, rest(b))
	return err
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
	for ; len(list) > 0; list = list[4:] {
		if e := int32(binary.BigEndian.Uint32(list)); slices.Contains(relayed, e) {
			encodings = append(encodings, e)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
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
		return s.copyN(1)
	case 3: // clipboard
		b, err := s.take(8)
		if err != nil {
			return err
		}
		return s.copyN(clipboardLength(b[4:]))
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

// enableContinuous asks for updates of the whole display, if the server can and the viewer is ready. The
// caller holds s.mu.
func (s *Server) enableContinuous() error {
	if !s.able || !s.requested {
		return nil
	}
	s.continuous = true
	b := []byte{150, 1, 0, 0, 0, 0}
	_, err := s.conn.Write(binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16(b, s.width), s.height))
	return err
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
		if err != nil || last {
			return err
		}
	}
	return nil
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
	switch encoding := int32(binary.BigEndian.Uint32(head[8:])); encoding {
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
