package backend

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
)

func testRunPodHostKey(t *testing.T) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub)))
}

func setupRunPodTestEnv(t *testing.T, handler http.Handler) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	oldBase := runpodAPIBase
	oldPoll := runpodPollInterval
	oldExecRetry := runpodExecRetryInterval
	oldExecAttempts := runpodExecMaxAttempts
	runpodAPIBase = srv.URL
	runpodPollInterval = time.Millisecond
	runpodExecRetryInterval = time.Millisecond
	runpodExecMaxAttempts = 5
	t.Cleanup(func() {
		runpodAPIBase = oldBase
		runpodPollInterval = oldPoll
		runpodExecRetryInterval = oldExecRetry
		runpodExecMaxAttempts = oldExecAttempts
	})
	t.Setenv("RUNPOD_API_KEY", "rp_test_secret_token")
}

func TestParseAndEncodeRunPodOpts(t *testing.T) {
	t.Parallel()
	opts, err := ParseRunPodOpts([]string{
		"disk=80",
		"volume=100",
		"datacenter=US-KS-2,EU-RO-1",
		"min-vram=24",
		"max-price=1.50",
		"workload=llm",
		"sort=vram-per-dollar",
		"cuda=12.8",
		"template=tmpl-abc123",
		"network-volume=vol123:/data",
	})
	if err != nil {
		t.Fatalf("ParseRunPodOpts valid: %v", err)
	}
	encoded, err := EncodeRunPodOpts(opts)
	if err != nil {
		t.Fatalf("EncodeRunPodOpts: %v", err)
	}
	decoded, err := decodeRunPodOpts(encoded)
	if err != nil {
		t.Fatalf("decodeRunPodOpts: %v", err)
	}
	if decoded["disk"] != "80" || decoded["network-volume"] != "vol123:/data" {
		t.Errorf("decoded = %+v", decoded)
	}

	// volume=0 and network-volume without mount path are also valid.
	if _, err := ParseRunPodOpts([]string{"volume=0", "network-volume=vol123"}); err != nil {
		t.Errorf("volume=0 / network-volume without path rejected: %v", err)
	}

	bad := []string{
		"noequals",
		"=val",
		"unknown-key=1",
		"disk=5",
		"disk=2001",
		"disk=abc",
		"volume=5",
		"volume=4001",
		"datacenter=US-1,",
		"datacenter=bad space",
		"min-vram=-1",
		"max-price=-0.5",
		"max-price=NaN",
		"workload=gaming",
		"sort=random",
		"cuda=12",
		"cuda=12.4.1",
		"cuda=-1.0",
		"template=",
		"template=a b",
		"network-volume=:bad",
		"network-volume=vol123:relative/path",
		"template=bad\x1b[31m",
	}
	for _, pair := range bad {
		if _, err := ParseRunPodOpts([]string{pair}); err == nil {
			t.Errorf("ParseRunPodOpts(%q) succeeded, want error", pair)
		}
	}
}

