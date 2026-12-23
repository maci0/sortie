package remote

import (
	"runtime"
	"testing"
)

// A Geekbench step that fails with an error other than
// its own is named in errors like any other step, so the workload metrics measured before it
// still print instead of a traceback and no report line.
func TestBenchGeekbenchFailureKeepsTheReport(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("bench profile runs only on Linux x86_64")
	}
	const probe = `import contextlib, io, json, os, sys
sys.path.insert(0, sys.argv[1])
import profile_bench

def boom(email, key):
    raise RuntimeError("geekbench install failed")

profile_bench.run_geekbench = boom
os.environ["BENCH_SCALE"] = "small"
os.environ["BENCH_SKIP_NET"] = "1"
os.environ["GEEKBENCH"] = "6"
buf = io.StringIO()
with contextlib.redirect_stdout(buf), contextlib.redirect_stderr(io.StringIO()):
    code = profile_bench.main()
report = json.loads(buf.getvalue().strip().splitlines()[-1])
if code != 1:
    print("exit", code)
    sys.exit(1)
if report["errors"].get("geekbench") != "geekbench install failed":
    print("errors", report["errors"])
    sys.exit(1)
if "cpu_sha256_1_thread" not in {m["name"] for m in report["metrics"]}:
    print("a measured step's metric was lost with the report", report["metrics"])
    sys.exit(1)
`
	probePython(t, "geekbench failure", []string{"HOME=" + t.TempDir()}, probe)
}

// A nonzero exit names the step in errors and drops partial scores like other
// failed metrics. Busy and stolen CPU-seconds remain to show tenant contention.
func TestBenchGeekbenchFailedRunKeepsNoScore(t *testing.T) {
	const probe = `import os, sys
sys.path.insert(0, sys.argv[1])
import profile_bench

# A temp file stands in for the sysctl: the run must never change this host's.
profile_bench.MAP_COUNT_PATH = os.path.join(os.path.expanduser("~"), "max_map_count")
with open(profile_bench.MAP_COUNT_PATH, "w") as f:
    f.write("262144\n")

d = os.path.join(os.path.expanduser("~"), ".sortie", "geekbench", profile_bench.GEEKBENCH_VERSION)
os.makedirs(d, exist_ok=True)
p = os.path.join(d, "geekbench6")
with open(p, "w") as f:
    f.write("#!/bin/sh\necho 'Single-Core Score 1234'\necho 'Multi-Core Score 5678'\nexit 1\n")
os.chmod(p, 0o755)
got = profile_bench.run_geekbench("", "")
if got.get("exit_code") != 1:
    print("exit_code", got)
    sys.exit(1)
if [k for k in got if k.endswith("_score")]:
    print("a failed run kept its scores", got)
    sys.exit(1)
if sys.platform.startswith("linux"):
    w = got.get("cpu_window_s")
    if not w or w["wall"] <= 0 or w["busy"] < 0:
        print("cpu window", got)
        sys.exit(1)
`
	probePython(t, "geekbench failed run", []string{"HOME=" + t.TempDir()}, probe)
}

func TestGeekbenchDownloadRedirectPolicy(t *testing.T) {
	const probe = `import sys, urllib.request
sys.path.insert(0, sys.argv[1])
import profile_bench
handler = profile_bench.GeekbenchRedirectHandler()
req = urllib.request.Request(profile_bench.GEEKBENCH_URL)
for url in ("https://example.com/file", "http://cdn.geekbench.com/file"):
    try:
        handler.redirect_request(req, None, 302, "Found", {}, url)
    except OSError:
        pass
    else:
        raise AssertionError(url)
url = "https://cdn.geekbench.com/file"
assert handler.redirect_request(req, None, 302, "Found", {}, url).full_url == url
`
	probePython(t, "Geekbench redirect", nil, probe)
}

