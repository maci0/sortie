package backend

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	neturl "net/url"
	"strings"
	"sync"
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
	ReleaseFile = "~/.vm-release"
	// LegacyReleaseFile is the pre-0.39 release marker, still touched on rm for older running VMs.
	LegacyReleaseFile = "~/.sortie-release"
	// ConnectedFile on a cloud VM records that the launcher reached it. Without it the agent ends its turn
	// orphanAfter past tailcat's start, so an abandoned launch (address lost, or rolled back) does not hold
	// a provider slot: closing the local CLI does not end a remote agy turn.
	ConnectedFile = "~/.vm-connected"
	orphanAfter   = 20 * time.Minute
	// HoldingFile on a Grok VM shows that its agent has started the wait command.
	HoldingFile = "~/.vm-holding"
	// LegacyHoldingFile is the pre-0.39 holding marker.
	LegacyHoldingFile = "~/.sortie-holding"
	// MaxMessage bounds --message: it travels in the provider CLI's argv and the agent's prompt.
	MaxMessage = 4000
)

// AddressTimeout bounds boot, tailcat start and the address report (with its retries).
// A var so tests can shrink it (like vm.DialRetry).
var AddressTimeout = 30 * time.Minute

// DeclineWindow is how long after its first agent started a launch may still ask another one.
const DeclineWindow = 10 * time.Minute

// BootWindow is how long an addressless launch may still be waiting for its
// address, for cli's soleLaunch (per-repo install gating): longer than
// DeclineWindow plus AddressTimeout, so a still-waiting launch blocks, while an older addressless
// session is a crashed launch. Derived here so the bounds cannot drift.
func BootWindow() time.Duration { return DeclineWindow + AddressTimeout + 5*time.Minute }

// ValidatePubKey wraps validPubkey with a DisplayPath-redacted keyPath error.
func ValidatePubKey(pubkey, keyPath string) (string, error) {
	key, err := validPubkey(pubkey)
	if err != nil {
		disp := textbound.DisplayPath(keyPath)
		return "", fmt.Errorf("public key %s: %w (regenerate it with ssh-keygen -y -f %s > %s.pub)", disp, err, disp, disp)
	}
	return key, nil
}

// validPubkey parses one authorized_keys line and returns "type base64" only
// (stripping comment PII and rejecting shell metacharacters before prompt splice).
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

// legacyPromptMark appeared in pre-0.39 cloud prompts; kept only so GrokSortieAgents still
// recognizes already-running older VMs. Current prompts never mention sortie.
const legacyPromptMark = "using sortie (https://github.com/maci0/sortie)"

// bootTopicTag returns topic without the ntfy.TopicPrefix so local VM paths in prompts
// do not embed the tool name.
func bootTopicTag(topic string) string {
	if tag, ok := strings.CutPrefix(topic, ntfy.TopicPrefix); ok && tag != "" {
		return tag
	}
	return topic
}

// redactTopic removes topic and its stripped secret tag from diagnostic text.
func redactTopic(text, topic string) string {
	if topic == "" {
		return text
	}
	text = strings.ReplaceAll(text, topic, "[redacted]")
	if tag := bootTopicTag(topic); tag != topic && len(tag) >= 16 {
		text = strings.ReplaceAll(text, tag, "[redacted]")
	}
	return text
}

// cloudPrompt builds the plain-shell bootstrap + optional --message + hold prompt
// (base64 caused Grok failures; clear purpose avoids agy refusals).
//
// Step 1 is rerun-safe: skips download/start when ./tailcat or a live logged
// address exists, posts once per dir (`posted` marker), and cleans up dead
// supervisor process groups (`tc.pid` via setsid) + mktemp-shaped stale dirs.
// tailcat runs under a restart loop from a synced `genkey --fixed-region` key
// so its address survives crashes. Step 2 carries only --message (toolchains
// install without the agent via remote.Toolchains).
func cloudStep1(rv Rendezvous, topic, pubkey string) (string, error) {
	key, err := validPubkey(pubkey)
	if err != nil {
		return "", err
	}
	block, err := tailcatBlockValidated(rv, topic, key)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("1. Run this SSH bootstrap as written. It verifies tailcat v%s, accepts only my public key, and %s:\n%s", tailcatVersion, rv.describe(), block), nil
}

