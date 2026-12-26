// Package vnc speeds up a VNC display (RFC 6143) over a slow connection with long round trips. It sits
// between a viewer on this computer and a server without a password, and asks the server for more than the
// viewer does: JPEG for photographic areas, which TigerVNC sharpens once they rest, updates that do not wait for the
// viewer's requests, and fences, by which the server measures the connection and does not queue outdated frames. It
// decodes the display itself and gives the viewer plain pixels, which gtk-vnc
// shows many times faster. So it can have the picture before there is a viewer, and keep it for the next one.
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
	"sync/atomic"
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

// optional are the encodings that the server uses only if the viewer knows them, the preferred ones first. gtk-vnc
// 1.6, the viewer of virt-manager, knows all.
var optional = []int32{encExtendedKey, encLEDState, encExtendedSize, encDesktopSize, encDesktopName, encClipboard,
	encAlphaCursor, encCursor, encPointerChange}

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
	maxName        = 1 << 16
	maxText        = 16 << 20 // of a clipboard
	maxDown        = 256
	clipboardCaps  = 1 << 24 // the extended clipboard message that a viewer needs to use it
)

// TCP that has sent nothing for about a round trip begins again with a few packets for each, and a change of the whole
// desktop of a Grok VM took 1.5 s instead of 0.6 s. While a distant display is in use, fences keep the server sending.
const (
	sendEvery = 100 * time.Millisecond
	warmFor   = 5 * time.Second // after the last input or update
	maxRest   = 5 * time.Minute // without input
)

// Limits of displays without a viewer.
const (
	maxUnseen = 1 << 27 // bytes and pixels of a server between two requests
	// The picture stays up to date with a request minPause after each update. While the display keeps changing, that
	// doubles up to maxShare times as long as the last update took to arrive, or perMiB of all displays if that is more,
	// to leave the connection and the processor to others.
	minPause = time.Second
	maxShare = 10
	perMiB   = 10 * time.Millisecond
)

var errFull = errors.New("too much for VNC displays without a viewer")

// screens is the memory of all displays. Prefetch works up to maxFetched. The rest up to maxScreens is for those that
// had a viewer, which are the likeliest to get another one.
var (
	screens                atomic.Int64
	maxFetched, maxScreens = limits(memory())
)

// limits returns maxFetched, enough for 43 displays of 1920x1200 pixels, or more on a computer with much memory, and
// maxScreens.
func limits(memory uint64) (fetched, all int64) {
	fetched = int64(min(max(memory/64, 384<<20), 2<<30))
	return fetched, fetched / 3 * 4
}

// Server is a VNC server after the handshake.
type Server struct {
	conn    net.Conn
	r       *bufio.Reader
	name    []byte
	quality int32
	screen  *screen
	fetched chan struct{} // closes with the first picture
	ended   chan struct{} // nil before start
	warm    chan struct{} // wakes keepSending on input, updates, or fence capability
	err     error         // once ended closes
	unseen  atomic.Int64  // bytes and pixels since the last request without a viewer

	mu         sync.Mutex // guards writes to conn and what follows
	viewed     bool
	asking     bool              // a request will follow after a pause
	askTimer   *time.Timer       // pending unviewed refresh timer
	closed     bool              // conn closed or server loop ended
	pause      time.Duration     // before the last one
	asked      time.Time         // that one
	down       map[string][]byte // what releases the keys and buttons that the viewer holds down
	width      uint16
	height     uint16
	encodings  []int32   // of optional
	able       bool      // the server can send updates without requests
	continuous bool      // and does
	fences     bool      // it knows them
	used       time.Time // last input
	active     time.Time // last input, update, or fence capability
}

