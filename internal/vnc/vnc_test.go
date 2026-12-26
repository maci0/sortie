package vnc

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"image"
	"io"
	"net"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func be(values ...any) []byte {
	var b bytes.Buffer
	for _, v := range values {
		if s, ok := v.(string); ok {
			v = []byte(s)
		}
		if err := binary.Write(&b, binary.BigEndian, v); err != nil {
			panic(err)
		}
	}
	return b.Bytes()
}

var format32 = []byte{32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0, 0, 0, 0}

func serverInit(w, h uint16) []byte { return be(w, h, format32, uint32(4), "desk") }

func hello(w, h uint16) []byte { return be(version, uint8(1), uint8(1), uint32(0), serverInit(w, h)) }

func rect(x, y, w, h uint16, encoding int32, data ...any) []byte {
	return append(be(x, y, w, h, encoding), be(data...)...)
}

func pair(t *testing.T) (a, b net.Conn) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if a, err = net.Dial("tcp", l.Addr().String()); err != nil {
		t.Fatal(err)
	}
	if b, err = l.Accept(); err != nil {
		t.Fatal(err)
	}
	for _, c := range []net.Conn{a, b} {
		t.Cleanup(func() { c.Close() })
		if err := c.SetDeadline(time.Now().Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	return a, b
}

func write(t *testing.T, c net.Conn, b []byte) {
	t.Helper()
	if _, err := c.Write(b); err != nil {
		t.Fatal(err)
	}
}

func expect(t *testing.T, r io.Reader, what string, want []byte) {
	t.Helper()
	got := make([]byte, len(want))
	if n, err := io.ReadFull(r, got); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("%s: got %q, %v, want %q", what, got[:n], err, want)
	}
}

func request(changes uint8, w, h uint16) []byte { return be(uint8(3), changes, uint32(0), w, h) }

func continuous(enable uint8, w, h uint16) []byte { return be(uint8(150), enable, uint32(0), w, h) }

func update(rects ...[]byte) []byte {
	return be(uint8(0), uint8(0), uint16(len(rects)), bytes.Join(rects, nil))
}

func key(down uint8, symbol uint32) []byte { return be(uint8(4), down, uint16(0), symbol) }

// allEncodings are those of virt-manager, some of which sortie does not know.
var allEncodings = append([]int32{encTight, -309, -316, encLastRect, -240, encZRLE, 5, encCopyRect, encRaw}, optional...)

// dial returns a server with a display of 100 by 50 pixels, and the other end of its connection.
func dial(t *testing.T) (*Server, net.Conn) {
	t.Helper()
	server, near := pair(t)
	write(t, server, hello(100, 50))
	s, err := Handshake(near)
	if err != nil {
		t.Fatal(err)
	}
	s.quality = nearQuality // whatever the test machine's speed
	expect(t, server, "handshake", be(version, uint8(1), uint8(1), encodingsMessage(encFence, encContinuous)))
	return s, server
}

func opening(encodings ...int32) []byte {
	all := append([]int32{encTight, encZRLE, encCopyRect, encRaw, encLastRect}, encodings...)
	all = append(all, encQuality+nearQuality, encCompression+compression, encFence, encContinuous)
	return be(uint32(0), format32, encodingsMessage(all...))
}

// client is a viewer.
type client struct {
	*testing.T
	net.Conn
	r      *bufio.Reader
	screen *screen
	news   []int32 // rectangles without pixels
	ended  chan *Server
}

// connect returns a viewer of s after the greeting.
func connect(t *testing.T, s *Server) *client {
	t.Helper()
	near, far := pair(t)
	c := &client{T: t, Conn: near, r: bufio.NewReader(near), ended: make(chan *Server, 1)}
	go func() {
		next, _ := s.Serve(far)
		c.ended <- next
	}()
	write(t, near, be(version, uint8(1), uint8(1)))
	init := make([]byte, 12+2+4+24+4)
	if _, err := io.ReadFull(c.r, init); err != nil {
		t.Fatal(err)
	}
	w, h := binary.BigEndian.Uint16(init[18:]), binary.BigEndian.Uint16(init[20:])
	if want := hello(w, h); !bytes.Equal(init, want) {
		t.Fatalf("greeting %q, want %q", init, want)
	}
	c.screen, _ = newScreen(int(w), int(h))
	return c
}

// open makes c what virt-manager is.
func (c *client) open() {
	c.Helper()
	write(c.T, c, be(uint32(0), format32, encodingsMessage(allEncodings...)))
	c.ask(0)
}

func (c *client) ask(changes uint8) {
	c.Helper()
	write(c.T, c, request(changes, uint16(c.screen.width), uint16(c.screen.height)))
}

// update reads one, of which it returns the number of areas.
func (c *client) update() (areas int) {
	c.Helper()
	head := make([]byte, 4)
	if _, err := io.ReadFull(c.r, head); err != nil || head[0] != 0 {
		c.Fatalf("no update: %v, %v", head, err)
	}
	for range binary.BigEndian.Uint16(head[2:]) {
		head, err := c.r.Peek(12)
		if err != nil {
			c.Fatal(err)
		}
		encoding := int32(binary.BigEndian.Uint32(head[8:]))
		if encoding == encRaw {
			areas++
		} else {
			c.news = append(c.news, encoding)
		}
		if _, _, err := c.screen.rect(c.r); err != nil {
			c.Fatalf("encoding %d: %v", encoding, err)
		}
	}
	return areas
}

