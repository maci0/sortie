package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/version"
)

func init() {
	addCommand((*App).diagnose, "diagnose [ID]", "Write a private local support bundle for a saved session.",
		"diagnose worker", "non_idempotent",
		[]schemaArg{idArg}, str("path"))
}

type diagnosticBundle struct {
	BundleVersion   int    `json:"bundle_version"`
	SortieVersion   string `json:"sortie_version"`
	OS              string `json:"os"`
	Arch            string `json:"arch"`
	Backend         string `json:"backend"`
	Profile         string `json:"profile"`
	Transport       string `json:"transport"`
	Rendezvous      string `json:"rendezvous"`
	AddressRecorded bool   `json:"address_recorded"`
	AgentRecorded   bool   `json:"agent_recorded"`
	Keep            bool   `json:"keep"`
}

func (a *App) diagnose(ctx context.Context, args []string) error {
	return a.withTarget(ctx, args, a.writeDiagnostics)
}

func (a *App) writeDiagnostics(s *session.Session) error {
	bundle := diagnosticBundle{
		BundleVersion: 1, OS: runtime.GOOS, Arch: runtime.GOARCH,
		Backend: s.Backend, Profile: cmp.Or(s.Profile, remote.ProfileGauntlet), Transport: s.Transport,
		AddressRecorded: s.Addr != "", AgentRecorded: s.Agent != "", Keep: s.Keep,
		SortieVersion: "unknown",
	}
	if b, err := backendFor(s); err == nil && b.Cloud() {
		bundle.Rendezvous = cmp.Or(s.Rendezvous, backend.RendezvousNtfy)
	}
	if parts, ok := version.Parse(a.Version); ok && len(parts) == 3 {
		bundle.SortieVersion = fmt.Sprintf("%d.%d.%d", parts[0], parts[1], parts[2])
	}
	dir, err := filepath.Abs(os.TempDir())
	if err != nil {
		return err
	}
	f, err := createDiagnosticFile(dir)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	if err := errors.Join(enc.Encode(bundle), f.Close()); err != nil {
		return errors.Join(err, os.Remove(f.Name()))
	}
	if a.json {
		err = a.emit(map[string]string{"path": f.Name()})
	} else {
		_, err = fmt.Fprintln(a.Out, f.Name())
	}
	if err != nil {
		return errors.Join(err, os.Remove(f.Name()))
	}
	return nil
}
