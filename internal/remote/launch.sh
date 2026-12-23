#!/usr/bin/env bash
# Run script profiles (all except gauntlet and shell) after uploading vars, profile
# and optional env file to ~/.sortie/<id>. No args: start self in tmux session
# sortie-<id> and return (safe to rerun). In tmux ("run"), export the env file
# in a subshell or, with IMAGE set, pass it to docker run via --env-file.
# Append output to run.log, record exit status and release cloud VMs unless kept.
set -euo pipefail
# shellcheck source=/dev/null # vars is rendered per session by sortie
. "$(dirname "$0")/vars"

if [ "${1:-}" != run ]; then
  # A live tmux session or completed run confirms launch.
  if [ -e "$D/exit-code" ] || { command -v tmux >/dev/null && tmux has-session -t "=sortie-$ID" 2>/dev/null; }; then
    exit 0
  fi
  command -v tmux >/dev/null || { echo "missing on this machine: tmux" >&2; exit 1; }
  if [ -n "$IMAGE" ]; then
    command -v docker >/dev/null || { echo "missing on this machine: docker (needed for --image)" >&2; exit 1; }
  fi
  (umask 077; : >> "$D/run.log")
  if ! err=$(tmux new-session -d -s "sortie-$ID" -x 200 -y 50 "$D/launch.sh" run 2>&1); then
    tmux has-session -t "=sortie-$ID" 2>/dev/null || { echo "tmux could not start the session: $err" >&2; exit 1; }
  fi
  exit 0
fi

set +e
# Ctrl-C in the attached pane reaches every process there. This shell outlives the profile to record its
# status and release the VM, and tee the profile's last output. Both ignore it from the start (tee -i would
# not until it runs). The profile gets the default action back.
trap '' INT
# One-shot guard, as in run.sh: a replay must not start the profile twice.
if [ -e "$D/exit-code" ] || ! (set -o noclobber; : > "$D/running") 2>/dev/null; then
  exit 0
fi
# Synced like run.sh's claim: a VM crash must not roll it back while the profile's
# own side effects (a cluster join, /var/lib data) survive.
sync "$D/running" "$D" "$D/.." "$HOME" 2>/dev/null || sync ||
  echo "sortie: failed to sync the running marker in $D; a crash replay may re-run the profile" >&2
# The claim is ours alone (a second launch.sh exits in the guard above), so a run
# that cannot start releases it: a marker left by a run that never reached the
# profile, with no exit-code, would make every retry a silent no-op.
if ! cd "$D"; then
  rm -f "$D/running"
  exit 1
fi
# The env file is docker --env-file format: KEY=VALUE lines, no quoting, # comments. The launcher
# validated every key; values are taken verbatim and never put on argv, where secrets would show.
# Exported in the subshell only, after the command is fixed in the positional parameters (which no
# key can name), so a key such as D or ARGS cannot change what runs. The loop overwrites its own variable,
# hence a name no env file uses.
env_args=()
[ -r "$D/env" ] && env_args=(--env-file "$D/env")
if [ -n "$IMAGE" ]; then
  docker=(docker)
  docker info >/dev/null 2>&1 || docker=(sudo -n docker)
  # Privileged with host networking: cluster agents manage the host's interfaces and cgroups.
  docker+=(run)
  if [ -n "${PULL:-}" ]; then docker+=(--pull "$PULL"); fi
  (
    trap - INT
    exec "${docker[@]}" --rm --name "sortie-$ID" --privileged --network host \
      -v "$D:$D" -w "${WORKDIR:-$D}" "${env_args[@]}" "$IMAGE" "$D/profile" "${ARGS[@]}"
  ) 2>&1 | tee -a "$D/run.log"
else
  # sortie compares it to tell a profile.pid from before a reboot. Empty without /proc.
  cat /proc/sys/kernel/random/boot_id 2>/dev/null >| "$D/profile.boot"
  (
    trap - INT
    cd "${WORKDIR:-$D}" || exit 1
    set -- "$D/profile" "${ARGS[@]}"
    echo "$BASHPID" > "$D/profile.pid" # exec keeps the PID; rm signals it (see stopRunCmd)
    if [ -r "$D/env" ]; then
      while IFS= read -r _sortie_env || [ -n "$_sortie_env" ]; do
        case $_sortie_env in "" | "#"*) continue ;; *) ;; esac
        export "${_sortie_env%%=*}=${_sortie_env#*=}"
      done < "$D/env"
    fi
    exec "$@"
  ) 2>&1 | tee -a "$D/run.log"
fi
statuses=("${PIPESTATUS[@]}")
code=${statuses[0]}
if ((statuses[1] != 0)); then
  echo "sortie: failed to write the profile log" >&2
  if ((code == 0)); then code=1; fi
fi
# Temp + rename, synced: `wait` and the guards above read exit-code, so it is whole or absent.
if ! {
  printf '%s\n' "$code" > "$D/.exit-code.tmp.$$" &&
    { sync "$D/.exit-code.tmp.$$" 2>/dev/null || sync; } &&
    mv -f "$D/.exit-code.tmp.$$" "$D/exit-code" &&
    { sync "$D" 2>/dev/null || sync; }
}; then
  rm -f "$D/.exit-code.tmp.$$"
  echo "sortie: failed to record exit code $code in $D/exit-code" >&2
fi
echo "profile exited with $code"
if [ -n "$CLOUD" ] && [ -z "$KEEP" ]; then
  # stop and restart keep the machine. They hold this lock from their signal to the profile until they have
  # killed this session, so only a profile that ended by itself gets past it.
  if ! (
    { exec 9>|"$D/.control.lock" && flock 9; } 2>/dev/null
    touch "$RELEASE" && { sync "$RELEASE" "$HOME" 2>/dev/null || sync; }
  ); then
    echo "sortie: failed to record the VM release request" >&2
    exit 1
  fi
  echo "VM release requested. The agent ends its turn at its next check and the provider recycles the VM after that."
fi
trap - INT # or the shell and everything started in it would ignore Ctrl-C
if [ -n "${SHELL:-}" ] && [ -x "${SHELL}" ]; then
  exec "${SHELL}" || { echo "sortie: failed to exec shell ${SHELL}" >&2; exit 1; }
fi
exec "${BASH:-bash}" || exit 1
