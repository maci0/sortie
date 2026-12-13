package backend

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/maci0/sortie/internal/httpguard"
	"github.com/maci0/sortie/internal/retry"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
)

const (
	// grokWaitS is a ~58-minute sleep holding the VM between agent steps. Grok backgrounds a
	// foreground command after ~54 min; safe because cloudPrompt has the agent re-run the release
	// check at once when a sleep returns or times out.
	grokWaitS = 3500
	// cursorRPC is the Connect endpoint the grok CLI itself calls, authenticated with its own login.
	cursorRPC  = "https://api2.cursor.sh/aiserver.v1.BackgroundComposerService/"
	rpcTimeout = 30 * time.Second
	// maxAgentMessageBytes caps the agent chat message a failed launch quotes.
	maxAgentMessageBytes = 300
)

type grok struct{}

func init() {
	Register("grok", func(map[string]string) (Backend, error) { return grok{}, nil })
}

func (grok) Cloud() bool { return true }

// Workdir: Grok checks the launch repo out at /workspace.
func (grok) Workdir() string { return "/workspace" }

func (g grok) Provision(ctx context.Context, s *session.Session, env Env) error {
	restore := func() {}
	err := provisionCloudBoot(ctx, g, s, env, grokWaitS, func(ctx context.Context, s *session.Session, prompt string) (string, error) {
		fallback := ""
		switch {
		case env.BootTailcat == nil:
		case env.BootTailcat():
			r, err := bootTailcat(ctx, s, env)
			if err != nil {
				if env.Log != nil {
					fmt.Fprintf(env.Log, "warning: tailcat will not start at boot, the agent starts it: %s\n", textbound.SingleLine(textbound.RedactHome(err.Error())))
				}
			} else {
				restore = r
				// The boot terminal runs the block: the prompt only waits for it, and the block
				// goes out as a follow-up if the terminal posted nothing.
				prompt, fallback = bootTerminalPrompt(s.Topic, env.Message), bootFallback(prompt)
			}
		default:
			// A peer launch's boot terminal would start the peer's tailcat block on this VM and post
			// this VM's address to the peer's topic. Strip it; the peer's agent starts tailcat itself.
			if err := restoreGrokEnv(ctx, "github.com/"+s.Repo, ""); err != nil {
				return "", fmt.Errorf("remove another launch's boot terminal from the Grok environment: %w", err)
			}
		}
		return fallback, g.launch(ctx, s, prompt)
	})
	// The VM has booted once the address is in, and a failed launch boots nothing more of ours.
	restore()
	if err != nil {
		return err
	}
	// After the address, so the provider's prompt-derived title does not overwrite this name. A
	// failed rename costs only the label.
	if err := nameAgent(ctx, s); err != nil && env.Log != nil {
		fmt.Fprintf(env.Log, "warning: could not name agent %s: %s\n", s.Agent, textbound.SingleLine(textbound.RedactHome(err.Error())))
	}
	return nil
}

// nameAgent replaces the title Grok generates from the prompt ("Tailcat ssh server") with the run's
// repo, branch and session ID. RenameBackgroundComposer takes the new title in newName; an unknown
// field name is accepted and clears the title.
func nameAgent(ctx context.Context, s *session.Session) error {
	name := fmt.Sprintf("gauntlet %s@%s (%s)", s.Repo, s.Branch, s.ID)
	if !s.Gauntlet() {
		name = fmt.Sprintf("%s VM %s@%s (%s)", s.Profile, s.Repo, s.Branch, s.ID)
	}
	return rpc(ctx, "RenameBackgroundComposer", map[string]string{
		"bcId": s.Agent, "newName": name,
	}, nil)
}

func grokToken() (string, error) {
	home, herr := textbound.HomeDir()
	if herr != nil {
		return "", fmt.Errorf("grok login: home directory: %w", herr)
	}
	f, err := textbound.OpenNoFollowRegular(filepath.Join(home, ".grok", "auth.json"))
	if err != nil {
		return "", fmt.Errorf("grok login: %w", err)
	}
	defer f.Close()
	var auth map[string]struct {
		Key string `json:"key"`
	}
	// 1MiB cap: a runaway/corrupt auth.json is not buffered whole every rpc call.
	if err := json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&auth); err != nil {
		return "", fmt.Errorf("grok login in ~/.grok/auth.json: parse: %w", err)
	}
	if auth["cursor::session"].Key == "" {
		return "", errors.New("no grok login in ~/.grok/auth.json; run grok login")
	}
	return auth["cursor::session"].Key, nil
}

