package cli

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
)

func init() {
	addCommand((*App).screenshot, "screenshot [ID] FILE", "Save the current frame of the machine's VNC server as a new PNG file. Uses the lowest port from 5900 to 5999 that listens on the machine's 127.0.0.1 or all IPv4 addresses. Requires a Linux machine and a VNC server without a password, such as the desktop of a Grok VM.", "screenshot worker desktop.png", "non_idempotent",
		[]schemaArg{idArg, {Name: "FILE", Type: "path", Required: true, Description: "new local file that ends in .png"}}, str("id"), str("path"), integer("width"), integer("height"))
}

const (
	frameTimeout   = 2 * time.Minute // for a full frame, uncompressed at worst, over a slow connection
	maxFramePixels = 1 << 25         // 8K; an RGBA frame takes 128 MiB
	maxVNCReason   = 1 << 10
)

func (a *App) screenshot(ctx context.Context, args []string) error {
	if len(args) != 1 && len(args) != 2 {
		return usageErrf("screenshot requires [ID] FILE")
	}
	path := args[len(args)-1]
	if !strings.EqualFold(filepath.Ext(path), ".png") {
		return usageErrf("FILE must end in .png")
	}
	return a.withSession(ctx, args[:len(args)-1], func(s *session.Session) error {
		if _, err := os.Lstat(path); err == nil {
			return fmt.Errorf("%s already exists", textbound.DisplayPath(path))
		}
		img, err := captureSession(ctx, s)
		if err != nil {
			return err
		}
		if err := writePNG(path, img); err != nil {
			return fmt.Errorf("write %s: %w", textbound.DisplayPath(path), textbound.RedactFSErr(err))
		}
		if a.json {
			return a.emit(map[string]any{"id": s.ID, "path": path, "width": img.Rect.Dx(), "height": img.Rect.Dy()})
		}
		_, err = fmt.Fprintln(a.Out, path)
		return err
	})
}

func captureSession(ctx context.Context, s *session.Session) (*image.RGBA, error) {
	dial, stop := context.WithTimeout(ctx, versionProbeTimeout)
	defer stop()
	v, err := vm.Probe(dial, connOf(s))
	if err != nil {
		return nil, err
	}
	defer v.Close()
	raw, err := v.OutputCtx(dial, vncPortScript)
	if err != nil {
		return nil, fmt.Errorf("find the VNC server: %w", err)
	}
	port, err := parseVNCPort(strings.TrimSpace(raw))
	if err != nil {
		return nil, err
	}
	if port == 0 {
		return nil, errors.New("the machine has no VNC server")
	}
	return captureVNC(ctx, v, port)
}

func captureVNC(ctx context.Context, v *vm.VM, port uint16) (*image.RGBA, error) {
	dial, stop := context.WithTimeout(ctx, versionProbeTimeout)
	c, err := v.DialLoopback(dial, net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port))))
	stop()
	if err != nil {
		return nil, fmt.Errorf("connect to the VNC server: %w", err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(ctx, frameTimeout)
	defer cancel()
	defer context.AfterFunc(ctx, func() { c.Close() })() // an SSH channel has no deadlines
	img, err := readFrame(c)
	if err != nil {
		return nil, fmt.Errorf("read the VNC display: %w", errors.Join(ctx.Err(), err))
	}
	return img, nil
}

func writePNG(path string, img image.Image) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err := errors.Join(png.Encode(f, img), f.Close()); err != nil {
		return errors.Join(err, os.Remove(path))
	}
	return nil
}

// readFrame is a VNC client (RFC 6143) that reads one full frame without a password. It takes ZRLE, which
// compresses without loss, and raw, which every server has.
func readFrame(c io.ReadWriter) (*image.RGBA, error) {
	r := bufio.NewReaderSize(c, 1<<16)
	if err := vncHandshake(r, c); err != nil {
		return nil, err
	}
	if _, err := c.Write([]byte{1}); err != nil { // shared: keep other viewers connected
		return nil, err
	}
	var init struct {
		W, H   uint16
		Format [16]byte
		Name   uint32
	}
	if err := binary.Read(r, binary.BigEndian, &init); err != nil {
		return nil, err
	}
	if _, err := io.CopyN(io.Discard, r, int64(init.Name)); err != nil {
		return nil, err
	}
	w, h := int(init.W), int(init.H)
	if w == 0 || h == 0 || w*h > maxFramePixels {
		return nil, fmt.Errorf("unsupported display size %dx%d", w, h)
	}
	setup := []byte{
		0, 0, 0, 0, 32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0, 0, 0, 0, // SetPixelFormat: B, G, R, unused
		2, 0, 0, 2, 0, 0, 0, encodingZRLE, 0, 0, 0, encodingRaw, // SetEncodings, preferred first
	}
	if _, err := c.Write(append(setup, updateRequest(0, init.W, init.H)...)); err != nil {
		return nil, err
	}
	f := &frame{img: image.NewRGBA(image.Rect(0, 0, w, h)), row: make([]byte, 4*w)}
	for missing := w * h; ; { // a pixel with alpha 0 has not arrived
		n, err := f.readUpdate(r)
		if err != nil {
			return nil, err
		}
		if missing -= n; missing == 0 {
			return f.img, nil
		}
		if n > 0 { // a server may split the frame
			if _, err := c.Write(updateRequest(1, init.W, init.H)); err != nil {
				return nil, err
			}
		}
	}
}