// Handshake sends all of the client's part at once, which takes one round trip instead of four. It fails
// for a server that wants a password or is older than protocol 3.8; conn is of no further use then.
func Handshake(conn net.Conn) (*Server, error) {
	const none, shared = "\x01", "\x01"
	start := time.Now()
	// These encodings only make the server say whether it knows them. The others follow.
	if _, err := conn.Write(append([]byte(version+none+shared), encodingsMessage(encFence, encContinuous)...)); err != nil {
		return nil, err
	}
	s := &Server{conn: conn, quality: farQuality, down: map[string][]byte{}, encodings: optional, fetched: make(chan struct{}), warm: make(chan struct{}, 1)}
	s.r = bufio.NewReaderSize(s, 1<<16)
	hello := make([]byte, len(version))
	if _, err := io.ReadFull(s.r, hello); err != nil {
		return nil, err
	}
	if v := string(hello); v[:8] != "RFB 003." || v < version {
		return nil, errors.New("no VNC server with protocol 3.8")
	}
	count, err := s.r.ReadByte()
	if err != nil {
		return nil, err
	}
	if time.Since(start) < near { // the hello does not tell, since it does not wait for the client's
		s.quality = nearQuality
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
	init := b[4:]
	name := binary.BigEndian.Uint32(init[20:])
	if name > maxName {
		return nil, errors.New("invalid VNC server")
	}
	s.name = make([]byte, name)
	if _, err := io.ReadFull(s.r, s.name); err != nil {
		return nil, err
	}
	s.width, s.height = binary.BigEndian.Uint16(init), binary.BigEndian.Uint16(init[2:])
	return s, nil
}

// Read counts what the server sends.
func (s *Server) Read(b []byte) (int, error) {
	n, err := s.conn.Read(b)
	if s.unseen.Add(int64(n)) > maxUnseen {
		s.mu.Lock()
		viewed := s.viewed
		s.mu.Unlock()
		if !viewed {
			return 0, errFull
		}
		s.unseen.Store(0)
	}
	return n, err
}

// Room tells whether there is memory for another Prefetch.
func Room() bool { return screens.Load() < maxFetched }

// Prefetch fetches the picture before there is a viewer, and keeps it up to date until Close or the end of the
// server.
func (s *Server) Prefetch() error {
	err := errFull
	if screens.Load()+4*int64(s.width)*int64(s.height) <= maxFetched {
		err = s.start()
	}
	if err != nil {
		s.conn.Close()
	}
	return err
}

// stopAskTimer cancels any pending unviewed refresh request. The caller holds s.mu.
func (s *Server) stopAskTimer() {
	if s.askTimer != nil {
		s.askTimer.Stop()
		s.askTimer = nil
		s.asking = false
	}
}

func (s *Server) pokeWarm() {
	if s.warm == nil {
		return
	}
	select {
	case s.warm <- struct{}{}:
	default:
	}
}

func (s *Server) Close() {
	s.mu.Lock()
	s.closed = true
	s.stopAskTimer()
	s.mu.Unlock()
	s.conn.Close()
}

// Fetched closes when the first picture has arrived. It stays open if the server ends before.
func (s *Server) Fetched() <-chan struct{} { return s.fetched }

// Ended closes when the server ends a display that Prefetch prepared or Serve returned.
func (s *Server) Ended() <-chan struct{} { return s.ended }

// start asks for the display and paints what the server sends until it ends.
func (s *Server) start() error {
	var err error
	if s.screen, err = newScreen(int(s.width), int(s.height)); err != nil {
		return err
	}
	s.mu.Lock()
	_, err = s.conn.Write(slices.Concat([]byte{0, 0, 0, 0}, plainFormat[:], s.encodingsMessage(), s.fullRequest(0)))
	s.mu.Unlock()
	if err != nil {
		return err
	}
	held := s.screen.size()
	screens.Add(held)
	s.ended = make(chan struct{})
	go func() {
		for s.err == nil {
			s.err = s.fromServer()
			if size := s.screen.size(); size != held {
				screens.Add(size - held)
				held = size
			}
		}
		s.mu.Lock()
		s.closed = true
		s.stopAskTimer()
		s.mu.Unlock()
		s.conn.Close()
		s.screen.end()
		screens.Add(-held)
		close(s.ended)
	}()
	return nil
}

// Serve shows the display to a viewer until one of them ends, and closes viewer. It returns the server if that can
// serve the next viewer, which then sees the display at once, else it closes the server.
func (s *Server) Serve(viewer net.Conn) (next *Server, err error) {
	defer viewer.Close()
	if s.ended == nil {
		if err := s.start(); err != nil {
			s.conn.Close()
			return nil, err
		}
	}
	err = s.serve(viewer)
	if s.park() {
		return s, err
	}
	s.conn.Close()
	<-s.ended
	return nil, errors.Join(s.err, err)
}

func (s *Server) serve(conn net.Conn) error {
	in := bufio.NewReader(conn)
	v, err := s.greet(in, conn)
	if err != nil {
		return err
	}
	if !s.screen.attach(v) {
		return net.ErrClosed
	}
	shown := make(chan struct{})
	go func() {
		s.screen.show(v)
		close(shown)
	}()
	defer func() {
		conn.Close()
		s.screen.detach(v)
		<-shown
	}()
	if s.quality == farQuality {
		stop := make(chan struct{})
		defer close(stop)
		go s.keepSending(stop)
	}
	s.mu.Lock()
	now := time.Now()
	s.viewed, s.used, s.active = true, now, now
	s.stopAskTimer()
	_, err = s.conn.Write(s.fullRequest(1))
	if err == nil {
		err = s.enableContinuous()
	}
	s.mu.Unlock()
	s.pokeWarm()
	for err == nil {
		err = s.message(v, in)
	}
	return err
}

// keepSending sends fences while the distant display is active, pausing the ticker when idle.
func (s *Server) keepSending(stop <-chan struct{}) {
	req := append(binary.BigEndian.AppendUint32([]byte{248, 0, 0, 0}, fenceRequest), 0)
	var tick *time.Ticker
	var tickC <-chan time.Time
	stopTick := func() {
		if tick != nil {
			tick.Stop()
			tick, tickC = nil, nil
		}
	}
	defer stopTick()
	for {
		s.mu.Lock()
		want := s.fences && time.Since(s.used) < maxRest && time.Since(s.active) < warmFor
		s.mu.Unlock()
		if !want {
			stopTick()
			select {
			case <-s.warm:
			case <-stop:
				return
			}
			continue
		}
		if tick == nil {
			tick = time.NewTicker(sendEvery)
			tickC = tick.C
		}
		select {
		case <-tickC:
			s.mu.Lock()
			send := s.fences && time.Since(s.used) < maxRest && time.Since(s.active) < warmFor
			if send {
				_, _ = s.conn.Write(req) // fails only if fromServer does
			}
			s.mu.Unlock()
			if !send {
				stopTick()
			}
		case <-s.warm:
		case <-stop:
			return
		}
	}
}

// park makes the server wait for the next viewer, without the keys and buttons that the last one held down, and
// tells whether it can.
func (s *Server) park() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.viewed { // the server does not know of the viewer
		select {
		case <-s.ended:
			return false
		default:
			return true
		}
	}
	s.viewed = false
	s.unseen.Store(0)
	if len(s.down) > maxDown || screens.Load() > maxScreens {
		return false
	}
	var b []byte
	for _, up := range s.down {
		b = append(b, up...)
	}
	clear(s.down)
	if s.continuous {
		b = append(b, s.continuousUpdates(0)...)
		s.continuous = false
	}
	_, err := s.conn.Write(append(b, s.fullRequest(1)...))
	return err == nil
}

