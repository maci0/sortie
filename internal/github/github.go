// Package github talks to the GitHub REST API: release downloads and repo deploy keys.
package github

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	neturl "net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/maci0/sortie/internal/execctx"
	"github.com/maci0/sortie/internal/httpguard"
	"github.com/maci0/sortie/internal/retry"
	"github.com/maci0/sortie/internal/stall"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/version"
)

// Tests override apiBase to use a local server.
var apiBase = "https://api.github.com"

// defaultHTTPClient is shared by New and the zero-value fallbacks, so one
// Transport pools connections for every API call and release download.
// apiClient and assetClient copy it before setting CheckRedirect; never mutate it.
// After a network change an HTTP/2 connection never answers and stays in the pool, so an unanswered ping
// closes it, sooner than assetStall ends the download that waits on it.
var defaultHTTPClient = &http.Client{Timeout: httpTimeout, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, MaxIdleConns: 4, MaxIdleConnsPerHost: 2, IdleConnTimeout: 90 * time.Second,
	DialContext: (&net.Dialer{Timeout: connectTimeout}).DialContext, TLSHandshakeTimeout: connectTimeout, ForceAttemptHTTP2: true,
	HTTP2: &http.HTTP2Config{SendPingTimeout: 20 * time.Second, PingTimeout: 20 * time.Second}}}

const (
	// HostKey pins github.com's ed25519 SSH host key for the VM's deploy-key alias.
	HostKey = "github.com ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
	// maxAssetBytes caps one release download; the binaries are tens of MB.
	maxAssetBytes = 512 << 20
	// maxSumsBytes caps a checksums file (one short line per asset).
	maxSumsBytes = 16 << 20
	// assetStall bounds a release download without progress, never the whole download.
	assetStall = time.Minute
	// httpTimeout bounds one whole API call.
	httpTimeout = 5 * time.Minute
	// connectTimeout bounds the TCP connection and the TLS handshake, each. The system gives up on a
	// network that drops packets only after two minutes.
	connectTimeout = 30 * time.Second
	// limitWait is the least GitHub's docs ask for after a secondary rate limit without Retry-After, and
	// the most a call waits for one retry.
	limitWait = time.Minute
	// tokenTimeout bounds the local `gh auth token` call.
	tokenTimeout = 30 * time.Second
)

// TokenCtx reads GH_TOKEN or GITHUB_TOKEN, else asks the gh CLI (its token
// lives in the system keyring, out of API reach) for its github.com login:
// gh's default host can be an Enterprise server, whose token must not reach
// api.github.com. Bounded by ctx.
func TokenCtx(ctx context.Context) (string, error) {
	for _, k := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
		if v := textbound.TrimEnvToken(os.Getenv(k)); v != "" {
			return v, nil
		}
	}
	ctx, cancel := context.WithTimeout(ctx, tokenTimeout)
	defer cancel()
	var outBuf bytes.Buffer
	tokenW := textbound.NewBoundedWriter(&outBuf, 64<<10)
	tc := execctx.Command(ctx, "gh", "auth", "token", "--hostname", "github.com")
	tc.Stdout = tokenW
	err := tc.Run()
	out := outBuf.Bytes()
	if err == nil {
		err = tokenW.Err()
	}
	if err != nil {
		return "", fmt.Errorf("no GitHub token: set GH_TOKEN or run gh auth login (gh auth token: %w)", err)
	}
	// TrimEnvToken like the env branch, not TrimSpace: a BOM/format prefix
	// would reach the Authorization header and fail as a cryptic 401.
	tok := textbound.TrimEnvToken(string(out))
	if tok == "" {
		return "", errors.New("no GitHub token: set GH_TOKEN or run gh auth login")
	}
	return tok, nil
}

// Client is an authenticated GitHub API client.
type Client struct {
	token string
	http  *http.Client
	// retryPolicy replaces the whole backoff policy in tests (e.g. a
	// millisecond Base or one attempt); nil uses retry.Network.
	retryPolicy *retry.Policy
	// trustedHosts overrides the download allowlist; tests only.
	trustedHosts map[string]bool
	// allowLoopback permits http loopback download URLs (httptest servers).
	// Tests only, so a spoofed release cannot bounce downloads to a
	// local/metadata endpoint.
	allowLoopback bool
	// now is the clock for HTTP-date Retry-After parsing; nil uses time.Now.
	// A simulator fixes it (cli.App.Now) for reproducible waits.
	now func() time.Time
	// sleep waits between retries; nil uses retry's real timer. A simulator
	// sets it (cli.App.Sleep) to step virtual time, so attempts replay
	// byte-for-byte regardless of host speed.
	sleep func(ctx context.Context, d time.Duration) error
}

// safeParsedDownloadURL requires https on a trusted host, so a hostile API
// response cannot point the client at an internal or http endpoint.
func safeParsedDownloadURL(u *neturl.URL) error {
	if u.Scheme != "https" {
		return fmt.Errorf("refusing non-https download URL")
	}
	switch u.Hostname() {
	case "github.com", "api.github.com", "objects.githubusercontent.com", "githubusercontent.com":
	default:
		if !strings.HasSuffix(u.Hostname(), ".githubusercontent.com") {
			return fmt.Errorf("refusing download from untrusted host %q", u.Hostname())
		}
	}
	return nil
}

