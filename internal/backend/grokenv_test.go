//go:build unix

package backend

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/ntfy"
	"github.com/maci0/sortie/internal/session"
)

func TestWithBootTerminal(t *testing.T) {
	terminals := func(t *testing.T, envJSON string) []map[string]string {
		t.Helper()
		var obj struct {
			Terminals []map[string]string `json:"terminals"`
		}
		if err := json.Unmarshal([]byte(envJSON), &obj); err != nil {
			t.Fatalf("output is not JSON: %v\n%s", err, envJSON)
		}
		return obj.Terminals
	}
	user := `{"install":"make deps","terminals":[{"name":"db","command":"pg_ctl start"},{"name":"` + bootTerminal + `","command":"old"}]}`
	got, err := launchEnvironment(user, true, "", "", dropAllBoot)
	if err != nil {
		t.Fatal(err)
	}
	userStart, err := launchEnvironment(`{"start":"make up"}`, true, "", "", dropAllBoot)
	if err != nil || !strings.Contains(userStart, `"start": "make up"`) {
		t.Errorf("user start replaced: %v\n%s", err, userStart)
	}
	if !strings.Contains(got, `"install": "make deps"`) {
		t.Errorf("install key lost:\n%s", got)
	}
	ts := terminals(t, got)
	if len(ts) != 1 || ts[0]["name"] != "db" {
		t.Fatalf("unexpected terminals: %v", ts)
	}
	// Removing it leaves an explicit empty list: grok env deploy ignores {}.
	got, err = launchEnvironment(`{"terminals":[{"name":"`+bootTerminal+`","command":"old"}]}`, false, "", "", dropAllBoot)
	if err != nil {
		t.Fatal(err)
	}
	if !sameJSON(got, `{"terminals":[]}`) {
		t.Errorf("removed = %s, want {\"terminals\":[]}", got)
	}

	// A crashed launch's leftovers (its start and terminal) both go; the user's start stays.
	left, _ := launchEnvironment(`{"start":"`+bootStart+`","terminals":[{"name":"`+bootTerminal+`","command":"old"}]}`, false, "", "", dropAllBoot)
	if !sameJSON(left, `{"terminals":[]}`) {
		t.Errorf("crash leftovers not removed: %s", left)
	}
	if kept, _ := launchEnvironment(`{"start":"make up"}`, false, "", "", dropAllBoot); !sameJSON(kept, `{"start":"make up","terminals":[]}`) {
		t.Errorf("user start removed: %s", kept)
	}

	for _, bad := range []string{"[1]", `{"terminals":"x"}`, "{"} {
		if _, err := launchEnvironment(bad, true, "", "", dropAllBoot); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

// fakeGrok serves the environment RPCs from envJSON (ignoring, like Grok, any write whose text it
// has held before) and puts a grok for agent creation. The log keeps the order of environment
// writes and starts.
func fakeGrok(t *testing.T, envJSON string, retryMessage ...string) (log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "log")
	logf := func(entry string) {
		f, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			t.Error(err)
			return
		}
		defer f.Close()
		fmt.Fprintf(f, "--- %s\n", entry)
	}
	var mu sync.Mutex
	seen := map[string]bool{envJSON: true}
	retried := false
	confirmed := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		data, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(data, &body)
		mu.Lock()
		defer mu.Unlock()
		logf("rpc " + r.URL.Path)
		switch {
		case strings.HasSuffix(r.URL.Path, "/"+grokStartMethod):
			prompt := string(protoBytesField(protoBytesField(protoBytesField(data, 44), 1), 1))
			if !strings.Contains(prompt, "tailcat serve") || strings.Contains(prompt, "sortie-hold-") {
				t.Error("first prompt must bootstrap SSH without a hold file")
			}
			logf("start agent")
			if got := r.Header.Get("Content-Type"); got != "application/proto" {
				t.Errorf("start Content-Type = %q", got)
			}
			_, _ = w.Write(appendProtoBytes(nil, 1, appendProtoBytes(nil, 1, []byte("bc-test"))))
		case strings.HasSuffix(r.URL.Path, "/SetPersonalEnvironmentJson"):
			logf("set " + body["environmentJson"])
			if !seen[body["environmentJson"]] {
				envJSON = body["environmentJson"]
				seen[envJSON] = true
			}
			fmt.Fprint(w, `{}`)
		case strings.HasSuffix(r.URL.Path, "/GetPersonalEnvironmentJson"):
			_ = json.NewEncoder(w).Encode(map[string]string{"environmentJson": envJSON, "repoUrl": body["repoUrl"]})
		case strings.HasSuffix(r.URL.Path, "/GetBackgroundComposerConversation") && len(retryMessage) != 0:
			fmt.Fprint(w, `{"conversation":[{"type":"MESSAGE_TYPE_AI","text":"FAILED: SSH bootstrap failed"}]}`)
		case strings.HasSuffix(r.URL.Path, "/AddAsyncFollowupBackgroundComposer") && len(retryMessage) != 0:
			if retried || !strings.Contains(body["followup"], "tailcat serve") || strings.Contains(body["followup"], retryMessage[0]) {
				t.Error("expected one SSH bootstrap retry without the original message")
			}
			retried = true
			http.Error(w, "lost reply", http.StatusBadGateway)
		case len(retryMessage) != 0:
			status := "FINISHED"
			if confirmed {
				status = "ERROR"
			} else if retried {
				status = "RUNNING"
				confirmed = true
			}
			fmt.Fprintf(w, `{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_%s"}}}`, status)
		default:
			fmt.Fprint(w, `{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_RUNNING"}}}`)
		}
	}))
	t.Cleanup(srv.Close)
	stubRPC(t, srv)

	t.Setenv("HOME", t.TempDir())
	return log
}

