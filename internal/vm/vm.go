// Package vm connects over SSH via tailcat's in-process WireGuard tunnel
// for cloud VMs or plain TCP for your own server.
package vm

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tailscale/tailcat"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
	"golang.org/x/term"

	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/retry"
	"github.com/maci0/sortie/internal/stall"
	"github.com/maci0/sortie/internal/textbound"
)

const dialTimeout = 45 * time.Second

// Session transport values, duplicated so vm need not import session
// (callers project a session onto Conn). Keep in sync with session's
// constants.
const (
	transportSSH     = "ssh"
	transportTailcat = "tailcat"
)

// Conn is everything a dial needs from a session record (cli:
// vm.Conn{Transport: s.Transport, ID: s.ID, Addr: s.Addr, User: s.User, HostKey: s.HostKey}).
type Conn struct {
	Transport string // transportSSH, transportTailcat, or "" (legacy tailcat)
	ID        string // for the unknown-transport error only
	Addr      string // tailcat address, or host:port for ssh
	User      string // ssh login; empty means the local user name
	HostKey   string // optional pinned SSH host public key ("<type> <base64>") for ssh
}

// sshKeyExchanges prefers hybrid ML-KEM-768/X25519 over classical exchanges
// (x/crypto/ssh ignores unsupported names).
var sshKeyExchanges = []string{ssh.KeyExchangeMLKEM768X25519, ssh.KeyExchangeCurve25519, ssh.KeyExchangeECDHP256, ssh.KeyExchangeECDHP384, ssh.KeyExchangeECDHP521, ssh.KeyExchangeDH14SHA256, ssh.KeyExchangeDH16SHA512, ssh.KeyExchangeDHGEXSHA256}

// keepaliveMisses unanswered keepalives, one per keepaliveEvery, with no byte
// received meanwhile close the connection, so a hung attach reconnects
// instead of freezing the terminal.
// Vars so tests can shrink them.
var (
	keepaliveEvery  = 15 * time.Second
	keepaliveMisses = 3
)

// KeyPath is the SSH key a cloud VM's tailcat server authorizes; its public half goes into the agent
// prompt. For transportSSH, ssh-agent keys are offered too. Env paths trim only ASCII
// whitespace: a leading Unicode space (U+00A0 etc.) is a legitimate path character.
func KeyPath() string {
	if p := strings.Trim(os.Getenv("SORTIE_SSH_KEY"), " \t\r\n"); p != "" {
		return p
	}
	home, err := textbound.HomeDir()
	if err != nil {
		// No home (HOME unset, no passwd entry): an empty Join would pick
		// up a key planted in the launch cwd, a temp-dir anchor any key
		// there. A nonexistent anchor makes every read fail naming the
		// default; KeyPathErr reports the cause.
		home = filepath.Join(os.TempDir(), "sortie-no-home")
	}
	return filepath.Join(home, ".ssh", "id_ed25519")
}

// KeyPathErr rejects relative SORTIE_SSH_KEY or missing HOME for the default key.
func KeyPathErr() error {
	if p := strings.Trim(os.Getenv("SORTIE_SSH_KEY"), " \t\r\n"); p != "" {
		if !filepath.IsAbs(p) {
			return fmt.Errorf("path in $SORTIE_SSH_KEY is relative (set an absolute path or unset it)")
		}
		return nil
	}
	if _, err := textbound.HomeDir(); err != nil {
		return fmt.Errorf("no home directory for the default SSH key (set HOME or SORTIE_SSH_KEY to an absolute path)")
	}
	return nil
}

// AgentSockErr rejects relative SSH_AUTH_SOCK (blank = unset).
func AgentSockErr() error {
	if p := strings.Trim(os.Getenv("SSH_AUTH_SOCK"), " \t\r\n"); p != "" && !filepath.IsAbs(p) {
		return fmt.Errorf("path in $SSH_AUTH_SOCK is relative (set an absolute path or unset it)")
	}
	return nil
}

// redactedFS wraps a filesystem error without its username-bearing path:
// os errors embed the full path ("open /home/<user>/…: no such file"), and
// these errors reach shareable doctor/launch output on stderr.
func redactedFS(err error, disp string) error {
	return fmt.Errorf("%s: %w", disp, textbound.RedactFSErr(err))
}

// HasUsableKey reports whether authFor could offer at least one key for the
// ssh transport: the key file parses as an unencrypted private key, or an
// ssh-agent answers before ctx ends.
func HasUsableKey(ctx context.Context) error {
	_, done, err := usableSigners(ctx)
	if err != nil {
		return err
	}
	done()
	return nil
}

// usableSigners is sshSigners with an error that names the ways to supply a key.
func usableSigners(ctx context.Context) ([]ssh.Signer, func(), error) {
	signers, done, err := sshSigners(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("%w; set SORTIE_SSH_KEY, or start ssh-agent with a key", err)
	}
	return signers, done, nil
}

// FileKeyPubAndErr derives, in one signer load, the file key's public half
// (the authorized_keys line the cloud VM authorizes, no comment or personal
// data) or why the key is unusable. It never reads the sibling .pub, so a
// mismatched or unparseable .pub cannot be acted on.
func FileKeyPubAndErr() (pub string, err error) {
	s, serr := fileKeySigner()
	if serr != nil {
		disp := textbound.DisplayPath(KeyPath())
		return "", cloudKeyError(serr, disp)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(s.PublicKey()))), nil
}

// UsablePubKey returns one authorized_keys line ("<type> <base64>", no comment)
// for a direct-SSH provider to install on a new machine: the unencrypted key
// file's (derived from the private key, never the sibling .pub), else the first
// ssh-agent key's that is no certificate.
func UsablePubKey(ctx context.Context) (string, error) {
	if s, err := fileKeySigner(); err == nil {
		return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(s.PublicKey()))), nil
	}
	if err := AgentSockErr(); err != nil {
		return "", err
	}
	signers, done, err := usableSigners(ctx)
	if err != nil {
		return "", err
	}
	defer done()
	for _, s := range signers {
		pub, err := ssh.ParsePublicKey(s.PublicKey().Marshal())
		if _, cert := pub.(*ssh.Certificate); err == nil && !cert {
			return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub))), nil
		}
	}
	return "", errors.New("the ssh-agent offers only certificates, which a new machine cannot authorize (set SORTIE_SSH_KEY, or add a key to the agent)")
}

// fileKeySigner loads only the key file (no agent). Cloud tailcat servers
// authorize exactly this key's public half (see cloudPrompt), so offering
// agent keys there would leak unrelated key material to a disposable VM
// whose address arrived over an unauthenticated channel.
func fileKeySigner() (ssh.Signer, error) {
	if err := KeyPathErr(); err != nil {
		return nil, err
	}
	b, err := readCappedKey(KeyPath())
	if err != nil {
		return nil, err
	}
	return ssh.ParsePrivateKey(b)
}

// maxKeyBytes caps a private-key read: a key is a few KB, and every Dial
// (every ls status probe included) reads it, so a planted/corrupt multi-GB
// file must not buffer whole before ParsePrivateKey rejects it.
const maxKeyBytes = 1 << 20

