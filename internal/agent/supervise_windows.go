//go:build windows

package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"
)

func (s *supervisor) runEntry(context.Context, *supervisedEntry) {
	// Guest daemon supervision requires Unix.
}

func controlLockHeld(dir string) bool {
	fi, err := os.Stat(filepath.Join(dir, ".control"))
	return err == nil && time.Since(fi.ModTime()) < 5*time.Minute
}

func errDaemonUnsupported() error {
	return errors.New("guest daemon supervision requires Unix")
}
