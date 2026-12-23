//go:build unix

package backend

import (
	"bytes"
	"context"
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
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tailscale/tailcat"

	"github.com/maci0/sortie/internal/ntfy"
	"github.com/maci0/sortie/internal/session"
)

const (
	bootTestSeed = "00112233445566778899aabbccddeeff"
	bootTestID   = "bc-11111111-2222-4333-8444-555555555555"
)

var bootTestDate = time.Date(2026, 11, 2, 1, 2, 3, 0, time.UTC)

// bootSeed returns the seed in the boot terminal name of envJSON.
func bootSeed(envJSON, name string) string {
	seed, _, _ := parseBoot(bootTerminals(envJSON)[name])
	return seed
}

func bootTestRendezvous() *BootRendezvous {
	return &BootRendezvous{
		TailcatRendezvous: &TailcatRendezvous{Timing: &ntfy.Client{PollEvery: time.Millisecond}, listen: listenLocal(nil)},
		announce:          func(context.Context, string, string) {},
	}
}

// The boot terminal opens SSH only on a VM the launcher dialled. Its gate has the address bootGateAddr
// gives the launcher.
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
		offline           bool // the first download and the first gate fail, and nothing is cached
		gate, opens       bool
	}{
		{"announced", bootTestID, testListener, false, true, true},
		{"network after the terminal", bootTestID, testListener, true, true, true},
		{"not announced", bootTestID, "", false, true, false},
		{"other message", bootTestID, testListener + "$(touch pwned)", false, true, false},
		{"short message", bootTestID, "tcshort", false, true, false},
		{"not an agent", "vm-1", testListener, false, false, false},
		{"no agent ID", "", testListener, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			bin := filepath.Join(home, "bin")
			cache := filepath.Join(home, ".cache/sortie")
			for _, d := range []string{bin, cache} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			idFile := filepath.Join(home, "id")
			// Offline, the first call of each program fails.
			const online = "[ ! -e \"$HOME/offline\" ] || [ -e \"$HOME/tried-${0##*/}\" ] || { : >\"$HOME/tried-${0##*/}\"; exit 1; }\n"
			fakeTailcat := "#!/bin/sh\n" + online + "cp \"${2#--key=}\" \"$HOME/gate.json\"\necho \"$1 $3 $4\" >\"$HOME/served\"\nshift 4\n[ ! -s \"$HOME/message\" ] || \"$@\" <\"$HOME/message\" >\"$HOME/answer\"\nexec /bin/sleep 20\n"
			for name, body := range map[string]string{
				filepath.Join(bin, "bash"):                    "#!/bin/sh\ncat > \"$HOME/block\"\ni=0; while [ ! -s \"$HOME/answer\" ] && [ $i -lt 1000 ]; do sleep; i=$((i + 1)); done\n", // the real one outlasts the answer
				filepath.Join(bin, "sleep"):                   "#!/bin/sh\nexec /bin/sleep 0.01\n",
				filepath.Join(bin, "sha256sum"):               "#!/bin/sh\n[ \"$1\" = -c ] || exec /usr/bin/sha256sum\ngrep -q '^" + tailcatSHA256 + "  tc.tgz$'\n",
				filepath.Join(bin, "curl"):                    "#!/bin/sh\n" + online + "echo archive > tc.tgz\n",
				filepath.Join(home, "offline"):                "",
				filepath.Join(bin, "tar"):                     "#!/bin/sh\ncp \"$HOME/tailcat\" . && chmod +x tailcat\n",
				filepath.Join(home, "tailcat"):                fakeTailcat,
				filepath.Join(cache, path.Base(tailcatURL())): "archive",
				filepath.Join(home, "message"):                tc.message,
				idFile:                                        tc.id,
			} {
				if name == idFile && tc.id == "" || filepath.Dir(name) == cache && tc.offline || filepath.Base(name) == "offline" && !tc.offline {
					continue
				}
				if err := os.WriteFile(name, []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			run := exec.CommandContext(t.Context(), "/bin/bash", "-c", strings.Replace(string(script), "/run/agent-store-fuse/self-store-id", idFile, 1))
			run.Env = []string{"HOME=" + home, "TMPDIR=" + home, "PATH=" + bin + ":/usr/bin:/bin", "SORTIE_BOOT_SEED=" + bootTestSeed}
			out, _ := run.CombinedOutput()
			read := func(name string) string {
				b, _ := os.ReadFile(filepath.Join(home, name))
				return strings.TrimSpace(string(b))
			}
			if gate := read("served") != ""; gate != tc.gate {
				t.Fatalf("opened the gate = %v, want %v\n%s", gate, tc.gate, out)
			}
			block := read("block")
			if opened := block != ""; opened != tc.opens || opened != (read("answer") == "ok") {
				t.Fatalf("ran the SSH bootstrap = %v and answered %q, want %v\n%s", opened, read("answer"), tc.opens, out)
			}
			if left, _ := filepath.Glob(filepath.Join(home, "tmp.*")); len(left) != 0 {
				t.Errorf("left %v", left)
			}
			if !tc.gate {
				return
			}
			topic := bootTopicFor(bootTestSeed, tc.id)
			var gate tailcat.PrivateKey
			if err := json.Unmarshal([]byte(read("gate.json")), &gate); err != nil {
				t.Fatal(err)
			}
			want, err := bootGateAddr(topic)
			if err != nil {
				t.Fatal(err)
			}
			launcher, err := tailcat.ParseAddr(tailcat.Addr(want))
			if err != nil {
				t.Fatal(err)
			}
			if gate.Private.Public() != launcher.ServerPublic.NodePublic || gate.Public.PresharedKey != launcher.PresharedKey || gate.Public.RegionID != launcher.RegionID || launcher.RegionID == 0 {
				t.Errorf("the launcher dials %+v, the VM serves %+v", launcher, gate.Public)
			}
			if !tc.opens {
				return
			}
			rv := bootTestRendezvous()
			if err := rv.open(t.Context()); err != nil {
				t.Fatal(err)
			}
			defer rv.close()
			prompt, err := tailcatBlockValidated(rv, topic, bootTestKey)
			if err != nil {
				t.Fatal(err)
			}
			if block != prompt {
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

// A boot launch opens its listener and announces itself to the VM of the agent it is about to start.
func TestGrokProvisionBoot(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	fakeGrokEnvServer(t, `{}`)
	var mu sync.Mutex
	var steps []string
	step := func(s string) { mu.Lock(); defer mu.Unlock(); steps = append(steps, s) }
	agentID, gate, listener, persisted := "", "", "", ""
	announced := make(chan struct{})
	rpcHTTPClient = &http.Client{Transport: bootTransport(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/"+grokStartMethod) {
			body, err := r.GetBody()
			if err != nil {
				return nil, err
			}
			b, _ := io.ReadAll(body)
			agentID = string(protoBytesField(b, 22))
			<-announced
			step("start")
		}
		return http.DefaultTransport.RoundTrip(r)
	})}
	rv := bootTestRendezvous()
	rv.listen = listenLocal(func() { step("listen") })
	rv.announce = func(ctx context.Context, g, l string) {
		gate, listener = g, l
		step("announce")
		close(announced)
		<-ctx.Done()
	}
	s := &session.Session{ID: "20261208-120000", Backend: "grok", Repo: "o/r", Branch: "main", Dir: t.TempDir()}
	e := Env{
		PubKey: bootTestKey, Log: io.Discard, PrepareGrok: func() bool { return true },
		Now: func() time.Time { return bootTestDate }, Rendezvous: rv,
		Persist: func(s *session.Session) error {
			if persisted == "" {
				persisted = s.Topic
				step("save")
			}
			return nil
		},
	}
	// The stub answers the start call without an agent ID, so the launch stops after it.
	_ = (grok{}).Provision(t.Context(), s, e)
	env, err := grokEnvJSON(t.Context(), "github.com/o/r")
	if err != nil {
		t.Fatal(err)
	}
	name, err := bootTerminalName(func(seed string, date time.Time) (string, error) {
		return rv.bootCommand(seed, date, bootTestKey)
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(env, "DATE="+bootTestDate.Format(bootDate)) {
		t.Errorf("the terminal ignores the launch clock: %s", env)
	}
	topic := bootTopicFor(bootSeed(env, name), agentID)
	if agentID == "" || persisted != topic {
		t.Errorf("session topic %s, want %s from the started agent %q", persisted, topic, agentID)
	}
	if want, err := bootGateAddr(topic); err != nil || gate != want || listener != testListener {
		t.Errorf("announced %s to %s, want %s to %s, %v", listener, gate, testListener, want, err)
	}
	if got := strings.Join(steps, " "); steps[0] != "listen" || steps[len(steps)-1] != "start" || len(steps) != 4 {
		t.Errorf("steps = %q, want the listener first and the start last", got)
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
				e.Rendezvous = NtfyRendezvous{&ntfy.Client{Base: "https://ntfy.invalid/"}}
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
