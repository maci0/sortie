package cli

import (
	"bufio"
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
	frameTimeout   = 2 * time.Minute // for a full uncompressed frame over a slow connection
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
	c, err := v.DialLoopback(dial, net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port))))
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

// readFrame is a VNC client (RFC 6143) that reads one full frame in the raw encoding, which every server
// has, without a password.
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
		2, 0, 0, 1, 0, 0, 0, 0, // SetEncodings: raw
	}
	if _, err := c.Write(append(setup, updateRequest(0, init.W, init.H)...)); err != nil {
		return nil, err
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	row := make([]byte, 4*w)
	for missing := w * h; ; { // a pixel with alpha 0 has not arrived
		n, err := readUpdate(r, img, row)
		if err != nil {
			return nil, err
		}
		if missing -= n; missing == 0 {
			return img, nil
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

// readUpdate reads one server message into img and returns how many pixels arrived for the first time.
func readUpdate(r io.Reader, img *image.RGBA, row []byte) (int, error) {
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
		if rect.Encoding != 0 || x+w > img.Rect.Dx() || y+h > img.Rect.Dy() {
			return 0, errors.New("invalid VNC rectangle")
		}
		if w == 0 {
			continue
		}
		for line := y; line < y+h; line++ {
			if _, err := io.ReadFull(r, row[:4*w]); err != nil {
				return 0, err
			}
			pix := img.Pix[img.PixOffset(x, line):][:4*w]
			for i := 0; i < len(pix); i += 4 {
				if pix[i+3] == 0 {
					arrived++
				}
				pix[i], pix[i+1], pix[i+2], pix[i+3] = row[i+2], row[i+1], row[i], 255
			}
		}
	}
	return arrived, nil
}
