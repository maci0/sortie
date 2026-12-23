//go:build unix

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/maci0/sortie/internal/textbound"
)

const nomadDefaultNamespace = "?namespace=default"

func (a *App) lockManagedNomad(ctx context.Context) (*http.Client, string, func(), error) {
	dir := filepath.Join(a.Store.Dir, "nomad")
	unlock, err := lockInstallDir(ctx, dir)
	stopped := errors.New("managed Nomad is stopped; run sortie nomad start")
	if errors.Is(err, os.ErrNotExist) {
		return nil, "", nil, stopped
	}
	if err != nil {
		return nil, "", nil, err
	}
	server, err := inspectManagedNomad(dir)
	if err != nil {
		unlock()
		return nil, "", nil, err
	}
	if server.Status != "running" {
		unlock()
		return nil, "", nil, stopped
	}
	security, err := readNomadSecurity(dir)
	if err != nil {
		unlock()
		return nil, "", nil, err
	}
	client, err := security.client(localNomad)
	if err != nil {
		unlock()
		return nil, "", nil, err
	}
	return client, server.HTTP, func() {
		client.CloseIdleConnections()
		unlock()
	}, nil
}

type nomadJob struct {
	nomadJobRow
	CreateIndex uint64
	Version     uint64
	Stop        bool
	TaskGroups  []struct {
		Name  string
		Count int
	}
}

func (a *App) managedJob(ctx context.Context, action string, args []string) error {
	if action == "wait" {
		return a.waitJob(ctx, args[0])
	}
	if action == "logs" {
		return a.jobLogs(ctx, args)
	}
	var hcl []byte
	if action == "run" {
		var err error
		if hcl, err = readNomadJobspec(args[0]); err != nil {
			return err
		}
	}
	client, _, unlock, err := a.lockManagedNomad(ctx)
	if err != nil {
		return err
	}
	result, err := nomadJobOperation(ctx, client, action, args, hcl)
	unlock() // before printing: a blocked pipe must not hold the lock
	if err != nil {
		return err
	}
	return a.printJobResult(result)
}

func readNomadJobspec(path string) ([]byte, error) {
	f, err := textbound.OpenNoFollowRegular(path)
	if err != nil {
		return nil, textbound.RedactFSErr(err)
	}
	defer f.Close()
	const limit = 1 << 20
	hcl, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, textbound.RedactFSErr(err)
	}
	if len(hcl) > limit {
		return nil, errors.New("Nomad jobspec exceeds 1 MiB")
	}
	return hcl, nil
}

func nomadJobOperation(ctx context.Context, client *http.Client, action string, args []string, hcl []byte) (jobResult, error) {
	switch action {
	case "run":
		id, eval, err := registerNomadJobBytes(ctx, client, hcl)
		status := "submitted"
		return jobResult{ID: &id, Status: &status, Evaluation: &eval}, err
	case "ls":
		jobs := []nomadJobRow{}
		if err := nomadReadAPI(ctx, client, "jobs"+nomadDefaultNamespace, &jobs); err != nil {
			return jobResult{}, err
		}
		if jobs == nil {
			jobs = []nomadJobRow{}
		}
		return jobResult{Jobs: jobs}, nil
	case "stop":
		id, status := args[0], "stopped"
		if _, err := readNomadJob(ctx, client, id); err != nil {
			return jobResult{}, err
		}
		var response struct{ EvalID string }
		if err := nomadAPI(ctx, client, http.MethodDelete, "job/"+id+nomadDefaultNamespace, nil, &response); err != nil {
			return jobResult{}, err
		}
		return jobResult{ID: &id, Status: &status, Evaluation: &response.EvalID}, nil
	}
	return jobResult{}, usageErrf("unknown job operation")
}

func (a *App) printJobResult(result jobResult) error {
	if a.json {
		return a.emit(result)
	}
	if result.ID != nil {
		if result.Evaluation != nil && *result.Evaluation != "" {
			_, err := fmt.Fprintln(a.Out, *result.ID, *result.Status, *result.Evaluation)
			return err
		}
		_, err := fmt.Fprintln(a.Out, *result.ID, *result.Status)
		return err
	}
	for _, job := range result.Jobs {
		if _, err := fmt.Fprintf(a.Out, "%q\t%q\t%q\n", job.ID, job.Type, job.Status); err != nil {
			return err
		}
	}
	return nil
}

func registerNomadJob(ctx context.Context, client *http.Client, path string) (string, string, error) {
	hcl, err := readNomadJobspec(path)
	if err != nil {
		return "", "", err
	}
	return registerNomadJobBytes(ctx, client, hcl)
}

