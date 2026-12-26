#!/usr/bin/env python3
"""bench launch profile: the docs/labs/vm-benchmarks.md benchmark, plus optional Geekbench 6.

Run in the session directory ~/.sortie/<id>. The geekbench profile uses --geekbench-only
to skip other workloads. Warn and ignore other extra arguments. Human-readable output goes
to stderr. The last stdout line is a JSON object containing system facts, workload sizes,
this script's SHA-256 to identify the measured code, UTC start time and each metric's name, unit and value.

If a timed step raises or omits metrics, discard its partial metrics, name the step in errors
and exit 1. Reject metrics that are nonpositive, nonfinite or round to zero at six decimals:
Infinity, NaN and 0.000000 cannot represent measured work. Requires Linux x86_64 and Python
3.9+ (stdlib only). Use curl for HTTPS to match the original measurements. Record an error
instead of a rate unless the response is HTTP 200 with the pinned asset's exact size.

Env (the session's env file), all optional:
  BENCH_SCALE              full (default, the documented sizes) or small (tiny sizes for
                           tests; numbers are not comparable)
  BENCH_SKIP_NET           1 skips the HTTPS download
  GEEKBENCH                6 also runs the Geekbench 6 CPU benchmark, whose result names
                           the binary's SHA-256 beside the scores, drops them when that run
                           exits non-zero, and carries its busy and stolen CPU-seconds
  GEEKBENCH_LICENSE_EMAIL  with GEEKBENCH_KEY: unlock Geekbench and run with --no-upload
  GEEKBENCH_KEY

WARNING: without a license, Geekbench uploads its results publicly to
browser.geekbench.com; only a licensed copy can run with --no-upload. Geekbench takes the
license only as `--unlock EMAIL KEY` on argv, so the key is visible in the process table
for the few seconds the unlock runs.
"""

from __future__ import annotations

import concurrent.futures
import hashlib
import json
import math
import mmap
import os
import random
import re
import shutil
import signal
import subprocess
import sys
import tarfile
import tempfile
import threading
import time
import urllib.request
from typing import Any, Callable, NamedTuple

MiB = 1024 * 1024
HASH_BLOCK = 4 * MiB
DOWNLOAD_URL = "https://github.com/maci0/sortie/releases/download/v0.12.0/rvm-gauntlet_0.12.0_linux_amd64"
CURL_FORMAT = "code=%{http_code} bytes=%{size_download} Bps=%{speed_download} first_byte_s=%{time_starttransfer} total_s=%{time_total}"
CURL_TIMEOUT_S = 45
# The pinned asset is 20,873,516 bytes (docs/labs/vm-benchmarks.md). Any other size is a
# different body (an error page, a cut transfer), refused rather than reported as the
# table's download rate.
DOWNLOAD_BYTES = 20873516

# Geekbench 6.7.1 Linux tarball from Primate Labs' CDN. SHA-256 pinned at first download on
# 2026-12-09, not vendor-published (Primate Labs publishes no checksum).
GEEKBENCH_VERSION = "6.7.1"
GEEKBENCH_URL = f"https://cdn.geekbench.com/Geekbench-{GEEKBENCH_VERSION}-Linux.tar.gz"
GEEKBENCH_SHA256 = "0ddca977deb6d9db4bd866485f9408e72e2869d0dea0737b18d4bfe472858ace"
GEEKBENCH_TOP = f"Geekbench-{GEEKBENCH_VERSION}-Linux"
# Geekbench 6.7.1's Object Detection exited 255 after 234,923 "munmap(): Cannot allocate
# memory" lines on a Grok VM at the kernel default of 65530 maps (15 GB free) and passed at
# 262144 (2026-12-11). The run raises a lower limit and restores it afterwards.
MAP_COUNT_PATH = "/proc/sys/vm/max_map_count"
GEEKBENCH_MIN_MAP_COUNT = 262144
DOWNLOAD_TIMEOUT_S = 300
# A worker that never reaches the barrier times out instead of hanging the profile; main()'s
# step wrapper names the broken barrier and still prints the report.
POOL_START_TIMEOUT_S = 60


class Scale(NamedTuple):
    hash_blocks: int  # 4 MiB blocks hashed per thread
    mem_mib: int  # copied buffer size
    mem_reps: int
    disk_mib: int  # direct-I/O file size, written and read in 1 MiB chunks
    random_reads: int  # 4 KiB reads at QD1


SCALES = {
    "full": Scale(hash_blocks=128, mem_mib=64, mem_reps=64, disk_mib=256, random_reads=4096),
    "small": Scale(hash_blocks=2, mem_mib=1, mem_reps=4, disk_mib=4, random_reads=64),
}