// New returns a client for token; an empty token makes anonymous calls (rate-limited to 60 an hour).
func New(token string) *Client {
	return &Client{token: token, http: defaultHTTPClient}
}

// WithNow sets the clock for HTTP-date Retry-After parsing (nil keeps
// time.Now) and returns c. Production passes cli.App.Now so a simulated
// run derives every wait from the one seeded instant.
func (c *Client) WithNow(now func() time.Time) *Client {
	c.now = now
	return c
}

func (c *Client) nowTime() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// WithSleep sets the retry wait (nil keeps retry's real timer) and returns
// c. Production passes cli.App.Sleep so a simulated run steps backoff on
// virtual time.
func (c *Client) WithSleep(sleep func(ctx context.Context, d time.Duration) error) *Client {
	c.sleep = sleep
	return c
}

// policy returns the client's retry policy with its sleep applied. A
// test-set retryPolicy wins wholesale but takes the client's sleep if it
// has none.
func (c *Client) policy() retry.Policy {
	if c.retryPolicy != nil {
		p := *c.retryPolicy
		if p.Sleep == nil {
			p.Sleep = c.sleep
		}
		return p
	}
	p := retry.Network
	p.Max = limitWait // the shared cap would cut short the wait GitHub asks for
	p.Sleep = c.sleep
	return p
}

// transient identifies retryable HTTP statuses.
func transient(code int) bool {
	return code == http.StatusTooManyRequests || code >= 500
}

// rateLimited reports a 403 that only asks to wait.
func rateLimited(resp *http.Response, body string) bool {
	return resp.StatusCode == http.StatusForbidden &&
		(resp.Header.Get("Retry-After") != "" || resp.Header.Get("X-RateLimit-Remaining") == "0" || secondaryLimit(body))
}

// secondaryLimit reports the limit GitHub may name only in the message, without a header.
func secondaryLimit(body string) bool {
	return strings.Contains(strings.ToLower(body), "secondary rate limit")
}

// statusError is a non-2xx response. Callers match Code via errors.As, not
// the status text, whose wording is the peer's.
type statusError struct {
	Method string
	Path   string
	Code   int
	Status string // e.g. "404 Not Found"
	Body   string // trimmed response body, already capped by the caller
	// Retryable marks a status a later call may not get: transient, or a rate-limit 403.
	Retryable bool
	limited   bool // refused by a rate limit, without any effect
	// Err records the body read/drain failure that cut the snippet short.
	Err error
}

func (e *statusError) Unwrap() error { return e.Err }

func (e *statusError) Error() string {
	if e.Body != "" {
		return fmt.Sprintf("GitHub %s %s: %s: %s", e.Method, e.Path, e.Status, e.Body)
	}
	return fmt.Sprintf("GitHub %s %s: %s", e.Method, e.Path, e.Status)
}

func (c *Client) api(ctx context.Context, method, path string, body, out any) error {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return err
		}
	}
	// Only GET/HEAD retry: retrying POST /keys after a lost response would
	// create a second key whose ID is never recorded or deleted (create-once
	// callers reconcile by listing first). Exception: DELETE /keys/{id} is
	// idempotent (a rerun gets 404, which DeleteDeployKey maps to success),
	// so it retries instead of stranding rm/rollback on one 503.
	// A rate limit refuses the request before it takes effect, so there every method retries.
	once := method != http.MethodGet && method != http.MethodHead && !retrySafeDelete(method, path)
	return retry.Do(ctx, c.policy(), func() (err error) {
		limited := false
		defer func() {
			if once && !limited && !retry.IsPermanent(err) {
				err = retry.Permanent(err)
			}
		}()
		// Fresh reader per attempt: a retry must not resend a drained body.
		req, err := http.NewRequestWithContext(ctx, method, apiBase+path, bytes.NewReader(payload))
		if err != nil {
			return retry.Permanent(err)
		}
		if c.token != "" {
			req.Header.Set("Authorization", "Bearer "+c.token)
		}
		req.Header.Set("Accept", "application/vnd.github+json")
		// Pin the REST version so a server-side change cannot break a released binary.
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		var blocked atomic.Bool
		hc := c.apiClient(&blocked)
		resp, err := hc.Do(req)
		if err != nil {
			if blocked.Load() {
				return retry.Permanent(err)
			}
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			body, rerr := textbound.StatusSnippet(resp.Body)
			limited = resp.StatusCode == http.StatusTooManyRequests || rateLimited(resp, body)
			err := &statusError{Method: method, Path: path, Code: resp.StatusCode, Status: resp.Status, Body: body, Err: rerr,
				Retryable: transient(resp.StatusCode) || limited, limited: limited}
			if err.Retryable {
				// Honor the server's Retry-After (429 rate limits, 503).
				wait := retry.ParseRetryAfter(resp.Header, c.nowTime())
				if wait == 0 && secondaryLimit(body) {
					wait = limitWait
				}
				return retry.After(err, wait)
			}
			return retry.Permanent(err)
		}
		if out == nil {
			textbound.DrainBody(resp.Body) // unread body would close, not pool, this connection
			return nil
		}
		derr := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out)
		textbound.DrainBody(resp.Body) // the capped decode stops early; drain the tail for reuse
		return derr
	})
}

