package cli

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"image/png"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

type vncStream struct {
	io.Reader
	io.Writer
}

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

func vncInit(w, h uint16) []byte { return be(w, h, [16]byte{}, uint32(4), "desk") }

func vncRect(x, y, w, h uint16, pixels ...byte) []byte {
	return be(x, y, w, h, int32(0), pixels)
}

const (
	vncRed  = "\x00\x00\xff\x00"
	vncBlue = "\xff\x00\x00\x00"
)

// A 2x2 display in two updates, with every other server message between them.
func splitFrame() []byte {
	return be(vncInit(2, 2),
		uint8(0), uint8(0), uint16(1), vncRect(0, 0, 2, 1, []byte(vncRed+vncBlue)...),
		uint8(2),
		uint8(1), uint8(0), uint16(0), uint16(1), [6]byte{},
		uint8(3), [3]byte{}, uint32(3), "cut",
		uint8(0), uint8(0), uint16(2), vncRect(0, 0, 0, 0), vncRect(0, 1, 2, 1, []byte(vncBlue+vncRed)...))
}

func TestReadFrame(t *testing.T) {
	for name, hello := range map[string][]byte{
		"3.3":   be("RFB 003.003\n", uint32(1)),
		"3.7":   be("RFB 003.007\n", uint8(2), uint8(2), uint8(1)),
		"3.8":   be("RFB 003.008\n", uint8(1), uint8(1), uint32(0)),
		"3.889": be("RFB 003.889\n", uint8(1), uint8(1), uint32(0)),
	} {
		var sent bytes.Buffer
		img, err := readFrame(vncStream{bytes.NewReader(append(hello, splitFrame()...)), &sent})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		red, blue := color.RGBA{255, 0, 0, 255}, color.RGBA{0, 0, 255, 255}
		if img.RGBAAt(0, 0) != red || img.RGBAAt(1, 0) != blue || img.RGBAAt(0, 1) != blue || img.RGBAAt(1, 1) != red {
			t.Errorf("%s: %v", name, img.Pix)
		}
		if !bytes.Contains(sent.Bytes(), be(uint8(3), uint8(0), uint16(0), uint16(0), uint16(2), uint16(2))) {
			t.Errorf("%s: no request for the full frame in %q", name, &sent)
		}
	}
}

// zrleFrame is a 128x64 display in ZRLE rectangles of one zlib stream, and its pixels. The tiles use
// every kind of ZRLE tile.
func zrleFrame(t testing.TB) ([]byte, func(x, y int) color.RGBA) {
	t.Helper()
	colors := []color.RGBA{{1, 2, 3, 255}, {4, 5, 6, 255}, {7, 8, 9, 255}, {10, 11, 12, 255}, {13, 14, 15, 255}}
	bgr := func(i int) []byte { c := colors[i]; return []byte{c.B, c.G, c.R} }
	palette := func(n int) (b []byte) {
		for i := range n {
			b = append(b, bgr(i)...)
		}
		return b
	}
	type tile struct {
		w, h int
		data []byte
		at   func(i int) int // color of pixel i
	}
	mod := func(n int) func(int) int { return func(i int) int { return i % n } }
	raw := []byte{0}
	for i := range 64 * 32 {
		raw = append(raw, bgr(i%5)...)
	}
	tiles := []tile{
		{64, 32, raw, mod(5)},
		{64, 32, be(uint8(1), bgr(3)), func(int) int { return 3 }},
		{12, 8, be(uint8(2), palette(2), bytes.Repeat([]byte{0b01010101, 0b01010000}, 8)), mod(2)},
		{12, 8, be(uint8(3), palette(3), bytes.Repeat([]byte{0b00011000, 0b01100001, 0b10000110}, 8)), mod(3)},
		{5, 8, be(uint8(5), palette(5), bytes.Repeat([]byte{0x01, 0x23, 0x40}, 8)), mod(5)},
		{35, 8, be(uint8(128), bgr(1), uint8(255), uint8(14), bgr(2), uint8(9)), func(i int) int {
			if i < 270 {
				return 1
			}
			return 2
		}},
		{64, 24, be(uint8(130), palette(2), uint8(0), uint8(0x81), bytes.Repeat([]byte{255}, 6), uint8(4)), func(i int) int { return min(i, 1) }},
		{64, 32, be(uint8(1), bgr(4)), func(int) int { return 4 }},
	}
	at := [][2]int{{0, 0}, {64, 0}, {0, 32}, {12, 32}, {24, 32}, {29, 32}, {0, 40}, {64, 32}}
	out := be(vncInit(128, 64))
	var packed bytes.Buffer
	z := zlib.NewWriter(&packed)
	want := map[[2]int]color.RGBA{}
	for i, c := range tiles {
		packed.Reset()
		if _, err := z.Write(c.data); err != nil {
			t.Fatal(err)
		}
		if err := z.Flush(); err != nil {
			t.Fatal(err)
		}
		out = append(out, be(uint8(0), uint8(0), uint16(1), uint16(at[i][0]), uint16(at[i][1]), uint16(c.w), uint16(c.h),
			int32(encodingZRLE), uint32(packed.Len()), packed.Bytes())...)
		for p := range c.w * c.h {
			want[[2]int{at[i][0] + p%c.w, at[i][1] + p/c.w}] = colors[c.at(p)]
		}
	}
	if len(want) != 128*64 {
		t.Fatalf("the tiles cover %d pixels", len(want))
	}
	return out, func(x, y int) color.RGBA { return want[[2]int{x, y}] }
}

