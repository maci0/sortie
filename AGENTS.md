# sortie

This Go CLI runs profiles on borrowed machines via Grok or Antigravity cloud VMs, an external `sortie-provider-<NAME>` executable on `PATH`, or SSH. Profiles include gauntlet, shell, k0s, nomad, bench, geekbench, blender, ghrunner, paseo, docker, buildkit, devcontainer, code-server, jupyter, ollama, playwright, postgres, ray, redis, vllm and custom scripts. See the [profile reference](docs/profiles/README.md), [architecture](docs/project/architecture.md), [provenance](docs/provenance.md) and [setup and PR gate](CONTRIBUTING.md). `CLAUDE.md` symlinks here. Edit `AGENTS.md` only.

## Gates

Run `make check` before each push. The gate requires `shellcheck`, `python3` ≥3.10 and `git` and names each missing tool. It runs:

- `gofmt -s -l cmd internal`, host vet, `go fix -diff` and `go mod tidy -diff`.
- ShellCheck with `--norc -S style` and the Makefile’s `--enable` list on `internal/remote/*.sh` and `scripts/*.sh`. Only `scripts/*.sh` gets the extra `check-unassigned-uppercase,require-double-brackets` pass. Workflow-shell (`scripts/check_workflow_shell.py`) checks `.github/workflows/*.yml` `run:` blocks and asserts its flags match the Makefile.
- Python compilation, tests with `TMPDIR` outside the tree, and `scripts/check_test_collection.py`. Every declared Test/Fuzz/Benchmark/Example must appear in a gated linux/darwin/windows build’s collected set or have a reasoned `ALLOWLIST` entry. `check_test_collection_test.py` tests the guard.
- The SBOM LF test, `scripts/makefile_pins_test.py` and `scripts/check_changelog.py` on the latest `## X.Y.Z`.

After GOOS-specific edits, run `make cross` (vet, fix-diff and build for release targets and windows/amd64). Nightly CI runs `make race` (C compiler) and `make vuln` (network). `make release` also runs race. Skipping both on push avoids roughly tripling the cost. Prompt-review rechecks these gates and the release contract below against the Makefile, `release.yml` and `update` code.

- Single test: `make test-one PKG=./internal/ntfy RUN=TestWaitAddress`.
- `internal/remote/*.sh` edits need no rebuild step: `//go:embed` (`internal/remote/remote.go`) picks them up on any build/test.

## Rules

Fix failing code. Never weaken `make check`.

### Documentation

Touching any Markdown file, comment or docstring means reviewing the whole file against these rules:

- Fewest clear words with the same meaning, precision and intent. Cut redundancy, qualifiers and verbose phrasing. Merge overlapping statements only if meaning, scope and precedence stay intact.
- Keep every constraint, invariant, requirement, prohibition, exception, verification step, path, command, reference, status and decision. Add no assumptions, weaken no requirement, drop no actionable fact.
- Leave behavior, code and machine-read text unchanged: `//go:`, `// Output:`, `# shellcheck`, shebangs, strings, heredocs and Markdown code blocks. Rename a heading only with every link to its anchor.
- Never edit generated `docs/cli.md` (`make reference`), released `## X.Y.Z` CHANGELOG sections or existing `docs/provenance.md` rows (append-only); new rows follow these rules.

### Commands and profiles

Update help, README usage and schema in the same change as each new command or flag.

- In `internal/cli/cli.go`, give each top-level command one summary line in `usage`. Only per-command `fs.Usage` and `cmdUsage` describe flags.
- Use the `setUsage` FlagSet for `logs`, `wait`, `rm` and `update` (`internal/cli/cmds.go`, `internal/cli/update.go`) and for the `compose` subcommands that own flags. For hand-parsed `run` and `doctor` (no FlagSet) and flagless commands, and for commands registered with `addCommand` (such as `stats`), use `cmdUsage[cmd]` in `internal/cli/cli.go`.
- Route `help CMD` through `cmdUsage` or the `logs`/`wait`/`rm`/`update` switch for FlagSet owners.
- In `schemaCommands` (`internal/cli/schema.go`), include args, `output_fields` matching `-o json`, error kinds and effects. `TestSchemaEntries` and `TestJSONOutputMatchesSchema` check both directions. Register new error kinds in `errorKinds` (`internal/cli/output.go`).
- Add `profile_NAME.sh` or `.py` in `internal/remote`. `remote.Profiles` exposes them in `--profile` and `run --help`. Add a README Profiles row. Register keys whose absence causes script exit 2 in `profileEnvs` and argument rules in `profileArgs` (`internal/cli/profile.go`) to fail before provisioning.

### Secrets and remote commands

- Secrets (microagent config, deploy key, `--env-file`): SSH upload only (`install`, `internal/cli/run.go`; `launchProfile`, `internal/cli/profile.go`); never in a cloud prompt, sortie's argv, or a log line. GitHub token (`internal/github/github.go` `TokenCtx`: `GH_TOKEN`/`GITHUB_TOKEN`, else `gh`) only for `api.github.com` API calls; never sent to a machine, never on release downloads (no `Authorization` header, so it cannot follow a redirect off-host). SSH private key: never leaves the machine; a cloud backend authorizes the public half derived via `vm.FileKeyPubAndErr` (never the sibling `.pub`), an external provider receives `vm.UsablePubKey` (that half, else the first ssh-agent key's that is no certificate).
- Remote commands run in the user's login shell (bash/zsh): quote values it expands (leading `=`) with `remote.Quote`/`remote.Path` (`internal/remote/remote.go`), e.g. `tmuxTarget` (`internal/cli/cli.go`).

## Releases

Changes land under `## Unreleased`, which the release commit renames to `## X.Y.Z` on main first, then tag `vX.Y.Z` (exact semver, no suffix; workflow strips `v` for `make release VERSION` and `## X.Y.Z` lookup; section non-empty, one section per version). `.github/workflows/release.yml` fails without it, runs `make release`, publishes `sortie_X.Y.Z_<os>_<arch>`, `checksums.txt`, `LICENSE`, `THIRD-PARTY-LICENSES.txt`, `sortie_X.Y.Z.cdx.json` (both from `scripts/make-sbom.py`: union of `go list -deps` over release targets + `go.sum` hashes), plus SLSA provenance for every asset (slsa-framework generator); `update` verifies checksums, not provenance. First two names are what `update` expects (`internal/github/github.go` `Self`).
