package vnc

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"testing"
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

// serve closes a server that another viewer could use.
func serve(s *Server, viewer net.Conn, again func() (*Server, error)) <-chan error {
	done := make(chan error, 1)
	go func() {
		next, err := s.Serve(viewer, again)
		if next != nil {
			next.Close()
		}
		done <- err
	}()
	return done
}

// connect returns the server's and the viewer's side of a relayed display after both handshakes.
func connect(t *testing.T, w, h uint16) (server, viewer net.Conn, ended <-chan error) {
	t.Helper()
	server, near := pair(t)
	write(t, server, hello(w, h))
	s, err := Handshake(near)
	if err != nil {
		t.Fatal(err)
	}
	expect(t, server, "handshake", be(version, uint8(1), uint8(1), uint8(2), uint8(0), uint16(2), int32(encFence), int32(encContinuous)))
	s.quality = farQuality // whatever the test machine's speed
	viewer, far := pair(t)
	ended = serve(s, far, nil)
	write(t, viewer, be(version, uint8(1), uint8(1)))
	expect(t, viewer, "greeting", hello(w, h))
	return server, viewer, ended
}

func TestServe(t *testing.T) {
	server, viewer, ended := connect(t, 100, 50)

	write(t, viewer, be(uint8(0), [3]byte{}, format32))
	expect(t, server, "format", be(uint8(0), [3]byte{}, format32))
	write(t, viewer, be(uint8(2), uint8(0), uint16(6), []int32{encTight, 5, encZRLE, -316, encDesktopSize, encRaw}))
	expect(t, server, "encodings", be(uint8(2), uint8(0), uint16(8), []int32{encTight, encZRLE, encDesktopSize, encRaw,
		encQuality + farQuality, encCompression + compression, encFence, encContinuous}))

	// The server's abilities stay hidden from the viewer. Updates without requests start with its first one.
	write(t, server, be(uint8(150), uint8(248), [3]byte{}, uint32(fenceRequest|fenceSupported|1<<8), uint8(3), "abc", uint8(2)))
	expect(t, viewer, "bell", []byte{2})
	expect(t, server, "fence", be(uint8(248), [3]byte{}, uint32(fenceSupported), uint8(3), "abc"))
	full, changes := be(uint8(3), uint8(0), [2]uint16{}, uint16(100), uint16(50)), be(uint8(3), uint8(1), [2]uint16{}, uint16(100), uint16(50))
	write(t, viewer, full)
	expect(t, server, "first request", full)
	expect(t, server, "continuous updates", be(uint8(150), uint8(1), [2]uint16{}, uint16(100), uint16(50)))

	// Only requests for changes are dropped. Everything else arrives in order.
	input := be(uint8(4), uint8(1), uint16(0), uint32('a'), uint8(5), uint8(1), uint16(7), uint16(8),
		uint8(6), [3]byte{}, uint32(3), "cut", uint8(6), [3]byte{}, int32(-4), "zlib",
		uint8(251), uint8(0), uint16(9), uint16(9), uint8(1), uint8(0), [16]byte{}, uint8(255), uint8(0), [10]byte{}, full)
	write(t, viewer, append(append([]byte{}, changes...), input...))
	expect(t, server, "input", input)

	noise := bytes.Repeat([]byte{7}, 1<<17) // more than the buffers
	big := be(noise, noise)
	update := be(uint8(0), uint8(0), uint16(17),
		rect(0, 0, 2, 3, encRaw, make([]byte, 24)),
		rect(0, 0, 2, 3, encCopyRect, uint32(1)),
		rect(0, 0, 9, 3, encTight, uint8(0x80), "rgb"),
		rect(0, 0, 9, 3, encTight, uint8(0x90), uint8(0x85), uint8(0x01), make([]byte, 133)),
		rect(0, 0, 9, 3, encTight, uint8(0x00), uint8(0x80), uint8(0x80), uint8(0x10), big),
		rect(0, 0, 9, 2, encTight, uint8(0x40), uint8(1), uint8(1), "rgbrgb", uint32(0)),
		rect(0, 0, 4, 2, encTight, uint8(0x40), uint8(1), uint8(2), "rgbrgbrgb", make([]byte, 8)),
		rect(0, 0, 4, 4, encTight, uint8(0x50), uint8(2), uint8(2), "ab"),
		rect(0, 0, 1, 1, encTight, uint8(0x00), "rgb"),
		rect(0, 0, 9, 9, encZRLE, uint32(5), "12345"),
		rect(0, 0, 9, 2, encCursor, make([]byte, 9*2*4+2*2)),
		rect(0, 0, 3, 2, encAlphaCursor, int32(encRaw), make([]byte, 24)),
		rect(0, 0, 0, 0, encExtendedKey),
		rect(1, 0, 0, 0, encPointerChange),
		rect(0, 0, 0, 0, encLEDState, uint8(3)),
		rect(0, 0, 0, 0, encDesktopName, uint32(3), "new"),
		rect(1, 1, 9, 9, encExtendedSize, uint8(1), [3]byte{}, [16]byte{}), // a refused resize
	)
	rest := be(uint8(1), uint8(0), uint16(0), uint16(2), [12]byte{}, uint8(3), [3]byte{}, uint32(3), "cut", uint8(3), [3]byte{}, int32(-2), "xy",
		uint8(0), uint8(0), uint16(0xffff), rect(0, 0, 1, 1, encRaw, uint32(0)), rect(0, 0, 0, 0, encLastRect),
		uint8(0), uint8(0), uint16(1), rect(0, 0, 100, 50, encDesktopSize), // no change
		uint8(0), uint8(0), uint16(1), rect(0, 0, 200, 60, encDesktopSize))
	go func() { _, _ = server.Write(append(append([]byte{}, update...), rest...)) }()
	expect(t, viewer, "update", update)
	expect(t, viewer, "messages", rest)
	expect(t, server, "updates of the new size", be(uint8(150), uint8(1), [2]uint16{}, uint16(200), uint16(60)))

	viewer.Close()
	rest, _ = io.ReadAll(server)
	key, button := be(uint8(4), uint8(0), uint16(0), uint32('a')), be(uint8(5), uint8(0), uint16(7), uint16(8))
	stop := be(uint8(150), uint8(0), [2]uint16{}, uint16(200), uint16(60))
	if string(rest) != string(be(key, button, stop)) && string(rest) != string(be(button, key, stop)) {
		t.Errorf("after the viewer left: %q", rest)
	}
	<-ended
}

