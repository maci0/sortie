//go:build unix

package backend

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	mathrand "math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/ntfy"
	"github.com/maci0/sortie/internal/session"
)

const (
	bootTestKey  = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	bootTestSeed = "00112233445566778899aabbccddeeff"
	bootTestID   = "bc-11111111-2222-4333-8444-555555555555"
)

var bootTestDate = time.Date(2026, 11, 2, 1, 2, 3, 0, time.UTC)

// bootSeed returns the seed in the boot terminal name of envJSON.
func bootSeed(envJSON, name string) string {
	seed, _, _ := parseBoot(bootTerminals(envJSON)[name])
	return seed
}

func bootTestRendezvous() BootRendezvous {
	return BootRendezvous{NtfyRendezvous{&ntfy.Client{Base: "https://ntfy.invalid/"}}}
}

// The boot terminal opens SSH only for a VM whose topic the launcher announced.
func TestBootScriptNeedsAnnouncement(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("runs the VM's boot script, which runs on Linux")
	}
	cmd, err := bootTestRendezvous().bootCommand(bootTestSeed, bootTestDate, bootTestKey)
	if err != nil {
		t.Fatal(err)
	}
	unpack, ok := strings.CutSuffix(cmd, " | bash")
	if !ok {
		t.Fatalf("command does not end in bash: %s", cmd)
	}
	script, err := exec.Command("/bin/bash", "-c", unpack).Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, id, message string
		opens             bool
		polls             int
	}{
		{"announced", bootTestID, bootWanted, true, 1},
		{"announced, first poll fails", bootTestID, bootWanted, true, 2},
		{"not announced", bootTestID, "", false, 1},
		{"other message", bootTestID, "x" + bootWanted, false, 1},
		{"not an agent", "vm-1", bootWanted, false, 0},
		{"no agent ID", "", bootWanted, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			topic := bootTopicFor(bootTestSeed, tc.id)
			home := t.TempDir()
			bin := filepath.Join(home, "bin")
			if err := os.Mkdir(bin, 0o755); err != nil {
				t.Fatal(err)
			}
			idFile := filepath.Join(home, "id")
			for name, body := range map[string]string{
				filepath.Join(bin, "bash"):      "#!/bin/sh\ncat > \"$HOME/block\"\n",
				filepath.Join(bin, "sleep"):     "#!/bin/sh\nexit 0\n",
				filepath.Join(bin, "curl"):      "#!/bin/sh\necho >>\"$HOME/polls\"\n[ -z \"$FAIL_FIRST\" ] || [ $(wc -l <\"$HOME/polls\") -gt 1 ] || exit 22\nfor a; do :; done\n[ \"$a\" = \"https://ntfy.invalid/" + topic + "/raw?poll=1\" ] && cat \"$HOME/messages\"\n",
				filepath.Join(home, "messages"): tc.message + "\n", idFile: tc.id,
			} {
				if name == idFile && tc.id == "" {
					continue
				}
				if err := os.WriteFile(name, []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			run := exec.CommandContext(t.Context(), "/bin/bash", "-c", strings.Replace(string(script), "/run/agent-store-fuse/self-store-id", idFile, 1))
			run.Env = []string{"HOME=" + home, "PATH=" + bin + ":/usr/bin:/bin", "SORTIE_BOOT_SEED=" + bootTestSeed}
			if tc.polls > 1 {
				run.Env = append(run.Env, "FAIL_FIRST=1")
			}
			out, _ := run.CombinedOutput()
			block, err := os.ReadFile(filepath.Join(home, "block"))
			if opened := err == nil; opened != tc.opens {
				t.Fatalf("ran the SSH bootstrap = %v, want %v\n%s", opened, tc.opens, out)
			}
			if polls, _ := os.ReadFile(filepath.Join(home, "polls")); len(polls) != tc.polls {
				t.Errorf("polled ntfy %d times, want %d", len(polls), tc.polls)
			}
			if !tc.opens {
				return
			}
			want, err := tailcatBlockValidated(bootTestRendezvous(), topic, bootTestKey)
			if err != nil {
				t.Fatal(err)
			}
			if strings.TrimSpace(string(block)) != want {
				t.Errorf("boot block differs from the prompt's:\n%s", block)
			}
		})
	}
}

