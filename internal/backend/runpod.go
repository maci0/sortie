package backend

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
)

const (
	// DefaultRunPodImage is the default container image for RunPod pods.
	DefaultRunPodImage = "runpod/pytorch:1.0.2-cu1281-torch280-ubuntu2404"
	// DefaultRunPodDiskGB is the default container disk size in GB.
	DefaultRunPodDiskGB = 40

	runpodMinDiskGB    = 10
	runpodMaxDiskGB    = 2000
	runpodMinVolumeGB  = 10
	runpodMaxVolumeGB  = 4000
	runpodMaxListPages = 100
)

// Test-overridable polling intervals and retry bounds.
var (
	runpodPollInterval      = 3 * time.Second
	runpodStartTimeout      = 8 * time.Minute
	runpodDirectSSHTimeout  = 30 * time.Second
	runpodExecRetryInterval = 2 * time.Second
	runpodExecMaxAttempts   = 15
	runpodMaxBrokenRetries  = 2
	runpodMaxAutoCandidates = 5
)

const runpodHostKeyCmd = `for f in /etc/ssh/ssh_host_ed25519_key.pub /etc/ssh/ssh_host_ecdsa_key.pub /etc/ssh/ssh_host_rsa_key.pub; do [ -s "$f" ] && awk '{print $1" "$2}' "$f" && exit 0; done; exit 1`

const runpodGPUHealthCmd = `if command -v python3 >/dev/null 2>&1; then python3 -c "import ctypes, sys
try:
    lib = ctypes.CDLL('libcuda.so.1')
except OSError as e:
    print('MISSING_LIBCUDA:', e); sys.exit(2)
rc = lib.cuInit(0)
print('CUINIT:', rc)
sys.exit(0 if rc == 0 else 1)"; else echo SKIP_NO_PYTHON; fi`

var (
	errRunPodBrokenHost   = errors.New("runpod GPU health check failed")
	errRunPodStartTimeout = errors.New("runpod pod did not start in time")
	errRunPodNoDirectSSH  = errors.New("runpod pod has no public direct-SSH port")
)

var validRunPodWorkloads = map[string]bool{
	"tflops":   true,
	"blender":  true,
	"fp32":     true,
	"llm":      true,
	"training": true,
	"balanced": true,
	"vram":     true,
}

var validRunPodSorts = map[string]bool{
	"value":              true,
	"price":              true,
	"vram":               true,
	"vram-per-dollar":    true,
	"tflops-per-dollar":  true,
	"fp32-per-dollar":    true,
	"bw-per-dollar":      true,
	"blender-per-dollar": true,
}

const validRunPodOptKeysDesc = "disk, volume, datacenter, min-vram, min-vcpu, min-ram, max-price, workload, sort, cuda, template, network-volume"

// ParseRunPodOpts parses and validates repeatable KEY=VALUE flags for --backend=runpod.
func ParseRunPodOpts(pairs []string) (map[string]string, error) {
	if len(pairs) == 0 {
		return nil, nil
	}
	opts := make(map[string]string, len(pairs))
	for _, pair := range pairs {
		key, val, ok := strings.Cut(pair, "=")
		if !ok || key == "" {
			return nil, fmt.Errorf("--runpod-opt must be KEY=VALUE")
		}
		if err := validateRunPodOpt(key, val); err != nil {
			return nil, err
		}
		opts[key] = val
	}
	return opts, nil
}

func validateRunPodOpt(key, val string) error {
	if textbound.HasControl(key) || textbound.HasControl(val) || !utf8.ValidString(key) || !utf8.ValidString(val) {
		return fmt.Errorf("--runpod-opt contains invalid characters")
	}
	switch key {
	case "disk":
		n, err := strconv.Atoi(val)
		if err != nil || n < runpodMinDiskGB || n > runpodMaxDiskGB {
			return fmt.Errorf("--runpod-opt disk must be an integer between %d and %d", runpodMinDiskGB, runpodMaxDiskGB)
		}
	case "volume":
		n, err := strconv.Atoi(val)
		if err != nil || (n != 0 && (n < runpodMinVolumeGB || n > runpodMaxVolumeGB)) {
			return fmt.Errorf("--runpod-opt volume must be 0 or an integer between %d and %d", runpodMinVolumeGB, runpodMaxVolumeGB)
		}
	case "datacenter":
		dcs := strings.Split(val, ",")
		if len(dcs) == 0 {
			return fmt.Errorf("--runpod-opt datacenter must not be empty")
		}
		for _, dc := range dcs {
			dc = strings.TrimSpace(dc)
			if dc == "" || !validRunPodToken(dc) {
				return fmt.Errorf("--runpod-opt datacenter contains invalid data center ID %q", textbound.SingleLine(dc))
			}
		}
	case "min-vram":
		n, err := strconv.Atoi(val)
		if err != nil || n < 0 {
			return fmt.Errorf("--runpod-opt min-vram must be a non-negative integer")
		}
	case "min-vcpu":
		n, err := strconv.Atoi(val)
		if err != nil || n < 1 || n > 4096 {
			return fmt.Errorf("--runpod-opt min-vcpu must be an integer between 1 and 4096")
		}
	case "min-ram":
		n, err := strconv.Atoi(val)
		if err != nil || n < 1 || n > 65536 {
			return fmt.Errorf("--runpod-opt min-ram must be an integer between 1 and 65536")
		}
	case "max-price":
		f, err := strconv.ParseFloat(val, 64)
		if err != nil || f < 0 || math.IsNaN(f) || math.IsInf(f, 0) {
			return fmt.Errorf("--runpod-opt max-price must be a non-negative number")
		}
	case "workload":
		if !validRunPodWorkloads[strings.ToLower(val)] {
			return fmt.Errorf("--runpod-opt workload must be one of: tflops, blender, fp32, llm, training, balanced, vram")
		}
	case "sort":
		if !validRunPodSorts[strings.ToLower(val)] {
			return fmt.Errorf("--runpod-opt sort must be one of: value, price, vram, vram-per-dollar, tflops-per-dollar, fp32-per-dollar, bw-per-dollar, blender-per-dollar")
		}
	case "cuda":
		if !validCUDAVersion(val) {
			return fmt.Errorf("--runpod-opt cuda must be major.minor (for example 12.4)")
		}
	case "template":
		if val == "" || strings.ContainsAny(val, " \t\r\n") {
			return fmt.Errorf("--runpod-opt template must be a non-empty template ID")
		}
	case "network-volume":
		volID, mountPath, hasPath := strings.Cut(val, ":")
		if volID == "" || strings.ContainsAny(volID, " \t\r\n") {
			return fmt.Errorf("--runpod-opt network-volume must be VOL_ID[:/path]")
		}
		if hasPath && (mountPath == "" || !strings.HasPrefix(mountPath, "/") || strings.ContainsAny(mountPath, " \t\r\n")) {
			return fmt.Errorf("--runpod-opt network-volume mount path must start with /")
		}
	default:
		return fmt.Errorf("unknown --runpod-opt key %q (valid keys: %s)", textbound.SingleLine(key), validRunPodOptKeysDesc)
	}
	return nil
}

