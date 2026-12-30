# Custom script

![Upload the script and environment over SSH, run it in tmux with arguments, and capture output and exit code.](../assets/diagrams/profiles-custom.svg)

Shebang must match worker interpreter:

```sh
cat > report.sh <<'SCRIPT'
#!/bin/sh
printf 'Host %s, job %s\n' "$(hostname)" "$1"
SCRIPT
sortie run -d --keep --name report ./report.sh nightly
sortie wait report
sortie logs --follow=false report
```

Uploaded via SSH, runs in session dir (tmux), forwards trailing args verbatim. `sortie logs ID` streams stdout/stderr; `sortie wait ID` returns the exit status once all stdout/stderr holders exit (redirect background procs meant to outlive script).

Env: `--env-file=PATH` (literal `NAME=VALUE`), `-e NAME` (launcher env). Script and env files must each be regular, `≤1 MiB`, no final symlink. `--image=REF`: Docker `--privileged --network host`, session dir mounted (needs interpreter in image + worker Docker).

## Name a script

`sortie ls` shows `sortie run` scripts as `custom`. Compose requires `profile_name` (shown by `ls`; launch/validate reject unnamed):

```yaml
services:
  worker:
    profile: ./scripts/brute.sh
    profile_name: brute
```

Session-name rules, no built-in collision, persists on sessions. `ps`/`logs`/`wait`/`down` accept older unnamed manifests. `sortie ls -f profile=brute` filters name; `profile=custom` matches all; `sortie session export` records `custom`.

## Collect files

Relative `artifacts/` works with default workdir (new local dest):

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

Verify before `sortie rm facts`. Custom `--workdir` must still write to session `artifacts/` for `artifacts` cmds (else `sortie cp`). [Transfers](../fleet/README.md#transfers-and-cleanup)
