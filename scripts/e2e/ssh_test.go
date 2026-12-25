//go:build linux

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/sshtest"
)

const (
	cutUpload int32 = iota + 1
	cutDownload
)

type tunnel struct {
	addr     string
	cut      atomic.Int32
	cuts     atomic.Int64
	offline  atomic.Bool
	accepted atomic.Int64
	active   atomic.Int64
	peak     atomic.Int64
}

func loopback(t *testing.T, upstream string) *tunnel {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	p := &tunnel{addr: ln.Addr().String()}
	go func() {
		for {
			client, err := ln.Accept()
			if err != nil {
				return
			}
			if p.offline.Load() {
				_ = client.Close()
				continue
			}
			go p.relay(client, upstream)
		}
	}()
	return p
}

func (p *tunnel) relay(client net.Conn, upstream string) {
	defer client.Close()
	server, err := net.DialTimeout("tcp4", upstream, time.Second)
	if err != nil {
		return
	}
	defer server.Close()
	p.accepted.Add(1)
	active := p.active.Add(1)
	defer p.active.Add(-1)
	for peak := p.peak.Load(); active > peak && !p.peak.CompareAndSwap(peak, active); peak = p.peak.Load() {
	}

	// Count SSH wire bytes independently in each direction. Short setup
	// commands pass through. The large transfer is the first to hit the cap.
	copyDirection := func(dst, src net.Conn, direction int32) {
		if p.cut.Load() == direction {
			if _, err := io.CopyN(dst, src, 512<<10); err == nil && p.cut.CompareAndSwap(direction, 0) {
				p.cuts.Add(1)
				_ = dst.Close()
				return
			}
		}
		_, _ = io.Copy(dst, src)
		_ = dst.Close()
	}
	go copyDirection(server, client, cutUpload)
	copyDirection(client, server, cutDownload)
}

type fixture struct {
	binary, client, server, work string
	env                          []string
	proxy                        *tunnel
	daemon                       *sshtest.Server
}

func newFixture(t *testing.T, binary, tmux string) *fixture {
	t.Helper()
	root := t.TempDir()
	f := &fixture{binary: binary, client: filepath.Join(root, "client"), server: filepath.Join(root, "server"), work: root}
	bin := filepath.Join(root, "bin")
	for _, d := range []string{f.client, f.server, bin, filepath.Join(root, "tmp")} {
		if err := os.Mkdir(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	// A short socket path fits Linux's sockaddr_un limit even with long test names.
	sockets, err := os.MkdirTemp("/tmp", "sortie-ssh-e2e-")
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(sockets, "tmux")
	t.Cleanup(func() {
		cmd := exec.Command(tmux, "-S", socket, "kill-server")
		cmd.Env = []string{"HOME=" + f.server, "PATH=/usr/bin:/bin"}
		_ = cmd.Run()
		_ = os.RemoveAll(sockets)
	})
	write(t, filepath.Join(bin, "tmux"), []byte("#!/bin/sh\nexec "+remote.Quote(tmux)+" -f /dev/null -S "+remote.Quote(socket)+" \"$@\"\n"), 0700)
	// sshtest runs commands with only HOME, PATH and SHELL.
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	s := sshtest.Start(t, f.client, f.server)
	f.daemon = s
	f.proxy = loopback(t, s.Addr)
	keyfile := filepath.Join(f.client, ".ssh", "known_hosts")
	key, err := os.ReadFile(keyfile)
	if err != nil {
		t.Fatal(err)
	}
	_, port, err := net.SplitHostPort(f.proxy.addr)
	if err != nil {
		t.Fatal(err)
	}
	_, keyData, _ := strings.Cut(string(key), " ")
	write(t, keyfile, []byte("[127.0.0.1]:"+port+" "+keyData), 0600)
	t.Cleanup(func() {
		// Downloads stage in /tmp. Remove only directories created by this
		// daemon if a severed connection prevented the application's cleanup.
		stage := regexp.MustCompile(`^umask 077; mkdir '(/tmp/\.sortie-[A-Z2-7]+)'$`)
		for _, command := range s.Commands() {
			if match := stage.FindStringSubmatch(command); match != nil {
				if _, err := os.Lstat(match[1]); err == nil {
					t.Errorf("removing remote staging residue after interruption: %s", match[1])
					if err := os.RemoveAll(match[1]); err != nil {
						t.Error(err)
					}
				}
			}
		}
	})
	f.env = []string{
		"HOME=" + f.client, "PATH=" + os.Getenv("PATH"), "TMPDIR=" + filepath.Join(root, "tmp"),
		"XDG_STATE_HOME=" + filepath.Join(root, "state"), "XDG_CONFIG_HOME=" + filepath.Join(root, "config"),
		"XDG_CACHE_HOME=" + filepath.Join(root, "cache"), "USER=fixture", "LC_ALL=C",
	}
	return f
}

func write(t *testing.T, path string, data []byte, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) cli(t *testing.T, args ...string) ([]byte, string, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, f.binary, args...)
	cmd.Env, cmd.Dir = f.env, f.work
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err == nil {
		return out, stderr.String(), 0
	}
	var exit *exec.ExitError
	if ctx.Err() != nil || !errors.As(err, &exit) {
		t.Fatalf("sortie %v: %v\n%s%s", args, err, out, &stderr)
	}
	return out, stderr.String(), exit.ExitCode()
}

func (f *fixture) expect(t *testing.T, code int, args ...string) []byte {
	t.Helper()
	out, stderr, got := f.cli(t, args...)
	if got != code {
		t.Fatalf("sortie %v: exit %d, want %d\n%s%s", args, got, code, out, stderr)
	}
	return out
}

func (f *fixture) runArgs(flags ...string) []string {
	return append([]string{"-o", "json", "run", "--backend=ssh", "--host=fixture@" + f.proxy.addr}, flags...)
}

func (f *fixture) launch(t *testing.T, flags ...string) string {
	t.Helper()
	var result struct{ ID string }
	out := f.expect(t, 0, f.runArgs(flags...)...)
	if err := json.Unmarshal(out, &result); err != nil || result.ID == "" {
		t.Fatalf("missing session ID: %s (%v)", out, err)
	}
	return result.ID
}

func absent(t *testing.T, p string) {
	t.Helper()
	if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s should be absent: %v", p, err)
	}
}