// A server without fences and continuous updates gets every request.
func TestServePlainServer(t *testing.T) {
	server, viewer, ended := connect(t, 8, 8)
	request := be(uint8(3), uint8(1), [4]uint16{0, 0, 8, 8})
	for range 3 {
		write(t, viewer, request)
		expect(t, server, "request", request)
	}
	write(t, viewer, be(uint8(0), [3]byte{}, format32))
	if err := <-ended; err == nil || !strings.Contains(err.Error(), "pixel format") {
		t.Fatalf("a late pixel format: %v", err)
	}
}

// prefetch returns the server's side of a display that is ready for a viewer of virt-manager, and the
// viewer's side once it has the greeting.
func prefetch(t *testing.T, again func() (*Server, error)) (server, viewer net.Conn, s *Server, ended <-chan error) {
	t.Helper()
	server, near := pair(t)
	write(t, server, hello(100, 50))
	s, err := Handshake(near)
	if err != nil {
		t.Fatal(err)
	}
	s.quality = farQuality
	if err := s.Prefetch(VirtManager); err != nil {
		t.Fatal(err)
	}
	expect(t, server, "handshake", be(version, uint8(1), uint8(1), uint8(2), uint8(0), uint16(2), int32(encFence), int32(encContinuous)))
	expect(t, server, "format", VirtManager[:20])
	expect(t, server, "encodings", encodingsMessage(encTight, encExtendedKey, encLEDState, encExtendedSize, encDesktopSize, encDesktopName,
		encClipboard, encLastRect, encAlphaCursor, encCursor, encPointerChange, encZRLE, encCopyRect, encRaw,
		encQuality+farQuality, encCompression+compression, encFence, encContinuous))
	expect(t, server, "request", fullRequest)
	write(t, server, be(uint8(150), uint8(248), [3]byte{}, uint32(fenceRequest), uint8(1), "x"))
	expect(t, server, "fence without a viewer", be(uint8(248), [3]byte{}, uint32(0), uint8(1), "x"))
	viewer, far := pair(t)
	ended = serve(s, far, again)
	write(t, viewer, be(version, uint8(1), uint8(1)))
	expect(t, viewer, "greeting", hello(100, 50))
	return server, viewer, s, ended
}

