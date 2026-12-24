package vnc

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"net"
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
	done := make(chan error, 1)
	go func() { done <- s.Serve(far) }()
	write(t, viewer, be(version, uint8(1), uint8(1)))
	expect(t, viewer, "greeting", hello(w, h))
	return server, viewer, done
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
	if n, err := server.Read(make([]byte, 1)); err == nil {
		t.Fatalf("%d more bytes for the server", n)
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
			if err := s.fromViewer(bufio.NewReader(bytes.NewReader(in))); err == nil {
				t.Fatal("ended without a reason")
			}
			return
		}
		var out bytes.Buffer
		s.w = bufio.NewWriter(&out)
		for err == nil {
			err = s.fromServer()
		}
		if out.Len() > len(in) {
			t.Fatalf("%d bytes became %d", len(in), out.Len())
		}
	})
}