// urlAllowed is the one download-URL policy: the production allowlist
// (safeParsedDownloadURL), or (tests only) trustedHosts/loopback. The
// initial URL, asset list and every redirect hop use it, so no two paths
// disagree on a host.
func (c *Client) urlAllowed(raw string) bool {
	u, err := neturl.Parse(raw)
	if err != nil {
		return false
	}
	if safeParsedDownloadURL(u) == nil {
		return true
	}
	// Tests only: trustedHosts admits its hosts without the https check (seams serve http://127.0.0.1).
	if c.trustedHosts[u.Hostname()] {
		return true
	}
	return c.trustedDownloadURL(u)
}

// downloadStatusError is api()'s statusError for a non-200 asset download:
// numeric code plus a capped body snippet. Path is the full download URL.
func downloadStatusError(resp *http.Response, url string) error {
	body, rerr := textbound.StatusSnippet(resp.Body)
	return &statusError{Method: http.MethodGet, Path: url, Code: resp.StatusCode, Status: resp.Status, Body: body, Err: rerr}
}

// apiClient copies c.http and confines redirects to the initial host and scheme,
// protecting the GitHub token from off-host redirects and HTTPS downgrades.
// A refused hop sets *blocked and ends retries. GitHub redirects a renamed
// repo's requests and wants the same request again, but net/http turns a POST
// or DELETE into a GET on 301 and 302, which would read as done.
func (c *Client) apiClient(blocked *atomic.Bool) *http.Client {
	base := c.http
	if base == nil {
		base = defaultHTTPClient
	}
	hc := *base
	guard := httpguard.SameHost("API", blocked)
	hc.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := guard(req, via); err != nil {
			return err
		}
		first := via[0]
		if req.Method == first.Method || req.Response.StatusCode == http.StatusSeeOther {
			return nil
		}
		body, err := first.GetBody()
		if err != nil {
			return err
		}
		req.Method, req.Body, req.GetBody, req.ContentLength = first.Method, body, first.GetBody, first.ContentLength
		if ct := first.Header.Get("Content-Type"); ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		return nil
	}
	return &hc
}

// assetClient copies c.http and applies urlAllowed to every redirect. A
// refused hop sets *blocked and ends retries.
func (c *Client) assetClient(blocked *atomic.Bool) *http.Client {
	base := c.http
	if base == nil {
		base = defaultHTTPClient
	}
	hc := *base
	hc.Timeout = 0 // counts the body: getAsset's assetStall replaces it
	hc.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= httpguard.MaxRedirects {
			return errors.New("too many redirects")
		}
		raw := req.URL.String()
		if !c.urlAllowed(raw) {
			blocked.Store(true)
			return fmt.Errorf("refusing download redirect to untrusted URL %q", req.URL)
		}
		return nil
	}
	return &hc
}

// getAsset GETs a release asset with retries and hands each 200 body to read, returning read's
// error as is (retry.Permanent stops retries). Asset URLs come from the API response, so only
// GitHub hosts are followed: a spoofed release cannot bounce the client to an internal/metadata
// endpoint. No Authorization header: assets are public, and the header must never follow a
// redirect to a third-party host.
func (c *Client) getAsset(ctx context.Context, url string, read func(io.Reader) error) error {
	if !c.urlAllowed(url) {
		return retry.Permanent(fmt.Errorf("refusing download from untrusted URL %q", url))
	}
	var blocked atomic.Bool
	hc := c.assetClient(&blocked)
	return retry.Do(ctx, c.policy(), func() error {
		blocked.Store(false)
		watch, ctx := stall.New(ctx, assetStall)
		defer watch.Stop()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return retry.Permanent(err)
		}
		resp, err := hc.Do(req)
		if err != nil && blocked.Load() {
			return retry.Permanent(err)
		}
		if err != nil {
			return watch.Err(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			err := downloadStatusError(resp, url)
			if transient(resp.StatusCode) {
				return retry.After(err, retry.ParseRetryAfter(resp.Header, c.nowTime()))
			}
			return retry.Permanent(err)
		}
		return watch.Err(read(watch.Reader(resp.Body)))
	})
}

// download reads a small asset (the checksum file) whole.
func (c *Client) download(ctx context.Context, url string) ([]byte, error) {
	var b []byte
	err := c.getAsset(ctx, url, func(body io.Reader) error {
		var err error
		b, err = io.ReadAll(io.LimitReader(body, maxSumsBytes+1))
		textbound.DrainBody(body) // drain a capped tail for connection reuse
		if err == nil && len(b) > maxSumsBytes {
			return retry.Permanent(fmt.Errorf("asset larger than %d bytes", maxSumsBytes))
		}
		return err
	})
	return b, err
}

