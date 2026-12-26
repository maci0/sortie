package vnc

import (
	"encoding/binary"
	"errors"
	"image"
	"net"
	"slices"
)

// tile is the width and height of the areas for which viewer notes changes.
const tile = 64

// virt-manager may redraw its window whenever gtk-vnc finds nothing to read and after each rectangle, and needs up to
// 250 ms for that. So the pixels follow a request at once, in pieces, and faster than gtk-vnc reads.
const (
	piece      = 128 << 10
	sendBuffer = 8 << 20 // for a picture of 1920x1080; the system may allow less
)

// plainFormat is blue, green, red and an unused byte, the pixel format of screen, of gtk-vnc and of most servers.
var plainFormat = [16]byte{32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0}

// viewer gets the display in plain pixels, whenever it asks and something has changed. The mu of screen guards what
// follows buffer.
type viewer struct {
	conn          net.Conn
	wake          chan struct{} // there may be something to send
	buffer        []byte        // of send
	format        [16]byte
	known         map[int32]bool // encodings
	width, height int            // as the viewer knows it
	asked         bool
	fresh         bool             // it has no pixels yet
	changed       []bool           // tiles of the screen, row by row
	news          map[int32][]byte // rectangles without pixels
	once          []byte           // messages
}

func newViewer(conn net.Conn, w, h int) *viewer {
	return &viewer{conn: conn, wake: make(chan struct{}, 1), format: plainFormat, width: w, height: h, fresh: true, news: map[int32][]byte{}}
}

func tiles(pixels int) int { return (pixels + tile - 1) / tile }

func (v *viewer) call() {
	select {
	case v.wake <- struct{}{}:
	default:
	}
}

// attach tells whether v will get the display.
func (s *screen) attach(v *viewer) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return false
	}
	s.viewer = v
	s.touch(image.Rect(0, 0, s.width, s.height))
	return true
}

func (s *screen) detach(v *viewer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.viewer = nil
	close(v.wake)
}

// end closes the viewer and refuses others.
func (s *screen) end() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ended = true
	if s.viewer != nil {
		s.viewer.conn.Close()
	}
}

// show sends v what it asks for until detach.
func (s *screen) show(v *viewer) {
	if c, ok := v.conn.(interface{ SetWriteBuffer(int) error }); ok {
		_ = c.SetWriteBuffer(sendBuffer) // only makes it faster
	}
	for range v.wake {
		if err := s.send(v); err != nil {
			v.conn.Close()
			for range v.wake { // until detach
			}
			return
		}
	}
}

// send sends v what it has to get now.
func (s *screen) send(v *viewer) error {
	s.mu.Lock()
	format := v.format
	b, areas, err := s.next(v, v.buffer[:0])
	s.mu.Unlock()
	if err != nil {
		return err
	}
	for _, a := range areas {
		for _, n := range []int{a.Min.X, a.Min.Y, a.Dx(), a.Dy(), encRaw >> 16, encRaw} {
			b = binary.BigEndian.AppendUint16(b, uint16(n))
		}
		rows := max(1, piece/(4*a.Dx()))
		for y := a.Min.Y; y < a.Max.Y; y += rows {
			s.mu.Lock()
			b = s.appendRows(b, format, image.Rect(a.Min.X, y, a.Max.X, min(y+rows, a.Max.Y)))
			s.mu.Unlock()
			if len(b) >= piece {
				if _, err := v.conn.Write(b); err != nil {
					return err
				}
				b = b[:0]
			}
		}
	}
	v.buffer = b
	if len(b) > 0 {
		_, err = v.conn.Write(b)
	}
	return err
}

var errSize = errors.New("the viewer cannot change the size of its display")