# The metrics each timed step records on success. A step that returns without them did not
# measure what the report claims, so the run is refused rather than saved with fewer numbers.
STEP_METRICS = {
    "cpu": ("cpu_sha256_1_thread", "cpu_sha256_all_vcpus"),
    "memory": ("memory_copy",),
    "disk": ("disk_seq_write_direct_sync", "disk_seq_read_direct",
             "disk_4k_random_read_qd1", "disk_4k_random_read_qd1_latency"),
    "https": ("https_download", "https_time_to_first_byte", "https_total_time", "https_bytes"),
}


def say(line: str) -> None:
    print(line, file=sys.stderr, flush=True)


def fail(message: str, code: int) -> None:
    say(f"bench profile: {message}")
    sys.exit(code)


def file_sha256(path: str) -> str:
    """SHA-256 of a file's bytes in blocks, so a saved report names the code that made it."""
    digest = hashlib.sha256()
    with open(path, "rb") as f:
        while chunk := f.read(HASH_BLOCK):
            digest.update(chunk)
    return digest.hexdigest()


def script_sha256() -> str:
    """SHA-256 of the profile running, so a saved report names the workload code that made it."""
    return file_sha256(os.path.abspath(__file__))


def metric(metrics: list[dict[str, Any]], name: str, unit: str, value: float, label: str) -> None:
    """Record one metric. A value that is not positive and finite, or rounds to zero at the
    report's six decimals, comes from a timed region that covered no work (a clock that did not
    move); `json.dumps` writes a non-finite one as bare Infinity or NaN, and a zero rate reads
    as a measurement, so the step is named instead."""
    if not math.isfinite(value):
        raise ValueError(f"{name} is {value!r}, not a finite measurement")
    rounded = round(value, 6)
    if rounded <= 0:
        raise ValueError(f"{name} is {value!r}, below the report's 1e-6 precision")
    metrics.append({"name": name, "unit": unit, "value": rounded})
    say(f"{label} {value:.2f}")


def redact_home(text: str) -> str:
    """$HOME collapsed to ~ in report paths and errors, which are saved and shared:
    the expanded session dir names the login user. A $HOME2 sibling keeps its name."""
    home = os.path.expanduser("~").rstrip(os.sep) or os.sep
    if home == os.sep:
        return text
    out: list[str] = []
    i = 0
    while True:
        j = text.find(home, i)
        if j < 0:
            out.append(text[i:])
            return "".join(out)
        rest = text[j + len(home):]
        out.append(text[i:j] + ("~" if rest == "" or rest.startswith(os.sep) else home))
        i = j + len(home)


def parse_mounts(text: str) -> list[tuple[str, str]]:
    """(mount point, fs type) from /proc/self/mounts, octal escapes decoded."""
    out = []
    # Split only on LF and ASCII spaces: kernel mount names may hold U+2028,
    # U+0085 or U+00A0, which str.split/splitlines take as separators.
    for line in text.split("\n"):
        fields = [f for f in line.strip(" ").split(" ") if f]
        if len(fields) < 3:
            continue
        point = re.sub(r"\\([0-7]{3})", lambda m: chr(int(m.group(1), 8)), fields[1])
        out.append((point, fields[2]))
    return out


def mounts() -> list[tuple[str, str]]:
    # Mount points are filesystem bytes, not UTF-8: surrogateescape keeps a
    # legal non-UTF-8 name comparable to os.path.realpath's str instead of
    # aborting the whole report with UnicodeDecodeError.
    with open("/proc/self/mounts", encoding="utf-8", errors="surrogateescape") as f:
        return parse_mounts(f.read())


def disk_facts(paths: list[str]) -> list[dict[str, Any]]:
    try:
        table = mounts()
    except OSError as err:
        # The df rows' filesystem type is not a rate: an unreadable table gives "unknown"
        # with the reason, not no report at all.
        say(f"MOUNTS unreadable ({err}); no filesystem type in this report")
        table = []
    facts = []
    for path in paths:
        real = os.path.realpath(path)
        fstype = max(
            ((p, t) for p, t in table if real == p or real.startswith(p.rstrip("/") + "/")),
            key=lambda pt: len(pt[0]),
            default=("", "unknown"),
        )[1]
        st = os.statvfs(real)
        unit = fs_block_size(st)
        facts.append({
            "path": redact_home(path),
            "type": fstype,
            "total_bytes": st.f_blocks * unit,
            "free_bytes": st.f_bavail * unit,
        })
    return facts


