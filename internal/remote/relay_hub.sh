#!/usr/bin/env bash
# Runs on the relay, sent on standard input: relay_hub.sh WORKER PUBLIC_KEY. Waits until the relay
# profile is ready, since a relay that was just launched may still be installing its tools, then
# prints the profile's enroll line.
set -euo pipefail
for _ in {1..90}; do
  owner=$(cat /sys/class/net/sortie0/ifalias 2>/dev/null) || owner=
  dir=${owner#sortie-relay:}
  if [[ $owner == sortie-relay:* && -s $dir/relay/ready ]]; then exec "$dir/profile" enroll "$1" "$2"; fi
  sleep 2
done
echo 'no relay in wg mode is running on this machine' >&2
exit 1