// next appends what v has to get now to b, except the areas that it returns, which have to follow. The caller holds
// s.mu.
func (s *screen) next(v *viewer, b []byte) ([]byte, []image.Rectangle, error) {
	b = append(b, v.once...)
	v.once = nil
	if !v.asked {
		return b, nil, nil
	}
	resized := v.news[encExtendedSize] != nil || v.news[encDesktopSize] != nil
	if !resized && (v.width != s.width || v.height != s.height) {
		return nil, nil, errSize
	}
	areas := v.areas(s.width, s.height)
	if len(areas)+len(v.news) == 0 {
		return b, nil, nil
	}
	if all := image.Rect(0, 0, s.width, s.height); v.fresh && len(areas) > 0 && len(areas) == tiles(s.height) && areas[0].Dx() == s.width {
		areas = []image.Rectangle{all} // so that the first redraw shows everything
	}
	v.fresh = v.fresh && len(areas) == 0
	v.asked, v.width, v.height = false, s.width, s.height
	b = binary.BigEndian.AppendUint16(append(b, 0, 0), uint16(len(areas)+len(v.news)))
	for _, e := range []int32{encExtendedSize, encDesktopSize} { // the others fit only then
		b = append(b, v.news[e]...)
		delete(v.news, e)
	}
	for e, rect := range v.news {
		if e == encCursor {
			pixels := 12 + 4*int(binary.BigEndian.Uint16(rect[4:]))*int(binary.BigEndian.Uint16(rect[6:]))
			b = appendPixels(append(b, rect[:12]...), v.format, rect[12:pixels])
			rect = rect[pixels:]
		}
		b = append(b, rect...)
	}
	clear(v.news)
	return b, areas, nil
}

// appendRows appends the pixels of area, black where the display has got smaller since next. The caller holds s.mu.
func (s *screen) appendRows(b []byte, format [16]byte, area image.Rectangle) []byte {
	if !area.In(image.Rect(0, 0, s.width, s.height)) { // the new display follows
		return append(b, make([]byte, area.Dx()*area.Dy()*int(format[0]/8))...)
	}
	for y := range area.Dy() {
		b = appendPixels(b, format, s.row(area, y))
	}
	return b
}

// areas returns and forgets the changed tiles. It joins those in a row, but no rows: gtk-vnc takes 1920x1200 pixels in
// 8 ms this way, and in 45 ms as one rectangle.
func (v *viewer) areas(w, h int) []image.Rectangle {
	if v.changed == nil {
		return nil
	}
	var all []image.Rectangle
	columns := tiles(w)
	for y := range tiles(h) {
		row := v.changed[y*columns : (y+1)*columns]
		for x := 0; x < columns; x++ {
			if !row[x] {
				continue
			}
			a := image.Rect(x*tile, y*tile, w, min((y+1)*tile, h))
			if n := slices.Index(row[x:], false); n >= 0 {
				x += n
				a.Max.X = x * tile
			} else {
				x = columns
			}
			all = append(all, a)
		}
		clear(row)
	}
	return all
}

// touch notes that area has changed. The caller holds s.mu.
func (s *screen) touch(area image.Rectangle) {
	v := s.viewer
	if v == nil || !s.painted || area.Empty() {
		return
	}
	columns := tiles(s.width)
	if v.changed == nil {
		v.changed = make([]bool, columns*tiles(s.height))
	}
	for y := area.Min.Y / tile; y < tiles(area.Max.Y); y++ {
		for x := area.Min.X / tile; x < tiles(area.Max.X); x++ {
			v.changed[y*columns+x] = true
		}
	}
	v.call()
}

// ask notes that v wants to know what has changed, or the whole display.
func (s *screen) ask(v *viewer, all bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v.asked = true
	if all {
		s.touch(image.Rect(0, 0, s.width, s.height))
	}
	v.call()
}

func (s *screen) setFormat(v *viewer, format [16]byte) error {
	bits, colors := format[0], format[3] != 0
	if bits != 8 && bits != 16 && bits != 32 || !colors || format[10] >= bits || format[11] >= bits || format[12] >= bits {
		return errors.New("unknown pixel format")
	}
	copy(format[13:], plainFormat[13:])
	s.mu.Lock()
	defer s.mu.Unlock()
	v.format = format
	return nil
}

func (s *screen) setEncodings(v *viewer, known map[int32]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for e, mark := range s.marks {
		if known[e] && !v.known[e] {
			v.news[e] = mark
		}
	}
	if s.clipboard != nil && known[encClipboard] && !v.known[encClipboard] {
		v.once = append(v.once, s.clipboard...)
	}
	v.known = known
	v.call()
}