func TestRunPodFactory(t *testing.T) {
	t.Parallel()
	// Empty opts must succeed for existing sessions (ls/status/rm/usage/pause/resume).
	b, err := New("runpod", map[string]string{})
	if err != nil {
		t.Fatalf("New(runpod, empty): %v", err)
	}
	if b.Cloud() {
		t.Error("runpod Cloud() = true, want false")
	}
	if b.Workdir() != remote.SessionDir+"/{repo}" {
		t.Errorf("Workdir = %q", b.Workdir())
	}

	encoded, err := EncodeRunPodOpts(map[string]string{"disk": "60", "workload": "training"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New("runpod", map[string]string{
		"gpu":          "RTX 4090",
		"gpu_count":    "2",
		"runpod_cloud": "secure",
		"runpod_image": "runpod/pytorch:2.4.0",
		"runpod_opts":  encoded,
	}); err != nil {
		t.Errorf("New(runpod, valid opts): %v", err)
	}

	for name, opts := range map[string]map[string]string{
		"bad gpu_count":   {"gpu_count": "0"},
		"bad cloud":       {"runpod_cloud": "spot"},
		"bad image":       {"runpod_image": "--privileged"},
		"bad runpod_opts": {"runpod_opts": `{"nope":"1"}`},
		"gpu ctrl char":   {"gpu": "4090\n"},
	} {
		if _, err := New("runpod", opts); err == nil {
			t.Errorf("%s: New succeeded, want error", name)
		}
	}
}

func TestRunPodProvisionHappyPathAndIdempotent(t *testing.T) {
	hk := testRunPodHostKey(t)
	var pollCalls, execCalls, createCalls atomic.Int32
	var gotCreate runpodCreatePodRequest

	setupRunPodTestEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer rp_test_secret_token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v2/catalog/gpus":
			_, _ = w.Write([]byte(`{"gpus":[{"id":"NVIDIA GeForce RTX 4090","name":"RTX 4090","memory":24,"secure":true,"community":true,"price":{"secure":0.59,"community":0.34},"maxCount":{"secure":8,"community":4},"availability":"HIGH"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v2/pods":
			createCalls.Add(1)
			if err := json.NewDecoder(r.Body).Decode(&gotCreate); err != nil {
				t.Errorf("decode create pod: %v", err)
			}
			_, _ = w.Write([]byte(`{"id":"pod_abc123","name":"sortie-20261227-120000","status":"PROVISIONING","cost":0.34,"gpu":{"id":"NVIDIA GeForce RTX 4090","count":1}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v2/pods/pod_abc123":
			n := pollCalls.Add(1)
			if n == 1 {
				_, _ = w.Write([]byte(`{"id":"pod_abc123","status":"PROVISIONING","cost":0.34}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"pod_abc123","status":"RUNNING","cost":0.34,"gpu":{"id":"NVIDIA GeForce RTX 4090","count":1},"ssh":{"direct":{"host":"213.192.6.97","port":40180,"username":"root"}}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v2/pods/pod_abc123/exec":
			n := execCalls.Add(1)
			if n == 1 {
				_, _ = w.Write([]byte(`{"stdout":"","stderr":"","exitCode":1,"timedOut":false}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"stdout":   hk + "\n",
				"stderr":   "",
				"exitCode": 0,
				"timedOut": false,
			})
		default:
			http.NotFound(w, r)
		}
	}))

	encoded, err := EncodeRunPodOpts(map[string]string{
		"disk":           "60",
		"volume":         "100",
		"datacenter":     "US-KS-2,EU-RO-1",
		"cuda":           "12.8",
		"network-volume": "nvol_9:/mnt/models",
	})
	if err != nil {
		t.Fatal(err)
	}
	b, err := New("runpod", map[string]string{
		"runpod_opts": encoded,
	})
	if err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	persistedBeforePoll := false
	s := &session.Session{ID: "20261227-120000", Backend: "runpod"}
	err = b.Provision(t.Context(), s, Env{
		PubKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITestKey user@host",
		Log:    &logBuf,
		Persist: func(cur *session.Session) error {
			if pollCalls.Load() == 0 && cur.Agent == "pod_abc123" && cur.GPU == "NVIDIA GeForce RTX 4090" && cur.Cloud == "secure" {
				persistedBeforePoll = true
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Provision: %v", err)
	}
	if !persistedBeforePoll {
		t.Error("Persist was not called before polling with pod metadata")
	}
	if gotCreate.Name != "sortie-20261227-120000" || gotCreate.Image != DefaultRunPodImage ||
		gotCreate.Cloud != "SECURE" || gotCreate.Disk != 60 || gotCreate.GPU.MinCUDAVersion != "12.8" ||
		len(gotCreate.Ports) != 1 || gotCreate.Ports[0] != "22/tcp" ||
		gotCreate.Env["PUBLIC_KEY"] == "" || gotCreate.Env["NVIDIA_DRIVER_CAPABILITIES"] != "all" ||
		gotCreate.Mounts == nil || gotCreate.Mounts.Persistent == nil || gotCreate.Mounts.Persistent.Size != 100 ||
		len(gotCreate.Mounts.Network) != 1 || gotCreate.Mounts.Network[0].VolumeID != "nvol_9" || gotCreate.Mounts.Network[0].Path != "/mnt/models" ||
		len(gotCreate.DataCenterIDs) != 2 {
		t.Errorf("unexpected create request: %+v", gotCreate)
	}
	if !strings.Contains(logBuf.String(), "selected RunPod GPU: NVIDIA GeForce RTX 4090") {
		t.Errorf("log = %q", logBuf.String())
	}
	if s.Transport != session.TransportSSH || s.Addr != "213.192.6.97:40180" || s.User != "root" || s.HostKey != hk || s.CostPerHour != 0.34 {
		t.Errorf("session after Provision = %+v", s)
	}
	if execCalls.Load() != 3 {
		t.Errorf("execCalls = %d, want 3 (2 host-key attempts + 1 CUDA health check)", execCalls.Load())
	}

	// Second Provision on populated session is an idempotent no-op.
	if err := b.Provision(t.Context(), s, Env{}); err != nil {
		t.Fatalf("idempotent Provision: %v", err)
	}
	if createCalls.Load() != 1 {
		t.Errorf("createCalls = %d, want 1", createCalls.Load())
	}
}

func TestRunPodProvisionRuntimePortsFallback(t *testing.T) {
	hk := testRunPodHostKey(t)
	setupRunPodTestEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v2/pods/pod_ports":
			_, _ = w.Write([]byte(`{"id":"pod_ports","status":"RUNNING","cost":0.50,"runtime":{"ports":[{"ip":"198.51.100.10","private":8888,"public":30001},{"ip":"198.51.100.10","private":22,"public":30022}]}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v2/pods/pod_ports/exec":
			_ = json.NewEncoder(w).Encode(map[string]any{"stdout": hk + "\n", "exitCode": 0})
		default:
			http.NotFound(w, r)
		}
	}))

	b, _ := New("runpod", nil)
	s := &session.Session{ID: "20261227-120100", Backend: "runpod", Agent: "pod_ports"}
	if err := b.Provision(t.Context(), s, Env{}); err != nil {
		t.Fatalf("Provision with existing Agent: %v", err)
	}
	if s.Addr != "198.51.100.10:30022" || s.User != "root" || s.HostKey != hk {
		t.Errorf("session = %+v", s)
	}
}

func TestRunPodProvisionErrors(t *testing.T) {
	b, _ := New("runpod", nil)

	// Missing API key -> ProvisionNotStarted.
	t.Setenv("RUNPOD_API_KEY", "")
	err := b.Provision(t.Context(), &session.Session{ID: "20261227-120200", Backend: "runpod"}, Env{})
	var notStarted *ProvisionNotStarted
	if !errors.As(err, &notStarted) || !strings.Contains(err.Error(), "RUNPOD_API_KEY") {
		t.Fatalf("missing key err = %v, want *ProvisionNotStarted", err)
	}

	// HTTP 400 before pod creation -> ProvisionNotStarted, API key redacted.
	setupRunPodTestEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/catalog/gpus":
			_, _ = w.Write([]byte(`{"gpus":[{"id":"NVIDIA A40","name":"A40","memory":48,"secure":true,"price":{"secure":0.40},"availability":"HIGH"}]}`))
		case "/v2/pods":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"bad request echoing rp_test_secret_token"}`))
		}
	}))
	err = b.Provision(t.Context(), &session.Session{ID: "20261227-120201", Backend: "runpod"}, Env{})
	if !errors.As(err, &notStarted) {
		t.Fatalf("create HTTP 400 err = %v, want *ProvisionNotStarted", err)
	}
	if strings.Contains(err.Error(), "rp_test_secret_token") {
		t.Errorf("error leaked API key: %v", err)
	}

	// Pod entering ERROR state fails immediately.
	setupRunPodTestEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"pod_err","status":"ERROR"}`))
	}))
	err = b.Provision(t.Context(), &session.Session{ID: "20261227-120202", Backend: "runpod", Agent: "pod_err"}, Env{})
	if err == nil || !strings.Contains(err.Error(), "ERROR") {
		t.Fatalf("pod ERROR err = %v, want ERROR state failure", err)
	}
}

func TestRunPodStatusAndRelease(t *testing.T) {
	var podStatus string
	var statusCode int
	var deleteCode int
	setupRunPodTestEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			if statusCode != 0 {
				w.WriteHeader(statusCode)
				return
			}
			_, _ = w.Write([]byte(`{"id":"pod_1","status":"` + podStatus + `"}`))
		case http.MethodDelete:
			w.WriteHeader(deleteCode)
		}
	}))

	b, _ := New("runpod", nil)
	s := &session.Session{ID: "20261227-120300", Backend: "runpod", Agent: "pod_1"}

	for _, tc := range []struct {
		apiStatus string
		code      int
		want      Status
	}{
		{"RUNNING", 0, Running},
		{"PROVISIONING", 0, Running},
		{"STARTING", 0, Running},
		{"EXITED", 0, Stopped},
		{"TERMINATED", 0, Stopped},
		{"ERROR", 0, Failed},
		{"", http.StatusNotFound, Stopped},
		{"WEIRD", 0, Unknown},
	} {
		podStatus, statusCode = tc.apiStatus, tc.code
		got, err := StatusErrOf(t.Context(), b, s)
		if got != tc.want {
			t.Errorf("status(%q, %d) = %s (err %v), want %s", tc.apiStatus, tc.code, got, err, tc.want)
		}
		if tc.want == Unknown && err == nil {
			t.Errorf("status(%q) returned Unknown without error", tc.apiStatus)
		}
	}
	if got := b.Status(t.Context(), &session.Session{Backend: "runpod"}); got != Stopped {
		t.Errorf("empty Agent status = %s, want stopped", got)
	}

	for _, code := range []int{http.StatusOK, http.StatusNoContent, http.StatusNotFound} {
		deleteCode = code
		if err := b.Release(t.Context(), s); err != nil {
			t.Errorf("Release HTTP %d: %v", code, err)
		}
	}
	deleteCode = http.StatusInternalServerError
	if err := b.Release(t.Context(), s); err == nil {
		t.Error("Release HTTP 500 succeeded, want error")
	}
	if err := b.Release(t.Context(), &session.Session{Backend: "runpod"}); err != nil {
		t.Errorf("Release empty Agent: %v", err)
	}
}

func TestRunPodPauseAndResume(t *testing.T) {
	hk := testRunPodHostKey(t)
	var actions []string
	setupRunPodTestEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v2/pods/pod_pr/action":
			var body struct {
				Action string `json:"action"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			actions = append(actions, body.Action)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v2/pods/pod_pr":
			_, _ = w.Write([]byte(`{"id":"pod_pr","status":"RUNNING","cost":0.44,"ssh":{"direct":{"host":"198.51.100.77","port":41234,"username":"root"}}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v2/pods/pod_pr/exec":
			_ = json.NewEncoder(w).Encode(map[string]any{"stdout": hk + "\n", "exitCode": 0})
		default:
			http.NotFound(w, r)
		}
	}))

	b, _ := New("runpod", nil)
	rp := b.(runpodBackend)
	s := &session.Session{
		ID:        "20261227-120400",
		Backend:   "runpod",
		Agent:     "pod_pr",
		Transport: session.TransportSSH,
		Addr:      "198.51.100.1:22",
	}
	if err := rp.Pause(t.Context(), s); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	resumed, err := rp.Resume(t.Context(), s)
	if err != nil || !resumed {
		t.Fatalf("Resume = %v, %v", resumed, err)
	}
	if strings.Join(actions, ",") != "stop,start" {
		t.Errorf("actions = %v, want [stop start]", actions)
	}
	if s.Addr != "198.51.100.77:41234" || s.User != "root" || s.HostKey != hk || s.CostPerHour != 0.44 {
		t.Errorf("session after Resume = %+v", s)
	}
}

func TestRunPodUsageBillingAndEstimate(t *testing.T) {
	var billingBody string
	var podBody string
	setupRunPodTestEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/v2/pods/pod_u":
			_, _ = w.Write([]byte(podBody))
		case r.URL.Path == "/v2/billing/pods":
			_, _ = w.Write([]byte(billingBody))
		case r.URL.Path == "/v2/billing/balance":
			_, _ = w.Write([]byte(`{"balanceAmount":42.50,"billingMode":"PREPAID"}`))
		default:
			http.NotFound(w, r)
		}
	}))

	b, _ := New("runpod", nil)
	s := &session.Session{
		ID:          "20261227-120500",
		Backend:     "runpod",
		Agent:       "pod_u",
		GPU:         "NVIDIA GeForce RTX 4090",
		GPUCount:    1,
		CostPerHour: 0.44,
		Created:     time.Now().Add(-30 * time.Minute),
	}

	// Case 1: exact billing from /v2/billing/pods.
	podBody = `{"id":"pod_u","status":"RUNNING","cost":0.44,"gpu":{"id":"NVIDIA GeForce RTX 4090","count":1},"runtime":{"uptime":3600}}`
	billingBody = `{"records":[{"totalAmount":0.52,"gpuAmount":0.44,"diskAmount":0.08,"timeBilledMs":3600000}]}`
	u, err := UsageOf(t.Context(), b, s)
	if err != nil {
		t.Fatalf("UsageOf billing: %v", err)
	}
	if u.Source != "runpod-billing" || u.CostUSD != 0.52 || u.GPUCostUSD != 0.44 || u.DiskCostUSD != 0.08 ||
		u.BilledSeconds != 3600 || u.CostPerHour != 0.44 || u.GPU != "NVIDIA GeForce RTX 4090" || u.GPUCount != 1 ||
		u.AccountBalanceUSD == nil || *u.AccountBalanceUSD != 42.50 {
		t.Errorf("billing Usage = %+v", u)
	}

	// Case 2: empty billing -> estimate from runtime.uptime.
	billingBody = `{"records":[]}`
	u, err = UsageOf(t.Context(), b, s)
	if err != nil {
		t.Fatalf("UsageOf estimate: %v", err)
	}
	if u.Source != "runpod-estimate" || u.BilledSeconds != 3600 || math.Abs(u.CostUSD-0.44) > 1e-6 {
		t.Errorf("estimate Usage = %+v", u)
	}

	// Case 3: EXITED pod sets CostPerHour = 0.
	podBody = `{"id":"pod_u","status":"EXITED","cost":0.44,"runtime":{"uptime":1800}}`
	u, err = UsageOf(t.Context(), b, s)
	if err != nil {
		t.Fatalf("UsageOf exited: %v", err)
	}
	if u.CostPerHour != 0 {
		t.Errorf("exited pod CostPerHour = %v, want 0", u.CostPerHour)
	}
}

func TestRunPodAccountBalanceAndSortiePods(t *testing.T) {
	setupRunPodTestEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v2/billing/balance":
			_, _ = w.Write([]byte(`{"balanceAmount":18.75,"billingMode":"POSTPAID"}`))
		case "/v2/pods":
			if r.URL.Query().Get("cursor") == "" {
				_, _ = w.Write([]byte(`{
					"pods": [
						{"id":"pod_1","name":"sortie-20261227-100000","status":"RUNNING","cost":0.44,"gpu":{"id":"NVIDIA GeForce RTX 4090","count":1}},
						{"id":"pod_other","name":"my-notebook","status":"RUNNING","cost":0.59}
					],
					"pagination": {"nextCursor": "page2"}
				}`))
				return
			}
			_, _ = w.Write([]byte(`{
				"pods": [
					{"id":"pod_2","name":"sortie-20261227-110000","status":"EXITED","cost":0.40,"gpu":{"id":"NVIDIA A40","count":2}}
				],
				"pagination": {"nextCursor": ""}
			}`))
		default:
			http.NotFound(w, r)
		}
	}))

	bal, mode, err := RunPodAccountBalance(t.Context())
	if err != nil {
		t.Fatalf("RunPodAccountBalance: %v", err)
	}
	if bal != 18.75 || mode != "POSTPAID" {
		t.Errorf("balance = %v, mode = %q", bal, mode)
	}

	pods, err := RunPodSortiePods(t.Context())
	if err != nil {
		t.Fatalf("RunPodSortiePods: %v", err)
	}
	if len(pods) != 2 || pods[0].ID != "pod_1" || pods[1].ID != "pod_2" || pods[1].GPUCount != 2 {
		t.Errorf("pods = %+v", pods)
	}
}

func TestRunPodConfigFileFallback(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".runpod")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.toml"), []byte("apikey = \"rpa_from_config\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	oldVal, hadEnv := os.LookupEnv("RUNPOD_API_KEY")
	_ = os.Unsetenv("RUNPOD_API_KEY")
	t.Cleanup(func() {
		if hadEnv {
			_ = os.Setenv("RUNPOD_API_KEY", oldVal)
		} else {
			_ = os.Unsetenv("RUNPOD_API_KEY")
		}
	})

	if got := runpodAPIKey(); got != "rpa_from_config" {
		t.Fatalf("runpodAPIKey() = %q, want rpa_from_config", got)
	}
	if !HasRunPodAPIKey() {
		t.Fatal("HasRunPodAPIKey() = false, want true")
	}
	// Explicit empty RUNPOD_API_KEY suppresses config fallback.
	t.Setenv("RUNPOD_API_KEY", "")
	if got := runpodAPIKey(); got != "" {
		t.Fatalf("explicit empty RUNPOD_API_KEY returned %q", got)
	}
}

func TestRunPodWaitReadyFailsFastWithoutDirectSSH(t *testing.T) {
	setupRunPodTestEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id": "pod_proxyonly",
			"status": "RUNNING",
			"cost": 0.69,
			"ssh": {"direct": null},
			"runtime": {"uptime": 35}
		}`))
	}))
	oldTimeout := runpodDirectSSHTimeout
	runpodDirectSSHTimeout = 30 * time.Second
	t.Cleanup(func() { runpodDirectSSHTimeout = oldTimeout })

	_, _, _, err := waitRunPodReady(t.Context(), "rp_test_secret_token", "pod_proxyonly")
	if err == nil || !errors.Is(err, errRunPodNoDirectSSH) || !strings.Contains(err.Error(), "proxy SSH only") {
		t.Fatalf("waitRunPodReady = %v, want proxy-SSH-only error", err)
	}
}

