"""Pin the Makefile's Go toolchain pins and the tailcat pins resting on them.

Exported empty GOAMD64/GOPROXY/etc. do not beat the per-user `go env -w`
file (GOENV), and an ambient GOROOT/GOTMPDIR/GO111MODULE would break or
redirect `make build`. An ambient GOMODCACHE with tampered pre-seeded
source would compile unverified code despite go.sum, so the Makefile
re-derives it. Each build case uses a poisoned ambient env and requires
the clean build's binary hash. tailcat is pinned twice outside go.mod
(the release a cloud VM downloads, and TAILCAT_TAGS, the build tags that
shed unused `tailscale.com` features); each must equal the module go.mod
pins, or a bump of one copy alone pairs a client and server from
different releases, or stops omitting features while still building.
The reproducibility case builds a copy of the tree at another path with a
different SOURCE_DATE_EPOCH, TZ and locale and requires the same hash:
the Makefile must keep -trimpath/-buildvcs=false and its env pins.
The test targets must keep the developer's git config and proxy out.
Run: python3 scripts/makefile_pins_test.py (or under pytest, via make check).
"""

import hashlib
import os
import re
import shutil
import subprocess
import tempfile

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))


def _build(env_extra: dict[str, str], binary: str, cwd: str = ROOT) -> str:
    env = dict(os.environ)
    env.update(env_extra)
    r = subprocess.run(
        # Override any parent make's SCRATCH so we hash the binary just built.
        ["make", "build", f"SCRATCH={os.path.dirname(binary)}"],
        capture_output=True,
        text=True,
        cwd=cwd,
        env=env,
    )
    assert r.returncode == 0, r.stdout + r.stderr
    with open(binary, "rb") as fh:
        return hashlib.sha256(fh.read()).hexdigest()


def _clean_hash() -> str:
    # Build once cleanly (writes .scratch/sortie) and hash it.
    scratch = os.path.join(ROOT, ".scratch", "sortie")
    return _build({}, scratch)


def _pinned_tailcat() -> "tuple[str, str]":
    """(version, module dir) of the go.mod-pinned tailcat, from the module cache."""
    # GOFLAGS/GOWORK/GOENV pinned as the Makefile pins them, so an ambient
    # value cannot resolve a different module than the build uses.
    env = dict(os.environ, GOFLAGS="-mod=readonly", GOWORK="off", GOENV="off")
    r = subprocess.run(
        ["go", "list", "-m", "-f", "{{.Version}}|{{.Dir}}", "github.com/tailscale/tailcat"],
        capture_output=True,
        text=True,
        cwd=ROOT,
        env=env,
    )
    assert r.returncode == 0, r.stdout + r.stderr
    version, _, mod_dir = r.stdout.strip().partition("|")
    assert version and mod_dir, "tailcat not resolved: %r" % r.stdout
    return version, mod_dir


def test_make_ignores_poisoned_goenv_file() -> None:
    want = _clean_hash()
    with tempfile.TemporaryDirectory() as d:
        goenv = os.path.join(d, "env")
        with open(goenv, "w", encoding="utf-8") as fh:
            fh.write("GOAMD64=v3\nGOPROXY=off\n")
        got = _build({"GOENV": goenv}, os.path.join(ROOT, ".scratch", "sortie"))
    assert got == want, "GOENV file changed the binary (GOENV=off pin lost?)"


def test_make_ignores_poisoned_gomodcache() -> None:
    want = _clean_hash()
    # go trusts an existing GOMODCACHE entry without re-hashing against
    # go.sum, so the Makefile must re-derive GOMODCACHE.
    with tempfile.TemporaryDirectory() as d:
        got = _build({"GOMODCACHE": d}, os.path.join(ROOT, ".scratch", "sortie"))
        # With the network up, go fills an empty cache and builds the same bytes.
        assert os.listdir(d) == [], "make build used the ambient GOMODCACHE (pin lost?)"
    assert got == want, "ambient GOMODCACHE changed the binary (GOMODCACHE pin lost?)"