func validRunPodToken(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !('a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func validCUDAVersion(s string) bool {
	major, minor, ok := strings.Cut(s, ".")
	if !ok || major == "" || minor == "" || strings.Contains(minor, ".") {
		return false
	}
	if _, err := strconv.Atoi(major); err != nil || strings.HasPrefix(major, "-") || strings.HasPrefix(major, "+") {
		return false
	}
	if _, err := strconv.Atoi(minor); err != nil || strings.HasPrefix(minor, "-") || strings.HasPrefix(minor, "+") {
		return false
	}
	return true
}

// EncodeRunPodOpts serializes parsed RunPod options for backend.Factory's opts map.
func EncodeRunPodOpts(opts map[string]string) (string, error) {
	if len(opts) == 0 {
		return "", nil
	}
	for k, v := range opts {
		if err := validateRunPodOpt(k, v); err != nil {
			return "", err
		}
	}
	b, err := json.Marshal(opts)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func decodeRunPodOpts(raw string) (map[string]string, error) {
	if raw == "" {
		return nil, nil
	}
	var opts map[string]string
	if err := json.Unmarshal([]byte(raw), &opts); err != nil {
		return nil, fmt.Errorf("invalid runpod options: %w", err)
	}
	for k, v := range opts {
		if err := validateRunPodOpt(k, v); err != nil {
			return nil, err
		}
	}
	return opts, nil
}

type runpodBackend struct {
	gpu      string
	gpuCount int
	cloud    string
	image    string
	opts     map[string]string
}

func init() {
	Register("runpod", func(opts map[string]string) (Backend, error) {
		var b runpodBackend
		if gpu := opts["gpu"]; gpu != "" {
			if textbound.HasControl(gpu) || !utf8.ValidString(gpu) {
				return nil, errors.New("--gpu contains invalid characters")
			}
			b.gpu = gpu
		}
		if rawCount := opts["gpu_count"]; rawCount != "" {
			n, err := strconv.Atoi(rawCount)
			if err != nil || n < 1 {
				return nil, fmt.Errorf("--gpu-count must be a positive integer")
			}
			b.gpuCount = n
		}
		if cloud := strings.ToLower(strings.TrimSpace(opts["runpod_cloud"])); cloud != "" {
			if cloud != "all" && cloud != "secure" && cloud != "community" {
				return nil, fmt.Errorf("--runpod-cloud must be one of: all, secure, community")
			}
			b.cloud = cloud
		}
		if img := opts["runpod_image"]; img != "" {
			if !session.ValidImage(img) {
				return nil, fmt.Errorf("--runpod-image: bad container image reference %q", textbound.SingleLine(img))
			}
			b.image = img
		}
		ropts, err := decodeRunPodOpts(opts["runpod_opts"])
		if err != nil {
			return nil, err
		}
		b.opts = ropts
		return b, nil
	})
}

func (runpodBackend) Cloud() bool { return false }

func (runpodBackend) Workdir() string { return remote.SessionDir + "/{repo}" }

const maxRunPodConfigBytes = 64 << 10

func runpodAPIKey() string {
	if raw, ok := os.LookupEnv("RUNPOD_API_KEY"); ok {
		return strings.Trim(raw, " \t\r\n")
	}
	return readRunPodConfigKey()
}

// HasRunPodAPIKey reports whether a RunPod API key is available from RUNPOD_API_KEY
// or ~/.runpod/config.toml.
func HasRunPodAPIKey() bool { return runpodAPIKey() != "" }

func readRunPodConfigKey() string {
	home, err := textbound.HomeDir()
	if err != nil {
		return ""
	}
	f, err := textbound.OpenNoFollowRegular(filepath.Join(home, ".runpod", "config.toml"))
	if err != nil {
		return ""
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxRunPodConfigBytes+1))
	if err != nil || len(b) > maxRunPodConfigBytes {
		return ""
	}
	for line := range strings.SplitSeq(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(k) != "apikey" {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		return strings.Trim(v, " \t\r\n")
	}
	return ""
}

func requireRunPodAPIKey() (string, error) {
	key := runpodAPIKey()
	if key == "" {
		return "", errors.New("RUNPOD_API_KEY is not set (set RUNPOD_API_KEY or configure ~/.runpod/config.toml)")
	}
	return key, nil
}

func redactRunPodErr(err error, apiKey string) error {
	if err == nil || apiKey == "" {
		return err
	}
	msg := err.Error()
	if !strings.Contains(msg, apiKey) {
		return err
	}
	return errors.New(strings.ReplaceAll(msg, apiKey, "[redacted]"))
}

func runpodHTTPErrDetail(body []byte, apiKey string) string {
	var parsed struct {
		Error   any    `json:"error"`
		Message string `json:"message"`
		Detail  string `json:"detail"`
	}
	var msg string
	if json.Unmarshal(body, &parsed) == nil {
		switch v := parsed.Error.(type) {
		case string:
			msg = v
		case map[string]any:
			if m, ok := v["message"].(string); ok {
				msg = m
			}
		}
		msg = cmp.Or(msg, parsed.Message, parsed.Detail)
	}
	if msg == "" {
		msg = strings.TrimSpace(string(body))
	}
	if apiKey != "" {
		msg = strings.ReplaceAll(msg, apiKey, "[redacted]")
	}
	msg = textbound.SingleLine(msg)
	return textbound.TruncateBytes([]byte(msg), 240)
}

type runpodCreatePodRequest struct {
	Name          string            `json:"name"`
	Image         string            `json:"image,omitempty"`
	TemplateID    string            `json:"templateId,omitempty"`
	Cloud         string            `json:"cloud"`
	GPU           runpodPodGPUReq   `json:"gpu"`
	Disk          int               `json:"disk"`
	Ports         []string          `json:"ports"`
	Env           map[string]string `json:"env,omitempty"`
	Mounts        *runpodPodMounts  `json:"mounts,omitempty"`
	DataCenterIDs []string          `json:"dataCenterIds,omitempty"`
	StopAt        string            `json:"stopAt,omitempty"`
}

type runpodPodGPUReq struct {
	ID                 string `json:"id"`
	Count              int    `json:"count"`
	MinCUDAVersion     string `json:"minCudaVersion,omitempty"`
	MinVCPUCountPerGPU int    `json:"minVcpuCountPerGpu,omitempty"`
	MinRAMPerGPU       int    `json:"minRamPerGpu,omitempty"`
}

type runpodPodMounts struct {
	Persistent *runpodPersistentMount `json:"persistent,omitempty"`
	Network    []runpodNetworkMount   `json:"network,omitempty"`
}

type runpodPersistentMount struct {
	Size int    `json:"size"`
	Path string `json:"path"`
}

type runpodNetworkMount struct {
	VolumeID string `json:"volumeId"`
	Path     string `json:"path"`
}

type runpodPod struct {
	ID           string           `json:"id"`
	Name         string           `json:"name"`
	Status       string           `json:"status"`
	Cost         float64          `json:"cost"`
	DataCenterID string           `json:"dataCenterId"`
	GPU          runpodPodGPUInfo `json:"gpu"`
	SSH          *runpodPodSSH    `json:"ssh"`
	Runtime      *runpodRuntime   `json:"runtime"`
}

type runpodPodGPUInfo struct {
	ID    string `json:"id"`
	Count int    `json:"count"`
}

type runpodPodSSH struct {
	Direct *runpodSSHEndpoint `json:"direct"`
}

type runpodSSHEndpoint struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	User     string `json:"user"`
}

type runpodRuntime struct {
	Uptime          int64               `json:"uptime"`
	UptimeSeconds   int64               `json:"uptimeSeconds"`
	UptimeInSeconds int64               `json:"uptimeInSeconds"`
	Ports           []runpodRuntimePort `json:"ports"`
}

func (r *runpodRuntime) uptimeSecs() int64 {
	if r == nil {
		return 0
	}
	return cmp.Or(r.Uptime, r.UptimeSeconds, r.UptimeInSeconds)
}

type runpodRuntimePort struct {
	IP          string `json:"ip"`
	Private     int    `json:"private"`
	Public      int    `json:"public"`
	PrivatePort int    `json:"privatePort"`
	PublicPort  int    `json:"publicPort"`
}

type runpodExecResp struct {
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	ExitCode *int   `json:"exitCode"`
	TimedOut bool   `json:"timedOut"`
}

func (p *runpodPod) directSSH() (host string, port int, username string, ok bool) {
	if p.SSH != nil && p.SSH.Direct != nil {
		d := p.SSH.Direct
		if d.Host != "" && d.Port > 0 {
			return d.Host, d.Port, cmp.Or(d.Username, d.User, "root"), true
		}
	}
	if p.Runtime != nil {
		for _, rp := range p.Runtime.Ports {
			priv := cmp.Or(rp.Private, rp.PrivatePort)
			pub := cmp.Or(rp.Public, rp.PublicPort)
			if priv == 22 && rp.IP != "" && pub > 0 {
				return rp.IP, pub, "root", true
			}
		}
	}
	return "", 0, "", false
}

func runpodDoJSON(ctx context.Context, apiKey, method, path string, reqBody any) (int, []byte, error) {
	var bodyReader io.Reader
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return 0, nil, err
		}
		bodyReader = bytes.NewReader(b)
	}
	endpoint := strings.TrimRight(runpodAPIBase, "/") + path
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bodyReader)
	if err != nil {
		return 0, nil, redactRunPodErr(err, apiKey)
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := newRunPodHTTPClient().Do(req)
	if err != nil {
		return 0, nil, redactRunPodErr(err, apiKey)
	}
	defer resp.Body.Close()
	raw, err := readRunPodBody(resp.Body)
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, raw, nil
}

