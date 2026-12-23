#!/usr/bin/env python3
"""Emit a CycloneDX SBOM (JSON) and THIRD-PARTY-LICENSES.txt for the modules compiled into sortie.

Stdlib only. Union `go list -deps` across PLATFORMS. A host-only list
misses darwin-only modules and assigns linux-only ones to every binary.
Decode verified SHA-256 hashes from go.sum h1: entries. For both outputs,
license_file selects each module's LICENSE/LICENCE/COPYING file.
No network, no timestamp: identical go.mod/go.sum yield identical bytes.
Usage: make-sbom.py <output.json> <licenses.txt> <version>
"""

import base64
from concurrent.futures import ThreadPoolExecutor
import json
import os
import re
import subprocess
import sys
import uuid

MAIN = "github.com/maci0/sortie"

# Release targets (`make release`); the SBOM covers every shipped binary.
PLATFORMS = (
    ("linux", "amd64"),
    ("linux", "arm64"),
    ("darwin", "amd64"),
    ("darwin", "arm64"),
)

# (pattern, SPDX id), checked in order; AGPL before GPL, LGPL before GPL. MPL-2.0
# comes first: its text names all three as secondary licenses.
LICENSE_RULES = [
    (r"Mozilla Public License|MPL-2\.0", "MPL-2.0"),
    (r"AGPL|Affero General Public", "AGPL-3.0-or-later"),
    (r"LGPL|Lesser General Public", "LGPL-3.0-or-later"),
    (r"GPL|General Public License", "GPL-3.0-or-later"),
    (r"Apache License|Apache-2\.0|Licensed under the Apache", "Apache-2.0"),
    (r"Redistribution and use in source and binary forms.*?Neither the name", "BSD-3-Clause"),
    (r"Redistribution and use in source and binary forms", "BSD-2-Clause"),
    (r"ISC License|Permission to use, copy, modify", "ISC"),
    (r"MIT License|Permission is hereby granted, free of charge", "MIT"),
    (r"Boost Software License", "BSL-1.0"),
]


def classify(text: str) -> "str | None":
    head = text[:8192]
    for pat, spdx in LICENSE_RULES:
        if re.search(pat, head, re.S):
            return spdx
    return None


LICENSES_HEADER = (
    b"Third-party licenses for modules compiled into sortie.\n"
    b"Each module is under its own license below; this project is under\n"
    b"the license in the accompanying asset LICENSE (GNU AGPL v3).\n"
    b"\n"
)


def license_file(mod_dir: str) -> "str | None":
    """First regular file, by sorted name, named LICENSE*/LICENCE*/COPYING*
    in any case, excluding *.go (LICENSE_test.go); NOTICE alone is none."""
    for name in sorted(os.listdir(mod_dir)):
        low = name.lower()
        if not low.startswith(("license", "licence", "copying")) or low.endswith(".go"):
            continue
        path = os.path.join(mod_dir, name)
        if os.path.isfile(path):
            return path
    return None


def go_sum_hashes() -> "dict[tuple[str, str], str]":
    hashes = {}
    # A missing or unreadable go.sum fails the release, never a hashless SBOM.
    with open("go.sum", encoding="utf-8") as fh:
        for line in fh:
            parts = line.split()
            if len(parts) != 3 or not parts[2].startswith("h1:"):
                continue
            mod, ver, h1 = parts
            if ver.endswith("/go.mod"):
                continue
            try:
                digest = base64.b64decode(h1[3:]).hex()
            except Exception:
                continue
            if len(digest) == 64:
                hashes[(mod, ver)] = digest
    return hashes


