//go:build windows

package cli

import (
	"context"
	"errors"
	"time"
)

const muxProcessName = "sortie-ssh-mux"

func muxMain(context.Context, []string) int { return 1 }

func (a *App) muxStart(context.Context, time.Duration, bool) error {
	return errors.New("sortie mux requires Linux or macOS")
}

func (a *App) muxStatus(context.Context) error {
	return errors.New("sortie mux requires Linux or macOS")
}

func (a *App) muxStop(context.Context) error {
	return errors.New("sortie mux requires Linux or macOS")
}

func configureMuxFromEnv() error { return nil }
