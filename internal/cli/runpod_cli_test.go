package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/session"
)

func clearRunPodEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"RUNPOD_API_KEY",
		"SORTIE_BACKEND",
		"SORTIE_HOST",
		"SORTIE_PROVIDER",
		"SORTIE_RUNPOD_GPU",
		"SORTIE_RUNPOD_GPU_COUNT",
		"SORTIE_RUNPOD_CLOUD",
		"SORTIE_RUNPOD_IMAGE",
	} {
		t.Setenv(k, "")
	}
}

func TestRunPodFlagsAndValidation(t *testing.T) {
	clearRunPodEnv(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	f, err := parseRunFlags([]string{
		"--backend=runpod",
		"--gpu=RTX 4090",
		"--gpu-count=2",
		"--runpod-cloud=COMMUNITY",
		"--runpod-image=nvidia/cuda:12.4.1-runtime-ubuntu22.04",
		"--runpod-opt=disk=80",
		"--runpod-opt=volume=100",
		"--runpod-opt=datacenter=US-TX-3,EU-RO-1",
		"shell",
	})
	if err != nil {
		t.Fatalf("parseRunFlags runpod: %v", err)
	}
	if f.backend != "runpod" || f.gpu != "RTX 4090" || f.gpuCount != 2 || f.runpodCloud != "community" ||
		f.runpodImage != "nvidia/cuda:12.4.1-runtime-ubuntu22.04" ||
		f.runpodOpts["disk"] != "80" || f.runpodOpts["volume"] != "100" || f.runpodOpts["datacenter"] != "US-TX-3,EU-RO-1" {
		t.Fatalf("unexpected runFlags: %+v", f)
	}
	opts := f.options()
	if opts["gpu"] != "RTX 4090" || opts["gpu_count"] != "2" || opts["runpod_cloud"] != "community" ||
		opts["runpod_image"] != "nvidia/cuda:12.4.1-runtime-ubuntu22.04" || opts["runpod_opts"] == "" {
		t.Fatalf("options() = %+v", opts)
	}
	if _, err := backend.New(f.backend, opts); err != nil {
		t.Fatalf("backend.New(runpod): %v", err)
	}

	// Template without explicit image omits built-in default image from backend opts.
	ft, err := parseRunFlags([]string{"--backend=runpod", "--runpod-opt=template=tpl-123", "shell"})
	if err != nil {
		t.Fatalf("parseRunFlags template: %v", err)
	}
	if got := ft.options()["runpod_image"]; got != "" {
		t.Errorf("template without explicit image set runpod_image=%q, want empty", got)
	}

	// Rejection on non-runpod backends and cloud-only flags on runpod.
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--backend=ssh", "--host=box", "--gpu=auto", "shell"}, "--gpu is for the runpod backend only"},
		{[]string{"--backend=ssh", "--host=box", "--gpu-count=2", "shell"}, "--gpu-count is for the runpod backend only"},
		{[]string{"--backend=grok", "--runpod-cloud=secure", "shell"}, "--runpod-cloud is for the runpod backend only"},
		{[]string{"--backend=grok", "--runpod-image=ubuntu:24.04", "shell"}, "--runpod-image is for the runpod backend only"},
		{[]string{"--backend=grok", "--runpod-opt=disk=50", "shell"}, "--runpod-opt is for the runpod backend only"},
		{[]string{"--backend=runpod", "--message=hi", "shell"}, "--message is for cloud backends; the runpod backend has no agent to read it"},
		{[]string{"--backend=runpod", "--rendezvous=ntfy", "shell"}, "--rendezvous is for cloud backends; the runpod backend reports its address directly"},
		{[]string{"--backend=runpod", "--gpu-count=0", "shell"}, "--gpu-count expects 1-8"},
		{[]string{"--backend=runpod", "--gpu-count=9", "shell"}, "--gpu-count expects 1-8"},
		{[]string{"--backend=runpod", "--runpod-cloud=spot", "shell"}, "--runpod-cloud expects secure or community"},
		{[]string{"--backend=runpod", "--runpod-image=-bad", "shell"}, "--runpod-image: not a container image reference"},
		{[]string{"--backend=runpod", "--runpod-opt=badkey=1", "shell"}, "unknown --runpod-opt key"},
	} {
		if _, err := parseRunFlags(tc.args); !errors.As(err, new(usageError)) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("parseRunFlags(%q) = %v, want usage containing %q", tc.args, err, tc.want)
		}
	}
}

