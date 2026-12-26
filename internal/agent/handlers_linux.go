//go:build linux

package agent

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	defaultProcBufCap = 8192
	maxProcBufCap     = 256 << 10
)

var procBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 0, defaultProcBufCap)
		return &b
	},
}

func getProcBuf() *[]byte {
	bp := procBufPool.Get().(*[]byte)
	*bp = (*bp)[:0]
	return bp
}

func putProcBuf(bp *[]byte) {
	if cap(*bp) > maxProcBufCap {
		return
	}
	*bp = (*bp)[:0]
	procBufPool.Put(bp)
}

func readProcFile(path string, buf []byte) ([]byte, error) {
	var fd int
	var err error
	for {
		fd, err = syscall.Open(path, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		return buf[:0], &os.PathError{Op: "open", Path: path, Err: err}
	}
	defer func() { _ = syscall.Close(fd) }()
	buf = buf[:0]
	for {
		if len(buf) == cap(buf) {
			nextCap := max(cap(buf)*2, defaultProcBufCap)
			next := make([]byte, len(buf), nextCap)
			copy(next, buf)
			buf = next
		}
		n, rerr := syscall.Read(fd, buf[len(buf):cap(buf)])
		if n > 0 {
			buf = buf[:len(buf)+n]
		}
		if rerr == syscall.EINTR {
			continue
		}
		if rerr != nil {
			return buf, &os.PathError{Op: "read", Path: path, Err: rerr}
		}
		if n == 0 {
			return buf, nil
		}
	}
}

func isASCIISpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\v' || c == '\f' || c == '\r'
}

func nextFieldBytes(b []byte, i int) (field []byte, next int) {
	n := len(b)
	for i < n && isASCIISpace(b[i]) {
		i++
	}
	start := i
	for i < n && !isASCIISpace(b[i]) {
		i++
	}
	return b[start:i], i
}

func parseUintBytes(b []byte) (uint64, bool) {
	if len(b) == 0 {
		return 0, false
	}
	var v uint64
	for _, c := range b {
		if c < '0' || c > '9' {
			return 0, false
		}
		d := uint64(c - '0')
		if v > (math.MaxUint64-d)/10 {
			return 0, false
		}
		v = v*10 + d
	}
	return v, true
}

func parseHexUint16Bytes(b []byte) (uint16, bool) {
	if len(b) == 0 || len(b) > 4 {
		return 0, false
	}
	var v uint16
	for _, c := range b {
		var d uint16
		switch {
		case c >= '0' && c <= '9':
			d = uint16(c - '0')
		case c >= 'a' && c <= 'f':
			d = uint16(c - 'a' + 10)
		case c >= 'A' && c <= 'F':
			d = uint16(c - 'A' + 10)
		default:
			return 0, false
		}
		v = v<<4 | d
	}
	return v, true
}

func nextLineBytes(b []byte) (line, rest []byte) {
	if before, after, ok := bytes.Cut(b, []byte{'\n'}); ok {
		return before, after
	}
	return b, nil
}