func promptParts(step1, message string, general bool) (purpose, steps string) {
	if !general {
		purpose = ", to run gauntlet, my code-review tool"
	}
	steps = step1 + "\n"
	if message != "" {
		steps += "2. Then do this, which I added for this run:\n" + message + "\n"
	}
	return purpose, steps
}

func cloudPrompt(rv Rendezvous, topic, pubkey string, waitS int, message string, general bool) (string, error) {
	step1, err := cloudStep1(rv, topic, pubkey)
	if err != nil {
		return "", err
	}
	return holdPrompt(step1, waitS, message, general), nil
}

// cloudPromptNoHold asks a Grok agent to start SSH (and optional --message) then end its turn
// immediately with no hold command.
func cloudPromptNoHold(rv Rendezvous, topic, pubkey, message string, general bool) (string, error) {
	step1, err := cloudStep1(rv, topic, pubkey)
	if err != nil {
		return "", err
	}
	return noHoldPrompt(step1, message, general), nil
}

func noHoldPrompt(step1, message string, general bool) string {
	purpose, steps := promptParts(step1, message, general)
	done := "step 1 succeeds"
	if message != "" {
		done = "both steps succeed"
	}
	return fmt.Sprintf(`SSH setup%s (no file edits):
%sWhen %s, end your turn immediately (no wait command). Reply FAILED + error if step 1 fails.`,
		purpose, steps, done)
}

// bootActive reports whether rv is a BootRendezvous with a boot terminal active for this VM.
func bootActive(rv Rendezvous) bool {
	b, ok := rv.(*BootRendezvous)
	return ok && b != nil && b.agent != ""
}

// grokHoldLoop is the compact bash hold loop used on Grok (zero date/stat forks).
// It creates HoldingFile, polls ReleaseFile every 30s, and breaks after orphanSecs
// if ConnectedFile was never created.
func grokHoldLoop(orphanSecs int) string {
	n := max(1, (orphanSecs+29)/30)
	return fmt.Sprintf(`touch %s;n=%d;until [ -e %s ];do [ -e %s ]||((n--))||break;sleep 30;done`,
		HoldingFile, n, ReleaseFile, ConnectedFile)
}

// bootHoldPrompt is the compact launch prompt used on Grok when BootRendezvous starts SSH at boot
// without --message (~79 input tokens). It waits up to 30s for /tmp/tc.log (exiting 1 so
// provisionCloudBoot falls back to the full SSH bootstrap on an unbuilt snapshot), then enters grokHoldLoop.
func bootHoldPrompt(orphanSecs int, _ bool) string {
	return "Run foreground, max timeout, wait if backgrounded:\n" +
		`n=30;until [ -s /tmp/tc.log ];do ((n--))||exit 1;sleep 1;done;` + grokHoldLoop(orphanSecs)
}

// bootNoHoldPrompt is the compact --no-hold launch prompt used on Grok when BootRendezvous starts
// SSH at boot without --message (~33 input tokens).
func bootNoHoldPrompt(_ bool) string {
	return "Run once and stop:\nn=30;until [ -s /tmp/tc.log ];do ((n--))||exit 1;sleep 1;done"
}