func updateRequest(incremental byte, w, h uint16) []byte {
	b := []byte{3, incremental, 0, 0, 0, 0}
	return binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16(b, w), h)
}

func vncHandshake(r io.Reader, w io.Writer) error {
	var version [12]byte
	if _, err := io.ReadFull(r, version[:]); err != nil {
		return err
	}
	var major, minor int
	if n, err := fmt.Sscanf(string(version[:]), "RFB %03d.%03d\n", &major, &minor); err != nil || n != 2 || major < 3 {
		return errors.New("the server does not speak VNC")
	}
	switch {
	case major > 3 || minor >= 8:
		minor = 8
	case minor != 7:
		minor = 3
	}
	if _, err := fmt.Fprintf(w, "RFB 003.%03d\n", minor); err != nil {
		return err
	}
	const none = 1
	if minor == 3 { // the server chooses
		var kind uint32
		if err := binary.Read(r, binary.BigEndian, &kind); err != nil {
			return err
		}
		switch kind {
		case 0:
			return vncRefusal(r)
		case none:
			return nil
		}
		return errVNCPassword
	}
	var count [1]byte
	if _, err := io.ReadFull(r, count[:]); err != nil {
		return err
	}
	if count[0] == 0 {
		return vncRefusal(r)
	}
	kinds := make([]byte, count[0])
	if _, err := io.ReadFull(r, kinds); err != nil {
		return err
	}
	if !slices.Contains(kinds, none) {
		return errVNCPassword
	}
	if _, err := w.Write([]byte{none}); err != nil {
		return err
	}
	if minor == 7 { // which has no result without authentication
		return nil
	}
	var result uint32
	if err := binary.Read(r, binary.BigEndian, &result); err != nil {
		return err
	}
	if result != 0 {
		return vncRefusal(r)
	}
	return nil
}

var errVNCPassword = errors.New("the VNC server requires a login, which sortie screenshot does not support")

func vncRefusal(r io.Reader) error {
	var n uint32
	if err := binary.Read(r, binary.BigEndian, &n); err != nil {
		return err
	}
	reason := make([]byte, min(n, maxVNCReason))
	if _, err := io.ReadFull(r, reason); err != nil {
		return err
	}
	return fmt.Errorf("the VNC server refused: %q", reason)
}

const (
	encodingRaw  = 0
	encodingZRLE = 16
)

var errVNCRect = errors.New("invalid VNC rectangle")

// frame is a partly received display.
type frame struct {
	img *image.RGBA
	row []byte
	// All ZRLE rectangles of a connection are one zlib stream. packed holds what arrived but is not yet
	// inflated, so inflating never waits for the server.
	packed bytes.Buffer
	zlib   io.Reader
	tiles  *bufio.Reader
}

// setAt stores a pixel sent as B, G, R at byte offset off and returns 1 if it arrived for the first time.
func (f *frame) setAt(off int, bgr []byte) int {
	pix := f.img.Pix[off : off+4]
	first := 0
	if pix[3] == 0 {
		first = 1
	}
	pix[0], pix[1], pix[2], pix[3] = bgr[2], bgr[1], bgr[0], 255
	return first
}

// readUpdate reads one server message and returns how many pixels arrived for the first time.
func (f *frame) readUpdate(r io.Reader) (int, error) {
	var kind [1]byte
	if _, err := io.ReadFull(r, kind[:]); err != nil {
		return 0, err
	}
	switch kind[0] {
	case 0: // FramebufferUpdate
	case 1: // SetColourMapEntries
		var head struct {
			_        uint8
			_, Count uint16
		}
		if err := binary.Read(r, binary.BigEndian, &head); err != nil {
			return 0, err
		}
		_, err := io.CopyN(io.Discard, r, 6*int64(head.Count))
		return 0, err
	case 2: // Bell
		return 0, nil
	case 3: // ServerCutText
		var head struct {
			_      [3]uint8
			Length uint32
		}
		if err := binary.Read(r, binary.BigEndian, &head); err != nil {
			return 0, err
		}
		_, err := io.CopyN(io.Discard, r, int64(head.Length))
		return 0, err
	default:
		return 0, fmt.Errorf("unknown VNC message %d", kind[0])
	}
	var head struct {
		_     uint8
		Rects uint16
	}
	if err := binary.Read(r, binary.BigEndian, &head); err != nil {
		return 0, err
	}
	arrived := 0
	for range head.Rects {
		var rect struct {
			X, Y, W, H uint16
			Encoding   int32
		}
		if err := binary.Read(r, binary.BigEndian, &rect); err != nil {
			return 0, err
		}
		x, y, w, h := int(rect.X), int(rect.Y), int(rect.W), int(rect.H)
		if x+w > f.img.Rect.Dx() || y+h > f.img.Rect.Dy() {
			return 0, errVNCRect
		}
		var n int
		var err error
		switch rect.Encoding {
		case encodingRaw:
			n, err = f.readRaw(r, x, y, w, h)
		case encodingZRLE:
			n, err = f.readZRLE(r, x, y, w, h)
		default:
			err = errVNCRect
		}
		if err != nil {
			return 0, err
		}
		arrived += n
	}
	return arrived, nil
}

