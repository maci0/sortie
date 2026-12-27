package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/sshtest"
	"github.com/maci0/sortie/internal/vm"
)

func TestServiceEnvironment(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("detached TTL needs Unix")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "sortie.yaml")
	script := filepath.Join(dir, "init.sh")
	data := []byte("echo setup")
	if err := os.WriteFile(script, data, 0600); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`services:
  worker:
    profile: bench
    setup: [%q]
    lock: {%q: "%x"}
    healthcheck: {command: "test -f ready", interval: 3s}
    workdir: /tmp
    ttl: 2h
    restart: on-failure
`, script, script, sha256.Sum256(data))
	if err := os.WriteFile(file, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	jobs, err := manifest(file)
	if err != nil {
		t.Fatal(err)
	}
	f := jobs[0].run
	if len(f.setup) != 1 || !bytes.Equal(f.setup[0], data) || f.check.Interval != manifestDuration(3*time.Second) || f.ttl != 2*time.Hour || !f.supervise || f.workdir != "/tmp" {
		t.Fatal("lost service environment")
	}
	if err = os.WriteFile(script, []byte("echo edited"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := manifest(file); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("changed dependency: %v", err)
	}
}

func TestSkillInstallPreservesEdits(t *testing.T) {
	dir := t.TempDir()
	var out bytes.Buffer
	a := App{Out: &out, json: true}
	args := []string{"install", dir}
	for _, changed := range []bool{true, false} {
		out.Reset()
		if err := a.installSkill(t.Context(), args); err != nil || !strings.Contains(out.String(), fmt.Sprintf(`"changed":%t`, changed)) {
			t.Fatalf("%s %v", out.String(), err)
		}
	}
	path := filepath.Join(dir, "sortie", "SKILL.md")
	if err := os.WriteFile(path, []byte("edited"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.installSkill(t.Context(), args); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("overwrote edits or missing --force hint: %v", err)
	}
	// --force overwrites modified/outdated SKILL.md, then reports changed=false when already up to date.
	forceArgs := []string{"install", "--force", dir}
	for _, changed := range []bool{true, false} {
		out.Reset()
		if err := a.installSkill(t.Context(), forceArgs); err != nil || !strings.Contains(out.String(), fmt.Sprintf(`"changed":%t`, changed)) {
			t.Fatalf("--force: %s %v", out.String(), err)
		}
	}
	// --force still refuses to overwrite a symlink.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "other"), path); err != nil {
		t.Fatal(err)
	}
	if err := a.installSkill(t.Context(), forceArgs); err == nil {
		t.Fatal("--force overwrote symlink")
	}
}

func TestSnapshotAndEvents(t *testing.T) {
	a, s, out := streamCmdFixture(t)
	s.Args = []string{"sensitive-argument"}
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	a.json = true
	if err := a.snapshot(t.Context(), []string{s.ID}); err != nil || strings.Contains(out.String(), "sensitive-argument") {
		t.Fatalf("snapshot: %v", err)
	}
	a.record(s, "started", nil)
	out.Reset()
	if err := a.history(t.Context(), []string{"--follow=false", s.ID}, true); err != nil || !strings.Contains(out.String(), `"action":"started"`) {
		t.Fatalf("events: %s %v", out.String(), err)
	}
}

func TestRunConnectAttempts(t *testing.T) {
	for _, value := range []string{"0", "21", "bogus", "2"} {
		f, err := parseRunFlags([]string{"--connect-attempts=" + value, "shell"})
		if value == "2" {
			if err != nil || f.connectAttempts != 2 {
				t.Fatalf("valid attempts: %v", err)
			}
		} else if err == nil {
			t.Errorf("accepted %q", value)
		}
	}
}

func TestRunSetup(t *testing.T) {
	dir := t.TempDir()
	write := func(name, data string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	one, two := write("one.sh", "echo one >>order"), write("two.sh", "echo two >>order")
	f, err := parseRunFlags([]string{"--setup=" + one, "--setup", two, "shell"})
	if err != nil || len(f.setup) != 2 {
		t.Fatalf("setup flags: %d scripts, %v", len(f.setup), err)
	}
	for _, bad := range []string{filepath.Join(dir, "missing.sh"), write("empty.sh", ""), write("binary", "a\x00b"), dir} {
		if _, err := parseRunFlags([]string{"--setup=" + bad, "shell"}); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if f, err := parseRunFlags([]string{"--setup=missing.sh", "--help"}); err != nil || !f.help {
		t.Errorf("--help with a missing setup file: %v", err)
	}

	a, s, _ := streamCmdFixture(t)
	v, err := vm.Dial(t.Context(), connOf(s))
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	if err := a.setupEnvironment(t.Context(), v, f); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := v.RunCtx(t.Context(), "cat order", nil, &out, nil); err != nil || out.String() != "one\ntwo\n" {
		t.Fatalf("setup order %q: %v", out.String(), err)
	}
	// A command that reads standard input must not consume the rest of the script.
	f.setup = [][]byte{[]byte("cat >/dev/null\necho three >>order\n")}
	if err := a.setupEnvironment(t.Context(), v, f); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := v.RunCtx(t.Context(), "tail -n 1 order", nil, &out, nil); err != nil || out.String() != "three\n" {
		t.Fatalf("setup skipped the lines after a command that reads stdin: %q, %v", out.String(), err)
	}
	if err := (&serviceCheck{Command: "cat >/dev/null\nfalse", Timeout: manifestDuration(time.Second), Interval: manifestDuration(time.Minute)}).wait(t.Context(), v, connOf(s), ""); err == nil {
		t.Error("healthcheck passed without its last line")
	}
	f.setup = [][]byte{[]byte("echo no-such-package >&2; false; echo unreachable")}
	if err := a.setupEnvironment(t.Context(), v, f); err == nil || !strings.Contains(err.Error(), "no-such-package") || strings.Contains(err.Error(), "unreachable") {
		t.Fatalf("failed setup: %v", err)
	}
}

// A connection lost while a script is sent must not run the part that arrived: a cut last line such as
// "rm -rf /a/build" is a different command.
func TestCutOffScriptRunsNothing(t *testing.T) {
	_, s, _ := streamCmdFixture(t)
	v, err := vm.Dial(t.Context(), connOf(s))
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	const script = "echo one >>ran\necho two >>ran"
	whole, err := io.ReadAll(scriptInput(script))
	if err != nil {
		t.Fatal(err)
	}
	ran := func() string {
		t.Helper()
		var out bytes.Buffer
		if err := v.RunCtx(t.Context(), "cat ran 2>/dev/null || :", nil, &out, nil); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	for _, n := range []int{0, len("echo one >>ran\n"), len(script) - 1, len(script), len(whole) - 1} {
		err := runLaunchCommand(t.Context(), v, runScript, bytes.NewReader(whole[:n]))
		if err == nil || !strings.Contains(err.Error(), "incomplete") {
			t.Errorf("%d of %d bytes: %v, want an error naming the incomplete script", n, len(whole), err)
		}
		if got := ran(); got != "" {
			t.Fatalf("%d of %d bytes ran %q", n, len(whole), got)
		}
	}
	if err := runLaunchCommand(t.Context(), v, runScript, bytes.NewReader(whole)); err != nil || ran() != "one\ntwo\n" {
		t.Fatalf("whole script ran %q: %v", ran(), err)
	}
}

// The profile already runs while its healthcheck waits, so a lost connection must not end or hide the check.
func TestHealthcheckAfterLostConnection(t *testing.T) {
	_, other, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(other)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		command   string
		lose      bool           // the connection before the first check
		change    func(*vm.Conn) // what a new connection meets
		interrupt bool           // between two dials
		dials     int64
		want      []string // in the error, none for a passed check
	}{
		{name: "machine answers again", command: "true", lose: true, dials: 2},
		{name: "killed check", command: "[ -e tried ] || { touch tried; kill -9 $$; }", dials: 1},
		{name: "another host key", command: "true", lose: true, dials: 2, want: []string{"lost the connection", "host key"},
			change: func(c *vm.Conn) { c.HostKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))) }},
		{name: "interrupt", command: "true", lose: true, interrupt: true, dials: 1, want: []string{"lost the connection", "context canceled"},
			change: func(c *vm.Conn) { c.Addr = "127.0.0.1:1" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, server := t.TempDir(), t.TempDir()
			t.Setenv("HOME", client)
			t.Setenv("SORTIE_SSH_KEY", "")
			t.Setenv("SSH_AUTH_SOCK", "")
			srv := sshtest.Start(t, client, server)
			conn := vm.Conn{ID: "1207-150000", Transport: session.TransportSSH, Addr: srv.Addr, User: "tester"}
			vm.SetDialSleep(nil)
			v, err := vm.Dial(t.Context(), conn)
			if err != nil {
				t.Fatal(err)
			}
			defer v.Close()
			if tc.lose {
				v.Close()
			}
			if tc.change != nil {
				tc.change(&conn)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.interrupt { // only here: the keepalive of a new connection would call it too
				t.Cleanup(func() { vm.SetDialSleep(nil) })
				vm.SetDialSleep(func(ctx context.Context, _ time.Duration) error { cancel(); return ctx.Err() })
			}
			check := &serviceCheck{Command: tc.command, Interval: manifestDuration(10 * time.Millisecond), Timeout: manifestDuration(20 * time.Second)}
			err = check.wait(ctx, v, conn, "")
			if len(tc.want) == 0 && err != nil || len(tc.want) != 0 && (err == nil || errors.Is(err, context.DeadlineExceeded)) {
				t.Errorf("wait = %v", err)
			}
			for _, want := range tc.want {
				if err != nil && !strings.Contains(err.Error(), want) {
					t.Errorf("wait = %v, want %q", err, want)
				}
			}
			if n := srv.Conns(); n != tc.dials {
				t.Errorf("%d connections, want %d", n, tc.dials)
			}
		})
	}
}

func TestWaitCloudInit(t *testing.T) {
	bin, dir := t.TempDir(), t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	a, s, _ := streamCmdFixture(t)
	stderr := &bytes.Buffer{}
	a.Err = stderr
	v, err := vm.Dial(t.Context(), connOf(s))
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	status, done := filepath.Join(dir, "status.json"), filepath.Join(dir, "done")
	for _, tc := range []struct {
		name    string
		started bool
		exit    int
		warns   bool
	}{
		{"never started", false, 0, false},
		{"finished", true, 0, false},
		{"recoverable errors", true, 2, false},
		{"failed", true, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stderr.Reset()
			_ = os.Remove(done)
			if tc.started {
				if err := os.WriteFile(status, nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			stub := fmt.Sprintf("#!/bin/sh\n[ \"$*\" = \"status --wait\" ] || exit 9\nsleep 0.2\n: >'%s'\nexit %d\n", done, tc.exit)
			if err := os.WriteFile(filepath.Join(bin, "cloud-init"), []byte(stub), 0700); err != nil {
				t.Fatal(err)
			}
			if err := a.waitCloudInit(t.Context(), v, status); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(done); (err == nil) != tc.started {
				t.Errorf("waited = %v, want %v", err == nil, tc.started)
			}
			if got := strings.Contains(stderr.String(), "cloud-init reported an error"); got != tc.warns {
				t.Errorf("warning = %v, want %v: %s", got, tc.warns, stderr)
			}
		})
	}
	v.Close()
	if err := a.waitCloudInit(t.Context(), v, status); err == nil {
		t.Error("a lost connection passed as finished")
	}
}
