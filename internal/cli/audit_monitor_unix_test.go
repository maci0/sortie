//go:build unix

package cli

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

// The background monitor is a process of its own and logs what it does by itself.
func TestAuditMonitorProcess(t *testing.T) {
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	a := &App{Store: session.Store{Dir: filepath.Join(state, "sortie")}}
	path := filepath.Join(a.Store.Dir, "supervisor", auditID)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"Retries":-1}`), 0600); err != nil { // refused, so it ends at once
		t.Fatal(err)
	}
	plan, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer plan.Close()
	cmd := mainProcess(t, auditID)
	cmd.Args[0] = monitorName
	cmd.ExtraFiles = []*os.File{plan}
	if out, err := cmd.CombinedOutput(); cmd.ProcessState.ExitCode() != 1 {
		t.Fatalf("monitor = %v, %s", err, out)
	}
	got := auditLines(t, a)
	if len(got) != 2 || got[0].Kind != "start" || got[1].Kind != "end" || got[0].Command != "monitor" || got[0].Args[0] != auditID || *got[1].ExitCode != 1 {
		t.Errorf("monitor logged %+v", got)
	}
}

// A command on several sessions removes them through Apps of its own, which must log too.
func TestAuditBatchRemovals(t *testing.T) {
	dir, _ := fakeProvider(t, "")
	a := &App{Store: session.Store{Dir: filepath.Join(dir, "sortie")}}
	ids := []string{"20270101-000001", "20270101-000002"}
	for _, id := range ids {
		if err := a.Store.SaveNew(&session.Session{ID: id, Backend: "provider", Provider: "fake", Agent: "box", Transport: session.TransportSSH, Addr: "127.0.0.1:1", User: "u", Profile: "shell", Labels: []string{"role=web"}}); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := mainProcess(t, "batch", "--label", "role=web", "--yes", "rm").CombinedOutput(); err != nil {
		t.Fatalf("batch rm: %v, %s", err, out)
	}
	got := auditLines(t, a)
	var removed []string
	for _, e := range got {
		if e.Action == "removed" && e.Command == "batch" && e.Run == got[0].Run {
			removed = append(removed, e.Session)
		}
	}
	slices.Sort(removed)
	used := slices.Sorted(slices.Values(got[len(got)-1].Sessions))
	if !slices.Equal(removed, ids) || !slices.Equal(used, ids) {
		t.Errorf("removed %q, used %q: %+v", removed, used, got)
	}
}
