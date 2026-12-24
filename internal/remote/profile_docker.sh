#!/usr/bin/env bash
set -euo pipefail

if (($#)); then
  echo "usage: sortie run [OPTIONS] docker" >&2
  exit 2
fi

root=()
if ((EUID != 0)); then
  root=(sudo -n)
fi
as_root() { "${root[@]}" "$@"; }
# apt waits only for dpkg's lock, and only if told to. A machine that is updating itself holds the others too.
apt_get() {
  local end=$((SECONDS + 300)) log rc
  log=$(mktemp)
  while :; do
    rc=0
    # A file, not a pipe: a service the packages start could hold a pipe open.
    as_root env DEBIAN_FRONTEND=noninteractive LC_ALL=C apt-get -o DPkg::Lock::Timeout=60 "$@" </dev/null 2>"$log" || rc=$?
    if [ "$rc" -eq 0 ] || [ "$SECONDS" -ge "$end" ] || [[ $(<"$log") != *"Could not get lock"* ]]; then break; fi
    echo "waiting for another apt to finish" >&2
    sleep 5
  done
  [ ! -s "$log" ] || printf '%s\n' "$(<"$log")" >&2
  rm -f "$log"
  return "$rc"
}
docker_local=("${root[@]}" env -u DOCKER_CONTEXT docker --host unix:///var/run/docker.sock)

# Debian keeps dockerd in /usr/sbin, which is not on a user's PATH over SSH.
PATH=$PATH:/usr/sbin:/sbin
# With an install present, apt-get would upgrade the user's Docker.
if ! "${docker_local[@]}" info >/dev/null 2>&1 && { ! command -v dockerd >/dev/null || ! command -v docker >/dev/null; }; then
  command -v apt-get >/dev/null || { echo "docker profile: install Docker Engine first on hosts without apt-get" >&2; exit 1; }
  apt_get update
  apt_get install -y docker.io
fi

if ! "${docker_local[@]}" info >/dev/null 2>&1; then
  if [[ -d /run/systemd/system ]]; then
    "${root[@]}" systemctl start docker # Arch, Fedora and others ship no service command
  elif [[ -x /etc/init.d/docker ]]; then
    "${root[@]}" service docker start
  else
    # Grok runs tini. Ubuntu's docker.io ships only a systemd unit.
    "${root[@]}" sh -c 'exec nohup flock -n /run/sortie-dockerd.lock dockerd --host unix:///var/run/docker.sock >>/var/log/sortie-dockerd.log 2>&1' </dev/null >/dev/null 2>&1 &
  fi
fi
for ((attempt = 0; attempt < 30; attempt++)); do
  if ready=$("${docker_local[@]}" info --format 'Docker {{.ServerVersion}} ready ({{.Driver}})' 2>&1); then
    echo "$ready"
    exit 0
  fi
  sleep 1
done
echo "$ready" >&2
echo "docker profile: the local Docker daemon did not become ready (check /var/log/sortie-dockerd.log for direct starts)" >&2
exit 1
