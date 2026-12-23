#!/usr/bin/env python3
"""Run the managed Nomad integration test on an unprivileged Linux host."""

import hashlib
import http.client
import json
import os
from pathlib import Path
import platform
import shutil
import signal
import socket
import ssl
import subprocess
import sys
import tempfile
import time
from collections.abc import Callable
from contextlib import ExitStack
from typing import Any, TypeVar
from zipfile import ZipFile

VERSION = "2.1.1"
CHECKSUMS = {
    "x86_64": ("amd64", "073084f7690fdaea756ff1eff8b669b25c3a6c17778f19ae0c47606973ed3f39"),
    "aarch64": ("arm64", "ed7222af2f9b924262a8c4e053688ad9e7a7c82fa9485d6d147261072b3b8d50"),
}
IP = "127.0.0.1"
IDLE = 4
JOB = "sortie-e2e"
T = TypeVar("T")


def until(description: str, check: Callable[[], T], timeout: float = 60) -> T:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        result = check()
        if result:
            return result
        time.sleep(0.2)
    raise RuntimeError(f"timed out waiting for {description}")


def api(path: str, method: str = "GET", body: object = None, *,
        tls: ssl.SSLContext | None = None, token: str = "", status: int = 200) -> Any:
    conn = (http.client.HTTPSConnection(IP, 4646, context=tls, timeout=2)
            if tls is not None else http.client.HTTPConnection(IP, 4646, timeout=2))
    headers = {"Content-Type": "application/json"}
    if token:
        headers["X-Nomad-Token"] = token
    try:
        conn.request(method, "/v1/" + path, None if body is None else json.dumps(body),
                     headers)
        response = conn.getresponse()
        data = response.read()
        if response.status != status:
            raise RuntimeError(f"{method} {path}: HTTP {response.status}: {data!r}")
        return json.loads(data) if status == 200 and data else None
    finally:
        conn.close()


def port_open() -> bool:
    with socket.socket() as sock:
        sock.settimeout(0.5)
        return sock.connect_ex((IP, 4646)) == 0


def supervisor(directory: Path) -> int | None:
    for proc in Path("/proc").iterdir():
        if proc.name.isdecimal():
            try:
                if (os.readlink(proc / "cwd") == str(directory)
                        and (proc / "cmdline").read_bytes().split(b"\0", 1)[0]
                        == b"sortie-nomad-supervisor"):
                    return int(proc.name)
            except (PermissionError, FileNotFoundError, ProcessLookupError):
                pass
    return None


def stop_server(directory: Path) -> None:
    pid = supervisor(directory)
    if pid is not None:
        os.kill(pid, signal.SIGTERM)
        until("managed supervisor shutdown", lambda: supervisor(directory) is None, 20)


def stop_worker(process: subprocess.Popen[bytes]) -> None:
    if process.poll() is None:
        process.terminate()
    try:
        process.wait(timeout=15)
    except subprocess.TimeoutExpired:
        os.killpg(process.pid, signal.SIGKILL)
        process.wait(timeout=5)


def install(directory: Path, archive: Path) -> Path:
    arch, checksum = CHECKSUMS[platform.machine()]
    with archive.open("rb") as source:
        digest = hashlib.sha256()
        for chunk in iter(lambda: source.read(1 << 20), b""):
            digest.update(chunk)
        if digest.hexdigest() != checksum:
            raise ValueError("Nomad archive checksum mismatch")
        source.seek(0)
        binary = directory / f"nomad-{VERSION}-linux_{arch}"
        with ZipFile(source) as zipped, zipped.open("nomad") as member, binary.open("wb") as out:
            shutil.copyfileobj(member, out)
        binary.chmod(0o700)
    return binary


def launch_workers(root: Path, nomad: Path, env: dict[str, str],
                   stack: ExitStack) -> list[subprocess.Popen[bytes]]:
    workers = []
    for index in range(2):
        worker = root / f"worker-{index}"
        worker.mkdir()
        with socket.socket() as sock:
            sock.bind((IP, 0))
            port = sock.getsockname()[1]
        config = worker / "worker.hcl"
        config.write_text(f'''
name = "worker-{index}"
bind_addr = "{IP}"
advertise {{
  http = "{IP}"
  rpc = "{IP}"
  serf = "{IP}"
}}
ports {{
  http = {port}
}}
client {{
  enabled = true
  servers = ["{IP}:4647"]
  network_interface = "lo"
  options = {{
    "driver.allowlist" = "raw_exec"
    "fingerprint.allowlist" = "arch,cgroup,cpu,host,memory,network,nomad,signal,storage"
  }}
}}
plugin "raw_exec" {{
  config {{
    enabled = true
  }}
}}
''')
        log = stack.enter_context((worker / "worker.log").open("wb"))
        process = subprocess.Popen(
            [nomad, "agent", f"-config={config}", f"-data-dir={worker / 'data'}",
             "-log-level=warn"], env=env, stdout=log, stderr=log, start_new_session=True,
        )
        stack.callback(stop_worker, process)
        workers.append(process)
    return workers


def submit(job: str, count: int, markers: Path, request: Callable[..., Any] = api) -> None:
    task = {
        "Name": "marker", "Driver": "raw_exec",
        "Config": {"command": "/bin/sh", "args": [
            "-eu", "-c",
            'echo "$$" > "$1/$NOMAD_ALLOC_ID"; '
            'while [ -d "$1" ] && [ ! -f "$1/finish" ]; do sleep 1; done',
            "marker", str(markers),
        ]},
        "Resources": {"CPU": 50, "MemoryMB": 32},
    }
    request("jobs", "POST", {"Job": {
        "ID": job, "Name": job, "Type": "batch", "Datacenters": ["dc1"],
        "TaskGroups": [{
            "Name": "workers", "Count": count, "Tasks": [task],
            "Constraints": [{"Operand": "distinct_hosts", "RTarget": "true"}],
            "RestartPolicy": {"Attempts": 0, "Mode": "fail"},
        }],
    }})


