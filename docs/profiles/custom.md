# Custom script

![Upload the script and environment over SSH, execute it in tmux with arguments, and capture output and exit code.](../assets/diagrams/profiles-custom.svg)

Use a shebang naming an interpreter installed on the worker:

```sh
cat > report.sh <<'SCRIPT'
#!/bin/sh
printf 'Host %s, job %s\n' "$(hostname)" "$1"
SCRIPT
sortie run -d --keep --name report ./report.sh nightly
sortie wait report
sortie logs --follow=false report
```

Sortie uploads the script over SSH and runs it from the session dir in tmux, forwarding trailing args verbatim. `sortie logs ID` streams stdout/stderr; `sortie wait ID` returns the exit status once every process holding stdout/stderr exits (redirect output of background processes meant to outlive the script).

Pass env vars via `--env-file=PATH` (literal `NAME=VALUE`) or `-e NAME` (from launcher env); each input file must be regular, ≤1 MiB, with no final symlink. `--image=REF` runs the script inside Docker with the session dir mounted, `--privileged`, and `--network host`.

## Name a script

`sortie ls` shows `sortie run` scripts as `custom`. Compose services require `profile_name` (shown by `ls`); launch/validation commands refuse scripts without it:

```yaml
services:
  worker:
    profile: ./scripts/brute.sh
    profile_name: brute
```

Follows session-name rules, cannot collide with built-in profile names, and persists on launched sessions. `ps`, `logs`, `wait`, and `down` still accept unnamed manifests for older sessions. `sortie ls -f profile=brute` matches that name; `profile=custom` matches all scripts. `sortie session export` records `custom`.

## Collect files

Relative `artifacts/` works with the default session workdir (choose a new local destination):

```sh
cat > collect.sh <<'SCRIPT'
#!/bin/sh
set -eu
mkdir -p artifacts
uname -a > artifacts/host.txt
SCRIPT
sortie run -d --keep --name facts ./collect.sh
sortie wait facts
sortie artifacts ls facts
sortie artifacts pull facts ./host-results
```

Verify local files before `sortie rm facts`. With custom `--workdir`, scripts must still write to the session's `artifacts/` dir for `artifacts` commands (use `sortie cp` otherwise). `--image` requires the interpreter inside the image and a worker Docker daemon. [Transfer requirements](../fleet/README.md#transfers-and-cleanup)