// until asks for changes until the display shows want.
func (c *client) until(want []byte) {
	c.Helper()
	for !bytes.Equal(c.screen.pixels, want) {
		c.update()
		c.ask(1)
	}
}

func (c *client) leave() *Server {
	c.Conn.Close()
	return <-c.ended
}

var dot = rect(1, 2, 1, 1, encRaw, "blue")

func withDot(w, h int) []byte {
	b := make([]byte, 4*w*h)
	copy(b[4*(2*w+1):], "blue")
	return b
}

func TestServe(t *testing.T) {
	s, server := dial(t)
	c := connect(t, s)
	expect(t, server, "opening", append(opening(optional...), request(0, 100, 50)...))
	expect(t, server, "request for a viewer", request(1, 100, 50))
	c.open()
	write(t, c, key(0, 'z'))
	expect(t, server, "a key, before which the encodings are known", key(0, 'z'))
	// Messages without pixels do not wait for them.
	caps := be(uint8(3), [3]byte{}, int32(-8), uint32(clipboardCaps|1), uint32(9))
	extended := be(uint8(3), [3]byte{}, int32(-4), uint32(1<<28))
	texts := be(uint8(2), caps, uint8(3), [3]byte{}, uint32(3), "cut", extended)
	write(t, server, be(uint8(150), uint8(1), [3]byte{}, uint16(2), [12]byte{}, texts,
		uint8(248), [3]byte{}, uint32(fenceRequest|fenceSupported|1<<8), uint8(3), "abc", uint8(248), [3]byte{}, uint32(0), uint8(0)))
	expect(t, c.r, "messages", texts)
	expect(t, server, "continuous updates", continuous(1, 100, 50))
	expect(t, server, "fence", be(uint8(248), [3]byte{}, uint32(fenceSupported), uint8(3), "abc"))

	// The requests of the viewer stay here. Everything else arrives in order.
	c.ask(1)
	input := be(key(1, 'a'), uint8(5), uint8(1), uint16(7), uint16(8),
		uint8(6), [3]byte{}, uint32(3), "cut", uint8(6), [3]byte{}, int32(-4), "zlib",
		uint8(251), uint8(0), uint16(9), uint16(9), uint8(1), uint8(0), [16]byte{}, uint8(255), uint8(0), [10]byte{})
	write(t, c, append(be(uint8(6), [3]byte{}, uint32(maxText+1), make([]byte, maxText+1)), input...))
	expect(t, server, "input", input)

	marks := [][]byte{
		rect(0, 0, 9, 2, encCursor, make([]byte, 9*2*4+2*2)),
		rect(0, 0, 3, 2, encAlphaCursor, int32(encRaw), make([]byte, 24)),
		rect(0, 0, 0, 0, encExtendedKey),
		rect(1, 0, 0, 0, encPointerChange),
		rect(0, 0, 0, 0, encLEDState, uint8(3)),
		rect(0, 0, 0, 0, encDesktopName, uint32(3), "new"),
		rect(1, 1, 9, 9, encExtendedSize, uint8(1), [3]byte{}, [16]byte{}), // a refused resize
	}
	write(t, server, update(marks...))
	for len(c.news) < len(marks) {
		c.update()
		c.ask(1)
	}
	head := be(uint8(0), uint8(0), uint16(0xffff))
	write(t, server, slices.Concat(head, dot, rect(0, 0, 0, 0, encLastRect)))
	if n := c.update(); n != 1 || !bytes.Equal(c.screen.pixels, withDot(100, 50)) {
		t.Errorf("%d areas for one", n)
	}

	// A larger display arrives with its size, although the viewer does not ask yet.
	write(t, server, update(rect(0, 0, 200, 130, encDesktopSize)))
	expect(t, server, "updates of the new size", continuous(1, 200, 130))
	write(t, server, update(rect(199, 129, 1, 1, encRaw, "last")))
	c.ask(1)
	want := withDot(200, 130)
	copy(want[len(want)-4:], "last")
	c.until(want)

	if next := c.leave(); next != s {
		t.Fatal("closed the server")
	}
	b := make([]byte, 8+6+10+10)
	if _, err := io.ReadFull(server, b); err != nil {
		t.Fatal(err)
	}
	button := be(uint8(5), uint8(0), uint16(7), uint16(8))
	rest := append(continuous(0, 200, 130), request(1, 200, 130)...)
	if !bytes.Equal(b, slices.Concat(key(0, 'a'), button, rest)) && !bytes.Equal(b, slices.Concat(button, key(0, 'a'), rest)) {
		t.Errorf("after the viewer left: %q", b)
	}
}

// A server without fences and continuous updates is asked after each update.
func TestServePlainServer(t *testing.T) {
	s, server := dial(t)
	c := connect(t, s)
	expect(t, server, "opening", append(opening(optional...), request(0, 100, 50)...))
	c.open()
	for range 3 {
		expect(t, server, "request", request(1, 100, 50))
		write(t, server, update(dot))
	}
	c.until(withDot(100, 50))
	server.Close()
	if next := <-c.ended; next != nil {
		t.Error("returned a server that ended")
	}
	<-s.Ended()
}

