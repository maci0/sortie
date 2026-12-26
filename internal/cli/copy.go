package cli

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
)

type transfer struct{ local, remote string }

func transferSpec(spec string, down bool) (transfer, error) {
	if textbound.HasControl(spec) {
		if down {
			return transfer{}, usageErrf("--download expects REMOTE:LOCAL")
		}
		return transfer{}, usageErrf("--upload expects LOCAL:REMOTE")
	}
	var left, right string
	var ok bool
	if !down {
		if vol := filepath.VolumeName(spec); vol != "" && strings.HasPrefix(spec, vol) {
			rest := spec[len(vol):]
			l, r, found := strings.Cut(rest, ":")
			left, right, ok = vol+l, r, found
		} else {
			left, right, ok = strings.Cut(spec, ":")
		}
	} else {
		right, left, ok = strings.Cut(spec, ":")
	}
	if !ok || left == "" || right == "" {
		if down {
			return transfer{}, usageErrf("--download expects REMOTE:LOCAL")
		}
		return transfer{}, usageErrf("--upload expects LOCAL:REMOTE")
	}
	return transfer{left, right}, nil
}

// uploadErr names the local path of an upload that cannot be read.
func uploadErr(t transfer, err error) error {
	p := t.local
	if abs, absErr := filepath.Abs(p); absErr == nil {
		p = abs
	}
	return fmt.Errorf("upload: %s: %w", textbound.DisplayPath(p), textbound.RedactFSErr(err))
}

func (a *App) cp(ctx context.Context, args []string) error {
	var recursive, resume bool
	fs := flag.NewFlagSet("cp", flag.ContinueOnError)
	fs.BoolVar(&recursive, "recursive", false, "copy a directory")
	fs.BoolVar(&recursive, "r", false, "short for --recursive")
	fs.BoolVar(&resume, "resume", false, "resume a partial copy")
	args, help, err := a.parseMixed(fs, args)
	if help || err != nil {
		return err
	}
	if recursive && resume {
		return usageErrf("cp --resume requires a regular file and cannot be combined with -r")
	}
	if len(args) != 2 {
		return usageErrf("cp needs SOURCE and DEST")
	}
	endpoint := func(x string) (string, string, bool) {
		id, p, ok := strings.Cut(x, ":")
		return id, p, ok && filepath.VolumeName(x) == "" && (session.ValidID(id) || session.ValidName(id))
	}
	id, r, down := endpoint(args[0])
	dest, d, up := endpoint(args[1])
	if down == up {
		return usageErrf("specify exactly one remote path as ID:PATH")
	}
	local := args[1]
	if up {
		id, r, local = dest, d, args[0]
	}
	if r == "" || local == "" || textbound.HasControl(r) || textbound.HasControl(local) {
		return usageErrf("cp needs nonempty paths without control characters")
	}
	if down {
		if _, err := copyRemotePath(r); err != nil {
			return err
		}
		if os.IsPathSeparator(local[len(local)-1]) {
			base := path.Base(r)
			if !filepath.IsLocal(base) || strings.Contains(base, "\\") {
				return usageErrf("invalid source basename")
			}
			local = filepath.Join(local, base)
		}
		if err := newCopyDestination(filepath.Clean(local)); err != nil {
			return err
		}
	}
	if up {
		if strings.HasSuffix(r, "/") {
			if strings.HasPrefix(r, "~") && !strings.HasPrefix(r, "~/") {
				return usageErrf("specify a remote file or subdirectory")
			}
			for part := range strings.SplitSeq(r, "/") {
				if part == ".." {
					return usageErrf("specify a remote file or subdirectory")
				}
			}
			base := filepath.Base(local)
			if base == "." || base == ".." {
				if abs, err := filepath.Abs(local); err == nil {
					base = filepath.Base(abs)
				}
			}
			if base == "." || base == ".." || base == "/" || base == "\\" || textbound.HasControl(base) {
				return usageErrf("specify a remote file or subdirectory")
			}
			r = path.Join(r, base)
		}
		if _, err := copyRemotePath(r); err != nil {
			return err
		}
		if resume {
			info, err := os.Lstat(local)
			if err != nil {
				return textbound.RedactFSErr(err)
			}
			if !info.Mode().IsRegular() {
				return usageErrf("cp --resume requires a regular file")
			}
		} else if err := pack(ctx, nil, local, recursive); err != nil {
			return err
		}
	}
	s, err := a.resolve(ctx, id)
	if err != nil {
		return err
	}
	v, err := a.dialVM(ctx, s)
	if err != nil {
		return err
	}
	defer v.Close()
	if resume {
		err = resumeCopy(ctx, v, transfer{local, r}, down, s.ID)
	} else {
		err = copyPath(ctx, v, transfer{local, r}, down, recursive)
	}
	if err != nil {
		return err
	}
	if a.json {
		return a.emit(map[string]string{"id": s.ID})
	}
	return nil
}