func (s *Server) handleStats(ctx context.Context) (StatsResult, error) {
	bp := getProcBuf()
	defer putProcBuf(bp)

	readCPU := func() (uint64, uint64, error) {
		var err error
		*bp, err = readProcFile("/proc/stat", *bp)
		if err != nil {
			return 0, 0, err
		}
		return parseCPUStatsBytes(*bp)
	}
	s.cpuMu.Lock()
	hasPrev, prevTot, prevIdle := s.hasPrevCPU, s.prevTotal, s.prevIdle
	s.cpuMu.Unlock()

	if !hasPrev {
		tot, idle, err := readCPU()
		if err != nil {
			return StatsResult{}, err
		}
		prevTot, prevIdle = tot, idle
		if err := sleepCtx(ctx, time.Second); err != nil {
			return StatsResult{}, err
		}
	}
	tot, idle, err := readCPU()
	if err != nil {
		return StatsResult{}, err
	}
	if tot <= prevTot {
		prevTot, prevIdle = tot, idle
		if err := sleepCtx(ctx, time.Second); err != nil {
			return StatsResult{}, err
		}
		tot, idle, err = readCPU()
		if err != nil {
			return StatsResult{}, err
		}
	}
	var cpuPct uint64
	if tot > prevTot {
		d := tot - prevTot
		idleDelta := float64(idle) - float64(prevIdle)
		c := 100 * (1 - idleDelta/float64(d))
		if c < 0.5 {
			c = 0
		} else if c > 100 {
			c = 100
		}
		cpuPct = min(uint64(c+0.5), 100)
	}
	s.cpuMu.Lock()
	if !s.hasPrevCPU || tot >= s.prevTotal {
		s.hasPrevCPU, s.prevTotal, s.prevIdle = true, tot, idle
	}
	s.cpuMu.Unlock()

	var memTotal, memAvail uint64
	memTotal, memAvail, *bp, err = readMeminfoBuf(*bp)
	if err != nil {
		return StatsResult{}, err
	}
	var memUsed uint64
	if memTotal > memAvail {
		memUsed = memTotal - memAvail
	}
	diskUsed, diskTotal, err := rootDiskKiB()
	if err != nil {
		return StatsResult{}, err
	}
	var rx, tx uint64
	rx, tx, *bp = readNetDevBuf(*bp)
	return StatsResult{
		CPUPercent:     cpuPct,
		MemoryUsedKiB:  memUsed,
		MemoryTotalKiB: memTotal,
		DiskUsedKiB:    diskUsed,
		DiskTotalKiB:   diskTotal,
		RxBytes:        rx,
		TxBytes:        tx,
		GPUs:           s.readNVIDIA(ctx),
	}, nil
}

func readCPUStats() (total, idle uint64, err error) {
	bp := getProcBuf()
	defer putProcBuf(bp)
	*bp, err = readProcFile("/proc/stat", *bp)
	if err != nil {
		return 0, 0, err
	}
	return parseCPUStatsBytes(*bp)
}

func parseCPUStats(content string) (total, idle uint64, err error) {
	return parseCPUStatsBytes([]byte(content))
}

func parseCPUStatsBytes(b []byte) (total, idle uint64, err error) {
	for len(b) > 0 {
		var line []byte
		line, b = nextLineBytes(b)
		if len(line) < 4 || line[0] != 'c' || line[1] != 'p' || line[2] != 'u' || line[3] != ' ' {
			continue
		}
		pos := 3
		for i := 1; i <= 8; i++ {
			var f []byte
			f, pos = nextFieldBytes(line, pos)
			if len(f) == 0 {
				return 0, 0, &RPCError{Code: "proc", Message: "invalid /proc/stat"}
			}
			v, ok := parseUintBytes(f)
			if !ok {
				_, perr := strconv.ParseUint(string(f), 10, 64)
				return 0, 0, perr
			}
			total += v
			if i == 4 || i == 5 {
				idle += v
			}
		}
		return total, idle, nil
	}
	return 0, 0, &RPCError{Code: "proc", Message: "missing cpu line in /proc/stat"}
}

var (
	memTotalPrefix = []byte("MemTotal:")
	memAvailPrefix = []byte("MemAvailable:")
)

func readMeminfo() (total, avail uint64, err error) {
	bp := getProcBuf()
	total, avail, *bp, err = readMeminfoBuf(*bp)
	putProcBuf(bp)
	return total, avail, err
}

func readMeminfoBuf(buf []byte) (total, avail uint64, out []byte, err error) {
	buf, err = readProcFile("/proc/meminfo", buf)
	if err != nil {
		return 0, 0, buf, err
	}
	total, avail, err = parseMeminfoBytes(buf)
	return total, avail, buf, err
}

func parseMeminfoBytes(b []byte) (total, avail uint64, err error) {
	hasTotal, hasAvail := false, false
	for len(b) > 0 {
		var line []byte
		line, b = nextLineBytes(b)
		if bytes.HasPrefix(line, memTotalPrefix) {
			if len(line) > len(memTotalPrefix) && isASCIISpace(line[len(memTotalPrefix)]) {
				f, _ := nextFieldBytes(line, len(memTotalPrefix))
				if v, ok := parseUintBytes(f); ok {
					total = v
					hasTotal = true
				}
			}
		} else if bytes.HasPrefix(line, memAvailPrefix) {
			if len(line) > len(memAvailPrefix) && isASCIISpace(line[len(memAvailPrefix)]) {
				f, _ := nextFieldBytes(line, len(memAvailPrefix))
				if v, ok := parseUintBytes(f); ok {
					avail = v
					hasAvail = true
				}
			}
		}
		if hasTotal && hasAvail {
			break
		}
	}
	if total == 0 || !hasAvail {
		return 0, 0, &RPCError{Code: "proc", Message: "missing memory counters in /proc/meminfo"}
	}
	return total, avail, nil
}

