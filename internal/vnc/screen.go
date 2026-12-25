package vnc

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"sync"
)

const (
	maxPixels = 1 << 25 // of a display
	maxCursor = 1 << 20 // pixels
	maxPacked = 64 << 20
)

// screen is the display that the messages of a server paint, in plainFormat.
type screen struct {
	tight [4]zstream
	zrle  zstream
	line  []byte // of a rectangle

	mu            sync.Mutex // guards what follows, which only the goroutine that calls rect changes, except viewer
	width, height int
	pixels        []byte
	painted       bool             // something is on it
	marks         map[int32][]byte // the last rectangle of each kind without pixels
	clipboard     []byte           // the message about the extended clipboard
	viewer        *viewer          // nil without one
	ended         bool
}

var errRect = errors.New("invalid VNC rectangle")

func newScreen(w, h int) (*screen, error) {
	s := &screen{marks: map[int32][]byte{}}
	return s, s.resize(w, h)
}

func (s *screen) size() int64 { return int64(len(s.pixels)) }

// resize keeps what fits. The caller holds s.mu.
func (s *screen) resize(w, h int) error {
	if w*h > maxPixels {
		return errors.New("the VNC display is too large")
	}
	if w == s.width && h == s.height {
		return nil
	}
	old := screen{width: s.width, pixels: s.pixels}
	common := image.Rect(0, 0, min(w, s.width), min(h, s.height))
	s.width, s.height, s.pixels = w, h, make([]byte, 4*w*h)
	for y := range common.Dy() {
		copy(s.row(common, y), old.row(common, y))
	}
	if s.viewer != nil {
		s.viewer.changed = nil
	}
	s.touch(image.Rect(0, 0, w, h))
	return nil
}

// row returns the pixels of the row y of area.
func (s *screen) row(area image.Rectangle, y int) []byte {
	start := 4 * ((area.Min.Y+y)*s.width + area.Min.X)
	return s.pixels[start : start+4*area.Dx()]
}

// take reads n bytes, for which it allocates little more than arrives.
func take(r io.Reader, n int64) ([]byte, error) {
	if n <= 1<<16 {
		b := make([]byte, n)
		_, err := io.ReadFull(r, b)
		return b, err
	}
	var b bytes.Buffer
	_, err := io.CopyN(&b, r, n)
	return b.Bytes(), err
}