// trustedDownloadURL admits (tests only) http to loopback, which fails
// safeParsedDownloadURL. It must not copy that function's https allowlist.
func (c *Client) trustedDownloadURL(u *neturl.URL) bool {
	return c.allowLoopback && u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "::1" || u.Hostname() == "localhost")
}

// downloadTo streams a release binary to dst (a temp the caller renames), hashing as it goes so
// the payload never sits whole in memory. The cap is checked on the bytes received: LimitReader
// alone would silently truncate an oversized body.
func (c *Client) downloadTo(ctx context.Context, url, dst string) (string, error) {
	var sum string
	err := c.getAsset(ctx, url, func(body io.Reader) error {
		// 0600 until verified (FetchLatest chmods 0755 before rename).
		f, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			return retry.Permanent(err)
		}
		if fi, serr := f.Stat(); serr != nil || !fi.Mode().IsRegular() {
			destErr := fmt.Errorf("download destination %s is not a regular file", textbound.DisplayPath(dst))
			return retry.Permanent(errors.Join(destErr, serr, f.Close()))
		}
		if cerr := f.Chmod(0o600); cerr != nil {
			return retry.Permanent(errors.Join(cerr, f.Close()))
		}
		h := sha256.New()
		n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(body, maxAssetBytes+1))
		if err == nil && n > maxAssetBytes {
			err = retry.Permanent(fmt.Errorf("download exceeds %d bytes", maxAssetBytes))
		}
		// Sync before the caller renames over the cache path (as in
		// session/update), so a power loss leaves no short binary there.
		if err == nil {
			err = f.Sync()
		}
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
		sum = hex.EncodeToString(h.Sum(nil))
		return nil
	})
	if err != nil {
		os.Remove(dst)
		return "", err
	}
	return sum, nil
}

