package cli

import (
	"testing"
	"time"
)

func TestParseDuration(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"7d": 168 * time.Hour, "1d12h": 36 * time.Hour, "0d": 0, "90m": 90 * time.Minute, "-5m": -5 * time.Minute, "106751d": 106751 * 24 * time.Hour,
	} {
		if got, err := parseDuration(in); err != nil || got != want {
			t.Errorf("parseDuration(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "d", "7", "7 d", "-7d", "1.5d", "1d-2h", "1d+2h", "1d2d", "2h1d", "106752d", "106751d24h", "99999999999999999999d"} {
		if got, err := parseDuration(in); err == nil {
			t.Errorf("parseDuration(%q) = %v, want an error", in, got)
		}
	}
	for want, d := range map[string]time.Duration{"1m": time.Minute, "10m": 10 * time.Minute, "2h": 2 * time.Hour, "1h30m": 90 * time.Minute, "2s": 2 * time.Second, "1m30s": 90 * time.Second, "0s": 0} {
		if got := (*durationValue)(&d).String(); got != want {
			t.Errorf("String(%d) = %q, want %q", d, got, want)
		}
	}
}