func TestRunPodConfigContextEnvPrecedence(t *testing.T) {
	clearRunPodEnv(t)
	contextConfigFile(t, `
defaults:
  backend: runpod
  gpu: L4
  gpu_count: 1
  runpod_cloud: secure
  runpod_image: pytorch/pytorch:2.4.0-cuda12.4-cudnn9-runtime
current_context: gpu-lab
contexts:
  gpu-lab:
    backend: runpod
    gpu: RTX 4090
    gpu_count: 2
    runpod_cloud: community
    runpod_image: runpod/pytorch:custom
  box:
    backend: ssh
    host: u@box
`)

	// Context overrides defaults.
	f, err := parseRunFlags([]string{"shell"})
	if err != nil {
		t.Fatalf("context defaults: %v", err)
	}
	if f.backend != "runpod" || f.gpu != "RTX 4090" || f.gpuCount != 2 || f.runpodCloud != "community" || f.runpodImage != "runpod/pytorch:custom" {
		t.Fatalf("context precedence got %+v", f)
	}

	// Env vars override context.
	t.Setenv("SORTIE_RUNPOD_GPU", "H100")
	t.Setenv("SORTIE_RUNPOD_GPU_COUNT", "4")
	t.Setenv("SORTIE_RUNPOD_CLOUD", "secure")
	t.Setenv("SORTIE_RUNPOD_IMAGE", "nvcr.io/nvidia/pytorch:24.08-py3")
	f, err = parseRunFlags([]string{"shell"})
	if err != nil {
		t.Fatalf("env override: %v", err)
	}
	if f.gpu != "H100" || f.gpuCount != 4 || f.runpodCloud != "secure" || f.runpodImage != "nvcr.io/nvidia/pytorch:24.08-py3" {
		t.Fatalf("env precedence got %+v", f)
	}

	// CLI flags override env vars.
	f, err = parseRunFlags([]string{"--gpu=A100", "--gpu-count=8", "--runpod-cloud=community", "--runpod-image=ubuntu:24.04", "shell"})
	if err != nil {
		t.Fatalf("flag override: %v", err)
	}
	if f.gpu != "A100" || f.gpuCount != 8 || f.runpodCloud != "community" || f.runpodImage != "ubuntu:24.04" {
		t.Fatalf("flag precedence got %+v", f)
	}

	// Built-in defaults apply when config and env are empty.
	clearRunPodEnv(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	f, err = parseRunFlags([]string{"--backend=runpod", "shell"})
	if err != nil {
		t.Fatalf("builtin defaults: %v", err)
	}
	if f.gpu != "auto" || f.gpuCount != 1 || f.runpodCloud != "secure" || f.runpodImage != backend.DefaultRunPodImage {
		t.Fatalf("builtin defaults got %+v", f)
	}

	// Invalid env vars produce usage errors.
	t.Setenv("SORTIE_RUNPOD_GPU_COUNT", "99")
	if _, err := parseRunFlags([]string{"--backend=runpod", "shell"}); !errors.As(err, new(usageError)) {
		t.Errorf("invalid SORTIE_RUNPOD_GPU_COUNT = %v, want usageError", err)
	}
	t.Setenv("SORTIE_RUNPOD_GPU_COUNT", "")
	t.Setenv("SORTIE_RUNPOD_CLOUD", "invalid")
	if _, err := parseRunFlags([]string{"--backend=runpod", "shell"}); !errors.As(err, new(usageError)) {
		t.Errorf("invalid SORTIE_RUNPOD_CLOUD = %v, want usageError", err)
	}
}

func TestRunPodContextShowAndSchema(t *testing.T) {
	clearRunPodEnv(t)
	contextConfigFile(t, `
contexts:
  gpu-lab:
    backend: runpod
    gpu: RTX 4090
    gpu_count: 2
    runpod_cloud: community
    runpod_image: runpod/pytorch:custom
  box:
    backend: ssh
    host: u@box
`)
	var out bytes.Buffer
	a := &App{Out: &out, Err: &bytes.Buffer{}}
	if err := a.dispatch(t.Context(), []string{"-o", "json", "context", "show", "gpu-lab"}); err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if got, want := keys(doc), fieldNames(schemaFor(t, "context").OutputFields); !slices.Equal(got, want) {
		t.Errorf("context JSON fields %v, schema declares %v", got, want)
	}
	if string(doc["gpu"]) != `"RTX 4090"` || string(doc["gpu_count"]) != "2" ||
		string(doc["runpod_cloud"]) != `"community"` || string(doc["runpod_image"]) != `"runpod/pytorch:custom"` {
		t.Errorf("gpu-lab JSON = %s", out.String())
	}

	// Non-runpod context clears RunPod fields.
	out.Reset()
	if err := a.dispatch(t.Context(), []string{"-o", "json", "context", "show", "box"}); err != nil {
		t.Fatal(err)
	}
	var co contextOutput
	if err := json.Unmarshal(out.Bytes(), &co); err != nil {
		t.Fatal(err)
	}
	if co.GPU != "" || co.GPUCount != 0 || co.RunPodCloud != "" || co.RunPodImage != "" {
		t.Errorf("ssh context leaked runpod fields: %+v", co)
	}

	// Text output prints RunPod fields.
	out.Reset()
	a.json = false
	if err := a.dispatch(t.Context(), []string{"context", "show", "gpu-lab"}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"gpu           RTX 4090\n", "gpu count     2\n", "runpod cloud  community\n", "runpod image  runpod/pytorch:custom\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("context show text missing %q:\n%s", want, out.String())
		}
	}
}

