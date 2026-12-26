#!/usr/bin/env python3
"""Plan or explicitly run a sequential live Sortie matrix."""

import argparse
from dataclasses import dataclass
import json
import os
from pathlib import Path
import re
import shutil
import signal
import subprocess
import sys
import time


CLOUD = {"grok", "agy"}
BACKENDS = CLOUD | {"ssh", "provider"}
RENDEZVOUS = {"tailcat", "ntfy", "gitref", "tailnet", "boot"}
ID = re.compile(r"[0-9]{8}-[0-9]{6}")
NAME = re.compile(r"[a-z][a-z0-9-]{0,47}")
FIELDS = {"name", "backend", "rendezvous", "profile", "host", "provider",
          "provider_options", "args", "env_file", "check"}
KILL_GRACE = 5
STOP = False


@dataclass
class Case:
    name: str
    backend: str
    rendezvous: str
    profile: str
    host: str
    provider: str
    provider_options: list[str]
    args: list[str]
    env_file: str
    check: list[str]

    def launch(self) -> list[str]:
        argv = ["-o", "json", "run", "-d", "--keep", f"--backend={self.backend}",
                f"--label=e2e={self.name}"]
        for flag, value in (
            ("rendezvous", self.rendezvous), ("host", self.host),
            ("provider", self.provider), ("env-file", self.env_file),
        ):
            if value:
                argv.append(f"--{flag}={value}")
        argv.extend(f"--provider-opt={option}" for option in self.provider_options)
        return argv + ["--", self.profile, *self.args]


def string(row: dict[str, object], key: str, fallback: str = "") -> str:
    value = row.get(key, fallback)
    if not isinstance(value, str) or any(ord(c) < 32 for c in value):
        raise ValueError(f"{key} must be text without control characters")
    return value


def vector(row: dict[str, object], key: str) -> list[str]:
    values = row.get(key, [])
    if not isinstance(values, list):
        raise ValueError(f"{key} must be an array of strings")
    return [string({key: value}, key) for value in values]


def load_matrix(path: Path, max_cases: int) -> list[Case]:
    rows = json.loads(path.read_text())
    if not isinstance(rows, list) or not 1 <= len(rows) <= max_cases:
        raise ValueError(f"matrix must contain 1 to {max_cases} cases")
    cases = []
    names = set()
    for index, row in enumerate(rows, 1):
        if not isinstance(row, dict) or row.keys() - FIELDS:
            raise ValueError(f"case {index} has unknown fields or must be an object")
        name = string(row, "name")
        if not NAME.fullmatch(name) or name in names:
            raise ValueError(f"case {index} needs a unique lowercase name")
        names.add(name)
        backend = string(row, "backend")
        rv = string(row, "rendezvous", "tailcat" if backend in CLOUD else "")
        profile = string(row, "profile")
        host, provider = string(row, "host"), string(row, "provider")
        provider_options = vector(row, "provider_options")
        args, check = vector(row, "args"), vector(row, "check")
        env_file = string(row, "env_file")
        if backend not in BACKENDS or (backend == "ssh") != bool(host):
            raise ValueError(f"{name}: choose a backend and supply host only for ssh")
        if (backend == "provider") != bool(provider):
            raise ValueError(f"{name}: supply provider only for the provider backend")
        if provider_options and (
            backend != "provider" or any(not key or not sep for key, sep, _ in (
                option.partition("=") for option in provider_options
            ))
        ):
            raise ValueError(f"{name}: provider_options takes KEY=VALUE entries for provider cases")
        if (backend in CLOUD and rv not in RENDEZVOUS) or (backend not in CLOUD and rv):
            raise ValueError(f"{name}: select a rendezvous only for cloud")
        if rv in ("tailnet", "boot") and backend != "grok":
            raise ValueError(f"{name}: {rv} requires Grok")
        if not NAME.fullmatch(profile) and ("/" not in profile or profile.startswith("-")):
            raise ValueError(f"{name}: choose a built-in profile or a local script path")
        if profile == "shell" and (not check or args or env_file):
            raise ValueError(f"{name}: shell requires check and takes no args or env_file")
        if check and not check[0]:
            raise ValueError(f"{name}: check requires an executable")
        cases.append(Case(name, backend, rv, profile, host, provider, provider_options, args, env_file, check))
    return cases


def interrupt(_signum: int, _frame: object) -> None:
    global STOP
    STOP = True


def command(
    binary: str, argv: list[str], env: dict[str, str], log: Path,
    deadline: float, *, cleanup: bool = False,
) -> int:
    # Reserve signal grace inside the budget.
    stop_at = deadline - KILL_GRACE
    if time.monotonic() >= stop_at or (STOP and not cleanup):
        return 124
    with log.open("xb") as out:
        child = subprocess.Popen(
            [binary, *argv], env=env, stdin=subprocess.DEVNULL,
            stdout=out, stderr=subprocess.STDOUT, start_new_session=True,
        )
        try:
            while True:
                if child.poll() is not None:
                    return child.returncode
                delay = stop_at - time.monotonic()
                if delay <= 0 or (STOP and not cleanup):
                    break
                time.sleep(min(delay, 0.1))
        finally:
            if child.poll() is None:
                try:
                    os.killpg(child.pid, signal.SIGINT)
                    child.wait(timeout=max(0, min(KILL_GRACE, deadline - time.monotonic())))
                except subprocess.TimeoutExpired:
                    try:
                        os.killpg(child.pid, signal.SIGKILL)
                    except ProcessLookupError:
                        pass
                    child.wait()
                except ProcessLookupError:
                    child.wait()
    return 124


