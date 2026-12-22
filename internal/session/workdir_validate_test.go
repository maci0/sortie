package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// setup.sh rm -rf's Workdir before publishing a fresh clone, so Load/Save
// must pin it to the shapes backend.Workdir provisions: grok /workspace,
// agy/ssh ~/.sortie/<id>/<repo-name>. A crafted file naming "/", "~", a
// home dir or a sibling session's checkout must not load.
func TestWorkdirPinnedToProvisionedShapes(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	now := time.Date(2026, 12, 7, 15, 4, 5, 0, time.UTC)
	id := NewID(now)
	for _, wd := range []string{"/", "~", "/tmp", "~/.ssh", "~/work", "/workspace/evil", "~/.sortie/" + id, "~/.sortie/" + id + "/r/extra"} {
		body := `{"id":"` + id + `","backend":"ssh","transport":"ssh","addr":"box.example.com:22","user":"u","branch":"main","repo":"o/r","dir":"/repos/r","workdir":"` + wd + `","created":"2026-12-07T15:04:05Z"}`
		if err := os.WriteFile(filepath.Join(st.Dir, id+".json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := st.Load(id); err == nil || !strings.Contains(err.Error(), "corrupt") {
			t.Errorf("Load accepted workdir %q, err = %v", wd, err)
		}
	}
	good := []struct {
		backend, workdir string
	}{
		{"ssh", "~/.sortie/" + id + "/r"},
		{"agy", "~/.sortie/" + id + "/r"},
		{"grok", "/workspace"},
	}
	for _, g := range good {
		s := &Session{
			ID: id, Backend: g.backend, Repo: "o/r", Branch: "main",
			Dir: "/repos/r", Workdir: g.workdir, Created: now,
		}
		if g.backend == "ssh" {
			s.Transport, s.Addr = TransportSSH, "box.example.com:22"
		} else {
			s.Transport = TransportTailcat
		}
		if err := st.Save(s); err != nil {
			t.Errorf("Save %s workdir %q: %v", g.backend, g.workdir, err)
			continue
		}
		got, err := st.Load(id)
		if err != nil {
			t.Errorf("Load %s workdir %q: %v", g.backend, g.workdir, err)
			continue
		}
		if got.Workdir != g.workdir {
			t.Errorf("round-trip workdir = %q, want %q", got.Workdir, g.workdir)
		}
	}
	// Wrong-backend shape: grok's /workspace on an ssh session, and the
	// session-dir shape on a grok session.
	for _, s := range []*Session{
		{ID: id, Backend: "ssh", Transport: TransportSSH, Addr: "box.example.com:22", Repo: "o/r", Dir: "/repos/r", Workdir: "/workspace"},
		{ID: id, Backend: "grok", Transport: TransportTailcat, Repo: "o/r", Dir: "/repos/r", Workdir: "~/.sortie/" + id + "/r"},
	} {
		if err := st.Save(s); err == nil {
			t.Errorf("Save accepted cross-backend workdir %q on %s", s.Workdir, s.Backend)
		}
	}
}
