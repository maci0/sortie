package backend

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/maci0/sortie/internal/execctx"
	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
)

const (
	providerProtocolVersion = 1
	providerBinPrefix       = "sortie-provider-"
	maxProviderLineBytes    = 64 << 10
	maxProviderStdoutBytes  = 1 << 20
	maxProviderStderrBytes  = 256 << 10 // logged; the rest is discarded
	maxProviderHandleBytes  = 256
	providerWaitDelay       = 5 * time.Second
)

// providerReleaseLimit bounds one release call; a retry is safe, since release is idempotent. A var
// so tests can shrink it.
var providerReleaseLimit = 10 * time.Minute

// ProviderBinary returns the executable name on PATH for external provider name.
func ProviderBinary(name string) string { return providerBinPrefix + name }

// ParseProviderOpts parses repeatable KEY=VALUE flags for --backend=provider.
func ParseProviderOpts(pairs []string) (map[string][]string, error) {
	if len(pairs) == 0 {
		return nil, nil
	}
	opts := make(map[string][]string, len(pairs))
	for _, pair := range pairs {
		key, val, ok := strings.Cut(pair, "=")
		if !ok || key == "" {
			return nil, fmt.Errorf("--provider-opt must be KEY=VALUE")
		}
		if textbound.HasControl(key) || textbound.HasControl(val) || !utf8.ValidString(key) || !utf8.ValidString(val) {
			return nil, fmt.Errorf("--provider-opt contains invalid characters")
		}
		if strings.IndexFunc(key, unicode.IsSpace) >= 0 {
			return nil, fmt.Errorf("--provider-opt key must not contain whitespace")
		}
		opts[key] = append(opts[key], val)
	}
	return opts, nil
}