// provisionNoAddress runs grok Provision against an ntfy server that never reports an address.
func provisionNoAddress(t *testing.T, s *session.Session, boot bool) (Env, error) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	t.Cleanup(srv.Close)
	old := AddressTimeout
	AddressTimeout = 20 * time.Millisecond
	t.Cleanup(func() { AddressTimeout = old })
	env := Env{PubKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA= me",
		Log: &bytes.Buffer{}, PrepareGrok: func() bool { return boot },
		Rendezvous: NtfyRendezvous{&ntfy.Client{Base: srv.URL + "/", HTTP: srv.Client(), PollEvery: time.Millisecond}}}
	return env, (grok{}).Provision(context.Background(), s, env)
}

// The active snapshot can predate the most recent successful environment write.
func TestGrokSoleLaunchUsesAgentBootstrap(t *testing.T) {
	log := fakeGrok(t, `{"start":"true # sortie","terminals":[{"name":"sortie-tailcat","command":"old"}]}`)
	s := &session.Session{ID: "20261208-010203", Backend: "grok", Repo: "o/r", Dir: t.TempDir()}
	_, err := provisionNoAddress(t, s, true)
	if err == nil {
		t.Fatal("Provision succeeded without an address")
	}
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	steps := string(b)
	if strings.Count(steps, "--- set ") != 1 || strings.Index(steps, "--- start agent") < strings.Index(steps, "--- set ") {
		t.Fatal("expected one environment update before launch")
	}
	got, err := grokEnvJSON(context.Background(), "github.com/o/r")
	want, _ := json.Marshal(map[string]any{"install": toolchainsInstall(), "terminals": []string{}})
	if err != nil || !sameJSON(got, string(want)) {
		t.Fatal("expected reusable install only", err)
	}
}

// A concurrent launch leaves a clean environment untouched.
func TestGrokProvisionWithoutBootLeavesEnvironment(t *testing.T) {
	log := fakeGrok(t, "{}")
	s := &session.Session{ID: "20261208-010204", Backend: "grok", Repo: "o/r", Dir: t.TempDir()}
	_, _ = provisionNoAddress(t, s, false)
	b, _ := os.ReadFile(log)
	if strings.Contains(string(b), "set ") {
		t.Errorf("concurrent launch changed a clean environment:\n%s", b)
	}
}

