package cli

import (
	"strings"
	"testing"
)

// The agent launched (Agent persisted before the address wait) but no address
// arrived, so rm --force cannot inspect the checkout. Evidence is recorded
// before Release; if Release then fails closed, the session survives for retry.
func TestRemoveForceNoAddressCloudRecordsEvidence(t *testing.T) {
	f := newFixture(t)
	f.s.Backend = "grok"
	f.s.Workdir = "/workspace"
	f.s.Transport = "tailcat"
	f.s.Agent = "agent-1"
	f.s.Addr = ""
	if err := f.app.Store.Save(f.s); err != nil {
		t.Fatal(err)
	}
	if err := f.run("rm", f.s.ID); err == nil || !strings.Contains(err.Error(), "no recorded address") || !f.app.Store.Exists(f.s.ID) {
		t.Fatalf("plain rm without an address = %v; want refusal and a saved session", err)
	}
	err := f.run("rm", "--force", f.s.ID)
	if err == nil && f.app.Store.Exists(f.s.ID) {
		t.Error("rm --force no-address kept the session after success")
	}
	if err != nil && !f.app.Store.Exists(f.s.ID) {
		t.Errorf("rm --force no-address failed (%v) yet forgot the session", err)
	}
	if b := f.droppedEvidence(t); !strings.Contains(b, "unreachable") || !strings.Contains(b, "no address") {
		t.Errorf("evidence = %q (rm err: %v), want an unreachable no-address note", b, err)
	}
}