def test_make_ignores_bogus_goroot_gotmpdir_gopath_mode() -> None:
    want = _clean_hash()
    got = _build(
        {
            "GOROOT": "/nonexistent-goroot",
            "GOTMPDIR": "/nonexistent-gotmpdir",
            "GO111MODULE": "off",
        },
        os.path.join(ROOT, ".scratch", "sortie"),
    )
    assert got == want, "ambient GOROOT/GOTMPDIR/GO111MODULE changed the binary"


def test_make_ignores_startup_invalid_go_env() -> None:
    # Parse-time `go env` probes run before recipe exports apply, so ambient
    # values go validates at startup (experiment names, arm64 level, FIPS
    # mode) must be cleared in the probe itself, or it fails with "cannot
    # derive GOMODCACHE".
    want = _clean_hash()
    got = _build(
        {
            "GOEXPERIMENT": "banana",
            "GOARM64": "banana",
            "GOFIPS140": "only",
        },
        os.path.join(ROOT, ".scratch", "sortie"),
    )
    assert got == want, "startup-invalid ambient GOEXPERIMENT/GOARM64/GOFIPS140 changed the binary"


def test_make_builds_full_relro_pie() -> None:
    # Linux (amd64/arm64) PIE must ship BIND_NOW (full RELRO): a dropped
    # -bindnow in LDFLAGS would leave the GOT lazy-bound. Skipped elsewhere
    # (readelf absent / Mach-O).
    import sys as _sys
    if _sys.platform != "linux" or not shutil.which("readelf"):
        # Never skip silently (it runs on the linux CI leg).
        print(
            "makefile-pins: SKIP full-RELRO check "
            f"(platform={_sys.platform}, readelf={shutil.which('readelf')})"
        )
        return
    _clean_hash()
    scratch = os.path.join(ROOT, ".scratch", "sortie")
    out = subprocess.run(
        ["readelf", "-d", "-W", scratch], capture_output=True, text=True
    ).stdout
    assert "BIND_NOW" in out and "NOW PIE" in out, (
        "make build binary lacks BIND_NOW/NOW PIE (full RELRO lost?):\n" + out
    )
    relro = subprocess.run(
        ["readelf", "-l", "-W", scratch], capture_output=True, text=True
    ).stdout
    assert "GNU_RELRO" in relro and "GNU_STACK" in relro, relro
    stack_line = [ln for ln in relro.splitlines() if "GNU_STACK" in ln][0]
    assert "RWE" not in stack_line, stack_line


def test_make_tests_ignore_the_developers_git_config_and_proxy() -> None:
    # Signing every fixture commit fails, or waits for a passphrase or a touch. git asks http_proxy for a
    # test server on this host.
    with tempfile.TemporaryDirectory() as d:
        config = os.path.join(d, "gitconfig")
        with open(config, "w", encoding="utf-8") as fh:
            fh.write("[commit]\n\tgpgSign = true\n[gpg]\n\tprogram = false\n")
        r = subprocess.run(
            ["make", "test-one", "PKG=./internal/gitrepo", "RUN=TestGitCtxIgnoresWorktreeScopeDriver|TestRepoConfigSavesNoCookies"],
            capture_output=True,
            text=True,
            cwd=ROOT,
            env=dict(os.environ, GIT_CONFIG_GLOBAL=config, http_proxy="http://127.0.0.1:1", no_proxy=""),
        )
    assert r.returncode == 0, r.stdout + r.stderr
    for goal in ("test", "race"):
        r = subprocess.run(["make", "-n", goal], capture_output=True, text=True, cwd=ROOT)
        assert re.search(r"GIT_CONFIG_GLOBAL=/dev/null no_proxy=127\.0\.0\.1\S* .*go test ", r.stdout), r.stdout + r.stderr


