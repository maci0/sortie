# sortie

Go CLI running profiles on Grok/Antigravity cloud VMs, `sortie-provider-<NAME>` on `PATH`, or SSH. Profiles: gauntlet, shell, k0s, nomad, bench, geekbench, blender, ghrunner, paseo, docker, gust, buildkit, devcontainer, code-server, jupyter, ollama, playwright, postgres, ray, redis, relay, vllm, custom scripts. See [profiles](docs/profiles/README.md), [architecture](docs/project/architecture.md), [provenance](docs/provenance.md), [contributing](CONTRIBUTING.md). `CLAUDE.md` symlinks here — edit `AGENTS.md` only.

## Gates

Run `make check` before push (needs `shellcheck`, `python3` ≥3.10, `git`; names missing tools):
- `gofmt -s -l cmd internal`, host vet, `go fix -diff`, `go mod tidy -diff`.
- ShellCheck (`--norc -S style` + Makefile `--enable`) on `internal/remote/*.sh` and `scripts/*.sh` (latter adds `check-unassigned-uppercase,require-double-brackets`); `scripts/check_workflow_shell.py` checks `.github/workflows/*.yml` `run:` blocks + Makefile flag parity.
- Python compile, tests (`TMPDIR` outside tree), `scripts/check_test_collection.py` (every Test/Fuzz/Benchmark/Example in gated linux/darwin/windows build or reasoned `ALLOWLIST`; tested by `check_test_collection_test.py`).
- SBOM LF test, `scripts/makefile_pins_test.py`, `scripts/check_changelog.py` (latest `## X.Y.Z`).

GOOS edits: run `make cross` (vet/fix-diff/build release targets + windows/amd64). Nightly CI: `make race` (C compiler), `make vuln` (network); `make release` runs race (skipped on push, ~3× cost). Prompt-review rechecks gates + release contract against Makefile, `release.yml`, `update`.

- Single test: `make test-one PKG=./internal/ntfy RUN=TestWaitAddress`.
- `internal/remote/*.sh` needs no rebuild (`//go:embed`, `internal/remote/remote.go`).

## Rules

Fix failing code. Never weaken `make check`.

### Documentation

Before completing any task adding/modifying Markdown, comments, or docstrings, check affected content + relevant dependencies (no unrelated repo-wide reviews):
- Minimize wording while preserving exact meaning, intent, precision, normative distinctions (MUST/SHOULD/MAY). Cut redundancy/filler/verbose phrasing without altering scope, applicability, or precedence.
- Keep every constraint, invariant, requirement, prohibition, exception, condition, ordering, dependency, verification step, path, command, reference, status, decision. Prioritize accuracy/completeness/clarity over brevity; leave unchanged if concise or semantic equivalence is uncertain.
- Leave code and tooling-sensitive text unchanged: `//go:`, `// Output:`, `# shellcheck`, shebangs, strings, heredocs, Markdown code blocks. Rename headings only with every anchor link.
- Never edit generated `docs/cli.md` (`make reference`), released `## X.Y.Z` CHANGELOG sections, or existing `docs/provenance.md` rows (append-only; new rows follow these rules).

### Commands and profiles

Update help, README usage, and schema with each new command/flag:
- `internal/cli/cli.go`: one summary line/top-level command in `usage`; flags only in per-command `fs.Usage` or `cmdUsage`.
- FlagSet owners (`logs`, `wait`, `rm`, `update` in `internal/cli/cmds.go`, `internal/cli/update.go`, flag-owning `compose` subcommands): `setUsage`. Hand-parsed `run`/`doctor`, flagless, `addCommand` (e.g. `stats`): `cmdUsage[cmd]` (`internal/cli/cli.go`). Route `help CMD` via `cmdUsage` or FlagSet switch.
- `schemaCommands` (`internal/cli/schema.go`): args, `output_fields` matching `-o json`, error kinds, effects (`TestSchemaEntries`, `TestJSONOutputMatchesSchema`). Register new error kinds in `errorKinds` (`internal/cli/output.go`).
- New profiles: `profile_NAME.sh`/`.py` in `internal/remote` (`remote.Profiles` exposes in `--profile`/`run --help`), README Profiles row, update `site/index.html` count (`TestSiteNumbersMatchTheCLI`), register exit-2 required env keys in `profileEnvs` + arg rules in `profileArgs` (`internal/cli/profile.go`) so they fail before provisioning.

### Secrets and remote commands

- Secrets (microagent config, deploy key, `--env-file`): SSH upload only (`install`, `internal/cli/run.go`; `launchProfile`, `internal/cli/profile.go`); never in cloud prompts, argv, or logs. GitHub token (`internal/github/github.go` `TokenCtx`: `GH_TOKEN`/`GITHUB_TOKEN`, else `gh`): `api.github.com` API only; never sent to machines or release downloads (no `Authorization` header, blocking off-host redirect leaks). SSH private keys stay local: cloud backends authorize public half via `vm.FileKeyPubAndErr` (never sibling `.pub`); external providers receive `vm.UsablePubKey` (that half, else first non-cert ssh-agent key).
- Remote commands run in login shell (bash/zsh): quote expanded values (e.g. leading `=`) with `remote.Quote`/`remote.Path` (`internal/remote/remote.go`), e.g. `tmuxTarget` (`internal/cli/cli.go`).

### Grok protobuf checks

Regularly check Grok CLI protobufs (and after `grok` CLI updates or before changing undocumented Grok RPCs): [Checking for changes](docs/labs/grok-protobuf-api.md#checking-for-changes).

## Releases

Land changes under `## Unreleased`; release commit renames to `## X.Y.Z` on main first, then tags `vX.Y.Z` (exact semver, no suffix; workflow strips `v` for `make release VERSION` and `## X.Y.Z` lookup; non-empty, unique). `.github/workflows/release.yml` fails without it, runs `make release`, publishes `sortie_X.Y.Z_<os>_<arch>`, `checksums.txt` (both expected by `update`, `internal/github/github.go` `Self`), `LICENSE`, `THIRD-PARTY-LICENSES.txt`, `sortie_X.Y.Z.cdx.json` (last two via `scripts/make-sbom.py`: union of `go list -deps` across release targets + `go.sum` hashes), and per-asset SLSA provenance (`slsa-framework`; `update` checks checksums, not provenance).
