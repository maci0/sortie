//go:build unix

package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

type nomadLogOptions struct {
	job, alloc, task string
	follow, stderr   bool
}

func (a *App) parseNomadLogArgs(args []string) (nomadLogOptions, error) {
	var opts nomadLogOptions
	fs := flag.NewFlagSet("job", flag.ContinueOnError)
	fs.BoolVar(&opts.follow, "follow", false, "follow the log")
	fs.BoolVar(&opts.follow, "f", false, "short for --follow")
	fs.BoolVar(&opts.stderr, "stderr", false, "read stderr")
	fs.StringVar(&opts.alloc, "alloc", "", "allocation UUID")
	fs.StringVar(&opts.task, "task", "", "task name")
	operands, _, err := a.parseMixed(fs, args)
	if err != nil {
		return opts, err
	}
	fs.Visit(func(f *flag.Flag) {
		value := f.Value.String()
		if (f.Name == "alloc" || f.Name == "task") && (value == "" || value[0] == '-') {
			err = usageErrf("--%s needs a value", f.Name)
		}
	})
	if err != nil {
		return opts, err
	}
	if len(operands) != 1 || !nomadJobID.MatchString(operands[0]) {
		return opts, usageErrf("expected job logs [-f] [--stderr] [--alloc UUID] [--task NAME] ID")
	}
	opts.job = operands[0]
	if opts.alloc != "" && !nomadUUID.MatchString(opts.alloc) {
		return opts, usageErrf("--alloc needs a full allocation UUID")
	}
	return opts, nil
}

func (a *App) jobLogs(ctx context.Context, args []string) error {
	opts, err := a.parseNomadLogArgs(args)
	if err != nil {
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
		defer logClient.CloseIdleConnections()
	}
	resp, err := logClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			return nil, errors.New("Nomad allocation logs are unavailable on the client")
		}
		return nil, fmt.Errorf("Nomad allocation logs: HTTP %d", resp.StatusCode)
	}
	return resp.Body, nil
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
