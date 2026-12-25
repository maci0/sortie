//go:build linux

package agent

import (
	"context"
	"errors"
	"io"
	"net/http"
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

func (s *Server) handleStats(ctx context.Context) (StatsResult, error) {
	readCPU := func() (uint64, uint64, error) {
		b, err := os.ReadFile("/proc/stat")
		if err != nil {
			return 0, 0, err
		}
		return parseCPUStats(string(b))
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
	if d := tot - prevTot; d > 0 {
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
	s.hasPrevCPU, s.prevTotal, s.prevIdle = true, tot, idle
	s.cpuMu.Unlock()

	memTotal, memAvail, err := readMeminfo()
	if err != nil {
		return StatsResult{}, err
	}
	diskUsed, diskTotal, err := rootDiskKiB()
	if err != nil {
		return StatsResult{}, err
	}
	rx, tx := readNetDev()
	return StatsResult{
		CPUPercent:     cpuPct,
		MemoryUsedKiB:  memTotal - memAvail,
		MemoryTotalKiB: memTotal,
		DiskUsedKiB:    diskUsed,
		DiskTotalKiB:   diskTotal,
		RxBytes:        rx,
		TxBytes:        tx,
		GPUs:           s.readNVIDIA(ctx),
	}, nil
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func parseCPUStats(content string) (total, idle uint64, err error) {
	for line := range strings.SplitSeq(content, "\n") {
		if !strings.HasPrefix(line, "cpu ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 9 {
			return 0, 0, &RPCError{Code: "proc", Message: "invalid /proc/stat"}
		}
		for i := 1; i <= 8; i++ {
			v, perr := strconv.ParseUint(fields[i], 10, 64)
			if perr != nil {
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

func readMeminfo() (total, avail uint64, err error) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0, err
	}
	hasAvail := false
	for line := range strings.SplitSeq(string(b), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			total, _ = strconv.ParseUint(fields[1], 10, 64)
		case "MemAvailable:":
			avail, _ = strconv.ParseUint(fields[1], 10, 64)
			hasAvail = true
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
	b, err := os.ReadFile("/proc/net/dev")
	if err != nil {
		return 0, 0
	}
	i := 0
	for line := range strings.SplitSeq(string(b), "\n") {
		i++
		if i <= 2 {
			continue
		}
		line = strings.TrimLeft(line, " ")
		colon := strings.IndexByte(line, ':')
		if colon <= 0 || line[:colon] == "lo" {
			continue
		}
		fields := strings.Fields(line[colon+1:])
		if len(fields) >= 9 {
			r, _ := strconv.ParseUint(fields[0], 10, 64)
			t, _ := strconv.ParseUint(fields[8], 10, 64)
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
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return MachineResult{}, err
	}
	var cpus uint32
	var busy uint64
	hasCPU := false
	for line := range strings.SplitSeq(string(b), "\n") {
		if len(line) > 3 && line[:3] == "cpu" && line[3] >= '0' && line[3] <= '9' {
			cpus++
			continue
		}
		if strings.HasPrefix(line, "cpu ") {
			f := strings.Fields(line)
			if len(f) >= 9 {
				for _, idx := range []int{1, 2, 3, 6, 7} {
					v, _ := strconv.ParseUint(f[idx], 10, 64)
					busy += v
				}
				hasCPU = true
			}
		}
	}
	if !hasCPU {
		return MachineResult{}, &RPCError{Code: "proc", Message: "missing cpu line in /proc/stat"}
	}
	memTotal, memAvail, err := readMeminfo()
	if err != nil {
		return MachineResult{}, err
	}
	rx, tx := readNetDev()
	return MachineResult{
		Arch:           archName(),
		CPUs:           cpus,
		HZ:             clockTicks(),
		BusyTicks:      busy,
		MemoryTotalKiB: memTotal,
		MemoryAvailKiB: memAvail,
		RxBytes:        rx,
		TxBytes:        tx,
		VNCPort:        findVNCPort(),
	}, nil
}

var procNetTCPPaths = []string{"/proc/net/tcp", "/proc/net/tcp6"}

var loopbackHealthClient = &http.Client{
	Timeout: 2 * time.Second,
	Transport: &http.Transport{
		Proxy:               nil,
		MaxIdleConns:        4,
		MaxIdleConnsPerHost: 2,
		IdleConnTimeout:     30 * time.Second,
	},
}

func scanTCPListeners(paths []string, visit func(isV6 bool, host, portHex string, fields []string) bool) {
	for _, path := range paths {
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if scanTCPListenersText(string(b), strings.HasSuffix(path, "6"), visit) {
			return
		}
	}
}

func scanTCPListenersText(content string, isV6 bool, visit func(isV6 bool, host, portHex string, fields []string) bool) bool {
	for line := range strings.SplitSeq(content, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 || f[3] != "0A" {
			continue
		}
		host, portHex, ok := strings.Cut(f[1], ":")
		if !ok {
			continue
		}
		if visit(isV6, host, portHex, f) {
			return true
		}
	}
	return false
}

func loopbackFamily(isV6 bool, h string) string {
	if !isV6 {
		if h == "0100007F" || h == "7F000001" {
			return "127.0.0.1"
		}
		return ""
	}
	switch h {
	case "00000000000000000000000001000000", "00000000000000000000000000000001":
		return "[::1]"
	case "0000000000000000FFFF00000100007F", "00000000000000000000FFFF7F000001":
		return "127.0.0.1"
	}
	return ""
}

func isLoopbackHex(isV6 bool, h string) bool {
	return loopbackFamily(isV6, h) != ""
}

func isLoopbackOrAnyHex(isV6 bool, h string) bool {
	if isLoopbackHex(isV6, h) {
		return true
	}
	if len(h) == 0 {
		return false
	}
	for i := range len(h) {
		if h[i] != '0' {
			return false
		}
	}
	return true
}

func findVNCPort() uint16 {
	return findVNCPortIn(procNetTCPPaths)
}

func findVNCPortIn(paths []string) uint16 {
	var lowest uint16
	scanTCPListeners(paths, func(isV6 bool, host, portHex string, _ []string) bool {
		if !isLoopbackOrAnyHex(isV6, host) {
			return false
		}
		p, err := strconv.ParseUint(portHex, 16, 16)
		if err != nil || p < 5900 || p > 5999 {
			return false
		}
		if lowest == 0 || uint16(p) < lowest {
			lowest = uint16(p)
		}
		return false
	})
	return lowest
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
	if _, err := exec.LookPath("tmux"); err != nil {
		return HealthResult{Status: "unknown", Check: "tmux"}, nil
	}
	out, _ := exec.CommandContext(ctx, "tmux", "display-message", "-p", "-t", p.Target, "#{pane_pid}").Output()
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
		dout, derr := exec.CommandContext(ctx, "docker", "inspect", "--type", "container", "--format", "{{.State.Pid}}", p.Container).Output()
		if derr != nil {
			dout, derr = exec.CommandContext(ctx, "sudo", "-n", "docker", "inspect", "--type", "container", "--format", "{{.State.Pid}}", p.Container).Output()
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
					req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+host+":"+port+path, nil)
					if rerr != nil {
						continue
					}
					if resp, derr := loopbackHealthClient.Do(req); derr == nil {
						_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
						resp.Body.Close()
						if resp.StatusCode >= 200 && resp.StatusCode < 300 {
							state = "ready"
							break
						}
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
	parent := make(map[int]int)
	var hits []int
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		b, err := os.ReadFile(filepath.Join("/proc", e.Name(), "stat"))
		if err != nil {
			continue
		}
		line := string(b)
		open := strings.IndexByte(line, '(')
		closeIdx := strings.LastIndexByte(line, ')')
		if open < 0 || closeIdx <= open || closeIdx+2 >= len(line) {
			continue
		}
		comm := line[open+1 : closeIdx]
		rest := strings.Fields(line[closeIdx+2:])
		if len(rest) < 2 {
			continue
		}
		stat := rest[0]
		ppid, _ := strconv.Atoi(rest[1])
		parent[pid] = ppid
		if !strings.HasPrefix(stat, "Z") && want(comm) {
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
	found := false
	scanTCPListeners(paths, func(isV6 bool, host, _ string, f []string) bool {
		if len(f) >= 10 && isLoopbackHex(isV6, host) && inodes[f[9]] {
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
	var hasV4, hasV6 bool
	scanTCPListeners(paths, func(isV6 bool, host, portHex string, _ []string) bool {
		fam := loopbackFamily(isV6, host)
		if fam == "" {
			return false
		}
		if p, perr := strconv.ParseUint(portHex, 16, 16); perr == nil && uint16(p) == uint16(port) {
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
