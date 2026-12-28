package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/vm"
)

func copyTestTool(t *testing.T, name string) string {
	t.Helper()
	p, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("%s is required", name)
	}
	return p
}

func copyTestWrite(t *testing.T, p, data string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(p, []byte(data), mode); err != nil {
		t.Fatal(err)
	}
}

func waitCopyCondition(t *testing.T, done <-chan error, ready func() bool) {
	t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		if ready() {
			return
		}
		select {
		case err := <-done:
			t.Fatalf("copy finished before reaching interruption point: %v", err)
		case <-timer.C:
			t.Fatal("copy did not reach interruption point")
		case <-tick.C:
		}
	}
}

func waitCopySignal(t *testing.T, signal string, done <-chan error) {
	t.Helper()
	waitCopyCondition(t, done, func() bool {
		_, err := os.Stat(signal)
		return err == nil
	})
}

func TestCopyResumeDownload(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires POSIX remote tools")
	}
	a, s, _ := streamCmdFixture(t)
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	dir, bin := t.TempDir(), t.TempDir()
	src, dst := filepath.Join(dir, "source ' file"), filepath.Join(dir, "download")
	signal := filepath.Join(dir, "streaming")
	corrupt := filepath.Join(dir, "corrupt")
	tailLog := filepath.Join(dir, "offset")
	head := copyTestTool(t, "head")
	copyTestWrite(t, filepath.Join(bin, "head"), "#!/bin/sh\n"+
		"if test \"$2\" = 16 && test ! -e "+remote.Quote(signal)+"; then\n"+
		remote.Quote(head)+" -c 8; touch "+remote.Quote(signal)+"; exec sleep 60\nfi\n"+
		"if test \"$2\" = 16 && test -e "+remote.Quote(corrupt)+"; then printf 'xxxxxxxxxxxxxxxx'; exit; fi\n"+
		"exec "+remote.Quote(head)+" \"$@\"\n", 0700)
	tail := copyTestTool(t, "tail")
	copyTestWrite(t, filepath.Join(bin, "tail"), "#!/bin/sh\n"+
		"if test ! -e "+remote.Quote(tailLog)+"; then\n"+
		"printf '%s' \"$2\" > "+remote.Quote(tailLog)+"\n"+
		remote.Quote(head)+" -c 8; exec cat\nfi\n"+
		"printf '%s' \"$2\" > "+remote.Quote(tailLog)+"\nexec "+remote.Quote(tail)+" \"$@\"\n", 0700)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	copyTestWrite(t, src, "0123456789abcdef", 0700)

	args := []string{"cp", "--resume", s.ID + ":" + src, dst}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.dispatch(ctx, args) }()
	// The retry must see the guest marker even if cancellation stops the writer.
	waitCopySignal(t, signal, done)
	waitCopyCondition(t, done, func() bool {
		parts, err := filepath.Glob(filepath.Join(dir, ".sortie-part-*"))
		if err != nil || len(parts) != 1 {
			return false
		}
		info, err := os.Stat(parts[0])
		return err == nil && info.Size() == 8
	})
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted download: %v", err)
	}
	if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("destination after interruption: %v", err)
	}

	part := filepath.Join(dir, copyCheckpoint(s.ID+"\x00"+filepath.ToSlash(src)+"\x00download"))
	if got, err := os.ReadFile(part); err != nil || string(got) != "01234567" {
		t.Fatalf("download checkpoint = %q, %v", got, err)
	}
	if err := a.dispatch(t.Context(), args); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(tailLog); err != nil || string(got) != "+9" {
		t.Fatalf("download retry offset = %q, %v", got, err)
	}
	got, err := os.ReadFile(dst)
	if err != nil || string(got) != "0123456789abcdef" {
		t.Fatalf("download = %q, %v", got, err)
	}
	if _, err := os.Lstat(part); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("checkpoint after success: %v", err)
	}
	if err := a.dispatch(t.Context(), args); err == nil {
		t.Fatal("resume overwrote an existing destination")
	}
	if err := a.dispatch(t.Context(), []string{"cp", "-r", "--resume", s.ID + ":" + src, dst}); err == nil {
		t.Fatal("resume accepted -r")
	}
	args[3] = filepath.Join(dir, "second")
	copyTestWrite(t, filepath.Join(dir, copyCheckpoint(s.ID+"\x00"+filepath.ToSlash(src)+"\x00second")), "bad", 0600)
	copyTestWrite(t, corrupt, "", 0600)
	if err := a.dispatch(t.Context(), args); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("corrupt download: %v", err)
	}
	if _, err := os.Lstat(args[3]); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("corrupt download published: %v", err)
	}
	if got, err := os.ReadFile(tailLog); err != nil || string(got) != "+1" {
		t.Fatalf("stale checkpoint retry offset = %q, %v", got, err)
	}
}

