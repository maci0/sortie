"""Pin that make-sbom.py emits LF bytes on every platform.

The SBOM is a release asset covered by checksums; on a CRLF-translating
host, open(..., "w") without newline= would change its bytes. Also pin
that ambient GOFLAGS cannot widen/narrow the compiled inventory: it must
not pull in tailscale.com/client/web (and its web-client-prebuilt
assets), which the shipped ts_omit_* build omits; that a missing go.sum
fails; and the license-file picker and license classification.
Run: python3 scripts/make_sbom_lf_test.py (or under pytest).
"""
import importlib.util
import json
import subprocess
import sys
import tempfile
import os


def test_sbom_lf() -> None:
    with tempfile.TemporaryDirectory() as d:
        out = os.path.join(d, "sbom.json")
        lic = os.path.join(d, "licenses.txt")
        r = subprocess.run(
            [sys.executable, os.path.join(os.path.dirname(__file__), "make-sbom.py"), out, lic, "9.9.9"],
            capture_output=True, text=True, cwd=os.path.dirname(os.path.dirname(os.path.abspath(__file__))),
        )
        assert r.returncode == 0, r.stderr
        with open(out, "rb") as fh:
            data = fh.read()
        assert b"\r\n" not in data, "SBOM contains CRLF; open(newline='\\n') required"
        with open(lic, "rb") as fh:
            text = fh.read()
        assert text.startswith(b"Third-party licenses for modules compiled into sortie.\n"), text[:80]
        assert b"\n=== github.com/tailscale/tailcat " in text, "tailcat license missing"


def test_sbom_ignores_ambient_goflags() -> None:
    # -mod=mod becomes -mod=readonly and a stray GOWORK is ignored; -tags=
    # is carried verbatim. With ts_omit_webclient, web-client-prebuilt (JS
    # assets compiled only untagged) stays absent and tailcat present.
    root = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
    with tempfile.TemporaryDirectory() as d:
        out = os.path.join(d, "sbom.json")
        lic = os.path.join(d, "licenses.txt")
        env = dict(
            os.environ,
            GOFLAGS="-mod=mod -tags=ts_omit_webclient",
            GOWORK="/nonexistent-go.work",
        )
        r = subprocess.run(
            [sys.executable, os.path.join(os.path.dirname(__file__), "make-sbom.py"), out, lic, "9.9.9"],
            capture_output=True, text=True, cwd=root, env=env,
        )
        assert r.returncode == 0, r.stderr
        with open(out, encoding="utf-8") as fh:
            names = [c["name"] for c in json.load(fh)["components"]]
        assert "github.com/tailscale/web-client-prebuilt" not in names, names
        assert "github.com/tailscale/tailcat" in names, names


def test_sbom_missing_go_sum_fails() -> None:
    # A missing go.sum must fail, not emit a hashless SBOM.
    with tempfile.TemporaryDirectory() as d:
        out = os.path.join(d, "sbom.json")
        lic = os.path.join(d, "licenses.txt")
        r = subprocess.run(
            [sys.executable, os.path.join(os.path.dirname(__file__), "make-sbom.py"), out, lic, "9.9.9"],
            capture_output=True, text=True, cwd=d,
        )
        assert r.returncode != 0, "make-sbom.py succeeded with no go.sum in cwd"
        assert not os.path.exists(out), "make-sbom.py wrote an SBOM despite missing go.sum"
        assert not os.path.exists(lic), "make-sbom.py wrote licenses despite missing go.sum"


def _load_make_sbom():
    spec = importlib.util.spec_from_file_location(
        "make_sbom", os.path.join(os.path.dirname(__file__), "make-sbom.py"))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def test_classify_mpl() -> None:
    # MPL-2.0 defines its secondary licenses by naming the GPL, LGPL and AGPL.
    text = (
        "Mozilla Public License Version 2.0\n1.12. \"Secondary License\"\n"
        "    means either the GNU General Public License, Version 2.0, the GNU\n"
        "    Lesser General Public License, Version 2.1, the GNU Affero General\n"
        "    Public License, Version 3.0, or any later versions of those licenses.\n"
    )
    mod = _load_make_sbom()
    assert mod.classify(text) == "MPL-2.0", mod.classify(text)
    assert mod.classify("GNU AFFERO GENERAL PUBLIC LICENSE\nAGPL\n") == "AGPL-3.0-or-later"


def test_license_file_pick() -> None:
    # Case-insensitive name match, *.go and NOTICE skipped, sorted first wins.
    mod = _load_make_sbom()
    with tempfile.TemporaryDirectory() as d:
        for name in ("LICENSE_test.go", "NOTICE", "license.md", "license.txt"):
            with open(os.path.join(d, name), "w", encoding="utf-8") as fh:
                fh.write("x")
        os.mkdir(os.path.join(d, "LICENSES"))
        assert mod.license_file(d) == os.path.join(d, "license.md")
        os.remove(os.path.join(d, "license.md"))
        assert mod.license_file(d) == os.path.join(d, "license.txt")
        os.remove(os.path.join(d, "license.txt"))
        assert mod.license_file(d) is None


if __name__ == "__main__":
    test_sbom_lf()
    test_sbom_ignores_ambient_goflags()
    test_sbom_missing_go_sum_fails()
    test_classify_mpl()
    test_license_file_pick()
    print("ok")