def sessions(state: Path) -> list[str]:
    store = state / "sortie"
    return sorted(
        item.stem for item in store.glob("*.json")
        if ID.fullmatch(item.stem)
    )


def run_case(
    binary: str, case: Case, artifacts: Path, seconds: int, cleanup_seconds: int
) -> bool:
    directory = artifacts / case.name
    directory.mkdir(mode=0o700)
    state = directory / "state"
    state.mkdir(mode=0o700)
    env = dict(os.environ, XDG_STATE_HOME=str(state))
    deadline = time.monotonic() + seconds
    ok = False
    try:
        code = command(binary, case.launch(), env, directory / "launch.log", deadline)
        ids = sessions(state)
        if code or len(ids) != 1:
            print(f"{case.name}: launch exit {code}, {len(ids)} session records", file=sys.stderr)
        else:
            sid = ids[0]
            argv = ["exec", sid, "--", *case.check] if case.check else ["wait", "--interval=2s", sid]
            code = command(binary, argv, env, directory / "check.log", deadline)
            ok = code == 0
            if not ok:
                print(f"{case.name}: check exit {code}", file=sys.stderr)
    finally:
        deadline = time.monotonic() + cleanup_seconds
        # Failed or interrupted launches may save IDs without
        # printing JSON. Only this case's freshly created store is searched.
        ids = sessions(state)
        for sid in ids:
            argv = ["rm"]
            if case.profile == "shell" and case.backend in CLOUD:
                argv.append("--force")
            for attempt in (1, 2):
                remaining = deadline - time.monotonic()
                allotted = min(deadline, time.monotonic() + remaining / (3 - attempt))
                if command(
                    binary, [*argv, sid], env, directory / f"rm-{sid}-{attempt}.log",
                    allotted, cleanup=True,
                ) == 0 and sid not in sessions(state):
                    break
            else:
                print(f"{case.name}: cleanup unconfirmed for {sid}", file=sys.stderr)
                ok = False
        if not ok:
            print(f"{case.name}: see private logs and recovery state in {directory}", file=sys.stderr)
    return ok


def bounded(value: str, low: int, high: int) -> int:
    number = int(value)
    if not low <= number <= high:
        raise argparse.ArgumentTypeError(f"must be between {low} and {high}")
    return number


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("matrix", type=Path)
    parser.add_argument("--execute", action="store_true", help="run the plan against live backends")
    parser.add_argument("--allow-cloud-shell", action="store_true", help="allow forced removal of dedicated cloud shell cases")
    parser.add_argument("--sortie", default="sortie", help="path to the Sortie executable")
    parser.add_argument("--artifacts", type=Path, help="new private directory for live state and logs")
    parser.add_argument("--max-cases", type=lambda v: bounded(v, 1, 20), default=4)
    parser.add_argument("--case-seconds", type=lambda v: bounded(v, 10, 3600), default=900)
    parser.add_argument("--cleanup-seconds", type=lambda v: bounded(v, 20, 600), default=120)
    parser.add_argument("--total-seconds", type=lambda v: bounded(v, 30, 14400), default=4200)
    options = parser.parse_args()
    try:
        cases = load_matrix(options.matrix, options.max_cases)
    except (OSError, ValueError) as err:
        parser.error(str(err))
    seconds = options.case_seconds + options.cleanup_seconds
    if len(cases) * seconds > options.total_seconds:
        parser.error("matrix exceeds total time budget including reserved cleanup")
    for case in cases:
        profile = "custom" if "/" in case.profile else case.profile
        print(f"{case.name}\t{case.backend}\t{case.rendezvous or 'direct'}\t{profile}")
    print(f"{len(cases)} sequential launches, up to {len(cases) * seconds}s including cleanup", flush=True)
    if not options.execute:
        return 0
    if options.artifacts is None:
        parser.error("--execute requires --artifacts pointing to a new directory")
    if not options.allow_cloud_shell and any(c.backend in CLOUD and c.profile == "shell" for c in cases):
        parser.error("cloud shell cases require --allow-cloud-shell for cleanup")
    binary = shutil.which(options.sortie)
    if binary is None:
        parser.error("Sortie executable unavailable")
    artifacts = options.artifacts.absolute()
    os.umask(0o077)
    signal.signal(signal.SIGINT, interrupt)
    signal.signal(signal.SIGTERM, interrupt)
    try:
        artifacts.mkdir(mode=0o700)
        for case in cases:
            if STOP or not run_case(binary, case, artifacts, options.case_seconds, options.cleanup_seconds):
                return 130 if STOP else 1
    except OSError as err:
        print(f"matrix stopped: {err}; check private recovery state in {artifacts}", file=sys.stderr)
        return 1
    return 130 if STOP else 0


if __name__ == "__main__":
    sys.exit(main())
