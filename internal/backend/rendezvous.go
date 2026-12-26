package backend

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/maci0/sortie/internal/github"
	"github.com/maci0/sortie/internal/ntfy"
	"github.com/maci0/sortie/internal/retry"
)

// Rendezvous names, as recorded in session.Rendezvous ("" is RendezvousNtfy, the default before
// RendezvousTailcat).
const (
	RendezvousTailcat = "tailcat" // the default on Antigravity
	RendezvousNtfy    = "ntfy"
	RendezvousGitRef  = "gitref"
	RendezvousTailnet = "tailnet"
	RendezvousBoot    = "boot" // the default on Grok
)

// Rendezvous carries a cloud VM's tailcat address to the launcher under the session's topic:
// the VM's bootstrap runs postCmd, and the launcher runs WaitAddress. docs/rendezvous/ compares them.
type Rendezvous interface {
	// describe ends the prompt sentence "It ... accepts only my public key, and ...".
	describe() string
	// postCmd is a shell command that posts addr (a shell expression, spliced inside double
	// quotes) to topic and exits nonzero on failure. topic is validPromptTopic-checked.
	postCmd(topic, addr string) (string, error)
	// WaitAddress blocks until the address for topic arrives (see ntfy.Client.WaitAddress).
	WaitAddress(ctx context.Context, topic string, timeout time.Duration, alive func() error) (string, error)
}

// NtfyRendezvous posts the address to an ntfy topic: docs/rendezvous/ntfy.md.
type NtfyRendezvous struct{ *ntfy.Client }

func (NtfyRendezvous) describe() string { return "sends the address to my private ntfy.sh topic" }

func (n NtfyRendezvous) postCmd(topic, addr string) (string, error) {
	// Base and topic are spliced unquoted into the shell block: validPromptBase and
	// validPromptTopic keep shell syntax and URL reshaping out.
	if err := validPromptBase(n.Base); err != nil {
		return "", err
	}
	return `curl -fsS -m 20 -o /dev/null -d "tailcat=` + addr + `" ` + strings.TrimSuffix(n.Base, "/") + "/" + topic, nil
}

// GitRefRendezvous has the VM push the address as the message of a commit to refs/sortie/<topic> in
// the session's private GitHub repo, with the push credentials the provider gives the VM; the
// launcher reads and deletes the ref with its own token. docs/rendezvous/gitref.md.
type GitRefRendezvous struct {
	Timing *ntfy.Client // poll interval, sleep and clock for the wait; its server is not used
	GH     interface {
		SortieRefMessage(context.Context, string, string) (string, error)
		DeleteSortieRef(context.Context, string, string) error
	}
	Repo string // owner/name
}

func (GitRefRendezvous) describe() string {
	return "pushes the address to a hidden ref in my private GitHub repository"
}

func (g GitRefRendezvous) postCmd(topic, addr string) (string, error) {
	if err := github.ValidRepo(g.Repo); err != nil {
		return "", err
	}
	// The push's stderr is dropped: a failure message can echo the credential URL the provider's
	// git config rewrites github.com to, and the agent's tool output reaches the conversation. The
	// leading + lets a retry replace this session's own ref with a fresh commit.
	return `{ tc_g=$(mktemp -d) && git -C "$tc_g" init -q && tc_c=$(printf 'tailcat=%s\n' "` + addr + `" | git -C "$tc_g" -c user.name=vm -c user.email=vm@localhost commit-tree "$(git -C "$tc_g" hash-object -w -t tree --stdin </dev/null)") && GIT_TERMINAL_PROMPT=0 git -C "$tc_g" push -q https://github.com/` + g.Repo + ` "+$tc_c:refs/sortie/` + topic + `" 2>/dev/null; tc_grc=$?; rm -rf "$tc_g"; [ "$tc_grc" -eq 0 ]; }`, nil
}

var errRefCleanup = errors.New("could not delete rendezvous ref")

// WaitAddress polls refs/sortie/<topic> until it carries an address, then deletes the ref. A ref
// whose message holds no address is an error: only this session's topic names it.
func (g GitRefRendezvous) WaitAddress(ctx context.Context, topic string, timeout time.Duration, alive func() error) (string, error) {
	timing := *g.Timing
	timing.PollMax = 30 * time.Second // the API's hourly quota is shared by every launch
	addr, err := timing.WaitWith(ctx, func(ctx context.Context) (string, error) {
		poll, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		msg, err := g.GH.SortieRefMessage(poll, g.Repo, topic)
		if err != nil || msg == "" {
			return "", err
		}
		addr, err := ntfy.AddressIn(msg)
		if addr == "" && err == nil {
			return "", retry.Permanent(errors.New("the session's git ref holds no tailcat address"))
		}
		return addr, err
	}, timeout, alive)
	if err != nil {
		return "", err
	}
	cleanup, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := g.GH.DeleteSortieRef(cleanup, g.Repo, topic); err != nil {
		return addr, fmt.Errorf("%w: %w", errRefCleanup, err)
	}
	return addr, nil
}

