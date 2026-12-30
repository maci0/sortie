# Gauntlet review

![Prepare a remote checkout over SSH, run Gauntlet in tmux, then fetch changes with sortie pull.](../assets/diagrams/profiles-gauntlet.svg)

Clean, pushed GitHub branch:

```sh
sortie doctor --profile=gauntlet
sortie run --keep -d --name review gauntlet review -r project
```

Checks out branch, copies host `user.name`/`user.email`, uploads microagent cfg, deploy key, env (`--env-file`, `-e NAME`) via SSH. Cloud VMs: `run.sh` installs pinned toolchains (`internal/remote/toolchains.sh`): `.sortie/install.sh` if present, else Go/uv/Node/bun/rustup/shellcheck per repo (Grok runs same as env `install` for Builds snapshots; cloud agent installs nothing). Runs in tmux w/ trailing args + env (e.g. `OTEL_EXPORTER_OTLP_ENDPOINT`); GitHub token stays on host for API. [Install](../../README.md#install)

Pins: Go (`go.work`/`go.mod`, newest if lang-version-only); Node (`.nvmrc`/`.node-version`: exact/range `22`/`^1.2.3`/`latest`/`lts/*`/`lts/jod`); bun (`.bun-version`: exact/range/`latest`/`canary`; matching Node/bun kept); uv (newest matching `required-version` in `uv.toml`/`pyproject.toml`). All hosts: `minimum_zig_version` (`build.zig.zon`) installs lowest Zig in minor line (`0.14.1`→`0.14.1`, `0.15.0`→`0.15.1`, or current dev if unreleased) ahead of system Zig on `PATH`; raise min for newer.

`sortie logs ID`, `sortie wait ID`. `--keep` retains cloud VMs for `sortie pull ID` (commits + uncommitted).

## Collect a review

```sh
sortie logs --tail 30 --follow=false review
sortie wait review
sortie pull review
sortie rm --dry-run review
```

Inspect branches + opt `wip` under `refs/remotes/sortie-ID/` (numeric ID) pre-`rm`. Fresh run/review. Rejects `--image`, `--workdir`. [Telemetry](../fleet/README.md#telemetry)