func TestPrefetch(t *testing.T) {
	s, server := dial(t)
	if err := s.Prefetch(); err != nil {
		t.Fatal(err)
	}
	expect(t, server, "opening", append(opening(optional...), request(0, 100, 50)...))
	// TigerVNC answers the first request without pixels, and sends them only when asked again.
	write(t, server, be(uint8(150), update(rect(0, 0, 0, 0, encPointerChange))))
	expect(t, server, "request for the pixels", request(1, 100, 50))
	picture := update(dot, rect(9, 9, 1, 1, encRaw, "late"))
	write(t, server, picture[:len(picture)-1])
	write(t, server, nil)
	select {
	case <-s.Fetched():
		t.Fatal("complete without the picture")
	default:
	}
	write(t, server, picture[len(picture)-1:])
	<-s.Fetched()
	c := connect(t, s)
	expect(t, server, "viewer", append(request(1, 100, 50), continuous(1, 100, 50)...))
	c.open()
	want := withDot(100, 50)
	copy(want[4*(9*100+9):], "late")
	if n := c.update(); n != tiles(50) || !bytes.Equal(c.screen.pixels, want) || !slices.Equal(c.news, []int32{encPointerChange}) {
		t.Errorf("%d areas, news %v", n, c.news)
	}
}

// Without a viewer the picture stays up to date, and the next one sees it with all that belongs to it.
func TestNextViewer(t *testing.T) {
	s, server := dial(t)
	c := connect(t, s)
	c.open()
	seen := func(what string, want []byte) { // by the server, after the messages before it
		t.Helper()
		var got []byte
		for !bytes.HasSuffix(got, want) {
			b := make([]byte, 1)
			if _, err := server.Read(b); err != nil {
				t.Fatalf("%s: %q, %v", what, got, err)
			}
			got = append(got, b...)
		}
	}
	write(t, c, key(0, 'z'))
	seen("a key, before which the encodings are known", key(0, 'z'))
	caps := be(uint8(3), [3]byte{}, int32(-8), uint32(clipboardCaps|1), uint32(9))
	cursor := rect(0, 0, 1, 1, encCursor, "curs", uint8(1))
	size := rect(1, 0, 100, 50, encExtendedSize, uint8(1), [3]byte{}, [16]byte{})
	write(t, server, be(uint8(150), caps, uint8(2), uint8(3), [3]byte{}, uint32(3), "cut", update(cursor, size, dot)))
	expect(t, c.r, "messages", be(caps, uint8(2), uint8(3), [3]byte{}, uint32(3), "cut"))
	c.until(withDot(100, 50))
	// Shift stays down, a key goes down and up.
	write(t, c, be(uint8(255), uint8(0), uint16(1), uint32(0xffe1), uint32(42), key(1, 'a'), key(0, 'a')))
	seen("keys", key(0, 'a'))
	want := withDot(100, 50)
	for i := range 3 {
		if c.leave() != s {
			t.Fatal("closed the server")
		}
		if i == 0 {
			seen("release", be(uint8(255), uint8(0), uint16(0), uint32(0xffe1), uint32(42)))
		}
		expect(t, server, "end of the viewer", append(continuous(0, 100, 50), request(1, 100, 50)...))
		late := []byte{byte(i), 'l', 'a', 't'}
		copy(want[4*40*i:], late)
		write(t, server, be(update(rect(uint16(40*i), 0, 1, 1, encRaw, late)), uint8(150), uint8(2), uint8(248), [3]byte{}, uint32(fenceRequest), uint8(0)))
		expect(t, server, "fence without a viewer", be(uint8(248), [3]byte{}, uint32(0), uint8(0)))
		c = connect(t, s)
		expect(t, server, "viewer", append(request(1, 100, 50), continuous(1, 100, 50)...))
		c.open()
		expect(t, c.r, "abilities of the clipboard", caps)
		if c.update(); !bytes.Equal(c.screen.pixels, want) {
			t.Fatalf("viewer %d: another picture", i)
		}
		if slices.Sort(c.news); !slices.Equal(c.news, []int32{encExtendedSize, encCursor}) {
			t.Errorf("news %v", c.news)
		}
	}
	server.Close()
	if <-c.ended != nil {
		t.Error("returned a server that ended")
	}
}

// A viewer that leaves at any time does not keep the next one from the display.
func TestViewerLeavesEarly(t *testing.T) {
	s, server := dial(t)
	go func() { _, _ = io.Copy(io.Discard, server) }()
	write(t, server, update(dot, rect(0, 0, 1<<10, 1<<10, encDesktopSize)))
	for name, sent := range map[string][]byte{
		"greeting":        be(version),
		"opening":         be(version, uint8(1), uint8(1), uint32(0), "form"),
		"picture":         be(version, uint8(1), uint8(1), request(0, 9, 9)),
		"half a key":      be(version, uint8(1), uint8(1), key(1, 'a')[:3]),
		"half a text":     be(version, uint8(1), uint8(1), uint8(6), [3]byte{}, uint32(9), "text"),
		"unknown message": be(version, uint8(1), uint8(1), uint8(99)),
		"unknown format":  be(version, uint8(1), uint8(1), uint32(0), uint8(24), [15]byte{}),
	} {
		viewer, far := net.Pipe()
		go func() {
			_, _ = viewer.Write(sent)
			viewer.Close()
		}()
		go func() { _, _ = io.CopyN(io.Discard, viewer, int64(len(hello(9, 9))+9)) }()
		if next, err := s.Serve(far); next != s || err == nil {
			t.Fatalf("%s: closed the server: %v", name, err)
		}
	}
	c := connect(t, s)
	c.open()
	c.until(withDot(1<<10, 1<<10))
}

