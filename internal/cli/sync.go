package cli

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/maci0/sortie/internal/agent"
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
	v, err := a.dialVM(ctx, s)
	if err != nil {
		return err
	}
	defer v.Close()
	uploaded, err := syncTreeWith(ctx, v, args[1], path.Clean(args[2]), a.openAgent)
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

// localExecBits is false where the file system reports no executable bit, so a missing one says nothing. A var for tests.
var localExecBits = runtime.GOOS != "windows"

type syncLocalFile struct {
	local string
	rel   string
	sum   string
	exec  bool
}

type syncRemoteFile struct {
	exec bool
	sum  string
}

type syncUploadItem struct {
	file       syncLocalFile
	remoteExec bool
}

const syncInspectLimit = 32 << 20

type boundedBuffer struct {
	buf bytes.Buffer
	max int
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > b.max {
		return 0, fmt.Errorf("output exceeds %d byte limit", b.max)
	}
	return b.buf.Write(p)
}

func collectSyncLocal(ctx context.Context, local, dst string) (dirs []string, files []syncLocalFile, err error) {
	local = filepath.Clean(local)
	err = filepath.WalkDir(local, func(file string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return fmt.Errorf("sync %s: %w", textbound.DisplayPath(file), textbound.RedactFSErr(walkErr))
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(local, file)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		target := path.Join(dst, relSlash)
		if !validSyncPath(target) {
			return fmt.Errorf("sync %s: %w", textbound.DisplayPath(file), usageErrf("invalid path in sync source"))
		}
		switch {
		case entry.IsDir():
			dirs = append(dirs, relSlash)
		case entry.Type().IsRegular():
			f, err := textbound.OpenNoFollowRegular(file)
			if err != nil {
				return fmt.Errorf("sync %s: %w", textbound.DisplayPath(file), err)
			}
			info, err := f.Stat()
			if err != nil {
				f.Close()
				return fmt.Errorf("sync %s: %w", textbound.DisplayPath(file), err)
			}
			sum, _, err := copyHash(ctx, f)
			f.Close()
			if err != nil {
				return fmt.Errorf("sync %s: %w", textbound.DisplayPath(file), err)
			}
			files = append(files, syncLocalFile{local: file, rel: relSlash, sum: sum, exec: info.Mode()&0100 != 0})
		default:
			return fmt.Errorf("sync %s: %w", textbound.DisplayPath(file), usageErrf("sync accepts only regular files and directories"))
		}
		return nil
	})
	return dirs, files, err
}

const syncInspectScript = `root=$1
_sha() { if command -v sha256sum >/dev/null; then sha256sum; else shasum -a 256; fi; }
while IFS= read -r line; do
    kind=${line%% *}
    rest=${line#* }
    idx=${rest%% *}
    rel=${rest#* }
    case "$rel" in
        .) p=$root ;;
        *) p=$root/$rel ;;
    esac
    if [ -L "$p" ]; then printf '%s is a symbolic link\n' "$p" >&2; exit 1; fi
    case "$kind" in
        D)
            if [ -e "$p" ] && [ ! -d "$p" ]; then printf '%s is not a directory\n' "$p" >&2; exit 1; fi
            if [ -d "$p" ]; then printf 'D %s\n' "$idx"; fi ;;
        F)
            if [ -e "$p" ] && [ ! -f "$p" ]; then printf '%s is not a regular file\n' "$p" >&2; exit 1; fi
            if [ -f "$p" ]; then
                x=0
                [ -x "$p" ] && x=1
                _h=$(_sha < "$p") || exit 1
                printf 'F %s %s %s\n' "$idx" "$x" "${_h%% *}"
            fi ;;
    esac
done`

func syncInspect(ctx context.Context, v *vm.VM, dst string, dirs []string, files []syncLocalFile) (map[int]bool, map[int]syncRemoteFile, error) {
	var in strings.Builder
	for i, d := range dirs {
		fmt.Fprintf(&in, "D %d %s\n", i, d)
	}
	for i, f := range files {
		fmt.Fprintf(&in, "F %d %s\n", i, f.rel)
	}
	cmd := syncParents(dst) + "sh -c " + remote.Quote(syncInspectScript) + " sh " + remote.Path(dst)
	out := boundedBuffer{max: syncInspectLimit}
	if err := runTransfer(ctx, v, cmd, strings.NewReader(in.String()), &out); err != nil {
		return nil, nil, err
	}
	existingDirs := make(map[int]bool)
	remoteFiles := make(map[int]syncRemoteFile)
	for line := range strings.SplitSeq(out.buf.String(), "\n") {
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		switch fields[0] {
		case "D":
			if len(fields) != 2 {
				return nil, nil, errors.New("invalid sync inspect response")
			}
			idx, err := strconv.Atoi(fields[1])
			if err != nil || idx < 0 || idx >= len(dirs) {
				return nil, nil, errors.New("invalid sync inspect directory index")
			}
			existingDirs[idx] = true
		case "F":
			if len(fields) != 4 || (fields[2] != "0" && fields[2] != "1") {
				return nil, nil, errors.New("invalid sync inspect response")
			}
			idx, err := strconv.Atoi(fields[1])
			if err != nil || idx < 0 || idx >= len(files) {
				return nil, nil, errors.New("invalid sync inspect file index")
			}
			remoteFiles[idx] = syncRemoteFile{exec: fields[2] == "1", sum: fields[3]}
		default:
			return nil, nil, errors.New("invalid sync inspect response")
		}
	}
	return existingDirs, remoteFiles, nil
}

