package retry

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ParseRetryAfter reads an HTTP Retry-After header: delta-seconds, or an
// HTTP-date (RFC 9110 §10.2.3). Zero means absent, malformed, or already
// past; callers fall back to their own backoff. now is injected so the
// HTTP-date form is testable.
func ParseRetryAfter(h http.Header, now time.Time) time.Duration {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0
	}
	// Cap at the largest representable whole seconds, so a hostile header
	// cannot wrap time.Duration negative.
	const maxSecs = int64(1<<63-1) / int64(time.Second)
	if negative, digits := isDeltaSeconds(v); digits {
		if negative {
			return 0
		}
		// int64, not Atoi's platform int: 3000000000 is a legal
		// delta-seconds value under maxSecs, and on a 32-bit int it must
		// not read as an overflow and cap.
		secs, err := strconv.ParseInt(v, 10, 64)
		if err == nil && secs <= maxSecs {
			return time.Duration(secs) * time.Second
		}
		// Past maxSecs, or past int64 (ParseInt ErrRange): cap, since 0
		// would read as "no hint" and retry sooner than asked.
		return time.Duration(maxSecs) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := t.Sub(now); d > 0 {
			return d
		}
	}
	return 0
}

// isDeltaSeconds reports whether v is a delta-seconds token (optional
// sign, then digits; int overflow still counts) and whether it is negative.
func isDeltaSeconds(v string) (negative, digits bool) {
	s := v
	if s == "" {
		return false, false
	}
	if s[0] == '-' || s[0] == '+' {
		negative = s[0] == '-'
		s = s[1:]
		if s == "" {
			return false, false
		}
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false, false
		}
	}
	return negative, true
}

// After marks err retryable after at least d (the server's Retry-After):
// Do waits max(d, its backoff wait), still capped by Policy.Max when set.
// A nil err stays nil.
func After(err error, d time.Duration) error {
	if err == nil {
		return nil
	}
	if d <= 0 {
		return err
	}
	return afterError{err: err, delay: d}
}

// Delay returns the wait After recorded in err, 0 without one.
func Delay(err error) time.Duration {
	ae, _ := errors.AsType[afterError](err)
	return ae.delay
}

type afterError struct {
	err   error
	delay time.Duration
}

func (e afterError) Error() string { return e.err.Error() }
func (e afterError) Unwrap() error { return e.err }
