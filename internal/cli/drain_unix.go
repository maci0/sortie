//go:build unix

package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/maci0/sortie/internal/remote"
)

func (a *App) drainNomad(ctx context.Context, id string) error {
	s, err := a.resolve(ctx, id)
	if err != nil {
		return err
	}
	if s.Profile != remote.ProfileNomad || s.NomadIP == "" {
		return errors.New("drain requires a worker launched against the managed Nomad server")
	}

	dir := filepath.Join(a.Store.Dir, "nomad")
	unlock, err := lockInstallDir(ctx, dir)
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("the session's managed Nomad server is unavailable")
	}
	if err != nil {
		return err
	}
	defer unlock()
	server, err := inspectManagedNomad(dir)
	if err != nil {
		return err
	}
	if server.RPC != s.NomadIP+":4647" {
		return errors.New("the session's managed Nomad server is unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	security, err := readNomadSecurity(dir)
	if err != nil {
		return err
	}
	client, err := security.client(localNomad)
	if err != nil {
		return err
	}
	defer client.CloseIdleConnections()
	nodeID, err := requestNomadDrain(ctx, client, s.ID)
	if err != nil {
		return err
	}
	if a.json {
		return a.emit(map[string]string{"id": s.ID, "node_id": nodeID})
	}
	_, err = fmt.Fprintf(a.Out, "Drain requested for %s (%s)\n", s.ID, nodeID)
	return err
}

func requestNomadDrain(ctx context.Context, client *http.Client, sessionID string) (string, error) {
	nodeID, draining, err := readyNomadNode(ctx, client, sessionID)
	if err != nil {
		return "", err
	}
	if nodeID == "" {
		return "", errors.New("no ready Nomad node has this session ID in its metadata")
	}
	if draining {
		return nodeID, nil
	}
	body := strings.NewReader(`{"DrainSpec":{"Deadline":0,"IgnoreSystemJobs":false}}`)
	if err := nomadAPI(ctx, client, http.MethodPost, "node/"+nodeID+"/drain", body, nil); err != nil {
		return "", err
	}
	return nodeID, nil
}

func readyNomadNode(ctx context.Context, client *http.Client, sessionID string) (string, bool, error) {
	var nodes []struct{ ID, Status string }
	if err := nomadReadAPI(ctx, client, "nodes", &nodes); err != nil {
		return "", false, err
	}
	var nodeID string
	var draining bool
	for _, candidate := range nodes {
		if candidate.Status != "ready" {
			continue
		}
		if !nomadUUID.MatchString(candidate.ID) {
			return "", false, errors.New("Nomad returned an invalid node UUID")
		}
		var node struct {
			ID, Status    string
			Meta          map[string]string
			DrainStrategy *struct{}
		}
		if err := nomadReadAPI(ctx, client, "node/"+candidate.ID, &node); err != nil {
			return "", false, err
		}
		if node.ID != candidate.ID || node.Status != "ready" {
			return "", false, nomadUnavailable{errors.New("Nomad node state changed during verification")}
		}
		if node.Meta["sortie_session_id"] != sessionID {
			continue
		}
		if nodeID != "" {
			return "", false, errors.New("multiple ready Nomad nodes claim this session")
		}
		nodeID, draining = node.ID, node.DrainStrategy != nil
	}
	return nodeID, draining, nil
}
