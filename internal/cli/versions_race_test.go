package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/maci0/sortie/internal/vm"
)

// ls probes machines for seconds after loading every session; a concurrent rm or update of a
// session in that window must not be undone by the version refresh saving its stale copy.
func TestRefreshVersionsKeepsConcurrentChanges(t *testing.T) {
	f := newFixture(t)
	bin := filepath.Join(f.remoteD, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, ver := range map[string]string{"gauntlet": "1.2.0", "microagent": "0.3.0"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\necho "+name+" "+ver+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	v, err := vm.Dial(ctx, connOf(f.s))
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()

	stale := *f.s
	// A running rm or launch owns the record: saving here could bring back what it is about to remove.
	op, _, err := f.app.lockOperation(f.s.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.app.refreshVersionsOn(ctx, v, &stale)
	if got, err := f.app.Store.Load(f.s.ID); err != nil || got.GauntletVersion != f.s.GauntletVersion {
		t.Errorf("refresh during another operation saved %+v, %v", got, err)
	}
	op.unlock()

	fresh := *f.s
	fresh.DeployKeyID = 42
	if err := f.app.Store.Save(&fresh); err != nil {
		t.Fatal(err)
	}
	f.app.refreshVersionsOn(ctx, v, &stale)
	got, err := f.app.Store.Load(f.s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.DeployKeyID != 42 || got.GauntletVersion != "v1.2.0" || got.MicroagentVersion != "v0.3.0" {
		t.Errorf("after refresh: deploy key %d, versions %s %s; want 42 kept and v1.2.0 v0.3.0", got.DeployKeyID, got.GauntletVersion, got.MicroagentVersion)
	}

	if err := f.app.Store.Remove(f.s.ID); err != nil {
		t.Fatal(err)
	}
	stale = *f.s
	f.app.refreshVersionsOn(ctx, v, &stale)
	if f.app.Store.Exists(f.s.ID) {
		t.Error("the version refresh brought back a session rm removed")
	}
}
