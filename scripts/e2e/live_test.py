"""Offline tests for the live runner using a fake Sortie executable."""

import json
import os
from pathlib import Path
import signal
import subprocess
import sys
import tempfile
import time
import unittest
from unittest.mock import Mock, patch

import live


# Upper limit in seconds for something that takes well under one on an idle host.
WAIT = 60

FAKE = """#!/usr/bin/env python3
import json
import os
from pathlib import Path
import time
import sys

args = sys.argv[1:]
with open(os.environ['TRACE'], 'a') as f:
    f.write(json.dumps(args) + '\\n')
store = Path(os.environ['XDG_STATE_HOME']) / 'sortie'
store.mkdir(exist_ok=True)
state = store / '20261212-120000.json'
if args[:3] == ['-o', 'json', 'run']:
    state.write_text('{}')
    if os.environ.get('FAKE_MODE') == 'interrupt':
        time.sleep(600)
    if os.environ.get('FAKE_MODE') == 'launch-fails':
        sys.exit(1)
elif args[0] == 'rm':
    if os.environ.get('FAKE_MODE') == 'rm-fails':
        sys.exit(1)
    state.unlink()
"""


class MatrixTest(unittest.TestCase):
    def setUp(self) -> None:
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        directory = Path(temporary.name)
        self.config = directory / "matrix.json"
        self.trace = directory / "trace"
        self.artifacts = directory / "artifacts"
        self.fake = directory / "sortie"
        self.fake.write_text(FAKE)
        self.fake.chmod(0o700)
        self.local = {"name": "direct", "backend": "ssh", "host": "isolated.invalid", "profile": "bench"}
        self.cloud = {"name": "cloud", "backend": "grok", "rendezvous": "tailnet", "profile": "shell", "check": ["true"]}
        self.config.write_text(json.dumps([self.local]))

    def argv(self, *extra: str) -> list[str]:
        return [sys.executable, str(Path(live.__file__)), str(self.config),
                "--sortie", str(self.fake), "--artifacts", str(self.artifacts), *extra]

    def run_runner(self, *extra: str, mode: str = "") -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            self.argv(*extra), env=dict(os.environ, TRACE=str(self.trace), FAKE_MODE=mode),
            capture_output=True, text=True, timeout=WAIT, check=False,
        )

    def calls(self) -> list[list[str]]:
        return [json.loads(line) for line in self.trace.read_text().splitlines()]

    def test_default_plan_and_budget_rejections_make_no_calls(self) -> None:
        self.config.write_text(json.dumps([
            self.local, self.cloud,
            {"name": "git-ref", "backend": "grok", "rendezvous": "gitref", "profile": "gauntlet"},
            {"name": "notification", "backend": "agy", "profile": "./smoke.sh"},
            {"name": "external", "backend": "provider", "provider": "fake", "profile": "blender"},
        ]))
        limits = ("--max-cases", "5", "--case-seconds", "30", "--cleanup-seconds", "20")
        result = self.run_runner(*limits)
        self.assertEqual(result.returncode, 0, result.stderr)
        for text in ("direct", "tailnet", "gitref", "tailcat", "provider"):
            self.assertIn(text, result.stdout)
        for rejected in (("--execute",), ("--total-seconds", "249", "--execute")):
            result = self.run_runner(*limits, *rejected)
            self.assertEqual(result.returncode, 2, result.stderr)
        self.assertFalse(self.trace.exists())
        self.assertFalse(self.artifacts.exists())

    def test_tailnet_requires_grok_before_any_launch(self) -> None:
        self.config.write_text(json.dumps([self.local, dict(self.cloud, backend="agy")]))
        result = self.run_runner("--execute", "--allow-cloud-shell")
        self.assertEqual(result.returncode, 2, result.stderr)
        self.assertIn("tailnet requires Grok", result.stderr)
        self.assertFalse(self.trace.exists())

    def test_failed_launch_cleans_record_and_stops_matrix(self) -> None:
        self.config.write_text(json.dumps([self.local, self.cloud]))
        result = self.run_runner("--execute", "--allow-cloud-shell", mode="launch-fails")
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertEqual(self.calls()[1:], [["rm", "20261212-120000"]])
        self.assertFalse(self.artifacts.joinpath("cloud").exists())

    def test_cloud_shell_check_and_exact_cleanup(self) -> None:
        self.config.write_text(json.dumps([self.cloud]))
        result = self.run_runner("--execute", "--allow-cloud-shell")
        self.assertEqual(result.returncode, 0, result.stderr)
        calls = self.calls()
        self.assertIn("--rendezvous=tailnet", calls[0])
        self.assertEqual(calls[1:], [
            ["exec", "20261212-120000", "--", "true"],
            ["rm", "--force", "20261212-120000"],
        ])

    def test_cleanup_failure_keeps_state_private_and_retries(self) -> None:
        result = self.run_runner("--execute", mode="rm-fails")
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertIn("cleanup unconfirmed", result.stderr)
        self.assertEqual(self.calls()[2:], [["rm", "20261212-120000"]] * 2)
        state = self.artifacts / "direct" / "state" / "sortie" / "20261212-120000.json"
        self.assertTrue(state.is_file())
        self.assertEqual(self.artifacts.stat().st_mode & 0o777, 0o700)
        self.assertEqual(state.stat().st_mode & 0o777, 0o600)

    def test_command_stops_at_deadline(self) -> None:
        log = self.artifacts.with_suffix(".log")
        limit = time.monotonic() + WAIT
        clock = Mock(sleep=time.sleep)
        # The deadline passes once the child ignores SIGINT, however long it took to start.
        clock.monotonic = lambda: 100 if log.exists() and log.read_text() or time.monotonic() > limit else 0
        with patch.object(live, "KILL_GRACE", 0.2), patch.object(live, "time", clock):
            code = live.command(
                sys.executable,
                ["-c", "import signal,time;signal.signal(signal.SIGINT,signal.SIG_IGN);print('began',flush=True);time.sleep(600)"],
                dict(os.environ), log, 100,
            )
        self.assertEqual(code, 124)
        self.assertEqual(log.read_text(), "began\n")

    def test_sigterm_still_cleans_incomplete_launch(self) -> None:
        with subprocess.Popen(
            self.argv("--execute"),
            env=dict(os.environ, TRACE=str(self.trace), FAKE_MODE="interrupt"),
            stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True,
        ) as child:
            state = self.artifacts / "direct" / "state" / "sortie" / "20261212-120000.json"
            limit = time.monotonic() + WAIT
            while not state.exists() and child.poll() is None and time.monotonic() < limit:
                time.sleep(0.025)
            try:
                self.assertTrue(state.exists())
            finally:
                if child.poll() is None:
                    child.send_signal(signal.SIGTERM)
                _, err = child.communicate(timeout=WAIT)
        self.assertEqual(child.returncode, 130, err)
        self.assertEqual(self.calls()[1:], [["rm", "20261212-120000"]])
        self.assertFalse(state.exists())