// FileSHA256 hashes a file by streaming it.
func FileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Asset names one release binary (linux x86_64 for Gauntlet and Microagent, the local OS/arch
// for Self) and its checksum file.
type Asset struct {
	Repo      string
	Binary    func(tag string) string
	Checksums func(tag string) string
}

// Gauntlet and Microagent are the two tools a run installs on the machine.
var (
	Gauntlet = Asset{
		Repo:      "maci0/gauntlet",
		Binary:    func(tag string) string { return "gauntlet_" + strings.TrimPrefix(tag, "v") + "_linux_amd64" },
		Checksums: func(string) string { return "checksums.txt" },
	}
	// Self is this tool, for update.
	Self = Asset{
		Repo: "maci0/sortie",
		Binary: func(tag string) string {
			return "sortie_" + strings.TrimPrefix(tag, "v") + "_" + runtime.GOOS + "_" + runtime.GOARCH
		},
		Checksums: func(string) string { return "checksums.txt" },
	}
	Microagent = Asset{
		Repo:      "maci0/microagent",
		Binary:    func(tag string) string { return "microagent-" + tag + "-x86_64-linux-musl" },
		Checksums: func(tag string) string { return "microagent-" + tag + "-x86_64-linux-musl.sha256" },
	}
)

// Release holds the GitHub release fields FetchLatest needs:
// the tag and the download URL of every asset.
type Release struct {
	Tag    string `json:"tag_name"`
	Assets []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

// repoEscaped returns owner/name as two escaped URL path segments, or an
// error unless repo is exactly two non-empty segments of [A-Za-z0-9._-]
// joined by one slash, neither "." nor "..". Every /repos/ path is built
// from it, so a repo carrying ../, ?, #, %2f or a newline fails closed
// instead of escaping the endpoint or smuggling a query.
func repoEscaped(repo string) (string, error) {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || owner == "" || name == "" || strings.Contains(name, "/") ||
		owner == "." || owner == ".." || name == "." || name == ".." {
		return "", fmt.Errorf("invalid repo %q", repo)
	}
	for _, seg := range [2]string{owner, name} {
		for _, r := range seg {
			ok := 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9' ||
				r == '.' || r == '_' || r == '-'
			if !ok {
				return "", fmt.Errorf("invalid repo %q", repo)
			}
		}
	}
	return neturl.PathEscape(owner) + "/" + neturl.PathEscape(name), nil
}

// LatestRelease fetches repo's latest release and validates its tag (present, validReleaseTag),
// since callers join it into a cache path or log/compare it (update). Callers that check the
// tag then download (update) pass the result to FetchRelease instead of fetching
// releases/latest twice and racing two documents.
func (c *Client) LatestRelease(ctx context.Context, repo string) (Release, error) {
	return c.release(ctx, repo, "")
}

func (c *Client) release(ctx context.Context, repo, tag string) (Release, error) {
	ref := "latest"
	if tag != "" {
		if !validReleaseTag(tag) {
			return Release{}, fmt.Errorf("invalid release tag")
		}
		ref = "tags/" + tag
	}
	esc, err := repoEscaped(repo)
	if err != nil {
		return Release{}, err
	}
	var rel Release
	if err := c.api(ctx, http.MethodGet, "/repos/"+esc+"/releases/"+ref, nil, &rel); err != nil {
		return Release{}, err
	}
	if tag != "" && rel.Tag != tag {
		return Release{}, fmt.Errorf("release tag mismatch for %s", repo)
	}
	if rel.Tag == "" {
		return Release{}, fmt.Errorf("%s: release response has no tag_name", repo)
	}
	if !validReleaseTag(rel.Tag) {
		return Release{}, fmt.Errorf("%s: bad release tag %q", repo, rel.Tag)
	}
	return rel, nil
}

// FetchLatest downloads a's binary from the repo's latest release into cacheDir, verified against the
// release's checksum file, and returns its path, tag and SHA-256. A cached copy is re-verified.
func (c *Client) FetchLatest(ctx context.Context, a Asset, cacheDir string) (path, tag, sum string, err error) {
	return c.FetchVersion(ctx, a, cacheDir, "")
}

func (c *Client) FetchVersion(ctx context.Context, a Asset, cacheDir, version string) (path, tag, sum string, err error) {
	rel, err := c.release(ctx, a.Repo, version)
	if err != nil {
		return "", "", "", err
	}
	return c.FetchRelease(ctx, a, cacheDir, rel)
}

// FetchRelease is FetchLatest over rel, which must come from release
// for a.Repo. Its tag is re-validated here.
func (c *Client) FetchRelease(ctx context.Context, a Asset, cacheDir string, rel Release) (path, tag, sum string, err error) {
	if rel.Tag == "" {
		return "", "", "", fmt.Errorf("%s: release response has no tag_name", a.Repo)
	}
	if !validReleaseTag(rel.Tag) {
		return "", "", "", fmt.Errorf("%s: bad release tag %q", a.Repo, rel.Tag)
	}
	bin, sums := a.Binary(rel.Tag), a.Checksums(rel.Tag)
	urls := map[string]string{}
	for _, x := range rel.Assets {
		// Check only the two assets fetched: an unrelated asset on another
		// host must not fail a usable release. getAsset re-checks them.
		if x.Name != bin && x.Name != sums {
			continue
		}
		if !c.urlAllowed(x.URL) {
			return "", "", "", fmt.Errorf("refusing download from untrusted URL %q", x.URL)
		}
		urls[x.Name] = x.URL
	}
	if urls[bin] == "" || urls[sums] == "" {
		return "", "", "", fmt.Errorf("%s %s: release lacks %s or %s", a.Repo, rel.Tag, bin, sums)
	}
	text, err := c.download(ctx, urls[sums])
	if err != nil {
		return "", "", "", err
	}
	want, err := checksumFor(text, bin)
	if err != nil {
		return "", "", "", fmt.Errorf("%s %s: %w", a.Repo, rel.Tag, err)
	}
	path = filepath.Join(cacheDir, "releases", a.Repo, rel.Tag, bin)
	// Before the hash: another process may be pruning.
	now := time.Now()
	_ = os.Chtimes(filepath.Dir(path), now, now)
	if got, err := FileSHA256(path); err == nil && got == want {
		pruneReleaseCache(filepath.Join(cacheDir, "releases", a.Repo), rel.Tag)
		return path, rel.Tag, want, nil
	}
	// 0700 (subject to umask, on every level created) like the session
	// store: it holds binaries update and launch execute.
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", "", "", err
	}
	// Unique temp name: with a fixed one, concurrent downloads (double
	// launch, update racing a launch) could clobber each other mid-write.
	// Rename is atomic, so concurrent fetches converge on the same verified
	// file. First sweep partials a killed download stranded.
	textbound.PruneStaleTemps(filepath.Dir(path), ".download-*", textbound.StaleTempMaxAge)
	tmpF, err := os.CreateTemp(filepath.Dir(path), ".download-*")
	if err != nil {
		return "", "", "", err
	}
	tmp := tmpF.Name()
	defer func() { _ = os.Remove(tmp) }() // no-op after a successful rename
	// downloadTo reopens dst, so close this handle; the unique name keeps
	// other downloads off it.
	if err := tmpF.Close(); err != nil {
		return "", "", "", err
	}
	got, err := c.downloadTo(ctx, urls[bin], tmp)
	if err != nil {
		return "", "", "", err
	}
	if got != want {
		return "", "", "", fmt.Errorf("%s: checksum mismatch: got %s, want %s", bin, got, want)
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return "", "", "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		return "", "", "", err
	}
	// Make the rename durable. Callers ack this path as the cache copy
	// (launch uploads it by checksum), so a sync failure must surface.
	// Prune only after it succeeds, keeping every cached tag for a retry.
	if err := textbound.SyncDir(filepath.Dir(path)); err != nil {
		return "", "", "", err
	}
	pruneReleaseCache(filepath.Join(cacheDir, "releases", a.Repo), rel.Tag)
	return path, rel.Tag, want, nil
}

// keepCacheTags bounds retained release tags per repo (current tag plus the
// newest other, so a reader of the previous release still finds its binary).
const keepCacheTags = 2

// releaseInUse is how long a fetched version stays, far longer than a launch takes to upload it.
const releaseInUse = 24 * time.Hour

// pruneReleaseCache keeps keep (the just-fetched tag) plus the newest
// keepCacheTags-1 other version dirs under repoDir and removes the rest.
// Order is by tag version, not mtime, which a restore, `touch` or clock
// step can move. Unparseable tags sort below parseable ones, by name.
// Best-effort: a failed removal waits for the next fetch and never fails
// this one.
//
// A version fetched within releaseInUse stays too: this or another process may
// still upload it.
func pruneReleaseCache(repoDir, keep string) {
	ents, err := os.ReadDir(repoDir)
	if err != nil {
		return
	}
	type versionDir struct {
		name  string
		parts []int64
	}
	var vers []versionDir
	for _, e := range ents {
		if e.IsDir() {
			// Reclaim .download-* temps a killed fetch stranded (each up to
			// the asset cap), but only past StaleTempMaxAge: unlinking an
			// in-flight download's identical-looking temp would fail its rename.
			textbound.PruneStaleTemps(filepath.Join(repoDir, e.Name()), ".download-*", textbound.StaleTempMaxAge)
			p, _ := version.Parse(e.Name())
			vers = append(vers, versionDir{name: e.Name(), parts: p})
		}
	}
	if len(vers) <= keepCacheTags {
		return
	}
	// Newest version first; ties break by name.
	slices.SortFunc(vers, func(a, b versionDir) int {
		if c := version.Compare(b.parts, a.parts); c != 0 {
			return c
		}
		return strings.Compare(a.name, b.name)
	})
	othersKept := 0
	for _, v := range vers {
		if v.name == keep {
			continue
		}
		if othersKept < keepCacheTags-1 {
			othersKept++
			continue
		}
		dir := filepath.Join(repoDir, v.name)
		// .Abs: a far future time comes from a clock step, not a fetch.
		if fi, err := os.Stat(dir); err == nil && time.Since(fi.ModTime()).Abs() > releaseInUse {
			_ = os.RemoveAll(dir)
		}
	}
}

// validReleaseTag reports whether tag (from the API, not the operator) is
// safe as one cache path component and in asset names: "../evil" or "/abs"
// would escape cacheDir via filepath.Join, and controls or separators
// would forge asset names. Accepts up to 64 of [A-Za-z0-9._-], no leading
// dot/dash, no "..".
func validReleaseTag(tag string) bool {
	if tag == "" || len(tag) > 64 {
		return false
	}
	for i, r := range tag {
		ok := 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9' || r == '.' || r == '_' || r == '-'
		if !ok {
			return false
		}
		if i == 0 && (r == '.' || r == '-') {
			return false
		}
	}
	return !strings.Contains(tag, "..")
}

// checksumFor finds name's SHA-256 in sha256sum-format text ("<hex>  <name>" per line).
// The name is the rest of the line after the hash, its whitespace and one optional
// binary-mode '*', so names with spaces round-trip (strings.Fields would split them). A 1 MiB
// line cap replaces Scanner's 64 KiB default, whose error would read as "no checksum".
//
// Names compare NFC-normalized on both sides: a macOS-made checksums file carries NFD names.
func checksumFor(text []byte, name string) (string, error) {
	text = bytes.TrimPrefix(text, []byte{0xef, 0xbb, 0xbf})
	want := norm.NFC.String(name)
	sc := bufio.NewScanner(bytes.NewReader(text))
	sc.Buffer(make([]byte, 0, 4096), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		// Split at the first Unicode space: a file round-tripped through a
		// Windows editor or clipboard can carry NBSP/U+2003 separators.
		i := strings.IndexFunc(line, unicode.IsSpace)
		if i < 0 {
			continue
		}
		hash, rest := line[:i], strings.TrimLeftFunc(line[i:], unicode.IsSpace)
		if len(hash) != sha256.Size*2 {
			continue
		}
		rest = strings.TrimPrefix(rest, "*")
		if norm.NFC.String(rest) != want {
			continue
		}
		if _, err := hex.DecodeString(hash); err != nil {
			continue
		}
		return strings.ToLower(hash), nil
	}
	if err := sc.Err(); err != nil {
		return "", fmt.Errorf("checksum list: %w", err)
	}
	return "", fmt.Errorf("no checksum for %s", name)
}

// sameDeployKey reports whether k has the same title and key material (the caller passes
// the title NFC-normalized and the key reduced to type+blob, once per scan). Title alone
// is not unique; the key material makes re-running AddDeployKey converge.
func sameDeployKey(titleNFC, keyMaterial string, k deployKey) bool {
	return norm.NFC.String(k.Title) == titleNFC && deployKeyMaterial(k.Key) == keyMaterial
}

func deployKeyMaterial(key string) string {
	f := strings.Fields(key)
	if len(f) >= 2 {
		return f[0] + " " + f[1]
	}
	return strings.TrimSpace(key)
}

type deployKey struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
	Key   string `json:"key"`
}

