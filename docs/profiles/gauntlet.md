# Gauntlet review

![Prepare a remote checkout over SSH, run Gauntlet in tmux, then fetch changes with sortie pull.](../assets/diagrams/profiles-gauntlet.svg)

From a clean, pushed GitHub branch, run:

```sh
sortie doctor --profile=gauntlet
sortie run --keep -d --name review gauntlet review -r project
```

Sortie checks out your branch, copies host repo `user.name`/`user.email`, and uploads microagent config, deploy key, and any env file (`--env-file`, `-e NAME`) over SSH. On cloud VMs, `run.sh` installs pinned toolchains (`internal/remote/toolchains.sh`): `.sortie/install.sh` if present, else Go, uv, Node, bun, rustup, and shellcheck as repo files require (on Grok, the same script runs as the environment's `install` command for Builds snapshots; the cloud agent installs nothing). Gauntlet runs in tmux with trailing args and env file lines (e.g. `OTEL_EXPORTER_OTLP_ENDPOINT`); the GitHub token stays on the host for API calls. [Local setup](../../README.md#install)

Pins: Go from `go.work`/`go.mod` (newest if language-version-only); Node from `.nvmrc`/`.node-version` and bun from `.bun-version` (exact, range like `22`/`^1.2.3`, `latest`, Node `lts/*`/`lts/jod`, bun `canary`; existing matching installs are kept); uv newest matching `required-version` in `uv.toml`/`pyproject.toml`.

On all machines, `minimum_zig_version` in `build.zig.zon` installs the lowest Zig release in its minor line meeting it (`0.14.1` for `0.14.1`, `0.15.1` for `0.15.0`, or current dev if unreleased) ahead of system Zig on `PATH`; raise the minimum if a newer Zig is needed.

Use `sortie logs ID` and `sortie wait ID`. `--keep` retains cloud VMs for `sortie pull ID` (commits + uncommitted work); inspect fetched refs before `sortie rm ID`.

## Collect a review

```sh
sortie logs --tail 30 --follow=false review
sortie wait review
sortie pull review
sortie rm --dry-run review
```

Inspect fetched branches and optional `wip` ref under `refs/remotes/sortie-ID/` (numeric ID) before removing. Launch a fresh run per review. Gauntlet rejects `--image` and `--workdir`. See [worker telemetry](../fleet/README.md#telemetry).
