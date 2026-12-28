package cli

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

func TestNamedFleet(t *testing.T) {
	a, s, out := streamCmdFixture(t)
	s.Name = "worker"
	s.Profile = "bench"
	s.Labels = []string{"role=render"}
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	other := *s
	other.ID = "1207-160000"
	if err := a.Store.SaveNew(&other); err == nil {
		t.Fatal("accepted duplicate name")
	}
	other.Name = "second"
	other.Labels = nil
	if err := a.Store.SaveNew(&other); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args string
		want string
	}{
		{"ps -q -f label=role=render", s.ID + "\n"}, {"ps -q -f name=missing", ""}, {"exec worker -- echo yes", "yes\n"}, {"batch --label role=render --dry-run rm", s.ID},
		{"completion sessions", "worker"}, {"info", "sessions  2\n"}, {"run --dry-run -d --backend ssh --host box --name build --replicas 2 bench", "build-2"},
	} {
		out.Reset()
		err := a.dispatch(t.Context(), strings.Fields(tc.args))
		if err != nil || !strings.Contains(out.String(), tc.want) || tc.want == "" && out.Len() != 0 {
			t.Errorf("%s: %q %v", tc.args, out, err)
		}
	}
	for _, args := range []string{"batch --label role=render rm", "run --name ../no bench", "ps -f bad=x", "exec worker", "run --label x bench", "run --replicas 999 bench", "cp a b", "logs --saved ../x"} {
		if err := a.dispatch(t.Context(), strings.Fields(args)); err == nil {
			t.Errorf("accepted %s", args)
		}
	}
}

