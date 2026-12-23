package backend

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/idna"
	"golang.org/x/text/unicode/norm"

	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/vm"
)

// statusTimeout bounds the reachability probe behind ssh's Status.
const statusTimeout = 20 * time.Second

// sshServer is a machine you own, reached over plain SSH and verified against ~/.ssh/known_hosts. It
// needs bash, git, tmux, curl and a SHA-256 tool (sha256sum or shasum); Zig projects also need jq and xz.
type sshServer struct{ user, addr string }

func init() {
	Register("ssh", func(opts map[string]string) (Backend, error) {
		user, addr, err := parseHost(opts["host"])
		if err != nil {
			return nil, err
		}
		return sshServer{user, addr}, nil
	})
}

// parseHost splits "[user@]host[:port]" into the user (empty: the local user) and host:port.
func parseHost(spec string) (user, addr string, err error) {
	if spec == "" {
		return "", "", fmt.Errorf("the ssh backend needs --host=[user@]host[:port]")
	}
	// NFC the whole spec before splitting, so the user is normalized like
	// the host: SSH compares user names byte-for-byte, and an NFD login
	// (e + U+0301 from macOS input) would dial a different account than
	// the NFC spelling. No '@' or ':' decomposition exists, so the split
	// points cannot move.
	spec = norm.NFC.String(spec)
	host := spec
	if i := strings.LastIndex(spec, "@"); i >= 0 {
		user = spec[:i]
		host = spec[i+1:]
		if user == "" || strings.Contains(user, "@") {
			// Session validation rejects '@' in users, so "a@b@box" would
			// save (SaveNew/Save) an unloadable session; such a user cannot
			// round-trip through "[user@]host" anyway.
			return "", "", fmt.Errorf("--host: bad user name")
		}
	}
	bracketed := strings.HasPrefix(host, "[")
	port := "22"
	hadPort := false
	if h, p, err := net.SplitHostPort(host); err == nil {
		host, port, hadPort = h, p, true
	}
	portNum, err := strconv.Atoi(port)
	if err != nil || portNum < 1 || portNum > 65535 {
		return "", "", fmt.Errorf("--host: bad port")
	}
	// Canonical decimal ("022"/"+22" -> "22"), so the stored addr matches
	// session validation (canonicalSSHAddr) and known_hosts byte-for-byte.
	port = strconv.Itoa(portNum)
	// Brackets in a non-bracketed host (e.g. "]0") would make the joined
	// addr fail net.SplitHostPort, which session.validate requires.
	if host == "" || strings.ContainsAny(host, " /\t\r\n\v\f[]") || strings.HasPrefix(host, "-") || strings.ContainsFunc(host, hasHostControl) {
		return "", "", fmt.Errorf("--host: bad host name")
	}
	if strings.ContainsAny(user, " /@;\t\r\n\v\f") || strings.HasPrefix(user, "-") || !utf8.ValidString(user) || strings.ContainsFunc(user, unicode.IsSpace) || strings.ContainsFunc(user, hasHostControl) {
		return "", "", fmt.Errorf("--host: bad user name")
	}
	if bracketed {
		if net.ParseIP(host) == nil {
			return "", "", fmt.Errorf("--host: bad host name")
		}
	} else if !hadPort && strings.Contains(host, ":") {
		// Bare IPv6 and box:22:extra land here; box:ssh is caught by the port check above.
		return "", "", fmt.Errorf("--host: bad port")
	}
	// Hostnames are case-insensitive (RFC 1035 §2.3.3), but x/crypto/knownhosts
	// compares the dialled host byte-for-byte, so "EXAMPLE.com" would miss a key
	// recorded for "example.com". Fold the host (never the case-sensitive user)
	// below, after stripping all trailing root dots so re-parsing is stable.
	host = strings.TrimRight(host, ".")
	// Empty DNS labels (leading dot or "..") have no canonical form: session
	// validation rejects them, so the session could never load back (see
	// TestParseHostRoundTrip).
	if host == "" || !utf8.ValidString(host) || strings.HasPrefix(host, ".") || strings.Contains(host, "..") {
		return "", "", fmt.Errorf("--host: bad host name")
	}
	// NFC before folding: macOS/IDNA inputs may arrive NFD, while
	// known_hosts/DNS compare the NFC (A-label) form byte-for-byte. Non-ASCII
	// hosts fold via IDNA2008 (idna.Lookup), not strings.ToLower, which
	// mangles Turkish İ (U+0130) into "i̇" (i + combining dot), not a valid
	// label. IP literals canonicalize via net.IP (IPv6 hex is case-insensitive).
	host = norm.NFC.String(host)
	// IDNA mapping is lossy for invisible runes hasHostControl misses and for
	// case-foldable compatibility forms: two U-labels can map to one A-label
	// (K folds to k, a dropped joiner vanishes). The round-trip refuses an
	// input whose ToUnicode(A-label) differs from its NFC form (not a valid
	// U-label), which would alias two spellings onto one known_hosts identity.
	if ip := net.ParseIP(host); ip != nil {
		host = ip.String()
	} else if isASCIIHost(host) {
		host = strings.ToLower(host)
	} else if p, err := idna.Lookup.ToASCII(host); err != nil {
		return "", "", fmt.Errorf("--host: bad host name")
	} else {
		if u, uerr := idna.Lookup.ToUnicode(p); uerr != nil || !strings.EqualFold(norm.NFC.String(u), host) {
			return "", "", fmt.Errorf("--host: bad host name")
		}
		host = p
	}
	if host == "" || !utf8.ValidString(host) || strings.ContainsAny(host, " /\t\r\n\v") {
		return "", "", fmt.Errorf("--host: bad host name")
	}
	return user, net.JoinHostPort(host, port), nil
}