var fullRequest, changesRequest = be(uint8(3), uint8(0), [2]uint16{}, uint16(100), uint16(50)), be(uint8(3), uint8(1), [2]uint16{}, uint16(100), uint16(50))

func TestPrefetchedPicture(t *testing.T) {
	server, viewer, s, ended := prefetch(t, nil)
	// TigerVNC answers the first request without pixels, and sends them only when asked again.
	write(t, server, be(uint8(0), uint8(0), uint16(1), rect(0, 0, 0, 0, encPointerChange)))
	expect(t, server, "request for the pixels", changesRequest)
	picture := be(uint8(0), uint8(0), uint16(1), rect(0, 0, 2, 3, encRaw, make([]byte, 24)))
	write(t, server, picture[:9]) // the rest is still on its way
	write(t, viewer, append(slices.Clone(VirtManager), fullRequest...))
	expect(t, server, "request for changes", append(slices.Clone(changesRequest), be(uint8(150), uint8(1), [2]uint16{}, uint16(100), uint16(50))...))
	expect(t, viewer, "pointer", be(uint8(0), uint8(0), uint16(1), rect(0, 0, 0, 0, encPointerChange)))
	select {
	case <-s.Fetched():
		t.Fatal("complete without the picture")
	default:
	}
	write(t, server, append(picture[9:], 2))
	expect(t, viewer, "picture", append(slices.Clone(picture), 2))
	<-s.Fetched()
	key := be(uint8(4), uint8(1), uint16(0), uint32('a'))
	write(t, viewer, append(slices.Clone(changesRequest), key...))
	expect(t, server, "key", key)
	server.Close()
	<-ended
	<-s.Ended()
}

// The picture is of no use to a viewer that takes other encodings, so that one gets another connection.
func TestPrefetchedPictureOfAnotherViewer(t *testing.T) {
	second, near := pair(t)
	first, viewer, _, ended := prefetch(t, func() (*Server, error) {
		write(t, second, hello(100, 50))
		return Handshake(near)
	})
	other := append(slices.Clone(VirtManager[:20]), encodingsMessage(encRaw)...)
	write(t, viewer, append(slices.Clone(other), fullRequest...))
	got := make([]byte, 1<<10)
	if n, err := io.ReadFull(second, got[:12+2+12+20+4+4*5+10]); err != nil || !bytes.HasSuffix(got[:n], fullRequest) {
		t.Fatalf("%q, %v", got[:n], err)
	}
	if n, err := first.Read(got); err == nil {
		t.Fatalf("%d more bytes for the first connection", n)
	}
	write(t, second, []byte{2})
	expect(t, viewer, "bell", []byte{2})
	viewer.Close()
	<-ended
}

// relay serves a viewer that opens the display like virt-manager, and returns what Serve will.
func relay(t *testing.T, s *Server) (viewer net.Conn, ended <-chan *Server) {
	t.Helper()
	viewer, far := pair(t)
	done := make(chan *Server, 1)
	go func() {
		next, _ := s.Serve(far, func() (*Server, error) { return nil, errors.New("not the same display") })
		done <- next
	}()
	write(t, viewer, be(version, uint8(1), uint8(1), VirtManager, fullRequest))
	expect(t, viewer, "greeting", hello(100, 50))
	return viewer, done
}

