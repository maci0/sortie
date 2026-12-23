# Contributing

## Prerequisites

- `go.mod` is the sole Go version pin. CI reads it via `go-version-file`.
- `shellcheck` on PATH (`apt install shellcheck`, `brew install shellcheck`); `make check` names it if missing.
- `git` (tests shell out to it).
- macOS needs GNU `mv` (`brew install coreutils`) for the loopback copy test.
- `python3` 3.10+ on PATH for `make check` (workflow-shell, test-collection, SBOM LF, makefile-pins, changelog, per-step timings), `make release` (`scripts/make-sbom.py`, stdlib only, emits the CycloneDX SBOM and `THIRD-PARTY-LICENSES.txt`) and the timing summary of `make test`/`make race`/`make cross`. Each target names it if missing.
- A C compiler for `make race` (nightly CI and `make release`, not per-push `make check`; the shipped binary stays `CGO_ENABLED=0`).

Unit tests need no other services, code generation or network access.

CI and releases support Linux and macOS on amd64 and arm64 as local hosts (README Install). Remote machines (`~/.sortie/<id>/`, `setup.sh`) require Linux x86_64: setup fetches linux/amd64 gauntlet/microagent/Zig assets and rejects other platforms. CI cross-compiles and vets Windows (`make cross`) without claiming local support or terminal/SSH-agent semantics.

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

The bare `go test` form works on Linux/macOS (default `TMPDIR` is already outside the tree) but is **not** equivalent to `make test-one`: it builds without the tailcat `ts_omit_*` tags, `-mod=readonly` and the pinned proxy/sumdb, reads your own `~/.gitconfig` (`commit.gpgSign` or a hook from `init.templateDir` fails tests) and `http_proxy` (unless `no_proxy` has `127.0.0.1`), and reuses cached results (no `-count=1`), so a bare pass can fail in CI and vice versa. Use `make test-one` when a result must match CI. It, `make test` and `make race` pass `-count=1`, so a cached pass cannot hide a failure or race between runs.

`PKG` is required: without it `make test-one` fails with guidance instead of running the whole suite (use `make test`). `RUN` is a Go test regexp; omit it for the whole package. A `RUN` matching no test fails the target instead of passing with nothing run; check the name.

## Before a pull request

`make check` also runs `scripts/check_test_collection.py`. A test behind a build tag that no gate builds runs nowhere yet passes every binary, so the guard compiles each test binary for linux/darwin/windows and requires every declared Test/Fuzz/Benchmark/Example to appear in a collected set (`go tool nm`) or have a reasoned allowlist entry there.

Run `make check` (this host), plus `make cross` if you touched GOOS-specific code. Together they reproduce `.github/workflows/ci.yml` (`make check` on Linux/macOS and the cross vet/build job), except for the other operating system's tests. The nightly schedule job on main also runs `make race` (prints its wall time and any skips and keeps `.scratch/race-output.txt`, which CI uploads per run along with `test-output-<os>-<sha>` from each `make check` leg) and `make vuln` (pinned govulncheck from go.mod, reachable-CVE scan of the compiled set). After changing concurrent code, run `make race`, not a bare `go test -race …`: that lacks the Makefile's CI pins (tailcat build tags, `-mod=readonly`, proxy/sumdb, `TMPDIR`), so its result can differ from CI either way. Agent rules (flag/command doc rule, embedded-script rebuild, release sequence) live only in [AGENTS.md](AGENTS.md); keep them there.

## Layout

See [docs/project/architecture.md](docs/project/architecture.md) for packages and how to add a backend.