def allocations(job: str, count: int, status: str,
                request: Callable[..., Any] = api) -> list[dict[str, Any]]:
    allocs = request(f"job/{job}/allocations")
    if len(allocs) == count and all(a["ClientStatus"] == status for a in allocs):
        return allocs
    return []


def verify(root: Path, sortie: Path, archive: Path) -> None:
    env = {
        "PATH": "/usr/bin:/bin", "HOME": str(root), "TMPDIR": str(root),
        "XDG_STATE_HOME": str(root / "state"), "SORTIE_NOMAD_IP": IP,
        "SORTIE_NOMAD_IDLE": f"{IDLE}s",
    }
    directory = root / "state/sortie/nomad"
    directory.mkdir(parents=True)
    binary = install(directory, archive)
    markers = root / "markers"
    markers.mkdir()

    def start() -> str:
        subprocess.run([sortie, "nomad", "start"], env=env, check=True, timeout=35)
        name = (directory / "lease").read_text()
        if api("agent/self")["config"]["NodeName"] != name:
            raise RuntimeError("unexpected Nomad agent on port 4646")
        return name

    with ExitStack() as stack:
        stack.callback(stop_server, directory)
        name = start()
        workers = launch_workers(root, binary, env, stack)
        finish = markers / "finish"
        stack.callback(finish.touch)

        def all_ready() -> list[dict[str, Any]]:
            for worker in workers:
                if worker.poll() is not None:
                    raise RuntimeError(f"Nomad client exited with status {worker.returncode}")
            ready = [node for node in api("nodes") if node["Status"] == "ready"]
            return ready if len(ready) == 2 else []

        nodes = until("two ready workers", all_ready)
        node_ids = {node["ID"] for node in nodes}
        submit(JOB, 2, markers)
        running = until("two running allocations", lambda: allocations(JOB, 2, "running"))
        assert {alloc["NodeID"] for alloc in running} == node_ids
        pids = {alloc["ID"]: until("task marker", lambda: read_marker(markers / alloc["ID"]))
                for alloc in running}
        print("Two allocations are running on separate workers.", flush=True)

        time.sleep(IDLE * 2)
        assert (directory / "lease").read_text() == name
        assert api("agent/self")["config"]["NodeName"] == name
        stop_server(directory)
        assert not port_open()
        shutil.copyfile(directory / "server.log", root / "server-before-restart.log")
        assert start() == name
        persisted = until("persisted running allocations", lambda: allocations(JOB, 2, "running"))
        assert {alloc["ID"]: (markers / alloc["ID"]).read_text() for alloc in persisted} == pids
        for pid in pids.values():
            os.kill(int(pid), 0)
        print("The same allocations and task processes survived the server restart.", flush=True)

        submit(JOB + "-after", 1, markers)
        until("new placement after restart", lambda: allocations(JOB + "-after", 1, "running"))
        finish.touch()
        for job, count in ((JOB, 2), (JOB + "-after", 1)):
            until(f"{job} completion", lambda: allocations(job, count, "complete"))
            api(f"job/{job}?purge=true", "DELETE")
        assert api("jobs") == []
        for worker in workers:
            stop_worker(worker)
        until("retired workers", lambda: all(node["Status"] == "down" for node in api("nodes")))
        until("idle server shutdown", lambda: supervisor(directory) is None, IDLE * 4)
        assert not port_open()
        assert start() == name
        assert api("jobs") == []
        print("New scheduling, worker release, idle shutdown and persisted purge passed.", flush=True)


def read_marker(path: Path) -> str:
    try:
        return path.read_text()
    except FileNotFoundError:
        return ""


def check_ports() -> None:
    # Check availability before starting processes or querying the API.
    with ExitStack() as stack:
        for port, kind in ((4646, socket.SOCK_STREAM), (4647, socket.SOCK_STREAM),
                           (4648, socket.SOCK_STREAM), (4648, socket.SOCK_DGRAM)):
            sock = stack.enter_context(socket.socket(type=kind))
            if kind == socket.SOCK_STREAM:
                sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
            try:
                sock.bind((IP, port))
                if kind == socket.SOCK_STREAM:
                    sock.listen()
            except OSError as err:
                raise SystemExit(f"cannot reserve {IP}:{port}: {err}") from err


def main() -> None:
    if len(sys.argv) != 3:
        raise SystemExit("usage: run.py SORTIE NOMAD_ZIP")
    if sys.platform != "linux" or platform.machine() not in CHECKSUMS or os.geteuid() == 0:
        raise SystemExit("run as a regular user on Linux amd64 or arm64")
    if not __debug__:
        raise SystemExit("run with Python assertions enabled")
    sortie, archive = (Path(arg).resolve(strict=True) for arg in sys.argv[1:])
    check_ports()
    with tempfile.TemporaryDirectory(prefix="sortie-nomad-e2e-", dir="/tmp") as temp:
        root = Path(temp)
        try:
            verify(root, sortie, archive)
        except Exception:
            for log in sorted(root.rglob("*.log")):
                print(f"--- {log.relative_to(root)} ---", file=sys.stderr)
                print(log.read_text(errors="replace")[-12000:], file=sys.stderr)
            raise


if __name__ == "__main__":
    signal.signal(signal.SIGTERM, signal.default_int_handler)
    main()
