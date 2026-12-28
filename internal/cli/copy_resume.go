package cli

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
)

func init() {
	addCommand((*App).cp, "cp [-r | --resume] SOURCE DEST",
		"Copy over SSH. Use ID:PATH on one side. DEST must be new.",
		"cp --resume worker:/tmp/report.tar ./report.tar", "non_idempotent", []schemaArg{
			{Name: "--recursive", Short: "-r", Type: "boolean", Description: "include directory contents, refusing links"},
			{Name: "--resume", Type: "boolean", Description: "reuse verified partial data for a regular file"},
			{Name: "SOURCE", Type: "path", Required: true, Description: "local path or ID:PATH"},
			{Name: "DEST", Type: "path", Required: true, Description: "new local path or ID:PATH"},
		}, str("id"))
}

func resumeCopy(ctx context.Context, v *vm.VM, t transfer, down bool, id string) error {
	p, err := copyRemotePath(t.remote)
	if err != nil {
		return err
	}
	if down {
		return resumeDownload(ctx, v, filepath.Clean(t.local), p, id)
	}
	return resumeUpload(ctx, v, t.local, p)
}

type copyFingerprint struct {
	size int64
	sum  string
}

var errDownloadTooLarge = errors.New("download size or checksum mismatch")

type cappedCopyWriter struct {
	w   io.Writer
	rem int64
}

func (w *cappedCopyWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > w.rem {
		return 0, errDownloadTooLarge
	}
	n, err := w.w.Write(p)
	w.rem -= int64(n)
	return n, err
}

func parseCopyFingerprint(out string) (copyFingerprint, error) {
	fields := strings.Fields(out)
	if len(fields) < 2 {
		return copyFingerprint{}, errors.New("invalid remote copy fingerprint")
	}
	size, err := strconv.ParseInt(fields[0], 10, 64)
	sum, sumErr := hex.DecodeString(fields[1])
	if err != nil || size < 0 || sumErr != nil || len(sum) != sha256.Size {
		return copyFingerprint{}, errors.New("invalid remote copy fingerprint")
	}
	return copyFingerprint{size, hex.EncodeToString(sum)}, nil
}

func copyHash(ctx context.Context, r io.Reader) (string, int64, error) {
	h := sha256.New()
	n, err := io.Copy(h, ctxReader{ctx, r})
	return hex.EncodeToString(h.Sum(nil)), n, err
}

func copyCheckpoint(key string) string {
	return fmt.Sprintf(".sortie-resume-%x", sha256.Sum256([]byte(key)))
}

func newCopyDestination(p string) error {
	if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return localErr(p, err)
		}
		return fmt.Errorf("%s already exists; the destination must be new", displayLocal(p))
	}
	return nil
}

