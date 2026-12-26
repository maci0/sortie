package remote

import (
	"encoding/json"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

// The JSON report and its DF/error lines are saved and shared, so an
// absolute path under $HOME collapses to ~ instead of naming the login user.
func TestBenchRedactHome(t *testing.T) {
	const probe = `import sys
sys.path.insert(0, sys.argv[1])
import profile_bench
bad = 0
for got, want in [
    (profile_bench.redact_home("/home/janeq/.sortie/sess1"), "~/.sortie/sess1"),
    (profile_bench.redact_home("/home/janeq"), "~"),
    (profile_bench.redact_home("/home/janeq2/x"), "/home/janeq2/x"),
    (profile_bench.redact_home("/var/tmp/x"), "/var/tmp/x"),
    (profile_bench.redact_home("open /home/janeq/.sortie/g: denied"), "open ~/.sortie/g: denied"),
]:
    if got != want:
        print(repr(got), "want", repr(want))
        bad = 1
sys.exit(bad)
`
	probePython(t, "redact_home", []string{"HOME=/home/janeq"}, probe)
	const rootProbe = `import sys
sys.path.insert(0, sys.argv[1])
import profile_bench
for text in ("/", "/var/tmp/x", "//a"):
    got = profile_bench.redact_home(text)
    if got != text:
        print(repr(got), "want", repr(text))
        sys.exit(1)
`
	probePython(t, "redact_home root", []string{"HOME=/"}, rootProbe)
}

// A mount point is filesystem bytes, so a
// legal non-UTF-8 name or one holding U+2028 must not abort system_facts or split
// into fields; the parsed form is compared with realpath output, which uses
// surrogateescape.
func TestBenchParseMountsKeepsMountNames(t *testing.T) {
	const probe = `import sys
sys.path.insert(0, sys.argv[1])
import profile_bench
got = profile_bench.parse_mounts("/dev/sda1 /mnt/\udcff ext4 rw 0 0\n/dev/sdb1 /mnt/my\\040disk xfs rw 0 0\n/dev/sdc1 /mnt/line\u2028sep btrfs rw 0 0\n")
want = [("/mnt/\udcff", "ext4"), ("/mnt/my disk", "xfs"), ("/mnt/line\u2028sep", "btrfs")]
if got != want:
    print(repr(got), "want", repr(want))
    sys.exit(1)
`
	probePython(t, "parse_mounts", nil, probe)
}

// The CPU and memory rates are one chip's numbers, so the report names
// that chip; a /proc/cpuinfo core naming no model reads "unknown", not an empty field or a
// neighbour's chip.
func TestBenchParseCPUModel(t *testing.T) {
	const probe = `import sys
sys.path.insert(0, sys.argv[1])
import profile_bench
two_cores = "processor\t: 0\nmodel name\t: AMD EPYC 7B12 64-Core Processor\n\nprocessor\t: 1\nmodel name\t: AMD EPYC 7B12 64-Core Processor\n\n"
for got, want in [
    (profile_bench.parse_cpu_model(two_cores), "AMD EPYC 7B12 64-Core Processor"),
    (profile_bench.parse_cpu_model("processor\t: 0\nmodel name\t:\n"), "unknown"),
    (profile_bench.parse_cpu_model(""), "unknown"),
]:
    if got != want:
        print(repr(got), "want", repr(want))
        sys.exit(1)
`
	probePython(t, "parse_cpu_model", nil, probe)
}

// The busy and steal CPU-seconds a saved rate is read against come
// from /proc/stat's aggregate line (user nice system idle iowait irq softirq steal, USER_HZ):
// busy excludes idle and iowait, steal is its own field, and a line with other fields yields no
// reading rather than a wrong one.
func TestBenchParseCPUSeconds(t *testing.T) {
	const probe = `import sys
sys.path.insert(0, sys.argv[1])
import profile_bench
for text, want in [
    # 100+100+800+50+25 = 1075 jiffies; busy drops idle (800) and iowait (50) = 225, steal 25.
    ("cpu  100 0 100 800 50 0 0 25 0 0\ncpu0 1 0 1 8 0 0 0 0 0 0\n", (2.25, 0.25, 10.75)),
    ("cpu 0 0 0 0 0 0 0 0 0 0\n", (0.0, 0.0, 0.0)),
    ("", None),
    ("cpu 1 2 3\n", None),
    ("cpu a b c d e f g h\n", None),
    ("intr 1 2 3\n", None),
]:
    got = profile_bench.parse_cpu_seconds(text)
    if got != want:
        print(repr(got), "want", repr(want), "for", repr(text))
        sys.exit(1)
for start, end, wall, want in [
    ((1.0, 0.5, 100.0), (3.25, 0.75, 105.0), 2.0, {"busy": 2.25, "steal": 0.25, "wall": 2.0}),
    (None, (3.25, 0.75, 105.0), 2.0, None),
    ((1.0, 0.5, 100.0), None, 2.0, None),
    # /proc/stat counters restart at boot: a window across a reboot is no
    # window, not negative CPU time.
    ((3.0, 0.5, 100.0), (1.0, 0.75, 105.0), 2.0, None),
    ((3.0, 0.75, 100.0), (4.0, 0.5, 105.0), 2.0, None),
    # A reboot whose fresh counters already exceed the old busy and steal is
    # still a reboot: the totals fall, so it is no window.
    ((1.0, 0.5, 10.0), (2.0, 0.6, 3.0), 2.0, None),
]:
    got = profile_bench.cpu_window(start, end, wall)
    if got != want:
        print("cpu_window", repr(got), "want", repr(want))
        sys.exit(1)
`
	probePython(t, "parse_cpu_seconds", nil, probe)
}

// The report's busy and stolen CPU-seconds are saved when
// /proc/stat read on both sides of the timed steps; an absent window is named on stderr, so a
// reader cannot take it for a line written before the fields existed.
func TestBenchCPUStealWindowNamed(t *testing.T) {
	const probe = `import contextlib, io, sys
sys.path.insert(0, sys.argv[1])
import profile_bench

report = {"system": {}}
buf = io.StringIO()
with contextlib.redirect_stderr(buf):
    got = profile_bench.record_cpu_window(report, (1.0, 0.5, 100.0), (3.25, 0.75, 105.0), 2.0)
if got != {"busy": 2.25, "steal": 0.25, "wall": 2.0} or report["system"]["cpu_window_s"] != got:
    print("window", got, report)
    sys.exit(1)
if "CPU_WINDOW busy=2.25s steal=0.25s wall=2.00s" not in buf.getvalue():
    print("stderr", repr(buf.getvalue()))
    sys.exit(1)

for start, end in (((3.0, 0.5, 100.0), (1.0, 0.75, 105.0)), (None, (3.25, 0.75, 105.0)), ((1.0, 0.5, 100.0), None)):
    report = {"system": {}}
    buf = io.StringIO()
    with contextlib.redirect_stderr(buf):
        got = profile_bench.record_cpu_window(report, start, end, 2.0)
    if got is not None or report["system"]:
        print("an absent window was saved", start, end, got, report)
        sys.exit(1)
    if "CPU_WINDOW unavailable" not in buf.getvalue():
        print("stderr for", start, end, repr(buf.getvalue()))
        sys.exit(1)
`
	probePython(t, "record_cpu_window", nil, probe)
}

// TestBenchProfileSmallJSON runs the bench profile at BENCH_SCALE=small with the HTTPS step
// skipped (curl is guarded) and checks the last stdout line is the JSON report; the disk
// step writes and removes a 4 MiB file under /var/tmp, as the real profile does.
func TestBenchProfileSmallJSON(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("bench profile runs only on Linux x86_64")
	}
	r := runProfile(t, "profile_bench.py", stubDir(t, map[string]string{"curl": "echo '" + benchCurlVersion + "'\n"}), t.TempDir(),
		[]string{"BENCH_SCALE=small", "BENCH_SKIP_NET=1"}, []string{"--extra"})
	if !strings.Contains(r.stderr, "bench profile: ignoring arguments: --extra\n") {
		t.Errorf("stderr lacks the ignored-arguments warning: %q", r.stderr)
	}
	lines := strings.Split(strings.TrimSuffix(r.stdout, "\n"), "\n")
	if len(lines) != 1 {
		t.Fatalf("stdout has %d lines, want only the JSON report: %q", len(lines), r.stdout)
	}
	var report struct {
		Profile string   `json:"profile"`
		Scale   string   `json:"scale"`
		Skipped []string `json:"skipped"`
		System  struct {
			VCPUs      int       `json:"vcpus"`
			CPU        string    `json:"cpu"`
			Python     string    `json:"python"`
			SHA256Impl string    `json:"sha256_impl"`
			Curl       string    `json:"curl"`
			LoadAvg    []float64 `json:"loadavg"`
			LoadAvgEnd []float64 `json:"loadavg_end"`
			CPUWindow  struct {
				Busy  float64 `json:"busy"`
				Steal float64 `json:"steal"`
				Wall  float64 `json:"wall"`
			} `json:"cpu_window_s"`
			MemTotalKiB int    `json:"mem_total_kib"`
			Uname       string `json:"uname"`
			DF          []struct {
				Path       string `json:"path"`
				Type       string `json:"type"`
				TotalBytes int64  `json:"total_bytes"`
			} `json:"df"`
		} `json:"system"`
		Metrics []struct {
			Name  string   `json:"name"`
			Unit  string   `json:"unit"`
			Value *float64 `json:"value"`
		} `json:"metrics"`
		Errors map[string]string `json:"errors"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &report); err != nil {
		t.Fatalf("last stdout line is not JSON: %v: %q", err, lines[0])
	}
	// A filesystem without O_DIRECT (tmpfs) fails the disk step, which the report names and
	// the run refuses: that alone may exit 1, and leaves no disk rates to check.
	direct := directIOCapable(t)
	if r.code != 0 && (direct || len(report.Errors) != 1 || report.Errors["disk"] == "") {
		t.Fatalf("exit %d stderr %q errors %v", r.code, r.stderr, report.Errors)
	}
	if report.Profile != "bench" || report.Scale != "small" {
		t.Errorf("profile %q scale %q", report.Profile, report.Scale)
	}
	// BENCH_SKIP_NET=1: the saved line must name the step it skipped, so a report with no
	// HTTPS metrics is not read as a run that measured fewer steps.
	if len(report.Skipped) != 1 || report.Skipped[0] != "https" {
		t.Errorf("skipped %v, want [https]", report.Skipped)
	}
	s := report.System
	if s.VCPUs < 1 || s.MemTotalKiB < 1 || s.Uname != "Linux x86_64" {
		t.Errorf("system facts %+v", s)
	}
	// A saved rate is read against what the metric values do not carry: the CPU model, the
	// load average before and after its timed steps, the python3 version and the SHA-256
	// implementation.
	if s.CPU == "" || s.Python == "" || s.SHA256Impl == "" || len(s.LoadAvg) != 3 || len(s.LoadAvgEnd) != 3 {
		t.Errorf("machine fingerprint cpu %q python %q sha256 %q loadavg %v end %v, want all of them",
			s.CPU, s.Python, s.SHA256Impl, s.LoadAvg, s.LoadAvgEnd)
	}
	// The HTTPS rows are curl's TLS and HTTP stack as much as the link's, so a saved rate names
	// the client that measured it.
	if s.Curl != benchCurlVersion || !strings.Contains(r.stderr, "CURL "+benchCurlVersion) {
		t.Errorf("curl client %q (stderr names it CURL), want %q", s.Curl, benchCurlVersion)
	}
	if !strings.Contains(r.stderr, "LOADAVG_END ") {
		t.Errorf("stderr lacks the end load average: %q", r.stderr)
	}
	// Minute-scale load averages miss contention during short steps. Include busy
	// and stolen CPU-seconds from those steps to interpret differences between VMs.
	if s.CPUWindow.Wall <= 0 || !strings.Contains(r.stderr, "CPU_WINDOW busy=") {
		t.Errorf("cpu window %+v (stderr names it CPU_WINDOW), want the busy/steal seconds of the timed steps",
			s.CPUWindow)
	}
	if len(s.DF) != 3 || s.DF[0].Path != "/" || s.DF[1].Path != "~/.sortie/sess1" || s.DF[2].Path != "/var/tmp" {
		t.Errorf("df %+v, want /, ~/.sortie/sess1, /var/tmp", s.DF)
	}
	// The report and the DF lines are saved and shared: the session dir must not
	// carry the login user's home path into them.
	if strings.Contains(r.stdout+r.stderr, r.home) {
		t.Errorf("output names the home directory %q:\n%s%s", r.home, r.stdout, r.stderr)
	}
	for _, d := range s.DF {
		if d.Type == "" || d.TotalBytes <= 0 {
			t.Errorf("df entry %+v", d)
		}
	}
	got := map[string]string{}
	for _, m := range report.Metrics {
		if m.Value == nil || *m.Value <= 0 {
			t.Errorf("metric %s has no positive value", m.Name)
		}
		got[m.Name] = m.Unit
	}
	want := map[string]string{
		"cpu_sha256_1_thread":  "MiB/s",
		"cpu_sha256_all_vcpus": "MiB/s",
		"memory_copy":          "MiB/s",
	}
	// O_DIRECT is unsupported on some filesystems (tmpfs); the report then names the error.
	if report.Errors["disk"] == "" {
		want["disk_seq_write_direct_sync"] = "MiB/s"
		want["disk_seq_read_direct"] = "MiB/s"
		want["disk_4k_random_read_qd1"] = "IOPS"
		want["disk_4k_random_read_qd1_latency"] = "us/op"
	}
	for name, unit := range want {
		if got[name] != unit {
			t.Errorf("metric %s unit %q, want %q", name, got[name], unit)
		}
	}
	if len(got) != len(want) {
		t.Errorf("metrics %v, want exactly %v", got, want)
	}
}

// TestBenchProfileHTTPSNamesTheDownload runs the HTTPS step against a stub curl printing the
// documented format line, so it needs no network: the metrics come from that line, and the
// report names the workload sizes and the profile's SHA-256, matching a saved run to the code
// and sizes that produced it.
func TestBenchProfileHTTPSNamesTheDownload(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("bench profile runs only on Linux x86_64")
	}
	const line = "code=200 bytes=20873516 Bps=79363174 first_byte_s=0.188640 total_s=0.266699"
	stub := stubDir(t, map[string]string{"curl": "echo '" + line + "'\n"})
	r := runProfile(t, "profile_bench.py", stub, t.TempDir(), []string{"BENCH_SCALE=small"}, nil)
	if !strings.Contains(r.stderr, "HTTPS "+line) {
		t.Errorf("stderr lacks the curl report: %q", r.stderr)
	}
	var report struct {
		ScriptSHA256 string `json:"script_sha256"`
		Workload     struct {
			HashBlocks  int `json:"hash_blocks"`
			RandomReads int `json:"random_reads"`
		} `json:"workload"`
		Metrics []struct {
			Name  string  `json:"name"`
			Value float64 `json:"value"`
		} `json:"metrics"`
		Errors map[string]string `json:"errors"`
	}
	lines := strings.Split(strings.TrimSuffix(r.stdout, "\n"), "\n")
	if len(lines) != 1 {
		t.Fatalf("stdout has %d lines, want only the JSON report: %q", len(lines), r.stdout)
	}
	if err := json.Unmarshal([]byte(lines[0]), &report); err != nil {
		t.Fatalf("last stdout line is not JSON: %v: %q", err, lines[0])
	}
	if len(report.ScriptSHA256) != 64 {
		t.Errorf("script_sha256 %q, want a hex SHA-256", report.ScriptSHA256)
	}
	if report.Workload.HashBlocks != 2 || report.Workload.RandomReads != 64 {
		t.Errorf("workload %+v, want the small scale's sizes", report.Workload)
	}
	got := map[string]float64{}
	sawBytes := false
	for _, m := range report.Metrics {
		got[m.Name] = m.Value
		if m.Name == "https_bytes" && m.Value == 20873516 {
			sawBytes = true
		}
	}
	for name, want := range map[string]float64{
		"https_download":           79363174,
		"https_time_to_first_byte": 0.18864,
		"https_total_time":         0.266699,
	} {
		if got[name] != want {
			t.Errorf("metric %s = %v, want %v", name, got[name], want)
		}
	}
	if !sawBytes {
		t.Errorf("https_bytes = %v, want the transfer size 20873516", got["https_bytes"])
	}
	if report.Errors["https"] != "" {
		t.Errorf("https error %q on a 200 download", report.Errors["https"])
	}
}

// TestBenchProfileHTTPSRefusesNonAsset checks a response that is not the pinned asset (an error
// page, a cut transfer) is reported in errors, never as a download rate of the wrong body.
func TestBenchProfileHTTPSRefusesNonAsset(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("bench profile runs only on Linux x86_64")
	}
	for _, c := range []struct {
		name, line, want string
	}{
		{"status", "code=503 bytes=1200 Bps=0 first_byte_s=0.01 total_s=0.02", "HTTP 503, want 200"},
		{"short", "code=200 bytes=1200 Bps=0 first_byte_s=0.01 total_s=0.02", "want the pinned 20873516-byte asset"},
		{"other-body", "code=200 bytes=30000000 Bps=0 first_byte_s=0.01 total_s=0.02", "want the pinned 20873516-byte asset"},
	} {
		t.Run(c.name, func(t *testing.T) {
			stub := stubDir(t, map[string]string{"curl": "echo '" + c.line + "'\n"})
			r := runProfile(t, "profile_bench.py", stub, t.TempDir(), []string{"BENCH_SCALE=small"}, nil)
			if r.code != 1 {
				t.Fatalf("exit %d, want 1: %q", r.code, r.stderr)
			}
			if !strings.Contains(r.stderr, "HTTPS_ERROR ") || !strings.Contains(r.stderr, c.want) {
				t.Errorf("stderr lacks the refused download %q: %q", c.want, r.stderr)
			}
			if strings.Contains(r.stdout, "https_") {
				t.Errorf("a refused download was reported as a rate: %q", r.stdout)
			}
		})
	}
}

// TestBenchGeekbenchScorelessRunRefused seeds a geekbench6 that exits 0 like a refused or
// aborted workload: a licensed run that printed no score is a Geekbench error, not a saved
// result with none. The scored run proves the check accepts a real one.
func TestBenchGeekbenchScorelessRunRefused(t *testing.T) {
	const probe = `import os, sys
sys.path.insert(0, sys.argv[1])
import profile_bench
profile_bench.MAP_COUNT_PATH = os.path.join(os.path.expanduser("~"), "max_map_count")
with open(profile_bench.MAP_COUNT_PATH, "w") as f:
    f.write("262144\n")

def seed(body):
    d = os.path.join(os.path.expanduser("~"), ".sortie", "geekbench", profile_bench.GEEKBENCH_VERSION)
    os.makedirs(d, exist_ok=True)
    p = os.path.join(d, "geekbench6")
    with open(p, "w") as f:
        f.write("#!/bin/sh\n" + body)
    os.chmod(p, 0o755)

seed('echo "Single-Core Score 1234"\necho "Multi-Core Score 5678"\n')
got = profile_bench.run_geekbench("a@example.com", "k")
if (got.get("single_core_score"), got.get("multi_core_score")) != (1234, 5678):
    print("scores", got)
    sys.exit(1)
seed('echo "Geekbench 6 aborted"\n')
try:
    profile_bench.run_geekbench("a@example.com", "k")
except OSError as err:
    if "single_core_score" not in str(err):
        print("error message", err)
        sys.exit(1)
else:
    print("a run with no score was accepted")
    sys.exit(1)
`
	probePython(t, "geekbench score check", []string{"HOME=" + t.TempDir()}, probe)
}

// A timed step that fails is named in the report's errors and the
// other steps still run, so one broken step is a refused verdict, not a run with no report; a
// signal (BaseException) still ends the run instead of being recorded as a step error.
func TestBenchStepFailureIsNamed(t *testing.T) {
	const probe = `import sys
sys.path.insert(0, sys.argv[1])
import profile_bench

ran = []
errors = {}
profile_bench.run_step(errors, "cpu", lambda: ran.append("cpu"))
if errors or ran != ["cpu"]:
    print("a clean step was recorded as a failure", ran, errors)
    sys.exit(1)

def boom():
    raise OSError("sample on fire in /home/janeq/.sortie")

errors = {}
profile_bench.run_step(errors, "disk", boom)
if errors.get("disk") != "sample on fire in ~/.sortie":
    print("step error", errors, "want the redacted message")
    sys.exit(1)

errors = {}
profile_bench.run_step(errors, "memory", lambda: (_ for _ in ()).throw(MemoryError()))
if "memory" not in errors:
    print("step error", errors, "want memory named")
    sys.exit(1)

try:
    profile_bench.run_step({}, "cpu", lambda: (_ for _ in ()).throw(KeyboardInterrupt()))
except KeyboardInterrupt:
    pass
else:
    print("run_step swallowed a signal")
    sys.exit(1)
`
	probePython(t, "run_step", []string{"HOME=/home/janeq"}, probe)
}

// A timed step that returns without raising and records none
// of its metrics measured nothing, so it is named in errors (a refused run) rather than leaving
// fewer numbers than the workload names; a step already named keeps its error, and a skipped
// step is not judged.
func TestBenchUnrecordedStepRefused(t *testing.T) {
	const probe = `import sys
sys.path.insert(0, sys.argv[1])
import profile_bench

metrics = [
    {"name": "cpu_sha256_1_thread", "unit": "MiB/s", "value": 1.0},
    {"name": "memory_copy", "unit": "MiB/s", "value": 1.0},
]
got = profile_bench.unrecorded({"disk": "short direct write"}, metrics, ["cpu", "memory", "disk"])
if got != {"cpu": "recorded no cpu_sha256_all_vcpus"}:
    print("partial step", got)
    sys.exit(1)
want_https = "recorded no " + ", ".join(profile_bench.STEP_METRICS["https"])
got = profile_bench.unrecorded({}, metrics, ["https"])
if got != {"https": want_https}:
    print("empty step", got)
    sys.exit(1)
if profile_bench.unrecorded({}, metrics, []) != {}:
    print("a skipped step was judged", profile_bench.unrecorded({}, metrics, []))
    sys.exit(1)
gone = profile_bench.STEP_METRICS["cpu"] + profile_bench.STEP_METRICS["https"]
full = metrics + [{"name": name, "unit": "x", "value": 1.0} for name in gone]
if profile_bench.unrecorded({}, full, ["cpu", "memory", "https"]) != {}:
    print("complete run refused", profile_bench.unrecorded({}, full, ["cpu", "memory", "https"]))
    sys.exit(1)
`
	probePython(t, "unrecorded", nil, probe)
}

// TestBenchProfileRefusesEmptySteps runs the report path with every timed step stubbed out: a
// run whose steps measured nothing must exit 1 with each step named, not print a report of
// fewer numbers that reads as a run that did less work.
func TestBenchProfileRefusesEmptySteps(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("bench profile runs only on Linux x86_64")
	}
	const probe = `import contextlib, io, json, os, sys
sys.path.insert(0, sys.argv[1])
import profile_bench

for name in ("bench_cpu", "bench_memory", "bench_disk"):
    setattr(profile_bench, name, lambda *a, **k: None)
os.environ["BENCH_SCALE"] = "small"
os.environ["BENCH_SKIP_NET"] = "1"
os.environ.pop("GEEKBENCH", None)
buf = io.StringIO()
with contextlib.redirect_stdout(buf):
    code = profile_bench.main()
report = json.loads(buf.getvalue().strip().splitlines()[-1])
if code != 1 or set(report["errors"]) != {"cpu", "memory", "disk"}:
    print("steps that measured nothing", code, report["errors"])
    sys.exit(1)
if report["metrics"]:
    print("metrics from no work", report["metrics"])
    sys.exit(1)
`
	probePython(t, "empty steps", []string{"HOME=" + t.TempDir()}, probe)
}

// TestBenchIncompleteStepDropsItsMetrics runs the report path with the CPU step returning after
// one of its two metrics: the step is named in errors and its recorded number dropped, so a
// reader of the metrics list alone never takes a failed step's partial result for the workload's.
func TestBenchIncompleteStepDropsItsMetrics(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("bench profile runs only on Linux x86_64")
	}
	const probe = `import contextlib, io, json, os, sys
sys.path.insert(0, sys.argv[1])
import profile_bench

def half_cpu(metrics, scale, cpus):
    profile_bench.metric(metrics, "cpu_sha256_1_thread", "MiB/s", 1806.46, "CPU_1_MiBps")

profile_bench.bench_cpu = half_cpu
for name in ("bench_memory", "bench_disk"):
    setattr(profile_bench, name, lambda *a, **k: None)
os.environ["BENCH_SCALE"] = "small"
os.environ["BENCH_SKIP_NET"] = "1"
os.environ.pop("GEEKBENCH", None)
buf = io.StringIO()
with contextlib.redirect_stdout(buf), contextlib.redirect_stderr(io.StringIO()):
    profile_bench.main()
report = json.loads(buf.getvalue().strip().splitlines()[-1])
if report["errors"].get("cpu") != "recorded no cpu_sha256_all_vcpus":
    print("cpu error", report["errors"])
    sys.exit(1)
if [m["name"] for m in report["metrics"]]:
    print("a half-recorded step kept its metric", report["metrics"])
    sys.exit(1)
`
	probePython(t, "half-recorded step", []string{"HOME=" + t.TempDir()}, probe)
}

// TestBenchUnreadableEndLoadAverageNamed runs the report path with the load average unreadable on
// both sides: the reading is saved empty rather than left out, so it is not read as a report
// written before the field existed, and the stderr line names the reason.
func TestBenchUnreadableEndLoadAverageNamed(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("bench profile runs only on Linux x86_64")
	}
	const probe = `import contextlib, io, json, os, sys
sys.path.insert(0, sys.argv[1])
import profile_bench

profile_bench.load_average = lambda *a, **k: []
for name in ("bench_cpu", "bench_memory", "bench_disk"):
    setattr(profile_bench, name, lambda *a, **k: None)
os.environ["BENCH_SCALE"] = "small"
os.environ["BENCH_SKIP_NET"] = "1"
os.environ.pop("GEEKBENCH", None)
buf = io.StringIO()
with contextlib.redirect_stdout(buf), contextlib.redirect_stderr(io.StringIO()):
    profile_bench.main()
system = json.loads(buf.getvalue().strip().splitlines()[-1])["system"]
if system.get("loadavg_end", "left out") != []:
    print("loadavg_end", system.get("loadavg_end", "<left out>"))
    sys.exit(1)
if system.get("loadavg", "left out") != []:
    print("loadavg", system.get("loadavg", "<left out>"))
    sys.exit(1)
`
	probePython(t, "unreadable end load average", []string{"HOME=" + t.TempDir()}, probe)
}

func TestBenchProfileRejectsEnv(t *testing.T) {
	for _, c := range []struct {
		env  []string
		want string
	}{
		{[]string{"BENCH_SCALE=huge"}, "bench profile: BENCH_SCALE must be one of full, small, not 'huge'\n"},
		{[]string{"GEEKBENCH=5"}, "bench profile: GEEKBENCH must be 6 or unset, not '5'\n"},
		{[]string{"GEEKBENCH=6", "GEEKBENCH_LICENSE_EMAIL=a@example.com"},
			"bench profile: set both GEEKBENCH_LICENSE_EMAIL and GEEKBENCH_KEY in the env file, or neither\n"},
	} {
		t.Run(c.env[len(c.env)-1], func(t *testing.T) {
			r := runProfile(t, "profile_bench.py", "", t.TempDir(), c.env, nil)
			if r.code != 2 || r.stderr != c.want || r.stdout != "" {
				t.Fatalf("exit %d stdout %q stderr %q, want 2 and %q", r.code, r.stdout, r.stderr, c.want)
			}
			assertOnlySessionDir(t, r)
		})
	}
}

// probePython runs src under python3 with this package's directory on sys.path, so a probe
// imports profile_bench. env is added to a PATH and no-bytecode base, and anything the probe
// reports goes into the failure, named for the function under test.
func probePython(t *testing.T, name string, env []string, src string) {
	t.Helper()
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not on PATH")
	}
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(py, "-c", src, dir)
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "PYTHONDONTWRITEBYTECODE=1"}, env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v: %s", name, err, out)
	}
}