func TestGrokProvisionPreservesInstall(t *testing.T) {
	fakeGrok(t, `{"install":"make deps"}`)
	for i, id := range []string{"20261208-010206", "20261208-010207"} {
		s := &session.Session{ID: id, Backend: "grok", Repo: "o/r", Dir: t.TempDir()}
		env, _ := provisionNoAddress(t, s, true)
		if w := env.Log.(*bytes.Buffer).String(); strings.Contains(w, "warning") {
			t.Errorf("launch %d: %s", i+1, w)
		}
		got, err := grokEnvJSON(context.Background(), "github.com/o/r")
		if err != nil || !sameJSON(got, `{"install":"make deps","terminals":[]}`) {
			t.Errorf("launch %d left %q (%v)", i+1, got, err)
		}
	}
}

// Strip legacy terminals even when another launch is pending.
func TestGrokProvisionStripsPeerBootTerminal(t *testing.T) {
	peer := `{"install":"make deps","start":"true # sortie","terminals":[{"name":"sortie-tailcat","command":"old"}]}`
	log := fakeGrok(t, peer)
	s := &session.Session{ID: "20261208-010205", Backend: "grok", Repo: "o/r", Dir: t.TempDir()}
	_, _ = provisionNoAddress(t, s, false)
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var steps []string
	for step := range strings.SplitSeq(string(b), "\n--- ") {
		step = strings.TrimPrefix(step, "--- ")
		if strings.HasPrefix(step, "set ") || strings.HasPrefix(step, "start agent") {
			steps = append(steps, strings.TrimSpace(step))
		}
	}
	if len(steps) < 2 || !strings.HasPrefix(steps[0], "set ") || steps[1] != "start agent" {
		t.Fatalf("steps = %q, want the environment set before the agent starts", steps)
	}
	if got := strings.TrimPrefix(steps[0], "set "); len(bootTerminals(got)) != 0 || !sameJSON(got, `{"install":"make deps","terminals":[]}`) {
		t.Errorf("environment before start = %s, want the user's keys and no boot terminal", got)
	}
}

func TestWithBootTerminalInstall(t *testing.T) {
	t.Parallel()
	install := func(envJSON string) string {
		var obj struct {
			Install string `json:"install"`
		}
		if err := json.Unmarshal([]byte(envJSON), &obj); err != nil {
			t.Fatal(err)
		}
		return obj.Install
	}
	for _, tc := range []struct{ name, env, want string }{
		{"empty", `{}`, toolchainsInstall()},
		{"older sortie install", `{"install":"echo old | bash` + toolchainsMark + `"}`, toolchainsInstall()},
		{"user install", `{"install":"make deps"}`, "make deps"},
	} {
		deployed, err := launchEnvironment(tc.env, true, "", "", dropAllBoot)
		if err != nil {
			t.Fatal(err)
		}
		restored, err := launchEnvironment(deployed, false, "", "", dropAllBoot)
		if err != nil {
			t.Fatal(err)
		}
		if got, kept := install(deployed), install(restored); got != tc.want || kept != tc.want {
			t.Errorf("%s: install after deploy %q, after restore %q, want %q", tc.name, got, kept, tc.want)
		}
	}
}

func TestGrokRetriesBootstrapWithoutReplayingUserMessage(t *testing.T) {
	const message = "unique extra setup instruction"
	log := fakeGrok(t, "{}", message)
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	env := Env{
		PubKey:      "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA= me",
		Message:     message,
		PrepareGrok: func() bool { return true },
		Rendezvous:  NtfyRendezvous{&ntfy.Client{Base: srv.URL + "/", HTTP: srv.Client(), PollEvery: time.Millisecond}},
	}
	if err := (grok{}).Provision(ctx, &session.Session{Backend: "grok", Repo: "o/r"}, env); err == nil || !strings.Contains(err.Error(), "is failed before its VM came up") {
		t.Fatalf("expected polling to continue after the lost reply, got %v", err)
	}
	steps, err := os.ReadFile(log)
	if err != nil || strings.Count(string(steps), "/AddAsyncFollowupBackgroundComposer") != 1 {
		t.Fatalf("expected one follow-up, got %q (%v)", steps, err)
	}
}

