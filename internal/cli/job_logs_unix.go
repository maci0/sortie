//go:build unix

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

func (a *App) jobLogs(ctx context.Context, args []string) error {
	opts, err := a.parseNomadLogArgs(args)
	if opts.help || err != nil {
		return err
	}
	client, address, unlock, err := a.lockManagedNomad(ctx)
	if err != nil {
		return err
	}
	body, err := openNomadJobLog(ctx, client, address, opts)
	unlock()
	if err != nil {
		return err
	}
	defer body.Close()
	_, err = io.Copy(a.Out, body)
	if err == nil && opts.follow && ctx.Err() == nil {
		// Nomad follows a finished task, too, and reports no error when it loses the worker.
		return errors.New("Nomad ended the log stream: its server stopped or lost the worker; run the command again to read the log from the start")
	}
	return err
}

func openNomadJobLog(ctx context.Context, client *http.Client, address string, opts nomadLogOptions) (io.ReadCloser, error) {
	job, err := readNomadJob(ctx, client, opts.job)
	if err != nil {
		return nil, err
	}
	allocs, err := readNomadJobAllocs(ctx, client, opts.job)
	if err != nil {
		return nil, err
	}
	alloc, task, err := selectNomadLog(job, allocs, opts)
	if err != nil {
		return nil, err
	}
	stream := "stdout"
	if opts.stderr {
		stream = "stderr"
	}
	query := url.Values{
		"namespace": {"default"}, "task": {task}, "type": {stream},
		"follow": {strconv.FormatBool(opts.follow)}, "plain": {"true"}, "origin": {"start"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address+"/v1/client/fs/logs/"+alloc+"?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	// The client's timeout would cut the body off. Nomad sends a followed log's headers with its
	// first byte, so only a snapshot can expect them soon.
	logClient := *client
	logClient.Timeout = 0
	if !opts.follow {
		switch transport := client.Transport.(type) {
		case *secureNomadTransport:
			streamTransport := *transport
			streamTransport.Transport = transport.Transport.Clone()
			streamTransport.ResponseHeaderTimeout = 10 * time.Second
			logClient.Transport = &streamTransport
		case *http.Transport:
			streamTransport := transport.Clone()
			streamTransport.ResponseHeaderTimeout = 10 * time.Second
			logClient.Transport = streamTransport
		}
	}
	resp, err := logClient.Do(req)
	if err != nil {
		logClient.CloseIdleConnections()
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		logClient.CloseIdleConnections()
		if resp.StatusCode == http.StatusNotFound {
			return nil, errors.New("Nomad allocation logs are unavailable on the client")
		}
		return nil, fmt.Errorf("Nomad allocation logs: HTTP %d", resp.StatusCode)
	}
	return &nomadLogBody{ReadCloser: resp.Body, cleanup: logClient.CloseIdleConnections}, nil
}

type nomadLogBody struct {
	io.ReadCloser
	cleanup func()
}

func (b *nomadLogBody) Close() error {
	err := b.ReadCloser.Close()
	if b.cleanup != nil {
		b.cleanup()
		b.cleanup = nil
	}
	return err
}

func selectNomadLog(job nomadJob, allocs []nomadJobAlloc, opts nomadLogOptions) (string, string, error) {
	var selected nomadJobAlloc
	for _, alloc := range allocs {
		if opts.alloc != "" {
			if alloc.ID != opts.alloc {
				continue
			}
		} else if alloc.JobVersion != job.Version {
			continue
		}
		if opts.task != "" {
			if _, ok := alloc.TaskStates[opts.task]; !ok {
				continue
			}
		} else if len(alloc.TaskStates) == 0 {
			continue
		}
		if selected.ID == "" || alloc.CreateIndex > selected.CreateIndex || (alloc.CreateIndex == selected.CreateIndex && alloc.ID < selected.ID) {
			selected = alloc
		}
	}
	if !nomadUUID.MatchString(selected.ID) {
		return "", "", errors.New("no matching job allocation with logs")
	}
	task := opts.task
	if task == "" {
		if len(selected.TaskStates) != 1 {
			return "", "", errors.New("allocation has multiple tasks; specify --task")
		}
		for name := range selected.TaskStates {
			task = name
		}
	}
	return selected.ID, task, nil
}
