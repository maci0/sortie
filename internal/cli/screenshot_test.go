package cli

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"runtime"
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