// classifyRunPodCreateErr distinguishes permanent account limits (never retried)
// from transient capacity exhaustion (eligible for candidate/datacenter fallback).
func isRunPodAccountLimit(status int, detail string) bool {
	if status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusPaymentRequired {
		return true
	}
	low := strings.ToLower(detail)
	for _, needle := range []string{
		"concurrent gpu", "plan allows", "spend rate limit", "insufficient funds",
		"insufficient balance", "account limit", "quota exceeded",
	} {
		if strings.Contains(low, needle) {
			return true
		}
	}
	return false
}

func isRunPodTransientCapacity(status int, detail string) bool {
	if isRunPodAccountLimit(status, detail) {
		return false
	}
	if status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable {
		return true
	}
	low := strings.ToLower(detail)
	for _, needle := range []string{
		"no longer any instances", "does not have the resources", "no capacity",
		"out of stock", "insufficient capacity", "no available", "supply",
	} {
		if strings.Contains(low, needle) {
			return true
		}
	}
	return false
}

func isAutoGPUSpec(spec string) bool {
	switch strings.ToLower(strings.TrimSpace(spec)) {
	case "", "auto", "best-value", "cheapest", "best-vram":
		return true
	}
	return false
}

func (b runpodBackend) buildCreateRequest(s *session.Session, env Env, selected RankedGPU, count int, dcs []string) runpodCreatePodRequest {
	diskGB := DefaultRunPodDiskGB
	if rawDisk := b.opts["disk"]; rawDisk != "" {
		diskGB, _ = strconv.Atoi(rawDisk)
	}
	minVCPU, _ := strconv.Atoi(b.opts["min-vcpu"])
	minRAM, _ := strconv.Atoi(b.opts["min-ram"])
	createReq := runpodCreatePodRequest{
		Name:  "sortie-" + s.ID,
		Cloud: strings.ToUpper(selected.Cloud),
		GPU: runpodPodGPUReq{
			ID:                 selected.ID,
			Count:              count,
			MinCUDAVersion:     b.opts["cuda"],
			MinVCPUCountPerGPU: minVCPU,
			MinRAMPerGPU:       minRAM,
		},
		Disk:  diskGB,
		Ports: []string{"22/tcp"},
		Env: map[string]string{
			"NVIDIA_DRIVER_CAPABILITIES": "all",
		},
	}
	if tmpl := b.opts["template"]; tmpl != "" {
		createReq.TemplateID = tmpl
		if b.image != "" {
			createReq.Image = b.image
		}
	} else {
		createReq.Image = cmp.Or(b.image, DefaultRunPodImage)
	}
	if env.PubKey != "" {
		createReq.Env["PUBLIC_KEY"] = strings.TrimSpace(env.PubKey)
	}
	if env.TTL > 0 {
		now := time.Now().UTC()
		if env.Now != nil {
			now = env.Now().UTC()
		}
		ttl := max(env.TTL, 2*time.Minute)
		createReq.StopAt = now.Add(ttl).Format(time.RFC3339)
	}

	var mounts runpodPodMounts
	hasMounts := false
	if rawVol := b.opts["volume"]; rawVol != "" {
		if volGB, _ := strconv.Atoi(rawVol); volGB >= runpodMinVolumeGB {
			mounts.Persistent = &runpodPersistentMount{Size: volGB, Path: "/workspace"}
			hasMounts = true
		}
	}
	if netVol := b.opts["network-volume"]; netVol != "" {
		volID, mountPath, hasPath := strings.Cut(netVol, ":")
		if !hasPath {
			mountPath = "/workspace"
		}
		mounts.Network = []runpodNetworkMount{{VolumeID: volID, Path: mountPath}}
		hasMounts = true
	}
	if hasMounts {
		createReq.Mounts = &mounts
	}
	if len(dcs) > 0 {
		createReq.DataCenterIDs = dcs
	}
	return createReq
}

