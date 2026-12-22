package backend

import (
	"testing"

	"github.com/maci0/sortie/internal/session"
)

// Every host parseHost accepts must yield a session the store accepts and
// backendFor re-parses; a spec session validation rejects would be saved by
// SaveNew/Save, then fail Load, stranding the session. "@" in the user part
// (a@b@box) is rejected by both, so it never reaches the store.
func TestParseHostRoundTrip(t *testing.T) {
	t.Parallel()
	for _, spec := range []string{"me@box", "box", "me@box:2222", "user@[2001:db8::1]:2200"} {
		user, addr, err := parseHost(spec)
		if err != nil {
			t.Errorf("parseHost(%q) = %v, want accepted", spec, err)
			continue
		}
		s := &session.Session{ID: "20261207-150405", Backend: "ssh", Transport: session.TransportSSH, Addr: addr, User: user}
		st := session.Store{Dir: t.TempDir()}
		if err := st.Save(s); err != nil {
			t.Errorf("session.Save rejects parseHost(%q) output user=%q addr=%q: %v", spec, user, addr, err)
			continue
		}
		if _, err := st.Load(s.ID); err != nil {
			t.Errorf("session.Load rejects parseHost(%q) output user=%q addr=%q: %v", spec, user, addr, err)
		}
		// Re-parse the joined form as backendFor (internal/cli) does.
		host := addr
		if user != "" {
			host = user + "@" + host
		}
		u2, a2, err := parseHost(host)
		if err != nil || u2 != user || a2 != addr {
			t.Errorf("re-parse of %q = user %q addr %q err %v, want %q/%q", host, u2, a2, err, user, addr)
		}
	}
}
