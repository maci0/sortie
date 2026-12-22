package remote

import "testing"

// The four HTTPS numbers go from curl's -w line through
// the same sink as every other metric: a non-finite field (a zero-time fetch) is a refused
// step, not a NaN no strict JSON reader parses; a finite line records the documented units
// and the transfer size.
func TestBenchHTTPSMetricsRefuseNonFinite(t *testing.T) {
	stub := stubDir(t, map[string]string{"curl": "echo \"$BENCH_CURL_LINE\"\n"})
	const probe = `import os, sys
sys.path.insert(0, sys.argv[1])
import profile_bench
os.environ["PATH"] = os.environ["STUB_DIR"] + os.pathsep + os.environ["PATH"]
for line in ("code=200 bytes=20873516 Bps=nan first_byte_s=0.01 total_s=0.02",
             "code=200 bytes=20873516 Bps=inf first_byte_s=0.01 total_s=0.02"):
    os.environ["BENCH_CURL_LINE"] = line
    metrics = []
    try:
        profile_bench.bench_https(metrics)
    except ValueError as err:
        if "https_download" not in str(err):
            print("error message", err)
            sys.exit(1)
    else:
        print("an unmeasurable download rate was accepted", line)
        sys.exit(1)
    if metrics:
        print("a refused step kept metrics", metrics)
        sys.exit(1)
os.environ["BENCH_CURL_LINE"] = "code=200 bytes=20873516 Bps=79363174 first_byte_s=0.188640 total_s=0.266699"
metrics = []
profile_bench.bench_https(metrics)
want = {
    "https_download": ("bytes/s", 79363174),
    "https_time_to_first_byte": ("s", 0.18864),
    "https_total_time": ("s", 0.266699),
    "https_bytes": ("bytes", 20873516),
}
got = {m["name"]: (m["unit"], m["value"]) for m in metrics}
if got != want:
    print("metrics", got, "want", want)
    sys.exit(1)
`
	probePython(t, "bench_https", []string{"STUB_DIR=" + stub}, probe)
}

// install_geekbench trusts a cached binary after its
// tarball verified once, so the saved score names the SHA-256 of the bytes that produced it,
// not only their version directory.
func TestBenchGeekbenchResultNamesBinary(t *testing.T) {
	const probe = `import hashlib, os, sys
sys.path.insert(0, sys.argv[1])
import profile_bench
profile_bench.MAP_COUNT_PATH = os.path.join(os.path.expanduser("~"), "max_map_count")
with open(profile_bench.MAP_COUNT_PATH, "w") as f:
    f.write("262144\n")

d = os.path.join(os.path.expanduser("~"), ".sortie", "geekbench", profile_bench.GEEKBENCH_VERSION)
os.makedirs(d, exist_ok=True)
p = os.path.join(d, "geekbench6")
body = "#!/bin/sh\necho \"Single-Core Score 1234\"\necho \"Multi-Core Score 5678\"\n"
with open(p, "w") as f:
    f.write(body)
os.chmod(p, 0o755)
got = profile_bench.run_geekbench("a@example.com", "k")
want = hashlib.sha256(body.encode()).hexdigest()
if got.get("binary_sha256") != want:
    print("binary_sha256", got.get("binary_sha256"), "want", want)
    sys.exit(1)
if got.get("multi_core_score") != 5678:
    print("scores", got)
    sys.exit(1)
`
	probePython(t, "geekbench binary name", []string{"HOME=" + t.TempDir()}, probe)
}