func TestLimits(t *testing.T) {
	for memory, want := range map[uint64][2]int64{
		0:         {384 << 20, 512 << 20},
		16 << 30:  {384 << 20, 512 << 20},
		96 << 30:  {1536 << 20, 2048 << 20},
		1 << 50:   {2 << 30, 2863311528},
		1<<64 - 1: {2 << 30, 2863311528},
	} {
		if fetched, all := limits(memory); fetched != want[0] || all != want[1] {
			t.Errorf("%d: %d, %d", memory, fetched, all)
		}
	}
	if runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
		if n := memory(); n < 1<<28 || n > 1<<50 {
			t.Errorf("this computer has %d bytes", n)
		}
	}
}

func TestNoNextViewer(t *testing.T) {
	for name, act := range map[string]func(c *client, server net.Conn){
		"too many keys": func(c *client, _ net.Conn) {
			for i := range uint32(maxDown + 1) {
				write(t, c, key(1, i))
			}
			c.ask(0) // the keys are handled when this is
		},
		"no memory": func(c *client, _ net.Conn) {
			screens.Add(maxScreens)
			c.Cleanup(func() { screens.Add(-maxScreens) })
			c.ask(0)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, server := dial(t)
			c := connect(t, s)
			write(t, server, update(dot))
			act(c, server)
			c.until(withDot(100, 50))
			if c.leave() != nil {
				t.Error("kept the server")
			}
			if _, err := io.Copy(io.Discard, server); err != nil {
				t.Errorf("did not close the server: %v", err)
			}
		})
	}
	s, _ := dial(t)
	screens.Add(maxFetched)
	defer screens.Add(-maxFetched)
	if err := s.Prefetch(); err != errFull {
		t.Errorf("prefetched without memory: %v", err)
	}
	s, server := dial(t)
	c := connect(t, s)
	write(t, server, update(dot))
	c.ask(0)
	c.until(withDot(100, 50))
	if c.leave() != s {
		t.Error("closed a display that had a viewer, although there is memory")
	}
	s.Close()
	<-s.Ended()
}

func TestViewerFormats(t *testing.T) {
	pixels := []byte{255, 0, 0, 9, 0, 255, 0, 9, 0, 0, 255, 9, 10, 100, 200, 9}
	for want, format := range map[string][16]byte{
		string(pixels): plainFormat,
		"\x00\x00\xff\x00\x00\xff\x00\x00\xff\x00\x00\x00\xc8\x64\x0a\x00": {32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 0, 8, 16},
		"\x00\x00\x00\xff\x00\x00\xff\x00\x00\xff\x00\x00\x00\xc8\x64\x0a": {32, 24, 1, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0},
		"\x1f\x00\xe0\x07\x00\xf8\x21\xc3":                                 {16, 16, 0, 1, 0, 31, 0, 63, 0, 31, 11, 5, 0},
		"\x00\x1f\x07\xe0\xf8\x00\xc3\x21":                                 {16, 16, 1, 1, 0, 31, 0, 63, 0, 31, 11, 5, 0},
		"\xc0\x38\x07\x1d":                                                 {8, 8, 0, 1, 0, 7, 0, 7, 0, 3, 0, 3, 6},
	} {
		if got := string(appendPixels(nil, format, pixels)); got != want {
			t.Errorf("%v: %x, want %x", format, got, want)
		}
	}
	// The cursor has the pixels of the viewer, too.
	s, server := dial(t)
	c := connect(t, s)
	write(t, c, be(uint32(0), uint8(8), uint8(8), uint8(0), uint8(1), [3]uint16{7, 7, 3}, [3]uint8{0, 3, 6}, [3]uint8{1, 2, 3}, encodingsMessage(encCursor)))
	write(t, server, update(rect(0, 0, 3, 1, encCursor, "\xff\x00\x00\x00\x00\xff\x00\x00\x00\x00\xff\x00", uint8(0xe0)), rect(0, 0, 1, 1, encRaw, "\x00\xff\x00\x00")))
	c.ask(1)
	head := make([]byte, 4)
	if _, err := io.ReadFull(c.r, head); err != nil || head[3] == 0 {
		t.Fatal(head, err)
	}
	expect(t, c.r, "cursor", rect(0, 0, 3, 1, encCursor, "\xc0\x38\x07", uint8(0xe0)))
}