// cancelWhenFull is cancelled at its check number n after the download in dir has all its bytes.
type cancelWhenFull struct {
	context.Context
	dir string
	n   atomic.Int64
}

func (c *cancelWhenFull) Err() error {
	parts, _ := filepath.Glob(filepath.Join(c.dir, ".sortie-part-*"))
	if len(parts) == 1 {
		if info, err := os.Stat(parts[0]); err == nil && info.Size() == 16 && c.n.Add(-1) <= 0 {
			return context.Canceled
		}
	}
	return c.Context.Err()
}

// The download of a large file is worth keeping while sortie still hashes it.
func TestCopyResumeKeepsAFullDownload(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires POSIX remote tools")
	}
	_, s, _ := streamCmdFixture(t)
	src := filepath.Join(t.TempDir(), "source")
	copyTestWrite(t, src, "0123456789abcdef", 0600)
	for n := int64(1); ; n++ {
		dir := t.TempDir()
		dst := filepath.Join(dir, "download")
		v, err := vm.Dial(t.Context(), connOf(s))
		if err != nil {
			t.Fatal(err)
		}
		ctx := &cancelWhenFull{Context: t.Context(), dir: dir}
		ctx.n.Store(n)
		err = resumeCopy(ctx, v, transfer{dst, src}, true, s.ID)
		v.Close()
		if err == nil {
			if n < 3 {
				t.Fatalf("only %d checks after the last byte", n)
			}
			return
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		part := filepath.Join(dir, copyCheckpoint(s.ID+"\x00"+src+"\x00download"))
		if got, err := os.ReadFile(part); err != nil || string(got) != "0123456789abcdef" {
			t.Errorf("cancelled at check %d: checkpoint = %q, %v", n, got, err)
		}
	}
}

func TestCopyResumeUpload(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires Linux remote tools")
	}
	copyTestTool(t, "flock")
	a, s, _ := streamCmdFixture(t)
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	dir, bin := t.TempDir(), t.TempDir()
	src, dst := filepath.Join(dir, "source"), filepath.Join(dir, "upload ' file")
	stage := filepath.Join(dir, copyCheckpoint(filepath.Base(dst)))
	part, signal := filepath.Join(stage, "data"), filepath.Join(dir, "streaming")
	head := copyTestTool(t, "head")
	copyTestWrite(t, filepath.Join(bin, "head"), "#!/bin/sh\n"+
		"if test \"$2\" = 16 && test ! -e "+remote.Quote(signal)+"; then\n"+
		remote.Quote(head)+" -c 8; touch "+remote.Quote(signal)+"; exec sleep 60\nfi\n"+
		"test \"$2\" = 8 || exit 1\nexec "+remote.Quote(head)+" \"$@\"\n", 0700)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	copyTestWrite(t, src, "0123456789abcdef", 0700)

	args := []string{"cp", "--resume", src, s.ID + ":" + dst}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.dispatch(ctx, args) }()
	waitCopySignal(t, signal, done)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted upload: %v", err)
	}
	got, err := os.ReadFile(part)
	if err != nil || string(got) != "01234567" {
		t.Fatalf("upload checkpoint = %q, %v", got, err)
	}
	// Holders of the cancelled SSH channel can take a moment to exit.
	for deadline := time.Now().Add(2 * time.Second); ; {
		err = a.dispatch(t.Context(), args)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	got, err = os.ReadFile(dst)
	if err != nil || string(got) != "0123456789abcdef" {
		t.Fatalf("upload = %q, %v", got, err)
	}
	info, err := os.Stat(dst)
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("upload mode = %v, %v", info, err)
	}
	if _, err := os.Lstat(stage); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stage after success: %v", err)
	}
	if err := a.dispatch(t.Context(), args); err == nil || err.Error() != dst+" already exists on the machine; the destination must be new" {
		t.Fatalf("resume onto an existing destination: %v", err)
	}
	if err := os.Remove(dst); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	busy := exec.Command("flock", stage, "sh", "-c", "echo locked; read -r line; exit 0")
	in, err := busy.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	ready, err := busy.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := busy.Start(); err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	if _, err := ready.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	copyTestWrite(t, part, "0", 0600)
	copyTestWrite(t, filepath.Join(bin, "sleep"), "#!/bin/sh\nprintf 1 >> "+remote.Quote(part)+"\n", 0700)
	for name, holder := range map[string]string{"hashing": "", "receiving": host, "on another host": host + "-2"} {
		if holder != "" {
			copyTestWrite(t, filepath.Join(stage, "receiver"), fmt.Sprintln(holder, busy.Process.Pid), 0600)
		}
		if err := a.dispatch(t.Context(), args); err == nil || !strings.Contains(err.Error(), "another copy") {
			t.Fatalf("resume during another copy (%s): %v", name, err)
		}
	}
	if err := errors.Join(in.Close(), busy.Wait()); err != nil {
		t.Fatalf("the other copy was ended: %v", err)
	}
}

