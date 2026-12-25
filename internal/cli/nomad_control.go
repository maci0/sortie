//go:build unix

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
)

const nomadStopRequest = "stop-request"
const nomadStopTimeout = 45 * time.Second

var errNomadBusy = errors.New("managed Nomad has workers or unfinished jobs, or their state could not be verified")

// openNomadLease returns the lease while a server or its supervisor holds it, nil if none runs.
func openNomadLease(dir string) (*os.File, error) {
	lease, err := textbound.OpenNoFollowRegular(filepath.Join(dir, "lease"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	err = syscall.Flock(int(lease.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return lease, nil
	}
	return nil, errors.Join(err, lease.Close())
}

// The caller holds the directory lock while opening the lease and checking the server.
func inspectManagedNomad(dir string) (nomadResult, error) {
	lease, err := openNomadLease(dir)
	if err != nil {
		return nomadResult{}, err
	}
	if lease == nil {
		return nomadResult{Status: "stopped"}, nil
	}
	defer lease.Close()
	const nameLen = len("sortie-") + 12
	name, err := io.ReadAll(io.LimitReader(lease, int64(nameLen+1)))
	if err != nil || len(name) != nameLen || !strings.HasPrefix(string(name), "sortie-") {
		return nomadResult{}, errors.New("could not read managed Nomad lease identity")
	}
	security, err := readNomadSecurity(dir)
	if err != nil {
		return nomadResult{}, err
	}
	client, err := security.client(localNomad)
	if err != nil {
		return nomadResult{}, err
	}
	defer client.CloseIdleConnections()
	var failed error
	rpc := nomadLeader(string(name), func(path string, v any) bool {
		failed = nomadReadAPI(context.Background(), client, path, v)
		return failed == nil
	})
	if failed != nil {
		return nomadResult{}, fmt.Errorf("could not verify ownership of the local Nomad server: %w", failed)
	}
	if rpc == "" {
		return nomadResult{}, errors.New("could not verify ownership of the local Nomad server")
	}
	return nomadResult{Status: "running", HTTP: security.address(), RPC: rpc}, nil
}

func (a *App) nomadControl(ctx context.Context, stop bool) (nomadResult, error) {
	dir := filepath.Join(a.Store.Dir, "nomad")
	unlock, err := lockInstallDir(ctx, dir)
	if errors.Is(err, os.ErrNotExist) {
		return nomadResult{Status: "stopped"}, nil
	}
	if err != nil {
		return nomadResult{}, err
	}
	request := filepath.Join(dir, nomadStopRequest)
	result, err := func() (nomadResult, error) {
		defer unlock()
		result, err := inspectManagedNomad(dir)
		if err != nil || !stop || result.Status == "stopped" {
			return result, err
		}
		security, err := readNomadSecurity(dir)
		if err != nil {
			return result, err
		}
		client, err := security.client(localNomad)
		if err != nil {
			return result, err
		}
		defer client.CloseIdleConnections()
		if nomadBusy(a.Store, nomadReader(client)) {
			return result, errNomadBusy
		}
		name, err := os.ReadFile(filepath.Join(dir, "lease"))
		if err != nil {
			return result, err
		}
		// Without ps, the supervisor may still answer.
		if processes, err := exec.CommandContext(ctx, "ps", "-xww", "-o", "pid=", "-o", "ppid=", "-o", "args=").Output(); err == nil {
			if pid := orphanedNomad(string(processes), string(name)); pid != 0 {
				return a.endOrphanedNomad(ctx, dir, pid)
			}
		}
		if pending, err := nomadStopPending(request); err != nil {
			return result, err
		} else if pending {
			return result, errors.New("managed Nomad stop is already pending")
		}
		f, err := os.OpenFile(request, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return result, fmt.Errorf("request managed Nomad stop: %w", err)
		}
		return result, f.Close()
	}()
	if err != nil || !stop || result.Status == "stopped" {
		return result, err
	}
	ctx, cancel := context.WithTimeout(ctx, nomadStopTimeout)
	defer cancel()
	delay := 200 * time.Millisecond
	for {
		if err := a.sleep(ctx, delay); err != nil {
			return nomadResult{}, fmt.Errorf("could not confirm managed Nomad stopped: %w", err)
		}
		delay = min(delay*2, time.Second)
		unlock, err := lockInstallDir(ctx, dir)
		if err != nil {
			return nomadResult{}, err
		}
		result, err := inspectManagedNomad(dir)
		_, pending := os.Stat(request)
		unlock()
		if err != nil || result.Status == "stopped" {
			return result, err
		}
		if errors.Is(pending, os.ErrNotExist) {
			return nomadResult{}, errNomadBusy
		}
		if pending != nil {
			return nomadResult{}, pending
		}
	}
}

// orphanedNomad finds the server called name in processes (PID, parent PID and arguments per line). It
// returns 0 if there is none or its supervisor still runs. Only a supervisor accepts a stop request,
// and only Linux ends the server when it is killed.
func orphanedNomad(processes, name string) int {
	var pid int
	var parent string
	supervisors := map[string]bool{}
	for line := range strings.Lines(processes) {
		f := strings.Fields(line)
		switch {
		case len(f) < 3:
		case f[2] == supervisor:
			supervisors[f[0]] = true
		case slices.Contains(f, "-config=server.hcl") && f[len(f)-2] == "-node="+name:
			pid, _ = strconv.Atoi(f[0])
			parent = f[1]
		}
	}
	if supervisors[parent] {
		return 0
	}
	return pid
}

// endOrphanedNomad ends the server as its supervisor would. The caller holds the directory lock.
func (a *App) endOrphanedNomad(ctx context.Context, dir string, pid int) (nomadResult, error) {
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
		return nomadResult{}, fmt.Errorf("stop managed Nomad process %d: %w", pid, err)
	}
	ctx, cancel := context.WithTimeout(ctx, nomadStopTimeout)
	defer cancel()
	delay := 200 * time.Millisecond
	for {
		lease, err := openNomadLease(dir)
		if err != nil {
			return nomadResult{}, err
		}
		if lease == nil {
			return nomadResult{Status: "stopped"}, nil
		}
		lease.Close()
		if err := a.sleep(ctx, delay); err != nil {
			return nomadResult{}, fmt.Errorf("could not confirm managed Nomad process %d stopped: %w", pid, err)
		}
		delay = min(delay*2, time.Second)
	}
}

// The directory lock serializes request expiry with starts and acceptance.
func nomadStopPending(request string) (bool, error) {
	info, err := os.Stat(request)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if time.Since(info.ModTime()) <= nomadStopTimeout {
		return true, nil
	}
	return false, os.Remove(request)
}

func acceptNomadStopRequest(ctx context.Context, dir, name string, store session.Store) (func(), bool) {
	request := filepath.Join(dir, nomadStopRequest)
	if _, err := os.Stat(request); err != nil {
		return nil, false
	}
	unlock, err := lockInstallDir(ctx, dir)
	if err != nil {
		return nil, false
	}
	pending, err := nomadStopPending(request)
	if err != nil || !pending {
		unlock()
		return nil, false
	}
	if !canAcceptNomadStop(dir, name, store) {
		_ = os.Remove(request)
		unlock()
		return nil, false
	}
	return unlock, true
}

func canAcceptNomadStop(dir, name string, store session.Store) bool {
	security, err := readNomadSecurity(dir)
	if err != nil {
		return false
	}
	client, err := security.client(localNomad)
	if err != nil {
		return false
	}
	defer client.CloseIdleConnections()
	read := nomadReader(client)
	return nomadLeader(name, read) != "" && !nomadBusy(store, read)
}
