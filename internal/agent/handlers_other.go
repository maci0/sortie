//go:build !linux && !darwin

package agent

import (
	"context"
	"runtime"
)

func (s *Server) handleStats(context.Context) (StatsResult, error) {
	return StatsResult{}, &RPCError{Code: "unsupported", Message: "stats requires Linux"}
}

func handleInventory(context.Context) (InventoryResult, error) {
	return InventoryResult{
		OS:          runtime.GOOS,
		Arch:        runtime.GOARCH,
		LogicalCPUs: uint64(runtime.NumCPU()),
	}, nil
}

func handleMachine(context.Context) (MachineResult, error) {
	return MachineResult{}, &RPCError{Code: "unsupported", Message: "machine requires Linux"}
}

func handleHealth(context.Context, HealthParams) (HealthResult, error) {
	return HealthResult{}, &RPCError{Code: "unsupported", Message: "health requires Linux"}
}