// readCappedKey reads at most maxKeyBytes+1 bytes of path; longer is an
// error.
func readCappedKey(path string) ([]byte, error) {
	// No-follow, regular file only: a symlink must not substitute a
	// planted key (shared $HOME/.ssh, swapped SORTIE_SSH_KEY target) for
	// the operator's own.
	f, err := textbound.OpenNoFollowRegular(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxKeyBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxKeyBytes {
		return nil, fmt.Errorf("key file larger than %d bytes", maxKeyBytes)
	}
	return b, nil
}

// cloudKeyError says why the key file at disp does not work for a cloud VM.
func cloudKeyError(err error, disp string) error {
	return fmt.Errorf("no usable SSH key file for a cloud VM: %w; an ssh-agent is not enough, set SORTIE_SSH_KEY to an unencrypted key", redactedFS(err, disp))
}

// authFor returns the auth method for a transport and a closer for the
// ssh-agent connection (see auth): file-key-only for tailcat, file key plus
// ssh-agent keys for the operator's own ssh server.
func authFor(ctx context.Context, transport string) (ssh.AuthMethod, func(), error) {
	_, am, done, err := signersFor(ctx, transport)
	return am, done, err
}

func signersFor(ctx context.Context, transport string) ([]ssh.Signer, ssh.AuthMethod, func(), error) {
	switch transport {
	case transportTailcat, "":
		s, err := fileKeySigner()
		if err != nil {
			disp := textbound.DisplayPath(KeyPath())
			return nil, nil, nil, cloudKeyError(err, disp)
		}
		return []ssh.Signer{s}, ssh.PublicKeys(s), func() {}, nil
	case transportSSH:
		signers, done, err := sshSigners(ctx)
		if err != nil {
			return nil, nil, nil, err
		}
		am := ssh.PublicKeysCallback(func() ([]ssh.Signer, error) {
			return signers, nil
		})
		return signers, am, done, nil
	default:
		return nil, nil, nil, fmt.Errorf("unknown transport")
	}
}

// auth offers every key of sshSigners.
func auth(ctx context.Context) (ssh.AuthMethod, func(), error) {
	_, am, done, err := signersFor(ctx, transportSSH)
	return am, done, err
}

// sshSigners returns the unencrypted file-key signer plus all ssh-agent signers.
// Callers must keep the returned closer open through the handshake.
func sshSigners(ctx context.Context) ([]ssh.Signer, func(), error) {
	var signers []ssh.Signer
	var reasons []string
	keyPath, disp := KeyPath(), ""
	// Lazy: only error branches print disp.
	dispPath := func() string {
		if disp == "" {
			disp = textbound.DisplayPath(keyPath)
		}
		return disp
	}
	// Skip a cwd-relative key file (see KeyPathErr), like a relative
	// SSH_AUTH_SOCK below; agent keys may still answer.
	if err := KeyPathErr(); err != nil {
		reasons = append(reasons, err.Error())
	} else if b, err := readCappedKey(keyPath); err != nil {
		reasons = append(reasons, redactedFS(err, dispPath()).Error())
	} else if s, err := ssh.ParsePrivateKey(b); err == nil {
		signers = append(signers, s)
	} else {
		reasons = append(reasons, fmt.Sprintf("%s: %v", dispPath(), err))
	}
	var closeAgent func()
	if sock := strings.Trim(os.Getenv("SSH_AUTH_SOCK"), " \t\r\n"); sock != "" && !filepath.IsAbs(sock) {
		reasons = append(reasons, "ssh-agent: path in $SSH_AUTH_SOCK is relative (set an absolute path or unset it)")
	} else if sock != "" {
		// Bounded: this runs before dial's retry loop, so an agent that
		// accepts but never replies would hang every command (doctor's
		// HasUsableKey included).
		d := net.Dialer{Timeout: dialTimeout}
		if conn, err := d.DialContext(ctx, "unix", sock); err == nil {
			stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
			more, err := agent.NewClient(agentConn{conn}).Signers()
			stop()
			if err == nil {
				signers = append(signers, more...)
				closeAgent = func() { _ = conn.Close() }
			} else {
				reasons = append(reasons, "ssh-agent: "+err.Error())
				_ = conn.Close()
			}
		} else {
			reasons = append(reasons, "ssh-agent: "+err.Error())
		}
		if err := ctx.Err(); err != nil && closeAgent == nil {
			return nil, nil, fmt.Errorf("list ssh-agent keys: %w", err)
		}
	}
	if len(signers) == 0 {
		if closeAgent != nil {
			closeAgent()
		}
		return nil, nil, fmt.Errorf("no usable SSH key (%s)", strings.Join(reasons, "; "))
	}
	if closeAgent == nil {
		closeAgent = func() {}
	}
	return signers, closeAgent, nil
}

const agentTimeout = dialTimeout

// agentConn gives each ssh-agent request agentTimeout: closing the SSH connection does not unblock
// a handshake waiting for a signature. A failed read closes it, since a late reply would answer
// the next request. It has no Close: agent.NewClient would then read between requests too, and the
// last request's deadline would end an idle connection.
type agentConn struct{ conn net.Conn }

func (c agentConn) Write(p []byte) (int, error) {
	if err := c.conn.SetDeadline(time.Now().Add(agentTimeout)); err != nil {
		return 0, err
	}
	return c.conn.Write(p)
}

func (c agentConn) Read(p []byte) (int, error) {
	n, err := c.conn.Read(p)
	if err != nil {
		_ = c.conn.Close()
	}
	return n, err
}

// errHostKey marks a host key that is unknown, revoked or does not match known_hosts; never retried.
var errHostKey = errors.New("SSH host key check failed")

// hostKeyError marks err as errHostKey. Its text names the failed check once, without the layers
// that the handshake or the mux put around it.
type hostKeyError struct{ err error }

func (e hostKeyError) Error() string {
	msg, mark := e.err.Error(), errHostKey.Error()+": "
	if i := strings.LastIndex(msg, mark); i >= 0 {
		msg = msg[i+len(mark):]
	}
	return mark + msg
}

func (e hostKeyError) Unwrap() []error { return []error{errHostKey, e.err} }

// pinnedHostKey verifies the server against one per-session SSH public key
// ("<type> <base64>"), for ephemeral machines whose key an external provider
// returns instead of ~/.ssh/known_hosts recording it.
func pinnedHostKey(line string) (ssh.HostKeyCallback, []string, error) {
	pub, comment, opts, rest, err := ssh.ParseAuthorizedKey([]byte(line))
	if err != nil || comment != "" || len(opts) != 0 || len(bytes.TrimSpace(rest)) != 0 {
		return nil, nil, fmt.Errorf("%w: invalid pinned session host key", errHostKey)
	}
	var algos []string
	if pub.Type() == ssh.KeyAlgoRSA {
		algos = append(algos, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256)
	}
	algos = append(algos, pub.Type())
	want := pub.Marshal()
	return func(host string, _ net.Addr, key ssh.PublicKey) error {
		if key == nil || !bytes.Equal(key.Marshal(), want) {
			return fmt.Errorf("%w: MISMATCH for %s against pinned session host key", errHostKey, host)
		}
		return nil
	}, algos, nil
}

// certAlgos are the host certificate types a @cert-authority line can vouch for, whatever the
// authority's own key type.
var certAlgos = []string{ssh.CertAlgoED25519v01, ssh.CertAlgoECDSA256v01, ssh.CertAlgoECDSA384v01, ssh.CertAlgoECDSA521v01, ssh.CertAlgoRSASHA512v01, ssh.CertAlgoRSASHA256v01}

// hostKeyProbe is a constant throwaway key used to ask knownhosts.Callback for the recorded key types of an address.
var hostKeyProbe, _ = ssh.NewPublicKey(ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize)).Public())

// readKnownHostsFile reads up to muxKnownHostsCap bytes from path without following symlinks.
func readKnownHostsFile(path string) ([]byte, error) {
	f, err := textbound.OpenNoFollowRegular(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, muxKnownHostsCap))
}

// certAuthority reports whether k's known_hosts line is a @cert-authority one, which knownhosts
// does not expose, caching capped file lines per filename within one knownHosts call.
func certAuthority(k knownhosts.KnownKey, cache map[string][][]byte) bool {
	lines, ok := cache[k.Filename]
	if !ok {
		b, err := readKnownHostsFile(k.Filename)
		if err != nil {
			cache[k.Filename] = nil
			return false
		}
		lines = bytes.Split(b, []byte("\n"))
		cache[k.Filename] = lines
	}
	return k.Line > 0 && k.Line <= len(lines) && bytes.HasPrefix(bytes.TrimSpace(lines[k.Line-1]), []byte("@cert-authority"))
}

// knownHosts verifies host keys against ~/.ssh/known_hosts like ssh (ssh-backend sessions only).
// It also returns the key algorithms recorded for addr: x/crypto reports another offered key type
// as a mismatch, so the handshake asks only for the recorded types, as OpenSSH does.
func knownHosts(addr string) (ssh.HostKeyCallback, []string, error) {
	cb, algos, _, err := knownHostsWithBytes(addr)
	return cb, algos, err
}

