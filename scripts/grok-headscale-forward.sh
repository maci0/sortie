#!/usr/bin/env bash
set -euo pipefail

if (($# != 2)); then
  echo 'usage: grok-headscale-forward.sh TAILCAT_BINARY ADDRESS_FILE' >&2
  exit 2
fi

# Fail before the restart loop: a forwarder whose child can never start, or whose
# health probe is missing, spins forever instead of saying why it is not relaying.
command -v "$1" >/dev/null 2>&1 ||
  { echo "tailcat binary not found: $1" >&2; exit 2; }
command -v curl >/dev/null 2>&1 ||
  { echo 'missing on this host: curl (the forward health check needs it)' >&2; exit 2; }
relay=
read -r relay < "$2" || true # nonzero when the file lacks a final newline
if [[ -z $relay ]]; then
  echo "no relay address in $2" >&2
  exit 2
fi
export TS_DEBUG_ALWAYS_USE_DERP=true
child=
stop() {
  if [[ -n $child ]]; then
    kill "$child" 2>/dev/null || true
    for _ in {1..5}; do
      kill -0 "$child" 2>/dev/null || break
      sleep 0.2
    done
    kill -KILL "$child" 2>/dev/null || true
    wait "$child" 2>/dev/null || true
    child=
  fi
}
trap stop EXIT
trap 'exit 0' INT TERM

while true; do
  "$1" forward --key=new "$relay" 17080 &
  child=$!
  failures=0
  sleep 3
  while kill -0 "$child" 2>/dev/null; do
    if curl -fsS --max-time 4 http://127.0.0.1:17080/health >/dev/null 2>&1; then
      failures=0
    else
      failures=$((failures + 1))
      if ((failures >= 3)); then
        break
      fi
    fi
    sleep 5
  done
  stop
  sleep 2
done
