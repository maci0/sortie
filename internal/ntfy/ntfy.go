// Package ntfy receives the VM's tailcat address through an ntfy.sh topic.
package ntfy

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"regexp"
	"strings"
	"time"

	"github.com/maci0/sortie/internal/httpguard"
	"github.com/maci0/sortie/internal/retry"
	"github.com/maci0/sortie/internal/textbound"
)

// defaultBase is the public ntfy server.
const defaultBase = "https://ntfy.sh/"

const (
	pollEvery   = 5 * time.Second
	pollTimeout = 30 * time.Second
	// maxPollBytes bounds one poll body; an unauthenticated peer must not
	// force an unbounded scan (and buffer) before the timeout.
	maxPollBytes = 8 << 20
	// maxMessages bounds distinct messages scanned per poll.
	maxMessages = 4096
	// maxRetryAfter caps a server's Retry-After, so the wait still notices a posted address or an
	// ended agent.
	maxRetryAfter = time.Minute
)

// ErrConflict reports two different tailcat addresses in one poll: someone
// else posted to the topic. Terminal: retrying cannot un-post either message.
var ErrConflict = errors.New("conflicting tailcat addresses")

// pollStatusError is a non-200 poll response, like github's statusError and
// backend's rpcStatusError: Code is matchable via errors.As. RetryAfter is the
// server's Retry-After hint (429/5xx), 0 when absent; WaitAddress waits at
// least that long, up to maxRetryAfter, before the next poll.
type pollStatusError struct {
	Code       int
	Status     string // e.g. "429 Too Many Requests"
	Body       string // trimmed response body, already capped by the caller
	RetryAfter time.Duration
	// Err records the body read/drain failure that cut the snippet short.
	Err error
}

func (e *pollStatusError) Unwrap() error { return e.Err }

func (e *pollStatusError) Error() string {
	if e.Body != "" {
		return fmt.Sprintf("ntfy: %s: %s", e.Status, e.Body)
	}
	return fmt.Sprintf("ntfy: %s", e.Status)
}

// TopicPrefix starts every ntfy topic NewTopicFrom produces.
const TopicPrefix = "sortie-"

// NewTopicFrom returns a random topic from r. The topic is the only secret protecting the
// address report (the address grants nothing without the SSH key). Production passes
// crypto/rand: a predictable topic would let anyone post a fake tailcat address ahead of
// the VM. A short or failing read is an error, never a guessable zero-padded topic.
func NewTopicFrom(r io.Reader) (string, error) {
	b := make([]byte, 16)
	if _, err := io.ReadFull(r, b); err != nil {
		return "", fmt.Errorf("ntfy topic entropy: %w", err)
	}
	return TopicPrefix + hex.EncodeToString(b), nil
}

// ValidTopic reports whether topic has the shape NewTopicFrom produces:
// "sortie-" plus 32 lowercase hex chars. session's persisted-file gate
// delegates here so the two cannot drift.
func ValidTopic(topic string) bool {
	if len(topic) != len(TopicPrefix)+32 || !strings.HasPrefix(topic, TopicPrefix) {
		return false
	}
	for _, c := range []byte(topic[len(TopicPrefix):]) {
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f') {
			return false
		}
	}
	return true
}

var addrRe = regexp.MustCompile(`tailcat=(tc[A-Za-z0-9_-]{20,})`)

// AddressIn accepts repeated reports of one address and rejects conflicting reports.
func AddressIn(text string) (string, error) {
	var addr string
	for {
		match := addrRe.FindStringSubmatchIndex(text)
		if match == nil {
			return addr, nil
		}
		next := text[match[2]:match[3]]
		if addr != "" && next != addr {
			return "", ErrConflict
		}
		addr = next
		text = text[match[1]:]
	}
}

// Client reads messages from an ntfy server.
type Client struct {
	Base string // server URL with trailing slash
	HTTP *http.Client
	// PollEvery overrides the poll interval; zero uses pollEvery (5s). Tests set it small.
	PollEvery time.Duration
	// PollMax, above the interval, slows a long wait: each pause is then a tenth of the time
	// already waited, up to PollMax. Zero keeps a fixed interval.
	PollMax time.Duration
	// Wake ends the pause between two polls when it receives, for a source that learns of the address by
	// itself. Nil waits out each pause.
	Wake <-chan struct{}
	// Sleep waits between polls; nil uses a real timer. A simulator sets it
	// to advance virtual time; like the real timer, it returns ctx.Err()
	// when ctx ends.
	Sleep func(ctx context.Context, d time.Duration) error
	// Now is the clock for HTTP-date Retry-After parsing; nil uses time.Now.
	// A simulator fixes it (cli.App.Now) for reproducible waits, like
	// github.Client.WithNow and backend's rpcNow.
	Now func() time.Time
}

// Default is a client for ntfy.sh.
func Default() *Client {
	return &Client{Base: defaultBase, HTTP: defaultHTTPClient}
}