func TestRunPodWaitReadyFailsOnStartTimeout(t *testing.T) {
	setupRunPodTestEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"pod_stuck","status":"PROVISIONING","cost":0.59}`))
	}))
	oldStart := runpodStartTimeout
	runpodStartTimeout = 20 * time.Millisecond
	t.Cleanup(func() { runpodStartTimeout = oldStart })

	_, _, _, err := waitRunPodReady(t.Context(), "rp_test_secret_token", "pod_stuck")
	if err == nil || !errors.Is(err, errRunPodStartTimeout) {
		t.Fatalf("waitRunPodReady = %v, want errRunPodStartTimeout", err)
	}
}

func TestRunPodProvisionRetriesBrokenCUDAAndDeletesPod(t *testing.T) {
	hk := testRunPodHostKey(t)
	var creates atomic.Int32
	var deleted []string
	setupRunPodTestEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v2/catalog/gpus":
			_, _ = w.Write([]byte(`{"gpus":[
				{"id":"NVIDIA GeForce RTX 4090","name":"RTX 4090","memory":24,"secure":true,"community":true,"price":{"secure":0.59,"community":0.34},"maxCount":{"secure":8,"community":4},"availability":"HIGH","dataCenters":[{"id":"TW-1"},{"id":"US-TX-3"}]}
			]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v2/pods":
			n := creates.Add(1)
			w.WriteHeader(http.StatusCreated)
			if n == 1 {
				_, _ = w.Write([]byte(`{"id":"pod_bad999","status":"PROVISIONING","cost":0.59,"dataCenterId":"TW-1","gpu":{"id":"NVIDIA GeForce RTX 4090","count":1}}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"pod_good","status":"PROVISIONING","cost":0.59,"dataCenterId":"US-TX-3","gpu":{"id":"NVIDIA GeForce RTX 4090","count":1}}`))
		case r.Method == http.MethodGet && (r.URL.Path == "/v2/pods/pod_bad999" || r.URL.Path == "/v2/pods/pod_good"):
			id := strings.TrimPrefix(r.URL.Path, "/v2/pods/")
			dc := "US-TX-3"
			if id == "pod_bad999" {
				dc = "TW-1"
			}
			_, _ = w.Write([]byte(`{"id":"` + id + `","status":"RUNNING","cost":0.59,"dataCenterId":"` + dc + `","gpu":{"id":"NVIDIA GeForce RTX 4090","count":1},"ssh":{"direct":{"host":"198.51.100.10","port":22022,"username":"root"}}}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/exec"):
			var req struct {
				Command []string `json:"command"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			cmdStr := strings.Join(req.Command, " ")
			if strings.Contains(cmdStr, "cuInit") {
				if strings.Contains(r.URL.Path, "pod_bad999") {
					_, _ = w.Write([]byte(`{"stdout":"CUINIT: 999\n","exitCode":1,"timedOut":false}`))
					return
				}
				_, _ = w.Write([]byte(`{"stdout":"CUINIT: 0\n","exitCode":0,"timedOut":false}`))
				return
			}
			b, _ := json.Marshal(hk + "\n")
			_, _ = w.Write([]byte(`{"stdout":` + string(b) + `,"exitCode":0,"timedOut":false}`))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v2/pods/"):
			deleted = append(deleted, strings.TrimPrefix(r.URL.Path, "/v2/pods/"))
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))

	b, err := New("runpod", map[string]string{"gpu": "auto"})
	if err != nil {
		t.Fatal(err)
	}
	s := &session.Session{ID: "20261227-130000", Backend: "runpod"}
	if err := b.Provision(t.Context(), s, Env{PubKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITestKey"}); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	if creates.Load() != 2 || s.Agent != "pod_good" || s.Cloud != "secure" {
		t.Fatalf("creates=%d agent=%s cloud=%s, want 2/pod_good/secure", creates.Load(), s.Agent, s.Cloud)
	}
	if len(deleted) != 1 || deleted[0] != "pod_bad999" {
		t.Fatalf("deleted = %v, want [pod_bad999]", deleted)
	}
}

func TestRunPodProvisionAutoFallbackAndAccountLimitNoRetry(t *testing.T) {
	hk := testRunPodHostKey(t)
	var triedGPUs []string
	var lastCreate runpodCreatePodRequest
	setupRunPodTestEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v2/catalog/gpus":
			if r.URL.Query().Get("minVcpuCountPerGpu") != "14" || r.URL.Query().Get("minRamPerGpu") != "64" {
				t.Errorf("catalog placement query = %s", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"gpus":[
				{"id":"NVIDIA GeForce RTX 4090","name":"RTX 4090","memory":24,"secure":true,"community":false,"price":{"secure":0.59,"community":0},"maxCount":{"secure":8,"community":0},"availability":"HIGH"},
				{"id":"NVIDIA A40","name":"A40","memory":48,"secure":true,"community":false,"price":{"secure":0.40,"community":0},"maxCount":{"secure":8,"community":0},"availability":"HIGH"}
			]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v2/pods":
			var req runpodCreatePodRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			lastCreate = req
			triedGPUs = append(triedGPUs, req.GPU.ID)
			if req.GPU.ID == "NVIDIA GeForce RTX 4090" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"detail":"There are no longer any instances available with the requested specifications."}`))
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"pod_fallback","status":"RUNNING","cost":0.40,"gpu":{"id":"NVIDIA A40","count":1}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v2/pods/pod_fallback":
			_, _ = w.Write([]byte(`{"id":"pod_fallback","status":"RUNNING","cost":0.40,"gpu":{"id":"NVIDIA A40","count":1},"ssh":{"direct":{"host":"198.51.100.11","port":22022,"username":"root"}}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v2/pods/pod_fallback/exec":
			b, _ := json.Marshal(hk + "\n")
			_, _ = w.Write([]byte(`{"stdout":` + string(b) + `,"exitCode":0,"timedOut":false}`))
		default:
			http.NotFound(w, r)
		}
	}))

	enc, err := EncodeRunPodOpts(map[string]string{"min-vcpu": "14", "min-ram": "64"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := New("runpod", map[string]string{"gpu": "auto", "runpod_opts": enc})
	if err != nil {
		t.Fatal(err)
	}
	fixedNow := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	s := &session.Session{ID: "20261227-130100", Backend: "runpod"}
	if err := b.Provision(t.Context(), s, Env{
		PubKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITestKey",
		Now:    func() time.Time { return fixedNow },
		TTL:    2 * time.Hour,
	}); err != nil {
		t.Fatalf("Provision fallback: %v", err)
	}
	if len(triedGPUs) != 2 || triedGPUs[0] != "NVIDIA GeForce RTX 4090" || triedGPUs[1] != "NVIDIA A40" {
		t.Fatalf("triedGPUs = %v, want [4090, A40]", triedGPUs)
	}
	if lastCreate.StopAt != "2026-12-27T14:00:00Z" || lastCreate.GPU.MinVCPUCountPerGPU != 14 || lastCreate.GPU.MinRAMPerGPU != 64 {
		t.Fatalf("create req = %+v", lastCreate)
	}

	// Account limit error must NOT fall through to the second candidate.
	var limitCalls atomic.Int32
	setupRunPodTestEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && r.URL.Path == "/v2/catalog/gpus" {
			_, _ = w.Write([]byte(`{"gpus":[
				{"id":"NVIDIA GeForce RTX 4090","name":"RTX 4090","memory":24,"secure":true,"community":false,"price":{"secure":0.59,"community":0},"maxCount":{"secure":8,"community":0},"availability":"HIGH"},
				{"id":"NVIDIA A40","name":"A40","memory":48,"secure":true,"community":false,"price":{"secure":0.40,"community":0},"maxCount":{"secure":8,"community":0},"availability":"HIGH"}
			]}`))
			return
		}
		limitCalls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"detail":"This account's plan allows 8 concurrent GPUs across Pods and Serverless; 8 are in use."}`))
	}))
	s2 := &session.Session{ID: "20261227-130200", Backend: "runpod"}
	err = b.Provision(t.Context(), s2, Env{PubKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITestKey"})
	var notStarted *ProvisionNotStarted
	if !errors.As(err, &notStarted) || limitCalls.Load() != 1 {
		t.Fatalf("account limit: err=%v calls=%d, want ProvisionNotStarted after 1 call", err, limitCalls.Load())
	}
}

func TestRunPodAccountQuota(t *testing.T) {
	setupRunPodTestEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v2/pods":
			_, _ = w.Write([]byte(`{"pods":[
				{"id":"p1","name":"other-1","status":"RUNNING","gpu":{"id":"NVIDIA GeForce RTX 4090","count":4}},
				{"id":"p2","name":"sortie-1","status":"STARTING","gpu":{"id":"NVIDIA GeForce RTX 4090","count":2}},
				{"id":"p3","name":"stopped-1","status":"EXITED","gpu":{"id":"NVIDIA A40","count":1}}
			],"pagination":{"nextCursor":""}}`))
		case "/v2/account/limits":
			_, _ = w.Write([]byte(`{"spendRate":{"current":3.42,"limit":80.0},"serverlessWorkers":{"limit":10}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	q, err := RunPodAccountQuota(t.Context())
	if err != nil {
		t.Fatalf("RunPodAccountQuota: %v", err)
	}
	if q.ActiveGPUs != 6 || q.ActivePods != 2 || q.SpendRateCurrent != 3.42 || q.SpendRateLimit == nil || *q.SpendRateLimit != 80.0 {
		t.Fatalf("quota = %+v", q)
	}
}
