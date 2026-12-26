#!/usr/bin/env bash
set -euo pipefail
port=${POSTGRES_PORT:-5432}
if [[ ! $port =~ ^[1-9][0-9]{0,4}$ ]] || (( port > 65535 || $# )); then
  echo "postgres profile: no arguments expected; set POSTGRES_PORT to 1-65535" >&2
  exit 2
fi
if [[ -z ${POSTGRES_PASSWORD:-} ]]; then
  echo "postgres profile: set POSTGRES_PASSWORD in the env file" >&2
  exit 2
fi
command -v postgres >/dev/null || { echo "postgres profile: missing on this machine: postgres" >&2; exit 1; }
umask 077
data=$PWD/postgres-data
# initdb writes PG_VERSION first, so a machine crash halfway leaves a cluster that never starts. This marker
# is on disk while initdb fills a directory that was empty. Only then does the next start clear it.
marker=$data.initializing
# The server writes postmaster.opts, initdb does not: this cluster has been in use.
if [[ -e $data/postmaster.opts ]]; then rm -f "$marker"; fi
if [[ -e $marker || ! -s $data/PG_VERSION ]]; then
  command -v initdb >/dev/null || { echo "postgres profile: missing on this machine: initdb" >&2; exit 1; }
  shopt -s dotglob nullglob
  if [[ -e $marker ]]; then rm -rf -- "${data:?}"/*; fi
  files=("$data"/*)
  if ((${#files[@]} == 0)); then
    : > "$marker"
    sync "$marker" "$PWD" 2>/dev/null || sync
  fi
  code=0
  initdb -D "$data" --auth-local=peer --auth-host=scram-sha-256 --pwfile=<(printf '%s\n' "$POSTGRES_PASSWORD") || code=$?
  # A failed initdb removes its files, a killed one leaves them for the next start to clear.
  files=("$data"/*)
  if ((code == 0 || ${#files[@]} == 0)); then rm -f "$marker"; fi
  ((code == 0)) || exit "$code"
  # The marker must not come back after a crash: it would clear a cluster in use.
  sync "$PWD" 2>/dev/null || sync
fi
unset POSTGRES_PASSWORD
# PostgreSQL reloads on SIGHUP. Request fast shutdown when Sortie stops the profile.
stopped='' signalled='' pid=''
trap 'stopped=1; signalled=1; [[ -z $pid ]] || kill -INT "$pid" 2>/dev/null || :' HUP INT TERM
postgres -D "$data" -h 127.0.0.1 -p "$port" -k '' &
pid=$!
[[ -z $stopped ]] || kill -INT "$pid" 2>/dev/null || :
while :; do
  signalled=''
  rc=0
  wait "$pid" || rc=$?
  [[ -n $signalled ]] || break
  kill -0 "$pid" 2>/dev/null || break
done
exit "$rc"