// defaultHTTPClient is shared by Default and pollClient's zero-value
// fallback, so one Transport pools connections across the address wait.
// A timed-out poll keeps its HTTP/2 connection. After a network change that connection never answers, so
// an unanswered ping closes it.
var defaultHTTPClient = &http.Client{Timeout: pollTimeout, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, MaxIdleConns: 2, MaxIdleConnsPerHost: 1, IdleConnTimeout: 90 * time.Second,
	HTTP2: &http.HTTP2Config{SendPingTimeout: 10 * time.Second, PingTimeout: 10 * time.Second}}}

// WithSleep sets the poll wait (nil keeps the real timer) and returns c.
// Production passes cli.App.Sleep so a simulated run polls on virtual time.
func (c *Client) WithSleep(sleep func(ctx context.Context, d time.Duration) error) *Client {
	c.Sleep = sleep
	return c
}

// WithNow sets the clock for HTTP-date Retry-After parsing (nil keeps
// time.Now) and returns c. Production passes cli.App.Now so a simulated
// run derives every wait from the one seeded instant.
func (c *Client) WithNow(now func() time.Time) *Client {
	c.Now = now
	return c
}

func (c *Client) nowTime() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// sleep waits d, or until Wake, through Sleep, or a real timer when unset.
func (c *Client) sleep(ctx context.Context, d time.Duration) error {
	wait := c.Sleep
	if wait == nil {
		wait = retry.Sleep
	}
	if c.Wake == nil {
		return wait(ctx, d)
	}
	pause, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- wait(pause, d) }()
	select {
	case <-c.Wake:
		return ctx.Err()
	case err := <-done:
		return err
	}
}

// WaitAddress polls topic until a message carries "tailcat=<address>", the timeout passes, or alive
// returns an error. alive runs every poll so a refused or failed agent ends the wait after one last
// poll. Failed polls (network errors, 429, 5xx) retry until the timeout; ErrConflict and other 4xx
// statuses return at once.
func (c *Client) WaitAddress(ctx context.Context, topic string, timeout time.Duration, alive func() error) (string, error) {
	return c.WaitWith(ctx, func(ctx context.Context) (string, error) { return c.poll(ctx, topic) }, timeout, alive)
}

// WaitWith is WaitAddress over another address source: poll returns the address, "" while none
// has arrived, or an error. A retry.Permanent error ends the wait at once, like a 4xx poll status. A
// retry.After error delays the next poll as Retry-After does.
func (c *Client) WaitWith(ctx context.Context, poll func(context.Context) (string, error), timeout time.Duration, alive func() error) (string, error) {
	parent := ctx
	// With Sleep injected, timeout is a virtual budget (sum of waits), not
	// a context deadline, so a fake stepping an hour per poll times out on
	// virtual time. Polls still get the parent ctx, so caller cancellation
	// shows in both modes.
	virtual := c.Sleep != nil
	if !virtual {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	every := c.PollEvery
	if every <= 0 {
		every = pollEvery
	}
	var lastErr error
	var empty, failed int
	var elapsed time.Duration // sum of the waits
	timeoutErr := func() (string, error) {
		if parent.Err() == context.DeadlineExceeded {
			// Avoid including poll URLs, topics or peer-controlled response bodies.
			last := ""
			if status, ok := errors.AsType[*pollStatusError](lastErr); ok {
				last = fmt.Sprintf(", last HTTP error %d", status.Code)
			}
			return "", fmt.Errorf("%w (address polls: %d empty, %d failed%s)", parent.Err(), empty, failed, last)
		}
		if perr := parent.Err(); perr != nil {
			return "", perr
		}
		if lastErr != nil {
			return "", fmt.Errorf("no tailcat address from the VM within %s: %w (last poll error: %w)", timeout, context.DeadlineExceeded, lastErr)
		}
		return "", fmt.Errorf("no tailcat address from the VM within %s: %w", timeout, context.DeadlineExceeded)
	}
	for {
		// Virtual budget, checked at loop top so the first poll always runs.
		if virtual && elapsed >= timeout && elapsed > 0 {
			return timeoutErr()
		}
		addr, err := poll(ctx)
		if addr != "" {
			return addr, nil
		}
		if errors.Is(err, ErrConflict) || retry.IsPermanent(err) {
			return "", err // another poster owns this topic; waiting cannot resolve it
		}
		var pse *pollStatusError
		if errors.As(err, &pse) && pse.Code != http.StatusTooManyRequests && pse.Code < 500 {
			// Permanent status (400 bad topic, 404, 401/403 on a custom
			// server), like the github/grok clients' Permanent: return now.
			return "", err
		}
		wait := max(every, min(elapsed/10, c.PollMax))
		if err == nil {
			empty++
		} else {
			failed++
			// Keep the earlier error (e.g. a 429) when this one is only the
			// ctx deadline hit mid-poll.
			if lastErr == nil || !(errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)) {
				lastErr = err
			}
			// Retry-After (429, 5xx) is a floor over the poll interval, capped
			// at maxRetryAfter and timeout: the hint is server-controlled (an
			// HTTP-date a year out), and sleeping it whole could hide an
			// address that arrived meanwhile until the deadline, misreported
			// as a timeout.
			wait = max(wait, min(retry.Delay(err), maxRetryAfter))
			if se, ok := errors.AsType[*pollStatusError](err); ok {
				wait = max(wait, min(se.RetryAfter, maxRetryAfter))
				if se.Code == http.StatusTooManyRequests {
					// Each refused poll counts toward a ban of the IP address, which blocks every launch.
					wait = max(wait, maxRetryAfter)
				}
			}
			if timeout > 0 && wait > timeout {
				wait = timeout
			}
		}
		if err := alive(); err != nil {
			// The agent ends its turn after its VM posted: the address may have arrived since the poll.
			if addr, _ := poll(ctx); addr != "" {
				return addr, nil
			}
			return "", err
		}
		if err := c.sleep(ctx, wait); err != nil {
			// Caller cancellation must stay errors.Is-visible so Main maps
			// Ctrl-C to 130, not a generic timeout exit 1.
			return timeoutErr()
		}
		elapsed += wait
		// Real mode stops here on ctx's deadline; virtual mode at the next
		// loop top via elapsed.
		if !virtual {
			select {
			case <-ctx.Done():
				return timeoutErr()
			default:
			}
		}
	}
}