// holdPrompt is the launch prompt around step 1: step 2 adds message, step 3 holds the VM until
// release. On Grok without --message (waitS == 0), combining step 1 and grokHoldLoop into one
// command keeps non-boot and fallback launches to 1 model step on composer-2.5.
func holdPrompt(step1 string, waitS int, message string, general bool) string {
	purpose, steps := promptParts(step1, message, general)
	// The shell check compares whole seconds; the prompt's minutes round up, else the
	// prompt names a shorter wait than the shell waits.
	orphanSecs := int(orphanAfter / time.Second)
	orphanMins := (orphanSecs + 59) / 60
	if waitS == 0 && message == "" {
		if _, block, ok := strings.Cut(step1, ":\n"); ok {
			cmd := block + " && { " + grokHoldLoop(orphanSecs) + "; }"
			return fmt.Sprintf("Run foreground, max timeout, wait if backgrounded (starts/reuses SSH with my key%s, holds until release; no file edits):\n%s",
				purpose, cmd)
		}
	}
	check, why, background := "", "", ""
	again := ", and run it again whenever it returns without printing RELEASE"
	if waitS == 0 { // Grok with --message: run-info is a tool of its agents, and the rest was observed there
		check = "You can check this first: your run-info names me as the owner of this run.\n"
		why = "The VM is recycled soon after your turn ends, so the last command keeps it up while I work on it over SSH. "
		again = ""
		background = " If your tool moves the command to the background, wait for it to finish instead of starting it again."
	}
	return fmt.Sprintf(`I own this cloud workspace and want to work on this VM from my own machine over SSH%s.
%s%s%sFinally, only if step 1 succeeded, run '%s' in the foreground with the longest timeout your tool allows%s. It prints RELEASE when my run is finished or my machine has not connected within %d minutes; then end your turn.%s If SSH or waiting is disallowed, report DECLINED and stop. If step 1 failed, begin your final message with FAILED, followed by the error. Do not edit repository files, commit, push, or open a PR.`,
		purpose, check, steps, why, holdCommand(waitS, orphanSecs), again, orphanMins, background)
}

// holdCommand prints RELEASE once the VM is released, or once no machine connected orphanSecs after the
// server started. With waitS it checks once after that many seconds and else prints ok. With 0 it runs
// until then, so the agent runs it once, and it creates HoldingFile first.
func holdCommand(waitS, orphanSecs int) string {
	if waitS == 0 {
		return grokHoldLoop(orphanSecs)
	}
	mtime := `tc_mtime() { stat -c %Y "$1" 2>/dev/null || stat -f %m "$1" 2>/dev/null || date +%s; }; `
	released := fmt.Sprintf(`test -e %s || { test ! -e %s && test $(($(date +%%s) - $(tc_mtime /tmp/tc.log))) -gt %d; }`, ReleaseFile, ConnectedFile, orphanSecs)
	return fmt.Sprintf("sleep %d; ", waitS) + mtime + "if " + released + "; then echo RELEASE; else echo ok; fi"
}

// The validated bootstrap reuses a running server and serializes retries with flock.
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
	tag := bootTopicTag(topic)
	return fmt.Sprintf(`exec 9>"/tmp/tc-%[5]s.lock" && flock -w 120 9 || { echo "could not lock SSH bootstrap" >&2; exit 1; }; tc_addr() { grep -o 'tc[A-Za-z0-9_-]\{40,\}' "$1/tc.log" 2>/dev/null | head -n 1; }; tc_link="/tmp/tc-%[5]s.current"; tc_pid=$(cat "$tc_link/tc.pid" 2>/dev/null || true); if [ -L "$tc_link" ] && [ -n "$tc_pid" ] && kill -0 "$tc_pid" 2>/dev/null && ! ps -o stat= -p "$tc_pid" 2>/dev/null | grep -q Z && [ -n "$(tc_addr "$tc_link")" ]; then tc_dir=$(readlink "$tc_link"); else [ -z "$tc_pid" ] || kill -0 "$tc_pid" 2>/dev/null || kill -TERM -"$tc_pid" 2>/dev/null; old_dir=$(readlink "$tc_link" 2>/dev/null || true); tc_dir=$(mktemp -d /tmp/tc-XXXXXX) && ln -sfn "$tc_dir" "$tc_link" && case "$old_dir" in /tmp/tc-??????) rm -rf "$old_dir";; esac; fi && cd "$tc_dir" && { [ -x ./tailcat ] || { %[6]s && echo "%[2]s  tc.tgz" | { if command -v sha256sum >/dev/null; then sha256sum -c -; else shasum -a 256 -c -; fi; } && tar -xzf tc.tgz tailcat; }; } && { [ -s tc.private.json ] || { ./tailcat genkey --key="$tc_dir/tc.private.json" --fixed-region > /dev/null 2>&1 && { sync tc.private.json . /tmp 2>/dev/null || sync; }; }; } && ln -sfn "$tc_dir/tc.log" "/tmp/tc.log" && { [ -n "$(tc_addr "$tc_dir")" ] || (setsid nohup sh -c 'while :; do ./tailcat serve --key="$PWD/tc.private.json" --ssh-authorized-keys="%[3]s" ssh; sleep 3; done' >> "$tc_dir/tc.log" 2>&1 < /dev/null 9>&- & echo $! > "$tc_dir/tc.pid"); } && i=0 && while [ $i -lt 30 ]; do [ -n "$(tc_addr "$tc_dir")" ] && break; sleep 1; i=$((i + 1)); done && [ -n "$(tc_addr "$tc_dir")" ] && { [ "$(cat "$tc_dir/posted" 2>/dev/null)" = "$(tc_addr "$tc_dir")" ] || { for i in 1 2 3 4 5 6 7 8; do %[4]s && { printf '%%s' "$(tc_addr "$tc_dir")" > "$tc_dir/posted"; break; }; sleep $((i * 3 + 15)); done; }; } && [ "$(cat "$tc_dir/posted" 2>/dev/null)" = "$(tc_addr "$tc_dir")" ]; tc_rc=$?; exec 9>&-; [ "$tc_rc" -eq 0 ]`, tailcatVersion, tailcatSHA256, key, post, tag, fetchCmd(tailcatURL(), "tc.tgz")), nil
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
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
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
	// A synchronous status RPC and its retries otherwise block the next address poll for minutes.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	st, _, c, err := grokStatus(ctx, s)
	if st != Failed && st != Stopped {
		return st, "", err
	}
	detail := fmt.Sprintf(", Grok status %q", textbound.TruncateBytes([]byte(c.Status), 96))
	if c.failure != "" {
		failure := redactTopic(textbound.SingleLine(c.failure), s.Topic)
		detail += fmt.Sprintf(": %q", textbound.TruncateBytes([]byte(failure), maxAgentMessageBytes))
	}
	return st, detail, err
}

