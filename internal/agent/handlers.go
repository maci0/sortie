package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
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
		s.lastQuery.Store(time.Now().UnixNano())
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
	if err := ctx.Err(); err != nil {
		return RunStateResult{}, err
	}
	dir := expandTilde(p.Dir)
	check := func() (string, bool) {
		if b, err := os.ReadFile(filepath.Join(dir, "exit-code")); err == nil {
			return "exited " + strings.TrimSpace(string(b)), true
		}
		if p.Target != "" && exec.CommandContext(ctx, "tmux", "has-session", "-t", p.Target).Run() == nil {
			return "running", true
		}
		return "", false
	}
	if st, ok := check(); ok {
		return RunStateResult{State: st}, nil
	}
	if err := ctx.Err(); err != nil {
		return RunStateResult{}, err
	}
	if controlLockHeld(dir) {
		return RunStateResult{State: "running"}, nil
	}
	if st, ok := check(); ok {
		return RunStateResult{State: st}, nil
	}
	if err := ctx.Err(); err != nil {
		return RunStateResult{}, err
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

func validateSyncRel(rel string) (string, error) {
	if rel == "." {
		return ".", nil
	}
	if rel == "" || strings.ContainsRune(rel, '\x00') {
		return "", &RPCError{Code: "invalid_params", Message: "invalid relative sync path"}
	}
	for part := range strings.SplitSeq(rel, "/") {
		if part == ".." {
			return "", &RPCError{Code: "invalid_params", Message: "sync path escapes root"}
		}
	}
	local := filepath.FromSlash(rel)
	if !filepath.IsLocal(local) {
		return "", &RPCError{Code: "invalid_params", Message: "sync path escapes root"}
	}
	return filepath.Clean(local), nil
}

func handleSyncInspect(ctx context.Context, p SyncInspectParams) (SyncInspectResult, error) {
	if strings.TrimSpace(p.Root) == "" {
		return SyncInspectResult{}, &RPCError{Code: "invalid_params", Message: "sync root is required"}
	}
	root := filepath.Clean(expandTilde(p.Root))
	if err := syncCheckAncestors(root); err != nil {
		return SyncInspectResult{}, err
	}
	res := SyncInspectResult{
		ExistingDirs: []int{},
		Files:        make(map[int]SyncRemoteFile),
	}
	checkedDirs := make(map[string]bool)
	checkParents := func(rel string) (string, bool, error) {
		if err := ctx.Err(); err != nil {
			return "", false, err
		}
		cleanRel, err := validateSyncRel(rel)
		if err != nil {
			return "", false, err
		}
		if cleanRel == "." {
			return root, true, nil
		}
		target := filepath.Join(root, cleanRel)
		// Walk from root down to filepath.Dir(target) without following symlinks.
		var parents []string
		for cur := filepath.Dir(target); ; cur = filepath.Dir(cur) {
			parents = append(parents, cur)
			if cur == root {
				break
			}
			next := filepath.Dir(cur)
			if next == cur {
				break
			}
		}
		for _, comp := range slices.Backward(parents) {
			if checkedDirs[comp] {
				continue
			}
			fi, err := os.Lstat(comp)
			if errors.Is(err, os.ErrNotExist) {
				return "", false, nil
			}
			if err != nil {
				return "", false, err
			}
			if fi.Mode()&os.ModeSymlink != 0 {
				return "", false, &RPCError{Code: "symlink", Message: comp + " is a symbolic link"}
			}
			if !fi.IsDir() {
				return "", false, &RPCError{Code: "not_dir", Message: comp + " is not a directory"}
			}
			checkedDirs[comp] = true
		}
		return target, true, nil
	}
	for i, rel := range p.Dirs {
		target, exists, err := checkParents(rel)
		if err != nil {
			return res, err
		}
		if !exists {
			continue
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
		checkedDirs[target] = true
		res.ExistingDirs = append(res.ExistingDirs, i)
	}
	var h hash.Hash
	var buf []byte
	for i, rel := range p.Files {
		target, exists, err := checkParents(rel)
		if err != nil {
			return res, err
		}
		if !exists {
			continue
		}
		f, fi, err := openNoFollowRegular(target)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return res, err
		}
		if h == nil {
			h = sha256.New()
			buf = make([]byte, 32*1024)
		}
		sum, err := hashOpenFileSHA256(ctx, f, h, buf)
		_ = f.Close()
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

func hashOpenFileSHA256(ctx context.Context, f *os.File, h hash.Hash, buf []byte) (string, error) {
	h.Reset()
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