func deleteRunPodPodBestEffort(apiKey, podID string) {
	if podID == "" {
		return
	}
	dctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, _, _ = runpodDoJSON(dctx, apiKey, http.MethodDelete, "/v2/pods/"+url.PathEscape(podID), nil)
}

func isNVIDIAPodGPU(gpuID string) bool {
	if gpuID == "" {
		return false
	}
	up := strings.ToUpper(gpuID)
	if strings.Contains(up, "AMD") || strings.Contains(up, "MI300") || strings.Contains(up, "MI350") || strings.Contains(up, "INSTINCT") {
		return false
	}
	return true
}

// Provision creates (if needed) a RunPod pod, waits for direct SSH readiness,
// verifies CUDA health via /exec, pins the SSH host key, and records connection details on s.
func (b runpodBackend) Provision(ctx context.Context, s *session.Session, env Env) error {
	if s.Agent != "" && s.Addr != "" {
		return nil
	}
	apiKey, err := requireRunPodAPIKey()
	if err != nil {
		return &ProvisionNotStarted{Err: err}
	}

	// Resume an already-created pod (replay without Addr).
	if s.Agent != "" {
		pod, user, addr, err := waitRunPodReady(ctx, apiKey, s.Agent)
		if err != nil {
			return err
		}
		hostKey, err := fetchRunPodHostKey(ctx, apiKey, s.Agent)
		if err != nil {
			return err
		}
		if err := verifyRunPodGPU(ctx, apiKey, s.Agent, cmp.Or(pod.GPU.ID, s.GPU)); err != nil {
			return err
		}
		return finalizeRunPodSession(s, pod, user, addr, hostKey)
	}

	count := b.gpuCount
	if count <= 0 {
		count = 1
	}
	cloud := b.cloud
	if cloud == "" {
		cloud = "secure"
	}
	catCloud := ""
	if cloud == "secure" || cloud == "community" {
		catCloud = cloud
	}
	minCUDA := b.opts["cuda"]
	minVCPU, _ := strconv.Atoi(b.opts["min-vcpu"])
	minRAM, _ := strconv.Atoi(b.opts["min-ram"])
	catalog, _, err := FetchRunPodGPUs(ctx, GPUCatalogOptions{
		Count:         count,
		Cloud:         catCloud,
		MinCUDA:       minCUDA,
		MinVCPUPerGPU: minVCPU,
		MinRAMPerGPU:  minRAM,
	})
	if err != nil {
		return &ProvisionNotStarted{Err: err}
	}

	minVRAM, _ := strconv.Atoi(b.opts["min-vram"])
	maxPrice, _ := strconv.ParseFloat(b.opts["max-price"], 64)
	gpuSpec := b.gpu
	if gpuSpec == "" {
		gpuSpec = "auto"
	}
	rankOpts := RankOptions{
		Cloud:         cloud,
		Count:         count,
		MinVRAM:       minVRAM,
		MaxPrice:      maxPrice,
		AvailableOnly: true,
		Workload:      b.opts["workload"],
		Sort:          b.opts["sort"],
	}
	var candidates []RankedGPU
	if isAutoGPUSpec(gpuSpec) {
		ro := rankOpts
		switch strings.ToLower(strings.TrimSpace(gpuSpec)) {
		case "cheapest":
			ro.Sort = "price"
		case "best-vram":
			ro.Sort = "vram-per-dollar"
		}
		candidates = RankGPUs(catalog, ro)
		if len(candidates) == 0 {
			return &ProvisionNotStarted{Err: errors.New("no available RunPod GPU matches the requested constraints")}
		}
		if runpodMaxAutoCandidates > 0 && len(candidates) > runpodMaxAutoCandidates {
			candidates = candidates[:runpodMaxAutoCandidates]
		}
	} else {
		selected, err := MatchRunPodGPU(catalog, gpuSpec, rankOpts)
		if err != nil {
			return &ProvisionNotStarted{Err: err}
		}
		candidates = []RankedGPU{selected}
	}

	var explicitDCs []string
	if rawDCs := b.opts["datacenter"]; rawDCs != "" {
		for p := range strings.SplitSeq(rawDCs, ",") {
			if p = strings.TrimSpace(p); p != "" {
				explicitDCs = append(explicitDCs, p)
			}
		}
	}

	badDCs := map[string]bool{}
	brokenRetries := 0
	var lastErr error
	for ci := 0; ci < len(candidates); {
		selected := candidates[ci]
		if env.Log != nil {
			fmt.Fprintf(env.Log, "selected RunPod GPU: %s (%d GB, $%.2f/hr %s, value score %.1f)\n",
				selected.ID, selected.VRAMGB, selected.TotalPricePerHour, selected.Cloud, selected.ValueScore)
		}

		// Choose datacenter placement: honor explicit DCs, else filter out failed DCs when alternatives exist.
		dcs := explicitDCs
		if len(dcs) == 0 && len(badDCs) > 0 && len(selected.DataCenters) > 0 {
			for _, dc := range selected.DataCenters {
				if !badDCs[dc] {
					dcs = append(dcs, dc)
				}
			}
		}

		createReq := b.buildCreateRequest(s, env, selected, count, dcs)
		if createReq.StopAt != "" && env.Log != nil {
			fmt.Fprintf(env.Log, "RunPod server-side stopAt: %s\n", createReq.StopAt)
		}

		status, raw, err := runpodDoJSON(ctx, apiKey, http.MethodPost, "/v2/pods", createReq)
		if err != nil {
			return &ProvisionNotStarted{Err: fmt.Errorf("runpod create pod: %w", err)}
		}
		if status < 200 || status >= 300 {
			detail := runpodHTTPErrDetail(raw, apiKey)
			createErr := fmt.Errorf("runpod create pod HTTP %d: %s", status, detail)
			if isRunPodTransientCapacity(status, detail) && ci+1 < len(candidates) {
				if env.Log != nil {
					fmt.Fprintf(env.Log, "warning: %s unavailable (%s); trying next GPU candidate\n", selected.ID, detail)
				}
				lastErr = createErr
				ci++
				continue
			}
			return &ProvisionNotStarted{Err: createErr}
		}

		var pod runpodPod
		if err := json.Unmarshal(raw, &pod); err != nil {
			return fmt.Errorf("runpod create pod decode: %w", err)
		}
		if !validProviderHandle(pod.ID) {
			return fmt.Errorf("runpod create pod returned invalid pod id %q", textbound.SingleLine(pod.ID))
		}

		s.Agent = pod.ID
		s.GPU = cmp.Or(pod.GPU.ID, selected.ID)
		s.GPUCount = count
		s.Cloud = selected.Cloud
		s.CostPerHour = cmp.Or(pod.Cost, selected.TotalPricePerHour)
		if env.Persist != nil {
			if err := env.Persist(s); err != nil {
				return fmt.Errorf("persist runpod pod %s: %w", pod.ID, err)
			}
		}

		readyPod, user, addr, rerr := waitRunPodReady(ctx, apiKey, s.Agent)
		var hostKey string
		if rerr == nil {
			hostKey, rerr = fetchRunPodHostKey(ctx, apiKey, s.Agent)
		}
		if rerr == nil {
			rerr = verifyRunPodGPU(ctx, apiKey, s.Agent, cmp.Or(readyPod.GPU.ID, s.GPU))
		}
		if rerr == nil {
			return finalizeRunPodSession(s, readyPod, user, addr, hostKey)
		}

		// Retryable bad host (broken CUDA driver, proxy-only NAT host, or stuck startup):
		// delete the bad pod immediately before retrying.
		retryable := errors.Is(rerr, errRunPodBrokenHost) || errors.Is(rerr, errRunPodNoDirectSSH) || errors.Is(rerr, errRunPodStartTimeout)
		if !retryable || brokenRetries >= runpodMaxBrokenRetries || ctx.Err() != nil {
			return rerr
		}
		brokenRetries++
		badPodID := s.Agent
		if dc := cmp.Or(readyPod.DataCenterID, pod.DataCenterID); dc != "" {
			badDCs[dc] = true
		}
		if env.Log != nil {
			fmt.Fprintf(env.Log, "warning: deleting unhealthy RunPod pod %s (%s); retry %d of %d\n",
				badPodID, textbound.SingleLine(rerr.Error()), brokenRetries, runpodMaxBrokenRetries)
		}
		deleteRunPodPodBestEffort(apiKey, badPodID)
		s.Agent, s.GPU, s.GPUCount, s.Cloud, s.CostPerHour = "", "", 0, "", 0
		if env.Persist != nil {
			_ = env.Persist(s)
		}
		if ci+1 < len(candidates) && len(selected.DataCenters) <= len(badDCs) {
			ci++
		}
	}
	if lastErr != nil {
		return &ProvisionNotStarted{Err: lastErr}
	}
	return &ProvisionNotStarted{Err: errors.New("runpod provisioning failed")}
}

