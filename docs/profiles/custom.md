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

Sortie uploads the script over SSH and runs it from the session directory in tmux. Arguments after the script path reach the script as separate arguments. `sortie logs ID` shows stdout and stderr. `sortie wait ID` returns the script's exit status, recorded once every process holding the script's output has ended. Redirect the output of a background process that should outlive the script.

Pass environment variables with `--env-file=PATH` using literal `NAME=VALUE` lines, or with `-e NAME` to copy `NAME` from your environment. Each input file must be regular, at most 1 MiB, with no final symlink. Use `--image=REF` to run the script in a Docker container with the session directory mounted, privileged mode and host networking.

## Name a script

`sortie ls` shows the profile of a script started with `sortie run` as `custom`. A Compose service names its script with `profile_name`, which `ls` shows instead. Commands that launch or check a manifest refuse a script without one:

```yaml
services:
  worker:
    profile: ./scripts/brute.sh
    profile_name: brute
```

The name follows the rules of session names and cannot be that of a built-in profile. It is recorded at launch, so running sessions keep theirs. `ps`, `logs`, `wait` and `down` accept a manifest without a name, so sessions that an older Sortie started from it can still be collected and removed. `sortie ls -f profile=brute` selects by it, and `profile=custom` still matches every script. `sortie session export` records `custom`.

## Collect files

A relative `artifacts/` directory works with the default session working directory. Choose a new local output directory.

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

Verify the local files before `sortie rm facts`. If you change `--workdir`, the script must still write to the session’s artifact directory for this command to find it. Use `sortie cp` for other paths. Docker needs the interpreter inside the image and an available daemon on the worker. [Transfer requirements](../fleet/README.md#transfers-and-cleanup)
