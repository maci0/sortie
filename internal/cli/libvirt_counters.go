package cli

import (
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/maci0/sortie/internal/libvirt"
)

// counter skips malformed optional readings without losing the rest of the sample.
func (m *machine) counter(name, value string, hz uint64) bool {
	s := &m.sample
	numbers := func(count int, scale uint64) []uint64 {
		fields := strings.Fields(value)
		if len(fields) != count {
			return nil
		}
		out := make([]uint64, count)
		for i, f := range fields {
			n, err := strconv.ParseUint(f, 10, 63)
			if err != nil || n > math.MaxInt64/scale {
				return nil
			}
			out[i] = n * scale
		}
		return out
	}
	tick := uint64(time.Second) / hz
	switch name {
	case "times":
		if v := numbers(4, tick); v != nil {
			s.CPU = &libvirt.CPUStats{User: v[0], System: v[1], Idle: v[2], IOWait: v[3]}
		}
	case "cores":
		if m.hardware.CPUs <= 256 {
			if v := numbers(int(m.hardware.CPUs), tick); v != nil {
				s.VCPU = &v
			}
		}
	case "mem":
		if v := numbers(3, 1); v != nil && v[0] <= m.hardware.MemoryKiB && v[1] <= m.hardware.MemoryKiB && v[2] <= m.hardware.MemoryKiB {
			s.Memory = &libvirt.MemoryStats{Free: v[0], Buffers: v[1], Cached: v[2]}
		}
	case "paging":
		if v := numbers(4, 1); v != nil {
			s.Paging = &libvirt.PagingStats{SwapIn: v[0], SwapOut: v[1], Major: v[2], Minor: v[3]}
		}
	case "ops":
		const ms = uint64(time.Millisecond)
		if v := numbers(4, 1); v != nil && v[2] <= math.MaxInt64/ms && v[3] <= math.MaxInt64/ms {
			s.IO = &libvirt.IOStats{Reads: v[0], Writes: v[1], ReadNS: v[2] * ms, WriteNS: v[3] * ms}
		}
	case "net":
		var dev string
		dev, value, _ = strings.Cut(value, " ")
		if v := numbers(8, 1); v != nil && dev != "" && len(dev) <= 15 {
			if s.Interfaces == nil {
				s.Interfaces = new([]libvirt.InterfaceSample)
			}
			if len(*s.Interfaces) < 2 {
				*s.Interfaces = append(*s.Interfaces, libvirt.InterfaceSample{Name: dev, Rx: [4]uint64(v[:4]), Tx: [4]uint64(v[4:])})
			}
		}
	case "load":
		var load [3]float64
		fields := strings.Fields(value)
		if len(fields) != 3 {
			return true
		}
		for i, f := range fields {
			n, err := strconv.ParseFloat(f, 64)
			if err != nil || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
				return true
			}
			load[i] = n
		}
		s.Load = &load
	case "clock":
		f := strings.Fields(value)
		if len(f) != 3 {
			return true
		}
		sec, err := strconv.ParseInt(f[0], 10, 40)
		if err != nil || sec <= 0 {
			return true
		}
		s.GuestTime = time.Unix(sec, 0)
		if zone, err := time.Parse("-0700", f[2]); err == nil {
			_, off := zone.Zone()
			s.Zone, s.Offset = clip(f[1]), int32(off)
		}
	default:
		return false
	}
	return true
}