func finalizeRunPodSession(s *session.Session, pod runpodPod, user, addr, hostKey string) error {
	s.Transport = session.TransportSSH
	s.Addr = addr
	s.User = user
	s.HostKey = hostKey
	if pod.Cost > 0 {
		s.CostPerHour = pod.Cost
	}
	if s.GPU == "" && pod.GPU.ID != "" {
		s.GPU = pod.GPU.ID
	}
	if s.GPUCount == 0 && pod.GPU.Count > 0 {
		s.GPUCount = pod.GPU.Count
	}
	return nil
}

func waitRunPodReady(ctx context.Context, apiKey, podID string) (runpodPod, string, string, error) {
	path := "/v2/pods/" + url.PathEscape(podID)
	startedAt := time.Now()
	var runningSince time.Time
	for {
		status, raw, err := runpodDoJSON(ctx, apiKey, http.MethodGet, path, nil)
		if err != nil {
			if ctx.Err() != nil {
				return runpodPod{}, "", "", ctx.Err()
			}
			return runpodPod{}, "", "", fmt.Errorf("runpod poll pod %s: %w", podID, err)
		}
		if status < 200 || status >= 300 {
			return runpodPod{}, "", "", fmt.Errorf("runpod poll pod %s HTTP %d: %s", podID, status, runpodHTTPErrDetail(raw, apiKey))
		}
		var pod runpodPod
		if err := json.Unmarshal(raw, &pod); err != nil {
			return runpodPod{}, "", "", fmt.Errorf("runpod poll pod %s decode: %w", podID, err)
		}
		switch strings.ToUpper(pod.Status) {
		case "ERROR", "TERMINATED":
			return pod, "", "", fmt.Errorf("runpod pod %s entered %s state", podID, strings.ToUpper(pod.Status))
		case "RUNNING":
			if host, port, username, ok := pod.directSSH(); ok {
				user, addr, herr := parseProviderAddr(username, net.JoinHostPort(host, strconv.Itoa(port)))
				if herr != nil {
					return pod, "", "", fmt.Errorf("runpod pod %s invalid SSH endpoint: %w", podID, herr)
				}
				return pod, user, addr, nil
			}
			if runningSince.IsZero() {
				runningSince = time.Now()
			}
			if time.Since(runningSince) >= runpodDirectSSHTimeout || (runpodDirectSSHTimeout > 0 && pod.Runtime.uptimeSecs() >= int64(runpodDirectSSHTimeout/time.Second)) {
				return pod, "", "", fmt.Errorf("%w: pod %s is RUNNING without a public direct-SSH port (host offers proxy SSH only; try --runpod-cloud=secure or another datacenter/GPU)", errRunPodNoDirectSSH, podID)
			}
		}
		if runpodStartTimeout > 0 && time.Since(startedAt) >= runpodStartTimeout {
			return pod, "", "", fmt.Errorf("%w: pod %s remained %s for %s", errRunPodStartTimeout, podID, strings.ToUpper(pod.Status), runpodStartTimeout)
		}

		timer := time.NewTimer(runpodPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return pod, "", "", ctx.Err()
		case <-timer.C:
		}
	}
}

