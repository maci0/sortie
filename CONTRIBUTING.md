# Contributing

## Prerequisites

- `go.mod` is the sole Go version pin. CI reads it via `go-version-file`.
- `shellcheck` on PATH (`apt install shellcheck`, `brew install shellcheck`); `make check` names it if missing.
- `git` (tests shell out to it).
- macOS needs GNU `mv` (`brew install coreutils`) for the loopback copy test.
- `python3` 3.10+ on PATH for `make check` (workflow-shell, test-collection, SBOM LF, makefile-pins, changelog, step timings), `make release` (`scripts/make-sbom.py`, stdlib only: CycloneDX SBOM and `THIRD-PARTY-LICENSES.txt`) and `make test`/`make race`/`make cross` timing summaries. Each target names it if missing.
- C compiler for `make race` (nightly CI and `make release`, not per-push `make check`; shipped binaries stay `CGO_ENABLED=0`).

Unit tests need no external services, codegen or network.

CI and releases support Linux/macOS (amd64/arm64) as local hosts (README Install). Remote machines (`~/.sortie/<id>/`, `setup.sh`) require Linux x86_64: setup fetches linux/amd64 gauntlet/microagent/Zig assets and rejects other platforms. CI cross-compiles and vets Windows (`make cross`) without claiming local support or terminal/SSH-agent semantics.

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

Run one package or test while editing:

```sh
make test-one PKG=./internal/ntfy RUN=TestWaitAddress
make test-one PKG=./internal/cli
go test ./internal/vm/ -run TestKnownHostsAlgorithms -v   # bare form: no hermetic flags, no TMPDIR pin
TMPDIR=/tmp/sortie-test-tmp go test ./internal/vm/ -run TestKnownHostsAlgorithms -v   # …with TMPDIR outside the tree, like make
```

Bare `go test` works on Linux/macOS (default `TMPDIR` is already outside the tree) but is **not** equivalent to `make test-one`/`make race`: it omits tailcat `ts_omit_*` tags, `-mod=readonly`, pinned proxy/sumdb, and `-count=1` (so cached passes can hide failures or races), and reads your `~/.gitconfig` (`commit.gpgSign` or `init.templateDir` hooks fail tests) and `http_proxy` (unless `no_proxy` includes `127.0.0.1`). Use `make test-one` (or `make race` after concurrent edits) when results must match CI; `make test-one`, `make test`, and `make race` all pass `-count=1`.

`PKG` is required for `make test-one` (omitting it fails with guidance; use `make test` for the whole suite). `RUN` is an optional Go test regexp; a `RUN` matching no test fails instead of silently passing.

## Before a pull request

`make check` runs `scripts/check_test_collection.py`, compiling test binaries for linux/darwin/windows and requiring every declared Test/Fuzz/Benchmark/Example to appear in a collected set (`go tool nm`) or a reasoned allowlist entry (catching orphaned build-tagged tests).

Run `make check` (host), plus `make cross` for GOOS-specific edits; together they match `.github/workflows/ci.yml` (`make check` on Linux/macOS and cross vet/build) except the other OS's tests. Nightly CI on main also runs `make race` (logs wall time/skips to `.scratch/race-output.txt`, uploaded alongside each `make check` leg's `test-output-<os>-<sha>`) and `make vuln` (pinned govulncheck from `go.mod`, reachable-CVE scan). Agent rules (flag/command doc rule, embedded-script rebuild, release sequence) live only in [AGENTS.md](AGENTS.md).

## Layout

See [docs/project/architecture.md](docs/project/architecture.md) for packages and how to add a backend.