// Geekbench 6.7.1 crashes in Object Detection at the kernel default of 65530 memory maps, so
// the run raises a lower vm.max_map_count for its duration and restores it. An unlicensed run
// printing only its result URL has a result; a licensed run must print both scores.
func TestBenchGeekbenchMapCountAndScores(t *testing.T) {
	const probe = `import os, sys
sys.path.insert(0, sys.argv[1])
import profile_bench

home = os.path.expanduser("~")
mapfile = os.path.join(home, "max_map_count")
seen = os.path.join(home, "seen")
profile_bench.MAP_COUNT_PATH = mapfile
profile_bench.os.geteuid = lambda: 0  # root path: a direct write to the stand-in file
d = os.path.join(home, ".sortie", "geekbench", profile_bench.GEEKBENCH_VERSION)
os.makedirs(d, exist_ok=True)
binary = os.path.join(d, "geekbench6")

def fake(body):
    with open(binary, "w") as f:
        f.write("#!/bin/sh\n[ \"$1\" = --unlock ] && exit 0\ncat " + mapfile + " > " + seen + "\n" + body)
    os.chmod(binary, 0o755)

def mapcount(path):
    with open(path) as f:
        return f.read().strip()

url = "https://browser.geekbench.com/v6/cpu/1"
with open(mapfile, "w") as f:
    f.write("65530\n")
fake("echo 'Upload succeeded.'\necho '  " + url + "'\n")
got = profile_bench.run_geekbench("", "")
assert mapcount(seen) == "262144", ("run saw", mapcount(seen))
assert mapcount(mapfile) == "65530", ("not restored", mapcount(mapfile))
assert got.get("result_url") == url and not [k for k in got if k.endswith("_score")], got

# A higher limit is left alone.
with open(mapfile, "w") as f:
    f.write("1000000\n")
profile_bench.run_geekbench("", "")
assert mapcount(seen) == "1000000" and mapcount(mapfile) == "1000000"

# Licensed: a URL is not a score.
try:
    profile_bench.run_geekbench("a@example.com", "k")
except OSError as err:
    assert "single_core_score, multi_core_score" in str(err), err
else:
    raise AssertionError("licensed run without scores passed")
fake("echo 'Single-Core Score 1234'\necho 'Multi-Core Score 5678'\n")
got = profile_bench.run_geekbench("a@example.com", "k")
assert got["single_core_score"] == 1234 and got["multi_core_score"] == 5678, got

# Unlicensed with neither a URL nor scores did none of the work.
fake("echo done\n")
try:
    profile_bench.run_geekbench("", "")
except OSError as err:
    assert "without result_url" in str(err), err
else:
    raise AssertionError("unlicensed run with no URL passed")
`
	probePython(t, "geekbench map count and scores", []string{"HOME=" + t.TempDir()}, probe)
}

// rm sends TERM and then closes the pane, whose HUP follows at once. Either used to end python on the
// spot: vm.max_map_count stayed raised on the server and the disk sample stayed in /var/tmp.
func TestBenchStopRestoresTheMachine(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("bench profile runs only on Linux x86_64")
	}
	const probe = `import contextlib, io, os, sys, time
sys.path.insert(0, sys.argv[1])
import profile_bench

home = os.path.expanduser("~")
mapfile = os.path.join(home, "max_map_count")
profile_bench.MAP_COUNT_PATH = mapfile
profile_bench.os.geteuid = lambda: 0  # root path: a direct write to the stand-in file
with open(mapfile, "w") as f:
    f.write("65530\n")
d = os.path.join(home, ".sortie", "geekbench", profile_bench.GEEKBENCH_VERSION)
os.makedirs(d)
binary = os.path.join(d, "geekbench6")
with open(binary, "w") as f:
    f.write("#!/bin/sh\ncat " + mapfile + " > " + home + "/during\nkill -TERM $PPID\nkill -HUP $PPID\nexec sleep 60\n")
os.chmod(binary, 0o755)
sys.argv = ["profile", "--geekbench-only"]
start = time.monotonic()
code = None
try:
    with contextlib.redirect_stderr(io.StringIO()):
        profile_bench.main()
except SystemExit as err:
    code = err.code
got = [open(p).read().strip() for p in (home + "/during", mapfile)]
if got != ["262144", "65530"] or code not in (129, 143):  # python may handle either first
    print("map count during and after", got, "exit", code)
    sys.exit(1)
if time.monotonic() - start > 30:
    print("the stop waited for Geekbench")
    sys.exit(1)
`
	probePython(t, "bench stop", []string{"HOME=" + t.TempDir()}, probe)
}
