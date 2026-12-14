package backend

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	neturl "net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/maci0/sortie/internal/ntfy"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
)

const (
	// tailcatVersion is the release a cloud VM downloads; it must equal go.mod's tailcat (makefile-pins).
	tailcatVersion = "0.8.0"
	tailcatSHA256  = "46a243659c28249f42702ecad4af136a388d5c8f7a77a7eaaa77f98495d5ba61"
	// ReleaseFile on a cloud VM tells its agent to end the turn; the run script creates it when gauntlet
	// exits, unless the session keeps the VM.
	ReleaseFile = "~/.sortie-release"
	// ConnectedFile on a cloud VM records that sortie reached it. Without it the agent ends its turn
	// orphanAfter past tailcat's start, so an abandoned launch (address lost, or rolled back) does not hold
	// a provider slot: closing the local CLI does not end a remote agy turn.
	ConnectedFile = "~/.sortie-connected"
	orphanAfter   = 20 * time.Minute
	// MaxMessage bounds --message: it travels in the provider CLI's argv and the agent's prompt.
	MaxMessage = 4000
)

// bootTerminalWait bounds how long the hold script and bootTerminalPrompt's command wait for the boot
// terminal: the posted address, and the hold script file. A var so tests can shrink it.
var bootTerminalWait = 3 * time.Minute

// AddressTimeout bounds boot, tailcat start and the address report (with its ntfy retries).
// A var so tests can shrink it (like vm.DialRetry).
var AddressTimeout = 30 * time.Minute

// BootWindow is how long an addressless launch may still be waiting for its
// address, for cli's soleLaunch (per-repo boot-terminal gating): longer than
// AddressTimeout, so a still-waiting launch blocks, while an older addressless
// session is a crashed launch. Derived here so the two bounds cannot drift.
func BootWindow() time.Duration { return AddressTimeout + 5*time.Minute }

// ValidatePubKey is validPubkey (the prompt-safety gate) with the key's path
// named on failure, for cli.prepare's check that rejects a bad public-key line
// before any machine starts. At launch the line is derived from the private
// key (vm.FileKeyPubAndErr); doctor also validates a sibling .pub it finds.
// The path, in the error and its regeneration hint, is collapsed (~/…) via
// textbound.DisplayPath: doctor output and launch refusals are shareable and
// must not leak the username-bearing home path.
func ValidatePubKey(pubkey, keyPath string) (string, error) {
	key, err := validPubkey(pubkey)
	if err != nil {
		disp := textbound.DisplayPath(keyPath)
		return "", fmt.Errorf("public key %s: %w (regenerate it with ssh-keygen -y -f %s > %s.pub)", disp, err, disp, disp)
	}
	return key, nil
}

// validPubkey parses pubkey as exactly one authorized_keys line (type + base64
// blob + optional comment) and returns only type+blob to embed: the comment
// (usually user@host) is personal data the cloud agent does not need.
// The cloud prompt embeds the result in a double-quoted argument inside a
// single-quoted sh -c script the agent runs as written, so anything that could
// break that quoting (", ', $, backtick, newline, ;) must be rejected here.
func validPubkey(pubkey string) (string, error) {
	// Drop one leading UTF-8 BOM (Windows editors); TrimSpace keeps U+FEFF,
	// so the key type would read as "\ufeffssh-ed25519".
	pubkey = strings.TrimPrefix(pubkey, "\ufeff")
	// Invalid UTF-8 anywhere (even in the discarded comment) is not a key
	// ssh-keygen wrote.
	if !utf8.ValidString(pubkey) {
		return "", errors.New("invalid SSH public key")
	}
	line := strings.TrimSpace(pubkey)
	if line == "" || strings.ContainsAny(line, "\r\n\"$`\\;|&<>(){}[]!#*?~'") {
		return "", errors.New("invalid SSH public key")
	}
	fields := strings.Fields(line)
	if len(fields) < 2 || len(fields) > 3 {
		return "", errors.New("invalid SSH public key")
	}
	blob, err := base64.StdEncoding.DecodeString(fields[1])
	if err != nil || len(blob) < 16 {
		return "", errors.New("invalid SSH public key blob")
	}
	switch fields[0] {
	case "ssh-ed25519", "ssh-rsa", "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521", "sk-ssh-ed25519@openssh.com", "sk-ecdsa-sha2-nistp256@openssh.com":
	default:
		return "", fmt.Errorf("unsupported SSH public key type %q", textbound.SingleLine(fields[0]))
	}
	return fields[0] + " " + fields[1], nil
}

