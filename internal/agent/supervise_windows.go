//go:build windows

package agent

import (
	"context"
	"errors"
)

func (s *supervisor) runEntry(context.Context, *supervisedEntry) {
	// Guest daemon supervision requires Unix.
}

func errDaemonUnsupported() error {
	return errors.New("guest daemon supervision requires Unix")
}
