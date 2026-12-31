package libvirt

import (
	"encoding/binary"
	"strconv"
)

// virDomainStatsTypes
const (
	statsState = 1 << iota
	statsCPU
	statsMemory
	statsVCPU
	statsNet
	statsBlock
	supportedStats = statsState | statsCPU | statsMemory | statsVCPU | statsNet | statsBlock
)

func (s Sample) nic(name string) (InterfaceSample, bool) {
	if s.Interfaces != nil {
		for _, nic := range *s.Interfaces {
			if nic.Name == name {
				return nic, true
			}
		}
	}
	return InterfaceSample{Name: name, Rx: [4]uint64{s.RxBytes}, Tx: [4]uint64{s.TxBytes}}, false
}

func (dom *domain) stats(e *encoder, groups uint32, s Sample) {
	pos := len(e.b)
	e.count(0)
	var params uint32
	add := func(name string, typ int32) { params++; e.str(name); e.i32(typ) }
	num := func(name string, v uint64) { add(name, paramUllong); e.u64(v) }
	str := func(name, v string) { add(name, paramString); e.str(v) }
	count := func(name string, v uint32) { add(name, paramUint); e.u32(v) }
	live := dom.State.active() && !s.At.IsZero()
	if groups&statsState != 0 {
		add("state.state", paramInt)
		e.i32(int32(dom.State))
		add("state.reason", paramInt)
		e.i32(dom.Reason)
	}
	if groups&statsCPU != 0 && live {
		num("cpu.time", uint64(s.CPUTime))
		if s.CPU != nil {
			num("cpu.user", s.CPU.User)
			num("cpu.system", s.CPU.System)
		}
	}
	if groups&statsVCPU != 0 {
		count("vcpu.current", max(dom.CPUs, 1))
		count("vcpu.maximum", max(dom.CPUs, 1))
		if live && s.VCPU != nil {
			for i, t := range *s.VCPU {
				prefix := "vcpu." + strconv.Itoa(i)
				add(prefix+".state", paramInt)
				e.i32(1)
				num(prefix+".time", t)
			}
		}
	}
	if groups&statsMemory != 0 && dom.MemoryKiB > 0 {
		num("balloon.current", dom.MemoryKiB)
		num("balloon.maximum", dom.MemoryKiB)
		if live {
			available := dom.MemoryKiB - min(s.UsedKiB, dom.MemoryKiB)
			num("balloon.unused", available)
			num("balloon.available", dom.MemoryKiB)
			num("balloon.usable", available)
			num("balloon.last-update", uint64(s.At.Unix()))
			if v := s.Paging; v != nil {
				num("balloon.swap_in", v.SwapIn)
				num("balloon.swap_out", v.SwapOut)
				num("balloon.major_fault", v.Major)
				num("balloon.minor_fault", v.Minor)
			}
			if s.Memory != nil {
				num("balloon.disk_caches", s.Memory.Cached)
			}
		}
	}
	if groups&statsNet != 0 {
		var n uint32
		iface := func(name string) {
			p := "net." + strconv.Itoa(int(n)) + "."
			n++
			str(p+"name", name)
			if !live {
				return
			}
			nic, ok := s.nic(name)
			if !ok && (s.Interfaces != nil || n != 1) {
				return
			}
			for i, key := range []string{"bytes", "pkts", "errs", "drop"} {
				if !ok && i != 0 {
					break
				}
				num(p+"rx."+key, nic.Rx[i])
				num(p+"tx."+key, nic.Tx[i])
			}
		}
		if dom.MAC != "" {
			iface(dom.NIC)
		}
		if dom.hasTailscale() {
			iface("tailscale0")
		}
		if n == 0 && live {
			iface("all")
		}
		count("net.count", n)
	}
	if groups&statsBlock != 0 && (live || dom.poolActive()) {
		count("block.count", 1)
		if dom.poolActive() {
			str("block.0.name", dom.volume())
			str("block.0.path", dom.volumePath())
			num("block.0.capacity", dom.DiskKiB*1024)
			num("block.0.allocation", dom.DiskUsedKiB*1024)
			num("block.0.physical", dom.DiskUsedKiB*1024)
		} else {
			str("block.0.name", "all")
		}
		if live {
			num("block.0.rd.bytes", s.ReadBytes)
			num("block.0.wr.bytes", s.WriteBytes)
			if io := s.IO; io != nil {
				num("block.0.rd.reqs", io.Reads)
				num("block.0.wr.reqs", io.Writes)
				num("block.0.rd.times", io.ReadNS)
				num("block.0.wr.times", io.WriteNS)
			}
		}
	}
	binary.BigEndian.PutUint32(e.b[pos:], params)
}

// cpuMap projects the fleet as one node with all CPUs online. There is no
// physical pinning information, so the synthetic host imposes no restrictions.
func (e *encoder) cpuMap(cpus, rows, width int) {
	e.count(rows * width)
	for range rows {
		for i := range width {
			e.b = append(e.b, byte((1<<min(8, max(0, cpus-i*8)))-1))
		}
	}
	e.b = append(e.b, xdrPad[:-(rows*width)&3]...)
}