// ctxReader ends the copy of a file, which can take minutes, once ctx ends.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (r ctxReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// pack writes src to w as a tar without modification times: collectionKey needs equal bytes for equal
// contents. A nil w only checks that every file can be packed and opened.
func pack(ctx context.Context, w io.Writer, src string, recursive bool) error {
	return packTree(ctx, w, src, recursive, false)
}

func packTree(ctx context.Context, w io.Writer, src string, recursive, dated bool) error {
	check := w == nil
	if check {
		w = io.Discard
	}
	tw := tar.NewWriter(w)
	err := filepath.WalkDir(src, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		if e.IsDir() && !recursive {
			return usageErrf("use cp -r for a directory")
		}
		if !e.IsDir() && !info.Mode().IsRegular() {
			return errors.New("only regular files and directories can be copied")
		}
		if check {
			if e.IsDir() {
				return nil
			}
			f, err := textbound.OpenNoFollowRegular(p)
			if err != nil {
				return err
			}
			return f.Close()
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		if e.IsDir() {
			h := &tar.Header{Name: path.Join("data", filepath.ToSlash(rel)), Mode: 0700, Typeflag: tar.TypeDir, Size: 0}
			if dated {
				h.ModTime = info.ModTime()
			}
			return tw.WriteHeader(h)
		}
		f, err := textbound.OpenNoFollowRegular(p)
		if err != nil {
			return err
		}
		st, err := f.Stat()
		if err != nil {
			return errors.Join(err, f.Close())
		}
		h := &tar.Header{Name: path.Join("data", filepath.ToSlash(rel)), Mode: 0600, Typeflag: tar.TypeReg, Size: st.Size()}
		if dated {
			h.ModTime = st.ModTime()
		}
		if st.Mode()&0100 != 0 {
			h.Mode = 0700
		}
		if err = tw.WriteHeader(h); err != nil {
			return errors.Join(err, f.Close())
		}
		_, err = io.Copy(tw, io.LimitReader(ctxReader{ctx, f}, st.Size()))
		return errors.Join(err, f.Close())
	})
	return errors.Join(err, tw.Close())
}

func unpack(ctx context.Context, r io.Reader, dir, base string, recursive, syncFiles bool) error {
	tr := tar.NewReader(r)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := strings.TrimSuffix(h.Name, "/")
		if !fs.ValidPath(name) || strings.Contains(name, "\\") || (name != base && !strings.HasPrefix(name, base+"/")) || !filepath.IsLocal(name) {
			return errors.New("unexpected archive path")
		}
		dst := filepath.Join(dir, name)
		switch h.Typeflag {
		case tar.TypeDir:
			if !recursive {
				return usageErrf("use cp -r for a directory")
			}
			if err = os.Mkdir(dst, 0700); err != nil {
				return err
			}
		case tar.TypeReg:
			mode := os.FileMode(0600) | os.FileMode(h.Mode&0100)
			f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
			if err != nil {
				return err
			}
			_, err = io.Copy(f, ctxReader{ctx, tr})
			if syncFiles {
				err = errors.Join(err, f.Sync())
			}
			if err = errors.Join(err, f.Close()); err != nil {
				return err
			}
		default:
			return errors.New("refusing non-regular archive member")
		}
	}
}

