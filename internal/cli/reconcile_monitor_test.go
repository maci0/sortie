//go:build unix

package cli

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

func TestReconcileLeavesFailureToLiveMonitor(t *testing.T) {
	a, s, _ := streamCmdFixture(t)
	j := job{run: runFlags{name: "worker", labels: []string{"compose=test", "compose-slot=worker"}, profile: "bench"}}
	s.Name, s.Profile, s.Labels = j.run.name, j.run.profile, j.run.labels
	exit := func(code string) {
		t.Helper()
		if err := a.streamCmd(t.Context(), s, "mkdir -p "+qSessionDir(s)+" && echo "+code+" > "+qSessionDir(s)+"/exit-code"); err != nil {
			t.Fatal(err)
		}
	}
	exit("7")
	path := filepath.Join(a.Store.Dir, "supervisor", s.ID)
	if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	state := func() workerState {
		return a.reconcileStatesWith(t.Context(), []job{j}, []*session.Session{s}, nil)[s.ID]
	}
	if got := state(); got != (workerState{true, "exited 7"}) {
		t.Fatalf("monitor stopped: %+v", got)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if got := state(); got.replace || got.reason != "held: restart monitor is active" {
		t.Fatalf("monitor running: %+v", got)
	}
	exit("0")
	if got := state(); got != (workerState{true, "exited 0"}) {
		t.Fatalf("completed worker: %+v", got)
	}
}
