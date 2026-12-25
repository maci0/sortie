//go:build windows

package agent

import (
	"context"
	"encoding/json"
	"io"
)

// Daemon is unavailable on Windows guests.
type Daemon struct{}

// NewDaemon returns a placeholder Daemon on Windows.
func NewDaemon(string, string, string) *Daemon { return &Daemon{} }

// Run reports that guest daemon mode requires Unix.
func (*Daemon) Run(context.Context) error { return errDaemonUnsupported() }

func (*Daemon) dispatch(context.Context, string, json.RawMessage) (any, bool, error) {
	return nil, false, nil
}

// ProxyStdio reports that guest daemon mode requires Unix.
func ProxyStdio(context.Context, string, io.Reader, io.Writer) error {
	return errDaemonUnsupported()
}
