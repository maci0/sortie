//go:build linux

package agent

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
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
		GPUs:           readNVIDIA(ctx),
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
	for i, line := range strings.Split(string(b), "\n") {
		if i < 2 {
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

func readNVIDIA(ctx context.Context) []GPUStats {
	bin, err := exec.LookPath("nvidia-smi")
	if err != nil {
		return nil
	}
	gctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(gctx, bin, "--query-gpu=index,name,utilization.gpu,memory.used,memory.total", "--format=csv,noheader,nounits").Output()
	if err != nil {
		return nil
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
	return gpus
}

func archName(ctx context.Context) string {
	if out, err := exec.CommandContext(ctx, "uname", "-m").Output(); err == nil {
		if s := strings.TrimSpace(string(out)); s != "" {
			return s
		}
	}
	return runtime.GOARCH
}

func handleInventory(ctx context.Context) (InventoryResult, error) {
	memTotal, _, _ := readMeminfo()
	_, diskTotal, _ := rootDiskKiB()
	return InventoryResult{
		OS:             "Linux",
		Arch:           archName(ctx),
		LogicalCPUs:    uint64(runtime.NumCPU()),
		MemoryTotalKiB: memTotal,
		DiskTotalKiB:   diskTotal,
	}, nil
}

func handleMachine(ctx context.Context) (MachineResult, error) {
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
	hz := uint64(100)
	if out, err := exec.CommandContext(ctx, "getconf", "CLK_TCK").Output(); err == nil {
		if v, err := strconv.ParseUint(strings.TrimSpace(string(out)), 10, 64); err == nil && v > 0 {
			hz = v
		}
	}
	memTotal, memAvail, err := readMeminfo()
	if err != nil {
		return MachineResult{}, err
	}
	rx, tx := readNetDev()
	return MachineResult{
		Arch:           archName(ctx),
		CPUs:           cpus,
		HZ:             hz,
		BusyTicks:      busy,
		MemoryTotalKiB: memTotal,
		MemoryAvailKiB: memAvail,
		RxBytes:        rx,
		TxBytes:        tx,
		VNCPort:        findVNCPort(),
	}, nil
}

func findVNCPort() uint16 {
	var lowest uint16
	for _, path := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		for line := range strings.SplitSeq(string(b), "\n") {
			f := strings.Fields(line)
			if len(f) < 4 || f[3] != "0A" {
				continue
			}
			host, portHex, ok := strings.Cut(f[1], ":")
			if !ok {
				continue
			}
			if !isLoopbackOrAnyHex(host) {
				continue
			}
			p, err := strconv.ParseUint(portHex, 16, 16)
			if err != nil || p < 5900 || p > 5999 {
				continue
			}
			if lowest == 0 || uint16(p) < lowest {
				lowest = uint16(p)
			}
		}
	}
	return lowest
}

func isLoopbackOrAnyHex(h string) bool {
	if h == "0100007F" || h == "7F000001" {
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

	var want *regexp.Regexp
	switch p.Profile {
	case "gauntlet":
		want = regexp.MustCompile(`^gauntlet$`)
	case "bench", "geekbench":
		want = regexp.MustCompile(`^(profile|python[0-9.]*)$`)
	case "blender":
		want = regexp.MustCompile(`^blender$`)
	case "ghrunner":
		want = regexp.MustCompile(`^Runner\.Listener$`)
	case "k0s":
		want = regexp.MustCompile(`^kubelet$`)
	case "nomad":
		want = regexp.MustCompile(`^nomad$`)
	case "paseo":
		want = regexp.MustCompile(`^paseo-bun$`)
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
		want = regexp.MustCompile(`.`)
	}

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
			if portListeningLoopback(port) {
				state = "starting"
				hc := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil}}
				req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:"+port+path, nil)
				if rerr == nil {
					if resp, derr := hc.Do(req); derr == nil {
						resp.Body.Close()
						if resp.StatusCode >= 200 && resp.StatusCode < 300 {
							state = "ready"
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

func findMatchingPIDs(panePID, rootPID int, isImage bool, want *regexp.Regexp) ([]int, error) {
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
		if !strings.HasPrefix(stat, "Z") && want.MatchString(comm) {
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
	if len(inodes) == 0 {
		return false
	}
	b, err := os.ReadFile("/proc/net/tcp")
	if err != nil {
		return false
	}
	for line := range strings.SplitSeq(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 10 || f[3] != "0A" {
			continue
		}
		host, _, ok := strings.Cut(f[1], ":")
		if ok && (host == "0100007F" || host == "7F000001") && inodes[f[9]] {
			return true
		}
	}
	return false
}

func portListeningLoopback(portStr string) bool {
	port, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil {
		return false
	}
	b, err := os.ReadFile("/proc/net/tcp")
	if err != nil {
		return false
	}
	for line := range strings.SplitSeq(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 4 || f[3] != "0A" {
			continue
		}
		host, portHex, ok := strings.Cut(f[1], ":")
		if !ok || (host != "0100007F" && host != "7F000001") {
			continue
		}
		if p, perr := strconv.ParseUint(portHex, 16, 16); perr == nil && uint16(p) == uint16(port) {
			return true
		}
	}
	return false
}
