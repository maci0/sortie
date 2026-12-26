package vnc

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"math/rand/v2"
	"testing"
)

// painter is a VNC server that draws at random, sends that in every encoding, and knows how it looks.
type painter struct {
	*rand.Rand
	*screen
	streams [5]struct { // those of Tight and that of ZRLE
		out bytes.Buffer
		z   *zlib.Writer
	}
}

func newPainter(t testing.TB, seed uint64, w, h int) *painter {
	t.Helper()
	s, err := newScreen(w, h)
	if err != nil {
		t.Fatal(err)
	}
	return &painter{Rand: rand.New(rand.NewPCG(seed, 1)), screen: s}
}

func (p *painter) pack(stream int, b []byte) []byte {
	s := &p.streams[stream]
	s.out.Reset()
	if s.z == nil {
		s.z = zlib.NewWriter(&s.out)
	}
	_, _ = s.z.Write(b)
	_ = s.z.Flush()
	return s.out.Bytes()
}

func length(n int) []byte {
	switch {
	case n < 1<<7:
		return []byte{byte(n)}
	case n < 1<<14:
		return []byte{byte(n) | 0x80, byte(n >> 7)}
	}
	return []byte{byte(n) | 0x80, byte(n>>7) | 0x80, byte(n >> 14)}
}

func (p *painter) tightData(stream int, b []byte) []byte {
	if len(b) < 12 {
		return b
	}
	b = p.pack(stream, b)
	return append(length(len(b)), b...)
}

// draw paints area with a number of colors, or with any if that is 0, and returns which color each pixel has.
func (p *painter) draw(area image.Rectangle, colors int) (palette [][3]byte, pixels []int) {
	for range max(colors, 9) {
		palette = append(palette, [3]byte{byte(p.IntN(256)), byte(p.IntN(256)), byte(p.IntN(256))})
	}
	n := len(palette)
	if colors > 0 {
		n = colors
	}
	last := 0
	for y := range area.Dy() {
		row := p.row(area, y)
		for x := range area.Dx() {
			if p.IntN(5) == 0 {
				last = p.IntN(n)
			}
			c := palette[last]
			pixels = append(pixels, last)
			copy(row[4*x:], []byte{c[2], c[1], c[0], 0})
		}
	}
	return palette[:n], pixels
}

func (p *painter) rgb(area image.Rectangle, gradient bool) []byte {
	var out, above []byte
	for y := range area.Dy() {
		var row []byte
		for b := p.row(area, y); len(b) > 0; b = b[4:] {
			row = append(row, b[2], b[1], b[0])
		}
		if !gradient {
			out = append(out, row...)
			continue
		}
		if above == nil {
			above = make([]byte, len(row))
		}
		for i := range row {
			left, corner := 0, 0
			if i >= 3 {
				left, corner = int(row[i-3]), int(above[i-3])
			}
			out = append(out, row[i]-byte(min(max(left+int(above[i])-corner, 0), 255)))
		}
		above = row
	}
	return out
}