func copyRemotePath(p string) (string, error) {
	if !validSyncPath(p) {
		return "", usageErrf("specify a remote file or subdirectory")
	}
	p = path.Clean(p)
	if !strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "~/") {
		p = "./" + p
	}
	return p, nil
}

const copySHA = "{ if command -v sha256sum >/dev/null; then sha256sum; else shasum -a 256; fi; }"

// errorHead keeps the start of a command's stderr and drops the rest, so warnings cannot fail the command.
type errorHead struct{ buf bytes.Buffer }

func (w *errorHead) Write(p []byte) (int, error) {
	w.buf.Write(p[:min(len(p), textbound.ErrorSnippetBytes-w.buf.Len())])
	return len(p), nil
}

// runTransfer runs cmd like RunCtx and adds its stderr to the error.
func runTransfer(ctx context.Context, v *vm.VM, cmd string, stdin io.Reader, stdout io.Writer) error {
	var stderr errorHead
	err := v.RunCtx(ctx, cmd, stdin, stdout, &stderr)
	if msg := textbound.SingleLine(textbound.RedactHome(stderr.buf.String())); err != nil && msg != "" {
		return fmt.Errorf("%w: %s", err, msg)
	}
	return err
}

type tempArchive struct {
	file *os.File
	bw   *bufio.Writer
	w    io.Writer
	sum  func() string
}

func newTempArchive(pattern string) (*tempArchive, func(), error) {
	f, err := os.CreateTemp("", pattern)
	if err != nil {
		return nil, nil, err
	}
	bw := bufio.NewWriterSize(f, 128<<10)
	h := sha256.New()
	cleanup := func() {
		f.Close()
		os.Remove(f.Name())
	}
	return &tempArchive{file: f, bw: bw, w: io.MultiWriter(bw, h), sum: func() string { return fmt.Sprintf("%x", h.Sum(nil)) }}, cleanup, nil
}

func stageRollback(v *vm.VM, cmd string) (markClean func(), cleanup func()) {
	cleaned := false
	return func() { cleaned = true }, func() {
		if cleaned {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), rollbackTimeout)
		defer cancel()
		_ = v.CleanupCtx(ctx, cmd)
	}
}

