# Contributing

## Prerequisites

- Go: `go.mod` is the sole version pin (CI reads via `go-version-file`).
- `shellcheck` on `PATH` (`apt`/`brew install shellcheck`); `make check` names if missing.
- `git` (tests shell out to it).
- macOS: GNU `mv` (`brew install coreutils`) for loopback copy test.
- `python3` ≥3.10 on `PATH` for `make check` (workflow-shell, test-collection, SBOM LF, makefile-pins, changelog, timings), `make release` (`scripts/make-sbom.py`, stdlib-only: CycloneDX SBOM + `THIRD-PARTY-LICENSES.txt`), and `make test`/`race`/`cross` timing summaries (each names if missing).
- C compiler for `make race` (nightly CI + `make release`, not `make check`; releases stay `CGO_ENABLED=0`).

Unit tests need no external services, codegen, or network.

Hosts: Linux/macOS (amd64/arm64) (README Install). Workers (`~/.sortie/<id>/`, `setup.sh`): Linux x86_64 only (fetches linux/amd64 gauntlet/microagent/Zig assets, rejects others). Windows: CI cross-compile/vet only (`make cross`); no local/terminal/SSH-agent support claimed.

## Build and test

```sh
make help          # list every target
make build         # binary to .scratch/sortie
make test          # all tests (TMPDIR outside the tree, see TEST_TMP in the Makefile)
make check         # full gate CI runs on this host: gofmt -s, vet, go fix -diff, go mod tidy, shellcheck, workflow-shell, py-compile, tests, test-collection, SBOM LF + makefile-pins + changelog self-check (PYTHONWARNINGS=error)
make race          # tests under the race detector (needs a C compiler; nightly CI + `make release`, not in `make check`)
make cross         # vet+fix-diff+build the CI cross matrix (release targets + windows/amd64); `make check` alone vets only the host GOOS
make fmt           # gofmt -s -w cmd internal
```

Single package/test:

```sh
make test-one PKG=./internal/ntfy RUN=TestWaitAddress
make test-one PKG=./internal/cli
go test ./internal/vm/ -run TestKnownHostsAlgorithms -v   # bare form: no hermetic flags, no TMPDIR pin
TMPDIR=/tmp/sortie-test-tmp go test ./internal/vm/ -run TestKnownHostsAlgorithms -v   # …with TMPDIR outside the tree, like make
```

Bare `go test` works on Linux/macOS, but is **not** equivalent to `make test-one`/`make race`: omits tailcat `ts_omit_*` tags, `-mod=readonly`, pinned proxy/sumdb, `-count=1` (cached passes hide failures/races), and reads `~/.gitconfig` (`commit.gpgSign`/`init.templateDir` break tests) and `http_proxy` (unless `no_proxy` includes `127.0.0.1`). Use `make test-one` (or `make race` after concurrent edits) to match CI; `make test-one`/`test`/`race` pass `-count=1`.

`make test-one` requires `PKG` (omitting fails; use `make test` for all). Optional `RUN` regexp fails if matching no test.

## Before a pull request

`make check` runs `scripts/check_test_collection.py` (compiles linux/darwin/windows test binaries; every declared Test/Fuzz/Benchmark/Example must appear in `go tool nm` or reasoned allowlist).

Run `make check` (host) + `make cross` (GOOS edits) to match `.github/workflows/ci.yml` (except other OS tests). Nightly main CI adds `make race` (logs wall time/skips to `.scratch/race-output.txt`, uploaded alongside `make check` `test-output-<os>-<sha>`) and `make vuln` (pinned `govulncheck` from `go.mod`, reachable-CVE scan). Agent rules live only in [AGENTS.md](AGENTS.md).

## Layout

See [docs/project/architecture.md](docs/project/architecture.md) (packages, adding a backend).