const syncMkdirScript = `root=$1
while IFS= read -r rel; do
    case "$rel" in
        .) p=$root ;;
        *) p=$root/$rel ;;
    esac
    if [ -L "$p" ]; then printf '%s is a symbolic link\n' "$p" >&2; exit 1; fi
    if [ -e "$p" ] && [ ! -d "$p" ]; then printf '%s is not a directory\n' "$p" >&2; exit 1; fi
    umask 077 && mkdir -p -- "$p" || exit 1
done`

const syncPublishScript = `root=$1 stage=$2 archive=$3 want=$4 preserve=$5
_sha() { if command -v sha256sum >/dev/null; then sha256sum; else shasum -a 256; fi; }
got=$(_sha < "$archive") || exit 1
if [ "${got%% *}" != "$want" ]; then
    echo "staged archive checksum mismatch" >&2
    exit 1
fi
umask 077 && mkdir -- "$stage" && tar -xf "$archive" -C "$stage" || exit 1
while IFS= read -r line; do
    kind=${line%% *}
    rest=${line#* }
    case "$kind" in
        D)
            rel=$rest
            case "$rel" in
                .) p=$root ;;
                *) p=$root/$rel ;;
            esac
            if [ -L "$p" ]; then printf '%s is a symbolic link\n' "$p" >&2; exit 1; fi
            if [ -e "$p" ] && [ ! -d "$p" ]; then printf '%s is not a directory\n' "$p" >&2; exit 1; fi
            mkdir -p -- "$p" || exit 1 ;;
        F)
            idx=${rest%% *}
            rel=${rest#* }
            case "$rel" in
                .) p=$root ;;
                *) p=$root/$rel ;;
            esac
            if [ -L "$p" ]; then printf '%s is a symbolic link\n' "$p" >&2; exit 1; fi
            if [ -e "$p" ] && [ ! -f "$p" ]; then printf '%s is not a regular file\n' "$p" >&2; exit 1; fi
            if [ "$preserve" = 1 ] && [ -x "$p" ]; then
                chmod u+x -- "$stage/$idx" || exit 1
            fi
            mv -fT -- "$stage/$idx" "$p" || exit 1 ;;
    esac
done
rm -rf -- "$stage" "$archive"`

func syncTree(ctx context.Context, v *vm.VM, local, dst string) (int, error) {
	return syncTreeWith(ctx, v, local, dst, nil)
}

