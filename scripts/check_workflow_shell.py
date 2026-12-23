#!/usr/bin/env python3
"""Shellcheck every `run:` block in .github/workflows/*.yml and *.yaml.

Workflow run blocks have no other lint coverage, so a masked return value
or an A && B || C trap there would merge unseen. This extracts each block
without a YAML dependency (stdlib only, like the other scripts/* gates)
and runs shellcheck with the flags make check applies to
internal/remote/*.sh; _run_tests asserts the list against the Makefile's
shellcheck line so the two cannot drift.

Extraction is deliberately narrow: literal block scalars (`run: |`,
optionally `|-`/`|+` and a trailing comment) and plain one-line scalars.
Any other run form (folded, explicit indentation indicator, quoted, plain
multiline, quoted or spaced key, flow mapping, anchor, alias, tag) fails
loudly instead of silently dropping coverage.

Usage: check_workflow_shell.py [workflow.yml ...]  (default .github/workflows/*.yml + *.yaml)
Exit: 0 = every run block clean, 1 = shellcheck finding or extraction gap.
"""

import contextlib
import glob
import io
import os
import re
import shutil
import subprocess
import sys
import tempfile

SHELLCHECK_FLAGS = [
    "--norc",
    "-S",
    "style",
    "--enable=check-extra-masked-returns,check-set-e-suppressed,"
    "avoid-nullary-conditions,deprecate-which,quote-safe-variables,"
    "add-default-case",
]


# A run key the extraction does not model: quoted, spaced before the colon, or in a flow mapping.
_OTHER_RUN_KEY = re.compile(r"""(?:^|[\s{,])(["']?)run\1\s*:(?:\s|$)""")


def extract_run_blocks(text: str) -> "list[tuple[int, str]]":
    """Return (1-based line of `run:`, script) for each run block."""
    lines = text.splitlines()
    blocks: "list[tuple[int, str]]" = []
    i = 0
    while i < len(lines):
        line = lines[i]
        stripped = line.lstrip()
        # Match both `- run: ...` and indented `run: ...` in steps.
        if stripped.startswith("- "):
            stripped = stripped[2:].lstrip()
        indent = len(line) - len(stripped)
        if not stripped.startswith("run:"):
            if _OTHER_RUN_KEY.search(re.split(r"(?:^|\s)#", stripped, maxsplit=1)[0]):
                raise ValueError(f"line {i + 1}: unsupported run key {stripped!r}")
            i += 1
            continue
        rest = stripped[len("run:"):].strip()
        lineno = i + 1
        # Literal-block header: `|`, `|-` or `|+`, optionally followed by a
        # `#` comment (chomping does not change what shellcheck sees). Any
        # other `|`/`>` form (folded `>`, explicit indent `|2`) is refused:
        # the plain arm would check the header and drop the body.
        head = rest.split("#", 1)[0].strip() if rest.startswith(("|", ">")) else rest
        if rest[:1] in ("|", ">") and head not in ("|", "|-", "|+"):
            raise ValueError(f"line {lineno}: unsupported run: block style {rest!r}")
        if head in ("|", "|-", "|+"):
            # Literal block: following lines indented past `run:`.
            i += 1
            body: "list[str]" = []
            block_indent = None
            while i < len(lines):
                cur = lines[i]
                if cur.strip() == "":
                    body.append("")
                    i += 1
                    continue
                cur_indent = len(cur) - len(cur.lstrip())
                if block_indent is None:
                    if cur_indent <= indent:
                        break
                    block_indent = cur_indent
                if cur_indent < block_indent:
                    break
                body.append(cur[block_indent:])
                i += 1
            while body and body[-1] == "":
                body.pop()
            blocks.append((lineno, "\n".join(body) + "\n"))
        elif rest.startswith("#") or rest == "":
            raise ValueError(f"line {lineno}: empty or comment-only run: value")
        elif rest[:1] in ("'", '"', "&", "*", "!"):
            # Quoted scalar, anchor, alias or tag: shellcheck would see the
            # YAML syntax, not the script; fail loudly instead of linting the
            # wrong text.
            raise ValueError(f"line {lineno}: unsupported run: value {rest!r}")
        else:
            # Plain one-line value (a trailing comment is shell's too). A
            # following line indented past the `run:` key column (`indent`,
            # measured after any `- `) is a multiline plain scalar whose
            # folded tail would execute unchecked.
            key_indent = indent
            j = i + 1
            while j < len(lines) and lines[j].strip() == "":
                j += 1
            if j < len(lines) and len(lines[j]) - len(lines[j].lstrip()) > key_indent:
                raise ValueError(f"line {lineno}: unsupported run: plain multiline scalar")
            blocks.append((lineno, rest + "\n"))
            i += 1
    return blocks