def compiled_modules() -> "dict[str, tuple[str, str]]":
    # GOOS/GOARCH pinned per PLATFORMS entry so the ambient target cannot
    # narrow the inventory; a foreign target still resolves Module.Dir from
    # the shared module cache. GOFLAGS is rebuilt, not inherited, so ambient
    # flags cannot claim modules the binary omits (tailscale.com/client/web,
    # web-client-prebuilt) or drop ones it ships: keep only a supplied
    # -tags= (the Makefile exports the shipped set; none means no tags) and
    # pin -mod=readonly. GOWORK/GOENV off so a stray workspace or
    # `go env -w` cannot add/replace modules.
    tags = ""
    m = re.search(r"(?:^|\s)-tags=([^\s]+)", os.environ.get("GOFLAGS", ""))
    if m:
        tags = " -tags=" + m.group(1)

    def list_one(goos: str, goarch: str) -> str:
        env = dict(
            os.environ,
            GOOS=goos,
            GOARCH=goarch,
            GOFLAGS="-mod=readonly" + tags,
            GOWORK="off",
            GOENV="off",
        )
        return subprocess.run(
            ["go", "list", "-deps", "-f",
             "{{if .Module}}{{.Module.Path}}|{{.Module.Version}}|{{.Module.Dir}}{{end}}",
             "./cmd/sortie"],
            capture_output=True, text=True, encoding="utf-8", check=True, env=env,
        ).stdout

    # One `go list -deps` per target, concurrently (each pins its own env and
    # reads the shared module cache); the results merge in PLATFORMS order so
    # the inventory does not depend on which target finished first.
    with ThreadPoolExecutor(max_workers=len(PLATFORMS)) as ex:
        outs = list(ex.map(lambda p: list_one(*p), PLATFORMS))
    mods = {}
    for out in outs:
        for line in out.splitlines():
            parts = line.split("|", 2)
            if len(parts) != 3 or parts[0] == MAIN:
                continue
            mods.setdefault(parts[0], (parts[1], parts[2]))
    return mods


def main() -> int:
    if len(sys.argv) != 4:
        print("usage: make-sbom.py <output.json> <licenses.txt> <version>", file=sys.stderr)
        return 2
    out_path, licenses_path, version = sys.argv[1], sys.argv[2], sys.argv[3]
    hashes = go_sum_hashes()
    components = []
    purls: list[str] = []
    texts = [LICENSES_HEADER]
    for path, (ver, mod_dir) in sorted(compiled_modules().items()):
        lic_path = license_file(mod_dir)
        if lic_path is None:
            print("make-sbom: %s %s: no license file in %s" % (path, ver, mod_dir), file=sys.stderr)
            return 1
        with open(lic_path, "rb") as fh:
            text = fh.read()
        texts.append(b"=== %s %s ===\n%s\n\n" % (path.encode(), ver.encode(), text))
        spdx = classify(text.decode("utf-8", errors="replace"))
        lic = ({"id": spdx} if spdx else {"name": "NOASSERTION"})
        purl = "pkg:golang/%s@%s" % (path, ver)
        purls.append(purl)
        comp = {
            "type": "library",
            "bom-ref": purl,
            "name": path,
            "version": ver,
            "purl": purl,
            "licenses": [{"license": lic}],
        }
        digest = hashes.get((path, ver))
        if digest:
            comp["hashes"] = [{"alg": "SHA-256", "content": digest}]
        # Every compiled module needs a classified license and a go.sum
        # hash, else the release fails rather than ship an unusable inventory.
        if spdx is None or digest is None:
            print(
                "make-sbom: %s %s: %s"
                % (
                    path,
                    ver,
                    "no license classified"
                    if spdx is None
                    else "no go.sum hash",
                ),
                file=sys.stderr,
            )
            return 1
        components.append(comp)
    root_ref = "pkg:golang/%s@v%s" % (MAIN, version)
    payload = {
        "bomFormat": "CycloneDX",
        "specVersion": "1.6",
        "serialNumber": "urn:uuid:" + str(uuid.uuid5(
            uuid.NAMESPACE_URL, MAIN + "@" + version + ":" + ",".join(purls))),
        "version": 1,
        "metadata": {"component": {
            "type": "application", "bom-ref": root_ref, "name": MAIN, "version": version,
        }},
        "components": components,
        "dependencies": [{
            "ref": root_ref,
            "dependsOn": sorted(purls),
        }],
    }
    with open(out_path, "w", encoding="utf-8", newline="\n") as fh:
        json.dump(payload, fh, indent=2, sort_keys=True)
        fh.write("\n")
    with open(licenses_path, "wb") as fh:
        fh.write(b"".join(texts))
    return 0


if __name__ == "__main__":
    sys.exit(main())
