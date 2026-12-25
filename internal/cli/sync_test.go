package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/vm"
)

func requireSyncTools(t *testing.T) {
	t.Helper()
	if err := exec.Command("mv", "--version").Run(); err != nil {
		t.Skip("GNU mv is required")
	}
}

func TestSyncOnlyUploadsChangedFiles(t *testing.T) {
	requireSyncTools(t)
	app, s, out := streamCmdFixture(t)
	if err := app.Store.Save(s); err != nil {
		t.Fatal(err)
	}
	v, err := vm.Dial(t.Context(), connOf(s))
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	local := t.TempDir()
	if err := os.Mkdir(filepath.Join(local, "empty"), 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(local, "file 'quoted'")
	write := func(contents string, mode fs.FileMode) {
		t.Helper()
		if err := os.WriteFile(file, []byte(contents), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(file, mode); err != nil {
			t.Fatal(err)
		}
	}
	write("first", 0600)
	sync := func(want int) {
		t.Helper()
		out.Reset()
		if err := app.dispatch(t.Context(), []string{"-o", "json", "sync", s.ID, local, "~/with spaces"}); err != nil {
			t.Fatal(err)
		}
		var result struct {
			ID       string
			Uploaded int
		}
		if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.ID != s.ID || result.Uploaded != want {
			t.Fatalf("sync = %s, want %s with %d uploads", out, s.ID, want)
		}
	}
	sync(1)
	if err := v.RunCtx(t.Context(), `test -d "$HOME/with spaces/empty" && touch "$HOME/with spaces/remote-only"`, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	sync(0)
	write("other", 0600)
	sync(1)
	write("other", 0700)
	sync(1)
	sync(0)
	got, err := v.OutputCtx(t.Context(), `test -f "$HOME/with spaces/remote-only" && test -x "$HOME/with spaces/file 'quoted'" && cat "$HOME/with spaces/file 'quoted'"`)
	if err != nil || got != "other" {
		t.Fatalf("remote state = %q, %v", got, err)
	}
	if err := v.RunCtx(t.Context(), `ln -s "$HOME/with spaces" "$HOME/linked"`, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := syncTree(t.Context(), v, file, "~/linked/new"); err == nil {
		t.Fatal("sync followed a remote parent symlink")
	}
}

// macOS has such parents: /tmp and /var are links.
func TestSyncAndCacheSaveSayWhyTheyRefuseAPath(t *testing.T) {
	requireSyncTools(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	app, s, _ := streamCmdFixture(t)
	if err := app.Store.Save(s); err != nil {
		t.Fatal(err)
	}
	dir, local := t.TempDir(), t.TempDir()
	link, file, sub := filepath.Join(dir, "link"), filepath.Join(dir, "file"), filepath.Join(dir, "sub")
	copyTestWrite(t, file, "", 0600)
	copyTestWrite(t, filepath.Join(local, "source"), "contents", 0600)
	if err := errors.Join(os.Mkdir(sub, 0700), os.Symlink(sub, link)); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(local, "source")
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"sync", s.ID, local, link + "/new"}, link + " is a symbolic link"},
		{[]string{"sync", s.ID, local, link}, link + " is a symbolic link"},
		{[]string{"sync", s.ID, source, link + "/new"}, link + " is a symbolic link"},
		{[]string{"sync", s.ID, source, sub}, sub + " is not a regular file"},
		{[]string{"cache-save", s.ID, link + "/new"}, link + " is a symbolic link"},
		{[]string{"cache-save", s.ID, file}, file + " is not a directory"},
	} {
		if err := app.dispatch(t.Context(), test.args); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: %v, want %q", test.args[0], err, test.want)
		}
	}
}

func TestSyncInterruptedAfterStagingLeavesNothing(t *testing.T) {
	requireSyncTools(t)
	_, s, _ := streamCmdFixture(t)
	v, err := vm.Dial(t.Context(), connOf(s))
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	dir, bin := t.TempDir(), t.TempDir()
	local, signal := filepath.Join(t.TempDir(), "file"), filepath.Join(t.TempDir(), "staged")
	copyTestWrite(t, local, "contents", 0600)
	// The directory flush follows the rename that ends the upload.
	copyTestWrite(t, filepath.Join(bin, "sync"), "#!/bin/sh\ntest -d \"$1\" || exit 0\ntouch "+remote.Quote(signal)+"\nexec sleep 60\n", 0700)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := syncTree(ctx, v, local, filepath.Join(dir, "file"))
		done <- err
	}()
	waitCopySignal(t, signal, done)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted sync: %v", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("interrupted sync left %v, %v", entries, err)
	}
}

