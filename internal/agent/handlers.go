package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

func (s *Server) dispatch(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	switch method {
	case "ping":
		return PingResult{Version: s.version, OS: runtime.GOOS, Arch: runtime.GOARCH, PID: os.Getpid()}, nil
	case "stats":
		return s.handleStats(ctx)
	case "inventory":
		return handleInventory(ctx)
	case "machine":
		return handleMachine(ctx)
	case "run_state":
		var p RunStateParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, &RPCError{Code: "invalid_params", Message: err.Error()}
		}
		return handleRunState(ctx, p)
	case "health":
		var p HealthParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, &RPCError{Code: "invalid_params", Message: err.Error()}
		}
		return handleHealth(ctx, p)
	case "sync_inspect":
		var p SyncInspectParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, &RPCError{Code: "invalid_params", Message: err.Error()}
		}
		return handleSyncInspect(ctx, p)
	case "log_tail":
		var p LogTailParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, &RPCError{Code: "invalid_params", Message: err.Error()}
		}
		return readLogTail(p.Dir, p.MaxBytes)
	case "daemon_info", "supervise_set", "supervise_cancel", "supervise_list", "events", "metrics_history", "daemon_stop":
		if s.daemon == nil {
			return nil, &RPCError{Code: "not_daemon", Message: "sortie-agent is not running in daemon mode"}
		}
		res, handled, err := s.daemon.dispatch(ctx, method, raw)
		if !handled {
			return nil, &RPCError{Code: "method_not_found", Message: "unknown method: " + method}
		}
		return res, err
	default:
		return nil, &RPCError{Code: "method_not_found", Message: "unknown method: " + method}
	}
}

func expandTilde(p string) string {
	if p == "~" {
		if h, err := os.UserHomeDir(); err == nil {
			return h
		}
	} else if strings.HasPrefix(p, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, filepath.FromSlash(p[2:]))
		}
	}
	return p
}

func handleRunState(ctx context.Context, p RunStateParams) (RunStateResult, error) {
	dir := expandTilde(p.Dir)
	check := func() (string, bool) {
		if b, err := os.ReadFile(filepath.Join(dir, "exit-code")); err == nil {
			return "exited " + strings.TrimSpace(string(b)), true
		}
		if exec.CommandContext(ctx, "tmux", "has-session", "-t", p.Target).Run() == nil {
			return "running", true
		}
		return "", false
	}
	if st, ok := check(); ok {
		return RunStateResult{State: st}, nil
	}
	controlled := false
	lockFile := filepath.Join(dir, ".control.lock")
	if _, err := exec.LookPath("flock"); err == nil {
		if _, err := os.Stat(lockFile); err == nil {
			if err := exec.CommandContext(ctx, "flock", "-sn", lockFile, "true").Run(); err != nil {
				if ee, ok := errors.AsType[*exec.ExitError](err); ok && ee.ExitCode() == 1 {
					controlled = true
				}
			}
		}
	} else if fi, err := os.Stat(filepath.Join(dir, ".control")); err == nil && time.Since(fi.ModTime()) < 5*time.Minute {
		controlled = true
	}
	if controlled {
		return RunStateResult{State: "running"}, nil
	}
	if st, ok := check(); ok {
		return RunStateResult{State: st}, nil
	}
	return RunStateResult{State: "gone"}, nil
}

func syncCheckAncestors(root string) error {
	clean := filepath.Clean(root)
	var ancestors []string
	parent := filepath.Dir(clean)
	for parent != clean && parent != "." && parent != string(filepath.Separator) {
		ancestors = append(ancestors, parent)
		next := filepath.Dir(parent)
		if next == parent {
			break
		}
		parent = next
	}
	for _, a := range slices.Backward(ancestors) {

		if fi, err := os.Lstat(a); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			return &RPCError{Code: "symlink", Message: a + " is a symbolic link"}
		}
	}
	return nil
}

func handleSyncInspect(ctx context.Context, p SyncInspectParams) (SyncInspectResult, error) {
	root := expandTilde(p.Root)
	if err := syncCheckAncestors(root); err != nil {
		return SyncInspectResult{}, err
	}
	res := SyncInspectResult{
		ExistingDirs: []int{},
		Files:        make(map[int]SyncRemoteFile),
	}
	for i, rel := range p.Dirs {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		target := root
		if rel != "." {
			target = filepath.Join(root, filepath.FromSlash(rel))
		}
		fi, err := os.Lstat(target)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return res, err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return res, &RPCError{Code: "symlink", Message: target + " is a symbolic link"}
		}
		if !fi.IsDir() {
			return res, &RPCError{Code: "not_dir", Message: target + " is not a directory"}
		}
		res.ExistingDirs = append(res.ExistingDirs, i)
	}
	for i, rel := range p.Files {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		target := root
		if rel != "." {
			target = filepath.Join(root, filepath.FromSlash(rel))
		}
		fi, err := os.Lstat(target)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return res, err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return res, &RPCError{Code: "symlink", Message: target + " is a symbolic link"}
		}
		if !fi.Mode().IsRegular() {
			return res, &RPCError{Code: "not_file", Message: target + " is not a regular file"}
		}
		sum, err := hashFileSHA256(ctx, target)
		if err != nil {
			return res, err
		}
		res.Files[i] = SyncRemoteFile{
			Exec: fi.Mode()&0100 != 0,
			Sum:  sum,
		}
	}
	return res, nil
}

func hashFileSHA256(ctx context.Context, path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 32*1024)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, rerr := f.Read(buf)
		if n > 0 {
			_, _ = h.Write(buf[:n])
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", rerr
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