// ValidateMessage checks a --message for the cloud prompt: valid UTF-8, at most MaxMessage bytes,
// and no control characters but newline and tab. It is prose for the agent, never spliced into the
// prompt's shell blocks.
func ValidateMessage(msg string) error {
	if !utf8.ValidString(msg) {
		return errors.New("message is not valid UTF-8")
	}
	if len(msg) > MaxMessage {
		return fmt.Errorf("message is %d bytes, over the %d-byte limit", len(msg), MaxMessage)
	}
	for _, r := range msg {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return fmt.Errorf("message contains control character %U", r)
		}
	}
	return nil
}

// promptMark is in the first sentence of every cloud prompt; GrokSortieAgents tells sortie's agents
// from the account's others by it.
const promptMark = "using sortie (https://github.com/maci0/sortie)"

// cloudPrompt asks the agent to start a key-only tailcat SSH server, post its address to the ntfy topic
// (retrying: providers share egress IPs that ntfy rate-limits), and hold its turn until released. It says
// plainly who wants the access and why: an unexplained "set up access, no commentary" prompt was refused
// on agy as exposing the VM. It is plain shell text: a base64-encoded command made Grok fail the run
// within seconds.
//
// Step 1 is rerun-safe: an agent that loses its first attempt (interrupted
// after the server started, a second turn re-issuing step 1) converges
// instead of restarting tailcat. Download/extract runs only when ./tailcat is
// absent; the server starts only when no address is logged, so a rerun over
// a live server reuses the logged address instead of truncating tc.log with
// a bind failure and posting an empty one. A `posted` marker records the
// address a successful curl delivered, so the post happens once per dir.
// A rerun whose server died first stops the dead supervisor's process group
// (so an orphaned tailcat cannot hold the key), then takes a fresh dir and
// removes the stale one, else each rerun leaks a tailcat tree. The removal
// is shape-guarded: the link lives in shared /tmp, so only a mktemp-shaped
// target is deleted.
//
// The server outlives a crash: it runs under a restart loop from a key saved
// with a fixed DERP region (tailcat genkey --fixed-region), so it answers on
// the address sortie recorded (an ephemeral key changed the address on every
// start). The key is synced right after genkey: else a VM crash can roll the
// key file back, the next serve mints a new address, and the recorded one
// points at nobody (the ack-not-durable window UploadCtx/run.sh close for the
// deploy key and exit-code marker). tc.pid names the loop, which setsid makes
// its process group leader.
//
// Step 2 carries only message (the user's --message, may be empty): the repository's toolchains
// are installed without the agent (remote.Toolchains, as the Grok environment's install command and
// from run.sh), so the agent's turns are the bootstrap and the hold.
func cloudPrompt(rv Rendezvous, topic, pubkey string, waitS int, message string, general bool) (string, error) {
	key, err := validPubkey(pubkey)
	if err != nil {
		return "", err
	}
	block, err := tailcatBlockValidated(rv, topic, key)
	if err != nil {
		return "", err
	}
	step1 := fmt.Sprintf("1. Run this SSH bootstrap as written. It verifies tailcat v%s, accepts only my public key, and %s:\n%s", tailcatVersion, rv.describe(), block)
	return holdPrompt(step1, waitS, message, general), nil
}

// bootTerminalPrompt is the launch prompt when the Grok environment's boot terminal runs the
// bootstrap (bootTailcat): the agent runs one command, the hold script the terminal writes
// (holdScript), so the prompt carries no shell logic beyond waiting for that file. FAILED (no
// terminal ran) ends the turn and provisionCloudBoot sends bootFallback.
func bootTerminalPrompt(topic, message string) string {
	if message != "" {
		message = "First:\n" + message + "\nThen run "
	} else {
		message = "Run "
	}
	return fmt.Sprintf(`I'm %[1]s for SSH to my own workspace. Startup handles SSH. %[2]s'(f=%[4]s; for i in $(seq %[3]d); do [ -f "$f" ] && exec bash "$f"; sleep 2; done; echo FAILED)' in foreground with maximum timeout. Repeat until it prints RELEASE or FAILED. If it prints FAILED, startup failed: reply FAILED and end your turn. If SSH or waiting is disallowed, report DECLINED and stop. No repo edits, commits, pushes or PRs.`,
		promptMark, message, int(bootTerminalWait/(2*time.Second)), holdPath(topic))
}