def test_release_needs_version_beside_other_goals() -> None:
    # Parse-time check only: the unknown first goal stops make before any recipe.
    r = subprocess.run(
        ["make", "no-such-target", "release"],
        capture_output=True,
        text=True,
        cwd=ROOT,
        env={k: v for k, v in os.environ.items() if k not in ("MAKEFLAGS", "MAKEOVERRIDES", "MFLAGS")},
    )
    assert r.returncode != 0 and "VERSION is required" in r.stderr, r.stdout + r.stderr


def test_tailcat_version_matches_vm_download() -> None:
    # A cloud VM downloads the release named by internal/backend/cloud.go while
    # the client comes from go.mod, and a dependabot bump only moves go.mod.
    with open(os.path.join(ROOT, "internal", "backend", "cloud.go"), encoding="utf-8") as fh:
        src = fh.read()
    m = re.search(r'tailcatVersion\s*=\s*"([^"]+)"', src)
    assert m, "tailcatVersion constant not found in internal/backend/cloud.go"
    version, _ = _pinned_tailcat()
    assert "v" + m.group(1) == version, (
        "internal/backend/cloud.go tailcatVersion %s != go.mod tailcat %s"
        % (m.group(1), version)
    )


def test_tailcat_tags_match_pinned_module() -> None:
    # TAILCAT_TAGS is a hand copy of the pinned tailcat's build-tags.txt. A
    # stale copy still builds: a tag the module renamed or dropped is accepted
    # and omits nothing, relinking features (dns, serve, webclient) the build
    # means to leave out.
    with open(os.path.join(ROOT, "Makefile"), encoding="utf-8") as fh:
        mk = fh.read()
    m = re.search(r"^TAILCAT_TAGS := (\S+)$", mk, re.M)
    assert m, "TAILCAT_TAGS not found in the Makefile"
    have = {t.strip() for t in m.group(1).split(",") if t.strip()}
    _, mod_dir = _pinned_tailcat()
    with open(os.path.join(mod_dir, "build-tags.txt"), encoding="utf-8") as fh:
        want = {t.strip() for t in fh.read().replace("\n", ",").split(",") if t.strip()}
    assert want, "build-tags.txt under %s is empty" % mod_dir
    assert have == want, (
        "TAILCAT_TAGS != tailcat build-tags.txt; missing %s, extra %s"
        % (sorted(want - have), sorted(have - want))
    )


def test_make_build_is_reproducible_across_path_time_and_locale() -> None:
    # The reproducibility evidence: the same source at another checkout path,
    # with a different SOURCE_DATE_EPOCH, TZ and locale, must give the same
    # bytes. A leaked absolute path (-trimpath lost), a stamped build time
    # (SOURCE_DATE_EPOCH or -buildvcs) or a locale-dependent order breaks it.
    want = _clean_hash()
    with tempfile.TemporaryDirectory() as d:
        tree = os.path.join(d, "elsewhere", "sortie")
        shutil.copytree(
            ROOT,
            tree,
            ignore=shutil.ignore_patterns(".git", ".scratch", "dist", "__pycache__"),
        )
        got = _build(
            {"SOURCE_DATE_EPOCH": "1700000000", "TZ": "Asia/Tokyo", "LC_ALL": "en_US.UTF-8"},
            os.path.join(tree, ".scratch", "sortie"),
            cwd=tree,
        )
    assert got == want, (
        "make build is not reproducible across path/time/locale "
        "(dropped -trimpath/-buildvcs=false, or an env pin lost?)"
    )


if __name__ == "__main__":
    test_make_ignores_poisoned_goenv_file()
    test_make_ignores_poisoned_gomodcache()
    test_make_ignores_bogus_goroot_gotmpdir_gopath_mode()
    test_make_ignores_startup_invalid_go_env()
    test_make_build_is_reproducible_across_path_time_and_locale()
    test_make_builds_full_relro_pie()
    test_make_tests_ignore_the_developers_git_config_and_proxy()
    test_release_needs_version_beside_other_goals()
    test_tailcat_version_matches_vm_download()
    test_tailcat_tags_match_pinned_module()
    print("ok")