func read(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func eventually(t *testing.T, want string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatalf("after 20s, still waiting for %s", want)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestLocalSSH(t *testing.T) {
	if os.Getenv("SORTIE_SSH_E2E") != "1" {
		t.Skip("run scripts/e2e/ssh.sh to opt in")
	}
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal("tmux is required")
	}
	binary := filepath.Join(t.TempDir(), "sortie")
	build := exec.CommandContext(t.Context(), "go", "build", "-mod=readonly", "-o", binary, "./cmd/sortie")
	build.Dir = "../.."
	build.Env = append(os.Environ(), "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build sortie: %v\n%s", err, out)
	}

	t.Run("transfer_interruptions", func(t *testing.T) {
		f := newFixture(t, binary, tmux)
		id := f.launch(t, "-d", "shell")
		data := bytes.Repeat([]byte("sortie transfer\n"), 1<<18)
		local, remote := filepath.Join(f.work, "input"), filepath.Join(f.server, "payload")
		write(t, local, data, 0600)
		output := filepath.Join(f.work, "output")
		for i, transfer := range []struct {
			direction           int32
			src, dst, published string
		}{
			{cutUpload, local, id + ":" + remote, remote},
			{cutDownload, id + ":" + remote, output, output},
		} {
			f.proxy.cut.Store(transfer.direction)
			out, stderr, code := f.cli(t, "cp", transfer.src, transfer.dst)
			if code == 0 || f.proxy.cuts.Load() != int64(i+1) {
				t.Fatalf("cp did not fail at the wire cutoff: exit %d\n%s%s", code, out, stderr)
			}
			absent(t, transfer.published)
			f.expect(t, 0, "cp", transfer.src, transfer.dst)
			if !bytes.Equal(read(t, transfer.published), data) {
				t.Fatalf("retried transfer to %s changed the payload", transfer.published)
			}
		}
		f.expect(t, 0, "rm", id)
	})

	t.Run("concurrent_provision_and_cleanup", func(t *testing.T) {
		f := newFixture(t, binary, tmux)
		write(t, filepath.Join(f.work, "worker.sh"), []byte("#!/bin/sh\nexec sleep 90\n"), 0700)
		out := f.expect(t, 0, f.runArgs("-d", "--replicas=3", "--parallel=3", "--name=worker", "--label=role=worker", "./worker.sh")...)
		var result struct {
			Results []struct {
				ID       string
				ExitCode int `json:"exit_code"`
			}
		}
		if err := json.Unmarshal(out, &result); err != nil || len(result.Results) != 3 {
			t.Fatalf("expected three replica results: %s (%v)", out, err)
		}
		ids := make(map[string]bool)
		for _, row := range result.Results {
			if row.ID == "" || ids[row.ID] || row.ExitCode != 0 {
				t.Fatalf("invalid replica result: %+v", row)
			}
			ids[row.ID] = true
			eventually(t, "replica "+row.ID+" to start", func() bool {
				_, err := os.Stat(filepath.Join(f.server, ".sortie", row.ID, "profile.pid"))
				return err == nil
			})
		}
		if f.proxy.peak.Load() < 2 {
			t.Fatal("replica provisioning had no overlapping SSH connections")
		}
		sentinel := f.launch(t, "-d", "--name=sentinel", "shell")
		eventually(t, "the provisioning connections to close", func() bool { return f.proxy.active.Load() == 0 })
		f.proxy.peak.Store(0)
		f.expect(t, 0, "batch", "--label=role=worker", "--parallel=3", "--yes", "rm")
		if f.proxy.peak.Load() < 2 {
			t.Fatal("batch cleanup had no overlapping SSH connections")
		}
		for id := range ids {
			absent(t, filepath.Join(f.server, ".sortie", id))
			absent(t, filepath.Join(f.work, "state", "sortie", id+".json"))
		}
		f.expect(t, 0, "exec", sentinel, "--", "true")
		f.expect(t, 0, "rm", sentinel)
	})

	t.Run("interrupted_provisioning", func(t *testing.T) {
		f := newFixture(t, binary, tmux)
		script := filepath.Join(f.work, "worker.sh")
		// Cross the relay cutoff while staying under the CLI's 1 MiB script limit.
		write(t, script, append([]byte("#!/bin/sh\n"), bytes.Repeat([]byte("# profile padding\n"), 1<<15)...), 0700)
		f.proxy.cut.Store(cutUpload)
		out, stderr, code := f.cli(t, f.runArgs("-d", "./worker.sh")...)
		if code == 0 || f.proxy.cuts.Load() != 1 {
			t.Fatalf("provisioning did not fail at the wire cutoff: exit %d\n%s%s", code, out, stderr)
		}
		commands := strings.Join(f.daemon.Commands(), "\n")
		if !strings.Contains(commands, "/profile'") || !strings.Contains(commands, "rm -rf") {
			t.Fatalf("expected the profile upload and remote rollback to be attempted:\n%s", stderr)
		}
		for _, dir := range []string{
			filepath.Join(f.work, "state", "sortie"),
			filepath.Join(f.server, ".sortie"),
		} {
			entries, err := os.ReadDir(dir)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				if session.ValidID(strings.TrimSuffix(entry.Name(), ".json")) {
					t.Fatalf("rollback left %s/%s", dir, entry.Name())
				}
			}
		}
		write(t, script, []byte("#!/bin/sh\nexit 0\n"), 0700)
		id := f.launch(t, "-d", "./worker.sh")
		f.expect(t, 0, "wait", "--interval=100ms", id)
		f.expect(t, 0, "rm", id)
	})

	t.Run("interrupted_cleanup", func(t *testing.T) {
		f := newFixture(t, binary, tmux)
		write(t, filepath.Join(f.work, "worker.sh"), []byte("#!/bin/sh\nexit 0\n"), 0700)
		id := f.launch(t, "-d", "./worker.sh")
		f.expect(t, 0, "wait", "--interval=100ms", id)
		store := filepath.Join(f.work, "state", "sortie")
		logDir := filepath.Join(store, "logs")
		if err := os.MkdirAll(logDir, 0700); err != nil {
			t.Fatal(err)
		}
		saved := filepath.Join(logDir, id+".log")
		prior := []byte("previously saved log\n")
		write(t, saved, prior, 0600)
		remoteDir := filepath.Join(f.server, ".sortie", id)
		remoteLog := filepath.Join(remoteDir, "run.log")
		full := bytes.Repeat([]byte("remote run log\n"), 1<<18)
		write(t, remoteLog, full, 0600)

		f.proxy.cut.Store(cutDownload)
		out, stderr, code := f.cli(t, "rm", id)
		if code == 0 || f.proxy.cuts.Load() != 1 {
			t.Fatalf("cleanup did not fail at the wire cutoff: exit %d\n%s%s", code, out, stderr)
		}
		if !bytes.Equal(read(t, saved), prior) || !bytes.Equal(read(t, remoteLog), full) {
			t.Fatal("interrupted cleanup changed the saved or remote log")
		}
		f.expect(t, 0, "rm", id)
		if !bytes.Equal(read(t, saved), full) {
			t.Fatal("retry did not save the complete remote log")
		}
		absent(t, remoteDir)
		absent(t, filepath.Join(store, id+".json"))
	})

	t.Run("network_outage", func(t *testing.T) {
		f := newFixture(t, binary, tmux)
		write(t, filepath.Join(f.work, "worker.sh"), []byte("#!/bin/sh\nexec sleep 90\n"), 0700)
		id := f.launch(t, "-d", "./worker.sh")
		dir := filepath.Join(f.server, ".sortie", id)
		pid := filepath.Join(dir, "profile.pid")
		eventually(t, "the outage test workload to start", func() bool {
			info, err := os.Stat(pid)
			return err == nil && info.Size() > 0
		})
		f.proxy.offline.Store(true)
		out, stderr, code := f.cli(t, "rm", id)
		if code == 0 {
			t.Fatalf("rm succeeded while the SSH endpoint was down\n%s%s", out, stderr)
		}
		f.proxy.offline.Store(false)
		f.expect(t, 0, "exec", id, "--", "test", "-s", pid)
		f.expect(t, 0, "rm", id)
		absent(t, dir)
	})

	t.Run("compose_setup_and_healthcheck", func(t *testing.T) {
		f := newFixture(t, binary, tmux)
		guest := filepath.Join(f.server, "service workdir")
		write(t, filepath.Join(f.work, "first.sh"), []byte(`mkdir "service workdir"
printf '%s\n' first > "service workdir/setup"
`), 0600)
		write(t, filepath.Join(f.work, "second.sh"), []byte(`[[ $(cat "service workdir/setup") == first ]]
printf '%s\n' second >> "service workdir/setup"
`), 0600)
		write(t, filepath.Join(f.work, "worker.sh"), []byte(`#!/bin/bash
set -eu
[[ $(cat setup) == $'first\nsecond' ]]
printf '%s\n' ready > ready
`), 0700)
		manifest := filepath.Join(f.work, "sortie.yaml")
		write(t, manifest, []byte(fmt.Sprintf(`services:
  worker:
    backend: ssh
    host: %q
    profile: ./worker.sh
    profile_name: ready-check
    workdir: %q
    setup: [./first.sh, ./second.sh]
    healthcheck:
      interval: 100ms
      timeout: 15s
      command: |
        printf 'probe\n' >> probes
        if mkdir first-probe 2>/dev/null; then exit 1; fi
        [[ $(cat ready) == ready ]]
        printf 'healthy\n' > health
`, "fixture@"+f.proxy.addr, guest)), 0600)
		out := f.expect(t, 0, "-o", "json", "compose", "--file", manifest, "up", "-d")
		var reply struct{ Results []struct{ ID string } }
		if err := json.Unmarshal(out, &reply); err != nil || len(reply.Results) != 1 || !session.ValidID(reply.Results[0].ID) {
			t.Fatalf("compose did not return one session ID: %s (%v)", out, err)
		}
		if got := string(read(t, filepath.Join(guest, "health"))); got != "healthy\n" {
			t.Fatalf("guest health marker = %q", got)
		}
		if got := bytes.Count(read(t, filepath.Join(guest, "probes")), []byte("probe\n")); got < 2 {
			t.Fatalf("healthcheck ran %d times, want at least two", got)
		}
		absent(t, filepath.Join(f.work, "service workdir"))
		f.expect(t, 0, "compose", "--file", manifest, "wait")
		f.expect(t, 0, "compose", "--file", manifest, "--yes", "down")
		absent(t, filepath.Join(f.server, ".sortie", reply.Results[0].ID))
		absent(t, filepath.Join(f.work, "state", "sortie", reply.Results[0].ID+".json"))
	})

	t.Run("restart_retry_limit", func(t *testing.T) {
		f := newFixture(t, binary, tmux)
		f.env = append(f.env, "SORTIE_RESTART_RETRIES=2")
		write(t, filepath.Join(f.work, "worker.sh"), []byte(`#!/bin/sh
set -eu
printf 'attempt\n' >> "$HOME/attempts"
exit 23
`), 0700)
		id := f.launch(t, "-d", "--restart=on-failure", "./worker.sh")
		plan := filepath.Join(f.work, "state", "sortie", "supervisor", id)
		eventually(t, "the supervisor to finish its restart attempts", func() bool {
			_, err := os.Stat(plan)
			return errors.Is(err, os.ErrNotExist)
		})
		if got := string(read(t, filepath.Join(f.server, "attempts"))); got != strings.Repeat("attempt\n", 3) {
			t.Fatalf("guest attempts = %q, want initial run plus two retries", got)
		}
		f.expect(t, 23, "wait", "--interval=100ms", id)
		f.expect(t, 0, "rm", id)
	})

	t.Run("sync_incremental", func(t *testing.T) {
		f := newFixture(t, binary, tmux)
		id := f.launch(t, "-d", "shell")
		source, target := filepath.Join(f.work, "source"), filepath.Join(f.server, "synced tree")
		if err := os.MkdirAll(filepath.Join(source, "nested"), 0700); err != nil {
			t.Fatal(err)
		}
		first, second := filepath.Join(source, "nested", "change"), filepath.Join(source, "keep")
		write(t, first, []byte("before\n"), 0600)
		write(t, second, []byte("stable\n"), 0600)
		sync := func(want int) {
			t.Helper()
			out := f.expect(t, 0, "-o", "json", "sync", id, source, target)
			var reply struct {
				ID       string
				Uploaded *int
			}
			if err := json.Unmarshal(out, &reply); err != nil || reply.ID != id || reply.Uploaded == nil || *reply.Uploaded != want {
				t.Fatalf("sync wanted %d uploads, got %s (%v)", want, out, err)
			}
		}
		sync(2)
		remoteOnly := filepath.Join(target, "guest-only")
		write(t, remoteOnly, []byte("guest\n"), 0600)
		unchanged := filepath.Join(target, "keep")
		stamp := time.Unix(946684800, 0)
		if err := os.Chtimes(unchanged, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		write(t, first, []byte("edited\n"), 0600)
		sync(1)
		sync(0)
		for file, want := range map[string]string{
			filepath.Join(target, "nested", "change"): "edited\n",
			unchanged:  "stable\n",
			remoteOnly: "guest\n",
		} {
			if got := string(read(t, file)); got != want {
				t.Fatalf("%s = %q, want %q", file, got, want)
			}
		}
		if info, err := os.Stat(unchanged); err != nil || !info.ModTime().Equal(stamp) {
			t.Fatalf("unchanged remote file was republished: %v (%v)", info, err)
		}
		f.expect(t, 0, "rm", id)
	})

	for _, flag := range []string{"ttl", "timeout"} {
		t.Run("supervisor_"+flag, func(t *testing.T) {
			f := newFixture(t, binary, tmux)
			write(t, filepath.Join(f.work, "script.sh"), []byte("#!/bin/sh\nexec sleep 90\n"), 0700)
			begin := time.Now()
			id := f.launch(t, "-d", "--"+flag+"=8s", "./script.sh")
			if time.Since(begin) >= 8*time.Second {
				t.Fatal("detached run returned after its deadline")
			}
			dir := filepath.Join(f.server, ".sortie", id)
			store := filepath.Join(f.work, "state", "sortie")
			state := filepath.Join(store, id+".json")
			plan := filepath.Join(store, "supervisor", id)
			eventually(t, "the tmux launcher to claim the workload", func() bool {
				_, err := os.Stat(filepath.Join(dir, "running"))
				return err == nil
			})
			eventually(t, "the supervisor to enforce --"+flag, func() bool {
				if flag == "ttl" {
					_, dirErr := os.Stat(dir)
					_, stateErr := os.Stat(state)
					return errors.Is(dirErr, os.ErrNotExist) && errors.Is(stateErr, os.ErrNotExist)
				}
				_, err := os.Stat(filepath.Join(dir, "exit-code"))
				return err == nil
			})
			if time.Since(begin) < 7*time.Second {
				t.Fatal("workload was stopped before its eight-second deadline")
			}
			eventually(t, "the supervisor to clear its plan", func() bool {
				_, err := os.Stat(plan)
				return errors.Is(err, os.ErrNotExist)
			})
			if flag == "timeout" {
				f.expect(t, 143, "wait", "--interval=100ms", id)
				f.expect(t, 0, "rm", id)
			}
			absent(t, dir)
			absent(t, state)
		})
	}
}