// holdPath locates the boot terminal's hold script for topic.
func holdPath(topic string) string { return "/tmp/sortie-hold-" + topic + ".sh" }

// holdScript waits for the boot terminal's posted address, then returns RELEASE once the run is
// finished (ReleaseFile) or no machine connected within orphanAfter of tailcat's start, checking
// every 30 s with no upper bound: the agent's tool may cut it off, and the agent reruns it.
// FAILED means the terminal posted no address within bootTerminalWait.
func holdScript(topic string) string {
	return fmt.Sprintf(`posted=/tmp/sortie-tailcat-%[1]s.current/posted
i=0
until [ -s "$posted" ]; do i=$((i + 1)); [ "$i" -gt %[2]d ] && { echo FAILED; exit 1; }; sleep 2; done
tc_mtime() { stat -c %%Y "$1" 2>/dev/null || date +%%s; }
while :; do
  if [ -e %[3]s ] || { [ ! -e %[4]s ] && [ $(($(date +%%s) - $(tc_mtime /tmp/tc.log))) -gt %[5]d ]; }; then echo RELEASE; exit 0; fi
  sleep 30
done
`, topic, int(bootTerminalWait/(2*time.Second)), ReleaseFile, ConnectedFile, int(orphanAfter/time.Second))
}

// bootFallback is the follow-up sent when the boot terminal did not run: the full launch prompt,
// whose step 1 runs the bootstrap block itself.
func bootFallback(prompt string) string {
	return "The startup terminal did not run. Follow these steps instead:\n" + prompt
}

// holdPrompt is the launch prompt around step 1: step 2 adds message, step 3 holds the VM until
// release.
func holdPrompt(step1 string, waitS int, message string, general bool) string {
	purpose := "to run my code-review tool, gauntlet, on this VM from my own machine over SSH"
	if general {
		purpose = "a general-purpose VM that I can use over SSH"
	}
	steps := step1 + "\n"
	if message != "" {
		steps += "2. Then do this, which I added for this run:\n" + message + "\n"
	}
	// One Duration, two renderings: the check compares whole seconds, so the minutes the
	// prompt describes it in round up rather than truncate, or the prompt names a shorter
	// wait than the shell waits.
	orphanSecs := int(orphanAfter / time.Second)
	orphanMins := (orphanSecs + 59) / 60
	return fmt.Sprintf(`I own this cloud workspace and want %[1]s %[8]s.
%[2]sFinally, only if step 1 succeeded, run 'sleep %[3]d; tc_mtime() { stat -c %%Y "$1" 2>/dev/null || stat -f %%m "$1" 2>/dev/null || date +%%s; }; if test -e %[4]s || { test ! -e %[5]s && test $(($(date +%%s) - $(tc_mtime /tmp/tc.log))) -gt %[6]d; }; then echo RELEASE; else echo ok; fi' in the foreground with the longest timeout your tool allows, and run it again whenever it returns without printing RELEASE. It prints RELEASE when my run is finished or my machine has not connected within %[7]d minutes; then end your turn. If SSH or waiting is disallowed, report DECLINED and stop. If step 1 failed, end your turn with its error. Do not edit repository files, commit, push, or open a PR.`,
		purpose, steps, waitS, ReleaseFile, ConnectedFile, orphanSecs, orphanMins, promptMark)
}

// tailcatBlock is the shell that starts tailcat on a cloud VM and posts its address to topic. Rerunning
// it converges on the running server, and flock serializes concurrent runs, so the boot terminal
// grok's environment starts and the agent's step 1 can both run it.
func tailcatBlock(rv Rendezvous, topic, pubkey string) (string, error) {
	key, err := validPubkey(pubkey)
	if err != nil {
		return "", err
	}
	return tailcatBlockValidated(rv, topic, key)
}