// rect paints one rectangle and returns where. last tells whether it ends the update.
func (s *screen) rect(r *bufio.Reader) (last bool, area image.Rectangle, err error) {
	head, err := take(r, 12)
	if err != nil {
		return false, area, err
	}
	at := func(i int) int { return int(binary.BigEndian.Uint16(head[i:])) }
	x, y, w, h := at(0), at(2), at(4), at(6)
	encoding := int32(binary.BigEndian.Uint32(head[8:]))
	if encoding < 0 {
		return encoding == encLastRect, area, s.mark(r, head, encoding, w, h)
	}
	area = image.Rect(x, y, x+w, y+h)
	if area.Max.X > s.width || area.Max.Y > s.height {
		return false, area, errRect
	}
	if len(s.line) < 4*w {
		s.line = make([]byte, 4*s.width)
	}
	switch encoding {
	case encRaw:
		for y := range h {
			if _, err := io.ReadFull(r, s.line[:4*w]); err != nil {
				return false, area, err
			}
			s.put(area, y, s.line)
		}
	case encCopyRect:
		err = s.move(r, area)
	case encTight:
		err = s.paintTight(r, area)
	case encZRLE:
		err = s.paintZRLE(r, area)
	default:
		err = errRect
	}
	if err != nil {
		return false, area, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.painted = s.painted || !area.Empty()
	s.touch(area)
	return false, area, nil
}

// put paints the row y of area.
func (s *screen) put(area image.Rectangle, y int, pixels []byte) {
	s.mu.Lock()
	copy(s.row(area, y), pixels)
	s.mu.Unlock()
}

// mark reads a rectangle without pixels.
func (s *screen) mark(r *bufio.Reader, head []byte, encoding int32, w, h int) error {
	more := func(n int) (b []byte, err error) {
		b, err = take(r, int64(n))
		head = append(head, b...)
		return b, err
	}
	var err error
	switch encoding {
	case encLastRect:
		return nil
	case encPointerChange, encExtendedKey, encDesktopSize:
	case encLEDState:
		_, err = more(1)
	case encCursor, encAlphaCursor:
		if w*h > maxCursor {
			return errRect
		}
		n := 4*w*h + (w+7)/8*h
		if encoding == encAlphaCursor {
			n = 4 + 4*w*h
		}
		_, err = more(n)
		if err == nil && encoding == encAlphaCursor && binary.BigEndian.Uint32(head[12:]) != encRaw {
			return errRect
		}
	case encDesktopName:
		var n []byte
		if n, err = more(4); err == nil {
			if binary.BigEndian.Uint32(n) > maxName {
				return errRect
			}
			_, err = more(int(binary.BigEndian.Uint32(n)))
		}
	case encExtendedSize:
		var n []byte
		if n, err = more(4); err == nil {
			_, err = more(16 * int(n[0]))
		}
	default:
		return errRect
	}
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	mark := head
	if encoding == encExtendedSize {
		const byViewer = 1
		if refused := binary.BigEndian.Uint16(head[2:]) != 0; refused && binary.BigEndian.Uint16(head) == byViewer {
			s.note(encoding, nil, head)
			return nil
		}
		mark = append(make([]byte, 4), head[4:]...) // for another viewer it is a change by the server
	}
	s.note(encoding, mark, head)
	if encoding == encDesktopSize || encoding == encExtendedSize {
		return s.resize(w, h)
	}
	return nil
}

func (s *screen) move(r *bufio.Reader, area image.Rectangle) error {
	b, err := take(r, 4)
	if err != nil {
		return err
	}
	from := area.Sub(area.Min).Add(image.Pt(int(binary.BigEndian.Uint16(b)), int(binary.BigEndian.Uint16(b[2:]))))
	if from.Max.X > s.width || from.Max.Y > s.height {
		return errRect
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for y := range area.Dy() {
		if from.Min.Y < area.Min.Y { // the areas can overlap
			y = area.Dy() - 1 - y
		}
		copy(s.row(area, y), s.row(from, y))
	}
	return nil
}

// zstream is a zlib stream that goes on from one rectangle to the next.
type zstream struct {
	packed bytes.Buffer
	plain  io.Reader // nil before the first use
}

// more returns the stream with the next n bytes of r.
func (z *zstream) more(r *bufio.Reader, n int64) (io.Reader, error) {
	if z.packed.Len() > 1<<10 || n > maxPacked { // only the end of a block can be left
		return nil, errRect
	}
	if _, err := io.CopyN(&z.packed, r, n); err != nil {
		return nil, err
	}
	if z.plain == nil {
		plain, err := zlib.NewReader(&z.packed)
		if err != nil {
			return nil, err
		}
		z.plain = plain
	}
	return z.plain, nil
}

// compact reads a length of one to three bytes with seven bits each.
func compact(r *bufio.Reader) (n int64, err error) {
	for i := range 3 {
		b, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		if i == 2 {
			return n | int64(b)<<14, nil
		}
		n |= int64(b&0x7f) << (7 * i)
		if b&0x80 == 0 {
			break
		}
	}
	return n, nil
}

func (s *screen) paintTight(r *bufio.Reader, area image.Rectangle) error {
	control, err := r.ReadByte()
	if err != nil {
		return err
	}
	for i := range s.tight {
		if control&(1<<i) != 0 {
			s.tight[i] = zstream{}
		}
	}
	w, h := area.Dx(), area.Dy()
	switch kind := control >> 4; {
	case kind == 8: // one color
		c, err := take(r, 3)
		if err != nil {
			return err
		}
		for x := range w {
			copy(s.line[4*x:], []byte{c[2], c[1], c[0], 0})
		}
		for y := range h {
			s.put(area, y, s.line[:4*w])
		}
		return nil
	case kind == 9:
		n, err := compact(r)
		if err != nil {
			return err
		}
		b, err := take(r, n)
		if err != nil {
			return err
		}
		return s.paintJPEG(b, area)
	case kind > 9:
		return errRect
	}
	const none, colors, gradient = 0, 1, 2
	filter := byte(none)
	if control&0x40 != 0 {
		if filter, err = r.ReadByte(); err != nil {
			return err
		}
	}
	var palette []byte
	size := 3 * w // of a row
	switch filter {
	case none, gradient:
	case colors:
		n, err := r.ReadByte()
		if err != nil {
			return err
		}
		if palette, err = take(r, 3*(int64(n)+1)); err != nil {
			return err
		}
		if size = w; n == 1 {
			size = (w + 7) / 8
		}
	default:
		return errRect
	}
	data := io.Reader(r)
	if size*h >= 12 { // less is not compressed
		n, err := compact(r)
		if err != nil {
			return err
		}
		if data, err = s.tight[control>>4&3].more(r, n); err != nil {
			return err
		}
	}
	row, above := make([]byte, size), make([]byte, size)
	for y := range h {
		if _, err := io.ReadFull(data, row); err != nil {
			return err
		}
		if filter == gradient {
			predict(row, above)
		}
		if filter != colors {
			for x := range w {
				copy(s.line[4*x:4*x+4], []byte{row[3*x+2], row[3*x+1], row[3*x], 0})
			}
		} else {
			for x := range w {
				var c int
				if len(palette) == 2*3 {
					c = int(row[x/8] >> (7 - x%8) & 1)
				} else {
					c = int(row[x])
				}
				if 3*c >= len(palette) {
					return errRect
				}
				copy(s.line[4*x:4*x+4], []byte{palette[3*c+2], palette[3*c+1], palette[3*c], 0})
			}
		}
		s.put(area, y, s.line[:4*w])
		row, above = above, row
	}
	return nil
}

// predict undoes the gradient filter, which sends the difference to what the neighbors suggest.
func predict(row, above []byte) {
	for i := range row {
		var left, corner int
		if i >= 3 {
			left, corner = int(row[i-3]), int(above[i-3])
		}
		row[i] += byte(min(max(left+int(above[i])-corner, 0), 255))
	}
}

func (s *screen) paintJPEG(b []byte, area image.Rectangle) error {
	if err := baseline(b); err != nil {
		return err
	}
	c, err := jpeg.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return err
	}
	if c.Width != area.Dx() || c.Height != area.Dy() {
		return errRect
	}
	img, err := jpeg.Decode(bytes.NewReader(b))
	if err != nil {
		return err
	}
	for y := range area.Dy() {
		switch img := img.(type) {
		case *image.YCbCr:
			for x := range area.Dx() {
				i := img.COffset(x, y)
				r, g, b := color.YCbCrToRGB(img.Y[img.YOffset(x, y)], img.Cb[i], img.Cr[i])
				copy(s.line[4*x:4*x+4], []byte{b, g, r, 0})
			}
		case *image.Gray:
			for x := range area.Dx() {
				v := img.Pix[img.PixOffset(x, y)]
				copy(s.line[4*x:4*x+4], []byte{v, v, v, 0})
			}
		default:
			return fmt.Errorf("%w: %T", errRect, img)
		}
		s.put(area, y, s.line[:4*area.Dx()])
	}
	return nil
}

// baseline refuses a progressive JPEG, whose size says nothing about the time it takes to decode.
func baseline(b []byte) error {
	for i := 2; i+4 <= len(b) && b[i] == 0xff; i += 2 + int(binary.BigEndian.Uint16(b[i+2:])) {
		switch b[i+1] {
		case 0xc0, 0xc1:
			return nil
		case 0xc2:
			return errRect
		}
	}
	return errRect
}

func (s *screen) paintZRLE(r *bufio.Reader, area image.Rectangle) error {
	n, err := take(r, 4)
	if err != nil {
		return err
	}
	data, err := s.zrle.more(r, int64(binary.BigEndian.Uint32(n)))
	if err != nil {
		return err
	}
	const side = 64
	pixels := make([]byte, 4*side*side)
	for y := area.Min.Y; y < area.Max.Y; y += side {
		for x := area.Min.X; x < area.Max.X; x += side {
			t := image.Rect(x, y, x+side, y+side).Intersect(area)
			b := pixels[:4*t.Dx()*t.Dy()]
			if err := zrleTile(data, b, t.Dx()); err != nil {
				return err
			}
			for y := range t.Dy() {
				s.put(t, y, b[4*t.Dx()*y:4*t.Dx()*(y+1)])
			}
		}
	}
	return nil
}

// zrleTile fills pixels, of which w are in a row.
func zrleTile(r io.Reader, pixels []byte, w int) error {
	var one [1]byte
	next := func() (byte, error) {
		_, err := io.ReadFull(r, one[:])
		return one[0], err
	}
	kind, err := next()
	if err != nil {
		return err
	}
	const runs = 128
	colors := int(kind &^ runs)
	if kind == runs+1 || kind > 16 && kind < runs {
		return errRect
	}
	palette := make([]byte, 4*max(colors, 1))
	for i := range colors {
		if _, err := io.ReadFull(r, palette[4*i:4*i+3]); err != nil {
			return err
		}
	}
	switch {
	case kind == 0 || kind == runs:
	case kind == 1:
		for ; len(pixels) > 0; pixels = pixels[4:] {
			copy(pixels, palette)
		}
		return nil
	case kind < runs:
		bits := 4
		if colors <= 2 {
			bits = 1
		} else if colors <= 4 {
			bits = 2
		}
		row := make([]byte, (w*bits+7)/8)
		for ; len(pixels) > 0; pixels = pixels[4*w:] {
			if _, err := io.ReadFull(r, row); err != nil {
				return err
			}
			for x := range w {
				c := int(row[x*bits/8]>>(8-bits-x*bits%8)) & (1<<bits - 1)
				if c >= colors {
					return errRect
				}
				copy(pixels[4*x:4*x+4], palette[4*c:])
			}
		}
		return nil
	}
	color := make([]byte, 4)
	for len(pixels) > 0 {
		run := kind == runs
		if colors == 0 {
			if _, err := io.ReadFull(r, color[:3]); err != nil {
				return err
			}
		} else {
			i, err := next()
			if err != nil {
				return err
			}
			run = i&runs != 0
			if int(i&^runs) >= colors {
				return errRect
			}
			copy(color, palette[4*int(i&^runs):])
		}
		length := 1
		for more := run; more; {
			n, err := next()
			if err != nil {
				return err
			}
			if length += int(n); length > len(pixels)/4 {
				return errRect
			}
			more = n == 255
		}
		for range length {
			copy(pixels, color)
			pixels = pixels[4:]
		}
	}
	return nil
}