func TestBootCommandFitsTerminal(t *testing.T) {
	blob := make([]byte, 535) // 4096-bit key size
	mathrand.NewChaCha8([32]byte{1}).Read(blob)
	copy(blob, "\x00\x00\x00\x07ssh-rsa\x00\x00\x00\x03\x01\x00\x01\x00\x00\x02\x01\x00")
	rsa := "ssh-rsa " + base64.StdEncoding.EncodeToString(blob)
	for _, key := range []string{bootTestKey, rsa} {
		cmd, err := bootTestRendezvous().bootCommand(bootTestSeed, bootTestDate, key)
		if err != nil {
			t.Fatal(err)
		}
		if strings.ContainsAny(cmd, "$`\n") {
			t.Errorf("Grok would expand the command before the shell sees it: %s", cmd)
		}
		if len(cmd) > maxBootCommand {
			t.Errorf("command is %d bytes", len(cmd))
		}
	}
	if _, err := bootTestRendezvous().bootCommand(bootTestSeed, bootTestDate, "ssh-ed25519 $(id)"); err == nil {
		t.Error("accepted an unsafe key")
	}
}

func TestPrepareGrokEnvBoot(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	const user = `{"install":"make deps","terminals":[{"name":"web","command":"make up","hidden":true}]}`
	fakeGrokEnvServer(t, user)
	const repo = "github.com/o/r"
	command := func(key string) bootCommandFunc {
		return func(seed string, date time.Time) (string, error) {
			return bootTestRendezvous().bootCommand(seed, date, key)
		}
	}
	now := bootTestDate
	prepare := func(sole bool, boot bootCommandFunc) (seed, env string) {
		t.Helper()
		seed, err := prepareGrokEnv(t.Context(), repo, sole, now, boot)
		if err != nil {
			t.Fatal(err)
		}
		if env, err = grokEnvJSON(t.Context(), repo); err != nil {
			t.Fatal(err)
		}
		return seed, env
	}
	// seedOf returns the seed of key's own terminal.
	seedOf := func(env, key string) string {
		name, err := bootTerminalName(command(key))
		if err != nil {
			t.Fatal(err)
		}
		return bootSeed(env, name)
	}
	// The first launch writes its terminal, even beside another one (--replicas).
	seed, env := prepare(false, command(bootTestKey))
	if seed == "" || seedOf(env, bootTestKey) != seed || !strings.Contains(env, `"start": "`+bootStart+`"`) || !strings.Contains(env, "make up") {
		t.Fatalf("seed %q, environment %s", seed, env)
	}
	key := func(b byte) string {
		return "ssh-ed25519 " + base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, 51))
	}
	// Another key gets its own terminal and seed: a VM never serves one key's launch with another's.
	second, both := prepare(false, command(key(7)))
	if second == "" || second == seed || seedOf(both, key(7)) != second || seedOf(both, bootTestKey) != seed {
		t.Fatalf("seeds %q and %q, environment %s", seed, second, both)
	}
	now = now.Add(5 * 24 * time.Hour)
	for _, sole := range []bool{true, false} {
		for k, want := range map[string]string{bootTestKey: seed, key(7): second} {
			if again, same := prepare(sole, command(k)); again != want || same != both {
				t.Errorf("sole=%v: a current terminal was rewritten (each write costs a build)", sole)
			}
		}
	}
	// Launches with another rendezvous leave them alone. Their snapshots open SSH only when announced.
	if _, env := prepare(false, nil); env != both {
		t.Errorf("an overlapping launch without boot changed the environment: %s", env)
	}
	if _, env := prepare(true, nil); !sameJSON(env, both) {
		t.Errorf("a launch without boot changed the terminals: %s", env)
	}
	// A renewed date keeps the seed, so snapshots with the old date still match.
	now = bootTestDate.Add(bootRenew + 24*time.Hour)
	if again, renewed := prepare(false, command(bootTestKey)); again != seed || renewed == both || seedOf(renewed, key(7)) != second {
		t.Errorf("renewal gave seed %q, environment %s", again, renewed)
	}
	// The other key was not renewed for bootExpiry. Later launches remove its terminal, except one without
	// boot beside another.
	now = bootTestDate.Add(bootExpiry + 48*time.Hour)
	_, before := prepare(false, nil)
	if seedOf(before, key(7)) != second {
		t.Errorf("an overlapping launch without boot changed the environment: %s", before)
	}
	if again, env := prepare(false, command(bootTestKey)); again != seed || seedOf(env, key(7)) != "" || seedOf(env, bootTestKey) != seed || !strings.Contains(env, bootStart) {
		t.Errorf("after expiry: %s", env)
	}
	// A date written by a fast clock is corrected.
	now = now.Add(-10 * 24 * time.Hour)
	if again, env := prepare(false, command(bootTestKey)); again != seed || !strings.Contains(env, "DATE="+now.Format(bootDate)) {
		t.Errorf("a future date stayed: %s", env)
	}
	now = now.Add(2 * bootExpiry)
	if _, env := prepare(true, nil); !sameJSON(env, user) {
		t.Errorf("expired terminals or their start command stayed: %s", env)
	}
}