// rpcReadOnly marks the Connect methods safe to retry on transient failures.
// Mutations (Archive*) get one attempt (like the GitHub client's non-safe methods): a
// retry after a lost response could repeat a state change.
var rpcReadOnly = map[string]bool{
	"GetBackgroundComposerInfo":         true,
	"GetBackgroundComposerConversation": true,
	"ListBackgroundComposers":           true,
	"GetPersonalEnvironmentJson":        true,
}

func rpcAttempts(method string) int {
	if rpcReadOnly[method] {
		return retry.Network.Attempts
	}
	return 1
}

// Test seams (like github.apiBase): tests point the client at a local server
// and a fake login instead of ~/.grok/auth.json. rpcBackoffBase is the wait
// before the second attempt; retry-count tests shrink it to milliseconds
// (attempt counts stay rpcAttempts-driven).
var (
	rpcToken    = grokToken
	rpcEndpoint = cursorRPC
	// rpcHTTPClient is the process-wide Connect client: one Transport, so
	// keep-alive connections pool across calls and retries instead of one
	// TCP+TLS+HTTP/2 handshake per ls Status poll. Tests replace the whole
	// pointer (srv.Client()).
	rpcHTTPClient  = &http.Client{Timeout: rpcTimeout, Transport: &http.Transport{MaxIdleConns: 4, MaxIdleConnsPerHost: 2, IdleConnTimeout: 90 * time.Second}}
	rpcBackoffBase = retry.Network.Base
	// rpcSleep waits between Connect retries; nil is retry's real timer. A
	// simulator sets it (SetRPCSleep) so backoff steps virtual time.
	rpcSleep func(ctx context.Context, d time.Duration) error
	// rpcNow is the wall clock for HTTP-date Retry-After parsing; nil is
	// time.Now. A simulator/test sets it for a reproducible wait, like
	// github.Client.now. Package-level (like rpcToken) because
	// Status/Release carry no Env.
	rpcNow func() time.Time
)

// rpcMu guards rpcSleep/rpcNow: cli.dispatch rewires both per run while
// `ls`/`status` worker goroutines read them through rpc (same shape as
// vm.DialSleep). Writes go through SetRPCSleep/SetRPCNow, reads through
// rpcSleepFn/rpcNowTime; tests assign the vars before any concurrent reader.
var rpcMu sync.Mutex

// rpcNowTime uses rpcNow or, if nil, the wall clock.
func rpcNowTime() time.Time {
	rpcMu.Lock()
	now := rpcNow
	rpcMu.Unlock()
	if now != nil {
		return now()
	}
	return time.Now()
}

func rpcSleepFn() func(ctx context.Context, d time.Duration) error {
	rpcMu.Lock()
	defer rpcMu.Unlock()
	return rpcSleep
}

// SetRPCSleep mirrors cli.App.Sleep into rpcSleep; nil keeps retry's real
// timer. cli.dispatch calls it once per run, since Status/Release carry no
// Env/App.
func SetRPCSleep(sleep func(ctx context.Context, d time.Duration) error) {
	rpcMu.Lock()
	rpcSleep = sleep
	rpcMu.Unlock()
}

// SetRPCNow mirrors cli.App.Now into rpcNow; nil keeps the real wall clock.
// cli.dispatch calls it once per run (Status/Release carry no Env/App), so
// grok's HTTP-date Retry-After waits and decided_at stamps derive from the
// App clock (a simulator's seeded instant). launchAt receives Env.Now
// explicitly instead.
func SetRPCNow(now func() time.Time) {
	rpcMu.Lock()
	rpcNow = now
	rpcMu.Unlock()
}

// rpcStatusError is a non-200 Connect response, like github's statusError:
// callers and tests match the numeric Code (errors.As), not the peer-worded
// status text.
type rpcStatusError struct {
	Method string
	Code   int
	Status string // e.g. "404 Not Found"
	Body   string // trimmed response body, already capped by the caller
	// Err records the body read/drain failure that cut the snippet short.
	Err error
}

func (e *rpcStatusError) Unwrap() error { return e.Err }

func (e *rpcStatusError) Error() string {
	if e.Body != "" {
		return fmt.Sprintf("%s: %s: %s", e.Method, e.Status, e.Body)
	}
	return fmt.Sprintf("%s: %s", e.Method, e.Status)
}

