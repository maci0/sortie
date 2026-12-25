//go:build windows

package vm

import (
	"context"
	"errors"

	"github.com/maci0/sortie/internal/retry"
)

func dialMux(context.Context, string, Conn, string, retry.Policy) (*VM, bool, bool, error) {
	return nil, false, false, nil
}

// MuxStatus is unsupported on Windows.
func MuxStatus(context.Context, string) ([]MuxConnInfo, error) {
	return nil, errors.New("SSH mux daemon requires Linux or macOS")
}

// MuxStop is unsupported on Windows.
func MuxStop(context.Context, string) error {
	return errors.New("SSH mux daemon requires Linux or macOS")
}

// MuxEvict is a no-op on Windows.
func MuxEvict(context.Context, Conn) {}
