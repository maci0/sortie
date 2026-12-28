# sortie

Go CLI running profiles on borrowed machines via Grok or Antigravity cloud VMs, external `sortie-provider-<NAME>` executables on `PATH`, or SSH. Profiles: gauntlet, shell, k0s, nomad, bench, geekbench, blender, ghrunner, paseo, docker, buildkit, devcontainer, code-server, jupyter, ollama, playwright, postgres, ray, redis, vllm, and custom scripts. See [profiles](docs/profiles/README.md), [architecture](docs/project/architecture.md), [provenance](docs/provenance.md), and [contributing](CONTRIBUTING.md). `CLAUDE.md` symlinks here — edit `AGENTS.md` only.

## Gates

Run `make check` before each push (requires `shellcheck`, `python3` ≥3.10, `git`; names missing tools). It runs:

- `gofmt -s -l cmd internal`, host vet, `go fix -diff`, `go mod tidy -diff`.
- ShellCheck (`--norc -S style` + Makefile `--enable` list) on `internal/remote/*.sh` and `scripts/*.sh`; `scripts/*.sh` also runs `check-unassigned-uppercase,require-double-brackets`. `scripts/check_workflow_shell.py` checks `.github/workflows/*.yml` `run:` blocks and verifies flag parity with the Makefile.
- Python compile, tests with `TMPDIR` outside the tree, and `scripts/check_test_collection.py` (every declared Test/Fuzz/Benchmark/Example must appear in a gated linux/darwin/windows build or have a reasoned `ALLOWLIST` entry; tested by `check_test_collection_test.py`).
- SBOM LF test, `scripts/makefile_pins_test.py`, and `scripts/check_changelog.py` on the latest `## X.Y.Z`.

After GOOS-specific edits, run `make cross` (vet, fix-diff, build for release targets + windows/amd64). Nightly CI runs `make race` (C compiler) and `make vuln` (network); `make release` also runs race (skipped on push to avoid ~3× cost). Prompt-review rechecks these gates and the release contract below against the Makefile, `release.yml`, and `update`.

- Single test: `make test-one PKG=./internal/ntfy RUN=TestWaitAddress`.
- `internal/remote/*.sh` edits need no rebuild step (`//go:embed` in `internal/remote/remote.go`).

## Rules

Fix failing code. Never weaken `make check`.

### Documentation

Before completing any task that adds or modifies Markdown, comments, or docstrings, evaluate the affected content and relevant dependencies (never triggering unrelated repository-wide reviews) against these rules:

- Minimize wording while preserving exact meaning, intent, precision, and normative distinctions (MUST/SHOULD/MAY). Cut redundancy, filler, unnecessary qualifiers, and verbose phrasing; consolidate overlaps without altering scope, applicability, or precedence.
- Keep every constraint, invariant, requirement, prohibition, exception, condition, ordering, dependency, verification step, path, command, reference, status, and decision. Prioritize semantic accuracy, completeness, and clarity over brevity; leave content unchanged if already concise or semantic equivalence is uncertain.
- Leave functional code and machine-read/tooling-sensitive text unchanged: `//go:`, `// Output:`, `# shellcheck`, shebangs, strings, heredocs, and Markdown code blocks. Rename headings only with every link to their anchor.
- Never edit generated `docs/cli.md` (`make reference`), released `## X.Y.Z` CHANGELOG sections, or existing `docs/provenance.md` rows (append-only; new rows follow these rules).

### Commands and profiles

Update help, README usage, and schema in the same change as each new command or flag:

- `internal/cli/cli.go`: one summary line per top-level command in `usage`; flags belong only in per-command `fs.Usage` or `cmdUsage`.
- FlagSet owners (`logs`, `wait`, `rm`, `update` in `internal/cli/cmds.go`, `internal/cli/update.go`, and flag-owning `compose` subcommands) use `setUsage`; hand-parsed `run`/`doctor`, flagless commands, and `addCommand` commands (e.g. `stats`) use `cmdUsage[cmd]` in `internal/cli/cli.go`. Route `help CMD` via `cmdUsage` or the FlagSet switch.
- `schemaCommands` (`internal/cli/schema.go`): include args, `output_fields` matching `-o json`, error kinds, and effects (`TestSchemaEntries`, `TestJSONOutputMatchesSchema`). Register new error kinds in `errorKinds` (`internal/cli/output.go`).
- New profiles: add `profile_NAME.sh`/`.py` in `internal/remote` (`remote.Profiles` exposes them in `--profile` and `run --help`), add a README Profiles row, update the count in `site/index.html` (`TestSiteNumbersMatchTheCLI`), and register exit-2 required env keys in `profileEnvs` and arg rules in `profileArgs` (`internal/cli/profile.go`) to fail before provisioning.

### Secrets and remote commands

- Secrets (microagent config, deploy key, `--env-file`): SSH upload only (`install`, `internal/cli/run.go`; `launchProfile`, `internal/cli/profile.go`); never in cloud prompts, sortie argv, or logs. GitHub token (`internal/github/github.go` `TokenCtx`: `GH_TOKEN`/`GITHUB_TOKEN`, else `gh`) only for `api.github.com` API calls; never sent to a machine or on release downloads (no `Authorization` header, blocking off-host redirect leaks). SSH private keys never leave the host: cloud backends authorize the public half derived via `vm.FileKeyPubAndErr` (never sibling `.pub`); external providers receive `vm.UsablePubKey` (that half, else first non-certificate ssh-agent key).
- Remote commands run in the user's login shell (bash/zsh): quote expanded values (e.g. leading `=`) with `remote.Quote`/`remote.Path` (`internal/remote/remote.go`), e.g. `tmuxTarget` (`internal/cli/cli.go`).

### Grok protobuf checks

Regularly check for Grok CLI protobuf changes (and after any `grok` CLI update or before changing undocumented Grok RPCs) by following [Checking for changes](docs/labs/grok-protobuf-api.md#checking-for-changes).

## Releases

Land changes under `## Unreleased`; the release commit renames it to `## X.Y.Z` on main first, then tags `vX.Y.Z` (exact semver, no suffix; workflow strips `v` for `make release VERSION` and `## X.Y.Z` lookup; non-empty, unique per version). `.github/workflows/release.yml` fails without it, runs `make release`, and publishes `sortie_X.Y.Z_<os>_<arch>`, `checksums.txt` (first two expected by `update`, `internal/github/github.go` `Self`), `LICENSE`, `THIRD-PARTY-LICENSES.txt`, `sortie_X.Y.Z.cdx.json` (last two from `scripts/make-sbom.py`: union of `go list -deps` across release targets + `go.sum` hashes), and SLSA provenance per asset (`slsa-framework` generator; `update` checks checksums, not provenance).