// EncodeProviderOpts serializes parsed provider options for backend.Factory's opts map.
func EncodeProviderOpts(opts map[string][]string) (string, error) {
	if len(opts) == 0 {
		return "", nil
	}
	b, err := json.Marshal(opts)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func decodeProviderOpts(raw string) (map[string][]string, error) {
	if raw == "" {
		return nil, nil
	}
	var opts map[string][]string
	if err := json.Unmarshal([]byte(raw), &opts); err != nil {
		return nil, fmt.Errorf("invalid provider options: %w", err)
	}
	return opts, nil
}

type providerBackend struct {
	name string
	opts map[string][]string
}

func init() {
	Register("provider", func(opts map[string]string) (Backend, error) {
		name := opts["provider"]
		if name == "" {
			return nil, fmt.Errorf("the provider backend needs --provider=NAME (or $SORTIE_PROVIDER)")
		}
		if !session.ValidProviderName(name) {
			return nil, fmt.Errorf("--provider: bad provider name %q (lowercase ASCII letters, digits, hyphens)", textbound.SingleLine(name))
		}
		popts, err := decodeProviderOpts(opts["provider_opts"])
		if err != nil {
			return nil, err
		}
		return providerBackend{name: name, opts: popts}, nil
	})
}

func (providerBackend) Cloud() bool { return false }

func (providerBackend) Workdir() string { return remote.SessionDir + "/{repo}" }

type providerProvisionReq struct {
	Protocol  int                 `json:"protocol"`
	SessionID string              `json:"session_id"`
	PubKey    string              `json:"pubkey"`
	Options   map[string][]string `json:"options,omitempty"`
}

type providerProvisionMsg struct {
	Handle  string `json:"handle"`
	Addr    string `json:"addr"`
	User    string `json:"user"`
	HostKey string `json:"host_key"`
}

type providerStatusResp struct {
	Status string `json:"status"`
	Detail string `json:"detail"`
}

func (b providerBackend) lookPath() (string, error) {
	bin := ProviderBinary(b.name)
	p, err := exec.LookPath(bin)
	if err != nil {
		return "", fmt.Errorf("%s not found on PATH: %w", bin, err)
	}
	return p, nil
}

// Provision runs `sortie-provider-<name> provision` (JSON stdin, NDJSON stdout),
// persisting early handle lines for rollback. No-op if handle and addr are
// already recorded; replays without addr reuse session_id so the plugin returns
// the existing machine.
func (b providerBackend) Provision(ctx context.Context, s *session.Session, env Env) error {
	if s.Agent != "" && s.Addr != "" {
		return nil
	}
	binPath, err := b.lookPath()
	if err != nil {
		return &ProvisionNotStarted{Err: err}
	}
	reqBytes, err := json.Marshal(providerProvisionReq{
		Protocol:  providerProtocolVersion,
		SessionID: s.ID,
		PubKey:    env.PubKey,
		Options:   b.opts,
	})
	if err != nil {
		return &ProvisionNotStarted{Err: fmt.Errorf("%s provision: encode request: %w", ProviderBinary(b.name), err)}
	}
	reqBytes = append(reqBytes, '\n')

	cmd := execctx.Command(ctx, binPath, "provision")
	cmd.Stdin = bytes.NewReader(reqBytes)
	cmd.WaitDelay = providerWaitDelay
	var (
		gotHandle  string
		gotAddr    string
		gotUser    string
		gotHostKey string
	)
	report := func(line string) error {
		if line = strings.TrimSpace(line); line == "" {
			return nil
		}
		var msg providerProvisionMsg
		// A mistyped field fails the decode but leaves the others set, the handle included.
		jsonErr := json.Unmarshal([]byte(line), &msg)
		if msg.Handle != "" {
			if !validProviderHandle(msg.Handle) {
				return errors.New("invalid machine handle")
			}
			if gotHandle != "" && gotHandle != msg.Handle {
				return errors.New("conflicting handles reported")
			}
			if gotHandle == "" {
				gotHandle = msg.Handle
				s.Provider = b.name
				s.Agent = gotHandle
				if env.Persist != nil {
					if perr := env.Persist(s); perr != nil {
						return fmt.Errorf("persist handle: %w", perr)
					}
				}
			}
		}
		if jsonErr != nil {
			return fmt.Errorf("invalid JSON response: %w", jsonErr)
		}
		if msg.HostKey != "" {
			if !session.ValidHostKey(msg.HostKey) {
				return errors.New("invalid host_key")
			}
			if gotHostKey != "" && gotHostKey != msg.HostKey {
				return errors.New("conflicting host_key reported")
			}
			gotHostKey = msg.HostKey
		}
		if msg.Addr != "" {
			user, addr, herr := parseProviderAddr(msg.User, msg.Addr)
			if herr != nil {
				return herr
			}
			if gotAddr != "" && (gotAddr != addr || gotUser != user) {
				return errors.New("conflicting addr reported")
			}
			gotAddr = addr
			gotUser = user
		}
		return nil
	}
	// The first protocol error fails the launch, but later lines are still read: rollback needs the
	// handle to release the machine.
	var reportErr error
	stdout := &lineWriter{limit: maxProviderStdoutBytes, line: func(line string) error {
		if err := report(line); reportErr == nil {
			reportErr = err
		}
		return nil
	}}
	stderr := &providerStderr{name: b.name, log: env.Log}
	errLines := &lineWriter{line: stderr.add}
	cmd.Stdout, cmd.Stderr = stdout, errLines
	// Start and Wait, not Run: only a failed start proves the provider created nothing.
	if err := cmd.Start(); err != nil {
		return &ProvisionNotStarted{Err: fmt.Errorf("%s provision: start: %w", ProviderBinary(b.name), err)}
	}
	waitErr := withCtx(ctx, providerWait(cmd.Wait()))
	_ = errLines.flush()
	flushErr := stdout.flush()
	parseErr := cmp.Or(reportErr, flushErr)
	if parseErr != nil {
		parseErr = fmt.Errorf("%s provision: %w", ProviderBinary(b.name), parseErr)
	}
	if waitErr != nil {
		// Keep a protocol violation beside the exit status: "exit status 1"
		// alone hides that the plugin's stdout broke the contract.
		msg := stderr.last
		switch {
		case msg != "" && parseErr != nil:
			return fmt.Errorf("%s provision failed: %s (%w); %w", ProviderBinary(b.name), msg, waitErr, parseErr)
		case msg != "":
			return fmt.Errorf("%s provision failed: %s (%w)", ProviderBinary(b.name), msg, waitErr)
		case parseErr != nil:
			return fmt.Errorf("%s provision failed: %w; %w", ProviderBinary(b.name), waitErr, parseErr)
		}
		return fmt.Errorf("%s provision failed: %w", ProviderBinary(b.name), waitErr)
	}
	if parseErr != nil {
		return parseErr
	}
	if gotHandle == "" {
		return fmt.Errorf("%s provision: response omitted handle", ProviderBinary(b.name))
	}
	if gotAddr == "" {
		return fmt.Errorf("%s provision: response omitted addr", ProviderBinary(b.name))
	}
	s.Provider = b.name
	s.Agent = gotHandle
	s.Transport = session.TransportSSH
	s.Addr = gotAddr
	s.User = gotUser
	s.HostKey = gotHostKey
	return nil
}

func (b providerBackend) Status(ctx context.Context, s *session.Session) Status {
	st, _ := b.StatusErr(ctx, s)
	return st
}

func (b providerBackend) StatusErr(ctx context.Context, s *session.Session) (Status, error) {
	if s.Agent == "" {
		return Stopped, nil
	}
	binPath, err := b.lookPath()
	if err != nil {
		return Unknown, err
	}
	cmd := execctx.Command(ctx, binPath, "status", s.Agent)
	cmd.WaitDelay = providerWaitDelay
	var outBuf bytes.Buffer
	outW := textbound.NewBoundedWriter(&outBuf, maxProviderLineBytes)
	cmd.Stdout = outW
	if msg, err := runProvider(ctx, cmd); err != nil {
		if msg != "" {
			return Unknown, fmt.Errorf("%s status: %s (%w)", ProviderBinary(b.name), msg, err)
		}
		return Unknown, fmt.Errorf("%s status: %w", ProviderBinary(b.name), err)
	}
	if err := outW.Err(); err != nil {
		return Unknown, fmt.Errorf("%s status: stdout exceeded limit: %w", ProviderBinary(b.name), err)
	}
	var resp providerStatusResp
	if err := json.Unmarshal(bytes.TrimSpace(outBuf.Bytes()), &resp); err != nil {
		return Unknown, fmt.Errorf("%s status: invalid JSON: %w", ProviderBinary(b.name), err)
	}
	st := Status(resp.Status)
	if !st.Valid() {
		return Unknown, fmt.Errorf("%s status: unrecognized status %q", ProviderBinary(b.name), textbound.SingleLine(resp.Status))
	}
	if st == Unknown && resp.Detail != "" {
		return Unknown, errors.New(textbound.SingleLine(textbound.RedactHome(resp.Detail)))
	}
	return st, nil
}

func (b providerBackend) Release(ctx context.Context, s *session.Session) error {
	if s.Agent == "" {
		return nil
	}
	binPath, err := b.lookPath()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, providerReleaseLimit)
	defer cancel()
	cmd := execctx.Command(ctx, binPath, "release", s.Agent)
	cmd.WaitDelay = providerWaitDelay
	if msg, err := runProvider(ctx, cmd); err != nil {
		if msg != "" {
			return fmt.Errorf("%s release: %s (%w)", ProviderBinary(b.name), msg, err)
		}
		return fmt.Errorf("%s release: %w", ProviderBinary(b.name), err)
	}
	return nil
}