// tailcatBlockValidated is tailcatBlock for callers that already hold the
// validPubkey-normalized key (cloudPrompt), so the pubkey parse runs once.
func tailcatBlockValidated(rv Rendezvous, topic, key string) (string, error) {
	// topic is spliced unquoted into the shell block and the post command: a shell metacharacter,
	// whitespace or newline is command injection on the VM. Production uses NewTopicFrom's shape.
	if !validPromptTopic(topic) {
		return "", errors.New("invalid rendezvous topic for cloud prompt")
	}
	post, err := rv.postCmd(topic, `$(tc_addr "$tc_dir")`)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`exec 9>"/tmp/sortie-tailcat-%[5]s.lock"; { flock -w 120 9 || true; } 2>/dev/null; tc_addr() { grep -o 'tc[A-Za-z0-9_-]\{40,\}' "$1/tc.log" 2>/dev/null | head -n 1; }; tc_link="/tmp/sortie-tailcat-%[5]s.current"; tc_pid=$(cat "$tc_link/tc.pid" 2>/dev/null || true); if [ -L "$tc_link" ] && [ -n "$tc_pid" ] && kill -0 "$tc_pid" 2>/dev/null && ! ps -o stat= -p "$tc_pid" 2>/dev/null | grep -q Z && [ -n "$(tc_addr "$tc_link")" ]; then tc_dir=$(readlink "$tc_link"); else [ -z "$tc_pid" ] || kill -0 "$tc_pid" 2>/dev/null || kill -TERM -"$tc_pid" 2>/dev/null; old_dir=$(readlink "$tc_link" 2>/dev/null || true); tc_dir=$(mktemp -d /tmp/sortie-tailcat-XXXXXX) && ln -sfn "$tc_dir" "$tc_link" && case "$old_dir" in /tmp/sortie-tailcat-??????) rm -rf "$old_dir";; esac; fi && cd "$tc_dir" && { [ -x ./tailcat ] || { %[6]s && echo "%[2]s  tc.tgz" | { if command -v sha256sum >/dev/null; then sha256sum -c -; else shasum -a 256 -c -; fi; } && tar -xzf tc.tgz tailcat; }; } && { [ -s tc.private.json ] || { ./tailcat genkey --key="$tc_dir/tc.private.json" --fixed-region > /dev/null 2>&1 && sync; }; } && ln -sfn "$tc_dir/tc.log" "/tmp/tc.log" && { [ -n "$(tc_addr "$tc_dir")" ] || (setsid nohup sh -c 'while :; do ./tailcat serve --key="$PWD/tc.private.json" --ssh-authorized-keys="%[3]s" ssh; sleep 3; done' >> "$tc_dir/tc.log" 2>&1 < /dev/null 9>&- & echo $! > "$tc_dir/tc.pid"); } && i=0 && while [ $i -lt 30 ]; do [ -n "$(tc_addr "$tc_dir")" ] && break; sleep 1; i=$((i + 1)); done && [ -n "$(tc_addr "$tc_dir")" ] && { [ "$(cat "$tc_dir/posted" 2>/dev/null)" = "$(tc_addr "$tc_dir")" ] || { for i in 1 2 3 4 5 6 7 8; do %[4]s && { printf '%%s' "$(tc_addr "$tc_dir")" > "$tc_dir/posted"; break; }; sleep $((i * 3 + 15)); done; }; } && [ "$(cat "$tc_dir/posted" 2>/dev/null)" = "$(tc_addr "$tc_dir")" ]; tc_rc=$?; exec 9>&-; [ "$tc_rc" -eq 0 ]`, tailcatVersion, tailcatSHA256, key, post, topic, fetchCmd(tailcatURL(), "tc.tgz")), nil
}

// errPromptBase is validPromptBase's only rejection: every refused shape
// (userinfo, query, fragment, shell syntax, non-loopback http) reads the same.
var errPromptBase = errors.New("invalid ntfy base URL for cloud prompt")

// validPromptBase reports whether base may be spliced into the cloud
// prompt's shell block: an absolute URL with no userinfo, query, fragment
// or shell-breaking characters, https (http only to loopback, for tests).
func validPromptBase(base string) error {
	if base == "" || !utf8.ValidString(base) || strings.ContainsAny(base, " \t\r\n\"'`$\\;|&<>(){}[]!#*?~^") {
		return errPromptBase
	}
	for _, r := range base {
		if r < 0x20 || r == 0x7f {
			return errPromptBase
		}
	}
	u, err := neturl.Parse(base)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return errPromptBase
	}
	switch u.Scheme {
	case "https":
	case "http":
		// net/url lowercases the scheme but not the host; fold it ASCII-only.
		h := asciiLowerHost(u.Hostname())
		if h != "127.0.0.1" && h != "::1" && h != "localhost" {
			return errPromptBase
		}
	default:
		return errPromptBase
	}
	if u.Path != "" && u.Path != "/" && strings.Contains(u.Path, "..") {
		return errPromptBase
	}
	return nil
}