// rpcClient is rpcHTTPClient with redirects held to the initial host: rpc
// carries the grok login token, which must not go off-host or in cleartext
// (https->http downgrade). The shared client is copied, never mutated. A
// rejected hop sets *blocked, so rpc fails permanently instead of retrying
// the refusal.
func rpcClient(blocked *atomic.Bool) *http.Client {
	base := rpcHTTPClient
	if base == nil {
		base = &http.Client{Timeout: rpcTimeout}
	}
	hc := *base
	hc.CheckRedirect = httpguard.SameHost("RPC", blocked)
	return &hc
}

// rpc invokes an undocumented but CLI-shipped Connect method with the CLI's own login.
func rpc(ctx context.Context, method string, body, out any) error {
	bodyBytes, err := json.Marshal(body)
	if err != nil {
		return err
	}
	var decode func(io.Reader) error
	if out != nil {
		decode = func(r io.Reader) error {
			return json.NewDecoder(r).Decode(out)
		}
	}
	return rpcPayload(ctx, method, "application/json", bodyBytes, decode)
}

func rpcPayload(ctx context.Context, method, contentType string, payload []byte, decode func(io.Reader) error) error {
	token, err := rpcToken()
	if err != nil {
		return err
	}
	var blocked atomic.Bool
	hc := rpcClient(&blocked)
	// Snapshot the test seams once per call: a test's defer-restore while
	// retries run could otherwise send an attempt at a stale endpoint.
	endpoint, base := rpcEndpoint, rpcBackoffBase
	policy := retry.Network
	policy.Base = base
	policy.Attempts = rpcAttempts(method)
	policy.Sleep = rpcSleepFn()
	return retry.Do(ctx, policy, func() error {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+method, bytes.NewReader(payload))
		if err != nil {
			return retry.Permanent(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", contentType)
		req.Header.Set("Connect-Protocol-Version", "1")
		resp, err := hc.Do(req)
		if err != nil {
			if blocked.Load() {
				return retry.Permanent(err)
			}
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			body, rerr := textbound.StatusSnippet(resp.Body)
			err := &rpcStatusError{Method: method, Code: resp.StatusCode, Status: resp.Status, Body: body, Err: rerr}
			if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
				return retry.After(err, retry.ParseRetryAfter(resp.Header, rpcNowTime()))
			}
			return retry.Permanent(err)
		}
		if decode == nil {
			textbound.DrainBody(resp.Body) // unread body would close, not pool, this connection
			return nil
		}
		derr := decode(io.LimitReader(resp.Body, 4<<20))
		textbound.DrainBody(resp.Body) // the capped decode stops early; drain the tail for reuse
		return derr
	})
}

func (grok) Status(ctx context.Context, s *session.Session) Status {
	st, _ := (grok{}).StatusErr(ctx, s)
	return st
}

// StatusErr is Status with the RPC cause on Unknown, so ls/status/Release
// can name why the provider could not be read (no login, 401, timeout).
func (grok) StatusErr(ctx context.Context, s *session.Session) (Status, error) {
	st, _, _, err := grokStatus(ctx, s)
	return st, err
}

// grokStatus is StatusErr plus whether the agent is paused: Release archives a paused agent, which
// Status reports as Stopped like the states that need no archive.
func grokStatus(ctx context.Context, s *session.Session) (Status, bool, string, error) {
	c, err := readGrokComposer(ctx, s)
	if err != nil {
		return Unknown, false, "", err
	}
	st, paused, err := grokStatusOf(s.Agent, c.Status, c.IsArchived)
	return st, paused, c.Status, err
}

// grokStatusOf maps a provider status to a Status, plus whether the agent is paused.
func grokStatusOf(agent, status string, archived bool) (Status, bool, error) {
	paused := !archived && strings.HasSuffix(status, "_PAUSED")
	switch {
	case archived:
		return Stopped, false, nil
	// QUEUED is a live, not yet started agent: as Unknown, Release (fail
	// closed) would block forever and strand the VM. PAUSED is accepted then
	// suspended, its turn over: Release archives it without resuming first.
	case strings.HasSuffix(status, "_RUNNING"), strings.HasSuffix(status, "_CREATING"),
		strings.HasSuffix(status, "_QUEUED"):
		return Running, false, nil
	case strings.HasSuffix(status, "_ERROR"):
		return Failed, false, nil
	case strings.HasSuffix(status, "_FINISHED"):
		return Finished, false, nil
	case status == "":
		return Unknown, false, fmt.Errorf("grok status for agent %s: provider returned no status", agent)
	case strings.HasSuffix(status, "_COMPLETED"), strings.HasSuffix(status, "_CANCELLED"),
		strings.HasSuffix(status, "_ARCHIVED"), strings.HasSuffix(status, "_SUCCEEDED"),
		strings.HasSuffix(status, "_PAUSED"):
		return Stopped, paused, nil
	}
	// Unrecognized status (new enum value, renamed field): Unknown, never
	// Stopped, which Release takes as released and skips Archive, stranding
	// a live VM. ls showing unknown for a new terminal state is safe.
	return Unknown, false, fmt.Errorf("grok status for agent %s: unrecognized provider status %q", agent, status)
}