func TestCopyInterruptedDownloadUnlinksArchive(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires POSIX remote tools")
	}
	a, s, _ := streamCmdFixture(t)
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	dir, bin := t.TempDir(), t.TempDir()
	signal := filepath.Join(dir, "tar-started")
	mktemp := copyTestTool(t, "mktemp")
	copyTestWrite(t, filepath.Join(bin, "mktemp"), "#!/bin/sh\nexec "+remote.Quote(mktemp)+" -d "+remote.Quote(filepath.Join(dir, ".sortie-XXXXXXXXXX"))+"\n", 0700)
	copyTestWrite(t, filepath.Join(bin, "tar"), "#!/bin/sh\ntouch "+remote.Quote(signal)+"\nexec sleep 60\n", 0700)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- a.dispatch(ctx, []string{"cp", s.ID + ":" + filepath.Join(bin, "tar"), filepath.Join(dir, "dest")})
	}()
	waitCopySignal(t, signal, done)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".sortie-") {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected only the local unpack directory before cancellation, got %v", entries)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted download: %v", err)
	}
	entries, err = os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "tar-started" {
		t.Fatalf("download left staging behind: %v, %v", entries, err)
	}
}

func TestCopyResumeUploadIntoSetgidDirectory(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires Linux remote tools")
	}
	copyTestTool(t, "flock")
	a, s, _ := streamCmdFixture(t)
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	src, shared := filepath.Join(t.TempDir(), "source"), t.TempDir()
	copyTestWrite(t, src, "contents", 0600)
	if err := os.Chmod(shared, 0770|os.ModeSetgid); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(shared, "upload")
	if err := a.dispatch(t.Context(), []string{"cp", "--resume", src, s.ID + ":" + dst}); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(dst); err != nil || string(got) != "contents" {
		t.Fatalf("upload = %q, %v", got, err)
	}
}

func TestCopyResumeUploadReportsRemoteError(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires Linux remote tools")
	}
	copyTestTool(t, "flock")
	a, s, _ := streamCmdFixture(t)
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	dir, bin := t.TempDir(), t.TempDir()
	src := filepath.Join(dir, "source")
	copyTestWrite(t, src, "contents", 0600)
	stage := copyCheckpoint("blocked")
	copyTestWrite(t, filepath.Join(dir, stage), "", 0600)
	copyTestWrite(t, filepath.Join(bin, "head"), "#!/bin/sh\necho 'No space left on device' >&2\nexit 1\n", 0700)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	for name, want := range map[string]string{"blocked": stage, "full": "No space left on device"} {
		err := a.dispatch(t.Context(), []string{"cp", "--resume", src, s.ID + ":" + filepath.Join(dir, name)})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("upload to %s: %v, want the machine's error with %q", name, err, want)
		}
	}
}

