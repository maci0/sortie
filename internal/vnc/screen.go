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
	maxPixels         = 1 << 25 // of a display
	maxCursor         = 1 << 20 // pixels
	maxPacked         = 64 << 20
	maxRetainedPacked = 1 << 20 // shrink idle zstream backing buffers above 1 MiB
	rectBatchBytes    = 64 << 10
)

// screen is the display that the messages of a server paint, in plainFormat.
type screen struct {
	tight      [4]zstream
	zrle       zstream
	zr         *bufio.Reader
	zrleBuf    [4 * 64 * 64]byte
	paletteBuf [3 * 256]byte
	tightRow   []byte
	tightAbove []byte
	jpegBuf    []byte
	line       []byte // of a rectangle
	batch      []byte // row batch for reduced lock churn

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
	if w < 0 || h < 0 || int64(w)*int64(h) > maxPixels {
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
	var head [12]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return false, area, err
	}
	at := func(i int) int { return int(binary.BigEndian.Uint16(head[i:])) }
	x, y, w, h := at(0), at(2), at(4), at(6)
	encoding := int32(binary.BigEndian.Uint32(head[8:]))
	if encoding < 0 {
		hcopy := make([]byte, len(head))
		copy(hcopy, head[:])
		return encoding == encLastRect, area, s.mark(r, hcopy, encoding, w, h)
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
		if w > 0 && h > 0 {
			rowBytes := 4 * w
			batchRows := min(h, max(1, rectBatchBytes/rowBytes))
			need := batchRows * rowBytes
			if len(s.batch) < need {
				s.batch = make([]byte, need)
			}
			for y := 0; y < h; y += batchRows {
				n := min(batchRows, h-y)
				buf := s.batch[:n*rowBytes]
				if _, err := io.ReadFull(r, buf); err != nil {
					return false, area, err
				}
				s.mu.Lock()
				for dy := range n {
					copy(s.row(area, y+dy), buf[dy*rowBytes:(dy+1)*rowBytes])
				}
				s.mu.Unlock()
			}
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
		if int64(w)*int64(h) > maxCursor {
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
	var b [4]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return err
	}
	from := area.Sub(area.Min).Add(image.Pt(int(binary.BigEndian.Uint16(b[:])), int(binary.BigEndian.Uint16(b[2:]))))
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
	fresh  bool      // true after reset; next more() calls Reset instead of allocating a new reader
}

// shrink releases oversized backing memory once a rectangle has drained z.packed.
func (z *zstream) shrink() {
	if z.packed.Cap() <= maxRetainedPacked {
		return
	}
	if z.packed.Len() == 0 {
		z.packed = bytes.Buffer{}
		return
	}
	if z.packed.Len() <= 1<<10 {
		z.packed = *bytes.NewBuffer(bytes.Clone(z.packed.Bytes()))
	}
}

func (z *zstream) close() {
	if z.packed.Cap() > maxRetainedPacked {
		z.packed = bytes.Buffer{}
	} else {
		z.packed.Reset()
	}
	z.fresh = true
}

// more returns the stream with the next n bytes of r.
func (z *zstream) more(r *bufio.Reader, n int64) (io.Reader, error) {
	if z.packed.Len() > 1<<10 || n > maxPacked { // only the end of a block can be left
		return nil, errRect
	}
	if n > 0 {
		z.packed.Grow(int(min(n, maxRetainedPacked)))
	}
	if n <= maxRetainedPacked {
		dst := z.packed.AvailableBuffer()[:n]
		if _, err := io.ReadFull(r, dst); err != nil {
			return nil, err
		}
		_, _ = z.packed.Write(dst)
	} else if _, err := io.CopyN(&z.packed, r, n); err != nil {
		return nil, err
	}
	if z.plain == nil {
		plain, err := zlib.NewReader(&z.packed)
		if err != nil {
			return nil, err
		}
		z.plain = plain
		z.fresh = false
	} else if z.fresh {
		if err := z.plain.(zlib.Resetter).Reset(&z.packed, nil); err != nil {
			return nil, err
		}
		z.fresh = false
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

func (s *screen) takeJPEG(r io.Reader, n int64) ([]byte, error) {
	if n <= maxRetainedPacked {
		if cap(s.jpegBuf) < int(n) {
			s.jpegBuf = make([]byte, n)
		}
		b := s.jpegBuf[:n]
		_, err := io.ReadFull(r, b)
		return b, err
	}
	return take(r, n)
}

func (s *screen) paintTight(r *bufio.Reader, area image.Rectangle) error {
	control, err := r.ReadByte()
	if err != nil {
		return err
	}
	for i := range s.tight {
		if control&(1<<i) != 0 {
			s.tight[i].close()
		}
	}
	w, h := area.Dx(), area.Dy()
	switch kind := control >> 4; {
	case kind == 8: // one color
		var c [3]byte
		if _, err := io.ReadFull(r, c[:]); err != nil {
			return err
		}
		b0, g0, r0 := c[2], c[1], c[0]
		for x := range w {
			p := 4 * x
			s.line[p], s.line[p+1], s.line[p+2], s.line[p+3] = b0, g0, r0, 0
		}
		s.mu.Lock()
		for y := range h {
			copy(s.row(area, y), s.line[:4*w])
		}
		s.mu.Unlock()
		return nil
	case kind == 9:
		n, err := compact(r)
		if err != nil {
			return err
		}
		b, err := s.takeJPEG(r, n)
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
		palette = s.paletteBuf[:3*(int(n)+1)]
		if _, err := io.ReadFull(r, palette); err != nil {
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
		zs := &s.tight[control>>4&3]
		defer zs.shrink()
		if data, err = zs.more(r, n); err != nil {
			return err
		}
	}
	if w == 0 || h == 0 {
		return nil
	}
	rowBytes := 4 * w
	batchRows := min(h, max(1, rectBatchBytes/rowBytes))
	need := batchRows * rowBytes
	if len(s.batch) < need {
		s.batch = make([]byte, need)
	}
	batchInNeed := batchRows * size
	if cap(s.tightRow) < batchInNeed {
		s.tightRow = make([]byte, batchInNeed)
	}
	var above []byte
	if filter == gradient {
		if cap(s.tightAbove) < size {
			s.tightAbove = make([]byte, size)
		}
		above = s.tightAbove[:size]
		clear(above)
	}
	var pal32 [256]uint32
	palLen := len(palette) / 3
	if filter == colors {
		for i := range palLen {
			q := 3 * i
			b := [4]byte{palette[q+2], palette[q+1], palette[q], 0}
			pal32[i] = binary.NativeEndian.Uint32(b[:])
		}
	}
	for y := 0; y < h; y += batchRows {
		n := min(batchRows, h-y)
		in := s.tightRow[:n*size]
		if _, err := io.ReadFull(data, in); err != nil {
			return err
		}
		for dy := range n {
			row := in[dy*size : (dy+1)*size]
			if filter == gradient {
				predict(row, above)
				above = row
			}
			dst := s.batch[dy*rowBytes : (dy+1)*rowBytes]
			switch {
			case filter != colors:
				for x := range w {
					p, q := 4*x, 3*x
					dst[p], dst[p+1], dst[p+2], dst[p+3] = row[q+2], row[q+1], row[q], 0
				}
			case palLen == 2:
				p0, p1 := pal32[0], pal32[1]
				for x := range w {
					if row[x>>3]>>(7-(x&7))&1 != 0 {
						binary.NativeEndian.PutUint32(dst[4*x:], p1)
					} else {
						binary.NativeEndian.PutUint32(dst[4*x:], p0)
					}
				}
			case palLen == 256:
				for x := range w {
					binary.NativeEndian.PutUint32(dst[4*x:], pal32[row[x]])
				}
			default:
				for x := range w {
					idx := int(row[x])
					if idx >= palLen {
						return errRect
					}
					binary.NativeEndian.PutUint32(dst[4*x:], pal32[idx])
				}
			}
		}
		s.mu.Lock()
		for dy := range n {
			copy(s.row(area, y+dy), s.batch[dy*rowBytes:(dy+1)*rowBytes])
		}
		s.mu.Unlock()
		if filter == gradient && y+batchRows < h {
			copy(s.tightAbove[:size], above)
			above = s.tightAbove[:size]
		}
	}
	return nil
}

// predict undoes the gradient filter, which sends the difference to what the neighbors suggest.
func predict(row, above []byte) {
	n := len(row)
	if n == 0 {
		return
	}
	_ = above[n-1]
	head := min(n, 3)
	for i := range head {
		row[i] += above[i]
	}
	for i := 3; i < n; i++ {
		p := int(row[i-3]) + int(above[i]) - int(above[i-3])
		if p < 0 {
			p = 0
		} else if p > 255 {
			p = 255
		}
		row[i] += byte(p)
	}
}

// ycbcrChroma returns the BT.601 fixed-point chroma offsets matching
// image/color.YCbCrToRGB.
func ycbcrChroma(cb, cr uint8) (rOff, gOff, bOff int32) {
	cb1 := int32(cb) - 128
	cr1 := int32(cr) - 128
	return 91881 * cr1, -22554*cb1 - 46802*cr1, 116130 * cb1
}

// ycbcrToBGRA converts Y plus precomputed chroma offsets into little-endian
// BGRX byte order (b, g, r, 0), bit-identical to image/color.YCbCrToRGB.
func ycbcrToBGRA(y uint8, rOff, gOff, bOff int32) uint32 {
	yy1 := int32(y) * 0x10101
	r := yy1 + rOff
	if uint32(r)&0xff000000 == 0 {
		r >>= 16
	} else {
		r = ^(r >> 31)
	}
	g := yy1 + gOff
	if uint32(g)&0xff000000 == 0 {
		g >>= 16
	} else {
		g = ^(g >> 31)
	}
	b := yy1 + bOff
	if uint32(b)&0xff000000 == 0 {
		b >>= 16
	} else {
		b = ^(b >> 31)
	}
	return uint32(uint8(b)) | uint32(uint8(g))<<8 | uint32(uint8(r))<<16
}

func (s *screen) paintJPEG(b []byte, area image.Rectangle) error {
	w, h, err := baseline(b)
	if err != nil {
		return err
	}
	if w != area.Dx() || h != area.Dy() {
		return errRect
	}
	var br bytes.Reader
	br.Reset(b)
	img, err := jpeg.Decode(&br)
	if err != nil {
		return err
	}
	if img.Bounds() != image.Rect(0, 0, w, h) {
		return errRect
	}
	switch img := img.(type) {
	case *image.YCbCr:
		s.mu.Lock()
		if img.SubsampleRatio == image.YCbCrSubsampleRatio420 && img.Rect.Min.X == 0 && img.Rect.Min.Y == 0 {
			if w > 0 && h > 0 {
				cw := (w + 1) >> 1
				pairs := w >> 1
				for y := 0; y < h; y += 2 {
					co := (y >> 1) * img.CStride
					cbRow := img.Cb[co : co+cw]
					crRow := img.Cr[co : co+cw]
					yRow0 := img.Y[y*img.YStride : y*img.YStride+w]
					dst0 := s.row(area, y)
					_ = dst0[4*w-1]
					_ = crRow[cw-1]
					if y+1 < h {
						yRow1 := img.Y[(y+1)*img.YStride : (y+1)*img.YStride+w]
						dst1 := s.row(area, y+1)
						_ = dst1[4*w-1]
						for cx := range pairs {
							rOff, gOff, bOff := ycbcrChroma(cbRow[cx], crRow[cx])
							x := cx << 1
							p := x << 2
							binary.LittleEndian.PutUint32(dst0[p:], ycbcrToBGRA(yRow0[x], rOff, gOff, bOff))
							binary.LittleEndian.PutUint32(dst0[p+4:], ycbcrToBGRA(yRow0[x+1], rOff, gOff, bOff))
							binary.LittleEndian.PutUint32(dst1[p:], ycbcrToBGRA(yRow1[x], rOff, gOff, bOff))
							binary.LittleEndian.PutUint32(dst1[p+4:], ycbcrToBGRA(yRow1[x+1], rOff, gOff, bOff))
						}
						if w&1 != 0 {
							rOff, gOff, bOff := ycbcrChroma(cbRow[pairs], crRow[pairs])
							x := w - 1
							p := x << 2
							binary.LittleEndian.PutUint32(dst0[p:], ycbcrToBGRA(yRow0[x], rOff, gOff, bOff))
							binary.LittleEndian.PutUint32(dst1[p:], ycbcrToBGRA(yRow1[x], rOff, gOff, bOff))
						}
					} else {
						for cx := range pairs {
							rOff, gOff, bOff := ycbcrChroma(cbRow[cx], crRow[cx])
							x := cx << 1
							p := x << 2
							binary.LittleEndian.PutUint32(dst0[p:], ycbcrToBGRA(yRow0[x], rOff, gOff, bOff))
							binary.LittleEndian.PutUint32(dst0[p+4:], ycbcrToBGRA(yRow0[x+1], rOff, gOff, bOff))
						}
						if w&1 != 0 {
							rOff, gOff, bOff := ycbcrChroma(cbRow[pairs], crRow[pairs])
							x := w - 1
							p := x << 2
							binary.LittleEndian.PutUint32(dst0[p:], ycbcrToBGRA(yRow0[x], rOff, gOff, bOff))
						}
					}
				}
			}
		} else {
			for y := range h {
				dst := s.row(area, y)
				for x := range w {
					i := img.COffset(x, y)
					r, g, b := color.YCbCrToRGB(img.Y[img.YOffset(x, y)], img.Cb[i], img.Cr[i])
					p := 4 * x
					dst[p], dst[p+1], dst[p+2], dst[p+3] = b, g, r, 0
				}
			}
		}
		s.mu.Unlock()
	case *image.Gray:
		s.mu.Lock()
		for y := range h {
			dst := s.row(area, y)
			for x := range w {
				v := img.Pix[img.PixOffset(x, y)]
				p := 4 * x
				dst[p], dst[p+1], dst[p+2], dst[p+3] = v, v, v, 0
			}
		}
		s.mu.Unlock()
	default:
		return fmt.Errorf("%w: %T", errRect, img)
	}
	return nil
}

// baseline refuses a progressive JPEG, whose size says nothing about the time it takes to decode,
// and extracts the frame width and height from SOF0/SOF1.
func baseline(b []byte) (w, h int, err error) {
	if len(b) < 2 || b[0] != 0xff || b[1] != 0xd8 {
		return 0, 0, errRect
	}
	for i := 2; i < len(b); {
		if b[i] != 0xff {
			return 0, 0, errRect
		}
		for i < len(b) && b[i] == 0xff {
			i++
		}
		if i >= len(b) {
			return 0, 0, errRect
		}
		marker := b[i]
		i++
		if marker == 0x00 {
			return 0, 0, errRect
		}
		if marker == 0x01 || (marker >= 0xd0 && marker <= 0xd8) {
			continue
		}
		if marker == 0xd9 || marker == 0xda {
			return 0, 0, errRect
		}
		if i+2 > len(b) {
			return 0, 0, errRect
		}
		segLen := int(binary.BigEndian.Uint16(b[i:]))
		if segLen < 2 || i+segLen > len(b) {
			return 0, 0, errRect
		}
		switch marker {
		case 0xc0, 0xc1:
			if segLen < 8 {
				return 0, 0, errRect
			}
			return int(binary.BigEndian.Uint16(b[i+5:])), int(binary.BigEndian.Uint16(b[i+3:])), nil
		case 0xc2, 0xc3, 0xc5, 0xc6, 0xc7, 0xc9, 0xca, 0xcb, 0xcd, 0xce, 0xcf:
			return 0, 0, errRect
		}
		i += segLen
	}
	return 0, 0, errRect
}

func (s *screen) paintZRLE(r *bufio.Reader, area image.Rectangle) error {
	var n [4]byte
	if _, err := io.ReadFull(r, n[:]); err != nil {
		return err
	}
	defer s.zrle.shrink()
	data, err := s.zrle.more(r, int64(binary.BigEndian.Uint32(n[:])))
	if err != nil {
		return err
	}
	if s.zr == nil {
		s.zr = bufio.NewReaderSize(data, 4096)
	} else {
		s.zr.Reset(data)
	}
	const side = 64
	for y := area.Min.Y; y < area.Max.Y; y += side {
		for x := area.Min.X; x < area.Max.X; x += side {
			t := image.Rect(x, y, x+side, y+side).Intersect(area)
			tw, th := t.Dx(), t.Dy()
			b := s.zrleBuf[:4*tw*th]
			if err := zrleTile(s.zr, b, tw); err != nil {
				return err
			}
			s.mu.Lock()
			for ty := range th {
				copy(s.row(t, ty), b[4*tw*ty:4*tw*(ty+1)])
			}
			s.mu.Unlock()
		}
	}
	return nil
}

// zrleTile fills pixels, of which w are in a row.
func zrleTile(r *bufio.Reader, pixels []byte, w int) error {
	kind, err := r.ReadByte()
	if err != nil {
		return err
	}
	const runs = 128
	colors := int(kind &^ runs)
	if kind == runs+1 || kind > 16 && kind < runs {
		return errRect
	}
	var palette [4 * 128]byte
	for i := range colors {
		if _, err := io.ReadFull(r, palette[4*i:4*i+3]); err != nil {
			return err
		}
	}
	switch {
	case kind == 0 || kind == runs:
	case kind == 1:
		b0, g0, r0 := palette[0], palette[1], palette[2]
		for ; len(pixels) > 0; pixels = pixels[4:] {
			pixels[0], pixels[1], pixels[2], pixels[3] = b0, g0, r0, 0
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
		mask := (1 << bits) - 1
		for ; len(pixels) > 0; pixels = pixels[4*w:] {
			if _, err := io.ReadFull(r, row); err != nil {
				return err
			}
			for x := range w {
				c := int(row[x*bits/8]>>(8-bits-x*bits%8)) & mask
				if c >= colors {
					return errRect
				}
				p, q := 4*x, 4*c
				pixels[p], pixels[p+1], pixels[p+2], pixels[p+3] = palette[q], palette[q+1], palette[q+2], 0
			}
		}
		return nil
	}
	var col [4]byte
	for len(pixels) > 0 {
		run := kind == runs
		if colors == 0 {
			if _, err := io.ReadFull(r, col[:3]); err != nil {
				return err
			}
		} else {
			i, err := r.ReadByte()
			if err != nil {
				return err
			}
			run = i&runs != 0
			idx := int(i &^ runs)
			if idx >= colors {
				return errRect
			}
			q := 4 * idx
			col[0], col[1], col[2], col[3] = palette[q], palette[q+1], palette[q+2], 0
		}
		length := 1
		for more := run; more; {
			n, err := r.ReadByte()
			if err != nil {
				return err
			}
			if length += int(n); length > len(pixels)/4 {
				return errRect
			}
			more = n == 255
		}
		b0, g0, r0 := col[0], col[1], col[2]
		for range length {
			pixels[0], pixels[1], pixels[2], pixels[3] = b0, g0, r0, 0
			pixels = pixels[4:]
		}
	}
	return nil
}
