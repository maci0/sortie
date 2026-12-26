//go:build windows

package agent

import (
	"context"
	"encoding/json"
	"io"
	"os"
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

func openNoFollowRegular(path string) (*os.File, os.FileInfo, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return nil, nil, &RPCError{Code: "symlink", Message: path + " is a symbolic link"}
	}
	if !fi.Mode().IsRegular() {
		return nil, nil, &RPCError{Code: "not_file", Message: path + " is not a regular file"}
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if !st.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil, &RPCError{Code: "not_file", Message: path + " is not a regular file"}
	}
	return f, st, nil
}

func openAppendNoFollow(path string, perm os.FileMode) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, perm)
}