// The server learns what the viewer does not know.
func TestOldViewer(t *testing.T) {
	s, server := dial(t)
	c := connect(t, s)
	expect(t, server, "opening", append(opening(optional...), append(request(0, 100, 50), request(1, 100, 50)...)...))
	write(t, c, encodingsMessage(encRaw, encDesktopSize))
	expect(t, server, "encodings", opening(encDesktopSize)[20:])
	extended := be(uint8(3), [3]byte{}, int32(-4), uint32(1<<28))
	caps := be(uint8(3), [3]byte{}, int32(-4), uint32(clipboardCaps))
	write(t, server, be(extended, caps, uint8(2), update(dot, rect(0, 0, 0, 0, encExtendedKey), rect(0, 0, 90, 50, encExtendedSize, uint32(0)))))
	expect(t, c.r, "bell", []byte{2})
	write(t, c, request(0, 100, 50))
	if b, err := io.ReadAll(c.r); err != nil || len(b) > 4+12+100*50*4 {
		t.Errorf("another size for a viewer that cannot have it: %d bytes, %v", len(b), err)
	}
	if <-c.ended != s {
		t.Error("closed the server")
	}
}

// drain passes on what arrives at c.
func drain(c net.Conn) <-chan []byte {
	all := make(chan []byte, 1<<13)
	go func() {
		defer close(all)
		for {
			b := make([]byte, 1<<16)
			n, err := c.Read(b)
			if err != nil {
				return
			}
			all <- b[:n]
		}
	}()
	return all
}

func TestPictureStaysCurrent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server, near := net.Pipe()
		sent := drain(server)
		go func() { _, _ = server.Write(hello(100, 50)) }()
		s, err := Handshake(near)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Prefetch(); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		for len(sent) > 0 {
			<-sent
		}
		message := update(dot, dot)
		others := int64(0)
		defer func() { screens.Add(-others) }()
		for _, step := range []struct{ rest, took, pause time.Duration }{
			{time.Hour, 0, minPause},
			{time.Hour, time.Second, minPause}, // it was at rest
			{0, time.Second, 2 * time.Second},
			{0, time.Second, 4 * time.Second},
			{0, time.Second, 8 * time.Second},
			{0, time.Second, 10 * time.Second},
			{0, time.Second / 2, 5 * time.Second},
			{0, 0, minPause},
			{0, time.Second, 2 * time.Second},
			{time.Hour, time.Second, minPause},
			{-1, 0, 2 * time.Second}, // from here with many displays
			{0, 0, 3 * time.Second},
			{0, 0, 3 * time.Second},
			{0, time.Second, 6 * time.Second},
			{time.Hour, 0, minPause},
		} {
			if step.rest < 0 {
				others = 300 << 20
				screens.Add(others)
			}
			time.Sleep(step.rest)
			if len(sent) > 0 {
				t.Errorf("asked again: %q", <-sent)
			}
			_, _ = server.Write(message[:20])
			time.Sleep(step.took)
			_, _ = server.Write(message[20:])
			_, _ = server.Write(message) // one request answers both
			start := time.Now()
			if b := <-sent; !bytes.Equal(b, request(1, 100, 50)) || time.Since(start) != step.pause {
				t.Errorf("%+v: %q after %v", step, b, time.Since(start))
			}
		}

		// With a viewer there is no pause, not even the one that has begun.
		viewer, far := net.Pipe()
		drain(viewer)
		served := make(chan struct{})
		go func() { defer close(served); _, _ = s.Serve(far) }()
		_, _ = server.Write(message)
		_, _ = viewer.Write(be(version, uint8(1), uint8(1)))
		synctest.Wait()
		<-sent
		for range 3 {
			start := time.Now()
			_, _ = server.Write(message)
			if b := <-sent; !bytes.Equal(b, request(1, 100, 50)) || time.Since(start) != 0 {
				t.Errorf("%q %v after an update for a viewer", b, time.Since(start))
			}
		}
		viewer.Close()
		<-served
		time.Sleep(time.Hour)
		for len(sent) > 0 {
			<-sent
		}

		// A server that sends without end does not do so for long.
		screen := rect(0, 0, 100, 50, encTight, uint8(0x80), "rgb")
		for i := 0; ; i++ {
			if _, err := server.Write(update(screen)); err != nil {
				break
			}
			if i > maxUnseen/(100*50) {
				t.Fatal("takes everything")
			}
		}
		<-s.Ended()
		if s.err != errFull {
			t.Error(s.err)
		}
	})
	if n := screens.Load(); n != 0 {
		t.Errorf("%d bytes of ended displays", n)
	}
}

// A distant server that knows fences sends something all the time while its display is in use.
func TestKeepSending(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server, near := net.Pipe()
		sent := drain(server)
		go func() { _, _ = server.Write(hello(9, 9)) }()
		s, err := Handshake(near)
		if err != nil {
			t.Fatal(err)
		}
		s.quality = farQuality
		viewer, far := net.Pipe()
		seen := drain(viewer)
		served := make(chan struct{})
		go func() { defer close(served); _, _ = s.Serve(far) }()
		_, _ = viewer.Write(be(version, uint8(1), uint8(1)))
		fences := func(d time.Duration) (n int) {
			t.Helper()
			synctest.Wait()
			for len(sent) > 0 {
				<-sent
			}
			time.Sleep(d)
			synctest.Wait()
			for len(sent) > 0 {
				if b := <-sent; bytes.Equal(b, be(uint8(248), [3]byte{}, uint32(fenceRequest), uint8(0))) {
					n++
				}
			}
			return n
		}
		if n := fences(time.Second); n != 0 {
			t.Errorf("%d fences for a server that may not know them", n)
		}
		_, _ = server.Write(be(uint8(248), [3]byte{}, uint32(fenceRequest), uint8(0)))
		if n := fences(time.Second); n != 10 {
			t.Errorf("%d fences in a second", n)
		}
		time.Sleep(maxRest)
		if n := fences(time.Hour); n != 0 {
			t.Errorf("%d fences without input", n)
		}
		_, _ = viewer.Write(key(1, 'a'))
		if n := fences(time.Second); n != 10 {
			t.Errorf("%d fences in a second after a key", n)
		}
		viewer.Close()
		<-served
		if n := fences(time.Hour); n != 0 {
			t.Errorf("%d fences without a viewer", n)
		}
		for range seen {
		}
		s.Close()
		<-s.Ended()
	})
}

func TestKeepSendingPausesWhenIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server, near := net.Pipe()
		sent := drain(server)
		go func() { _, _ = server.Write(hello(9, 9)) }()
		s, err := Handshake(near)
		if err != nil {
			t.Fatal(err)
		}
		s.quality = farQuality
		viewer, far := net.Pipe()
		drain(viewer)
		served := make(chan struct{})
		go func() { defer close(served); _, _ = s.Serve(far) }()
		_, _ = viewer.Write(be(version, uint8(1), uint8(1)))
		fences := func(d time.Duration) (n int) {
			t.Helper()
			synctest.Wait()
			for len(sent) > 0 {
				<-sent
			}
			time.Sleep(d)
			synctest.Wait()
			for len(sent) > 0 {
				if b := <-sent; bytes.Equal(b, be(uint8(248), [3]byte{}, uint32(fenceRequest), uint8(0))) {
					n++
				}
			}
			return n
		}
		_, _ = server.Write(be(uint8(248), [3]byte{}, uint32(fenceRequest), uint8(0)))
		if n := fences(time.Second); n != 10 {
			t.Fatalf("%d fences in active second, want 10", n)
		}
		time.Sleep(warmFor)
		if n := fences(time.Minute); n != 0 {
			t.Fatalf("%d fences while idle past warmFor, want 0", n)
		}
		// Server update within maxRest resumes keep-warm fences.
		_, _ = server.Write(update(dot))
		if n := fences(time.Second); n != 10 {
			t.Fatalf("%d fences after update, want 10", n)
		}
		// Past maxRest without input, even an update sends no fences.
		time.Sleep(maxRest)
		_, _ = server.Write(update(dot))
		if n := fences(time.Second); n != 0 {
			t.Fatalf("%d fences after maxRest update, want 0", n)
		}
		viewer.Close()
		<-served
		s.Close()
		<-s.Ended()
	})
}

func TestAskTimerStoppedOnAttachAndClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server, near := net.Pipe()
		sent := drain(server)
		go func() { _, _ = server.Write(hello(100, 50)) }()
		s, err := Handshake(near)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Prefetch(); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		for len(sent) > 0 {
			<-sent
		}
		// First update paints, second update schedules askTimer.
		_, _ = server.Write(update(dot))
		synctest.Wait()
		for len(sent) > 0 {
			<-sent
		}
		_, _ = server.Write(update(dot))
		synctest.Wait()
		s.mu.Lock()
		armed := s.askTimer != nil
		s.mu.Unlock()
		if !armed {
			t.Fatal("expected askTimer to be armed")
		}
		// Attaching a viewer must cancel askTimer immediately.
		viewer, far := net.Pipe()
		drain(viewer)
		served := make(chan struct{})
		go func() { defer close(served); _, _ = s.Serve(far) }()
		_, _ = viewer.Write(be(version, uint8(1), uint8(1)))
		synctest.Wait()
		for len(sent) > 0 {
			<-sent
		}
		s.mu.Lock()
		stillArmed := s.askTimer != nil
		s.mu.Unlock()
		if stillArmed {
			t.Fatal("askTimer still armed after viewer attached")
		}
		time.Sleep(10 * minPause)
		synctest.Wait()
		if len(sent) > 0 {
			t.Fatalf("unexpected late request after viewer attach: %q", <-sent)
		}
		viewer.Close()
		<-served
		// Schedule another askTimer while unviewed, then verify Close stops it.
		_, _ = server.Write(update(dot))
		synctest.Wait()
		for len(sent) > 0 {
			<-sent
		}
		s.Close()
		<-s.Ended()
		s.mu.Lock()
		afterClose := s.askTimer != nil
		s.mu.Unlock()
		if afterClose {
			t.Fatal("askTimer still armed after Close")
		}
	})
}

// A viewer that asks at any time sees what the server draws.
func TestViewerSeesAll(t *testing.T) {
	near, far := pair(t)
	p := newPainter(t, 7, 300, 200)
	write(t, far, hello(300, 200))
	s, err := Handshake(near)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = io.Copy(io.Discard, far) }()
	c := connect(t, s)
	c.open()
	go func() {
		for i := range 300 {
			if i%50 == 49 {
				w, h := 1+p.IntN(400), 1+p.IntN(300)
				_ = p.resize(w, h)
				_, _ = far.Write(update(rect(0, 0, uint16(w), uint16(h), encDesktopSize), p.rect()))
			}
			_, _ = far.Write(update(p.rect(), p.rect()))
		}
		_, _ = far.Write([]byte{3, 0, 0, 0, 0, 0, 0, 0})
	}()
	areas, updates := 0, 0
	for {
		if b, err := c.r.Peek(1); err != nil {
			t.Fatal(err)
		} else if b[0] != 0 {
			break
		}
		areas += c.update()
		updates++
		c.ask(1)
	}
	expect(t, c.r, "end", []byte{3, 0, 0, 0, 0, 0, 0, 0})
	c.until(p.pixels)
	t.Logf("%d areas in %d updates", areas, updates)
}

