package remote

import "testing"

// A rate that is not finite (json.dumps would write a bare
// Infinity or NaN no reader parses), or is zero or below the report's six decimals (a timed
// region that covered no work), is named instead of saved; a positive value is saved rounded
// to six decimals.
func TestBenchMetricRefusesUnmeasurable(t *testing.T) {
	const probe = `import math, sys
sys.path.insert(0, sys.argv[1])
import profile_bench

for bad, want in ((math.inf, "finite"), (-math.inf, "finite"), (math.nan, "finite"),
                  (0.0, "precision"), (-1.0, "precision"), (1e-9, "precision")):
    metrics = []
    try:
        profile_bench.metric(metrics, "memory_copy", "MiB/s", bad, "MEM_COPY_MiBps")
    except ValueError as err:
        if "memory_copy" not in str(err) or want not in str(err):
            print("error message", err)
            sys.exit(1)
    else:
        print("an unmeasurable rate was recorded", bad)
        sys.exit(1)
    if metrics:
        print("a refused metric was saved", metrics)
        sys.exit(1)
metrics = []
profile_bench.metric(metrics, "memory_copy", "MiB/s", 1.5, "MEM_COPY_MiBps")
if metrics != [{"name": "memory_copy", "unit": "MiB/s", "value": 1.5}]:
    print("recorded metric", metrics)
    sys.exit(1)
profile_bench.metric(metrics, "memory_copy", "MiB/s", 15465.0654321, "MEM_COPY_MiBps")
if metrics[-1] != {"name": "memory_copy", "unit": "MiB/s", "value": 15465.065432}:
    print("rounded metric", metrics[-1])
    sys.exit(1)
`
	probePython(t, "metric", nil, probe)
}

// A step that records one number and then raises leaves no
// number behind, so a reader of the metrics list alone never takes a failed step's partial
// result for the workload's. A step that succeeds keeps every metric it recorded.
func TestBenchFailedStepDropsItsMetrics(t *testing.T) {
	const probe = `import sys
sys.path.insert(0, sys.argv[1])
import profile_bench

metrics = [{"name": "memory_copy", "unit": "MiB/s", "value": 1.0}]
errors = {}

def half_done():
    profile_bench.metric(metrics, "cpu_sha256_1_thread", "MiB/s", 1806.46, "CPU_1_MiBps")
    raise OSError("barrier broken")

profile_bench.run_step(errors, "cpu", half_done, metrics)
if errors.get("cpu") != "barrier broken":
    print("step error", errors)
    sys.exit(1)
if [m["name"] for m in metrics] != ["memory_copy"]:
    print("a failed step's metric survived", metrics)
    sys.exit(1)

def whole():
    profile_bench.metric(metrics, "cpu_sha256_1_thread", "MiB/s", 1806.46, "CPU_1_MiBps")
    profile_bench.metric(metrics, "cpu_sha256_all_vcpus", "MiB/s", 6477.87, "CPU_ALL_MiBps")

profile_bench.run_step(errors, "cpu", whole, metrics)
if [m["name"] for m in metrics] != ["memory_copy", "cpu_sha256_1_thread", "cpu_sha256_all_vcpus"]:
    print("a completed step lost a metric", metrics)
    sys.exit(1)
`
	probePython(t, "run_step metrics", nil, probe)
}

// The df rows carry a filesystem type, but an
// unreadable mount table must not end the report before its timed steps run: the type reads
// "unknown" and the sizes still come from statvfs.
func TestBenchDiskFactsNamesUnreadableMounts(t *testing.T) {
	const probe = `import os, sys
sys.path.insert(0, sys.argv[1])
import profile_bench

def broken():
    raise OSError("sample mounts table missing")

profile_bench.mounts = broken
df = profile_bench.disk_facts([os.environ["HOME"]])
if len(df) != 1 or df[0]["type"] != "unknown" or df[0]["total_bytes"] <= 0:
    print("df with no mount table", df)
    sys.exit(1)
`
	probePython(t, "disk_facts", []string{"HOME=" + t.TempDir()}, probe)
}