// refuseEnvWrites lets reads through to the server that stubRPC installed and fails writes.
func refuseEnvWrites(t *testing.T) {
	t.Helper()
	old := rpcHTTPClient
	t.Cleanup(func() { rpcHTTPClient = old })
	rpcHTTPClient = &http.Client{Transport: bootTransport(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/SetPersonalEnvironmentJson") {
			return nil, errors.New("write refused")
		}
		return http.DefaultTransport.RoundTrip(r)
	})}
}

// A snapshot with the stored terminal stays usable when its renewal fails.
func TestPrepareGrokEnvKeepsSeedOnError(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	fakeGrokEnvServer(t, `{}`)
	command := func(seed string, date time.Time) (string, error) {
		return bootTestRendezvous().bootCommand(seed, date, bootTestKey)
	}
	const repo = "github.com/o/r"
	seed, err := prepareGrokEnv(t.Context(), repo, false, bootTestDate, command)
	if err != nil {
		t.Fatal(err)
	}
	refuseEnvWrites(t)
	if got, err := prepareGrokEnv(t.Context(), repo, false, bootTestDate.Add(bootRenew), command); err == nil || got != seed {
		t.Errorf("renewal failed: seed %q, want %q, %v", got, seed, err)
	}
	other := func(seed string, date time.Time) (string, error) {
		return bootTestRendezvous().bootCommand(seed, date, "ssh-ed25519 "+base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 51)))
	}
	if got, err := prepareGrokEnv(t.Context(), repo, false, bootTestDate, other); err == nil || got != "" {
		t.Errorf("installation failed: seed %q, %v", got, err)
	}
	if names, err := PruneBootTerminals(t.Context(), "o/r", true); err == nil || len(names) != 0 {
		t.Errorf("removal failed: reported %q, %v", names, err)
	}
}

// Releases up to 0.30 remove exactly these.
func TestBootNamesDifferFromLegacy(t *testing.T) {
	if legacyBootStart != "true # sortie" || bootTerminal != "sortie-tailcat" || bootStart == legacyBootStart {
		t.Errorf("start %q, legacy start %q, legacy terminal %q", bootStart, legacyBootStart, bootTerminal)
	}
}

func TestPruneBootTerminals(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	const user = `{"install":"make deps","terminals":[{"name":"web","command":"make up"}]}`
	fakeGrokEnvServer(t, user)
	if names, err := PruneBootTerminals(t.Context(), "o/r", true); err != nil || len(names) != 0 {
		t.Fatalf("nothing to remove: %q, %v", names, err)
	}
	command := func(seed string, date time.Time) (string, error) {
		return bootTestRendezvous().bootCommand(seed, date, bootTestKey)
	}
	name, err := bootTerminalName(command)
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := command(bootTestSeed, bootTestDate)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		terminals string
		want      []string
	}{
		{`{"name":"` + bootTerminal + `","command":"old"},{"name":"` + name + `","command":"` + cmd + `"},{"name":"web","command":"make up"}`, []string{bootTerminal, name}},
		{`{"name":"web","command":"make up"}`, nil}, // the terminals were deleted in the dashboard
	} {
		fakeGrokEnvServer(t, `{"install":"make deps","start":"`+bootStart+`","terminals":[`+tc.terminals+`]}`)
		for _, apply := range []bool{false, true} {
			names, err := PruneBootTerminals(t.Context(), "o/r", apply)
			if err != nil || !slices.Equal(names, tc.want) {
				t.Fatalf("apply=%v: %q, %v, want %q", apply, names, err, tc.want)
			}
			env, err := grokEnvJSON(t.Context(), "github.com/o/r")
			if err != nil || sameJSON(env, user) != apply {
				t.Errorf("apply=%v: environment %s, %v", apply, env, err)
			}
		}
	}
	fakeGrokEnvServer(t, `{"terminals":["x"]}`)
	if _, err := PruneBootTerminals(t.Context(), "o/r", false); err == nil {
		t.Error("no error for a malformed environment")
	}
}

