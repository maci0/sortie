//go:build unix

package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestJobRunParsesThenRegistersHCL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "job.nomad.hcl")
	const hcl = `job "gpu-test" {}`
	if err := os.WriteFile(path, []byte(hcl), 0600); err != nil {
		t.Fatal(err)
	}
	for _, namespace := range []string{"default", "other"} {
		t.Run(namespace, func(t *testing.T) {
			var paths []string
			client := &http.Client{Transport: nomadTestTransport(func(r *http.Request) (string, error) {
				paths = append(paths, r.URL.Path)
				if r.Method != http.MethodPost || r.URL.Query().Get("namespace") != "default" {
					t.Fatalf("request %v", r)
				}
				switch r.URL.Path {
				case "/v1/jobs/parse":
					var body struct {
						JobHCL       string
						Canonicalize bool
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.JobHCL != hcl || !body.Canonicalize {
						t.Fatalf("parse body %+v, %v", body, err)
					}
					return `{"ID":"gpu-test","Namespace":"` + namespace + `","Region":"global","TaskGroups":[{"Name":"gpu"}]}`, nil
				case "/v1/jobs":
					var body struct {
						Job struct {
							ID, Namespace string
							TaskGroups    []struct{ Name string }
						}
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Job.ID != "gpu-test" || body.Job.Namespace != "default" ||
						len(body.Job.TaskGroups) != 1 || body.Job.TaskGroups[0].Name != "gpu" {
						t.Fatalf("registration body %+v, %v", body, err)
					}
					return `{"EvalID":"eval"}`, nil
				default:
					t.Fatalf("unrecognized request: %v", r.URL)
					return "", nil
				}
			})}
			hcl, err := readNomadJobspec(path)
			if err != nil {
				t.Fatal(err)
			}
			id, eval, err := registerNomadJobBytes(t.Context(), client, hcl)
			if namespace == "default" {
				if err != nil || id != "gpu-test" || eval != "eval" || strings.Join(paths, ",") != "/v1/jobs/parse,/v1/jobs" {
					t.Fatalf("id=%q eval=%q paths=%v err=%v", id, eval, paths, err)
				}
			} else if err == nil || len(paths) != 1 {
				t.Fatalf("foreign namespace: paths=%v err=%v", paths, err)
			}
		})
	}
}

func TestJobWaitUsesCurrentAllocationAttempts(t *testing.T) {
	const job = `{"ID":"gpu-test","Type":"batch","Version":3,"CreateIndex":2,"Status":"dead","TaskGroups":[{"Name":"gpu","Count":1}]}`
	for _, tc := range []struct {
		name, allocs string
		want         bool
	}{
		{"retried", `[
			{"Name":"gpu[0]","TaskGroup":"gpu","JobVersion":3,"CreateIndex":4,"ClientStatus":"failed"},
			{"Name":"gpu[0]","TaskGroup":"gpu","JobVersion":3,"CreateIndex":5,"ClientStatus":"complete"}]`, true},
		{"earlier version", `[{"Name":"gpu[0]","TaskGroup":"gpu","JobVersion":2,"CreateIndex":3,"ClientStatus":"complete"}]`, false},
		{"latest failed", `[
			{"Name":"gpu[0]","TaskGroup":"gpu","JobVersion":3,"CreateIndex":4,"ClientStatus":"complete"},
			{"Name":"gpu[0]","TaskGroup":"gpu","JobVersion":3,"CreateIndex":5,"ClientStatus":"failed"}]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: nomadTestTransport(func(r *http.Request) (string, error) {
				if r.URL.Path == "/v1/job/gpu-test" {
					return job, nil
				}
				return tc.allocs, nil
			})}
			_, done, err := checkNomadJob(t.Context(), client, "gpu-test", nil)
			if done != tc.want || (err == nil) != tc.want {
				t.Fatalf("done=%t err=%v", done, err)
			}
		})
	}
}

func TestJobLogsFollowSpellings(t *testing.T) {
	short, err := new(App).parseNomadLogArgs([]string{"-f", "gpu-test"})
	if err != nil || !short.follow {
		t.Fatalf("-f = %+v, %v", short, err)
	}
	if long, err := new(App).parseNomadLogArgs([]string{"--follow", "gpu-test"}); err != nil || long != short {
		t.Fatalf("--follow = %+v, %v, want %+v", long, err, short)
	}
}

func TestJobLogsFollowsSelectedTask(t *testing.T) {
	const older = "00000000-1111-2222-3333-444444444444"
	const newest = "44444444-3333-2222-1111-000000000000"
	opts, err := new(App).parseNomadLogArgs([]string{"gpu-test", "-f", "--stderr", "--task=renderer"})
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: nomadTestTransport(func(r *http.Request) (string, error) {
		switch r.URL.Path {
		case "/v1/job/gpu-test":
			return `{"ID":"gpu-test","Version":3}`, nil
		case "/v1/job/gpu-test/allocations":
			return `[
				{"ID":"` + older + `","JobVersion":2,"CreateIndex":10,"TaskStates":{"renderer":{}}},
				{"ID":"` + newest + `","JobVersion":3,"CreateIndex":5,"TaskStates":{"setup":{},"renderer":{}}}]`, nil
		case "/v1/client/fs/logs/" + newest:
			q := r.URL.Query()
			if q.Get("task") != "renderer" || q.Get("follow") != "true" || q.Get("type") != "stderr" || q.Get("plain") != "true" {
				t.Fatal(q)
			}
			return "renderer output\n", nil
		default:
			t.Fatalf("unexpected log request: %v", r.URL)
			return "", nil
		}
	})}
	body, err := openNomadJobLog(t.Context(), client, nomadHTTP, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	if got, err := io.ReadAll(body); err != nil || string(got) != "renderer output\n" {
		t.Fatalf("log=%q err=%v", got, err)
	}
}