func syncTreeWith(ctx context.Context, v *vm.VM, local, dst string, openAgent func(context.Context, *vm.VM) (*agent.Client, error)) (int, error) {
	dirs, files, err := collectSyncLocal(ctx, local, dst)
	if err != nil {
		return 0, err
	}
	var existingDirs map[int]bool
	var remoteFiles map[int]syncRemoteFile
	inspected := false
	if openAgent != nil && agentEnabled() {
		ag, aerr := openAgent(ctx, v)
		if aerr != nil {
			return 0, aerr
		}
		if ag != nil {
			fileRels := make([]string, len(files))
			for i, f := range files {
				fileRels[i] = f.rel
			}
			var si agent.SyncInspectResult
			ierr := ag.Call(ctx, "sync_inspect", agent.SyncInspectParams{Root: dst, Dirs: dirs, Files: fileRels}, &si)
			ag.Close()
			if ierr == nil {
				existingDirs = make(map[int]bool, len(si.ExistingDirs))
				for _, idx := range si.ExistingDirs {
					existingDirs[idx] = true
				}
				remoteFiles = make(map[int]syncRemoteFile, len(si.Files))
				for idx, rf := range si.Files {
					remoteFiles[idx] = syncRemoteFile{exec: rf.Exec, sum: rf.Sum}
				}
				inspected = true
			} else {
				var re *agent.RPCError
				if !errors.As(ierr, &re) || (re.Code != "unsupported" && re.Code != "method_not_found") {
					return 0, ierr
				}
			}
		}
	}
	if !inspected {
		existingDirs, remoteFiles, err = syncInspect(ctx, v, dst, dirs, files)
		if err != nil {
			return 0, err
		}
	}
	var missingDirs []string
	for i, d := range dirs {
		if !existingDirs[i] {
			missingDirs = append(missingDirs, d)
		}
	}
	var changed []syncUploadItem
	for i, f := range files {
		rf, ok := remoteFiles[i]
		if ok && rf.sum == f.sum && (!localExecBits || rf.exec == f.exec) {
			continue
		}
		changed = append(changed, syncUploadItem{file: f, remoteExec: rf.exec})
	}
	if len(missingDirs) == 0 && len(changed) == 0 {
		return 0, nil
	}
	if len(changed) == 0 {
		var in strings.Builder
		for _, d := range missingDirs {
			in.WriteString(d)
			in.WriteByte('\n')
		}
		cmd := syncParents(dst) + "sh -c " + remote.Quote(syncMkdirScript) + " sh " + remote.Path(dst)
		if err := runTransfer(ctx, v, cmd, strings.NewReader(in.String()), nil); err != nil {
			return 0, err
		}
		return 0, nil
	}

	tmp, err := os.CreateTemp("", "sortie-sync-*")
	if err != nil {
		return 0, err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	sum := sha256.New()
	tw := tar.NewWriter(io.MultiWriter(tmp, sum))
	for i, item := range changed {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		f, err := textbound.OpenNoFollowRegular(item.file.local)
		if err != nil {
			return 0, fmt.Errorf("sync %s: %w", textbound.DisplayPath(item.file.local), err)
		}
		info, err := f.Stat()
		if err != nil {
			f.Close()
			return 0, fmt.Errorf("sync %s: %w", textbound.DisplayPath(item.file.local), err)
		}
		mode := int64(0600)
		if item.file.exec || (!localExecBits && item.remoteExec) {
			mode = 0700
		}
		hdr := &tar.Header{Name: strconv.Itoa(i), Mode: mode, Typeflag: tar.TypeReg, Size: info.Size()}
		if err := tw.WriteHeader(hdr); err != nil {
			f.Close()
			return 0, err
		}
		_, err = io.Copy(tw, io.LimitReader(ctxReader{ctx, f}, info.Size()))
		if err = errors.Join(err, f.Close()); err != nil {
			return 0, fmt.Errorf("sync %s: %w", textbound.DisplayPath(item.file.local), err)
		}
	}
	if err := tw.Close(); err != nil {
		return 0, err
	}
	archiveSum := hex.EncodeToString(sum.Sum(nil))
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}

	stage := path.Join(path.Dir(dst), ".sortie-sync-"+rand.Text())
	archive := stage + ".tar"
	stageArg := remote.Path(syncOperand(stage))
	archiveArg := remote.Path(syncOperand(archive))
	cleaned := false
	defer func() {
		if cleaned {
			return
		}
		cleanup, cancel := context.WithTimeout(context.Background(), rollbackTimeout)
		defer cancel()
		// UploadCtx writes to a file of its own beside the archive. After a dropped network its shell can
		// hold that file for hours. sh, since zsh refuses a pattern without a match.
		_ = v.CleanupCtx(cleanup, syncParents(stage)+`sh -c 'mv -T -- "$0" "$0-gone" 2>/dev/null && cp /dev/null "$0.tar" 2>/dev/null; for i in 1 2 3 4 5 6 7 8 9 10; do rm -rf -- "$0" "$0-gone" "$0.tar" "$0.tar".sortie-upload-* && break; sleep 1; done' `+stageArg)
	}()

	if err := v.UploadCtx(ctx, syncOperand(archive), 0600, tmp); err != nil {
		return 0, err
	}

	var in strings.Builder
	for _, d := range missingDirs {
		fmt.Fprintf(&in, "D %s\n", d)
	}
	for i, item := range changed {
		fmt.Fprintf(&in, "F %d %s\n", i, item.file.rel)
	}
	preserve := "0"
	if !localExecBits {
		preserve = "1"
	}
	cmd := syncParents(dst) + syncParents(stage) + "sh -c " + remote.Quote(syncPublishScript) +
		" sh " + remote.Path(dst) + " " + stageArg + " " + archiveArg + " " + remote.Quote(archiveSum) + " " + preserve
	if err := runTransfer(ctx, v, cmd, strings.NewReader(in.String()), nil); err != nil {
		return 0, err
	}
	cleaned = true
	return len(changed), nil
}

// UploadCtx uses dirname without an option terminator.
func syncOperand(p string) string {
	if strings.HasPrefix(p, "-") {
		return "./" + p
	}
	return p
}