func TestSavedLogAndHistory(t *testing.T) {
	a, s, out := streamCmdFixture(t)
	dir := filepath.Join(a.Store.Dir, "logs")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	prefix := strings.Repeat("a", 50000)
	if err := os.WriteFile(filepath.Join(dir, s.ID+".log"), []byte(prefix+"\nb\nc\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for n, want := range map[string]string{"0": "", "1": "c\n", "2": "b\nc\n", "all": prefix + "\nb\nc\n"} {
		out.Reset()
		if err := a.dispatch(t.Context(), []string{"logs", "--saved", "--tail", n, s.ID}); err != nil || out.String() != want {
			t.Fatalf("tail %s: %v length %d", n, err, out.Len())
		}
	}
	code := 7
	a.record(s, "exited", &code)
	out.Reset()
	if err := a.dispatch(t.Context(), []string{"history", s.ID}); err != nil || !strings.HasPrefix(out.String(), "TIME  ") || strings.Count(out.String(), "TIME") != 1 || !strings.Contains(out.String(), "exit=7") {
		t.Fatalf("history: %v %s", err, out)
	}
}

func TestCopyRoundTrip(t *testing.T) {
	if runtime.GOOS == "darwin" {
		// The loopback fixture plays a Linux worker with GNU mv -nT.
		mv, err := exec.LookPath("gmv")
		if err != nil {
			t.Fatal("install GNU mv with brew install coreutils")
		}
		bin := t.TempDir()
		if err := os.Symlink(mv, filepath.Join(bin, "mv")); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	a, s, _ := streamCmdFixture(t)
	s.Name = "copytest"
	if err := a.Store.Save(s); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "a")
	dst := filepath.Join(dir, "b")
	if err := os.Mkdir(src, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "bytes"), []byte{0, 1, 2, 255}, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	remote := "copytest:~/a 'file $HOME"
	for _, pair := range [][]string{{src, remote}, {remote, dst}} {
		if err := a.dispatch(ctx, append([]string{"cp", "-r"}, pair...)); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := os.ReadFile(filepath.Join(dst, "bytes")); err != nil || !bytes.Equal(got, []byte{0, 1, 2, 255}) {
		t.Fatalf("copy: %x %v", got, err)
	}
	if err := a.dispatch(ctx, []string{"cp", "-r", remote, dst}); err == nil {
		t.Fatal("overwrote destination")
	}
}

func TestRefuseArchiveEscape(t *testing.T) {
	for _, h := range []tar.Header{{Name: "data/../../outside"}, {Name: "data", Typeflag: tar.TypeSymlink, Linkname: "/tmp"}, {Name: "data", Typeflag: tar.TypeLink, Linkname: "victim"}} {
		var b bytes.Buffer
		tw := tar.NewWriter(&b)
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := unpack(t.Context(), &b, t.TempDir(), "data", true, true); err == nil {
			t.Fatalf("accepted %v", h)
		}
	}
}

func manifest(file string) ([]job, error) {
	cfg, err := readCompose(file)
	if err != nil {
		return nil, err
	}
	return cfg.jobs(fleetState{})
}

func TestComposePlan(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sortie.yaml")
	if err := os.WriteFile(p, []byte("services:\n  render:\n    profile: bench\n    replicas: 2\n    timeout: 2h\n    download: [/tmp/result:./out]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	jobs, err := manifest(p)
	if err != nil || len(jobs) != 2 || jobs[1].run.name != "render-2" || jobs[0].run.timeout != 2*time.Hour || jobs[0].downloads[0].local != filepath.Join("out", "render-1") {
		t.Fatalf("plan: %+v %v", jobs, err)
	}
	if err = os.WriteFile(p, []byte("services:\n  a:\n    profile: bench\n    unexpected: true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = manifest(p); !errors.As(err, new(usageError)) {
		t.Fatalf("bad config: %v", err)
	}
}

func TestNamedLookupNeverDefaults(t *testing.T) {
	a, s, _ := streamCmdFixture(t)
	if err := a.Store.Save(s); err != nil {
		t.Fatal(err)
	}
	if _, err := a.resolve(t.Context(), "absent"); !errors.As(err, new(session.NotFoundError)) {
		t.Fatal(err)
	}
}

func TestFleetControlAndStats(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux /proc telemetry")
	}
	a, s, out := streamCmdFixture(t)
	s.Profile = "bench"
	s.Name = "testworker"
	s.Labels = []string{"role=demo"}
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	dir := qSessionDir(s)
	if err := a.streamCmd(ctx, s, "mkdir -p "+dir+" && cd "+dir+" && printf '#!/bin/sh\\necho 0 > exit-code\\n' > launch.sh && chmod 700 launch.sh"); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, args := range []string{"rename testworker runner", "stop runner", "start runner", "restart runner", "wait runner", "stats --no-stream runner", "batch --label role=demo exec -- echo ok", "rm --dry-run runner"} {
		out.Reset()
		err := a.dispatch(ctx, strings.Fields(args))
		if err != nil && err != exitCode(0) {
			t.Fatalf("%s: %v", args, err)
		}
		if strings.HasPrefix(args, "stats") && !strings.Contains(out.String(), "CPU") {
			t.Fatalf("stats: %s", out)
		}
		if strings.HasPrefix(args, "batch") && !strings.Contains(out.String(), "ok") {
			t.Fatalf("batch: %s", out)
		}
	}
	if !a.Store.Exists(s.ID) {
		t.Fatal("dry run removed machine")
	}
}

func TestComposeDelivery(t *testing.T) {
	a := &App{Store: session.Store{Dir: t.TempDir()}}
	s := &session.Session{ID: "1207-150000"}
	dir := t.TempDir()
	child := filepath.Join(dir, "nested")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(child, "output")
	if err := os.WriteFile(p, []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	transfers := []transfer{{local: dir, remote: "~/output"}}
	if err := a.confirmCollection(t.Context(), s, transfers); err != nil {
		t.Fatal(err)
	}
	key, err := collectionKey(t.Context(), transfers)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(a.collectionFile(s))
	if err != nil || string(b) != key {
		t.Fatalf("receipt: %v", err)
	}
	if err = os.WriteFile(p, []byte("xyz"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Chtimes(p, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if current, err := collectionKey(t.Context(), transfers); err != nil || key == current {
		t.Fatalf("receipt reused: %v", err)
	}
	if err = a.invalidateCollection(s); err != nil {
		t.Fatal(err)
	}
}

func TestFleetPreflightBlocksEveryLaunch(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "sortie.yaml")
	config := "services:\n  first:\n    backend: ssh\n    host: localhost\n    profile: shell\n" +
		"  second:\n    backend: ssh\n    host: localhost\n    profile: shell\n    upload: [missing:/tmp/input]\n"
	t.Chdir(dir)
	if err := os.WriteFile(file, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	a := &App{Store: session.Store{Dir: filepath.Join(dir, "state")}, Out: &out}
	for _, args := range [][]string{{"compose", "--file", file, "up"}, {"config", "--file", file}} {
		err := a.dispatch(t.Context(), args)
		if err == nil || !strings.Contains(err.Error(), "second: upload: ") || !strings.Contains(err.Error(), "missing: no such file") {
			t.Fatalf("%v: %v", args, err)
		}
	}
	if _, err := os.Stat(a.Store.Dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("preflight created state: %v", err)
	}
}

func TestFleetRejectsOverlappingTransfers(t *testing.T) {
	local := filepath.Join(t.TempDir(), "input")
	if err := os.WriteFile(local, []byte("input"), 0600); err != nil {
		t.Fatal(err)
	}
	worker := job{run: runFlags{backend: "ssh", host: "localhost", profile: "shell"}}
	other := worker
	worker.run.uploads = []transfer{{local: local, remote: "~/inputs"}}
	other.run.uploads = []transfer{{local: local, remote: "inputs/child"}}
	a := &App{}
	if err := a.preflightFleet(t.Context(), []job{worker, other}, true); err == nil || !strings.Contains(err.Error(), "overlapping upload") {
		t.Fatalf("upload preflight: %v", err)
	}
	worker.run.uploads, other.run.uploads = nil, nil
	worker.downloads = []transfer{{local: "results", remote: "/tmp/output"}}
	other.downloads = []transfer{{local: "results/child", remote: "/tmp/output"}}
	if err := a.preflightFleet(t.Context(), []job{worker, other}, true); err == nil || !strings.Contains(err.Error(), "overlapping download") {
		t.Fatalf("download preflight: %v", err)
	}
}

func TestManagedRunOptions(t *testing.T) {
	f, err := parseRunFlags(strings.Fields("-l project=film --name testworker --image alpine -w /tmp --pull always --ttl 1h --timeout 2m -p 8080:80 --upload local:/tmp/input --download /tmp/result:out bench"))
	if err != nil || f.workdir != "/tmp" || f.ttl != time.Hour || f.timeout != 2*time.Minute || f.downloads[0].local != "out" || f.uploads[0].remote != "/tmp/input" {
		t.Fatalf("managed flags %+v: %v", f, err)
	}
	for _, args := range []string{"-d --rm bench", "--ttl 3m --keep bench", "--timeout 0s bench", "--pull always bench", "-w bad bench", "--publish 0:80 bench", "--publish 5:65536 bench", "--download wrong bench"} {
		if _, err := parseRunFlags(strings.Fields(args)); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
}

// A restart while its downloads are copied replaces the results. Those copies must not let a removal
// delete the new ones.
func TestRestartDuringCollectionLeavesNoReceipt(t *testing.T) {
	tar, err := exec.LookPath("tar")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, restart string
		receipt       bool
	}{
		{"none", "true", true},
		{"running", "rm exit-code", false},
		// Older Bash versions, such as that of macOS, compare times in whole seconds.
		{"finished again in the same second", "echo 0 > next && mv next exit-code && touch -r .collecting exit-code", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, s, _ := streamCmdFixture(t)
			s.Profile = "bench"
			if err := a.Store.SaveNew(s); err != nil {
				t.Fatal(err)
			}
			if err := a.streamCmd(t.Context(), s, "echo old > result && mkdir -p "+qSessionDir(s)+" && echo 7 > "+qSessionDir(s)+"/exit-code"); err != nil {
				t.Fatal(err)
			}
			bin := t.TempDir()
			stub := "#!/bin/sh\n(cd \"$HOME/.sortie/" + s.ID + "\" && " + tc.restart + ")\nexec " + tar + " \"$@\"\n"
			if err := os.WriteFile(filepath.Join(bin, "tar"), []byte(stub), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			j := job{id: s.ID, downloads: []transfer{{local: filepath.Join(t.TempDir(), "result"), remote: "result"}}}
			err := a.executeJob(t.Context(), j, "wait", nil)
			if _, exited := errors.AsType[exitCode](err); exited != tc.receipt {
				t.Errorf("wait = %v", err)
			}
			if _, err := os.Stat(a.collectionFile(s)); (err == nil) != tc.receipt {
				t.Errorf("receipt = %v, want %v", err == nil, tc.receipt)
			}
		})
	}
}

// One service can fail or be interrupted after another was collected. A second wait succeeds for the
// collected one, unless its local results have changed since.
func TestWaitAcceptsCollectedResults(t *testing.T) {
	a, s, _ := streamCmdFixture(t)
	s.Profile = "bench"
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	if err := a.streamCmd(t.Context(), s, "echo done > result && mkdir -p "+qSessionDir(s)+" && echo 0 > "+qSessionDir(s)+"/exit-code"); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(t.TempDir(), "result")
	j := job{id: s.ID, downloads: []transfer{{local: local, remote: "result"}}}
	for i := range 2 {
		if err := a.executeJob(t.Context(), j, "wait", nil); err != exitCode(0) {
			t.Fatalf("wait %d: %v", i+1, err)
		}
	}
	if err := os.WriteFile(local, []byte("edited"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.executeJob(t.Context(), j, "wait", nil); err == exitCode(0) {
		t.Error("wait took a changed copy for the collected results")
	}
}

// When a later download fails, a second wait finishes the collection. It keeps a copy that equals the
// remote result, and neither replaces nor accepts any other file at a destination.
func TestWaitFinishesPartialCollection(t *testing.T) {
	a, s, _ := streamCmdFixture(t)
	s.Profile = "bench"
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	remotely := func(cmd string) {
		t.Helper()
		if err := a.streamCmd(t.Context(), s, cmd); err != nil {
			t.Fatal(err)
		}
	}
	remotely("mkdir -p tree/sub " + qSessionDir(s) + " && echo one > tree/sub/a && echo log > log && echo 0 > " + qSessionDir(s) + "/exit-code")
	dir := t.TempDir()
	tree, late := filepath.Join(dir, "tree"), filepath.Join(dir, "late")
	j := job{id: s.ID, downloads: []transfer{
		{local: tree, remote: "tree"}, {local: filepath.Join(tree, "logs", "log"), remote: "log"}, {local: late, remote: "late"},
	}}
	wait := func() error { return a.executeJob(t.Context(), j, "wait", nil) }
	if _, exited := errors.AsType[exitCode](wait()); exited {
		t.Fatal("collected a missing file")
	}
	first, err := os.Stat(filepath.Join(tree, "sub", "a"))
	if err != nil {
		t.Fatal(err)
	}
	remotely("echo late > late")

	for name, change := range map[string]string{late: "from another session", filepath.Join(tree, "sub", "a"): "edited", filepath.Join(tree, "mine"): "added"} {
		old, _ := os.ReadFile(name)
		if err := os.WriteFile(name, []byte(change), 0600); err != nil {
			t.Fatal(err)
		}
		if _, exited := errors.AsType[exitCode](wait()); exited {
			t.Errorf("accepted %s with %q", name, change)
		}
		if b, err := os.ReadFile(name); err != nil || string(b) != change {
			t.Errorf("replaced %s: %q, %v", name, b, err)
		}
		if old == nil {
			err = os.Remove(name)
		} else {
			err = os.WriteFile(name, old, 0600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}

	if err := wait(); err != exitCode(0) {
		t.Fatalf("second wait: %v", err)
	}
	if b, err := os.ReadFile(late); err != nil || string(b) != "late\n" {
		t.Errorf("late = %q, %v", b, err)
	}
	if again, err := os.Stat(filepath.Join(tree, "sub", "a")); err != nil || !os.SameFile(first, again) {
		t.Errorf("replaced the first copy: %v", err)
	}
	if err := a.checkCollection(t.Context(), s, j.downloads); err != nil {
		t.Errorf("receipt: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".sortie-*")); len(left) != 0 {
		t.Errorf("left %v", left)
	}
}