func copyPath(ctx context.Context, v *vm.VM, t transfer, down, recursive bool) error {
	p, err := copyRemotePath(t.remote)
	if err != nil {
		return err
	}
	parent := path.Dir(p)
	arc, closeArc, err := newTempArchive("sortie-copy-*")
	if err != nil {
		return err
	}
	defer closeArc()
	f, bw, w := arc.file, arc.bw, arc.w
	if !down {
		stage := path.Join(parent, ".sortie-"+rand.Text())
		q, gone := remote.Path(stage), remote.Path(stage+"-gone")
		// sshd leaves a cancelled command running. Without its stage it cannot publish a tree that rm
		// has begun to remove. An empty archive ends its tar, whose new files would fail every rm. -T
		// refuses a directory that another user made, where archive could be a link.
		markClean, rollback := stageRollback(v, "mv -T "+q+" "+gone+" && cp /dev/null "+gone+"/archive; for i in 1 2 3 4 5 6 7 8 9 10; do rm -rf "+q+" "+gone+" && break; sleep 1; done")
		defer rollback()
		if err = runTransfer(ctx, v, "umask 077; mkdir -p "+remote.Path(parent)+" && mkdir "+q, nil, nil); err != nil {
			return fmt.Errorf("create transfer directory: %w", err)
		}
		if err = packTree(ctx, w, t.local, recursive, true); err != nil {
			return err
		}
		if err = bw.Flush(); err != nil {
			return err
		}
		if err = v.UploadVerifiedCtx(ctx, f.Name(), stage+"/archive", 0600, arc.sum()); err != nil {
			return err
		}
		dst := remote.Path(p)
		cmd := "tar -xf " + q + "/archive -C " + q + " && test ! -e " + dst + " && test ! -L " + dst + " && mv -nT " + q + "/data " + dst + " && test ! -e " + q + "/data && { rm -rf " + q + " || true; }"
		if err = runTransfer(ctx, v, cmd, nil, nil); err != nil {
			return fmt.Errorf("publish upload (destination must be new, requires mv -nT): %w", err)
		}
		markClean()
		return nil
	}
	local := filepath.Clean(t.local)
	if err = os.MkdirAll(filepath.Dir(local), 0700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(local), ".sortie-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	// Unlink the archive before tar runs so cancellation needs no follow-up SSH command.
	// GNU tar stores a second hard link as a link member, which unpack refuses.
	// macOS tar adds "._" members for extended attributes unless COPYFILE_DISABLE is set.
	cmd := `(umask 077; stage=$(mktemp -d /tmp/.sortie-XXXXXXXXXX) || exit
trap 'rm -rf "$stage"' EXIT
exec 3>"$stage/archive" 4<"$stage/archive" 5<"$stage/archive" || exit
rm "$stage/archive" && rmdir "$stage" || exit
trap - EXIT
h=
if tar --hard-dereference --version >/dev/null 2>&1; then h=--hard-dereference; fi
COPYFILE_DISABLE=1 tar $h -cf - -C ` + remote.Path(parent) + " -- " + remote.Quote(path.Base(p)) + " >&3 && " + copySHA + " <&4 && cat <&5)"
	digest := &copyDigestWriter{body: w}
	if err = runTransfer(ctx, v, cmd, nil, digest); err != nil {
		return err
	}
	if err = bw.Flush(); err != nil {
		return err
	}
	if !digest.ready || first(strings.Fields(string(digest.header))) != arc.sum() {
		return errors.New("download checksum mismatch")
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err = unpack(ctx, f, tmp, path.Base(p), recursive, true); err != nil {
		return err
	}
	if err = newCopyDestination(local); err != nil {
		return err
	}
	staged := filepath.Join(tmp, path.Base(p))
	info, err := os.Stat(staged)
	if err != nil {
		return err
	}
	if info.IsDir() {
		err = os.Rename(staged, local)
	} else {
		err = publishCopy(staged, local)
	}
	if err != nil {
		return err
	}
	return textbound.SyncDir(filepath.Dir(local))
}

// publishCopy gives the finished file its name and never replaces another file.
func publishCopy(staged, local string) error {
	if err := os.Link(staged, local); err == nil || errors.Is(err, os.ErrExist) {
		return err
	}
	return claimCopy(staged, local)
}

// claimCopy publishes where hard links are missing, as on FAT. Killed in between, it leaves local empty.
func claimCopy(staged, local string) error {
	f, err := os.OpenFile(local, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if err := errors.Join(f.Close(), os.Rename(staged, local)); err != nil {
		return errors.Join(err, os.Remove(local))
	}
	return nil
}

type copyDigestWriter struct {
	body   io.Writer
	header []byte
	ready  bool
}

func (w *copyDigestWriter) Write(p []byte) (int, error) {
	if w.ready {
		return w.body.Write(p)
	}
	end := bytes.IndexByte(p, '\n')
	if end < 0 {
		if len(w.header)+len(p) > 80 {
			return 0, errors.New("invalid download checksum header")
		}
		w.header = append(w.header, p...)
		return len(p), nil
	}
	if len(w.header)+end > 80 {
		return 0, errors.New("invalid download checksum header")
	}
	w.header = append(w.header, p[:end]...)
	w.ready = true
	n, err := w.body.Write(p[end+1:])
	return end + 1 + n, err
}