// rect returns a rectangle that paints what it draws.
func (p *painter) rect() []byte {
	w, h := 1+p.IntN(p.width), 1+p.IntN(min(p.height, 90))
	area := image.Rect(0, 0, w, h).Add(image.Pt(p.IntN(p.width-w+1), p.IntN(p.height-h+1)))
	at := func(encoding int32, data ...any) []byte {
		return rect(uint16(area.Min.X), uint16(area.Min.Y), uint16(w), uint16(h), encoding, data...)
	}
	kind, stream := p.IntN(12), p.IntN(4)
	control := byte(stream << 4)
	if kind > 3 && p.IntN(9) == 0 {
		reset := p.IntN(4)
		control |= 1 << reset
		p.streams[reset].z = nil
	}
	switch kind {
	case 0:
		p.draw(area, 0)
		var b []byte
		for y := range h {
			b = append(b, p.row(area, y)...)
		}
		return at(encRaw, b)
	case 1:
		from := area.Sub(area.Min).Add(image.Pt(p.IntN(p.width-w+1), p.IntN(p.height-h+1)))
		old := bytes.Clone(p.pixels)
		for y := range h {
			start := 4 * ((from.Min.Y+y)*p.width + from.Min.X)
			copy(p.row(area, y), old[start:start+4*w])
		}
		return at(encCopyRect, uint16(from.Min.X), uint16(from.Min.Y))
	case 2, 3:
		b := p.zrle(area)
		return at(encZRLE, uint32(len(b)), b)
	case 4:
		palette, _ := p.draw(area, 1)
		return at(encTight, 0x80|control&15, palette)
	case 5, 6:
		palette, pixels := p.draw(area, 2)
		bits := make([]byte, (w+7)/8*h)
		for i, c := range pixels {
			bits[i/w*((w+7)/8)+i%w/8] |= byte(c << (7 - i%w%8))
		}
		return at(encTight, 0x40|control, uint8(1), uint8(1), palette, p.tightData(stream, bits))
	case 7, 8:
		palette, pixels := p.draw(area, 3+p.IntN(254))
		b := make([]byte, len(pixels))
		for i, c := range pixels {
			b[i] = byte(c)
		}
		return at(encTight, 0x40|control, uint8(1), uint8(len(palette)-1), palette, p.tightData(stream, b))
	case 9:
		p.draw(area, 0)
		return at(encTight, 0x40|control, uint8(2), p.tightData(stream, p.rgb(area, true)))
	case 10:
		p.draw(area, 0)
		return at(encTight, 0x40|control, uint8(0), p.tightData(stream, p.rgb(area, false)))
	}
	p.draw(area, 0)
	return at(encTight, control, p.tightData(stream, p.rgb(area, false)))
}

func (p *painter) zrle(area image.Rectangle) []byte {
	var out []byte
	for y := area.Min.Y; y < area.Max.Y; y += 64 {
		for x := area.Min.X; x < area.Max.X; x += 64 {
			t := image.Rect(x, y, x+64, y+64).Intersect(area)
			kind := []int{0, 1, 2, 3, 4, 5, 16, 128, 130, 131, 255}[p.IntN(11)]
			colors := kind &^ 128
			palette, pixels := p.draw(t, colors)
			bgr := func(c int) []byte { return []byte{palette[c][2], palette[c][1], palette[c][0]} }
			out = append(out, byte(kind))
			for c := range colors {
				out = append(out, bgr(c)...)
			}
			switch {
			case kind == 0:
				for _, c := range pixels {
					out = append(out, bgr(c)...)
				}
			case kind == 1:
			case kind < 128:
				bits := map[int]int{2: 1, 3: 2, 4: 2, 5: 4, 16: 4}[kind]
				for ; len(pixels) > 0; pixels = pixels[t.Dx():] {
					row := make([]byte, (t.Dx()*bits+7)/8)
					for i, c := range pixels[:t.Dx()] {
						row[i*bits/8] |= byte(c << (8 - bits - i*bits%8))
					}
					out = append(out, row...)
				}
			default:
				for len(pixels) > 0 {
					n := 1
					for n < len(pixels) && pixels[n] == pixels[0] {
						n++
					}
					switch {
					case kind == 128:
						out = append(out, bgr(pixels[0])...)
					case n == 1:
						out = append(out, byte(pixels[0]))
					default:
						out = append(out, byte(pixels[0])|128)
					}
					if kind == 128 || n > 1 {
						out = append(append(out, bytes.Repeat([]byte{255}, (n-1)/255)...), byte((n-1)%255))
					}
					pixels = pixels[n:]
				}
			}
		}
	}
	return p.pack(4, out)
}

func TestPaint(t *testing.T) {
	for seed := range uint64(40) {
		p := newPainter(t, seed, 300, 200)
		s, err := newScreen(300, 200)
		if err != nil {
			t.Fatal(err)
		}
		for i := range 40 {
			b := p.rect()
			r := bufio.NewReader(bytes.NewReader(b))
			if _, _, err := s.rect(r); err != nil || r.Buffered() > 0 {
				t.Fatalf("seed %d, rectangle %d, encoding %d: %v, %d bytes left", seed, i, int32(binary.BigEndian.Uint32(b[8:])), err, r.Buffered())
			}
			if !bytes.Equal(s.pixels, p.pixels) {
				t.Fatalf("seed %d, rectangle %d, encoding %d, control %x: another picture", seed, i, int32(binary.BigEndian.Uint32(b[8:])), b[12])
			}
		}
	}
}