// hasHostControl rejects C0/C1 controls, DEL and Unicode Cf in hosts and SSH
// usernames (zero-width space/joiners, bidi marks/overrides, BOM, U+180E, U+061C).
// Other invisibles include Mn U+034F, U+17B4/U+17B5 and variation selectors,
// Lo fillers U+115F/U+1160, Zl/Zp U+2028/U+2029, unassigned U+2065, Mongolian free variation
// selectors U+180B–U+180D and U+180F, and shorthand/musical format blocks.
// IDNA silently drops invisibles: "bo<U+034F>x.example" and "bo<U+FE00>x.example"
// both map to box.example; "bo<U+180B>cher.example" maps to bocher.example.
// Reject them to keep identities distinct, including usernames without an A-label
// round-trip. Legitimate combining marks pass (NFD é = e+U+0301). textbound
// drops the same set from display snippets and rejects it in session fields via HasControl.
func hasHostControl(r rune) bool {
	if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
		return true
	}
	if unicode.Is(unicode.Cf, r) {
		return true
	}
	switch r {
	case 0x034f, 0x115f, 0x1160, 0x17b4, 0x17b5, 0x2028, 0x2029, 0x2065,
		0x180b, 0x180c, 0x180d, 0x180f:
		return true
	}
	return (r >= 0xfe00 && r <= 0xfe0f) || (r >= 0xe0100 && r <= 0xe01ef) ||
		(r >= 0x1bca0 && r <= 0x1bca3) || (r >= 0x1d173 && r <= 0x1d182)
}

// isASCIIHost reports whether host is pure ASCII (the common case, where
// ToLower is exact and IDNA processing would be a no-op round-trip).
func isASCIIHost(host string) bool {
	for _, c := range []byte(host) {
		if c >= 0x80 {
			return false
		}
	}
	return true
}

func (sshServer) Cloud() bool { return false }

// Workdir isolates sessions on one server with a fresh clone per session.
func (sshServer) Workdir() string { return remote.SessionDir + "/{repo}" }

// Provision only records how to reach the server; it must already accept your key.
func (b sshServer) Provision(_ context.Context, s *session.Session, _ Env) error {
	s.Transport, s.Addr, s.User = session.TransportSSH, b.addr, b.user
	return nil
}

// Status checks SSH reachability. sortie status reports the run.
func (sshServer) Status(ctx context.Context, s *session.Session) Status {
	st, _ := (sshServer{}).StatusErr(ctx, s)
	return st
}

// StatusErr is Status with the probe cause, so ls/status name why a
// server reads unknown (refused, timeout, handshake).
func (sshServer) StatusErr(ctx context.Context, s *session.Session) (Status, error) {
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	v, err := vm.Probe(ctx, vm.Conn{Transport: s.Transport, ID: s.ID, Addr: s.Addr, User: s.User})
	if err != nil {
		return Unknown, fmt.Errorf("probe %s: %w", s.Addr, err)
	}
	v.Close()
	return Running, nil
}

// Release has nothing to give back: the server is yours.
func (sshServer) Release(context.Context, *session.Session) error { return nil }
