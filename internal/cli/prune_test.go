package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/session"
)

// prune forgets only sessions whose agent the provider confirms archived or
// cancelled, and keeps one whose deploy key it cannot delete (no GitHub
// token), so the key is never stranded.
func TestPruneForgetsOnlyConfirmedStoppedSessions(t *testing.T) {
	noGhStub(t)

	st := session.Store{Dir: t.TempDir()}
	for _, s := range []*session.Session{
		{ID: "20261209-100000", Backend: "grok", Agent: "bc-archived", Dir: "/tmp", Repo: "o/r", Profile: "k0s"},
		{ID: "20261209-110000", Backend: "grok", Agent: "bc-keyed", Dir: "/tmp", Repo: "o/r", DeployKeyID: 42},
		{ID: "20261209-120000", Backend: "grok", Agent: "bc-live", Dir: "/tmp", Repo: "o/r", Profile: "k0s"},
	} {
		if err := st.Save(s); err != nil {
			t.Fatal(err)
		}
	}
	old := prunable
	t.Cleanup(func() { prunable = old })
	prunable = func(_ context.Context, _ backend.Backend, s *session.Session) (bool, error) {
		return s.Agent != "bc-live", nil
	}

	// Without --yes, prune previews eligible sessions without removing them.
	dryOut, dryErr, dryCode := runJSON(t, st, "-o", "json", "prune")
	if dryCode != 0 || dryErr != "" {
		t.Fatalf("prune preview: code %d, stderr %q", dryCode, dryErr)
	}
	var plan struct {
		Targets []string `json:"targets"`
		DryRun  bool     `json:"dry_run"`
	}
	if err := json.Unmarshal([]byte(dryOut), &plan); err != nil || !plan.DryRun || len(plan.Targets) != 2 {
		t.Fatalf("prune preview = %q, %v", dryOut, err)
	}
	if !st.Exists("20261209-100000") || !st.Exists("20261209-110000") {
		t.Fatal("prune without --yes removed sessions")
	}

	out, errOut, code := runJSON(t, st, "-o", "json", "prune", "--yes")
	if code == 0 {
		t.Errorf("prune exit 0, want an error for the session whose deploy key needs a token")
	}
	if !strings.Contains(errOut, "20261209-110000") || !strings.Contains(errOut, "GitHub token") {
		t.Errorf("stderr = %q, want the keyed session's token error", errOut)
	}
	var got struct {
		Removed []string `json:"removed"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("stdout %q: %v", out, err)
	}
	if len(got.Removed) != 1 || got.Removed[0] != "20261209-100000" {
		t.Errorf("removed = %q, want only the archived session", got.Removed)
	}
	for id, want := range map[string]bool{"20261209-100000": false, "20261209-110000": true, "20261209-120000": true} {
		if st.Exists(id) != want {
			t.Errorf("session %s kept = %t, want %t", id, st.Exists(id), want)
		}
	}
}

// prune probes every stored session through the worker pool and reports the
// failures in store order (newest first), whatever order the probes finish in.
func TestPruneProbesEverySessionAndOrdersErrors(t *testing.T) {
	st := session.Store{Dir: t.TempDir()}
	for _, id := range []string{"20261209-100000", "20261209-110000", "20261209-120000"} {
		created, cerr := time.Parse("20060102-150405", id)
		if cerr != nil {
			t.Fatal(cerr)
		}
		s := &session.Session{ID: id, Backend: "grok", Agent: "bc-" + id, Dir: "/tmp", Repo: "o/r", Profile: "k0s", Created: created}
		if err := st.Save(s); err != nil {
			t.Fatal(err)
		}
	}
	old := prunable
	t.Cleanup(func() { prunable = old })
	var mu sync.Mutex
	probed := map[string]bool{}
	// The newest session's probe finishes last: a pool that appended results as they arrive
	// would report the oldest failure first, the reverse of the store order.
	oldestProbed := make(chan struct{})
	prunable = func(_ context.Context, _ backend.Backend, s *session.Session) (bool, error) {
		mu.Lock()
		probed[s.ID] = true
		mu.Unlock()
		switch s.ID {
		case "20261209-100000":
			defer close(oldestProbed)
			return false, errors.New("provider unreadable")
		case "20261209-120000":
			select {
			case <-oldestProbed:
			case <-time.After(5 * time.Second): // one probe worker would otherwise block here
			}
			return false, errors.New("provider unreadable")
		}
		return false, nil
	}
	_, errOut, code := runJSON(t, st, "-o", "json", "prune", "--yes")
	if code == 0 {
		t.Errorf("prune exit 0, want an error for the unreadable sessions")
	}
	if len(probed) != 3 {
		t.Errorf("probed %d sessions %v, want all 3", len(probed), probed)
	}
	newest, oldest := strings.Index(errOut, "20261209-120000"), strings.Index(errOut, "20261209-100000")
	if newest < 0 || oldest < 0 || newest > oldest {
		t.Errorf("stderr = %q, want the newest failure first", errOut)
	}
}

// One agent the provider cannot report on must not hide what --yes would forget.
func TestPrunePreviewListsSessionsBesideUnreadableOne(t *testing.T) {
	st := session.Store{Dir: t.TempDir()}
	for _, s := range []*session.Session{
		{ID: "20261209-100000", Backend: "grok", Agent: "bc-archived", Dir: "/tmp", Repo: "o/r", Profile: "k0s"},
		{ID: "20261209-110000", Backend: "grok", Agent: "bc-expired", Dir: "/tmp", Repo: "o/r", Profile: "k0s"},
	} {
		if err := st.Save(s); err != nil {
			t.Fatal(err)
		}
	}
	old := prunable
	t.Cleanup(func() { prunable = old })
	prunable = func(_ context.Context, _ backend.Backend, s *session.Session) (bool, error) {
		if s.Agent == "bc-expired" {
			return false, errors.New("Cloud Agent has expired")
		}
		return true, nil
	}
	for _, format := range []string{"text", "json"} {
		out, errOut, code := runJSON(t, st, "-o", format, "prune")
		if code != 1 || !strings.Contains(errOut, "20261209-110000") || !strings.Contains(errOut, "expired") {
			t.Errorf("%s preview: code %d, stderr %q, want exit 1 and the unreadable session", format, code, errOut)
		}
		if !strings.Contains(out, "20261209-100000") || strings.Contains(out, "20261209-110000") {
			t.Errorf("%s preview = %q, want only the archived session", format, out)
		}
	}
}

// A record this version cannot read may be of an archived session, too: prune names it, keeps it and handles
// the rest, like a session its provider cannot report on.
func TestPruneBesideUnreadableRecord(t *testing.T) {
	st := session.Store{Dir: t.TempDir()}
	const archived, newer = "20261209-100000", "20261209-110000"
	path := filepath.Join(st.Dir, newer+".json")
	record := `{"id":"` + newer + `","backend":"grok","agent":"bc-newer","field_of_a_newer_version":"x"}`
	if err := os.WriteFile(path, []byte(record), 0o600); err != nil {
		t.Fatal(err)
	}
	old := prunable
	t.Cleanup(func() { prunable = old })
	prunable = func(context.Context, backend.Backend, *session.Session) (bool, error) { return true, nil }
	prune := func(want string, args ...string) {
		t.Helper()
		out, errOut, code := runJSON(t, st, args...)
		if code != 1 || out != want || !strings.Contains(errOut, "session "+newer+" is corrupt") {
			t.Errorf("%v: code %d, stdout %q, stderr %q, want exit 1, %q and the unreadable record", args, code, out, errOut, want)
		}
	}
	prune("", "-o", "json", "prune", "--yes") // nothing it can read
	if err := st.Save(&session.Session{ID: archived, Backend: "grok", Agent: "bc-archived", Dir: "/tmp", Repo: "o/r", Profile: "k0s"}); err != nil {
		t.Fatal(err)
	}
	prune("Dry run. Use sortie prune --yes to forget these sessions.\n"+archived+"\n", "prune")
	prune(`{"dry_run":true,"targets":["`+archived+`"]}`+"\n", "-o", "json", "prune")
	prune(`{"removed":["`+archived+`"]}`+"\n", "-o", "json", "prune", "--yes")
	if got, err := os.ReadFile(path); err != nil || string(got) != record || st.Exists(archived) {
		t.Errorf("record %q, %v, archived session kept = %t", got, err, st.Exists(archived))
	}
}

// A refused rm changes nothing at the provider, so once the agent is archived prune forgets the session as
// its preview says. A pending release has its conversation still to delete: preview and --yes both refuse.
func TestPruneAfterRefusedRemoval(t *testing.T) {
	st := session.Store{Dir: t.TempDir()}
	a := &App{Store: st, Out: io.Discard, Err: io.Discard}
	const refused, drained = "20261209-100000", "20261209-110000"
	for id, phase := range map[string]operationPhase{refused: opCleaning, drained: opDrained} {
		s := &session.Session{ID: id, Backend: "grok", Agent: "bc-" + id, Dir: "/tmp", Repo: "o/r", Profile: "k0s"}
		if err := st.Save(s); err != nil {
			t.Fatal(err)
		}
		op, _, err := a.lockOperation(id)
		if err != nil {
			t.Fatal(err)
		}
		err = op.mark(s, phase)
		op.unlock()
		if err != nil {
			t.Fatal(err)
		}
	}
	old := prunable
	t.Cleanup(func() { prunable = old })
	prunable = func(context.Context, backend.Backend, *session.Session) (bool, error) { return true, nil }
	for _, args := range [][]string{{"-o", "json", "prune"}, {"-o", "json", "prune", "--yes"}} {
		out, errOut, code := runJSON(t, st, args...)
		if !strings.Contains(out, refused) || strings.Contains(out, drained) {
			t.Errorf("%v = %q, want only %s", args, out, refused)
		}
		if code != 1 || !strings.Contains(errOut, "sortie rm "+drained) || strings.Contains(errOut, refused+" has") {
			t.Errorf("%v: code %d, stderr %q, want a pointer to sortie rm %s", args, code, errOut, drained)
		}
	}
	if st.Exists(refused) || !st.Exists(drained) {
		t.Errorf("kept: refused %t, drained %t, want only the pending release", st.Exists(refused), st.Exists(drained))
	}
}
