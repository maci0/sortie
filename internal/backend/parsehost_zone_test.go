package backend

import "testing"

// An IPv6 zone (fe80::1%eth0) has no known_hosts/DNS identity (session
// validation's canonicalSSHAddr round-trip, net.ParseIP + JoinHostPort,
// drops or mangles it), so parseHost rejects it like any non-canonical host
// rather than persist an unloadable session.
func TestParseHostRejectsZone(t *testing.T) {
	for _, spec := range []string{"[fe80::1%eth0]:22", "[fe80::1%25eth0]:22", "fe80::1%eth0"} {
		if u, a, err := parseHost(spec); err == nil {
			t.Errorf("parseHost(%q) = %q, %q, want error", spec, u, a)
		}
	}
}