func TestReadFrameZRLE(t *testing.T) {
	in, want := zrleFrame(t)
	img, err := readFrame(vncStream{bytes.NewReader(append(be("RFB 003.003\n", uint32(1)), in...)), io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	for y := range 64 {
		for x := range 128 {
			if got := img.RGBAAt(x, y); got != want(x, y) {
				t.Fatalf("%d,%d: %v, want %v", x, y, got, want(x, y))
			}
		}
	}
}

func TestReadFrameZRLEErrors(t *testing.T) {
	for name, tile := range map[string][]byte{
		"palette of 17":       {17},
		"kind 129":            {129},
		"index past palette":  append([]byte{3}, append(make([]byte, 9), 0xff)...),
		"run past the tile":   {128, 0, 0, 0, 255, 0},
		"run index too large": append([]byte{130}, append(make([]byte, 6), 5)...),
		"short tile":          {0, 1},
	} {
		var packed bytes.Buffer
		z := zlib.NewWriter(&packed)
		if _, err := z.Write(tile); err != nil {
			t.Fatal(err)
		}
		if err := z.Flush(); err != nil {
			t.Fatal(err)
		}
		in := be("RFB 003.003\n", uint32(1), vncInit(4, 4), uint8(0), uint8(0), uint16(1), [2]uint16{}, uint16(4), uint16(4),
			int32(encodingZRLE), uint32(packed.Len()), packed.Bytes())
		if img, err := readFrame(vncStream{bytes.NewReader(in), io.Discard}); err == nil || img != nil {
			t.Errorf("%s: no error", name)
		}
	}
	in := be("RFB 003.003\n", uint32(1), vncInit(4, 4), uint8(0), uint8(0), uint16(1), [2]uint16{}, uint16(4), uint16(4),
		int32(encodingZRLE), uint32(1<<31))
	if _, err := readFrame(vncStream{bytes.NewReader(in), io.Discard}); !errors.Is(err, errVNCRect) {
		t.Errorf("oversized rectangle: %v", err)
	}
}

func TestReadFrameErrors(t *testing.T) {
	hello := be("RFB 003.008\n", uint8(1), uint8(1), uint32(0))
	for _, c := range []struct {
		in   []byte
		want string
	}{
		{be("SSH-2.0-Open"), "does not speak VNC"},
		{be("RFB 003.003\n", uint32(2)), "requires a login"},
		{be("RFB 003.008\n", uint8(1), uint8(2)), "requires a login"},
		{be("RFB 003.008\n", uint8(0), uint32(5), "a\x1b[2J"), `"a\x1b[2J"`},
		{be("RFB 003.008\n", uint8(1), uint8(1), uint32(1), uint32(4), "busy"), "busy"},
		{be(hello, vncInit(0, 2)), "display size 0x2"},
		{be(hello, vncInit(65535, 65535)), "display size"},
		{be(hello, vncInit(2, 2), uint8(0), uint8(0), uint16(1), uint16(1), uint16(0), uint16(2), uint16(1), int32(0)), "invalid VNC rectangle"},
		{be(hello, vncInit(2, 2), uint8(0), uint8(0), uint16(1), uint16(0), uint16(0), uint16(1), uint16(1), int32(7)), "invalid VNC rectangle"},
		{be(hello, vncInit(2, 2), uint8(9)), "unknown VNC message 9"},
		{be(hello, vncInit(2, 2)), "EOF"},
	} {
		img, err := readFrame(vncStream{bytes.NewReader(c.in), io.Discard})
		if err == nil || img != nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v, want %q", c.in, err, c.want)
		}
	}
}

func FuzzReadFrame(f *testing.F) {
	f.Add(be("RFB 003.003\n", uint32(1), splitFrame()))
	f.Add(be("RFB 003.008\n", uint8(0), uint32(4), "busy"))
	packed, _ := zrleFrame(f)
	f.Add(be("RFB 003.003\n", uint32(1), packed))
	f.Fuzz(func(t *testing.T, in []byte) {
		if len(in) > 1<<12 {
			return
		}
		img, err := readFrame(vncStream{bytes.NewReader(in), io.Discard})
		if (img == nil) == (err == nil) {
			t.Fatalf("%v, %v", img, err)
		}
		if img != nil && !img.Opaque() {
			t.Fatal("incomplete frame")
		}
	})
}

func TestScreenshotCommand(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("finds the server in Linux /proc")
	}
	a, s, out := streamCmdFixture(t)
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "a.png")
	for _, args := range [][]string{{}, {s.ID}, {s.ID, "a.jpg"}, {"", path}, {s.ID, path, "x"}} {
		if err := a.dispatch(t.Context(), append([]string{"screenshot"}, args...)); !errors.As(err, new(usageError)) {
			t.Errorf("%q: %v, want a usage error", args, err)
		}
	}
	if err := os.WriteFile(path, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.dispatch(t.Context(), []string{"screenshot", s.ID, path}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("existing file: %v", err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "mine" {
		t.Fatalf("existing file: %q, %v", b, err)
	}
	if out.Len() != 0 {
		t.Fatalf("output %q", out)
	}
}

// The whole path over SSH: find the port, connect, read, write the file. A cat in PATH stands in for the
// machine's /proc/net/tcp, so that the test needs no Linux and ignores other VNC servers.
func TestScreenshotOverSSH(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the test server needs a Unix shell")
	}
	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	a, s, out := streamCmdFixture(t)
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	var l net.Listener
	port := 5999
	for ; port >= 5900; port-- {
		var err error
		if l, err = net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port))); err == nil {
			break
		}
	}
	if l == nil {
		t.Skip("no free VNC port")
	}
	defer l.Close()
	table := func(state string) {
		copyTestWrite(t, filepath.Join(bin, "cat"), fmt.Sprintf("#!/bin/sh\necho '   0: 0100007F:%04X 00000000:0000 %s'\n", port, state), 0o700)
	}

	table("01") // a connection, not a listener
	path := filepath.Join(t.TempDir(), "a.png")
	if err := a.dispatch(t.Context(), []string{"screenshot", s.ID, path}); err == nil || !strings.Contains(err.Error(), "no VNC server") {
		t.Fatalf("without a server: %v", err)
	}
	table("0A")
	frame, want := zrleFrame(t)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = c.Write(append(be("RFB 003.008\n", uint8(1), uint8(1), uint32(0)), frame...))
		_, _ = io.Copy(io.Discard, c)
	}()
	if err := a.dispatch(t.Context(), []string{"-o", "json", "screenshot", s.ID, path}); err != nil {
		t.Fatal(err)
	}
	var got struct {
		ID, Path      string
		Width, Height int
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.ID != s.ID || got.Path != path || got.Width != 128 || got.Height != 64 {
		t.Fatalf("%s: %+v, %v", out, got, err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil || color.RGBAModel.Convert(img.At(70, 40)) != want(70, 40) {
		t.Fatalf("saved picture: %v", err)
	}
}

func TestWritePNG(t *testing.T) {
	img, err := readFrame(vncStream{bytes.NewReader(be("RFB 003.003\n", uint32(1), splitFrame())), io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "a.png")
	if err := writePNG(path, img); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got, err := png.Decode(f)
	if err != nil || got.Bounds() != img.Bounds() || color.RGBAModel.Convert(got.At(1, 0)) != img.At(1, 0) {
		t.Fatalf("%v, %v", got, err)
	}
	if err := writePNG(path, img); !errors.Is(err, os.ErrExist) {
		t.Fatalf("second write: %v", err)
	}
}