func parseProviderAddr(user, addr string) (string, string, error) {
	if strings.Contains(addr, "@") {
		return "", "", fmt.Errorf("bad addr: must not include user@")
	}
	if strings.Contains(user, "@") {
		return "", "", fmt.Errorf("bad user name")
	}
	spec := addr
	if user != "" {
		spec = user + "@" + addr
	}
	return parseHost(spec)
}

func validProviderHandle(h string) bool {
	if h == "" || len(h) > maxProviderHandleBytes || !utf8.ValidString(h) || textbound.HasControl(h) {
		return false
	}
	if strings.HasPrefix(h, "-") || strings.ContainsAny(h, " /@;") || strings.IndexFunc(h, unicode.IsSpace) >= 0 {
		return false
	}
	return !textbound.HasVariationSelector(h)
}

// lineWriter hands complete lines to line. It never fails a write, so the provider never blocks or
// dies on a full or closed pipe: after an error or past limit it discards the rest.
type lineWriter struct {
	line  func(string) error
	limit int // total bytes; zero is unlimited, with overlong lines split
	total int
	buf   []byte
	err   error
}

func (w *lineWriter) Write(p []byte) (int, error) {
	n := len(p)
	w.total += n
	for w.err == nil && len(p) > 0 {
		end := bytes.IndexByte(p, '\n')
		part, rest := p, []byte(nil)
		if end >= 0 {
			part, rest = p[:end], p[end+1:]
		}
		if room := maxProviderLineBytes - len(w.buf); len(part) > room {
			if w.limit > 0 {
				w.err = fmt.Errorf("line exceeds %d bytes", maxProviderLineBytes)
				break
			}
			part, rest, end = part[:room], p[room:], room
		}
		w.buf = append(w.buf, part...)
		if end >= 0 {
			w.err = w.line(string(w.buf))
			w.buf = w.buf[:0]
		}
		p = rest
	}
	if w.err == nil && w.limit > 0 && w.total > w.limit {
		w.err = fmt.Errorf("stdout exceeded %d bytes", w.limit)
	}
	return n, nil
}

// flush handles an unterminated last line and returns the first error.
func (w *lineWriter) flush() error {
	if w.err == nil && len(w.buf) > 0 {
		w.err = w.line(string(w.buf))
		w.buf = nil
	}
	return w.err
}

// providerStderr logs a provider's lines, up to a cap, and keeps the last one for errors.
type providerStderr struct {
	name   string
	log    io.Writer
	logged int
	last   string
}

func (e *providerStderr) add(line string) error {
	line = strings.TrimSpace(line) // a CR LF end too: SingleLine would show the CR as U+FFFD
	clean := textbound.SingleLine(textbound.RedactHome(line))
	if clean == "" {
		return nil
	}
	e.last = textbound.TruncateBytes([]byte(clean), 240)
	if e.log != nil && e.logged < maxProviderStderrBytes {
		e.logged += len(line)
		if e.logged <= maxProviderStderrBytes {
			fmt.Fprintf(e.log, "==> %s: %s\n", e.name, clean)
		}
	}
	return nil
}

// runProvider runs cmd and returns the last line of its stderr with its error.
func runProvider(ctx context.Context, cmd *exec.Cmd) (string, error) {
	e := &providerStderr{}
	w := &lineWriter{line: e.add}
	cmd.Stderr = w
	err := withCtx(ctx, providerWait(cmd.Run()))
	_ = w.flush()
	return e.last, err
}

// providerWait accepts a provider that exited 0 but left a child (a VM, a tunnel) holding its pipes.
func providerWait(err error) error {
	if errors.Is(err, exec.ErrWaitDelay) {
		return nil
	}
	return err
}