// fullRequest asks for the whole display, or for its changes only. The caller holds s.mu.
func (s *Server) fullRequest(changes byte) []byte {
	return binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16([]byte{3, changes, 0, 0, 0, 0}, s.width), s.height)
}

func (s *Server) greet(r io.Reader, conn net.Conn) (*viewer, error) {
	if _, err := io.WriteString(conn, version); err != nil {
		return nil, err
	}
	hello := make([]byte, len(version))
	if _, err := io.ReadFull(r, hello); err != nil {
		return nil, err
	}
	if string(hello) != version {
		return nil, errors.New("the viewer does not support VNC protocol 3.8")
	}
	if _, err := conn.Write([]byte{1, 1}); err != nil { // one security type: none
		return nil, err
	}
	var b [1]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return nil, err
	}
	if b[0] != 1 {
		return nil, errors.New("the viewer chose an unknown security type")
	}
	if _, err := conn.Write(make([]byte, 4)); err != nil {
		return nil, err
	}
	if _, err := io.ReadFull(r, b[:]); err != nil { // shared, which the server already knows
		return nil, err
	}
	s.mu.Lock()
	w, h := s.width, s.height
	s.mu.Unlock()
	init := binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16(nil, w), h)
	init = binary.BigEndian.AppendUint32(append(init, plainFormat[:]...), uint32(len(s.name)))
	_, err := conn.Write(append(init, s.name...))
	return newViewer(conn, int(w), int(h)), err
}

