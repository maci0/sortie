//go:build darwin

package agent

import (
	"context"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

func (s *Server) handleStats(context.Context) (StatsResult, error) {
	return StatsResult{}, &RPCError{Code: "unsupported", Message: "stats requires Linux"}
}

func handleInventory(ctx context.Context) (InventoryResult, error) {
	if err := ctx.Err(); err != nil {
		return InventoryResult{}, err
	}
	arch := runtime.GOARCH
	if out, err := exec.CommandContext(ctx, "uname", "-m").Output(); err == nil {
		if v := strings.TrimSpace(string(out)); v != "" {
			arch = v
		}
	}
	if err := ctx.Err(); err != nil {
		return InventoryResult{}, err
	}
	var memKiB uint64
	if out, err := exec.CommandContext(ctx, "sysctl", "-n", "hw.memsize").Output(); err == nil {
		if b, err := strconv.ParseUint(strings.TrimSpace(string(out)), 10, 64); err == nil {
			memKiB = b / 1024
		}
	}
	if err := ctx.Err(); err != nil {
		return InventoryResult{}, err
	}
	var diskKiB uint64
	var fs syscall.Statfs_t
	if err := syscall.Statfs("/", &fs); err == nil {
		diskKiB = (fs.Blocks * uint64(fs.Bsize)) / 1024
	}
	return InventoryResult{
		OS:             "Darwin",
		Arch:           arch,
		LogicalCPUs:    uint64(runtime.NumCPU()),
		MemoryTotalKiB: memKiB,
		DiskTotalKiB:   diskKiB,
	}, nil
}

func handleMachine(context.Context) (MachineResult, error) {
	return MachineResult{}, &RPCError{Code: "unsupported", Message: "machine requires Linux"}
}

func handleHealth(context.Context, HealthParams) (HealthResult, error) {
	return HealthResult{}, &RPCError{Code: "unsupported", Message: "health requires Linux"}
}
