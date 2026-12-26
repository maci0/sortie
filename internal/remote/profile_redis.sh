#!/usr/bin/env bash
set -euo pipefail
port=${REDIS_PORT:-6379}
if [[ ! $port =~ ^[1-9][0-9]{0,4}$ ]] || (( port > 65535 || $# )); then
  echo "redis profile: no arguments expected; set REDIS_PORT to 1-65535" >&2
  exit 2
fi
command -v redis-server >/dev/null || { echo "redis profile: missing on this machine: redis-server" >&2; exit 1; }
umask 077
mkdir -p redis-data
# Preserve the profile PID for graceful Redis shutdown via Sortie.
stopped='' signalled='' pid=''
trap 'stopped=1; signalled=1; [[ -z $pid ]] || kill -TERM "$pid" 2>/dev/null || :' HUP INT TERM
redis-server --bind 127.0.0.1 --port "$port" --protected-mode yes --daemonize no --dir "$PWD/redis-data" &
pid=$!
[[ -z $stopped ]] || kill -TERM "$pid" 2>/dev/null || :
while :; do
  signalled=''
  rc=0
  wait "$pid" || rc=$?
  [[ -n $signalled ]] || break
  kill -0 "$pid" 2>/dev/null || break
done
exit "$rc"
