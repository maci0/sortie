package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Backend and Transport are one pairing (Provision always sets both): a file
// contradicting it must not load, or vm dials/authenticates and
// cli/backendFor keys by Transport while doctor/prepare key by Cloud(): two
// sources of truth for one machine kind. Empty Transport stays loadable only
// with no Addr (legacy minimal files).
func TestTransportMustMatchBackend(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	bad := []*Session{
		{ID: NewID(time.Now()), Backend: "ssh", Transport: "", Addr: "example.com:22"},
		{ID: NewID(time.Now()), Backend: "ssh", Transport: TransportTailcat, Addr: "tc12345678901234567890"},
		{ID: NewID(time.Now()), Backend: "grok", Transport: TransportSSH, Addr: "example.com:22"},
		{ID: NewID(time.Now()), Backend: "agy", Transport: TransportSSH, Addr: "example.com:22"},
		{ID: NewID(time.Now()), Backend: "grok", Transport: "", Addr: "example.com:22"},
	}
	for _, s := range bad {
		if err := s.validate(); err == nil || !strings.Contains(err.Error(), "transport") {
			t.Errorf("validate accepted backend=%s transport=%q addr=%q (err %v)", s.Backend, s.Transport, s.Addr, err)
		}
		if err := st.Save(s); err == nil {
			t.Errorf("Save accepted backend=%s transport=%q addr=%q", s.Backend, s.Transport, s.Addr)
		}
	}
	good := []*Session{
		{ID: NewID(time.Now()), Backend: "ssh", Transport: TransportSSH, Addr: "example.com:22"},
		{ID: NewID(time.Now()), Backend: "grok", Transport: TransportTailcat, Addr: "tc12345678901234567890"},
		{ID: NewID(time.Now()), Backend: "grok"}, // legacy minimal, nothing to dial
		{ID: NewID(time.Now()), Backend: "ssh"},  // legacy minimal, nothing to dial
	}
	for _, s := range good {
		s.ID = NewID(time.Now())
		if err := s.validate(); err != nil {
			t.Errorf("validate rejected backend=%s transport=%q addr=%q: %v", s.Backend, s.Transport, s.Addr, err)
		}
	}
	// A crafted file with an addr but no transport is corrupt, not legacy.
	id := "0106-000000"
	if err := os.WriteFile(filepath.Join(st.Dir, id+".json"), []byte(`{"id":"0106-000000","backend":"grok","addr":"tc12345678901234567890"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Load(id); err == nil || !strings.Contains(err.Error(), "corrupt") {
		t.Errorf("Load grok empty-transport with addr err = %v, want corrupt", err)
	}
}