// A default ACL, common on group storage, applies to new directories instead of the umask.
func TestCopyResumeUploadUnderDefaultACL(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires Linux remote tools")
	}
	copyTestTool(t, "flock")
	setfacl := copyTestTool(t, "setfacl")
	a, s, _ := streamCmdFixture(t)
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	src, shared := filepath.Join(t.TempDir(), "source"), t.TempDir()
	copyTestWrite(t, src, "contents", 0600)
	if out, err := exec.Command(setfacl, "-d", "-m", "u::rwx,g::rwx,o::-", shared).CombinedOutput(); err != nil {
		t.Skipf("no ACL support: %v: %s", err, out)
	}
	dst, stage := filepath.Join(shared, "upload"), filepath.Join(shared, copyCheckpoint("upload"))
	args := []string{"cp", "--resume", src, s.ID + ":" + dst}
	if err := os.Mkdir(stage, 0770); err != nil {
		t.Fatal(err)
	}
	if err := a.dispatch(t.Context(), args); err == nil || !strings.Contains(err.Error(), "is not private") {
		t.Fatalf("upload through a checkpoint open to the group: %v", err)
	}
	if err := os.Remove(stage); err != nil {
		t.Fatal(err)
	}
	if err := a.dispatch(t.Context(), args); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(dst); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("upload = %v, %v, want mode 0600", info, err)
	}
}

// Until its TCP gives up, a machine takes an upload whose network dropped for a running one.
func TestCopyResumeUploadAfterNetworkDrop(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires Linux remote tools")
	}
	copyTestTool(t, "flock")
	a, s, _ := streamCmdFixture(t)
	dir, bin := t.TempDir(), t.TempDir()
	src, dst := filepath.Join(dir, "source"), filepath.Join(dir, "upload")
	signal, silent, naps := filepath.Join(dir, "streaming"), filepath.Join(dir, "silent"), filepath.Join(dir, "naps")
	copyTestWrite(t, src, "0123456789abcdef", 0600)
	if out, err := exec.Command("mkfifo", silent).CombinedOutput(); err != nil {
		t.Fatalf("mkfifo: %v: %s", err, out)
	}
	head := remote.Quote(copyTestTool(t, "head"))
	copyTestWrite(t, filepath.Join(bin, "head"), "#!/bin/sh\n"+
		"test \"$2\" = 16 || exec "+head+" \"$@\"\n"+
		head+" -c 8; touch "+remote.Quote(signal)+"; exec "+head+" -c 8 < "+remote.Quote(silent)+"\n", 0700)
	// Skip the wait for progress, but leave the ended upload time to exit.
	copyTestWrite(t, filepath.Join(bin, "sleep"), "#!/bin/sh\necho >> "+remote.Quote(naps)+
		"\ntest $(wc -l < "+remote.Quote(naps)+") -le 15 || exec "+remote.Quote(copyTestTool(t, "sleep"))+" \"$@\"\n", 0700)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	server, err := net.Dial("tcp", s.Addr)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	clients := make(chan net.Conn, 1)
	go func() {
		client, err := ln.Accept()
		if err != nil {
			return
		}
		clients <- client
		go io.Copy(client, server)
		io.Copy(server, client)
	}()
	knownHosts := filepath.Join(os.Getenv("HOME"), ".ssh", "known_hosts")
	hosts, err := os.ReadFile(knownHosts)
	if err != nil {
		t.Fatal(err)
	}
	copyTestWrite(t, knownHosts, string(hosts)+strings.Replace(string(hosts), s.Addr[strings.LastIndex(s.Addr, ":"):], ln.Addr().String()[strings.LastIndex(ln.Addr().String(), ":"):], 1), 0600)
	relayed := *s
	relayed.ID, relayed.Addr = "1207-150001", ln.Addr().String()
	if err := errors.Join(a.Store.SaveNew(s), a.Store.SaveNew(&relayed)); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() { done <- a.dispatch(t.Context(), []string{"cp", "--resume", src, relayed.ID + ":" + dst}) }()
	waitCopySignal(t, signal, done)
	(<-clients).Close() // the machine's side stays open
	if err := <-done; err == nil {
		t.Fatal("upload finished over a dropped connection")
	}
	if err := a.dispatch(t.Context(), []string{"cp", "--resume", src, s.ID + ":" + dst}); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(dst); err != nil || string(got) != "0123456789abcdef" {
		t.Fatalf("upload = %q, %v", got, err)
	}
}