def fs_block_size(st: os.statvfs_result) -> int:
    """Bytes per filesystem block: st.f_frsize, else st.f_bsize (as df does). Some FUSE and
    network mounts report f_frsize 0, which would save a real disk as total 0 bytes."""
    return st.f_frsize or st.f_bsize


def parse_cpu_model(text: str) -> str:
    """The CPU model from /proc/cpuinfo (Linux x86_64 writes one 'model name' per core), since
    the CPU and memory rates are that chip's; 'unknown' when no line carries a model."""
    for line in text.split("\n"):
        key, _, value = line.partition(":")
        if key.strip() == "model name" and value.strip():
            return value.strip()
    return "unknown"


def load_average(path: str = "/proc/loadavg") -> list[float]:
    """1/5/15-minute load average, read before and after the timed steps: every rate is wall
    time, so another tenant's work reads as this machine being slower. Its averaging window is
    far longer than the run, so the CPU window below shows work arriving mid-run. Unreadable, or
    not three finite numbers, is named and saved empty: no bare NaN/Infinity (not JSON) and no
    short list whose positions read as the wrong windows."""
    try:
        with open(path, encoding="utf-8") as f:
            vals = [float(x) for x in f.read().split()[:3]]
    except (OSError, ValueError) as err:
        say(f"LOADAVG unreadable ({err}); no load average in this report")
        return []
    # float() accepts "nan" and "inf", which json.dumps writes bare. The positions are the
    # windows, so a short line is refused rather than saved one place off.
    if len(vals) != 3 or not all(math.isfinite(v) for v in vals):
        say("LOADAVG not three finite numbers; no load average in this report")
        return []
    return vals


# /proc/stat counts jiffies in USER_HZ, fixed at 100 on every Linux ABI the profile runs on.
CPU_JIFFY_HZ = 100


def parse_cpu_seconds(text: str) -> tuple[float, float, float] | None:
    """(busy, steal, total) CPU-seconds from /proc/stat's aggregate 'cpu' line, or None unless
    it has the eight fields user nice system idle iowait irq softirq steal. busy is all but idle
    and iowait; steal is time the hypervisor ran another guest on a vCPU this machine wanted
    (another tenant's work reading as a slower machine); total is all eight, so a reading that
    went backwards at boot is told from a live one."""
    for line in text.split("\n"):
        fields = line.split()
        if fields[:1] != ["cpu"]:
            continue
        try:
            n = [int(x) for x in fields[1:9]]
        except ValueError:
            return None
        if len(n) != 8:
            return None
        return ((sum(n) - n[3] - n[4]) / CPU_JIFFY_HZ, n[7] / CPU_JIFFY_HZ,
                sum(n) / CPU_JIFFY_HZ)
    return None


def cpu_seconds() -> tuple[float, float, float] | None:
    """The live /proc/stat reading, or None with the reason said: the rates stay valid without it."""
    try:
        with open("/proc/stat", encoding="utf-8") as f:
            got = parse_cpu_seconds(f.read())
    except OSError as err:
        say(f"CPU_WINDOW unreadable ({err}); no busy/steal seconds in this report")
        return None
    if got is None:
        say("CPU_WINDOW is not in /proc/stat's cpu line; no busy/steal seconds in this report")
    return got


def cpu_window(start: tuple[float, float, float] | None,
               end: tuple[float, float, float] | None,
               wall: float) -> dict[str, float] | None:
    """Busy and steal CPU-seconds between two readings, with the wall seconds they cover: busy
    near wall times vCPUs means every vCPU was busy; steal is another tenant's work, not this
    chip's cost."""
    if start is None or end is None:
        return None
    if end[0] < start[0] or end[1] < start[1] or end[2] < start[2]:
        # /proc/stat counts from zero at boot, so a field that went backwards means a reboot
        # between readings: no window, not negative CPU time. total is checked because a
        # reboot can leave busy and steal above their old values.
        return None
    return {"busy": round(end[0] - start[0], 3),
            "steal": round(end[1] - start[1], 3),
            "wall": round(wall, 3)}


def record_cpu_window(report: dict[str, Any], start: tuple[float, float, float] | None,
                      end: tuple[float, float, float] | None,
                      wall: float) -> dict[str, float] | None:
    """Save the timed steps' busy and stolen CPU-seconds, or say on stderr why the report has
    none: the JSON line carries no marker, so only the log tells it from a line written before
    the field existed."""
    window = cpu_window(start, end, wall)
    if window is None:
        say("CPU_WINDOW unavailable (no /proc/stat reading on both sides of the timed steps, or "
            "its counters went backwards); no busy/steal seconds in this report")
        return None
    report["system"]["cpu_window_s"] = window
    say(f"CPU_WINDOW busy={window['busy']:.2f}s steal={window['steal']:.2f}s wall={window['wall']:.2f}s")
    return window