// relayTestServer points s at a relay that keeps the machine's side of a closed connection open, as a
// dropped network does. It returns the client side of each connection.
func relayTestServer(t *testing.T, s *session.Session) <-chan net.Conn {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	clients := make(chan net.Conn, 4)
	addr := s.Addr
	go func() {
		for {
			client, err := ln.Accept()
			if err != nil {
				return
			}
			server, err := net.Dial("tcp", addr)
			if err != nil {
				client.Close()
				return
			}
			t.Cleanup(func() { client.Close(); server.Close() })
			clients <- client
			go io.Copy(client, server)
			go io.Copy(server, client)
		}
	}()
	hosts, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), ".ssh", "known_hosts"))
	if err != nil {
		t.Fatal(err)
	}
	_, s.HostKey, _ = strings.Cut(strings.TrimSpace(string(hosts)), " ")
	s.Addr = ln.Addr().String()
	return clients
}

// The machine keeps an upload whose network dropped open, with its own file beside the stage.
func TestSyncAfterNetworkDropLeavesNothing(t *testing.T) {
	requireSyncTools(t)
	_, s, _ := streamCmdFixture(t)
	dir, bin := t.TempDir(), t.TempDir()
	local, signal := filepath.Join(t.TempDir(), "file"), filepath.Join(t.TempDir(), "streaming")
	copyTestWrite(t, local, "contents", 0600)
	copyTestWrite(t, filepath.Join(bin, "cat"), "#!/bin/sh\nprintf cont\ntouch "+remote.Quote(signal)+"\nexec sleep 60\n", 0700)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	clients := relayTestServer(t, s)
	v, err := vm.Dial(t.Context(), connOf(s))
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	done := make(chan error, 1)
	go func() {
		_, err := syncTree(t.Context(), v, local, filepath.Join(dir, "file"))
		done <- err
	}()
	waitCopySignal(t, signal, done)
	(<-clients).Close() // the machine's side stays open
	if err := <-done; err == nil {
		t.Fatal("sync finished over a dropped connection")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("sync left %v, %v", entries, err)
	}
}

// sshd leaves a cancelled command running, so tar still extracts while the cleanup removes its files.
func TestCopyCancelledWhileExtractingPublishesNothing(t *testing.T) {
	requireSyncTools(t)
	_, s, _ := streamCmdFixture(t)
	dir, bin, marks := t.TempDir(), t.TempDir(), t.TempDir()
	mark := func(name string) string { return remote.Quote(filepath.Join(marks, name)) }
	tool := func(name string) string { return remote.Quote(copyTestTool(t, name)) }
	local := filepath.Join(t.TempDir(), "tree")
	if err := os.Mkdir(local, 0700); err != nil {
		t.Fatal(err)
	}
	copyTestWrite(t, filepath.Join(local, "first"), "1", 0600)
	copyTestWrite(t, filepath.Join(local, "second"), "2", 0600)
	// tar creates the second file after the first pass of rm deleted the first one.
	copyTestWrite(t, filepath.Join(bin, "tar"), "#!/bin/sh\ntest \"$1\" = -xf || exec "+tool("tar")+" \"$@\"\n"+
		"cd \"$4\" && mkdir data && echo 1 > data/first && touch "+mark("extracting")+" || exit\n"+
		"until test -e "+mark("removing")+"; do sleep 0.02; done\necho 2 > data/second\n", 0700)
	copyTestWrite(t, filepath.Join(bin, "mv"), "#!/bin/sh\n"+tool("mv")+" \"$@\"\nstatus=$?\n"+
		"if test \"$1\" = -nT; then touch "+mark("published")+"; fi\nexit $status\n", 0700)
	copyTestWrite(t, filepath.Join(bin, "rm"), "#!/bin/sh\ntest \"$1\" = -rf && test ! -e "+mark("removing")+" || exec "+tool("rm")+" \"$@\"\n"+
		"shift\nfor stage; do "+tool("rm")+" -f \"$stage/data/first\"; done\ntouch "+mark("removing")+"\n"+
		"until test -e "+mark("published")+"; do sleep 0.02; done\necho 'Directory not empty' >&2\nexit 1\n", 0700)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	relayTestServer(t, s)
	v, err := vm.Dial(t.Context(), connOf(s))
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- copyPath(ctx, v, transfer{local, filepath.Join(dir, "tree")}, false, true) }()
	waitCopySignal(t, filepath.Join(marks, "extracting"), done)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled copy: %v", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("cancelled copy left %v, %v", entries, err)
	}
}