func paint(s *screen, b []byte) error {
	_, _, err := s.rect(bufio.NewReader(bytes.NewReader(b)))
	return err
}

func jpegRect(w, h int, img image.Image) []byte {
	var b bytes.Buffer
	_ = jpeg.Encode(&b, img, nil)
	return rect(0, 0, uint16(w), uint16(h), encTight, uint8(0x90), length(b.Len()), b.Bytes())
}

func TestPaintJPEG(t *testing.T) {
	img := image.NewYCbCr(image.Rect(0, 0, 16, 16), image.YCbCrSubsampleRatio420)
	gray := image.NewGray(img.Rect)
	y, cb, cr := color.RGBToYCbCr(200, 100, 50)
	for i := range img.Y {
		img.Y[i], gray.Pix[i] = y, 77
	}
	for i := range img.Cb {
		img.Cb[i], img.Cr[i] = cb, cr
	}
	s, err := newScreen(20, 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		img     image.Image
		r, g, b int
	}{{img, 200, 100, 50}, {gray, 77, 77, 77}} {
		if err := paint(s, jpegRect(16, 16, step.img)); err != nil {
			t.Fatal(err)
		}
		p := s.pixels[4*(5*20+7):]
		for i, want := range []int{step.b, step.g, step.r} {
			if d := int(p[i]) - want; d < -2 || d > 2 {
				t.Errorf("%v, want %d %d %d", p[:3], step.b, step.g, step.r)
			}
		}
	}
	if err := paint(s, jpegRect(15, 16, img)); err == nil {
		t.Error("painted an image of another size")
	}
}

