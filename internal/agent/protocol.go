// Package agent implements the opt-in, zero-dependency SSH-stdio guest helper
// protocol and handlers for sortie-agent.
package agent

import "encoding/json"

// MaxLineBytes caps one NDJSON frame in either direction.
const MaxLineBytes = 4 << 20

// Request is one NDJSON RPC request (ID == 0 denotes a notification such as "cancel").
type Request struct {
	ID     uint64          `json:"id,omitempty"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

// Response is one NDJSON RPC response.
type Response struct {
	ID     uint64          `json:"id"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *RPCError       `json:"error,omitempty"`
}

// RPCError carries a structured error returned by a handler.
type RPCError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string { return e.Message }

// CancelParams identifies an in-flight request to cancel.
type CancelParams struct {
	ID uint64 `json:"id"`
}

// PingResult reports helper identity and runtime platform.
type PingResult struct {
	Version string `json:"version"`
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	PID     int    `json:"pid"`
}

// GPUStats reports one NVIDIA GPU reading when nvidia-smi is available.
type GPUStats struct {
	Index          int    `json:"index"`
	Name           string `json:"name"`
	UtilPercent    uint64 `json:"util_percent"`
	MemoryUsedMiB  uint64 `json:"memory_used_mib"`
	MemoryTotalMiB uint64 `json:"memory_total_mib"`
}

// StatsResult matches sortie stats fields plus optional GPU metrics.
type StatsResult struct {
	CPUPercent     uint64     `json:"cpu_percent"`
	MemoryUsedKiB  uint64     `json:"memory_used_kib"`
	MemoryTotalKiB uint64     `json:"memory_total_kib"`
	DiskUsedKiB    uint64     `json:"disk_used_kib"`
	DiskTotalKiB   uint64     `json:"disk_total_kib"`
	RxBytes        uint64     `json:"rx_bytes"`
	TxBytes        uint64     `json:"tx_bytes"`
	GPUs           []GPUStats `json:"gpus,omitempty"`
}

// InventoryResult reports host OS, architecture, CPUs, memory, and root disk.
type InventoryResult struct {
	OS             string `json:"os"`
	Arch           string `json:"arch"`
	LogicalCPUs    uint64 `json:"logical_cpus"`
	MemoryTotalKiB uint64 `json:"memory_total_kib"`
	DiskTotalKiB   uint64 `json:"disk_total_kib"`
}

// MachineResult reports Linux counters and optional VNC port for sortie libvirt.
type MachineResult struct {
	Arch           string `json:"arch"`
	CPUs           uint32 `json:"cpus"`
	HZ             uint64 `json:"hz"`
	BusyTicks      uint64 `json:"busy_ticks"`
	MemoryTotalKiB uint64 `json:"memory_total_kib"`
	MemoryAvailKiB uint64 `json:"memory_avail_kib"`
	RxBytes        uint64 `json:"rx_bytes"`
	TxBytes        uint64 `json:"tx_bytes"`
	VNCPort        uint16 `json:"vnc_port"`
}

// RunStateParams specifies the session directory and tmux target.
type RunStateParams struct {
	Dir    string `json:"dir"`
	Target string `json:"target"`
}

// RunStateResult reports "running", "exited N", or "gone".
type RunStateResult struct {
	State string `json:"state"`
}

// HealthParams specifies what sortie health checks for a session.
type HealthParams struct {
	Dir       string `json:"dir"`
	Target    string `json:"target"`
	Profile   string `json:"profile"`
	Image     string `json:"image"`
	Container string `json:"container"`
}

// HealthResult matches sortie health's output model.
type HealthResult struct {
	Status   string `json:"status"`
	Check    string `json:"check"`
	ExitCode *int   `json:"exit_code,omitempty"`
}

// SyncRemoteFile describes one existing remote regular file.
type SyncRemoteFile struct {
	Exec bool   `json:"exec"`
	Sum  string `json:"sum"`
}