// grokMessage is one chat message: MESSAGE_TYPE_HUMAN (the prompt, follow-ups) or MESSAGE_TYPE_AI.
type grokMessage struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// grokConversation reads an agent's chat messages, oldest first.
func grokConversation(ctx context.Context, agent string) ([]grokMessage, error) {
	var conv struct {
		Conversation []grokMessage `json:"conversation"`
	}
	err := rpc(ctx, "GetBackgroundComposerConversation", map[string]string{"bcId": agent}, &conv)
	return conv.Conversation, err
}

// LastMessage returns the agent's latest non-empty chat message on one line, controls stripped,
// capped at maxAgentMessageBytes. Grok returns no terminal output for the agent's commands, but its
// own words say why it stopped (a refusal, a failed step).
func (grok) LastMessage(ctx context.Context, s *session.Session) (string, error) {
	conv, err := grokConversation(ctx, s.Agent)
	if err != nil {
		if status, ok := errors.AsType[*rpcStatusError](err); ok {
			return "", fmt.Errorf("HTTP %d", status.Code)
		}
		return "", fmt.Errorf("read conversation: %s", textbound.TruncateBytes([]byte(textbound.SingleLine(textbound.RedactHome(err.Error()))), maxAgentMessageBytes))
	}
	for _, m := range slices.Backward(conv) {
		if m.Type == "MESSAGE_TYPE_AI" {
			text := textbound.SingleLine(m.Text)
			if s.Topic != "" {
				text = strings.ReplaceAll(text, s.Topic, "[redacted]")
			}
			if t := textbound.TruncateBytes([]byte(text), maxAgentMessageBytes); t != "" {
				return t, nil
			}
		}
	}
	return "", nil
}

type grokComposer struct {
	Status     string `json:"status"`
	IsArchived bool   `json:"isArchived"`
}

func readGrokComposer(ctx context.Context, s *session.Session) (grokComposer, error) {
	var info struct {
		Composer struct {
			Composer grokComposer `json:"composer"`
		} `json:"composer"`
	}
	err := rpc(ctx, "GetBackgroundComposerInfo", map[string]string{"bcId": s.Agent}, &info)
	return info.Composer.Composer, err
}

// Prunable is stricter than StatusErr: a paused composer can still have files.
func (grok) Prunable(ctx context.Context, s *session.Session) (bool, error) {
	if s.Agent == "" {
		return false, nil
	}
	c, err := readGrokComposer(ctx, s)
	if err != nil {
		return false, err
	}
	switch {
	case c.IsArchived, strings.HasSuffix(c.Status, "_ARCHIVED"), strings.HasSuffix(c.Status, "_CANCELLED"):
		return true, nil
	default:
		return false, nil
	}
}

// holdFollowup is the message Resume sends; the agent still has the launch prompt, so it knows step 3.
const holdFollowup = "My run on this VM is still going. Go back to step 3 now: run its command again and keep this turn open until it prints RELEASE."