func knownHostsWithBytes(addr string) (ssh.HostKeyCallback, []string, []byte, error) {
	home, herr := textbound.HomeDir()
	if herr != nil {
		// Never fall back to a cwd-relative ./.ssh/known_hosts in whatever
		// repo the operator launched from.
		return nil, nil, nil, fmt.Errorf("home directory: %w (set HOME so ~/.ssh/known_hosts can be found)", herr)
	}
	path := filepath.Join(home, ".ssh", "known_hosts")
	dispPath := textbound.DisplayPath(path)
	cb, err := knownhosts.New(path)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%s: %w (connect once with ssh to record the host key)", dispPath, redactedFS(err, dispPath))
	}
	var algos []string
	var khBytes []byte
	var lineCache map[string][][]byte
	if ke, ok := errors.AsType[*knownhosts.KeyError](cb(addr, &net.TCPAddr{}, hostKeyProbe)); ok {
		for _, k := range ke.Want {
			if lineCache == nil {
				lineCache = make(map[string][][]byte, 1)
				if b, rerr := readKnownHostsFile(path); rerr == nil {
					khBytes = b
					lineCache[path] = bytes.Split(b, []byte("\n"))
				}
			}
			if certAuthority(k, lineCache) {
				algos = append(algos, certAlgos...)
				continue
			}
			if k.Key.Type() == ssh.KeyAlgoRSA {
				algos = append(algos, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256)
			}
			algos = append(algos, k.Key.Type())
		}
	}
	return func(host string, remote net.Addr, key ssh.PublicKey) error {
		err := cb(host, remote, key)
		var ke *knownhosts.KeyError
		if errors.As(err, &ke) && len(ke.Want) == 0 {
			return fmt.Errorf("%w: %s is not in %s; connect once with ssh to check and record it", errHostKey, host, dispPath)
		}
		if errors.As(err, &ke) {
			return fmt.Errorf("%w: MISMATCH for %s in %s: %v", errHostKey, host, dispPath, err)
		}
		if err != nil { // a revoked key or a bad host certificate
			return fmt.Errorf("%w: %s in %s: %v", errHostKey, host, dispPath, err)
		}
		return nil
	}, algos, khBytes, nil
}

func sshHostKey(s Conn) (ssh.HostKeyCallback, []string, []byte, error) {
	if s.Transport != transportSSH {
		return nil, nil, nil, nil
	}
	var (
		hk      ssh.HostKeyCallback
		algos   []string
		khBytes []byte
		herr    error
	)
	if s.HostKey != "" {
		hk, algos, herr = pinnedHostKey(s.HostKey)
	} else {
		hk, algos, khBytes, herr = knownHostsWithBytes(s.Addr)
	}
	if herr != nil {
		if errors.Is(herr, errHostKey) {
			return nil, nil, nil, herr
		}
		return nil, nil, nil, fmt.Errorf("machine unreachable, stopped or not up yet: %w", herr)
	}
	return hk, algos, khBytes, nil
}

// VM holds a live SSH connection to the session's machine. Concurrent and repeated Close calls are safe.
type VM struct {
	tc   io.Closer // the tailcat client the connection is carried in; nil for transportSSH
	ssh  *ssh.Client
	done chan struct{}
	// kaDone closes when the keepalive goroutine exits; nil on hand-built
	// VMs (tests) that never started one. Close joins it.
	kaDone chan struct{}
	once   sync.Once
	// received counts bytes read from the connection; nil on hand-built VMs.
	received *atomic.Int64
	// lost is set once the connection can deliver nothing more; nil on hand-built VMs.
	lost *atomic.Bool
	conn Conn // what dial connected to, for CleanupCtx

	sessions atomic.Int64 // open sessions of openSession
	queue    sync.Mutex   // held by the one refused session that tries again
}

// countingConn counts received bytes, any of which proves the peer alive, and records the first
// failed read before x/crypto/ssh ends the channels for it.
type countingConn struct {
	net.Conn
	n    *atomic.Int64
	lost *atomic.Bool
}

func (c countingConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.n.Add(int64(n))
	if err != nil {
		c.lost.Store(true)
	}
	return n, err
}

// DialRetry is Dial's retry policy; tests shrink it so an unreachable server fails fast.
var DialRetry = retry.Network

// DialSleep, when set, waits between dial retries and paces keepalives; nil
// (production) means retry's real timer. A simulator sets it via
// SetDialSleep (from cli.App.Sleep) so backoff steps virtual time.
// DialRetry's own Sleep, when set, wins.
var DialSleep func(ctx context.Context, d time.Duration) error

// dialSleepMu guards DialSleep: cli.dispatch rewires it per run while
// keepalive goroutines from earlier dials still read it. Production writes
// via SetDialSleep and reads via dialSleepFn; tests may assign the var
// directly before any concurrent reader exists.
var dialSleepMu sync.Mutex

// SetDialSleep mirrors cli.App.Sleep into DialSleep; nil keeps retry's
// real timer.
func SetDialSleep(sleep func(ctx context.Context, d time.Duration) error) {
	dialSleepMu.Lock()
	DialSleep = sleep
	dialSleepMu.Unlock()
}

func dialSleepFn() func(ctx context.Context, d time.Duration) error {
	dialSleepMu.Lock()
	defer dialSleepMu.Unlock()
	return DialSleep
}

// Dial connects to the machine Conn describes, retrying while the network or tunnel comes up.
func Dial(ctx context.Context, s Conn) (*VM, error) {
	return DialAttempts(ctx, s, 0)
}

// DialAttempts overrides the retry count for one connection. Zero keeps Dial's default.
func DialAttempts(ctx context.Context, s Conn, attempts int) (*VM, error) {
	p := DialRetry
	if attempts > 0 {
		p.Attempts = attempts
	}
	if p.Sleep == nil {
		p.Sleep = dialSleepFn()
	}
	return dial(ctx, s, p)
}

// Probe connects to the session's machine in one attempt, for one-off reachability and state
// checks; the caller owns any polling (wait already polls), so a dead machine is reported after
// one failed dial, not the full backoff. Its explicit policy ignores test overrides of DialRetry.
func Probe(ctx context.Context, s Conn) (*VM, error) {
	return dial(ctx, s, retry.Policy{Attempts: 1})
}

type wakeContextKey struct{}

// WithWake attaches a best-effort VM wake callback to ctx. When a dial's first
// attempt fails with a transient error (not host-key or auth rejection), dial
// invokes wake once and retries.
func WithWake(ctx context.Context, wake func(context.Context) error) context.Context {
	if wake == nil {
		return ctx
	}
	return context.WithValue(ctx, wakeContextKey{}, wake)
}

func wakeFromContext(ctx context.Context) func(context.Context) error {
	fn, _ := ctx.Value(wakeContextKey{}).(func(context.Context) error)
	return fn
}

func dial(ctx context.Context, s Conn, policy retry.Policy) (*VM, error) {
	wake := wakeFromContext(ctx)
	if wake == nil {
		v, _, err := dialCore(ctx, s, policy)
		return v, err
	}
	v, perm, err := dialCore(ctx, s, retry.Policy{Attempts: 1, Sleep: policy.Sleep})
	if err == nil || perm || ctx.Err() != nil {
		return v, err
	}
	if werr := wake(ctx); werr == nil && ctx.Err() == nil {
		v, _, err = dialCore(ctx, s, policy)
		return v, err
	}
	if policy.Attempts <= 1 || ctx.Err() != nil {
		return nil, err
	}
	sleepFn := policy.Sleep
	if sleepFn == nil {
		sleepFn = retry.Sleep
	}
	if serr := sleepFn(ctx, policy.Base); serr != nil {
		return nil, errors.Join(err, serr)
	}
	rem := policy
	rem.Attempts = policy.Attempts - 1
	v, _, err = dialCore(ctx, s, rem)
	return v, err
}

func dialCore(ctx context.Context, s Conn, policy retry.Policy) (*VM, bool, error) {
	if sock := muxSocket(); sock != "" {
		signers, am, done, err := signersFor(ctx, s.Transport)
		if err != nil {
			return nil, true, err
		}
		defer done() // agent signers need their connection until a fallback handshake finishes
		defer context.AfterFunc(ctx, done)()
		hk, algos, khBytes, herr := sshHostKey(s)
		if herr != nil {
			return nil, true, herr
		}
		var fperr error
		if s.Transport == transportSSH && s.HostKey == "" && khBytes == nil {
			khBytes, fperr = readKnownHosts()
		}
		if fperr == nil {
			if fp, err := authFingerprintFrom(s, signers, khBytes); err == nil {
				v, used, perm, merr := dialMux(ctx, sock, s, fp, policy)
				if used {
					if merr != nil {
						return nil, perm, merr
					}
					v.conn = s
					return v, false, nil
				}
			}
		}
		return dialNoMuxWith(ctx, s, policy, am, hk, algos)
	}
	return dialNoMux(ctx, s, policy)
}