// A download that breaks off during the Build must not reach the cache: the bootstrap would copy
// it, fail its checksum and never start SSH on any VM of that snapshot.
func TestPrefetchCachesOnlyWholeTarballs(t *testing.T) {
	for _, tc := range []struct {
		name, curl, sum string
		cached          bool
	}{
		{"complete", "exit 0", "exit 0", true},
		{"broken off", "exit 18", "exit 0", false},
		{"wrong content", "exit 0", "exit 1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			bin := filepath.Join(home, "bin")
			if err := os.Mkdir(bin, 0o700); err != nil {
				t.Fatal(err)
			}
			for name, body := range map[string]string{
				"curl":      "while [ \"$1\" != -o ]; do shift; done\necho data > \"$2\"\n" + tc.curl,
				"sha256sum": "read -r sum file && [ ${#sum} -eq 64 ] && [ -s \"$file\" ] || exit 1\n" + tc.sum,
			} {
				if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.CommandContext(t.Context(), "sh", "-c", prefetchCmd())
			cmd.Env = []string{"HOME=" + home, "PATH=" + bin + ":/usr/bin:/bin"}
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("a failed download fails the install command: %v %s", err, out)
			}
			for _, url := range []string{tailcatURL(), tailscaleURL()} {
				_, err := os.Stat(filepath.Join(home, ".cache", "sortie", filepath.Base(url)))
				if cached := err == nil; cached != tc.cached {
					t.Errorf("%s cached = %v, want %v", filepath.Base(url), cached, tc.cached)
				}
			}
		})
	}
}

func TestPrepareGrokEnvTriggersBuildWhenInstallChanges(t *testing.T) {
	var mu sync.Mutex
	envJSON := `{"terminals":[]}`
	var builds []string
	buildStatus := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/GetPersonalEnvironmentJson"):
			_ = json.NewEncoder(w).Encode(map[string]string{"environmentJson": envJSON})
		case strings.HasSuffix(r.URL.Path, "/SetPersonalEnvironmentJson"):
			var body map[string]string
			_ = json.Unmarshal(data, &body)
			envJSON = body["environmentJson"]
			_ = json.NewEncoder(w).Encode(map[string]any{"environment": map[string]string{"publicId": "env-123"}})
		case strings.HasSuffix(r.URL.Path, "/TriggerEnvironmentBuild"):
			var body map[string]string
			_ = json.Unmarshal(data, &body)
			builds = append(builds, body["environmentPublicId"])
			w.WriteHeader(buildStatus)
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	stubRPC(t, srv)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	// Changing install triggers TriggerEnvironmentBuild once with environmentPublicId.
	if _, err := prepareGrokEnv(t.Context(), "github.com/o/r", true, time.Now(), nil); err != nil {
		t.Fatal(err)
	}
	if len(builds) != 1 || builds[0] != "env-123" {
		t.Fatalf("builds after install update = %v, want [env-123]", builds)
	}

	// Updating only terminals does not trigger a build.
	builds = nil
	boot := func(seed string, date time.Time) (string, error) {
		return "export SORTIE_BOOT_SEED=" + seed + " SORTIE_BOOT_DATE=" + date.Format(bootDate) + "; true", nil
	}
	if _, err := prepareGrokEnv(t.Context(), "github.com/o/r", false, time.Now(), boot); err != nil {
		t.Fatal(err)
	}
	if len(builds) != 0 {
		t.Fatalf("builds after terminals-only update = %v, want none", builds)
	}

	// A failing TriggerEnvironmentBuild does not fail prepareGrokEnv.
	buildStatus = http.StatusInternalServerError
	if err := deployGrokEnvFrom(t.Context(), "github.com/o/r", `{"install":"echo updated","terminals":[]}`, envJSON); err != nil {
		t.Fatalf("deployGrokEnvFrom should ignore build trigger failure, got %v", err)
	}
	if len(builds) != 1 || builds[0] != "env-123" {
		t.Fatalf("builds on 500 = %v, want [env-123]", builds)
	}
}
