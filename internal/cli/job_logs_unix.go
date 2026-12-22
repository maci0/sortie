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
	"strings"
	"time"
)

type nomadLogOptions struct {
	job, alloc, task string
	follow, stderr   bool
}

func parseNomadLogArgs(args []string) (nomadLogOptions, error) {
	var opts nomadLogOptions
	for i := 0; i < len(args); i++ {
		flag, value, inline := strings.Cut(args[i], "=")
		switch flag {
		case "-f", "--stderr":
			if inline {
				return opts, usageErrf("%s takes no value", flag)
			}
			if flag == "--stderr" {
				opts.stderr = true
			} else {
				opts.follow = true
			}
		case "--task", "--alloc":
			if !inline {
				i++
				if i == len(args) {
					return opts, usageErrf("%s requires a value", flag)
				}
				value = args[i]
			}
			if value == "" || strings.HasPrefix(value, "-") {
				return opts, usageErrf("%s requires a value", flag)
			}
			if flag == "--task" {
				opts.task = value
			} else {
				opts.alloc = value
			}
		default:
			if opts.job != "" || !nomadJobID.MatchString(args[i]) {
				return opts, usageErrf("expected job logs [-f] [--stderr] [--alloc UUID] [--task NAME] ID")
			}
			opts.job = args[i]
		}
	}
	if opts.job == "" || (opts.alloc != "" && !nomadUUID.MatchString(opts.alloc)) {
		return opts, usageErrf("job logs requires an exact job ID and a full allocation UUID when --alloc is supplied")
	}
	return opts, nil
}

func (a *App) jobLogs(ctx context.Context, args []string) error {
	opts, err := parseNomadLogArgs(args)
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
