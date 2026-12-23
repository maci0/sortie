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
if [[ ! -s $data/PG_VERSION ]]; then
  command -v initdb >/dev/null || { echo "postgres profile: missing on this machine: initdb" >&2; exit 1; }
  # initdb writes PG_VERSION first, so a machine crash halfway would leave a cluster that never starts.
  rm -rf "$data.init"
  initdb -D "$data.init" --auth-local=peer --auth-host=scram-sha-256 --pwfile=<(printf '%s\n' "$POSTGRES_PASSWORD")
  mv -T "$data.init" "$data"
fi
unset POSTGRES_PASSWORD
postgres -D "$data" -h 127.0.0.1 -p "$port" -k '' &
pid=$!
# PostgreSQL reloads on SIGHUP. Request fast shutdown when Sortie stops the profile.
trap 'kill -INT "$pid" 2>/dev/null || :; wait "$pid"; exit $?' HUP INT TERM
wait "$pid"