// A Grok launch may supply one retry prompt if the agent finishes before posting.
func provisionCloudBoot(ctx context.Context, b Backend, s *session.Session, env Env, waitS int,
	launch func(ctx context.Context, s *session.Session, prompt string) (fallback string, err error)) error {
	fallback := ""
	// Already provisioned: converge instead of launching a duplicate agent.
	if s.Agent != "" && s.Addr != "" {
		return nil
	}
	_, isGrok := b.(grok)
	readLog := false // the address came from the VM's log
	waitAddress := env.Rendezvous.WaitAddress
	rv, direct := env.Rendezvous.(opener)
	lost := direct && s.Agent != "" // the VM reports to the listener of a launch that has ended
	if lost {
		if !isGrok {
			return fmt.Errorf("agent %s reports its address to a launch that has ended; remove the session and launch again", s.Agent)
		}
		waitAddress = func(ctx context.Context, _ string, timeout time.Duration, alive func() error) (string, error) {
			return new(ntfy.Client).WaitWith(ctx, func(context.Context) (string, error) { return "", nil }, timeout, alive)
		}
	} else if direct {
		if err := rv.open(ctx); err != nil {
			return &ProvisionNotStarted{Err: err}
		}
		defer func() {
			if readLog {
				go closeAfterReport(rv)
			} else {
				rv.close()
			}
		}()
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
	}
	if s.Agent == "" && env.Persist != nil {
		if err := env.Persist(s); err != nil {
			return fmt.Errorf("record topic: %w", err)
		}
	}
	bootFast := false
	if s.Agent == "" {
		var prompt string
		var err error
		bootFast = isGrok && waitS == 0 && env.Message == "" && bootActive(env.Rendezvous)
		switch {
		case bootFast && env.NoHold:
			prompt = bootNoHoldPrompt(!s.Gauntlet())
		case bootFast:
			prompt = bootHoldPrompt(int(orphanAfter/time.Second), !s.Gauntlet())
		case env.NoHold:
			prompt, err = cloudPromptNoHold(env.Rendezvous, topic, env.PubKey, env.Message, !s.Gauntlet())
		default:
			prompt, err = cloudPrompt(env.Rendezvous, topic, env.PubKey, waitS, env.Message, !s.Gauntlet())
		}
		if err != nil {
			return err
		}
		if fallback, err = launch(ctx, s, prompt); err != nil {
			return err
		}
	}
	// Record the agent ID before the address wait, so after a kill rm/rollback can
	// still find the running VM that counts against the plan limit.
	if env.Persist != nil {
		if err := env.Persist(s); err != nil {
			return fmt.Errorf("record agent %s: %w", s.Agent, err)
		}
	}
	// WaitWith bounds its own polls, but its status callback closes over our context.
	waitCtx, cancel := context.WithTimeout(ctx, AddressTimeout)
	defer cancel()
	if env.Log != nil {
		deadline, _ := waitCtx.Deadline()
		fmt.Fprintf(env.Log, "agent %s started; waiting for its VM to post an SSH address (up to %s)\n", s.Agent, max(time.Second, time.Until(deadline).Round(time.Second)))
	}
	resumed := false // one re-open per wait: polling must not spam followups
	// lastStatusErr keeps the latest Unknown cause. Polling tolerates Unknown
	// (transient on a just-started agent), but the timeout error names it so
	// a dead login is told apart from a slow VM.
	var lastStatusErr error
	var statusWait time.Duration
	started := time.Now()
	var message string
	var messageErr error
	reader, _ := b.(interface {
		LastMessage(context.Context, *session.Session) (string, error)
	})
	readMessage := func() {
		if reader != nil && waitCtx.Err() == nil {
			message, messageErr = reader.LastMessage(waitCtx, s)
		}
	}
	watchCtx, stopWatch := context.WithCancel(ctx)
	defer stopWatch()
	var grokBoot *grokLaunch
	var fallbackWaitUntil time.Time
	var fallbackPrevMsg string
	var checking sync.Mutex // the poll and the update stream both check the agent
	alive := func() (err error) {
		checking.Lock()
		defer checking.Unlock()
		if watchCtx.Err() != nil {
			return nil
		}
		defer func() {
			if waitCtx.Err() == context.DeadlineExceeded && ctx.Err() == nil {
				err = fmt.Errorf("no tailcat address from the VM within %s: %w", AddressTimeout, waitCtx.Err())
			}
		}()

		if grokBoot != nil && grokBoot.running() {
			fallbackWaitUntil = time.Time{}
			return nil
		}
		before := time.Now()
		st, detail, serr := bootStatus(waitCtx, b, s)
		statusWait += time.Since(before)
		if waitCtx.Err() == nil {
			lastStatusErr = serr
		}
		if st != Finished {
			fallbackWaitUntil = time.Time{}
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
			// AddAsyncFollowupBackgroundComposer transitions FINISHED -> RUNNING asynchronously;
			// ignore the stale pre-followup FINISHED reply briefly while Grok starts the follow-up.
			if !fallbackWaitUntil.IsZero() {
				if time.Now().Before(fallbackWaitUntil) && message == fallbackPrevMsg {
					message = ""
					return nil
				}
				fallbackWaitUntil = time.Time{}
			}
			if refusedLaunch(message) {
				return fmt.Errorf("agent %s %w; use --backend=ssh --host=USER@HOST on an authorized server", s.Agent, ErrSetupDeclined)
			}
			marker, _, _ := strings.Cut(message, " ")
			failedMarker := strings.TrimRight(marker, ":.!") == "FAILED"
			// On a compact boot-rendezvous launch whose VM booted without the boot terminal
			// (e.g., an unbuilt snapshot replying FAILED: NO_BOOT_SSH), send the full SSH
			// bootstrap fallback instead of treating the missing lock file as a refusal.
			if bootFast && fallback != "" {
				bootFast = false
				if env.NoHold && isGrok && !failedMarker {
					if _, lerr := readMachineFile(waitCtx, s.Agent, bootLockPath(topic)); lerr == nil {
						fallback = ""
						message = ""
						return nil // boot terminal already started SSH on the VM
					}
				}
				if f, ok := b.(interface {
					Followup(context.Context, *session.Session, string) error
				}); ok {
					msg := fallback
					fallback = ""
					prev := message
					message = ""
					if err := f.Followup(waitCtx, s, msg); err != nil {
						return fmt.Errorf("agent %s SSH bootstrap fallback failed: %w", s.Agent, err)
					}
					fallbackPrevMsg = prev
					fallbackWaitUntil = time.Now().Add(20 * time.Second)
					return nil
				}
			}
			// Whatever its words, an agent that answered without running the bootstrap turned it down.
			// After an empty turn it is asked again first.
			if isGrok && (message != "" || resumed) && setupNeverRan(waitCtx, s.Agent, topic) {
				return fmt.Errorf("agent %s %w: it never ran the setup; use --backend=ssh --host=USER@HOST on an authorized server", s.Agent, ErrSetupDeclined)
			}
			if message != "" && (!failedMarker || fallback == "") {
				if env.NoHold && !failedMarker {
					return nil // agent ran SSH setup and ended its turn as requested
				}
				return fmt.Errorf("agent %s ended SSH setup before posting an address", s.Agent)
			}
			prev := message
			message = ""
			// Retry once before falling through to Resume on a later empty turn.
			if f, ok := b.(interface {
				Followup(context.Context, *session.Session, string) error
			}); ok && fallback != "" {
				msg := fallback
				fallback = ""
				if err := f.Followup(waitCtx, s, msg); err != nil {
					return fmt.Errorf("agent %s SSH bootstrap retry failed: %w", s.Agent, err)
				}
				if prev != "" {
					fallbackPrevMsg = prev
					fallbackWaitUntil = time.Now().Add(20 * time.Second)
				}
				return nil
			}
			if env.NoHold {
				if isGrok && setupNeverRan(waitCtx, s.Agent, topic) {
					return fmt.Errorf("agent %s %w: it never ran the setup; use --backend=ssh --host=USER@HOST on an authorized server", s.Agent, ErrSetupDeclined)
				}
				return nil
			}
			// The agent ended its turn before posting its address (step 1
			// done, no hold); Grok recycles a finished agent's VM. Re-open
			// the turn once via Resume; no Resume, a failed re-open, or a
			// state that moved on fails.
			r, ok := b.(interface {
				Resume(context.Context, *session.Session) (bool, error)
			})
			if !ok || resumed {
				return fmt.Errorf("agent %s is %s before its VM came up", s.Agent, st)
			}
			did, err := r.Resume(waitCtx, s)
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
	if isGrok {
		grokBoot = &grokLaunch{agent: s.Agent, topic: topic, only: lost, check: alive, done: stopWatch, log: env.Log}
		grokBoot.start(watchCtx)
	}
	addr, err := waitAddress(watchCtx, topic, AddressTimeout, alive)
	stopWatch()
	pending := addr != "" && errors.Is(err, errRefCleanup)
	if grokBoot != nil {
		if addr != "" || grokBoot.found() {
			cancel() // ends a check under way
		}
		grokBoot.wg.Wait()
		if addr == "" {
			addr, err = grokBoot.result(ctx, err)
			readLog = addr != ""
		}
	}
	if readLog {
		// The VM still pushes its ref, which cleanup deletes.
		pending = s.Rendezvous == RendezvousGitRef
	} else if pending {
		if env.Log != nil {
			fmt.Fprintf(env.Log, "warning: could not delete refs/sortie/%s in %s, cleanup will retry\n", topic, s.Repo)
		}
	} else if err != nil {
		if message == "" && messageErr == nil {
			readMessage()
		}
		if messageErr != nil {
			err = fmt.Errorf("%w (agent conversation unavailable: %w)", err, messageErr)
		} else if message != "" {
			err = fmt.Errorf("%w (agent's last message: %q)", err, textbound.TruncateBytes([]byte(message), maxAgentMessageBytes))
		} else if reader != nil && waitCtx.Err() == nil {
			err = fmt.Errorf("%w (no agent message)", err)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			err = fmt.Errorf("%w (spent %s checking agent status)", err, statusWait.Round(time.Millisecond))
		}
		if lastStatusErr != nil {
			return fmt.Errorf("%w (last status check of agent %s: %w)", err, s.Agent, lastStatusErr)
		}
		return err
	}
	s.Transport, s.Addr, s.User = session.TransportTailcat, addr, ""
	// Keep the topic only while rollback, rm or prune still needs to delete the ref.
	if !pending {
		s.Topic = ""
	}
	return nil
}
