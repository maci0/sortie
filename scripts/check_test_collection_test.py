"""Pin that check_test_collection qualifies test names by package.

Keyed by bare name, a collected `FuzzReleaseTag` in internal/github would
mask an uncollected one in internal/cli. Keys are `<import-path>.<Name>`
with non-identifier bytes normalized alike on both sides.
Run: python3 scripts/check_test_collection_test.py (or under pytest).

No test binary is compiled: these pin the keying, plus a structural check
that the guard never keys a bare name.
"""

import importlib.util
import os
import tempfile

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
_spec = importlib.util.spec_from_file_location(
    "check_test_collection", os.path.join(ROOT, "scripts", "check_test_collection.py")
)
assert _spec and _spec.loader
_guard = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(_guard)


def test_qualified_distinguishes_same_name_in_two_packages() -> None:
    gh = _guard._qualified("github.com/maci0/sortie/internal/github", "FuzzReleaseTag")
    cli = _guard._qualified("github.com/maci0/sortie/internal/cli", "FuzzReleaseTag")
    assert gh != cli, "same bare name in two packages must not share a key"
    assert gh.endswith(".FuzzReleaseTag") and cli.endswith(".FuzzReleaseTag")


def test_qualified_matches_nm_dash_mangling() -> None:
    # `_declared` takes the import path from `go list`, `_collected` from
    # `go tool nm` symbols; both normalize non-identifier bytes to dots.
    import re

    from_list = _guard._qualified("github.com/maci0/sortie/internal/cli", "TestX")
    sym = "github.com/maci0/sortie/internal/cli.TestX"
    norm = re.sub(r"[^A-Za-z0-9_]", ".", sym)
    assert norm == from_list


def test_guard_has_no_bare_key_paths_left() -> None:
    # No code path may key a collected or declared test by bare name.
    with open(os.path.join(ROOT, "scripts", "check_test_collection.py"), encoding="utf-8") as fh:
        src = fh.read()
    assert "collected.add(base)" not in src, "bare-name collected key regressed"
    assert "out.setdefault(n," not in src, "bare-name declared key regressed"


def test_declared_keys_are_qualified() -> None:
    declared = _guard._declared()
    assert declared, "no declarations found"
    for key in declared:
        assert "." in key, f"unqualified declared key: {key}"
    for pkg, name in (("e2e", "TestLocalSSH"), ("e2e", "TestLocalProvider"), ("e2e-nomad", "TestSecureSSHWorker")):
        assert _guard._qualified(f"github.com/maci0/sortie/scripts/{pkg}", name) in declared
    # The live cross-package collision.
    hits = [
        k
        for k, where in declared.items()
        if k.endswith(".FuzzReleaseTag") and any("fuzz_releasetag" in w for w in where)
    ]
    assert hits, "internal/cli FuzzReleaseTag declaration missing from _declared()"


def test_gated_architecture() -> None:
    assert _guard._eval_expr("linux && amd64", "linux")
    assert not _guard._eval_expr("linux && amd64", "darwin")
    assert not _guard._eval_expr("linux && !amd64", "linux")


def test_collected_name_does_not_hide_an_ungated_file() -> None:
    # Same package and test name, one file behind a tag no gate sets.
    saved = _guard._test_decls, _guard._collected
    pkg = "github.com/maci0/sortie/internal/cli"
    _guard._test_decls = lambda: [
        ("a_test.go", pkg, [], ["TestX", "TestY"]),
        ("b_test.go", pkg, ["//go:build integration"], ["TestX"]),
    ]
    _guard._collected = lambda: {_guard._qualified(pkg, n) for n in ("TestX", "TestY")}
    try:
        assert _guard.uncollected() == [f"{_guard._qualified(pkg, 'TestX')} (b_test.go (no gated GOOS admits it))"]
    finally:
        _guard._test_decls, _guard._collected = saved


def test_constraint_after_a_header_comment() -> None:
    # Go reads build constraints up to the package clause, blank lines included.
    with tempfile.TemporaryDirectory() as d:
        path = os.path.join(d, "a_test.go")
        with open(path, "w", encoding="utf-8") as fh:
            fh.write("// Header.\n\n//go:build integration\n\npackage a\n\n// +build linux\nfunc TestX(t *testing.T) {}\n")
        assert _guard._constraints_and_decls(path) == (["// Header.", "//go:build integration"], ["TestX"])


if __name__ == "__main__":
    test_constraint_after_a_header_comment()
    test_collected_name_does_not_hide_an_ungated_file()
    test_gated_architecture()
    test_qualified_distinguishes_same_name_in_two_packages()
    test_qualified_matches_nm_dash_mangling()
    test_guard_has_no_bare_key_paths_left()
    test_declared_keys_are_qualified()
    print("ok")