func TestAreas(t *testing.T) {
	const w, h = 10*tile - 5, 7*tile + 1
	p := newPainter(t, 3, w, h)
	for range 200 {
		v := newViewer(nil, w, h)
		v.changed = make([]bool, tiles(w)*tiles(h))
		full := p.IntN(3) == 0
		for i := range v.changed {
			v.changed[i] = full || p.IntN(3) == 0
		}
		want := slices.Clone(v.changed)
		areas := v.areas(w, h)
		if full && len(areas) != tiles(h) {
			t.Errorf("%d areas for %d rows", len(areas), tiles(h))
		}
		for _, a := range areas {
			for y := a.Min.Y / tile; y < tiles(a.Max.Y); y++ {
				for x := a.Min.X / tile; x < tiles(a.Max.X); x++ {
					if i := y*tiles(w) + x; !want[i] {
						t.Fatalf("%v is twice in %v, or did not change", a, areas)
					} else {
						want[i] = false
					}
				}
			}
			if a.Max.X > w || a.Max.Y > h {
				t.Fatalf("%v is outside", a)
			}
		}
		if slices.Contains(want, true) || slices.Contains(v.changed, true) {
			t.Fatalf("%v is not all", areas)
		}
	}
}

// gtk-vnc redraws after each rectangle, so its first redraw shows everything only if that is one.
func TestFirstPictureIsOneArea(t *testing.T) {
	const w, h = 700, 300
	s, server := dial(t)
	drain(server)
	if err := s.Prefetch(); err != nil {
		t.Fatal(err)
	}
	p := newPainter(t, 5, w, h)
	all := func() []byte {
		p.draw(image.Rect(0, 0, w, h), 0)
		return update(rect(0, 0, w, h, encRaw, p.pixels))
	}
	write(t, server, update(rect(0, 0, w, h, encDesktopSize)))
	write(t, server, all())
	<-s.Fetched()
	for range 2 {
		c := connect(t, s)
		c.open()
		if areas := c.update(); areas != 1 {
			t.Errorf("the first picture has %d areas", areas)
		}
		if !bytes.Equal(c.screen.pixels, p.pixels) {
			t.Error("the first picture is not that of the server")
		}
		b := all()
		go func() { _, _ = server.Write(b) }()
		c.ask(1)
		if areas := c.update(); areas != tiles(h) {
			t.Errorf("a change has %d areas", areas)
		}
		c.ask(1)
		c.until(p.pixels)
		s = c.leave()
	}
}

// onWrite calls first at the first write.
type onWrite struct {
	net.Conn
	first func(n int)
	got   bytes.Buffer
}

func (c *onWrite) Write(b []byte) (int, error) {
	if c.first != nil {
		c.first(len(b))
		c.first = nil
	}
	return c.got.Write(b)
}

// Each piece of a picture is taken from the display as it is then, and that can have got smaller.
func TestDisplayShrinksWhileItIsSent(t *testing.T) {
	const w, h = 300, 400
	s, err := newScreen(w, h)
	if err != nil {
		t.Fatal(err)
	}
	white := bytes.Repeat([]byte{255}, 4*w*h)
	if err := paint(s, rect(0, 0, w, h, encRaw, white)); err != nil {
		t.Fatal(err)
	}
	rows := 0
	conn := &onWrite{first: func(n int) {
		rows = (n - 16) / (4 * w)
		if err := paint(s, rect(0, 0, 20, 10, encDesktopSize)); err != nil {
			t.Error(err)
		}
	}}
	v := newViewer(conn, w, h)
	s.setEncodings(v, map[int32]bool{encDesktopSize: true})
	s.attach(v)
	seen, err := newScreen(w, h)
	if err != nil {
		t.Fatal(err)
	}
	sent := func() {
		t.Helper()
		s.ask(v, false)
		if err := s.send(v); err != nil {
			t.Fatal(err)
		}
		head := conn.got.Next(4)
		r := bufio.NewReader(&conn.got)
		for range binary.BigEndian.Uint16(head[2:]) {
			if _, _, err := seen.rect(r); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := r.Peek(1); err != io.EOF {
			t.Error("more than the rectangles")
		}
	}
	sent()
	if rows == 0 || rows == h || !bytes.Equal(seen.pixels[:4*w*rows], white[:4*w*rows]) || bytes.Contains(seen.pixels[4*w*rows:], []byte{255}) {
		t.Errorf("the display that shrank after %d rows did not turn black", rows)
	}
	sent()
	if seen.width != 20 || seen.height != 10 || !bytes.Equal(seen.pixels, white[:4*20*10]) {
		t.Errorf("the viewer has %dx%d", seen.width, seen.height)
	}
}

// The server's hello can already be there, however far the server is.
func TestHandshakeMeasuresTheDistance(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for rtt, quality := range map[time.Duration]int32{0: nearQuality, near - 1: nearQuality, near: farQuality, time.Second: farQuality} {
			server, client := net.Pipe()
			drain(server)
			go func() {
				b := hello(9, 9)
				_, _ = server.Write(b[:len(version)])
				time.Sleep(rtt)
				_, _ = server.Write(b[len(version):])
			}()
			s, err := Handshake(client)
			if err != nil {
				t.Fatal(err)
			}
			if s.quality != quality {
				t.Errorf("quality %d at a round trip of %v", s.quality, rtt)
			}
			s.Close()
		}
	})
}