// asciiLowerHost lowercases ASCII letters only: the loopback-host check
// compares protocol tokens, and a Unicode fold (strings.ToLower maps U+212A
// KELVIN SIGN to k) must not alias a non-ASCII spelling onto "localhost".
func asciiLowerHost(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

// validPromptTopic reports whether topic may be spliced into the cloud
// prompt's shell block as one URL path segment: the shape NewTopicFrom
// produces (sortie- plus hex), plus the short sortie-abc the prompt tests use.
func validPromptTopic(topic string) bool {
	if len(topic) <= len(ntfy.TopicPrefix) || len(topic) > 64 || !strings.HasPrefix(topic, ntfy.TopicPrefix) {
		return false
	}
	for _, r := range topic[len(ntfy.TopicPrefix):] {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
			return false
		}
	}
	return true
}

// provisionCloud is the Provision shared by cloud-agent backends: launch the agent with the prompt, then
// wait for the VM to report its tailcat address, failing early if the agent dies.
func provisionCloud(ctx context.Context, b Backend, s *session.Session, env Env, waitS int,
	launch func(ctx context.Context, s *session.Session, prompt string) error) error {
	return provisionCloudBoot(ctx, b, s, env, waitS, func(ctx context.Context, s *session.Session, prompt string) (string, error) {
		return "", launch(ctx, s, prompt)
	})
}

func bootStatus(ctx context.Context, b Backend, s *session.Session) (Status, string, error) {
	if _, ok := b.(grok); !ok {
		st, err := StatusErrOf(ctx, b, s)
		return st, "", err
	}
	st, _, status, err := grokStatus(ctx, s)
	if st == Failed || st == Stopped {
		return st, fmt.Sprintf(", Grok status %q", textbound.TruncateBytes([]byte(status), 96)), err
	}
	return st, "", err
}

