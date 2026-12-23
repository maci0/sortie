package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/textbound"
)

func TestDefaultStoreXDG(t *testing.T) {
	t.Setenv("HOME", "/home/u")
	t.Setenv("XDG_STATE_HOME", "relstate")
	if got := DefaultStore().Dir; got != "/home/u/.local/state/sortie" {
		t.Errorf("relative XDG_STATE_HOME: Dir = %q", got)
	}
	t.Setenv("XDG_STATE_HOME", " /xdg/state ")
	if got := DefaultStore().Dir; got != "/xdg/state/sortie" {
		t.Errorf("padded absolute XDG_STATE_HOME: Dir = %q", got)
	}
	t.Setenv("XDG_STATE_HOME", "")
	if got := DefaultStore().Dir; got != "/home/u/.local/state/sortie" {
		t.Errorf("empty XDG_STATE_HOME: Dir = %q", got)
	}
}

func TestStateDirErr(t *testing.T) {
	// A missing home with no absolute XDG_STATE_HOME names no durable
	// store (DefaultStore's TempDir fallback would strand sessions across
	// a HOME change), so it fails like a relative value; an absolute
	// XDG_STATE_HOME needs no home. Assert only when HomeDir cannot
	// resolve via passwd.
	t.Setenv("HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	if _, herr := textbound.HomeDir(); herr != nil {
		if err := StateDirErr(); err == nil || !strings.Contains(err.Error(), "no home directory") {
			t.Errorf("StateDirErr(no home, no XDG) = %v, want no-home refusal", err)
		}
		t.Setenv("XDG_STATE_HOME", "/xdg/state")
		if err := StateDirErr(); err != nil {
			t.Errorf("StateDirErr(no home, absolute XDG) = %v, want nil", err)
		}
	}
	t.Setenv("HOME", "/home/u")
	t.Setenv("XDG_STATE_HOME", "relstate")
	if err := StateDirErr(); err == nil || !strings.Contains(err.Error(), "relative") {
		t.Errorf("StateDirErr(relative) = %v, want relative refusal", err)
	}
	t.Setenv("XDG_STATE_HOME", " /xdg/state ")
	if err := StateDirErr(); err != nil {
		t.Errorf("StateDirErr(padded abs) = %v, want nil", err)
	}
	t.Setenv("XDG_STATE_HOME", "   ")
	if err := StateDirErr(); err != nil {
		t.Errorf("StateDirErr(blank) = %v, want nil (unset)", err)
	}
}

func TestLoadRejectsUnknownAndMismatched(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	write := func(id, body string) {
		if err := os.WriteFile(filepath.Join(st.Dir, id+".json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("0101-000000", `{"id":"0101-000000","backend":"grok","bogus":1}`)
	if _, err := st.Load("0101-000000"); err == nil || !strings.Contains(err.Error(), "corrupt") {
		t.Errorf("unknown key: err = %v, want corrupt", err)
	}
	write("0102-000000", `{"id":"0102-000000","backend":"bogus"}`)
	if _, err := st.Load("0102-000000"); err == nil || !strings.Contains(err.Error(), "corrupt") {
		t.Errorf("unknown backend: err = %v, want corrupt", err)
	}
	write("0103-000000", `{"id":"0104-000000","backend":"grok"}`)
	if _, err := st.Load("0103-000000"); err == nil || !strings.Contains(err.Error(), "stored id does not match") {
		t.Errorf("id mismatch: err = %v, want corrupt", err)
	}
	write("0104-000000", `{"id":"0104-000000","backend":"grok","transport":"carrier-pigeon"}`)
	if _, err := st.Load("0104-000000"); err == nil || !strings.Contains(err.Error(), "corrupt") {
		t.Errorf("unknown transport: err = %v, want corrupt", err)
	}
	write("0105-000000", `{"id":"0105-000000","backend":"grok"}`)
	if _, err := st.Load("0105-000000"); err != nil {
		t.Errorf("legacy empty transport: %v", err)
	}
	write("0106-000000", "{\"id\":\"0106-000000\",\"backend\":\"grok\",\"branch\":\"main\\ntouch pwned\"}")
	if _, err := st.Load("0106-000000"); err == nil || !strings.Contains(err.Error(), "corrupt") {
		t.Errorf("control character in branch: err = %v, want corrupt", err)
	}
}

func TestSaveRejectsBadID(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	for _, id := range []string{"x'; touch pwned; echo '", "../evil", "a/b", "doctor", ""} {
		if err := st.Save(&Session{ID: id, Backend: "grok"}); err == nil {
			t.Errorf("Save(%q) succeeded, want error", id)
		}
	}
	if _, err := st.Load("../evil"); err == nil {
		t.Error("Load(../evil) succeeded, want error")
	}
	if err := st.Remove("../evil"); err == nil {
		t.Error("Remove(../evil) succeeded, want error")
	}
}
