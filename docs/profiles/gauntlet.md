# Gauntlet review

![Prepare a remote checkout over SSH, run Gauntlet in tmux, then fetch changes with sortie pull.](../assets/diagrams/profiles-gauntlet.svg)

From a clean, pushed GitHub branch, run:

```sh
sortie doctor --profile=gauntlet
sortie run --keep -d --name review gauntlet review -r project
```

Sortie checks out your branch, sets the checkout’s `user.name` and `user.email` from the host repository, and uploads the microagent config, deploy key and any env file (`--env-file`, `-e NAME`) over SSH. On a cloud VM, `run.sh` first installs the toolchains the repository pins (`internal/remote/toolchains.sh`): the repository's own `.sortie/install.sh` if it has one, else Go, uv, Node, bun, rustup and shellcheck as its files call for. On Grok the same script is the environment's install command, so Builds bake the tools in. The cloud agent installs nothing. Gauntlet runs in tmux with the arguments after `gauntlet` and the env file's `NAME=VALUE` lines (such as `OTEL_EXPORTER_OTLP_ENDPOINT`) in its environment. The GitHub token stays on the host for GitHub API calls. [Local setup](../../README.md#install)

Go has the version of `go.work` or `go.mod`, or is the newest where they name only a language version. `.nvmrc` or `.node-version` pins Node and `.bun-version` pins bun: a version, a range such as `22` or `^1.2.3`, or `latest`, for Node also an LTS line such as `lts/*` or `lts/jod`, for bun also `canary`. A present tool that meets the pin is kept. uv is the newest release that meets `required-version` in `uv.toml` or `pyproject.toml`.

On every machine, a `minimum_zig_version` in `build.zig.zon` gets the lowest Zig release of its minor line that meets it, `0.14.1` for `0.14.1` and `0.15.1` for `0.15.0`, or the current development build while that line has no release. It comes before the machine's own Zig on `PATH`. A project that needs a newer Zig must raise the minimum.

Use the printed session ID with `sortie logs ID` and `sortie wait ID`. With `--keep`, the cloud VM stays available for `sortie pull ID` to fetch commits and uncommitted work. Inspect the fetched refs before removing the session with `sortie rm ID`.

## Collect a review

```sh
sortie logs --tail 30 --follow=false review
sortie wait review
sortie pull review
sortie rm --dry-run review
```

Inspect the fetched branches and the optional `wip` ref under `refs/remotes/sortie-ID/` using the numeric session ID. Remove the session only after confirming the work is safe. Start another run for a new review. Gauntlet cannot use `--image` or `--workdir`. For trace correlation, see [worker telemetry](../fleet/README.md#telemetry).