func dialNoMux(ctx context.Context, s Conn, policy retry.Policy) (*VM, bool, error) {
	am, done, err := authFor(ctx, s.Transport)
	if err != nil {
		return nil, true, err
	}
	defer done() // agent signers need their connection until the handshake below finishes
	defer context.AfterFunc(ctx, done)()
	// Once, outside the retry loop: knownhosts.New re-reads and re-parses
	// the whole ~/.ssh/known_hosts.
	hk, algos, _, herr := sshHostKey(s)
	if herr != nil {
		return nil, true, herr
	}
	return dialNoMuxWith(ctx, s, policy, am, hk, algos)
}

func dialNoMuxWith(ctx context.Context, s Conn, policy retry.Policy, am ssh.AuthMethod, hk ssh.HostKeyCallback, algos []string) (*VM, bool, error) {
	var v *VM
	var perm bool
	err := retry.Do(ctx, policy, func() error {
		var err error
		switch s.Transport {
		case transportSSH:
			v, err = dialSSH(ctx, s, am, hk, algos)
		case transportTailcat, "":
			v, err = dialTailcat(ctx, s.Addr, am)
		default:
			err = retry.Permanent(fmt.Errorf("session %s: unknown transport", s.ID))
		}
		perm = retry.IsPermanent(err)
		return err
	})
	if err != nil {
		if errors.Is(err, errHostKey) || strings.Contains(err.Error(), errHostKey.Error()) {
			return nil, true, hostKeyError{err}
		}
		return nil, perm, fmt.Errorf("machine unreachable, stopped or not up yet: %w", err)
	}
	v.conn = s
	return v, false, nil
}