// Pinned Tailscale release for TailnetRendezvous; the checksum is pkgs.tailscale.com's .sha256.
const (
	tailscaleVersion = "1.106.5"
	tailscaleSHA256  = "260dac5f494b7cac5f15afcf52231295e225d7d4200d3cee5af8ba53bc6ccf60"
	// TailnetPort serves "tailcat=<address>" over HTTP on the VM's tailnet.
	TailnetPort = 8467
	// tailnetBodyMax caps the bytes read from the served text.
	tailnetBodyMax = 4096
)

// TailnetRendezvous has the VM join the launcher's tailnet as host <topic> with the auth key in
// its TS_AUTHKEY environment variable (a provider secret; sortie never holds it) and serve the
// address with Tailscale Serve; the launcher, on the same tailnet, reads it by MagicDNS name.
// docs/rendezvous/tailnet.md.
type TailnetRendezvous struct {
	Timing *ntfy.Client // poll interval, sleep and clock for the wait; its server is not used
	HTTP   *http.Client // nil uses a client with tailnetGetTimeout and tailnetOnly
}

// tailnetGetTimeout bounds one poll of the served text.
const tailnetGetTimeout = 10 * time.Second

// tailnetRanges hold every address Tailscale gives a node.
var tailnetRanges = []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fd7a:115c:a1e0::/48")}

// tailnetOnly is a net.Dialer Control that refuses hosts outside the tailnet: until the VM joins, the
// lookup of its name can reach another DNS server, which then knows the topic and picks the host.
func tailnetOnly(_, address string, _ syscall.RawConn) error {
	peer, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(tailnetRanges, func(p netip.Prefix) bool { return p.Contains(peer.Addr().Unmap()) }) {
		return errors.New("host is not on the tailnet")
	}
	return nil
}

func (TailnetRendezvous) describe() string {
	return "joins my tailnet with the auth key in $TS_AUTHKEY and serves the address there"
}

func (TailnetRendezvous) postCmd(topic, addr string) (string, error) {
	// A subshell keeps the cd out of the caller's block. tailscaled runs in userspace mode with
	// in-memory state, so it needs no root and the node is ephemeral.
	return fmt.Sprintf(`( [ -n "$TS_AUTHKEY" ] && ts_d="${TMPDIR:-/tmp}/sortie-ts-%[1]s" && mkdir -p "$ts_d" && cd "$ts_d" && { [ -x ./tailscale ] || { %[6]s && echo "%[3]s  ts.tgz" | { if command -v sha256sum >/dev/null; then sha256sum -c -; else shasum -a 256 -c -; fi; } >/dev/null && tar -xzf ts.tgz --strip-components=1 tailscale_%[2]s_amd64/tailscale tailscale_%[2]s_amd64/tailscaled; }; } && { [ -S ts.sock ] || (setsid nohup ./tailscaled --tun=userspace-networking --state=mem: --statedir="$ts_d" --socket="$ts_d/ts.sock" >> ts.log 2>&1 < /dev/null 9>&- &); } && i=0 && while [ ! -S ts.sock ] && [ $i -lt 30 ]; do sleep 1; i=$((i + 1)); done && ./tailscale --socket="$ts_d/ts.sock" up --auth-key="$TS_AUTHKEY" --hostname=%[1]s --timeout=60s >/dev/null 2>&1 && ./tailscale --socket="$ts_d/ts.sock" serve --bg --http=%[4]d "text:tailcat=%[5]s" >/dev/null 2>&1 )`,
		topic, tailscaleVersion, tailscaleSHA256, TailnetPort, addr, fetchCmd(tailscaleURL(), "ts.tgz")), nil
}

// WaitAddress polls http://<topic>:TailnetPort/ until it serves an address. A name that does not
// resolve or answer yet is not an error: the VM is still joining.
func (t TailnetRendezvous) WaitAddress(ctx context.Context, topic string, timeout time.Duration, alive func() error) (string, error) {
	c := t.HTTP
	if c == nil {
		// No proxy: only this tailnet resolves the name.
		tr := &http.Transport{DialContext: (&net.Dialer{Control: tailnetOnly}).DialContext}
		defer tr.CloseIdleConnections()
		c = &http.Client{Timeout: tailnetGetTimeout, Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	url := fmt.Sprintf("http://%s/", net.JoinHostPort(topic, strconv.Itoa(TailnetPort)))
	return t.Timing.WaitWith(ctx, func(ctx context.Context) (string, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return "", retry.Permanent(err)
		}
		resp, err := c.Do(req)
		if err != nil {
			return "", nil // not on the tailnet yet; keep polling
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(io.LimitReader(resp.Body, tailnetBodyMax+1))
		if err != nil || resp.StatusCode != http.StatusOK {
			return "", nil // Serve not configured yet; keep polling
		}
		if len(b) > tailnetBodyMax {
			return "", retry.Permanent(errors.New("tailnet address response exceeds size limit"))
		}
		return ntfy.AddressIn(string(b))
	}, timeout, alive)
}