// A missing start command and an edited terminal are repaired. The user's own start stays.
func TestLaunchEnvironmentRepairsBoot(t *testing.T) {
	name, err := bootTerminalName(func(seed string, date time.Time) (string, error) {
		return bootTestRendezvous().bootCommand(seed, date, bootTestKey)
	})
	if err != nil {
		t.Fatal(err)
	}
	for given, start := range map[string]string{``: bootStart, `"start":"` + legacyBootStart + `",`: bootStart, `"start":"make up",`: "make up"} {
		got, err := launchEnvironment(`{`+given+`"terminals":[{"name":"`+bootTerminal+`","command":"old"},{"name":"`+name+`","command":"edited"}]}`, false, name, "x", dropAllBoot)
		if err != nil || !sameJSON(got, `{"start":"`+start+`","terminals":[{"name":"`+name+`","command":"x"}]}`) {
			t.Errorf("environment %s, %v", got, err)
		}
	}
}

func TestGrokProvisionBoot(t *testing.T) {
	addr := "tc" + strings.Repeat("A", 50)
	for _, announceFails := range []bool{false, true} {
		t.Run(fmt.Sprintf("announceFails=%v", announceFails), func(t *testing.T) {
			t.Setenv("XDG_CACHE_HOME", t.TempDir())
			fakeGrokEnvServer(t, `{}`)
			var mu sync.Mutex
			var steps []string
			agentID := ""
			rpcHTTPClient = &http.Client{Transport: bootTransport(func(r *http.Request) (*http.Response, error) {
				if strings.HasSuffix(r.URL.Path, "/"+grokStartMethod) {
					body, err := r.GetBody()
					if err != nil {
						return nil, err
					}
					b, _ := io.ReadAll(body)
					mu.Lock()
					agentID = string(protoBytesField(b, 22))
					steps = append(steps, "start")
					mu.Unlock()
				}
				return http.DefaultTransport.RoundTrip(r)
			})}
			posted := map[string]string{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if r.Method == http.MethodPost {
					b, _ := io.ReadAll(r.Body)
					posted[strings.TrimPrefix(r.URL.Path, "/")] = string(b)
					steps = append(steps, "announce")
					if announceFails { // the reply is lost after ntfy took the message
						w.WriteHeader(http.StatusBadGateway)
					}
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]string{"message": bootWanted})
				_ = json.NewEncoder(w).Encode(map[string]string{"message": "tailcat=" + addr})
			}))
			defer srv.Close()
			log := &bytes.Buffer{}
			persisted := ""
			s := &session.Session{ID: "20261208-120000", Backend: "grok", Repo: "o/r", Branch: "main", Dir: t.TempDir()}
			e := Env{
				PubKey: bootTestKey, Log: log, PrepareGrok: func() bool { return true },
				Now:        func() time.Time { return bootTestDate },
				Rendezvous: BootRendezvous{NtfyRendezvous{&ntfy.Client{Base: srv.URL + "/", HTTP: srv.Client(), PollEvery: time.Millisecond}}},
				Persist: func(s *session.Session) error {
					if persisted == "" {
						persisted = s.Topic
					}
					return nil
				},
			}
			// The stub answers the start call without an agent ID, so the launch stops after the topic is set.
			_ = (grok{}).Provision(t.Context(), s, e)
			if !ntfy.ValidTopic(persisted) {
				t.Fatalf("topic %q was not saved before the launch; log %s", persisted, log)
			}
			if announceFails != strings.Contains(log.String(), "SSH may wait for the agent") || strings.Contains(log.String(), persisted) {
				t.Errorf("log = %s", log)
			}
			env, err := grokEnvJSON(t.Context(), "github.com/o/r")
			if err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			defer mu.Unlock()
			name, err := bootTerminalName(func(seed string, date time.Time) (string, error) {
				return e.Rendezvous.(BootRendezvous).bootCommand(seed, date, bootTestKey)
			})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(env, "DATE="+bootTestDate.Format(bootDate)) {
				t.Errorf("the terminal ignores the launch clock: %s", env)
			}
			if want := bootTopicFor(bootSeed(env, name), agentID); agentID == "" || persisted != want {
				t.Errorf("session topic %s, want %s from the started agent %q", persisted, want, agentID)
			}
			if got := strings.Join(steps, " "); got != "announce start" {
				t.Errorf("steps = %q, want the announcement before the start", got)
			}
			if posted[persisted] != bootWanted || len(posted) != 1 {
				t.Errorf("announced %v, session topic %s", posted, persisted)
			}
		})
	}
}