// sshLoginName strips a Windows domain qualifier: user.Current on Windows
// returns DOMAIN\user (or MACHINE\user), not a login name on the Linux ssh
// servers this dials. It keeps the last backslash-separated component
// (DOMAIN\MACHINE\user gives user); POSIX names pass unchanged.
func sshLoginName(username string) string {
	if i := strings.LastIndex(username, `\`); i >= 0 {
		return username[i+1:]
	}
	return username
}

func dialSSH(ctx context.Context, s Conn, am ssh.AuthMethod, hk ssh.HostKeyCallback, algos []string) (*VM, error) {
	name := s.User
	if name == "" {
		u, err := user.Current()
		if err != nil {
			return nil, retry.Permanent(err)
		}
		name = sshLoginName(u.Username)
	}
	d := net.Dialer{Timeout: dialTimeout}
	conn, err := d.DialContext(ctx, "tcp", s.Addr)
	if err != nil {
		return nil, err
	}
	return handshake(ctx, conn, s.Addr, nil, &ssh.ClientConfig{
		KeyExchanges: sshKeyExchanges,
		User:         name, Auth: []ssh.AuthMethod{am}, HostKeyCallback: hk, HostKeyAlgorithms: algos,
	})
}

func dialTailcat(ctx context.Context, addr string, am ssh.AuthMethod) (*VM, error) {
	c := tailcat.NewClient(tailcat.Addr(addr))
	c.Logf = func(string, ...any) {} // the tunnel's debug log is noise here
	c.DERPMapCache = &relays
	dctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	conn, err := c.DialTCPPort(dctx, 22)
	if err != nil {
		if ctx.Err() == nil {
			relays.failed()
		}
		_ = c.Close()
		return nil, err
	}
	// The WireGuard tunnel already authenticated the server by the node key in its tailcat address,
	// so the SSH host key adds nothing; tailcat's own ssh client skips it too.
	return handshake(dctx, conn, "tailcat", drainedTunnel{c}, &ssh.ClientConfig{
		KeyExchanges: sshKeyExchanges,
		Auth:         []ssh.AuthMethod{am}, HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
}

// drainLimit bounds a tunnel's wait for a machine that no longer answers. A var so tests can shrink it.
var drainLimit = 2 * time.Second

// drainedTunnel closes a tailcat client after its TCP stack, which runs in this process, delivered
// the end of the SSH connection. Without the wait the machine never learns of it and keeps the
// commands of a cancelled run.
type drainedTunnel struct {
	client interface {
		DrainTCP(ctx context.Context) error
		Close() error
	}
}

func (d drainedTunnel) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), drainLimit)
	defer cancel()
	_ = d.client.DrainTCP(ctx) // a dead peer never confirms
	return d.client.Close()
}

func handshake(ctx context.Context, conn net.Conn, addr string, tc io.Closer, cfg *ssh.ClientConfig) (*VM, error) {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	// NewClientConn has no context and ignores ClientConfig.Timeout.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	received, lost := new(atomic.Int64), new(atomic.Bool)
	cc, chans, reqs, err := ssh.NewClientConn(countingConn{conn, received, lost}, addr, cfg)
	stop()
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		conn.Close()
		if tc != nil {
			_ = tc.Close()
		}
		if algo, ok := errors.AsType[*ssh.AlgorithmNegotiationError](err); ok {
			if algo.What == "host key" && len(cfg.HostKeyAlgorithms) > 0 {
				err = fmt.Errorf("%w: %s offers no host key of a recorded type: %w", errHostKey, addr, err)
			}
			return nil, retry.Permanent(err) // the same offers fail again
		}
		// x/crypto/ssh may flatten the callback error into text, so match both ways
		if errors.Is(err, errHostKey) || strings.Contains(err.Error(), errHostKey.Error()) {
			return nil, retry.Permanent(err)
		}
		// The second is the server's own text, sshd's "Too many authentication failures".
		if strings.Contains(err.Error(), "unable to authenticate") || strings.Contains(err.Error(), "oo many authentication failures") {
			// the server does not accept these keys; retrying will not change that
			return nil, retry.Permanent(fmt.Errorf("SSH keys rejected (%s, ssh-agent): %w", textbound.DisplayPath(KeyPath()), err))
		}
		if strings.Contains(err.Error(), "agent: ") {
			// asking again would only prompt again, and a failed read closed the agent connection
			return nil, retry.Permanent(fmt.Errorf("ssh-agent did not sign: %w", err))
		}
		return nil, fmt.Errorf("SSH handshake: %w", err)
	}
	v := &VM{tc: tc, ssh: ssh.NewClient(cc, chans, reqs), done: make(chan struct{}), kaDone: make(chan struct{}), received: received, lost: lost}
	// Read the cadence before the goroutine starts: tests reassign these vars,
	// and a read inside keepalive races that write whatever the join order.
	go v.keepalive(keepaliveEvery, keepaliveMisses)
	return v, nil
}

// keepalive paces itself on the cadence its caller read: one cadence per
// connection, never a per-tick read of the package vars.
func (v *VM) keepalive(every time.Duration, maxMisses int) {
	if v.kaDone != nil {
		defer close(v.kaDone)
	}
	var tick <-chan time.Time
	sleepFn := dialSleepFn()
	if sleepFn == nil {
		tk := time.NewTicker(every)
		defer tk.Stop()
		tick = tk.C
	}
	// Virtual-mode helper sleeps run on sleepCtx, cancelled when this
	// goroutine exits: helpers raced against done are abandoned mid-sleep,
	// and on a Background ctx each would stay parked until its virtual wait
	// fires, leaking one per Close in a simulator stepping many connections.
	sleepCtx := context.Background()
	if sleepFn != nil {
		var cancel context.CancelFunc
		sleepCtx, cancel = context.WithCancel(sleepCtx)
		defer cancel()
	}
	misses := 0
	var seen int64
	var kt *time.Timer
	if sleepFn == nil {
		kt = time.NewTimer(every)
		if !kt.Stop() {
			select {
			case <-kt.C:
			default:
			}
		}
		defer kt.Stop()
	}
	for {
		if sleepFn != nil {
			// Virtual cadence via DialSleep, so the miss-count teardown
			// replays by count, not wall-clock arrival. A separate goroutine
			// lets Close (done) interrupt a blocking injected wait.
			waited := make(chan struct{})
			go func() {
				_ = sleepFn(sleepCtx, every)
				close(waited)
			}()
			select {
			case <-v.done:
				return
			case <-waited:
			}
		} else {
			select {
			case <-v.done:
				return
			case <-tick:
			}
		}
		// Bytes received since the last check already prove the peer alive;
		// skip sending a keepalive probe and allocating a reply timer.
		if v.received != nil {
			if n := v.received.Load(); n != seen {
				seen, misses = n, 0
				continue
			}
		}
		reply := make(chan error, 1)
		go func() {
			_, _, err := v.ssh.SendRequest("keepalive@openssh.com", true, nil)
			reply <- err
		}()
		var timeout <-chan time.Time
		// tickCancel ends this iteration's virtual timeout helper when the
		// reply wins; without it each successful keepalive leaves one parked
		// until sleepCtx ends.
		var tickCancel context.CancelFunc
		if sleepFn == nil {
			kt.Reset(every)
			timeout = kt.C
			tickCancel = func() {}
		} else {
			timedOut := make(chan time.Time)
			tctx, tcancel := context.WithCancel(sleepCtx)
			tickCancel = tcancel
			go func() {
				_ = sleepFn(tctx, every)
				close(timedOut) // value never read; both timeout channels only gate the select
			}()
			timeout = timedOut
		}
		select {
		case <-v.done: // Close while a keepalive is in flight: exit with the SSH conn, do not linger
			if kt != nil {
				kt.Stop()
			}
			tickCancel()
			return
		case err := <-reply:
			if kt != nil {
				kt.Stop()
			}
			tickCancel()
			if err == nil {
				misses = 0
				if v.received != nil {
					seen = v.received.Load()
				}
				continue
			}
		case <-timeout:
			tickCancel()
		}
		// On a slow link a keepalive reply queues behind megabytes of transfer;
		// window updates and data still arriving mean the peer is alive.
		if v.received != nil {
			if n := v.received.Load(); n != seen {
				seen, misses = n, 0
				continue
			}
		}
		if misses++; misses >= maxMisses {
			// teardown, not Close: Close joins this goroutine and would
			// deadlock; returning closes kaDone for any external Close.
			// Via once: a racing Close must not close done twice (virtual
			// cadence makes the race certain).
			v.once.Do(v.teardown)
			return
		}
	}
}

// teardown ends the connection and the tunnel without joining the keepalive
// goroutine: the sync.Once body shared by Close and the keepalive miss path.
func (v *VM) teardown() {
	close(v.done)
	v.ssh.Close()
	if v.tc != nil {
		_ = v.tc.Close()
	}
}

// Close ends the SSH connection and tunnel, then joins keepalive (safe: done
// and ssh.Close unblock SendRequest first, and miss path calls teardown).
func (v *VM) Close() {
	v.once.Do(v.teardown)
	if v.kaDone != nil {
		<-v.kaDone
	}
}

// Vars so tests can shrink them.
var (
	// runCtxTimeout bounds OutputCtx beyond its caller's ctx, so a silent peer cannot pin the session forever.
	runCtxTimeout = 2 * time.Minute
	// uploadStall bounds how long UploadCtx waits without progress, never the whole transfer.
	uploadStall = 2 * time.Minute
	// sessionWait is the first pause before a refused session is requested again.
	sessionWait = 50 * time.Millisecond
)

// sessionTries is how often a refused session is requested again while the connection has no other.
const sessionTries = 5

// openSession opens a session for runOn, which ends it. sshd refuses the sessions of one connection over its
// MaxSessions (10 by default, 4 or fewer on hardened servers), so a refused one waits until another ends. sshd
// frees a session a moment after the client saw it end, hence sessionTries.
func (v *VM) openSession(ctx context.Context) (*ssh.Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Before NewSession, which waits for the peer.
	stop := context.AfterFunc(ctx, func() { v.Close() })
	defer stop()
	s, err := v.ssh.NewSession()
	if overLimit(err) {
		v.queue.Lock()
		defer v.queue.Unlock()
		wait, alone := sessionWait, 0
		for overLimit(err) && alone < sessionTries {
			if alone++; v.sessions.Load() > 0 {
				alone = 0
			}
			if serr := retry.Sleep(ctx, wait); serr != nil {
				return nil, errors.Join(err, serr)
			}
			wait = min(2*wait, time.Second)
			s, err = v.ssh.NewSession()
		}
	}
	if err != nil {
		return nil, errors.Join(err, ctx.Err())
	}
	v.sessions.Add(1)
	return s, nil
}

// overLimit reports whether the machine refused a session for now, not for good.
func overLimit(err error) bool {
	refusal, ok := errors.AsType[*ssh.OpenChannelError](err)
	return ok && (refusal.Reason == ssh.ConnectionFailed || refusal.Reason == ssh.ResourceShortage)
}

// boundedRunBytes caps one captured remote run (stdout+stderr share the budget, like a pipe would).
const boundedRunBytes = 32 << 20

// byteBudget is a shared remaining-bytes counter, atomic because
// x/crypto/ssh copies stdout and stderr from separate goroutines.
type byteBudget struct{ rem atomic.Int64 }

func (b *byteBudget) take(n int) int {
	for {
		rem := b.rem.Load()
		if rem <= 0 {
			return 0
		}
		allowed := min(int(rem), n)
		if b.rem.CompareAndSwap(rem, rem-int64(allowed)) {
			return allowed
		}
	}
}

type cappedWriter struct {
	w      io.Writer
	budget *byteBudget
	// overflow, when non-nil, is set once the shared budget refuses bytes,
	// so callers can name the cap; the ssh copy reports only "short write".
	overflow *atomic.Bool
}

func (c cappedWriter) Write(p []byte) (int, error) {
	n := c.budget.take(len(p))
	if n < len(p) && c.overflow != nil {
		c.overflow.Store(true)
	}
	allowed := p[:n]
	written, err := c.w.Write(allowed)
	if refund := len(allowed) - written; refund > 0 {
		// Hand back bytes the sink did not accept (short write/error).
		for {
			rem := c.budget.rem.Load()
			if c.budget.rem.CompareAndSwap(rem, rem+int64(refund)) {
				break
			}
		}
	}
	if err == nil && len(allowed) > written {
		err = io.ErrShortWrite
	}
	// Report what the sink accepted (io.Writer contract), or io.Copy would
	// treat refused bytes as consumed.
	return written, err
}

// RunCtx runs cmd in the remote login shell bounded by ctx; cancelling ctx
// closes v (do not reuse v afterward). Writer errors fail the run; early drops
// return *ssh.ExitMissingError.
func (v *VM) RunCtx(ctx context.Context, cmd string, stdin io.Reader, stdout, stderr io.Writer) error {
	s, err := v.openSession(ctx)
	if err != nil {
		return err
	}
	return v.runOn(ctx, s, cmd, stdin, stdout, stderr)
}

// runOn is RunCtx on a session of openSession.
func (v *VM) runOn(ctx context.Context, s *ssh.Session, cmd string, stdin io.Reader, stdout, stderr io.Writer) error {
	stop := context.AfterFunc(ctx, func() { v.Close() })
	defer stop()
	defer v.sessions.Add(-1)
	defer s.Close()
	// The ssh copy stops reading on a write error, which leaves the command blocked on a full
	// window and Run waiting for its exit status.
	gate := &writeGate{failed: make(chan struct{})}
	s.Stdin, s.Stdout, s.Stderr = stdin, gate.wrap(stdout), gate.wrap(stderr)
	done := make(chan error, 1)
	go func() { done <- runSession(s, cmd) }()
	var err error
	select {
	case err = <-done:
		if err == nil {
			err = gate.failure() // unread input hides it from the session's own error
		}
		if _, exited := errors.AsType[*ssh.ExitError](err); (err == nil || exited) && v.lost != nil && v.lost.Load() {
			// sshd reports the exit before the last output, which may be missing.
			err = &ssh.ExitMissingError{}
		}
	case <-gate.failed:
		// s.Close, not v.Close: the caller may still need the connection. Run's goroutine
		// ends with the channel, and the gate keeps it off the writers from here.
		_ = s.Close()
		err = gate.err
	}
	if ctx.Err() != nil {
		if err != nil {
			return errors.Join(err, ctx.Err())
		}
		return ctx.Err()
	}
	return err
}

var errRefused = errors.New("the machine refused to run the command")

// refused reports whether the machine declined a session, terminal or command. Any other failure of
// those requests is the connection's. x/crypto/ssh has no type for the last two.
func refused(err error) bool {
	if _, ok := errors.AsType[*ssh.OpenChannelError](err); ok {
		return true
	}
	return strings.HasPrefix(err.Error(), "ssh: ") && strings.HasSuffix(err.Error(), " failed")
}

// runSession runs cmd on s. A command that exits 0 without reading all its input succeeded, as with
// ssh, although the copy into its closed channel ended in io.EOF.
func runSession(s *ssh.Session, cmd string) error {
	if err := s.Start(cmd); err != nil {
		if refused(err) {
			return errRefused // err holds cmd, which embeds paths
		}
		return err
	}
	if err := s.Wait(); err != io.EOF {
		return err
	}
	return nil
}

// writeGate passes writes through until one fails, then refuses every later one.
type writeGate struct {
	mu     sync.Mutex
	err    error // written before failed closes
	failed chan struct{}
}

func (g *writeGate) failure() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.err
}

// stop synchronizes with any in-flight Write and blocks all subsequent writes
// so the caller can safely read or release the wrapped writer after returning.
func (g *writeGate) stop(err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.err == nil {
		g.err = err
		close(g.failed)
	}
}

func (g *writeGate) wrap(w io.Writer) io.Writer {
	if w == nil {
		return nil
	}
	return gatedWriter{g, w}
}

type gatedWriter struct {
	g *writeGate
	w io.Writer
}

func (w gatedWriter) Write(p []byte) (int, error) {
	w.g.mu.Lock()
	defer w.g.mu.Unlock()
	if w.g.err != nil {
		return 0, w.g.err
	}
	n, err := w.w.Write(p)
	if err == nil && n < len(p) {
		err = io.ErrShortWrite
	}
	if err != nil {
		w.g.err = err
		close(w.g.failed)
	}
	return n, err
}

// CleanupCtx runs cmd, which must be safe to repeat, to remove what an earlier run left behind. A
// cancelled run or the network may have ended the connection, so without an exit status it dials
// once more.
func (v *VM) CleanupCtx(ctx context.Context, cmd string) error {
	err := v.RunCtx(ctx, cmd, nil, nil, nil)
	if _, exited := errors.AsType[*ssh.ExitError](err); err == nil || exited || ctx.Err() != nil {
		return err
	}
	again, err := Probe(ctx, v.conn)
	if err != nil {
		return err
	}
	defer again.Close()
	return again.RunCtx(ctx, cmd, nil, nil, nil)
}

// OutputCtx is LongOutputCtx for short probes, also bounded by runCtxTimeout.
func (v *VM) OutputCtx(ctx context.Context, cmd string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, runCtxTimeout)
	defer cancel()
	return v.LongOutputCtx(ctx, cmd)
}

// LongOutputCtx runs cmd bounded only by ctx, the keepalive and boundedRunBytes of captured
// output, for silent work that grows with the user's data (hashing a file, a git work check).
// It returns stdout with the trailing newline removed (TrimSpace would strip a legitimate
// leading or trailing space from values such as a git tree-ish line, and hide a leading-space path).
func (v *VM) LongOutputCtx(ctx context.Context, cmd string) (string, error) {
	budget := &byteBudget{}
	budget.rem.Store(boundedRunBytes)
	var overflow atomic.Bool
	var out, errb bytes.Buffer
	if err := v.RunCtx(ctx, cmd, nil, cappedWriter{w: &out, budget: budget, overflow: &overflow}, cappedWriter{w: &errb, budget: budget, overflow: &overflow}); err != nil {
		// Omit the command text: it embeds paths (workdir, ~/.sortie/ID)
		// and args, and the error reaches shareable stderr/bug reports.
		// Remote stderr gets $HOME collapsed (as in gitrepo.GitCtx).
		snip := textbound.RedactHome(textbound.Snippet(errb.String()))
		if overflow.Load() {
			return "", fmt.Errorf("output exceeds %d byte limit: %w", boundedRunBytes, CommandError(err, snip))
		}
		return "", CommandError(err, snip)
	}
	// Trim one trailing LF or CRLF (a Windows-backed host's shell): values
	// callers compare ("present"/"gone", "exited N") must not keep the CR.
	s := strings.TrimSuffix(out.String(), "\n")
	return strings.TrimSuffix(s, "\r"), nil
}

// exitError is a command that ran and failed: its stderr, then its exit status.
type exitError struct {
	msg string
	err error
}

func (e exitError) Error() string { return e.msg }
func (e exitError) Unwrap() error { return e.err }

// CommandError adds the stderr of a remote command, bounded and on one line, to its error.
func CommandError(err error, stderr string) error {
	exit, ok := errors.AsType[*ssh.ExitError](err)
	switch {
	case ok && exit.Signal() == "" && stderr == "":
		return exitError{fmt.Sprintf("the remote command exited with status %d", exit.ExitStatus()), err}
	case ok && exit.Signal() == "":
		return exitError{fmt.Sprintf("%s (exit %d)", stderr, exit.ExitStatus()), err}
	case stderr == "":
		return err
	}
	return fmt.Errorf("%w: %s", err, stderr)
}

// UploadCtx writes r to path on the machine with the given mode, creating parent directories,
// bounded by ctx and by uploadStall without progress. path may start with ~/; it is shell-quoted
// here (remote.Path), so callers must pass the raw path, never a quoted one. When r's size is
// known, a short upload never replaces path.
func (v *VM) UploadCtx(ctx context.Context, path string, mode os.FileMode, r io.Reader) error {
	q := remote.Path(path)
	// Unique temp per call: two uploads to one destination (a retried
	// install, a double-launched sortie) sharing a temp would interleave
	// writes; with unique temps each is whole and the final mv wins
	// atomically. The suffix is generated here, not on the machine, so the
	// shell command stays a single quoted path.
	rawTmp, err := uploadTempPath(path)
	if err != nil {
		return err
	}
	tmp := remote.Path(rawTmp)
	size := readerSize(r)
	if size >= 0 {
		r = io.LimitReader(r, size) // a file growing meanwhile must still match
	}
	cmd := uploadCmd(q, tmp, mode, size)
	budget := &byteBudget{}
	budget.rem.Store(boundedRunBytes)
	var errb bytes.Buffer
	s, err := v.openSession(ctx) // before the watch: waiting for another upload's session is no stall
	if err != nil {
		return fmt.Errorf("upload %s: %w", textbound.DisplayPath(path), err)
	}
	watch, ctx := stall.New(ctx, uploadStall)
	defer watch.Stop()
	if err := watch.Err(v.runOn(ctx, s, cmd, watch.Reader(r), io.Discard, cappedWriter{w: &errb, budget: budget})); err != nil {
		// Remove the temp a failed upload (broken pipe mid-cat, chmod/mv
		// failure) leaves in the session dir; report a failed removal too.
		// Fresh context: ctx may have expired (often why the upload failed);
		// runCtxTimeout bounds a hung rm.
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), runCtxTimeout)
		cerr := v.CleanupCtx(cleanupCtx, "rm -f "+tmp)
		cleanupCancel()
		snip := textbound.RedactHome(textbound.Snippet(errb.String()))
		if cerr != nil {
			return fmt.Errorf("upload %s: %w: %s (also: remove temp upload %s: %w)", textbound.DisplayPath(path), err, snip, textbound.DisplayPath(rawTmp), cerr)
		}
		return fmt.Errorf("upload %s: %w: %s", textbound.DisplayPath(path), err, snip)
	}
	return nil
}

// readerSize is how many bytes r has left, or -1 if unknown.
func readerSize(r io.Reader) int64 {
	switch r := r.(type) {
	case interface{ Len() int }:
		return int64(r.Len())
	case *os.File:
		fi, err := r.Stat()
		if err != nil || !fi.Mode().IsRegular() {
			return -1
		}
		at, err := r.Seek(0, io.SeekCurrent)
		if err != nil || at > fi.Size() {
			return -1
		}
		return fi.Size() - at
	}
	return -1
}

// uploadCmd stages to a unique temp, chmods, checks size (>=0), fsyncs file and
// parent dir, and renames atomically (cp fallback on odd hosts) so crashes never
// leave absent/short secrets or binaries; no sync support fails the && chain.
func uploadCmd(q, tmp string, mode os.FileMode, size int64) string {
	check := ""
	if size >= 0 {
		check = fmt.Sprintf(`{ [ "$(($(wc -c < %s)))" -eq %d ] || { echo "incomplete upload" >&2; false; }; } && `, tmp, size)
	}
	// Sync fallback chain: sync FILE, sync, python3 fsync, perl IO::Handle sync.
	// EXIT trap cleans $SORTIE_UPLOAD_TMP (never spliced into trap string);
	// HUP/PIPE/TERM trap ensures non-bash shells run EXIT on mid-upload drops.
	return fmt.Sprintf(`SORTIE_UPLOAD_TMP=%[2]s && trap 'rm -f "$SORTIE_UPLOAD_TMP"' EXIT && trap 'exit 1' HUP PIPE TERM && umask 077 && mkdir -p "$(dirname %[1]s)" && cat > %[2]s && %[4]schmod %[3]o %[2]s && `+
		`(sync %[2]s 2>/dev/null || sync 2>/dev/null || python3 -c "import os,sys; fd=os.open(sys.argv[1],os.O_RDONLY); os.fsync(fd); os.close(fd)" %[2]s || perl -e 'open(F, $ARGV[0]) or exit 1; F->sync()' %[2]s) && `+
		`{ mv -f %[2]s %[1]s 2>/dev/null || cp %[2]s %[1]s; } && `+
		`(sync "$(dirname %[1]s)" 2>/dev/null || sync 2>/dev/null || python3 -c "import os,sys; fd=os.open(sys.argv[1],os.O_RDONLY); os.fsync(fd); os.close(fd)" "$(dirname %[1]s)" || perl -e 'open(F, $ARGV[0]) or exit 1; F->sync()' "$(dirname %[1]s)")`, q, tmp, mode, check)
}

// uploadTempPath returns a per-call unique sibling of path for UploadCtx's
// temp file, which exists only during the upload (renamed on success,
// removed on failure): at most one per in-flight upload.
func uploadTempPath(path string) (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("upload temp for %s: %w", textbound.DisplayPath(path), err)
	}
	return path + ".sortie-upload-" + hex.EncodeToString(b[:]), nil
}

// sha256Cmd hashes a remote file with GNU sha256sum (Linux) or, where absent, BSD
// shasum -a 256 (stock macOS, which has no sha256sum). It reads stdin: given a name holding a
// backslash, both put one before the digest.
func sha256Cmd(path string) string {
	return "if command -v sha256sum >/dev/null; then sha256sum; else shasum -a 256; fi < " + remote.Path(path)
}

// UploadVerifiedCtx uploads a local file and checks its SHA-256 on the machine, bounded by ctx.
func (v *VM) UploadVerifiedCtx(ctx context.Context, local, dst string, mode os.FileMode, sum string) error {
	f, err := os.Open(local)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := v.UploadCtx(ctx, dst, mode, f); err != nil {
		return err
	}
	got, err := v.LongOutputCtx(ctx, sha256Cmd(dst))
	if err != nil {
		return err
	}
	if fields := strings.Fields(got); len(fields) == 0 || fields[0] != sum {
		return fmt.Errorf("upload %s: checksum mismatch on the machine", textbound.DisplayPath(dst))
	}
	return nil
}

// ErrLost means the connection dropped while an interactive command ran; reconnecting may resume.
var ErrLost = errors.New("connection to the VM lost")

// hasBadTermChars rejects invalid UTF-8, controls/format runes, or Unicode whitespace.
func hasBadTermChars(s string) bool {
	return !utf8.ValidString(s) || textbound.HasControl(s) || strings.ContainsFunc(s, unicode.IsSpace)
}

// terminalSize returns the width and height of the terminal on in, else on out (a Windows console
// reports them on its output handle only), else 80 by 24.
func terminalSize(in, out *os.File) (w, h int) {
	for _, f := range []*os.File{in, out} {
		if w, h, err := term.GetSize(int(f.Fd())); err == nil {
			return w, h
		}
	}
	return 80, 24
}

// Interactive runs cmd on a raw-mode remote PTY forwarding resizes. Returns
// nil on exit 0 (including tmux detach), *ssh.ExitError on nonzero exit,
// wrapped ctx.Err() on cancel (closes v), or ErrLost on drop.
func (v *VM) Interactive(ctx context.Context, cmd string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return errors.New("stdin is not a terminal")
	}
	// Before NewSession and RequestPty, which wait for the peer.
	stop := context.AfterFunc(ctx, func() { v.Close() })
	defer stop()
	s, err := v.ssh.NewSession()
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return errors.Join(err, cerr)
		}
		if refused(err) {
			return err
		}
		return fmt.Errorf("%w: %w", ErrLost, err)
	}
	defer s.Close()
	winch, stopWinch := winchSignal() // before the size is read, or a resize during the setup is lost
	defer stopWinch()
	w, h := terminalSize(os.Stdin, os.Stdout)
	// Trim padding (BOM, Unicode spaces included); a TERM still not a
	// terminfo name would fail the pty request with a cryptic remote
	// error, so use the documented default.
	termName := textbound.TrimEnvToken(os.Getenv("TERM"))
	if termName == "" || hasBadTermChars(termName) {
		termName = "xterm-256color"
	}
	if err := s.RequestPty(termName, h, w, ssh.TerminalModes{ssh.ECHO: 1}); err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return errors.Join(err, cerr)
		}
		if refused(err) {
			return err
		}
		return fmt.Errorf("%w: %w", ErrLost, err)
	}
	old, err := term.MakeRaw(fd)
	if err != nil {
		return err
	}
	defer term.Restore(fd, old) // nothing useful to do if restoring fails at exit
	defer rawOutput(os.Stdout)()
	done := make(chan struct{})
	// Join the resize goroutine before the deferred s.Close/term.Restore,
	// or it could call s.WindowChange on a closed session or race the next
	// Interactive's raw-mode window across Attach's reconnect loop.
	winchDone := make(chan struct{})
	defer func() { close(done); <-winchDone }()
	go func() {
		defer close(winchDone)
		for {
			select {
			case <-done:
				return
			case <-winch:
				if w, h, err := term.GetSize(fd); err == nil {
					_ = s.WindowChange(h, w) // a failed resize keeps the old size; not worth aborting for
				}
			}
		}
	}()
	ended := make(chan struct{})
	s.Stdin, s.Stdout, s.Stderr = terminalInput().reader(ended), os.Stdout, os.Stderr
	err = runSession(s, cmd)
	close(ended)
	if cerr := ctx.Err(); cerr != nil {
		if err != nil {
			return errors.Join(err, cerr)
		}
		return cerr
	}
	var exit *ssh.ExitError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &exit):
		return exit // remote command ended nonzero; preserve its status for the caller
	case errors.Is(err, errRefused):
		return err
	default:
		return fmt.Errorf("%w: %w", ErrLost, err)
	}
}

// Session runs one command, wired to in, unless that is nil, and out. The end of ctx ends the session and leaves
// the connection to others. The command does not wait for a Read of in, which may outlive it.
type Session func(ctx context.Context, cmd string, in io.Reader, out io.Writer) error

// OpenTerminal opens a session with an 80 by 24 PTY, whose error output goes to out too. The PTY is requested
// without waiting for the answer, which saves a round trip, so the command has to check for one.
func (v *VM) OpenTerminal(ctx context.Context) (Session, error) { return v.openShared(ctx, true) }

// OpenSession opens a session without a PTY, whose error output is dropped.
func (v *VM) OpenSession(ctx context.Context) (Session, error) { return v.openShared(ctx, false) }

// openShared fails at once if the machine allows no other session on the connection. The end of ctx closes the
// connection, but only until openShared returns.
func (v *VM) openShared(ctx context.Context, terminal bool) (Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { v.Close() })
	s, err := v.ssh.NewSession()
	stop()
	if err != nil {
		return nil, errors.Join(err, ctx.Err())
	}
	v.sessions.Add(1)
	return func(ctx context.Context, cmd string, in io.Reader, out io.Writer) error {
		defer v.sessions.Add(-1)
		defer s.Close()
		gate := &writeGate{failed: make(chan struct{})} // the two copies must not write out at once
		s.Stdout = gate.wrap(out)
		if terminal {
			s.Stderr = s.Stdout
			pty := struct { // RFC 4254, 6.2
				Term                string
				Cols, Rows          uint32
				WidthPix, HeightPix uint32
				Modes               string
			}{Term: "xterm-256color", Cols: 80, Rows: 24, Modes: "\x00"}
			if _, err := s.SendRequest("pty-req", false, ssh.Marshal(pty)); err != nil {
				return err
			}
		}
		if in != nil {
			stdin, err := s.StdinPipe() // Wait would wait for s.Stdin
			if err != nil {
				return err
			}
			go func() {
				_, _ = io.Copy(stdin, in)
				_ = stdin.Close()
			}()
		}
		done := make(chan error, 1)
		go func() { done <- runSession(s, cmd) }()
		select {
		case err := <-done:
			if err == nil {
				err = gate.failure()
			}
			return err
		case <-gate.failed: // the copy stopped, which leaves the command waiting
			return gate.err
		case <-ctx.Done(): // a command that ignores the hangup would keep Wait from returning
			gate.stop(ctx.Err())
			return ctx.Err()
		}
	}, nil
}

// attachWait pauses one second between reconnect attempts, on DialSleep
// when set, else the real timer. DialRetry's Sleep does not apply: this
// loop has no retry policy.
func attachWait(ctx context.Context) error {
	if sleepFn := dialSleepFn(); sleepFn != nil {
		return sleepFn(ctx, time.Second)
	}
	return retry.Sleep(ctx, time.Second)
}

// Attach runs cmd interactively, reconnecting while the connection keeps dropping, so a flaky network
// behaves like a slow one. reconnecting is called before each new attempt. A nonzero remote exit
// (*ssh.ExitError from Interactive) is returned as-is, not retried: the command ended.
func Attach(ctx context.Context, s Conn, cmd string, reconnecting func(err error)) error {
	for {
		v, err := Dial(ctx, s)
		if err != nil {
			return err
		}
		err = v.Interactive(ctx, cmd)
		v.Close()
		if _, ok := errors.AsType[*ssh.ExitError](err); ok {
			return err
		}
		if !errors.Is(err, ErrLost) {
			return err
		}
		reconnecting(err)
		if werr := attachWait(ctx); werr != nil {
			if ctx.Err() != nil {
				return errors.Join(err, ctx.Err())
			}
			return errors.Join(err, werr)
		}
	}
}

func (v *VM) DialLoopback(ctx context.Context, addr string) (net.Conn, error) {
	return v.ssh.DialContext(ctx, "tcp", addr)
}

func (v *VM) Wait() { _ = v.ssh.Wait() }

// maxStreamReplyBytes caps one Stream.Call reply (including its marker line).
const maxStreamReplyBytes = 1 << 20

// StreamExitError reports a nonzero exit status from one Stream.Call while the
// stream itself stays synchronized for subsequent calls.
type StreamExitError struct{ Code int }

func (e *StreamExitError) Error() string {
	return fmt.Sprintf("stream command exited with status %d", e.Code)
}

// Stream runs a single shell loop over one SSH session channel so repeated
// probes avoid opening a new channel or connection per tick.
type Stream struct {
	v      *VM
	s      *ssh.Session
	stdin  io.WriteCloser
	stdout *bufio.Reader
	marker string
	done   chan struct{}
	closed atomic.Bool
}

// OpenStream starts a POSIX sh loop that executes body once per line written
// to stdin (reading from /dev/null inside body) and terminates each reply with
// a random in-band marker and exit status. setup runs once before the loop.
// body must not call shell exit, which would terminate the loop.
func (v *VM) OpenStream(ctx context.Context, setup, body string) (*Stream, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var mb [16]byte
	if _, err := rand.Read(mb[:]); err != nil {
		return nil, fmt.Errorf("stream marker: %w", err)
	}
	marker := "__sortie_eom_" + hex.EncodeToString(mb[:]) + "__"
	var script strings.Builder
	if setup != "" {
		script.WriteString(setup)
		script.WriteByte('\n')
	}
	script.WriteString("while IFS= read -r _sortie_req; do\n{\n")
	script.WriteString(body)
	script.WriteString("\n} </dev/null\nprintf '\\n")
	script.WriteString(marker)
	script.WriteString(" %d\\n' \"$?\"\ndone")
	cmd := "sh -c " + remote.Quote(script.String())

	s, stdin, stdout, done, err := v.openStdio(ctx, cmd)
	if err != nil {
		return nil, err
	}
	return &Stream{
		v:      v,
		s:      s,
		stdin:  stdin,
		stdout: bufio.NewReader(stdout),
		marker: marker,
		done:   done,
	}, nil
}

func (v *VM) openStdio(ctx context.Context, cmd string) (*ssh.Session, io.WriteCloser, io.Reader, chan struct{}, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, nil, nil, err
	}
	s, err := v.openSession(ctx)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	stdin, err := s.StdinPipe()
	if err != nil {
		_ = s.Close()
		v.sessions.Add(-1)
		return nil, nil, nil, nil, err
	}
	stdout, err := s.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		_ = s.Close()
		v.sessions.Add(-1)
		return nil, nil, nil, nil, err
	}
	s.Stderr = io.Discard
	stop := context.AfterFunc(ctx, func() { v.Close() })
	err = s.Start(cmd)
	stop()
	if err != nil {
		_ = stdin.Close()
		_ = s.Close()
		v.sessions.Add(-1)
		if refused(err) {
			return nil, nil, nil, nil, errors.Join(errRefused, ctx.Err())
		}
		return nil, nil, nil, nil, errors.Join(err, ctx.Err())
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer v.sessions.Add(-1)
		_ = s.Wait()
	}()
	return s, stdin, stdout, done, nil
}

func closeStdio(stdin io.WriteCloser, s *ssh.Session, done, vmDone <-chan struct{}) {
	_ = stdin.Close()
	if waitStreamDone(done, vmDone, 100*time.Millisecond) {
		return
	}
	_ = s.Close()
	waitStreamDone(done, vmDone, 500*time.Millisecond)
}

// Call sends one request line (no CR/LF) and returns the command output with
// the framing separator and one trailing LF/CRLF trimmed (matching
// LongOutputCtx). Nonzero body exit returns *StreamExitError and keeps the
// stream reusable. Cancelling ctx closes the stream and underlying VM.
func (st *Stream) Call(ctx context.Context, req string) (string, error) {
	if strings.ContainsAny(req, "\r\n") {
		return "", errors.New("stream request contains newline")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if st.closed.Load() {
		return "", errors.New("stream closed")
	}
	stop := context.AfterFunc(ctx, func() {
		st.closed.Store(true)
		_ = st.s.Close()
		st.v.Close()
	})
	defer stop()

	if _, err := io.WriteString(st.stdin, req+"\n"); err != nil {
		st.Close()
		if cerr := ctx.Err(); cerr != nil {
			return "", errors.Join(err, cerr)
		}
		return "", err
	}

	prefix := []byte(st.marker + " ")
	rem := maxStreamReplyBytes
	var out strings.Builder
	for {
		line, err := readBoundedLine(st.stdout, &rem)
		if err != nil {
			st.Close()
			if cerr := ctx.Err(); cerr != nil {
				return "", errors.Join(err, cerr)
			}
			return "", err
		}
		if bytes.HasPrefix(line, prefix) {
			trimmed := bytes.TrimSuffix(bytes.TrimSuffix(line[len(prefix):], []byte("\n")), []byte("\r"))
			code, err := strconv.Atoi(string(trimmed))
			if err != nil {
				st.Close()
				return "", fmt.Errorf("stream exit status: %w", err)
			}
			body := strings.TrimSuffix(out.String(), "\n")
			body = strings.TrimSuffix(body, "\n")
			body = strings.TrimSuffix(body, "\r")
			if code != 0 {
				return body, &StreamExitError{Code: code}
			}
			return body, nil
		}
		out.Write(line)
	}
}

// Close ends the stream without closing the underlying VM.
func (st *Stream) Close() {
	if !st.closed.CompareAndSwap(false, true) {
		return
	}
	closeStdio(st.stdin, st.s, st.done, st.v.done)
}

func waitStreamDone(done, vmDone <-chan struct{}, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-done:
		return true
	case <-vmDone:
		return true
	case <-t.C:
		return false
	}
}

func readBoundedLine(r *bufio.Reader, rem *int) ([]byte, error) {
	var line []byte
	for {
		frag, err := r.ReadSlice('\n')
		if len(frag) > *rem {
			return nil, fmt.Errorf("stream reply exceeds %d byte limit", maxStreamReplyBytes)
		}
		*rem -= len(frag)
		if err == nil {
			if len(line) == 0 {
				return frag, nil
			}
			return append(line, frag...), nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			line = append(line, frag...)
			continue
		}
		return nil, err
	}
}

// OpenStdio starts cmd on a session channel with stdin/stdout pipes and stderr
// discarded. closeFn ends the channel without closing the underlying VM.
func (v *VM) OpenStdio(ctx context.Context, cmd string) (io.WriteCloser, io.Reader, func(), error) {
	s, stdin, stdout, done, err := v.openStdio(ctx, cmd)
	if err != nil {
		return nil, nil, nil, err
	}
	var once sync.Once
	closeFn := func() {
		once.Do(func() { closeStdio(stdin, s, done, v.done) })
	}
	return stdin, stdout, closeFn, nil
}
