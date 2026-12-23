package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/retry"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/vm"
)

// nomadUnavailable wraps a failure that a later try may not meet.
type nomadUnavailable struct{ error }

func (e nomadUnavailable) Unwrap() error { return e.error }

// waitNomadWorker waits until the worker's node is ready. A lost connection says nothing about the
// worker, so it dials again, and then adds the profile log to an error: the caller's v is closed.
func (a *App) waitNomadWorker(ctx context.Context, v *vm.VM, s *session.Session) (err error) {
	ctx, cancel := context.WithTimeout(ctx, 7*time.Minute)
	defer cancel()
	redialed := false
	defer func() {
		if !redialed {
			return
		}
		if err != nil {
			err = launchLog(v, s, err)
		}
		v.Close()
	}()
	sleep := a.Sleep
	if sleep == nil {
		sleep = retry.Sleep
	}
	var security nomadSecurity
	if s.NomadIP != "" {
		var err error
		security, err = readNomadSecurity(filepath.Join(a.Store.Dir, "nomad"))
		if err != nil {
			return err
		}
	}
	secureManaged := security.TLSDir != ""
	cmd := nomadWorkerProbe(s)
	if secureManaged {
		cmd = nomadWorkerCommand(s, ":")
	}
	for {
		out, err := v.OutputCtx(ctx, cmd)
		if err != nil {
			if ctx.Err() != nil {
				return nomadRegistrationError(s, err)
			}
			if _, exited := errors.AsType[*ssh.ExitError](err); exited {
				return fmt.Errorf("check Nomad worker registration over SSH: %w", err)
			}
			v.Close()
			// Only ctx bounds the attempts. A refused login or host key still ends them at once.
			again, err := vm.DialAttempts(ctx, connOf(s), math.MaxInt)
			if err != nil {
				return fmt.Errorf("lost the connection to the machine before the Nomad worker registered: %w", err)
			}
			v, redialed = again, true
			if err := sleep(ctx, 2*time.Second); err != nil {
				return nomadRegistrationError(s, err)
			}
			continue
		}
		if code, exited := strings.CutPrefix(out, "exited "); exited {
			return fmt.Errorf("Nomad worker exited before registration (status %s)", code)
		}
		if secureManaged {
			// Another node's change or a slow reply says nothing about this worker.
			ready, err := a.secureNomadWorkerReady(ctx, s, security)
			if err != nil && !errors.As(err, new(nomadUnavailable)) {
				return fmt.Errorf("verify managed Nomad worker: %w", err)
			}
			if ready {
				return nil
			}
		} else if nomadWorkerReady(out, s.ID) {
			return nil
		}
		if err := sleep(ctx, 2*time.Second); err != nil {
			return nomadRegistrationError(s, err)
		}
	}
}

func nomadRegistrationError(s *session.Session, err error) error {
	if s.NomadIP != "" {
		return fmt.Errorf("Nomad worker did not register with managed Nomad at %s:4647; check worker reachability to SORTIE_NOMAD_IP: %w", s.NomadIP, err)
	}
	return fmt.Errorf("Nomad worker did not register; check NOMAD_SERVERS reachability on the Nomad RPC port (usually 4647): %w", err)
}

func nomadWorkerProbe(s *session.Session) string {
	bin := `"$HOME/.sortie/nomad/` + nomadVersion + `/nomad"`
	probe := bin + " node status -self -json -address=" + nomadHTTP
	tlsDir := remote.Path(sessionDirPath(s) + "/nomad-tls")
	probe = "if [ -r " + tlsDir + "/ca.pem ]; then unset NOMAD_TOKEN; " +
		"d=" + tlsDir + `; if [ -r "$d/token" ]; then NOMAD_TOKEN=$(cat "$d/token"); export NOMAD_TOKEN; fi; ` +
		`unset NOMAD_SKIP_VERIFY NOMAD_CAPATH NOMAD_TLS_SERVER_NAME; ` + bin +
		` node status -self -json -address=` + nomadHTTPS +
		` -ca-cert="$d/ca.pem" -client-cert="$d/cert.pem" -client-key="$d/key.pem"; else ` + probe + "; fi"
	if s.Image != "" {
		args := " exec " + remote.Quote("sortie-"+s.ID) + " sh -c " + remote.Quote(probe)
		// Match launch.sh's choice of Docker client.
		probe = "if timeout 3 docker info >/dev/null 2>&1; then timeout 8 docker" + args +
			"; else timeout 8 sudo -n docker" + args + "; fi"
	} else {
		probe = "timeout 5 sh -c " + remote.Quote(probe)
	}
	return nomadWorkerCommand(s, probe)
}

func nomadWorkerCommand(s *session.Session, probe string) string {
	dir := remote.Path(sessionDirPath(s))
	return "if [ -f " + dir + "/exit-code ]; then printf 'exited '; head -c 8 " + dir +
		"/exit-code; else { " + probe + "; } 2>/dev/null || true; fi"
}

func nomadWorkerReady(out, id string) bool {
	var node struct {
		ID, Status string
		Meta       map[string]string
	}
	// A worker on a shared machine can find a different agent on port 4646.
	return json.Unmarshal([]byte(out), &node) == nil && node.ID != "" &&
		node.Status == "ready" && node.Meta["sortie_session_id"] == id
}
