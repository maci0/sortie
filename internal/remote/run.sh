#!/usr/bin/env bash
# tmux session sortie-<id>: run gauntlet with the forwarded flags, record its exit status, and on a cloud
# VM release it unless the session keeps it. Stays open in a shell so the output can be read after.
# shellcheck source=/dev/null # vars is rendered per session by sortie
. "$(dirname "$0")/vars"
export PATH="$D/bin:$PATH" MICROAGENT_CONFIG="$D/microagent.toml"
# Ctrl-C in the attached pane reaches every process there. This shell outlives them to record the run's
# status and release the VM. Commands get the default action.
interrupted=''
trap 'interrupted=1' INT
# One-shot guard: a replay (direct invocation, or setup.sh retried after tmux
# died) must not run gauntlet twice (duplicate commits, pushes and review
# passes). The marker is claimed atomically (noclobber) before gauntlet
# starts; a second execution, live or finished, is a no-op. A stale marker
# from a killed run blocks only a manual relaunch: nothing re-runs run.sh
# after a kill. The claim is synced so a VM crash cannot roll it back while
# gauntlet's pushes survive. A sync failure is loud but proceeds: the
# unsynced claim still guards a plain replay, only not a crash replay.
if [ -e "$D/exit-code" ] || ! (set -o noclobber; : > "$D/running") 2>/dev/null; then
  exit 0
fi
sync "$D/running" "$D" "$D/.." "$HOME" 2>/dev/null || sync ||
  echo "sortie: failed to sync the running marker in $D; a crash replay may re-run gauntlet" >&2
# The claim is ours alone (a second run.sh exits in the guard above), so a run
# that cannot start releases it: a marker left by a run that never reached
# gauntlet, with no exit-code, would make every retry a silent no-op.
if ! cd "$WORKDIR"; then
  rm -f "$D/running"
  echo "sortie: cannot enter $WORKDIR" >&2
  exit 1
fi
# gauntlet sets GIT_SSH_COMMAND=ssh unless already set, which would override the checkout's
# core.sshCommand (setup.sh's deploy-key command for alias sortie-github) and fail every push.
if ssh_cmd=$(git config core.sshCommand); then
  export GIT_SSH_COMMAND="$ssh_cmd"
fi
# A UTF-8 locale unless one is set: under C or POSIX, gauntlet's dashboard and the agents' output
# lose every non-ASCII character.
case ${LC_ALL:-${LC_CTYPE:-${LANG:-}}} in
  *[Uu][Tt][Ff]-8* | *[Uu][Tt][Ff]8*) ;;
  *) export LANG=C.UTF-8 LC_ALL=C.UTF-8 ;;
esac
# A cloud VM installs the repository's pinned toolchains here, without the agent (toolchains.sh; a VM
# booted from a Grok Build that already ran it finds them in place), then loads ~/.profile, where they
# land on PATH. A failed install is reported and gauntlet starts anyway. $D/bin stays first.
if [ -n "$CLOUD" ]; then
  # With a terminal on stdin, sudo runs its command on another one, where Ctrl-C does not reach this shell.
  bash "$D/toolchains.sh" </dev/null || [ -n "$interrupted" ] ||
    echo "sortie: some toolchains failed to install (above); starting gauntlet anyway"
  # shellcheck source=/dev/null # user's login profile; not in this repo to follow
  [ -r "$HOME/.profile" ] && . "$HOME/.profile"
  export PATH="$D/bin:$PATH"
fi
mkdir -p "$HOME/.cache"
extra=(--sandbox-write "$HOME/.cache")
log=(--log "$D/run.log")
# only a review run takes these; subcommands like version or runs reject flags they do not own
case ${ARGS[0]:-} in ""|-*|review) ;; *) extra=() log=() ;; esac
for a in "${ARGS[@]}"; do
  case $a in
    --no-sandbox) extra=() ;;
    --log|--log=*) log=() ;;
    *) ;;
  esac
done
# The --env-file is exported as launch.sh does: in a subshell, after the command is fixed by its
# absolute path (no key such as D or PATH can change what runs), values never on argv.
# After an interrupt gauntlet must not start: it commits and pushes.
if [ -n "$interrupted" ]; then
  code=130 ended="interrupted before gauntlet started"
else
  (
    set -- "$D/bin/gauntlet" "${ARGS[@]}" "${extra[@]}" "${log[@]}"
    if [ -r "$D/env" ]; then
      while IFS= read -r _sortie_env || [ -n "$_sortie_env" ]; do
        case $_sortie_env in "" | "#"*) continue ;; *) ;; esac
        export "${_sortie_env%%=*}=${_sortie_env#*=}"
      done < "$D/env"
    fi
    exec "$@"
  )
  code=$?
  ended="gauntlet exited with $code"
fi
# Another Ctrl-C would kill the commands below and lose the status.
trap '' INT
# exit-code is how `wait` learns the result: a failed write is loud (the run
# counts as not-exited), never a silent missing file `wait` reports as "gone".
# Temp + rename publishes it whole or not at all (a torn > write would read
# as "finished" to setup.sh's guard and misparse in wait). The syncs keep a
# VM crash from rolling exit-code back while gauntlet's pushes survive,
# which would make a setup retry re-run it. The release touch is synced so
# it cannot vanish on crash after the run that created it is gone.
if ! {
  printf '%s\n' "$code" > "$D/.exit-code.tmp.$$" &&
    { sync "$D/.exit-code.tmp.$$" 2>/dev/null || sync; } &&
    mv -f "$D/.exit-code.tmp.$$" "$D/exit-code" &&
    { sync "$D" 2>/dev/null || sync; }
}; then
  rm -f "$D/.exit-code.tmp.$$"
  echo "sortie: failed to record exit code $code in $D/exit-code" >&2
fi
echo "$ended"
if [ -n "$CLOUD" ] && [ -z "$KEEP" ]; then
  if ! touch "$RELEASE" || ! { sync "$RELEASE" "$HOME" 2>/dev/null || sync; }; then
    echo "sortie: failed to record the VM release request" >&2
    exit 1
  fi
  echo "VM release requested. The agent ends its turn at its next check and the provider recycles the VM after that."
fi
trap - INT # or the shell and everything started in it would ignore Ctrl-C
# Keep the pane open in a shell: $SHELL (the user's login shell) when
# executable, else $BASH (the running bash's absolute path). Not $0: that is
# this script, which would hit its one-shot guard and close the pane. Not a
# bare name: it would re-resolve on the $D/bin-prepended, musl-minimal PATH.
if [ -n "${SHELL:-}" ] && [ -x "${SHELL}" ]; then
  exec "${SHELL}" || { echo "sortie: failed to exec shell ${SHELL}" >&2; exit 1; }
fi
exec "${BASH:-bash}" || exit 1