// deployKeyPageSize sets listDeployKeys' requested page size. A shorter
// page is the last.
const deployKeyPageSize = 100

// deployKeyMaxPages bounds listDeployKeys: 10k keys, far past any real
// repo, keeps a hostile list finite.
const deployKeyMaxPages = 100

// listDeployKeys returns every deploy key in repo, unfiltered. A short or
// empty page ends the scan; it fails only if page deployKeyMaxPages+1 is
// non-empty, so exactly deployKeyMaxPages full pages list cleanly. If a
// non-nil match accepts any key on a page, the scan stops after that page.
func (c *Client) listDeployKeys(ctx context.Context, esc, repo string, match func(deployKey) bool) ([]deployKey, error) {
	var all []deployKey
	for page := 1; page <= deployKeyMaxPages; page++ {
		var keys []deployKey
		path := fmt.Sprintf("/repos/%s/keys?per_page=%d&page=%d", esc, deployKeyPageSize, page)
		if err := c.api(ctx, http.MethodGet, path, nil, &keys); err != nil {
			return nil, err
		}
		all = append(all, keys...)
		if match != nil && slices.ContainsFunc(keys, match) {
			return all, nil
		}
		if len(keys) < deployKeyPageSize {
			return all, nil
		}
	}
	// Every allowed page was full: peek page max+1 to tell overflow from an exact fit.
	var keys []deployKey
	path := fmt.Sprintf("/repos/%s/keys?per_page=%d&page=%d", esc, deployKeyPageSize, deployKeyMaxPages+1)
	if err := c.api(ctx, http.MethodGet, path, nil, &keys); err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		return all, nil
	}
	return nil, fmt.Errorf("deploy key list for %s exceeds %d pages", repo, deployKeyMaxPages)
}