func resumeDownload(ctx context.Context, v *vm.VM, local, p, id string) error {
	parent := filepath.Dir(local)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	if err := newCopyDestination(local); err != nil {
		return err
	}
	source := remote.Path(p)
	regular := "test -f " + source + " && test ! -L " + source + " && "
	check := checkSource(source) + fmt.Sprintf("; { %strue || exit %d; } && ", regular, exitNotRegular)
	out, err := v.LongOutputCtx(ctx, check+"wc -c < "+source+" && "+copySHA+" < "+source+" && if test -x "+source+"; then echo executable; fi")
	if err != nil {
		return copyErr(fmt.Errorf("read the remote file: %w", err), p)
	}
	want, err := parseCopyFingerprint(out)
	if err != nil {
		return err
	}
	checkpoint := filepath.Join(parent, copyCheckpoint(id+"\x00"+p+"\x00"+filepath.Base(local)))
	f, err := os.CreateTemp(parent, ".sortie-part-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	offset, err := loadDownloadPrefix(ctx, v, regular, source, checkpoint, f, want.size)
	if err != nil {
		return err
	}
	if offset < want.size {
		cmd := fmt.Sprintf("%shead -c %d < %s | tail -c +%d", regular, want.size, source, offset+1)
		// Keep a private attempt file until SSH stops writing. Concurrent attempts
		// can replace the checkpoint, but cannot mutate each other's files.
		if err := v.RunCtx(ctx, cmd, nil, &cappedCopyWriter{w: f, rem: want.size - offset}, nil); err != nil {
			if errors.Is(err, errDownloadTooLarge) {
				return errDownloadTooLarge
			}
			return errors.Join(err, saveDownloadPrefix(f, checkpoint, offset))
		}
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	sum, size, err := copyHash(ctx, f)
	if err = cmp.Or(err, ctx.Err()); err != nil {
		return errors.Join(err, saveDownloadPrefix(f, checkpoint, offset))
	}
	if size != want.size || sum != want.sum {
		return errors.New("download size or checksum mismatch")
	}
	if strings.HasSuffix(out, "\nexecutable") {
		if err := f.Chmod(0700); err != nil {
			return err
		}
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := publishCopy(f.Name(), local); err != nil {
		return err
	}
	if err := os.Remove(checkpoint); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return textbound.SyncDir(parent)
}

func loadDownloadPrefix(ctx context.Context, v *vm.VM, regular, source, checkpoint string, f *os.File, size int64) (int64, error) {
	info, err := os.Lstat(checkpoint)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() {
		return 0, errors.New("download checkpoint must be a regular file")
	}
	if info.Size() == 0 || info.Size() > size {
		return 0, nil
	}
	part, err := textbound.OpenNoFollowRegular(checkpoint)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer part.Close()
	sum, n, err := copyHash(ctx, io.TeeReader(io.LimitReader(part, size), f))
	if err != nil || n == 0 {
		return 0, err
	}
	out, err := v.LongOutputCtx(ctx, fmt.Sprintf("%shead -c %d < %s | %s", regular, n, source, copySHA))
	if err != nil {
		return 0, err
	}
	if first(strings.Fields(out)) == sum {
		return n, nil
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	return 0, f.Truncate(0)
}

func saveDownloadPrefix(f *os.File, checkpoint string, previous int64) error {
	size, err := f.Seek(0, io.SeekEnd)
	if err != nil || size <= previous {
		return err
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), checkpoint)
}

func resumeUpload(ctx context.Context, v *vm.VM, local, p string) error {
	info, err := os.Lstat(local)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return usageErrf("cp --resume requires a regular file")
	}
	f, err := textbound.OpenNoFollowRegular(local)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	sum, size, err := copyHash(ctx, f)
	if err != nil {
		return err
	}
	dst := remote.Path(p)
	parent := path.Dir(p)
	stage := remote.Path(path.Join(parent, copyCheckpoint(path.Base(p))))
	// Lock the private directory while inspecting or appending to the partial file. A default ACL
	// replaces the umask, so mkdir gets the mode.
	setup := `umask 077
dst=` + dst + "\nstage=" + stage + `
new() ` + checkDest(`"$dst"`) + `
new
mkdir -p ` + remote.Path(parent) + ` || exit
test -d "$stage" || mkdir -m 700 "$stage" || test -d "$stage" || exit
test ! -L "$stage" || exit 1
case $(stat -c '%u:%a' "$stage") in "$(id -u):700" | "$(id -u):2700") ;; # setgid is inherited
*) printf 'the checkpoint %s is not private to you (mode 700)\n' "$stage" >&2; exit 1 ;; esac
part="$stage/data"
receiver="$stage/receiver"
busy() { echo "another copy is still using the checkpoint" >&2; exit 1; }
exec 9<"$stage" || exit
flock -n 9 || {
test $? = 1 || exit 1
# sshd can keep an upload for hours after its network dropped. End one that receives nothing for 15 seconds.
held=$(cat "$receiver" 2>/dev/null)
case $held in "$(uname -n) "*) ;; *) busy ;; esac # the lock can span hosts
size=$(stat -c %s "$part") i=0
until flock -n 9; do
test $i -lt 20 && test "$(stat -c %s "$part")" = "$size" || busy
if test $i = 15; then test "$(cat "$receiver" 2>/dev/null)" = "$held" && kill "${held##* }" || busy; fi
i=$((i + 1))
sleep 1
done
}
rm -f "$receiver"
new
test ! -L "$part" || exit 1
if test ! -e "$part"; then (set -C; : > "$part") || exit; fi
test -f "$part" && test "$(stat -c '%u:%h' "$part")" = "$(id -u):1" || exit 1
fingerprint() { wc -c < "$part" && ` + copySHA + ` < "$part"; }
`
	// Keep the remote login shell's path expansion and run the script in sh.
	command := func(body string) string {
		return "sh -c " + remote.Quote(setup+body)
	}
	out, err := v.LongOutputCtx(ctx, command("fingerprint"))
	if err != nil {
		return copyErr(fmt.Errorf("inspect upload checkpoint (requires flock and GNU stat): %w", err), p)
	}
	partial, err := parseCopyFingerprint(out)
	if err != nil {
		return err
	}
	offset := int64(0)
	if partial.size <= size {
		prefix, n, err := copyHash(ctx, io.NewSectionReader(f, 0, partial.size))
		if err != nil {
			return err
		}
		if n == partial.size && prefix == partial.sum {
			offset = n
		}
	}
	mode := "600"
	if st.Mode()&0100 != 0 {
		mode = "700"
	}
	body := `test "$(fingerprint)" = ` + remote.Quote(out) + ` || exit 1
`
	if offset == 0 && partial.size != 0 {
		body += ": > \"$part\" || exit\n"
	}
	// A background command reads /dev/null unless it gets another descriptor.
	body += fmt.Sprintf(`exec 3<&0
head -c %d <&3 >> "$part" &
echo "$(uname -n) $!" > "$receiver"
wait $!
received=$?
rm -f "$receiver"
test $received = 0 || exit 1
test "$(wc -c < "$part" | tr -d '[:space:]')" = %d || exit 1
digest=$(%s < "$part") || exit
test "${digest%%%% *}" = %s || exit 1
chmod %s "$part" && mv -nT "$part" "$dst" && test ! -e "$part" && rmdir "$stage"
`, size-offset, size, copySHA, sum, mode)
	if err := runTransfer(ctx, v, command(body), io.NewSectionReader(f, offset, size-offset), nil); err != nil {
		return copyErr(fmt.Errorf("resume upload (destination must be new and checksum must match): %w", err), p)
	}
	return nil
}