// Post publishes message to topic. Errors omit the URL, which holds the topic.
func (c *Client) Post(ctx context.Context, topic, message string) error {
	ctx, cancel := context.WithTimeout(ctx, pollTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Base+neturl.PathEscape(topic), strings.NewReader(message))
	if err != nil {
		return errors.New("ntfy: invalid server URL")
	}
	resp, err := pollClient(c.HTTP).Do(req)
	if err != nil {
		if uerr, ok := errors.AsType[*neturl.Error](err); ok {
			err = uerr.Err
		}
		return fmt.Errorf("ntfy: %w", err)
	}
	defer resp.Body.Close()
	textbound.DrainBody(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("ntfy: %s", resp.Status)
	}
	return nil
}

func (c *Client) poll(ctx context.Context, topic string) (string, error) {
	// PathEscape: a topic with '/', '?' or '#' (only from a direct caller,
	// never NewTopicFrom) must stay one path segment.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+neturl.PathEscape(topic)+"/json?poll=1", nil)
	if err != nil {
		return "", err
	}
	hc := pollClient(c.HTTP)
	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// Coded status error plus a capped body snippet, as in the GitHub
		// and Connect clients; transient ones surface in WaitAddress's
		// timeout message. StatusSnippet drains up to 1 MiB for connection
		// reuse; an empty snippet renders the status alone.
		body, rerr := textbound.StatusSnippet(resp.Body)
		pe := &pollStatusError{Code: resp.StatusCode, Status: resp.Status, Body: body, Err: rerr}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			pe.RetryAfter = retry.ParseRetryAfter(resp.Header, c.nowTime())
		}
		return "", pe
	}
	var addr string
	// One byte past the cap tells an oversized body: N is what is left of it.
	lr := &io.LimitedReader{R: resp.Body, N: maxPollBytes + 1}
	sc := bufio.NewScanner(lr)
	// Raise the 64KiB line cap: an oversized line must not end the scan before a later
	// genuine message while an earlier fake one wins.
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for n := 0; sc.Scan(); n++ {
		if n >= maxMessages {
			return "", fmt.Errorf("ntfy: too many messages in one poll")
		}
		var m struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue // only well-formed message events matter
		}
		report, err := AddressIn(m.Message)
		if err != nil || report != "" && addr != "" && report != addr {
			textbound.DrainBody(resp.Body)
			return "", ErrConflict
		}
		if report != "" {
			addr = report
		}
	}
	if err := sc.Err(); err != nil {
		return "", err
	}
	if lr.N <= 0 {
		// No drain: reading an oversized body to reuse the connection would
		// let an unauthenticated peer make every poll pay for all of it.
		return "", fmt.Errorf("ntfy: poll body exceeds %d bytes", maxPollBytes)
	}
	// Drain any rest (bounded) so the next poll reuses this connection.
	textbound.DrainBody(resp.Body)
	return addr, nil
}

// pollClient is a copy of base (default defaultHTTPClient) with redirects
// held to the initial host and scheme: a redirect off the operator-configured
// base or an https->http downgrade must not bounce the poll at an
// internal/metadata endpoint.
func pollClient(base *http.Client) *http.Client {
	if base == nil {
		base = defaultHTTPClient
	}
	hc := *base
	hc.CheckRedirect = httpguard.SameHost("poll", nil)
	return &hc
}