def check_file(path: str) -> int:
    with open(path, encoding="utf-8") as fh:
        text = fh.read()
    try:
        blocks = extract_run_blocks(text)
    except ValueError as exc:
        print(f"{path}: {exc}", file=sys.stderr)
        return 1
    if not blocks:
        print(f"{path}: no run: blocks found (extraction gap?)", file=sys.stderr)
        return 1
    timeout_errors = _job_timeout_errors(text)
    if timeout_errors:
        for error in timeout_errors:
            print(f"{path}: {error}", file=sys.stderr)
        return 1
    # One shellcheck for every block of the file: a process per block pays its
    # startup (~25 ms here) once per run block, over 5x the batched run.
    temps: "list[tuple[int, str]]" = []
    try:
        for lineno, script in blocks:
            with tempfile.NamedTemporaryFile(
                "w", suffix=".sh", prefix="runblock-", delete=False, encoding="utf-8"
            ) as fh:
                fh.write("#!/usr/bin/env bash\n")
                fh.write(script)
                temps.append((lineno, fh.name))
        r = subprocess.run(
            ["shellcheck", *SHELLCHECK_FLAGS, "-f", "gcc", *[tmp for _lineno, tmp in temps]],
            capture_output=True, text=True, encoding="utf-8",
        )
    finally:
        for _lineno, tmp in temps:
            os.unlink(tmp)
    if r.returncode == 0:
        return 0
    _report_findings(path, temps, r.stdout + r.stderr)
    return 1


def _report_findings(path: str, temps: "list[tuple[int, str]]", output: str) -> None:
    """Print shellcheck output at each block's run: line.

    A gcc-format finding starts with the temp's path; shellcheck's own line
    numbers count the temp script, whose line 1 is the added shebang. A
    failure carrying no per-file finding is reported once against the file.
    """
    block_of = {tmp: lineno for lineno, tmp in temps}
    for out in output.splitlines():
        lineno = next((block_of[tmp] for tmp in block_of if out.startswith(tmp + ":")), None)
        print(f"{path}:{lineno}: {out}" if lineno is not None else f"{path}: {out}", file=sys.stderr)


def _assert_batched_findings() -> None:
    """One shellcheck for every block keeps the per-block verdict: a finding in each block is
    reported at its own run: line, and a clean block cannot hide a noisy one. Batched is only a
    speed-up if it loses nothing, so this runs the real shellcheck.
    """
    if shutil.which("shellcheck") is None:
        return  # the gate itself needs shellcheck; CONTRIBUTING.md names it
    with tempfile.TemporaryDirectory() as td:
        path = os.path.join(td, "wf.yml")
        with open(path, "w", encoding="utf-8") as fh:
            fh.write(
                "jobs:\n"
                "  j:\n"
                "    timeout-minutes: 5\n"
                "    steps:\n"
                "      - run: echo clean\n"
                "      - run: echo $first_undefined\n"
                "      - run: |\n"
                '          echo "$second_undefined"\n'
            )
        err = io.StringIO()
        with contextlib.redirect_stderr(err):
            rc = check_file(path)
    lines = err.getvalue().splitlines()
    assert rc == 1, (rc, lines)
    for lineno, name in ((6, "first_undefined"), (7, "second_undefined")):
        assert any(
            line.startswith(f"{path}:{lineno}: ") and name in line and "SC2154" in line
            for line in lines
        ), (lineno, lines)


def _assert_flags_match_makefile() -> None:
    # The Makefile gate line is the source of truth. An unreadable
    # Makefile (e.g. run outside the checkout root) fails the check.
    with open("Makefile", encoding="utf-8") as fh:
        text = fh.read()
    want = None
    for line in text.splitlines():
        if "--enable=" in line and "internal/remote" in line:
            want = line.split("--enable=", 1)[1].split()[0]
            break
    have = SHELLCHECK_FLAGS[-1].split("=", 1)[1]
    assert want == have, f"shellcheck flags drift: Makefile {want!r} != workflow {have!r}"


def _job_timeout_errors(text: str) -> "list[str]":
    """Check timeout-minutes on four-space job keys in the workflows here.

    Runner jobs require a timeout. Reusable workflow calls delegate timeout
    settings to the called workflow and cannot set timeout-minutes.
    """
    errors: "list[str]" = []
    current: "str | None" = None
    has_timeout = False
    calls_workflow = False

    def check_job() -> None:
        if current is None:
            return
        if calls_workflow and has_timeout:
            errors.append(f"job {current} calls a reusable workflow and cannot set timeout-minutes")
        elif not calls_workflow and not has_timeout:
            errors.append(f"job {current} has no timeout-minutes (6h default)")

    in_jobs = False
    for line in text.splitlines():
        if line.startswith("jobs:"):
            in_jobs = True
            continue
        if in_jobs and line and not line[0].isspace():
            break
        if not in_jobs:
            continue
        stripped = line.lstrip()
        if stripped.startswith("#"):
            continue
        indent = len(line) - len(stripped)
        code = stripped.split("#", 1)[0].rstrip()
        if indent == 2 and code.endswith(":") and not stripped.startswith("-"):
            check_job()
            current = code[:-1].strip()
            has_timeout = False
            calls_workflow = False
        elif indent == 4 and stripped.startswith("timeout-minutes:"):
            has_timeout = True
        elif indent == 4 and stripped.startswith("uses:"):
            calls_workflow = True
    check_job()
    return errors