// rm cannot remove the stage while tar still adds files, and a large tree outlasts its retries.
func TestCopyCancelledDuringLongExtractLeavesNothing(t *testing.T) {
	requireSyncTools(t)
	_, s, _ := streamCmdFixture(t)
	dir, bin, marks := t.TempDir(), t.TempDir(), t.TempDir()
	mark := func(name string) string { return remote.Quote(filepath.Join(marks, name)) }
	tool := func(name string) string { return remote.Quote(copyTestTool(t, name)) }
	local := filepath.Join(t.TempDir(), "tree")
	if err := os.Mkdir(local, 0700); err != nil {
		t.Fatal(err)
	}
	copyTestWrite(t, filepath.Join(local, "file"), "1", 0600)
	// tar extracts until its archive ends or the test does.
	copyTestWrite(t, filepath.Join(bin, "tar"), "#!/bin/sh\ntest \"$1\" = -xf || exec "+tool("tar")+" \"$@\"\n"+
		"ln \"$2\" "+mark("archive")+" && mkdir \"$4/data\" && touch "+mark("extracting")+" || exit\n"+
		"while test -s "+mark("archive")+" && test ! -e "+mark("stop")+"; do "+tool("sleep")+" 0.02; done\ntouch "+mark("ended")+"\n", 0700)
	copyTestWrite(t, filepath.Join(bin, "rm"), "#!/bin/sh\ntest \"$1\" = -rf && test ! -e "+mark("ended")+" || exec "+tool("rm")+" \"$@\"\n"+
		"echo 'Directory not empty' >&2\nexit 1\n", 0700)
	copyTestWrite(t, filepath.Join(bin, "sleep"), "#!/bin/sh\ni=0\nwhile test $i -lt 25 && test ! -e "+mark("ended")+"; do i=$((i+1)); "+tool("sleep")+" 0.02; done\n", 0700)
	defer copyTestWrite(t, filepath.Join(marks, "stop"), "", 0600)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	relayTestServer(t, s)
	v, err := vm.Dial(t.Context(), connOf(s))
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- copyPath(ctx, v, transfer{local, filepath.Join(dir, "tree")}, false, true) }()
	waitCopySignal(t, filepath.Join(marks, "extracting"), done)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled copy: %v", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("cancelled copy left %v, %v", entries, err)
	}
}

