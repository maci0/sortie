package cli

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
)

func init() {
	addCommand((*App).sync, "sync ID LOCAL REMOTE", "Upload changed files over SSH, preserving remote-only entries.", "sync worker ./src '~/src'", "idempotent", []schemaArg{
		requiredIDArg, {Name: "LOCAL", Type: "path", Required: true, Description: "local file or directory"},
		{Name: "REMOTE", Type: "path", Required: true, Description: "remote destination"},
	}, str("id"), integer("uploaded"))
}

func (a *App) sync(ctx context.Context, args []string) error {
	if len(args) != 3 {
		return usageErrf("sync expects ID LOCAL REMOTE with a remote file or subdirectory")
	}
	if args[0] == "" {
		return errEmptyID
	}
	if args[1] == "" {
		return usageErrf("sync needs a nonempty LOCAL path")
	}
	if !validSyncPath(args[2]) {
		return usageErrf("sync REMOTE expects a remote file or subdirectory")
	}
	s, err := a.resolve(ctx, args[0])
	if err != nil {
		return err
	}
	if err := validateSyncLocal(ctx, args[1], path.Clean(args[2])); err != nil {
		return err
	}
	v, err := vm.Dial(ctx, connOf(s))
	if err != nil {
		return err
	}
	defer v.Close()
	uploaded, err := syncTree(ctx, v, args[1], path.Clean(args[2]))
	if err != nil {
		return err
	}
	if a.json {
		return a.emit(map[string]any{"id": s.ID, "uploaded": uploaded})
	}
	fmt.Fprintf(a.Out, "%s: uploaded %d files\n", s.ID, uploaded)
	return nil
}

func validateSyncLocal(ctx context.Context, local, dst string) error {
	local = filepath.Clean(local)
	return filepath.WalkDir(local, func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("sync %s: %w", textbound.DisplayPath(file), textbound.RedactFSErr(err))
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(local, file)
		if err != nil {
			return err
		}
		target := path.Join(dst, filepath.ToSlash(rel))
		if !validSyncPath(target) {
			return usageErrf("invalid path in sync source")
		}
		if !entry.IsDir() && !entry.Type().IsRegular() {
			return fmt.Errorf("sync %s: %w", textbound.DisplayPath(file), usageErrf("sync accepts only regular files and directories"))
		}
		return nil
	})
}

func validSyncPath(p string) bool {
	if p == "" || textbound.HasControl(p) || strings.HasPrefix(p, "~") && !strings.HasPrefix(p, "~/") {
		return false
	}
	for part := range strings.SplitSeq(p, "/") {
		if part == ".." {
			return false
		}
	}
	p = path.Clean(p)
	return p != "." && p != "/" && p != "~"
}

// syncRequire is a shell command that fails, saying that p is problem, unless one of tests holds for p.
func syncRequire(p, problem string, tests ...string) string {
	q := remote.Path(p)
	var out strings.Builder
	for _, test := range tests {
		out.WriteString("test " + test + " " + q + " || ")
	}
	return "{ " + out.String() + "{ printf '%s is " + problem + "\\n' " + q + " >&2; false; }; }"
}

func syncNoLink(p string) string { return syncRequire(p, "a symbolic link", "! -L") }

// Check the destination's ancestors before any command can follow a link.
func syncParents(p string) string {
	parent := path.Dir(p)
	var checks []string
	for parent != "." && parent != "/" && parent != "~" {
		checks = append(checks, syncNoLink(parent)+" && ")
		parent = path.Dir(parent)
	}
	// Check root first to avoid traversing rejected links.
	var out strings.Builder
	for _, check := range slices.Backward(checks) {
		out.WriteString(check)
	}
	return out.String()
}

func syncTree(ctx context.Context, v *vm.VM, local, dst string) (int, error) {
	local = filepath.Clean(local)
	uploaded := 0
	err := filepath.WalkDir(local, func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(local, file)
		if err != nil {
			return err
		}
		target := path.Join(dst, filepath.ToSlash(rel))
		if !validSyncPath(target) {
			return usageErrf("invalid path in sync source")
		}
		switch {
		case entry.IsDir():
			err = runTransfer(ctx, v, syncParents(target)+syncNoLink(target)+" && umask 077 && mkdir -p -- "+remote.Path(target), nil, nil)
		case entry.Type().IsRegular():
			var changed bool
			changed, err = syncUploadFile(ctx, v, file, target)
			if changed {
				uploaded++
			}
		default:
			err = usageErrf("sync accepts only regular files and directories")
		}
		if err != nil {
			return fmt.Errorf("sync %s: %w", textbound.DisplayPath(file), err)
		}
		return nil
	})
	return uploaded, err
}

// localExecBits is false where the file system reports no executable bit, so a missing one says nothing. A var for tests.
var localExecBits = runtime.GOOS != "windows"

const syncDigest = "{ if command -v sha256sum >/dev/null; then sha256sum; else shasum -a 256; fi; } < "

func syncUploadFile(ctx context.Context, v *vm.VM, local, dst string) (bool, error) {
	f, err := textbound.OpenNoFollowRegular(local)
	if err != nil {
		return false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return false, err
	}
	sum, _, err := copyHash(ctx, f)
	if err != nil {
		return false, err
	}
	mode, executable := os.FileMode(0600), "test ! -x "
	if info.Mode()&0100 != 0 {
		mode, executable = 0700, "test -x "
	}
	if !localExecBits {
		executable = "test -e "
	}
	q := remote.Path(dst)
	guard := syncParents(dst) + syncNoLink(dst) + " && " + syncRequire(dst, "not a regular file", "! -e", "-f")
	got, err := v.LongOutputCtx(ctx, guard+" && { if test -f "+q+" && "+executable+q+"; then "+syncDigest+q+"; fi; }")
	if err != nil || first(strings.Fields(got)) == sum {
		return false, err
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return false, err
	}
	stage := path.Join(path.Dir(dst), ".sortie-sync-"+rand.Text())
	staged := remote.Path(stage)
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), rollbackTimeout)
		defer cancel()
		// UploadCtx writes to a file of its own beside the stage. After a dropped network its shell can hold
		// that file for hours. sh, since zsh refuses a pattern without a match.
		_ = v.CleanupCtx(cleanup, syncParents(stage)+`sh -c 'rm -f -- "$0" "$0".sortie-upload-*' `+staged)
	}()
	if err = v.UploadCtx(ctx, syncOperand(stage), mode, f); err != nil {
		return false, err
	}
	got, err = v.LongOutputCtx(ctx, syncDigest+staged)
	if err != nil {
		return false, err
	}
	if first(strings.Fields(got)) != sum {
		return false, fmt.Errorf("staged file checksum mismatch")
	}
	if !localExecBits {
		guard += " && { ! test -x " + q + " || chmod u+x " + remote.Path(syncOperand(stage)) + "; }"
	}
	if err = runTransfer(ctx, v, guard+" && mv -fT -- "+staged+" "+q, nil, nil); err != nil {
		return false, err
	}
	return true, nil
}

// UploadCtx uses dirname without an option terminator.
func syncOperand(p string) string {
	if strings.HasPrefix(p, "-") {
		return "./" + p
	}
	return p
}