def curl_version() -> str:
    """curl's version line, or why there is none: the HTTPS rate and time to first byte are as
    much curl's TLS and HTTP stack as the link's, so a saved rate names its client, as
    sha256_impl names the hash library behind the CPU rates."""
    if shutil.which("curl") is None:
        say("CURL missing from PATH (the HTTPS step names it); no client version in this report")
        return "missing"
    out = subprocess.run(["curl", "--version"], check=False, stdout=subprocess.PIPE,
                         stderr=subprocess.DEVNULL, text=True)
    line = out.stdout.split("\n", 1)[0].strip()
    if out.returncode != 0 or not line:
        say(f"CURL --version exited {out.returncode}; no client version in this report")
        return "unknown"
    return line


def system_facts(cpus: int) -> dict[str, Any]:
    with open("/proc/meminfo", encoding="utf-8") as f:
        first = f.readline().split()
    if first[:1] != ["MemTotal:"] or first[2:] != ["kB"]:
        raise RuntimeError(f"unexpected /proc/meminfo first line: {' '.join(first)}")
    with open("/proc/cpuinfo", encoding="utf-8") as f:
        cpu = parse_cpu_model(f.read())
    u = os.uname()
    facts = {
        "vcpus": cpus,
        "cpu": cpu,
        "mem_total_kib": int(first[1]),
        "uname": f"{u.sysname} {u.machine}",
        # The SHA-256 rates are the hash library's, not this script's: _hashlib is OpenSSL's
        # (SHA-NI), _sha256 CPython's own, and the two rank differently per chip.
        "sha256_impl": getattr(hashlib.sha256, "__module__", None) or "unknown",
        "python": sys.version.split()[0],
        "curl": curl_version(),
        "loadavg": load_average(),
        "df": disk_facts(["/", os.getcwd(), "/var/tmp"]),
    }
    for d in facts["df"]:
        say(f"DF {d['path']} {d['type']} total={d['total_bytes']} free={d['free_bytes']}")
    say(f"UNAME {facts['uname']}")
    say(f"CPUS {cpus}")
    say(f"CPU_MODEL {cpu}")
    say(f"PYTHON {facts['python']} sha256={facts['sha256_impl']}")
    say(f"CURL {facts['curl']}")
    if facts["loadavg"]:
        say(f"LOADAVG {' '.join(f'{v:.2f}' for v in facts['loadavg'])}")
    say(f"MemTotal: {facts['mem_total_kib']} kB")
    return facts


def bench_cpu(metrics: list[dict[str, Any]], scale: Scale, cpus: int) -> None:
    block = b"\xa5" * HASH_BLOCK
    per_thread_mib = scale.hash_blocks * HASH_BLOCK / MiB

    def hash_blocks() -> bytes:
        digest = hashlib.sha256()
        for _ in range(scale.hash_blocks):
            digest.update(block)
        return digest.digest()

    t = time.perf_counter()
    hash_blocks()
    metric(metrics, "cpu_sha256_1_thread", "MiB/s", per_thread_mib / (time.perf_counter() - t), "CPU_1_MiBps")
    # Each worker times its own hashing and all start at once, so the rate covers only the
    # work: pool construction, thread start-up, the shutdown join and the submitting thread's
    # scheduling would read as a slower chip.
    running = threading.Barrier(cpus + 1)
    go = threading.Event()

    def timed() -> tuple[float, float]:
        running.wait()
        go.wait()
        t0 = time.perf_counter()
        hash_blocks()
        return t0, time.perf_counter()

    pool = concurrent.futures.ThreadPoolExecutor(max_workers=cpus)
    try:
        futures = [pool.submit(timed) for _ in range(cpus)]
        running.wait(timeout=POOL_START_TIMEOUT_S)
        go.set()
        spans = [f.result() for f in futures]
    finally:
        # Releases any worker still waiting on the barrier or start event, so shutdown cannot hang.
        running.abort()
        go.set()
        pool.shutdown(wait=True)
    elapsed = max(end for _, end in spans) - min(start for start, _ in spans)
    metric(metrics, "cpu_sha256_all_vcpus", "MiB/s", per_thread_mib * cpus / elapsed, "CPU_ALL_MiBps")