func TestBuildCacheSaveBySessionAndRestoreAcrossMachines(t *testing.T) {
	requireSyncTools(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	app, s, out := streamCmdFixture(t)
	s.CachePaths = []string{"build cache", "~/missing"}
	if err := app.Store.Save(s); err != nil {
		t.Fatal(err)
	}
	source, err := vm.Dial(t.Context(), connOf(s))
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	if err := source.RunCtx(t.Context(), `mkdir "$HOME/build cache" && printf '%s' compiled > "$HOME/build cache/object"`, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := app.dispatch(t.Context(), []string{"-o", "json", "cache-save", s.ID}); err != nil {
		t.Fatal(err)
	}
	var result struct {
		ID    string
		Saved []string
	}
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.ID != s.ID || len(result.Saved) != 1 || result.Saved[0] != "build cache" {
		t.Fatalf("cache-save = %s", out)
	}

	_, targetSession, _ := streamCmdFixture(t)
	target, err := vm.Dial(t.Context(), connOf(targetSession))
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	for _, want := range []string{"compiled", "new"} {
		if err := app.restoreCaches(t.Context(), target, []string{"~/build cache", "missing"}); err != nil {
			t.Fatal(err)
		}
		got, err := target.OutputCtx(t.Context(), `test ! -e "$HOME/missing" && cat "$HOME/build cache/object"`)
		if err != nil || got != want {
			t.Fatalf("restored cache = %q, %v; want %q", got, err, want)
		}
		if err := target.RunCtx(t.Context(), `printf '%s' new > "$HOME/build cache/object"`, nil, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRestoreFindsSnapshotReplacedMeanwhile(t *testing.T) {
	requireSyncTools(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	app, s, _ := streamCmdFixture(t)
	v, err := vm.Dial(t.Context(), connOf(s))
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	run := func(cmd string) {
		t.Helper()
		if err := v.RunCtx(t.Context(), cmd, nil, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	run(`mkdir "$HOME/first" "$HOME/second" && printf new > "$HOME/second/object"`)
	paths := []string{"~/first", "~/second"}
	var snapshot string
	if err := withBuildCache(true, func(root *os.Root) error {
		for _, p := range paths {
			if _, err := saveBuildCache(t.Context(), v, root, p); err != nil {
				return err
			}
		}
		latest, err := pruneBuildCaches(t.Context(), root, app.now())
		snapshot = filepath.Join(root.Name(), latest[buildCacheKey("~/second")])
		return err
	}); err != nil {
		t.Fatal(err)
	}
	run(`rm -r "$HOME/first" "$HOME/second"`)
	// Another cache-save replaces the second snapshot while the first is restored.
	bin, tar := t.TempDir(), copyTestTool(t, "tar")
	old, replacement := remote.Quote(snapshot), remote.Quote(filepath.Join(filepath.Dir(snapshot), buildCacheKey("~/second")+"-new.tar"))
	copyTestWrite(t, filepath.Join(bin, "tar"), "#!/bin/sh\ntest ! -e "+old+" || mv "+old+" "+replacement+"\nexec "+remote.Quote(tar)+" \"$@\"\n", 0700)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := app.restoreCaches(t.Context(), v, paths); err != nil {
		t.Fatal(err)
	}
	if got, err := v.OutputCtx(t.Context(), `cat "$HOME/second/object"`); err != nil || got != "new" {
		t.Fatalf("second cache = %q, %v", got, err)
	}
}

func TestBuildCacheRetention(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	now := time.Now()
	put := func(key, suffix string, timestamp time.Time) string {
		t.Helper()
		name := buildCacheKey(key) + "-" + suffix + ".tar"
		if err := root.WriteFile(name, nil, 0600); err != nil {
			t.Fatal(err)
		}
		full := filepath.Join(dir, name)
		if err := os.Chtimes(full, timestamp, timestamp); err != nil {
			t.Fatal(err)
		}
		return name
	}
	expired := put("expired", "old", now.Add(-buildCacheAge))
	superseded := put("0", "old", now.Add(-time.Hour))
	const pending = ".pending-interrupted"
	if err := root.WriteFile(pending, nil, 0600); err != nil {
		t.Fatal(err)
	}
	stale := now.Add(-buildCacheAge - time.Hour)
	if err := os.Chtimes(filepath.Join(dir, pending), stale, stale); err != nil {
		t.Fatal(err)
	}
	for i := range buildCacheLimit + 1 {
		put(fmt.Sprint(i), "new", now.Add(-time.Duration(i)*time.Second))
	}
	latest, err := pruneBuildCaches(t.Context(), root, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(latest) != buildCacheLimit || latest[buildCacheKey(fmt.Sprint(buildCacheLimit))] != "" {
		t.Fatalf("wrong number of retained snapshots: %d", len(latest))
	}
	for _, name := range []string{expired, superseded, pending} {
		if _, err := root.Lstat(name); !os.IsNotExist(err) {
			t.Fatalf("%s was not pruned: %v", name, err)
		}
	}
}

func TestValidateCaches(t *testing.T) {
	for _, paths := range [][]string{{""}, {"/"}, {"~/."}, {"../x"}, {"a/../b"}, {"cache\n"}, {"a", "~/a"}, {"a/b", "a"}} {
		if err := validateCaches(paths); err == nil {
			t.Errorf("accepted %q", paths)
		}
	}
	if err := validateCaches([]string{"~/compiler cache", "/var/tmp/build", "dependency-cache"}); err != nil {
		t.Fatal(err)
	}
}

// Windows reports no executable bit: sync uploaded every script again each time and took the bit away.
func TestSyncWithoutLocalExecBits(t *testing.T) {
	requireSyncTools(t)
	localExecBits = false
	t.Cleanup(func() { localExecBits = runtime.GOOS != "windows" })
	_, s, _ := streamCmdFixture(t)
	v, err := vm.Dial(t.Context(), connOf(s))
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	file := filepath.Join(t.TempDir(), "run")
	sync := func(contents string, want int) {
		t.Helper()
		copyTestWrite(t, file, contents, 0600)
		if n, err := syncTree(t.Context(), v, file, "~/bin/run"); err != nil || n != want {
			t.Fatalf("sync = %d, %v, want %d uploads", n, err, want)
		}
	}
	sync("one", 1)
	if err := v.RunCtx(t.Context(), `test ! -x "$HOME/bin/run" && chmod u+x "$HOME/bin/run"`, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	sync("one", 0)
	sync("two", 1)
	if got, err := v.OutputCtx(t.Context(), `test -x "$HOME/bin/run" && cat "$HOME/bin/run"`); err != nil || got != "two" {
		t.Errorf("remote script = %q, %v, want the new one, still executable", got, err)
	}
}

func TestSyncBatchesManyFilesAndChecksNestedSymlinks(t *testing.T) {
	requireSyncTools(t)
	f := newFixture(t)
	v, err := vm.Dial(t.Context(), connOf(f.s))
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	local := t.TempDir()
	sub := filepath.Join(local, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		" leading space ": "lead",
		"file 'quoted'":   "quote",
		"-flag":           "dash",
		"sub/nested":      "deep",
	}
	for rel, body := range files {
		copyTestWrite(t, filepath.Join(local, rel), body, 0o600)
	}
	before := len(f.srv.Commands())
	if n, err := syncTree(t.Context(), v, local, "~/batched"); err != nil || n != len(files) {
		t.Fatalf("initial sync = %d, %v; want %d", n, err, len(files))
	}
	if cmds := len(f.srv.Commands()) - before; cmds > 3 {
		t.Errorf("initial sync ran %d commands, want <= 3", cmds)
	}
	for rel, want := range files {
		got, err := os.ReadFile(filepath.Join(f.srv.Home, "batched", rel))
		if err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", rel, got, err, want)
		}
	}
	before = len(f.srv.Commands())
	if n, err := syncTree(t.Context(), v, local, "~/batched"); err != nil || n != 0 {
		t.Fatalf("repeat sync = %d, %v; want 0", n, err)
	}
	if cmds := len(f.srv.Commands()) - before; cmds != 1 {
		t.Errorf("unchanged repeat sync ran %d commands, want 1", cmds)
	}
	if err := os.RemoveAll(filepath.Join(f.srv.Home, "batched", "sub")); err != nil {
		t.Fatal(err)
	}
	realDir := filepath.Join(f.srv.Home, "real-sub")
	if err := os.Mkdir(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realDir, filepath.Join(f.srv.Home, "batched", "sub")); err != nil {
		t.Fatal(err)
	}
	copyTestWrite(t, filepath.Join(local, "new"), "should-not-upload", 0o600)
	if _, err := syncTree(t.Context(), v, local, "~/batched"); err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Fatalf("nested symlink sync = %v, want symbolic link refusal", err)
	}
	if _, err := os.Stat(filepath.Join(f.srv.Home, "batched", "new")); !os.IsNotExist(err) {
		t.Fatalf("sync mutated remote state before rejecting nested symlink: %v", err)
	}
}