func rootDiskKiB() (used, total uint64, err error) {
	var fs syscall.Statfs_t
	if err := syscall.Statfs("/", &fs); err != nil {
		return 0, 0, err
	}
	if fs.Bsize <= 0 {
		return 0, 0, &RPCError{Code: "statfs", Message: "invalid filesystem block size"}
	}
	bsize := uint64(fs.Bsize)
	total = (fs.Blocks * bsize) / 1024
	avail := (fs.Bavail * bsize) / 1024
	if fs.Blocks >= fs.Bfree {
		used = ((fs.Blocks - fs.Bfree) * bsize) / 1024
	}
	_ = avail
	return used, total, nil
}

func readNetDev() (rx, tx uint64) {
	bp := getProcBuf()
	rx, tx, *bp = readNetDevBuf(*bp)
	putProcBuf(bp)
	return rx, tx
}

func readNetDevBuf(buf []byte) (rx, tx uint64, out []byte) {
	var err error
	buf, err = readProcFile("/proc/net/dev", buf)
	if err != nil {
		return 0, 0, buf
	}
	rx, tx = parseNetDevBytes(buf)
	return rx, tx, buf
}

func parseNetDevBytes(b []byte) (rx, tx uint64) {
	lineNum := 0
	for len(b) > 0 {
		var line []byte
		line, b = nextLineBytes(b)
		lineNum++
		if lineNum <= 2 {
			continue
		}
		for len(line) > 0 && line[0] == ' ' {
			line = line[1:]
		}
		colon := bytes.IndexByte(line, ':')
		if colon <= 0 || (colon == 2 && line[0] == 'l' && line[1] == 'o') {
			continue
		}
		rest := line[colon+1:]
		var r, t uint64
		pos := 0
		var ok bool
		for i := range 9 {
			var f []byte
			f, pos = nextFieldBytes(rest, pos)
			if len(f) == 0 {
				ok = false
				break
			}
			if i == 0 {
				r, _ = parseUintBytes(f)
			} else if i == 8 {
				t, _ = parseUintBytes(f)
				ok = true
			}
		}
		if ok {
			rx += r
			tx += t
		}
	}
	return rx, tx
}

const (
	nvidiaLookRetry = 10 * time.Minute
	nvidiaRunRetry  = 5 * time.Minute
	nvidiaCacheTTL  = 5 * time.Second
)

func (s *Server) readNVIDIA(ctx context.Context) []GPUStats {
	now := time.Now()
	s.nvidia.mu.Lock()
	if s.nvidia.bin == "" {
		if now.Before(s.nvidia.nextLook) {
			s.nvidia.mu.Unlock()
			return nil
		}
		s.nvidia.mu.Unlock()
		bin, err := exec.LookPath("nvidia-smi")
		s.nvidia.mu.Lock()
		if err != nil {
			s.nvidia.nextLook = time.Now().Add(nvidiaLookRetry)
			s.nvidia.mu.Unlock()
			return nil
		}
		s.nvidia.bin = bin
		s.nvidia.nextRun = time.Time{}
	}
	if now.Before(s.nvidia.nextRun) {
		gpus := s.nvidia.last
		s.nvidia.mu.Unlock()
		return gpus
	}
	bin := s.nvidia.bin
	s.nvidia.mu.Unlock()

	gpus, err := queryNVIDIA(ctx, bin)
	if ctx.Err() != nil {
		return nil
	}
	s.nvidia.mu.Lock()
	if err != nil {
		s.nvidia.last = nil
		s.nvidia.nextRun = time.Now().Add(nvidiaRunRetry)
		if errors.Is(err, os.ErrNotExist) {
			s.nvidia.bin = ""
			s.nvidia.nextLook = time.Now().Add(nvidiaLookRetry)
		}
		s.nvidia.mu.Unlock()
		return nil
	}
	s.nvidia.last = gpus
	s.nvidia.nextRun = time.Now().Add(nvidiaCacheTTL)
	s.nvidia.mu.Unlock()
	return gpus
}