func (f *frame) readRaw(r io.Reader, x, y, w, h int) (int, error) {
	if w == 0 {
		return 0, nil
	}
	arrived := 0
	rowOff := f.img.PixOffset(x, y)
	for range h {
		if _, err := io.ReadFull(r, f.row[:4*w]); err != nil {
			return 0, err
		}
		off := rowOff
		for i := range w {
			arrived += f.setAt(off, f.row[4*i:])
			off += 4
		}
		rowOff += f.img.Stride
	}
	return arrived, nil
}

func (f *frame) readZRLE(r io.Reader, x, y, w, h int) (int, error) {
	var length uint32
	if err := binary.Read(r, binary.BigEndian, &length); err != nil {
		return 0, err
	}
	if int64(f.packed.Len())+int64(length) > int64(len(f.img.Pix))+1<<16 { // more than the raw display
		return 0, errVNCRect
	}
	if _, err := io.CopyN(&f.packed, r, int64(length)); err != nil {
		return 0, err
	}
	if w == 0 || h == 0 {
		return 0, nil
	}
	if f.zlib == nil {
		z, err := zlib.NewReader(&f.packed)
		if err != nil {
			return 0, err
		}
		f.zlib, f.tiles = z, bufio.NewReader(z)
	}
	arrived := 0
	const size = 64
	for ty := y; ty < y+h; ty += size {
		for tx := x; tx < x+w; tx += size {
			n, err := f.readTile(tx, ty, min(size, x+w-tx), min(size, y+h-ty))
			if err != nil {
				return 0, err
			}
			arrived += n
		}
	}
	return arrived, nil
}

// readTile reads one ZRLE tile. Its first byte selects raw pixels (0), one color (1), packed palette
// indexes (2 to 16), runs (128) or runs of palette indexes (130 to 255).
func (f *frame) readTile(x, y, w, h int) (int, error) {
	kind, err := f.tiles.ReadByte()
	if err != nil {
		return 0, err
	}
	runs, colors := kind >= 128, int(kind&127)
	if !runs && colors > 16 || runs && colors == 1 {
		return 0, errVNCRect
	}
	var palette [127 * 3]byte
	if _, err := io.ReadFull(f.tiles, palette[:3*colors]); err != nil {
		return 0, err
	}
	arrived := 0
	baseOff := f.img.PixOffset(x, y)
	if !runs {
		bits := 0 // per index
		switch {
		case colors > 4:
			bits = 4
		case colors > 2:
			bits = 2
		case colors == 2:
			bits = 1
		}
		var pixel [3]byte
		rowOff := baseOff
		for range h {
			var packed byte
			left := 0
			off := rowOff
			for range w {
				bgr := palette[:3]
				if colors == 0 {
					if _, err := io.ReadFull(f.tiles, pixel[:]); err != nil {
						return 0, err
					}
					bgr = pixel[:]
				} else if bits > 0 {
					if left == 0 {
						if packed, err = f.tiles.ReadByte(); err != nil {
							return 0, err
						}
						left = 8
					}
					index := int(packed >> (8 - bits))
					packed <<= bits
					left -= bits
					if index >= colors {
						return 0, errVNCRect
					}
					bgr = palette[3*index:]
				}
				arrived += f.setAt(off, bgr)
				off += 4
			}
			rowOff += f.img.Stride
		}
		return arrived, nil
	}
	col, rowOff := 0, baseOff
	for at := 0; at < w*h; {
		var bgr [3]byte
		more := true
		if colors == 0 {
			if _, err := io.ReadFull(f.tiles, bgr[:]); err != nil {
				return 0, err
			}
		} else {
			index, err := f.tiles.ReadByte()
			if err != nil {
				return 0, err
			}
			more = index >= 128
			if int(index&127) >= colors {
				return 0, errVNCRect
			}
			copy(bgr[:], palette[3*int(index&127):])
		}
		run := 1
		for more {
			n, err := f.tiles.ReadByte()
			if err != nil {
				return 0, err
			}
			run += int(n)
			more = n == 255
			if run > w*h-at {
				return 0, errVNCRect
			}
		}
		for ; run > 0; run-- {
			arrived += f.setAt(rowOff+col*4, bgr[:])
			at++
			col++
			if col == w {
				col = 0
				rowOff += f.img.Stride
			}
		}
	}
	return arrived, nil
}
