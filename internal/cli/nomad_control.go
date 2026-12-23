//go:build unix

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
)

const nomadStopRequest = "stop-request"
const nomadStopTimeout = 45 * time.Second

var errNomadBusy = errors.New("managed Nomad has workers or unfinished jobs, or their state could not be verified")

// The caller holds the directory lock while opening the lease and checking the server.
func inspectManagedNomad(dir string) (nomadResult, error) {
	stopped := nomadResult{Status: "stopped"}
	lease, err := textbound.OpenNoFollowRegular(filepath.Join(dir, "lease"))
	if errors.Is(err, os.ErrNotExist) {
		return stopped, nil
	}
	if err != nil {
		return nomadResult{}, err
	}
	defer lease.Close()
	err = syscall.Flock(int(lease.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		return stopped, nil
	}
	if !errors.Is(err, syscall.EWOULDBLOCK) {
		return nomadResult{}, err
	}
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
	for {
		if err := a.sleep(ctx, 200*time.Millisecond); err != nil {
			return nomadResult{}, fmt.Errorf("could not confirm managed Nomad stopped: %w", err)
		}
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