func TestDoctorRunPod(t *testing.T) {
	clearRunPodEnv(t)
	key, _, err := newDeployKey("doctor-runpod")
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(keyPath, key, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SORTIE_SSH_KEY", keyPath)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	oldBalance := runPodAccountBalance
	oldQuota := runPodAccountQuota
	oldPods := runPodSortiePods
	t.Cleanup(func() {
		runPodAccountBalance = oldBalance
		runPodAccountQuota = oldQuota
		runPodSortiePods = oldPods
	})

	// Missing RUNPOD_API_KEY fails doctor.
	a, out, _ := emptyApp(t)
	err = a.dispatch(t.Context(), []string{"doctor", "--backend=runpod", "--profile=shell"})
	if err == nil || !strings.Contains(out.String(), "FAIL  RunPod API key: RUNPOD_API_KEY is not set") {
		t.Fatalf("missing key: err=%v\nout:\n%s", err, out.String())
	}

	// Valid key + balance + quota + untracked sortie-* pod warns without failing doctor.
	t.Setenv("RUNPOD_API_KEY", "rpa_test_key_12345")
	runPodAccountBalance = func(context.Context) (float64, string, error) {
		return 42.18, "PREPAID", nil
	}
	limit := 80.0
	runPodAccountQuota = func(context.Context) (backend.RunPodQuota, error) {
		return backend.RunPodQuota{ActiveGPUs: 3, ActivePods: 2, SpendRateCurrent: 1.52, SpendRateLimit: &limit}, nil
	}
	runPodSortiePods = func(context.Context) ([]backend.RunPodPodSummary, error) {
		return []backend.RunPodPodSummary{
			{ID: "pod-tracked", Name: "sortie-20260101-000001", Status: "RUNNING", GPU: "NVIDIA GeForce RTX 4090", GPUCount: 1, CostPerHour: 0.44},
			{ID: "pod-orphan", Name: "sortie-20260101-000002", Status: "RUNNING", GPU: "NVIDIA H100 80GB", GPUCount: 2, CostPerHour: 3.98},
		}, nil
	}
	if err := a.Store.SaveNew(&session.Session{
		ID: "20260101-000001", Backend: "runpod", Agent: "pod-tracked",
		Transport: session.TransportSSH, Addr: "1.2.3.4:2222", User: "root",
		Profile: "shell", Created: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := a.dispatch(t.Context(), []string{"doctor", "--backend=runpod", "--profile=shell"}); err != nil {
		t.Fatalf("doctor valid runpod: %v\nout:\n%s", err, out.String())
	}
	got := out.String()
	if !strings.Contains(got, "ok    RunPod API key ($42.18 PREPAID)") {
		t.Errorf("missing balance ok line:\n%s", got)
	}
	if !strings.Contains(got, "ok    RunPod account quota (3 active GPUs across 2 pods, spend rate $1.52/$80.00/hr)") {
		t.Errorf("missing quota ok line:\n%s", got)
	}
	if strings.Contains(got, "pod-tracked") {
		t.Errorf("tracked pod should not warn:\n%s", got)
	}
	if !strings.Contains(got, "warn  RunPod pod pod-orphan (RUNNING, 2x NVIDIA H100 80GB, $3.98/hr)") ||
		!strings.Contains(got, "RunPod console") {
		t.Errorf("missing untracked pod warning:\n%s", got)
	}
}

func TestLaunchErrorRedactsRunPodAPIKey(t *testing.T) {
	const envKey = "custom-runpod-secret-987654"
	t.Setenv("RUNPOD_API_KEY", envKey)
	got := launchError(errors.New("request failed with "+envKey+" and rpa_AbCdEf123456_xyz"), &session.Session{}, &launch{}).Error()
	if strings.Contains(got, envKey) || strings.Contains(got, "rpa_AbCdEf123456_xyz") || strings.Count(got, "[redacted]") < 2 {
		t.Fatalf("launchError did not redact RunPod keys: %q", got)
	}

	// Pattern redacts rpa_ keys even when RUNPOD_API_KEY is unset.
	t.Setenv("RUNPOD_API_KEY", "")
	got = launchError(errors.New("token rpa_UnsetSecret999 leaked"), &session.Session{}, &launch{}).Error()
	if strings.Contains(got, "rpa_UnsetSecret999") || !strings.Contains(got, "[redacted]") {
		t.Fatalf("launchError did not redact pattern rpa_ key: %q", got)
	}
}

func TestHelpBackendRunPod(t *testing.T) {
	a, out, _ := emptyApp(t)
	if err := a.dispatch(t.Context(), []string{"help", "backend", "runpod"}); err != nil {
		t.Fatalf("help backend runpod: %v", err)
	}
	got := out.String()
	for _, want := range []string{"RUNPOD_API_KEY", "--backend=runpod --gpu=auto", "docs/backend/runpod.md"} {
		if !strings.Contains(got, want) {
			t.Errorf("help backend runpod missing %q:\n%s", want, got)
		}
	}
}

type fakeRunPodBackend struct {
	status      backend.Status
	paused      bool
	resumed     bool
	released    bool
	resumeAddr  string
	resumeUser  string
	resumeKey   string
	resumeCost  float64
	usage       backend.Usage
	usageErr    error
	usageCalled bool
}

func (f *fakeRunPodBackend) Cloud() bool     { return false }
func (f *fakeRunPodBackend) Workdir() string { return "~/.sortie/{id}/{repo}" }
func (f *fakeRunPodBackend) Provision(context.Context, *session.Session, backend.Env) error {
	return nil
}
func (f *fakeRunPodBackend) Status(context.Context, *session.Session) backend.Status { return f.status }
func (f *fakeRunPodBackend) Release(context.Context, *session.Session) error {
	f.released = true
	return nil
}
func (f *fakeRunPodBackend) Pause(context.Context, *session.Session) error {
	f.paused = true
	return nil
}
func (f *fakeRunPodBackend) Resume(_ context.Context, s *session.Session) (bool, error) {
	f.resumed = true
	s.Transport = session.TransportSSH
	s.Addr = f.resumeAddr
	s.User = f.resumeUser
	s.HostKey = f.resumeKey
	s.CostPerHour = f.resumeCost
	return true, nil
}
func (f *fakeRunPodBackend) Usage(context.Context, *session.Session) (backend.Usage, error) {
	f.usageCalled = true
	return f.usage, f.usageErr
}

func TestRunPodInspectStatusAndLSJSON(t *testing.T) {
	a, out, _ := emptyApp(t)
	s := &session.Session{
		ID: "20260102-120000", Backend: "runpod", Agent: "pod-abc",
		Transport: session.TransportSSH, Addr: "127.0.0.1:1", User: "root",
		GPU: "NVIDIA GeForce RTX 4090", GPUCount: 1, Cloud: "secure", CostPerHour: 0.44,
		Profile: "shell", Created: time.Now(),
	}
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	oldStatus := statusBackendFor
	t.Cleanup(func() { statusBackendFor = oldStatus })
	statusBackendFor = func(*session.Session) (backend.Backend, error) {
		return &fakeRunPodBackend{status: backend.Running}, nil
	}

	// ls -o json matches schema and includes gpu/gpu_count/cost_per_hour.
	if err := a.dispatch(t.Context(), []string{"-o", "json", "ls"}); err != nil {
		t.Fatalf("ls -o json: %v", err)
	}
	var lsDoc struct {
		Items []map[string]json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(out.Bytes(), &lsDoc); err != nil || len(lsDoc.Items) != 1 {
		t.Fatalf("ls json = %q, err = %v", out.String(), err)
	}
	if got, want := keys(lsDoc.Items[0]), fieldNames(schemaFor(t, "ls").OutputFields[0].Items.Fields); !slices.Equal(got, want) {
		t.Errorf("ls fields %v, schema declares %v", got, want)
	}
	if string(lsDoc.Items[0]["gpu"]) != `"NVIDIA GeForce RTX 4090"` || string(lsDoc.Items[0]["gpu_count"]) != "1" || string(lsDoc.Items[0]["cost_per_hour"]) != "0.44" {
		t.Errorf("ls runpod fields = %s", out.String())
	}

	// inspect -o json matches schema and includes gpu/gpu_count/cost_per_hour.
	out.Reset()
	if err := a.dispatch(t.Context(), []string{"-o", "json", "inspect", s.ID}); err != nil {
		t.Fatalf("inspect -o json: %v", err)
	}
	var insp map[string]json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &insp); err != nil {
		t.Fatalf("inspect json = %q, err = %v", out.String(), err)
	}
	if got, want := keys(insp), fieldNames(schemaFor(t, "inspect").OutputFields); !slices.Equal(got, want) {
		t.Errorf("inspect fields %v, schema declares %v", got, want)
	}
	if string(insp["gpu"]) != `"NVIDIA GeForce RTX 4090"` || string(insp["gpu_count"]) != "1" || string(insp["cost_per_hour"]) != "0.44" {
		t.Errorf("inspect runpod fields = %s", out.String())
	}

	// Text status prints GPU & hourly rate line.
	out.Reset()
	a.json = false
	if err := a.dispatch(t.Context(), []string{"status", s.ID}); err != nil {
		t.Fatalf("status text: %v", err)
	}
	if !strings.Contains(out.String(), "gpu      NVIDIA GeForce RTX 4090 (x1, $0.44/hr)\n") {
		t.Errorf("status text missing GPU line:\n%s", out.String())
	}
}

func TestRunPodPauseResumeAndRemoveUsage(t *testing.T) {
	a, _, errOut := emptyApp(t)
	_, pubLine, err := newDeployKey("runpod-host")
	if err != nil {
		t.Fatal(err)
	}
	s := &session.Session{
		ID: "20260103-100000", Backend: "runpod", Agent: "pod-xyz",
		Transport: session.TransportSSH, Addr: "10.0.0.1:2201", User: "root",
		GPU: "NVIDIA GeForce RTX 4090", GPUCount: 1, Cloud: "secure", CostPerHour: 0.44,
		Profile: "shell", Created: time.Now(),
	}
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	if err := a.reserveBudget(t.Context(), s); err != nil {
		t.Fatalf("reserveBudget: %v", err)
	}

	fb := &fakeRunPodBackend{
		status:     backend.Running,
		resumeAddr: "10.0.0.2:2202",
		resumeUser: "root",
		resumeKey:  pubLine,
		resumeCost: 0.49,
		usage:      backend.Usage{CostUSD: 1.25, Source: "runpod-billing"},
	}
	oldWake := wakeBackendFor
	t.Cleanup(func() { wakeBackendFor = oldWake })
	wakeBackendFor = func(*session.Session) (backend.Backend, error) { return fb, nil }

	// Pause stops pod and closes local budget interval.
	if err := a.control(t.Context(), s, "pause"); err != nil {
		t.Fatalf("pause: %v", err)
	}
	if !fb.paused {
		t.Fatal("Pause was not called")
	}
	bstate, err := readBudget(filepath.Join(a.Store.Dir, "budget", "ledger.json"))
	if err != nil {
		t.Fatalf("readBudget: %v", err)
	}
	if rep := bstate.report(time.Now().UTC()); rep.Active != 0 {
		t.Errorf("budget active after runpod pause = %d, want 0", rep.Active)
	}

	// Resume restarts pod and persists updated Addr, User, HostKey, CostPerHour.
	if err := a.control(t.Context(), s, "resume"); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if !fb.resumed {
		t.Fatal("Resume was not called")
	}
	reloaded, err := a.Store.Load(s.ID)
	if err != nil {
		t.Fatalf("Load after resume: %v", err)
	}
	if reloaded.Addr != "10.0.0.2:2202" || reloaded.User != "root" || reloaded.HostKey != pubLine || reloaded.CostPerHour != 0.49 {
		t.Errorf("reloaded session after resume = %+v", reloaded)
	}

	// saveLastUsage records RunPod cost usage and warns cleanly with "cost usage" on error.
	stubUsageOf(t, func(ctx context.Context, b backend.Backend, sess *session.Session) (backend.Usage, error) {
		return fb.Usage(ctx, sess)
	})
	a.saveLastUsage(t.Context(), fb, reloaded)
	if !fb.usageCalled {
		t.Fatal("Usage was not called")
	}
	if u, ok := a.lastUsage(s.ID); !ok || u.CostUSD != 1.25 {
		t.Errorf("lastUsage = %+v, %v", u, ok)
	}
	fb.usageErr = errors.New("api unreachable")
	errOut.Reset()
	a.saveLastUsage(t.Context(), fb, reloaded)
	if !strings.Contains(errOut.String(), "warning: could not read cost usage for session "+s.ID+": api unreachable") {
		t.Errorf("stderr = %q, want cost usage warning", errOut.String())
	}
}

func TestComposeRunPodPlan(t *testing.T) {
	clearRunPodEnv(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	p := filepath.Join(t.TempDir(), "sortie.yaml")
	yamlSpec := `
services:
  train:
    backend: runpod
    profile: bench
    gpu: "RTX 4090"
    gpu_count: 2
    runpod_cloud: community
    runpod_image: runpod/pytorch:custom
    runpod_opt:
      - disk=100
      - volume=200
`
	if err := os.WriteFile(p, []byte(yamlSpec), 0o600); err != nil {
		t.Fatal(err)
	}
	jobs, err := manifest(p)
	if err != nil {
		t.Fatalf("manifest runpod: %v", err)
	}
	if len(jobs) != 1 {
		t.Fatalf("got %d jobs, want 1", len(jobs))
	}
	r := jobs[0].run
	if r.backend != "runpod" || r.gpu != "RTX 4090" || r.gpuCount != 2 || r.runpodCloud != "community" ||
		r.runpodImage != "runpod/pytorch:custom" || r.runpodOpts["disk"] != "100" || r.runpodOpts["volume"] != "200" {
		t.Fatalf("compose runpod plan = %+v", r)
	}
}