// message handles one message of the viewer.
func (s *Server) message(v *viewer, r *bufio.Reader) error {
	kind, err := r.Peek(1)
	if err != nil {
		return err
	}
	switch kind[0] {
	case 0: // pixel format
		b := make([]byte, 20)
		if _, err := io.ReadFull(r, b); err != nil {
			return err
		}
		return s.screen.setFormat(v, [16]byte(b[4:]))
	case 2:
		return s.setEncodings(v, r)
	case 3: // request
		b := make([]byte, 10)
		if _, err := io.ReadFull(r, b); err != nil {
			return err
		}
		s.screen.ask(v, b[1] == 0)
		return nil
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

// clipboardLength is negative for the extended clipboard.
func clipboardLength(b []byte) int64 {
	n := int64(int32(binary.BigEndian.Uint32(b)))
	return max(n, -n)
}

// forward sends a viewer message of n bytes and as many as rest reads from them, once it is complete.
func (s *Server) forward(r io.Reader, n int, rest func([]byte) int64) error {
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return err
	}
	if rest != nil {
		n := rest(b)
		if n > maxText {
			_, err := io.CopyN(io.Discard, r, n)
			return err
		}
		more, err := take(r, n)
		if err != nil {
			return err
		}
		return s.send(append(b, more...))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.used, s.active = now, now
	s.pokeWarm()
	s.hold(b)
	_, err := s.conn.Write(b)
	return err
}

func (s *Server) send(b []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.conn.Write(b)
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

func encodingsMessage(encodings ...int32) []byte {
	b := binary.BigEndian.AppendUint16([]byte{2, 0}, uint16(len(encodings)))
	for _, e := range encodings {
		b = binary.BigEndian.AppendUint32(b, uint32(e))
	}
	return b
}

// encodingsMessage is for the server. The caller holds s.mu.
func (s *Server) encodingsMessage() []byte {
	return encodingsMessage(slices.Concat([]int32{encTight, encZRLE, encCopyRect, encRaw, encLastRect}, s.encodings,
		[]int32{encQuality + s.quality, encCompression + compression, encFence, encContinuous})...)
}

// setEncodings notes what the viewer knows, and tells the server if that is news.
func (s *Server) setEncodings(v *viewer, r io.Reader) error {
	head, err := take(r, 4)
	if err != nil {
		return err
	}
	list, err := take(r, 4*int64(binary.BigEndian.Uint16(head[2:])))
	if err != nil {
		return err
	}
	known := map[int32]bool{}
	for ; len(list) > 0; list = list[4:] {
		known[int32(binary.BigEndian.Uint32(list))] = true
	}
	s.screen.setEncodings(v, known)
	s.mu.Lock()
	defer s.mu.Unlock()
	encodings := slices.DeleteFunc(slices.Clone(optional), func(e int32) bool { return !known[e] })
	if slices.Equal(encodings, s.encodings) {
		return nil
	}
	s.encodings = encodings
	_, err = s.conn.Write(s.encodingsMessage())
	return err
}

func (s *Server) fromServer() error {
	kind, err := s.r.ReadByte()
	if err != nil {
		return err
	}
	switch kind {
	case 0:
		return s.update()
	case 1: // color map, of no use to this pixel format
		b, err := take(s.r, 5)
		if err != nil {
			return err
		}
		_, err = io.CopyN(io.Discard, s.r, 6*int64(binary.BigEndian.Uint16(b[3:])))
		return err
	case 2: // bell
		s.screen.tell([]byte{kind}, false)
		return nil
	case 3:
		return s.clipboard()
	case 150: // the server can send updates without requests
		s.mu.Lock()
		defer s.mu.Unlock()
		s.able = true
		return s.enableContinuous()
	case 248:
		return s.fence()
	}
	return fmt.Errorf("unknown VNC message %d", kind)
}

// clipboard passes the contents of the clipboard on, but not to the next viewer, for which they are outdated.
func (s *Server) clipboard() error {
	head, err := take(s.r, 7)
	if err != nil {
		return err
	}
	n := clipboardLength(head[3:])
	if n > maxText {
		_, err := io.CopyN(io.Discard, s.r, n)
		return err
	}
	b, err := take(s.r, n)
	if err != nil {
		return err
	}
	extended := head[3]&0x80 != 0
	message := slices.Concat([]byte{3}, head, b)
	if extended && n >= 4 && binary.BigEndian.Uint32(b)&clipboardCaps != 0 {
		s.screen.setClipboard(message)
	} else {
		s.screen.tell(message, extended)
	}
	return nil
}

// enableContinuous asks for updates of the whole display, if the server can and there is a viewer. The caller holds
// s.mu.
func (s *Server) enableContinuous() error {
	if !s.able || !s.viewed {
		return nil
	}
	s.continuous = true
	_, err := s.conn.Write(s.continuousUpdates(1))
	return err
}

func (s *Server) continuousUpdates(enable byte) []byte {
	return binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16([]byte{150, enable, 0, 0, 0, 0}, s.width), s.height)
}

// fence tells the server that everything before it is painted.
func (s *Server) fence() error {
	b, err := take(s.r, 8)
	if err != nil {
		return err
	}
	if b[7] > maxFence {
		return errors.New("invalid VNC fence")
	}
	data, err := take(s.r, int64(b[7]))
	if err != nil {
		return err
	}
	flags := binary.BigEndian.Uint32(b[3:])
	if flags&fenceRequest == 0 {
		return nil
	}
	binary.BigEndian.PutUint32(b[3:], flags&fenceSupported)
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.fences {
		s.fences = true
		s.active = time.Now()
		s.pokeWarm()
	}
	_, err = s.conn.Write(slices.Concat([]byte{248}, b, data))
	return err
}

func (s *Server) update() error {
	start := time.Now()
	head, err := take(s.r, 3)
	if err != nil {
		return err
	}
	for range binary.BigEndian.Uint16(head[1:]) {
		last, err := s.rect()
		if err != nil {
			return err
		}
		if last {
			break
		}
	}
	painted := s.screen.painted
	if painted {
		select {
		case <-s.fetched:
		default:
			close(s.fetched)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.viewed && s.fences && time.Since(s.used) < maxRest {
		s.active = time.Now()
		s.pokeWarm()
	}
	switch {
	case s.continuous:
	case s.viewed || !painted: // TigerVNC first sends the pointer and layout alone, and takes the request as answered
		_, err = s.conn.Write(s.fullRequest(1))
	case !s.asking:
		if waited := start.Sub(s.asked); waited > 2*minPause { // the display was at rest
			s.pause = 0
		}
		most := max(maxShare*time.Since(start), time.Duration(screens.Load()>>20)*perMiB)
		s.pause = max(minPause, min(2*s.pause, most))
		s.asking = true
		var t *time.Timer
		t = time.AfterFunc(s.pause, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.askTimer != t || s.viewed || s.continuous || s.closed {
				return
			}
			s.askTimer = nil
			s.asking, s.asked = false, time.Now()
			s.unseen.Store(0)
			_, _ = s.conn.Write(s.fullRequest(1)) // fails only if fromServer does
		})
		s.askTimer = t
	}
	return err
}

// rect paints one rectangle and tells whether it ends the update.
func (s *Server) rect() (last bool, err error) {
	last, area, err := s.screen.rect(s.r)
	if err != nil {
		return false, err
	}
	unseen := s.unseen.Add(int64(area.Dx()) * int64(area.Dy()))
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.viewed && unseen > maxUnseen {
		return false, errFull
	}
	if w, h := uint16(s.screen.width), uint16(s.screen.height); w != s.width || h != s.height {
		s.width, s.height = w, h
		err = s.enableContinuous()
	}
	return last, err
}