func queryNVIDIA(ctx context.Context, bin string) ([]GPUStats, error) {
	gctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(gctx, bin, "--query-gpu=index,name,utilization.gpu,memory.used,memory.total", "--format=csv,noheader,nounits").Output()
	if err != nil {
		return nil, err
	}
	var gpus []GPUStats
	for line := range strings.SplitSeq(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Split(line, ",")
		if len(parts) < 5 {
			continue
		}
		idx, err := strconv.Atoi(strings.TrimSpace(parts[0]))
		if err != nil {
			continue
		}
		util, _ := strconv.ParseUint(strings.TrimSpace(parts[2]), 10, 64)
		used, _ := strconv.ParseUint(strings.TrimSpace(parts[3]), 10, 64)
		total, _ := strconv.ParseUint(strings.TrimSpace(parts[4]), 10, 64)
		gpus = append(gpus, GPUStats{
			Index:          idx,
			Name:           strings.TrimSpace(parts[1]),
			UtilPercent:    util,
			MemoryUsedMiB:  used,
			MemoryTotalMiB: total,
		})
	}
	return gpus, nil
}

var (
	cachedArchOnce sync.Once
	cachedArchVal  string

	cachedHZOnce sync.Once
	cachedHZVal  uint64
)

func archName() string {
	cachedArchOnce.Do(func() {
		var uts syscall.Utsname
		if err := syscall.Uname(&uts); err == nil {
			var buf [len(uts.Machine)]byte
			n := 0
			for _, c := range uts.Machine {
				if c == 0 {
					break
				}
				buf[n] = byte(c)
				n++
			}
			if n > 0 {
				cachedArchVal = string(buf[:n])
				return
			}
		}
		cachedArchVal = runtime.GOARCH
	})
	return cachedArchVal
}

func clockTicks() uint64 {
	cachedHZOnce.Do(func() {
		cachedHZVal = 100
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if out, err := exec.CommandContext(ctx, "getconf", "CLK_TCK").Output(); err == nil {
			if v, err := strconv.ParseUint(strings.TrimSpace(string(out)), 10, 64); err == nil && v > 0 {
				cachedHZVal = v
			}
		}
	})
	return cachedHZVal
}

func handleInventory(_ context.Context) (InventoryResult, error) {
	memTotal, _, _ := readMeminfo()
	_, diskTotal, _ := rootDiskKiB()
	return InventoryResult{
		OS:             "Linux",
		Arch:           archName(),
		LogicalCPUs:    uint64(runtime.NumCPU()),
		MemoryTotalKiB: memTotal,
		DiskTotalKiB:   diskTotal,
	}, nil
}

func handleMachine(_ context.Context) (MachineResult, error) {
	bp := getProcBuf()
	defer putProcBuf(bp)

	var err error
	*bp, err = readProcFile("/proc/stat", *bp)
	if err != nil {
		return MachineResult{}, err
	}
	cpus, busy, hasCPU := parseMachineStatBytes(*bp)
	if !hasCPU {
		return MachineResult{}, &RPCError{Code: "proc", Message: "missing cpu line in /proc/stat"}
	}
	var memTotal, memAvail uint64
	memTotal, memAvail, *bp, err = readMeminfoBuf(*bp)
	if err != nil {
		return MachineResult{}, err
	}
	var rx, tx uint64
	rx, tx, *bp = readNetDevBuf(*bp)
	var vnc uint16
	vnc, *bp = findVNCPortBuf(procNetTCPPaths, *bp)
	return MachineResult{
		Arch:           archName(),
		CPUs:           cpus,
		HZ:             clockTicks(),
		BusyTicks:      busy,
		MemoryTotalKiB: memTotal,
		MemoryAvailKiB: memAvail,
		RxBytes:        rx,
		TxBytes:        tx,
		VNCPort:        vnc,
	}, nil
}