func TestHandshakeRefusals(t *testing.T) {
	for want, in := range map[string][]byte{
		"protocol 3.8":     be("RFB 003.007\n"),
		"requires a login": be(version, uint8(2), uint8(2), uint8(19)),
		"refused":          be(version, uint8(1), uint8(1), uint32(1), make([]byte, 24)),
		"invalid":          be(version, uint8(1), uint8(1), uint32(0), uint32(0), format32, uint32(1<<30)),
		"EOF":              be(version, uint8(1)),
	} {
		server, near := pair(t)
		write(t, server, in)
		if want == "EOF" {
			if err := server.(*net.TCPConn).CloseWrite(); err != nil { // Close could reset the connection first
				t.Fatal(err)
			}
		}
		if s, err := Handshake(near); s != nil || err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}

type script struct {
	net.Conn
	r *bytes.Reader
}

func (s script) Read(b []byte) (int, error)  { return s.r.Read(b) }
func (s script) Write(b []byte) (int, error) { return len(b), nil }
func (s script) Close() error                { return nil }

func FuzzMessages(f *testing.F) {
	f.Add(be(uint8(150), uint8(0), uint8(0), uint16(1), rect(0, 0, 9, 9, encTight, uint8(0x40), uint8(1), uint8(1), "rgbrgb", uint8(1), "x")), true)
	f.Add(be(uint8(248), [3]byte{}, uint32(1<<31), uint8(1), "x", uint8(3), [3]byte{}, int32(-1<<31)), true)
	f.Add(be(uint8(1), [3]byte{}, uint16(1), [6]byte{}, uint8(3), [3]byte{}, int32(-4), uint32(clipboardCaps), update(rect(0, 0, 20, 9, encExtendedSize, uint32(0)), dot)), true)
	f.Add(be(encodingsMessage(encTight), uint8(3), [9]byte{}, uint8(6), [3]byte{}, int32(-3), "abc"), false)
	f.Add(be(uint32(0), uint8(16), uint8(16), uint8(0), uint8(1), [3]uint16{31, 63, 31}, [3]uint8{11, 5, 0}, [3]uint8{}, encodingsMessage(allEncodings...), request(0, 9, 9), key(1, 'a')), false)
	picture := update(dot, rect(0, 0, 9, 9, encCursor, make([]byte, 9*9*4+2*9)), rect(0, 0, 0, 0, encLEDState, uint8(1)))
	f.Fuzz(func(t *testing.T, in []byte, fromServer bool) {
		sent, asked := append(hello(9, 9), picture...), in
		if fromServer {
			sent, asked = append(hello(9, 9), in...), be(encodingsMessage(allEncodings...), request(0, 9, 9))
		}
		s, err := Handshake(script{r: bytes.NewReader(sent)})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.start(); err != nil {
			t.Fatal(err)
		}
		<-s.ended
		s.screen.ended = false
		if next, err := s.Serve(script{r: bytes.NewReader(append(be(version, uint8(1), uint8(1)), asked...))}); next == nil || err == nil {
			t.Fatalf("%v, %v", next, err)
		}
	})
}

func TestZeroHeightDisplayDoesNotPanic(t *testing.T) {
	s, err := newScreen(100, 0)
	if err != nil {
		t.Fatal(err)
	}
	conn := &onWrite{}
	v := newViewer(conn, 100, 0)
	s.setEncodings(v, map[int32]bool{encDesktopSize: true})
	s.attach(v)
	if err := paint(s, rect(0, 0, 100, 0, encDesktopSize)); err != nil {
		t.Fatal(err)
	}
	s.ask(v, true)
	if err := s.send(v); err != nil {
		t.Fatalf("send on zero-height display failed: %v", err)
	}
}

func TestUnviewedClipboardEnforcesMaxUnseen(t *testing.T) {
	server, near := pair(t)
	write(t, server, hello(100, 50))
	s, err := Handshake(near)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Prefetch(); err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = io.Copy(io.Discard, server) }()
	// Pre-seed unseen near the limit so the test stays fast while exercising Read crossing maxUnseen.
	s.unseen.Store(maxUnseen - 1<<16)
	// Send a 2 GiB clipboard header followed by zeros; the unviewed server must abort once maxUnseen is crossed.
	go func() {
		_, _ = server.Write(be(uint8(3), [3]byte{}, uint32(0x7fffffff)))
		chunk := make([]byte, 1<<16)
		for written := 0; written < 4<<20; written += len(chunk) {
			if _, err := server.Write(chunk); err != nil {
				return
			}
		}
	}()
	select {
	case <-s.Ended():
	case <-time.After(10 * time.Second):
		s.Close()
		t.Fatal("unviewed server did not stop on oversized clipboard")
	}
	if s.err != errFull {
		t.Fatalf("s.err = %v, want %v", s.err, errFull)
	}
}