func verifyRunPodGPU(ctx context.Context, apiKey, podID, gpuID string) error {
	if !isNVIDIAPodGPU(gpuID) {
		return nil
	}
	path := "/v2/pods/" + url.PathEscape(podID) + "/exec"
	reqBody := map[string]any{
		"command": []string{"sh", "-c", runpodGPUHealthCmd},
	}
	status, raw, err := runpodDoJSON(ctx, apiKey, http.MethodPost, path, reqBody)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("runpod exec gpu check: %w", err)
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("runpod exec gpu check HTTP %d: %s", status, runpodHTTPErrDetail(raw, apiKey))
	}
	var resp runpodExecResp
	if err := json.Unmarshal(raw, &resp); err != nil {
		return fmt.Errorf("runpod exec gpu check decode: %w", err)
	}
	if resp.TimedOut {
		return fmt.Errorf("%w: pod %s CUDA check timed out", errRunPodBrokenHost, podID)
	}
	if resp.ExitCode != nil && *resp.ExitCode != 0 {
		detail := textbound.SingleLine(cmp.Or(strings.TrimSpace(resp.Stdout), strings.TrimSpace(resp.Stderr), fmt.Sprintf("exit %d", *resp.ExitCode)))
		return fmt.Errorf("%w: pod %s failed CUDA cuInit (%s)", errRunPodBrokenHost, podID, detail)
	}
	return nil
}

func fetchRunPodHostKey(ctx context.Context, apiKey, podID string) (string, error) {
	path := "/v2/pods/" + url.PathEscape(podID) + "/exec"
	reqBody := map[string]any{
		"command": []string{"sh", "-c", runpodHostKeyCmd},
	}
	attempts := max(runpodExecMaxAttempts, 1)
	var lastErr error
	for attempt := range attempts {
		status, raw, err := runpodDoJSON(ctx, apiKey, http.MethodPost, path, reqBody)
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			lastErr = fmt.Errorf("runpod exec host key: %w", err)
		} else if status >= 200 && status < 300 {
			var resp runpodExecResp
			if jerr := json.Unmarshal(raw, &resp); jerr != nil {
				lastErr = fmt.Errorf("runpod exec decode: %w", jerr)
			} else if resp.TimedOut {
				lastErr = errors.New("runpod exec timed out waiting for SSH host key")
			} else if resp.ExitCode != nil && *resp.ExitCode != 0 {
				lastErr = fmt.Errorf("runpod sshd host key not ready yet (exit %d)", *resp.ExitCode)
			} else {
				line := firstNonEmptyLine(resp.Stdout)
				if session.ValidHostKey(line) {
					return line, nil
				}
				if line == "" {
					lastErr = errors.New("runpod sshd host key not ready yet (empty output)")
				} else {
					return "", fmt.Errorf("runpod pod %s returned invalid SSH host key", podID)
				}
			}
		} else if status == http.StatusConflict || status == http.StatusServiceUnavailable || status == http.StatusBadGateway || status == http.StatusGatewayTimeout {
			lastErr = fmt.Errorf("runpod exec HTTP %d: %s", status, runpodHTTPErrDetail(raw, apiKey))
		} else {
			return "", fmt.Errorf("runpod exec HTTP %d: %s", status, runpodHTTPErrDetail(raw, apiKey))
		}

		if attempt+1 < attempts {
			timer := time.NewTimer(runpodExecRetryInterval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return "", ctx.Err()
			case <-timer.C:
			}
		}
	}
	if lastErr == nil {
		lastErr = errors.New("failed to fetch SSH host key")
	}
	return "", lastErr
}

func firstNonEmptyLine(s string) string {
	for line := range strings.SplitSeq(s, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			return t
		}
	}
	return ""
}

// Status reports the RunPod pod's state.
func (b runpodBackend) Status(ctx context.Context, s *session.Session) Status {
	st, _ := b.StatusErr(ctx, s)
	return st
}

// StatusErr reports the RunPod pod's state with an error cause when Unknown.
func (runpodBackend) StatusErr(ctx context.Context, s *session.Session) (Status, error) {
	if s.Agent == "" {
		return Stopped, nil
	}
	apiKey, err := requireRunPodAPIKey()
	if err != nil {
		return Unknown, err
	}
	status, raw, err := runpodDoJSON(ctx, apiKey, http.MethodGet, "/v2/pods/"+url.PathEscape(s.Agent), nil)
	if err != nil {
		return Unknown, fmt.Errorf("runpod status: %w", err)
	}
	if status == http.StatusNotFound {
		return Stopped, nil
	}
	if status < 200 || status >= 300 {
		return Unknown, fmt.Errorf("runpod status HTTP %d: %s", status, runpodHTTPErrDetail(raw, apiKey))
	}
	var pod runpodPod
	if err := json.Unmarshal(raw, &pod); err != nil {
		return Unknown, fmt.Errorf("runpod status decode: %w", err)
	}
	switch strings.ToUpper(pod.Status) {
	case "RUNNING", "PROVISIONING", "STARTING":
		return Running, nil
	case "EXITED", "TERMINATED":
		return Stopped, nil
	case "ERROR":
		return Failed, nil
	default:
		return Unknown, fmt.Errorf("runpod pod %s has unrecognized status %q", s.Agent, textbound.SingleLine(pod.Status))
	}
}

// Release permanently deletes the RunPod pod.
func (runpodBackend) Release(ctx context.Context, s *session.Session) error {
	if s.Agent == "" {
		return nil
	}
	apiKey, err := requireRunPodAPIKey()
	if err != nil {
		return err
	}
	status, raw, err := runpodDoJSON(ctx, apiKey, http.MethodDelete, "/v2/pods/"+url.PathEscape(s.Agent), nil)
	if err != nil {
		return fmt.Errorf("runpod release: %w", err)
	}
	if status == http.StatusOK || status == http.StatusNoContent || status == http.StatusNotFound {
		return nil
	}
	return fmt.Errorf("runpod release HTTP %d: %s", status, runpodHTTPErrDetail(raw, apiKey))
}