func TestNextViewer(t *testing.T) {
	server, near := pair(t)
	write(t, server, hello(100, 50))
	s, err := Handshake(near)
	if err != nil {
		t.Fatal(err)
	}
	viewer, ended := relay(t, s)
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
	enable, disable := be(uint8(150), uint8(1), [2]uint16{}, uint16(100), uint16(50)), be(uint8(150), uint8(0), [2]uint16{}, uint16(100), uint16(50))
	picture := be(uint8(0), uint8(0), uint16(1), rect(0, 0, 2, 3, encRaw, make([]byte, 24)))
	caps := be(uint8(3), [3]byte{}, int32(-8), uint32(clipboardCaps|1), uint32(9))
	outdated := be(uint8(2), uint8(3), [3]byte{}, uint32(3), "cut", uint8(3), [3]byte{}, int32(-4), uint32(1<<28))
	write(t, server, be(uint8(150), picture, caps, outdated))
	expect(t, viewer, "all", be(picture, caps, outdated))
	seen("updates without requests", enable)

	// Shift stays down, a key goes down and up.
	write(t, viewer, be(uint8(255), uint8(0), uint16(1), uint32(0xffe1), uint32(42), uint8(4), uint8(1), uint16(0), uint32('a'), uint8(4), uint8(0), uint16(0), uint32('a')))
	seen("keys", be(uint8(4), uint8(0), uint16(0), uint32('a')))
	viewer.Close()
	next := <-ended
	if next == nil {
		t.Fatal("closed the server")
	}
	expect(t, server, "end of the first viewer", be(uint8(255), uint8(0), uint16(0), uint32(0xffe1), uint32(42), disable))
	late := be(uint8(0), uint8(0), uint16(1), rect(0, 0, 1, 1, encRaw, "late"))
	write(t, server, be(late, uint8(150), uint8(248), [3]byte{}, uint32(fenceRequest), uint8(0)))
	expect(t, server, "fence without a viewer", be(uint8(248), [3]byte{}, uint32(0), uint8(0)))

	for range 2 {
		viewer, ended = relay(t, next)
		expect(t, viewer, "the display of the first viewer", be(picture, caps, late))
		expect(t, server, "request for changes", be(changesRequest, enable))
		write(t, server, []byte{2})
		expect(t, viewer, "bell", []byte{2})
		viewer.Close()
		if next = <-ended; next == nil {
			t.Fatal("closed the server")
		}
		expect(t, server, "end of the viewer", disable)
	}

	viewer, ended = relay(t, next)
	expect(t, viewer, "the display of the first viewer", be(picture, caps, late))
	server.Close()
	if next := <-ended; next != nil {
		t.Error("returned a server that ended")
	}
}

// The server learns nothing of a viewer that leaves before it has the record.
func TestViewerLeavesEarly(t *testing.T) {
	server, near := pair(t)
	write(t, server, hello(100, 50))
	s, err := Handshake(near)
	if err != nil {
		t.Fatal(err)
	}
	viewer, ended := relay(t, s)
	picture := be(uint8(0), uint8(0), uint16(1), rect(0, 0, 1<<10, 1<<10, encRaw, make([]byte, 1<<22)))
	go func() { _, _ = server.Write(picture) }()
	expect(t, viewer, "picture", picture)
	viewer.Close()
	if s = <-ended; s == nil {
		t.Fatal("closed the server")
	}
	for name, opening := range map[string][]byte{
		"greeting": be(version),
		"opening":  be(version, uint8(1), uint8(1), VirtManager[:9]),
		"record":   be(version, uint8(1), uint8(1), VirtManager, fullRequest),
	} {
		viewer, far := net.Pipe()
		go func() {
			_, _ = viewer.Write(opening)
			viewer.Close()
		}()
		go func() { _, _ = io.CopyN(io.Discard, viewer, int64(len(hello(100, 50))+9)) }()
		next, err := s.Serve(far, nil)
		if next != s || err == nil {
			t.Fatalf("%s: closed the server: %v", name, err)
		}
	}
	viewer, ended = relay(t, s)
	expect(t, viewer, "picture", picture)
	viewer.Close()
	if <-ended == nil {
		t.Fatal("closed the server")
	}
}