// FindDeployKey returns the id of the repo deploy key matching title+key, or 0. AddDeployKey
// uses it to adopt a key a lost-response create made instead of leaking it.
func (c *Client) FindDeployKey(ctx context.Context, repo, title, pubkey string) (int64, error) {
	esc, err := repoEscaped(repo)
	if err != nil {
		return 0, err
	}
	titleNFC, keyMaterial := norm.NFC.String(title), deployKeyMaterial(pubkey)
	// Stop at the matching page.
	keys, err := c.listDeployKeys(ctx, esc, repo, func(k deployKey) bool {
		return sameDeployKey(titleNFC, keyMaterial, k)
	})
	if err != nil {
		return 0, err
	}
	for _, k := range keys {
		if sameDeployKey(titleNFC, keyMaterial, k) {
			return k.ID, nil
		}
	}
	return 0, nil
}

// AddDeployKey adds a write deploy key and returns its id. It needs admin rights on the repo.
//
// Idempotent per (title, pubkey), which the caller generates once per session: a re-call
// returns the existing key's id, so a launch-step retry after a lost POST response adopts the
// key the first attempt created (rm/rollback deletes exactly that key). The POST itself is
// retried only after a rate limit (see api); a 422 "already exists" from a racing create is reconciled the same way.
func (c *Client) AddDeployKey(ctx context.Context, repo, title, pubkey string) (int64, error) {
	if id, err := c.FindDeployKey(ctx, repo, title, pubkey); err != nil {
		return 0, err
	} else if id != 0 {
		return id, nil
	}
	var out struct {
		ID int64 `json:"id"`
	}
	esc, err := repoEscaped(repo)
	if err != nil {
		return 0, err
	}
	body := map[string]any{"title": title, "key": pubkey, "read_only": false}
	err = c.api(ctx, http.MethodPost, "/repos/"+esc+"/keys", body, &out)
	if err == nil {
		return out.ID, nil
	}
	if se, ok := errors.AsType[*statusError](err); ok && se.limited {
		return 0, err
	}
	// A concurrent attempt may have created this key since the list (422). Reconcile once.
	if id, ferr := c.FindDeployKey(ctx, repo, title, pubkey); ferr == nil && id != 0 {
		return id, nil
	}
	return 0, err
}

// retrySafeDelete reports whether method+path is a deploy-key or sortie-ref DELETE, the only
// non-GET/HEAD calls api retries (a rerun converges: 404 or 422 once gone).
func retrySafeDelete(method, path string) bool {
	return method == http.MethodDelete && strings.HasPrefix(path, "/repos/") && (strings.Contains(path, "/keys/") || strings.Contains(path, "/git/refs/sortie/"))
}