func parseMachineStatBytes(b []byte) (cpus uint32, busy uint64, hasCPU bool) {
	for len(b) > 0 {
		var line []byte
		line, b = nextLineBytes(b)
		if len(line) > 3 && line[0] == 'c' && line[1] == 'p' && line[2] == 'u' {
			if line[3] >= '0' && line[3] <= '9' {
				cpus++
				continue
			}
			if line[3] == ' ' {
				pos := 3
				var sum uint64
				ok := true
				for i := 1; i <= 8; i++ {
					var f []byte
					f, pos = nextFieldBytes(line, pos)
					if len(f) == 0 {
						ok = false
						break
					}
					if i == 1 || i == 2 || i == 3 || i == 6 || i == 7 {
						v, _ := parseUintBytes(f)
						sum += v
					}
				}
				if ok {
					busy = sum
					hasCPU = true
				}
			}
		}
	}
	return cpus, busy, hasCPU
}

var procNetTCPPaths = []string{"/proc/net/tcp", "/proc/net/tcp6"}

func loopbackHTTPGetOK(ctx context.Context, host, port, path string) bool {
	if host != "127.0.0.1" && host != "[::1]" {
		return false
	}
	hctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(hctx, "tcp", host+":"+port)
	if err != nil {
		return false
	}
	defer conn.Close()
	if dl, ok := hctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	stop := context.AfterFunc(hctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()

	req := "GET " + path + " HTTP/1.1\r\nHost: " + host + ":" + port + "\r\nConnection: close\r\n\r\n"
	if _, err := io.WriteString(conn, req); err != nil {
		return false
	}
	var buf [4096]byte
	n := 0
	for n < len(buf) {
		r, err := conn.Read(buf[n:])
		n += r
		if nl := bytes.IndexByte(buf[:n], '\n'); nl >= 0 {
			return parseHTTPStatus2xx(buf[:nl])
		}
		if err != nil {
			if n > 0 {
				return parseHTTPStatus2xx(buf[:n])
			}
			return false
		}
	}
	return false
}

func parseHTTPStatus2xx(line []byte) bool {
	line = bytes.TrimSuffix(line, []byte{'\r'})
	// Match "HTTP/1.x NNN" followed by end-of-line or space.
	if len(line) < 12 || !bytes.HasPrefix(line, []byte("HTTP/1.")) {
		return false
	}
	if (line[7] != '0' && line[7] != '1') || line[8] != ' ' {
		return false
	}
	if len(line) > 12 && line[12] != ' ' {
		return false
	}
	code := 0
	for _, c := range line[9:12] {
		if c < '0' || c > '9' {
			return false
		}
		code = code*10 + int(c-'0')
	}
	return code >= 200 && code < 300
}

func scanTCPListenersBuf(paths []string, buf []byte, visit func(isV6 bool, host, portHex, inode []byte) bool) []byte {
	for _, path := range paths {
		var err error
		buf, err = readProcFile(path, buf)
		if err != nil {
			continue
		}
		if scanTCPListenersBytes(buf, len(path) > 0 && path[len(path)-1] == '6', visit) {
			return buf
		}
	}
	return buf
}

func scanTCPListenersText(content string, isV6 bool, visit func(isV6 bool, host, portHex string, fields []string) bool) bool {
	return scanTCPListenersBytes([]byte(content), isV6, func(isV6 bool, host, portHex, inode []byte) bool {
		var fields []string
		if len(inode) > 0 {
			fields = make([]string, 10)
			fields[9] = string(inode)
		}
		return visit(isV6, string(host), string(portHex), fields)
	})
}

func scanTCPListenersBytes(b []byte, isV6 bool, visit func(isV6 bool, host, portHex, inode []byte) bool) bool {
	for len(b) > 0 {
		var line []byte
		line, b = nextLineBytes(b)
		pos := 0
		var localAddr, state, inode []byte
		var f []byte
		f, pos = nextFieldBytes(line, pos) // 0: sl
		if len(f) == 0 {
			continue
		}
		localAddr, pos = nextFieldBytes(line, pos) // 1: local_address
		if len(localAddr) == 0 {
			continue
		}
		f, pos = nextFieldBytes(line, pos) // 2: rem_address
		if len(f) == 0 {
			continue
		}
		state, pos = nextFieldBytes(line, pos) // 3: st
		if len(state) != 2 || state[0] != '0' || state[1] != 'A' {
			continue
		}
		colon := bytes.IndexByte(localAddr, ':')
		if colon < 0 {
			continue
		}
		// Advance to field 9 (inode) if present.
		for i := 4; i <= 9; i++ {
			f, pos = nextFieldBytes(line, pos)
			if len(f) == 0 {
				break
			}
			if i == 9 {
				inode = f
			}
		}
		if visit(isV6, localAddr[:colon], localAddr[colon+1:], inode) {
			return true
		}
	}
	return false
}

var (
	v4LoopbackLE   = []byte("0100007F")
	v4LoopbackBE   = []byte("7F000001")
	v6LoopbackLE   = []byte("00000000000000000000000001000000")
	v6LoopbackBE   = []byte("00000000000000000000000000000001")
	v6MappedLoopLE = []byte("0000000000000000FFFF00000100007F")
	v6MappedLoopBE = []byte("00000000000000000000FFFF7F000001")
)

func loopbackFamilyBytes(isV6 bool, h []byte) string {
	if !isV6 {
		if bytes.Equal(h, v4LoopbackLE) || bytes.Equal(h, v4LoopbackBE) {
			return "127.0.0.1"
		}
		return ""
	}
	if bytes.Equal(h, v6LoopbackLE) || bytes.Equal(h, v6LoopbackBE) {
		return "[::1]"
	}
	if bytes.Equal(h, v6MappedLoopLE) || bytes.Equal(h, v6MappedLoopBE) {
		return "127.0.0.1"
	}
	return ""
}

func isLoopbackHexBytes(isV6 bool, h []byte) bool {
	return loopbackFamilyBytes(isV6, h) != ""
}

func isLoopbackOrAnyHexBytes(isV6 bool, h []byte) bool {
	if isLoopbackHexBytes(isV6, h) {
		return true
	}
	if len(h) == 0 {
		return false
	}
	for _, c := range h {
		if c != '0' {
			return false
		}
	}
	return true
}

func findVNCPort() uint16 {
	return findVNCPortIn(procNetTCPPaths)
}

func findVNCPortIn(paths []string) uint16 {
	bp := getProcBuf()
	port, out := findVNCPortBuf(paths, *bp)
	*bp = out
	putProcBuf(bp)
	return port
}

func findVNCPortBuf(paths []string, buf []byte) (uint16, []byte) {
	var lowest uint16
	buf = scanTCPListenersBuf(paths, buf, func(isV6 bool, host, portHex, _ []byte) bool {
		if !isLoopbackOrAnyHexBytes(isV6, host) {
			return false
		}
		p, ok := parseHexUint16Bytes(portHex)
		if !ok || p < 5900 || p > 5999 {
			return false
		}
		if lowest == 0 || p < lowest {
			lowest = p
		}
		return false
	})
	return lowest, buf
}

func isBenchComm(comm string) bool {
	if comm == "profile" {
		return true
	}
	rest, ok := strings.CutPrefix(comm, "python")
	if !ok {
		return false
	}
	for i := range len(rest) {
		c := rest[i]
		if (c < '0' || c > '9') && c != '.' {
			return false
		}
	}
	return true
}

func healthCommMatcher(profile string) func(string) bool {
	switch profile {
	case "gauntlet":
		return func(c string) bool { return c == "gauntlet" }
	case "bench", "geekbench":
		return isBenchComm
	case "blender":
		return func(c string) bool { return c == "blender" }
	case "ghrunner":
		return func(c string) bool { return c == "Runner.Listener" }
	case "k0s":
		return func(c string) bool { return c == "kubelet" }
	case "nomad":
		return func(c string) bool { return c == "nomad" }
	case "paseo":
		return func(c string) bool { return c == "paseo-bun" }
	default:
		return func(c string) bool {
			for i := range len(c) {
				if c[i] != '\n' {
					return true
				}
			}
			return false
		}
	}
}

func handleHealth(ctx context.Context, p HealthParams) (HealthResult, error) {
	if err := ctx.Err(); err != nil {
		return HealthResult{}, err
	}
	dir := expandTilde(p.Dir)
	finished := func() (HealthResult, bool) {
		b, err := os.ReadFile(filepath.Join(dir, "exit-code"))
		if err != nil {
			return HealthResult{}, false
		}
		n, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 8)
		if err != nil {
			return HealthResult{}, false
		}
		code := int(n)
		status := "failed"
		if code == 0 {
			status = "succeeded"
		}
		return HealthResult{Status: status, Check: "exit-code", ExitCode: &code}, true
	}
	if res, ok := finished(); ok {
		return res, nil
	}
	if p.Target == "" {
		return HealthResult{Status: "unknown", Check: "tmux"}, nil
	}
	if _, err := exec.LookPath("tmux"); err != nil {
		return HealthResult{Status: "unknown", Check: "tmux"}, nil
	}
	out, _ := exec.CommandContext(ctx, "tmux", "display-message", "-p", "-t", p.Target, "#{pane_pid}").Output()
	if err := ctx.Err(); err != nil {
		return HealthResult{}, err
	}
	paneStr := strings.TrimSpace(string(out))
	if paneStr == "" {
		if res, ok := finished(); ok {
			return res, nil
		}
		return HealthResult{Status: "stopped", Check: "tmux"}, nil
	}
	panePID, err := strconv.Atoi(paneStr)
	if err != nil || panePID <= 0 {
		return HealthResult{Status: "unknown", Check: "tmux"}, nil
	}
	rootPID := panePID
	if p.Image != "" {
		if p.Container == "" || strings.HasPrefix(p.Container, "-") {
			if res, ok := finished(); ok {
				return res, nil
			}
			return HealthResult{Status: "unknown", Check: "container"}, nil
		}
		dout, derr := exec.CommandContext(ctx, "docker", "inspect", "--type", "container", "--format", "{{.State.Pid}}", p.Container).Output()
		if derr != nil && ctx.Err() == nil {
			dout, derr = exec.CommandContext(ctx, "sudo", "-n", "docker", "inspect", "--type", "container", "--format", "{{.State.Pid}}", p.Container).Output()
		}
		if err := ctx.Err(); err != nil {
			return HealthResult{}, err
		}
		if derr != nil {
			if res, ok := finished(); ok {
				return res, nil
			}
			return HealthResult{Status: "unknown", Check: "container"}, nil
		}
		rs := strings.TrimSpace(string(dout))
		if rs == "0" {
			if res, ok := finished(); ok {
				return res, nil
			}
			return HealthResult{Status: "starting", Check: "container"}, nil
		}
		rp, perr := strconv.Atoi(rs)
		if perr != nil || rp <= 0 {
			return HealthResult{Status: "unknown", Check: "container"}, nil
		}
		rootPID = rp
	}

	switch p.Profile {
	case "gauntlet", "bench", "geekbench", "blender", "ghrunner", "k0s", "nomad", "paseo":
	default:
		if p.Image != "" {
			if res, ok := finished(); ok {
				return res, nil
			}
			return HealthResult{Status: "ready", Check: "container"}, nil
		}
		b, err := os.ReadFile(filepath.Join(dir, "profile.pid"))
		if err != nil {
			if res, ok := finished(); ok {
				return res, nil
			}
			return HealthResult{Status: "starting", Check: "process"}, nil
		}
		rp, err := strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil || rp <= 0 {
			if res, ok := finished(); ok {
				return res, nil
			}
			return HealthResult{Status: "starting", Check: "process"}, nil
		}
		rootPID = rp
	}
	want := healthCommMatcher(p.Profile)

	pids, err := findMatchingPIDs(panePID, rootPID, p.Image != "", want)
	if err != nil {
		return HealthResult{Status: "unknown", Check: "process"}, nil
	}
	if len(pids) == 0 {
		if res, ok := finished(); ok {
			return res, nil
		}
		return HealthResult{Status: "starting", Check: "process"}, nil
	}
	state, check := "ready", "process"
	switch p.Profile {
	case "k0s", "nomad", "paseo":
		state, check = "unknown", "loopback"
		if p.Profile == "paseo" {
			if pidsHaveLoopbackListener(pids) {
				state = "ready"
			}
		} else {
			port, path := "10248", "/healthz"
			if p.Profile == "nomad" {
				port, path = "4646", "/v1/agent/health?type=client"
			}
			if hosts := loopbackListenHosts(procNetTCPPaths, port); len(hosts) > 0 {
				state = "starting"
				for _, host := range hosts {
					if loopbackHTTPGetOK(ctx, host, port, path) {
						state = "ready"
						break
					}
					if err := ctx.Err(); err != nil {
						return HealthResult{}, err
					}
				}
			}
		}
	}
	if res, ok := finished(); ok {
		return res, nil
	}
	return HealthResult{Status: state, Check: check}, nil
}

