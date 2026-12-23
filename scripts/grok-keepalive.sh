#!/usr/bin/env bash
set -u

if (($# == 0)); then
  echo 'usage: grok-keepalive.sh SESSION_ID [SESSION_ID...]
SORTIE_KEEPALIVE_SECONDS sets the interval (default: 600)' >&2
  exit 2
fi

# session.ValidID accepts YYYYMMDD-HHMMSS and legacy MMDD-HHMMSS in stored sessions.
for id in "$@"; do
  if [[ ! $id =~ ^([0-9]{8}|[0-9]{4})-[0-9]{6}$ ]]; then
    echo "invalid session ID: $id" >&2
    exit 2
  fi
done

interval=${SORTIE_KEEPALIVE_SECONDS:-600}
if [[ ! $interval =~ ^[1-9][0-9]{0,8}$ ]]; then
  echo 'SORTIE_KEEPALIVE_SECONDS must be a positive integer' >&2
  exit 2
fi

bin=${SORTIE_KEEPALIVE_BIN:-sortie}
# Fail before polling if the launcher is unreachable: the agent would end its turn.
if ! command -v "$bin" >/dev/null 2>&1; then
  echo "keepalive binary not found: $bin (set SORTIE_KEEPALIVE_BIN to the launcher that owns the sessions)" >&2
  exit 2
fi

# sortie handles Ctrl-C itself and exits 130, which must not pass for a failed poll.
trap 'exit 130' INT
while true; do
  for id in "$@"; do
    "$bin" status "$id" || true
  done
  sleep "$interval"
done