func (dom *domain) cpuStats(proc int32, d *decoder, e *encoder, s *Server) error {
	if !dom.State.active() {
		return &rpcError{errInvalid, "domain is not running"}
	}
	sample := dom.Sample
	if proc == procDomainGetVcpus {
		limit, width := int(d.i32()), int(d.i32())
		if limit < 1 || limit > 16384 || width < 0 || width > 2048 || limit*width > 8388608 {
			return &rpcError{errInvalid, "invalid vCPU map dimensions"}
		}
		if sample.VCPU == nil {
			return &rpcError{errNoSupport, "per-CPU times unavailable"}
		}
		n := min(limit, len(*sample.VCPU))
		e.count(n)
		for i, t := range (*sample.VCPU)[:n] {
			e.count(i)
			e.i32(1)
			e.u64(t)
			e.i32(-1)
		}
		cpus, _ := s.totals()
		e.cpuMap(int(cpus), n, width)
		return nil
	}
	limit, start, n := d.u32(), d.i32(), d.u32()
	d.u32()
	if start < -1 || n > 128 || limit > 2048 || start == -1 && n != 1 {
		return &rpcError{errInvalid, "invalid CPU range"}
	}
	if sample.At.IsZero() {
		return &rpcError{errNoSupport, "CPU times unavailable"}
	}
	param := func(key string, t uint64) { e.str(key); e.i32(paramUllong); e.u64(t) }
	if start == -1 {
		size := uint32(1)
		if sample.CPU != nil {
			size = 3
		}
		e.u32(min(size, limit))
		if limit > 0 {
			param("cpu_time", uint64(sample.CPUTime))
		}
		if size == 3 && limit >= 2 {
			param("user_time", sample.CPU.User)
		}
		if size == 3 && limit >= 3 {
			param("system_time", sample.CPU.System)
		}
		if limit != 0 {
			size = min(size, limit)
		}
		e.u32(size)
		return nil
	}
	if sample.VCPU == nil {
		return &rpcError{errNoSupport, "per-CPU times unavailable"}
	}
	times := *sample.VCPU
	if n == 0 {
		e.count(0)
		e.count(len(times))
		return nil
	}
	if int(start) >= len(times) {
		return &rpcError{errInvalid, "CPU out of range"}
	}
	if limit == 0 {
		e.count(0)
		e.count(1)
		return nil
	}
	times = times[start:]
	times = times[:min(len(times), int(n))]
	e.count(len(times))
	for _, t := range times {
		param("cpu_time", t)
	}
	e.count(1)
	return nil
}

func (s *Server) nodeStats(proc int32, d *decoder, e *encoder) error {
	if proc == procNodeGetCPUMap {
		need, online := d.i32(), d.i32()
		d.u32()
		cpus, _ := s.totals()
		if cpus > 16384 {
			return &rpcError{errNoSupport, "fleet exceeds libvirt CPU map size"}
		}
		width := 0
		if need != 0 {
			width = (int(cpus) + 7) / 8
		}
		e.cpuMap(int(cpus), 1, width)
		if online != 0 {
			e.i32(cpus)
		} else {
			e.i32(0)
		}
		e.i32(cpus)
		return nil
	}
	var cpu CPUStats
	var mem MemoryStats
	var total, avail uint64
	for _, dom := range s.domains {
		if !dom.State.active() || dom.Sample.At.IsZero() {
			continue
		}
		v := dom.Sample
		if v.CPU != nil {
			cpu.User += v.CPU.User
			cpu.System += v.CPU.System
			cpu.Idle += v.CPU.Idle
			cpu.IOWait += v.CPU.IOWait
		}
		total += dom.MemoryKiB
		avail += dom.MemoryKiB - min(v.UsedKiB, dom.MemoryKiB)
		if v.Memory != nil {
			mem.Free += v.Memory.Free
			mem.Cached += v.Memory.Cached
			mem.Buffers += v.Memory.Buffers
		}
	}
	switch proc {
	case procNodeGetCellsFreeMemory:
		if d.i32() != 0 || d.i32() < 1 {
			return &rpcError{errInvalid, "fleet has only cell 0"}
		}
		e.count(1)
		e.u64(avail * 1024)
	case procNodeGetFreeMemory:
		e.u64(avail * 1024)
	default:
		first, second := d.i32(), d.i32()
		d.u32()
		limit, cell := first, second
		names := []string{"total", "free", "buffers", "cached", "available"}
		vals := []uint64{total, mem.Free, mem.Buffers, mem.Cached, avail}
		if proc == procNodeGetCPUStats {
			if first != -1 {
				return &rpcError{errNoSupport, "only fleet-wide CPU statistics are available"}
			}
			limit, cell = second, 0
			names = []string{"kernel", "user", "idle", "iowait"}
			vals = []uint64{cpu.System, cpu.User, cpu.Idle, cpu.IOWait}
		}
		if limit < 0 || cell < -1 || cell > 0 {
			return &rpcError{errInvalid, "invalid node statistics request"}
		}
		n := min(int(limit), len(names))
		e.count(n)
		for i, name := range names[:n] {
			e.str(name)
			e.u64(vals[i])
		}
		if limit == 0 {
			n = len(names)
		}
		e.count(n)
	}
	return nil
}