func findMatchingPIDs(panePID, rootPID int, isImage bool, want func(string) bool) ([]int, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	bp := getProcBuf()
	defer putProcBuf(bp)

	parent := make(map[int]int, len(entries))
	var hits []int
	var pathBuf [32]byte
	for _, e := range entries {
		name := e.Name()
		pidU, ok := parseUintBytes([]byte(name))
		if !ok || pidU == 0 || pidU > math.MaxInt {
			continue
		}
		pid := int(pidU)
		p := append(pathBuf[:0], "/proc/"...)
		p = append(p, name...)
		p = append(p, "/stat"...)
		*bp, err = readProcFile(string(p), *bp)
		if err != nil {
			continue
		}
		buf := *bp
		open := bytes.IndexByte(buf, '(')
		closeIdx := bytes.LastIndexByte(buf, ')')
		if open < 0 || closeIdx <= open || closeIdx+2 >= len(buf) {
			continue
		}
		comm := buf[open+1 : closeIdx]
		rest := buf[closeIdx+2:]
		stat, pos := nextFieldBytes(rest, 0)
		if len(stat) == 0 {
			continue
		}
		ppidField, _ := nextFieldBytes(rest, pos)
		if len(ppidField) == 0 {
			continue
		}
		ppidU, _ := parseUintBytes(ppidField)
		parent[pid] = int(ppidU)
		if stat[0] != 'Z' && want(string(comm)) {
			hits = append(hits, pid)
		}
	}
	under := func(p, anc int) bool {
		for range 1024 {
			if p <= 0 {
				return false
			}
			if p == anc {
				return true
			}
			p = parent[p]
		}
		return false
	}
	if !isImage && !under(rootPID, panePID) {
		return nil, nil
	}
	var out []int
	for _, p := range hits {
		if under(p, rootPID) {
			out = append(out, p)
		}
	}
	return out, nil
}