// SyncInspectParams requests symlink/type validation and SHA-256 inspection under Root.
type SyncInspectParams struct {
	Root  string   `json:"root"`
	Dirs  []string `json:"dirs"`
	Files []string `json:"files"`
}

// SyncInspectResult returns existing directory indexes and inspected regular files.
type SyncInspectResult struct {
	ExistingDirs []int                  `json:"existing_dirs"`
	Files        map[int]SyncRemoteFile `json:"files"`
}

// MetricSample records one timestamped stats reading in the daemon ring buffer.
type MetricSample struct {
	Timestamp int64       `json:"timestamp"`
	Stats     StatsResult `json:"stats"`
}

// MetricsHistoryParams queries buffered metric samples since a Unix timestamp.
type MetricsHistoryParams struct {
	Since int64 `json:"since,omitempty"`
	Limit int   `json:"limit,omitempty"`
}

// MetricsHistoryResult returns buffered metric samples in chronological order.
type MetricsHistoryResult struct {
	Samples []MetricSample `json:"samples"`
}

// Event records one lifecycle event emitted by the resident daemon.
type Event struct {
	Seq       uint64 `json:"seq"`
	Timestamp int64  `json:"timestamp"`
	SessionID string `json:"session_id"`
	Kind      string `json:"kind"`
	ExitCode  *int   `json:"exit_code,omitempty"`
	Detail    string `json:"detail,omitempty"`
}

// EventsParams queries buffered daemon events.
type EventsParams struct {
	SessionID string `json:"session_id,omitempty"`
	SinceSeq  uint64 `json:"since_seq,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}

// EventsResult returns matching daemon events in sequence order.
type EventsResult struct {
	Events []Event `json:"events"`
}

// SuperviseSpec defines offline-resilient supervision executed on the guest.
type SuperviseSpec struct {
	ID          string `json:"id"`
	Dir         string `json:"dir"`
	Target      string `json:"target"`
	TimeoutAt   int64  `json:"timeout_at,omitempty"`
	ReleaseAt   int64  `json:"release_at,omitempty"`
	MaxRetries  int    `json:"max_retries,omitempty"`
	Cloud       bool   `json:"cloud,omitempty"`
	ReleaseFile string `json:"release_file,omitempty"`
}

// SupervisedStatus describes one supervised session held by the daemon.
type SupervisedStatus struct {
	Spec     SuperviseSpec `json:"spec"`
	State    string        `json:"state"`
	Retries  int           `json:"retries"`
	LastExit *int          `json:"last_exit,omitempty"`
	TimedOut bool          `json:"timed_out,omitempty"`
	Released bool          `json:"released,omitempty"`
	Done     bool          `json:"done,omitempty"`
}

// SuperviseCancelParams identifies a supervision plan to remove.
type SuperviseCancelParams struct {
	ID string `json:"id"`
}

// SuperviseListResult returns all supervision plans known to the daemon.
type SuperviseListResult struct {
	Items []SupervisedStatus `json:"items"`
}

// LogTailParams requests the tail of run.log inside Dir (regular file only).
type LogTailParams struct {
	Dir      string `json:"dir"`
	MaxBytes int    `json:"max_bytes,omitempty"`
}

// LogTailResult carries the bounded tail of run.log.
type LogTailResult struct {
	Content   string `json:"content"`
	Size      int64  `json:"size"`
	Truncated bool   `json:"truncated"`
}

// DaemonInfoResult reports resident daemon health, ring sizes, and plans.
type DaemonInfoResult struct {
	Version       string             `json:"version"`
	PID           int                `json:"pid"`
	StartedAt     int64              `json:"started_at"`
	Socket        string             `json:"socket"`
	Supervised    []SupervisedStatus `json:"supervised"`
	MetricSamples int                `json:"metric_samples"`
	EventCount    int                `json:"event_count"`
}

// DaemonStopParams controls whether active supervision plans block shutdown.
type DaemonStopParams struct {
	Force bool `json:"force,omitempty"`
}

// DaemonStopResult confirms shutdown acceptance.
type DaemonStopResult struct {
	Stopped bool `json:"stopped"`
}