// Pause stops the RunPod pod (releasing GPU compute billing while keeping persistent storage).
func (runpodBackend) Pause(ctx context.Context, s *session.Session) error {
	if s.Agent == "" {
		return errors.New("runpod session has no pod id")
	}
	apiKey, err := requireRunPodAPIKey()
	if err != nil {
		return err
	}
	status, raw, err := runpodDoJSON(ctx, apiKey, http.MethodPost, "/v2/pods/"+url.PathEscape(s.Agent)+"/action", map[string]string{"action": "stop"})
	if err != nil {
		return fmt.Errorf("runpod pause: %w", err)
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("runpod pause HTTP %d: %s", status, runpodHTTPErrDetail(raw, apiKey))
	}
	return nil
}

// Resume starts a stopped RunPod pod, waits for direct SSH readiness, fetches a fresh
// SSH host key, and updates s.Addr, s.User, s.HostKey, and s.CostPerHour.
func (runpodBackend) Resume(ctx context.Context, s *session.Session) (bool, error) {
	if s.Agent == "" {
		return false, errors.New("runpod session has no pod id")
	}
	apiKey, err := requireRunPodAPIKey()
	if err != nil {
		return false, err
	}
	status, raw, err := runpodDoJSON(ctx, apiKey, http.MethodPost, "/v2/pods/"+url.PathEscape(s.Agent)+"/action", map[string]string{"action": "start"})
	if err != nil {
		return false, fmt.Errorf("runpod resume: %w", err)
	}
	if status < 200 || status >= 300 {
		return false, fmt.Errorf("runpod resume HTTP %d: %s", status, runpodHTTPErrDetail(raw, apiKey))
	}

	pod, user, addr, err := waitRunPodReady(ctx, apiKey, s.Agent)
	if err != nil {
		return false, err
	}
	hostKey, err := fetchRunPodHostKey(ctx, apiKey, s.Agent)
	if err != nil {
		return false, err
	}

	s.Transport = session.TransportSSH
	s.Addr = addr
	s.User = user
	s.HostKey = hostKey
	if pod.Cost > 0 {
		s.CostPerHour = pod.Cost
	}
	return true, nil
}

type runpodBillingRecord struct {
	TotalAmount  float64 `json:"totalAmount"`
	GPUAmount    float64 `json:"gpuAmount"`
	DiskAmount   float64 `json:"diskAmount"`
	TimeBilledMs int64   `json:"timeBilledMs"`
}

func fetchRunPodPodBilling(ctx context.Context, apiKey, podID string) (totalUSD, gpuUSD, diskUSD float64, billedMs int64, ok bool) {
	q := url.Values{}
	q.Set("podId", podID)
	status, raw, err := runpodDoJSON(ctx, apiKey, http.MethodGet, "/v2/billing/pods?"+q.Encode(), nil)
	if err != nil || status < 200 || status >= 300 {
		return 0, 0, 0, 0, false
	}
	records, err := decodeRunPodBillingRecords(raw)
	if err != nil {
		return 0, 0, 0, 0, false
	}
	for _, r := range records {
		totalUSD += r.TotalAmount
		gpuUSD += r.GPUAmount
		diskUSD += r.DiskAmount
		if r.TimeBilledMs > 0 {
			billedMs += r.TimeBilledMs
		}
	}
	return totalUSD, gpuUSD, diskUSD, billedMs, totalUSD > 0 || billedMs > 0
}

func decodeRunPodBillingRecords(raw []byte) ([]runpodBillingRecord, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil
	}
	if trimmed[0] == '[' {
		var list []runpodBillingRecord
		return list, json.Unmarshal(trimmed, &list)
	}
	var env struct {
		Records      []runpodBillingRecord `json:"records"`
		Data         []runpodBillingRecord `json:"data"`
		Billing      []runpodBillingRecord `json:"billing"`
		TotalAmount  float64               `json:"totalAmount"`
		GPUAmount    float64               `json:"gpuAmount"`
		DiskAmount   float64               `json:"diskAmount"`
		TimeBilledMs int64                 `json:"timeBilledMs"`
	}
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return nil, err
	}
	switch {
	case env.Records != nil:
		return env.Records, nil
	case env.Data != nil:
		return env.Data, nil
	case env.Billing != nil:
		return env.Billing, nil
	case env.TotalAmount > 0 || env.TimeBilledMs > 0:
		return []runpodBillingRecord{{
			TotalAmount:  env.TotalAmount,
			GPUAmount:    env.GPUAmount,
			DiskAmount:   env.DiskAmount,
			TimeBilledMs: env.TimeBilledMs,
		}}, nil
	default:
		return nil, nil
	}
}

// Usage returns RunPod billing or estimated runtime cost for session s.
func (runpodBackend) Usage(ctx context.Context, s *session.Session) (Usage, error) {
	if s.Agent == "" {
		return Usage{}, errors.New("runpod session has no pod id")
	}
	apiKey, err := requireRunPodAPIKey()
	if err != nil {
		return Usage{}, err
	}

	var pod runpodPod
	status, raw, err := runpodDoJSON(ctx, apiKey, http.MethodGet, "/v2/pods/"+url.PathEscape(s.Agent), nil)
	if err != nil {
		return Usage{}, fmt.Errorf("runpod usage: %w", err)
	}
	switch {
	case status == http.StatusNotFound:
		pod.Status = "TERMINATED"
	case status < 200 || status >= 300:
		return Usage{}, fmt.Errorf("runpod usage HTTP %d: %s", status, runpodHTTPErrDetail(raw, apiKey))
	default:
		if err := json.Unmarshal(raw, &pod); err != nil {
			return Usage{}, fmt.Errorf("runpod usage decode: %w", err)
		}
	}

	u := Usage{
		GPU:      cmp.Or(pod.GPU.ID, s.GPU),
		GPUCount: cmp.Or(pod.GPU.Count, s.GPUCount),
	}

	podStatus := strings.ToUpper(pod.Status)
	if podStatus != "EXITED" && podStatus != "TERMINATED" {
		u.CostPerHour = cmp.Or(pod.Cost, s.CostPerHour)
	}

	if totalUSD, gpuUSD, diskUSD, billedMs, ok := fetchRunPodPodBilling(ctx, apiKey, s.Agent); ok {
		u.Source = "runpod-billing"
		u.CostUSD = totalUSD
		u.GPUCostUSD = gpuUSD
		u.DiskCostUSD = diskUSD
		u.BilledSeconds = uint64(billedMs / 1000)
	} else {
		u.Source = "runpod-estimate"
		var secs uint64
		if up := pod.Runtime.uptimeSecs(); up > 0 {
			secs = uint64(up)
		} else if podStatus == "RUNNING" && !s.Created.IsZero() {
			if d := time.Since(s.Created); d > 0 {
				secs = uint64(d.Seconds())
			}
		}
		rate := cmp.Or(pod.Cost, s.CostPerHour)
		u.BilledSeconds = secs
		u.CostUSD = float64(secs) * rate / 3600.0
		u.GPUCostUSD = u.CostUSD
	}

	if bal, _, berr := fetchRunPodBalance(ctx, apiKey); berr == nil {
		u.AccountBalanceUSD = &bal
	}
	return u, nil
}