func TestPaintRefuses(t *testing.T) {
	progressive := "\xff\xd8\xff\xe0\x00\x04ab\xff\xc2\x00\x0b\x08\x00\x10\x00\x10\x01\x01\x11\x00"
	packed := func(b ...byte) []byte { return newPainter(t, 0, 1, 1).pack(0, b) }
	zrle := func(b ...byte) []byte { p := packed(b...); return be(uint32(len(p)), p) }
	for name, message := range map[string][]byte{
		"outside":          rect(290, 0, 11, 1, encTight, uint8(0x80), "rgb"),
		"copy of outside":  rect(0, 0, 11, 1, encCopyRect, uint16(290), uint16(0)),
		"encoding":         rect(0, 0, 1, 1, 5),
		"pseudo encoding":  rect(0, 0, 1, 1, -5),
		"progressive":      rect(0, 0, 16, 16, encTight, uint8(0x90), length(len(progressive)), progressive),
		"no JPEG":          rect(0, 0, 16, 16, encTight, uint8(0x90), uint8(3), "jpg"),
		"half":             rect(0, 0, 9, 9, encRaw, "short"),
		"compression":      rect(0, 0, 9, 9, encTight, uint8(0xa0)),
		"filter":           rect(0, 0, 9, 9, encTight, uint8(0x40), uint8(3)),
		"color":            rect(0, 0, 1, 1, encTight, uint8(0x40), uint8(1), uint8(2), "rgbrgbrgb", uint8(3)),
		"no zlib":          rect(0, 0, 9, 9, encTight, uint8(0), uint8(9), "123456789"),
		"half a stream":    rect(0, 0, 9, 9, encTight, uint8(0), length(len(packed(1, 2, 3))), packed(1, 2, 3)),
		"ZRLE length":      rect(0, 0, 1, 1, encZRLE, uint32(maxPacked+1)),
		"ZRLE kind 17":     rect(0, 0, 1, 1, encZRLE, zrle(17)),
		"ZRLE kind 129":    rect(0, 0, 1, 1, encZRLE, zrle(129)),
		"ZRLE color":       rect(0, 0, 1, 1, encZRLE, zrle(3, 1, 1, 1, 2, 2, 2, 3, 3, 3, 0xc0)),
		"ZRLE run":         rect(0, 0, 1, 1, encZRLE, zrle(128, 1, 1, 1, 1)),
		"ZRLE run color":   rect(0, 0, 2, 1, encZRLE, zrle(130, 1, 1, 1, 2, 2, 2, 2, 2)),
		"huge":             rect(0, 0, 0xffff, 0xffff, encDesktopSize),
		"huge cursor":      rect(0, 0, 0xffff, 0xffff, encCursor),
		"huge name":        rect(0, 0, 0, 0, encDesktopName, uint32(maxName+1)),
		"encoded cursor":   rect(0, 0, 1, 1, encAlphaCursor, int32(encZRLE), uint32(0)),
		"half a rectangle": {0, 0, 0},
	} {
		s, err := newScreen(300, 200)
		if err != nil {
			t.Fatal(err)
		}
		if err := paint(s, message); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	// What follows more than the end of a block in a stream cannot be right.
	s, err := newScreen(300, 200)
	if err != nil {
		t.Fatal(err)
	}
	var junk []byte
	for _, i := range rand.New(rand.NewPCG(1, 1)).Perm(1 << 17) {
		junk = append(junk, byte(i))
	}
	b := packed(junk...)
	big := rect(0, 0, 12, 1, encTight, uint8(0x40), uint8(1), uint8(255), make([]byte, 768), length(len(b)), b)
	if err := paint(s, big); err != nil {
		t.Fatal(err)
	}
	if err := paint(s, big); err == nil {
		t.Error("kept what a stream has too much")
	}
}

func TestResize(t *testing.T) {
	s, err := newScreen(9, 9)
	if err != nil {
		t.Fatal(err)
	}
	if err := paint(s, rect(3, 4, 2, 1, encRaw, "abcdefgh")); err != nil {
		t.Fatal(err)
	}
	for _, size := range [][2]uint16{{20, 5}, {4, 30}, {9, 9}} {
		if err := paint(s, rect(0, 0, size[0], size[1], encDesktopSize)); err != nil {
			t.Fatal(err)
		}
		if got := string(s.pixels[4*(4*s.width+3):][:4]); got != "abcd" || len(s.pixels) != 4*int(size[0])*int(size[1]) {
			t.Errorf("%v: %q in %d bytes", size, got, len(s.pixels))
		}
	}
}

func FuzzPaint(f *testing.F) {
	p := newPainter(f, 1, 300, 200)
	for range 30 {
		f.Add(p.rect())
	}
	f.Add(jpegRect(9, 9, image.NewGray(image.Rect(0, 0, 9, 9))))
	f.Fuzz(func(t *testing.T, in []byte) {
		s, err := newScreen(300, 200)
		if err != nil {
			t.Fatal(err)
		}
		r := bufio.NewReader(bytes.NewReader(in))
		for range 9 {
			if _, _, err := s.rect(r); err != nil {
				break
			}
		}
		if s.size() != int64(4*s.width*s.height) || s.size() > 4*maxPixels {
			t.Fatalf("%d bytes for %dx%d", s.size(), s.width, s.height)
		}
	})
}

func BenchmarkPaint(b *testing.B) {
	photo := image.NewRGBA(image.Rect(0, 0, 1024, 64))
	for i := range photo.Pix {
		photo.Pix[i] = byte(i * i / 999)
	}
	p := newPainter(b, 1, 1920, 1200)
	area := image.Rect(0, 0, 1024, 64)
	palette, pixels := p.draw(area, 16)
	text := make([]byte, len(pixels))
	for i, c := range pixels {
		text[i] = byte(c)
	}
	for name, message := range map[string][]byte{
		"photo": jpegRect(1024, 64, photo),
		"text":  rect(0, 0, 1024, 64, encTight, uint8(0x41), uint8(1), uint8(15), palette, p.tightData(0, text)),
	} {
		b.Run(name, func(b *testing.B) {
			s, err := newScreen(1920, 1200)
			if err != nil {
				b.Fatal(err)
			}
			b.SetBytes(1024 * 64 * 4)
			for b.Loop() {
				if err := paint(s, message); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestZstreamShrink(t *testing.T) {
	var z zstream
	z.packed.Grow(maxRetainedPacked + 4096)
	if z.packed.Cap() <= maxRetainedPacked {
		t.Fatalf("cap = %d, want > %d", z.packed.Cap(), maxRetainedPacked)
	}
	z.shrink()
	if z.packed.Cap() != 0 {
		t.Fatalf("cap after empty shrink = %d, want 0", z.packed.Cap())
	}
	z.packed.Grow(maxRetainedPacked + 4096)
	z.packed.WriteString("tail")
	z.shrink()
	if z.packed.Cap() > maxRetainedPacked || z.packed.String() != "tail" {
		t.Fatalf("tail shrink = (cap=%d, data=%q)", z.packed.Cap(), z.packed.String())
	}
}

func BenchmarkAppendPixels(b *testing.B) {
	pixels := make([]byte, 1024*64*4)
	for i := range pixels {
		pixels[i] = byte(i * 37)
	}
	rgb565 := [16]byte{16, 16, 0, 1, 0, 31, 0, 63, 0, 31, 11, 5, 0}
	bgrx32Depth32 := [16]byte{32, 32, 0, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0}
	out := make([]byte, 0, len(pixels))
	b.Run("rgb565", func(b *testing.B) {
		b.SetBytes(int64(len(pixels)))
		for b.Loop() {
			out = appendPixels(out[:0], rgb565, pixels)
		}
	})
	b.Run("bgrx32_depth32", func(b *testing.B) {
		b.SetBytes(int64(len(pixels)))
		for b.Loop() {
			out = appendPixels(out[:0], bgrx32Depth32, pixels)
		}
	})
	b.Run("plain", func(b *testing.B) {
		b.SetBytes(int64(len(pixels)))
		for b.Loop() {
			out = appendPixels(out[:0], plainFormat, pixels)
		}
	})
}

func TestYCbCrToBGRABitExact(t *testing.T) {
	ys := []uint8{0, 1, 15, 16, 17, 63, 64, 127, 128, 129, 200, 235, 236, 254, 255}
	for _, y := range ys {
		for cb := range 256 {
			for cr := range 256 {
				rOff, gOff, bOff := ycbcrChroma(uint8(cb), uint8(cr))
				got := ycbcrToBGRA(y, rOff, gOff, bOff)
				r, g, b := color.YCbCrToRGB(y, uint8(cb), uint8(cr))
				want := uint32(b) | uint32(g)<<8 | uint32(r)<<16
				if got != want {
					t.Fatalf("y=%d cb=%d cr=%d: got 0x%08x, want 0x%08x", y, cb, cr, got, want)
				}
			}
		}
	}
}

func TestPaintJPEG420MatchesStdlib(t *testing.T) {
	for _, dim := range [][2]int{{1, 1}, {1, 3}, {3, 1}, {15, 17}, {16, 16}, {17, 18}, {18, 17}} {
		w, h := dim[0], dim[1]
		src := image.NewYCbCr(image.Rect(0, 0, w, h), image.YCbCrSubsampleRatio420)
		rng := rand.New(rand.NewPCG(uint64(w*31+h), 7))
		for i := range src.Y {
			src.Y[i] = byte(rng.IntN(256))
		}
		for i := range src.Cb {
			src.Cb[i] = byte(rng.IntN(256))
			src.Cr[i] = byte(rng.IntN(256))
		}
		var jb bytes.Buffer
		if err := jpeg.Encode(&jb, src, &jpeg.Options{Quality: 85}); err != nil {
			t.Fatal(err)
		}
		decoded, err := jpeg.Decode(bytes.NewReader(jb.Bytes()))
		if err != nil {
			t.Fatal(err)
		}
		ycc, ok := decoded.(*image.YCbCr)
		if !ok {
			t.Fatalf("%dx%d: decoded %T, want *image.YCbCr", w, h, decoded)
		}
		s, err := newScreen(w+4, h+4)
		if err != nil {
			t.Fatal(err)
		}
		area := image.Rect(2, 1, 2+w, 1+h)
		if err := s.paintJPEG(jb.Bytes(), area); err != nil {
			t.Fatalf("%dx%d: %v", w, h, err)
		}
		for y := range h {
			gotRow := s.row(area, y)
			for x := range w {
				ci := ycc.COffset(x, y)
				r, g, b := color.YCbCrToRGB(ycc.Y[ycc.YOffset(x, y)], ycc.Cb[ci], ycc.Cr[ci])
				p := 4 * x
				if gotRow[p] != b || gotRow[p+1] != g || gotRow[p+2] != r || gotRow[p+3] != 0 {
					t.Fatalf("%dx%d (%d,%d): got %v, want [%d %d %d 0]", w, h, x, y, gotRow[p:p+4], b, g, r)
				}
			}
		}
	}
}

func TestPredictMatchesReference(t *testing.T) {
	rng := rand.New(rand.NewPCG(42, 99))
	for _, n := range []int{0, 1, 2, 3, 4, 5, 15, 64, 1024} {
		above := make([]byte, n)
		raw := make([]byte, n)
		for i := range n {
			above[i] = byte(rng.IntN(256))
			raw[i] = byte(rng.IntN(256))
		}
		got := bytes.Clone(raw)
		want := bytes.Clone(raw)
		predict(got, above)
		for i := range want {
			var left, corner int
			if i >= 3 {
				left, corner = int(want[i-3]), int(above[i-3])
			}
			want[i] += byte(min(max(left+int(above[i])-corner, 0), 255))
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("len=%d: mismatch", n)
		}
	}
}

func TestAppendPixelsBGRX32FastPath(t *testing.T) {
	pixels := []byte{10, 20, 30, 0, 255, 128, 0, 0, 1, 2, 3, 0, 99} // trailing odd byte tests truncation
	for _, format := range [][16]byte{
		plainFormat,
		{32, 32, 0, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0},
		{32, 24, 0, 2, 0, 255, 0, 255, 0, 255, 16, 8, 0},
		{32, 32, 0, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0, 7, 8, 9},
	} {
		in := pixels
		if format == plainFormat {
			in = pixels[:12]
		}
		got := appendPixels(nil, format, in)
		want := pixels[:12]
		if !bytes.Equal(got, want) {
			t.Fatalf("format=%v: got %v, want %v", format, got, want)
		}
	}
}

func TestBaselineRefusesFillPrefixedProgressiveJPEG(t *testing.T) {
	// With repeated 0xff fill bytes before SOF2 (0xc2), a naive scanner reads 0xff as marker
	// and 0xc200 as segLen, jumping to a forged SOF0 (0xc0) placed at that offset.
	prog := make([]byte, 0xc202+16)
	copy(prog, []byte{0xff, 0xd8, 0xff, 0xff, 0xc2, 0x00, 0x0b, 0x08, 0x00, 0x10, 0x00, 0x10, 0x01, 0x01, 0x11, 0x00})
	copy(prog[0xc202:], []byte{0xff, 0xc0, 0x00, 0x0b, 0x08, 0x00, 0x10, 0x00, 0x10, 0x01, 0x01, 0x11, 0x00})
	if w, h, err := baseline(prog); err == nil {
		t.Fatalf("baseline accepted fill-prefixed progressive JPEG as %dx%d", w, h)
	}
	if _, _, err := baseline([]byte{0x00, 0x00, 0xff, 0xc0, 0x00, 0x0b, 0x08, 0x00, 0x10, 0x00, 0x10, 0x01, 0x01, 0x11, 0x00}); err == nil {
		t.Fatal("baseline accepted data without SOI")
	}
	if _, _, err := baseline([]byte{0xff, 0xd8, 0xff, 0xda, 0x00, 0x04, 0x00, 0x00, 0xff, 0xc0, 0x00, 0x0b, 0x08, 0x00, 0x10, 0x00, 0x10, 0x01, 0x01, 0x11, 0x00}); err == nil {
		t.Fatal("baseline accepted SOF0 after SOS")
	}
	// Standalone markers and 0xff fill bytes before a valid SOF0 still succeed.
	valid := []byte{0xff, 0xd8, 0xff, 0x01, 0xff, 0xff, 0xc0, 0x00, 0x0b, 0x08, 0x00, 0x10, 0x00, 0x20, 0x01, 0x01, 0x11, 0x00}
	if w, h, err := baseline(valid); err != nil || w != 32 || h != 16 {
		t.Fatalf("baseline(valid) = (%d, %d, %v), want (32, 16, nil)", w, h, err)
	}
}

func TestResizeRejectsNegativeAndOverflow(t *testing.T) {
	for _, dim := range [][2]int{{-1, 1}, {1, -1}, {65535, 65535}} {
		if _, err := newScreen(dim[0], dim[1]); err == nil {
			t.Errorf("newScreen(%d, %d) succeeded, want error", dim[0], dim[1])
		}
	}
}