// Resume re-opens the turn of an agent that ended it early (Finished), so it holds the VM again;
// Grok recycles a finished agent's VM, run and all. resumed reports whether a follow-up was sent.
// Callers use it only while the run still goes: after the run, step 3 prints RELEASE at once.
//
// The status check and follow-up POST are one read-modify-write across
// processes: wait and attach (and an operator's status) poll Resume on
// independent timers, and two callers both reading Finished would send the
// follow-up twice, a non-idempotent append the provider cannot dedup. A
// per-session trust lock (resumeLockTarget) serializes check-and-send; the
// waiter re-reads status inside it, so it sends nothing once the first
// follow-up flipped the agent to RUNNING. A lost-response send (POST
// landed, reply dropped) re-reads status once and, only on a proven
// non-Finished state, adopts the landed follow-up as this call's resume.
func (grok) Resume(ctx context.Context, s *session.Session) (resumed bool, err error) {
	if s.Agent == "" {
		return false, nil
	}
	// An unreadable status is an error (resumeAgent warns on it), not a
	// silent "not finished" that would hide a dead-login resume loop.
	if st, serr := (grok{}).StatusErr(ctx, s); serr != nil {
		return false, fmt.Errorf("check agent %s before resume: %w", s.Agent, serr)
	} else if st != Finished {
		return false, nil
	}
	target, lerr := resumeLockTarget(s)
	if lerr != nil {
		return false, lerr
	}
	lock, lerr := acquireTrustLock(target)
	if lerr != nil {
		// Fail soft: a lock held past lockTimeout must not error the
		// caller's work; the next poll retries. (false, nil) claims no resume.
		return false, nil
	}
	defer lock.release()
	ctx, cancel := lock.bound(ctx)
	defer cancel()
	// Re-check under the lock: the caller ahead may already have sent this
	// turn's follow-up. An unreadable recheck errors like the first check.
	if st, serr := (grok{}).StatusErr(ctx, s); serr != nil {
		return false, fmt.Errorf("recheck agent %s before resume: %w", s.Agent, serr)
	} else if st != Finished {
		return false, nil
	}
	if err := rpc(ctx, "AddAsyncFollowupBackgroundComposer", map[string]string{"bcId": s.Agent, "followup": holdFollowup}, nil); err != nil {
		// The POST may have landed before its reply was dropped. A fresh
		// status proving the agent left Finished adopts it (resumed=true);
		// erroring would let the next poll, under status-flip lag, send a
		// duplicate. Finished or unreadable keeps the error.
		if st, serr := (grok{}).StatusErr(ctx, s); serr == nil && st != Finished {
			return true, nil
		}
		return false, fmt.Errorf("resume agent %s: %w", s.Agent, err)
	}
	return true, nil
}

// resumeLockTarget names the per-session trust-lock target Resume serializes
// on, in the cache dir of the per-session log (agyLog); the lock file
// (target plus .lock) is removed on lock release. s.ID reaches the name
// only through session-load validation.
func resumeLockTarget(s *session.Session) (string, error) {
	logPath, err := agyLog(s)
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(logPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("resume lock dir %s: %w", textbound.DisplayPath(dir), textbound.RedactFSErr(err))
	}
	return filepath.Join(dir, s.ID+".resume"), nil
}

// Release archives the agent, which ends its run; Grok recycles the VM minutes later (sometimes 40+).
//
// Idempotent: rm/rollback retry Release after any failure, and Archive is
// never retried (rpcAttempts=1) since a lost-response archive may have
// landed. So Release reads status first: a stopped/archived agent needs no
// second archive (a retry after a lost-response 503 adopts the one that
// applied). Only a proven live agent is archived; an unreadable status
// (provider down, login missing/expired, ctx cancelled) fails closed rather
// than archive blind and report success, which would let a caller forget a
// maybe-live agent. The session survives the error, so rm can be retried.
func (grok) Release(ctx context.Context, s *session.Session) error {
	if s.Agent == "" {
		return nil
	}
	st, paused, _, serr := grokStatus(ctx, s)
	switch {
	case st == Stopped && !paused:
		return nil
	case st == Stopped, st == Running, st == Finished, st == Failed, st == Refused:
		return rpc(ctx, "ArchiveBackgroundComposer", map[string]string{"bcId": s.Agent}, nil)
	default: // Unknown: no proven state; never archive blind.
		// Name the cause, so the operator knows to re-run grok login or
		// await the provider.
		if serr != nil {
			return fmt.Errorf("release agent %s: status unreadable (%w); session kept for retry", s.Agent, serr)
		}
		return fmt.Errorf("release agent %s: status unreadable or unrecognized (provider unreachable, login unavailable, or a new provider state); session kept for retry", s.Agent)
	}
}

// Followup appends text to the agent's conversation, which starts a turn. One attempt (rpcAttempts):
// the append is not idempotent.
func (grok) Followup(ctx context.Context, s *session.Session, text string) error {
	return rpc(ctx, "AddAsyncFollowupBackgroundComposer", map[string]string{"bcId": s.Agent, "followup": text}, nil)
}