def bench_memory(metrics: list[dict[str, Any]], scale: Scale) -> None:
    src = bytearray(b"\x5a") * (scale.mem_mib * MiB)
    dst = bytearray(src)
    t = time.perf_counter()
    for _ in range(scale.mem_reps):
        dst[:] = src
    metric(metrics, "memory_copy", "MiB/s", scale.mem_mib * scale.mem_reps / (time.perf_counter() - t), "MEM_COPY_MiBps")


def bench_disk(metrics: list[dict[str, Any]], scale: Scale) -> None:
    with tempfile.TemporaryDirectory(dir="/var/tmp") as tmp, mmap.mmap(-1, MiB) as buffer:
        buffer[:] = random.Random(42).randbytes(MiB)
        fd = os.open(tmp + "/sample", os.O_CREAT | os.O_RDWR | os.O_DIRECT, 0o600)
        try:
            t = time.perf_counter()
            for _ in range(scale.disk_mib):
                if os.write(fd, buffer) != MiB:
                    raise OSError("short direct write")
            os.fdatasync(fd)
            metric(metrics, "disk_seq_write_direct_sync", "MiB/s", scale.disk_mib / (time.perf_counter() - t), "DISK_WRITE_MiBps")
            os.lseek(fd, 0, os.SEEK_SET)
            t = time.perf_counter()
            for _ in range(scale.disk_mib):
                if os.readv(fd, [buffer]) != MiB:
                    raise OSError("short direct read")
            metric(metrics, "disk_seq_read_direct", "MiB/s", scale.disk_mib / (time.perf_counter() - t), "DISK_READ_MiBps")
            offsets = random.Random(42).sample(range(scale.disk_mib * MiB // 4096), scale.random_reads)
            with memoryview(buffer)[:4096] as small:
                t = time.perf_counter()
                for offset in offsets:
                    if os.preadv(fd, [small], offset * 4096) != 4096:
                        raise OSError("short 4 KiB read")
                elapsed = time.perf_counter() - t
            metric(metrics, "disk_4k_random_read_qd1", "IOPS", scale.random_reads / elapsed, "DISK_4KiB_QD1_IOPS")
            metric(metrics, "disk_4k_random_read_qd1_latency", "us/op", elapsed * 1e6 / scale.random_reads, "DISK_4KiB_QD1_US")
        finally:
            os.close(fd)


def curl_fields(report: str) -> dict[str, str]:
    """CURL_FORMAT fields, refusing a response that is not the whole pinned asset (HTTP 200)."""
    fields = dict(kv.split("=", 1) for kv in report.split())
    code = int(fields["code"])
    nbytes = int(fields["bytes"])
    if code != 200:
        raise OSError(f"HTTP {code}, want 200")
    if nbytes != DOWNLOAD_BYTES:
        raise OSError(f"downloaded {nbytes} bytes, want the pinned {DOWNLOAD_BYTES}-byte asset")
    return fields


def bench_https(metrics: list[dict[str, Any]]) -> None:
    if shutil.which("curl") is None:
        raise OSError("curl is not on PATH")
    out = subprocess.run(
        ["curl", "-qfsSL", "--proto", "=https", "--proto-redir", "=https", "--tlsv1.2",
         "--max-time", str(CURL_TIMEOUT_S), "-o", "/dev/null", "-w", CURL_FORMAT, DOWNLOAD_URL],
        check=False, stdout=subprocess.PIPE, text=True,
    )
    say(f"HTTPS {out.stdout.strip()}")
    if out.returncode != 0:
        raise OSError(f"curl exited {out.returncode}")
    fields = curl_fields(out.stdout)
    # curl's rate spans connect, TLS and the body: a fetch, not the link's bandwidth. metric()
    # refuses a non-finite field (a zero-time fetch) here too, rather than writing NaN, which
    # no reader parses.
    metric(metrics, "https_download", "bytes/s", float(fields["Bps"]), "HTTPS_Bps")
    metric(metrics, "https_time_to_first_byte", "s", float(fields["first_byte_s"]), "HTTPS_TTFB_s")
    metric(metrics, "https_total_time", "s", float(fields["total_s"]), "HTTPS_TOTAL_s")
    metric(metrics, "https_bytes", "bytes", int(fields["bytes"]), "HTTPS_BYTES")


class GeekbenchRedirectHandler(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        if not newurl.startswith("https://cdn.geekbench.com/"):
            raise OSError("Geekbench download redirected off cdn.geekbench.com")
        return super().redirect_request(req, fp, code, msg, headers, newurl)


def install_geekbench() -> str:
    """Path to geekbench6 under ~/.sortie/geekbench/<version>, downloading and verifying once."""
    root = os.path.join(os.path.expanduser("~"), ".sortie", "geekbench")
    final = os.path.join(root, GEEKBENCH_VERSION)
    binary = os.path.join(final, "geekbench6")
    if os.access(binary, os.X_OK):
        return binary
    os.makedirs(root, exist_ok=True)
    tmp = tempfile.mkdtemp(prefix=".install-", dir=root)
    try:
        archive = os.path.join(tmp, "geekbench.tar.gz")
        digest = hashlib.sha256()
        opener = urllib.request.build_opener(GeekbenchRedirectHandler())
        with opener.open(GEEKBENCH_URL, timeout=DOWNLOAD_TIMEOUT_S) as resp, open(archive, "wb") as out:
            while chunk := resp.read(MiB):
                digest.update(chunk)
                out.write(chunk)
        if digest.hexdigest() != GEEKBENCH_SHA256:
            raise OSError(f"Geekbench tarball SHA-256 {digest.hexdigest()}, want {GEEKBENCH_SHA256}")
        with tarfile.open(archive) as tar:
            members = tar.getmembers()
            for m in members:
                inside = m.name == GEEKBENCH_TOP or m.name.startswith(GEEKBENCH_TOP + "/")
                if not inside or ".." in m.name.split("/") or not (m.isfile() or m.isdir()):
                    raise OSError(f"unexpected Geekbench tarball member: {m.name}")
            tar.extractall(tmp, members=members)
        try:
            # rename refuses a non-empty target, so the first racing install wins.
            os.rename(os.path.join(tmp, GEEKBENCH_TOP), final)
        except OSError:
            if not os.access(binary, os.X_OK):
                raise
    finally:
        shutil.rmtree(tmp, ignore_errors=True)
    return binary


def set_map_count(value: int) -> bool:
    """Write vm.max_map_count: directly as root, else through sudo -n tee."""
    if os.geteuid() == 0:
        try:
            with open(MAP_COUNT_PATH, "w", encoding="ascii") as f:
                f.write(f"{value}\n")
        except OSError:
            return False
        return True
    try:
        done = subprocess.run(["sudo", "-n", "tee", MAP_COUNT_PATH], input=f"{value}\n", text=True,
                              check=False, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    except OSError:  # no sudo on PATH
        return False
    return done.returncode == 0


def raise_map_count() -> int | None:
    """Raise vm.max_map_count to GEEKBENCH_MIN_MAP_COUNT; return the old value to restore, or
    None when it was high enough, unreadable or could not be raised (named on stderr)."""
    try:
        with open(MAP_COUNT_PATH, encoding="ascii") as f:
            old = int(f.read().strip())
    except (OSError, ValueError) as err:
        say(f"bench profile: cannot read {MAP_COUNT_PATH} ({err}); Geekbench may run out of memory maps")
        return None
    if old >= GEEKBENCH_MIN_MAP_COUNT:
        return None
    if not set_map_count(GEEKBENCH_MIN_MAP_COUNT):
        say(f"bench profile: vm.max_map_count is {old} and could not be raised to "
            f"{GEEKBENCH_MIN_MAP_COUNT} (needs root or sudo -n); Geekbench may run out of memory maps")
        return None
    say(f"bench profile: raised vm.max_map_count from {old} to {GEEKBENCH_MIN_MAP_COUNT} for Geekbench")
    return old


def run_geekbench(email: str, key: str) -> dict[str, Any]:
    licensed = bool(email)
    if not licensed:
        say("bench profile: WARNING: unlicensed Geekbench uploads results publicly to browser.geekbench.com")
    say(f"bench profile: installing Geekbench {GEEKBENCH_VERSION}")
    binary = install_geekbench()
    # The cached binary is trusted once its tarball verified; hashing it names the exact bytes
    # behind the score, not just their version directory.
    result: dict[str, Any] = {"version": GEEKBENCH_VERSION, "binary_sha256": file_sha256(binary),
                              "uploaded": not licensed}
    if licensed:
        # Output is discarded: it can repeat the license email.
        unlock = subprocess.run([binary, "--unlock", email, key], check=False,
                                stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        if unlock.returncode != 0:
            raise OSError(f"geekbench6 --unlock exited {unlock.returncode}")
    argv = [binary, "--cpu"] + (["--no-upload"] if licensed else [])
    lines = []
    # A score is wall time, so another tenant's work during the run reads as a slow chip. The
    # load average moves over a minute and Geekbench's own load spoils a post-run reading, so
    # the busy and stolen CPU-seconds across the run tell the two apart.
    restore = raise_map_count()
    window_wall = time.perf_counter()
    window_start = cpu_seconds()
    try:
        with subprocess.Popen(argv, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True) as proc:
            assert proc.stdout is not None
            try:
                for line in proc.stdout:
                    sys.stderr.write(line)
                    lines.append(line)
            except BaseException:  # a signal: leaving the with block waits for Geekbench
                proc.terminate()
                raise
    finally:
        if restore is not None and not set_map_count(restore):
            say(f"bench profile: could not restore vm.max_map_count to {restore}; it stays {GEEKBENCH_MIN_MAP_COUNT}")
    result["exit_code"] = proc.returncode
    window = cpu_window(window_start, cpu_seconds(), time.perf_counter() - window_wall)
    if window is None:
        say("GEEKBENCH_CPU_WINDOW unavailable (no /proc/stat reading on both sides of the run); "
            "no busy/steal seconds beside the scores")
    else:
        result["cpu_window_s"] = window
        say(f"GEEKBENCH_CPU_WINDOW busy={window['busy']:.2f}s steal={window['steal']:.2f}s "
            f"wall={window['wall']:.2f}s")
    if proc.returncode != 0:
        # A non-zero exit is a step named in errors: any score or result URL it printed is
        # partial and dropped like every failed step's metrics. Its output stays in the log.
        return result
    text = "".join(lines)
    url = re.search(r"https://browser\.geekbench\.com/\S+", text)
    if url:
        result["result_url"] = url.group(0)
    for kind in ("Single", "Multi"):
        score = re.search(rf"{kind}-Core Score\s+(\d+)", text)
        if score:
            result[f"{kind.lower()}_core_score"] = int(score.group(1))
    # Exit 0 with nothing to show did none of the work (a refused or aborted workload). A
    # licensed run prints both scores; an unlicensed one prints only its result URL (seen with
    # 6.7.1, 2026-12-11), so its absent scores are no error.
    if licensed:
        missing = [k for k in ("single_core_score", "multi_core_score") if k not in result]
    else:
        missing = [] if "result_url" in result else ["result_url"]
    if missing:
        raise OSError(f"geekbench6 --cpu exited 0 without {', '.join(missing)}")
    return result


def unrecorded(errors: dict[str, str], metrics: list[dict[str, Any]],
               steps: list[str]) -> dict[str, str]:
    """Errors for steps that ran without raising but left metrics out. A step already in
    errors keeps its message; a step not in `steps` (skipped) is not judged."""
    have = {m["name"] for m in metrics}
    out: dict[str, str] = {}
    for step in steps:
        if step in errors:
            continue
        gone = [name for name in STEP_METRICS[step] if name not in have]
        if gone:
            out[step] = "recorded no " + ", ".join(gone)
    return out


def drop_step_metrics(metrics: list[dict[str, Any]], step: str) -> None:
    """Remove a step's metrics, as run_step does for one that raised, so every metric in the
    report belongs to a step that completed."""
    names = set(STEP_METRICS[step])
    metrics[:] = [m for m in metrics if m["name"] not in names]


def run_step(errors: dict[str, str], name: str, step: Callable[[], Any],
             metrics: list[dict[str, Any]] | None = None) -> None:
    """Run one timed step, naming a failure instead of ending the run: a report naming which
    steps ran is a readable refusal, a traceback is not. A failed step's metrics recorded before
    it raised are dropped, so every number belongs to a step `errors` does not name.
    BaseException (a signal) still ends the run."""
    kept = len(metrics) if metrics is not None else 0
    try:
        step()
    except Exception as err:  # each step is independent: any failure is named, not fatal
        if metrics is not None:
            del metrics[kept:]
        errors[name] = redact_home(str(err)) or type(err).__name__
        say(f"{name.upper()}_ERROR {errors[name]}")


def stop(signum: int, _frame: object) -> None:
    """End the run through its cleanup: the 256 MiB sample in /var/tmp, a partial Geekbench install and
    a raised vm.max_map_count would outlive a plain kill. rm sends TERM, then tmux's HUP: the second
    must not cut short the cleanup the first began."""
    for sig in (signal.SIGTERM, signal.SIGHUP):
        signal.signal(sig, signal.SIG_IGN)
    sys.exit(128 + signum)


def main() -> int:
    geekbench_only = sys.argv[1:2] == ["--geekbench-only"]
    scale_name = os.environ.get("BENCH_SCALE") or "full"
    if not geekbench_only and scale_name not in SCALES:
        fail(f"BENCH_SCALE must be one of {', '.join(SCALES)}, not {scale_name!r}", 2)
    geekbench = "6" if geekbench_only else os.environ.get("GEEKBENCH", "")
    if geekbench not in ("", "6"):
        fail(f"GEEKBENCH must be 6 or unset, not {geekbench!r}", 2)
    email = os.environ.get("GEEKBENCH_LICENSE_EMAIL", "")
    key = os.environ.get("GEEKBENCH_KEY", "")
    if bool(email) != bool(key):
        fail("set both GEEKBENCH_LICENSE_EMAIL and GEEKBENCH_KEY in the env file, or neither", 2)
    u = os.uname()
    if (u.sysname, u.machine) != ("Linux", "x86_64"):
        fail(f"this machine is {u.sysname} {u.machine}; only Linux x86_64 is supported", 1)
    for sig in (signal.SIGTERM, signal.SIGHUP):
        signal.signal(sig, stop)
    extra = sys.argv[2:] if geekbench_only else sys.argv[1:]
    if extra:
        say(f"bench profile: ignoring arguments: {' '.join(extra)}")

    cpus = len(os.sched_getaffinity(0))
    say("BENCH_START")
    report: dict[str, Any] = {"profile": "geekbench" if geekbench_only else "bench",
                              "script_sha256": script_sha256(),
                              # Saved lines are shared and compared: only this says when one
                              # ran; its rates, load average and free space cannot.
                              "started_utc": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
                              "system": system_facts(cpus)}
    metrics: list[dict[str, Any]] = []
    errors: dict[str, str] = {}
    if not geekbench_only:
        scale = SCALES[scale_name]
        report["scale"] = scale_name
        report["workload"] = scale._asdict()
        # Read around the timed steps: the deltas cover the rates' window, which the
        # minute-long load average cannot, so another tenant's work shows beside the rates
        # instead of reading as a slow chip.
        window_wall = time.perf_counter()
        window_start = cpu_seconds()
        steps = ["cpu", "memory", "disk", "https"]
        run_step(errors, "cpu", lambda: bench_cpu(metrics, scale, cpus), metrics)
        run_step(errors, "memory", lambda: bench_memory(metrics, scale), metrics)
        run_step(errors, "disk", lambda: bench_disk(metrics, scale), metrics)
        if os.environ.get("BENCH_SKIP_NET") == "1":
            steps.remove("https")
            # Named in the report: a saved line without HTTPS metrics must say it skipped
            # them, not read as a run that measured fewer steps.
            report["skipped"] = ["https"]
            say("HTTPS skipped (BENCH_SKIP_NET=1)")
        else:
            run_step(errors, "https", lambda: bench_https(metrics), metrics)
        # A step that returned without its metrics measured nothing; name it so the report
        # cannot read as a run that did less work than the workload names.
        for step, message in unrecorded(errors, metrics, steps).items():
            errors[step] = message
            say(f"{step.upper()}_ERROR {message}")
            drop_step_metrics(metrics, step)
        # The same readings again, so a saved rate can say whether another tenant's work
        # arrived during the timed steps. The load average moves over a minute, far slower
        # than these steps, so the CPU window names the busy and stolen seconds inside them.
        # Read before Geekbench, whose own load would read high.
        record_cpu_window(report, window_start, cpu_seconds(), time.perf_counter() - window_wall)
        end_load = load_average()
        # Saved empty when the reading failed (load_average names why on stderr): a report
        # without the field reads as one written before it existed.
        report["system"]["loadavg_end"] = end_load
        if end_load:
            say(f"LOADAVG_END {' '.join(f'{v:.2f}' for v in end_load)}")
    code = 0
    if geekbench:
        try:
            report["geekbench"] = run_geekbench(email, key)
            if report["geekbench"]["exit_code"] != 0:
                # Named in errors too, so a reader of that map alone sees the refused step.
                errors["geekbench"] = f"geekbench6 exited {report['geekbench']['exit_code']}"
                say(f"GEEKBENCH_ERROR {errors['geekbench']}")
                code = 1
        except Exception as err:  # Geekbench is its own step: any failure is named, and the
            # workload metrics already measured still print. BaseException (a signal) ends the run.
            errors["geekbench"] = redact_home(str(err)) or type(err).__name__
            say(f"GEEKBENCH_ERROR {errors['geekbench']}")
            code = 1
    say("BENCH_END")
    report["metrics"] = metrics
    report["errors"] = errors
    print(json.dumps(report, sort_keys=True), flush=True)
    return code or int(bool(errors))


if __name__ == "__main__":
    # randbytes (bench_disk) is 3.9: on an older python3 it raises AttributeError
    # out of the middle of the run instead of naming the floor.
    if sys.version_info < (3, 9):
        fail(f"this machine's python3 is {sys.version_info[0]}.{sys.version_info[1]}; the bench profile needs 3.9+", 1)
    sys.exit(main())