// tell passes a message to the viewer, unless that takes none. An extended one is for a viewer with encClipboard.
func (s *screen) tell(message []byte, extended bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.viewer
	if v == nil || extended && !v.known[encClipboard] || len(v.once)+len(message) > 2*maxText {
		return
	}
	v.once = append(v.once, message...)
	v.call()
}

// setClipboard keeps the message by which the server says what its clipboard can do.
func (s *screen) setClipboard(message []byte) {
	s.mu.Lock()
	s.clipboard = message
	s.mu.Unlock()
	s.tell(message, true)
}

// note keeps a rectangle without pixels for every viewer, unless mark is nil. news is for the one there is now. The
// caller holds s.mu.
func (s *screen) note(encoding int32, mark, news []byte) {
	if mark != nil {
		s.marks[encoding] = mark
		for _, pair := range [][2]int32{{encCursor, encAlphaCursor}, {encDesktopSize, encExtendedSize}} {
			if i := slices.Index(pair[:], encoding); i >= 0 {
				delete(s.marks, pair[1-i])
			}
		}
	}
	if v := s.viewer; v != nil && v.known[encoding] {
		v.news[encoding] = news
		v.call()
	}
}

// appendPixels converts pixels of plainFormat.
func appendPixels(b []byte, format [16]byte, pixels []byte) []byte {
	if format == plainFormat {
		return append(b, pixels...)
	}
	big := format[2] != 0
	bits := format[0]
	rMax := uint32(binary.BigEndian.Uint16(format[4:]))
	gMax := uint32(binary.BigEndian.Uint16(format[6:]))
	bMax := uint32(binary.BigEndian.Uint16(format[8:]))
	rShift, gShift, bShift := format[10], format[11], format[12]
	if bits == 32 && !big && rMax == 255 && gMax == 255 && bMax == 255 && rShift == 16 && gShift == 8 && bShift == 0 {
		return append(b, pixels[:len(pixels)&^3]...)
	}
	b = slices.Grow(b, len(pixels)/4*int(bits/8))
	switch {
	case bits == 8:
		for ; len(pixels) >= 4; pixels = pixels[4:] {
			p := (uint32(pixels[2])*rMax+127)/255<<rShift |
				(uint32(pixels[1])*gMax+127)/255<<gShift |
				(uint32(pixels[0])*bMax+127)/255<<bShift
			b = append(b, byte(p))
		}
	case bits == 16 && big:
		for ; len(pixels) >= 4; pixels = pixels[4:] {
			p := (uint32(pixels[2])*rMax+127)/255<<rShift |
				(uint32(pixels[1])*gMax+127)/255<<gShift |
				(uint32(pixels[0])*bMax+127)/255<<bShift
			b = binary.BigEndian.AppendUint16(b, uint16(p))
		}
	case bits == 16:
		for ; len(pixels) >= 4; pixels = pixels[4:] {
			p := (uint32(pixels[2])*rMax+127)/255<<rShift |
				(uint32(pixels[1])*gMax+127)/255<<gShift |
				(uint32(pixels[0])*bMax+127)/255<<bShift
			b = binary.LittleEndian.AppendUint16(b, uint16(p))
		}
	case big:
		for ; len(pixels) >= 4; pixels = pixels[4:] {
			p := (uint32(pixels[2])*rMax+127)/255<<rShift |
				(uint32(pixels[1])*gMax+127)/255<<gShift |
				(uint32(pixels[0])*bMax+127)/255<<bShift
			b = binary.BigEndian.AppendUint32(b, p)
		}
	default:
		for ; len(pixels) >= 4; pixels = pixels[4:] {
			p := (uint32(pixels[2])*rMax+127)/255<<rShift |
				(uint32(pixels[1])*gMax+127)/255<<gShift |
				(uint32(pixels[0])*bMax+127)/255<<bShift
			b = binary.LittleEndian.AppendUint32(b, p)
		}
	}
	return b
}
