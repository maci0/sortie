package libvirt

import (
	"encoding/binary"
	"errors"
)

var errShort = errors.New("truncated XDR data")

// encoder appends XDR (RFC 4506) values: big-endian, padded to four bytes.
type encoder struct{ b []byte }

func (e *encoder) u32(v uint32) { e.b = binary.BigEndian.AppendUint32(e.b, v) }
func (e *encoder) i32(v int32)  { e.u32(uint32(v)) }
func (e *encoder) u64(v uint64) { e.b = binary.BigEndian.AppendUint64(e.b, v) }
func (e *encoder) i64(v int64)  { e.u64(uint64(v)) }
func (e *encoder) count(n int)  { e.u32(uint32(n)) }

func (e *encoder) flag(v bool) {
	if v {
		e.u32(1)
	} else {
		e.u32(0)
	}
}

var xdrPad [3]byte

func (e *encoder) str(s string) {
	e.count(len(s))
	e.b = append(e.b, s...)
	if pad := -len(s) & 3; pad != 0 {
		e.b = append(e.b, xdrPad[:pad]...)
	}
}

// optStr encodes a remote_string; "" is NULL.
func (e *encoder) optStr(s string) {
	e.flag(s != "")
	if s != "" {
		e.str(s)
	}
}

// decoder reads XDR values. After a failed read, err is set and every value is zero.
type decoder struct {
	b   []byte
	err error
}

func (d *decoder) take(n int) []byte {
	if d.err != nil || n < 0 || n > len(d.b) {
		d.err = errShort
		return nil
	}
	v := d.b[:n]
	d.b = d.b[n:]
	return v
}

func (d *decoder) u32() uint32 {
	if v := d.take(4); v != nil {
		return binary.BigEndian.Uint32(v)
	}
	return 0
}

func (d *decoder) i32() int32 { return int32(d.u32()) }

func (d *decoder) u64() uint64 {
	if v := d.take(8); v != nil {
		return binary.BigEndian.Uint64(v)
	}
	return 0
}

func (d *decoder) str() string {
	n := d.u32()
	if uint64(n) > uint64(len(d.b)) {
		d.err = errShort
		return ""
	}
	s := string(d.take(int(n)))
	d.take(-int(n) & 3)
	return s
}

// optStr reads a remote_string; NULL returns "".
func (d *decoder) optStr() string {
	if d.u32() == 0 {
		return ""
	}
	return d.str()
}

func (d *decoder) uuid() (u UUID) {
	copy(u[:], d.take(len(u)))
	return u
}