// provisionCloudBoot is provisionCloud for a launch that may swap the prompt for bootTerminalPrompt:
// launch returns the follow-up that has the agent run the bootstrap itself, or "" when it sent the
// prompt as given. That follow-up goes out once, when the agent ends its turn before an address.
func provisionCloudBoot(ctx context.Context, b Backend, s *session.Session, env Env, waitS int,
	launch func(ctx context.Context, s *session.Session, prompt string) (fallback string, err error)) error {
	fallback := ""
	// Agent and address recorded: fully provisioned. A retry after an
	// ambiguous failure converges here instead of launching a second agent
	// (grok cloud send has no dedup key, counts against the plan limit, and
	// s.Agent would name only the newcomer, orphaning the first VM). The
	// launchAt guard covers a direct grok launch call.
	if s.Agent != "" && s.Addr != "" {
		return nil
	}
	// Agent recorded, no address yet: the agent posts only to the topic in
	// its launch prompt, so reuse the persisted topic and resume the wait; a
	// fresh one would wait forever. The topic is persisted before launch, so
	// a crash before the agent persist below still names the agent's topic.
	topic := s.Topic
	if topic == "" {
		topicSrc := env.TopicReader
		if topicSrc == nil {
			topicSrc = rand.Reader
		}
		var err error
		topic, err = ntfy.NewTopicFrom(topicSrc)
		if err != nil {
			return err
		}
		s.Topic = topic
		if env.Persist != nil {
			if err := env.Persist(s); err != nil {
				return fmt.Errorf("record topic: %w", err)
			}
		}
	}
	if s.Agent == "" {
		prompt, err := cloudPrompt(env.Rendezvous, topic, env.PubKey, waitS, env.Message, !s.Gauntlet())
		if err != nil {
			return err
		}
		if fallback, err = launch(ctx, s, prompt); err != nil {
			return err
		}
	}
	// Record the agent ID before waiting for its address. If killed during the wait,
	// rm/rollback can still find the running VM that counts against the plan limit.
	if env.Persist != nil {
		if err := env.Persist(s); err != nil {
			return fmt.Errorf("record agent %s: %w", s.Agent, err)
		}
	}
	if env.Log != nil {
		fmt.Fprintf(env.Log, "agent %s started; waiting for its VM\n", s.Agent)
	}
	resumed := false // one re-open per wait: polling must not spam followups
	// lastStatusErr keeps the latest unreadable-status (Unknown) cause.
	// Polling tolerates Unknown (a just-started agent may read it
	// transiently), but the timeout error names the cause, so a dead login
	// is told apart from a slow VM.
	var lastStatusErr error
	started := time.Now()
	var message string
	var messageErr error
	reader, _ := b.(interface {
		LastMessage(context.Context, *session.Session) (string, error)
	})
	readMessage := func() {
		if reader != nil && ctx.Err() == nil {
			message, messageErr = reader.LastMessage(ctx, s)
		}
	}
	alive := func() error {
		st, detail, serr := bootStatus(ctx, b, s)
		if serr != nil {
			lastStatusErr = serr
		}
		switch st {
		case Refused:
			return fmt.Errorf("agent %s was refused: the provider's limit of running agents is reached; stop one first", s.Agent)
		case Failed, Stopped:
			return fmt.Errorf("agent %s is %s before its VM came up (waited %s%s)", s.Agent, st, time.Since(started).Round(time.Second), detail)
		case Finished:
			readMessage()
			if messageErr != nil {
				return fmt.Errorf("agent %s finished before SSH setup could be confirmed", s.Agent)
			}
			if strings.HasPrefix(message, "DECLINED") {
				return fmt.Errorf("agent %s declined SSH setup or the session wait; use --backend=ssh --host=USER@HOST on an authorized server", s.Agent)
			}
			marker, _, _ := strings.Cut(message, " ")
			if message != "" && (marker != "FAILED" || fallback == "") {
				return fmt.Errorf("agent %s ended SSH setup before posting an address", s.Agent)
			}
			message = ""
			// A boot-terminal launch whose terminal posted nothing: the agent ended its turn on
			// FAILED. Send it the bootstrap block once; a later Finished falls through to Resume.
			if f, ok := b.(interface {
				Followup(context.Context, *session.Session, string) error
			}); ok && fallback != "" {
				msg := fallback
				fallback = ""
				if err := f.Followup(ctx, s, msg); err != nil {
					return fmt.Errorf("agent %s found no boot terminal, and sending it the bootstrap failed: %w", s.Agent, err)
				}
				return nil
			}
			// The agent ended its turn before posting its address (step 1
			// done, no hold); Grok recycles a finished agent's
			// VM. Re-open the turn once via Resume; no Resume, a failed
			// re-open, or a state that moved on fails.
			r, ok := b.(interface {
				Resume(context.Context, *session.Session) (bool, error)
			})
			if !ok || resumed {
				return fmt.Errorf("agent %s is %s before its VM came up", s.Agent, st)
			}
			did, err := r.Resume(ctx, s)
			if err != nil {
				return fmt.Errorf("agent %s ended its turn before its VM came up: %w", s.Agent, err)
			}
			resumed = true
			if !did {
				return fmt.Errorf("agent %s is %s before its VM came up", s.Agent, st)
			}
		}
		return nil
	}
	addr, err := env.Rendezvous.WaitAddress(ctx, topic, AddressTimeout, alive)
	if err != nil {
		if message == "" && messageErr == nil {
			readMessage()
		}
		if messageErr != nil {
			err = fmt.Errorf("%w (agent conversation unavailable: %w)", err, messageErr)
		} else if message != "" {
			err = fmt.Errorf("%w (agent's last message: %q)", err, message)
		} else if reader != nil && ctx.Err() == nil {
			err = fmt.Errorf("%w (no agent message)", err)
		}
		if lastStatusErr != nil {
			return fmt.Errorf("%w (last status check of agent %s: %w)", err, s.Agent, lastStatusErr)
		}
		return err
	}
	s.Transport, s.Addr, s.User = session.TransportTailcat, addr, ""
	// Drop the spent topic: it is a secret (it reveals the address), and the
	// rerun guard above keys on Agent+Addr, not on it.
	s.Topic = ""
	return nil
}