func fetchRunPodBalance(ctx context.Context, apiKey string) (float64, string, error) {
	status, raw, err := runpodDoJSON(ctx, apiKey, http.MethodGet, "/v2/billing/balance", nil)
	if err != nil {
		return 0, "", fmt.Errorf("runpod balance: %w", err)
	}
	if status < 200 || status >= 300 {
		return 0, "", fmt.Errorf("runpod balance HTTP %d: %s", status, runpodHTTPErrDetail(raw, apiKey))
	}
	var resp struct {
		BalanceAmount float64 `json:"balanceAmount"`
		BillingMode   string  `json:"billingMode"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return 0, "", fmt.Errorf("runpod balance decode: %w", err)
	}
	return resp.BalanceAmount, resp.BillingMode, nil
}

// RunPodAccountBalance fetches the RunPod account credit balance and billing mode.
func RunPodAccountBalance(ctx context.Context) (balance float64, billingMode string, err error) {
	apiKey, err := requireRunPodAPIKey()
	if err != nil {
		return 0, "", err
	}
	return fetchRunPodBalance(ctx, apiKey)
}

// RunPodPodSummary describes one RunPod pod discovered during account inspection.
type RunPodPodSummary struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Status      string  `json:"status"`
	GPU         string  `json:"gpu,omitempty"`
	GPUCount    int     `json:"gpu_count,omitempty"`
	CostPerHour float64 `json:"cost_per_hour,omitempty"`
}

// RunPodQuota summarizes active GPU usage across the RunPod account and spend-rate limits.
type RunPodQuota struct {
	ActiveGPUs       int      `json:"active_gpus"`
	ActivePods       int      `json:"active_pods"`
	SpendRateCurrent float64  `json:"spend_rate_current"`
	SpendRateLimit   *float64 `json:"spend_rate_limit,omitempty"`
}

// RunPodAccountQuota reads active GPU counts across all account pods and spend-rate limits.
func RunPodAccountQuota(ctx context.Context) (RunPodQuota, error) {
	apiKey, err := requireRunPodAPIKey()
	if err != nil {
		return RunPodQuota{}, err
	}
	var q RunPodQuota
	pods, err := listAllRunPodPods(ctx, apiKey)
	if err != nil {
		return RunPodQuota{}, err
	}
	for _, p := range pods {
		if slices.Contains([]string{"RUNNING", "PROVISIONING", "STARTING"}, strings.ToUpper(p.Status)) {
			q.ActivePods++
			if p.GPU.Count > 0 {
				q.ActiveGPUs += p.GPU.Count
			}
		}
	}
	status, raw, lerr := runpodDoJSON(ctx, apiKey, http.MethodGet, "/v2/account/limits", nil)
	if lerr == nil && status >= 200 && status < 300 {
		var resp struct {
			SpendRate *struct {
				Current float64  `json:"current"`
				Limit   *float64 `json:"limit"`
			} `json:"spendRate"`
		}
		if json.Unmarshal(raw, &resp) == nil && resp.SpendRate != nil {
			q.SpendRateCurrent = resp.SpendRate.Current
			q.SpendRateLimit = resp.SpendRate.Limit
		}
	}
	return q, nil
}

func listAllRunPodPods(ctx context.Context, apiKey string) ([]runpodPod, error) {
	var all []runpodPod
	cursor := ""
	seenCursors := map[string]bool{}
	for range runpodMaxListPages {
		path := "/v2/pods"
		if cursor != "" {
			vals := url.Values{}
			vals.Set("cursor", cursor)
			path += "?" + vals.Encode()
		}
		status, raw, err := runpodDoJSON(ctx, apiKey, http.MethodGet, path, nil)
		if err != nil {
			return nil, fmt.Errorf("runpod list pods: %w", err)
		}
		if status < 200 || status >= 300 {
			return nil, fmt.Errorf("runpod list pods HTTP %d: %s", status, runpodHTTPErrDetail(raw, apiKey))
		}
		pods, nextCursor, err := decodeRunPodPodList(raw)
		if err != nil {
			return nil, fmt.Errorf("runpod list pods decode: %w", err)
		}
		all = append(all, pods...)
		if nextCursor == "" || seenCursors[nextCursor] {
			break
		}
		seenCursors[nextCursor] = true
		cursor = nextCursor
	}
	return all, nil
}

// RunPodSortiePods lists all RunPod pods whose name starts with "sortie-",
// following pagination.nextCursor across pages.
func RunPodSortiePods(ctx context.Context) ([]RunPodPodSummary, error) {
	apiKey, err := requireRunPodAPIKey()
	if err != nil {
		return nil, err
	}
	pods, err := listAllRunPodPods(ctx, apiKey)
	if err != nil {
		return nil, err
	}
	var out []RunPodPodSummary
	for _, p := range pods {
		if !strings.HasPrefix(p.Name, "sortie-") {
			continue
		}
		out = append(out, RunPodPodSummary{
			ID:          p.ID,
			Name:        p.Name,
			Status:      strings.ToUpper(p.Status),
			GPU:         p.GPU.ID,
			GPUCount:    p.GPU.Count,
			CostPerHour: p.Cost,
		})
	}
	return out, nil
}

func decodeRunPodPodList(raw []byte) ([]runpodPod, string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, "", nil
	}
	if trimmed[0] == '[' {
		var list []runpodPod
		return list, "", json.Unmarshal(trimmed, &list)
	}
	var env struct {
		Pods       []runpodPod `json:"pods"`
		Data       []runpodPod `json:"data"`
		Pagination *struct {
			NextCursor string `json:"nextCursor"`
		} `json:"pagination"`
	}
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return nil, "", err
	}
	next := ""
	if env.Pagination != nil {
		next = env.Pagination.NextCursor
	}
	if env.Pods != nil {
		return env.Pods, next, nil
	}
	return env.Data, next, nil
}