func registerNomadJobBytes(ctx context.Context, client *http.Client, hcl []byte) (string, string, error) {
	parse, err := json.Marshal(struct {
		JobHCL       string
		Canonicalize bool
	}{string(hcl), true})
	if err != nil {
		return "", "", err
	}
	var job json.RawMessage
	if err := nomadAPI(ctx, client, http.MethodPost, "jobs/parse"+nomadDefaultNamespace, bytes.NewReader(parse), &job); err != nil {
		return "", "", fmt.Errorf("parse Nomad HCL jobspec: %w", err)
	}
	var spec struct{ ID, Namespace, Region string }
	if err := json.Unmarshal(job, &spec); err != nil {
		return "", "", err
	}
	if !nomadJobID.MatchString(spec.ID) || (spec.Namespace != "" && spec.Namespace != "default") || (spec.Region != "" && spec.Region != "global") {
		return "", "", errors.New("jobspec needs a valid job ID, default namespace and global region")
	}
	registration, err := json.Marshal(struct{ Job json.RawMessage }{job})
	if err != nil {
		return "", "", err
	}
	var response struct{ EvalID string }
	if err := nomadAPI(ctx, client, http.MethodPost, "jobs"+nomadDefaultNamespace, bytes.NewReader(registration), &response); err != nil {
		return "", "", fmt.Errorf("submit Nomad job: %w", err)
	}
	return spec.ID, response.EvalID, nil
}

func readNomadJob(ctx context.Context, client *http.Client, id string) (nomadJob, error) {
	var job nomadJob
	if err := nomadReadAPI(ctx, client, "job/"+id+nomadDefaultNamespace, &job); err != nil {
		return job, err
	}
	if job.ID != id {
		return job, errors.New("Nomad did not return the exact job ID")
	}
	return job, nil
}

type nomadJobAlloc struct {
	ID, Name, TaskGroup, ClientStatus string
	CreateIndex, JobVersion           uint64
	TaskStates                        map[string]json.RawMessage
}

func readNomadJobAllocs(ctx context.Context, client *http.Client, id string) ([]nomadJobAlloc, error) {
	// Thousands of allocations outgrow the timeout for small reads.
	long := *client
	long.Timeout = 30 * time.Second
	var allocs []nomadJobAlloc
	err := nomadReadAPI(ctx, &long, "job/"+id+"/allocations"+nomadDefaultNamespace, &allocs)
	return allocs, err
}

func (a *App) waitJob(ctx context.Context, id string) error {
	var initial *nomadJob
	var failing time.Time
	for {
		var job nomadJob
		var done bool
		client, _, unlock, err := a.lockManagedNomad(ctx)
		if err == nil {
			job, done, err = checkNomadJob(ctx, client, id, initial)
			unlock()
		}
		if errors.As(err, new(nomadUnavailable)) {
			if failing.IsZero() {
				failing = a.now()
			}
			if a.now().Sub(failing) >= waitOutage {
				return err
			}
			if err := a.sleep(ctx, time.Second); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		failing = time.Time{}
		if done {
			status := "complete"
			return a.printJobResult(jobResult{ID: &id, Status: &status})
		}
		initial = &job
		if err := a.sleep(ctx, time.Second); err != nil {
			return err
		}
	}
}

func checkNomadJob(ctx context.Context, client *http.Client, id string, initial *nomadJob) (nomadJob, bool, error) {
	job, err := readNomadJob(ctx, client, id)
	if err != nil {
		return job, false, err
	}
	if job.Type != "batch" {
		return job, false, errors.New("job wait requires a batch job")
	}
	if initial != nil && (job.CreateIndex != initial.CreateIndex || job.Version != initial.Version) {
		return job, false, errors.New("job changed while waiting")
	}
	if job.Stop {
		return job, false, errors.New("Nomad job was stopped")
	}
	if job.Status != "dead" {
		return job, false, nil
	}
	allocs, err := readNomadJobAllocs(ctx, client, id)
	if err != nil {
		return job, false, err
	}
	if err := completedNomadJob(job, allocs); err != nil {
		return job, false, err
	}
	confirmed, err := readNomadJob(ctx, client, id)
	if err != nil {
		return job, false, err
	}
	if confirmed.Stop || confirmed.Status != "dead" || confirmed.CreateIndex != job.CreateIndex || confirmed.Version != job.Version {
		return job, false, errors.New("job changed while checking completion")
	}
	return job, true, nil
}

func completedNomadJob(job nomadJob, allocs []nomadJobAlloc) error {
	latest := map[string]nomadJobAlloc{}
	for _, alloc := range allocs {
		if previous, ok := latest[alloc.Name]; alloc.JobVersion == job.Version && (!ok || alloc.CreateIndex > previous.CreateIndex) {
			latest[alloc.Name] = alloc
		}
	}
	completed := map[string]int{}
	for _, alloc := range latest {
		if alloc.ClientStatus == "complete" {
			completed[alloc.TaskGroup]++
		}
	}
	if len(latest) == 0 || len(job.TaskGroups) == 0 {
		return errors.New("Nomad job ended without completing its allocations")
	}
	for _, group := range job.TaskGroups {
		if completed[group.Name] < group.Count {
			return fmt.Errorf("Nomad job ended with %d of %d allocations complete in group %q", completed[group.Name], group.Count, group.Name)
		}
	}
	return nil
}