// The agent ID sortie sends is the one it derived the topic from.
func TestLaunchAsSendsAgentID(t *testing.T) {
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		_, _ = w.Write(appendProtoBytes(nil, 1, appendProtoBytes(nil, 1, []byte(bootTestID))))
	}))
	defer srv.Close()
	stubRPC(t, srv)
	s := &session.Session{ID: "20261208-120000", Repo: "o/r", Branch: "main"}
	if err := (grok{}).launchAs(t.Context(), s, "prompt", bootTestID); err != nil {
		t.Fatal(err)
	}
	if got := string(protoBytesField(body, 22)); got != bootTestID {
		t.Errorf("sent agent ID %q", got)
	}
}

// An unreadable environment stops only an overlapping launch without boot: a boot launch can use its agent.
func TestGrokProvisionUnreadableEnvironment(t *testing.T) {
	for _, boot := range []bool{true, false} {
		t.Run(fmt.Sprintf("boot=%v", boot), func(t *testing.T) {
			t.Setenv("XDG_CACHE_HOME", t.TempDir())
			started := false
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				started = started || strings.HasSuffix(r.URL.Path, "/"+grokStartMethod)
				w.WriteHeader(http.StatusBadRequest)
			}))
			defer srv.Close()
			stubRPC(t, srv)
			log := &bytes.Buffer{}
			e := Env{PubKey: bootTestKey, Log: log, PrepareGrok: func() bool { return false }, Rendezvous: bootTestRendezvous()}
			if !boot {
				e.Rendezvous = bootTestRendezvous().NtfyRendezvous
			}
			s := &session.Session{ID: "20261208-120000", Backend: "grok", Repo: "o/r", Branch: "main", Dir: t.TempDir()}
			err := (grok{}).Provision(t.Context(), s, e)
			if err == nil || started != boot || strings.Contains(log.String(), "could not prepare the Grok environment") != boot {
				t.Errorf("started = %v, err = %v, log %s", started, err, log)
			}
		})
	}
}

func TestResumeLeavesDeclinedAgent(t *testing.T) {
	for _, tc := range []struct{ name, reply, want string }{
		{"plain", "DECLINED. I will not wait.", "declined to hold"},
		{"bold", "**DECLINED**: no", "declined to hold"},
		{"italic", "_DECLINED_", "declined to hold"},
		{"in a sentence", "I have to report DECLINED because", "declined to hold"},
		{"past the display cap", strings.Repeat("x ", maxAgentMessageBytes) + "DECLINED", "declined to hold"},
		{"unreadable", "", "HTTP 400"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_CACHE_HOME", t.TempDir())
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "AddAsyncFollowupBackgroundComposer"):
					t.Error("asked the agent again")
					fmt.Fprint(w, `{}`)
				case strings.HasSuffix(r.URL.Path, "GetBackgroundComposerConversation"):
					if tc.reply == "" {
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					fmt.Fprintf(w, `{"conversation":[{"type":"MESSAGE_TYPE_AI","text":%q}]}`, tc.reply)
				default:
					fmt.Fprint(w, `{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_FINISHED"}}}`)
				}
			}))
			defer srv.Close()
			stubRPC(t, srv)
			resumed, err := (grok{}).Resume(t.Context(), &session.Session{ID: "20261208-120000", Agent: "bc-1"})
			if resumed || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Resume = %v, %v", resumed, err)
			}
			if errors.Is(err, ErrDeclined) != (tc.reply != "") {
				t.Errorf("ErrDeclined does not match %v", err)
			}
		})
	}
}