def _run_tests() -> None:
    sample = (
        "jobs:\n"
        "  j:\n"
        "    steps:\n"
        "      - run: make check\n"
        "      - name: x\n"
        "        run: |\n"
        "          set -eu\n"
        "          echo hi\n"
        "      - run: |\n"
        "            indented more\n"
    )
    blocks = extract_run_blocks(sample)
    assert blocks == [
        (4, "make check\n"),
        (6, "set -eu\necho hi\n"),
        (9, "indented more\n"),
    ], blocks
    # Headers with a trailing comment or chomping indicator keep their body.
    for header in ("| # comment", "|-", "|+ # c"):
        hdr = (
            "jobs:\n  j:\n    steps:\n"
            f"      - run: {header}\n          echo hi\n"
        )
        assert extract_run_blocks(hdr) == [(4, "echo hi\n")], header
    # Unmodeled forms fail loudly.
    for bad in (
        "      - run: >\n          echo hi\n",
        "      - run: |2\n          echo hi\n",
        "      - run: 'echo hi'\n",
        "      - run: echo hi;\n          echo folded\n",
        '      - "run": echo hi\n',
        "      - 'run': |\n          echo hi\n",
        "      - run : echo hi\n",
        "      - {name: x, run: echo hi}\n",
        "      - run: *script\n",
    ):
        try:
            extract_run_blocks("jobs:\n  j:\n    steps:\n" + bad)
        except ValueError:
            pass
        else:
            raise AssertionError(f"unsupported run form extracted silently: {bad!r}")
    # A comment that mentions a run key is not one.
    assert extract_run_blocks("# - {run: x}\nname: x # run: y\n") == []
    # Runner jobs require a timeout, while reusable workflow calls forbid it.
    timed = (
        "jobs:\n  a:\n    timeout-minutes: 5\n  b:\n    timeout-minutes: 5\n"
    )
    assert _job_timeout_errors(timed) == []
    reusable = "jobs:\n  a:\n    uses: org/repo/.github/workflows/build.yml@v1\n"
    assert _job_timeout_errors(reusable) == []
    assert _job_timeout_errors(reusable + "    timeout-minutes: 5\n") == [
        "job a calls a reusable workflow and cannot set timeout-minutes"
    ]
    untimed = "jobs:\n  a:\n    timeout-minutes: 5\n  b:\n    runs-on: x\n"
    assert _job_timeout_errors(untimed) == ["job b has no timeout-minutes (6h default)"]
    # A trailing comment on the job-id line must not hide the job, and a
    # nested `timeout-minutes:` (e.g. under `strategy:`) must not pass it.
    assert _job_timeout_errors(
        "jobs:\n  a: # main build\n    runs-on: x\n"
        "  b:\n    timeout-minutes: 5\n"
    ) == ["job a has no timeout-minutes (6h default)"]
    assert _job_timeout_errors(
        "jobs:\n  a:\n    runs-on: x\n    strategy:\n"
        "      timeout-minutes: 5\n"
    ) == ["job a has no timeout-minutes (6h default)"]
    # A batched finding lands on its own block's run: line; a failure with no
    # per-file finding is reported once against the workflow.
    err = io.StringIO()
    with contextlib.redirect_stderr(err):
        _report_findings(
            "wf.yml",
            [(4, "/t/a.sh"), (9, "/t/b.sh")],
            "/t/a.sh:2:6: warning: x [SC2154]\n/t/b.sh:3:1: note: y [SC2086]\nboom\n",
        )
    assert err.getvalue().splitlines() == [
        "wf.yml:4: /t/a.sh:2:6: warning: x [SC2154]",
        "wf.yml:9: /t/b.sh:3:1: note: y [SC2086]",
        "wf.yml: boom",
    ], err.getvalue()
    _assert_batched_findings()
    _assert_flags_match_makefile()


def main() -> int:
    if len(sys.argv) > 1:
        paths = sys.argv[1:]
    else:
        paths = sorted(
            glob.glob(".github/workflows/*.yml")
            + glob.glob(".github/workflows/*.yaml")
        )
    if not paths:
        print("check_workflow_shell: no workflow files", file=sys.stderr)
        return 1
    rc = 0
    for path in paths:
        if check_file(path) != 0:
            rc = 1
    return rc


if __name__ == "__main__":
    _run_tests()
    sys.exit(main())
