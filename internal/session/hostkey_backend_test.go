package session

import "testing"

// host_key replaces known_hosts verification at dial, and only
// provider.Provision records one, so a file naming any other backend is
// refused, not dialled.
func TestHostKeyOnSSHBackendRefused(t *testing.T) {
	hk := testSSHPubKey(t)
	st := Store{Dir: t.TempDir()}
	s := Session{
		ID:        "20261210-130000",
		Backend:   "ssh",
		Transport: TransportSSH,
		Addr:      "10.0.0.5:22",
		HostKey:   hk,
	}
	if err := s.validate(); err == nil {
		t.Errorf("validate accepted host_key on the ssh backend: %+v", s)
	}
	if err := st.Save(&s); err == nil {
		t.Errorf("Save accepted host_key on the ssh backend: %+v", s)
	}
}