func pidsHaveLoopbackListener(pids []int) bool {
	inodes := make(map[string]bool)
	for _, pid := range pids {
		fdDir := filepath.Join("/proc", strconv.Itoa(pid), "fd")
		entries, err := os.ReadDir(fdDir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			link, err := os.Readlink(filepath.Join(fdDir, e.Name()))
			if err == nil && strings.HasPrefix(link, "socket:[") && strings.HasSuffix(link, "]") {
				inodes[link[len("socket:["):len(link)-1]] = true
			}
		}
	}
	return inodesHaveLoopbackListener(procNetTCPPaths, inodes)
}

func inodesHaveLoopbackListener(paths []string, inodes map[string]bool) bool {
	if len(inodes) == 0 {
		return false
	}
	bp := getProcBuf()
	defer putProcBuf(bp)
	found := false
	*bp = scanTCPListenersBuf(paths, *bp, func(isV6 bool, host, _, inode []byte) bool {
		if len(inode) > 0 && isLoopbackHexBytes(isV6, host) && inodes[string(inode)] {
			found = true
			return true
		}
		return false
	})
	return found
}

func loopbackListenHosts(paths []string, portStr string) []string {
	port, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil {
		return nil
	}
	bp := getProcBuf()
	defer putProcBuf(bp)
	var hasV4, hasV6 bool
	*bp = scanTCPListenersBuf(paths, *bp, func(isV6 bool, host, portHex, _ []byte) bool {
		fam := loopbackFamilyBytes(isV6, host)
		if fam == "" {
			return false
		}
		if p, ok := parseHexUint16Bytes(portHex); ok && p == uint16(port) {
			if fam == "127.0.0.1" {
				hasV4 = true
			} else {
				hasV6 = true
			}
		}
		return hasV4 && hasV6
	})
	var hosts []string
	if hasV4 {
		hosts = append(hosts, "127.0.0.1")
	}
	if hasV6 {
		hosts = append(hosts, "[::1]")
	}
	return hosts
}