// DeleteDeployKeysByTitle deletes every deploy key in repo titled exactly
// title (NFC-normalized) and returns the count. It sweeps orphans a crash
// left between a create and its ID being recorded, matching the session's
// unique title ("sortie <id>"). Reruns converge; keys gone mid-sweep (404)
// count as deleted.
func (c *Client) DeleteDeployKeysByTitle(ctx context.Context, repo, title string) (int, error) {
	esc, err := repoEscaped(repo)
	if err != nil {
		return 0, err
	}
	titleNFC := norm.NFC.String(title)
	keys, err := c.listDeployKeys(ctx, esc, repo, nil)
	if err != nil {
		return 0, err
	}
	var ids []int64
	for _, k := range keys {
		if norm.NFC.String(k.Title) == titleNFC {
			ids = append(ids, k.ID)
		}
	}
	n := 0
	for _, id := range ids {
		if err := c.DeleteDeployKey(ctx, repo, id); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// DeployKeyIDsByTitle returns repo's deploy key IDs grouped by
// NFC-normalized title, from one listing. Calling DeleteDeployKeysByTitle
// per session would list every key every launch left behind once per
// swept session.
func (c *Client) DeployKeyIDsByTitle(ctx context.Context, repo string) (map[string][]int64, error) {
	esc, err := repoEscaped(repo)
	if err != nil {
		return nil, err
	}
	keys, err := c.listDeployKeys(ctx, esc, repo, nil)
	if err != nil {
		return nil, err
	}
	out := make(map[string][]int64, len(keys))
	for _, k := range keys {
		title := norm.NFC.String(k.Title)
		out[title] = append(out[title], k.ID)
	}
	return out, nil
}

// DeleteDeployKey removes a deploy key; one that is already gone counts as deleted.
func (c *Client) DeleteDeployKey(ctx context.Context, repo string, id int64) error {
	esc, err := repoEscaped(repo)
	if err != nil {
		return err
	}
	err = c.api(ctx, http.MethodDelete, fmt.Sprintf("/repos/%s/keys/%d", esc, id), nil, nil)
	var se *statusError
	if errors.As(err, &se) && se.Code == http.StatusNotFound {
		return nil
	}
	return err
}

// ValidRepo reports whether repo is a well-formed owner/name (see repoEscaped).
func ValidRepo(repo string) error {
	_, err := repoEscaped(repo)
	return err
}

// RepoPrivate reports whether repo is private.
func (c *Client) RepoPrivate(ctx context.Context, repo string) (bool, error) {
	esc, err := repoEscaped(repo)
	if err != nil {
		return false, err
	}
	var r struct {
		Private bool `json:"private"`
	}
	if err := c.api(ctx, http.MethodGet, "/repos/"+esc, nil, &r); err != nil {
		return false, err
	}
	return r.Private, nil
}

// SortieRefMessage returns the commit message at refs/sortie/<name> in repo, or "" when the ref
// does not exist. A non-retryable status comes back marked retry.Permanent.
func (c *Client) SortieRefMessage(ctx context.Context, repo, name string) (string, error) {
	esc, err := repoEscaped(repo)
	if err != nil {
		return "", retry.Permanent(err)
	}
	var ref struct {
		Object struct {
			Type string `json:"type"`
			SHA  string `json:"sha"`
		} `json:"object"`
	}
	if err := c.api(ctx, http.MethodGet, "/repos/"+esc+"/git/ref/sortie/"+neturl.PathEscape(name), nil, &ref); err != nil {
		return "", refErr(err)
	}
	if ref.Object.Type != "commit" || !validSHA(ref.Object.SHA) {
		return "", retry.Permanent(fmt.Errorf("refs/sortie/%s in %s does not name a commit", name, repo))
	}
	var commit struct {
		Message string `json:"message"`
	}
	if err := c.api(ctx, http.MethodGet, "/repos/"+esc+"/git/commits/"+ref.Object.SHA, nil, &commit); err != nil {
		return "", refErr(err)
	}
	if commit.Message == "" {
		return "", retry.Permanent(errors.New("rendezvous commit has no message"))
	}
	return commit.Message, nil
}

// DeleteSortieRef deletes refs/sortie/<name> in repo; a ref already gone counts as deleted.
func (c *Client) DeleteSortieRef(ctx context.Context, repo, name string) error {
	esc, err := repoEscaped(repo)
	if err != nil {
		return err
	}
	err = c.api(ctx, http.MethodDelete, "/repos/"+esc+"/git/refs/sortie/"+neturl.PathEscape(name), nil, nil)
	// GitHub answers 422 "Reference does not exist" for a deleted ref.
	if se, ok := errors.AsType[*statusError](err); ok {
		if se.Code == http.StatusNotFound || emptyRepo(se) || se.Code == http.StatusUnprocessableEntity && strings.Contains(se.Body, "Reference does not exist") {
			return nil
		}
	}
	return err
}

// emptyRepo reports GitHub's reply to every git ref call on a repository nothing was pushed to.
func emptyRepo(se *statusError) bool {
	return se.Code == http.StatusConflict && strings.Contains(se.Body, "Git Repository is empty")
}

// refErr maps a 404 or an empty repository (no ref yet) to nil and marks other non-retryable
// statuses permanent. A retryable one is not: api may have run out of ctx, not attempts, and the
// caller polls again.
func refErr(err error) error {
	se, ok := errors.AsType[*statusError](err)
	switch {
	case ok && (se.Code == http.StatusNotFound || emptyRepo(se)):
		return nil
	case ok && !se.Retryable:
		return retry.Permanent(err)
	}
	return err
}

// validSHA reports whether s is a 40-hex-digit object ID.
func validSHA(s string) bool {
	if len(s) != 40 {
		return false
	}
	for _, r := range s {
		if !('0' <= r && r <= '9' || 'a' <= r && r <= 'f') {
			return false
		}
	}
	return true
}