// A server that got half a message, or whose display cannot be shown again from the start, is of no use to another
// viewer.
func TestNoNextViewer(t *testing.T) {
	for name, act := range map[string]func(server, viewer net.Conn){
		"half a key":  func(_, viewer net.Conn) { write(t, viewer, be(uint8(4), uint8(1))) },
		"half a text": func(_, viewer net.Conn) { write(t, viewer, be(uint8(6), [3]byte{}, uint32(9), "text")) },
		"too many keys": func(_, viewer net.Conn) {
			for i := range uint32(maxDown + 1) {
				write(t, viewer, be(uint8(4), uint8(1), uint16(0), i))
			}
		},
		"unknown message": func(_, viewer net.Conn) { write(t, viewer, []byte{99}) },
		"other encodings": func(_, viewer net.Conn) { write(t, viewer, encodingsMessage(encRaw)) },
		"too much": func(server, viewer net.Conn) {
			big := be(uint8(0), uint8(0), uint16(1), rect(0, 0, 1<<11, 1<<10, encRaw, make([]byte, 1<<23)))
			go func() { _, _ = server.Write(big) }()
			expect(t, viewer, "update", big)
		},
	} {
		t.Run(name, func(t *testing.T) {
			server, near := pair(t)
			write(t, server, hello(100, 50))
			s, err := Handshake(near)
			if err != nil {
				t.Fatal(err)
			}
			viewer, ended := relay(t, s)
			act(server, viewer)
			if err := viewer.(*net.TCPConn).CloseWrite(); err != nil {
				t.Fatal(err)
			}
			if next := <-ended; next != nil {
				t.Error("kept the server")
			}
			if _, err := io.Copy(io.Discard, server); err != nil {
				t.Errorf("did not close the server: %v", err)
			}
		})
	}
}

func TestOpening(t *testing.T) {
	server, near := pair(t)
	write(t, server, hello(100, 50))
	s, err := Handshake(near)
	if err != nil {
		t.Fatal(err)
	}
	viewer, far := pair(t)
	done := serve(s, far, nil)
	write(t, viewer, append(append(be(version, uint8(1), uint8(1)), VirtManager...), append(slices.Clone(fullRequest), encodingsMessage(encRaw)...)...))
	viewer.(*net.TCPConn).CloseWrite()
	<-done
	if !bytes.Equal(s.Opening(), VirtManager) {
		t.Fatalf("%q", s.Opening())
	}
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
	f.Add(be(uint8(2), uint8(0), uint16(1), int32(7), uint8(3), [9]byte{}, uint8(6), [3]byte{}, int32(-3), "abc"), false)
	f.Fuzz(func(t *testing.T, in []byte, fromServer bool) {
		c := script{r: bytes.NewReader(append(hello(9, 9), in...))}
		s, err := Handshake(c)
		if err != nil {
			t.Fatal(err)
		}
		if !fromServer {
			if _, err := s.fromViewer(bufio.NewReader(bytes.NewReader(in))); err == nil {
				t.Fatal("ended without a reason")
			}
			return
		}
		var out bytes.Buffer
		s.run(&out)
		<-s.ended
		if out.Len() > len(in) {
			t.Fatalf("%d bytes became %d", len(in), out.Len())
		}
		early, err := Handshake(script{r: bytes.NewReader(append(hello(9, 9), in...))})
		if err != nil {
			t.Fatal(err)
		}
		if err := early.Prefetch(VirtManager); err != nil {
			t.Fatal(err)
		}
		<-early.Ended()
		out.Reset()
		if err := early.record.attach(&out); err != nil || out.Len() > len(in) {
			t.Fatalf("%d bytes became a picture of %d, %v", len(in), out.Len(), err)
		}
	})
}
